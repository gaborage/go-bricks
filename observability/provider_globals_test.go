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
	// Restored, never shut down: otel's default globals delegate once per process to the first
	// provider installed, so stopping one would silence later tests (see observability/testing).
	prevTP, prevMP, prevProp := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()
	hostTP, hostMP := sdktrace.NewTracerProvider(), sdkmetric.NewMeterProvider()
	otel.SetTracerProvider(hostTP)
	otel.SetMeterProvider(hostMP)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		otel.SetTextMapPropagator(prevProp)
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
	assert.Same(t, p.TracerProvider(), otel.GetTracerProvider())
	assert.Same(t, p.MeterProvider(), otel.GetMeterProvider())
}
