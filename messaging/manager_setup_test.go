package messaging

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	b.decls.RegisterConsumer(&ConsumerDeclaration{
		Queue:    testQueue,
		Consumer: testConsumer + "-second",
		Handler:  &mockMessageHandler{},
	})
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
	assert.Equal(t, 2, b.client.consumerCount())
	assert.NotNil(t, b.manager.registryFor(tenant1ID))
	assert.True(t, b.manager.consumersReplayed(tenant1ID, b.decls.Hash()))
}

// TestManagerCloseDuringSetupLeavesNothing pins the Close race: the pass rolls itself back,
// and no consumer, client or record of the key survives both.
func TestManagerCloseDuringSetupLeavesNothing(t *testing.T) {
	for _, parkAt := range []string{parkAtDial, parkAtSubscribe} {
		t.Run(parkAt, func(t *testing.T) {
			b := newBlockedSetup(t, parkAt)
			var closeErr error
			closed := runInBackground(func() { closeErr = b.manager.Close() })
			awaitMidSetup(t, closed, "Close", 1)
			b.gate.Release()

			awaitSignal(t, closed, "Close never returned")
			require.ErrorIs(t, awaitResult(t, b.result), ErrManagerClosed)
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

// assertInstalledStopped fails unless key is set up with its topology declared, no consumer and
// topology repair halted.
func assertInstalledStopped(t *testing.T, m *Manager, client *stubAMQPClient, key string) {
	t.Helper()
	registry := m.registryFor(key)
	require.NotNil(t, registry, "the key was not installed")
	assert.Zero(t, client.consumerCount(), "a consumer was subscribed after the stop")
	assert.Zero(t, registry.runningSupervisors.Load())
	assert.True(t, registry.redeclareHalted(), "topology repair runs after the stop")
	assert.Equal(t, []string{testQueue}, client.declaredQueueNames(), "the key's topology was not declared once")
	assert.True(t, client.IsReady(), "the stopped key's client was closed")
}

// TestManagerSetupAfterStopConsumersInstallsTheKeyStopped pins that a stop holds for keys it
// never saw: the topology is declared, so a publisher works, and no consumer delivers into a
// module that is shutting down.
func TestManagerSetupAfterStopConsumersInstallsTheKeyStopped(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name       string
		setUpFirst bool
	}{
		{name: "another_key_was_set_up_before_the_stop", setUpFirst: true},
		{name: "no_key_was_set_up_before_the_stop"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			late := &stubAMQPClient{}
			var dials atomic.Int32
			m := NewMessagingManager(
				&stubMessagingSource{urls: map[string]string{tenant1ID: amqpURLTenant1, tenant2ID: amqpURLTenant2}},
				logger.New("disabled", false), ManagerOptions{MaxPublishers: 5, IdleTTL: time.Minute},
				func(url string, _ logger.Logger) AMQPClient {
					if url != amqpURLTenant2 {
						return &stubAMQPClient{}
					}
					dials.Add(1)
					return late
				})
			t.Cleanup(func() { _ = m.Close() })
			decls := newSetupDeclarations()
			if tt.setUpFirst {
				require.NoError(t, m.EnsureConsumers(ctx, tenant1ID, decls))
			}
			m.StopConsumers(ctx)

			require.NoError(t, m.EnsureConsumers(ctx, tenant2ID, decls))

			assertInstalledStopped(t, m, late, tenant2ID)
			require.NoError(t, m.EnsureConsumers(ctx, tenant2ID, decls))
			assert.Equal(t, int32(1), dials.Load(), "a stopped key was dialed again")
		})
	}
}

// TestManagerFailedSetupAfterStopConsumersIsRetriedStopped pins that a stop neither records a
// setup that fails on its own nor lets the retry start consumers.
func TestManagerFailedSetupAfterStopConsumersIsRetriedStopped(t *testing.T) {
	ctx := context.Background()
	client := &stubAMQPClient{}
	refused := true
	m := NewMessagingManager(&stubMessagingSource{}, logger.New("disabled", false), ManagerOptions{},
		func(string, logger.Logger) AMQPClient {
			if refused {
				return &simpleMockAMQPClient{isReady: true, declareQueueErr: assert.AnError}
			}
			return client
		})
	t.Cleanup(func() { _ = m.Close() })
	decls := newSetupDeclarations()
	m.StopConsumers(ctx)

	require.ErrorIs(t, m.EnsureConsumers(ctx, tenant1ID, decls), assert.AnError)
	require.Nil(t, m.registryFor(tenant1ID), "a failed setup left the key installed")

	refused = false
	require.NoError(t, m.EnsureConsumers(ctx, tenant1ID, decls))
	assertInstalledStopped(t, m, client, tenant1ID)
}

// TestManagerStopRacingANewKeyLeavesNoLiveConsumer runs a stop and a key's first setup together:
// whichever goes first, the key ends installed with nothing consuming.
func TestManagerStopRacingANewKeyLeavesNoLiveConsumer(t *testing.T) {
	const rounds = 200
	// The bubble's fake clock skips each round's wait for a ready client.
	synctest.Test(t, func(t *testing.T) {
		for range rounds {
			client := &stubAMQPClient{}
			m := NewMessagingManager(&stubMessagingSource{}, logger.New("disabled", false), ManagerOptions{},
				func(string, logger.Logger) AMQPClient { return client })
			start := make(chan struct{})
			stopped := runInBackground(func() {
				<-start
				m.StopConsumers(context.Background())
			})
			var err error
			setUp := runInBackground(func() {
				<-start
				err = m.EnsureConsumers(context.Background(), tenant1ID, newSetupDeclarations())
			})
			close(start)
			awaitSignal(t, stopped, "StopConsumers never returned")
			awaitSignal(t, setUp, "EnsureConsumers never returned")

			require.NoError(t, err)
			registry := m.registryFor(tenant1ID)
			require.NotNil(t, registry)
			require.Zero(t, registry.runningSupervisors.Load(), "a consumer outlived the stop")
			if ctx := client.lastConsumeCtx(); ctx != nil {
				require.Error(t, ctx.Err(), "a subscription outlived the stop")
			}
			require.NoError(t, m.Close())
		}
	})
}

// TestManagerSetupOfOneKeyDoesNotBlockTheOthers pins the isolation between keys: while one
// tenant's broker holds its setup, another tenant sets up and every reader answers.
func TestManagerSetupOfOneKeyDoesNotBlockTheOthers(t *testing.T) {
	for _, parkAt := range []string{parkAtDial, parkAtSubscribe} {
		t.Run(parkAt, func(t *testing.T) {
			b := newBlockedSetup(t, parkAt)

			awaitSignal(t, runInBackground(func() { b.manager.AnyConsumerGivenUp() }),
				"AnyConsumerGivenUp waited on another key's setup")
			awaitSignal(t, runInBackground(func() { b.manager.consumerSnapshot() }),
				"consumerSnapshot waited on another key's setup")
			awaitSignal(t, runInBackground(func() { b.manager.registryFor(tenant2ID) }),
				"registryFor waited on another key's setup")
			awaitSignal(t, runInBackground(func() {
				assert.NoError(t, b.manager.EnsureConsumers(context.Background(), tenant2ID, b.decls))
			}), "EnsureConsumers waited on another key's setup")

			assert.NotNil(t, b.manager.registryFor(tenant2ID))
			assert.Nil(t, b.manager.registryFor(tenant1ID), "a key mid-setup must not expose its registry")

			b.gate.Release()
			require.NoError(t, awaitResult(t, b.result))
			assert.Empty(t, b.manager.setups, "a finished pass must not stay registered")
		})
	}
}

// TestManagerStopReachesASetupInFlight pins the join: a stop cancels the consumers a pass is
// starting, keeps it from starting more, and does not return before the pass has finished.
func TestManagerStopReachesASetupInFlight(t *testing.T) {
	stops := []struct {
		name    string
		stop    func(*Manager)
		wantErr error
	}{
		{name: "stop_consumers", stop: func(m *Manager) { m.StopConsumers(context.Background()) }},
		{name: "close", stop: func(m *Manager) { _ = m.Close() }, wantErr: ErrManagerClosed},
	}
	subscribed := map[string]int{parkAtDial: 0, parkAtSubscribe: 1}
	for _, tt := range stops {
		for parkAt, wantSubscribed := range subscribed {
			t.Run(tt.name+"_"+parkAt, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newBlockedSetup(t, parkAt)
					stopped := runInBackground(func() { tt.stop(b.manager) })
					synctest.Wait()
					follower := make(chan error, 1)
					go func() { follower <- b.ensure() }()
					synctest.Wait()

					b.assertNoLiveConsumer(t)
					select {
					case <-stopped:
						t.Error("the stop returned while the pass was still in flight")
					default:
					}

					b.gate.Release()
					require.ErrorIs(t, <-b.result, tt.wantErr)
					require.ErrorIs(t, <-follower, tt.wantErr)
					<-stopped
					require.ErrorIs(t, b.ensure(), tt.wantErr)
					assert.Equal(t, wantSubscribed, b.client.consumerCount())
					assert.Equal(t, int32(1), b.dials.Load(), "a caller arriving during the stop started a second pass")
				})
			})
		}
	}
}

// TestManagerStopConsumersGivesUpOnAStuckSetup pins the bound: a stuck broker costs a stop
// one budget, and the pass still leaves no consumer running once the broker answers.
func TestManagerStopConsumersGivesUpOnAStuckSetup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBlockedSetup(t, parkAtSubscribe)
		start := time.Now()
		b.manager.StopConsumers(context.Background())
		assert.Equal(t, consumerStopBudget, time.Since(start))
		b.log.Line(t, "Consumer setup still in flight after the stop budget; it will stop its own consumers")

		b.gate.Release()
		require.NoError(t, <-b.result)
		b.assertNoLiveConsumer(t)
	})
}

// TestManagerSetupLearnsOfCloseAtInstall pins the last check alone: with only the closed flag
// set, the pass starts its consumer, finds the manager closed when it installs, and stops that
// consumer before it closes the client.
func TestManagerSetupLearnsOfCloseAtInstall(t *testing.T) {
	b := newBlockedSetup(t, parkAtDial)
	b.client.closeHook = func() { b.assertNoLiveConsumer(t) }
	b.manager.closed.Store(true)
	b.gate.Release()

	require.ErrorIs(t, awaitResult(t, b.result), ErrManagerClosed)
	assert.Equal(t, 2, b.client.consumerCount())
	assert.False(t, b.client.IsReady())
	assert.Empty(t, b.manager.consumers)
}

// TestManagerPublisherWakeDuringSetup pins a pooled publisher whose channel comes up during its
// own key's setup: its repair pass runs once the registry exists, and retiring the publisher
// ends that wait.
func TestManagerPublisherWakeDuringSetup(t *testing.T) {
	key := "exchange:" + testExchangeName
	for _, retire := range []bool{false, true} {
		t.Run("retired_"+strconv.FormatBool(retire), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				consumerClient := newReconnectingMockClient()
				gate := testutil.NewBlockedCreate(t)
				consumerClient.parkOn, consumerClient.parkGate = key, gate
				m := NewMessagingManager(&stubMessagingSource{}, logger.New("error", false), ManagerOptions{},
					newQueuedClientFactory(t, consumerClient, newReconnectingMockClient()))
				t.Cleanup(func() { gate.Release(); _ = m.Close() })
				result := make(chan error, 1)
				go func() { result <- m.EnsureConsumers(context.Background(), "", publisherOnlyDeclarations()) }()
				<-gate.Started

				publisher, release, err := m.Publisher(context.Background(), "")
				require.NoError(t, err)
				release()
				pooled, ok := publisher.(*stampingPublisher)
				require.True(t, ok)
				synctest.Wait() // the observer has met the wake and is parked on what it chose
				want := []string{"1", "1"}
				if retire {
					want = want[:1]
					pooled.stopObserver()
					<-pooled.observerDone
				}

				gate.Release()
				require.NoError(t, <-result)
				synctest.Wait()
				assert.Equal(t, want, consumerClient.declaresOf(key))
			})
		})
	}
}

// TestManagerJoinDoesNotReportAFinishedSetup pins the tie between a finished pass and a window
// the supervisors already used up. Repeated because select breaks the tie at random.
func TestManagerJoinDoesNotReportAFinishedSetup(t *testing.T) {
	log := newRecordingLogger()
	m := &Manager{logger: log}
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	finished := &consumerSetup{done: make(chan struct{})}
	close(finished.done)
	for range 50 {
		m.joinStopped(expired, nil, []*consumerSetup{finished})
	}
	assert.Empty(t, log.Lines())
}

// TestManagerFailedSetupLeavesTheKeyFree pins that a pass that fails or panics is retired, so
// nothing waits on it and the next caller sets the key up.
func TestManagerFailedSetupLeavesTheKeyFree(t *testing.T) {
	failures := []struct {
		name  string
		first func() AMQPClient
	}{
		{name: "start_refused", first: func() AMQPClient { return &simpleMockAMQPClient{isReady: true, consumeErr: assert.AnError} }},
		{
			name:  "start_refused_with_a_cancellation_error_and_no_stop",
			first: func() AMQPClient { return &simpleMockAMQPClient{isReady: true, consumeErr: context.Canceled} },
		},
		{name: "factory_panics", first: func() AMQPClient { panic("factory") }},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			dials := 0
			m := NewMessagingManager(&stubMessagingSource{}, logger.New("disabled", false), ManagerOptions{},
				func(string, logger.Logger) AMQPClient {
					dials++
					if dials == 1 {
						return tt.first()
					}
					return &stubAMQPClient{}
				})
			t.Cleanup(func() { _ = m.Close() })
			decls := newSetupDeclarations()

			require.Error(t, m.EnsureConsumers(context.Background(), tenant1ID, decls))
			assert.Empty(t, m.setups)
			assert.Nil(t, m.registryFor(tenant1ID))
			require.NoError(t, m.EnsureConsumers(context.Background(), tenant1ID, decls))
			assert.NotNil(t, m.registryFor(tenant1ID))
		})
	}
}

// TestManagerFailedStartJoinsItsConsumers pins a setup whose second subscription is refused while
// the first consumer's handler runs: the pass drops its registry, so no later stop could join that
// handler, and must not return before it.
func TestManagerFailedStartJoinsItsConsumers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handler := newGatedHandler()
		client := partialStart(handler, func() error { return assert.AnError })
		m := NewMessagingManager(&stubMessagingSource{}, logger.New("disabled", false), ManagerOptions{},
			func(string, logger.Logger) AMQPClient { return client })
		t.Cleanup(func() { _ = m.Close() })
		decls := NewDeclarations()
		decls.RegisterQueue(&QueueDeclaration{Name: testQueue})
		for _, tag := range []string{"first", "second"} {
			decls.RegisterConsumer(&ConsumerDeclaration{Queue: testQueue, Consumer: tag, Workers: 1, Handler: handler})
		}

		var err error
		returned := runInBackground(func() { err = m.EnsureConsumers(context.Background(), tenant1ID, decls) })
		time.Sleep(time.Second) // past the readiness poll, inside the stop budget
		assertWaitsForHandler(t, handler, returned, "the failed setup returned while its handler ran")
		require.ErrorIs(t, err, assert.AnError)
	})
}

// stoppingSetupClient stops the manager's consumers from inside the pass's first
// subscription, so the pass meets its next subscription with the stop already begun.
type stoppingSetupClient struct {
	*stubAMQPClient
	stop func()
	once sync.Once
}

func (c *stoppingSetupClient) ConsumeFromQueue(ctx context.Context, opts ConsumeOptions) (<-chan amqp.Delivery, error) {
	deliveries, err := c.stubAMQPClient.ConsumeFromQueue(ctx, opts)
	c.once.Do(c.stop)
	return deliveries, err
}

// TestManagerStoppedPassOpensNoFurtherSubscription pins that a stop which has begun is seen
// by the very next subscription check, without any other goroutine having to run first.
func TestManagerStoppedPassOpensNoFurtherSubscription(t *testing.T) {
	client := &stubAMQPClient{}
	decls := newSetupDeclarations()
	decls.RegisterConsumer(&ConsumerDeclaration{
		Queue:    testQueue,
		Consumer: testConsumer + "-second",
		Handler:  &mockMessageHandler{},
	})

	var manager *Manager
	// The join is given no time: the caller is the pass itself, which the stop would wait for.
	stopWithoutJoining := func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		manager.StopConsumers(ctx)
	}
	manager = NewMessagingManager(
		&stubMessagingSource{urls: map[string]string{tenant1ID: amqpURLTenant1}},
		newRecordingLogger(),
		ManagerOptions{MaxPublishers: 5, IdleTTL: time.Minute},
		func(string, logger.Logger) AMQPClient {
			return &stoppingSetupClient{stubAMQPClient: client, stop: stopWithoutJoining}
		},
	)
	t.Cleanup(func() { _ = manager.Close() })

	require.NoError(t, manager.EnsureConsumers(context.Background(), tenant1ID, decls))

	assert.Equal(t, 1, client.consumerCount(), "a stop that had begun let the pass subscribe again")
}

// refusingSetupClient parks a setup pass inside its first subscription, then refuses it.
type refusingSetupClient struct {
	*stubAMQPClient
	gate *testutil.BlockedCreate
}

func (c *refusingSetupClient) ConsumeFromQueue(context.Context, ConsumeOptions) (<-chan amqp.Delivery, error) {
	c.gate.Arrive()
	return nil, assert.AnError
}

// TestManagerSetupKeepsItsOwnFailureOverAStop pins which error wins when the broker refuses a
// subscription while a stop is landing: the refusal, and the key stays free.
func TestManagerSetupKeepsItsOwnFailureOverAStop(t *testing.T) {
	stops := []struct {
		name string
		stop func(*Manager)
	}{
		{name: "stop_consumers", stop: func(m *Manager) { m.StopConsumers(context.Background()) }},
		{name: "close", stop: func(m *Manager) { _ = m.Close() }},
	}
	for _, tt := range stops {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var gate *testutil.BlockedCreate
				manager := NewMessagingManager(
					&stubMessagingSource{urls: map[string]string{tenant1ID: amqpURLTenant1}},
					newRecordingLogger(),
					ManagerOptions{MaxPublishers: 5, IdleTTL: time.Minute},
					func(string, logger.Logger) AMQPClient {
						return &refusingSetupClient{stubAMQPClient: &stubAMQPClient{}, gate: gate}
					},
				)
				t.Cleanup(func() { _ = manager.Close() })
				// Registered after the Close cleanup, so it releases the gate before Close runs.
				gate = testutil.NewBlockedCreate(t)

				result := make(chan error, 1)
				go func() { result <- manager.EnsureConsumers(context.Background(), tenant1ID, newSetupDeclarations()) }()
				awaitSignal(t, gate.Started, "the setup pass never reached its gate")
				stopped := runInBackground(func() { tt.stop(manager) })
				synctest.Wait()

				gate.Release()
				require.ErrorIs(t, <-result, assert.AnError)
				<-stopped
				assert.Nil(t, manager.registryFor(tenant1ID), "a pass that failed was installed as stopped")
			})
		})
	}
}
