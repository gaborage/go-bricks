package observability

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	select {
	case err := <-errCh:
		return err
	case <-time.After(signalTestHangGuard):
		t.Fatal("Shutdown did not return")
		return nil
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
			var firstErr error
			select {
			case firstErr = <-first:
			case <-time.After(signalTestHangGuard):
				t.Fatal("the first Shutdown did not return")
			}
			require.ErrorIs(t, firstErr, errHeld)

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
