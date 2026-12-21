// Package bindtest drives the provider swap the otelbind bindings must follow:
// install a first global provider, record, shut it down, install a second one,
// record again. Like every global-provider install it must not run in a
// t.Parallel test.
package bindtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"

	obtest "github.com/gaborage/go-bricks/observability/testing"
)

// MeterSwap installs First as the global MeterProvider; Swap shuts First down
// and installs Second. Collect First before Swap: a shut-down reader refuses
// to collect.
type MeterSwap struct {
	First  *obtest.TestMeterProvider
	Second *obtest.TestMeterProvider
}

// NewMeterSwap installs First and restores the previous provider on cleanup.
// It installs a keep-alive provider before First, so otel's default delegating
// provider, which latches onto the first provider installed in the binary,
// never latches onto First, which Swap shuts down.
func NewMeterSwap(t *testing.T) *MeterSwap {
	t.Helper()
	prev := otel.GetMeterProvider()
	t.Cleanup(func() { otel.SetMeterProvider(prev) })
	otel.SetMeterProvider(obtest.NewTestMeterProvider())

	s := &MeterSwap{First: obtest.NewTestMeterProvider(), Second: obtest.NewTestMeterProvider()}
	otel.SetMeterProvider(s.First)
	return s
}

// Swap shuts First down and installs Second.
func (s *MeterSwap) Swap(t *testing.T) {
	t.Helper()
	require.NoError(t, s.First.Shutdown(context.Background()))
	otel.SetMeterProvider(s.Second)
}

// TracerSwap is MeterSwap for the global TracerProvider. Read First's spans
// before Swap: shutting it down empties its exporter.
type TracerSwap struct {
	First  *obtest.TestTraceProvider
	Second *obtest.TestTraceProvider
}

// NewTracerSwap installs First and restores the previous provider on cleanup,
// with the same keep-alive guard as NewMeterSwap.
func NewTracerSwap(t *testing.T) *TracerSwap {
	t.Helper()
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	otel.SetTracerProvider(obtest.NewTestTraceProvider())

	s := &TracerSwap{First: obtest.NewTestTraceProvider(), Second: obtest.NewTestTraceProvider()}
	otel.SetTracerProvider(s.First)
	return s
}

// Swap shuts First down and installs Second.
func (s *TracerSwap) Swap(t *testing.T) {
	t.Helper()
	require.NoError(t, s.First.Shutdown(context.Background()))
	otel.SetTracerProvider(s.Second)
}
