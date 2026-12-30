package messaging

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	retryReadyTimeout = 5 * time.Second
	retryResendDelay  = time.Second
)

func setNotReady(c *AMQPClientImpl) {
	c.m.Lock()
	c.isReady = false
	c.m.Unlock()
}

// newRetryReadyClient builds a ready client with the two delays these tests
// measure. It must run inside a synctest bubble.
func newRetryReadyClient(t *testing.T, ch *fakeChannel) *AMQPClientImpl {
	t.Helper()
	c := newClientWithFakeChannel(t, ch)
	c.readyTimeout = retryReadyTimeout
	c.resendDelay = retryResendDelay
	c.connectionTimeout = defaultConnectionTimeout
	return c
}

func TestPublishRetryWaitsForTheNextChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := &fakeChannel{publishFailuresRemaining: 1}, &fakeChannel{autoAck: true}
		c := newRetryReadyClient(t, first)
		result := publishAsync(t.Context(), c)
		synctest.Wait()
		setNotReady(c)

		time.Sleep(retryResendDelay + retryReadyTimeout/2)
		c.changeChannel(second)
		c.markReady()

		require.NoError(t, <-result)
		assert.Len(t, first.publishedMessages(), 1)
		assert.Len(t, second.publishedMessages(), 1)
	})
}

// TestPublishRetryReadyWaitIsBounded fails the first attempt of a publish whose
// client then never becomes ready again: whichever bound ends the wait, the
// error names it and keeps the failed attempt's cause.
func TestPublishRetryReadyWaitIsBounded(t *testing.T) {
	const early = retryResendDelay + time.Second
	tests := []struct {
		name       string
		configure  func(c *AMQPClientImpl)
		deadline   time.Duration
		closeAfter time.Duration
		want       error
		elapsed    time.Duration
	}{
		{name: "ready_timeout", want: ErrNotConnected, elapsed: retryResendDelay + retryReadyTimeout},
		{name: "ready_wait_disabled", configure: func(c *AMQPClientImpl) { c.readyTimeout = 0 }, want: ErrNotConnected, elapsed: retryResendDelay},
		{name: "publish_timeout", configure: func(c *AMQPClientImpl) { c.publishTimeout = early }, want: context.DeadlineExceeded, elapsed: early},
		{name: "caller_deadline", deadline: early, want: context.DeadlineExceeded, elapsed: early},
		{name: "client_close", closeAfter: early, want: ErrShutdown, elapsed: early},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ch := &fakeChannel{publishFailuresRemaining: 1}
				c := newRetryReadyClient(t, ch)
				log := newRecordingLogger()
				c.log = log
				if tc.configure != nil {
					tc.configure(c)
				}
				ctx := t.Context()
				if tc.deadline > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.deadline)
					defer cancel()
				}

				start := time.Now()
				result := publishAsync(ctx, c)
				synctest.Wait()
				setNotReady(c)
				if tc.closeAfter > 0 {
					time.Sleep(tc.closeAfter)
					_ = c.Close()
				}
				err := <-result

				require.ErrorIs(t, err, tc.want)
				require.ErrorIs(t, err, errFakePublishTransient, "the failed attempt's cause must survive")
				assert.Equal(t, tc.elapsed, time.Since(start))
				if errors.Is(tc.want, ErrNotConnected) {
					line := log.Line(t, "AMQP client not ready, message not published")
					assert.Equal(t, []string{errFakePublishTransient.Error()}, line.Values("error"))
				}
				assert.Len(t, ch.publishedMessages(), 1)
			})
		})
	}
}

// TestPublishRetryIsNotSentWithTooLittleDeadlineLeftAfterTheReadyWait has a retry
// that could still be confirmed when it starts waiting for a channel, and no
// longer can when it gets one: sending it would only risk a duplicate.
func TestPublishRetryIsNotSentWithTooLittleDeadlineLeftAfterTheReadyWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := &fakeChannel{}
		c := newRetryReadyClient(t, ch)
		ctx, cancel := context.WithTimeout(t.Context(), 2*c.connectionTimeout+retryReadyTimeout/2)
		defer cancel()

		result := publishAsync(ctx, c)
		synctest.Wait()
		setNotReady(c)
		time.Sleep(c.connectionTimeout + retryReadyTimeout*3/4)
		c.markReady()

		err := <-result
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, ErrPublishConfirmTimeout)
		require.NoError(t, ctx.Err(), "the retry must be refused before the deadline fires")
		assert.Len(t, ch.publishedMessages(), 1)
	})
}

// TestPublishAttemptSharesOneReadyWaitAcrossFlaps loses readiness while a first
// attempt is queued on the publish slot, then flaps once more: the attempt
// waits instead of failing at once, and the flap does not restart its bound.
func TestPublishAttemptSharesOneReadyWaitAcrossFlaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := &fakeChannel{autoAck: true}
		c := newRetryReadyClient(t, ch)

		release := holdSlot(t, c)
		result := publishAsync(t.Context(), c)
		synctest.Wait()
		setNotReady(c)
		start := time.Now()
		release()
		time.Sleep(retryReadyTimeout / 2)

		release = holdSlot(t, c)
		c.markReady()
		time.Sleep(2 * readinessCheckInterval) // the wait ends and queues on the held slot
		setNotReady(c)
		release()

		err := <-result
		require.ErrorIs(t, err, ErrNotConnected)
		assert.Equal(t, retryReadyTimeout, time.Since(start))
		assert.Empty(t, ch.publishedMessages())
	})
}
