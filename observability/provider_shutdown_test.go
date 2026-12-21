package observability

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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

// deadlineRecorder records the deadline of the context its Shutdown receives.
type deadlineRecorder struct {
	mu       sync.Mutex
	deadline time.Time
	ok       bool
}

func (r *deadlineRecorder) record(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deadline, r.ok = ctx.Deadline()
	return nil
}

func (r *deadlineRecorder) seen() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deadline, r.ok
}

// newDeadlineProvider builds a provider whose three signals record the deadline their
// Shutdown receives.
func newDeadlineProvider(t *testing.T, timeout time.Duration) (p *provider, recorders map[string]*deadlineRecorder) {
	t.Helper()

	recorders = map[string]*deadlineRecorder{"trace": {}, "meter": {}, "logger": {}}
	var opts signalOptions
	for signal, r := range recorders {
		opts.addFake(t, signal, r.record)
	}
	p = opts.provider()
	p.config = Config{Shutdown: ShutdownConfig{Timeout: timeout}}
	return p, recorders
}

func TestProviderShutdownIsBoundedByTheShutdownTimeout(t *testing.T) {
	tests := []struct {
		name string
		key  time.Duration
		// caller is the caller context's timeout; zero means no deadline.
		caller time.Duration
		// want is the bound the signals should see; zero means the caller's deadline.
		want time.Duration
	}{
		{name: "key_is_smaller", key: time.Hour, caller: 2 * time.Hour, want: time.Hour},
		{name: "caller_deadline_is_smaller", key: 2 * time.Hour, caller: time.Hour},
		{name: "caller_has_no_deadline", key: time.Hour, want: time.Hour},
		{name: "zero_key_takes_the_default", want: defaultProviderShutdownTimeout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, recorders := newDeadlineProvider(t, tt.key)
			ctx := context.Background()
			if tt.caller > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.caller)
				defer cancel()
			}
			callerDeadline, _ := ctx.Deadline()

			before := time.Now()
			require.NoError(t, p.Shutdown(ctx))
			after := time.Now()

			for signal, r := range recorders {
				deadline, ok := r.seen()
				require.True(t, ok, "%s signal must get a context with a deadline", signal)
				if tt.want == 0 {
					assert.True(t, deadline.Equal(callerDeadline), "%s signal must get the caller's deadline", signal)
					continue
				}
				assert.False(t, deadline.Before(before.Add(tt.want)), "%s signal's deadline is too early", signal)
				assert.False(t, deadline.After(after.Add(tt.want)), "%s signal's deadline is too late", signal)
			}
		})
	}
}

// newHeldSignalProvider builds a provider whose one signal, blocked, holds Shutdown on h.
func newHeldSignalProvider(t *testing.T, blocked string, h hold) *provider {
	t.Helper()

	var opts signalOptions
	opts.addFake(t, blocked, h.wait)
	return opts.provider()
}

// shutdownWithinGuard runs p.Shutdown(ctx) and fails the test if it does not return within
// signalTestHangGuard.
func shutdownWithinGuard(ctx context.Context, t *testing.T, p *provider) error {
	t.Helper()

	errCh := make(chan error, 1)
	go func() { errCh <- p.Shutdown(ctx) }()
	return resultWithinGuard(t, errCh, "Shutdown")
}

// resultWithinGuard receives the result of the call named what from errCh, failing the
// test if it does not arrive within signalTestHangGuard.
func resultWithinGuard(t *testing.T, errCh <-chan error, what string) error {
	t.Helper()

	select {
	case err := <-errCh:
		return err
	case <-time.After(signalTestHangGuard):
		t.Fatalf("%s did not return", what)
		return nil
	}
}

// awaitEntry receives from entered, failing the test with msg if nothing arrives within
// signalTestHangGuard.
func awaitEntry(t *testing.T, entered <-chan struct{}, msg string) {
	t.Helper()

	select {
	case <-entered:
	case <-time.After(signalTestHangGuard):
		t.Fatal(msg)
	}
}

func TestProviderShutdownReturnsWhenASignalBlocksUntilItsContextEnds(t *testing.T) {
	for _, tc := range blockedSignalCases {
		t.Run(tc.name, func(t *testing.T) {
			p := newHeldSignalProvider(t, tc.blocked, hold{})
			p.config.Shutdown.Timeout = time.Millisecond

			err := shutdownWithinGuard(context.Background(), t, p)

			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	}
}

func TestProviderShutdownDoesNotHoldASecondCallerPastItsOwnDeadline(t *testing.T) {
	for _, tc := range blockedSignalCases {
		t.Run(tc.name, func(t *testing.T) {
			unblock := make(chan struct{})
			p := newHeldSignalProvider(t, tc.blocked, hold{healthy: unblock})
			p.config.Shutdown.Timeout = time.Hour

			first := make(chan error, 1)
			go func() { first <- p.Shutdown(context.Background()) }()
			require.Eventually(t, func() bool {
				p.mu.Lock()
				defer p.mu.Unlock()
				return p.shutdownDone != nil
			}, signalTestHangGuard, time.Millisecond, "the first Shutdown never started")

			ended, cancel := context.WithCancel(context.Background())
			cancel()
			err := shutdownWithinGuard(ended, t, p)
			require.ErrorIs(t, err, context.Canceled, "a second caller returns on its own context")

			close(unblock)
			require.ErrorIs(t, resultWithinGuard(t, first, "the first Shutdown"), errHeld)

			again := shutdownWithinGuard(context.Background(), t, p)
			assert.ErrorIs(t, again, errHeld, "a call after the first has returned gets the first call's result")
		})
	}
}

func TestProviderShutdownAfterAPanickedShutdownReturnsAnError(t *testing.T) {
	var opts signalOptions
	opts.addFake(t, "trace", func(context.Context) error { panic("signal shutdown panicked") })
	p := opts.provider()

	require.Panics(t, func() { _ = p.Shutdown(context.Background()) }, "the panic reaches the first caller")

	err := shutdownWithinGuard(context.Background(), t, p)
	require.ErrorIs(t, err, errShutdownIncomplete, "a later caller does not see success")
}

func TestProviderShutdownAfterAFinishedShutdownIgnoresAnEndedContext(t *testing.T) {
	firstErr := errors.New("first shutdown result")
	var opts signalOptions
	opts.addFake(t, "trace", func(context.Context) error { return firstErr })
	p := opts.provider()
	require.ErrorIs(t, p.Shutdown(context.Background()), firstErr)

	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for range 200 {
		require.ErrorIs(t, p.Shutdown(ended), firstErr, "nothing is in progress, so the first call's result returns")
	}
}

// overlapShutdownBound is the shutdown bound of the flush-overlap tests: a flush
// blocked until its context ends outlasts it, and a drain that needs no wait fits it.
const overlapShutdownBound = 2 * time.Second

// firstExportBlocker holds its first export until that export's context ends,
// closing entered as it starts; it counts the items of every later export and
// records Shutdown.
type firstExportBlocker struct {
	exportCounter
	entered  chan struct{}
	once     sync.Once
	shutdown atomic.Bool
}

func newFirstExportBlocker() *firstExportBlocker {
	return &firstExportBlocker{exportCounter: newExportCounter(), entered: make(chan struct{})}
}

func (b *firstExportBlocker) export(ctx context.Context, items int) error {
	first := false
	b.once.Do(func() { first = true })
	if first {
		close(b.entered)
		<-ctx.Done()
		return ctx.Err()
	}
	b.add(items)
	return nil
}

func (b *firstExportBlocker) Shutdown(context.Context) error {
	b.shutdown.Store(true)
	return nil
}

func (*firstExportBlocker) ForceFlush(context.Context) error { return nil }

type firstBlockingSpanExporter struct{ *firstExportBlocker }

func (e firstBlockingSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	return e.export(ctx, len(spans))
}

type firstBlockingLogExporter struct{ *firstExportBlocker }

func (e firstBlockingLogExporter) Export(ctx context.Context, records []sdklog.Record) error {
	return e.export(ctx, len(records))
}

// firstBlockingMetricExporter counts the value of every int64 sum point (delta temporality).
type firstBlockingMetricExporter struct{ *firstExportBlocker }

func (firstBlockingMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}

func (firstBlockingMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.AggregationDefault{}
}

func (e firstBlockingMetricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	return e.export(ctx, int64SumTotal(rm))
}

// newFlushOverlapProvider builds a provider whose one signal exports through b with
// the SDK's own batch processor or periodic reader, and returns a func that records
// one item on it.
func newFlushOverlapProvider(t *testing.T, signal string, b *firstExportBlocker) (p *provider, emit func()) {
	t.Helper()

	ctx := context.Background()
	var opts signalOptions
	switch signal {
	case "trace":
		bsp := sdktrace.NewBatchSpanProcessor(firstBlockingSpanExporter{b}, sdktrace.WithBatchTimeout(time.Hour))
		t.Cleanup(func() { _ = bsp.Shutdown(context.Background()) })
		opts.trace = append(opts.trace, sdktrace.WithSpanProcessor(bsp))
		p = opts.provider()
		emit = func() {
			_, span := p.tracerProvider.Tracer("overlap").Start(ctx, "item")
			span.End()
		}
	case "logger":
		batch := sdklog.NewBatchProcessor(firstBlockingLogExporter{b}, sdklog.WithExportInterval(time.Hour))
		t.Cleanup(func() { _ = batch.Shutdown(context.Background()) })
		opts.logger = append(opts.logger, sdklog.WithProcessor(batch))
		p = opts.provider()
		emit = func() {
			var rec otellog.Record
			rec.SetBody(attribute.StringValue("item"))
			p.loggerProvider.Logger("overlap").Emit(ctx, rec)
		}
	case "meter":
		reader := sdkmetric.NewPeriodicReader(firstBlockingMetricExporter{b}, sdkmetric.WithInterval(time.Hour))
		t.Cleanup(func() { _ = reader.Shutdown(context.Background()) })
		opts.meter = append(opts.meter, sdkmetric.WithReader(reader))
		p = opts.provider()
		counter, err := p.meterProvider.Meter("overlap").Int64Counter("item")
		require.NoError(t, err)
		emit = func() { counter.Add(ctx, 1) }
	default:
		t.Fatalf("unknown signal %q", signal)
	}
	p.config.Shutdown.Timeout = overlapShutdownBound
	return p, emit
}

// startFlush runs p.ForceFlush(ctx) in its own goroutine and returns its result channel.
func startFlush(ctx context.Context, p *provider) <-chan error {
	errCh := make(chan error, 1)
	go func() { errCh <- p.ForceFlush(ctx) }()
	return errCh
}

// TestProviderShutdownCancelsAFlushBlockedPastTheBound holds a flush's export
// until its context ends, a context that outlives the shutdown bound. The trace
// and logger rows fail without the cancel: the SDK waits for the flush, the bound
// ends, and the exporter is never shut down. The meter row pins the reader, which
// never waited.
func TestProviderShutdownCancelsAFlushBlockedPastTheBound(t *testing.T) {
	for _, signal := range []string{"trace", "logger", "meter"} {
		t.Run(signal, func(t *testing.T) {
			b := newFirstExportBlocker()
			p, emit := newFlushOverlapProvider(t, signal, b)
			flushCtx, cancelFlush := context.WithCancel(context.Background())
			t.Cleanup(cancelFlush)

			emit()
			flushed := startFlush(flushCtx, p)
			awaitEntry(t, b.entered, "the flush never reached the exporter")
			emit()

			require.NoError(t, shutdownWithinGuard(context.Background(), t, p))

			flushErr := resultWithinGuard(t, flushed, "ForceFlush")
			require.ErrorIs(t, flushErr, context.Canceled)
			assert.True(t, b.shutdown.Load(), "the exporter must be shut down")
			assert.Equal(t, 1, b.Count(), "the item queued after the flush began must be exported")
		})
	}
}

// flushHoldingSpanProcessor holds every ForceFlush until its context ends, sending
// on entered as it starts, and records Shutdown.
type flushHoldingSpanProcessor struct {
	entered  chan struct{}
	shutdown atomic.Bool
}

func (*flushHoldingSpanProcessor) OnStart(context.Context, sdktrace.ReadWriteSpan) {}
func (*flushHoldingSpanProcessor) OnEnd(sdktrace.ReadOnlySpan)                     {}

func (f *flushHoldingSpanProcessor) ForceFlush(ctx context.Context) error {
	f.entered <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func (f *flushHoldingSpanProcessor) Shutdown(context.Context) error {
	f.shutdown.Store(true)
	return nil
}

// newFlushHoldingProvider builds a provider whose trace signal holds flushes on a
// flushHoldingSpanProcessor with room for flushes entries.
func newFlushHoldingProvider(flushes int) (*provider, *flushHoldingSpanProcessor) {
	sp := &flushHoldingSpanProcessor{entered: make(chan struct{}, flushes)}
	opts := signalOptions{trace: []sdktrace.TracerProviderOption{sdktrace.WithSpanProcessor(sp)}}
	p := opts.provider()
	p.config.Shutdown.Timeout = overlapShutdownBound
	return p, sp
}

func TestProviderShutdownCancelsEveryFlushInFlight(t *testing.T) {
	const flushes = 3
	p, sp := newFlushHoldingProvider(flushes)
	flushCtx, cancelFlush := context.WithCancel(context.Background())
	t.Cleanup(cancelFlush)

	results := make([]<-chan error, flushes)
	for i := range results {
		results[i] = startFlush(flushCtx, p)
	}
	for range flushes {
		awaitEntry(t, sp.entered, "a flush never reached the span processor")
	}

	require.NoError(t, shutdownWithinGuard(context.Background(), t, p))

	for i, errCh := range results {
		err := resultWithinGuard(t, errCh, "ForceFlush")
		require.ErrorIs(t, err, context.Canceled, "flush %d", i)
		require.ErrorIs(t, err, errFlushSuperseded, "flush %d", i)
	}
	assert.True(t, sp.shutdown.Load(), "the span processor must be shut down")
}

func TestProviderForceFlushOnceShutdownBeganReturnsAtOnce(t *testing.T) {
	tests := []struct {
		name string
		// finished lets the shutdown return before the flush starts.
		finished bool
	}{
		{name: "during_shutdown"},
		{name: "after_shutdown", finished: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			release := make(chan struct{})
			var opts signalOptions
			opts.addFake(t, "trace", func(context.Context) error {
				calls.Add(1)
				<-release
				return nil
			})
			p := opts.provider()

			shutdown := make(chan error, 1)
			go func() { shutdown <- p.Shutdown(context.Background()) }()
			require.Eventually(t, func() bool { return calls.Load() == 1 },
				signalTestHangGuard, time.Millisecond, "the shutdown never reached the signal")
			if tt.finished {
				close(release)
				require.NoError(t, <-shutdown)
			} else {
				t.Cleanup(func() { close(release) })
			}

			err := resultWithinGuard(t, startFlush(context.Background(), p), "ForceFlush")

			require.ErrorIs(t, err, errFlushSuperseded)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// TestProviderForceFlushRacingShutdown starts a flush and a shutdown together. One
// admitted before the shutdown's cancel is canceled, and one refused never reaches
// a signal; either returns errFlushSuperseded. A flush admitted after the cancel
// would instead return nil from the stopped SDK, or hold its shutdown to the bound.
func TestProviderForceFlushRacingShutdown(t *testing.T) {
	for range 50 {
		p, sp := newFlushHoldingProvider(1)
		flushCtx, cancelFlush := context.WithCancel(context.Background())

		start := make(chan struct{})
		flushed := make(chan error, 1)
		go func() {
			<-start
			flushed <- p.ForceFlush(flushCtx)
		}()
		shutdown := make(chan error, 1)
		go func() {
			<-start
			shutdown <- p.Shutdown(context.Background())
		}()
		close(start)

		require.NoError(t, resultWithinGuard(t, shutdown, "Shutdown"))
		require.ErrorIs(t, resultWithinGuard(t, flushed, "ForceFlush"), errFlushSuperseded)
		assert.True(t, sp.shutdown.Load(), "the span processor must be shut down")
		cancelFlush()
	}
}

func TestProviderForceFlushBeforeShutdownIsUnaffected(t *testing.T) {
	spans := &countingSpanExporter{newExportCounter()}
	bsp := sdktrace.NewBatchSpanProcessor(spans, sdktrace.WithBatchTimeout(time.Hour))
	opts := signalOptions{trace: []sdktrace.TracerProviderOption{sdktrace.WithSpanProcessor(bsp)}}
	p := opts.provider()
	_, span := p.tracerProvider.Tracer("flush").Start(context.Background(), "item")
	span.End()

	require.NoError(t, p.ForceFlush(context.Background()))
	assert.Equal(t, 1, spans.Count())
	p.mu.Lock()
	inFlight := len(p.flushes)
	p.mu.Unlock()
	assert.Zero(t, inFlight, "a returned flush must not stay registered")

	require.NoError(t, p.Shutdown(context.Background()))
}

// TestProviderForceFlushCanceledAfterItsSignalsReturnedIsSuperseded lands the first
// Shutdown's cancel after the flush's signals have returned and before the flush has
// released its registration: the test holds p.mu across that window and cancels the
// registered flushes as Shutdown does in its hold. The flush still reports
// errFlushSuperseded.
func TestProviderForceFlushCanceledAfterItsSignalsReturnedIsSuperseded(t *testing.T) {
	entered := make(chan struct{})
	locked := make(chan struct{})
	var opts signalOptions
	opts.addFake(t, "trace", func(context.Context) error {
		close(entered)
		<-locked
		return nil
	})
	p := opts.provider()

	flushed := startFlush(context.Background(), p)
	awaitEntry(t, entered, "the flush never reached the signal")
	p.mu.Lock()
	close(locked)
	// Let the flush return from its signals and reach its release, which waits for p.mu.
	time.Sleep(20 * time.Millisecond)
	for _, cancelFlush := range p.flushes {
		cancelFlush(errFlushSuperseded)
	}
	p.mu.Unlock()

	err := resultWithinGuard(t, flushed, "ForceFlush")

	require.ErrorIs(t, err, errFlushSuperseded)
	require.ErrorIs(t, err, context.Canceled)
}
