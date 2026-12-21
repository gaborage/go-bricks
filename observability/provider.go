package observability

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	rtdebug "runtime/debug"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc/credentials/insecure"
)

// debugLogger is a simple logger for observability debugging.
// It only outputs when GOBRICKS_DEBUG environment variable is set to "true" or "1".
// This prevents noisy [OBSERVABILITY] logs in production environments.
var debugLogger = initDebugLogger()

// Exporter wrappers enable tests to intercept exporter construction without affecting production code.
// Access is protected by wrapperMu to prevent data races when tests modify wrappers concurrently.
var (
	wrapperMu             sync.RWMutex
	traceExporterWrapper  = func(exporter sdktrace.SpanExporter) sdktrace.SpanExporter { return exporter }
	metricExporterWrapper = func(exporter sdkmetric.Exporter) sdkmetric.Exporter { return exporter }
)

const (
	cleanupTimeout = 5 * time.Second
)

// Thread-safe getters for exporter wrappers
func getTraceExporterWrapper() func(sdktrace.SpanExporter) sdktrace.SpanExporter {
	wrapperMu.RLock()
	defer wrapperMu.RUnlock()
	return traceExporterWrapper
}

func getMetricExporterWrapper() func(sdkmetric.Exporter) sdkmetric.Exporter {
	wrapperMu.RLock()
	defer wrapperMu.RUnlock()
	return metricExporterWrapper
}

// Thread-safe setters for exporter wrappers (test use only)
func setTraceExporterWrapper(wrapper func(sdktrace.SpanExporter) sdktrace.SpanExporter) {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	traceExporterWrapper = wrapper
}

func setMetricExporterWrapper(wrapper func(sdkmetric.Exporter) sdkmetric.Exporter) {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	metricExporterWrapper = wrapper
}

// initDebugLogger initializes the debug logger based on environment variables.
// Returns a logger that writes to stderr if debugging is enabled, or a no-op logger otherwise.
func initDebugLogger() *log.Logger {
	debug := os.Getenv("GOBRICKS_DEBUG")
	if debug == "true" || debug == "1" {
		return log.New(os.Stderr, "[OBSERVABILITY] ", log.LstdFlags|log.Lmsgprefix)
	}
	return log.New(io.Discard, "", 0)
}

// Provider is the interface for observability providers.
// It manages the lifecycle of tracing, metrics, and logging providers.
type Provider interface {
	// TracerProvider returns the configured trace provider.
	TracerProvider() trace.TracerProvider

	// MeterProvider returns the configured meter provider.
	MeterProvider() metric.MeterProvider

	// LoggerProvider returns the configured logger provider.
	// Returns nil if logging is disabled.
	LoggerProvider() *sdklog.LoggerProvider

	// ShouldDisableStdout returns true if stdout should be disabled when OTLP is enabled.
	// This method provides configuration access for logger integration.
	ShouldDisableStdout() bool

	// Shutdown gracefully shuts down the provider, flushing any pending data.
	// It should be called during application shutdown. On an enabled provider
	// the first call cancels every ForceFlush still in flight.
	Shutdown(ctx context.Context) error

	// ForceFlush immediately flushes any pending telemetry data.
	// Useful before critical operations. On an enabled provider, a Shutdown that
	// starts while it runs cancels it, and a call made once Shutdown has begun
	// returns at once; either way it returns an error matching context.Canceled.
	ForceFlush(ctx context.Context) error
}

// provider implements Provider with OpenTelemetry SDK.
type provider struct {
	config         Config
	tracerProvider *sdktrace.TracerProvider
	meterProvider  *sdkmetric.MeterProvider
	loggerProvider *sdklog.LoggerProvider

	// mu guards shutdownDone, which the first Shutdown creates and closes once its
	// signals have returned, after storing their joined result in shutdownErr, and
	// flushes, the ForceFlush calls in flight. A flush is admitted, or refused once
	// shutdownDone is set, under mu, and the first Shutdown cancels the admitted
	// ones in the same hold that sets it, so no flush is admitted after the cancel.
	mu           sync.Mutex
	shutdownDone chan struct{}
	shutdownErr  error
	flushes      map[context.Context]context.CancelCauseFunc
}

// NewProvider creates a new observability provider based on the configuration.
// If observability is disabled, returns a no-op provider.
// If enabled, initializes OpenTelemetry with the configured exporters.
//
// IMPORTANT: This function applies default values before validation to ensure
// safe configuration (e.g., sample rate defaults to 1.0). Callers do NOT need
// to call ApplyDefaults() first - it's handled internally.
//
// NewProvider uses a context.Background() for construction. Use
// NewProviderWithContext to bound resource detection and exporter setup by a
// deadline (e.g. an app.startup.observability budget).
func NewProvider(cfg *Config) (Provider, error) {
	return NewProviderWithContext(context.Background(), cfg)
}

// NewProviderWithContext creates a new observability provider, threading ctx
// through resource detection (resource.New) and OTLP exporter construction so
// the caller can bound those steps with a deadline.
//
// What the context bounds: the synchronous setup work performed here —
// resource attribute detection and the OTLP exporter constructors
// (otlptracehttp/grpc, otlpmetrichttp/grpc, otlploghttp/grpc). It does NOT
// bound steady-state telemetry export, which the SDK governs via its own
// per-export timeouts.
//
// Note: OTLP gRPC dialing is lazy (the connection is established on first
// export, not at construction), so for the gRPC transports the deadline
// mainly bounds resource detection and exporter object setup rather than any
// network round-trip. The HTTP transports likewise connect lazily.
//
// Like NewProvider, this applies defaults before validation; callers do NOT
// need to call ApplyDefaults() first. If observability is disabled, a no-op
// provider is returned regardless of ctx.
//
// The provider is published as the process-wide OpenTelemetry tracer and meter
// provider (and the W3C propagator is installed) before this returns. A host that
// builds the provider before it knows startup will succeed uses
// NewUnpublishedProviderWithContext and RegisterGlobals instead.
func NewProviderWithContext(ctx context.Context, cfg *Config) (Provider, error) {
	p, err := NewUnpublishedProviderWithContext(ctx, cfg)
	if err != nil {
		return nil, err
	}
	RegisterGlobals(p)
	return p, nil
}

// NewUnpublishedProviderWithContext is NewProviderWithContext without the global
// registration: the provider exports through its own TracerProvider, MeterProvider and
// LoggerProvider, while otel.GetTracerProvider, otel.GetMeterProvider and the global
// propagator stay as they were until RegisterGlobals publishes it. A host whose startup
// can still abort after the provider exists builds it this way, so an abort leaves the
// process's globals (and every instrument that otel delegates from them) untouched.
func NewUnpublishedProviderWithContext(ctx context.Context, cfg *Config) (Provider, error) {
	if cfg == nil {
		return nil, errors.New("observability config is nil")
	}
	debugLogger.Printf("Creating provider - enabled=%v, service=%s", cfg.Enabled, cfg.Service.Name)

	// Create a defensive copy and apply defaults BEFORE validation
	// This ensures zero sample rates or missing timeouts get safe defaults
	safeCfg := *cfg // Copy to avoid mutating caller's config
	safeCfg.ApplyDefaults()
	debugLogger.Printf("Config after applying defaults - sample_rate=%s, batch_timeout=%v",
		formatSampleRate(safeCfg.Trace.Sample.Rate), safeCfg.Trace.Batch.Timeout)

	if err := safeCfg.Validate(); err != nil {
		debugLogger.Printf("Config validation failed: %v", err)
		return nil, fmt.Errorf("invalid observability config: %w", err)
	}

	// Defensive check: warn if sample rate is explicitly zero (drops all spans)
	warnIfZeroSampleRate(&safeCfg)

	if !safeCfg.Enabled {
		debugLogger.Println("Observability disabled, returning no-op provider")
		return newNoopProvider(), nil
	}

	p := &provider{
		config: safeCfg, // Use the defaulted config
	}

	// Set up cleanup for partial initialization failures
	// This ensures we don't leak goroutines/connections if later init steps fail
	var initSuccess bool
	defer func() {
		if !initSuccess {
			p.cleanupPartialInit()
		}
	}()

	// Initialize trace provider if tracing is enabled
	traceEnabled := isProviderEnabled(safeCfg.Trace.Enabled)
	traceConfig := fmt.Sprintf("enabled=%v, endpoint=%s, protocol=%s, insecure=%v",
		traceEnabled, safeCfg.Trace.Endpoint, safeCfg.Trace.Protocol, safeCfg.Trace.Insecure)
	if err := initializeProvider("Trace", traceEnabled, traceConfig, func() error {
		return p.initTraceProvider(ctx)
	}); err != nil {
		return nil, err
	}

	// Initialize meter provider if metrics are enabled
	metricsEnabled := isProviderEnabled(safeCfg.Metrics.Enabled)
	metricsConfig := fmt.Sprintf("enabled=%v, endpoint=%s, protocol=%s",
		metricsEnabled, safeCfg.Metrics.Endpoint, safeCfg.Metrics.Protocol)
	if err := initializeProvider("Metrics", metricsEnabled, metricsConfig, func() error {
		return p.initMeterProvider(ctx)
	}); err != nil {
		return nil, err
	}

	// Initialize logger provider if logs are enabled
	logsEnabled := isProviderEnabled(safeCfg.Logs.Enabled)
	logsConfig := fmt.Sprintf("enabled=%v, endpoint=%s, protocol=%s",
		logsEnabled, safeCfg.Logs.Endpoint, safeCfg.Logs.Protocol)
	if err := initializeProvider("Logs", logsEnabled, logsConfig, func() error {
		return p.initLogProvider(ctx)
	}); err != nil {
		return nil, err
	}

	// Mark initialization as successful to skip cleanup
	initSuccess = true
	debugLogger.Println("Observability provider created successfully")
	return p, nil
}

// MustNewProvider creates a new observability provider and panics on error.
// This is useful for initialization where provider creation must succeed or fail fast.
func MustNewProvider(cfg *Config) Provider {
	p, err := NewProvider(cfg)
	if err != nil {
		panic(fmt.Errorf("failed to create observability provider: %w", err))
	}
	return p
}

// isProviderEnabled safely checks if a provider is enabled by handling nil pointer checks.
func isProviderEnabled(enabled *bool) bool {
	return enabled != nil && *enabled
}

// initializeProvider handles the common pattern of initializing a provider with logging.
// It logs the configuration, attempts initialization, and returns wrapped errors on failure.
func initializeProvider(
	name string,
	enabled bool,
	config string,
	initFunc func() error,
) error {
	debugLogger.Printf("%s configuration: %s", name, config)

	if !enabled {
		debugLogger.Printf("%s provider skipped (disabled)", name)
		return nil
	}

	debugLogger.Printf("Initializing %s provider...", name)
	if err := initFunc(); err != nil {
		debugLogger.Printf("Failed to initialize %s provider: %v", name, err)
		return fmt.Errorf("failed to initialize %s provider: %w", name, err)
	}

	debugLogger.Printf("%s provider initialized successfully", name)
	return nil
}

// RegisterGlobals publishes p as the process-wide OpenTelemetry tracer and meter provider,
// for each signal it enabled, and installs the W3C trace-context and baggage propagator.
// A no-op provider, or any Provider this package did not build, registers nothing.
func RegisterGlobals(prov Provider) {
	p, ok := prov.(*provider)
	if !ok {
		return
	}
	if p.tracerProvider != nil {
		debugLogger.Println("Setting global tracer provider")
		otel.SetTracerProvider(p.tracerProvider)
	}
	if p.meterProvider != nil {
		debugLogger.Println("Setting global meter provider")
		otel.SetMeterProvider(p.meterProvider)
	}
	// No otel.SetLoggerProvider: records emitted through a global LoggerProvider would bypass the logger's SensitiveDataFilter; the zerolog bridge gets the provider by injection.

	// Set global propagator for W3C trace context
	debugLogger.Println("Setting W3C trace context propagator")
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

// initTraceProvider initializes the OpenTelemetry trace provider.
func (p *provider) initTraceProvider(ctx context.Context) error {
	res, err := p.createResource(ctx)
	if err != nil {
		return fmt.Errorf(errCreateResourceFmt, err)
	}

	exporter, err := p.createTraceExporter(ctx)
	if err != nil {
		return fmt.Errorf("failed to create trace exporter: %w", err)
	}

	// Create batch span processor with configured options
	debugLogger.Printf("Creating BatchSpanProcessor with batch_timeout=%v, export_timeout=%v, queue_size=%d, batch_size=%d",
		p.config.Trace.Batch.Timeout, p.config.Trace.Export.Timeout, p.config.Trace.Max.Queue.Size, p.config.Trace.Max.Batch.Size)

	bsp := sdktrace.NewBatchSpanProcessor(
		exporter,
		sdktrace.WithBatchTimeout(p.config.Trace.Batch.Timeout),
		sdktrace.WithExportTimeout(p.config.Trace.Export.Timeout),
		sdktrace.WithMaxQueueSize(p.config.Trace.Max.Queue.Size),
		sdktrace.WithMaxExportBatchSize(p.config.Trace.Max.Batch.Size),
	)

	// Wrap with debug processor for visibility into span lifecycle
	processor := newDebugSpanProcessor(bsp)

	// Create tracer provider with sampler
	// Sample rate should always be set by ApplyDefaults, but use 1.0 as final fallback
	sampleRate := 1.0
	if p.config.Trace.Sample.Rate != nil {
		sampleRate = *p.config.Trace.Sample.Rate
	}
	// Remote-sampled parents are re-judged by the ratio so a caller's -01
	// cannot force recording (ADR-138).
	ratio := sdktrace.TraceIDRatioBased(sampleRate)
	sampler := sdktrace.ParentBased(ratio,
		sdktrace.WithRemoteParentSampled(ratio),
		sdktrace.WithRemoteParentNotSampled(sdktrace.NeverSample()),
		sdktrace.WithLocalParentSampled(sdktrace.AlwaysSample()),
		sdktrace.WithLocalParentNotSampled(sdktrace.NeverSample()),
	)
	debugLogger.Printf("Creating TracerProvider with parent-based sampler, root and remote-sampled rate=%.2f", sampleRate)

	p.tracerProvider = sdktrace.NewTracerProvider(
		append(FrameworkTracerProviderOptions(),
			sdktrace.WithResource(res),
			sdktrace.WithSpanProcessor(processor),
			sdktrace.WithSampler(sampler),
		)...,
	)

	return nil
}

// createResource creates an OpenTelemetry resource with service information.
// The provided ctx bounds resource detection (resource.New).
func (p *provider) createResource(ctx context.Context) (*resource.Resource, error) {
	// Use default resource and add our attributes without schema URL to avoid conflicts
	defaultRes := resource.Default()

	// Create our custom attributes
	customRes, err := resource.New(
		ctx,
		resource.WithAttributes(
			semconv.ServiceName(p.config.Service.Name),
			semconv.ServiceVersion(p.config.Service.Version),
			semconv.DeploymentEnvironmentNameKey.String(p.config.Environment),
		),
	)
	if err != nil {
		return nil, err
	}

	return resource.Merge(defaultRes, customRes)
}

// createTraceExporter creates a trace exporter based on the configured endpoint.
func (p *provider) createTraceExporter(ctx context.Context) (sdktrace.SpanExporter, error) {
	endpoint := p.config.Trace.Endpoint
	debugLogger.Printf("Creating trace exporter for endpoint: %s", endpoint)

	// Use stdout exporter for local development
	if endpoint == EndpointStdout {
		debugLogger.Println("Using stdout trace exporter (pretty print)")
		exporter, err := stdouttrace.New(
			stdouttrace.WithPrettyPrint(),
		)
		if err != nil {
			debugLogger.Printf("Failed to create stdout trace exporter: %v", err)
			return nil, err
		}
		return getTraceExporterWrapper()(exporter), nil
	}

	// Create OTLP exporter based on protocol
	protocol := p.config.Trace.Protocol
	debugLogger.Printf("Creating OTLP trace exporter: protocol=%s, endpoint=%s, insecure=%v",
		protocol, endpoint, p.config.Trace.Insecure)

	switch protocol {
	case ProtocolHTTP:
		exporter, err := p.createOTLPHTTPExporter(ctx)
		if err != nil {
			return nil, err
		}
		return getTraceExporterWrapper()(exporter), nil
	case ProtocolGRPC:
		exporter, err := p.createOTLPGRPCExporter(ctx)
		if err != nil {
			return nil, err
		}
		return getTraceExporterWrapper()(exporter), nil
	default:
		debugLogger.Printf("Invalid trace protocol: %s", protocol)
		return nil, fmt.Errorf("trace protocol '%s': %w", protocol, ErrInvalidProtocol)
	}
}

// otlpGRPCSecurePlaceholder goes to WithEndpointURL ahead of the real WithEndpoint:
// it is the only option that marks the transport secure explicitly, so no
// OTEL_EXPORTER_OTLP_*INSECURE or http:// endpoint variable can win.
const otlpGRPCSecurePlaceholder = "https://localhost"

// parseOTLPHTTPEndpoint parses an OTLP/HTTP endpoint and reports whether it splits
// cleanly into the host and the exact path an exporter can send.
func parseOTLPHTTPEndpoint(endpoint string) (*url.URL, bool) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return nil, false
	}
	return u, true
}

// otlpHTTPEndpointURL builds the URL an OTLP/HTTP exporter is given from the
// endpoint's parsed parts: the scheme comes from the insecure key and the path is
// always explicit (defaultPath for none or "/"), so no OTEL_* variable can change
// either.
func otlpHTTPEndpointURL(endpoint string, useInsecure bool, defaultPath string) (string, error) {
	u, ok := parseOTLPHTTPEndpoint(endpoint)
	if !ok {
		return "", ErrInvalidEndpointFormat
	}
	urlPath := u.Path
	if urlPath == "" || urlPath == "/" {
		urlPath = defaultPath
	}
	scheme := "https"
	if useInsecure {
		scheme = "http"
	}
	return (&url.URL{Scheme: scheme, Host: u.Host, Path: urlPath}).String(), nil
}

// createOTLPHTTPExporter creates an OTLP HTTP trace exporter.
func (p *provider) createOTLPHTTPExporter(ctx context.Context) (sdktrace.SpanExporter, error) {
	debugLogger.Printf("Creating OTLP HTTP trace exporter: endpoint=%s, insecure=%v, compression=%s, headers_count=%d",
		p.config.Trace.Endpoint, p.config.Trace.Insecure, p.config.Trace.Compression, len(p.config.Trace.Headers))

	endpointURL, err := otlpHTTPEndpointURL(p.config.Trace.Endpoint, p.config.Trace.Insecure, "/v1/traces")
	if err != nil {
		return nil, err
	}
	opts := []otlptracehttp.Option{
		otlptracehttp.WithEndpointURL(endpointURL),
		otlptracehttp.WithEncoding(otlptracehttp.EncodingProtobuf),
		otlptracehttp.WithHTTPClient(newOTLPHTTPClient(otlpTracesTransport, otlpEnvTLSConfig("TRACES"), p.config.Trace.Export.Attempt.Timeout)),
	}

	// Configure compression
	if p.config.Trace.Compression == CompressionGzip {
		opts = append(opts, otlptracehttp.WithCompression(otlptracehttp.GzipCompression))
		debugLogger.Println("Enabled gzip compression for trace export")
	} else {
		opts = append(opts, otlptracehttp.WithCompression(otlptracehttp.NoCompression))
	}

	// Add custom headers (e.g., for authentication)
	if len(p.config.Trace.Headers) > 0 {
		opts = append(opts, otlptracehttp.WithHeaders(p.config.Trace.Headers))
	}

	exporter, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		debugLogger.Printf("Failed to create OTLP HTTP trace exporter: %v", err)
		return nil, err
	}

	debugLogger.Println("OTLP HTTP trace exporter created successfully")
	return exporter, nil
}

// createOTLPGRPCExporter creates an OTLP gRPC trace exporter.
func (p *provider) createOTLPGRPCExporter(ctx context.Context) (sdktrace.SpanExporter, error) {
	debugLogger.Printf("Creating OTLP gRPC trace exporter: endpoint=%s, insecure=%v, compression=%s, headers_count=%d",
		p.config.Trace.Endpoint, p.config.Trace.Insecure, p.config.Trace.Compression, len(p.config.Trace.Headers))

	opts := []otlptracegrpc.Option{otlptracegrpc.WithTimeout(p.config.Trace.Export.Timeout)}

	// Configure compression
	if p.config.Trace.Compression == CompressionGzip {
		opts = append(opts, otlptracegrpc.WithCompressor("gzip"))
		debugLogger.Println("Enabled gzip compression for trace export")
	}

	// Configure TLS/insecure connection
	if p.config.Trace.Insecure {
		opts = append(opts, otlptracegrpc.WithTLSCredentials(insecure.NewCredentials()))
		debugLogger.Println("Using insecure gRPC credentials (no TLS)")
	} else {
		opts = append(opts, otlptracegrpc.WithEndpointURL(otlpGRPCSecurePlaceholder))
	}

	// Add custom headers (e.g., for authentication)
	if len(p.config.Trace.Headers) > 0 {
		opts = append(opts, otlptracegrpc.WithHeaders(p.config.Trace.Headers))
		debugLogger.Printf("Added %d custom headers to gRPC exporter", len(p.config.Trace.Headers))
	}

	opts = append(opts, otlptracegrpc.WithEndpoint(p.config.Trace.Endpoint))

	exporter, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		debugLogger.Printf("Failed to create OTLP gRPC trace exporter: %v", err)
		return nil, err
	}

	debugLogger.Println("OTLP gRPC trace exporter created successfully")
	return exporter, nil
}

// TracerProvider returns the configured trace provider.
func (p *provider) TracerProvider() trace.TracerProvider {
	if p.tracerProvider == nil {
		return noop.NewTracerProvider()
	}
	return p.tracerProvider
}

// MeterProvider returns the configured meter provider.
func (p *provider) MeterProvider() metric.MeterProvider {
	if p.meterProvider == nil {
		return metricnoop.NewMeterProvider()
	}
	return p.meterProvider
}

// LoggerProvider returns the configured logger provider.
// Returns nil if logging is disabled (caller should check for nil).
func (p *provider) LoggerProvider() *sdklog.LoggerProvider {
	return p.loggerProvider
}

// ShouldDisableStdout returns true if stdout should be disabled when OTLP is enabled.
// This implements the logger.OTelProvider interface to provide configuration access
// without exposing the entire Config struct publicly.
func (p *provider) ShouldDisableStdout() bool {
	return p.config.Logs.DisableStdout
}

// Shutdown flushes and shuts down the trace, meter and logger providers
// concurrently, so a signal whose exporter holds its context until it ends cannot
// cost the others their final export. Each gets ctx bounded by shutdown.timeout:
// ctx can shorten the bound, never lengthen it.
//
// Only the first call shuts the signals down. It first cancels every ForceFlush
// in flight, which the SDK would otherwise wait for (see ForceFlush); telemetry
// still queued is exported by the signals' own final drain.
// A later call waits for it, within its own bound, and returns the first call's
// result once that call has finished, even on an ended context; otherwise an
// error wrapping its own context's error.
func (p *provider) Shutdown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, p.shutdownTimeout())
	defer cancel()

	p.mu.Lock()
	done := p.shutdownDone
	first := done == nil
	if first {
		done = make(chan struct{})
		p.shutdownDone = done
		for _, cancelFlush := range p.flushes {
			cancelFlush(errFlushSuperseded)
		}
	}
	p.mu.Unlock()

	if !first {
		select {
		case <-done:
		case <-ctx.Done():
			// A finished shutdown wins over an ended ctx: with both ready, select picks at random.
			select {
			case <-done:
			default:
				return fmt.Errorf("waiting for the shutdown in progress: %w", ctx.Err())
			}
		}
		return p.shutdownErr
	}

	defer close(done)
	// A panic below leaves this in place for the callers waiting on done.
	p.shutdownErr = errShutdownIncomplete
	p.shutdownErr = runConcurrently(ctx, "shutdown", p.signals(), signalProvider.Shutdown)
	return p.shutdownErr
}

// errShutdownIncomplete is what later Shutdown callers get when the first call panicked.
var errShutdownIncomplete = errors.New("observability: shutdown did not complete")

// shutdownTimeout is the configured shutdown bound, or its default when unset.
func (p *provider) shutdownTimeout() time.Duration {
	if p.config.Shutdown.Timeout > 0 {
		return p.config.Shutdown.Timeout
	}
	return defaultProviderShutdownTimeout
}

// ForceFlush exports pending telemetry from the trace, meter and logger
// providers concurrently, each with ctx. Flushes run concurrently with each
// other: the lock is held only to admit and release one. The first Shutdown
// supersedes every flush: one in flight is canceled, and the batch it was
// exporting can be lost; one that starts once Shutdown has begun reaches no
// signal and returns at once. Either returns an error matching
// context.Canceled, even while ctx is alive, and so does a flush that Shutdown
// cancels after its signals have returned but before it has returned itself.
func (p *provider) ForceFlush(ctx context.Context) (err error) {
	flushCtx, release, err := p.admitFlush(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if release() {
			err = errors.Join(errFlushSuperseded, err)
		}
	}()
	return runConcurrently(flushCtx, "flush", p.signals(), signalProvider.ForceFlush)
}

// errFlushSuperseded is the cause Shutdown cancels a flush in flight with, and
// what a flush that starts once Shutdown has begun returns.
var errFlushSuperseded = fmt.Errorf("observability: flush superseded by shutdown: %w", context.Canceled)

// admitFlush registers a flush that the first Shutdown can cancel, or refuses it
// once Shutdown has begun. release unregisters the flush and ends its context; it
// reports whether Shutdown canceled the flush first, read in the same hold as the
// unregistering, so a cancel cannot land after the answer.
func (p *provider) admitFlush(ctx context.Context) (flushCtx context.Context, release func() (superseded bool), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shutdownDone != nil {
		return nil, nil, errFlushSuperseded
	}
	if p.flushes == nil {
		p.flushes = make(map[context.Context]context.CancelCauseFunc)
	}
	flushCtx, cancel := context.WithCancelCause(ctx)
	p.flushes[flushCtx] = cancel
	return flushCtx, func() bool {
		p.mu.Lock()
		delete(p.flushes, flushCtx)
		superseded := errors.Is(context.Cause(flushCtx), errFlushSuperseded)
		p.mu.Unlock()
		cancel(nil)
		return superseded
	}, nil
}

// signalProvider is the lifecycle surface the three SDK providers share.
type signalProvider interface {
	ForceFlush(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

type namedSignal struct {
	name     string
	provider signalProvider
}

// signals lists the configured providers in the order their errors are reported.
func (p *provider) signals() []namedSignal {
	signals := make([]namedSignal, 0, 3)
	if p.tracerProvider != nil {
		signals = append(signals, namedSignal{name: "trace", provider: p.tracerProvider})
	}
	if p.meterProvider != nil {
		signals = append(signals, namedSignal{name: "meter", provider: p.meterProvider})
	}
	if p.loggerProvider != nil {
		signals = append(signals, namedSignal{name: "logger", provider: p.loggerProvider})
	}
	return signals
}

// signalResult is one signal's outcome in runConcurrently.
type signalResult struct {
	err      error
	panicked bool
	value    any
}

// runConcurrently calls call on every signal in its own goroutine, all with ctx,
// and returns once every call has. Errors are joined in signal order, whatever
// order the calls finish in. A call that exits without returning is reported as
// an error. A call's panic is re-raised on the caller once every call has
// returned; errors from the other signals are then dropped.
func runConcurrently(ctx context.Context, verb string, signals []namedSignal, call func(signalProvider, context.Context) error) error {
	results := make([]signalResult, len(signals))
	var wg sync.WaitGroup
	for i, s := range signals {
		wg.Go(func() { callSignal(ctx, verb, s, call, &results[i]) })
	}
	wg.Wait()

	errs := make([]error, len(results))
	for i, r := range results {
		if r.panicked {
			panic(r.value)
		}
		errs[i] = r.err
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%s errors: %w", verb, err)
	}
	return nil
}

// callSignal records call's outcome in res. A panic is recovered and its stack
// written to stderr at once, under a header naming the panic's type, so it is
// on record even when another signal never returns; a runtime.Goexit becomes an
// error.
func callSignal(ctx context.Context, verb string, s namedSignal, call func(signalProvider, context.Context) error, res *signalResult) {
	completed := false
	defer func() {
		if completed {
			return
		}
		if r := recover(); r != nil {
			res.panicked, res.value = true, r
			header := fmt.Sprintf("observability: %s %s provider panicked (type: %T); stack of the panicking goroutine:\n",
				verb, s.name, r)
			_, _ = os.Stderr.Write(append([]byte(header), rtdebug.Stack()...))
			return
		}
		res.err = fmt.Errorf("failed to %s %s provider: call exited without returning", verb, s.name)
	}()
	if err := call(s.provider, ctx); err != nil {
		res.err = fmt.Errorf("failed to %s %s provider: %w", verb, s.name, err)
	}
	completed = true
}

// cleanupPartialInit safely shuts down any partially initialized providers.
// Called when provider initialization fails mid-way to prevent resource leaks.
// Uses a background context with timeout to ensure cleanup completes even if the
// initialization context was canceled.
func (p *provider) cleanupPartialInit() {
	debugLogger.Println("Cleaning up partially initialized providers due to init error")

	// Use background context with timeout for cleanup (don't inherit canceled context)
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	if err := p.Shutdown(ctx); err != nil {
		// Log cleanup errors but don't fail - we're already handling an error
		debugLogger.Printf("Cleanup errors (non-fatal): %v", err)
	} else {
		debugLogger.Println("Partial initialization cleanup completed successfully")
	}
}

// formatSampleRate formats a sample rate pointer for logging.
// Returns a user-friendly string representation.
func formatSampleRate(rate *float64) string {
	if rate == nil {
		return "nil (will use default)"
	}
	return fmt.Sprintf("%.2f", *rate)
}

// warnIfZeroSampleRate logs a warning if the sample rate is explicitly set to 0.0.
// This helps users understand why no spans are being recorded.
func warnIfZeroSampleRate(cfg *Config) {
	if cfg.Enabled && cfg.Trace.Enabled != nil && *cfg.Trace.Enabled {
		if cfg.Trace.Sample.Rate != nil && *cfg.Trace.Sample.Rate == 0.0 {
			debugLogger.Println("WARNING: Trace sample rate is explicitly set to 0.0")
			debugLogger.Println("         Root spans and spans under a remote parent are all dropped; only a sampled")
			debugLogger.Println("         local parent from another TracerProvider can still keep its children")
			debugLogger.Println("         If this is unintentional, remove 'trace.sample.rate: 0.0' from your config")
		}
	}
}

// FrameworkTracerProviderOptions returns the provider policy every GoBricks
// TracerProvider carries, separated from the instance-specific resource,
// processor and sampler so a test can assert the policy without rebuilding the
// exporter stack. Exported so a consumer building its own TracerProvider for a
// test reproduces production behavior rather than the SDK default — without it
// a test asserting "no panic value reaches a span" passes or fails for reasons
// unrelated to the code under test.
//
// SECURITY: WithoutPanicRecording stops the SDK disclosing a panic VALUE
// (ADR-081). The SDK's span.End() calls recover() itself and stamps
// semconv.ExceptionMessage(fmt.Sprint(recovered)) before re-raising, so any
// `defer span.End()` that unwinds with a live panic ships a consumer-chosen
// value to the tracing backend — off-platform, and past every first-party
// guard. Four of the framework's six such sites have no recover() of their
// own, so no call-site convention reaches them; only this option does. The
// cost is accepted deliberately: an unwinding panic no longer produces an
// exception event at all, and a panic's diagnostic worth is its type and its
// stack, both of which the framework's own reporting retains.
func FrameworkTracerProviderOptions() []sdktrace.TracerProviderOption {
	return []sdktrace.TracerProviderOption{
		sdktrace.WithoutPanicRecording(),
	}
}
