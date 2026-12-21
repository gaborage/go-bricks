package otelbind

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/otelbind/bindtest"
	"github.com/gaborage/go-bricks/internal/racedetect"
	obtest "github.com/gaborage/go-bricks/observability/testing"
)

const (
	testScope   = "go-bricks/otelbind-test"
	testCounter = "otelbind.test.records"
	testSpan    = "otelbind-test-span"

	// freshProcessEnv selects the child body of a test that re-executes this
	// binary: only a process that has never installed a provider still has
	// otel's default delegating provider unlatched.
	freshProcessEnv = "GOBRICKS_OTELBIND_FRESH_PROCESS"
)

// uncomparableMeterProvider is a provider whose dynamic type makes == panic.
type uncomparableMeterProvider struct {
	metric.MeterProvider
	_ []int
}

type uncomparableTracerProvider struct {
	trace.TracerProvider
	_ []int
}

type countingBinding struct {
	*Binding[metric.MeterProvider, metric.Int64Counter]
	builds *atomic.Int32
}

func newCountingBinding() countingBinding {
	builds := &atomic.Int32{}
	b := NewMeter(testScope, func(m metric.Meter) metric.Int64Counter {
		builds.Add(1)
		c, _ := m.Int64Counter(testCounter)
		return c
	})
	return countingBinding{Binding: b, builds: builds}
}

func (b countingBinding) record() { b.Get().Add(context.Background(), 1) }

func recorded(t *testing.T, mp *obtest.TestMeterProvider) int64 {
	t.Helper()
	v, err := obtest.GetMetricSumValue(mp.Collect(t), testCounter)
	if err != nil {
		return 0
	}
	return v.(int64)
}

func TestMeterBindingFollowsProviderSwap(t *testing.T) {
	b := newCountingBinding()
	sw := bindtest.NewMeterSwap(t)

	b.record()
	assert.Equal(t, int64(1), recorded(t, sw.First))

	sw.Swap(t)
	b.record()
	b.record()
	assert.Equal(t, int64(2), recorded(t, sw.Second))
	assert.Equal(t, int32(2), b.builds.Load(), "one bind per installed provider")
}

func TestTracerBindingFollowsProviderSwap(t *testing.T) {
	b := NewTracer(testScope)
	sw := bindtest.NewTracerSwap(t)

	_, span := b.Get().Start(context.Background(), testSpan)
	span.End()
	assert.Len(t, sw.First.Exporter.GetSpans(), 1)

	sw.Swap(t)
	_, span = b.Get().Start(context.Background(), testSpan)
	span.End()
	assert.Len(t, sw.Second.Exporter.GetSpans(), 1)
}

func TestMeterBindingFirstUsedBeforeAnyProviderFollowsEachInstall(t *testing.T) {
	if os.Getenv(freshProcessEnv) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), freshProcessEnv+"=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, string(out), "--- PASS: "+t.Name(), string(out))
		return
	}

	b := newCountingBinding()
	b.record()

	first, second := obtest.NewTestMeterProvider(), obtest.NewTestMeterProvider()
	otel.SetMeterProvider(first)
	b.record()
	assert.Equal(t, int64(1), recorded(t, first))

	require.NoError(t, first.Shutdown(context.Background()))
	otel.SetMeterProvider(second)
	b.record()
	assert.Equal(t, int64(1), recorded(t, second))
}

func TestMeterBindingFollowsUncomparableProviders(t *testing.T) {
	obtest.InstallTestMeterProvider(t)
	b := newCountingBinding()
	first, second, third := obtest.NewTestMeterProvider(), obtest.NewTestMeterProvider(), obtest.NewTestMeterProvider()

	otel.SetMeterProvider(uncomparableMeterProvider{MeterProvider: first})
	b.record()
	b.record()
	assert.Equal(t, int64(2), recorded(t, first))

	otel.SetMeterProvider(uncomparableMeterProvider{MeterProvider: second})
	b.record()
	assert.Equal(t, int64(1), recorded(t, second))

	otel.SetMeterProvider(third)
	b.record()
	assert.Equal(t, int64(1), recorded(t, third))
	assert.Equal(t, int32(3), b.builds.Load())
}

func TestTracerBindingFollowsUncomparableProviders(t *testing.T) {
	obtest.InstallTestTraceProvider(t)
	b := NewTracer(testScope)
	first, second := obtest.NewTestTraceProvider(), obtest.NewTestTraceProvider()

	otel.SetTracerProvider(uncomparableTracerProvider{TracerProvider: first})
	_, span := b.Get().Start(context.Background(), testSpan)
	span.End()
	assert.Len(t, first.Exporter.GetSpans(), 1)

	otel.SetTracerProvider(second)
	_, span = b.Get().Start(context.Background(), testSpan)
	span.End()
	assert.Len(t, second.Exporter.GetSpans(), 1)
}

func TestBindingBoundNeverBinds(t *testing.T) {
	obtest.InstallTestMeterProvider(t)
	b := newCountingBinding()

	_, ok := b.Bound()
	assert.False(t, ok)
	assert.Zero(t, b.builds.Load())

	first := obtest.NewTestMeterProvider()
	otel.SetMeterProvider(first)
	b.record()
	otel.SetMeterProvider(obtest.NewTestMeterProvider())

	c, ok := b.Bound()
	require.True(t, ok)
	c.Add(context.Background(), 1)
	assert.Equal(t, int64(2), recorded(t, first), "Bound keeps the last binding after a swap")
	assert.Equal(t, int32(1), b.builds.Load())
}

func TestBindingConcurrentRecordAndSwap(t *testing.T) {
	obtest.InstallTestMeterProvider(t)
	b := newCountingBinding()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					b.record()
					if c, ok := b.Bound(); ok {
						c.Add(context.Background(), 1)
					}
				}
			}
		})
	}
	for range 50 {
		otel.SetMeterProvider(obtest.NewTestMeterProvider())
		otel.SetMeterProvider(uncomparableMeterProvider{MeterProvider: obtest.NewTestMeterProvider()})
	}
	close(stop)
	wg.Wait()

	last := obtest.NewTestMeterProvider()
	otel.SetMeterProvider(last)
	b.record()
	assert.Equal(t, int64(1), recorded(t, last))
}

// Callers that miss the fast path while a bind is in flight wait on it and reuse
// its result: one provider change costs one build, however many callers saw it.
func TestBindingCoalescesConcurrentBinds(t *testing.T) {
	const waiters = 8
	stored := metric.MeterProvider(obtest.NewTestMeterProvider())
	// transient is what each waiter's fast-path lookup sees. It is never
	// stored, so the waiter misses the fast path whenever its load runs, and
	// its rebind lookup sees stored again, as after a swap that was undone.
	transient := metric.MeterProvider(obtest.NewTestMeterProvider())
	var lookups, builds atomic.Int32
	building := make(chan struct{})
	release := make(chan struct{})
	b := &Binding[metric.MeterProvider, int32]{
		// Lookups 1 and 2 are the first caller's Get and rebind; 3..2+waiters
		// are the waiters' Gets, all taken before release; the rest are the
		// waiters' rebinds, which cannot start until the build returns.
		installed: func() metric.MeterProvider {
			if n := lookups.Add(1); n > 2 && n <= 2+waiters {
				return transient
			}
			return stored
		},
		build: func(metric.MeterProvider) int32 {
			n := builds.Add(1)
			if n == 1 {
				close(building)
				<-release
			}
			return n
		},
	}

	got := make(chan int32, waiters+1)
	go func() { got <- b.Get() }()
	<-building
	for range waiters {
		go func() { got <- b.Get() }()
	}
	require.Eventually(t, func() bool { return lookups.Load() == 2+waiters },
		5*time.Second, time.Millisecond)
	close(release)

	for range waiters + 1 {
		assert.Equal(t, int32(1), <-got)
	}
	assert.Equal(t, int32(1), builds.Load(), "one build per provider change")
}

func TestBindingGetAllocsStable(t *testing.T) {
	if racedetect.Enabled {
		t.Skip("testing.AllocsPerRun is unreliable under -race; alloc baseline enforced by make test-alloc")
	}
	obtest.InstallTestMeterProvider(t)
	obtest.InstallTestTraceProvider(t)
	meters := newCountingBinding()
	tracers := NewTracer(testScope)

	for _, tt := range []struct {
		name    string
		install func()
	}{
		{name: "comparable_provider", install: func() {
			otel.SetMeterProvider(obtest.NewTestMeterProvider())
			otel.SetTracerProvider(obtest.NewTestTraceProvider())
		}},
		{name: "uncomparable_provider", install: func() {
			otel.SetMeterProvider(uncomparableMeterProvider{MeterProvider: obtest.NewTestMeterProvider()})
			otel.SetTracerProvider(uncomparableTracerProvider{TracerProvider: obtest.NewTestTraceProvider()})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.install()
			meters.Get()
			tracers.Get()
			allocs := testing.AllocsPerRun(100, func() {
				meters.Get()
				tracers.Get()
			})
			assert.Zero(t, allocs)
		})
	}
}
