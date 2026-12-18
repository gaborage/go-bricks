package observability

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// TestUnpublishedProviderTouchesNoGlobalUntilRegistered pins the split between construction
// and publication: NewUnpublishedProviderWithContext leaves a host's globals in place, and
// RegisterGlobals then publishes exactly the provider's own tracer and meter providers. Not
// parallel: the globals are process-wide.
func TestUnpublishedProviderTouchesNoGlobalUntilRegistered(t *testing.T) {
	prevTP, prevMP := otel.GetTracerProvider(), otel.GetMeterProvider()
	hostTP, hostMP := sdktrace.NewTracerProvider(), sdkmetric.NewMeterProvider()
	otel.SetTracerProvider(hostTP)
	otel.SetMeterProvider(hostMP)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		_ = hostTP.Shutdown(context.Background())
		_ = hostMP.Shutdown(context.Background())
	})
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{Name: testServiceName},
		Trace:   TraceConfig{Endpoint: EndpointStdout},
		Metrics: MetricsConfig{Endpoint: EndpointStdout},
	}

	p, err := NewUnpublishedProviderWithContext(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

	assert.Same(t, hostTP, otel.GetTracerProvider(), "construction must not publish the tracer provider")
	assert.Same(t, hostMP, otel.GetMeterProvider(), "construction must not publish the meter provider")

	RegisterGlobals(newNoopProvider())
	assert.Same(t, hostTP, otel.GetTracerProvider(), "a no-op provider must register nothing")

	RegisterGlobals(p)
	assert.Equal(t, p.TracerProvider(), otel.GetTracerProvider())
	assert.Equal(t, p.MeterProvider(), otel.GetMeterProvider())
}
