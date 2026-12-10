package observability

import "errors"

// ErrNilConfig is returned when Validate is called on a nil Config pointer.
var ErrNilConfig = errors.New("observability: config is nil")

// ErrMissingServiceName is returned when observability is enabled but no service name is configured.
var ErrMissingServiceName = errors.New("observability: service name is required when observability is enabled")

// ErrInvalidSampleRate is returned when the trace sample rate is outside the valid range [0.0, 1.0].
var ErrInvalidSampleRate = errors.New("observability: trace sample rate must be between 0.0 and 1.0")

// ErrAlreadyInitialized is reserved for a future re-initialization guard; no code path currently returns it.
var ErrAlreadyInitialized = errors.New("observability: provider already initialized")

// ErrNotInitialized is reserved for future uninitialized-provider handling; no code path currently returns it.
var ErrNotInitialized = errors.New("observability: provider not initialized")

// ErrInvalidProtocol is returned when the protocol (trace or metrics) is not "http" or "grpc".
var ErrInvalidProtocol = errors.New("observability: protocol must be either 'http' or 'grpc'")

// ErrInvalidLogSamplingRate is returned when the log sampling rate is outside the valid range [0.0, 1.0].
var ErrInvalidLogSamplingRate = errors.New("observability: log sampling rate must be between 0.0 and 1.0")

// ErrInvalidEndpointFormat is returned when the endpoint format doesn't match the protocol.
// gRPC endpoints must NOT include http:// or https:// scheme (use "host:port" format).
// HTTP endpoints MUST include http:// or https:// scheme.
var ErrInvalidEndpointFormat = errors.New("observability: invalid endpoint format for protocol")

// ErrInvalidCompression is returned when the compression value is not "gzip" or "none".
var ErrInvalidCompression = errors.New("observability: compression must be either 'gzip' or 'none'")

// ErrInvalidTemporality is returned when the temporality value is not "delta" or "cumulative".
var ErrInvalidTemporality = errors.New("observability: temporality must be either 'delta' or 'cumulative'")

// ErrInvalidHistogramAggregation is returned when the histogram aggregation is not "exponential" or "explicit".
var ErrInvalidHistogramAggregation = errors.New("observability: histogram aggregation must be either 'exponential' or 'explicit'")

// ErrInvalidMetricsMaxBatchSize is returned when metrics.max.batch.size is negative.
var ErrInvalidMetricsMaxBatchSize = errors.New("observability: metrics max batch size must not be negative")

// ErrInvalidMetricsCardinalityLimit is returned when metrics.cardinalitylimit is set to zero or less.
var ErrInvalidMetricsCardinalityLimit = errors.New("observability: metrics cardinality limit must be positive")

// ErrInvalidExportAttemptTimeout is returned when an enabled OTLP/HTTP signal's export.attempt.timeout is negative.
var ErrInvalidExportAttemptTimeout = errors.New("observability: export attempt timeout must not be negative")

// ErrInvalidExportTimeout is returned when an enabled signal's export.timeout is negative.
var ErrInvalidExportTimeout = errors.New("observability: export timeout must not be negative")

// ErrInvalidBatchTimeout is returned when an enabled trace or logs signal's batch.timeout is negative.
var ErrInvalidBatchTimeout = errors.New("observability: batch timeout must not be negative")

// ErrInvalidMetricsInterval is returned when an enabled metrics signal's metrics.interval is negative.
var ErrInvalidMetricsInterval = errors.New("observability: interval must not be negative")

// ErrInvalidShutdownTimeout is returned when shutdown.timeout is negative.
var ErrInvalidShutdownTimeout = errors.New("observability: shutdown timeout must not be negative")

// errCreateResourceFmt is the format string for resource creation errors.
// Used across provider.go, metrics.go, and logs.go for consistent error messages.
const errCreateResourceFmt = "failed to create resource: %w"
