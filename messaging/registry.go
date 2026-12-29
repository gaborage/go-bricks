package messaging

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/gaborage/go-bricks/logger"
	pipeline "github.com/gaborage/go-bricks/messaging/internal/delivery"
	"github.com/gaborage/go-bricks/messaging/internal/tracking"
)

// defaultConsumerResubscribeDelay is the wait between consumer re-subscribe
// attempts after the broker closes the delivery channel (a connection or
// channel flap). It mirrors the AMQP client's reconnect delay so consumers do
// not hammer ConsumeFromQueue while the client is still re-establishing its
// connection. Overridable per-registry (see Registry.resubscribeDelay) for
// fast test iteration.
const defaultConsumerResubscribeDelay = 5 * time.Second

// consumerResubscribeWarnFromAttempt is the first consecutive failed
// re-subscribe attempt logged at WARN instead of Debug. It is also the streak at
// which ConsumerState.GivenUp reports the outage, so moving it moves a readiness
// verdict as well as a log level.
const consumerResubscribeWarnFromAttempt = 5

// consumerStopBudget bounds how long StopConsumers waits for the consumer
// supervisors it canceled to exit. It mirrors the streams manager's shutdown flush
// budget (ADR-123): a handler that ignores its canceled context must not hold
// shutdown hostage, so past the budget the stop warns and returns instead of hanging.
const consumerStopBudget = 5 * time.Second

// RegistryInterface defines the contract for messaging infrastructure management.
// This interface allows for easy mocking and testing of messaging infrastructure.
type RegistryInterface interface {
	// Registration methods
	RegisterExchange(declaration *ExchangeDeclaration)
	RegisterQueue(declaration *QueueDeclaration)
	RegisterBinding(declaration *BindingDeclaration)
	RegisterPublisher(declaration *PublisherDeclaration)
	RegisterConsumer(declaration *ConsumerDeclaration)

	// Infrastructure lifecycle
	DeclareInfrastructure(ctx context.Context) error
	StartConsumers(ctx context.Context) error
	StopConsumers(ctx context.Context)

	// Accessor methods for testing/monitoring
	Exchanges() map[string]*ExchangeDeclaration
	Queues() map[string]*QueueDeclaration
	Bindings() []*BindingDeclaration
	Publishers() []*PublisherDeclaration
	Consumers() []*ConsumerDeclaration

	// Validation methods
	ValidatePublisher(exchange, routingKey string) bool
	ValidateConsumer(queue string) bool
}

// Registry manages messaging infrastructure declarations across modules.
// It ensures queues, exchanges, and bindings are properly declared before use.
// It also manages consumer lifecycle and handles message routing to handlers.
type Registry struct {
	client     AMQPClient
	logger     logger.Logger
	exchanges  map[string]*ExchangeDeclaration
	queues     map[string]*QueueDeclaration
	bindings   []*BindingDeclaration
	publishers []*PublisherDeclaration
	// Mutex protects: exchanges, queues, bindings, publishers, consumerIndex, consumerOrder, consumerStates, consumersActive, supervisors, declared, redeclareObserverDone
	// NOTE: GoBricks startup is single-threaded, but multi-tenant scenarios
	// may have concurrent registry access during tenant initialization.
	mu              sync.RWMutex
	consumerIndex   map[consumerKey]*ConsumerDeclaration // Defense-in-depth deduplication
	consumerOrder   []consumerKey                        // Deterministic iteration order
	consumerStates  map[consumerKey]*consumerState       // Runtime subscription state, seeded when a consumer starts
	declared        bool
	consumersActive bool
	cancelConsumers context.CancelFunc
	// stops counts the stops, so a start can tell that one landed while it held no lock, and
	// cancelRestore ends the last topology restore a start ran, nil before the first. Guarded
	// by mu.
	stops         uint64
	cancelRestore context.CancelFunc
	// supervisors joins the supervisor goroutines of the latest StartConsumers. Each
	// start allocates a fresh group, so a stop that gave up waiting never races a later
	// start's Add; a stop leaves it in place, so a second stop still sees what the
	// first one abandoned.
	supervisors *supervisorGroup
	// runningSupervisors counts supervisors not yet exited, across every start, so a
	// stop that runs out of budget can name how many it left behind.
	runningSupervisors atomic.Int64
	// stopBudget is consumerStopBudget, held as a field so tests can shrink it.
	stopBudget time.Duration
	// tenantStamps makes every delivery's tenant stamp seed the handler context:
	// true only under multitenant.enabled together with messaging.tenancy: shared.
	// Written once by setTenantStamps before the registry leaves the manager and
	// never again, so it needs no mutex and is deliberately absent from the "Mutex
	// protects" list above.
	//
	// It is not a NewRegistry parameter because that function is exported and
	// shipped: adding one is an incompatible change (apidiff), and no consumer
	// builds a Registry — the manager is the only caller.
	tenantStamps bool
	// resubscribeDelay is the backoff between consumer re-subscribe attempts
	// after a delivery-channel close. Defaults to defaultConsumerResubscribeDelay;
	// tests lower it for fast iteration.
	resubscribeDelay time.Duration
	// handledGenerations is an event de-dup ledger, not a record of where the
	// topology lives: the topology is never declared on a source's channel —
	// every pass declares through r.client — so what this map answers is which
	// rotation of which source the registry has already reacted to, at most one
	// repair per observed rotation. It is keyed per source and not once for the
	// registry (through the per-source token below) because sources number their
	// channels independently — each starts at generation 1 — so a rotation only
	// one of them saw would otherwise be swallowed by a number another source
	// already used. While the registry
	// observes only its own client the source and the declare target are one
	// client and the two readings coincide; they part as soon as a second source
	// drives the pass. Guarded by redeclareMu.
	handledGenerations map[*redeclareToken]uint64
	// clientToken is the ledger identity of the registry's own client, built once
	// by NewRegistry and nil for a client that does not number its channels. BOTH
	// drivers — the observer and a consumer re-subscribe — pass this one token, or
	// they would dedup against different keys and each declare every rotation.
	clientToken *redeclareToken
	// redeclareMu serializes redeclare passes, so two sources never declare the
	// same generation twice and neither handledGenerations nor redeclareSkip is
	// written concurrently. Lock order is redeclareMu before mu, including in
	// DeclareInfrastructure, which seeds handledGenerations.
	redeclareMu sync.Mutex
	// repairOwed records a pass the halt refused or cut short, so the next re-arm
	// replays it. Guarded by redeclareMu.
	repairOwed bool
	// redeclareSkip holds declarations refused with PRECONDITION_FAILED. Guarded by redeclareMu.
	redeclareSkip map[string]struct{}
	// redeclareDone is the Done channel of this registry's topology-repair
	// lifetime: opened by
	// startRedeclaring with DeclareInfrastructure's values but neither its
	// deadline nor its cancellation, canceled by stopRedeclaring and replaced by
	// rearmRedeclaring on a later StartConsumers. While canceled it ends
	// every driver — the observer parks on Done, a pass already inside
	// replayTopology aborts on it, and redeclareHalted refuses a later one. It is
	// opened for every registry that declares, announcing client or not, because
	// a source the registry does not own has no other way to learn the registry
	// is done. Nil before DeclareInfrastructure declares, which the two helpers
	// below tolerate the way the manager's zero-value guards do. Written under
	// redeclareMu AND mu, so either lock alone is enough to read it.
	// The context itself is not held: only the observer needs it, and it has it
	// in its closure. Storing the channel keeps the lifetime readable here
	// without parking a context in a struct.
	redeclareDone   <-chan struct{}
	cancelRedeclare context.CancelFunc
	// redeclareObserverDone is closed when the observer this registry runs on its
	// own client returns, as the client's reconnectDone is, so a test can confirm
	// the exit instead of waiting on a leak. Nil until DeclareInfrastructure starts
	// the first observer. A re-arm after StopConsumers starts another and REPLACES
	// this field, so it always names the ACTIVE observer; each goroutine closes the
	// channel it captured at spawn, so one still winding down never closes a
	// later one's.
	redeclareObserverDone chan struct{}
}

// stopRedeclaring ends every redeclare driver, idempotently: the observer wakes
// and returns, a pass in flight aborts on its next declare, and every later pass
// is refused. context.CancelFunc is a no-op after the first call, so the
// nil-guard is the whole of what idempotence needs.
func (r *Registry) stopRedeclaring() {
	if r.cancelRedeclare != nil {
		r.cancelRedeclare()
	}
}

// setTenantStamps records whether this registry's consumers read a tenant stamp.
// Called by the manager immediately after NewRegistry, before the registry is
// stored or any consumer starts, so no delivery can observe it unset.
func (r *Registry) setTenantStamps(enabled bool) {
	r.tenantStamps = enabled
}

// setResubscribeDelay overrides the backoff floor between re-subscribe attempts.
// Called by the manager immediately after NewRegistry, before any consumer starts;
// a non-positive delay leaves the default in place.
func (r *Registry) setResubscribeDelay(delay time.Duration) {
	if delay > 0 {
		r.resubscribeDelay = delay
	}
}

// ExchangeDeclaration defines an exchange to be declared
type ExchangeDeclaration struct {
	Name       string         // Exchange name
	Type       string         // Exchange type: an ExchangeType* constant or an "x-" plugin type
	Durable    bool           // Survive server restart
	AutoDelete bool           // Delete when no longer used
	Internal   bool           // Internal exchange
	NoWait     bool           // Do not wait for server confirmation
	Args       map[string]any // Additional arguments
	// Passive marks an EXTERNAL exchange: a name this service references but does
	// not own, verified rather than created (ADR-119).
	Passive bool
}

// QueueDeclaration defines a queue to be declared
type QueueDeclaration struct {
	Name       string         // Queue name
	Durable    bool           // Survive server restart
	AutoDelete bool           // Delete when no consumers
	Exclusive  bool           // Only accessible by declaring connection
	NoWait     bool           // Do not wait for server confirmation
	Args       map[string]any // Additional arguments
}

// BindingDeclaration defines a queue-to-exchange binding
type BindingDeclaration struct {
	Queue      string         // Queue name
	Exchange   string         // Exchange name
	RoutingKey string         // Routing key pattern
	NoWait     bool           // Do not wait for server confirmation
	Args       map[string]any // Additional arguments
}

// PublisherDeclaration defines what a module publishes
type PublisherDeclaration struct {
	Exchange    string         // Target exchange
	RoutingKey  string         // Default routing key
	EventType   string         // Event type identifier
	Description string         // Human-readable description
	Mandatory   bool           // Message must be routed to a queue
	Immediate   bool           // Message must be delivered immediately
	Headers     map[string]any // Default headers
}

// ConsumerDeclaration defines what a module consumes and how to handle messages
type ConsumerDeclaration struct {
	Queue         string         // Queue to consume from
	Consumer      string         // Consumer tag
	AutoAck       bool           // Automatically acknowledge messages
	Exclusive     bool           // Exclusive consumer
	NoLocal       bool           // Do not deliver to the connection that published
	NoWait        bool           // Do not wait for server confirmation
	EventType     string         // Event type identifier
	Description   string         // Human-readable description
	Handler       MessageHandler // Message handler (optional for documentation-only declarations)
	Workers       int            // Number of concurrent workers (0 = auto-scale to NumCPU*4, >0 = explicit)
	PrefetchCount int            // RabbitMQ prefetch count (0 = auto-scale to Workers*10, capped at 500)
	Args          map[string]any // Per-consumer arguments forwarded to basic.consume (x-stream-offset, x-priority, ...)
	// TenantOptional lets this consumer run a delivery that carries no tenant stamp,
	// for a control-plane consumer whose events belong to no tenant. The default is
	// false — fail closed — and it never admits a stamp that is present but unusable.
	TenantOptional bool
	// OnRefused settles a delivery the framework refused before Handler ran. See
	// RefusalHandler.
	OnRefused RefusalHandler
}

// NewRegistry creates a new messaging registry
func NewRegistry(client AMQPClient, log logger.Logger) *Registry {
	registry := &Registry{
		client:             client,
		logger:             log,
		exchanges:          make(map[string]*ExchangeDeclaration),
		queues:             make(map[string]*QueueDeclaration),
		bindings:           make([]*BindingDeclaration, 0),
		publishers:         make([]*PublisherDeclaration, 0),
		consumerIndex:      make(map[consumerKey]*ConsumerDeclaration),
		consumerOrder:      make([]consumerKey, 0),
		consumerStates:     make(map[consumerKey]*consumerState),
		resubscribeDelay:   defaultConsumerResubscribeDelay,
		stopBudget:         consumerStopBudget,
		redeclareSkip:      make(map[string]struct{}),
		handledGenerations: make(map[*redeclareToken]uint64),
	}
	if source, ok := client.(channelGenerationer); ok {
		registry.clientToken = &redeclareToken{source: source}
	}
	return registry
}

// RegisterExchange registers an exchange for declaration
func (r *Registry) RegisterExchange(declaration *ExchangeDeclaration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.declared {
		r.logger.Warn().
			Str("exchange", declaration.Name).
			Msg("Cannot register exchange after infrastructure has been declared")
		return
	}

	r.exchanges[declaration.Name] = declaration
	r.logger.Debug().
		Str("exchange", declaration.Name).
		Str("type", declaration.Type).
		Msg("Registered exchange for declaration")
}

// RegisterQueue registers a queue for declaration
func (r *Registry) RegisterQueue(declaration *QueueDeclaration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.declared {
		r.logger.Warn().
			Str("queue", declaration.Name).
			Msg("Cannot register queue after infrastructure has been declared")
		return
	}

	r.queues[declaration.Name] = declaration
	r.logger.Debug().
		Str("queue", declaration.Name).
		Msg("Registered queue for declaration")
}

// RegisterBinding registers a binding for declaration
func (r *Registry) RegisterBinding(declaration *BindingDeclaration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.declared {
		r.logger.Warn().
			Str("queue", declaration.Queue).
			Str("exchange", declaration.Exchange).
			Msg("Cannot register binding after infrastructure has been declared")
		return
	}

	r.bindings = append(r.bindings, declaration)
	r.logger.Debug().
		Str("queue", declaration.Queue).
		Str("exchange", declaration.Exchange).
		Str("routing_key", declaration.RoutingKey).
		Msg("Registered binding for declaration")
}

// RegisterPublisher registers a publisher declaration
func (r *Registry) RegisterPublisher(declaration *PublisherDeclaration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.publishers = append(r.publishers, declaration)
	r.logger.Debug().
		Str("exchange", declaration.Exchange).
		Str("routing_key", declaration.RoutingKey).
		Str("event_type", declaration.EventType).
		Msg("Registered publisher")
}

// RegisterConsumer registers a consumer declaration
func (r *Registry) RegisterConsumer(declaration *ConsumerDeclaration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.consumerIndex == nil {
		r.consumerIndex = make(map[consumerKey]*ConsumerDeclaration)
	}

	key := consumerKeyFor(declaration)

	// Defense-in-depth: warn and skip if duplicate detected during replay
	if _, exists := r.consumerIndex[key]; exists {
		r.logger.Warn().
			Str("queue", key.Queue).
			Str("consumer", key.Consumer).
			Str("event_type", key.EventType).
			Msg("duplicate consumer encountered during registry replay - skipping second registration")
		return
	}

	r.consumerIndex[key] = declaration
	r.consumerOrder = append(r.consumerOrder, key)

	r.logger.Debug().
		Str("queue", declaration.Queue).
		Str("consumer", declaration.Consumer).
		Str("event_type", declaration.EventType).
		Msg("Registered consumer")
}

// DeclareInfrastructure declares all registered messaging infrastructure:
// exchanges, then queues, each in ascending name order, then bindings in
// registration order. The first failure ends it, so a topology with several
// problems reports the same one at every start. Owned and external exchanges
// share the one order here; a redeclare pass keeps its own (ADR-201).
func (r *Registry) DeclareInfrastructure(ctx context.Context) error {
	// The first declare IS a topology pass: it seeds handledGenerations and must
	// not interleave with one a redeclare source drives. redeclareMu before mu is
	// the documented order — topologySteps reads the declarations through the
	// accessors, which take mu. A source that wakes during startup therefore
	// queues behind this whole body, readiness wait included — bounded by
	// readyTimeoutDuration (30s, constants.go), never by reconnect.readytimeout.
	// ADR-113 carries the distinction and what "bounded" does not cover.
	r.redeclareMu.Lock()
	defer r.redeclareMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.declared {
		return nil // Already declared
	}

	if r.client == nil {
		return errors.New("AMQP client is not available")
	}

	// Wait for AMQP client to be ready with timeout. Shares its poll loop with
	// AMQPClientImpl.waitForReady via pollUntilReady (see amqp_client.go); this
	// call site has no shutdown channel (done is nil, so readyWaitDone never
	// fires) and — unlike waitForReady — does not pre-check IsReady() before the
	// first tick, preserving this method's historical behavior of always waiting
	// at least one readinessCheckInterval before its first readiness check.
	switch pollUntilReady(ctx, readyTimeoutDuration, readinessCheckInterval, r.client.IsReady, nil, func() {
		r.logger.Debug().Msg("Waiting for AMQP client to be ready...")
	}) {
	case readyWaitBecameReady:
		r.logger.Info().Msg("AMQP client is ready, proceeding with infrastructure declaration")
	case readyWaitCanceled:
		return fmt.Errorf("context canceled while waiting for AMQP client: %w", ctx.Err())
	default: // readyWaitTimedOut (readyWaitDone is unreachable: done is nil)
		return errors.New("timeout waiting for AMQP client to be ready")
	}

	if r.clientToken != nil {
		generation, _ := r.clientToken.source.channelGeneration()
		r.handledGenerations[r.clientToken] = generation
	}

	r.logger.Info().
		Int("exchanges", len(r.exchanges)).
		Int("queues", len(r.queues)).
		Int("bindings", len(r.bindings)).
		Msg("Declaring messaging infrastructure")

	// Declare exchanges first
	for _, name := range slices.Sorted(maps.Keys(r.exchanges)) {
		exchange := r.exchanges[name]
		if err := r.client.DeclareExchange(ctx, exchange); err != nil {
			return fmt.Errorf("failed to declare exchange %s: %w", name, err)
		}
		if exchange.Passive {
			// No type: the broker ignores one on a passive declare, so logging an
			// empty string as this exchange's type would read as a defect.
			r.logger.Info().
				Str("exchange", name).
				Msg("External exchange verified")
			continue
		}
		r.logger.Info().
			Str("exchange", name).
			Str("type", exchange.Type).
			Msg("Exchange declared successfully")
	}

	// Declare queues
	for _, name := range slices.Sorted(maps.Keys(r.queues)) {
		queue := r.queues[name]
		if err := r.client.DeclareQueue(ctx, queue); err != nil {
			return fmt.Errorf("failed to declare queue %s: %w", name, err)
		}
		r.logger.Info().
			Str("queue", name).
			Msg("Queue declared successfully")
	}

	// Create bindings
	for _, binding := range r.bindings {
		if err := r.client.BindQueue(ctx, binding); err != nil {
			return fmt.Errorf("failed to bind queue %s to exchange %s: %w", binding.Queue, binding.Exchange, err)
		}
		r.logger.Info().
			Str("queue", binding.Queue).
			Str("exchange", binding.Exchange).
			Str("routing_key", binding.RoutingKey).
			Msg("Queue binding created successfully")
	}

	r.declared = true
	r.startRedeclaring()
	r.logger.Info().Msg("All messaging infrastructure declared successfully")

	return nil
}

var errStoppedWhileStarting = errors.New("consumers were stopped while starting")

// StartConsumers starts all registered consumers with handlers.
// This should be called after DeclareInfrastructure and before starting the main application.
//
// It blocks while a redeclare pass is in flight on a halted registry: re-arming takes the pass
// mutex, which a pass holds across declare RPCs no context cancels. The framework's own path
// never hits that wait (a Manager-built registry is always freshly declared here, so the re-arm
// short-circuits), but a consumer calling this directly after StopConsumers can.
// A start that succeeds also re-arms topology repair after a StopConsumers, so the
// consumer-driven pass survives a stop/start cycle. A start that fails leaves repair as
// it found it: halted on a stopped registry, running on one never stopped.
//
// ctx contributes its tenant and its cancellation to the consumers, and nothing
// else: every delivery's context starts from a root of the registry's own, so no
// other value of ctx reaches a handler (ADR-198). If ctx ends before the
// start returns, no further consumer subscribes, those that did are canceled, and the
// start returns ctx's error; a subscription that fails returns its own error, whether or
// not ctx has ended. A start that fails, for that or any other reason, does not
// wait for a handler already running: the next StopConsumers joins it, after a retry too.
// A start that a StopConsumers overtook also fails.
func (r *Registry) StartConsumers(ctx context.Context) error {
	r.mu.RLock()
	stops := r.stops
	r.mu.RUnlock()

	restoreErr := r.restoreOwnedTopology(ctx, stops)
	subscribed, err := r.subscribeConsumers(ctx, stops)
	if err != nil {
		if restoreErr != nil {
			return fmt.Errorf("%w (restoring the topology first: %w)", err, restoreErr)
		}
		return err
	}
	return r.rearmRedeclaring(ctx, stops, subscribed)
}

// restoreOwnedTopology re-declares what this service owns on a stopped registry whose
// channel was replaced since the last pass. Repair is halted until the start succeeds,
// so without this a queue the broker lost would fail every later start with a 404.
//
// External exchanges are left out, because a missing one costs the channel the start is
// about to subscribe on. The generation stays unrecorded for the same reason: the full
// pass is still due, and the re-armed observer runs it. A pass a stop cut short recorded its
// generation without finishing, so an owed repair restores whatever the ledger says.
//
// It declares nothing more once a stop lands. It returns the declaration that failed, which
// is why the start behind it may find its channel closed. When the client has already opened
// another, the start goes on, because the re-armed observer still owes that channel a pass.
func (r *Registry) restoreOwnedTopology(ctx context.Context, stops uint64) error {
	r.mu.RLock()
	halted := r.redeclareHalted()
	r.mu.RUnlock()
	if !halted || r.clientToken == nil {
		return nil
	}

	r.redeclareMu.Lock()
	defer r.redeclareMu.Unlock()
	generation, ready := r.clientToken.source.channelGeneration()
	if !ready || (generation == r.handledGenerations[r.clientToken] && !r.repairOwed) {
		return nil
	}
	owned := slices.DeleteFunc(r.topologySteps(), func(step topologyStep) bool { return step.external })
	restoreCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.cancelRestore = cancel
	if r.stops != stops || r.consumersActive { // another start's consumers share the channel
		cancel()
	}
	r.mu.Unlock()
	return r.replayTopology(restoreCtx, generation, owned)
}

// subscribeConsumers subscribes every consumer with a handler and marks the consumers
// active, or cancels those it subscribed and returns why it could not. It reports false
// when another start already had, and fails when a stop landed since stops was read.
func (r *Registry) subscribeConsumers(ctx context.Context, stops uint64) (subscribed bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.stops != stops {
		return false, errStoppedWhileStarting
	}
	if r.consumersActive {
		return false, nil // Already started
	}

	if r.client == nil || !r.client.IsReady() {
		return false, errors.New("AMQP client is not ready")
	}

	consumersWithHandlers := 0
	for _, key := range r.consumerOrder {
		consumer := r.consumerIndex[key]
		if consumer.Handler != nil {
			consumersWithHandlers++
		}
	}

	r.logger.Info().
		Int("total_consumers", len(r.consumerIndex)).
		Int("consumers_with_handlers", consumersWithHandlers).
		Msg("Starting message consumers")

	r.warnSharedQueuesLocked()

	// The consumers keep the starting context's tenant and its cancellation, and
	// nothing else of it (see lifetimeContext).
	consumerCtx, cancel := context.WithCancel(lifetimeContext(ctx))
	stopWatching := context.AfterFunc(ctx, cancel)
	r.cancelConsumers = func() {
		stopWatching()
		cancel()
	}
	// Installed before the loop so a start that fails midway still leaves the
	// supervisors it did spawn for the next stop to join.
	r.supervisors = newSupervisorGroup(r.supervisors)

	// Start each consumer with a handler
	for _, key := range r.consumerOrder {
		consumer := r.consumerIndex[key]
		if consumer.Handler == nil {
			r.logger.Debug().
				Str("queue", consumer.Queue).
				Str("event_type", consumer.EventType).
				Msg("Consumer has no handler, skipping (documentation only)")
			continue
		}

		// Checked here because the client's subscribe ignores its context: a stop that
		// lands during one subscription must not open the next.
		if err := ctx.Err(); err != nil {
			r.cancelConsumers()
			return false, fmt.Errorf("consumer start canceled before queue %s: %w", consumer.Queue, err)
		}

		r.logger.Info().
			Str("queue", consumer.Queue).
			Str("consumer", consumer.Consumer).
			Str("event_type", consumer.EventType).
			Msg("Starting consumer")

		if err := r.startSingleConsumer(consumerCtx, consumer); err != nil {
			r.cancelConsumers() // Cancel all consumers on error
			return false, fmt.Errorf("failed to start consumer for queue %s: %w", consumer.Queue, err)
		}
	}

	// The last subscription can outlast ctx too.
	if err := ctx.Err(); err != nil {
		r.cancelConsumers()
		return false, fmt.Errorf("consumer start canceled: %w", err)
	}

	r.consumersActive = true
	r.logger.Info().Msg("All consumers started successfully")
	return true, nil
}

// warnSharedQueuesLocked warns of each queue more than one consumer is registered on, which
// may be a duplicate declaration. It blocks nothing. The caller holds mu.
func (r *Registry) warnSharedQueuesLocked() {
	queueCounts := make(map[string]int)
	for _, key := range r.consumerOrder {
		queueCounts[key.Queue]++
	}
	for queue, count := range queueCounts {
		if count > 1 {
			r.logger.Warn().
				Str("queue", queue).
				Int("consumer_count", count).
				Msg("Multiple consumers registered for same queue - may indicate duplicate declarations")
		}
	}
}

// rearmRedeclaring reopens topology repair on a registry that declared and was
// then halted by StopConsumers, and starts a fresh observer on the reopened
// repair lifetime, so a stop/start cycle leaves BOTH drivers working instead of
// refused for the registry's lifetime. For a publisher-only registry the observer
// is the only driver the registry owns, so without the respawn the cycle would
// retire repair for the rest of the process — #1761 one lifecycle event later.
//
// It runs once the consumers are active, so a start that fails re-arms nothing, and
// after StartConsumers released mu, because writing redeclareDone needs redeclareMu
// first. A re-subscribe in between has its pass refused, which the re-arm then owes. A
// stop in between leaves no active consumer, so the start fails and re-arms nothing.
//
// It never WAITS for the observer the halt ended, which is the one thing these
// locks cannot survive: that goroutine may be inside a pass holding redeclareMu,
// so waiting for its done signal while holding redeclareMu is the cycle. It does
// not need to. The old observer drives its passes on the context it captured at
// spawn, which the halt canceled, and redeclareTopologyFrom's loop guard checks
// THAT context — not redeclareHalted, which reads the registry's field and is
// false again the moment this function replaces it. It also closes only the done
// channel it captured, never the field. At most one observer is ACTIVE even while
// an old one is still winding down.
//
// The wait for a pass can outlast ctx, which cancels the consumers this start subscribed.
// Such a start fails: it unwinds them, unless a stop already did, and leaves repair halted.
// A concurrent start that joined them fails too, unless it took the locks first: it then
// re-armed repair and returned, and repair stays armed.
func (r *Registry) rearmRedeclaring(ctx context.Context, stops uint64, subscribed bool) error {
	// Pre-checked under mu ALONE, which is legal because redeclareDone is written
	// under redeclareMu and mu both, so either lock reads it. The point is to keep
	// the common case — a start with nothing halted — off redeclareMu entirely: a
	// pass holds that mutex across broker RPCs no context cancels, so queueing
	// here would hold up a start that has nothing to re-arm.
	r.mu.RLock()
	halted := r.redeclareHalted()
	err := r.joinedConsumersLocked(stops)
	r.mu.RUnlock()
	if err != nil || !halted {
		return err
	}

	r.redeclareMu.Lock()
	defer r.redeclareMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()

	// Re-checked under both locks: the pre-check is advisory, and a StartConsumers
	// racing another one must not re-arm twice, nor undo a stop.
	if subscribed && ctx.Err() != nil && r.stops == stops {
		r.cancelConsumers()
		r.consumersActive = false
		return fmt.Errorf("consumer start canceled: %w", ctx.Err())
	}
	if err := r.joinedConsumersLocked(stops); err != nil || !r.redeclareHalted() {
		return err
	}
	// Repair lives as long as the registry and serves no caller, so it keeps
	// nothing of the call that armed it (ADR-198).
	redeclareCtx, cancel := context.WithCancel(context.Background()) // NOSONAR S8239: deliberate, see the comment above
	r.redeclareDone, r.cancelRedeclare = redeclareCtx.Done(), cancel

	// A pass the halt refused, or cut short once it was already replaying, owes one
	// now — and the ledger cannot be trusted either way. A refusal returns before
	// the ledger write, so nothing records it; an interrupted pass DID record its
	// generation yet declared only as far as it got, which is why this empties the
	// ledger rather than seeding it. Neither earns the retry a FAILED declare gets,
	// because that one closes the channel and the next generation carries it, while
	// a halt rotates nothing — and a pooled publisher's observer, which survives the
	// halt on its background context, has already parked on the broadcast it took.
	//
	// Emptying drops POOLED entries too, which costs nothing: observeChannelReady
	// parks on the NEXT broadcast, so a parked observer's following pass already
	// carries a new generation and would pass the guard either way.
	//
	// Narrowed to the owed case deliberately: a stop/start that neither refused nor
	// interrupted a pass leaves the guard alone, so a re-subscribe still runs at
	// most one pass per generation. Every pass declares the same broker-global
	// topology through the registry's own client, and declares are idempotent, so a
	// redundant one costs round-trips.
	if r.repairOwed {
		clear(r.handledGenerations)
		r.repairOwed = false
	}

	r.spawnRedeclareObserverLocked(redeclareCtx)
	return nil
}

// joinedConsumersLocked fails when the consumers a start found or subscribed are gone: a stop
// took them, even if a later start has subscribed others since, or the start that subscribed
// them was canceled. The caller holds mu.
func (r *Registry) joinedConsumersLocked(stops uint64) error {
	switch {
	case r.stops != stops:
		return errStoppedWhileStarting
	case r.consumersActive:
		return nil
	default:
		return errors.New("the start that subscribed the consumers was canceled")
	}
}

// StopConsumers gracefully stops all running consumers and halts topology repair
// until a later StartConsumers re-arms it. It returns once every consumer
// supervisor has exited — no handler runs and no consumer state is written after
// that — or once ctx is done or consumerStopBudget has passed, whichever comes first.
func (r *Registry) StopConsumers(ctx context.Context) {
	ctx, cancel, budget := stopWindow(ctx, r.stopBudget)
	defer cancel()
	r.waitSupervisors(ctx, r.cancelConsumersAndRepair(), budget)
}

// stopWindow bounds a consumer join by the earlier of ctx's deadline and budget: the
// caller's deadline can shorten the join but never lengthen it past the budget, so a
// caller holding a long shutdown deadline does not hand all of it to a stuck handler.
// It returns the window it allows, for the WARN a timed-out join logs.
func stopWindow(ctx context.Context, budget time.Duration) (context.Context, context.CancelFunc, time.Duration) {
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < budget {
			budget = remaining
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	return ctx, cancel, budget
}

// cancelConsumersAndRepair cancels every consumer and halts topology repair, and
// returns the supervisors to join. It does not wait: a re-subscribe in flight takes
// r.mu's read lock on its redeclare pass, so waiting while holding mu would deadlock
// against the very supervisor being joined.
func (r *Registry) cancelConsumersAndRepair() *supervisorGroup {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops++
	if r.cancelRestore != nil {
		r.cancelRestore()
	}

	if r.consumersActive {
		r.logger.Info().Msg("Stopping all consumers")

		if r.cancelConsumers != nil {
			r.cancelConsumers()
			r.cancelConsumers = nil
		}

		r.consumersActive = false
	}

	// Topology repair is not a consumer: a publisher-only registry runs it with
	// no consumer to stop, so it halts unconditionally rather than behind the
	// guard above — and AFTER the consumers, or a re-subscribe could still attach
	// on repair that is already dead.
	r.stopRedeclaring()
	return r.supervisors
}

// supervisorGroup is one StartConsumers' supervisors and what stopping them has
// learned: whether they have all exited, and whether a stop already gave up on them.
type supervisorGroup struct {
	wg        sync.WaitGroup
	drainOnce sync.Once
	done      chan struct{}
	// abandoned is set once a join ran out of budget, so a later join of the same
	// group (Close after the shutdown stop) does not wait the whole budget again.
	abandoned atomic.Bool
	// reported keeps "All consumers stopped" to one line per group.
	reported atomic.Bool
}

// newSupervisorGroup returns a group that also counts previous, when there is one, as a
// member: supervisors of a start that failed midway, or that a stop gave up on, can outlive
// the next start, and the registry holds one group for a stop to join.
func newSupervisorGroup(previous *supervisorGroup) *supervisorGroup {
	group := &supervisorGroup{done: make(chan struct{})}
	if previous != nil {
		group.wg.Go(func() { <-previous.drained() })
	}
	return group
}

// drained returns a channel closed once every supervisor in the group has exited.
// Every Add happens under r.mu inside the StartConsumers that created the group, and
// a stop reaches the group only through r.mu afterwards, so Wait never races an Add.
func (g *supervisorGroup) drained() <-chan struct{} {
	g.drainOnce.Do(func() {
		go func() {
			g.wg.Wait()
			close(g.done)
		}()
	})
	return g.done
}

// waitSupervisors waits until every supervisor in group has exited or ctx, which
// carries budget, is done. On ctx it warns with the number still running and marks the
// group abandoned; a later wait on an abandoned group does not block at all, it warns
// again and returns. Neither path is taken under r.mu.
func (r *Registry) waitSupervisors(ctx context.Context, group *supervisorGroup, budget time.Duration) {
	if group == nil {
		return
	}
	if group.abandoned.Load() {
		if r.supervisorsExited(group) {
			r.reportStopped(group)
			return
		}
		r.logger.Warn().
			Int64("running_supervisors", r.runningSupervisors.Load()).
			Msg("Consumer supervisors still running from an abandoned stop; not waiting again")
		return
	}
	select {
	case <-group.drained():
		r.reportStopped(group)
	case <-ctx.Done():
		// A ctx already done on entry ties with a drained group in the select above;
		// re-check so an exited group is never reported as abandoned.
		if r.supervisorsExited(group) {
			r.reportStopped(group)
			return
		}
		group.abandoned.Store(true)
		r.logger.Warn().
			Int64("running_supervisors", r.runningSupervisors.Load()).
			Dur("stop_budget", budget).
			Msg("Consumer supervisors still running after the stop budget; abandoning them")
	}
}

// supervisorsExited reports, without blocking, whether group's supervisors have all
// exited. drained() closes its channel from a waiter goroutine that may not have run
// yet, so a zero runningSupervisors — which counts every group, this one included —
// also answers yes: each supervisor decrements it only after superviseConsumer returns.
func (r *Registry) supervisorsExited(group *supervisorGroup) bool {
	select {
	case <-group.drained():
		return true
	default:
	}
	return r.runningSupervisors.Load() == 0
}

// reportStopped logs the completed join, once per group.
func (r *Registry) reportStopped(group *supervisorGroup) {
	if group.reported.CompareAndSwap(false, true) {
		r.logger.Info().Msg("All consumers stopped")
	}
}

// consumerState is one consumer session's runtime subscription state. The
// supervisor goroutine owns the pointer for the session's whole life — the same way
// it owns streamResume. The mutex below is taken under r.mu by the readers, and the
// only lock ever taken while it is held is the history's leaf mutex.
type consumerState struct {
	mu         sync.Mutex
	subscribed bool
	failStreak int
	// history belongs to the consumer, not to this session: every session of the same
	// consumer writes the same record, so a session still unwinding when the next one
	// starts still has its successes counted. Its mutex is a leaf taken under mu.
	history *consumerHistory
}

// consumerHistory is a consumer's cumulative record, outliving each session that writes it.
// Its mutex is a leaf and is taken UNDER a session's: every writer holds consumerState.mu
// first, so nothing may ever take a consumerState.mu while holding this one.
type consumerHistory struct {
	mu                sync.Mutex
	resubscribes      uint64
	lastResubscribeAt time.Time
}

// recordResubscribe counts one successful re-subscribe, whichever session landed it.
func (h *consumerHistory) recordResubscribe(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resubscribes++
	h.lastResubscribeAt = at
}

// read returns the record so far.
func (h *consumerHistory) read() (resubscribes uint64, lastResubscribeAt time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.resubscribes, h.lastResubscribeAt
}

// markSubscribed records the subscription a consumer session opens with.
func (s *consumerState) markSubscribed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribed = true
}

// markUnsubscribed records that the broker closed the delivery channel.
func (s *consumerState) markUnsubscribed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribed = false
}

// markSupervisorStopped records that the consumer's supervisor has gone: it is not
// subscribed, and no outage is in progress for a streak to describe. Nothing else
// can re-subscribe the consumer, so a streak left behind would read as a supervisor
// still failing to — forever, since none is running.
func (s *consumerState) markSupervisorStopped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribed = false
	s.failStreak = 0
}

// setFailStreak records how many attempts the current re-subscribe loop has lost.
// The loop's own attempt counter is the streak, so the number the WARN escalation
// branches on and the number GivenUp judges are one number.
func (s *consumerState) setFailStreak(attempts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failStreak = attempts
}

// markResubscribed records a successful re-subscribe at the given time.
func (s *consumerState) markResubscribed(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribed = true
	s.failStreak = 0
	s.history.recordResubscribe(at)
}

// givenUp is ConsumerState.GivenUp asked of the live state in place, with no snapshot
// allocated: the readiness probe wants one bool per poll, not a row per consumer. The
// predicate itself stays defined in exactly one place — this builds the two fields it reads
// on the stack and asks the exported method. A nil receiver is a consumer declared but never
// started, which has no streak and so never reads as given up.
func (s *consumerState) givenUp() bool {
	if s == nil {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	live := ConsumerState{Subscribed: s.subscribed, FailStreak: s.failStreak}
	return live.GivenUp()
}

// snapshot renders the state of the consumer identified by key. A nil receiver is one that was
// declared but never started — a documentation-only one, or any consumer before
// StartConsumers — and reports the zero value. When consumersActive is false the
// registry's consumers are stopped: no supervisor is trying, so the live flags have
// no subject and read as "not subscribed, no streak", while the cumulative counters,
// which are history, pass through.
func (s *consumerState) snapshot(key consumerKey, consumersActive bool) ConsumerState {
	snapshot := ConsumerState{Queue: key.Queue, Consumer: key.Consumer, EventType: key.EventType}
	if s == nil {
		return snapshot
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot.Resubscribes, snapshot.LastResubscribeAt = s.history.read()
	if consumersActive {
		snapshot.Subscribed = s.subscribed
		snapshot.FailStreak = s.failStreak
	}
	return snapshot
}

// ConsumerState is a snapshot of one declared consumer's subscription state.
//
// The identity fields — Key, Queue, Consumer, EventType — are for an operator reading
// /_sys/health-debug or a caller of ConsumerStates, never for the unauthenticated /ready
// body or a log line: Manager.Stats() reduces these rows to counts precisely so no
// tenant key, queue name, consumer tag or event type leaves through them.
type ConsumerState struct {
	// Key is the manager key the consumer's registry was leased under: the tenant id
	// under per-tenant replay, "" for the control plane. Registry.ConsumerStates leaves
	// it empty — a registry does not know the key it was leased under.
	Key       string
	Queue     string
	Consumer  string // consumer tag
	EventType string
	// Subscribed flips false only once the session has fully ended: the handler
	// pool drains first, so a consumer whose delivery channel the broker already
	// closed still reads subscribed while its slowest handler runs.
	Subscribed        bool
	Resubscribes      uint64
	LastResubscribeAt time.Time // zero until the first successful re-subscribe
	// FailStreak counts failed re-subscribe attempts in the CURRENT outage only:
	// the next success clears it and a restarted consumer starts a fresh count, so
	// it never carries a previous outage's, or a previous session's, total.
	FailStreak int
}

// GivenUp reports a consumer whose outage stopped looking like a routine flap: it
// is unsubscribed and its consecutive re-subscribe failures have reached
// consumerResubscribeWarnFromAttempt, the same threshold that escalates the
// re-subscribe log to WARN. The supervisor keeps retrying; this is the point at
// which the outage is worth reporting.
//
// The receiver is a pointer because the identity fields make the struct too heavy to
// copy per call; a snapshot read out of a slice is addressable, so callers write
// states[i].GivenUp() unchanged.
func (s *ConsumerState) GivenUp() bool {
	return !s.Subscribed && s.FailStreak >= consumerResubscribeWarnFromAttempt
}

// ConsumerStates returns a snapshot of every declared consumer's subscription state
// in declaration order. A consumer declared without a handler (documentation only)
// never subscribes, so it reports Subscribed false forever.
func (r *Registry) ConsumerStates() []ConsumerState {
	r.mu.RLock()
	defer r.mu.RUnlock()

	states := make([]ConsumerState, 0, len(r.consumerOrder))
	for _, key := range r.consumerOrder {
		states = append(states, r.consumerStates[key].snapshot(key, r.consumersActive))
	}
	return states
}

// anyGivenUp reports whether any declared consumer's supervisor has given up re-subscribing.
// It reads the same state ConsumerStates renders and under the same mask — a stopped registry
// has no supervisor trying, so nothing there reads as given up — but allocates nothing and
// stops at the first hit.
func (r *Registry) anyGivenUp() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if !r.consumersActive {
		return false
	}
	for _, key := range r.consumerOrder {
		if r.consumerStates[key].givenUp() {
			return true
		}
	}
	return false
}

// consumeOptionsFor builds the ConsumeOptions for a consumer declaration. It is
// shared by the initial subscription and every re-subscription so the broker
// re-applies identical settings (QoS/prefetch, consumer tag, ack mode) on the
// new channel after a reconnect. The one deliberate per-session difference is a
// stream consumer's resume offset: a non-nil resume that has seen a delivery
// overrides x-stream-offset so the new session continues past it.
func (r *Registry) consumeOptionsFor(consumer *ConsumerDeclaration, resume *streamResume) ConsumeOptions {
	opts := ConsumeOptions{
		Queue:         consumer.Queue,
		Consumer:      consumer.Consumer,
		AutoAck:       consumer.AutoAck,
		Exclusive:     consumer.Exclusive,
		NoLocal:       consumer.NoLocal,
		NoWait:        consumer.NoWait,
		PrefetchCount: consumer.PrefetchCount,
		Args:          consumer.Args,
	}

	// SECURITY: amqp091 encodes a Go int as a 32-bit AMQP field ('I', write.go)
	// and an int64 as 64-bit ('l'), so a declared offset above math.MaxInt32
	// would silently truncate on the wire — 1<<32 arrives as 0 and replays the
	// whole stream, 3000000000 arrives negative. Widening to int64 is lossless
	// and is what the operator meant.
	offset, hasOffset := int64(0), false
	if declared, isInt := consumer.Args[argStreamOffset].(int); isInt {
		offset, hasOffset = int64(declared), true
	}
	if resume != nil && resume.seen {
		offset, hasOffset = resume.last+1, true
	}
	if hasOffset {
		opts.Args = withStreamOffset(consumer.Args, offset)
	}

	return opts
}

// withStreamOffset returns a copy of args carrying offset as x-stream-offset.
// The declaration's own map is shared with the registry state and every other
// session, so the override is never applied in place.
func withStreamOffset(args map[string]any, offset int64) map[string]any {
	next := make(map[string]any, len(args))
	maps.Copy(next, args)
	next[argStreamOffset] = offset
	return next
}

// streamResume carries the last stream offset handed to the worker pool across
// a re-subscribe, so a broker flap resumes just past it instead of re-reading
// the whole stream from the declared start position. Best-effort: messages
// already handed to workers may be redelivered, and a process restart
// re-attaches at the declared offset — handlers must be idempotent.
// The feed loop in handleMessages is the only writer, and the supervisor reads
// it only after handleMessages returns, so no synchronization is needed.
// handleMessages closes the jobs channel and waits for its workers before
// returning, so last is the last offset fully PROCESSED, not merely received.
// Hence the resume is last+1 and not last: nothing unprocessed can be skipped,
// while an inclusive resume would re-deliver that message on every reconnect.
type streamResume struct {
	last int64
	seen bool
}

// observe records a delivery's stream offset. The nil receiver is the
// non-stream consumer case, so the feed loop can call it unconditionally.
func (s *streamResume) observe(headers amqp.Table) {
	if s == nil {
		return
	}
	if offset, found := streamOffsetFromHeaders(headers); found {
		s.last = offset
		s.seen = true
	}
}

// consumerStateFor installs the state a starting consumer session writes to. A restart
// always gets a FRESH struct: StopConsumers abandons a supervisor that outlives its stop
// budget, so one still unwinding would otherwise share the new session's state and could
// revive its subscribed flag or leave its failure streak behind. It keeps the consumer's
// history, though — the same record, not a copy — because a success that lands late is
// still a success this consumer had, and a copy would drop it. History is per consumer,
// session state is per start. Callers must hold r.mu; only StartConsumers reaches this.
func (r *Registry) consumerStateFor(consumer *ConsumerDeclaration) *consumerState {
	if r.consumerStates == nil {
		r.consumerStates = make(map[consumerKey]*consumerState)
	}

	key := consumerKeyFor(consumer)
	state := &consumerState{history: &consumerHistory{}}
	if previous, ok := r.consumerStates[key]; ok {
		state.history = previous.history
	}
	r.consumerStates[key] = state
	return state
}

// startSingleConsumer starts a consumer for a specific queue and routes messages to the handler.
// The first subscription is established synchronously so an unreachable broker
// fails startup (fail-fast); the supervisor goroutine then keeps the consumer
// alive across broker reconnects (see superviseConsumer).
func (r *Registry) startSingleConsumer(ctx context.Context, consumer *ConsumerDeclaration) error {
	deliveries, err := r.client.ConsumeFromQueue(ctx, r.consumeOptionsFor(consumer, nil))
	if err != nil {
		return fmt.Errorf("failed to start consuming from queue %s: %w", consumer.Queue, err)
	}

	// Stream-ness comes from the declared queue table, never from a delivery
	// header, so a publisher-forged x-stream-offset cannot enable the resume
	// path on a classic queue. Read r.queues directly: StartConsumers holds r.mu
	// across its whole body, so the exported Queues() accessor would deadlock.
	var resume *streamResume
	if isStreamQueue(r.queues[consumer.Queue]) {
		resume = &streamResume{}
	}

	// StartConsumers holds r.mu across its whole body, so the state map is seeded
	// directly here (as r.queues is read above). From here the supervisor owns the
	// pointer and never takes r.mu again.
	state := r.consumerStateFor(consumer)
	state.markSubscribed()

	// Supervise the subscription so it survives AMQP reconnects: when the broker
	// closes the delivery channel (connection/channel flap), superviseConsumer
	// re-subscribes on the client's new channel instead of leaving the queue
	// with zero consumers until a process restart.
	// The supervisor goroutine runs the worker pool and every re-subscribe inline,
	// so joining it joins everything that can call a handler or write state.
	supervisors := r.supervisors
	supervisors.wg.Add(1)
	r.runningSupervisors.Add(1)
	go func() {
		defer supervisors.wg.Done()
		defer r.runningSupervisors.Add(-1)
		r.superviseConsumer(ctx, consumer, deliveries, resume, state)
	}()

	return nil
}

// superviseConsumer runs consumer sessions back-to-back, re-subscribing after
// the broker drops the delivery channel, until the consumer context is
// canceled (StopConsumers / shutdown). This is the consumer-side counterpart
// to the client's reconnection supervisor: the publisher path recovers because
// every publish re-reads the live channel under lock, whereas a consumer
// captures its delivery channel once, so it needs an explicit re-subscribe.
func (r *Registry) superviseConsumer(ctx context.Context, consumer *ConsumerDeclaration, deliveries <-chan amqp.Delivery, resume *streamResume, state *consumerState) {
	// Nothing else can hold this consumer subscribed or re-subscribe it, so every
	// exit ends the session — cancellation as much as a channel the broker closed.
	// Without this a caller that cancels the context it passed to StartConsumers,
	// rather than calling StopConsumers, would leave the flags behind with no
	// supervisor to justify them: subscribed forever, or given up forever.
	defer state.markSupervisorStopped()

	// Checked before every session: a subscription can complete after its consumer was
	// canceled, and handleMessages chooses at random between a waiting delivery and an
	// ended context, so it could hand one to a module that has shut down.
	for ctx.Err() == nil {
		// Run one subscription session until the delivery channel closes
		// (reconnect needed) or the context is canceled (stop for good).
		sessionStart := time.Now()
		if !r.handleMessages(ctx, consumer, deliveries, resume) {
			return // context canceled → stop for good
		}
		state.markUnsubscribed()

		// Rapid-flap guard, and the only wait for a consumer the broker cancels while
		// its channel survives, since no channel re-opens then. A long-lived session
		// falls through and re-subscribes immediately.
		if elapsed := time.Since(sessionStart); elapsed < r.resubscribeDelay {
			if !pipeline.Wait(ctx, r.resubscribeDelay-elapsed) {
				return
			}
		}

		next, ok := r.resubscribe(ctx, consumer, resume, state)
		if !ok {
			return // context canceled while waiting to re-subscribe
		}
		deliveries = next
	}
}

// consumerLogFields returns the base structured-log fields identifying a
// consumer, shared by the session, worker, and re-subscribe log contexts so the
// field keys are defined in exactly one place.
func consumerLogFields(consumer *ConsumerDeclaration) map[string]any {
	return map[string]any{
		genericQueue:     consumer.Queue,
		genericConsumer:  consumer.Consumer,
		genericEventType: consumer.EventType,
	}
}

// resubscribe re-establishes a consumer subscription after the delivery channel
// closed. It attempts immediately so a routine channel-only flap (the client's
// connection is still up) recovers without added downtime, then on failure
// backs off with full jitter before retrying, until ConsumeFromQueue succeeds
// or the context is canceled. Returns (channel, true) on success and
// (nil, false) on cancellation.
//
// A success-then-immediately-closing channel cannot become a tight spin: a
// client the registry redeclares through backs off before it re-opens a channel
// that closed soon after it opened (handleReInit), and while the client is not
// ready ConsumeFromQueue returns errNotConnected, which takes the backoff path
// below.
func (r *Registry) resubscribe(ctx context.Context, consumer *ConsumerDeclaration, resume *streamResume, state *consumerState) (<-chan amqp.Delivery, bool) {
	log := r.logger.WithFields(consumerLogFields(consumer))

	opts := r.consumeOptionsFor(consumer, resume)

	for attempt := 1; ; attempt++ {
		// Stop promptly if we're shutting down before trying again.
		if ctx.Err() != nil {
			return nil, false
		}

		r.redeclareTopology(ctx)
		deliveries, err := r.client.ConsumeFromQueue(ctx, opts)
		if err == nil {
			state.markResubscribed(time.Now())
			log.Info().Int("attempt", attempt).
				Msg("Consumer re-subscribed after delivery channel closed")
			return deliveries, true
		}

		state.setFailStreak(attempt)

		// errNotConnected is expected while the client is still reconnecting;
		// early attempts log at debug to avoid noise during a flap. Full-jitter
		// backoff (the client's own computeBackoff) bounds the loop and, on a
		// broker restart that drops every consumer at once, spreads the herd of
		// re-subscribe attempts instead of having all consumers retry in lockstep.
		backoff := computeBackoff(r.resubscribeDelay, defaultReconnectMaxDelay, attempt)
		var event logger.LogEvent
		if attempt < consumerResubscribeWarnFromAttempt {
			event = log.Debug()
		} else {
			event = log.Warn()
		}
		withAMQPReply(event, err).Err(err).Int("attempt", attempt).Dur("backoff", backoff).
			Msg("Consumer re-subscribe attempt failed, will retry")
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(backoff):
		}
	}
}

// withAMQPReply adds the broker's reply code and text to event when err is an
// *amqp.Error, the only form in which the broker says why it refused.
func withAMQPReply(event logger.LogEvent, err error) logger.LogEvent {
	var amqpErr *amqp.Error
	if errors.As(err, &amqpErr) {
		return withBrokerReply(event, amqpErr.Code, amqpErr.Reason)
	}
	return event
}

// withBrokerReply adds a broker reply code and text to event under the keys every
// messaging log line uses for them.
func withBrokerReply(event logger.LogEvent, code int, text string) logger.LogEvent {
	return event.Int("amqp_reply_code", code).Str("amqp_reply_text", text)
}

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
// redeclare pass. The registry observes its own client; the pass itself takes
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

// redeclareToken is one driver's identity in the generation ledger, allocated
// per source and keyed by its POINTER. Keying on the source value instead would
// hash whatever a custom MessagingClientFactory returned, and the wrapper shape
// the wiki blesses — a value struct embedding *AMQPClientImpl, which promotes
// both seams — is uncomparable as soon as it carries a map, slice or func field:
// the ledger write would panic. The field is what keeps the struct non-empty,
// since two zero-size allocations may share an address.
type redeclareToken struct {
	source channelGenerationer
}

// startRedeclaring marks the registry's own client as the one that redeclares,
// opens the registry's topology-repair lifetime and, for a client that announces
// its channels, starts the one goroutine that redeclares on every new channel
// generation of that client — for as long as the registry lives, consumers or
// not. The context is opened even when the client does not announce, because it
// is also the halt signal: a source the registry does not own is refused through
// that signal alone. Called from DeclareInfrastructure with the pass locks held,
// and only there, so a registry never runs two.
func (r *Registry) startRedeclaring() {
	if client, ok := r.client.(redeclareMarker); ok {
		client.markRedeclares()
	}
	// Repair lives as long as the registry and serves no caller, so it keeps
	// nothing of the call that armed it (ADR-198).
	redeclareCtx, cancel := context.WithCancel(context.Background()) // NOSONAR S8239: deliberate, see the comment above
	r.redeclareDone, r.cancelRedeclare = redeclareCtx.Done(), cancel
	r.spawnRedeclareObserverLocked(redeclareCtx)
}

// spawnRedeclareObserverLocked starts the goroutine that redeclares on every new
// channel generation of the registry's OWN client, on redeclareCtx. A client that
// does not announce its channels gets none — the consumer re-subscribe is then
// the registry's only driver, and the halt signal still refuses passes.
//
// The caller holds redeclareMu AND mu: both spawn sites (DeclareInfrastructure's
// first declare, and a re-arm after StopConsumers) already hold them, and a
// goroutine that blocks on a mutex its spawner is about to release is not a
// lock-order problem. Waiting for a previous observer here WOULD be — see
// rearmRedeclaring.
//
// Each goroutine closes the done channel it captured, never the field, so an
// observer still winding down cannot close a later one's channel.
func (r *Registry) spawnRedeclareObserverLocked(redeclareCtx context.Context) {
	source, ok := r.client.(redeclareSource)
	if !ok {
		return
	}
	token := r.clientToken // non-nil: redeclareSource embeds channelGenerationer
	done := make(chan struct{})
	r.redeclareObserverDone = done
	go func() {
		defer close(done)
		observeChannelReady(source, redeclareCtx.Done(), func() {
			r.redeclareTopologyFrom(redeclareCtx, token)
		})
	}()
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

// topologyStep is one recorded declaration, keyed for logs and the skip set.
type topologyStep struct {
	key     string
	declare func(context.Context) error
	// external marks a step that needs something this service does not create.
	external bool
}

// topologySteps snapshots the declarations in a fixed order: owned exchanges, queues and
// the bindings between them come first, then external exchanges and every other
// binding, with names sorted and bindings in registration order.
// A pass ends at its first refusal, so a missing external exchange must not come before
// anything this service can restore without it. An exchange or queue the registry holds
// no declaration for counts as external: nothing here would create it.
// A binding's key carries its index in the append-only registration order, so
// two bindings whose names join to the same text or which differ only in Args
// never share a skip-set entry.
func (r *Registry) topologySteps() []topologyStep {
	exchanges, queues, bindings := r.Exchanges(), r.Queues(), r.Bindings()
	steps := make([]topologyStep, 0, len(exchanges)+len(queues)+len(bindings))
	var external []topologyStep
	for _, name := range slices.Sorted(maps.Keys(exchanges)) {
		exchange := exchanges[name]
		step := topologyStep{key: "exchange:" + name, declare: func(ctx context.Context) error {
			return r.client.DeclareExchange(ctx, exchange)
		}}
		if exchange.Passive {
			step.external = true
			external = append(external, step)
			continue
		}
		steps = append(steps, step)
	}
	for _, name := range slices.Sorted(maps.Keys(queues)) {
		steps = append(steps, topologyStep{key: "queue:" + name, declare: func(ctx context.Context) error {
			return r.client.DeclareQueue(ctx, queues[name])
		}})
	}
	for i, binding := range bindings {
		step := topologyStep{
			key:     fmt.Sprintf("binding[%d]:%s|%s|%s", i, binding.Queue, binding.Exchange, binding.RoutingKey),
			declare: func(ctx context.Context) error { return r.client.BindQueue(ctx, binding) },
		}
		exchange, exchangeDeclared := exchanges[binding.Exchange]
		_, queueDeclared := queues[binding.Queue]
		if !exchangeDeclared || exchange.Passive || !queueDeclared {
			step.external = true
			external = append(external, step)
			continue
		}
		steps = append(steps, step)
	}
	return append(steps, external...)
}

// redeclareTopology runs a pass driven by the registry's own client, which is
// what a consumer re-subscribe has in hand. It is a no-op for a client without
// channelGeneration.
func (r *Registry) redeclareTopology(ctx context.Context) {
	if r.clientToken == nil {
		return
	}
	r.redeclareTopologyFrom(ctx, r.clientToken)
}

// redeclareTopologyFrom re-runs the recorded declarations once per channel
// generation of the token's source. It is a no-op for a source not ready or on a
// generation already declared. A pass the channel was replaced during is repeated on the
// new generation, so a restart mid-pass cannot leave the consumer on topology
// the pass never saw. The first failure ends a pass; the next channel retries. A
// declaration refused with PRECONDITION_FAILED is skipped by every later pass
// until the process restarts: the operator fixes the server-side definition and
// restarts.
//
// The source only says WHEN to declare. Declaring always goes through r.client:
// topology is broker-global, so repairing it over the registry's own connection
// is both correct and the only connection the registry owns — a borrowed channel
// belongs to whoever is publishing on it.
func (r *Registry) redeclareTopologyFrom(ctx context.Context, token *redeclareToken) {
	r.redeclareMu.Lock()
	defer r.redeclareMu.Unlock()

	// DeclareInfrastructure is the latch: before it, a "redeclare" would be the
	// FIRST declare, running the startup topology off a background sighting and
	// outside the error path that makes a failed startup fatal. Recording
	// nothing here matters as much as declaring nothing — an adopted generation
	// would never earn its pass once the latch does open.
	r.mu.RLock()
	declared := r.declared
	r.mu.RUnlock()
	if !declared {
		return
	}

	for !r.redeclareHalted() && ctx.Err() == nil {
		generation, ready := token.source.channelGeneration()
		if !ready || generation == r.handledGenerations[token] {
			return
		}
		r.handledGenerations[token] = generation
		_ = r.replayTopology(ctx, generation, r.topologySteps()) // logged; the next channel retries
	}
	// Falling out of the loop means the halt (or this driver's own context) ended
	// the pass rather than the generation guard, which returns above.
	if r.redeclareHalted() {
		// Refused before the ledger write, or cut short after it: either way the
		// next re-arm owes this pass, because no channel rotated to carry a retry.
		//
		// A pass that declared EVERYTHING and was halted only between the last
		// declare and this check is owed too, which is imprecise on purpose: the
		// alternative is carrying "did it finish" out of replayTopology, and the
		// cost of the imprecision is one idempotent replay at the next re-arm.
		r.repairOwed = true
	}
}

// redeclareHalted reports whether StopConsumers has ended this registry's
// topology repair and no StartConsumers has re-armed it since. A source that
// outlives the registry's consumers has no other way to learn the registry is
// done, so the pass refuses rather than relying on every driver having stopped.
// A registry that never declared has no repair to halt, and the latch above
// already refuses its passes.
func (r *Registry) redeclareHalted() bool {
	// A nil channel is never ready, so a registry that has not declared yet takes
	// the default arm and reports not-halted without a guard of its own.
	select {
	case <-r.redeclareDone:
		return true
	default:
		return false
	}
}

// replayTopology runs one pass of steps on generation and returns the failure that ended it,
// already logged, or nil when ctx did. The caller holds redeclareMu.
func (r *Registry) replayTopology(ctx context.Context, generation uint64, steps []topologyStep) error {
	for _, step := range steps {
		if _, skipped := r.redeclareSkip[step.key]; skipped {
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
			r.redeclareSkip[step.key] = struct{}{}
			msg = "Messaging declaration rejected with PRECONDITION_FAILED, skipped until restart: " +
				"fix the server-side definition and restart the process"
		}
		withAMQPReply(r.logger.Warn(), err).Err(err).Str("declaration", step.key).
			Uint64("channel_generation", generation).Msg(msg)
		return fmt.Errorf("declare %s: %w", step.key, err)
	}
	r.logger.Info().Uint64("channel_generation", generation).Msg("Messaging topology redeclared on new channel")
	return nil
}

// handleMessages runs a single consumer session: it spawns a worker pool
// (v0.17+) and feeds deliveries to it until the session ends. It returns true
// when the broker closed the delivery channel (the caller should re-subscribe)
// and false when the context was canceled (shut down for good).
func (r *Registry) handleMessages(ctx context.Context, consumer *ConsumerDeclaration, deliveries <-chan amqp.Delivery, resume *streamResume) bool {
	workers := consumer.Workers
	if workers <= 0 {
		workers = 1 // Fallback (should not happen with smart defaults)
	}

	fields := consumerLogFields(consumer)
	fields["workers"] = workers
	fields["prefetch"] = consumer.PrefetchCount
	log := r.logger.WithFields(fields)

	log.Info().Msg("Message handler started with worker pool")

	defer func() {
		log.Info().Msg("Message handler stopped")
	}()

	// Buffered jobs channel for work distribution (size = workers * 2 for backpressure)
	jobs := make(chan *amqp.Delivery, workers*2)

	// Start worker pool
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go r.worker(ctx, consumer, jobs, i, &wg)
	}

	// Main loop: feed jobs to worker pool. reconnect=true means the broker
	// closed the delivery channel (the caller should re-subscribe); false means
	// the context was canceled (shut down for good).
	reconnect := func() bool {
		for {
			select {
			case <-ctx.Done():
				log.Info().Msg("Consumer context canceled, stopping message handler")
				return false

			case delivery, ok := <-deliveries:
				if !ok {
					log.Warn().Msg("Delivery channel closed, will re-subscribe")
					return true
				}

				resume.observe(delivery.Headers)

				// Create local copy to avoid pointer capture bug (loop variable reuse)
				d := delivery
				// Send to the worker pool, but also honor cancellation: without
				// the ctx.Done() arm the feed loop could block forever on a full
				// buffer after workers have already exited on shutdown, leaking
				// this goroutine (and the supervisor that owns it).
				select {
				case jobs <- &d:
				case <-ctx.Done():
					log.Info().Msg("Consumer context canceled, stopping message handler")
					return false
				}
			}
		}
	}()

	close(jobs)
	wg.Wait()
	log.Info().Msg("All workers stopped gracefully")
	return reconnect
}

// streamOffsetFromHeaders reads a delivery's x-stream-offset header. amqp091
// decodes AMQP longs as int64, but the narrower integer types are accepted too
// rather than assuming one wire encoding.
func streamOffsetFromHeaders(headers amqp.Table) (int64, bool) {
	switch v := headers[argStreamOffset].(type) {
	case int64:
		return v, true
	case int32:
		return int64(v), true
	case int16:
		return int64(v), true
	case int8:
		return int64(v), true
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

// worker processes messages from the jobs channel concurrently.
// Each worker runs in its own goroutine and processes messages independently.
func (r *Registry) worker(ctx context.Context, consumer *ConsumerDeclaration, jobs <-chan *amqp.Delivery, workerID int, wg *sync.WaitGroup) {
	defer wg.Done()

	fields := consumerLogFields(consumer)
	fields["worker_id"] = workerID
	log := r.logger.WithFields(fields)

	log.Debug().Msg("Worker started")

	defer func() {
		log.Debug().Msg("Worker stopped")
	}()

	for {
		select {
		case <-ctx.Done():
			log.Debug().Msg("Worker context canceled")
			return

		case delivery, ok := <-jobs:
			if !ok {
				log.Debug().Msg("Jobs channel closed, worker exiting")
				return
			}

			r.processMessage(ctx, consumer, delivery, log)
		}
	}
}

// processMessage runs one delivery through the delivery pipeline. Settlement is
// this lane's policy — ack on success, nack-without-requeue on a handler error
// or a panic, nothing under AutoAck — but WHEN it happens is the pipeline's: it
// calls Settle after the span closed and the lease drained, and it guarantees
// at most one call even if the delivery tail panicked (ADR-069).
func (r *Registry) processMessage(ctx context.Context, consumer *ConsumerDeclaration, delivery *amqp.Delivery, log logger.Logger) {
	id := identifyDelivery(delivery)
	pipeline.Run(ctx, &pipeline.Request{
		Carrier:        amqpHeaderAccessor{headers: delivery.Headers},
		TenantStamps:   r.tenantStamps,
		TenantOptional: consumer.TenantOptional,
		Destination:    consumer.Queue,
		BodySize:       len(delivery.Body),
		SpanExtras:     consumeSpanExtras(id),
		Metrics:        consumeMetrics(consumer.Queue, id),
		Log:            log,
		Handle: func(msgCtx context.Context, msgLog logger.Logger, traceID string) error {
			logProcessing(msgLog, traceID, delivery, id)
			return handleDelivery(msgCtx, consumer.Handler, delivery)
		},
		Refused: refusalFor(consumer, delivery),
		LogOutcome: func(res *pipeline.Result) {
			logOutcome(res, consumer, delivery, id)
		},
		Settle: func(res *pipeline.Result) {
			settleDelivery(res, consumer, delivery)
		},
	})
}

// settleDelivery is this lane's broker action for a finished delivery.
func settleDelivery(res *pipeline.Result, consumer *ConsumerDeclaration, delivery *amqp.Delivery) {
	if consumer.AutoAck {
		return // the broker already considers it delivered
	}
	if res.Outcome == pipeline.Succeeded || res.Disposed {
		ackMessage(delivery, res.Log, res.TraceID)
		return
	}
	nackMessage(delivery, res.Log, res.TraceID)
}

// consumeSpanExtras renders this lane's span attributes, on top of the four the
// pipeline sets for both lanes. A field the delivery did not carry is omitted
// rather than reported empty, which is what the receive span has always done —
// see deliveryIdentity for what "did not carry" now includes.
func consumeSpanExtras(id deliveryIdentity) []attribute.KeyValue {
	extras := make([]attribute.KeyValue, 0, 4)
	if id.exchange != "" {
		extras = append(extras, attribute.String(attrMessagingRabbitMQExchange, id.exchange))
	}
	if id.routingKey != "" {
		extras = append(extras, attribute.String(tracking.AttrRabbitMQDestinationRoutingKey, id.routingKey))
	}
	if id.messageID != "" {
		extras = append(extras, semconv.MessagingMessageID(id.messageID))
	}
	if id.correlationID != "" {
		extras = append(extras, semconv.MessagingMessageConversationID(id.correlationID))
	}
	return extras
}

// logProcessing writes the per-delivery DEBUG line. The whole field chain is
// skipped when the event is dropped: DEBUG is below WarnLevel, so the adapter's
// Msg -> trackSeverity hook is a no-op and skipping Msg changes nothing.
func logProcessing(log logger.Logger, traceID string, delivery *amqp.Delivery, id deliveryIdentity) {
	dbg := log.Debug()
	if !dbg.Enabled() {
		return
	}
	dbg = dbg.Str(logger.FieldCorrelationID, traceID)
	dbg = strIfSet(dbg, "message_id", id.messageID)
	dbg = strIfSet(dbg, "routing_key", id.routingKey)
	dbg = strIfSet(dbg, "exchange", id.exchange)
	dbg = flagRejected(dbg, id)
	dbg.Uint64("delivery_tag", delivery.DeliveryTag).
		Int("body_size", len(delivery.Body)).
		Msg("Processing message")
}

// logOutcome writes this lane's line for a finished delivery.
func logOutcome(res *pipeline.Result, consumer *ConsumerDeclaration, delivery *amqp.Delivery, id deliveryIdentity) {
	switch res.Outcome {
	case pipeline.Succeeded:
		e := strIfSet(pipeline.AppendOutcome(res.Log.Info(), res), "message_id", id.messageID)
		flagRejected(e, id).Msg("Message processed successfully")
	case pipeline.HandlerError:
		msg := "Message processing failed - discarding without requeue"
		if res.Disposed {
			msg = "Message refused before its handler - settled by the refusal handler"
		}
		buildFailureLogEvent(res, consumer, delivery, id).Err(res.Err).Msg(msg)
	case pipeline.Panicked:
		buildFailureLogEvent(res, consumer, delivery, id).
			Msg("Panic recovered in message handler - discarding without requeue")
	}
}

// ackMessage acknowledges a handled message.
// Logs any ack errors but does not propagate them (robustness over strict error handling).
func ackMessage(delivery *amqp.Delivery, log logger.Logger, traceID string) {
	err := delivery.Ack(false)
	tracking.RecordSettlement(tracking.LaneClassic, tracking.OutcomeAcked, err)
	if err != nil {
		log.Error().
			Str(logger.FieldCorrelationID, traceID).
			Err(err).
			Uint64("delivery_tag", delivery.DeliveryTag).
			Msg("Failed to ack message")
	}
}

// nackMessage negatively acknowledges a message WITHOUT requeue, which prevents
// infinite retry loops. Queues declared with x-dead-letter-exchange route the
// nacked message to that exchange (retained only if a binding delivers it to a
// queue); queues without one drop it (logged by logOutcome).
// DeclareQueueWithDLQ declares that full route in one call.
// Logs any nack errors but does not propagate them (robustness over strict error handling).
func nackMessage(delivery *amqp.Delivery, log logger.Logger, traceID string) {
	err := delivery.Nack(false, false)
	tracking.RecordSettlement(tracking.LaneClassic, tracking.OutcomeNacked, err)
	if err != nil {
		log.Error().
			Str(logger.FieldCorrelationID, traceID).
			Err(err).
			Uint64("delivery_tag", delivery.DeliveryTag).
			Msg("Failed to nack message")
	}
}

// buildFailureLogEvent creates a structured log event for failed message processing.
// Provides consistent error logging across panic and error paths.
func buildFailureLogEvent(res *pipeline.Result, consumer *ConsumerDeclaration, delivery *amqp.Delivery, id deliveryIdentity) logger.LogEvent {
	e := pipeline.AppendOutcome(res.Log.Error(), res)
	e = strIfSet(e, "message_id", id.messageID)
	e = e.Str("queue", consumer.Queue).Str("event_type", consumer.EventType)
	e = strIfSet(e, "amqp_correlation_id", id.correlationID)
	e = e.Str("consumer_tag", delivery.ConsumerTag)
	e = strIfSet(e, "routing_key", id.routingKey)
	e = strIfSet(e, "exchange", id.exchange)
	// delivery_tag is the one identifier no publisher supplies, so it is what keeps
	// this line attributable to ONE delivery when every vouched field was dropped.
	e = e.Uint64("delivery_tag", delivery.DeliveryTag)
	return flagRejected(e, id)
}

// Publishers returns all registered publishers (for documentation/monitoring)
func (r *Registry) Publishers() []*PublisherDeclaration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	publishers := make([]*PublisherDeclaration, len(r.publishers))
	copy(publishers, r.publishers)
	return publishers
}

// Consumers returns all registered consumers (for documentation/monitoring)
func (r *Registry) Consumers() []*ConsumerDeclaration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	consumers := make([]*ConsumerDeclaration, 0, len(r.consumerOrder))
	for _, key := range r.consumerOrder {
		consumers = append(consumers, r.consumerIndex[key])
	}
	return consumers
}

// ValidatePublisher checks if a publisher is registered for the given exchange/routing key
func (r *Registry) ValidatePublisher(exchange, routingKey string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, pub := range r.publishers {
		if pub.Exchange == exchange && pub.RoutingKey == routingKey {
			return true
		}
	}
	return false
}

// ValidateConsumer checks if a consumer is registered for the given queue
func (r *Registry) ValidateConsumer(queue string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, key := range r.consumerOrder {
		cons := r.consumerIndex[key]
		if cons.Queue == queue {
			return true
		}
	}
	return false
}

// Exchanges returns all registered exchanges (for testing/monitoring)
func (r *Registry) Exchanges() map[string]*ExchangeDeclaration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	exchanges := make(map[string]*ExchangeDeclaration, len(r.exchanges))
	maps.Copy(exchanges, r.exchanges)
	return exchanges
}

// Queues returns all registered queues (for testing/monitoring)
func (r *Registry) Queues() map[string]*QueueDeclaration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	queues := make(map[string]*QueueDeclaration, len(r.queues))
	maps.Copy(queues, r.queues)
	return queues
}

// Bindings returns all registered bindings (for testing/monitoring)
func (r *Registry) Bindings() []*BindingDeclaration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	bindings := make([]*BindingDeclaration, len(r.bindings))
	copy(bindings, r.bindings)
	return bindings
}

// forgetRedeclareSource drops a source's entry from the generation ledger, which
// its driver calls as it stops. The ledger is de-dup state, not a record of who
// may declare: a source that comes back gets a fresh token and re-earns its first
// pass, which is one redundant declare, while never forgetting would hold a dead
// client pointer per retired publisher for the registry's lifetime.
func (r *Registry) forgetRedeclareSource(token *redeclareToken) {
	r.redeclareMu.Lock()
	defer r.redeclareMu.Unlock()
	delete(r.handledGenerations, token)
}
