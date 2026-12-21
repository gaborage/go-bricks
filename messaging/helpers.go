package messaging

import (
	"fmt"
	"runtime"
	"time"
)

// NewTopicExchange creates a topic exchange with production-safe defaults.
// Topic exchanges route messages based on routing key patterns (e.g., "order.*", "user.#").
//
// Production defaults:
//   - Durable: true (survives broker restart)
//   - AutoDelete: false (won't delete when unused)
//   - Internal: false (can be published to directly)
//   - NoWait: false (waits for broker confirmation)
func NewTopicExchange(name string) *ExchangeDeclaration {
	return newDurableExchange(name, ExchangeTypeTopic)
}

// NewDirectExchange creates a direct exchange with production-safe defaults.
// Direct exchanges route messages to bindings whose routing key matches exactly.
//
// Production defaults:
//   - Durable: true (survives broker restart)
//   - AutoDelete: false (won't delete when unused)
//   - Internal: false (can be published to directly)
//   - NoWait: false (waits for broker confirmation)
func NewDirectExchange(name string) *ExchangeDeclaration {
	return newDurableExchange(name, ExchangeTypeDirect)
}

// NewExternalExchange builds a reference to an exchange another service owns,
// for registration straight onto a Registry where there is no Declarations to
// call DeclareExternalExchange on. Name only, and no Args map: a passive
// declare ignores every field but the name (ADR-119).
func NewExternalExchange(name string) *ExchangeDeclaration {
	return &ExchangeDeclaration{Name: name, Passive: true}
}

func newDurableExchange(name, exchangeType string) *ExchangeDeclaration {
	return &ExchangeDeclaration{
		Name:       name,
		Type:       exchangeType,
		Durable:    true,
		AutoDelete: false,
		Internal:   false,
		NoWait:     false,
		Args:       make(map[string]any),
	}
}

// NewQueue creates a queue with production-safe defaults.
//
// Production defaults:
//   - Durable: true (survives broker restart)
//   - AutoDelete: false (won't delete when consumers disconnect)
//   - Exclusive: false (can be accessed by multiple connections)
//   - NoWait: false (waits for broker confirmation)
func NewQueue(name string) *QueueDeclaration {
	return &QueueDeclaration{
		Name:       name,
		Durable:    true,
		AutoDelete: false,
		Exclusive:  false,
		NoWait:     false,
		Args:       make(map[string]any),
	}
}

// NewBinding creates a binding declaration between a queue and exchange.
//
// Parameters:
//   - queue: Queue name to bind
//   - exchange: Exchange name to bind to
//   - routingKey: Routing key pattern (e.g., "order.*", "user.created")
func NewBinding(queue, exchange, routingKey string) *BindingDeclaration {
	return &BindingDeclaration{
		Queue:      queue,
		Exchange:   exchange,
		RoutingKey: routingKey,
		NoWait:     false,
		Args:       make(map[string]any),
	}
}

// PublisherOptions contains configuration for creating a publisher declaration.
type PublisherOptions struct {
	Exchange    string         // Target exchange name
	RoutingKey  string         // Routing key for messages
	EventType   string         // Event type identifier
	Description string         // Human-readable description
	Headers     map[string]any // Default headers (optional)
	Mandatory   bool           // Message must be routed to a queue (default: false)
	Immediate   bool           // Message must be delivered immediately (default: false)
}

// NewPublisher creates a publisher declaration from options.
// If Headers is nil, an empty map is created.
func NewPublisher(opts *PublisherOptions) *PublisherDeclaration {
	headers := opts.Headers
	if headers == nil {
		headers = make(map[string]any)
	}

	return &PublisherDeclaration{
		Exchange:    opts.Exchange,
		RoutingKey:  opts.RoutingKey,
		EventType:   opts.EventType,
		Description: opts.Description,
		Mandatory:   opts.Mandatory,
		Immediate:   opts.Immediate,
		Headers:     headers,
	}
}

// ConsumerOptions contains configuration for creating a consumer declaration.
type ConsumerOptions struct {
	Queue         string         // Queue name to consume from
	Consumer      string         // Consumer tag
	EventType     string         // Event type identifier
	Description   string         // Human-readable description
	Handler       MessageHandler // Message handler (optional for documentation-only declarations)
	AutoAck       bool           // Automatically acknowledge messages (default: false)
	Exclusive     bool           // Exclusive consumer (default: false)
	NoLocal       bool           // Don't deliver to the connection that published (default: false)
	Workers       int            // Number of concurrent workers (0 = auto-scale to NumCPU*4, >0 = explicit)
	PrefetchCount int            // RabbitMQ prefetch count (0 = auto-scale to Workers*10, capped at 500)
	Args          map[string]any // Per-consumer arguments forwarded to basic.consume (x-stream-offset, x-priority, ...)
	// TenantOptional lets this consumer run a delivery that carries no tenant stamp
	// (a control-plane consumer). Default false: a consumer that needs a tenant fails
	// the delivery closed rather than running the handler without one.
	TenantOptional bool
	// OnRefused settles a delivery the framework refused before Handler ran. See
	// RefusalHandler.
	OnRefused RefusalHandler
}

// NewConsumer creates a consumer declaration from options.
func NewConsumer(opts *ConsumerOptions) *ConsumerDeclaration {
	return &ConsumerDeclaration{
		Queue:          opts.Queue,
		Consumer:       opts.Consumer,
		AutoAck:        opts.AutoAck,
		Exclusive:      opts.Exclusive,
		NoLocal:        opts.NoLocal,
		NoWait:         false,
		EventType:      opts.EventType,
		Description:    opts.Description,
		Handler:        opts.Handler,
		Workers:        opts.Workers,
		PrefetchCount:  opts.PrefetchCount,
		Args:           opts.Args,
		TenantOptional: opts.TenantOptional,
		OnRefused:      opts.OnRefused,
	}
}

// DeclareTopicExchange creates and registers a topic exchange in one step.
// RegisterExchange copies the Args map into a new declaration, so — as with
// DeclareQueue — the returned pointer is not the stored one and Args set on it
// afterwards are discarded. Set them on d.Exchanges[name].Args, or build with
// NewTopicExchange and register that.
func (d *Declarations) DeclareTopicExchange(name string) *ExchangeDeclaration {
	exchange := NewTopicExchange(name)
	d.RegisterExchange(exchange)
	return exchange
}

// DeclareDirectExchange creates and registers a direct exchange in one step.
// RegisterExchange copies the Args map into a new declaration, so — as with
// DeclareQueue — the returned pointer is not the stored one and Args set on it
// afterwards are discarded. Set them on d.Exchanges[name].Args, or build with
// NewDirectExchange and register that.
func (d *Declarations) DeclareDirectExchange(name string) *ExchangeDeclaration {
	exchange := NewDirectExchange(name)
	d.RegisterExchange(exchange)
	return exchange
}

// DeclareExternalExchange records an EXTERNAL exchange: a name this service
// references but does not own. It satisfies reference validation for bindings
// and typed publishers exactly as a locally declared exchange does, and every
// declare pass verifies it with a passive exchange.declare instead of creating
// it, so the owner's shape is never raced (ADR-119).
//
// Name only: a passive declare ignores every field except the name, so there is
// no type, no flag and no Args to give. Declaring the same name locally AND as
// external in one set is self-contradictory and fails startup.
func (d *Declarations) DeclareExternalExchange(name string) *ExchangeDeclaration {
	exchange := NewExternalExchange(name)
	d.RegisterExchange(exchange)
	return exchange
}

// DeclareQueue creates and registers a queue in one step. It registers
// IMMEDIATELY, and RegisterQueue copies Args into a new declaration, so the
// returned pointer is NOT the stored one: setting Args on it afterwards changes
// nothing and reports no error.
//
// Use either of the following instead:
//
//	q := NewQueue(name); q.Args["x-max-length"] = 1000; d.RegisterQueue(q)
//	d.DeclareQueue(name); d.Queues[name].Args["x-max-length"] = 1000
//
// The copy is one level deep: the Args map is new, but a map or slice stored as
// a value inside it is still shared with the caller. The returned value is for
// reading the declaration's shape, not for editing it.
func (d *Declarations) DeclareQueue(name string) *QueueDeclaration {
	queue := NewQueue(name)
	d.RegisterQueue(queue)
	return queue
}

// DeclareBinding creates and registers a binding in one step. RegisterBinding
// copies the Args map into a new declaration, so — as with DeclareQueue — the
// returned pointer is not the stored one and Args set on it afterwards are
// discarded. Build with
// NewBinding, set Args, then RegisterBinding.
//
// Note that bindings are APPENDED, never merged by name — unlike queues and
// exchanges, which are map-backed and idempotent. Declaring one twice adds a
// second entry, which issues a redundant BindQueue at startup and changes
// Hash(), so a caller that may run more than once has to guard the call itself
// (DeclareQueueWithDLQ's hasParkingBinding is the in-tree precedent).
func (d *Declarations) DeclareBinding(queue, exchange, routingKey string) *BindingDeclaration {
	binding := NewBinding(queue, exchange, routingKey)
	d.RegisterBinding(binding)
	return binding
}

// DeadLetterSpec configures the declarative dead-letter opt-in for a queue.
// Zero-value fields get derived defaults; see DeclareQueueWithDLQ.
type DeadLetterSpec struct {
	// Exchange is the dead-letter exchange name. Empty derives "<queue>.dlx".
	// The exchange is declared as a durable fanout so the parking queue
	// receives every dead-lettered message regardless of routing key.
	Exchange string

	// ParkingQueue is the queue that collects dead-lettered messages.
	// Empty derives "<queue>.dlq". Declared with the production defaults of
	// NewQueue (durable, non-exclusive).
	ParkingQueue string

	// RoutingKey, when non-empty, is set as x-dead-letter-routing-key so
	// dead-lettered messages are re-published with it instead of their
	// original routing key. Rarely needed with the fanout DLX default.
	RoutingKey string

	// QueueType is the x-queue-type both the primary and the parking queue are
	// declared with: QueueTypeQuorum (the default an empty value resolves to)
	// or QueueTypeClassic. Any other value fails Validate. A type already set
	// on either queue's Args wins — the helper never overwrites one.
	QueueType string

	// DeadLetterStrategy, when DeadLetterStrategyAtLeastOnce, makes the quorum
	// primary dead-letter at-least-once: x-dead-letter-strategy=at-least-once
	// and x-overflow=reject-publish on the primary only. Empty keeps the
	// broker's at-most-once default and writes no argument; any other value,
	// "at-most-once" included, fails Validate, as does an opted-in primary that
	// is not quorum or whose final x-overflow is not reject-publish.
	DeadLetterStrategy string
}

// DeadLetterStrategyAtLeastOnce is the one DeadLetterSpec.DeadLetterStrategy
// value accepted.
const DeadLetterStrategyAtLeastOnce = "at-least-once"

// DeclareQueueWithDLQ declares a queue whose failed deliveries are parked
// instead of dropped: the framework's nack-without-requeue on handler error
// (see wiki/messaging.md) dead-letters into the spec's exchange, and the
// parking queue bound to it retains the message with the x-death header.
// Lowers to ordinary exchange/queue/binding declarations plus queue Args, so
// per-tenant replay, validation, and topology hashing behave as if declared
// by hand.
//
// Both queues are declared with the spec's QueueType — quorum unless the spec
// or an existing declaration of either name says otherwise.
//
// Returns the primary queue declaration. As with DeclareQueue, RegisterQueue
// copies Args into a new declaration, so Args set on the returned pointer
// afterwards are discarded — this helper works because it fills Args BEFORE registering. To
// add your own, set them on d.Queues[name].Args, or build the queue with
// NewQueue and register it (re-declaring one name merges compatible shapes).
func (d *Declarations) DeclareQueueWithDLQ(name string, dl *DeadLetterSpec) *QueueDeclaration {
	if dl == nil {
		dl = &DeadLetterSpec{}
	}
	dlx := dl.Exchange
	if dlx == "" {
		dlx = name + ".dlx"
	}
	parking := dl.ParkingQueue
	if parking == "" {
		parking = name + ".dlq"
	}

	d.RegisterExchange(newDurableExchange(dlx, ExchangeTypeFanout))
	queueType := d.resolveDeadLetterQueueType(name, dl.QueueType)
	parkingQueue := NewQueue(parking)
	d.applyQueueType(parkingQueue, queueType)
	d.RegisterQueue(parkingQueue)
	// Register the parking binding once per DLX. Exchange/queue registration is
	// map-backed (idempotent by name), but Bindings is a slice: several primary
	// queues sharing one DLX (via DeadLetterSpec.Exchange/ParkingQueue) would
	// otherwise append duplicate parking->dlx bindings, making Hash() depend on
	// the queue count and issuing redundant BindQueue calls.
	if !d.hasParkingBinding(parking, dlx) {
		d.RegisterBinding(NewBinding(parking, dlx, ""))
	}

	queue := NewQueue(name)
	queue.Args[argDeadLetterExchange] = dlx
	if dl.RoutingKey != "" {
		queue.Args[argDeadLetterRoutingKey] = dl.RoutingKey
	}
	d.applyDeadLetterStrategy(queue, dl.DeadLetterStrategy)
	d.applyQueueType(queue, queueType)
	d.RegisterQueue(queue)
	return queue
}

// resolveDeadLetterQueueType maps a DeadLetterSpec.QueueType to the
// x-queue-type both queues get. An unrecognized value is recorded for Validate
// to report and resolves to "", which applyQueueType then declines to apply:
// startup fails naming the spec rather than the broker refusing the declare.
func (d *Declarations) resolveDeadLetterQueueType(queue, queueType string) string {
	switch queueType {
	case "":
		return QueueTypeQuorum
	case QueueTypeQuorum, QueueTypeClassic:
		return queueType
	default:
		d.recordQueueTypeError(fmt.Errorf(
			"dead-letter spec for queue %q has unknown QueueType %q: use %s, %s or leave it empty for %s",
			queue, queueType, QueueTypeQuorum, QueueTypeClassic, QueueTypeQuorum))
		return ""
	}
}

// applyQueueType sets x-queue-type on q only when no type is chosen already —
// on q itself, or on an earlier registration of the same name. A caller who
// pre-declared the queue as classic (the ops-provisioned-topology workaround,
// ADR-040) keeps that choice: overwriting it would either silently retype their
// queue or, once RegisterQueue merged the two, report a startup conflict.
func (d *Declarations) applyQueueType(q *QueueDeclaration, queueType string) {
	if queueType == "" {
		return
	}
	if _, chosen := q.Args[argQueueType]; chosen {
		return
	}
	if incumbent, exists := d.Queues[q.Name]; exists {
		if _, chosen := incumbent.Args[argQueueType]; chosen {
			return
		}
	}

	q.Args[argQueueType] = queueType
}

// applyDeadLetterStrategy writes the at-least-once pair on the primary and records the opt-in, so
// Validate judges the final declaration; an unrecognized value is recorded for Validate and writes
// nothing. Both arguments are source-queue properties, so the parking queue is left alone.
func (d *Declarations) applyDeadLetterStrategy(q *QueueDeclaration, strategy string) {
	if strategy == "" {
		return
	}
	if strategy != DeadLetterStrategyAtLeastOnce {
		d.recordQueueTypeError(fmt.Errorf(
			"dead-letter spec for queue %q has an unknown DeadLetterStrategy for %s: use DeadLetterStrategyAtLeastOnce or leave it empty",
			q.Name, argDeadLetterStrategy))
		return
	}
	q.Args[argDeadLetterStrategy] = DeadLetterStrategyAtLeastOnce
	q.Args[argOverflow] = overflowRejectPublish
	if d.atLeastOnceQueues == nil {
		d.atLeastOnceQueues = make(map[string]struct{})
	}
	d.atLeastOnceQueues[q.Name] = struct{}{}
}

// hasParkingBinding reports whether a parking->dlx binding (routing key "") is
// already registered, so DeclareQueueWithDLQ does not append a duplicate when
// several primary queues share one dead-letter exchange.
func (d *Declarations) hasParkingBinding(parking, dlx string) bool {
	for _, b := range d.Bindings {
		if b.Queue == parking && b.Exchange == dlx && b.RoutingKey == "" {
			return true
		}
	}
	return false
}

// StreamQueueSpec configures retention for a stream queue. Zero-value fields
// are omitted (broker defaults apply). MaxAge is rendered as whole seconds.
type StreamQueueSpec struct {
	// MaxAge -> x-max-age ("<n>s"), truncated to whole seconds. A non-zero
	// sub-second value floors to "1s": second granularity is RabbitMQ's, so
	// anything briefer is inexpressible and would otherwise render "0s",
	// discarding the retention the caller asked for.
	MaxAge              time.Duration
	MaxLengthBytes      int64 // -> x-max-length-bytes
	MaxSegmentSizeBytes int64 // -> x-stream-max-segment-size-bytes
}

// DeclareStreamQueue declares a RabbitMQ stream queue (x-queue-type: stream):
// an append-only replicated log read non-destructively at a client-chosen
// offset, instead of a classic queue's destructive consume. Consumers pick a
// start position with the x-stream-offset consumer Arg (see
// wiki/messaging.md). A nil spec declares the queue with broker-default
// retention.
//
// Returns the caller's declaration, NOT the registered one: RegisterQueue
// copies Args into a new declaration, so — as with DeclareQueue — Args set on
// the returned pointer afterwards are discarded. This helper works because it fills Args
// before registering; add your own via d.Queues[name].Args.
func (d *Declarations) DeclareStreamQueue(name string, spec *StreamQueueSpec) *QueueDeclaration {
	queue := NewQueue(name)
	queue.Args[argQueueType] = queueTypeStream

	if spec != nil {
		if spec.MaxAge > 0 {
			queue.Args[argMaxAge] = fmt.Sprintf("%ds", max(int64(spec.MaxAge/time.Second), 1))
		}
		if spec.MaxLengthBytes > 0 {
			queue.Args[argMaxLengthBytes] = spec.MaxLengthBytes
		}
		if spec.MaxSegmentSizeBytes > 0 {
			queue.Args[argMaxSegmentSizeBytes] = spec.MaxSegmentSizeBytes
		}
	}

	d.RegisterQueue(queue)
	return queue
}

// DeclarePublisher creates and registers a publisher in one step.
//
// A non-nil exchange is registered, merging with any existing declaration of
// the same name; an incompatible shape keeps the incumbent and becomes a
// startup conflict (see RegisterExchange). This hybrid approach allows
// publishers to optionally declare their dependencies.
//
// Usage:
//   - Pass nil if exchange is already registered separately
//   - Pass exchange declaration to auto-register (convenience for simple cases)
//
// RegisterPublisher copies Headers into a new declaration, so the returned
// pointer is not the stored one: set Headers on opts BEFORE this call.
// Publishers are stored in the d.Publishers slice rather than keyed by name, so
// reaching the stored entry afterwards means indexing that slice.
func (d *Declarations) DeclarePublisher(opts *PublisherOptions, exchange *ExchangeDeclaration) *PublisherDeclaration {
	if exchange != nil {
		d.RegisterExchange(exchange)
	}

	publisher := NewPublisher(opts)
	d.RegisterPublisher(publisher)
	return publisher
}

// DeclareConsumer creates and registers a consumer in one step.
//
// A non-nil queue is registered, merging with any existing declaration of the
// same name; an incompatible shape keeps the incumbent and becomes a startup
// conflict (see RegisterQueue). This hybrid approach allows consumers to
// optionally declare their dependencies.
//
// Usage:
//   - Pass nil if queue is already registered separately
//   - Pass queue declaration to auto-register (convenience for simple cases)
//
// RegisterConsumer copies Args into a new declaration, so the returned pointer
// is not the stored one: set Args on opts BEFORE this call. The consumer index
// is unexported and re-registering one key panics, so reaching the stored entry
// afterwards means d.Consumers(), which returns the stored pointers.
func (d *Declarations) DeclareConsumer(opts *ConsumerOptions, queue *QueueDeclaration) *ConsumerDeclaration {
	if queue != nil {
		d.RegisterQueue(queue)
	}

	// Apply smart defaults for concurrency (v0.17+)
	// Workers: Default to NumCPU * 4 for I/O-bound workloads (database, HTTP, etc.)
	if opts.Workers == 0 {
		opts.Workers = runtime.NumCPU() * 4
	}

	// Resource safeguard: Cap workers per consumer
	if opts.Workers > maxWorkersPerConsumer {
		opts.Workers = maxWorkersPerConsumer
	}

	// PrefetchCount: Default to Workers * multiplier for optimal pipeline, capped at maxDefaultPrefetch
	if opts.PrefetchCount == 0 {
		opts.PrefetchCount = min(opts.Workers*defaultPrefetchMultiplier, maxDefaultPrefetch)
	}

	// Resource safeguard: Cap prefetch to prevent memory exhaustion
	if opts.PrefetchCount > maxPrefetchCount {
		opts.PrefetchCount = maxPrefetchCount
	}

	consumer := NewConsumer(opts)
	d.RegisterConsumer(consumer)
	return consumer
}
