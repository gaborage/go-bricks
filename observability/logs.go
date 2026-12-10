package observability

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	"google.golang.org/grpc/credentials/insecure"
)

// maxLogRecordAttributes mirrors logger's record attribute cap; observability
// does not import logger, so the two constants are pinned equal by a test.
const maxLogRecordAttributes = 128

// logInitHook allows tests to inject failures after exporter creation but before provider setup.
var logInitHook func() error

// loggerProviderOptions is the one option list every LoggerProvider this package builds carries.
// The explicit attribute count limit outranks OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT, so the SDK
// never truncates below the bridge's own cap.
func loggerProviderOptions(res *resource.Resource, processor sdklog.Processor) []sdklog.LoggerProviderOption {
	return []sdklog.LoggerProviderOption{
		sdklog.WithResource(res),
		sdklog.WithProcessor(processor),
		sdklog.WithAttributeCountLimit(maxLogRecordAttributes),
	}
}

// initLogProvider initializes the OpenTelemetry logger provider with dual-mode logging.
func (p *provider) initLogProvider(ctx context.Context) error {
	// Create resource with service information (reuse from trace provider)
	res, err := p.createResource(ctx)
	if err != nil {
		return fmt.Errorf(errCreateResourceFmt, err)
	}

	exporter, err := p.createLogExporter(ctx)
	if err != nil {
		return fmt.Errorf("failed to create log exporter: %w", err)
	}

	// Create dual-mode processor (action logs + trace logs). Identity rides the
	// resource attached to the provider below; the processors only add log.type.
	processor := p.createDualModeProcessor(exporter)

	if logInitHook != nil {
		if hookErr := logInitHook(); hookErr != nil {
			return hookErr
		}
	}

	p.loggerProvider = sdklog.NewLoggerProvider(loggerProviderOptions(res, processor)...)

	return nil
}

// createLogExporter creates a log exporter based on the configured endpoint.
func (p *provider) createLogExporter(ctx context.Context) (sdklog.Exporter, error) {
	endpoint := p.config.Logs.Endpoint
	debugLogger.Printf("Creating log exporter for endpoint: %s", endpoint)

	// Use stdout exporter for local development
	if endpoint == EndpointStdout {
		debugLogger.Println("Using stdout log exporter (pretty print)")
		exporter, err := stdoutlog.New(
			stdoutlog.WithPrettyPrint(),
		)
		if err != nil {
			debugLogger.Printf("Failed to create stdout log exporter: %v", err)
			return nil, err
		}
		return exporter, nil
	}

	// Create OTLP exporter based on protocol
	protocol := p.config.Logs.Protocol
	debugLogger.Printf("Creating OTLP log exporter: protocol=%s, endpoint=%s, insecure=%v",
		protocol, endpoint, p.config.Logs.Insecure != nil && *p.config.Logs.Insecure)

	switch protocol {
	case ProtocolHTTP:
		return p.createOTLPHTTPLogExporter(ctx)
	case ProtocolGRPC:
		return p.createOTLPGRPCLogExporter(ctx)
	default:
		debugLogger.Printf("Invalid log protocol: %s", protocol)
		return nil, fmt.Errorf("log protocol '%s': %w", protocol, ErrInvalidProtocol)
	}
}

// createOTLPHTTPLogExporter creates an OTLP HTTP log exporter.
func (p *provider) createOTLPHTTPLogExporter(ctx context.Context) (sdklog.Exporter, error) {
	useInsecure := false
	if p.config.Logs.Insecure != nil {
		useInsecure = *p.config.Logs.Insecure
	}

	debugLogger.Printf("Creating OTLP HTTP log exporter: endpoint=%s, insecure=%v, compression=%s, headers_count=%d",
		p.config.Logs.Endpoint, useInsecure, p.config.Logs.Compression, len(p.config.Logs.Headers))

	endpointURL, err := otlpHTTPEndpointURL(p.config.Logs.Endpoint, useInsecure, "/v1/logs")
	if err != nil {
		return nil, err
	}
	opts := []otlploghttp.Option{
		otlploghttp.WithEndpointURL(endpointURL),
		otlploghttp.WithHTTPClient(newOTLPHTTPClient(otlpLogsTransport, otlpLogsEnvTLSConfig(), p.config.Logs.Export.Attempt.Timeout)),
	}

	// Configure compression
	if p.config.Logs.Compression == CompressionGzip {
		opts = append(opts, otlploghttp.WithCompression(otlploghttp.GzipCompression))
		debugLogger.Println("Enabled gzip compression for log export")
	} else {
		opts = append(opts, otlploghttp.WithCompression(otlploghttp.NoCompression))
	}

	// Add custom headers (e.g., for authentication)
	if len(p.config.Logs.Headers) > 0 {
		opts = append(opts, otlploghttp.WithHeaders(p.config.Logs.Headers))
	}

	exporter, err := otlploghttp.New(ctx, opts...)
	if err != nil {
		debugLogger.Printf("Failed to create OTLP HTTP log exporter: %v", err)
		return nil, err
	}

	debugLogger.Println("OTLP HTTP log exporter created successfully")
	return exporter, nil
}

// createOTLPGRPCLogExporter creates an OTLP gRPC log exporter.
func (p *provider) createOTLPGRPCLogExporter(ctx context.Context) (sdklog.Exporter, error) {
	useInsecure := false
	if p.config.Logs.Insecure != nil {
		useInsecure = *p.config.Logs.Insecure
	}

	debugLogger.Printf("Creating OTLP gRPC log exporter: endpoint=%s, insecure=%v, compression=%s, headers_count=%d",
		p.config.Logs.Endpoint, useInsecure, p.config.Logs.Compression, len(p.config.Logs.Headers))

	opts := []otlploggrpc.Option{otlploggrpc.WithTimeout(p.config.Logs.Export.Timeout)}

	// Configure compression
	if p.config.Logs.Compression == CompressionGzip {
		opts = append(opts, otlploggrpc.WithCompressor("gzip"))
		debugLogger.Println("Enabled gzip compression for log export")
	}

	// Configure TLS/insecure connection
	if useInsecure {
		opts = append(opts, otlploggrpc.WithTLSCredentials(insecure.NewCredentials()))
		debugLogger.Println("Using insecure gRPC credentials for logs (no TLS)")
	} else {
		opts = append(opts, otlploggrpc.WithEndpointURL(otlpGRPCSecurePlaceholder))
	}

	// Add custom headers (e.g., for authentication)
	if len(p.config.Logs.Headers) > 0 {
		opts = append(opts, otlploggrpc.WithHeaders(p.config.Logs.Headers))
		debugLogger.Printf("Added %d custom headers to logs gRPC exporter", len(p.config.Logs.Headers))
	}

	opts = append(opts, otlploggrpc.WithEndpoint(p.config.Logs.Endpoint))

	exporter, err := otlploggrpc.New(ctx, opts...)
	if err != nil {
		debugLogger.Printf("Failed to create OTLP gRPC log exporter: %v", err)
		return nil, err
	}

	debugLogger.Println("OTLP gRPC log exporter created successfully")
	return exporter, nil
}

// createDualModeProcessor creates a dual-mode log processor with separate processors for action and trace logs.
func (p *provider) createDualModeProcessor(baseExporter sdklog.Exporter) sdklog.Processor {
	debugLogger.Println("Creating dual-mode log processor (action logs + trace logs)")

	// Both batch processors hold the base exporter; it stops when the second one shuts down.
	holders := new(atomic.Int32)
	holders.Store(2)
	shared := sharedLogExporter{Exporter: baseExporter, holders: holders}

	// Create batch processor for action logs (100% sampling, all severities)
	actionProcessor := p.createBatchProcessor(shared, logTypeAction)

	// Create batch processor for trace logs (WARN+ always, INFO/DEBUG sampled)
	traceProcessor := p.createBatchProcessor(shared, logTypeTrace)

	// Get sampling rate for INFO/DEBUG trace logs (default 0.0 = drop all)
	samplingRate := 0.0
	if p.config.Logs.SamplingRate != nil {
		samplingRate = *p.config.Logs.SamplingRate
	}

	debugLogger.Printf("Dual-mode log processor created successfully (sampling_rate=%.2f)", samplingRate)
	return NewDualModeLogProcessor(actionProcessor, traceProcessor, samplingRate)
}

// sharedLogExporter hands one exporter to several holders. Its copies share holders, the
// count of holders that have not shut down yet.
type sharedLogExporter struct {
	sdklog.Exporter
	holders *atomic.Int32
}

// Shutdown shuts the wrapped exporter down when the last holder calls it, and is a no-op for
// every other holder. The batch processor calls it after its own drain export.
func (e sharedLogExporter) Shutdown(ctx context.Context) error {
	if e.holders.Add(-1) != 0 {
		return nil
	}
	return e.Exporter.Shutdown(ctx)
}

// createBatchProcessor creates a batch processor that stamps its own log.type on records.
func (p *provider) createBatchProcessor(baseExporter sdklog.Exporter, logType string) sdklog.Processor {
	// Wrap exporter with the processor-specific attribute this provider's single resource cannot carry
	enrichedExporter := newProcessorAttributeExporter(baseExporter, attribute.String(logTypeKey, logType))

	// Create batch processor with configured options
	debugLogger.Printf("Creating BatchProcessor for %s logs: timeout=%v, queue_size=%d, batch_size=%d",
		logType, p.config.Logs.Batch.Timeout, p.config.Logs.Max.Queue.Size, p.config.Logs.Max.Batch.Size)

	return sdklog.NewBatchProcessor(
		enrichedExporter,
		sdklog.WithExportTimeout(p.config.Logs.Export.Timeout),
		sdklog.WithExportInterval(p.config.Logs.Batch.Timeout),
		sdklog.WithMaxQueueSize(p.config.Logs.Max.Queue.Size),
		sdklog.WithExportMaxBatchSize(p.config.Logs.Max.Batch.Size),
	)
}
