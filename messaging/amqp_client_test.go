package messaging

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/credurl"
	"github.com/gaborage/go-bricks/internal/publishdoor"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging/internal/tracking"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	gbtesting "github.com/gaborage/go-bricks/testing"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	confirmFailedMsg = "confirm failed"
	amqpHost         = "amqp://localhost"
	dialFailMsg      = "dial fail"
)

// fakeConnAdapter satisfies amqpConnection but never opens a channel
type fakeConnAdapter struct {
	notifyCloseCh chan *amqp.Error
	closeErr      error
}

func (f *fakeConnAdapter) Channel() (amqpChannel, error) {
	return nil, errors.New("adapter opens no channel")
}

func (f *fakeConnAdapter) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	f.notifyCloseCh = c
	return c
}
func (f *fakeConnAdapter) Close() error { return f.closeErr }

// errFakePublishTransient is what publishFailuresRemaining returns — a retryable
// publish error, distinct from the nack and confirm-timeout causes.
var errFakePublishTransient = errors.New("fake: transient publish failure")

type fakeChannel struct {
	confirmErr      error
	qosErr          error
	publishErr      error
	consumeCh       chan amqp.Delivery
	endDeliveries   sync.Once // a second broker close must not close consumeCh again
	consumeErr      error
	qDeclareErr     error
	exDeclareErr    error
	bindErr         error
	closeErr        error
	notifyCloseCh   chan *amqp.Error
	notifyConfirmCh chan amqp.Confirmation
	notifyReturnCh  chan amqp.Return
	// unroutableRemaining answers that many successful Mandatory publishes with
	// basic.return then basic.ack for the same tag, as a broker does.
	unroutableRemaining int
	// returnNonMandatory lets unroutableRemaining answer a non-mandatory publish
	// with a return too, which no broker sends, so a test can prove the client
	// ignores a return it did not ask for.
	returnNonMandatory bool
	// autoAck acks every other successful publish from inside the fake, so the
	// external ack helpers must not also ack it.
	autoAck bool
	// publishings records every amqp.Publishing the client handed over, in
	// attempt order, so a retry test can compare one attempt against the next
	// instead of only seeing the last one. Read through publishedMessages or
	// lastPublishedMessage, never directly.
	publishings     []amqp.Publishing
	lastPublishArgs struct {
		exchange, key        string
		mandatory, immediate bool
	}
	exVerifyErr      error
	declaredQueue    string
	declaredExchange string
	verifiedExchange string
	boundQueue       struct{ q, ex, rk string }
	gotQueueArgs     amqp.Table
	gotExchangeArgs  amqp.Table
	gotBindingArgs   amqp.Table
	gotConsumeArgs   amqp.Table
	// Signal channel for test coordination
	publishAttemptSignal chan struct{}
	// publishAttempts counts every call, including the failed ones that consume no
	// delivery tag. A retry test that wants "how many attempts happened" must read
	// this, not nextDeliveryTag.
	publishAttempts uint64
	// publishFailuresRemaining fails exactly that many attempts before letting
	// one through, so a retry test does not have to clear publishErr from a
	// second goroutine and hope the clear lands before the next attempt. It
	// overrides publishErr for those attempts, so set one or the other and never
	// both — a leftover publishErr keeps failing after the count runs out, which
	// newClientWithFakeChannel refuses rather than let a test wait on a success
	// that can no longer happen.
	publishFailuresRemaining int
	// publishSucceeded carries the delivery tag of each successful publish, so a
	// test confirms the tag the fake actually used instead of assuming which
	// attempt won. Buffered by the test; sent non-blocking.
	publishSucceeded chan uint64
	// publishCtxDeadline / publishCtxHasDeadline record what ctx.Deadline() reported
	// on the LAST PublishWithContext call — the only place a test can observe the
	// context publishBytes actually derived (caller deadline, publishTimeout bound,
	// or neither). Read through lastPublishCtxDeadline, never directly.
	publishCtxDeadline    time.Time
	publishCtxHasDeadline bool
	// exDeclareGate parks every ExchangeDeclare inside the fake, so a test can
	// hold a redeclare pass open across a concurrent publish. Nil leaves declares
	// unparked; the gate releases itself on cleanup, so a failed assertion cannot
	// strand the parked goroutine.
	exDeclareGate *testutil.BlockedCreate
	// Mutex to protect concurrent access to fields
	mu sync.RWMutex
	// nextDeliveryTag is incremented by GetNextPublishSeqNo to mimic the
	// broker's monotonic per-channel sequence counter.
	nextDeliveryTag uint64
}

func (f *fakeChannel) Confirm(_ bool) error       { return f.confirmErr }
func (f *fakeChannel) Qos(_, _ int, _ bool) error { return f.qosErr }

//nolint:gocritic // test fake implements interface; signature must match
func (f *fakeChannel) PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error {
	f.mu.Lock()
	f.publishCtxDeadline, f.publishCtxHasDeadline = ctx.Deadline()
	f.publishings = append(f.publishings, msg)
	f.lastPublishArgs = struct {
		exchange, key        string
		mandatory, immediate bool
	}{exchange, key, mandatory, immediate}
	err := f.publishErr
	atomic.AddUint64(&f.publishAttempts, 1)
	if f.publishFailuresRemaining > 0 {
		f.publishFailuresRemaining--
		err = errFakePublishTransient
	}
	// Advance the sequence counter only on a publish that actually reached the
	// broker: amqp091 takes a tag with confirms.publish and hands it straight back
	// with confirms.unpublish when the send fails (channel.go), so a failed attempt
	// consumes no tag and the retry reuses it. Combined with GetNextPublishSeqNo's
	// non-advancing read, this makes our fake reproduce the production race that
	// publishSerial must prevent.
	var tag uint64
	if err == nil {
		tag = atomic.AddUint64(&f.nextDeliveryTag, 1)
		f.answerLocked(&msg, exchange, key, mandatory, tag)
	}

	// Signal that a publish attempt occurred (non-blocking)
	if f.publishAttemptSignal != nil {
		select {
		case f.publishAttemptSignal <- struct{}{}:
		default:
		}
	}
	if err == nil && f.publishSucceeded != nil {
		select {
		case f.publishSucceeded <- tag:
		default:
		}
	}
	f.mu.Unlock()
	return err
}

// answerLocked plays the broker's replies to a publish that reached it. Callers
// hold f.mu.
func (f *fakeChannel) answerLocked(msg *amqp.Publishing, exchange, key string, mandatory bool, tag uint64) {
	ack := amqp.Confirmation{DeliveryTag: tag, Ack: true}
	if (mandatory || f.returnNonMandatory) && f.unroutableRemaining > 0 {
		f.unroutableRemaining--
		if f.notifyReturnCh != nil {
			f.notifyReturnCh <- amqp.Return{
				ReplyCode:  amqp.NoRoute,
				ReplyText:  "NO_ROUTE",
				Exchange:   exchange,
				RoutingKey: key,
				MessageId:  msg.MessageId,
				Body:       msg.Body,
			}
		}
		f.notifyConfirmCh <- ack
		return
	}
	if f.autoAck {
		f.notifyConfirmCh <- ack
	}
}

// returnListener is the channel the client registered with NotifyReturn, or
// nil when it registered none.
func (f *fakeChannel) returnListener() chan amqp.Return {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.notifyReturnCh
}

// publishedMessages returns every publishing the client sent, in attempt order.
// The slice is the caller's; the Headers map inside each entry is not, and the
// hoist in #1546 means every entry of one publish shares that one map.
func (f *fakeChannel) publishedMessages() []amqp.Publishing {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return slices.Clone(f.publishings)
}

// lastPublishedMessage returns the most recent publishing, and whether the
// client published at all.
func (f *fakeChannel) lastPublishedMessage() (msg amqp.Publishing, ok bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if len(f.publishings) == 0 {
		return amqp.Publishing{}, false
	}
	return f.publishings[len(f.publishings)-1], true
}

// lastPublishCtxDeadline reports the deadline the client's derived context carried
// into the most recent publish attempt, and whether it had one at all.
func (f *fakeChannel) lastPublishCtxDeadline() (deadline time.Time, ok bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.publishCtxDeadline, f.publishCtxHasDeadline
}

func (f *fakeChannel) Consume(_, _ string, _, _, _, _ bool, args amqp.Table) (<-chan amqp.Delivery, error) {
	f.gotConsumeArgs = args
	return f.consumeCh, f.consumeErr
}

func (f *fakeChannel) QueueDeclare(name string, _, _, _, _ bool, args amqp.Table) (amqp.Queue, error) {
	f.declaredQueue = name
	f.gotQueueArgs = args
	return amqp.Queue{Name: name}, f.qDeclareErr
}

func (f *fakeChannel) ExchangeDeclare(name, _ string, _, _, _, _ bool, args amqp.Table) error {
	f.declaredExchange = name
	f.gotExchangeArgs = args
	if f.exDeclareGate != nil {
		f.exDeclareGate.Arrive()
	}
	return f.exDeclareErr
}

func (f *fakeChannel) ExchangeDeclarePassive(name, _ string, _, _, _, _ bool, _ amqp.Table) error {
	f.verifiedExchange = name
	var refusal *amqp.Error
	if errors.As(f.exVerifyErr, &refusal) {
		f.closeFromBroker(refusal)
	}
	return f.exVerifyErr
}

// closeFromBroker ends the channel as a channel-level exception does: the close
// listener gets the reason, and the consumer's deliveries end.
func (f *fakeChannel) closeFromBroker(reason *amqp.Error) {
	select {
	case f.notifyCloseCh <- reason:
	default:
		return // no listener, or already closed
	}
	if f.consumeCh != nil {
		f.endDeliveries.Do(func() { close(f.consumeCh) })
	}
}

func (f *fakeChannel) QueueBind(name, key, exchange string, _ bool, args amqp.Table) error {
	f.boundQueue = struct{ q, ex, rk string }{name, exchange, key}
	f.gotBindingArgs = args
	return f.bindErr
}

func (f *fakeChannel) NotifyClose(c chan *amqp.Error) chan *amqp.Error { f.notifyCloseCh = c; return c }

// GetNextPublishSeqNo mimics amqp091.Channel.GetNextPublishSeqNo: returns
// (currentCount + 1) WITHOUT advancing. Only a publish that reaches the broker
// advances the counter, inside PublishWithContext. This is the exact race window
// that AMQPClientImpl.publishSerial closes — two concurrent callers see the same
// "next" value here unless serialized externally.
func (f *fakeChannel) GetNextPublishSeqNo() uint64 {
	return atomic.LoadUint64(&f.nextDeliveryTag) + 1
}

func (f *fakeChannel) NotifyPublish(confirm chan amqp.Confirmation) chan amqp.Confirmation {
	f.notifyConfirmCh = confirm
	return confirm
}

func (f *fakeChannel) NotifyReturn(c chan amqp.Return) chan amqp.Return {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifyReturnCh = c
	return c
}

func (f *fakeChannel) Close() error { return f.closeErr }

// sendConfirmsAfterEachAttempt arranges for each given Confirmation to be sent
// to c.notifyConfirm AFTER its corresponding PublishWithContext call fires on ch.
// This is the W3-D-era replacement for "send confirm BEFORE publish runs" — the
// dispatcher now drops unmatched DeliveryTag confirmations, so the publish must
// have called channel.GetNextPublishSeqNo() and registered its pending entry
// before the confirm arrives. The fake's publishAttemptSignal fires after each
// PublishWithContext, providing the synchronization point.
//
// Caller must NOT pre-set ch.publishAttemptSignal — this helper owns it. The
// helper consumes len(confs) signals; tests must trigger that many publish
// attempts or risk goroutine leak.
//
// Each Confirmation is paired with an ATTEMPT, which is the same thing as a
// delivery tag only while every attempt reaches the broker: a failed publish
// consumes no tag, so one failure shifts every later attempt's tag down by one
// and the hardcoded tags here stop matching. Rather than let that surface as a
// confirmation nobody claims — the hang this fake's tag model was corrected to
// prevent — refuse the combination outright; use ackNextSuccessfulPublish, which
// reads the tag off the fake instead of predicting it.
func sendConfirmsAfterEachAttempt(t *testing.T, c *AMQPClientImpl, ch *fakeChannel, confs ...amqp.Confirmation) {
	t.Helper()
	ch.mu.Lock()
	if ch.publishAttemptSignal != nil {
		ch.mu.Unlock()
		t.Fatalf("ch.publishAttemptSignal already set; use manual coordination instead")
	}
	if ch.publishErr != nil || ch.publishFailuresRemaining > 0 {
		ch.mu.Unlock()
		t.Fatalf("attempt-indexed confirmations cannot be paired with failing publishes; use ackNextSuccessfulPublish")
	}
	sig := make(chan struct{}, len(confs)+1)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()
	go func() {
		for _, conf := range confs {
			<-sig
			c.notifyConfirm <- conf
		}
	}()
}

// ackNextSuccessfulPublish acks whichever DeliveryTag the fake's next successful
// publish actually used, so a retry test never has to guess which attempt won or
// how many tags the failures consumed. Both the receive and the send select on
// ctx: a run whose publish never succeeds must not leave the goroutine blocked on
// a send nobody reads. Give ctx a deadline, or a tag mismatch hangs until the
// package timeout, which reports no useful location.
//
// Caller must NOT pre-set ch.publishSucceeded — this helper owns it.
func ackNextSuccessfulPublish(ctx context.Context, t *testing.T, c *AMQPClientImpl, ch *fakeChannel) {
	t.Helper()
	ackNextSuccessfulPublishAfter(ctx, t, c, ch, 0)
}

// ackNextSuccessfulPublishAfter is ackNextSuccessfulPublish with the ACK held
// back by delay, for a test that needs the confirmation to land at a chosen
// point inside a deadline rather than immediately. A zero delay is the plain
// helper's behavior. The wait is cancelable, so an abandoned test does not leave
// a timer-bound goroutine behind.
func ackNextSuccessfulPublishAfter(ctx context.Context, t *testing.T, c *AMQPClientImpl, ch *fakeChannel, delay time.Duration) {
	t.Helper()
	ch.mu.Lock()
	if ch.publishSucceeded != nil {
		ch.mu.Unlock()
		t.Fatalf("ch.publishSucceeded already set; use manual coordination instead")
	}
	succeeded := make(chan uint64, 1)
	ch.publishSucceeded = succeeded
	ch.mu.Unlock()
	go func() {
		select {
		case tag := <-succeeded:
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return
				}
			}
			select {
			case c.notifyConfirm <- amqp.Confirmation{Ack: true, DeliveryTag: tag}:
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
	}()
}

// Helper to build a client with fake channel.
// Uses changeChannel() so the production notify-wiring and confirm-dispatcher
// goroutine are active — tests that need to drive ACKs send to ch.notifyConfirmCh
// (captured by fakeChannel.NotifyPublish during changeChannel). Registers a
// t.Cleanup that calls Close() so the dispatcher goroutine spawned by
// changeChannel doesn't leak across tests in the suite.
func newClientWithFakeChannel(t *testing.T, ch amqpChannel) *AMQPClientImpl {
	t.Helper()
	if fake, ok := ch.(*fakeChannel); ok && fake.publishErr != nil && fake.publishFailuresRemaining > 0 {
		t.Fatalf("publishErr and publishFailuresRemaining are mutually exclusive; publishErr keeps failing once the count runs out")
	}
	c := &AMQPClientImpl{
		m:                 &sync.RWMutex{},
		log:               &stubLogger{},
		connectionTimeout: 15 * time.Millisecond,
		resendDelay:       5 * time.Millisecond,
		reInitDelay:       5 * time.Millisecond,
		reconnectDelay:    5 * time.Millisecond,
		done:              make(chan bool),
		isReady:           true,
	}
	c.changeChannel(ch)
	t.Cleanup(func() {
		// Stop the dispatcher goroutine spawned by changeChannel. Some tests
		// close c.done directly without going through Close() — guard against
		// double-close by checking the channel state first.
		select {
		case <-c.done:
			// already closed by the test itself; nothing to do
		default:
			_ = c.Close()
		}
	})
	return c
}

// newClientAwaitingConfirm is newClientWithFakeChannel for a test whose success rides
// on one ACK. The helper's 15ms confirm wait loses to a scheduler stall: the attempt
// times out, the retry takes a tag nothing acks, and with no attempt ceiling and no
// deadline the loop spun until the package timeout (ci-v2 run 35490776633). A 5s wait
// widens that window 333x and the returned 5s ctx bounds the failure path, so a stall
// that still outlasts it fails at about 5s instead of hanging. Timeout-path tests keep
// the 15ms wait.
func newClientAwaitingConfirm(t *testing.T, ch *fakeChannel) (*AMQPClientImpl, context.Context) {
	t.Helper()
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c, ctx
}

// stubConn implements amqpConnection for connect() tests
type stubConn struct{}

func (stubConn) Channel() (amqpChannel, error)                   { return nil, errors.New("no channel") }
func (stubConn) NotifyClose(c chan *amqp.Error) chan *amqp.Error { return c }
func (stubConn) Close() error                                    { return nil }

// ===== Tests exercising amqp_client.go via seam =====

func TestAMQPClientIsReadyToggle(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}}
	if c.IsReady() {
		t.Fatalf("expected not ready")
	}
	c.m.Lock()
	c.isReady = true
	c.m.Unlock()
	if !c.IsReady() {
		t.Fatalf("expected ready")
	}
}

// TestComputeBackoffBoundsAndExponentialGrowth verifies the full-jitter exponential
// backoff helper: result is always in [0, min(base*2^attempt, cap)) so the upper
// bound grows with attempt count but each actual wait is a uniform sample below it.
// This is the W3-D fix for the previously-linear reconnectDelay that caused
// thundering herd on broker recovery after extended outages.
func TestComputeBackoffBoundsAndExponentialGrowth(t *testing.T) {
	base := 1 * time.Second
	maxDelay := 60 * time.Second

	tests := []struct {
		name        string
		attempt     int
		wantUpperNS int64
	}{
		{"attempt_0_upper_is_base", 0, int64(1 * time.Second)},
		{"attempt_1_upper_is_2x_base", 1, int64(2 * time.Second)},
		{"attempt_3_upper_is_8x_base", 3, int64(8 * time.Second)},
		{"attempt_5_upper_is_32x_base", 5, int64(32 * time.Second)},
		{"attempt_6_capped_at_max", 6, int64(60 * time.Second)},
		{"attempt_100_still_capped_at_max", 100, int64(60 * time.Second)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Sample many times to catch boundary violations
			for range 200 {
				got := computeBackoff(base, maxDelay, tc.attempt)
				if int64(got) < 0 {
					t.Fatalf("backoff must be non-negative, got %v", got)
				}
				if int64(got) >= tc.wantUpperNS {
					t.Fatalf("backoff %v exceeded upper bound %v at attempt=%d",
						got, time.Duration(tc.wantUpperNS), tc.attempt)
				}
			}
		})
	}
}

// TestComputeBackoffHandlesDegenerateInputs covers the defensive defaults:
// zero/negative base or cap fall back to package defaults; cap < base clamps cap.
func TestComputeBackoffHandlesDegenerateInputs(t *testing.T) {
	// Zero base falls back to defaultReconnectDelay (5s); attempt=0 → upper = 5s.
	got := computeBackoff(0, 60*time.Second, 0)
	if got >= 5*time.Second {
		t.Errorf("zero base should default to 5s upper, got %v", got)
	}

	// Zero cap falls back to defaultReconnectMaxDelay (60s); large attempt should still cap.
	for range 50 {
		got = computeBackoff(1*time.Second, 0, 100)
		if got >= 60*time.Second {
			t.Errorf("zero cap should default to 60s, got %v", got)
		}
	}

	// cap < base: cap clamps up to base; attempt=0 upper = base.
	for range 50 {
		got = computeBackoff(5*time.Second, 1*time.Second, 0)
		if got >= 5*time.Second {
			t.Errorf("cap<base should clamp cap=base, expected upper=5s, got %v", got)
		}
	}
}

// TestReconnectBackoffRawDelaySequence pins the pre-jitter series
// computeBackoff samples. Same inputs as the jitter-bound tests above;
// exact durations, not a half-open interval.
func TestReconnectBackoffRawDelaySequence(t *testing.T) {
	base := 1 * time.Second
	maxDelay := 60 * time.Second

	tests := []struct {
		name    string
		base    time.Duration
		max     time.Duration
		attempt int
		want    time.Duration
	}{
		{name: "attempt_0_is_base", base: base, max: maxDelay, attempt: 0, want: base},
		{name: "attempt_1_is_2x_base", base: base, max: maxDelay, attempt: 1, want: 2 * base},
		{name: "attempt_3_is_8x_base", base: base, max: maxDelay, attempt: 3, want: 8 * base},
		{name: "attempt_5_is_32x_base", base: base, max: maxDelay, attempt: 5, want: 32 * base},
		{name: "attempt_6_capped_at_max", base: base, max: maxDelay, attempt: 6, want: maxDelay},
		{name: "attempt_100_still_capped_at_max", base: base, max: maxDelay, attempt: 100, want: maxDelay},
		{name: "zero_base_uses_package_default", base: 0, max: maxDelay, attempt: 0, want: defaultReconnectDelay},
		{name: "zero_cap_uses_package_default", base: base, max: 0, attempt: 100, want: defaultReconnectMaxDelay},
		{name: "cap_below_base_clamps_up", base: 5 * time.Second, max: time.Second, attempt: 0, want: 5 * time.Second},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, reconnectBackoff(tc.base, tc.max, tc.attempt))
		})
	}
}

// TestPublishConfirmsRoutedByDeliveryTag is the headline regression test for
// Fix #3 in the W3-D bundle. Pre-fix, all publishes shared a single buffered
// notifyConfirm channel — whichever publish read first claimed the next ACK
// regardless of which DeliveryTag it carried. Two concurrent publishes could
// see each other's confirmations.
//
// Post-fix, each publish registers its expected DeliveryTag in pendingPublishes
// and a dispatcher goroutine routes confirms to the matching pending entry.
// The test fires two publishes serially (so DeliveryTags 1 and 2 are deterministic),
// then sends ACKs in REVERSE order (tag 2 before tag 1) — both publishes must
// still resolve correctly, proving the routing is keyed by tag not by arrival.
// awaitPublishAttempt waits for the fake channel to report that a publish
// actually reached it.
//
// Bounded deliberately. A bare `<-sig` on the test goroutine turns any change
// that stops a publish from reaching the channel — a guard that refuses a valid
// destination, an early return that skips the attempt — into a HANG until the
// package timeout, rather than the failure it is. The mutation gate sees that as
// TIMED OUT, which is not a verdict: the mutants at publish_destination.go's
// length check and at publishBytes's prologue error branch both survived
// review as timeouts for exactly this reason (#1123).
func awaitPublishAttempt(t *testing.T, sig <-chan struct{}) {
	t.Helper()
	select {
	case <-sig:
	case <-time.After(2 * time.Second):
		t.Fatal("no publish attempt reached the channel")
	}
}

func TestPublishConfirmsRoutedByDeliveryTag(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)

	// Coordinate via publishAttemptSignal so we know both publishes have
	// registered their tags before we send confirmations.
	ch.mu.Lock()
	sig := make(chan struct{}, 4)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()

	resultA := make(chan error, 1)
	resultB := make(chan error, 1)

	// Publish A — will get DeliveryTag=1
	go func() {
		resultA <- c.publishBytes(ctx,
			publishOptions{Exchange: "ex", RoutingKey: "a"}, []byte("A"))
	}()
	awaitPublishAttempt(t, sig) // A's PublishWithContext fired → tag 1 registered

	// Publish B — will get DeliveryTag=2
	go func() {
		resultB <- c.publishBytes(ctx,
			publishOptions{Exchange: "ex", RoutingKey: "b"}, []byte("B"))
	}()
	awaitPublishAttempt(t, sig) // B's PublishWithContext fired → tag 2 registered

	// Send ACKs OUT OF ORDER. Pre-fix this would have made A claim B's ACK
	// (and vice versa); post-fix the dispatcher routes by DeliveryTag.
	c.notifyConfirm <- amqp.Confirmation{Ack: true, DeliveryTag: 2}
	c.notifyConfirm <- amqp.Confirmation{Ack: true, DeliveryTag: 1}

	// Both should succeed.
	select {
	case errA := <-resultA:
		if errA != nil {
			t.Fatalf("publish A expected success, got %v", errA)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("publish A timed out waiting for its DeliveryTag=1 ACK")
	}
	select {
	case errB := <-resultB:
		if errB != nil {
			t.Fatalf("publish B expected success, got %v", errB)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("publish B timed out waiting for its DeliveryTag=2 ACK")
	}
}

// TestPublishConcurrentNoTagCollision guards a race between
// channel.GetNextPublishSeqNo and pendingPublishes.Store across concurrent
// publishers. amqp091 takes its own lock around GetNextPublishSeqNo and
// PublishWithContext separately — without our publishSerial mutex, two
// goroutines can both see the same "next" sequence number, both register
// pendingPublishes[N], and end up consuming each other's (or no) confirmations.
//
// With the publishSerial fix in place, N concurrent publishes must each
// register a distinct tag (1..N) and receive their own confirmation in any
// arrival order. Run under -race; without the fix this test deadlocks (one
// publisher's chan is overwritten, never receives) or returns a false success
// (the wrong publisher gets the ACK).
func TestPublishConcurrentNoTagCollision(t *testing.T) {
	const N = 16

	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	// The default helper sets connectionTimeout=15ms — too aggressive when we
	// want to send N ACKs after a small settle delay. Give the publishers room
	// to actually receive their per-tag confirmation before retry-on-timeout.
	c.connectionTimeout = 5 * time.Second

	// Deterministic synchronization: wait until each publisher has actually
	// reached PublishWithContext (and therefore registered its tag) before
	// feeding ACKs. Without this, a time.Sleep-based settle delay races
	// with goroutine scheduling — the publishers might not all have entered
	// publishSerial yet when ACKs start flowing, and unmatched ACKs are
	// dropped by the dispatcher.
	ch.mu.Lock()
	sig := make(chan struct{}, N)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()

	results := make(chan error, N)
	startBarrier := make(chan struct{})

	// Launch N publishers; they all unblock simultaneously on `startBarrier` close.
	for i := 0; i < N; i++ {
		go func() {
			<-startBarrier
			results <- c.publishBytes(context.Background(),
				publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
		}()
	}
	close(startBarrier)

	// Feed N ACKs into the dispatcher, but only after all N publishers have
	// fired their PublishWithContext (and thus registered their tag under
	// publishSerial). With the fix each one is registered under a unique
	// tag in [1..N] before the next claims a tag.
	go func() {
		for i := 0; i < N; i++ {
			<-sig
		}
		for i := uint64(1); i <= N; i++ {
			c.notifyConfirm <- amqp.Confirmation{Ack: true, DeliveryTag: i}
		}
	}()

	for i := 0; i < N; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("publisher %d failed: %v", i, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("publisher %d timed out — likely tag-collision race", i)
		}
	}
}

// TestPublishStaleConfirmFromOldChannelDoesNotRouteToNewPublisher guards the
// most consequential W3-D bug, caught by CodeRabbit on PR #459 review:
//
// Per amqp091 + RabbitMQ semantics, each new channel restarts its DeliveryTag
// sequence at 1. The previous channel's dispatcher (still running until its
// notify channel closes during channel teardown) can deliver late
// confirmations whose tags collide with tags already registered against the
// NEW channel. If pendingPublishes is keyed only by DeliveryTag, that late
// confirm hits a publish from the new channel and routes the wrong ACK —
// which propagates to outbox/relay.go marking events as published when they
// weren't. The fix scopes pendingPublishes by (generation, DeliveryTag).
//
// This test simulates the worst case: a publisher registers tag 1 against
// channel 1, then channel 1 is replaced (rotating generation), then a NEW
// publisher registers tag 1 against channel 2. A "late" confirm for tag 1
// from the OLD channel's dispatcher must NOT resolve the NEW publisher.
func TestPublishStaleConfirmFromOldChannelDoesNotRouteToNewPublisher(t *testing.T) {
	ch1 := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch1)

	// Capture the channel-1 dispatcher's source channel BEFORE rotation
	// (so we can manually feed it a late confirm after changeChannel).
	c.m.RLock()
	gen1NotifyConfirm := c.notifyConfirm
	c.m.RUnlock()

	// Rotate to channel 2.
	ch2 := &fakeChannel{}
	c.changeChannel(ch2)

	// New publisher registers against channel 2; its expected tag is 1
	// (channel 2's broker session starts fresh).
	confirmCh2 := make(chan publishConfirm, 1)
	c.publishSerial.acquireUncond()
	c.m.RLock()
	channel2 := c.channel
	gen2 := c.generation
	c.m.RUnlock()
	tag2 := channel2.GetNextPublishSeqNo()
	if tag2 != 1 {
		t.Fatalf("expected channel 2 to start at tag 1, got %d", tag2)
	}
	key2 := confirmKey{generation: gen2, tag: tag2}
	c.pendingPublishes.Store(key2, &pendingPublish{confirm: confirmCh2})
	c.publishSerial.release()

	// Inject a "late" confirm for tag 1 into the OLD generation's notify
	// channel. The OLD dispatcher (pinned to gen1) reads it and looks up
	// (gen1, 1) — which does not exist (drained on rotation). The NEW
	// publisher's entry (gen2, 1) MUST remain untouched.
	gen1NotifyConfirm <- amqp.Confirmation{DeliveryTag: 1, Ack: true}

	// Verify the new publisher's per-publish channel got NO confirm.
	// Use a short timeout because if the bug exists, the confirm arrives
	// promptly; the absence of a confirm in that window is the success
	// condition.
	select {
	case got := <-confirmCh2:
		t.Fatalf("stale confirm from old generation routed to new publisher: got %+v", got)
	case <-time.After(50 * time.Millisecond):
		// Expected: nothing arrived; the new publisher's entry is still pending.
	}

	// Sanity: the new entry is still registered.
	if _, ok := c.pendingPublishes.Load(key2); !ok {
		t.Fatal("new publisher's pendingPublishes entry was unexpectedly removed")
	}
}

// TestDispatchConfirmsRecordsAReturnBeforeRoutingItsAck buffers a return and its
// ack back to back before the dispatcher starts, so its first select finds both
// ready and picks one at random. Only draining the returns before routing an ack
// makes the returned outcome certain on every iteration.
func TestDispatchConfirmsRecordsAReturnBeforeRoutingItsAck(t *testing.T) {
	for i := range 50 {
		c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, done: make(chan bool)}
		confirm := make(chan publishConfirm, 1)
		c.trackPending(confirmKey{generation: 1, tag: 1}, &pendingPublish{confirm: confirm, messageID: "m-1"})
		returns := make(chan amqp.Return, 1)
		src := make(chan amqp.Confirmation, 1)
		returns <- amqp.Return{ReplyCode: amqp.NoRoute, ReplyText: "NO_ROUTE", Exchange: "ex", RoutingKey: "rk", MessageId: "m-1"}
		src <- amqp.Confirmation{DeliveryTag: 1, Ack: true}

		go c.dispatchConfirms(src, returns, 1)
		var got publishConfirm
		select {
		case got = <-confirm:
		case <-time.After(2 * time.Second):
			t.Fatal("the ack was never routed")
		}
		close(c.done)

		require.NotNil(t, got.returned, "iteration %d: the ack was routed before its return was recorded", i)
		assert.Equal(t, publishReturn{replyCode: amqp.NoRoute, replyText: "NO_ROUTE", messageID: "m-1"}, *got.returned)
	}
}

// TestPublishNotReadyReturnsErrNotConnected guards the W3-D breaking change:
// pre-fix Publish silently returned nil when the client wasn't ready, dropping
// the message without any error to the caller. Post-fix it returns errNotConnected
// so callers can retry, log, or escalate — same contract as ConsumeFromQueue.
func TestPublishNotReadyReturnsErrNotConnected(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() {
		result <- c.publishBytes(ctx, publishOptions{RoutingKey: "q"}, []byte("x"))
	}()
	err := awaitResult(t, result)
	if !errors.Is(err, errNotConnected) {
		t.Fatalf("expected errNotConnected when not ready, got %v", err)
	}
}

// preparePublishing must derive the X-Request-ID header and the CorrelationId
// property from ONE value. Two derivations one call apart made them disagree on
// every publish out of an HTTP-originated context: the injection rewrote the id,
// the property took the raw context id (#1066). Under ADR-189 that one value is
// the context's own id when it is valid, the traceparent's trace-id otherwise, or
// a fresh id when there is none.
func TestPreparePublishingAlignsCorrelationIDWithRequestIDHeader(t *testing.T) {
	const (
		httpRequestID = "8f14e45f-ea6d-4b7c-9b1e-2c3d4e5f6071"
		inboundParent = "00-abcdefabcdefabcdefabcdefabcdefab-1234567890123456-01"
	)
	inboundTrace := inboundParent[3:35]

	consumeDerived := gobrickstrace.ExtractFromHeaders(context.Background(), amqpHeaderAccessor{
		headers: amqp.Table{gobrickstrace.HeaderTraceParent: inboundParent},
	})

	tests := []struct {
		name string
		ctx  context.Context
		// wantID is the shared id; empty means the emitted traceparent's trace-id.
		wantID string
	}{
		{
			name:   "http_ctx_with_inbound_traceparent",
			ctx:    gobrickstrace.WithTraceParent(gobrickstrace.WithTraceID(context.Background(), httpRequestID), inboundParent),
			wantID: httpRequestID,
		},
		{name: "http_ctx_without_traceparent", ctx: gobrickstrace.WithTraceID(context.Background(), httpRequestID), wantID: httpRequestID},
		// A consume-derived context took its id from the carrier's trace-id, and
		// that id is valid, so it is the one kept.
		{name: "consume_derived_ctx", ctx: consumeDerived, wantID: inboundTrace},
		{name: "bare_ctx", ctx: context.Background()},
		// An id the seam would refuse is replaced by the trace-id rather than
		// emptying the property; with no trace-id to fall back on, see
		// TestPreparePublishingReplacesAnUnvalidatedRequestID.
		{name: "invalid_ctx_id_falls_back_to_trace_id", ctx: gobrickstrace.WithTraceID(context.Background(), strings.Repeat("a", 256))},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := (&AMQPClientImpl{}).preparePublishing(tt.ctx, publishOptions{}, []byte(testMessageBody))

			header, ok := pub.Headers[gobrickstrace.HeaderXRequestID].(string)
			require.True(t, ok, "injection writes the request id as a string")
			assert.Equal(t, header, pub.CorrelationId, "header and property carry the same id")
			assert.Equal(t, pub.CorrelationId, gobrickstrace.ValidateRequestID(pub.CorrelationId),
				"the shared id is itself a valid request id")

			parent, ok := pub.Headers[gobrickstrace.HeaderTraceParent].(string)
			require.True(t, ok, "injection writes the traceparent as a string")
			fields := strings.Split(parent, "-")
			require.Len(t, fields, 4, "a version-00 traceparent has four fields")
			wantID := tt.wantID
			if wantID == "" {
				wantID = fields[1]
			}
			assert.Equal(t, wantID, pub.CorrelationId)
		})
	}
}

// ADR-070's guard on CorrelationId, an AMQP shortstr, still runs, but the
// injection no longer hands it an id it would refuse: amqp091 answers an
// oversized shortstr by tearing down the Connection every publisher in the
// process shares, and an empty property left consumers nothing to join on.
//
// #1121 closed the HEADER door — a caller-supplied traceparent in
// options.Headers is now validated before it is reused — so both shapes below
// arrive through the door that is still open by design: WithTraceParent is
// exported, and a context value the ingress seam never saw is taken as-is.
// Neither traceparent yields a trace-id and the context id is refused, so the
// publish carries a fresh id in both the header and the property.
func TestPreparePublishingReplacesAnUnvalidatedRequestID(t *testing.T) {
	oversized := strings.Repeat("a", 256)

	tests := []struct {
		name        string
		traceparent string
	}{
		{name: "malformed_traceparent", traceparent: "00-zzzz-1234567890123456-01"},
		// Right LENGTH, wrong charset: the extraction requires hex, so it yields
		// no trace-id either.
		{name: "non_hex_trace_id", traceparent: "00-" + strings.Repeat("!", 32) + "-1234567890123456-01"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := gobrickstrace.WithTraceID(context.Background(), oversized)
			ctx = gobrickstrace.WithTraceParent(ctx, tt.traceparent)

			pub := (&AMQPClientImpl{}).preparePublishing(ctx, publishOptions{}, []byte(testMessageBody))

			header, _ := pub.Headers[gobrickstrace.HeaderXRequestID].(string)
			assert.NotEqual(t, oversized, header, "an id the seam refuses never ships")
			assert.NotEmpty(t, gobrickstrace.ValidateRequestID(header), "the fresh id is a valid request id")
			assert.Equal(t, header, pub.CorrelationId, "header and property carry the same id")
		})
	}
}

// TestPreparePublishingRegeneratesAMalformedHeaderTraceParent is #1121 at the
// publish door: application code that hand-sets publishOptions.Headers, and an
// outbox row persisted before the ingress seam existed, both arrive here as a
// pre-set traceparent. A malformed one is discarded rather than re-emitted, so
// the publish ships a well-formed traceparent and an aligned, non-empty
// CorrelationId instead of the empty one the poisoned id used to produce.
func TestPreparePublishingRegeneratesAMalformedHeaderTraceParent(t *testing.T) {
	pub := (&AMQPClientImpl{}).preparePublishing(context.Background(), publishOptions{
		Headers: map[string]any{
			gobrickstrace.HeaderTraceParent: "00-" + strings.Repeat("!", 32) + "-1234567890123456-01",
			gobrickstrace.HeaderTraceState:  "vendor=stale",
		},
	}, []byte(testMessageBody))

	parent, ok := pub.Headers[gobrickstrace.HeaderTraceParent].(string)
	require.True(t, ok, "injection writes the traceparent as a string")
	assert.Equal(t, parent, gobrickstrace.ValidateTraceParent(parent), "the emitted traceparent is well-formed")
	assert.NotEmpty(t, pub.CorrelationId, "the aligned id is usable, so the property carries it")
	assert.Equal(t, pub.Headers[gobrickstrace.HeaderXRequestID], pub.CorrelationId)
	assert.Empty(t, pub.Headers[gobrickstrace.HeaderTraceState],
		"a tracestate written beside a refused traceparent describes a trace this hop is not continuing")
}

func TestPublishBytesAckSuccess(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: true, DeliveryTag: 1},
	)

	if err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg")); err != nil {
		t.Fatalf("publish ack success expected, got %v", err)
	}
}

func TestPublishBytesNackThenCancel(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	ctx, cancel := context.WithCancel(context.Background())

	// First publish gets DeliveryTag=1 (fakeChannel.GetNextPublishSeqNo). Send a
	// NACK for that tag so the publish retries; then cancel from another goroutine.
	// The 2nd publish attempt (tag=2) never receives a confirm — context cancel
	// exits the wait.
	ch.mu.Lock()
	sig := make(chan struct{}, 4)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()

	go func() {
		<-sig // first PublishWithContext fired
		c.notifyConfirm <- amqp.Confirmation{Ack: false, DeliveryTag: 1}
		<-sig // retry PublishWithContext fired
		cancel()
	}()

	if c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg")) == nil {
		t.Fatalf("expected context error after cancel")
	}
}

func TestPublishBytesConfirmTimeoutThenCancel(t *testing.T) {
	t.Helper()
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	// No confirmation sent -> timeout branch executed
	// Use timeout context instead of sleep-based cancellation
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	require.ErrorIs(t, err, context.DeadlineExceeded, "the confirmation wait must surface the deadline, not succeed or fail for another reason")
}

func TestConsumeFromQueueSuccess(t *testing.T) {
	deliveries := make(chan amqp.Delivery)
	close(deliveries)
	ch := &fakeChannel{consumeCh: deliveries}
	c := newClientWithFakeChannel(t, ch)
	out, err := c.ConsumeFromQueue(context.Background(), ConsumeOptions{Queue: "q"})
	if err != nil || out == nil {
		t.Fatalf("unexpected consume err=%v ch=%v", err, out)
	}
}

func TestDeclareExchangeQueueBindSuccess(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	if err := c.DeclareQueue(context.Background(), &QueueDeclaration{Name: "q", Durable: true}); err != nil {
		t.Fatalf("DeclareQueue err=%v", err)
	}
	if err := c.DeclareExchange(context.Background(), &ExchangeDeclaration{Name: "ex", Type: ExchangeTypeTopic, Durable: true}); err != nil {
		t.Fatalf("DeclareExchange err=%v", err)
	}
	if err := c.BindQueue(context.Background(), &BindingDeclaration{Queue: "q", Exchange: "ex", RoutingKey: "rk"}); err != nil {
		t.Fatalf("BindQueue err=%v", err)
	}
}

// TestAMQPClientDeclareExchangeVerifiesAnExternalExchange pins the door ADR-119
// adds: a Passive declaration is VERIFIED with a passive exchange.declare, never
// created, so a service that does not own the exchange cannot race its shape.
func TestAMQPClientDeclareExchangeVerifiesAnExternalExchange(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)

	require.NoError(t, c.DeclareExchange(context.Background(), NewExternalExchange(testExternalExchange)))

	assert.Equal(t, testExternalExchange, ch.verifiedExchange)
	assert.Empty(t, ch.declaredExchange, "an external exchange is never created by this service")
}

// TestAMQPClientDeclareExchangeSurfacesTheBrokersNotFound pins the failure a
// missing external exchange produces: the broker's own 404, reachable with
// errors.As, so the pass ends with the reply code and text rather than a
// framework paraphrase.
func TestAMQPClientDeclareExchangeSurfacesTheBrokersNotFound(t *testing.T) {
	notFound := &amqp.Error{Code: amqp.NotFound, Reason: "no exchange '" + testExternalExchange + "' in vhost '/'"}
	ch := &fakeChannel{exVerifyErr: notFound}
	c := newClientWithFakeChannel(t, ch)

	err := c.DeclareExchange(context.Background(), NewExternalExchange(testExternalExchange))

	require.Error(t, err)
	var amqpErr *amqp.Error
	require.ErrorAs(t, err, &amqpErr)
	assert.Equal(t, amqp.NotFound, amqpErr.Code)
	assert.Contains(t, err.Error(), "no exchange '"+testExternalExchange+"' in vhost '/'")
}

// TestAMQPClientDeclareQueuePassesArgs pins toTable's normalization: a populated
// args map reaches the broker as the equivalent amqp.Table, while nil and empty
// maps both normalize to a nil table (no wire-visible arguments table) so the
// no-args path stays byte-identical to pre-Args behavior. Covers all three
// declare/bind methods since they share the same toTable helper.
func TestAMQPClientDeclareQueuePassesArgs(t *testing.T) {
	wantArgs := map[string]any{"x-dead-letter-exchange": "dlx"}
	wantTable := amqp.Table{"x-dead-letter-exchange": "dlx"}

	tests := []struct {
		name string
		args map[string]any
		want amqp.Table
	}{
		{"populated_map", wantArgs, wantTable},
		{"nil_map", nil, nil},
		{"empty_map", map[string]any{}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ch := &fakeChannel{}
			c := newClientWithFakeChannel(t, ch)

			require.NoError(t, c.DeclareQueue(context.Background(), &QueueDeclaration{Name: "q", Durable: true, Args: tt.args}))
			require.NoError(t, c.DeclareExchange(context.Background(), &ExchangeDeclaration{Name: "ex", Type: ExchangeTypeTopic, Durable: true, Args: tt.args}))
			require.NoError(t, c.BindQueue(context.Background(), &BindingDeclaration{Queue: "q", Exchange: "ex", RoutingKey: "rk", Args: tt.args}))

			assert.Equal(t, tt.want, ch.gotQueueArgs)
			assert.Equal(t, tt.want, ch.gotExchangeArgs)
			assert.Equal(t, tt.want, ch.gotBindingArgs)
		})
	}
}

// TestAMQPClientDeclareCanceledContext pins the ctx pre-flight: a canceled
// context fails each declare/bind before any broker call is made.
func TestAMQPClientDeclareCanceledContext(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.ErrorIs(t, c.DeclareQueue(ctx, &QueueDeclaration{Name: "q", Durable: true}), context.Canceled)
	require.ErrorIs(t, c.DeclareExchange(ctx, &ExchangeDeclaration{Name: "ex", Type: ExchangeTypeTopic, Durable: true}), context.Canceled)
	require.ErrorIs(t, c.BindQueue(ctx, &BindingDeclaration{Queue: "q", Exchange: "ex", RoutingKey: "rk"}), context.Canceled)
	assert.Empty(t, ch.declaredQueue, "no broker call after cancellation")
	assert.Empty(t, ch.declaredExchange, "no broker call after cancellation")
	assert.Zero(t, ch.boundQueue, "no broker call after cancellation")
}

func TestCloseChannelAndConnectionErrors(t *testing.T) {
	ch := &fakeChannel{closeErr: errors.New("channel close failed")}
	c := newClientWithFakeChannel(t, ch)
	c.m.Lock()
	c.isReady = true
	c.m.Unlock()
	c.connection = &fakeConnAdapter{closeErr: errors.New("connection close failed")}
	if c.Close() == nil {
		t.Fatalf("expected close error from channel close")
	}
}

func TestChangeConnectionAndChannelSetupNotifications(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}
	fc := &fakeConnAdapter{}
	c.changeConnection(fc)
	if c.notifyConnClose == nil {
		t.Fatalf("expected notifyConnClose initialized")
	}
	fch := &fakeChannel{}
	c.changeChannel(fch)
	if c.notifyChanClose == nil || c.notifyConfirm == nil {
		t.Fatalf("expected notification channels initialized")
	}
}

// TestAMQPClientChannelGenerationTracksReadyIncarnation pins the accessor the
// registry's redeclare guard reads: one generation per channel incarnation,
// reported together with whether that incarnation is ready, and readable
// concurrently with a channel rotation (the race detector is the assertion).
func TestAMQPClientChannelGenerationTracksReadyIncarnation(t *testing.T) {
	c := newClientWithFakeChannel(t, &fakeChannel{})
	gen, ready := c.channelGeneration()
	assert.Equal(t, uint64(1), gen)
	assert.True(t, ready)

	c.m.Lock()
	c.isReady = false
	c.m.Unlock()

	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				c.channelGeneration()
			}
		}
	}()
	for range 20 {
		c.changeChannel(&fakeChannel{})
	}
	close(stop)
	<-stopped

	gen, ready = c.channelGeneration()
	assert.Equal(t, uint64(21), gen)
	assert.False(t, ready)
}

// requireBroadcastOpen reads a broadcast channel's state without waiting, so the
// assertion is the state at the call and not a race with whatever runs next.
func requireBroadcastOpen(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal("broadcast channel was closed")
	default:
	}
}

// requireBroadcastClosed is requireBroadcastOpen's opposite, read the same way.
func requireBroadcastClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	default:
		t.Fatal("broadcast channel was not closed")
	}
}

// TestAMQPClientChannelReadyNotifyWakesOnEveryReadyChannel pins the broadcast the
// registry's redeclare observer waits on: rotating the channel alone wakes nobody
// (the generation moved but the client is not ready on it yet), becoming ready
// closes the channel every waiter holds, and the next ask hands out a fresh one.
func TestAMQPClientChannelReadyNotifyWakesOnEveryReadyChannel(t *testing.T) {
	c := newClientWithFakeChannel(t, &fakeChannel{})
	ready, open := c.channelReadyNotify()
	require.True(t, open)
	requireBroadcastOpen(t, ready)

	c.changeChannel(&fakeChannel{})
	requireBroadcastOpen(t, ready)
	c.markReady()
	requireBroadcastClosed(t, ready)

	next, open := c.channelReadyNotify()
	require.True(t, open)
	requireBroadcastOpen(t, next)
}

// TestAMQPClientChannelReadyNotifyReportsAClosedClient pins the observer's exit:
// Close wakes whoever is parked on the broadcast and the next ask says the client
// is gone, so nobody waits on a channel that will never be replaced.
func TestAMQPClientChannelReadyNotifyReportsAClosedClient(t *testing.T) {
	c := newClientWithFakeChannel(t, &fakeChannel{})
	ready, open := c.channelReadyNotify()
	require.True(t, open)

	require.NoError(t, c.Close())

	requireBroadcastClosed(t, ready)
	after, open := c.channelReadyNotify()
	assert.False(t, open)
	assert.Nil(t, after)
}

// TestAMQPClientChannelReadyNotifyIsSharedByEveryObserver pins that one ask does
// not steal another's wake: every observer holding the broadcast is released by
// the same ready flip. Handing each asker its own channel would orphan all but
// the last, which is the lost-wake class this seam exists to prevent.
func TestAMQPClientChannelReadyNotifyIsSharedByEveryObserver(t *testing.T) {
	c := newClientWithFakeChannel(t, &fakeChannel{})
	first, open := c.channelReadyNotify()
	require.True(t, open)
	second, open := c.channelReadyNotify()
	require.True(t, open)

	c.markReady()

	requireBroadcastClosed(t, first)
	requireBroadcastClosed(t, second)
}

// TestAMQPClientMarkReadyStaysSilentAfterClose pins the other half of the exit
// contract: a ready flip that lands after Close must neither revive the client
// nor hand a later asker a channel nothing will ever close.
func TestAMQPClientMarkReadyStaysSilentAfterClose(t *testing.T) {
	c := newClientWithFakeChannel(t, &fakeChannel{})
	require.NoError(t, c.Close())

	c.markReady()

	c.m.RLock()
	ready := c.isReady
	c.m.RUnlock()
	assert.False(t, ready, "a closed client must stay not-ready")

	after, open := c.channelReadyNotify()
	assert.False(t, open)
	assert.Nil(t, after)
}

// TestAMQPClientPublishesWhileARedeclarePassIsInFlight pins that a topology
// redeclare never stands in a publish's way. The pass repairs topology over the
// registry's own connection, and since #1761 a background observer runs it on
// every new channel — the same connection the service publishes on — so a
// declare that held the publish path would stall exactly the traffic the repair
// exists to restore. The fake parks inside ExchangeDeclare; the publish must
// complete with the declare still parked.
func TestAMQPClientPublishesWhileARedeclarePassIsInFlight(t *testing.T) {
	gate := testutil.NewBlockedCreate(t)
	ch := &fakeChannel{exDeclareGate: gate}
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	declared := make(chan error, 1)
	go func() {
		declared <- c.DeclareExchange(ctx, &ExchangeDeclaration{Name: testExchangeName, Type: ExchangeTypeTopic})
	}()
	<-gate.Started

	ackNextSuccessfulPublish(ctx, t, c, ch)
	require.NoError(t, c.publishBytes(ctx, publishOptions{Exchange: testExchangeName, RoutingKey: testKeyValue}, []byte(testMessageBody)),
		"the publish must not wait on the redeclare pass still parked in ExchangeDeclare")

	gate.Release()
	require.NoError(t, <-declared)
}

func TestHandleReconnectExitsOnDone(t *testing.T) {
	t.Log("spawn reconnect and close done")
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: "amqp://example", reconnectDelay: 5 * time.Millisecond}
	// Force dialer to always error
	oldDial := getAmqpDialFunc()
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New("dial failed") })
	defer func() { setAmqpDialFunc(oldDial) }()
	done := make(chan bool)
	c.done = done
	go c.handleReconnect()
	time.Sleep(2 * time.Millisecond)
	close(done)
	// function should return soon after; give it a moment
	time.Sleep(5 * time.Millisecond)
}

func TestConnectStubSuccess(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}
	oldDial := getAmqpDialFunc()
	defer func() { setAmqpDialFunc(oldDial) }()
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return stubConn{}, nil })
	_, err := c.connect()
	if err != nil {
		t.Fatalf("connect expected nil err, got %v", err)
	}
}

func TestHandleReInitExitOnDoneAfterInitError(t *testing.T) {
	t.Helper()
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, reInitDelay: 5 * time.Millisecond}
	c.done = make(chan bool)
	// close done to force exit
	done := c.done
	go func() {
		time.Sleep(2 * time.Millisecond)
		close(done)
	}()
	// stubConn opens no channel, so init keeps failing until done closes
	_ = c.handleReInit(stubConn{})
}

// TestAMQPClientCloseNotifyRecordsReason drives each close handler: a graceful close (nil receive)
// must log and count without an error, a server close with one, on its own close counter only.
func TestAMQPClientCloseNotifyRecordsReason(t *testing.T) {
	type closeHandler struct {
		onClose     func(*testing.T, *AMQPClientImpl, *amqp.Error)
		msg         string
		metric      string
		otherMetric string
	}
	const (
		connMetric = "messaging.connection.close"
		chanMetric = "messaging.channel.close"
	)
	connClose := closeHandler{
		onClose:     func(_ *testing.T, c *AMQPClientImpl, amqpErr *amqp.Error) { c.onConnClose(amqpErr) },
		msg:         "AMQP connection closed, reconnecting...",
		metric:      connMetric,
		otherMetric: chanMetric,
	}
	chanClose := closeHandler{
		onClose:     func(_ *testing.T, c *AMQPClientImpl, amqpErr *amqp.Error) { c.onChanClose(amqpErr) },
		msg:         "AMQP channel closed, reinitializing...",
		metric:      chanMetric,
		otherMetric: connMetric,
	}
	// stubConn fails init, so the receive lands in handleReInit's init-error arm.
	reInitConnClose := connClose
	reInitConnClose.onClose = func(t *testing.T, c *AMQPClientImpl, amqpErr *amqp.Error) {
		c.reInitDelay = time.Minute
		c.notifyConnClose = make(chan *amqp.Error, 1)
		if amqpErr == nil {
			close(c.notifyConnClose)
		} else {
			c.notifyConnClose <- amqpErr
		}
		assert.False(t, c.handleReInit(stubConn{}), "a connection close must hand back to reconnect")
	}

	serverErr := &amqp.Error{Code: amqp.ConnectionForced, Reason: "CONNECTION_FORCED"}
	tests := []struct {
		name    string
		handler closeHandler
		amqpErr *amqp.Error
	}{
		{name: "conn_close_graceful", handler: connClose},
		{name: "conn_close_server_error", handler: connClose, amqpErr: serverErr},
		{name: "chan_close_graceful", handler: chanClose},
		{name: "chan_close_server_error", handler: chanClose, amqpErr: serverErr},
		{name: "reinit_conn_close_graceful", handler: reInitConnClose},
		{name: "reinit_conn_close_server_error", handler: reInitConnClose, amqpErr: serverErr},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var wantLogErr, wantErrType string
			if tc.amqpErr != nil {
				wantLogErr, wantErrType = tc.amqpErr.Error(), "*amqp091.Error"
			}
			mp, cleanup := setupConsumeMetrics(t)
			defer cleanup()

			log := newRecordingLogger()
			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: log}

			require.NotPanics(t, func() { tc.handler.onClose(t, c, tc.amqpErr) })

			assertOptionalField(t, log.Line(t, tc.handler.msg), "error", wantLogErr)

			rm := mp.Collect(t)
			assert.Nil(t, obtest.FindMetric(rm, tc.handler.otherMetric), "close must count on %s only", tc.handler.metric)
			closeMetric := obtest.FindMetric(rm, tc.handler.metric)
			require.NotNil(t, closeMetric)
			sum, ok := closeMetric.Data.(metricdata.Sum[int64])
			require.True(t, ok)
			require.Len(t, sum.DataPoints, 1)
			assert.Equal(t, int64(1), sum.DataPoints[0].Value)
			assertOptionalAttribute(t, sum.DataPoints[0].Attributes.ToSlice(), "error.type", wantErrType)
		})
	}
}

func TestNewAMQPClientConstructsAndStarts(t *testing.T) {
	t.Helper()
	// Ensure dialer does not hit network
	oldDial := getAmqpDialFunc()
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })
	defer func() { setAmqpDialFunc(oldDial) }()
	c := NewAMQPClient("amqp://example", &stubLogger{})
	if c == nil {
		t.Fatalf("expected client instance")
	}
	// Ensure background goroutines are stopped before the test ends (and before
	// the deferred setAmqpDialFunc restore), so the reconnect goroutine can't
	// race a later test through the shared dial func.
	t.Cleanup(func() { closeAndWaitForReconnect(c) })
}

func TestNewAMQPClientWithConnectionTimeout(t *testing.T) {
	// Stub the dialer so the reconnect goroutine never touches the network.
	oldDial := getAmqpDialFunc()
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })
	defer func() { setAmqpDialFunc(oldDial) }()

	tests := []struct {
		name string
		opts []ClientOption
		want time.Duration
	}{
		{name: "default_when_no_option", opts: nil, want: defaultConnectionTimeout},
		{name: "override_applied", opts: []ClientOption{WithConnectionTimeout(7 * time.Second)}, want: 7 * time.Second},
		{name: "non_positive_ignored", opts: []ClientOption{WithConnectionTimeout(0)}, want: defaultConnectionTimeout},
		{name: "negative_ignored", opts: []ClientOption{WithConnectionTimeout(-1 * time.Second)}, want: defaultConnectionTimeout},
		{name: "nil_option_skipped", opts: []ClientOption{nil, WithConnectionTimeout(9 * time.Second)}, want: 9 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := NewAMQPClient("amqp://example", &stubLogger{}, tc.opts...)
			t.Cleanup(func() { closeAndWaitForReconnect(c) })
			if c.connectionTimeout != tc.want {
				t.Errorf("connectionTimeout = %v, want %v", c.connectionTimeout, tc.want)
			}
		})
	}
}

// ===== Enhanced Connection Management Tests =====

// mockChannelConnection implements amqpConnection for testing
type mockChannelConnection struct {
	channelErr  error
	notifyClose chan *amqp.Error
	closeErr    error
}

func (m *mockChannelConnection) Channel() (amqpChannel, error) {
	return nil, m.channelErr
}

func (m *mockChannelConnection) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	m.notifyClose = c
	return c
}

func (m *mockChannelConnection) Close() error {
	return m.closeErr
}

// TestInitSuccessCompleteFlow pins that init installs the channel the connection
// yields, registers the client's listeners on it, and marks the client ready.
func TestInitSuccessCompleteFlow(t *testing.T) {
	ch := &fakeChannel{}
	conn := newFakeConnection(ch)
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, done: make(chan bool)}

	require.NoError(t, c.init(conn))
	t.Cleanup(func() { _ = c.Close() })

	gen, ready := c.channelGeneration()
	assert.True(t, ready)
	assert.Equal(t, uint64(1), gen)
	assert.Same(t, ch, c.channel)
	assert.Equal(t, 1, conn.channelsOpened())
	assert.NotNil(t, ch.notifyCloseCh)
	assert.NotNil(t, ch.notifyConfirmCh)
	assert.NotNil(t, ch.returnListener())
}

func TestInitChannelCreationFailure(t *testing.T) {
	mockConn := &mockChannelConnection{channelErr: errors.New("channel creation failed")}
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}

	err := c.init(mockConn)
	if err == nil {
		t.Fatalf("expected error when channel creation fails")
	}
	if err.Error() != "channel creation failed" {
		t.Fatalf("expected channel creation error, got: %v", err)
	}
}

func TestInitConfirmFailureChannelCloseError(t *testing.T) {
	ch := &fakeChannel{
		confirmErr: errors.New(confirmFailedMsg),
		closeErr:   errors.New("close failed"),
	}

	// Test the error handling logic by calling init steps manually
	confirmErr := ch.Confirm(false)
	if confirmErr == nil {
		t.Fatalf("expected confirm to fail")
	}

	closeErr := ch.Close()
	if closeErr == nil {
		t.Fatalf("expected close to fail")
	}

	// The init function would return the close error in this case
	if closeErr.Error() != "close failed" {
		t.Fatalf("expected close error, got: %v", closeErr)
	}
}

func TestInitConfirmFailureChannelCloseSuccess(t *testing.T) {
	ch := &fakeChannel{confirmErr: errors.New(confirmFailedMsg)}

	// Test confirm failure with successful channel close
	confirmErr := ch.Confirm(false)
	if confirmErr == nil {
		t.Fatalf("expected confirm to fail")
	}

	closeErr := ch.Close()
	if closeErr != nil {
		t.Fatalf("expected close to succeed, got: %v", closeErr)
	}

	// The init function would return the original confirm error
	if confirmErr.Error() != confirmFailedMsg {
		t.Fatalf("expected confirm error, got: %v", confirmErr)
	}
}

func TestHandleReInitSuccessAfterInitFailure(t *testing.T) {
	c := &AMQPClientImpl{
		m:           &sync.RWMutex{},
		log:         &stubLogger{},
		reInitDelay: 1 * time.Millisecond,
		done:        make(chan bool),
	}

	// Mock connection that will fail init
	mockConn := &mockChannelConnection{
		channelErr: errors.New("init will fail"),
	}
	c.notifyConnClose = make(chan *amqp.Error, 1)
	c.notifyChanClose = make(chan *amqp.Error, 1)

	// Trigger connection close after a brief delay to exit handleReInit
	go func() {
		time.Sleep(2 * time.Millisecond)
		c.notifyConnClose <- &amqp.Error{Code: 320, Reason: "connection forced"}
	}()

	// This should return false due to connection close notification
	result := c.handleReInit(mockConn)
	if result != false {
		t.Fatalf("expected handleReInit to return false on connection close")
	}
}

func TestHandleReconnectConnectionSuccessInitFailure(t *testing.T) {
	c := &AMQPClientImpl{
		m:              &sync.RWMutex{},
		log:            &stubLogger{},
		brokerURL:      "amqp://test",
		reconnectDelay: 1 * time.Millisecond,
		reInitDelay:    1 * time.Millisecond,
		done:           make(chan bool),
	}

	// Mock successful connection but failing init
	oldDial := getAmqpDialFunc()
	defer setAmqpDialFunc(oldDial)

	mockConn := &mockChannelConnection{channelErr: errors.New("channel failed")}
	setAmqpDialFunc(func(_ string) (amqpConnection, error) {
		return mockConn, nil
	})

	// Start handleReconnect in background
	go c.handleReconnect()

	// Let it try to connect and fail init
	time.Sleep(5 * time.Millisecond)

	// Signal done to stop the reconnection loop
	close(c.done)

	// Give it time to process the done signal
	time.Sleep(2 * time.Millisecond)

	// Verify client is not ready due to init failure
	if c.IsReady() {
		t.Fatalf("expected client to not be ready after init failure")
	}
}

func TestHandleReconnectConnectionFailureRetryCycle(t *testing.T) {
	c := &AMQPClientImpl{
		m:              &sync.RWMutex{},
		log:            &stubLogger{},
		brokerURL:      "amqp://test",
		reconnectDelay: 1 * time.Millisecond,
		done:           make(chan bool),
		reconnectDone:  make(chan struct{}),
	}

	// Mock connection failures
	oldDial := getAmqpDialFunc()
	// t.Cleanup (LIFO after the goroutine-exit wait below) so the dialer is
	// restored only after handleReconnect has fully exited.
	t.Cleanup(func() { setAmqpDialFunc(oldDial) })

	// Use atomic counter to avoid race conditions
	var attempts int64
	setAmqpDialFunc(func(_ string) (amqpConnection, error) {
		atomic.AddInt64(&attempts, 1)
		return nil, errors.New("connection failed")
	})

	// Start handleReconnect in background. stop is Once-guarded and also
	// registered as a cleanup (LIFO: runs before the dialer restore above), so
	// the goroutine is shut down and drained even when an assertion below
	// fails the test early.
	go c.handleReconnect()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			close(c.done)
			select {
			case <-c.reconnectDone:
			case <-time.After(2 * time.Second):
				t.Error("handleReconnect did not exit after close(done)")
			}
		})
	}
	t.Cleanup(stop)

	// Poll instead of a fixed sleep: the jittered backoff plus -race scheduling
	// makes a wall-clock window flaky on loaded CI runners.
	require.Eventually(t, func() bool {
		return atomic.LoadInt64(&attempts) >= 2
	}, 5*time.Second, time.Millisecond, "expected at least 2 connection attempts")

	// Stop and drain the goroutine before asserting terminal state.
	stop()

	// Verify client is not ready
	if c.IsReady() {
		t.Fatalf("expected client to not be ready after connection failures")
	}
}

func TestConnectReturnsTheInstalledConnection(t *testing.T) {
	dialed := newFakeConnection()
	swapDialFunc(t, func(string) (amqpConnection, error) { return dialed, nil })
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}

	conn, err := c.connect()

	require.NoError(t, err)
	assert.Same(t, dialed, conn)
	assert.Same(t, dialed, c.connection)
}

func TestConnectDialFailure(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}}

	oldDial := getAmqpDialFunc()
	defer setAmqpDialFunc(oldDial)

	expectedErr := errors.New("dial failed")
	setAmqpDialFunc(func(_ string) (amqpConnection, error) {
		return nil, expectedErr
	})

	conn, err := c.connect()
	if err == nil {
		t.Fatalf("expected connection error")
	}
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected dial error, got: %v", err)
	}
	assert.Same(t, expectedErr, err, "a dial error without a URL passes through unchanged")
	if conn != nil {
		t.Fatalf("expected nil connection on error")
	}
}

// A hand-built client never passed config validation or the manager, so connect()
// is its only door: a misread URL must not reach the dialer, where its host, which is
// password text, would go to the resolver.
func TestConnectRefusesMisreadBrokerURLBeforeDialing(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		secrets []string
	}{
		{name: "question_mark_in_password", raw: "amqp://user:s3cr@zq9x?PW@" + refusedURLHost + ":5672/vh", secrets: []string{"s3cr", "zq9x", "PW@"}},
		{name: "slash_in_digit_password", raw: "amqp://user:1234/Spring@" + refusedURLHost + "/vh", secrets: []string{"1234", "Spring"}},
		{name: "hash_in_digit_password", raw: "amqp://user:1234#Spring@" + refusedURLHost + "/vh", secrets: []string{"1234", "Spring"}},
		// Only the misread refuses this one here: connect() does not judge the port.
		{name: "slash_in_leading_zero_password", raw: "amqp://user:0123456/zq9x@" + refusedURLHost + "/vh", secrets: []string{"0123456", "zq9x"}},
		{name: "at_in_vhost", raw: "amqp://u:p@" + refusedURLHost + "/my@vhost", secrets: []string{"my@vhost"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dials := 0
			swapDialFunc(t, func(string) (amqpConnection, error) { dials++; return stubConn{}, nil })
			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: tt.raw}

			conn, err := c.connect()

			assert.Zero(t, dials, "a refused broker URL must never reach the dialer")
			assert.Nil(t, conn)
			require.ErrorIs(t, err, credurl.ErrAtAfterAuthority)
			assert.Equal(t, "messaging: broker URL carries an unencoded '@' after its authority: "+credurl.AuthorityHint, err.Error())
			for _, secret := range append([]string{tt.raw, refusedURLHost}, tt.secrets...) {
				assert.NotContains(t, err.Error(), secret, "the refusal must carry no part of the URL")
			}
		})
	}
}

func TestConnectDialsABrokerURLWithAtInUserinfoOrEncoded(t *testing.T) {
	for _, raw := range []string{
		"amqp://user:pa@ss@broker:5672/vh",
		"amqp://u:p%2Fq%3Fr%23s%40t@h:5672/%2f",
		"amqp://u:p@h/my%40vhost",
	} {
		var dialed []string
		swapDialFunc(t, func(u string) (amqpConnection, error) { dialed = append(dialed, u); return stubConn{}, nil })
		c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: raw}

		_, err := c.connect()

		require.NoError(t, err, raw)
		assert.Equal(t, []string{raw}, dialed, "the URL is dialed as written")
	}
}

// A refusal is not a dial: nothing was dialed, so the dial-failure counter stays put.
func TestConnectRefusedBrokerURLCountsNoDialFailure(t *testing.T) {
	mp, cleanup := setupConsumeMetrics(t)
	defer cleanup()
	tracking.WarmMeter()
	swapDialFunc(t, func(string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: "amqp://user:1234/Spring@" + refusedURLHost + "/vh"}

	_, err := c.connect()

	require.ErrorIs(t, err, credurl.ErrAtAfterAuthority)
	assert.Empty(t, dialFailuresByReason(t, mp.Collect(t)))
}

// dialFailuresByReason reads the dial-failure counter as reason -> count, failing on
// any attribute beyond the system and the reason.
func dialFailuresByReason(t *testing.T, rm metricdata.ResourceMetrics) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	m := obtest.FindMetric(rm, "messaging.connection.dial.failures")
	if m == nil {
		return got
	}
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	for _, dp := range sum.DataPoints {
		system, _ := dp.Attributes.Value("messaging.system")
		assert.Equal(t, "rabbitmq", system.AsString())
		assert.Equal(t, 2, dp.Attributes.Len(), "no tenant or URL attribute")
		reason, _ := dp.Attributes.Value("failure.reason")
		got[reason.AsString()] += dp.Value
	}
	return got
}

func TestConnectCountsDialFailureByReplyCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "broker_reply_code", err: &amqp.Error{Code: 530, Reason: "NOT_ALLOWED - vhost access refused"}, want: "530"},
		{name: "wrapped_broker_reply_code", err: fmt.Errorf("dial: %w", &amqp.Error{Code: 403, Reason: "ACCESS_REFUSED"}), want: "403"},
		{name: "network_error", err: errors.New("dial tcp: connection refused"), want: "unknown"},
		{name: "reply_code_below_the_amqp_range", err: &amqp.Error{Code: 99}, want: "unknown"},
		{name: "reply_code_above_the_amqp_range", err: &amqp.Error{Code: 600}, want: "unknown"},
		{name: "lowest_reply_code", err: &amqp.Error{Code: 100}, want: "100"},
		{name: "highest_reply_code", err: &amqp.Error{Code: 599}, want: "599"},
		// The label is read before the URL is masked: the masked error still unwraps
		// to the broker's reply, but a label taken from its text would not.
		{name: "broker_reply_quoting_the_url", err: fmt.Errorf("dial %q: %w", amqpHost, &amqp.Error{Code: 530}), want: "530"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mp, cleanup := setupConsumeMetrics(t)
			defer cleanup()
			tracking.WarmMeter()
			swapDialFunc(t, func(string) (amqpConnection, error) { return nil, tt.err })
			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: amqpHost}

			_, err := c.connect()

			require.Error(t, err)
			rm := mp.Collect(t)
			assert.Equal(t, map[string]int64{tt.want: 1}, dialFailuresByReason(t, rm))
			assert.Nil(t, obtest.FindMetric(rm, "messaging.connection.create"))
			assert.Nil(t, obtest.FindMetric(rm, "messaging.connection.close"))
		})
	}
}

func TestConnectSuccessDoesNotCountADialFailure(t *testing.T) {
	mp, cleanup := setupConsumeMetrics(t)
	defer cleanup()
	tracking.WarmMeter()
	swapDialFunc(t, func(string) (amqpConnection, error) { return stubConn{}, nil })
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: amqpHost}

	_, err := c.connect()

	require.NoError(t, err)
	rm := mp.Collect(t)
	assert.Empty(t, dialFailuresByReason(t, rm))
	obtest.AssertMetricValue(t, rm, "messaging.connection.create", int64(1))
}

// The first dial is the first thing a client does, so nothing else has bound the
// instruments yet: the constructor must, or a broker that never answers is uncounted.
func TestNewAMQPClientCountsDialFailuresFromTheFirstDial(t *testing.T) {
	mp, cleanup := setupConsumeMetrics(t)
	defer cleanup()
	dialed := make(chan struct{}, 1)
	swapDialFunc(t, func(string) (amqpConnection, error) {
		select {
		case dialed <- struct{}{}:
		default:
		}
		return nil, &amqp.Error{Code: 530}
	})

	c := NewAMQPClient(amqpHost, &stubLogger{})
	<-dialed
	closeAndWaitForReconnect(c)

	assert.Positive(t, dialFailuresByReason(t, mp.Collect(t))["530"])
}

// A close without a reason hands back a nil *amqp.Error; as an error it is non-nil
// and its Error method panics, so the label must not read through it.
func TestDialFailureReasonSurvivesATypedNilReply(t *testing.T) {
	var typedNil *amqp.Error

	assert.Equal(t, "unknown", dialFailureReason(typedNil))
}

// A dial that lands after Close is not a dial failure: the connection was made.
func TestConnectAfterCloseDoesNotCountADialFailure(t *testing.T) {
	mp, cleanup := setupConsumeMetrics(t)
	defer cleanup()
	tracking.WarmMeter()
	swapDialFunc(t, func(string) (amqpConnection, error) { return stubConn{}, nil })
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: amqpHost, closed: true}

	_, err := c.connect()

	require.ErrorIs(t, err, errAlreadyClosed)
	assert.Empty(t, dialFailuresByReason(t, mp.Collect(t)))
}

// TestConnectRedactsBrokerURLPassword drives the default dialer: amqp091 returns
// url.Parse's *url.Error, whose %q rendering and rejected-component echo carry the
// password into the error every reconnect attempt logs.
func TestConnectRedactsBrokerURLPassword(t *testing.T) {
	tests := []struct {
		name     string
		user     string // empty: "user"
		password string
		hostless bool // nothing follows the password
		suffix   string
		secrets  []string
	}{
		{name: "password_with_question_mark", password: "s3cr?etPW", secrets: brokerPasswordSecrets},
		{name: "password_with_percent", password: "s3cr%etPW", secrets: brokerPasswordSecrets},
		{name: "password_with_slash", password: "s3cr/etPW", secrets: brokerPasswordSecrets},
		{name: "password_with_hash", password: "s3cr#etPW", secrets: brokerPasswordSecrets},
		// "user:2024" reads as host:port; the newline is what makes url.Parse reject it.
		{name: "digit_password_with_trailing_newline", password: "2024/Spring", suffix: "\n", secrets: []string{"2024", "Spring"}},
		// url.Parse reports "amqp://user:2024/%zz", cut at the '#', so only the '@' in
		// the URL connect() dialed makes "user:2024" userinfo.
		{name: "digit_password_with_invalid_escape_before_hash", password: "2024/%zz#x", secrets: []string{"2024", "%zz", "#x"}},
		// url.Parse splits the authority on the username's '@', reading "corp:Se" as host:port.
		{name: "username_with_at_password_with_slash", user: "svc@corp", password: "Se/cretPW", secrets: []string{"Se/", "cretPW", `":Se"`, "svc@corp"}},
		// url.Parse reports "amqp://user:p@ss:x", cut at the '#'; the last '@' is past it.
		{name: "password_with_at_and_colon_before_hash", password: "p@ss:x#y", secrets: []string{"ss:x", "p@ss", "#y"}},
		// With no host after the password, its text sits where a path, host or port belongs.
		{name: "hostless_password_read_as_path", password: "zq9x/s3cret", hostless: true, secrets: []string{"zq9x", "s3cret", "amqp://"}},
		{name: "hostless_password_read_as_host_and_port", password: "s3@cret:zq9x", hostless: true, secrets: []string{"zq9x", "cret", "amqp://"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := cmp.Or(tt.user, "user")
			raw := "amqp://" + user + ":" + tt.password
			if !tt.hostless {
				raw += "@broker:5672/vh" + tt.suffix
			}
			// Premise: the dial fails at parse, before any network I/O, and the vendor's
			// error carries the password.
			_, dialErr := amqp.Dial(raw)
			var premise *url.Error
			require.ErrorAs(t, dialErr, &premise)
			require.Contains(t, dialErr.Error(), tt.secrets[0])

			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: raw}

			conn, err := c.connect()

			require.Error(t, err)
			assert.Nil(t, conn)
			for _, secret := range tt.secrets {
				assert.NotContains(t, err.Error(), secret)
			}
			assert.Contains(t, err.Error(), `parse "xxxxx": `, "a URL url.Parse rejects is masked whole")
			assert.NotContains(t, err.Error(), "broker")
			assert.NotContains(t, err.Error(), "//")
			assert.Contains(t, err.Error(), "must be percent-encoded", "the vendor's hint survives")
			var urlErr *url.Error
			require.ErrorAs(t, err, &urlErr)
		})
	}
}

// TestConnectRedactsQuotedBrokerURLText drives amqp091's own URI checks: no *url.Error,
// but strconv quotes the port or query value it rejected.
func TestConnectRedactsQuotedBrokerURLText(t *testing.T) {
	tests := []struct {
		name, raw, want string
		secrets         []string
	}{
		// Redact drops the query whole, so an echo of its key goes too.
		{name: "heartbeat", raw: "amqp://app:zq9x@broker/vh?heartbeat=k3y7", want: `xxxxx is not an uint16: strconv.ParseUint: parsing "xxxxx": invalid syntax`, secrets: []string{"k3y7"}},
		{name: "connection_timeout", raw: "amqp://app:zq9x@broker/vh?connection_timeout=k3y7", want: `xxxxx is not an integer: strconv.Atoi: parsing "xxxxx": invalid syntax`, secrets: []string{"k3y7"}},
		{name: "channel_max", raw: "amqp://app:zq9x@broker/vh?channel_max=k3y7", want: `xxxxx is not an uint16: strconv.ParseUint: parsing "xxxxx": invalid syntax`, secrets: []string{"k3y7"}},
		// amqp091 quotes the query value it percent-decoded.
		{name: "decoded_heartbeat", raw: "amqp://app:zq9x@broker:5672/vh?heartbeat=k3%797", want: `xxxxx is not an uint16: strconv.ParseUint: parsing "xxxxx": invalid syntax`, secrets: []string{"k3y7"}},
		// The port is kept in the redacted URL, so its quote is too.
		{name: "kept_port_quote_survives", raw: "amqp://app:zq9x@broker:99999999999/vh", want: `strconv.ParseInt: parsing "99999999999": value out of range`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, dialErr := amqp.Dial(tt.raw)
			var premise *url.Error
			require.Error(t, dialErr)
			require.NotErrorAs(t, dialErr, &premise, "premise: amqp091 fails its own check, after url.Parse")
			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, brokerURL: tt.raw}

			_, err := c.connect()

			require.EqualError(t, err, tt.want)
			for _, secret := range tt.secrets {
				assert.NotContains(t, err.Error(), secret)
			}
		})
	}
}

// TestConnectErrorMaskCoversMisreadURLEchoes pins the mask connect() applies to a dial
// error, on the two echoes only a misread URL produces. connect() now refuses such a URL
// before the dialer runs, so these drive the mask itself: it still stands behind any
// dialer reached another way.
func TestConnectErrorMaskCoversMisreadURLEchoes(t *testing.T) {
	// amqp091 dials the digits url.Parse read as the port as an integer, without the leading zero.
	t.Run("leading_zero_port", func(t *testing.T) {
		raw := "amqp" + "://user:0123456/zq9x@broker/vh"
		_, dialErr := amqp.Dial(raw)
		var premise *url.Error
		require.Error(t, dialErr)
		require.NotErrorAs(t, dialErr, &premise, "premise: amqp091 fails its own check, after url.Parse")
		require.Contains(t, dialErr.Error(), "123456", "premise: the vendor echoes the misread port")

		err := credurl.RedactError(dialErr, raw, invalidBrokerURLReason)

		require.EqualError(t, err, "dial tcp: address xxxxx: invalid port")
		assert.NotContains(t, err.Error(), "123456")
	})

	// A password holding an '@' and a '/': url.Parse reads the text between them as the
	// host and percent-decodes it, and the dial error names that decoded host.
	t.Run("decoded_host_echo", func(t *testing.T) {
		raw := "amqp" + "://app:pw@s3cr%C3%A9t/x@broker/vh"
		dialErr := errors.New("dial tcp: lookup s3cr\u00e9t: no such host")

		err := credurl.RedactError(dialErr, raw, invalidBrokerURLReason)

		require.EqualError(t, err, "dial tcp: lookup xxxxx: no such host")
	})
}

// TestHandleReconnectLogsBrokerURLRedacted pins broker_url to credurl.RedactForLog, on a
// URL url.Parse rejects, which a hand-built client still dials.
func TestHandleReconnectLogsBrokerURLRedacted(t *testing.T) {
	dial, entered, release := gatedDial(func() (amqpConnection, error) { return nil, errors.New(dialFailMsg) })
	swapDialFunc(t, dial)
	log := newRecordingLogger()

	c := NewAMQPClient("amqp://user:zq@9x:QZXJ", log)
	waitSignal(t, entered, "dial to start")
	closeNonBlocking(t, c)
	close(release)
	waitSignal(t, c.reconnectDone, "reconnect goroutine to exit")

	assert.Equal(t, []string{"xxxxx"}, log.Line(t, "Attempting to connect to AMQP broker").Values("broker_url"))
}

// A refused URL is an ordinary connect error to the retry loop: logged, backed off,
// retried. What changes is that nothing is dialed and the logged error is fixed text.
func TestHandleReconnectLogsARefusedBrokerURLWithoutDialingIt(t *testing.T) {
	var dials atomic.Int32
	swapDialFunc(t, func(string) (amqpConnection, error) { dials.Add(1); return stubConn{}, nil })
	log := newRecordingLogger()

	c := NewAMQPClient("amqp://user:1234/Spring@rmq-fixture-host/vh", log)
	require.Eventually(t, func() bool { return len(log.Matching(msgConnectFailed)) > 0 },
		2*time.Second, 5*time.Millisecond, "the refusal to be logged")
	closeAndWaitForReconnect(c)

	assert.Zero(t, dials.Load(), "a refused broker URL must never reach the dialer")
	for _, line := range log.Matching(msgConnectFailed) {
		got := line.Values("error")
		require.Equal(t, []string{"messaging: broker URL carries an unencoded '@' after its authority: " + credurl.AuthorityHint}, got)
	}
	for _, line := range log.Lines() {
		// broker_url keeps its one posture (credurl.RedactForLog); the password is what
		// no line may show.
		for _, secret := range []string{"1234", "Spring"} {
			assert.NotContains(t, fmt.Sprint(line), secret, "no log line may carry the refused URL's password")
		}
	}
}

// ===== Enhanced Publishing & Confirmation Tests =====

func TestPublishBytesShutdownDuringPublish(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)

	// Close done channel immediately to simulate shutdown
	close(c.done)

	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if err == nil {
		t.Fatalf("expected shutdown error")
	}
	if !errors.Is(err, errShutdown) {
		t.Fatalf("expected errShutdown, got: %v", err)
	}
}

func TestPublishBytesShutdownDuringConfirmation(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)

	// Close done channel after publish but before confirmation
	go func() {
		time.Sleep(2 * time.Millisecond)
		close(c.done)
	}()

	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if err == nil {
		t.Fatalf("expected shutdown error")
	}
	if !errors.Is(err, errShutdown) {
		t.Fatalf("expected errShutdown, got: %v", err)
	}
}

func TestPublishBytesRetryLogicWithUnsafePublishFailure(t *testing.T) {
	ch := &fakeChannel{publishErr: errors.New("publish failed")}
	c := newClientWithFakeChannel(t, ch)
	c.resendDelay = 1 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if err == nil {
		t.Fatalf("expected context timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline exceeded, got: %v", err)
	}
}

// TestFakeChannelFailedPublishConsumesNoDeliveryTag owns the fake's delivery-tag
// contract in one place, so the retry tests below can lean on it without each
// re-asserting the fake's own bookkeeping. amqp091 takes a tag with
// confirms.publish and hands it straight back with confirms.unpublish when the
// send fails, so a failed attempt must leave the counter untouched and the next
// attempt must be offered the same tag.
func TestFakeChannelFailedPublishConsumesNoDeliveryTag(t *testing.T) {
	ch := &fakeChannel{publishFailuresRemaining: 2}

	for range 2 {
		require.Error(t, ch.PublishWithContext(context.Background(), "ex", "rk", false, false, amqp.Publishing{}))
		assert.Equal(t, uint64(0), atomic.LoadUint64(&ch.nextDeliveryTag), "a failed publish must consume no tag")
		assert.Equal(t, uint64(1), ch.GetNextPublishSeqNo(), "the next attempt must be offered the same tag")
	}

	require.NoError(t, ch.PublishWithContext(context.Background(), "ex", "rk", false, false, amqp.Publishing{}))
	assert.Equal(t, uint64(1), atomic.LoadUint64(&ch.nextDeliveryTag), "the first publish to land takes tag 1")
	assert.Equal(t, uint64(3), atomic.LoadUint64(&ch.publishAttempts), "every attempt counts, landed or not")
}

// TestFakeChannelAnswersAnUnroutableMandatoryPublishWithReturnThenAck pins the
// broker behavior the return tests rely on: only a mandatory publish is
// returned, the return and the ack name the same publish, and the count runs out.
func TestFakeChannelAnswersAnUnroutableMandatoryPublishWithReturnThenAck(t *testing.T) {
	ch := &fakeChannel{unroutableRemaining: 1, autoAck: true}
	returns := ch.NotifyReturn(make(chan amqp.Return, 4))
	confirms := ch.NotifyPublish(make(chan amqp.Confirmation, 4))
	msg := amqp.Publishing{MessageId: "m-1", Body: []byte(testMessageBody)}

	require.NoError(t, ch.PublishWithContext(t.Context(), "ex", "rk", false, false, msg))
	require.Empty(t, returns, "a non-mandatory publish is never returned")
	assert.Equal(t, amqp.Confirmation{DeliveryTag: 1, Ack: true}, <-confirms)

	require.NoError(t, ch.PublishWithContext(t.Context(), "ex", "rk", true, false, msg))
	require.Len(t, returns, 1)
	ret := <-returns
	assert.Equal(t, uint16(amqp.NoRoute), ret.ReplyCode)
	assert.Equal(t, "ex", ret.Exchange)
	assert.Equal(t, "rk", ret.RoutingKey)
	assert.Equal(t, "m-1", ret.MessageId)
	assert.Equal(t, amqp.Confirmation{DeliveryTag: 2, Ack: true}, <-confirms, "a returned publish is still acked")

	require.NoError(t, ch.PublishWithContext(t.Context(), "ex", "rk", true, false, msg))
	assert.Empty(t, returns, "the count ran out")
	assert.Equal(t, amqp.Confirmation{DeliveryTag: 3, Ack: true}, <-confirms)
}

func TestChangeChannelRegistersAReturnListenerPerGeneration(t *testing.T) {
	ch1 := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch1)
	require.NotNil(t, ch1.returnListener(), "the first generation must listen for returns")

	ch2 := &fakeChannel{}
	c.changeChannel(ch2)
	require.NotNil(t, ch2.returnListener(), "every new generation must listen for returns")
	assert.NotEqual(t, ch1.returnListener(), ch2.returnListener(), "each generation gets its own listener")
}

// TestDispatchConfirmsTakesEveryReturn requires the dispatcher to keep the return
// listener empty: amqp091's reader waits up to 5s on each return a listener has
// not taken.
func TestDispatchConfirmsTakesEveryReturn(t *testing.T) {
	ch := &fakeChannel{}
	newClientWithFakeChannel(t, ch)
	returns := ch.returnListener()
	require.NotNil(t, returns, "the client must listen for returns")

	returns <- amqp.Return{ReplyCode: amqp.NoRoute, MessageId: "m-1"}
	returns <- amqp.Return{ReplyCode: amqp.NoRoute, MessageId: "m-2"}
	awaitDrained(t, returns)
}

// awaitDrained waits until the dispatcher has taken everything buffered on ch.
func awaitDrained[T any](t *testing.T, ch chan T) {
	t.Helper()
	require.Eventually(t, func() bool { return len(ch) == 0 }, 2*time.Second, time.Millisecond)
}

// TestDispatchConfirmsStopsReadingAClosedReturnListener requires the dispatcher to
// park once amqp091 closes the return listener, and to keep taking confirmations.
// A loop still reading the closed listener never parks, so the goroutine dump
// tells the two apart.
func TestDispatchConfirmsStopsReadingAClosedReturnListener(t *testing.T) {
	c := &AMQPClientImpl{done: make(chan bool)}
	t.Cleanup(func() { close(c.done) })
	confirms, returns := make(chan amqp.Confirmation), make(chan amqp.Return)
	go c.dispatchConfirms(confirms, returns, 1)

	close(returns)
	// The dispatcher is the one goroutine this test function started.
	dispatcher := "created by " + reflect.TypeFor[AMQPClientImpl]().PkgPath() + "." + t.Name()
	require.Eventually(t, func() bool { return testutil.ParkedInSelect(dispatcher) == 1 }, 2*time.Second, time.Millisecond,
		"the dispatcher must stop reading a closed return listener")

	select {
	case confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: true}:
	case <-time.After(2 * time.Second):
		t.Fatal("the dispatcher must keep taking confirmations once the return listener closes")
	}
}

// TestPublishBytesMultipleRetriesBeforeSuccess proves one transient publish
// failure is retried and the retry's confirmation is honored.
//
// The previous version cleared publishErr from a second goroutine and acked a
// hardcoded DeliveryTag 2. That encoded two assumptions, both false: that the
// clear landed before the next 1ms retry, and that the failed attempt consumed
// tag 1. The fake now counts the failure itself and reports the tag it published
// on, so neither assumption is left to make.
func TestPublishBytesMultipleRetriesBeforeSuccess(t *testing.T) {
	ch := &fakeChannel{publishFailuresRemaining: 1}
	c := newClientWithFakeChannel(t, ch)
	c.resendDelay = 1 * time.Millisecond
	// The helper's default 15ms confirm timeout would let a scheduler stall abandon
	// the confirmation wait and retry under a new tag. See the note in
	// TestPublishBytesUnboundedWhenMaxAttemptsZero.
	c.connectionTimeout = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ackNextSuccessfulPublish(ctx, t, c, ch)

	if err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg")); err != nil {
		t.Fatalf("expected success after retries, got: %v", err)
	}
	assert.Equal(t, uint64(2), atomic.LoadUint64(&ch.publishAttempts),
		"the failure must have cost one attempt and the retry must have succeeded")
}

func TestPublishBytesCustomHeaders(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: true, DeliveryTag: 1},
	)

	customHeaders := map[string]any{
		"custom-header": "test-value",
		"priority":      5,
	}

	options := publishOptions{
		Exchange:   "custom-ex",
		RoutingKey: "custom-rk",
		Headers:    customHeaders,
		Mandatory:  true,
		Immediate:  false,
	}

	err := c.publishBytes(ctx, options, []byte("custom-msg"))
	if err != nil {
		t.Fatalf("expected success with custom headers, got: %v", err)
	}

	sent, published := ch.lastPublishedMessage()
	if !published {
		t.Fatalf("expected the client to have published")
	}

	// Verify headers were applied
	if sent.Headers["custom-header"] != "test-value" {
		t.Fatalf("expected custom header to be preserved")
	}
	if sent.Headers["priority"] != 5 {
		t.Fatalf("expected priority header to be preserved")
	}

	// Verify trace headers were injected
	if _, ok := sent.Headers["traceparent"]; !ok {
		t.Fatalf("expected traceparent header to be injected")
	}

	// Verify publish arguments
	if ch.lastPublishArgs.exchange != "custom-ex" {
		t.Fatalf("expected exchange 'custom-ex', got: %s", ch.lastPublishArgs.exchange)
	}
	if ch.lastPublishArgs.key != "custom-rk" {
		t.Fatalf("expected routing key 'custom-rk', got: %s", ch.lastPublishArgs.key)
	}
	if !ch.lastPublishArgs.mandatory {
		t.Fatalf("expected mandatory to be true")
	}
	if ch.lastPublishArgs.immediate {
		t.Fatalf("expected immediate to be false")
	}
}

func TestPublishBytesContextTrackingOnSuccess(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: true, DeliveryTag: 1},
	)

	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
}

func TestPublishBytesMultipleNacksBeforeTimeout(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 5 * time.Millisecond
	c.resendDelay = 1 * time.Millisecond

	// Each retry advances the DeliveryTag counter. Send a NACK for whichever tag
	// is currently in flight. The context times out long before we exhaust this
	// supply; the test just verifies the publish doesn't hang on a stale confirm
	// queue after my dispatcher rewrite.
	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: false, DeliveryTag: 1},
		amqp.Confirmation{Ack: false, DeliveryTag: 2},
	)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	// This should eventually timeout
	_ = c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	// Test passes if it doesn't hang indefinitely
}

// ============================================================================
// Bounded publish-retry loop (issue: outbox retry_count never advances).
//
// Before the fix the publish loop was unbounded: it incremented an in-memory
// retryCount, logged "...retrying...", and looped forever, never returning to
// the caller (so the outbox relay never reached MarkFailed). These tests pin the
// loop to a maximum attempt count and require it to surface a CLASSIFIABLE error
// (publish-error vs nack vs confirm-timeout) so the relay can decide whether a
// failure is connectivity (never park) or poison (park at MaxRetries).
// ============================================================================

// TestPublishBytesReturnsExhaustedOnPersistentPublishError proves the loop
// terminates on a never-succeeding PublishWithContext under a DEADLINE-FREE
// context — i.e. the attempt ceiling, not a context deadline, stops it.
func TestPublishBytesReturnsExhaustedOnPersistentPublishError(t *testing.T) {
	ch := &fakeChannel{publishErr: errors.New("publish boom")}
	c := newClientWithFakeChannel(t, ch)
	c.resendDelay = time.Millisecond
	c.maxPublishAttempts = 3

	err := awaitResult(t, publishAsync(context.Background(), c))
	if !errors.Is(err, ErrPublishRetriesExhausted) {
		t.Fatalf("expected ErrPublishRetriesExhausted, got %v", err)
	}
}

// TestPublishBytesReturnsExhaustedOnPersistentNack proves a never-acked
// publish stops at the ceiling and that the returned error carries the NACK
// cause (so the relay classifies it as poison).
func TestPublishBytesReturnsExhaustedOnPersistentNack(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)
	c.maxPublishAttempts = 3
	c.nackBackoff = time.Millisecond

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: false, DeliveryTag: 1},
		amqp.Confirmation{Ack: false, DeliveryTag: 2},
		amqp.Confirmation{Ack: false, DeliveryTag: 3},
	)

	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if !errors.Is(err, ErrPublishRetriesExhausted) {
		t.Fatalf("expected ErrPublishRetriesExhausted, got %v", err)
	}
	if !errors.Is(err, ErrPublishNacked) {
		t.Fatalf("expected wrapped ErrPublishNacked cause, got %v", err)
	}
}

// TestPublishBytesReturnsExhaustedOnConfirmTimeout proves a never-confirmed
// publish stops at the ceiling (deadline-free ctx) carrying the timeout cause.
func TestPublishBytesReturnsExhaustedOnConfirmTimeout(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 5 * time.Millisecond
	c.maxPublishAttempts = 3

	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if !errors.Is(err, ErrPublishRetriesExhausted) {
		t.Fatalf("expected ErrPublishRetriesExhausted, got %v", err)
	}
	if !errors.Is(err, ErrPublishConfirmTimeout) {
		t.Fatalf("expected wrapped ErrPublishConfirmTimeout cause, got %v", err)
	}
	if got := atomic.LoadUint64(&ch.publishAttempts); got != 3 {
		t.Fatalf("deadline-free confirm-timeout retries: got %d attempts, want 3", got)
	}
}

// TestPublishBytesSkipsAttemptDeadlineCannotFinish pins issue #1137:
// after a confirmation wait that leaves less budget than connectionTimeout,
// the next attempt is not armed. The error is the same surface a mid-wait
// expiry already returned — context.DeadlineExceeded as the cause.
func TestPublishBytesSkipsAttemptDeadlineCannotFinish(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 80 * time.Millisecond
	c.maxPublishAttempts = 5

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if !errors.Is(err, ErrPublishConfirmTimeout) {
		t.Fatalf("expected wrapped confirm-timeout cause, got %v", err)
	}
	if got := atomic.LoadUint64(&ch.publishAttempts); got != 1 {
		t.Fatalf("doomed second attempt must not be armed: got %d attempts, want 1", got)
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("early-stop must not wait out a second confirmation: elapsed %s", elapsed)
	}
}

// TestPublishBytesShortDeadlineStillAcks pins the HTTP-shaped case:
// remaining budget is shorter than connectionTimeout, but a fast ACK still
// finishes. Skipping the first attempt would refuse every publish under
// server.timeout.middleware (5s) at the 30s default confirmation wait.
func TestPublishBytesShortDeadlineStillAcks(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.connectionTimeout = 5 * time.Second

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: true, DeliveryTag: 1},
	)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg")); err != nil {
		t.Fatalf("short deadline must still publish when the broker ACKs, got %v", err)
	}
	if got := atomic.LoadUint64(&ch.publishAttempts); got != 1 {
		t.Fatalf("expected one armed attempt, got %d", got)
	}
}

func TestConfirmationWaitUnreachable(t *testing.T) {
	t.Parallel()

	past, pastCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	t.Cleanup(pastCancel)
	short, shortCancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	t.Cleanup(shortCancel)
	long, longCancel := context.WithTimeout(context.Background(), time.Hour)
	t.Cleanup(longCancel)

	tests := []struct {
		name string
		ctx  context.Context
		wait time.Duration
		want bool
	}{
		{name: "no_deadline", ctx: context.Background(), wait: time.Second, want: false},
		{name: "non_positive_wait", ctx: short, wait: 0, want: false},
		{name: "remaining_shorter_than_wait", ctx: short, wait: time.Second, want: true},
		{name: "remaining_covers_wait", ctx: long, wait: time.Second, want: false},
		{name: "already_expired", ctx: past, wait: time.Second, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, confirmationWaitUnreachable(tt.ctx, tt.wait))
		})
	}
}

// TestPublishBytesUnboundedWhenMaxAttemptsZero guards finding S11: the
// struct-literal test helper leaves maxPublishAttempts at 0, which MUST mean
// "unbounded" — otherwise a 0-as-ceiling misread would exhaust on attempt 1 and
// silently break every existing multi-retry test.
// Fails more times than defaultMaxPublishAttempts tolerates, so only an unbounded
// client reaches the success — a bounded one returns ErrPublishRetriesExhausted.
// The fake counts the failures itself and reports the tag it published on. The
// previous version cleared publishErr from a second goroutine and confirmed a
// hardcoded DeliveryTag 2, which held only while that clear landed before the
// next 1ms retry; on a loaded runner it did not, the successful publish took a
// later tag, and the confirmation matched nothing — leaving publishBytes
// blocked on a context.Background() publish until the 10-minute package timeout.
func TestPublishBytesUnboundedWhenMaxAttemptsZero(t *testing.T) {
	const failures = defaultMaxPublishAttempts + 2

	ch := &fakeChannel{publishFailuresRemaining: failures}
	c := newClientWithFakeChannel(t, ch) // maxPublishAttempts stays 0 (unbounded)
	c.resendDelay = time.Millisecond
	// The helper's default 15ms confirm timeout is what actually made this test
	// flaky: any scheduler stall longer than that makes the publish loop give up
	// waiting, retry, and register a NEW tag — so the tag the test is about to
	// confirm is already stale. Same reason TestPublishConcurrentNoTagCollision
	// raises it.
	c.connectionTimeout = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ackNextSuccessfulPublish(ctx, t, c, ch)

	if err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg")); err != nil {
		t.Fatalf("expected success with unbounded retries (field 0), got %v", err)
	}
	assert.Equal(t, uint64(failures+1), atomic.LoadUint64(&ch.publishAttempts),
		"every failure must have been retried past the bounded default")
}

// TestWithMaxPublishAttemptsOption verifies the constructor option sets the
// ceiling and ignores non-positive values (which keep the existing value).
func TestWithMaxPublishAttemptsOption(t *testing.T) {
	c := &AMQPClientImpl{}
	WithMaxPublishAttempts(7)(c)
	assert.Equal(t, 7, c.maxPublishAttempts)
	WithMaxPublishAttempts(0)(c)
	assert.Equal(t, 7, c.maxPublishAttempts)
	WithMaxPublishAttempts(-3)(c)
	assert.Equal(t, 7, c.maxPublishAttempts)
}

// TestPublishBytesWaitsForReadyClient reproduces issue #655: a client that
// is not yet ready (cold start, or mid-reconnect) must NOT fail the publish
// instantly. It must wait, bounded by readyTimeout, and succeed once the client
// becomes ready. ON CURRENT MAIN (no pre-flight wait) this returns
// ErrNotConnected in microseconds and the helper's NoError fails — see this
// task's pristine-main repro step for the captured behavioral failure.
func TestPublishBytesWaitsForReadyClient(t *testing.T) {
	publishThroughColdStart(callerContext(t, 5*time.Second), t)
}

// publishThroughColdStart publishes on ctx from a client that is not ready yet,
// makes it ready only after outlasting one 100ms readiness poll tick (so the
// pre-flight wait is actually exercised, not a lucky first check), acks the
// publish, and requires it to succeed. The 5s confirm window keeps a scheduler
// stall from turning that ack into a confirm timeout.
func publishThroughColdStart(ctx context.Context, t *testing.T) {
	t.Helper()
	c := &AMQPClientImpl{
		m:                 &sync.RWMutex{},
		log:               &stubLogger{},
		connectionTimeout: 5 * time.Second,
		resendDelay:       5 * time.Millisecond,
		reInitDelay:       5 * time.Millisecond,
		reconnectDelay:    5 * time.Millisecond,
		done:              make(chan bool),
		isReady:           false, // cold: not ready yet
		readyTimeout:      2 * time.Second,
	}
	t.Cleanup(func() {
		select {
		case <-c.done:
			// already closed by the test itself
		default:
			_ = c.Close()
		}
	})

	resultCh := make(chan error, 1)
	go func() {
		resultCh <- c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	}()

	time.Sleep(150 * time.Millisecond)

	ch := &fakeChannel{}
	c.m.Lock()
	c.isReady = true
	c.m.Unlock()
	c.changeChannel(ch)
	sendConfirmsAfterEachAttempt(t, c, ch, amqp.Confirmation{Ack: true, DeliveryTag: 1})

	select {
	case err := <-resultCh:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("publishBytes did not return after the client became ready")
	}
}

// TestPublishBytesExcludesReadyWaitFromLatencyMetrics reproduces the follow-up
// finding to issue #655: the readiness pre-flight wait must NOT be reported as
// publish/broker latency. Reuses TestPublishBytesWaitsForReadyClient's exact
// choreography (publishThroughColdStart) and
// asserts, via the logger.GetAMQPElapsed seam, that the elapsed time publishBytes
// records on its ACK success path excludes the ~150ms wait.
//
// This seam is used instead of asserting against the OTel metrics SDK directly:
// tracking.RecordAMQPPublishMetrics is fed the exact same local `elapsed` variable as
// logger.AddAMQPElapsed on the ACK branch (see amqp_client.go), so this lower-level,
// exported context seam gives a deterministic, package-local assertion of the exact
// value both call sites share, without depending on which global MeterProvider is
// installed across this whole test binary.
//
// ON PRE-FIX CODE (elapsed measured from before the pre-flight wait) this reports
// >=150ms and the assertion below fails.
func TestPublishBytesExcludesReadyWaitFromLatencyMetrics(t *testing.T) {
	ctx := logger.WithRequestCounters(callerContext(t, 5*time.Second))
	publishThroughColdStart(ctx, t)

	elapsed := time.Duration(logger.GetAMQPElapsed(ctx))
	assert.Less(t, elapsed, 100*time.Millisecond,
		"publish-latency elapsed must exclude the ~150ms readiness wait, got %s", elapsed)
}

// TestPublishBytesReadyTimeoutExpires proves that when the client never
// becomes ready, the pre-flight wait gives up after readyTimeout and returns
// the raw (unwrapped) ErrNotConnected — not wrapped by ErrPublishRetriesExhausted,
// since the retry loop was never entered.
func TestPublishBytesReadyTimeoutExpires(t *testing.T) {
	c := &AMQPClientImpl{
		m:            &sync.RWMutex{},
		log:          &stubLogger{},
		done:         make(chan bool),
		isReady:      false,
		readyTimeout: 200 * time.Millisecond,
	}

	start := time.Now()
	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	elapsed := time.Since(start)

	assert.GreaterOrEqual(t, elapsed, 200*time.Millisecond)
	require.ErrorIs(t, err, ErrNotConnected)
}

// TestPublishBytesReadyWaitDisabled proves readyTimeout<=0 is a complete
// no-op pre-flight, preserving the pre-#655 instant fail-fast byte-for-byte —
// this is the Go zero value every existing struct-literal test client already
// has, so it also guards against a regression in every not-ready test in this
// file (e.g. TestPublishNotReadyReturnsErrNotConnected).
func TestPublishBytesReadyWaitDisabled(t *testing.T) {
	c := &AMQPClientImpl{
		m:    &sync.RWMutex{},
		log:  &stubLogger{},
		done: make(chan bool),
		// isReady and readyTimeout both left at their Go zero values.
	}

	start := time.Now()
	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	elapsed := time.Since(start)

	assert.Less(t, elapsed, 50*time.Millisecond)
	require.ErrorIs(t, err, ErrNotConnected)
}

// TestPublishBytesReadyWaitRespectsContext proves a ctx deadline that
// fires during the pre-flight wait aborts promptly (not waiting out the full
// readyTimeout), and reports a context-related error.
func TestPublishBytesReadyWaitRespectsContext(t *testing.T) {
	c := &AMQPClientImpl{
		m:            &sync.RWMutex{},
		log:          &stubLogger{},
		done:         make(chan bool),
		isReady:      false,
		readyTimeout: 5 * time.Second,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	elapsed := time.Since(start)

	assert.Less(t, elapsed, 200*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestWithReadyTimeoutOption mirrors TestWithMaxPublishAttemptsOption: the
// constructor option sets the field and ignores non-positive values.
func TestWithReadyTimeoutOption(t *testing.T) {
	c := &AMQPClientImpl{}
	WithReadyTimeout(3 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.readyTimeout)
	WithReadyTimeout(0)(c)
	assert.Equal(t, 3*time.Second, c.readyTimeout)
	WithReadyTimeout(-1 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.readyTimeout)
}

// TestWithPublishTimeoutOption mirrors TestWithReadyTimeoutOption: the
// constructor option sets the aggregate bound and ignores non-positive values,
// which is what keeps an unset messaging.publishtimeout unbounded rather than
// stamping a zero deadline on every publish.
func TestWithPublishTimeoutOption(t *testing.T) {
	c := &AMQPClientImpl{}
	WithPublishTimeout(3 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.publishTimeout)
	WithPublishTimeout(0)(c)
	assert.Equal(t, 3*time.Second, c.publishTimeout)
	WithPublishTimeout(-1 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.publishTimeout)
}

// TestPublishBytesNackBackoffHonorsContextCancel proves the new backoff
// between NACK retries is cancelable (not a blind sleep) — a 1h backoff returns
// promptly when the context is canceled.
func TestPublishBytesNackBackoffHonorsContextCancel(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.nackBackoff = time.Hour
	ctx, cancel := context.WithCancel(context.Background())

	ch.mu.Lock()
	sig := make(chan struct{}, 2)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()

	go func() {
		<-sig                                                            // first publish fired
		c.notifyConfirm <- amqp.Confirmation{Ack: false, DeliveryTag: 1} // NACK -> enters backoff
		cancel()
	}()

	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during nack backoff, got %v", err)
	}
}

// TestPublishBytesDeadlineAfterNackWrapsNackCause guards finding S5: when a
// context deadline (e.g. the relay's per-record PublishTimeout) fires AFTER a
// NACK, the returned error must still carry the NACK cause so a genuine poison
// message is classified as poison rather than connectivity.
func TestPublishBytesDeadlineAfterNackWrapsNackCause(t *testing.T) {
	ch := &fakeChannel{}
	c := newClientWithFakeChannel(t, ch)
	c.nackBackoff = time.Hour // force the deadline to win the race during backoff

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	ch.mu.Lock()
	sig := make(chan struct{}, 2)
	ch.publishAttemptSignal = sig
	ch.mu.Unlock()

	go func() {
		<-sig
		c.notifyConfirm <- amqp.Confirmation{Ack: false, DeliveryTag: 1} // NACK -> enters 1h backoff
	}()

	err := c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("msg"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if !errors.Is(err, ErrPublishNacked) {
		t.Fatalf("expected wrapped ErrPublishNacked cause, got %v", err)
	}
}

func TestPublishBasicMethodDelegation(t *testing.T) {
	ch := &fakeChannel{}
	c, ctx := newClientAwaitingConfirm(t, ch)

	sendConfirmsAfterEachAttempt(t, c, ch,
		amqp.Confirmation{Ack: true, DeliveryTag: 1},
	)

	// Test the basic Publish method delegates to publishBytes
	err := c.publishBytes(ctx, publishOptions{RoutingKey: testQueue}, []byte("msg"))
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	// Verify it used default exchange and destination as routing key
	if ch.lastPublishArgs.exchange != "" {
		t.Fatalf("expected empty exchange for default, got: %s", ch.lastPublishArgs.exchange)
	}
	if ch.lastPublishArgs.key != testQueue {
		t.Fatalf("expected routing key 'test-queue', got: %s", ch.lastPublishArgs.key)
	}
}

// =============================================================================
// Error Scenarios and Edge Case Tests
// =============================================================================

func TestAMQPClientDeclareQueueNotReadyError(t *testing.T) {
	// Stub dialer to prevent real network calls
	originalDialFunc := getAmqpDialFunc()
	defer setAmqpDialFunc(originalDialFunc)
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })

	client := NewAMQPClient(amqpHost, &stubLogger{})
	defer closeAndWaitForReconnect(client) // Prevent goroutine leak / cross-test race

	// Client not ready
	err := client.DeclareQueue(context.Background(), &QueueDeclaration{Name: testQueue, Durable: true})

	require.Error(t, err)
	assert.Equal(t, errNotConnected, err)
}

func TestAMQPClientDeclareExchangeNotReadyError(t *testing.T) {
	// Stub dialer to prevent real network calls
	originalDialFunc := getAmqpDialFunc()
	defer setAmqpDialFunc(originalDialFunc)
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })

	client := NewAMQPClient(amqpHost, &stubLogger{})
	defer closeAndWaitForReconnect(client) // Prevent goroutine leak / cross-test race

	// Client not ready
	err := client.DeclareExchange(context.Background(), &ExchangeDeclaration{Name: "test-exchange", Type: ExchangeTypeTopic, Durable: true})

	require.Error(t, err)
	assert.Equal(t, errNotConnected, err)
}

func TestAMQPClientBindQueueNotReadyError(t *testing.T) {
	// Stub dialer to prevent real network calls
	originalDialFunc := getAmqpDialFunc()
	defer setAmqpDialFunc(originalDialFunc)
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })

	client := NewAMQPClient(amqpHost, &stubLogger{})
	defer closeAndWaitForReconnect(client) // Prevent goroutine leak / cross-test race

	// Client not ready
	err := client.BindQueue(context.Background(), &BindingDeclaration{Queue: testQueue, Exchange: "test-exchange", RoutingKey: "test.key"})

	require.Error(t, err)
	assert.Equal(t, errNotConnected, err)
}

func TestAMQPClientConsumeFromQueueNotReadyError(t *testing.T) {
	// Stub dialer to prevent real network calls
	originalDialFunc := getAmqpDialFunc()
	defer setAmqpDialFunc(originalDialFunc)
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })

	client := NewAMQPClient(amqpHost, &stubLogger{})
	defer closeAndWaitForReconnect(client) // Prevent goroutine leak / cross-test race

	// Client not ready
	_, err := client.ConsumeFromQueue(context.Background(), ConsumeOptions{
		Queue: testQueue,
	})

	require.Error(t, err)
	assert.Equal(t, errNotConnected, err)
}

func TestAMQPClientConsumeFromQueueChannelError(t *testing.T) {
	consumeErr := errors.New("consume channel error")
	mockChannel := &fakeChannel{
		consumeErr: consumeErr,
	}

	client := newClientWithFakeChannel(t, mockChannel)
	// Ensure resources are cleaned up like the production constructor would
	t.Cleanup(func() { _ = client.Close() })

	// Consume should fail with channel error
	_, err := client.ConsumeFromQueue(context.Background(), ConsumeOptions{
		Queue: testQueue,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "consume channel error")
}

func TestAMQPClientInitChannelCreationFailure(t *testing.T) {
	// Stub dialer to prevent real network calls
	originalDialFunc := getAmqpDialFunc()
	defer setAmqpDialFunc(originalDialFunc)
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })

	client := NewAMQPClient(amqpHost, &stubLogger{})
	defer closeAndWaitForReconnect(client) // Prevent goroutine leak / cross-test race

	// Test init with a connection that fails to create channels
	mockConn := &stubConn{}
	err := client.init(mockConn)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no channel")
	assert.False(t, client.IsReady())
}

// TestWithReconnectDelayOptions mirrors TestWithReadyTimeoutOption: each
// constructor option sets its field and ignores non-positive values (#662).
func TestWithReconnectDelayOptions(t *testing.T) {
	c := &AMQPClientImpl{}

	WithReconnectDelay(7 * time.Second)(c)
	assert.Equal(t, 7*time.Second, c.reconnectDelay)
	WithReconnectDelay(0)(c)
	assert.Equal(t, 7*time.Second, c.reconnectDelay)
	WithReconnectDelay(-1 * time.Second)(c)
	assert.Equal(t, 7*time.Second, c.reconnectDelay)

	WithReconnectMaxDelay(90 * time.Second)(c)
	assert.Equal(t, 90*time.Second, c.reconnectMaxDelay)
	WithReconnectMaxDelay(0)(c)
	assert.Equal(t, 90*time.Second, c.reconnectMaxDelay)
	WithReconnectMaxDelay(-1 * time.Second)(c)
	assert.Equal(t, 90*time.Second, c.reconnectMaxDelay)

	WithReinitDelay(3 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.reInitDelay)
	WithReinitDelay(0)(c)
	assert.Equal(t, 3*time.Second, c.reInitDelay)
	WithReinitDelay(-1 * time.Second)(c)
	assert.Equal(t, 3*time.Second, c.reInitDelay)

	WithResendDelay(11 * time.Second)(c)
	assert.Equal(t, 11*time.Second, c.resendDelay)
	WithResendDelay(0)(c)
	assert.Equal(t, 11*time.Second, c.resendDelay)
	WithResendDelay(-1 * time.Second)(c)
	assert.Equal(t, 11*time.Second, c.resendDelay)
}

// TestNewAMQPClientReconnectDefaults pins that an unset construction leaves the
// four reconnect delays at their documented defaults (byte-identical to pre-#662).
func TestNewAMQPClientReconnectDefaults(t *testing.T) {
	oldDial := getAmqpDialFunc()
	setAmqpDialFunc(func(_ string) (amqpConnection, error) { return nil, errors.New(dialFailMsg) })
	// t.Cleanup (LIFO) so the client is closed BEFORE the real dialer is restored;
	// a defer here would restore first, letting the live reconnect goroutine dial out.
	t.Cleanup(func() { setAmqpDialFunc(oldDial) })

	c := NewAMQPClient(amqpHost, &stubLogger{})
	t.Cleanup(func() { closeAndWaitForReconnect(c) })

	assert.Equal(t, defaultReconnectDelay, c.reconnectDelay)
	assert.Equal(t, defaultReconnectMaxDelay, c.reconnectMaxDelay)
	assert.Equal(t, defaultReInitDelay, c.reInitDelay)
	assert.Equal(t, defaultResendDelay, c.resendDelay)
}

// closeAndWaitForReconnect closes the client and waits for its background
// reconnection goroutine to fully exit. Without this wait a goroutine leaked
// from one test can, via the package-global dial func, dial a later test's fake
// connection and race it. Close itself stays non-blocking in production; this
// deterministic wait lives only in tests. The timeout is a safety net — with
// the in-test stub dialers the goroutine exits near-instantly once done closes.
func closeAndWaitForReconnect(c *AMQPClientImpl) {
	_ = c.Close()
	if c.reconnectDone == nil {
		return
	}
	select {
	case <-c.reconnectDone:
	case <-time.After(2 * time.Second):
	}
}

// TestAMQPClientConsumeFromQueuePassesArgs pins the per-consumer arguments
// passthrough: x-stream-offset and friends must reach basic.consume, while the
// no-args path stays byte-identical to the pre-Args nil table.
func TestAMQPClientConsumeFromQueuePassesArgs(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want amqp.Table
	}{
		{"stream_offset", map[string]any{"x-stream-offset": streamOffsetFirst}, amqp.Table{"x-stream-offset": streamOffsetFirst}},
		{"numeric_offset", map[string]any{"x-stream-offset": int64(12)}, amqp.Table{"x-stream-offset": int64(12)}},
		// amqp091 dispatches on the dynamic type: int64 encodes as 'l' (64-bit),
		// int as 'I' (32-bit, truncating). The table must carry int64 here.
		{"offset_past_max_int32", map[string]any{"x-stream-offset": int64(1) << 32}, amqp.Table{"x-stream-offset": int64(4294967296)}},
		{"nil_map", nil, nil},
		{"empty_map", map[string]any{}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deliveries := make(chan amqp.Delivery)
			close(deliveries)
			ch := &fakeChannel{consumeCh: deliveries}
			c := newClientWithFakeChannel(t, ch)

			out, err := c.ConsumeFromQueue(context.Background(), ConsumeOptions{
				Queue:         "q",
				Consumer:      "c",
				PrefetchCount: 10,
				Args:          tt.args,
			})

			require.NoError(t, err)
			require.NotNil(t, out)
			assert.Equal(t, tt.want, ch.gotConsumeArgs)
		})
	}
}

// --- messaging.publishtimeout: the aggregate per-publish bound (#1250) ---

// publishBoundClient builds a ready fake-channel client whose per-publish knobs
// are set explicitly, so a bound test never inherits newClientWithFakeChannel's
// 15ms confirmation wait by accident.
func publishBoundClient(t *testing.T, ch *fakeChannel, publishTimeout, connectionTimeout time.Duration) *AMQPClientImpl {
	t.Helper()
	c := newClientWithFakeChannel(t, ch)
	c.publishTimeout = publishTimeout
	c.connectionTimeout = connectionTimeout
	// The production default attempt ceiling: every bound test wants the bound,
	// not the ceiling, to be what ends the publish.
	c.maxPublishAttempts = defaultMaxPublishAttempts
	return c
}

// TestPublishBytesAggregateBoundFires pins the point of the key: a publish the
// broker never confirms ends in a deadline error inside the bound instead of
// riding readytimeout + maxpublishattempts x connectiontimeout to the attempt
// ceiling. Without the bound the same client returns ErrPublishRetriesExhausted
// (never context.DeadlineExceeded) after every attempt has burned a full
// confirmation wait — that is the failure this asserts away.
func TestPublishBytesAggregateBoundFires(t *testing.T) {
	ch := &fakeChannel{}
	// 150ms bound over a 50ms confirmation wait: attempt 1 and 2 time out inside
	// the bound, and the third is refused (or expires mid-wait) — either exit is
	// context.DeadlineExceeded. Unbounded, the 5-attempt ceiling would take 250ms
	// and report ErrPublishRetriesExhausted.
	c := publishBoundClient(t, ch, 150*time.Millisecond, 50*time.Millisecond)

	start := time.Now()
	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("x"))
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded from the aggregate bound, got %v", err)
	}
	// The cause chain still reports WHY the attempts were failing, so a caller
	// that branches on the cause is not left with a bare deadline.
	if !errors.Is(err, ErrPublishConfirmTimeout) {
		t.Errorf("expected the confirm-timeout cause wrapped into the deadline error, got %v", err)
	}
	// Generous upper margin only — the assertion of record is the error identity,
	// not the clock. 3s is far below the unbounded ceiling this test would hit if
	// the bound were dropped for a much slower confirmation wait.
	if elapsed > 3*time.Second {
		t.Errorf("publish did not return inside a generous margin: took %s", elapsed)
	}
}

// TestPublishBytesConfirmationInsideBoundIsNotAFailure is the hazard the floor
// validation exists for: a confirmation that lands INSIDE the bound must be a
// success, never a truncated false failure. A per-attempt wrap, a bound applied
// to the wrong context, or a cancel that fires early would turn this ACK into an
// error — this is the guard that keeps the bound from manufacturing duplicates.
func TestPublishBytesConfirmationInsideBoundIsNotAFailure(t *testing.T) {
	ch := &fakeChannel{}
	// The confirmation wait (1s) is longer than the bound (400ms) on purpose: the
	// only thing that can end this publish early is the bound, so an ACK at
	// roughly a quarter of it proves the bound did not truncate a healthy publish.
	c := publishBoundClient(t, ch, 400*time.Millisecond, time.Second)

	ackNextSuccessfulPublishAfter(t.Context(), t, c, ch, 100*time.Millisecond)

	err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("x"))
	if err != nil {
		t.Fatalf("confirmation inside the bound must succeed, got %v", err)
	}
	if errors.Is(err, ErrPublishConfirmTimeout) {
		t.Errorf("confirmation inside the bound reported as a confirm timeout: %v", err)
	}
}

// TestPublishBytesUnsetBoundLeavesContextUnbounded is the byte-identical-behavior
// regression guard: with the key unset, a deadline-free caller must still reach
// the broker with a deadline-free context — the key is opt-in, so an unset
// deployment must not acquire a deadline it never asked for.
func TestPublishBytesUnsetBoundLeavesContextUnbounded(t *testing.T) {
	ch := &fakeChannel{}
	c := publishBoundClient(t, ch, 0, time.Second)
	ackNextSuccessfulPublish(t.Context(), t, c, ch)

	if err := c.publishBytes(context.Background(), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("x")); err != nil {
		t.Fatalf("unbounded publish failed: %v", err)
	}

	if _, ok := ch.lastPublishCtxDeadline(); ok {
		t.Error("unset messaging.publishtimeout must leave the publish context deadline-free")
	}
}

// TestPublishBytesEffectiveDeadlineIsTheTighterOfCallerAndBound pins the layering
// rule: the derived context carries min(caller deadline, bound). Each case names a
// distinct expected ceiling so a wrap that ignored the caller (or ignored the key)
// shows up as a deadline from the wrong operand rather than as a passing test.
func TestPublishBytesEffectiveDeadlineIsTheTighterOfCallerAndBound(t *testing.T) {
	// Every case here sets at least one of the two operands, so every case expects
	// a deadline. The neither-set case is
	// TestPublishBytesUnsetBoundLeavesContextUnbounded, which owns that regression
	// by name; repeating it here would assert the same call with the same inputs
	// twice. maxRemaining is the TIGHTER operand — the looser one is always at
	// least 10x larger, so picking the wrong one overshoots by an order of
	// magnitude rather than by a margin.
	const (
		tight = 200 * time.Millisecond
		loose = 30 * time.Second
	)
	tests := []struct {
		name string
		// callerTimeout <= 0 means the caller passes a deadline-free context.
		callerTimeout  time.Duration
		publishTimeout time.Duration
		maxRemaining   time.Duration
	}{
		{name: "caller_tighter_than_bound", callerTimeout: tight, publishTimeout: loose, maxRemaining: tight},
		{name: "bound_tighter_than_caller", callerTimeout: loose, publishTimeout: tight, maxRemaining: tight},
		{name: "bound_only", callerTimeout: 0, publishTimeout: tight, maxRemaining: tight},
		{name: "caller_only", callerTimeout: tight, publishTimeout: 0, maxRemaining: tight},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ch := &fakeChannel{}
			c := publishBoundClient(t, ch, tt.publishTimeout, time.Second)
			ackNextSuccessfulPublish(t.Context(), t, c, ch)

			if err := c.publishBytes(callerContext(t, tt.callerTimeout), publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte("x")); err != nil {
				t.Fatalf("publish failed: %v", err)
			}

			assertEffectiveDeadline(t, ch, tt.maxRemaining)
		})
	}
}

// callerContext builds the context a caller would pass: deadline-free when
// timeout is non-positive, otherwise bounded by it for the life of the test.
func callerContext(t *testing.T, timeout time.Duration) context.Context {
	t.Helper()
	if timeout <= 0 {
		return context.Background()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return ctx
}

// assertEffectiveDeadline checks the deadline the client's derived context
// actually carried into the broker call: present, not already expired, and no
// looser than maxRemaining — which is how a wrap that consulted the wrong
// operand shows up.
func assertEffectiveDeadline(t *testing.T, ch *fakeChannel, maxRemaining time.Duration) {
	t.Helper()
	deadline, ok := ch.lastPublishCtxDeadline()
	if !ok {
		t.Fatal("publish attempt carried no deadline, want one from the tighter of caller and bound")
	}
	remaining := time.Until(deadline)
	if remaining > maxRemaining {
		t.Errorf("effective deadline came from the looser operand: %s remaining, want <= %s", remaining, maxRemaining)
	}
	if remaining <= 0 {
		t.Errorf("effective deadline already expired at the publish attempt: %s remaining", remaining)
	}
}

// ===== Shared retry epilogue (#1497) =====

// publishRetryTestOptions is the exchange/routing key every retry-epilogue test
// publishes on.
var publishRetryTestOptions = publishOptions{Exchange: "ex", RoutingKey: "rk"}

// attributeKeys returns the attribute keys in emission order, so a test pins the
// span event's shape and not just its contents.
func attributeKeys(attrs []attribute.KeyValue) []string {
	out := make([]string, 0, len(attrs))
	for _, kv := range attrs {
		out = append(out, string(kv.Key))
	}
	return out
}

// retryReasonsFromMetrics returns one entry per recorded retry, carrying the
// retry.reason attribute of the counter datapoint it came from.
func retryReasonsFromMetrics(t *testing.T, rm metricdata.ResourceMetrics) []string {
	t.Helper()
	m := obtest.FindMetric(rm, "messaging.client.publish.retries")
	require.NotNil(t, m, "publish retry counter not recorded")
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok, "publish retry counter is not an int64 sum")
	var reasons []string
	for _, dp := range sum.DataPoints {
		value, found := dp.Attributes.Value(attribute.Key("retry.reason"))
		require.True(t, found, "retry datapoint carries no retry.reason")
		for i := int64(0); i < dp.Value; i++ {
			reasons = append(reasons, value.AsString())
		}
	}
	slices.Sort(reasons)
	return reasons
}

// TestPublishRetryEpilogueRecordsEveryArm pins the ROUTING the epilogue applies
// to each of the three failed-attempt arms: the arm's log message and its metric
// and span-event reasons each reach their own sink, along with the log fields and
// the span-event attribute keys in emission order, plus the NACK arm's delivery
// tag on both the log and the span, which the returned arm carries too. The reason vocabularies themselves are pinned
// against the production arms by TestPublishAttemptClassifiesTheOutcome.
func TestPublishRetryEpilogueRecordsEveryArm(t *testing.T) {
	publishErr := errors.New("boom")
	nackTag := uint64(7)

	tests := []struct {
		name         string
		arm          *retryArm
		wantLogPairs [][2]string
		wantAttrKeys []string
		wantSpanTag  int64 // 0 when the arm carries no delivery tag
	}{
		{
			name: "publish_error_arm",
			arm: &retryArm{
				cause:        publishErr,
				logCause:     publishErr,
				logMsg:       "Publish failed, retrying...",
				metricReason: "publish_error",
				spanReason:   "publish error",
			},
			wantLogPairs: [][2]string{{"error", "boom"}, {"retry_count", "3"}},
			wantAttrKeys: []string{"reason", "error.type", "retry_count"},
		},
		{
			name: "nack_arm",
			arm: &retryArm{
				cause:        ErrPublishNacked,
				deliveryTag:  &nackTag,
				logMsg:       "Message publish not acknowledged, retrying...",
				metricReason: "nack",
				spanReason:   "message not acknowledged",
			},
			wantLogPairs: [][2]string{{"delivery_tag", "7"}, {"retry_count", "3"}},
			wantAttrKeys: []string{
				"reason",
				"messaging.rabbitmq.message.delivery_tag",
				"retry_count",
			},
			wantSpanTag: 7,
		},
		{
			name: "returned_arm",
			arm: &retryArm{
				cause:        ErrPublishUnroutable,
				deliveryTag:  &nackTag,
				returned:     &publishReturn{replyCode: amqp.NoRoute, replyText: "NO_ROUTE", messageID: "m-1"},
				logMsg:       "Message returned by broker as unroutable, retrying...",
				metricReason: "returned",
				spanReason:   "message returned",
			},
			wantLogPairs: [][2]string{
				{"delivery_tag", "7"},
				{"amqp_reply_code", "312"},
				{"amqp_reply_text", "NO_ROUTE"},
				{"exchange", "ex"},
				{"routing_key", "rk"},
				{"message_id", "m-1"},
				{"retry_count", "3"},
			},
			// The broker's reply text stays off the span (ADR-083).
			wantAttrKeys: []string{
				"reason",
				"messaging.rabbitmq.message.delivery_tag",
				"retry_count",
			},
			wantSpanTag: 7,
		},
		{
			name: "confirm_timeout_arm",
			arm: &retryArm{
				cause:        ErrPublishConfirmTimeout,
				logMsg:       "Publish confirmation timeout, retrying...",
				metricReason: "timeout",
				spanReason:   "confirmation timeout",
			},
			wantLogPairs: [][2]string{{"retry_count", "3"}},
			wantAttrKeys: []string{"reason", "retry_count"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exporter, cleanupTracing := setupTestTracing(t)
			defer cleanupTracing()
			mp, cleanupMetrics := setupConsumeMetrics(t)
			defer cleanupMetrics()

			log := newRecordingLogger()
			c := &AMQPClientImpl{m: &sync.RWMutex{}, log: log, done: make(chan bool)}
			ctx, span := otel.Tracer("retry-epilogue-test").Start(context.Background(), "publish")

			require.NoError(t, c.publishRetryEpilogue(ctx, publishRetryTestOptions, time.Now(), span, 3, tt.arm))
			span.End()

			assert.Equal(t, tt.wantLogPairs, log.Line(t, tt.arm.logMsg).Pairs)
			assert.Equal(t, []string{tt.arm.metricReason}, retryReasonsFromMetrics(t, mp.Collect(t)))

			spans := exporter.GetSpans()
			require.Len(t, spans, 1)
			require.Len(t, spans[0].Events, 1)
			event := spans[0].Events[0]
			assert.Equal(t, eventPublishRetry, event.Name)
			assert.Equal(t, tt.wantAttrKeys, attributeKeys(event.Attributes))
			assertAttributeValue(t, event.Attributes, "reason", tt.arm.spanReason)
			if tt.wantSpanTag != 0 {
				assertAttribute(t, event.Attributes, "messaging.rabbitmq.message.delivery_tag", tt.wantSpanTag)
			}
		})
	}
}

// TestPublishRetryEpilogueRecordsNoRetryOnTheLastAttempt requires the attempt
// that reaches the ceiling to skip every retry sink: no retry follows it, so a
// "retrying..." WARN, a retry count or a retry span event would each over-count by
// one. The epilogue is shared, so this holds for every arm. The span instead gets
// one exhausted event carrying the attempt's reason and delivery tag, since the
// terminal status records only the exhaustion wrapper's type.
func TestPublishRetryEpilogueRecordsNoRetryOnTheLastAttempt(t *testing.T) {
	exporter, cleanupTracing := setupTestTracing(t)
	defer cleanupTracing()
	mp, cleanupMetrics := setupConsumeMetrics(t)
	defer cleanupMetrics()

	log := newRecordingLogger()
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: log, done: make(chan bool), maxPublishAttempts: 2}
	ctx, span := otel.Tracer("retry-epilogue-test").Start(context.Background(), "publish")
	tag := uint64(7)
	arm := &retryArm{
		cause:        ErrPublishUnroutable,
		deliveryTag:  &tag,
		returned:     &publishReturn{replyCode: amqp.NoRoute, replyText: "NO_ROUTE", messageID: "m-1"},
		logMsg:       "Message returned by broker as unroutable, retrying...",
		metricReason: "returned",
		spanReason:   "message returned",
	}

	err := c.publishRetryEpilogue(ctx, publishRetryTestOptions, time.Now(), span, 2, arm)
	span.End()

	require.ErrorIs(t, err, ErrPublishRetriesExhausted)
	require.ErrorIs(t, err, ErrPublishUnroutable)
	require.Len(t, log.Lines(), 1, "the last attempt must not log a retry")
	// The last attempt's details are logged once, on the terminal WARN.
	line := log.Line(t, "Publish failed after its last attempt, giving up")
	assert.Equal(t, logger.LevelWarn, line.Level)
	assert.Equal(t, []string{ErrPublishUnroutable.Error()}, line.Values("error"))
	assert.Equal(t, []string{"2"}, line.Values("attempts"))
	assert.Equal(t, []string{"7"}, line.Values("delivery_tag"))
	assert.Equal(t, []string{"312"}, line.Values("amqp_reply_code"))
	assert.Equal(t, []string{"NO_ROUTE"}, line.Values("amqp_reply_text"))
	assert.Equal(t, []string{"m-1"}, line.Values("message_id"))
	assert.Empty(t, line.Values("retry_count"), "the last attempt is not a retry")
	assert.Nil(t, obtest.FindMetric(mp.Collect(t), "messaging.client.publish.retries"), "the last attempt must not count a retry")
	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	var exhausted [][]attribute.KeyValue
	for _, event := range spans[0].Events {
		assert.NotEqual(t, eventPublishRetry, event.Name, "the last attempt must not add a retry event")
		if event.Name == eventPublishExhausted {
			exhausted = append(exhausted, event.Attributes)
		}
	}
	require.Len(t, exhausted, 1, "the last attempt must add one exhausted event")
	// The broker's reply text stays off the span (ADR-083).
	assert.Equal(t, []string{
		"reason",
		"messaging.rabbitmq.message.delivery_tag",
		"attempts",
	}, attributeKeys(exhausted[0]))
	assertAttributeValue(t, exhausted[0], "reason", "message returned")
	assertAttribute(t, exhausted[0], "messaging.rabbitmq.message.delivery_tag", int64(7))
	assertAttribute(t, exhausted[0], "attempts", int64(2))
}

// TestPublishRetryEpilogueCeilingAndBackoff pins the attempt ceiling and the
// cancelable wait the epilogue applies.
func TestPublishRetryEpilogueCeilingAndBackoff(t *testing.T) {
	tests := []struct {
		name        string
		maxAttempts int
		retryCount  int
		backoff     time.Duration
		cancelCtx   bool
		shutdown    bool
		wantErr     error
		// wantWaited is the backoff the epilogue must actually serve;
		// wantMaxElapsed, when set, is the ceiling a run that SKIPS it must stay
		// under.
		wantWaited     time.Duration
		wantMaxElapsed time.Duration
	}{
		{
			name:        "under_ceiling_waits_the_backoff",
			maxAttempts: 3,
			retryCount:  1,
			backoff:     25 * time.Millisecond,
			wantWaited:  25 * time.Millisecond,
		},
		{
			name:        "at_ceiling_is_exhausted_before_waiting",
			maxAttempts: 2,
			retryCount:  2,
			backoff:     500 * time.Millisecond,
			wantErr:     ErrPublishRetriesExhausted,
			// The ceiling short-circuits the wait, so the 500ms backoff is never
			// served: a run that reaches it takes at least that long.
			wantMaxElapsed: 100 * time.Millisecond,
		},
		{
			name:        "unbounded_attempts_never_exhaust",
			maxAttempts: 0,
			retryCount:  99,
			backoff:     0,
		},
		{
			name:        "zero_backoff_returns_immediately",
			maxAttempts: 5,
			retryCount:  1,
			backoff:     0,
			// Nothing is waited on, so the epilogue must return well inside the
			// ceiling the other skipping rows use.
			wantMaxElapsed: 100 * time.Millisecond,
		},
		{
			name:           "cancel_during_backoff_aborts",
			maxAttempts:    5,
			retryCount:     1,
			backoff:        500 * time.Millisecond,
			cancelCtx:      true,
			wantErr:        context.Canceled,
			wantMaxElapsed: 100 * time.Millisecond,
		},
		{
			name:           "shutdown_during_backoff_aborts",
			maxAttempts:    5,
			retryCount:     1,
			backoff:        500 * time.Millisecond,
			shutdown:       true,
			wantErr:        errShutdown,
			wantMaxElapsed: 100 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &AMQPClientImpl{
				m:                  &sync.RWMutex{},
				log:                &stubLogger{},
				done:               make(chan bool),
				maxPublishAttempts: tt.maxAttempts,
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelCtx {
				cancel()
			}
			if tt.shutdown {
				close(c.done)
			}
			arm := &retryArm{
				cause:        ErrPublishNacked,
				logMsg:       "Message publish not acknowledged, retrying...",
				metricReason: "nack",
				spanReason:   "message not acknowledged",
				backoff:      tt.backoff,
			}

			start := time.Now()
			err := c.publishRetryEpilogue(ctx, publishRetryTestOptions, start, trace.SpanFromContext(ctx), tt.retryCount, arm)
			elapsed := time.Since(start)

			if tt.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tt.wantErr)
				require.ErrorIs(t, err, ErrPublishNacked, "the terminal error must still name the last cause")
			}
			assert.GreaterOrEqual(t, elapsed, tt.wantWaited)
			if tt.wantMaxElapsed > 0 {
				assert.Less(t, elapsed, tt.wantMaxElapsed, "the epilogue served a backoff it must have skipped")
			}
		})
	}
}

// TestPublishRetryEpilogueZeroBackoffSkipsTheWait pins that a zero backoff
// returns BEFORE the cancelable wait: the context here is already canceled, so a
// wait that ran at all would abort instead. Repeated because the select would
// pick among ready cases.
func TestPublishRetryEpilogueZeroBackoffSkipsTheWait(t *testing.T) {
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: &stubLogger{}, done: make(chan bool)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	arm := &retryArm{
		cause:        ErrPublishConfirmTimeout,
		logMsg:       "Publish confirmation timeout, retrying...",
		metricReason: "timeout",
		spanReason:   "confirmation timeout",
	}

	for i := 0; i < 20; i++ {
		require.NoError(t, c.publishRetryEpilogue(ctx, publishRetryTestOptions, time.Now(), trace.SpanFromContext(ctx), 1, arm))
	}
}

// publishAttemptCase is one expected classification of a failed or confirmed
// attempt. A nil wantCause is the ACKed case, which must produce no arm at all.
type publishAttemptCase struct {
	name         string
	publishErr   error
	confirm      *amqp.Confirmation
	unroutable   bool // the broker returns the publish before acking it
	wantCause    error
	wantLogCause bool
	wantTag      uint64 // 0 when the arm carries no delivery tag
	wantReturned bool
	wantLogMsg   string
	wantMetric   string
	wantSpan     string
	wantBackoff  time.Duration
}

// TestArmPublishFailureBuildsOnlyForAFailure pins the helper's two contracts:
// it answers nil when the publish reached the broker, and it is PURE — dropping
// the pending registration belongs to the caller, beside the other cleanups on
// that path.
func TestArmPublishFailureBuildsOnlyForAFailure(t *testing.T) {
	c := &AMQPClientImpl{resendDelay: 250 * time.Millisecond}
	key := confirmKey{generation: 7, tag: 42}
	c.pendingPublishes.Store(key, &pendingPublish{confirm: make(chan publishConfirm, 1)})

	require.Nil(t, c.armPublishFailure(nil), "a publish that reached the broker has no retry arm")

	cause := errors.New("dial tcp: connection refused")
	arm := c.armPublishFailure(cause)
	require.NotNil(t, arm)
	assert.Equal(t, cause, arm.cause)
	assert.Equal(t, cause, arm.logCause, "the publish-error arm is the one that logs a cause")
	assert.Nil(t, arm.deliveryTag, "only the NACK arm carries a delivery tag")
	assert.Equal(t, "Publish failed, retrying...", arm.logMsg)
	assert.Equal(t, "publish_error", arm.metricReason)
	assert.Equal(t, "publish error", arm.spanReason)
	assert.Equal(t, 250*time.Millisecond, arm.backoff)

	_, still := c.pendingPublishes.Load(key)
	assert.True(t, still, "the helper must not drop the pending registration")
}

// TestPublishAttemptClassifiesTheOutcome pins which arm each failed attempt
// hands back — including the backoff it selects and the NACK arm's delivery tag —
// and that a broker ACK produces no arm at all.
func TestPublishAttemptClassifiesTheOutcome(t *testing.T) {
	tests := []publishAttemptCase{
		{
			name:         "publish_error_arm",
			publishErr:   errFakePublishTransient,
			wantCause:    errFakePublishTransient,
			wantLogCause: true,
			wantLogMsg:   "Publish failed, retrying...",
			wantMetric:   "publish_error",
			wantSpan:     "publish error",
			wantBackoff:  5 * time.Millisecond,
		},
		{
			name:        "nack_arm",
			confirm:     &amqp.Confirmation{Ack: false, DeliveryTag: 1},
			wantCause:   ErrPublishNacked,
			wantTag:     1,
			wantLogMsg:  "Message publish not acknowledged, retrying...",
			wantMetric:  "nack",
			wantSpan:    "message not acknowledged",
			wantBackoff: 7 * time.Millisecond,
		},
		{
			name:         "returned_arm",
			unroutable:   true,
			wantCause:    ErrPublishUnroutable,
			wantTag:      1,
			wantReturned: true,
			wantLogMsg:   "Message returned by broker as unroutable, retrying...",
			wantMetric:   "returned",
			wantSpan:     "message returned",
			wantBackoff:  7 * time.Millisecond,
		},
		{
			name:        "confirm_timeout_arm",
			wantCause:   ErrPublishConfirmTimeout,
			wantLogMsg:  "Publish confirmation timeout, retrying...",
			wantMetric:  "timeout",
			wantSpan:    "confirmation timeout",
			wantBackoff: 0,
		},
		{
			name:    "ack_produces_no_arm",
			confirm: &amqp.Confirmation{Ack: true, DeliveryTag: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ch := &fakeChannel{publishErr: tt.publishErr}
			// Mandatory on every case, so every exit must also drop the index entry.
			options := publishRetryTestOptions
			options.Mandatory = true
			if tt.unroutable {
				ch.unroutableRemaining = 1
			}
			c := newClientWithFakeChannel(t, ch)
			// Only the confirm-timeout case keeps the helper's 15ms wait: it is its subject.
			if !errors.Is(tt.wantCause, ErrPublishConfirmTimeout) {
				c.connectionTimeout = 5 * time.Second
			}
			c.resendDelay = 5 * time.Millisecond
			c.nackBackoff = 7 * time.Millisecond
			if tt.confirm != nil {
				sendConfirmsAfterEachAttempt(t, c, ch, *tt.confirm)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			publishing := (&AMQPClientImpl{}).preparePublishing(ctx, options, []byte("msg"))
			arm, termErr := c.publishAttempt(
				ctx, options, &publishing, time.Now(), trace.SpanFromContext(ctx), nil,
			)
			require.NoError(t, termErr)
			tt.assertArm(t, arm)
			assert.Empty(t, pendingKeys(c), "the attempt must leave nothing tracked")
		})
	}
}

// assertArm checks the arm publishAttempt handed back against the case.
func (tc *publishAttemptCase) assertArm(t *testing.T, arm *retryArm) {
	t.Helper()
	if tc.wantCause == nil {
		assert.Nil(t, arm, "an ACKed publish must not produce a retry arm")
		return
	}
	require.NotNil(t, arm)
	assert.Equal(t, tc.wantCause, arm.cause)
	if tc.wantLogCause {
		assert.Equal(t, tc.wantCause, arm.logCause)
	} else {
		require.NoError(t, arm.logCause, "only the publish-error arm logs a cause")
	}
	if tc.wantTag == 0 {
		assert.Nil(t, arm.deliveryTag, "only the NACK and returned arms carry a delivery tag")
	} else {
		require.NotNil(t, arm.deliveryTag)
		assert.Equal(t, tc.wantTag, *arm.deliveryTag)
	}
	if tc.wantReturned {
		require.NotNil(t, arm.returned)
		assert.Equal(t, uint16(amqp.NoRoute), arm.returned.replyCode)
	} else {
		assert.Nil(t, arm.returned, "only the returned arm carries the broker's return")
	}
	assert.Equal(t, tc.wantLogMsg, arm.logMsg)
	assert.Equal(t, tc.wantMetric, arm.metricReason)
	assert.Equal(t, tc.wantSpan, arm.spanReason)
	assert.Equal(t, tc.wantBackoff, arm.backoff)
}

// TestPublishBytesKeepsMessageIDStableAcrossRetries guards #1546: the message
// id identifies one logical publish, so every retry attempt of that publish
// must carry the id the first attempt used. Minting it per attempt made a
// retried message unrecognizable as the same publish on the wire and in the
// delivery-identity log fallback.
func TestPublishBytesKeepsMessageIDStableAcrossRetries(t *testing.T) {
	ch := &fakeChannel{publishFailuresRemaining: 1}
	c := newClientWithFakeChannel(t, ch)
	c.resendDelay = time.Millisecond
	c.connectionTimeout = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ackNextSuccessfulPublish(ctx, t, c, ch)

	require.NoError(t, c.publishBytes(ctx, publishOptions{Exchange: "ex", RoutingKey: "rk"}, []byte(testMessageBody)))

	sent := ch.publishedMessages()
	require.Len(t, sent, 2, "one failed attempt plus the retry")
	assert.NotEmpty(t, sent[0].MessageId, "the first attempt must carry a minted id")
	assert.Equal(t, sent[0].MessageId, sent[1].MessageId, "the retry must reuse the first attempt's message id")
	assert.NotEmpty(t, sent[0].CorrelationId, "the first attempt must carry a correlation id")
	assert.Equal(t, sent[0].CorrelationId, sent[1].CorrelationId, "the retry must reuse the first attempt's correlation id")
	// The headers travel with the hoisted frame, so equality holds by construction
	// today. Pin it anyway: it is the contract, and re-inlining the prepare would
	// regenerate the traceparent and X-Request-ID per attempt without touching
	// either id assertion above.
	assert.NotEmpty(t, sent[0].Headers, "the first attempt must carry the injected trace headers")
	assert.Equal(t, sent[0].Headers, sent[1].Headers, "the retry must reuse the first attempt's headers")
}

// TestPublishBytesKeepsASuppliedMessageIDAcrossRetries pins the seam where #1546's
// hoist meets ADR-105's relay id: the mint runs once above the retry loop, and a
// SUPPLIED id must survive it untouched, so every attempt of a relayed publish carries
// the ledger row id rather than a UUID minted in its place.
func TestPublishBytesKeepsASuppliedMessageIDAcrossRetries(t *testing.T) {
	const rowID = "11111111-2222-4333-8444-555555555555"
	ch := &fakeChannel{publishFailuresRemaining: 1}
	c := newClientWithFakeChannel(t, ch)
	c.resendDelay = time.Millisecond
	c.connectionTimeout = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ackNextSuccessfulPublish(ctx, t, c, ch)

	require.NoError(t, c.publishBytes(ctx, publishOptions{
		Exchange:   "ex",
		RoutingKey: "rk",
		props:      &publishdoor.MessageProps{MessageID: rowID},
	}, []byte(testMessageBody)))

	sent := ch.publishedMessages()
	require.Len(t, sent, 2, "one failed attempt plus the retry")
	assert.Equal(t, rowID, sent[0].MessageId, "the supplied id is not replaced by a minted one")
	assert.Equal(t, rowID, sent[1].MessageId, "the retry re-sends the supplied id")
}

// TestPreparePublishingCarriesTheStandardProperties pins the NKH1 §6.2/§6.5
// property set: the framework populates every one of these, no caller can.
func TestPreparePublishingCarriesTheStandardProperties(t *testing.T) {
	c := &AMQPClientImpl{appID: "orders-service"}

	before := time.Now()
	pub := c.preparePublishing(context.Background(), publishOptions{props: &publishdoor.MessageProps{
		ContentType: publishdoor.ContentTypeJSON,
		EventType:   "orders.created",
		MessageID:   "row-1",
	}}, []byte(testMessageBody))
	after := time.Now()

	assert.Equal(t, amqp.Persistent, pub.DeliveryMode)
	assert.Equal(t, "orders-service", pub.AppId)
	assert.WithinDuration(t, before, pub.Timestamp, after.Sub(before),
		"the timestamp is stamped during the call")
	assert.Equal(t, "orders.created", pub.Type)
	assert.Equal(t, publishdoor.ContentTypeJSON, pub.ContentType)
	assert.Equal(t, "row-1", pub.MessageId)
}

// TestPreparePublishingDefaultsTheFrameworkSources covers the arms the property
// test above pins from the other side: nil props behave exactly as three empty
// strings — octet-stream, no type, a minted message id — and a client built by
// a struct literal — every test double in this package — still stamps a
// timestamp rather than the zero time.
func TestPreparePublishingDefaultsTheFrameworkSources(t *testing.T) {
	c := &AMQPClientImpl{}
	before := time.Now()

	pub := c.preparePublishing(context.Background(), publishOptions{}, []byte(testMessageBody))

	assert.Equal(t, contentTypeOctetStream, pub.ContentType)
	assert.Empty(t, pub.Type)
	assert.Empty(t, pub.AppId)
	assert.NotEmpty(t, pub.MessageId, "a publish with no relay id keeps a framework-minted one")
	assert.False(t, pub.Timestamp.Before(before), "a struct-literal client still stamps a timestamp")
}

// ===== Redial pacing after a connection close (#2139) =====

const (
	pacedRedialMsg  = "AMQP connection closed, waiting before redial"
	redialDialBound = 20
)

// redialStep scripts one dial of a redialHarness: a dial error, or a connection
// which closes hold after it opened (hold < 0: never). The connection's channel
// never opens, unless broker serves it through a fake broker, which hands init
// a channel from the production adapter. The last step repeats.
type redialStep struct {
	err    error
	hold   time.Duration
	broker bool
	conn   amqpConnection // served as is, when set
}

// redialHarness drives handleReconnect through a scripted dialer inside a
// synctest bubble, recording the fake instant of every dial.
type redialHarness struct {
	c     *AMQPClientImpl
	log   *recordingLogger
	steps []redialStep
	mu    sync.Mutex
	dials []time.Time
}

// runRedialBubble restores the dialer on the outer test, so the restore runs
// only after every bubble goroutine, handleReconnect included, has exited.
func runRedialBubble(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	oldDial := getAmqpDialFunc()
	t.Cleanup(func() { setAmqpDialFunc(oldDial) })
	synctest.Test(t, f)
}

// newRedialHarness must run inside the bubble: the client's channels are
// selected on there.
func newRedialHarness(t *testing.T, base, maxDelay time.Duration, steps ...redialStep) *redialHarness {
	t.Helper()
	log := newRecordingLogger()
	h := &redialHarness{log: log, steps: steps}
	h.c = &AMQPClientImpl{
		m:                 &sync.RWMutex{},
		log:               log,
		brokerURL:         amqpHost,
		reconnectDelay:    base,
		reconnectMaxDelay: maxDelay,
		reInitDelay:       time.Hour,
		done:              make(chan bool),
		reconnectDone:     make(chan struct{}),
	}
	setAmqpDialFunc(h.dial)
	go h.c.handleReconnect()
	return h
}

func (h *redialHarness) dial(string) (amqpConnection, error) {
	h.mu.Lock()
	n := len(h.dials)
	h.dials = append(h.dials, time.Now())
	h.mu.Unlock()
	// An unpaced loop never blocks, so fake time never advances: closing the
	// client here is what lets the test fail on the count instead of hanging.
	if n >= redialDialBound {
		_ = h.c.Close()
		return nil, errors.New("redial harness: dial bound passed")
	}
	step := h.steps[min(n, len(h.steps)-1)]
	if step.err != nil {
		return nil, step.err
	}
	if step.conn != nil {
		return step.conn, nil
	}
	if step.broker {
		return serveFakeBroker(step.hold)
	}
	return &redialConn{hold: step.hold}, nil
}

// serveFakeBroker opens a real amqp091 connection to a fake broker over
// net.Pipe, which blocks durably inside the bubble.
func serveFakeBroker(hold time.Duration) (amqpConnection, error) {
	client, server := net.Pipe()
	go runFakeBroker(server, hold)
	conn, err := amqp.Open(client, amqp.Config{SASL: []amqp.Authentication{&amqp.PlainAuth{Username: "guest", Password: gbtesting.FakePassword("amqp")}}})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return vendorConnection{conn: conn}, nil
}

func (h *redialHarness) dialCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.dials)
}

func (h *redialHarness) dialTimes() []time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.dials)
}

// stop closes the client and waits for handleReconnect to exit; safe after an
// earlier Close.
func (h *redialHarness) stop() {
	_ = h.c.Close()
	<-h.c.reconnectDone
}

// redialConn is a stubConn whose close fires hold after it opened.
type redialConn struct {
	stubConn
	hold time.Duration
}

// NotifyClose arms the close when changeConnection registers it, which is the
// fake instant connect() succeeds. The send cannot block: the client's notify
// channel holds one close.
func (r *redialConn) NotifyClose(ch chan *amqp.Error) chan *amqp.Error {
	if r.hold >= 0 {
		go func() {
			time.Sleep(r.hold)
			select {
			case ch <- &amqp.Error{Code: amqp.ConnectionForced, Reason: "CONNECTION_FORCED"}:
			default:
			}
		}()
	}
	return ch
}

// fakeBrokerReply is the method, within the request's class, and arguments
// the fake broker answers a request with.
type fakeBrokerReply struct {
	method uint16
	args   []byte
}

// runFakeBroker answers one client connection over net.Pipe with the frames
// amqp091 needs to open a connection and a confirm-mode channel, then sends
// connection.close 320 hold after the channel is ready (hold < 0: never).
// net.Pipe is unbuffered, so it drains every inbound frame in one loop, and
// after the 320 it only drains: amqp091's reader answers that close itself,
// and a second write from here would block both directions.
func runFakeBroker(conn net.Conn, hold time.Duration) {
	defer conn.Close()
	if _, err := io.ReadFull(conn, make([]byte, 8)); err != nil { // protocol header
		return
	}
	start := []byte{0, 9, 0, 0, 0, 0} // version 0-9, empty server-properties
	start = appendLongstr(start, "PLAIN")
	start = appendLongstr(start, "en_US")
	replies := map[[2]uint16]fakeBrokerReply{
		{10, 11}: {30, tuneArgs()},         // start-ok: tune
		{10, 40}: {41, []byte{0}},          // connection.open: open-ok
		{20, 10}: {11, []byte{0, 0, 0, 0}}, // channel.open: open-ok
		{85, 10}: {11, nil},                // confirm.select: select-ok
		{20, 40}: {41, nil},                // channel.close: close-ok
		{10, 50}: {51, nil},                // connection.close: close-ok
	}
	_ = writeMethodFrame(conn, 0, 10, 10, start)
	for {
		channel, class, method, err := readMethodFrame(conn)
		if err != nil {
			return
		}
		reply, ok := replies[[2]uint16{class, method}]
		if !ok {
			continue
		}
		_ = writeMethodFrame(conn, channel, class, reply.method, reply.args)
		if class != 85 || hold < 0 {
			continue
		}
		time.Sleep(hold)
		_ = writeMethodFrame(conn, 0, 10, 50, connectionForcedArgs())
		_, _ = io.Copy(io.Discard, conn)
		return
	}
}

func connectionForcedArgs() []byte {
	const reason = "CONNECTION_FORCED"
	args := binary.BigEndian.AppendUint16(nil, amqp.ConnectionForced)
	args = append(append(args, byte(len(reason))), reason...)
	return append(args, 0, 0, 0, 0) // class-id, method-id
}

// fakeFrameMax is the frame-max the fake's tune offers.
const fakeFrameMax = 131072

// tuneArgs offers channel-max 2047, fakeFrameMax and heartbeat 0, so the
// client sends nothing while the fake holds the connection.
func tuneArgs() []byte {
	args := binary.BigEndian.AppendUint16(nil, 2047)
	args = binary.BigEndian.AppendUint32(args, fakeFrameMax)
	return binary.BigEndian.AppendUint16(args, 0)
}

func appendLongstr(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
}

// writeMethodFrame writes one AMQP 0-9-1 method frame.
func writeMethodFrame(w io.Writer, channel, class, method uint16, args []byte) error {
	payload := binary.BigEndian.AppendUint16(nil, class)
	payload = binary.BigEndian.AppendUint16(payload, method)
	payload = append(payload, args...)
	frame := []byte{1} // method frame
	frame = binary.BigEndian.AppendUint16(frame, channel)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(payload)))
	frame = append(frame, payload...)
	_, err := w.Write(append(frame, 0xce))
	return err
}

// readMethodFrame reads frames until a method frame and returns its channel,
// class and method; other frames are drained unanswered.
func readMethodFrame(r io.Reader) (channel, class, method uint16, err error) {
	for {
		header := make([]byte, 7)
		if _, err = io.ReadFull(r, header); err != nil {
			return 0, 0, 0, err
		}
		size := binary.BigEndian.Uint32(header[3:])
		if size > fakeFrameMax-8 { // frame-max counts the 7-byte header and the frame-end
			return 0, 0, 0, errors.New("fake broker: frame larger than frame-max")
		}
		body := make([]byte, size+1) // payload + frame-end
		if _, err = io.ReadFull(r, body); err != nil {
			return 0, 0, 0, err
		}
		if header[0] == 1 && len(body) >= 5 {
			return binary.BigEndian.Uint16(header[1:]), binary.BigEndian.Uint16(body), binary.BigEndian.Uint16(body[2:]), nil
		}
	}
}

func TestHandleReconnectPacesRedialAfterImmediateClose(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, 10*time.Second, 10*time.Second, redialStep{hold: 0})
		defer h.stop()

		time.Sleep(200 * time.Millisecond)

		assert.Less(t, h.dialCount(), 10, "a connection that closes at once must not be redialed unpaced")
	})
}

func TestHandleReconnectStableCloseRedialsWithinBase(t *testing.T) {
	const base = 5 * time.Second
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, base, 0, redialStep{hold: 2 * base}, redialStep{hold: -1})
		defer h.stop()

		time.Sleep(3 * base)
		synctest.Wait()

		line := h.log.Line(t, pacedRedialMsg)
		assert.Equal(t, logger.LevelInfo, line.Level)
		assert.Equal(t, []string{"0"}, line.Values("attempt"))
		assert.Equal(t, []string{(2 * base).String()}, line.Values("uptime"))
		dials := h.dialTimes()
		require.Len(t, dials, 2)
		closedAt := dials[0].Add(2 * base)
		assert.Less(t, dials[1].Sub(closedAt), base, "a stable close redials within U[0, base)")
	})
}

func TestHandleReconnectStabilityWindowBoundary(t *testing.T) {
	const base = 5 * time.Second
	tests := []struct {
		name    string
		hold    time.Duration
		level   string
		attempt string
	}{
		{name: "uptime_equal_to_window_is_stable", hold: base, level: logger.LevelInfo, attempt: "0"},
		{name: "uptime_one_nanosecond_short_is_short_lived", hold: base - time.Nanosecond, level: logger.LevelWarn, attempt: "1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRedialBubble(t, func(t *testing.T) {
				h := newRedialHarness(t, base, 0, redialStep{hold: tc.hold}, redialStep{hold: -1})
				defer h.stop()

				time.Sleep(tc.hold)
				synctest.Wait()

				line := h.log.Line(t, pacedRedialMsg)
				assert.Equal(t, tc.level, line.Level)
				assert.Equal(t, []string{tc.attempt}, line.Values("attempt"))
				assert.Equal(t, []string{tc.hold.String()}, line.Values("uptime"))
			})
		})
	}
}

func TestHandleReconnectStabilityWindowDefaultsWithBase(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, 0, 0, redialStep{hold: time.Second}, redialStep{hold: -1})
		defer h.stop()

		time.Sleep(time.Second)
		synctest.Wait()

		line := h.log.Line(t, pacedRedialMsg)
		assert.Equal(t, logger.LevelWarn, line.Level)
		assert.Equal(t, []string{"1"}, line.Values("attempt"), "an unset reconnectDelay must still give the 5s window, not 0")
	})
}

func TestHandleReconnectDialErrorThenShortLivedKeepsClimbing(t *testing.T) {
	const base = 5 * time.Second
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, base, 0,
			redialStep{err: errors.New(dialFailMsg)}, redialStep{hold: time.Second}, redialStep{hold: -1})
		defer h.stop()

		// The dial error waits under 2*base, then the connection lives 1s.
		time.Sleep(2*base + time.Second)
		synctest.Wait()

		line := h.log.Line(t, pacedRedialMsg)
		assert.Equal(t, logger.LevelWarn, line.Level)
		assert.Equal(t, []string{"2"}, line.Values("attempt"), "connect success must not reset the ladder")
	})
}

func TestHandleReconnectStableCloseResetsLadder(t *testing.T) {
	const base = 5 * time.Second
	dialErr := errors.New(dialFailMsg)
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, base, 0,
			redialStep{err: dialErr}, redialStep{hold: 2 * base}, redialStep{err: dialErr}, redialStep{hold: -1})
		defer h.stop()

		// A dial-error wait under 2*base, 2*base of uptime, a stable wait under base.
		time.Sleep(5 * base)
		synctest.Wait()

		paced := h.log.Line(t, pacedRedialMsg)
		assert.Equal(t, logger.LevelInfo, paced.Level)
		assert.Equal(t, []string{"0"}, paced.Values("attempt"))
		failures := h.log.Matching(msgConnectFailed)
		require.Len(t, failures, 2)
		assert.Equal(t, []string{"1"}, failures[1].Values("attempt"), "the stable close must reset the ladder the first dial error climbed")
	})
}

// hostileBrokerURL carries a password with an unescaped '?', which amqp091 fails
// to parse before any network I/O.
const hostileBrokerURL = "amqp://user:s3cr?etPW@broker:5672/vh"

// brokerPasswordSecrets are the fragments of the s3cr*etPW passwords these tests
// dial, url.Parse's "%et" escape echo included; none may reach an error or a log.
var brokerPasswordSecrets = []string{"s3cr", "etPW", "%et"}

// assertNoBrokerPassword fails on any recorded field value that carries one of
// brokerPasswordSecrets.
func assertNoBrokerPassword(t *testing.T, lines []recordedLine) {
	t.Helper()
	for _, line := range lines {
		for _, pair := range line.Pairs {
			for _, secret := range brokerPasswordSecrets {
				assert.NotContains(t, pair[1], secret, "%q field %q", line.Msg, pair[0])
			}
		}
	}
}

func TestHandleReconnectRedactsDialErrorOnEveryAttempt(t *testing.T) {
	const base = 5 * time.Second
	runRedialBubble(t, func(t *testing.T) {
		_, dialErr := amqp.Dial(hostileBrokerURL)
		require.ErrorContains(t, dialErr, "s3cr", "premise: the vendor's error carries the password")
		h := newRedialHarness(t, base, 0, redialStep{err: dialErr})

		// The first retry waits under 2*base, so a second dial has failed by then.
		time.Sleep(2 * base)
		synctest.Wait()
		h.stop()

		failures := h.log.Matching(msgConnectFailed)
		require.GreaterOrEqual(t, len(failures), 2)
		assertNoBrokerPassword(t, h.log.Lines())
		for _, line := range failures {
			require.Len(t, line.Values("error"), 1)
			assert.Contains(t, line.Values("error")[0], `parse "xxxxx": invalid URL`, "a rejected broker URL is masked whole")
			assert.NotContains(t, line.Values("error")[0], "broker")
		}
	})
}

func TestHandleReconnectCloseDuringRedialWait(t *testing.T) {
	const base = 5 * time.Second
	tests := []struct {
		name string
		hold time.Duration
	}{
		{name: "stable_wait", hold: 2 * base},
		{name: "short_lived_wait", hold: time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRedialBubble(t, func(t *testing.T) {
				h := newRedialHarness(t, base, 0, redialStep{hold: tc.hold}, redialStep{hold: -1})
				defer h.stop()

				time.Sleep(tc.hold)
				synctest.Wait()
				h.log.Line(t, pacedRedialMsg)
				dials := h.dialCount()

				before := time.Now()
				require.NoError(t, h.c.Close())
				<-h.c.reconnectDone

				assert.Zero(t, time.Since(before), "Close must end the wait without fake time advancing")
				assert.Equal(t, dials, h.dialCount(), "no dial may follow Close")
			})
		})
	}
}

func TestWaitBeforeRedialReturnsAtOnceAfterClose(t *testing.T) {
	log := newRecordingLogger()
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: log, done: make(chan bool)}
	close(c.done)

	next, waited := c.waitBeforeRedial(3, 0)

	assert.False(t, waited)
	assert.Equal(t, 3, next, "a closing client must not climb the ladder")
	assert.Empty(t, log.Matching(pacedRedialMsg), "a closing client must log no paced wait")
}

func TestHandleReconnectPacesRedialAfterBrokerClose(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		h := newRedialHarness(t, 10*time.Second, 10*time.Second, redialStep{broker: true, hold: 0})
		defer h.stop()

		time.Sleep(200 * time.Millisecond)
		synctest.Wait()

		ready := h.log.Matching(msgInitReady)
		require.NotEmpty(t, ready, "the fake broker must serve the client")
		require.NotEmpty(t, h.log.Matching(pacedRedialMsg), "the broker's close must reach the redial wait")
		assert.Less(t, h.dialCount(), 10, "a broker that closes a ready connection at once must not be redialed unpaced")
		assert.Len(t, ready, h.dialCount(), "init must reach ready on every connection served")
	})
}

func TestHandleReconnectNotReadyDuringRedialWait(t *testing.T) {
	const base = 5 * time.Second
	tests := []struct {
		name  string
		hold  time.Duration
		level string
	}{
		{name: "stable_wait", hold: 2 * base, level: logger.LevelInfo},
		{name: "short_lived_wait", hold: time.Second, level: logger.LevelWarn},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRedialBubble(t, func(t *testing.T) {
				h := newRedialHarness(t, base, 0, redialStep{broker: true, hold: tc.hold}, redialStep{broker: true, hold: -1})
				defer h.stop()

				synctest.Wait()
				require.True(t, h.c.IsReady(), "the fake broker must hand init a ready channel")

				time.Sleep(tc.hold)
				synctest.Wait()

				assert.Equal(t, tc.level, h.log.Line(t, pacedRedialMsg).Level)
				assert.False(t, h.c.IsReady(), "IsReady must be false for the whole wait")
			})
		})
	}
}

// TestAMQPClientReopensAClosedChannelOnTheSameConnection drives a client from
// dial to ready, closes its channel, and pins that the client opens the next
// channel on the connection it already has.
func TestAMQPClientReopensAClosedChannelOnTheSameConnection(t *testing.T) {
	first, second := &fakeChannel{}, &fakeChannel{}
	conn := newFakeConnection(first, second)
	var dials atomic.Int32
	swapDialFunc(t, func(string) (amqpConnection, error) { dials.Add(1); return conn, nil })

	c := NewAMQPClient(amqpHost, &stubLogger{})
	t.Cleanup(func() { closeAndWaitForReconnect(c) })
	waitClientReady(t, c, 1)

	first.notifyCloseCh <- &amqp.Error{Code: amqp.NotFound, Reason: "NOT_FOUND"}
	waitClientReady(t, c, 2)

	channel, err := c.readyChannel()
	require.NoError(t, err)
	assert.Same(t, second, channel)
	assert.Equal(t, 2, conn.channelsOpened())
	assert.Equal(t, int32(1), dials.Load(), "a channel close must not redial")

	require.NoError(t, c.Close())
	waitSignal(t, c.reconnectDone, "reconnect goroutine to exit")
	assert.Equal(t, 1, conn.closeCount())
}

// ===== Channel re-open pacing (#1851) =====

const (
	pacedReopenMsg = "AMQP channel closed soon after it opened, waiting before re-open"
	reopenBase     = 5 * time.Second
	reopenMaxDelay = time.Minute
	// reopenChannelBound ends a loop that never blocks: fake time would not
	// advance under it, so the test would hang instead of failing on the count.
	reopenChannelBound = 200
)

func errExchangeGone() *amqp.Error {
	return &amqp.Error{Code: amqp.NotFound, Reason: "NOT_FOUND"}
}

// externalExchangeFixture is a registry that binds and consumes a queue on an
// exchange another service owns, over a broker that answers its passive declare
// with a 404 for as long as the exchange is absent.
type externalExchangeFixture struct {
	h        *redialHarness
	conn     *fakeConnection
	registry *Registry
	absent   atomic.Bool
	last     atomic.Pointer[fakeChannel]
}

func newExternalExchangeFixture(t *testing.T) *externalExchangeFixture {
	t.Helper()
	f := &externalExchangeFixture{}
	f.conn = &fakeConnection{script: func(n int) *fakeChannel {
		if n >= reopenChannelBound {
			_ = f.h.c.Close()
			return nil
		}
		ch := &fakeChannel{consumeCh: make(chan amqp.Delivery)}
		if f.absent.Load() {
			ch.exVerifyErr = errExchangeGone()
		}
		f.last.Store(ch)
		return ch
	}}
	f.h = newRedialHarness(t, reopenBase, reopenMaxDelay, redialStep{conn: f.conn})
	synctest.Wait()

	f.registry = NewRegistry(f.h.c, f.h.log)
	f.registry.RegisterExchange(NewExternalExchange(testExchangeName))
	f.registry.RegisterQueue(&QueueDeclaration{Name: testQueueName})
	f.registry.RegisterBinding(&BindingDeclaration{Queue: testQueueName, Exchange: testExchangeName})
	f.registry.RegisterConsumer(&ConsumerDeclaration{
		Queue: testQueueName, EventType: testEventType, Workers: 1, Handler: &countingTestHandler{},
	})
	require.NoError(t, f.registry.DeclareInfrastructure(t.Context()))
	require.NoError(t, f.registry.StartConsumers(t.Context()))
	return f
}

// loseExchange removes the exchange and closes the channel that was using it.
func (f *externalExchangeFixture) loseExchange() {
	f.absent.Store(true)
	f.last.Load().closeFromBroker(errExchangeGone())
}

func (f *externalExchangeFixture) stop() {
	f.registry.StopConsumers(context.Background())
	f.h.stop()
}

func TestRegistryAbsentExternalExchangeDoesNotSpinTheChannel(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		f := newExternalExchangeFixture(t)
		defer f.stop()
		time.Sleep(reopenBase)

		f.loseExchange()
		synctest.Wait()
		assert.Equal(t, 2, f.conn.channelsOpened(), "a healthy channel is replaced at once")

		time.Sleep(10 * reopenMaxDelay)
		synctest.Wait()
		opened := f.conn.channelsOpened()
		assert.Greater(t, opened, 3, "the client must keep re-opening the channel")
		assert.Less(t, opened, 100, "an exchange that stays absent must not re-open the channel unpaced")
	})
}

func TestRegistryRecoversOnceTheAbsentExternalExchangeIsBack(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		f := newExternalExchangeFixture(t)
		defer f.stop()

		f.loseExchange()
		time.Sleep(5 * reopenMaxDelay)
		f.absent.Store(false)
		// One capped re-open wait, then one capped re-subscribe wait.
		time.Sleep(2 * reopenMaxDelay)
		synctest.Wait()

		require.True(t, f.h.c.IsReady())
		assert.Equal(t, testQueueName, f.last.Load().boundQueue.q, "the binding must be restored on the live channel")
		states := f.registry.ConsumerStates()
		require.Len(t, states, 1)
		assert.True(t, states[0].Subscribed)
	})
}

// newReopenHarness is a connected client whose nth channel is channels[n],
// marked as the one a registry redeclares through.
func newReopenHarness(t *testing.T, channels ...*fakeChannel) (*redialHarness, *fakeConnection) {
	t.Helper()
	h, conn := newUnmarkedReopenHarness(t, channels...)
	h.c.markRedeclares()
	return h, conn
}

func newUnmarkedReopenHarness(t *testing.T, channels ...*fakeChannel) (*redialHarness, *fakeConnection) {
	t.Helper()
	conn := newFakeConnection(channels...)
	h := newRedialHarness(t, reopenBase, reopenMaxDelay, redialStep{conn: conn}, redialStep{hold: -1})
	synctest.Wait()
	require.True(t, h.c.IsReady())
	return h, conn
}

// pacedReopenValues returns one field of every paced re-open line the client logged, in
// order, and nil when it logged none.
func pacedReopenValues(log *recordingLogger, field string) []string {
	lines := log.Matching(pacedReopenMsg)
	if len(lines) == 0 {
		return nil
	}
	values := make([]string, 0, len(lines))
	for _, line := range lines {
		values = append(values, line.Values(field)...)
	}
	return values
}

func TestHandleReInitStabilityWindowBoundary(t *testing.T) {
	tests := []struct {
		name        string
		hold        time.Duration
		opened      int
		pacedUptime []string
	}{
		{name: "uptime_equal_to_window_reopens_at_once", hold: reopenBase, opened: 2},
		{name: "uptime_one_nanosecond_short_is_paced", hold: reopenBase - time.Nanosecond, opened: 1, pacedUptime: []string{"4.999999999s"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRedialBubble(t, func(t *testing.T) {
				first := &fakeChannel{}
				h, conn := newReopenHarness(t, first, &fakeChannel{})
				defer h.stop()

				time.Sleep(tc.hold)
				first.closeFromBroker(errExchangeGone())
				synctest.Wait()

				assert.Equal(t, tc.opened, conn.channelsOpened())
				assert.Equal(t, tc.pacedUptime, pacedReopenValues(h.log, "uptime"))
				assert.Equal(t, tc.opened == 2, h.c.IsReady(), "the client is not ready while it waits")
			})
		})
	}
}

// TestHandleReInitUnmarkedClientReopensAtOnce pins that a client no registry
// redeclares through, such as a pooled publisher's, is never paced.
func TestHandleReInitUnmarkedClientReopensAtOnce(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		channels := []*fakeChannel{{}, {}, {}, {}, {}, {}}
		h, conn := newUnmarkedReopenHarness(t, channels...)
		defer h.stop()
		start := time.Now()

		for i, ch := range channels[:len(channels)-1] {
			ch.closeFromBroker(errExchangeGone())
			synctest.Wait()
			require.Equal(t, i+2, conn.channelsOpened(), "the next channel must open with no wait")
			require.True(t, h.c.IsReady())
		}

		assert.Zero(t, time.Since(start))
		assert.Empty(t, h.log.Matching(pacedReopenMsg))
	})
}

// TestRegistryMarksOnlyItsOwnClient pins that a client which merely drives a
// pass, as a pooled publisher's does, keeps re-opening its channel at once.
func TestRegistryMarksOnlyItsOwnClient(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		f := newExternalExchangeFixture(t)
		defer f.stop()
		publisher, _ := newUnmarkedReopenHarness(t, &fakeChannel{})
		defer publisher.stop()

		f.registry.repair.pass(t.Context(), &repairSource{client: publisher.c})

		assert.True(t, f.h.c.redeclares.Load())
		assert.False(t, publisher.c.redeclares.Load())
	})
}

func TestHandleReInitHealthyChannelResetsTheLadder(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		channels := []*fakeChannel{{}, {}, {}, {}, {}}
		h, conn := newReopenHarness(t, channels...)
		defer h.stop()

		for i, uptime := range []time.Duration{0, time.Second, reopenBase, 0} {
			require.Equal(t, i+1, conn.channelsOpened())
			time.Sleep(uptime)
			channels[i].closeFromBroker(errExchangeGone())
			waitNextChannel(t, h, uint64(i+2))
		}

		assert.Equal(t, []string{"1", "2", "1"}, pacedReopenValues(h.log, "attempt"))
		assert.Equal(t, 1, h.dialCount(), "a channel close must not redial")
	})
}

// waitNextChannel advances fake time in small steps until the client is ready
// on generation, so the next channel's uptime starts within one step of now.
func waitNextChannel(t *testing.T, h *redialHarness, generation uint64) {
	t.Helper()
	for range reopenMaxDelay / time.Millisecond {
		synctest.Wait()
		if current, ready := h.c.channelGeneration(); ready && current == generation {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the client never became ready on generation %d", generation)
}

func TestHandleReInitWaitEndsWhenTheClientOrConnectionCloses(t *testing.T) {
	tests := []struct {
		name  string
		end   func(h *redialHarness, conn *fakeConnection)
		stops bool
	}{
		{name: "client_close", end: func(h *redialHarness, _ *fakeConnection) { _ = h.c.Close() }, stops: true},
		{name: "connection_close", end: func(_ *redialHarness, conn *fakeConnection) { conn.closeFromBroker() }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRedialBubble(t, func(t *testing.T) {
				first := &fakeChannel{}
				h, conn := newReopenHarness(t, first, &fakeChannel{})
				defer h.stop()
				first.closeFromBroker(errExchangeGone())
				synctest.Wait()
				require.Len(t, h.log.Matching(pacedReopenMsg), 1)

				before := time.Now()
				tc.end(h, conn)
				synctest.Wait()
				if tc.stops {
					<-h.c.reconnectDone
				}

				assert.Zero(t, time.Since(before), "the wait must end without fake time advancing")
				assert.Equal(t, !tc.stops, len(h.log.Matching(pacedRedialMsg)) == 1, "only a connection close hands over to the redial")
				assert.Equal(t, 1, conn.channelsOpened(), "no channel may be opened on a closed client or connection")
			})
		})
	}
}

// TestAMQPClientInFlightPublishRidesOutThePacedReopen pins that a publish whose
// channel closed is retried on the next channel, not failed as not connected
// while the client waits to open it.
func TestAMQPClientInFlightPublishRidesOutThePacedReopen(t *testing.T) {
	runRedialBubble(t, func(t *testing.T) {
		first, second := &fakeChannel{}, &fakeChannel{autoAck: true}
		h, _ := newReopenHarness(t, first, second)
		defer h.stop()
		h.c.connectionTimeout = defaultConnectionTimeout
		h.c.readyTimeout = reopenMaxDelay

		result := make(chan error, 1)
		go func() {
			result <- h.c.publishBytes(t.Context(), publishOptions{Exchange: testExchangeName}, []byte(testMessageBody))
		}()
		synctest.Wait()
		require.Len(t, first.publishedMessages(), 1)
		first.closeFromBroker(errExchangeGone())

		require.NoError(t, <-result)
		assert.Len(t, h.log.Matching(pacedReopenMsg), 1)
		assert.Len(t, second.publishedMessages(), 1)
	})
}

func TestReopenBackoffIsQuietAfterClose(t *testing.T) {
	log := newRecordingLogger()
	c := &AMQPClientImpl{m: &sync.RWMutex{}, log: log, done: make(chan bool)}
	c.markRedeclares()
	close(c.done)

	next, delay := c.reopenBackoff(3, 0)

	assert.Equal(t, 3, next, "a closing client must not climb the ladder")
	assert.Zero(t, delay)
	assert.Empty(t, log.Matching(pacedReopenMsg), "a closing client must log no paced wait")
}
