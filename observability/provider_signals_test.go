package observability

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// signalTestHangGuard bounds every call; a passing test never waits for it.
const signalTestHangGuard = 5 * time.Second

// errHeld is what a held component returns once the healthy signals have exported.
var errHeld = errors.New("held until the healthy signals exported")

// signalCalls pairs each lifecycle call on one signal with the provider call that fans it out.
var signalCalls = []struct {
	verb string
	call func(signalProvider, context.Context) error
	run  func(*provider, context.Context) error
}{
	{verb: "flush", call: signalProvider.ForceFlush, run: (*provider).ForceFlush},
	{verb: "shutdown", call: signalProvider.Shutdown, run: (*provider).Shutdown},
}

// hold blocks a held component's call until the healthy signals have exported
// (errHeld), ctx ends (its error), or release is closed (nil).
type hold struct {
	healthy <-chan struct{}
	release <-chan struct{}
}

func (h hold) wait(ctx context.Context) error {
	select {
	case <-h.healthy:
		return errHeld
	case <-ctx.Done():
		return ctx.Err()
	case <-h.release:
		return nil
	}
}

// lifecycleFunc runs a fake component's ForceFlush and Shutdown: hold.wait holds them,
// deadlineRecorder.record records their deadline.
type lifecycleFunc func(context.Context) error

// fakeSpanProcessor runs lifecycle for ForceFlush and Shutdown.
type fakeSpanProcessor struct{ lifecycle lifecycleFunc }

func (fakeSpanProcessor) OnStart(context.Context, sdktrace.ReadWriteSpan) {}
func (fakeSpanProcessor) OnEnd(sdktrace.ReadOnlySpan)                     {}
func (f fakeSpanProcessor) ForceFlush(ctx context.Context) error          { return f.lifecycle(ctx) }

func (f fakeSpanProcessor) Shutdown(ctx context.Context) error { return f.lifecycle(ctx) }

// fakeLogProcessor runs lifecycle for ForceFlush and Shutdown.
type fakeLogProcessor struct{ lifecycle lifecycleFunc }

func (fakeLogProcessor) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (fakeLogProcessor) OnEmit(context.Context, *sdklog.Record) error           { return nil }
func (f fakeLogProcessor) ForceFlush(ctx context.Context) error                 { return f.lifecycle(ctx) }

func (f fakeLogProcessor) Shutdown(ctx context.Context) error { return f.lifecycle(ctx) }

// fakeMetricExporter exports at once and runs lifecycle for ForceFlush and Shutdown,
// the two calls the periodic reader makes with the caller's context.
type fakeMetricExporter struct{ lifecycle lifecycleFunc }

func (fakeMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}

func (fakeMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.AggregationDefault{}
}
func (fakeMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error { return nil }
func (f fakeMetricExporter) ForceFlush(ctx context.Context) error                    { return f.lifecycle(ctx) }

func (f fakeMetricExporter) Shutdown(ctx context.Context) error { return f.lifecycle(ctx) }

// signalOptions collects each signal's SDK provider options; provider builds a provider
// for every signal that has any.
type signalOptions struct {
	trace  []sdktrace.TracerProviderOption
	meter  []sdkmetric.Option
	logger []sdklog.LoggerProviderOption
}

// addFake wires a fake component running lifecycle into the named signal.
func (o *signalOptions) addFake(t *testing.T, signal string, lifecycle lifecycleFunc) {
	t.Helper()

	switch signal {
	case "trace":
		o.trace = append(o.trace, sdktrace.WithSpanProcessor(fakeSpanProcessor{lifecycle}))
	case "meter":
		o.meter = append(o.meter, sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(fakeMetricExporter{lifecycle}, sdkmetric.WithInterval(time.Hour))))
	case "logger":
		o.logger = append(o.logger, sdklog.WithProcessor(fakeLogProcessor{lifecycle}))
	default:
		t.Fatalf("unknown signal %q", signal)
	}
}

func (o *signalOptions) provider() *provider {
	p := &provider{}
	if len(o.trace) > 0 {
		p.tracerProvider = sdktrace.NewTracerProvider(o.trace...)
	}
	if len(o.meter) > 0 {
		p.meterProvider = sdkmetric.NewMeterProvider(o.meter...)
	}
	if len(o.logger) > 0 {
		p.loggerProvider = sdklog.NewLoggerProvider(o.logger...)
	}
	return p
}

// exportCounter counts exported items and closes recorded on the first one;
// unlike tracetest's in-memory exporter, Shutdown keeps the count.
type exportCounter struct {
	mu       sync.Mutex
	count    int
	once     sync.Once
	recorded chan struct{}
}

func newExportCounter() exportCounter { return exportCounter{recorded: make(chan struct{})} }

func (c *exportCounter) add(n int) {
	if n == 0 {
		return
	}
	c.mu.Lock()
	c.count += n
	c.mu.Unlock()
	c.once.Do(func() { close(c.recorded) })
}

func (c *exportCounter) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

type countingSpanExporter struct{ exportCounter }

func (e *countingSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.add(len(spans))
	return nil
}
func (*countingSpanExporter) Shutdown(context.Context) error { return nil }

type countingLogExporter struct{ exportCounter }

func (e *countingLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.add(len(records))
	return nil
}
func (*countingLogExporter) ForceFlush(context.Context) error { return nil }
func (*countingLogExporter) Shutdown(context.Context) error   { return nil }

// summingMetricExporter counts the value of every int64 sum point it exports
// (delta temporality), so a value exported twice shows as a doubled count.
type summingMetricExporter struct{ exportCounter }

func (*summingMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}

func (*summingMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.AggregationDefault{}
}

func (e *summingMetricExporter) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	e.add(int64SumTotal(rm))
	return nil
}

// int64SumTotal adds up the value of every int64 sum point in rm.
func int64SumTotal(rm *metricdata.ResourceMetrics) int {
	total := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					total += int(dp.Value)
				}
			}
		}
	}
	return total
}
func (*summingMetricExporter) ForceFlush(context.Context) error { return nil }
func (*summingMetricExporter) Shutdown(context.Context) error   { return nil }

// signalFixture is a provider whose three signals each hold one pending item
// for a recording exporter, plus a held component on the signal named blocked.
type signalFixture struct {
	p       *provider
	spans   *countingSpanExporter
	metrics *summingMetricExporter
	logs    *countingLogExporter
}

func newSignalFixture(t *testing.T, blocked string) *signalFixture {
	t.Helper()

	f := &signalFixture{
		spans:   &countingSpanExporter{newExportCounter()},
		metrics: &summingMetricExporter{newExportCounter()},
		logs:    &countingLogExporter{newExportCounter()},
	}
	recorded := map[string]<-chan struct{}{
		"trace":  f.spans.recorded,
		"meter":  f.metrics.recorded,
		"logger": f.logs.recorded,
	}
	if _, ok := recorded[blocked]; !ok {
		t.Fatalf("unknown signal %q", blocked)
	}

	release := make(chan struct{})
	healthy := make(chan struct{})
	go func() {
		for signal, ch := range recorded {
			if signal == blocked {
				continue
			}
			select {
			case <-ch:
			case <-release:
				return
			}
		}
		close(healthy)
	}()
	held := hold{healthy: healthy, release: release}

	bsp := sdktrace.NewBatchSpanProcessor(f.spans, sdktrace.WithBatchTimeout(time.Hour))
	logBatch := sdklog.NewBatchProcessor(f.logs, sdklog.WithExportInterval(time.Hour))
	opts := signalOptions{
		trace: []sdktrace.TracerProviderOption{sdktrace.WithSpanProcessor(bsp)},
		meter: []sdkmetric.Option{
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(f.metrics, sdkmetric.WithInterval(time.Hour))),
		},
		logger: []sdklog.LoggerProviderOption{sdklog.WithProcessor(logBatch)},
	}
	opts.addFake(t, blocked, held.wait)
	f.p = opts.provider()

	// Cleanups run last-in first-out: release the held component, shut the
	// providers down, then stop the batch processors directly, since a provider
	// Shutdown on an expired context returns before shutting them down.
	t.Cleanup(func() {
		_ = bsp.Shutdown(context.Background())
		_ = logBatch.Shutdown(context.Background())
	})
	t.Cleanup(func() { _ = f.p.Shutdown(context.Background()) })
	t.Cleanup(func() { close(release) })

	ctx := context.Background()
	_, span := f.p.tracerProvider.Tracer("signals").Start(ctx, "pending")
	span.End()
	counter, err := f.p.meterProvider.Meter("signals").Int64Counter("pending")
	require.NoError(t, err)
	counter.Add(ctx, 1)
	var rec otellog.Record
	rec.SetBody(attribute.StringValue("pending"))
	f.p.loggerProvider.Logger("signals").Emit(ctx, rec)

	return f
}

// exported reports how many pending items each signal's recording exporter received.
func (f *signalFixture) exported() map[string]int {
	return map[string]int{
		"trace":  f.spans.Count(),
		"meter":  f.metrics.Count(),
		"logger": f.logs.Count(),
	}
}

// assertOnlyBlockedFailed checks every healthy signal exported its item exactly
// once and the verb's error names the blocked signal alone.
func assertOnlyBlockedFailed(t *testing.T, f *signalFixture, blocked, verb string, err error) {
	t.Helper()

	require.Error(t, err)
	assert.Contains(t, err.Error(), verb+" errors")
	assert.Contains(t, err.Error(), blocked+" provider")
	for signal, n := range f.exported() {
		if signal == blocked {
			continue
		}
		assert.NotContains(t, err.Error(), signal+" provider")
		assert.Equal(t, 1, n, "%s signal must export its pending item exactly once", signal)
	}
}

var blockedSignalCases = []struct {
	name    string
	blocked string
}{
	{name: "trace_blocked", blocked: "trace"},
	{name: "meter_blocked", blocked: "meter"},
	{name: "logger_blocked", blocked: "logger"},
}

// TestProviderIsolatesBlockedSignal holds one signal until the other two have
// exported. The trace- and meter-blocked rows pass only if the calls run
// concurrently; the logger-blocked row passes in sequential order too, since
// the logger runs last.
func TestProviderIsolatesBlockedSignal(t *testing.T) {
	for _, sc := range signalCalls {
		t.Run(sc.verb, func(t *testing.T) {
			t.Parallel()
			for _, tc := range blockedSignalCases {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					f := newSignalFixture(t, tc.blocked)
					ctx, cancel := context.WithTimeout(context.Background(), signalTestHangGuard)
					defer cancel()

					err := sc.run(f.p, ctx)

					assertOnlyBlockedFailed(t, f, tc.blocked, sc.verb, err)
				})
			}
		})
	}
}

// TestProviderFlushThenShutdownOnExpiredContext: ForceFlush exports the healthy
// signals' items while one signal is held, the shared context then ends, and
// Shutdown on it returns an error.
func TestProviderFlushThenShutdownOnExpiredContext(t *testing.T) {
	for _, tc := range blockedSignalCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSignalFixture(t, tc.blocked)
			ctx, cancel := context.WithTimeout(context.Background(), signalTestHangGuard)

			flushErr := f.p.ForceFlush(ctx)
			assertOnlyBlockedFailed(t, f, tc.blocked, "flush", flushErr)
			cancel()

			shutdownErr := f.p.Shutdown(ctx)

			require.Error(t, shutdownErr)
			assert.Contains(t, shutdownErr.Error(), "shutdown errors")
		})
	}
}

// orderedSignal fails once after is closed, then closes done.
type orderedSignal struct {
	after <-chan struct{}
	done  chan struct{}
	err   error
}

func (s *orderedSignal) finish(ctx context.Context) error {
	select {
	case <-s.after:
	case <-ctx.Done():
		return ctx.Err()
	}
	close(s.done)
	return s.err
}

func (s *orderedSignal) ForceFlush(ctx context.Context) error { return s.finish(ctx) }
func (s *orderedSignal) Shutdown(ctx context.Context) error   { return s.finish(ctx) }

func TestRunConcurrentlyJoinsErrorsInSignalOrder(t *testing.T) {
	for _, sc := range signalCalls {
		t.Run(sc.verb, func(t *testing.T) {
			// Completion order is logger, meter, trace: the reverse of the report order.
			start := make(chan struct{})
			close(start)
			logger := &orderedSignal{after: start, done: make(chan struct{}), err: errors.New("logger down")}
			meter := &orderedSignal{after: logger.done, done: make(chan struct{}), err: errors.New("meter down")}
			trace := &orderedSignal{after: meter.done, done: make(chan struct{}), err: errors.New("trace down")}
			signals := []namedSignal{
				{name: "trace", provider: trace},
				{name: "meter", provider: meter},
				{name: "logger", provider: logger},
			}
			ctx, cancel := context.WithTimeout(context.Background(), signalTestHangGuard)
			defer cancel()

			err := runConcurrently(ctx, sc.verb, signals, sc.call)

			require.Error(t, err)
			want := sc.verb + " errors: " + strings.Join([]string{
				"failed to " + sc.verb + " trace provider: trace down",
				"failed to " + sc.verb + " meter provider: meter down",
				"failed to " + sc.verb + " logger provider: logger down",
			}, "\n")
			assert.Equal(t, want, err.Error())
		})
	}
}

// panickingSignal closes started, then panics with value.
type panickingSignal struct {
	started chan struct{}
	value   any
}

func (s panickingSignal) raise() error {
	close(s.started)
	panic(s.value)
}

func (s panickingSignal) ForceFlush(context.Context) error { return s.raise() }
func (s panickingSignal) Shutdown(context.Context) error   { return s.raise() }

// gatedSignal returns once release is closed, then closes done.
type gatedSignal struct {
	release <-chan struct{}
	done    chan struct{}
}

func (s gatedSignal) finish() error {
	<-s.release
	close(s.done)
	return nil
}

func (s gatedSignal) ForceFlush(context.Context) error { return s.finish() }
func (s gatedSignal) Shutdown(context.Context) error   { return s.finish() }

func TestRunConcurrentlyReRaisesAPanicOnTheCaller(t *testing.T) {
	for _, sc := range signalCalls {
		t.Run(sc.verb, func(t *testing.T) {
			value := errors.New("exporter bug")
			panicking := panickingSignal{started: make(chan struct{}), value: value}
			release := make(chan struct{})
			healthy := gatedSignal{release: release, done: make(chan struct{})}
			signals := []namedSignal{
				{name: "trace", provider: panicking},
				{name: "meter", provider: healthy},
			}
			ctx, cancel := context.WithTimeout(context.Background(), signalTestHangGuard)
			defer cancel()

			// The healthy call is released only after the panicking call has
			// started and while runConcurrently has still not returned.
			returned := make(chan struct{})
			releasedEarly := make(chan bool, 1)
			go func() {
				<-panicking.started
				select {
				case <-returned:
					releasedEarly <- false
				default:
					releasedEarly <- true
				}
				close(release)
			}()

			assert.PanicsWithValue(t, value, func() {
				defer close(returned)
				_ = runConcurrently(ctx, sc.verb, signals, sc.call)
			})

			assert.True(t, <-releasedEarly, "runConcurrently returned before the healthy call was released")
			select {
			case <-healthy.done:
			default:
				t.Fatal("the healthy signal did not finish before the panic was re-raised")
			}
		})
	}
}

// exitingSignal ends its goroutine through runtime.Goexit, as t.FailNow does.
type exitingSignal struct{}

func (exitingSignal) ForceFlush(context.Context) error     { runtime.Goexit(); return nil }
func (e exitingSignal) Shutdown(ctx context.Context) error { return e.ForceFlush(ctx) }

func TestRunConcurrentlyReportsGoexitAsAnError(t *testing.T) {
	for _, sc := range signalCalls {
		t.Run(sc.verb, func(t *testing.T) {
			start := make(chan struct{})
			close(start)
			meter := &orderedSignal{after: start, done: make(chan struct{}), err: errors.New("meter down")}
			logger := &orderedSignal{after: start, done: make(chan struct{})}
			signals := []namedSignal{
				{name: "trace", provider: exitingSignal{}},
				{name: "meter", provider: meter},
				{name: "logger", provider: logger},
			}
			ctx, cancel := context.WithTimeout(context.Background(), signalTestHangGuard)
			defer cancel()

			var err error
			require.NotPanics(t, func() { err = runConcurrently(ctx, sc.verb, signals, sc.call) })

			require.Error(t, err)
			want := sc.verb + " errors: " +
				"failed to " + sc.verb + " trace provider: call exited without returning\n" +
				"failed to " + sc.verb + " meter provider: meter down"
			assert.Equal(t, want, err.Error())
		})
	}
}
