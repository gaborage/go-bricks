package messaging

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
)

const setupTestTimeout = 5 * time.Second

// Where a gated setup pass parks.
const (
	parkAtDial      = "dial"
	parkAtSubscribe = "subscribe"
)

// gatedSetupClient parks a setup pass inside its first subscription.
type gatedSetupClient struct {
	*stubAMQPClient
	gate *testutil.BlockedCreate
}

func (c *gatedSetupClient) ConsumeFromQueue(ctx context.Context, opts ConsumeOptions) (<-chan amqp.Delivery, error) {
	deliveries, err := c.stubAMQPClient.ConsumeFromQueue(ctx, opts)
	c.gate.Arrive()
	return deliveries, err
}

// blockedSetup is a manager whose tenant1 setup pass is parked at a gate while every
// other key's broker answers at once.
type blockedSetup struct {
	manager *Manager
	client  *stubAMQPClient // tenant1's
	decls   *Declarations
	gate    *testutil.BlockedCreate
	dials   atomic.Int32 // tenant1's
	result  chan error   // tenant1's EnsureConsumers
	log     *recordingLogger
}

func newBlockedSetup(t *testing.T, parkAt string) *blockedSetup {
	t.Helper()
	b := &blockedSetup{
		client: &stubAMQPClient{},
		decls:  newSetupDeclarations(),
		result: make(chan error, 1),
		log:    newRecordingLogger(),
	}
	b.manager = NewMessagingManager(
		&stubMessagingSource{urls: map[string]string{tenant1ID: amqpURLTenant1, tenant2ID: amqpURLTenant2}},
		b.log,
		ManagerOptions{MaxPublishers: 5, IdleTTL: time.Minute},
		func(url string, _ logger.Logger) AMQPClient {
			if url != amqpURLTenant1 {
				return &stubAMQPClient{}
			}
			b.dials.Add(1)
			if parkAt == parkAtDial {
				b.gate.Arrive()
				return b.client
			}
			return &gatedSetupClient{stubAMQPClient: b.client, gate: b.gate}
		},
	)
	t.Cleanup(func() { _ = b.manager.Close() })
	// Registered after the Close cleanup, so it releases the gate before Close runs.
	b.gate = testutil.NewBlockedCreate(t)

	go func() { b.result <- b.ensure() }()
	awaitSignal(t, b.gate.Started, "the setup pass never reached its gate")
	return b
}

func (b *blockedSetup) ensure() error {
	return b.manager.EnsureConsumers(context.Background(), tenant1ID, b.decls)
}

func awaitSignal(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(setupTestTimeout):
		t.Fatal(failure)
	}
}

// runInBackground runs fn and returns a channel closed once it has returned.
func runInBackground(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

// parkedGoroutine matches the header of a goroutine blocked on another one: a sync
// primitive, a select or a channel operation, however the runtime qualifies the state.
var parkedGoroutine = regexp.MustCompile(`^goroutine \d+ [^\[]*\[(sync\.|semacquire|select|chan receive|chan send)`)

// awaitMidSetup waits until callers goroutines are parked inside the Manager method, so the
// gate is released only once the call under test has landed on the setup in flight. The
// stacks are the one signal that holds whatever the method waits on. A goroutine inside the
// publisher pool does not count: Close joins the pool's sweep before it meets the setup.
// A call that returned instead of waiting also ends the wait: the assertions judge it.
func awaitMidSetup(t *testing.T, returned <-chan struct{}, method string, callers int) {
	t.Helper()
	frame := "messaging.(*Manager)." + method + "("
	require.Eventually(t, func() bool {
		select {
		case <-returned:
			return true
		default:
		}
		parked := 0
		for _, g := range strings.Split(testutil.GoroutineDump(), "\n\n") {
			if parkedGoroutine.MatchString(g) && strings.Contains(g, frame) && !strings.Contains(g, "internal/resourcepool.") {
				parked++
			}
		}
		return parked >= callers
	}, setupTestTimeout, time.Millisecond, "%s never reached the setup in flight", method)
}

// assertNoLiveConsumer fails if a consumer tenant1's pass subscribed is still running.
func (b *blockedSetup) assertNoLiveConsumer(t *testing.T) {
	t.Helper()
	if ctx := b.client.lastConsumeCtx(); ctx != nil {
		assert.Error(t, ctx.Err(), "a consumer outlived the stop")
	}
}

// TestManagerSetupRunsOncePerKey pins what a later caller for a key mid-setup gets: the
// first caller's pass, whose consumers and declaration hash are recorded together, or its
// own context's error if it gives up first. It never gets a nil without the setup.
func TestManagerSetupRunsOncePerKey(t *testing.T) {
	b := newBlockedSetup(t, parkAtDial)
	var followerErr error
	var setUpAtReturn bool
	follower := runInBackground(func() {
		followerErr = b.ensure()
		setUpAtReturn = b.manager.consumersReplayed(tenant1ID, b.decls.Hash())
	})
	impatientCtx, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	var impatientErr error
	impatient := runInBackground(func() {
		impatientErr = b.manager.EnsureConsumers(impatientCtx, tenant1ID, b.decls)
	})
	awaitMidSetup(t, follower, "EnsureConsumers", 3) // the first caller and these two

	// Judged while the setup is still parked, so no later success can pass for it.
	giveUp()
	awaitSignal(t, impatient, "the caller that gave up never returned")
	require.ErrorIs(t, impatientErr, context.Canceled, "a caller mid-setup returned without the setup's result")
	b.gate.Release()

	awaitSignal(t, follower, "the second caller never returned")
	require.NoError(t, awaitResult(t, b.result))
	require.NoError(t, followerErr)
	assert.True(t, setUpAtReturn, "the second caller returned before the setup it shares had finished")
	assert.Equal(t, int32(1), b.dials.Load(), "the key was dialed more than once")
	assert.Equal(t, 1, b.client.consumerCount())
	assert.NotNil(t, b.manager.registryFor(tenant1ID))
	assert.True(t, b.manager.consumersReplayed(tenant1ID, b.decls.Hash()))
}

// TestManagerCloseDuringSetupLeavesNothing pins the Close race: whichever of the two
// finishes first, no consumer, client or record of the key survives both.
func TestManagerCloseDuringSetupLeavesNothing(t *testing.T) {
	for _, parkAt := range []string{parkAtDial, parkAtSubscribe} {
		t.Run(parkAt, func(t *testing.T) {
			b := newBlockedSetup(t, parkAt)
			var closeErr error
			closed := runInBackground(func() { closeErr = b.manager.Close() })
			awaitMidSetup(t, closed, "Close", 1)
			b.gate.Release()

			awaitSignal(t, closed, "Close never returned")
			_ = awaitResult(t, b.result) // either outcome is allowed: only what survives is pinned
			require.NoError(t, closeErr)
			b.assertNoLiveConsumer(t)
			assert.False(t, b.client.IsReady(), "the key's client outlived the manager")
			assert.Empty(t, b.manager.consumers)
			assert.Empty(t, b.manager.replayedHashs)
		})
	}
}

// TestManagerStopConsumersDuringSetupLeavesTheKeyStopped pins what a shutdown stop does to
// a key mid-setup: it ends installed but stopped, like every key already installed, so no
// handler outlives the stop and a later EnsureConsumers does not dial again mid-drain.
func TestManagerStopConsumersDuringSetupLeavesTheKeyStopped(t *testing.T) {
	for _, parkAt := range []string{parkAtDial, parkAtSubscribe} {
		t.Run(parkAt, func(t *testing.T) {
			b := newBlockedSetup(t, parkAt)
			stopped := runInBackground(func() { b.manager.StopConsumers(context.Background()) })
			awaitMidSetup(t, stopped, "StopConsumers", 1)
			b.gate.Release()

			awaitSignal(t, stopped, "StopConsumers never returned")
			require.NoError(t, awaitResult(t, b.result))
			b.assertNoLiveConsumer(t)
			registry := b.manager.registryFor(tenant1ID)
			require.NotNil(t, registry, "the stop dropped the key")
			assert.Zero(t, registry.runningSupervisors.Load())
			assert.True(t, registry.redeclareHalted(), "topology repair outlived the stop")
			assert.True(t, b.client.IsReady(), "a stop must not close the client")
			require.NoError(t, b.ensure())
			assert.Equal(t, int32(1), b.dials.Load(), "a stopped key was dialed again")
		})
	}
}
