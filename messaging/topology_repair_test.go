package messaging

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/testutil"
)

func awaitReturn(t *testing.T, what string, fn func()) {
	t.Helper()
	awaitSignal(t, runInBackground(fn), what+" never returned")
}

// haltedRepair returns a stopped registry's repair and the epoch the stop left.
func haltedRepair(t *testing.T, client AMQPClient) (repair *topologyRepair, epoch uint64) {
	t.Helper()
	registry := newPublisherOnlyRegistry(t, client)
	registry.StopConsumers(context.Background())
	t.Cleanup(registry.repair.halt)
	require.True(t, registry.repair.halted())
	return registry.repair, registry.repair.epoch()
}

// parkPass starts a pass that blocks inside its declare of the exchange, and returns once it is
// there. The caller releases the gate, then receives from done.
func parkPass(t *testing.T, client *reconnectingMockClient, repair *topologyRepair) (gate *testutil.BlockedCreate, done <-chan struct{}) {
	t.Helper()
	gate = testutil.NewBlockedCreate(t)
	client.locked(func() { client.parkOn, client.parkGate = "exchange:"+testExchangeName, gate })
	done = runInBackground(func() {
		repair.pass(context.Background(), sourceFor(&staticRedeclareSource{generation: 2}))
	})
	awaitSignal(t, gate.Started, "no pass reached the gate")
	client.locked(func() { client.parkOn, client.parkGate = "", nil })
	return gate, done
}

// TestTopologyRepairNeverTakesTheRegistryMutex pins the one lock order: the registry may hold
// its mutex when it calls repair, so everything repair does must finish while it is held.
func TestTopologyRepairNeverTakesTheRegistryMutex(t *testing.T) {
	client := newReconnectingMockClient()
	registry := newPublisherOnlyRegistry(t, client)
	defer registry.StopConsumers(context.Background())
	repair := registry.repair
	key := "exchange:" + testExchangeName

	registry.mu.Lock()
	defer registry.mu.Unlock()

	awaitReturn(t, "a pass", func() {
		repair.pass(context.Background(), sourceFor(&staticRedeclareSource{generation: 2}))
	})
	assert.Equal(t, []string{"1", "1"}, client.declaresOf(key))
	awaitReturn(t, "a halt", repair.halt)
	client.locked(func() { client.generation++ })
	awaitReturn(t, "a restore", func() { assert.NoError(t, repair.restoreOwned(context.Background(), repair.epoch())) })
	assert.Equal(t, []string{"1", "1", "2"}, client.declaresOf(key))
	awaitReturn(t, "an arm", func() { assert.True(t, repair.arm(context.Background(), repair.epoch())) })
}

// TestTopologyRepairHaltDoesNotWaitForAPass pins what lets a stop run with the registry mutex
// held: the pass it ends may be inside a declare no context cancels.
func TestTopologyRepairHaltDoesNotWaitForAPass(t *testing.T) {
	client := newReconnectingMockClient()
	repair := newPublisherOnlyRegistry(t, client).repair
	gate, done := parkPass(t, client, repair)

	awaitReturn(t, "a halt behind a parked pass", repair.halt)
	assert.True(t, repair.halted())

	gate.Release()
	<-done
}

// TestTopologyRepairArmRefusesAnOutdatedEpoch pins the start that a stop, or the unwinding of
// the consumers it joined, overtakes between its decision and its arm.
func TestTopologyRepairArmRefusesAnOutdatedEpoch(t *testing.T) {
	for name, overtake := range map[string]func(*topologyRepair){
		"by_a_stop":    (*topologyRepair).halt,
		"by_an_unwind": (*topologyRepair).advance,
		"by_a_stop_and_an_unwind": func(repair *topologyRepair) {
			repair.halt()
			repair.advance()
		},
	} {
		t.Run(name, func(t *testing.T) {
			repair, epoch := haltedRepair(t, newReconnectingMockClient())
			observer := repair.observerDone

			overtake(repair)

			assert.Greater(t, repair.epoch(), epoch, "an epoch that can move back can return to an old one")
			assert.False(t, repair.arm(context.Background(), epoch))
			assert.True(t, repair.halted())
			assert.Equal(t, observer, repair.observerDone, "a refused arm started an observer")
			assert.True(t, repair.arm(context.Background(), repair.epoch()))
			assert.False(t, repair.halted())
		})
	}
}

// TestTopologyRepairArmRefusesOnceItsContextEndsBehindAPass pins the wait: the context of the
// start can end while arm queues behind a pass, and repair must then stay halted.
func TestTopologyRepairArmRefusesOnceItsContextEndsBehindAPass(t *testing.T) {
	client := newReconnectingMockClient()
	repair := newPublisherOnlyRegistry(t, client).repair
	gate, done := parkPass(t, client, repair)
	repair.halt()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	armed := make(chan bool, 1)
	go func() { armed <- repair.arm(ctx, repair.epoch()) }()
	cancel()
	gate.Release()
	<-done

	assert.False(t, <-armed)
	assert.True(t, repair.halted())
	repair.passMu.Lock()
	defer repair.passMu.Unlock()
	assert.True(t, repair.owed, "a refused arm forgot the pass the halt cut short")
}

// TestTopologyRepairArmJoinsAnArmedLifetime pins the second of two starts that decided on the
// same consumers: it succeeds and starts no second observer.
func TestTopologyRepairArmJoinsAnArmedLifetime(t *testing.T) {
	repair, epoch := haltedRepair(t, newReconnectingMockClient())
	require.True(t, repair.arm(context.Background(), epoch))
	observer := repair.observerDone

	assert.True(t, repair.arm(context.Background(), epoch))
	assert.Equal(t, observer, repair.observerDone)
}

// TestRegistryUnwindingAStartRefusesAnotherStartsArm pins the start that joined consumers whose
// own start is canceled while both wait: it must not arm repair for consumers that are gone.
func TestRegistryUnwindingAStartRefusesAnotherStartsArm(t *testing.T) {
	registry := newPublisherOnlyRegistry(t, newReconnectingMockClient())
	defer registry.StopConsumers(context.Background())
	registry.StopConsumers(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	subscribed, err := registry.subscribeConsumers(ctx, registry.stops, registry.repair.epoch())
	require.NoError(t, err)
	require.True(t, subscribed)
	joined, err := registry.confirmConsumers(context.Background(), registry.stops)
	require.NoError(t, err)

	cancel()
	require.ErrorIs(t, registry.rearmRepair(ctx, registry.stops, true), context.Canceled)

	assert.False(t, registry.repair.arm(context.Background(), joined))
	assert.True(t, registry.repair.halted())
	require.ErrorContains(t, registry.rearmRepair(context.Background(), registry.stops, false), "was canceled")
}

// TestTopologyRepairArmRefusesBehindALaterStart pins the start that a stop overtook and a later
// start then outran: repair is armed, but not for the consumers this one decided on.
func TestTopologyRepairArmRefusesBehindALaterStart(t *testing.T) {
	repair, overtaken := haltedRepair(t, newReconnectingMockClient())
	repair.halt()
	require.True(t, repair.arm(context.Background(), repair.epoch()))

	assert.False(t, repair.arm(context.Background(), overtaken))
	assert.False(t, repair.halted())
}

// TestRegistrySubscribingRefusesAWaitingRestore pins the restore that gets its turn while
// another start subscribes: a refused declaration would close the channel under it.
func TestRegistrySubscribingRefusesAWaitingRestore(t *testing.T) {
	client := &subscribeHookClient{reconnectingMockClient: newReconnectingMockClient(), onSubscribe: func() {}}
	registry := startRedeclareRegistry(context.Background(), t, client, &stubLogger{}, &countingTestHandler{})
	defer registry.StopConsumers(context.Background())
	registry.StopConsumers(context.Background())
	client.newChannel()
	waiting := registry.repair.epoch()
	client.onSubscribe = func() {
		assert.NoError(t, registry.repair.restoreOwned(context.Background(), waiting))
	}

	subscribed, err := registry.subscribeConsumers(context.Background(), registry.stops, waiting)

	require.NoError(t, err)
	require.True(t, subscribed)
	assert.NotContains(t, client.declaresOf("queue:"+testQueueName), "2")
}

// TestRegistrySubscribingEndsARunningRestore pins the restore that began before another start
// subscribed: it must declare nothing more on the channel the consumers now share.
func TestRegistrySubscribingEndsARunningRestore(t *testing.T) {
	client := newReconnectingMockClient()
	registry := startRedeclareRegistry(context.Background(), t, client, &stubLogger{}, &countingTestHandler{})
	defer registry.StopConsumers(context.Background())
	registry.StopConsumers(context.Background())
	client.newChannel()
	epoch := registry.repair.epoch()
	gate := testutil.NewBlockedCreate(t)
	client.locked(func() { client.parkOn, client.parkGate = "exchange:"+testExchangeName, gate })
	restored := make(chan error, 1)
	go func() { restored <- registry.repair.restoreOwned(context.Background(), epoch) }()
	awaitSignal(t, gate.Started, "no restore reached the gate")

	subscribed, err := registry.subscribeConsumers(context.Background(), registry.stops, epoch)
	gate.Release()

	require.NoError(t, err)
	require.True(t, subscribed)
	require.NoError(t, <-restored)
	assert.Equal(t, []string{"1"}, client.declaresOf("queue:"+testQueueName), "declared under the consumers")
}

// TestRegistryStartRestoresAfterAnotherStartUnwound pins the start that restored nothing because
// another's consumers were active, and then found them gone: it must restore before it
// subscribes, or a queue the broker lost fails it.
func TestRegistryStartRestoresAfterAnotherStartUnwound(t *testing.T) {
	client := newReconnectingMockClient()
	registry := startRedeclareRegistry(context.Background(), t, client, &stubLogger{}, &countingTestHandler{})
	defer registry.StopConsumers(context.Background())
	registry.StopConsumers(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	subscribed, err := registry.subscribeConsumers(ctx, registry.stops, registry.repair.epoch())
	require.NoError(t, err)
	require.True(t, subscribed)
	joining, err := registry.restoreTopology(context.Background())
	require.NoError(t, err)

	client.locked(func() { client.queues = map[string]bool{} })
	client.newChannel()
	cancel()
	require.ErrorIs(t, registry.rearmRepair(ctx, registry.stops, true), context.Canceled)

	subscribed, err = registry.subscribeConsumers(context.Background(), registry.stops, joining)
	require.ErrorIs(t, err, errRestoreOutdated)
	assert.False(t, subscribed)
	require.NoError(t, registry.StartConsumers(context.Background()))
}

// TestDriveRepairForgetsItsClientWhenItReturns pins the two ways a pooled publisher ends: its
// context is canceled, or its client closes on its own. Either must leave no ledger entry.
func TestDriveRepairForgetsItsClientWhenItReturns(t *testing.T) {
	for name, end := range map[string]func(*reconnectingMockClient, context.CancelFunc){
		"context_canceled": func(_ *reconnectingMockClient, cancel context.CancelFunc) { cancel() },
		"client_closed":    func(client *reconnectingMockClient, _ context.CancelFunc) { _ = client.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			declares := newReconnectingMockClient()
			registry := newPublisherOnlyRegistry(t, declares)
			defer registry.StopConsumers(context.Background())
			pooled := newReconnectingMockClient()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := runInBackground(func() {
				driveRepair(ctx, pooled, func() *topologyRepair { return registry.repair })
			})
			awaitDeclares(t, declares, "exchange:"+testExchangeName, "1", "1")
			require.Equal(t, 2, redeclareSourceCount(registry))

			end(pooled, cancel)

			awaitObserverExit(t, done)
			assert.Equal(t, 1, redeclareSourceCount(registry), "only the registry's own client stays")
		})
	}
}

// TestDriveRepairWaitsForARepairToExist pins the publisher that predates its registry: a wake
// with no topology to replay is skipped, and a later channel drives the pass.
func TestDriveRepairWaitsForARepairToExist(t *testing.T) {
	declares := newReconnectingMockClient()
	registry := newPublisherOnlyRegistry(t, declares)
	defer registry.StopConsumers(context.Background())
	pooled := newReconnectingMockClient()
	ctx, cancel := context.WithCancel(context.Background())
	wakes := make(chan int, 2)
	seen := 0
	done := runInBackground(func() {
		driveRepair(ctx, pooled, func() *topologyRepair {
			seen++
			wakes <- seen
			if seen == 1 {
				return nil
			}
			return registry.repair
		})
	})
	require.Equal(t, 1, <-wakes)
	assert.Equal(t, []string{"1"}, declares.declaresOf("exchange:"+testExchangeName))

	pooled.newChannel()

	awaitDeclares(t, declares, "exchange:"+testExchangeName, "1", "1")
	cancel()
	awaitObserverExit(t, done)
}
