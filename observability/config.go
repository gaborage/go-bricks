package observability

import (
	"fmt"
	"maps"
	"math"
	"strings"
	"time"
)

const (
	// EndpointStdout is a special endpoint value that outputs to stdout (for local development).
	EndpointStdout = "stdout"

	// ProtocolHTTP specifies OTLP over HTTP/protobuf.
	ProtocolHTTP = "http"

	// ProtocolGRPC specifies OTLP over gRPC.
	ProtocolGRPC = "grpc"

	// CompressionGzip specifies gzip compression for OTLP export.
	CompressionGzip = "gzip"

	// CompressionNone specifies no compression for OTLP export.
	CompressionNone = "none"

	// TemporalityDelta selects the OTel spec's delta temporality preference (recommended by New Relic):
	// Counter, ObservableCounter and Histogram export as Delta, while UpDownCounter,
	// ObservableUpDownCounter, Gauge and ObservableGauge stay Cumulative.
	// It applies to OTLP endpoints only; the stdout exporter ignores it.
	TemporalityDelta = "delta"

	// TemporalityCumulative specifies cumulative temporality for metrics.
	// Cumulative temporality reports the total value since the start of the measurement.
	TemporalityCumulative = "cumulative"

	// HistogramAggregationExponential specifies exponential histogram aggregation (recommended by New Relic).
	// Provides better precision for a wide range of values with lower memory overhead.
	HistogramAggregationExponential = "exponential"

	// HistogramAggregationExplicit specifies explicit bucket histogram aggregation.
	// Uses fixed bucket boundaries defined by the application.
	HistogramAggregationExplicit = "explicit"

	// EnvironmentDevelopment is the default environment name for development mode.
	EnvironmentDevelopment = "development"
)

// defaultExportAttemptTimeout is the default per-attempt timeout of an OTLP/HTTP export.
const defaultExportAttemptTimeout = 10 * time.Second

// defaultProviderShutdownTimeout is the default bound on Provider.Shutdown.
const defaultProviderShutdownTimeout = 5 * time.Second

// BoolPtr returns a pointer to the provided bool value.
// Helpful when optional boolean configuration fields are used.
func BoolPtr(v bool) *bool {
	return &v
}

// Float64Ptr returns a pointer to the provided float64 value.
// Helpful when optional float64 configuration fields are used.
func Float64Ptr(v float64) *float64 {
	return &v
}

// cloneHeaderMap creates a deep copy of a header map to avoid aliasing.
// Returns nil if the input is nil.
func cloneHeaderMap(headers map[string]string) map[string]string {
	if headers == nil {
		return nil
	}
	clone := make(map[string]string, len(headers))
	maps.Copy(clone, headers)
	return clone
}

// Config defines the configuration for observability features.
// It supports automatic unmarshaling via the GoBricks config system using mapstructure tags.
type Config struct {
	// Enabled controls whether observability is active.
	// When false, all observability operations become no-ops.
	Enabled bool `mapstructure:"enabled"`

	// Service contains service identification metadata.
	Service ServiceConfig `mapstructure:"service"`

	// Environment indicates the deployment environment (e.g., production, staging, development).
	Environment string `mapstructure:"environment"`

	// Trace contains tracing-specific configuration.
	Trace TraceConfig `mapstructure:"trace"`

	// Metrics contains metrics-specific configuration.
	Metrics MetricsConfig `mapstructure:"metrics"`

	// Logs contains logging-specific configuration.
	Logs LogsConfig `mapstructure:"logs"`

	// Shutdown contains the provider's shutdown configuration.
	Shutdown ShutdownConfig `mapstructure:"shutdown"`
}

// ShutdownConfig defines the provider's shutdown bound.
type ShutdownConfig struct {
	// Timeout bounds Provider.Shutdown; the caller's context can shorten it, never lengthen it.
	// Default 5s; zero takes the default, negative values are rejected. See
	// wiki/observability.md#export-timeouts.
	Timeout time.Duration `mapstructure:"timeout"`
}

// ServiceConfig contains service identification metadata.
type ServiceConfig struct {
	// Name identifies the service in traces and metrics.
	// This is required when observability is enabled.
	Name string `mapstructure:"name"`

	// Version specifies the version of the service.
	// Used for filtering and grouping in observability backends.
	Version string `mapstructure:"version"`
}

// ApplyDefaults sets default values for any config fields that are not specified.
// This is called after unmarshaling to ensure all fields have sensible defaults.
func (c *Config) ApplyDefaults() {
	// Service defaults
	if c.Service.Version == "" {
		c.Service.Version = "unknown"
	}

	// Environment default
	if c.Environment == "" {
		c.Environment = EnvironmentDevelopment
	}

	if c.Shutdown.Timeout == 0 {
		c.Shutdown.Timeout = defaultProviderShutdownTimeout
	}

	c.applyTraceDefaults()
	c.applyMetricsDefaults()
	c.applyLogsDefaults()
}

func (c *Config) applyTraceDefaults() {
	// Set endpoint default first
	if c.Trace.Endpoint == "" {
		c.Trace.Endpoint = EndpointStdout
	}

	// Trace enabled default (true when not explicitly set and observability is enabled)
	// Only set when nil (unset). If explicitly set to false, preserve it.
	if c.Enabled && c.Trace.Enabled == nil {
		c.Trace.Enabled = BoolPtr(true)
	}

	if c.Trace.Protocol == "" {
		c.Trace.Protocol = ProtocolHTTP
	}

	// Trace.Insecure intentionally left at its zero value (false) when unset.
	// The stdout trace exporter never opens a network connection and ignores
	// the flag. Logs.Insecure defaults independently (see applyLogsDefaults)
	// so targeting stdout traces does not silently downgrade an unrelated
	// remote OTLP logs endpoint.

	// Compression default - gzip for bandwidth reduction (New Relic recommendation)
	if c.Trace.Compression == "" {
		c.Trace.Compression = CompressionGzip
	}

	// Sample rate default - only set when nil (not explicitly provided)
	// If explicitly set to 0.0, we respect that choice (and warn in NewProvider)
	if c.Trace.Sample.Rate == nil {
		c.Trace.Sample.Rate = Float64Ptr(1.0)
	}

	// Apply batch, export, and queue defaults
	c.applyTraceBatchDefaults()
}

// applyTraceBatchDefaults applies batch processing defaults for traces.
// Extracted to reduce cyclomatic complexity of applyTraceDefaults.
//
//nolint:dupl // Intentional duplication for type safety (Trace vs Logs fields)
func (c *Config) applyTraceBatchDefaults() {
	// Batch defaults - use environment-aware settings
	// Development: faster export for better debugging experience
	// Production: larger batches for efficiency
	if c.Trace.Batch.Timeout == 0 {
		if c.Environment == EnvironmentDevelopment || c.Trace.Endpoint == EndpointStdout {
			// Development: 500ms for near-instant span visibility
			c.Trace.Batch.Timeout = 500 * time.Millisecond
		} else {
			// Production: 5s for efficient batching
			c.Trace.Batch.Timeout = 5 * time.Second
		}
	}
	if c.Trace.Batch.Size == 0 {
		c.Trace.Batch.Size = 512
	}

	// Export timeout default - use environment-aware settings
	// Development: faster timeout for quick feedback
	// Production: longer timeout to accommodate network latency, TLS handshake, and batch size
	if c.Trace.Export.Timeout == 0 {
		if c.Environment == EnvironmentDevelopment || c.Trace.Endpoint == EndpointStdout {
			// Development: 10s for fail-fast behavior
			c.Trace.Export.Timeout = 10 * time.Second
		} else {
			// Production: 60s to handle real-world network conditions
			c.Trace.Export.Timeout = 60 * time.Second
		}
	}

	if c.Trace.Export.Attempt.Timeout == 0 {
		c.Trace.Export.Attempt.Timeout = defaultExportAttemptTimeout
	}

	// Max queue and batch size defaults
	if c.Trace.Max.Queue.Size == 0 {
		c.Trace.Max.Queue.Size = 2048
	}
	if c.Trace.Max.Batch.Size == 0 {
		c.Trace.Max.Batch.Size = 512
	}
}

func (c *Config) applyMetricsDefaults() {
	// Set endpoint default first
	if c.Metrics.Endpoint == "" {
		c.Metrics.Endpoint = EndpointStdout
	}

	// Metrics enabled default (true when not explicitly set and observability is enabled)
	// Only set when nil (unset). If explicitly set to false, preserve it.
	if c.Enabled && c.Metrics.Enabled == nil {
		c.Metrics.Enabled = BoolPtr(true)
	}

	// Compression default - gzip for bandwidth reduction (New Relic recommendation)
	if c.Metrics.Compression == "" {
		c.Metrics.Compression = CompressionGzip
	}

	// Temporality default - cumulative (OTEL SDK default)
	// New Relic recommends delta, but we default to cumulative for backward compatibility
	if c.Metrics.Temporality == "" {
		c.Metrics.Temporality = TemporalityCumulative
	}

	// Histogram aggregation default - explicit (OTEL SDK default)
	// New Relic recommends exponential, but we default to explicit for backward compatibility
	if c.Metrics.HistogramAggregation == "" {
		c.Metrics.HistogramAggregation = HistogramAggregationExplicit
	}

	// Interval default
	if c.Metrics.Interval == 0 {
		c.Metrics.Interval = 10 * time.Second
	}

	// Export timeout default - use environment-aware settings (same pattern as traces)
	if c.Metrics.Export.Timeout == 0 {
		if c.Environment == EnvironmentDevelopment || c.Metrics.Endpoint == EndpointStdout {
			// Development: 10s for fail-fast behavior
			c.Metrics.Export.Timeout = 10 * time.Second
		} else {
			// Production: 60s to handle real-world network conditions
			c.Metrics.Export.Timeout = 60 * time.Second
		}
	}

	if c.Metrics.Export.Attempt.Timeout == 0 {
		c.Metrics.Export.Attempt.Timeout = defaultExportAttemptTimeout
	}
}

func (c *Config) applyLogsDefaults() {
	// Set endpoint default first
	if c.Logs.Endpoint == "" {
		c.Logs.Endpoint = EndpointStdout
	}

	// Logs enabled default (true when not explicitly set and observability is enabled)
	// Only set when nil (unset). If explicitly set to false, preserve it.
	if c.Enabled && c.Logs.Enabled == nil {
		c.Logs.Enabled = BoolPtr(true)
	}

	// Protocol default - inherit from trace configuration
	c.Logs.Protocol = resolvedProtocol(c.Logs.Protocol, c.Trace.Protocol)

	// Insecure default — secure (TLS) by default. The previous code inherited
	// from c.Trace.Insecure, which coupled an unrelated endpoint's transport
	// choice into the logs pipeline. Operators running stdout traces with a
	// plaintext local OTLP collector for logs must set `logs.insecure: true`
	// explicitly (the stdout-trace branch is informational, not authoritative,
	// for the logs endpoint's transport).
	if c.Logs.Insecure == nil {
		c.Logs.Insecure = BoolPtr(false)
	}

	// Headers default - clone from trace configuration if not set
	// Clone the map to avoid aliasing (mutations to Logs.Headers shouldn't affect Trace.Headers)
	if c.Logs.Headers == nil && c.Trace.Headers != nil {
		c.Logs.Headers = cloneHeaderMap(c.Trace.Headers)
	}

	// Compression default - gzip for bandwidth reduction (New Relic recommendation)
	if c.Logs.Compression == "" {
		c.Logs.Compression = CompressionGzip
	}

	// Slow request threshold default (used by action log severity calculation)
	if c.Logs.SlowRequestThreshold == 0 {
		c.Logs.SlowRequestThreshold = 1 * time.Second
	}

	// Sampling rate default - 0.0 for backward compatibility (drop INFO/DEBUG trace logs)
	if c.Logs.SamplingRate == nil {
		c.Logs.SamplingRate = Float64Ptr(0.0)
	}

	// Apply batch, export, and queue defaults
	c.applyLogsBatchDefaults()
}

// applyLogsBatchDefaults applies batch processing defaults for logs.
// Extracted to reduce cyclomatic complexity of applyLogsDefaults.
//
//nolint:dupl // Intentional duplication for type safety (Logs vs Trace fields)
func (c *Config) applyLogsBatchDefaults() {
	// Batch timeout - use environment-aware settings (same pattern as traces)
	if c.Logs.Batch.Timeout == 0 {
		if c.Environment == EnvironmentDevelopment || c.Logs.Endpoint == EndpointStdout {
			// Development: 500ms for near-instant log visibility
			c.Logs.Batch.Timeout = 500 * time.Millisecond
		} else {
			// Production: 5s for efficient batching
			c.Logs.Batch.Timeout = 5 * time.Second
		}
	}

	// Batch size default
	if c.Logs.Batch.Size == 0 {
		c.Logs.Batch.Size = 512
	}

	// Export timeout default - use environment-aware settings (same pattern as traces)
	if c.Logs.Export.Timeout == 0 {
		if c.Environment == EnvironmentDevelopment || c.Logs.Endpoint == EndpointStdout {
			// Development: 10s for fail-fast behavior
			c.Logs.Export.Timeout = 10 * time.Second
		} else {
			// Production: 60s to handle real-world network conditions
			c.Logs.Export.Timeout = 60 * time.Second
		}
	}

	if c.Logs.Export.Attempt.Timeout == 0 {
		c.Logs.Export.Attempt.Timeout = defaultExportAttemptTimeout
	}

	// Max queue size default: both dual-mode log routes share this one queue (ADR-193), so it is
	// twice the trace default, the total the two per-route queues held before.
	if c.Logs.Max.Queue.Size == 0 {
		c.Logs.Max.Queue.Size = 4096
	}

	// Max batch size default
	if c.Logs.Max.Batch.Size == 0 {
		c.Logs.Max.Batch.Size = 512
	}
}

// TraceConfig defines configuration for distributed tracing.
type TraceConfig struct {
	// Enabled controls whether tracing is active.
	// Can be used to disable tracing while keeping metrics enabled.
	// nil = apply default (true when observability is enabled), false = explicitly disabled.
	Enabled *bool `mapstructure:"enabled"`

	// Endpoint specifies where to send trace data.
	// Special value "stdout" enables console logging for local development.
	// For production, use OTLP endpoint (e.g., "http://localhost:4318" for HTTP or "localhost:4317" for gRPC).
	Endpoint string `mapstructure:"endpoint"`

	// Protocol specifies the OTLP protocol to use: "http" or "grpc".
	// Only used when Endpoint is not "stdout".
	// HTTP uses OTLP/HTTP protocol (default port 4318).
	// gRPC uses OTLP/gRPC protocol (default port 4317).
	Protocol string `mapstructure:"protocol"`

	// Insecure controls whether to use insecure connections (no TLS).
	// Only applicable for OTLP endpoints (http/grpc).
	// Set to true for local development without TLS.
	Insecure bool `mapstructure:"insecure"`

	// Headers allows custom HTTP headers for OTLP exporters.
	// Useful for authentication tokens or API keys.
	// Format: map of header name to header value.
	Headers map[string]string `mapstructure:"headers"`

	// Compression specifies the compression algorithm for OTLP export.
	// Supported values: "gzip", "none".
	// Default: "gzip" (recommended by New Relic for bandwidth reduction).
	Compression string `mapstructure:"compression"`

	// Sample contains sampling configuration.
	Sample SampleConfig `mapstructure:"sample"`

	// Batch contains batch processing configuration.
	Batch BatchConfig `mapstructure:"batch"`

	// Export contains export timeout configuration.
	Export ExportConfig `mapstructure:"export"`

	// Max contains maximum queue and batch size limits.
	Max MaxConfig `mapstructure:"max"`
}

// SampleConfig defines sampling configuration for traces.
type SampleConfig struct {
	// Rate is the fraction of traces sampled (0.0 to 1.0) for root spans and
	// sampled remote parents; a not-sampled remote parent drops the span and a
	// local parent's decision is inherited (ADR-138). 0.0 drops root and
	// remote-parent spans; only a sampled local parent from another
	// TracerProvider keeps its children.
	// nil = apply default (1.0), explicit value = use that value (including 0.0).
	Rate *float64 `mapstructure:"rate"`
}

// BatchConfig defines batch processing configuration, shared by both TraceConfig and LogsConfig.
type BatchConfig struct {
	// Timeout specifies how long to wait before sending a batch of spans or log records.
	// Lower values reduce latency but increase network overhead.
	Timeout time.Duration `mapstructure:"timeout"`

	// Size limits the number of spans or log records per export batch.
	// Smaller batches reduce latency, larger batches reduce overhead.
	Size int `mapstructure:"size"`
}

// ExportConfig defines export timeout configuration.
type ExportConfig struct {
	// Timeout bounds the batch processor's export call for one batch of spans or log records,
	// and is the gRPC exporters' export deadline. Default 10s (development or stdout) or 60s;
	// negative values are rejected. See wiki/observability.md#export-timeouts.
	Timeout time.Duration `mapstructure:"timeout"`

	// Attempt contains the per-attempt bound of the OTLP/HTTP exporter.
	Attempt AttemptConfig `mapstructure:"attempt"`
}

// AttemptConfig defines the per-attempt timeout of an OTLP/HTTP export.
type AttemptConfig struct {
	// Timeout bounds each OTLP/HTTP attempt (the gRPC exporters ignore it);
	// OTEL_EXPORTER_OTLP_TIMEOUT and the per-signal variants reach no exporter. Default 10s;
	// negative values are rejected on an enabled OTLP/HTTP signal. See
	// wiki/observability.md#export-timeouts.
	Timeout time.Duration `mapstructure:"timeout"`
}

// MaxConfig defines maximum queue and batch size limits.
type MaxConfig struct {
	// Queue contains queue size configuration.
	Queue QueueConfig `mapstructure:"queue"`

	// Batch contains batch size configuration.
	Batch MaxBatchConfig `mapstructure:"batch"`
}

// QueueConfig defines queue size configuration.
type QueueConfig struct {
	// Size limits the number of items (spans or log records) buffered for export.
	// Prevents memory exhaustion under high load.
	Size int `mapstructure:"size"`
}

// MaxBatchConfig defines batch size configuration.
type MaxBatchConfig struct {
	// Size limits the number of items (spans, log records or metric data points) per export batch.
	// Smaller batches reduce latency, larger batches reduce overhead.
	Size int `mapstructure:"size"`
}

// MetricsMaxConfig defines metric export batching limits.
type MetricsMaxConfig struct {
	// Batch contains batch size configuration.
	Batch MaxBatchConfig `mapstructure:"batch"`
}

// MetricsConfig defines configuration for metrics collection.
type MetricsConfig struct {
	// Enabled controls whether metrics collection is active.
	// Can be used to disable metrics while keeping tracing enabled.
	// nil = apply default (true when observability is enabled), false = explicitly disabled.
	Enabled *bool `mapstructure:"enabled"`

	// Endpoint specifies where to send metric data.
	// Special value "stdout" enables console logging for local development.
	// For production, use OTLP endpoint (e.g., "http://localhost:4318").
	Endpoint string `mapstructure:"endpoint"`

	// Protocol specifies the OTLP protocol to use: "http" or "grpc".
	// If empty, metrics inherit the trace protocol.
	Protocol string `mapstructure:"protocol"`

	// Insecure controls whether to use insecure connections (no TLS).
	// Only applicable for OTLP endpoints (http/grpc). Falls back to trace setting when unset.
	Insecure *bool `mapstructure:"insecure"`

	// Headers allows custom headers for OTLP exporters (e.g., DataDog API keys).
	// If nil or empty, metrics inherit trace headers.
	Headers map[string]string `mapstructure:"headers"`

	// Compression specifies the compression algorithm for OTLP export.
	// Supported values: "gzip", "none".
	// Default: "gzip" (recommended by New Relic for bandwidth reduction).
	Compression string `mapstructure:"compression"`

	// Temporality specifies the aggregation temporality for metrics on OTLP endpoints;
	// the stdout exporter ignores it.
	// Supported values: "delta", "cumulative".
	// Default: "cumulative" (OTEL SDK default), which leaves
	// OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE in effect.
	// "delta" follows the OTel spec's delta preference: Counter, ObservableCounter and
	// Histogram export as Delta; UpDownCounter, ObservableUpDownCounter, Gauge and
	// ObservableGauge stay Cumulative. It overrides the environment preference.
	Temporality string `mapstructure:"temporality"`

	// HistogramAggregation specifies the histogram aggregation method.
	// Supported values: "exponential", "explicit".
	// Default: "explicit" (OTEL SDK default).
	// New Relic recommends "exponential" for better precision and lower memory overhead.
	HistogramAggregation string `mapstructure:"histogramaggregation"`

	// Interval specifies how often to export metrics.
	// Shorter intervals provide more real-time data but increase overhead.
	Interval time.Duration `mapstructure:"interval"`

	// Export contains export timeout configuration.
	Export MetricsExportConfig `mapstructure:"export"`

	// Max contains export batching limits.
	// Max.Batch.Size caps the metric data points per Export call (per-batch timeouts:
	// wiki/observability.md#export-timeouts). 0 (the default) passes no cap, unlike the trace
	// and logs keys, where 0 becomes 512, so OTEL_METRIC_EXPORT_MAX_BATCH_SIZE applies if set
	// and exports are uncapped otherwise. Negative values are rejected.
	Max MetricsMaxConfig `mapstructure:"max"`

	// CardinalityLimit caps the attribute sets each instrument keeps per reader: a limit
	// of L keeps L-1 sets plus one otel.metric.overflow=true series. For synchronous
	// instruments exported as Cumulative that is a lifetime cap; for those exported as
	// Delta (counters and histograms under "delta") it applies per cycle.
	// nil (the default) passes no option, so the SDK default of 2000 applies — a deliberate
	// exception to the explicit-default posture; no environment variable changes it.
	// Values of zero or less are rejected: there is no unlimited mode.
	CardinalityLimit *int `mapstructure:"cardinalitylimit"`
}

// MetricsExportConfig defines export timeout configuration for metrics.
type MetricsExportConfig struct {
	// Timeout bounds one metric export by the periodic reader, and is the gRPC exporter's export
	// deadline. Default 10s (development or stdout) or 60s; negative values are rejected. See
	// wiki/observability.md#export-timeouts.
	Timeout time.Duration `mapstructure:"timeout"`

	// Attempt contains the per-attempt bound of the OTLP/HTTP exporter.
	Attempt AttemptConfig `mapstructure:"attempt"`
}

// LogsConfig defines configuration for log export via OTLP.
type LogsConfig struct {
	// Enabled controls whether OTLP log export is active.
	// Can be used to disable log export while keeping traces/metrics enabled.
	// nil = apply default (true when observability is enabled), false = explicitly disabled.
	Enabled *bool `mapstructure:"enabled"`

	// Endpoint specifies where to send log data.
	// Special value "stdout" enables console logging for local development.
	// For production, use OTLP endpoint (e.g., "http://localhost:4318" for HTTP or "localhost:4317" for gRPC).
	Endpoint string `mapstructure:"endpoint"`

	// Protocol specifies the OTLP protocol to use: "http" or "grpc".
	// If empty, logs inherit the trace protocol.
	Protocol string `mapstructure:"protocol"`

	// Insecure controls whether to use insecure connections (no TLS).
	// Only applicable for OTLP endpoints (http/grpc). Independent of Trace.Insecure:
	// when unset, defaults to false (TLS-secure) via applyLogsDefaults — it does NOT
	// inherit from the trace setting. Operators running a plaintext local OTLP
	// collector for logs must opt in by setting logs.insecure: true explicitly.
	Insecure *bool `mapstructure:"insecure"`

	// DisableStdout controls whether to disable stdout logging when OTLP is enabled.
	// When false (default), logs go to both stdout and OTLP (useful for development).
	// When true, logs only go to OTLP (production efficiency).
	DisableStdout bool `mapstructure:"disablestdout"`

	// Headers allows custom HTTP headers for OTLP exporters.
	// Useful for authentication tokens or API keys.
	// If nil or empty, logs inherit trace headers.
	Headers map[string]string `mapstructure:"headers"`

	// Compression specifies the compression algorithm for OTLP export.
	// Supported values: "gzip", "none".
	// Default: "gzip" (recommended by New Relic for bandwidth reduction).
	Compression string `mapstructure:"compression"`

	// Batch contains batch processing configuration (reused from TraceConfig pattern).
	Batch BatchConfig `mapstructure:"batch"`

	// Export contains export timeout configuration (reused from TraceConfig pattern).
	Export ExportConfig `mapstructure:"export"`

	// Max contains maximum queue and batch size limits (reused from TraceConfig pattern).
	Max MaxConfig `mapstructure:"max"`

	// SlowRequestThreshold defines the latency threshold for marking HTTP requests as slow.
	// Requests exceeding this duration are logged with result_code="WARN" in action logs.
	// This is a system-wide threshold (no per-route overrides).
	// Default: 1 second.
	SlowRequestThreshold time.Duration `mapstructure:"slowrequestthreshold"`

	// SamplingRate controls what fraction of INFO/DEBUG trace logs to export (0.0 to 1.0).
	// ERROR/WARN logs and action logs are always exported at 100%.
	// Sampling is deterministic per trace (all logs in a trace are sampled together).
	// 1.0 means export all INFO/DEBUG logs, 0.0 means export none (default).
	// Resolution is 0.01%: the rate is scaled by 10000, so a value below
	// 0.00005 rounds to zero and exports nothing.
	// nil = apply default (0.0 for backward compatibility).
	SamplingRate *float64 `mapstructure:"samplingrate"`
}

// Validate checks the configuration for common errors.
// Returns an error if the configuration is invalid.
// Call ApplyDefaults first, as NewProvider, NewProviderWithContext and the App do: Validate
// treats a nil metrics.enabled or logs.enabled as off, so without it the keys of an unset
// metrics or logs signal are not judged.
func (c *Config) Validate() error {
	if c == nil {
		return ErrNilConfig
	}

	if !c.Enabled {
		return nil // No validation needed when disabled
	}

	if c.Service.Name == "" {
		return ErrMissingServiceName
	}

	if c.Shutdown.Timeout < 0 {
		return ErrInvalidShutdownTimeout
	}

	if err := c.validateTraceConfig(); err != nil {
		return err
	}

	if err := c.validateMetricsConfig(); err != nil {
		return err
	}

	if err := c.validateLogsConfig(); err != nil {
		return err
	}

	return c.validateExportTimeouts()
}

// exportSignal is one signal's export settings with its enablement and exporter resolved.
type exportSignal struct {
	name     string
	enabled  bool
	otlpHTTP bool
	export   ExportConfig
}

// exportSignals resolves each signal the way the provider builds its exporter: a nil
// trace.enabled counts as enabled, a nil metrics or logs enabled does not, and the
// protocol falls back to the trace protocol, then http.
func (c *Config) exportSignals() [3]exportSignal {
	return [3]exportSignal{
		{
			name:     "trace",
			enabled:  c.traceEnabled(),
			otlpHTTP: exportsOverOTLPHTTP(c.Trace.Endpoint, resolvedProtocol(c.Trace.Protocol, "")),
			export:   c.Trace.Export,
		},
		{
			name:     "metrics",
			enabled:  isProviderEnabled(c.Metrics.Enabled),
			otlpHTTP: exportsOverOTLPHTTP(c.Metrics.Endpoint, resolvedProtocol(c.Metrics.Protocol, c.Trace.Protocol)),
			export:   ExportConfig(c.Metrics.Export),
		},
		{
			name:     "logs",
			enabled:  isProviderEnabled(c.Logs.Enabled),
			otlpHTTP: exportsOverOTLPHTTP(c.Logs.Endpoint, resolvedProtocol(c.Logs.Protocol, c.Trace.Protocol)),
			export:   c.Logs.Export,
		},
	}
}

// resolvedProtocol returns a signal's own protocol, else the trace protocol, else http.
func resolvedProtocol(own, trace string) string {
	if own != "" {
		return own
	}
	if trace != "" {
		return trace
	}
	return ProtocolHTTP
}

// exportsOverOTLPHTTP reports whether a signal uses the OTLP/HTTP exporter, the only one
// that reads export.attempt.timeout.
func exportsOverOTLPHTTP(endpoint, protocol string) bool {
	return endpoint != EndpointStdout && endpoint != "" && protocol == ProtocolHTTP
}

// validateExportTimeouts rejects a negative export.timeout on every enabled signal and a
// negative export.attempt.timeout on every enabled OTLP/HTTP signal.
func (c *Config) validateExportTimeouts() error {
	for _, s := range c.exportSignals() {
		if !s.enabled {
			continue
		}
		if s.export.Timeout < 0 {
			return fmt.Errorf("%s: %w", s.name, ErrInvalidExportTimeout)
		}
		if s.otlpHTTP && s.export.Attempt.Timeout < 0 {
			return fmt.Errorf("%s: %w", s.name, ErrInvalidExportAttemptTimeout)
		}
	}
	return nil
}

// AttemptTimeoutOverrun names an enabled OTLP/HTTP signal whose export.attempt.timeout
// exceeds its export.timeout.
type AttemptTimeoutOverrun struct {
	Signal  string
	Attempt time.Duration
	Export  time.Duration
}

// AttemptTimeoutOverruns lists the enabled OTLP/HTTP signals whose export.attempt.timeout
// exceeds export.timeout (see wiki/observability.md#export-timeouts). Call it after
// ApplyDefaults. It returns nil when observability is disabled; equal values are not an overrun.
func (c *Config) AttemptTimeoutOverruns() []AttemptTimeoutOverrun {
	if c == nil || !c.Enabled {
		return nil
	}
	var out []AttemptTimeoutOverrun
	for _, s := range c.exportSignals() {
		if s.enabled && s.otlpHTTP && s.export.Attempt.Timeout > s.export.Timeout {
			out = append(out, AttemptTimeoutOverrun{Signal: s.name, Attempt: s.export.Attempt.Timeout, Export: s.export.Timeout})
		}
	}
	return out
}

// validateTransport rejects a signal's protocol, or an endpoint that does not match it, naming
// the signal. A stdout or empty endpoint needs neither.
func validateTransport(signal, endpoint, protocol string) error {
	if endpoint == EndpointStdout || endpoint == "" {
		return nil
	}
	if protocol != ProtocolHTTP && protocol != ProtocolGRPC {
		return fmt.Errorf("%s: %w", signal, ErrInvalidProtocol)
	}
	if err := validateEndpointFormat(endpoint, protocol); err != nil {
		return fmt.Errorf("%s: %w", signal, err)
	}
	return nil
}

// validateEndpointFormat checks that the endpoint format matches the protocol.
// gRPC endpoints must be a target such as host:port, dns:///host:port or
// unix:///path; an http, https or grpc URL scheme is rejected in any case.
// HTTP endpoints must include the http:// or https:// scheme and split into a
// host and an exact path: no userinfo, query, fragment or encoded slash.
func validateEndpointFormat(endpoint, protocol string) error {
	// Skip validation for stdout endpoint
	if endpoint == EndpointStdout || endpoint == "" {
		return nil
	}

	hasScheme := strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://")

	// An http, https or grpc scheme, in any case, boots but fails every RPC. The dns,
	// unix, unix-abstract and passthrough target schemes stay accepted.
	if protocol == ProtocolGRPC {
		lower := strings.ToLower(endpoint)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "grpc://") {
			return ErrInvalidEndpointFormat
		}
	}

	if protocol == ProtocolHTTP {
		if !hasScheme {
			return ErrInvalidEndpointFormat
		}
		if _, ok := parseOTLPHTTPEndpoint(endpoint); !ok {
			return ErrInvalidEndpointFormat
		}
	}

	return nil
}

// validateCompression checks that the compression value is valid.
// Supported values: "gzip", "none".
func validateCompression(compression string) error {
	if compression == "" {
		return nil // Will be set to default "gzip"
	}

	if compression != CompressionGzip && compression != CompressionNone {
		return ErrInvalidCompression
	}

	return nil
}

// validateTemporality checks that the temporality value is valid.
// Supported values: "delta", "cumulative".
func validateTemporality(temporality string) error {
	if temporality == "" {
		return nil // Will be set to default "cumulative"
	}

	if temporality != TemporalityDelta && temporality != TemporalityCumulative {
		return ErrInvalidTemporality
	}

	return nil
}

// validateHistogramAggregation checks that the histogram aggregation value is valid.
// Supported values: "exponential", "explicit".
func validateHistogramAggregation(aggregation string) error {
	if aggregation == "" {
		return nil // Will be set to default "explicit"
	}

	if aggregation != HistogramAggregationExponential && aggregation != HistogramAggregationExplicit {
		return ErrInvalidHistogramAggregation
	}

	return nil
}

// traceEnabled reports whether tracing is on; a nil trace.enabled counts as enabled, unlike
// metrics and logs.
func (c *Config) traceEnabled() bool {
	return c.Trace.Enabled == nil || *c.Trace.Enabled
}

func (c *Config) validateTraceConfig() error {
	if !c.traceEnabled() {
		return nil
	}

	// Validate sample rate if explicitly set
	if c.Trace.Sample.Rate != nil {
		rate := *c.Trace.Sample.Rate
		if math.IsNaN(rate) || rate < 0.0 || rate > 1.0 {
			return ErrInvalidSampleRate
		}
	}

	if c.Trace.Batch.Timeout < 0 {
		return fmt.Errorf("trace: %w", ErrInvalidBatchTimeout)
	}

	// Validate compression
	if err := validateCompression(c.Trace.Compression); err != nil {
		return fmt.Errorf("trace: %w", err)
	}

	return validateTransport("trace", c.Trace.Endpoint, resolvedProtocol(c.Trace.Protocol, ""))
}

func (c *Config) validateMetricsConfig() error {
	// Treat nil as false, only validate if explicitly enabled
	if c.Metrics.Enabled == nil || !*c.Metrics.Enabled {
		return nil
	}

	// Validate compression
	if err := validateCompression(c.Metrics.Compression); err != nil {
		return fmt.Errorf("metrics: %w", err)
	}

	// Validate temporality
	if err := validateTemporality(c.Metrics.Temporality); err != nil {
		return err
	}

	// Validate histogram aggregation
	if err := validateHistogramAggregation(c.Metrics.HistogramAggregation); err != nil {
		return err
	}

	if err := c.validateMetricsBounds(); err != nil {
		return err
	}

	return validateTransport("metrics", c.Metrics.Endpoint, resolvedProtocol(c.Metrics.Protocol, c.Trace.Protocol))
}

func (c *Config) validateMetricsBounds() error {
	if c.Metrics.Max.Batch.Size < 0 {
		return ErrInvalidMetricsMaxBatchSize
	}

	if c.Metrics.Interval < 0 {
		return fmt.Errorf("metrics: %w", ErrInvalidMetricsInterval)
	}

	if c.Metrics.CardinalityLimit != nil && *c.Metrics.CardinalityLimit <= 0 {
		return ErrInvalidMetricsCardinalityLimit
	}

	return nil
}

func (c *Config) validateLogsConfig() error {
	// Treat nil as false, only validate if explicitly enabled
	if c.Logs.Enabled == nil || !*c.Logs.Enabled {
		return nil
	}

	// Validate sampling rate if explicitly set
	if c.Logs.SamplingRate != nil {
		rate := *c.Logs.SamplingRate
		if math.IsNaN(rate) || rate < 0.0 || rate > 1.0 {
			return ErrInvalidLogSamplingRate
		}
	}

	if c.Logs.Batch.Timeout < 0 {
		return fmt.Errorf("logs: %w", ErrInvalidBatchTimeout)
	}

	// Validate compression
	if err := validateCompression(c.Logs.Compression); err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	return validateTransport("logs", c.Logs.Endpoint, resolvedProtocol(c.Logs.Protocol, c.Trace.Protocol))
}
