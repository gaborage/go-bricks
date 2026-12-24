package messaging

import (
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Consumer concurrency + prefetch tuning. Previously inline literals in
// helpers.go's worker auto-scaling logic.
const (
	// maxWorkersPerConsumer is the safeguard cap on a single consumer's
	// concurrent worker pool. Set high enough that production workloads
	// rarely hit it, low enough to prevent runaway resource use from a
	// typo in DeclareConsumer.Workers.
	maxWorkersPerConsumer = 200

	// defaultPrefetchMultiplier is the auto-scale factor applied when
	// PrefetchCount is unset: prefetch = workers * defaultPrefetchMultiplier
	// (then capped at maxDefaultPrefetch below). 10 keeps the pipeline
	// full without overloading any single consumer.
	defaultPrefetchMultiplier = 10

	// maxDefaultPrefetch caps the auto-scaled prefetch (workers *
	// defaultPrefetchMultiplier) to avoid pulling more unacked messages
	// from the broker than a worker pool can chew through.
	maxDefaultPrefetch = 500

	// maxPrefetchCount is the hard upper bound applied AFTER the operator's
	// PrefetchCount value (whether explicit or auto-scaled), to prevent a
	// misconfiguration from causing memory exhaustion on consumer hosts.
	maxPrefetchCount = 1000
)

// Consumer log-field names. Shared by the consumer session, worker, and
// re-subscribe log contexts so the structured field keys stay consistent
// (and to satisfy goconst now that they appear in 3+ field maps).
const (
	genericQueue     = "queue"
	genericConsumer  = "consumer"
	genericEventType = "event_type"
)

// AMQP 0-9-1 core exchange types for ExchangeDeclaration.Type, spelled direct,
// topic, fanout and headers (case-sensitive). Validate admits these and any
// "x-" plugin type.
const (
	ExchangeTypeDirect  = amqp.ExchangeDirect
	ExchangeTypeTopic   = amqp.ExchangeTopic
	ExchangeTypeFanout  = amqp.ExchangeFanout
	ExchangeTypeHeaders = amqp.ExchangeHeaders
)

// AMQP declaration/consume argument keys, shared by the declaration
// constructors in helpers.go, the validators in declarations.go, and the
// consumer session in registry.go.
const (
	argQueueType            = "x-queue-type"
	argStreamOffset         = "x-stream-offset"
	argMaxAge               = "x-max-age"
	argMaxLengthBytes       = "x-max-length-bytes"
	argMaxSegmentSizeBytes  = "x-stream-max-segment-size-bytes"
	argDeadLetterExchange   = "x-dead-letter-exchange"
	argDeadLetterRoutingKey = "x-dead-letter-routing-key"
	argMaxPriority          = "x-max-priority"
	argQueueMode            = "x-queue-mode"
	argDeadLetterStrategy   = "x-dead-letter-strategy"
	argOverflow             = "x-overflow"
	argAlternateExchange    = "alternate-exchange"

	overflowRejectPublish = "reject-publish"

	queueTypeStream = "stream"

	// QueueTypeQuorum and QueueTypeClassic are the x-queue-type values a
	// DeadLetterSpec.QueueType may name; an empty QueueType resolves to
	// QueueTypeQuorum. Any other value fails Validate.
	QueueTypeQuorum  = "quorum"
	QueueTypeClassic = "classic"

	// Named x-stream-offset start positions ("next" is the broker default).
	streamOffsetFirst = "first"
	streamOffsetLast  = "last"
	streamOffsetNext  = "next"
)

// Registry readiness polling. Previously inline literals in registry.go's
// "wait for AMQP client ready" loop.
const (
	// readyTimeoutDuration is how long DeclareInfrastructure waits for the
	// AMQP client to enter the isReady state before failing startup.
	// Long enough to cover broker handshake + channel init; short enough
	// that misconfigurations surface during deploy rather than hanging.
	readyTimeoutDuration = 30 * time.Second

	// readinessCheckInterval is the poll interval inside the readiness
	// wait loop. Tight enough to react quickly to broker connect; loose
	// enough not to spin the CPU.
	readinessCheckInterval = 100 * time.Millisecond

	// infraSetupTimeout is the best-effort budget for one consumer-infrastructure
	// setup pass (client create + readiness wait + declare loop), independent of
	// any caller deadline so lazy setup triggered by a ~5s HTTP request can't
	// abort mid-declare-loop and roll back otherwise-successful setup. It is a
	// SOFT bound, not a hard wall-clock cap: it cancels the readiness wait and
	// fail-fasts between declares, but amqp091 declare RPCs are not context-aware
	// on the wire, so a single already-issued declare that blocks can outlast it.
	// That delays its own key alone: setup holds no manager-wide lock across broker
	// I/O (ADR-202). Must exceed readyTimeoutDuration (the wait phase) with headroom
	// for the declares.
	infraSetupTimeout = 45 * time.Second
)
