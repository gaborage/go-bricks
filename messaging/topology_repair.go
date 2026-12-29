package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/gaborage/go-bricks/logger"
)

// channelGenerationer is the optional client capability the reconnect
// redeclare pass keys on. AMQPClientImpl implements it; a client without it (a
// custom ClientFactory wrapper, an external AMQPClient) never redeclares.
type channelGenerationer interface {
	channelGeneration() (generation uint64, ready bool)
}

// channelReadyNotifier is the optional client capability that announces a new
// channel. It is what turns a client into a redeclare DRIVER: without it only a
// consumer re-subscribe runs a pass, so a registry that declares but consumes
// nothing would never recover topology the broker lost. AMQPClientImpl
// implements it; a client without it (a custom ClientFactory wrapper, an
// external AMQPClient) is never observed.
type channelReadyNotifier interface {
	channelReadyNotify() (ready <-chan struct{}, open bool)
}

// redeclareSource is a client whose channel rotations drive a registry's
// redeclare pass. topologyRepair observes the registry's own client; the pass itself takes
// any source, because the generation guard is keyed per source rather than per
// registry.
type redeclareSource interface {
	channelGenerationer
	channelReadyNotifier
}

var _ redeclareSource = (*AMQPClientImpl)(nil)

// redeclareMarker is the optional client capability that paces the re-open of a
// channel the registry's own declares can close. Only the registry's own client
// is ever marked, never a source that merely drives a pass.
type redeclareMarker interface {
	markRedeclares()
}

var _ redeclareMarker = (*AMQPClientImpl)(nil)

// repairSource is one driver's identity in the generation ledger, allocated per client and
// keyed by its POINTER. Keying on the client value instead would hash whatever a custom
// MessagingClientFactory returned, and the wrapper shape the wiki blesses — a value struct
// embedding *AMQPClientImpl, which promotes both seams — is uncomparable as soon as it carries
// a map, slice or func field: the ledger write would panic.
type repairSource struct {
	client channelGenerationer
}

// driveRepair runs a pass on every new channel of a client the registry does not own, until
// ctx ends or the client closes. current resolves the repair on each wake, and answers nil
// when there is no topology to replay yet: the client can predate the registry.
//
// It drops the client from the ledger as it returns. A registry outlives every publisher the
// pool evicts, so an entry never dropped would hold one dead client per eviction for the
// process lifetime.
func driveRepair(ctx context.Context, client redeclareSource, current func() *topologyRepair) {
	source := &repairSource{client: client}
	var last *topologyRepair
	defer func() {
		if last != nil {
			last.forget(source)
		}
	}()
	observeChannelReady(client, ctx.Done(), func() {
		if repair := current(); repair != nil {
			last = repair
			repair.pass(ctx, source)
		}
	})
}

// topologyRepair declares a registry's topology and keeps it declared: the first declare,
// the pass that follows each new channel, and the restore a start on a stopped registry
// needs (ADR-113).
//
// It holds no reference to the registry, so the locks have one order: the registry may call
// it while holding its own mutex, and it never takes that mutex. passMu is held across broker
// calls that no context cancels, so of the methods that take it only declare may be called
// under the registry's mutex; no pass declares anything before it.
//
// Declaring always goes through client. A source only says WHEN to declare: topology is
// broker-global, and a borrowed channel belongs to whoever is publishing on it.
type topologyRepair struct {
	client AMQPClient
	logger logger.Logger
	// own is the ledger identity of client, nil for a client that does not number its
	// channels. BOTH of its drivers — the observer and a consumer re-subscribe — pass this
	// one source, or they would dedup against different keys and each declare every rotation.
	own *repairSource

	// passMu serializes the first declare, the passes and the restores, and guards the fields
	// down to stateMu. Taken before stateMu.
	passMu   sync.Mutex
	declared bool
	// steps is the topology the first declare recorded. Every later pass and restore replays it.
	steps []topologyStep
	// handled is an event de-dup ledger: the last generation of each source a pass reacted to,
	// so at most one pass runs per observed rotation. It is keyed per source because sources
	// number their channels independently, each from 1, so a rotation only one of them saw
	// would otherwise be swallowed by a number another source already used.
	handled map[*repairSource]uint64
	// skip holds the declarations refused with PRECONDITION_FAILED.
	skip map[string]struct{}
	// owed records a pass the halt refused or cut short, so the next arm replays it.
	owed bool

	// stateMu guards the fields below and is never held across a broker call or a wait, which
	// is what lets halt return while a pass is running.
	stateMu sync.Mutex
	// changes counts what makes a decision to arm or restore out of date; see epoch.
	changes uint64
	// done is the Done channel of the repair lifetime, nil until the first declare opens one.
	// While it is closed every driver is ended: the observer parks on it, a pass aborts on it,
	// and a later pass is refused.
	done   <-chan struct{}
	cancel context.CancelFunc
	// cancelRestore ends the last restore that ran, nil before the first.
	cancelRestore context.CancelFunc
	// observerDone is closed when the observer of the current lifetime returns, so a test can
	// confirm the exit; nil when there was none. An observer closes the channel it captured, so one still winding down never
	// closes a later one's.
	observerDone chan struct{}
}

func newTopologyRepair(client AMQPClient, log logger.Logger) *topologyRepair {
	repair := &topologyRepair{
		client:  client,
		logger:  log,
		handled: make(map[*repairSource]uint64),
		skip:    make(map[string]struct{}),
	}
	if source, ok := client.(channelGenerationer); ok {
		repair.own = &repairSource{client: source}
	}
	return repair
}

// declare waits for the client to be ready, declares the topology in its recorded order,
// ending at the first failure, and opens the repair lifetime.
//
// It is the first pass: it seeds the ledger and must not interleave with a pass another
// source drives. A source that wakes meanwhile queues behind this whole body, readiness wait
// included — bounded by readyTimeoutDuration (30s, constants.go), never by
// reconnect.readytimeout. ADR-113 carries the distinction and what "bounded" does not cover.
func (t *topologyRepair) declare(ctx context.Context, exchanges map[string]*ExchangeDeclaration, queues map[string]*QueueDeclaration, bindings []*BindingDeclaration) error {
	t.passMu.Lock()
	defer t.passMu.Unlock()

	if err := t.awaitReady(ctx); err != nil {
		return err
	}
	if t.own != nil {
		generation, _ := t.own.client.channelGeneration()
		t.handled[t.own] = generation
	}

	t.logger.Info().
		Int("exchanges", len(exchanges)).
		Int("queues", len(queues)).
		Int("bindings", len(bindings)).
		Msg("Declaring messaging infrastructure")

	t.steps = topologySteps(t.client, exchanges, queues, bindings)
	for i := range t.steps {
		step := &t.steps[i]
		if err := step.declare(ctx); err != nil {
			return fmt.Errorf("%s: %w", step.failure, err)
		}
		step.logDeclared(t.logger)
	}

	t.declared = true
	if client, ok := t.client.(redeclareMarker); ok {
		client.markRedeclares()
	}
	t.stateMu.Lock()
	t.openLocked()
	t.stateMu.Unlock()
	t.logger.Info().Msg("All messaging infrastructure declared successfully")
	return nil
}

// awaitReady shares its poll loop with AMQPClientImpl.waitForReady via pollUntilReady (see
// amqp_client.go). This call site has no shutdown channel (done is nil, so readyWaitDone
// never fires) and — unlike waitForReady — does not pre-check IsReady() before the first
// tick, so it always waits at least one readinessCheckInterval.
func (t *topologyRepair) awaitReady(ctx context.Context) error {
	switch pollUntilReady(ctx, readyTimeoutDuration, readinessCheckInterval, t.client.IsReady, nil, func() {
		t.logger.Debug().Msg("Waiting for AMQP client to be ready...")
	}) {
	case readyWaitBecameReady:
		t.logger.Info().Msg("AMQP client is ready, proceeding with infrastructure declaration")
		return nil
	case readyWaitCanceled:
		return fmt.Errorf("context canceled while waiting for AMQP client: %w", ctx.Err())
	default: // readyWaitTimedOut (readyWaitDone is unreachable: done is nil)
		return errors.New("timeout waiting for AMQP client to be ready")
	}
}

// openLocked opens a repair lifetime and, for a client that announces its channels, starts
// the goroutine that runs a pass on every new one. The lifetime is opened for any client,
// because it is also the halt signal: a pooled publisher's observer has no other way to
// learn that the registry stopped.
//
// It never waits for the observer an earlier halt ended, which may be inside a pass and need
// passMu. That one drives its passes on the context it captured, which the halt canceled, so
// at most one observer is ACTIVE. The caller holds passMu and stateMu.
func (t *topologyRepair) openLocked() {
	// Repair lives as long as the registry and serves no caller, so it keeps
	// nothing of the call that armed it (ADR-198).
	ctx, cancel := context.WithCancel(context.Background()) // NOSONAR S8239: deliberate, see the comment above
	t.done, t.cancel = ctx.Done(), cancel

	source, ok := t.client.(redeclareSource)
	if !ok {
		return
	}
	done := make(chan struct{})
	t.observerDone = done
	go func() {
		defer close(done)
		observeChannelReady(source, ctx.Done(), func() { t.pass(ctx, t.own) })
	}()
}

// epoch identifies the consumers a start decided on. The registry reads it under its mutex,
// beside the checks that decision rests on, and arm and restoreOwned refuse once it moved.
func (t *topologyRepair) epoch() uint64 {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	return t.changes
}

// advance moves the epoch without touching the lifetime, and ends a restore in flight before its
// next declare. The registry calls it whenever a start is about to subscribe or has unwound its
// consumers.
func (t *topologyRepair) advance() {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	t.advanceLocked()
}

func (t *topologyRepair) advanceLocked() {
	t.changes++
	if t.cancelRestore != nil {
		t.cancelRestore()
	}
}

// halt moves the epoch and ends every driver until a later arm: the observer returns, a pass
// or restore in flight aborts on its next declare, and every later pass is refused. It never
// waits for one.
func (t *topologyRepair) halt() {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	t.advanceLocked()
	if t.cancel != nil {
		t.cancel()
	}
}

// halted reports whether halt ended repair and no arm has reopened it since. Repair that
// never declared is not halted.
func (t *topologyRepair) halted() bool {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	return t.haltedLocked()
}

func (t *topologyRepair) haltedLocked() bool {
	// A nil channel is never ready, so repair that has not declared yet takes the
	// default arm and reports not-halted without a guard of its own.
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// arm reopens halted repair with a fresh observer, and reports false, changing nothing, once
// ctx ended or the epoch moved, even when another start has armed repair since. It waits for a pass in flight, across declare RPCs no context
// cancels, so the caller must not hold the registry's mutex. Repair that is not halted costs
// no wait: a pass must not hold up a start that has nothing to arm.
func (t *topologyRepair) arm(ctx context.Context, epoch uint64) bool {
	t.stateMu.Lock()
	halted, current := t.haltedLocked(), t.changes == epoch
	t.stateMu.Unlock()
	if !halted {
		return current
	}
	t.passMu.Lock()
	defer t.passMu.Unlock()
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	if ctx.Err() != nil || t.changes != epoch {
		return false
	}
	if !t.haltedLocked() {
		return true // a concurrent start armed it
	}

	// The ledger cannot be trusted about an owed pass. A refusal returns before the ledger
	// write, so nothing records it, while an interrupted pass DID record its generation yet
	// declared only as far as it got. Neither earns the retry a FAILED declare gets, because
	// that one closes the channel and the next generation carries it, while a halt rotates
	// nothing — and a pooled publisher's observer has already parked on the broadcast it took.
	//
	// Emptying drops POOLED entries too, which costs nothing: a parked observer's following
	// pass carries a new generation either way.
	if t.owed {
		clear(t.handled)
		t.owed = false
	}
	t.openLocked()
	return true
}

// restoreOwned re-declares what this service owns when repair is halted and the client's
// channel was replaced since the last pass. Repair stays halted until the start succeeds, so
// without this a queue the broker lost would fail every later start with a 404.
//
// External exchanges are left out, because a missing one costs the channel the start is
// about to subscribe on. The generation stays unrecorded for the same reason: the full
// pass is still due, and the re-armed observer runs it. A pass a halt cut short recorded its
// generation without finishing, so an owed one restores whatever the ledger says.
//
// It declares nothing when the epoch has already moved, and ends before its next declare when the
// epoch moves meanwhile. It returns the declaration that failed, which is why the start behind it
// may find its channel closed. When the client has already opened another, the start goes on,
// because the re-armed observer still owes that channel a pass.
func (t *topologyRepair) restoreOwned(ctx context.Context, epoch uint64) error {
	if t.own == nil || !t.halted() {
		return nil
	}

	t.passMu.Lock()
	defer t.passMu.Unlock()
	generation, ready := t.own.client.channelGeneration()
	if !ready || (generation == t.handled[t.own] && !t.owed) {
		return nil
	}
	restoreCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !t.beginRestore(epoch, cancel) {
		return nil
	}
	owned, _ := splitSteps(t.steps)
	return t.replay(restoreCtx, generation, owned)
}

// beginRestore lets the next epoch move end a restore, or reports that the epoch already moved.
func (t *topologyRepair) beginRestore(epoch uint64, cancel context.CancelFunc) bool {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	if t.changes != epoch {
		return false
	}
	t.cancelRestore = cancel
	return true
}

// beforeSubscribe runs the pass a consumer re-subscribe owes the client's current channel.
// It is a barrier: a pass on that channel has finished when it returns. It is a no-op for a
// client without channelGeneration.
func (t *topologyRepair) beforeSubscribe(ctx context.Context) {
	if t.own == nil {
		return
	}
	t.pass(ctx, t.own)
}

// pass re-runs the recorded declarations once per channel generation of source.
// It is a no-op for a source not ready or on a generation already declared, and before the
// first declare, which it would otherwise run outside the error path that makes a failed
// startup fatal. It records nothing then either, or the generation would never earn its pass.
//
// A pass the channel was replaced during is repeated on the new generation, so a restart
// mid-pass cannot leave the consumer on topology the pass never saw. The first failure ends a
// pass; the next channel retries. A declaration refused with PRECONDITION_FAILED is skipped by
// every later pass until the process restarts: the operator fixes the server-side definition
// and restarts.
func (t *topologyRepair) pass(ctx context.Context, source *repairSource) {
	t.passMu.Lock()
	defer t.passMu.Unlock()
	if !t.declared {
		return
	}

	for !t.halted() && ctx.Err() == nil {
		generation, ready := source.client.channelGeneration()
		if !ready || generation == t.handled[source] {
			return
		}
		t.handled[source] = generation
		_ = t.replay(ctx, generation, ownedFirst(t.steps)) // logged; the next channel retries
	}
	// Falling out of the loop means the halt (or this driver's own context) ended
	// the pass rather than the generation guard, which returns above.
	if t.halted() {
		// Refused before the ledger write, or cut short after it: either way the
		// next arm owes this pass, because no channel rotated to carry a retry.
		//
		// A pass that declared EVERYTHING and was halted only between the last
		// declare and this check is owed too, which is imprecise on purpose: the
		// alternative is carrying "did it finish" out of replay, and the
		// cost of the imprecision is one idempotent replay at the next arm.
		t.owed = true
	}
}

// replay runs steps on generation and returns the failure that ended them, already logged, or
// nil when ctx did. The caller holds passMu.
func (t *topologyRepair) replay(ctx context.Context, generation uint64, steps []topologyStep) error {
	for i := range steps {
		step := &steps[i]
		if _, skipped := t.skip[step.key]; skipped {
			continue
		}
		err := step.declare(ctx)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return nil //nolint:nilerr // the pass was ended, not refused
		}
		msg := "Messaging topology redeclare failed, the next channel retries"
		var amqpErr *amqp.Error
		if errors.As(err, &amqpErr) && amqpErr.Code == amqp.PreconditionFailed {
			t.skip[step.key] = struct{}{}
			msg = "Messaging declaration rejected with PRECONDITION_FAILED, skipped until restart: " +
				"fix the server-side definition and restart the process"
		}
		withAMQPReply(t.logger.Warn(), err).Err(err).Str("declaration", step.key).
			Uint64("channel_generation", generation).Msg(msg)
		return fmt.Errorf("declare %s: %w", step.key, err)
	}
	t.logger.Info().Uint64("channel_generation", generation).Msg("Messaging topology redeclared on new channel")
	return nil
}

// forget drops source from the generation ledger. The ledger is de-dup state, not a record of
// who may declare: a client that comes back gets a new source and re-earns its first pass,
// which is one redundant declare.
func (t *topologyRepair) forget(source *repairSource) {
	t.passMu.Lock()
	defer t.passMu.Unlock()
	delete(t.handled, source)
}

// observeChannelReady calls redeclare every time source becomes ready on a fresh
// channel. It takes the broadcast BEFORE running the pass, so a generation that
// rotates while that pass runs is caught by the pass that follows the wait
// instead of being lost. It returns when stop fires or source closes, whichever
// comes first: a failed StartConsumers closes the client and drops the registry
// without ever calling StopConsumers, so the client's own end has to be an exit
// too.
func observeChannelReady(source channelReadyNotifier, stop <-chan struct{}, redeclare func()) {
	for {
		ready, open := source.channelReadyNotify()
		if !open {
			return
		}
		redeclare()
		select {
		case <-ready:
		case <-stop:
			return
		}
	}
}
