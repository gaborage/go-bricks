# Observability Package

The observability package provides production-ready distributed tracing using OpenTelemetry with support for multiple exporters including OTLP (HTTP/gRPC) and stdout.

## Features

- **Flexible Exporters**: stdout for development, OTLP for production
- **Protocol Support**: Both OTLP/HTTP and OTLP/gRPC protocols
- **Parent-Based Sampling**: Sample root and remote-sampled traces at a configurable rate (0.0 - 1.0); an upstream not-sampled decision is honored
- **Custom Headers**: Support for authentication tokens and custom headers
- **Independent Pipelines**: Configure tracing and metrics with separate transports and credentials
- **Resource Attributes**: Automatic service name, version, and environment tagging
- **Graceful Shutdown**: Proper flushing of pending telemetry data
- **No-op Mode**: Zero overhead when observability is disabled

## Quick Start

### Development with stdout Exporter

```yaml
# config.yaml
observability:
  enabled: true
  service:
    name: "my-service"
    version: "1.0.0"
  environment: "development"
  trace:
    enabled: true
    endpoint: "stdout"
    sample:
      rate: 1.0
```

```go
package main

import (
    "context"
    "log"
    "time"

    "github.com/gaborage/go-bricks/config"
    "github.com/gaborage/go-bricks/observability"
)

func main() {
    // Load configuration
    cfg, err := config.Load()
    if err != nil {
        log.Fatalf("Failed to load config: %v", err)
    }
    var obsCfg observability.Config
    if err := cfg.Unmarshal("observability", &obsCfg); err != nil {
        panic(err)
    }

    // Initialize observability provider
    provider, err := observability.NewProvider(&obsCfg)
    if err != nil {
        panic(err)
    }
    defer observability.MustShutdown(provider, 5*time.Second)

    // Create tracer
    tracer := provider.TracerProvider().Tracer("my-service")

    // Create span
    ctx, span := tracer.Start(context.Background(), "operation")
    defer span.End()

    // Your business logic here
}
```

## Production Configuration

> **Note:** The `${VAR}` placeholders in the header values below (e.g. `${OTEL_API_KEY}`) are illustrative only — go-bricks does not perform shell-style variable expansion inside YAML string values. Resolve them with external templating (envsubst, Helm, Kustomize, etc.) before the file reaches go-bricks, or set the header directly via the equivalent environment variable override (e.g. `OBSERVABILITY_TRACE_HEADERS_AUTHORIZATION`) and omit the header from the YAML file.

### OTLP HTTP Exporter

OTLP/HTTP is recommended for production environments with HTTP-based observability backends like Grafana Cloud, Honeycomb, or self-hosted collectors.

```yaml
# config.production.yaml
observability:
  enabled: true
  service:
    name: "my-service"
    version: "1.2.3"
  environment: "production"
  trace:
    enabled: true
    endpoint: "https://otel-collector.monitoring.svc.cluster.local:4318"
    protocol: "http"
    insecure: false  # Use TLS in production
    headers:
      Authorization: "Bearer ${OTEL_API_KEY}"
    sample:
      rate: 0.1  # Sample 10% of root and remote-sampled traces
    batch:
      timeout: "5s"
    export:
      timeout: "30s"
    max:
      queue:
        size: 2048
      batch:
        size: 512
```

**Environment variables:**

```bash
export OTEL_API_KEY="your-api-key-here"
```

### OTLP gRPC Exporter

OTLP/gRPC provides better performance and is ideal for high-throughput services.

```yaml
# config.production.yaml
observability:
  enabled: true
  service:
    name: "my-service"
    version: "1.2.3"
  environment: "production"
  trace:
    enabled: true
    endpoint: "otel-collector.monitoring.svc.cluster.local:4317"
    protocol: "grpc"
    insecure: false  # Use TLS in production
    headers:
      x-api-key: "${OTEL_API_KEY}"
    sample:
      rate: 0.25  # Sample 25% of root and remote-sampled traces
```

### Cloud Provider Examples

#### DataDog (traces via agent, metrics direct ingest)

```yaml
observability:
  trace:
    endpoint: "localhost:4317"
    protocol: "grpc"
    insecure: true           # OTLP gRPC to the local Datadog agent
  metrics:
    enabled: true
    endpoint: "https://api.datadoghq.com"
    protocol: "http"
    insecure: false
    headers:
      DD-API-KEY: "${DATADOG_API_KEY}"
```

#### Grafana Cloud

```yaml
observability:
  trace:
    endpoint: "otlp-gateway-prod-us-central-0.grafana.net:443"
    protocol: "grpc"
    insecure: false
    headers:
      authorization: "Basic ${GRAFANA_CLOUD_TOKEN}"
```

#### Honeycomb

```yaml
observability:
  trace:
    endpoint: "api.honeycomb.io:443"
    protocol: "grpc"
    insecure: false
    headers:
      x-honeycomb-team: "${HONEYCOMB_API_KEY}"
```

#### Jaeger (self-hosted)

```yaml
observability:
  trace:
    endpoint: "http://jaeger-collector:4318"
    protocol: "http"
    insecure: true  # Or false with TLS
```

## Configuration Reference

### Top-Level Configuration

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `enabled` | bool | `false` | Enable/disable observability (no-op when false) |
| `service.name` | string | (required) | Service name for trace identification |
| `service.version` | string | `"unknown"` | Service version for filtering/grouping |
| `environment` | string | `"development"` | Deployment environment (production, staging, etc.) |

### Trace Configuration

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `trace.enabled` | bool | `true` | Enable/disable tracing |
| `trace.endpoint` | string | `"stdout"` | Endpoint for trace export: `stdout`, `http(s)://host:port[/path]` (HTTP) or `host:port` (gRPC). An HTTP path is used exactly; none, or `/`, sends to `/v1/traces` |
| `trace.protocol` | string | `"http"` | OTLP protocol: "http" or "grpc" |
| `trace.insecure` | bool | `false` | Use insecure connection (no TLS). Decides TLS alone: the endpoint scheme and `OTEL_EXPORTER_OTLP_*` endpoint/insecure variables never change it |
| `trace.headers` | map[string]string | - | Custom headers for authentication |
| `trace.sample.rate` | float64 | `1.0` | Sampling rate for root spans and sampled remote parents (0.0 = none, 1.0 = all); a not-sampled remote parent always drops the span (ADR-138) |
| `trace.batch.timeout` | duration | `500ms (development/stdout) / 5s (production)` | Time to wait before sending batch |
| `trace.export.timeout` | duration | `10s (development/stdout) / 60s (production)` | Maximum time for one span export by the batch processor, so on OTLP/HTTP for every attempt and retry of it; the gRPC exporter also takes it as its own export deadline, over `OTEL_EXPORTER_OTLP_TIMEOUT`/`OTEL_EXPORTER_OTLP_TRACES_TIMEOUT`. Negative values fail validation when the signal is enabled |
| `trace.export.attempt.timeout` | duration | `10s` | OTLP/HTTP only: each request's client timeout; a request whose round trip times out is retried until `trace.export.timeout` ends the export (ADR-180 covers flush and shutdown), which needs `trace.export.timeout` above this key (the equal 10s development defaults leave no room); a timeout during the response-body read is not retried, and the exporter's one-minute retry budget only abandons a retry whose backoff would cross it. A refused or reset connection is retried too, where v0.74.0 failed it at once. `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_TRACES_TIMEOUT` do not reach the HTTP exporter; the gRPC exporter ignores the key. Negative values fail validation when the signal is enabled |
| `trace.max.queue.size` | int | `2048` | Maximum buffered spans |
| `trace.max.batch.size` | int | `512` | Maximum spans per batch |

### Metrics Configuration

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `metrics.enabled` | bool | `true` | Enable/disable metrics |
| `metrics.endpoint` | string | `"stdout"` | Endpoint for metric export: `stdout`, `http(s)://host:port[/path]` (HTTP) or `host:port` (gRPC). An HTTP path is used exactly; none, or `/`, sends to `/v1/metrics` |
| `metrics.protocol` | string | Fallback to `trace.protocol` or `"http"` | OTLP protocol for metrics transport |
| `metrics.insecure` | bool | Fallback to `trace.insecure` | Use insecure connection (no TLS); decides TLS alone, like `trace.insecure` |
| `metrics.headers` | map[string]string | Fallback to `trace.headers` | Custom headers for metrics authentication |
| `metrics.interval` | duration | `10s` | Metric export interval |
| `metrics.export.timeout` | duration | `10s (development/stdout) / 60s (production)` | Maximum time for one collect-and-export (each batch when exports are capped) during periodic export and `ForceFlush`, so on OTLP/HTTP for every attempt and retry of it; the gRPC exporter also takes it as its own export deadline, `Shutdown` included, over `OTEL_EXPORTER_OTLP_TIMEOUT`/`OTEL_EXPORTER_OTLP_METRICS_TIMEOUT`. Negative values fail validation when the signal is enabled |
| `metrics.export.attempt.timeout` | duration | `10s` | OTLP/HTTP only: each request's client timeout; a request whose round trip times out is retried until `metrics.export.timeout` ends the export (ADR-180 covers flush and shutdown), which needs `metrics.export.timeout` above this key (the equal 10s development defaults leave no room); a timeout during the response-body read is not retried, and the exporter's one-minute retry budget only abandons a retry whose backoff would cross it. `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_METRICS_TIMEOUT` do not reach the HTTP exporter; the gRPC exporter ignores the key. Negative values fail validation when the signal is enabled |
| `metrics.max.batch.size` | int | `0` (no cap) | Maximum metric data points per Export call. With a positive size, collection gets one `metrics.export.timeout` and each of the `ceil(points/size)` batches gets its own, so a periodic or `ForceFlush` cycle can take `(1 + ceil(points/size)) × metrics.export.timeout`; uncapped, collection and the single export share one timeout. During `Shutdown` with a deadline the reader applies neither: the shutdown budget bounds the final collection and every export, and on gRPC the exporter still ends each export at `metrics.export.timeout`. `0` passes no cap, unlike `trace.max.batch.size` and `logs.max.batch.size`, where `0` becomes 512, so `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` applies when set, each batch then with its own `metrics.export.timeout` as with a positive key; a positive key wins. Negative values fail validation |
| `metrics.cardinalitylimit` | int | unset (the SDK default 2000) | Attribute sets each instrument keeps per reader: a limit of L keeps L-1 sets plus one `otel.metric.overflow=true` series, a lifetime cap for synchronous instruments under cumulative temporality and a per-cycle cap for counters and histograms under delta (UpDownCounters and gauges stay cumulative). Unset passes no option, the one metrics key without an explicit default; no environment variable changes it. Zero or negative fails validation: there is no unlimited mode |

### Logs Configuration

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `logs.export.timeout` | duration | `10s (development/stdout) / 60s (production)` | Maximum time for one log export by the batch processor, so on OTLP/HTTP for every attempt and retry of it; the gRPC exporter also takes it as its own export deadline, over `OTEL_EXPORTER_OTLP_TIMEOUT`/`OTEL_EXPORTER_OTLP_LOGS_TIMEOUT`. Negative values fail validation when the signal is enabled |
| `logs.export.attempt.timeout` | duration | `10s` | OTLP/HTTP only: each request's client timeout; a request whose round trip times out is retried until `logs.export.timeout` ends the export (ADR-180 covers flush and shutdown), which needs `logs.export.timeout` above this key (the equal 10s development defaults leave no room); a timeout during the response-body read is not retried, and the exporter's one-minute retry budget only abandons a retry whose backoff would cross it. `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_LOGS_TIMEOUT` do not reach the HTTP exporter; the gRPC exporter ignores the key. Negative values fail validation when the signal is enabled |

**Logs:** `logs.insecure` does not inherit `trace.insecure`: it defaults to `false` on its own.

## Advanced Usage

### Custom Provider Configuration

```go
import (
    "time"

    "github.com/gaborage/go-bricks/observability"
)

// Create custom configuration
cfg := &observability.Config{
    Enabled:     true,
    Service: observability.ServiceConfig{
        Name:    "my-service",
        Version: "1.0.0",
    },
    Environment: "production",
    Trace: observability.TraceConfig{
        Enabled:  observability.BoolPtr(true),
        Endpoint: "http://localhost:4318",
        Protocol: "http",
        Insecure: true,
        Headers: map[string]string{
            "Authorization": "Bearer token",
        },
        Sample: observability.SampleConfig{
            Rate: observability.Float64Ptr(0.1),
        },
        Batch: observability.BatchConfig{
            Timeout: 5 * time.Second,
            Size:    512,
        },
        Export: observability.ExportConfig{
            Timeout: 30 * time.Second,
        },
        Max: observability.MaxConfig{
            Queue: observability.QueueConfig{Size: 2048},
            Batch: observability.MaxBatchConfig{Size: 512},
        },
    },
    Metrics: observability.MetricsConfig{
        Enabled:  observability.BoolPtr(true),
        Endpoint: "https://api.datadoghq.com",
        Protocol: "http",
        Insecure: observability.BoolPtr(false),
        Headers: map[string]string{
            "DD-API-KEY": "your-api-key",
        },
        Interval: 15 * time.Second,
        Export: observability.MetricsExportConfig{
            Timeout: 45 * time.Second,
        },
    },
}

// Initialize provider
provider, err := observability.NewProvider(cfg)
if err != nil {
    panic(err)
}
defer observability.Shutdown(provider, 5*time.Second)
```

### Graceful Shutdown

```go
import "github.com/gaborage/go-bricks/observability"

// Shutdown with custom timeout
observability.Shutdown(provider, 10*time.Second)

// Or panic on shutdown failure
observability.MustShutdown(provider, 10*time.Second)

// Manual shutdown with context
ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
if err := provider.Shutdown(ctx); err != nil {
    log.Printf("Failed to shutdown observability: %v", err)
}
```

### Force Flush

```go
// Flush pending telemetry before critical operations
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
if err := provider.ForceFlush(ctx); err != nil {
    log.Printf("Failed to flush telemetry: %v", err)
}
```

## Performance Tuning

### High-Throughput Services

For services with high request rates, reduce overhead:

```yaml
observability:
  trace:
    sample:
      rate: 0.01  # Sample 1% of root and remote-sampled traces
    batch:
      timeout: "10s"  # Larger batches
    max:
      batch:
        size: 2048  # More spans per batch
```

### Low-Latency Services

For latency-sensitive services, reduce export latency:

```yaml
observability:
  trace:
    batch:
      timeout: "1s"  # Faster export
    max:
      batch:
        size: 128  # Smaller batches
```

## Troubleshooting

### No Traces Appearing

1. **Check observability is enabled**: `observability.enabled: true`
2. **Verify service name**: `observability.service.name` is set
3. **Check sampling rate**: `trace.sample.rate > 0.0`
4. **Check upstream sampling**: a request whose `traceparent` ends in `-00` (not sampled) drops this service's spans at any rate
5. **Verify endpoint**: OTLP collector is reachable
6. **Check logs**: Look for initialization or export errors

### Connection Errors

```text
Error: failed to initialize Trace provider: failed to create trace exporter
```

**Solutions:**

- Verify endpoint format: gRPC takes `host:port` with no scheme; HTTP takes `http(s)://host:port` plus an optional path used exactly (`/v1/traces`, or a gateway's full path such as `/otlp/v1/traces`)
- Check protocol matches endpoint (HTTP=4318, gRPC=4317)
- Ensure firewall allows outbound connections
- For TLS, verify certificates or set `insecure: true` for testing

### Memory Issues

If observability consumes too much memory:

```yaml
observability:
  trace:
    max:
      queue:
        size: 512  # Reduce buffer size
    sample:
      rate: 0.05  # Lower root and remote-sampled rate
```

The span queue bounds memory: when `trace.max.queue.size` is full, the batch processor drops new spans instead of blocking.

## Best Practices

1. **Use stdout in development** - Easy debugging without external dependencies
2. **Use OTLP in production** - Industry standard with broad backend support
3. **Sample in production** - Reduce costs while maintaining visibility
4. **Set proper service.name** - Makes filtering and grouping easier
5. **Use environment tags** - Differentiate prod/staging/dev traces
6. **Implement graceful shutdown** - Ensure all traces are exported
7. **Monitor export errors** - Set up alerts for failed exports
8. **Secure credentials** - Use environment variables for API keys

## Integration with GoBricks

The observability package integrates seamlessly with other GoBricks components:

- **HTTP Server**: Automatic trace propagation via W3C traceparent headers
- **Database**: Database query spans (when using instrumented drivers)
- **Messaging**: AMQP message tracing (when configured)
- **Configuration**: Full support for config loading via `cfg.Unmarshal("observability", &obsCfg)` (koanf mapstructure-based unmarshaling)

See the [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project) for complete examples.
