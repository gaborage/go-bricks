package messaging

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	rawbackoff "github.com/gaborage/go-bricks/internal/backoff"
	"github.com/gaborage/go-bricks/internal/credurl"
	"github.com/gaborage/go-bricks/internal/publishdoor"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging/internal/tracking"
	"github.com/gaborage/go-bricks/observability"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// Interfaces and dialer are defined in amqp_adapters.go

// AMQPClientImpl provides an AMQP implementation of the messaging client interface.
// It includes automatic reconnection, retry logic, and AMQP-specific features.
type AMQPClientImpl struct {
	m          *sync.RWMutex
	brokerURL  string
	log        logger.Logger
	connection amqpConnection
	channel    amqpChannel
	done       chan bool
	// reconnectDone is closed by handleReconnect when it returns. Close does not
	// block on it (Close stays non-blocking), but it lets tests confirm the
	// reconnection goroutine has fully exited so a leaked goroutine can't race
	// later tests through the shared dial func. Set only when NewAMQPClient
	// starts the goroutine; nil for manually-constructed test clients.
	reconnectDone   chan struct{}
	notifyConnClose chan *amqp.Error
	notifyChanClose chan *amqp.Error
	notifyConfirm   chan amqp.Confirmation
	isReady         bool
	// closed marks that Close has run. It is distinct from isReady: a client
	// that never finished connecting is not ready but is also not closed, and
	// Close must still stop its reconnection goroutine. Guarded by c.m.
	closed bool

	// chanReady is the broadcast a registry's redeclare observer parks on: it is
	// closed and dropped every time the client becomes ready on a fresh channel,
	// and once more by Close so nobody waits on a channel that will never be
	// replaced. Created on first ask, so a client nobody observes allocates none.
	// Guarded by c.m.
	chanReady chan struct{}

	// redeclares marks the client a registry redeclares its topology through,
	// the only one whose channel re-opens are paced: see reopenBackoff.
	redeclares atomic.Bool

	// pendingPublishes correlates broker confirmations to the in-flight publish
	// that issued them. Keyed by (channel generation, DeliveryTag) →
	// *pendingPublish (confirm channel of capacity 1). The generation rotates on
	// every changeChannel() so that late confirmations from a torn-down
	// channel cannot hit a publish registered against the NEW channel — both
	// channels start their DeliveryTag sequence at 1, so without generation
	// scoping a stale ACK would silently mark the wrong publish as confirmed.
	// On channel reinit, pending entries from the previous generation are
	// drained with a synthetic NACK so their publishers retry instead of
	// hanging on a tag the new generation will never emit.
	pendingPublishes sync.Map
	// pendingMandatory indexes the Mandatory entries of pendingPublishes by
	// mandatoryKey, so a basic.return finds its publish in one lookup.
	// trackPending and untrackPending keep the two maps in step (ADR-122).
	pendingMandatory sync.Map

	// generation rotates on every changeChannel() to scope pendingPublishes
	// entries to a single channel incarnation. Written under publishSerial
	// (which also guards channel reinit) and c.m, so each publisher captures a
	// channel+generation pair that is mutually consistent and
	// channelGeneration can read it under c.m alone.
	generation uint64

	// publishSerial is the one-place semaphore that serializes the publish
	// handshake in publishSlotted and also guards changeChannel(), which
	// rotates the generation and starts a new dispatcher and so must not
	// interleave with an in-flight publish that has already captured the old
	// channel reference. Why that section has to be atomic is documented at
	// the acquire site in publishSlotted.
	publishSerial publishSlot

	// Configuration
	reconnectDelay    time.Duration
	reconnectMaxDelay time.Duration // upper bound for exponential backoff
	reInitDelay       time.Duration
	resendDelay       time.Duration
	connectionTimeout time.Duration
	// readyTimeout bounds each wait a publish makes for a not-ready client: the
	// pre-flight one and the one inside an attempt (acquireReadySlot). Zero or
	// negative, the zero value struct-literal test clients keep, disables both, so
	// a not-ready publish fails at once.
	readyTimeout time.Duration
	// maxPublishAttempts bounds the per-publish retry loop so publishBytes
	// always returns to its caller. A value <= 0 means unbounded (the historical
	// behavior) — kept so struct-literal test clients that don't set the field
	// retain their old semantics.
	maxPublishAttempts int
	// nackBackoff is the cancelable delay before retrying a NACKed or returned
	// publish, replacing the old zero-delay hot-spin. Zero means no delay.
	nackBackoff time.Duration
	// publishTimeout is the aggregate per-publish bound (messaging.publishtimeout):
	// when > 0, publishBytes derives a context deadline of this duration covering the
	// readiness pre-flight AND the whole retry loop, layered under any tighter caller
	// deadline. Zero or negative means unbounded — the Go zero value, so
	// struct-literal test clients that don't set it keep the historical behavior.
	publishTimeout time.Duration
	// appID is the app.name config value, stamped as AMQP app_id on every
	// publish (ADR-105). It reaches the client through WithAppName; a client a
	// consumer's own MessagingClientFactory built never receives it, and an
	// empty appID stamps no app_id rather than a placeholder.
	appID string
}

// publishSlot is a one-place semaphore serializing the publish handshake. It
// replaces a sync.Mutex so waiting for the slot is context-aware: a publisher
// queued behind a peer stuck in a blocking socket write observes its own
// deadline (or client shutdown) instead of parking until that write returns.
// Its zero value is usable — the channel is created on first use — so the many
// struct-literal test clients that never run NewAMQPClient keep working.
type publishSlot struct {
	once sync.Once
	ch   chan struct{}
}

// slot returns the backing channel, creating it on first use.
func (s *publishSlot) slot() chan struct{} {
	s.once.Do(func() { s.ch = make(chan struct{}, 1) })
	return s.ch
}

// acquire takes the slot, giving up when ctx is done or the client shuts down.
// The returned error is the caller's terminal cause (ctx.Err() or errShutdown).
func (s *publishSlot) acquire(ctx context.Context, done <-chan bool) error {
	select {
	case s.slot() <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return errShutdown
	}
}

// acquireUncond takes the slot unconditionally, for the reconnect path, which
// has no caller deadline and must keep exclusion with in-flight publishes.
func (s *publishSlot) acquireUncond() {
	s.slot() <- struct{}{}
}

// release frees the slot for the next waiter.
func (s *publishSlot) release() {
	<-s.slot()
}

// Reconnection delays
const (
	defaultReconnectDelay    = 5 * time.Second
	defaultReconnectMaxDelay = 60 * time.Second
	defaultReInitDelay       = 2 * time.Second
	defaultResendDelay       = 5 * time.Second
	defaultConnectionTimeout = 30 * time.Second
	// defaultMaxPublishAttempts bounds the publish retry loop. 5 rides out a
	// typical reconnect (reconnectDelay 5s + reInitDelay 2s) across a few resend
	// cycles before giving up and returning a classifiable error to the caller.
	defaultMaxPublishAttempts = 5
	// defaultReadyTimeout bounds publishBytes's pre-flight wait for a cold or
	// mid-reconnect client to become ready before the publish attempt begins. 5s
	// covers the common case (broker handshake + channel init) without materially
	// extending a caller's request budget. See issue #655.
	defaultReadyTimeout = 5 * time.Second
	// defaultNackBackoff is a small cancelable pause before retrying a NACKed
	// publish, or a Mandatory one the broker returned as unroutable (e.g. while a
	// binding is still being declared), so either gets a few spaced attempts
	// without busy-spinning, while staying well under a tight request deadline.
	defaultNackBackoff = 100 * time.Millisecond
	// defaultConfirmBufferSize sizes the channel that receives broker publish
	// confirmations. Big enough to absorb a reasonable concurrent-publish burst
	// without backpressuring producers, small enough that a stalled dispatcher
	// surfaces quickly rather than hiding behind a massive in-flight queue.
	defaultConfirmBufferSize = 256
)

// OpenTelemetry constants
const (
	messagingTracerName     = "go-bricks/messaging"
	messagingSystemRabbitMQ = "rabbitmq"
	operationPublish        = "publish"
	contentTypeOctetStream  = "application/octet-stream"
	eventPublishRetry       = "amqp.publish.retry"
	eventPublishExhausted   = "amqp.publish.exhausted"
	// attrMessagingRabbitMQExchange is the exchange attribute both the publish
	// span and the receive span stamp; semconv ships no helper for it.
	attrMessagingRabbitMQExchange = "messaging.rabbitmq.exchange"
)

var (
	// ErrNotConnected is returned by a publish when the client is not connected to the broker.
	ErrNotConnected = errors.New("not connected to AMQP broker")
	// ErrShutdown is returned when a publish is interrupted by client shutdown. The outbox
	// relay treats this (and context.Canceled) as a shutdown abort that must NOT advance an
	// event's retry_count — it is the one publish error the relay branches on.
	ErrShutdown = errors.New("AMQP client is shutting down")
	// ErrPublishRetriesExhausted is returned by publishBytes once the bounded retry loop
	// reaches maxPublishAttempts. It wraps the last attempt's cause (one of ErrPublishNacked,
	// ErrPublishUnroutable, ErrPublishConfirmTimeout, or the raw publish error) so a caller can
	// see WHY it gave up.
	ErrPublishRetriesExhausted = errors.New("amqp: publish retries exhausted")
	// ErrPublishNacked is the cause when the broker negatively acknowledged a publish. A
	// basic.nack on a publish-confirm is a transient broker condition (disk alarm, mirror
	// resync, failover), not a statement that the message is bad. These cause sentinels are
	// informational (logging / direct-publisher branching) — the outbox relay does NOT
	// classify on them (see ADR-033); it retries every publish failure.
	ErrPublishNacked = errors.New("amqp: publish nacked by broker")
	// ErrPublishUnroutable is the cause when the broker returned a Mandatory publish
	// (basic.return) because no queue was bound to receive it, and then acknowledged
	// it. A returned message was never queued, so the retry loop resends it (ADR-122).
	// A publish without Mandatory is never returned: the broker drops it and
	// acknowledges it as a success.
	ErrPublishUnroutable = errors.New("amqp: publish returned by broker as unroutable")
	// ErrPublishConfirmTimeout is the cause when a confirmed publish never received an
	// ACK/NACK within connectionTimeout.
	ErrPublishConfirmTimeout = errors.New("amqp: publish confirmation timed out")

	// errNotConnected / errShutdown alias the exported sentinels so the many existing
	// internal references keep compiling and assert.Equal-style tests keep matching.
	errNotConnected   = ErrNotConnected
	errShutdown       = ErrShutdown
	errAlreadyClosed  = errors.New("AMQP client already closed")
	errNilDeclaration = errors.New("nil messaging declaration")
)

// ClientOption configures an AMQPClientImpl at construction time.
type ClientOption func(*AMQPClientImpl)

// WithConnectionTimeout overrides the per-publish broker confirmation timeout —
// the wait for an ACK/NACK after a confirmed publish (see publishBytes).
// Non-positive values are ignored, leaving the 30s default in place.
func WithConnectionTimeout(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.connectionTimeout = d
		}
	}
}

// WithMaxPublishAttempts bounds the per-publish retry loop: after n failed
// attempts publishBytes returns ErrPublishRetriesExhausted instead of
// retrying forever. Non-positive values are ignored, leaving the default (5).
func WithMaxPublishAttempts(n int) ClientOption {
	return func(c *AMQPClientImpl) {
		if n >= 1 {
			c.maxPublishAttempts = n
		}
	}
}

// WithReadyTimeout bounds each wait a publish makes for a not-ready client: once
// before its first attempt, and once in any attempt that finds the client between
// channels (see acquireReadySlot).
// The wait does not consume a maxPublishAttempts slot. Non-positive values are
// ignored, leaving the 5s default in place.
func WithReadyTimeout(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.readyTimeout = d
		}
	}
}

// WithPublishTimeout sets the aggregate per-publish bound: publishBytes runs the
// readiness pre-flight and the entire retry loop under a derived context deadline
// of d, layered under any tighter caller deadline (the shorter wins). A value
// below maxPublishAttempts x connectionTimeout deliberately lowers the effective
// retry count. Non-positive values are ignored, leaving the publish unbounded —
// the default.
func WithPublishTimeout(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.publishTimeout = d
		}
	}
}

// WithReconnectDelay overrides the base of the full-jitter reconnect backoff:
// each wait is a uniform random sample in [0, min(base*2^attempt, max)). The
// wait after a stable connection closes is U[0, base); the first wait after a
// dial failure or a short-lived connection is up to 2*base. The base is also the
// stability window: a connection up at least this long resets the ladder. It is
// an upper bound, not a minimum spacing between attempts.
// On the client a registry redeclares its topology through, channels climb a
// ladder of their own on the same base and window: one that closes sooner than
// base after it opened is re-opened after a backoff, and one that lived longer
// at once. Every other client re-opens a channel at once.
// Non-positive values are ignored, leaving the 5s default in place.
func WithReconnectDelay(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.reconnectDelay = d
		}
	}
}

// WithReconnectMaxDelay overrides the ceiling of the connection-reconnect backoff.
// It caps every ladder: dial failures, short-lived connections and, on the
// client a registry redeclares its topology through, short-lived channels.
// The consumer re-subscribe loop (registry.go) keeps its own fixed cap.
// Non-positive values are ignored, leaving the 60s default in place.
func WithReconnectMaxDelay(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.reconnectMaxDelay = d
		}
	}
}

// WithReinitDelay overrides the delay after a channel that failed to open. It
// does not apply to a channel that opened and then closed: see WithReconnectDelay.
// Non-positive values are ignored, leaving the 2s default in place.
func WithReinitDelay(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.reInitDelay = d
		}
	}
}

// WithResendDelay overrides the wait between retries after a channel-level
// publish error only; broker NACKs and returns retry on the fixed 100ms
// nackBackoff and confirmation timeouts retry immediately.
// Non-positive values are ignored, leaving the 5s default in place.
func WithResendDelay(d time.Duration) ClientOption {
	return func(c *AMQPClientImpl) {
		if d > 0 {
			c.resendDelay = d
		}
	}
}

// WithAppName sets the application identity the client stamps as the AMQP
// app_id property on every publish (ADR-105). The framework passes app.name
// here; a client built without it publishes with no app_id.
func WithAppName(name string) ClientOption {
	return func(c *AMQPClientImpl) {
		c.appID = name
	}
}

// NewAMQPClient creates a new AMQP client instance.
// It automatically attempts to connect to the broker and handles reconnections.
// Optional Option values (e.g. WithConnectionTimeout) override the defaults.
func NewAMQPClient(brokerURL string, log logger.Logger, opts ...ClientOption) *AMQPClientImpl {
	client := &AMQPClientImpl{
		m:                  &sync.RWMutex{},
		brokerURL:          brokerURL,
		log:                log,
		done:               make(chan bool),
		reconnectDone:      make(chan struct{}),
		reconnectDelay:     defaultReconnectDelay,
		reconnectMaxDelay:  defaultReconnectMaxDelay,
		reInitDelay:        defaultReInitDelay,
		resendDelay:        defaultResendDelay,
		connectionTimeout:  defaultConnectionTimeout,
		readyTimeout:       defaultReadyTimeout,
		maxPublishAttempts: defaultMaxPublishAttempts,
		nackBackoff:        defaultNackBackoff,
	}

	for _, opt := range opts {
		if opt == nil {
			continue
		}
		opt(client)
	}

	// Bind the instruments here, on the caller's goroutine: the reconnect goroutine
	// counts dial failures but must never initialize the meter itself.
	tracking.WarmMeter()

	// Start connection management in background
	go client.handleReconnect()
	return client
}

// IsReady returns true if the client is connected and ready to send/receive messages.
func (c *AMQPClientImpl) IsReady() bool {
	c.m.RLock()
	defer c.m.RUnlock()
	return c.isReady
}

// createPublishSpan creates and configures an OpenTelemetry span for AMQP publish operations.
func createPublishSpan(ctx context.Context, options publishOptions, dataLen int, startTime time.Time) (context.Context, trace.Span) {
	tracer := otel.Tracer(messagingTracerName)
	// Prefer Exchange over RoutingKey for destination since exchange is the primary AMQP entity
	destination := options.Exchange
	if destination == "" {
		destination = options.RoutingKey
	}
	spanName := destination + " " + operationPublish

	ctx, span := tracer.Start(ctx, spanName,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithTimestamp(startTime),
	)

	// Set messaging semantic attributes using semconv helpers where available
	attrs := []attribute.KeyValue{
		attribute.String(tracking.AttrMessagingSystem, messagingSystemRabbitMQ),
		semconv.MessagingOperationName(operationPublish),
		semconv.MessagingDestinationName(destination),
		semconv.MessagingMessageBodySize(dataLen),
	}
	if options.Exchange != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQExchange, options.Exchange))
	}
	if options.RoutingKey != "" {
		attrs = append(attrs, attribute.String(tracking.AttrRabbitMQDestinationRoutingKey, options.RoutingKey))
	}
	span.SetAttributes(attrs...)

	return ctx, span
}

// preparePublishing creates an AMQP publishing message: the properties the framework
// writes on every publish (ADR-105), the headers, the trace context, and the message ids.
func (c *AMQPClientImpl) preparePublishing(ctx context.Context, options publishOptions, data []byte) amqp.Publishing {
	var props publishdoor.MessageProps
	if options.props != nil {
		props = *options.props
	}
	contentType := props.ContentType
	if contentType == "" {
		contentType = contentTypeOctetStream
	}
	publishing := amqp.Publishing{
		// Persistent on every publish: a transient business message is lost on
		// a broker restart, which the standard (NKH1 §6.2) does not allow and
		// no caller could previously ask for (ADR-105).
		DeliveryMode: amqp.Persistent,
		ContentType:  contentType,
		AppId:        c.appID,
		Timestamp:    time.Now(),
		Type:         props.EventType,
		MessageId:    props.MessageID,
		Body:         data,
		Headers:      amqp.Table{},
	}

	if options.Headers != nil {
		maps.Copy(publishing.Headers, options.Headers)
	}

	// Inject trace headers using centralized trace package
	accessor := amqpHeaderAccessor{headers: publishing.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	// AMQP-specific: populate CorrelationId and MessageId.
	//
	// CorrelationId reads the id back out of the header the injection just wrote
	// rather than deriving a second one, which disagreed with it (#1066).
	// InjectIntoHeaders only writes an id ValidateRequestID accepts; the check is a
	// cheap backstop, because amqp091 answers a CorrelationId over 255 bytes by
	// shutting down the Connection every publisher in the process shares (ADR-070).
	requestID, _ := accessor.Get(gobrickstrace.HeaderXRequestID).(string)
	if gobrickstrace.ValidateRequestID(requestID) != "" {
		publishing.CorrelationId = requestID
	}
	if publishing.MessageId == "" {
		publishing.MessageId = uuid.New().String()
	}

	return publishing
}

// publishPrologue does everything that happens once per publish CALL, ahead of
// the retry loop: refuse an unwritable destination, open the span, and wait out
// a cold client. It returns the span for the caller to end and the instant the
// broker attempt actually begins.
//
// The destination check comes before ANYTHING else, and covers the properties
// on the content-header frame as well as the destination itself
// (validatePublishOptions). A field the frame cannot
// carry is unwritable whatever the broker's state, so retrying it only re-tears
// the connection every publisher shares, and the value must not reach the span
// attribute or the publish metrics on its way out (#1123).
//
// The pre-flight gives a cold or mid-reconnect client a bounded, context-aware
// window to become ready BEFORE the retry loop. That wait does NOT consume a
// maxPublishAttempts slot — a cold client failing fast on the very first publish
// (before handleReconnect's async connect finishes) was the root cause of #655.
// A zero/negative readyTimeout disables it, reproducing the pre-#655 behavior
// byte-for-byte.
//
// publishStart marks the beginning of the broker attempt, AFTER that wait
// resolved. The retry loop feeds this — not startTime — into publish-latency
// metrics and logging: startTime→publishStart can be several seconds on a
// cold-start wait, and folding that into "broker latency" would make one
// successful publish look like a multi-second broker hiccup. The SPAN keeps
// startTime, because its duration is meant to cover the full call, wait
// included.
func (c *AMQPClientImpl) publishPrologue(
	ctx context.Context, options publishOptions, dataLen int,
) (spanCtx context.Context, span trace.Span, publishStart time.Time, err error) {
	if err := validatePublishOptions(c.appID, options); err != nil {
		return ctx, nil, time.Time{}, err
	}

	startTime := time.Now()
	ctx, span = createPublishSpan(ctx, options, dataLen, startTime)

	if c.readyTimeout > 0 {
		if err := c.awaitReadyToPublish(ctx, options, startTime, span, c.readyTimeout, nil); err != nil {
			span.End()
			return ctx, nil, time.Time{}, err
		}
	}

	return ctx, span, time.Now(), nil
}

// publishSlotted runs the slot-guarded publish handshake for one attempt of
// publishBytes's retry loop: acquire publishSerial, snapshot readiness/channel/
// generation, register the pending confirmation, and hand the publishing to the
// broker. Split out of publishBytes to keep its cyclomatic complexity within
// budget (gocyclo).
//
// The two error results are deliberately distinct. termErr is terminal: the
// caller must return it unchanged (a bounded-wait abort routed through
// publishAbort, or the errNotConnected of a client that stayed not ready).
// publishErr is the raw PublishWithContext failure the caller retries on — the pending
// registration is still live on that path, and the caller drops it.
func (c *AMQPClientImpl) publishSlotted(
	ctx context.Context,
	options publishOptions,
	publishing *amqp.Publishing,
	publishStart time.Time,
	span trace.Span,
	lastCause error,
) (confirmCh chan publishConfirm, key confirmKey, publishErr, termErr error) {
	// The slot guards the full critical section: readiness check,
	// channel snapshot, generation snapshot, GetNextPublishSeqNo,
	// trackPending, and PublishWithContext. Holding it across
	// all of these means:
	//   1. The channel and generation are mutually consistent — a
	//      changeChannel() rotation cannot interleave between our
	//      channel capture and our generation capture.
	//   2. amqp091's separately-locked GetNextPublishSeqNo and
	//      PublishWithContext become atomic from the publisher's POV,
	//      so concurrent publishers cannot collide on the same tag.
	// The per-publish confirm wait (in publishBytes, after this returns)
	// stays concurrent. Acquiring the slot is bounded by ctx, so a publisher
	// queued behind a stalled write aborts on its own deadline like every
	// other wait here.
	channel, gen, err := c.acquireReadySlot(ctx, options, publishStart, span, lastCause)
	if err != nil {
		return nil, confirmKey{}, nil, err
	}
	expectedTag := channel.GetNextPublishSeqNo()
	key = confirmKey{generation: gen, tag: expectedTag}
	confirmCh = make(chan publishConfirm, 1)
	pending := &pendingPublish{confirm: confirmCh}
	if options.Mandatory {
		pending.messageID = publishing.MessageId
	}
	c.trackPending(key, pending)
	publishErr = channel.PublishWithContext(
		ctx,
		options.Exchange,
		options.RoutingKey,
		options.Mandatory,
		options.Immediate,
		*publishing,
	)
	c.publishSerial.release()

	return confirmCh, key, publishErr, nil
}

// acquireReadySlot takes publishSerial on a ready client and returns the channel
// and generation to publish on, with the slot HELD. On an error, which is
// terminal, the slot is free.
//
// The client can lose its channel after publishPrologue's wait: between two
// attempts, or just before the first. One attempt then waits for the next
// channel up to readyTimeout in total, however often the client flaps, and
// without the slot, which changeChannel needs to install that channel. Like a
// retry's backoff, this wait counts toward publish latency.
func (c *AMQPClientImpl) acquireReadySlot(
	ctx context.Context, options publishOptions, publishStart time.Time, span trace.Span, lastCause error,
) (amqpChannel, uint64, error) {
	var giveUpAt time.Time
	for {
		if err := c.publishSerial.acquire(ctx, c.done); err != nil {
			return nil, 0, c.publishAbort(ctx, options, publishStart, span, err, lastCause)
		}
		c.m.RLock()
		isReady := c.isReady
		channel := c.channel
		gen := c.generation
		c.m.RUnlock()
		if isReady {
			return channel, gen, nil
		}
		c.publishSerial.release()

		if giveUpAt.IsZero() {
			giveUpAt = time.Now().Add(c.readyTimeout)
		}
		if err := c.awaitReadyToPublish(ctx, options, publishStart, span, time.Until(giveUpAt), lastCause); err != nil {
			return nil, 0, err
		}
		// The wait spent deadline the loop's guard had counted on.
		if err := c.publishAttemptGuard(ctx, options, publishStart, span, lastCause); err != nil {
			return nil, 0, err
		}
	}
}

// publishBytes publishes data to the exchange and routing key in options — the
// framework's byte door (bytePublisher). It is unexported by design (ADR-096):
// a module publishes through Publisher[T].Publish, which asserts this door on
// the client it is handed; the outbox relay reaches it through
// internal/publishdoor. The bounded retry loop (ADR-033) lives here.
func (c *AMQPClientImpl) publishBytes(ctx context.Context, options publishOptions, data []byte) error {
	// The aggregate bound (messaging.publishtimeout) is derived BEFORE the
	// prologue, not around the retry loop alone: its startup floor is
	// readytimeout + connectiontimeout, so the budget it names covers the
	// readiness pre-flight the prologue performs plus one confirmation wait.
	// Deriving it here also keeps one context for the whole call — the publish
	// span is created from the bounded ctx inside the prologue, so the span's
	// context and the loop's context are the same lineage. WithTimeout already
	// yields min(caller deadline, bound); a non-positive publishTimeout leaves
	// the caller's context untouched (unbounded, the pre-key behavior).
	//
	// What the bound does NOT cover: an in-flight write. amqp091-go's
	// PublishWithContext checks the context once before starting and then calls
	// the blocking Publish (channel.go), so a broker that stops reading holds
	// this publish until the write returns. Waiting for publishSerial below IS
	// bounded — a publisher queued on the slot leaves on its own deadline — but
	// the in-flight write of the publisher holding it is not. The deadline
	// is observed at the next cancellation point, which is why it bounds the
	// waiting (readiness pre-flight, confirmation waits, retry arming) rather
	// than every syscall.
	if c.publishTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.publishTimeout)
		defer cancel()
	}

	ctx, span, publishStart, err := c.publishPrologue(ctx, options, len(data))
	if err != nil {
		return err
	}
	defer span.End()

	// One logical publish carries one identity: the message and correlation ids
	// are minted here, ABOVE the retry loop, and every attempt re-sends the same
	// prepared frame. Preparing per attempt handed the broker a different
	// message_id on each retry, so a retried publish was unrecognizable as the
	// same one on the wire and in the delivery-identity log fallback (#1546).
	// Every attempt therefore also shares one Headers map; amqp091 only
	// serializes it, and nothing below this line writes to it.
	publishing := c.preparePublishing(ctx, options, data)

	retryCount := 0
	// lastCause records why the most recent attempt failed (the raw publish error,
	// ErrPublishNacked, ErrPublishUnroutable, or ErrPublishConfirmTimeout). It is
	// wrapped into the terminal error on every exit path so a deadline/cancel that
	// fires mid-retry still reports what was going wrong — for the caller's logging
	// and for direct publishers that branch on the cause.
	var lastCause error
	for {
		if err := c.publishAttemptGuard(ctx, options, publishStart, span, lastCause); err != nil {
			return err
		}

		arm, termErr := c.publishAttempt(ctx, options, &publishing, publishStart, span, lastCause)
		if termErr != nil {
			return termErr
		}
		if arm == nil {
			return nil
		}

		retryCount++
		lastCause = arm.cause
		if termErr := c.publishRetryEpilogue(ctx, options, publishStart, span, retryCount, arm); termErr != nil {
			return termErr
		}
	}
}

// retryArm describes one failed publish attempt: the cause the next attempt
// carries as lastCause, how the failure is named on each sink, and how long to
// wait before retrying. The metric and span vocabularies are independent by
// design — neither string is derived from the other.
type retryArm struct {
	cause        error          // ErrPublishNacked, ErrPublishUnroutable, ErrPublishConfirmTimeout, or the raw publish error
	logCause     error          // publish-error arm only: logged, and rendered by TYPE on the span (ADR-083)
	deliveryTag  *uint64        // NACK and returned arms only
	returned     *publishReturn // returned arm only: logged, never on the span
	logMsg       string
	metricReason string // publish_error | nack | returned | timeout
	spanReason   string // publish error | message not acknowledged | message returned | confirmation timeout
	backoff      time.Duration
}

// armPublishFailure returns the retry arm for a publish that never reached the
// broker, or nil when there was no such failure. It is pure: the caller drops
// the pending registration, beside the other two cleanups on this path.
func (c *AMQPClientImpl) armPublishFailure(err error) *retryArm {
	if err == nil {
		return nil
	}
	return &retryArm{
		cause:        err,
		logCause:     err,
		logMsg:       "Publish failed, retrying...",
		metricReason: "publish_error",
		spanReason:   "publish error",
		backoff:      c.resendDelay,
	}
}

// armConfirmation returns the retry arm for a NACK, or for an ACK the broker
// sent after returning the publish, or nil for a publish the broker accepted.
func (c *AMQPClientImpl) armConfirmation(confirm *publishConfirm) *retryArm {
	tag := confirm.DeliveryTag
	if confirm.Ack {
		if confirm.returned == nil {
			return nil
		}
		return &retryArm{
			cause:        ErrPublishUnroutable,
			deliveryTag:  &tag,
			returned:     confirm.returned,
			logMsg:       "Message returned by broker as unroutable, retrying...",
			metricReason: "returned",
			spanReason:   "message returned",
			backoff:      c.nackBackoff,
		}
	}
	return &retryArm{
		cause:        ErrPublishNacked,
		deliveryTag:  &tag,
		logMsg:       "Message publish not acknowledged, retrying...",
		metricReason: "nack",
		spanReason:   "message not acknowledged",
		backoff:      c.nackBackoff,
	}
}

// publishAttempt sends one already-prepared publish, then waits for its
// confirmation. It returns (nil, nil) once the broker ACKs a publish it did not
// return, the failed attempt's retryArm when the loop should retry, or a
// terminal error the caller must return.
func (c *AMQPClientImpl) publishAttempt(
	ctx context.Context, options publishOptions, publishing *amqp.Publishing, publishStart time.Time, span trace.Span, lastCause error,
) (*retryArm, error) {
	messageID := publishing.MessageId
	correlationID := publishing.CorrelationId

	confirmCh, key, err, termErr := c.publishSlotted(ctx, options, publishing, publishStart, span, lastCause)
	if termErr != nil {
		return nil, termErr
	}

	if arm := c.armPublishFailure(err); arm != nil {
		// Publish never made it to the broker — drop our pending registration.
		// (A stray broker confirmation for this tag, if it somehow arrives later,
		// will be silently dropped by the dispatcher's unmatched-tag handling.)
		c.untrackPending(key)
		return arm, nil
	}

	// Wait for confirmation on OUR per-publish channel — the dispatcher
	// goroutine routes only the confirmation whose (generation, DeliveryTag)
	// matches our key here.
	select {
	case <-ctx.Done():
		// Cleanup so the dispatcher doesn't hold a stale chan reference.
		c.untrackPending(key)
		return nil, c.publishAbort(ctx, options, publishStart, span, ctx.Err(), lastCause)
	case <-c.done:
		c.untrackPending(key)
		return nil, c.publishAbort(ctx, options, publishStart, span, errShutdown, lastCause)
	case confirm := <-confirmCh:
		arm := c.armConfirmation(&confirm)
		if arm == nil {
			// Track elapsed time and increment AMQP counter in context for request tracking.
			// publishStart (not startTime) excludes the pre-flight readiness wait so a
			// cold-start publish doesn't misreport that wait as broker latency.
			elapsed := time.Since(publishStart)
			logger.IncrementAMQPCounter(ctx)
			logger.AddAMQPElapsed(ctx, elapsed.Nanoseconds())

			// Record AMQP publish metrics
			tracking.RecordAMQPPublishMetrics(ctx, options.Exchange, options.RoutingKey, elapsed, nil)

			c.log.Debug().
				Str("exchange", options.Exchange).
				Str("routing_key", options.RoutingKey).
				Uint64("delivery_tag", confirm.DeliveryTag).
				Msg("Message published successfully")

			// Add message IDs to span for cross-system correlation
			span.SetAttributes(
				semconv.MessagingMessageID(messageID),
				semconv.MessagingMessageConversationID(correlationID),
			)
			span.SetStatus(codes.Ok, "")
			return nil, nil
		}
		return arm, nil
	case <-time.After(c.connectionTimeout):
		// Drop this attempt's waiter from pendingPublishes before retrying.
		// Unlike the NACK path (where the dispatcher already consumed the
		// entry via LoadAndDelete before forwarding the confirmation), the
		// timeout path bails BEFORE any confirmation arrives, so the entry
		// is still registered. Without this delete every timeout leaks one
		// pendingPublishes entry until the channel is torn down, and a
		// silently-stuck broker can grow the map unboundedly.
		c.untrackPending(key)
		return &retryArm{
			cause:        ErrPublishConfirmTimeout,
			logMsg:       "Publish confirmation timeout, retrying...",
			metricReason: "timeout",
			spanReason:   "confirmation timeout",
			// No extra backoff — this path already waited connectionTimeout; just
			// the attempt ceiling applies before retrying.
			backoff: 0,
		}, nil
	}
}

// awaitReadyToPublish runs waitForReady for a publish and translates the outcome
// into the same terminal-error shape as every other exit path: an expired wait is
// logged and returns errNotConnected, a ctx cancel or shutdown is routed through
// publishAbort. Both carry lastCause, which is nil until an attempt has failed.
func (c *AMQPClientImpl) awaitReadyToPublish(
	ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, timeout time.Duration, lastCause error,
) error {
	err := c.waitForReady(ctx, timeout)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errNotConnected) {
		return c.publishAbort(ctx, options, startTime, span, err, lastCause)
	}
	event := c.log.Warn()
	if lastCause != nil {
		event = event.Err(lastCause)
	}
	event.
		Str("exchange", options.Exchange).
		Str("routing_key", options.RoutingKey).
		Dur("ready_timeout", c.readyTimeout).
		Msg("AMQP client not ready, message not published")
	observability.RecordErrorByType(span, errNotConnected)
	return wrapCause(errNotConnected, lastCause)
}

// readyWaitOutcome reports why pollUntilReady's bounded wait ended. Callers
// translate it into their own error shape — pollUntilReady itself is
// error-shape-agnostic so it can serve both waitForReady (which distinguishes
// timeout/cancel/shutdown into three different errors) and
// Registry.DeclareInfrastructure (which has no shutdown channel at all).
type readyWaitOutcome int

const (
	readyWaitBecameReady readyWaitOutcome = iota
	readyWaitTimedOut
	readyWaitCanceled
	readyWaitDone
)

// pollUntilReady runs the shared timer+ticker+select poll loop behind both
// AMQPClientImpl.waitForReady and Registry.DeclareInfrastructure's readiness
// wait. It does NOT perform an immediate pre-check of isReady() before
// starting the ticker — callers that want to skip the wait entirely when
// already ready must do that check themselves first (waitForReady does;
// DeclareInfrastructure historically does not, so it always waits for at
// least one interval tick before its first readiness check — preserved here
// to keep that call site's observable behavior unchanged).
//
// done is optional: passing nil is safe because a nil channel is never
// selectable (that case simply never fires), which is what
// DeclareInfrastructure needs since it has no shutdown channel to watch.
// onTick, also optional, runs once per failed poll (i.e. every interval tick
// where isReady() is still false) — DeclareInfrastructure uses it to preserve
// its per-tick Debug log; waitForReady passes nil since it never logged per-tick.
func pollUntilReady(ctx context.Context, timeout, interval time.Duration, isReady func() bool, done <-chan bool, onTick func()) readyWaitOutcome {
	t := time.NewTimer(timeout)
	defer t.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return readyWaitCanceled
		case <-done:
			return readyWaitDone
		case <-t.C:
			return readyWaitTimedOut
		case <-ticker.C:
			if isReady() {
				return readyWaitBecameReady
			}
			if onTick != nil {
				onTick()
			}
		}
	}
}

// waitForReady blocks until the client becomes ready. It returns errNotConnected
// once timeout elapses, at once for a non-positive one, and ctx.Err() or
// errShutdown on cancellation or shutdown.
//
// Reuses the same readinessCheckInterval poll cadence (via pollUntilReady) as
// Registry.DeclareInfrastructure so both "wait for ready" call sites share one
// mental model.
func (c *AMQPClientImpl) waitForReady(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		return errNotConnected
	}
	if c.IsReady() {
		return nil
	}

	switch pollUntilReady(ctx, timeout, readinessCheckInterval, c.IsReady, c.done, nil) {
	case readyWaitBecameReady:
		return nil
	case readyWaitCanceled:
		return ctx.Err()
	case readyWaitDone:
		return errShutdown
	default: // readyWaitTimedOut
		return errNotConnected
	}
}

// confirmationWaitUnreachable reports whether ctx's remaining deadline is
// strictly shorter than one confirmation wait. A context with no deadline
// never is. A non-positive wait (struct-literal test clients that never set
// connectionTimeout) never trips the check — there is no confirmation wait
// to miss.
func confirmationWaitUnreachable(ctx context.Context, confirmationWait time.Duration) bool {
	if confirmationWait <= 0 {
		return false
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return false
	}
	return time.Until(deadline) < confirmationWait
}

// publishAttemptGuard is the top-of-loop check before arming an attempt:
// already canceled or shut down, or — after a confirmation timeout — a
// remaining deadline too short to finish another confirmation wait. The
// latter returns context.DeadlineExceeded as the primary error — the same
// errors.Is surface as a mid-wait expiry — wrapped with lastCause.
// Early-stop changes timing, not error identity.
func (c *AMQPClientImpl) publishAttemptGuard(
	ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, lastCause error,
) error {
	select {
	case <-ctx.Done():
		return c.publishAbort(ctx, options, startTime, span, ctx.Err(), lastCause)
	case <-c.done:
		return c.publishAbort(ctx, options, startTime, span, errShutdown, lastCause)
	default:
	}
	// Skip only after a confirmation timeout: that attempt already burned a
	// full connectionTimeout, so remaining < wait cannot finish another one.
	// A NACK or publish error returns quickly — the next attempt can still
	// ACK inside the leftover budget (HTTP handlers inherit
	// server.timeout.middleware, 5s, below the 30s default).
	if errors.Is(lastCause, ErrPublishConfirmTimeout) && confirmationWaitUnreachable(ctx, c.connectionTimeout) {
		return c.publishAbort(ctx, options, startTime, span, context.DeadlineExceeded, lastCause)
	}
	return nil
}

// publishRetryEpilogue is the shared tail of every failed-attempt branch, and of
// an ACK that followed a return, which armConfirmation turns into the returned
// arm. It applies the attempt ceiling first: the last attempt is not retried, so
// it logs one terminal WARN and adds one amqp.publish.exhausted span event with
// that attempt's details, and returns ErrPublishRetriesExhausted without touching
// the retry sinks. Otherwise it records the arm on all three retry sinks (WARN
// log, retry metric, amqp.publish.retry span event) and, if the arm carries a
// backoff, runs a cancelable wait that still honors ctx cancel / client shutdown.
// It returns a non-nil error the caller must RETURN from publishBytes, or nil to
// CONTINUE the retry loop.
func (c *AMQPClientImpl) publishRetryEpilogue(
	ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, retryCount int, arm *retryArm,
) error {
	if c.maxPublishAttempts > 0 && retryCount >= c.maxPublishAttempts {
		c.logExhausted(options, arm, retryCount)
		// The terminal status records only the exhaustion wrapper's type; this
		// event keeps the last attempt's typed cause on the trace.
		span.AddEvent(eventPublishExhausted, trace.WithAttributes(
			append(attemptSpanAttributes(arm), attribute.Int("attempts", retryCount))...))
		return c.publishExhausted(ctx, options, startTime, span, retryCount, arm.cause)
	}

	c.logRetry(options, arm, retryCount)

	tracking.RecordPublishRetry(ctx, options.Exchange, options.RoutingKey, arm.metricReason)

	span.AddEvent(eventPublishRetry, trace.WithAttributes(
		append(attemptSpanAttributes(arm), attribute.Int("retry_count", retryCount))...))

	if arm.backoff <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return c.publishAbort(ctx, options, startTime, span, ctx.Err(), arm.cause)
	case <-c.done:
		return c.publishAbort(ctx, options, startTime, span, errShutdown, arm.cause)
	case <-time.After(arm.backoff):
		return nil
	}
}

// attemptSpanAttributes are a failed attempt's span-event attributes: its reason,
// its cause's type and its delivery tag.
func attemptSpanAttributes(arm *retryArm) []attribute.KeyValue {
	// SECURITY: the event's attributes are an off-platform sink, and a broker
	// error's Reason is server-authored — type only, like every other span sink
	// (ADR-083). The WARN keeps the message.
	attrs := []attribute.KeyValue{attribute.String("reason", arm.spanReason)}
	if arm.logCause != nil {
		attrs = append(attrs, attribute.String("error.type", fmt.Sprintf("%T", arm.logCause)))
	}
	if arm.deliveryTag != nil {
		// #nosec G115 -- delivery tags are sequential and never overflow int in practice
		attrs = append(attrs, attribute.Int(tracking.AttrRabbitMQMessageDeliveryTag, int(*arm.deliveryTag)))
	}
	return attrs
}

// logRetry writes the WARN every retried attempt emits.
func (c *AMQPClientImpl) logRetry(options publishOptions, arm *retryArm, retryCount int) {
	event := c.log.Warn()
	if arm.logCause != nil {
		event = event.Err(arm.logCause)
	}
	withAttempt(event, options, arm).Int("retry_count", retryCount).Msg(arm.logMsg)
}

// logExhausted writes the WARN for the attempt that exhausts the attempt limit,
// which logRetry never sees: its cause, and the details logRetry would have logged.
func (c *AMQPClientImpl) logExhausted(options publishOptions, arm *retryArm, attempts int) {
	withAttempt(c.log.Warn().Err(arm.cause), options, arm).
		Int("attempts", attempts).
		Msg("Publish failed after its last attempt, giving up")
}

// withAttempt adds a failed attempt's delivery tag and, for a returned publish, the
// broker's reply and the publish's address; its body never reaches the line.
func withAttempt(event logger.LogEvent, options publishOptions, arm *retryArm) logger.LogEvent {
	if arm.deliveryTag != nil {
		event = event.Uint64("delivery_tag", *arm.deliveryTag)
	}
	if ret := arm.returned; ret != nil {
		event = withBrokerReply(event, int(ret.replyCode), ret.replyText).
			Str("exchange", options.Exchange).
			Str("routing_key", options.RoutingKey).
			Str("message_id", ret.messageID)
	}
	return event
}

// recordPublishFailure stamps the shared terminal metrics/span state for a publish that is
// ending in failure and returns err unchanged, so the terminal helpers only differ in how
// they build err.
func (c *AMQPClientImpl) recordPublishFailure(ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, err error) error {
	tracking.RecordAMQPPublishMetrics(ctx, options.Exchange, options.RoutingKey, time.Since(startTime), err)
	// SECURITY: type only on both span sinks; the log line keeps the message
	// (ADR-083).
	observability.RecordErrorByType(span, err)
	return err
}

// wrapCause attaches the last retry cause to a terminal error (context cancel, deadline, or
// shutdown). errors.Is on the result matches BOTH the primary error and the cause, so a deadline
// that fires after a NACK still reports ErrPublishNacked — useful for a caller's logging and for
// direct publishers that branch on the cause. (The outbox relay does NOT branch on it: see
// ADR-033 — it treats every publish failure as connectivity.)
func wrapCause(primary, lastCause error) error {
	if lastCause == nil {
		return primary
	}
	return fmt.Errorf("%w; last attempt: %w", primary, lastCause)
}

// publishAbort records terminal state for a publish ending without success (cancel, deadline,
// or shutdown) and returns the primary error wrapped with the last retry cause.
func (c *AMQPClientImpl) publishAbort(ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, primary, lastCause error) error {
	return c.recordPublishFailure(ctx, options, startTime, span, wrapCause(primary, lastCause))
}

// publishExhausted is the terminal return once the bounded retry loop reaches maxPublishAttempts.
// The returned error wraps ErrPublishRetriesExhausted around the last attempt's cause (publish
// error, ErrPublishNacked, ErrPublishUnroutable, or ErrPublishConfirmTimeout) so the caller can
// see why it gave up.
func (c *AMQPClientImpl) publishExhausted(ctx context.Context, options publishOptions, startTime time.Time, span trace.Span, attempts int, cause error) error {
	err := fmt.Errorf("%w after %d attempts: %w", ErrPublishRetriesExhausted, attempts, cause)
	return c.recordPublishFailure(ctx, options, startTime, span, err)
}

// ConsumeFromQueue consumes messages from a queue with specific options.
func (c *AMQPClientImpl) ConsumeFromQueue(_ context.Context, options ConsumeOptions) (<-chan amqp.Delivery, error) {
	channel, err := c.readyChannel()
	if err != nil {
		return nil, err
	}

	// Set QoS for fair dispatch with configurable prefetch (v0.17+)
	prefetchCount := options.PrefetchCount
	if prefetchCount <= 0 {
		prefetchCount = 1 // Backward compatible default
	}
	if err := channel.Qos(prefetchCount, 0, false); err != nil {
		return nil, err
	}

	return channel.Consume(
		options.Queue,
		options.Consumer,
		options.AutoAck,
		options.Exclusive,
		options.NoLocal,
		options.NoWait,
		toTable(options.Args),
	)
}

// toTable converts declaration args to an amqp table; empty means no table.
func toTable(args map[string]any) amqp.Table {
	if len(args) == 0 {
		return nil
	}
	return amqp.Table(args)
}

// readyChannel returns the current channel under RLock, or errNotConnected
// when the client is not ready. Callers must not retain the channel across
// reconnects.
func (c *AMQPClientImpl) readyChannel() (amqpChannel, error) {
	c.m.RLock()
	defer c.m.RUnlock()
	if !c.isReady {
		return nil, errNotConnected
	}
	return c.channel, nil
}

// channelGeneration reports the current channel incarnation and whether the
// client is ready to use it, read together under c.m. The registry keys its
// reconnect redeclare pass on it through a type assertion.
func (c *AMQPClientImpl) channelGeneration() (generation uint64, ready bool) {
	c.m.RLock()
	defer c.m.RUnlock()
	return c.generation, c.isReady
}

// channelReadyNotify hands back the broadcast closed the next time the client
// becomes ready on a fresh channel, and reports whether the client is still
// open. A closed client returns (nil, false), which is how an observer learns to
// stop instead of parking on a channel nothing will close again.
//
// The broadcast is edge-triggered and remembers nothing: a wake that fires while
// nobody holds a channel is lost. Take the channel BEFORE acting on the
// generation and park on it afterwards, so a rotation during that work closes
// the channel already in hand instead of being missed.
func (c *AMQPClientImpl) channelReadyNotify() (ready <-chan struct{}, open bool) {
	c.m.Lock()
	defer c.m.Unlock()
	if c.closed {
		return nil, false
	}
	if c.chanReady == nil {
		c.chanReady = make(chan struct{})
	}
	return c.chanReady, true
}

// markRedeclares records that a registry redeclares its topology through this
// client. The mark is never cleared: a registry that stops can be re-armed on
// the same client.
func (c *AMQPClientImpl) markRedeclares() {
	c.redeclares.Store(true)
}

// markReady flips the client to ready on the channel changeChannel just
// installed and announces it. Don't flip back to ready if Close already ran: a
// concurrent Close sets closed under c.m, and a closed client must stay
// not-ready. The announcement belongs here and not in changeChannel: there the
// generation has rotated but the client is not ready on it yet, so an observer
// woken that early would find nothing to declare on.
func (c *AMQPClientImpl) markReady() {
	c.m.Lock()
	defer c.m.Unlock()
	if c.closed {
		return
	}
	c.isReady = true
	c.wakeChannelReady()
}

// wakeChannelReady closes the current broadcast and drops it, so the next asker
// gets a fresh one. Callers hold c.m.
func (c *AMQPClientImpl) wakeChannelReady() {
	if c.chanReady != nil {
		close(c.chanReady)
		c.chanReady = nil
	}
}

// DeclareQueue declares a queue from the given declaration.
// ctx is honored as a pre-flight check: amqp091 declare/bind operations are not
// context-aware on the wire, so a canceled context fails fast before the call.
func (c *AMQPClientImpl) DeclareQueue(ctx context.Context, queue *QueueDeclaration) error {
	if queue == nil {
		return errNilDeclaration
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	channel, err := c.readyChannel()
	if err != nil {
		return err
	}

	_, err = channel.QueueDeclare(queue.Name, queue.Durable, queue.AutoDelete, queue.Exclusive, queue.NoWait, toTable(queue.Args))
	return err
}

// DeclareExchange declares an exchange from the given declaration (ctx: pre-flight check, see DeclareQueue).
// A declaration marked Passive is an EXTERNAL exchange and is VERIFIED rather
// than created (ADR-119).
func (c *AMQPClientImpl) DeclareExchange(ctx context.Context, exchange *ExchangeDeclaration) error {
	if exchange == nil {
		return errNilDeclaration
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	channel, err := c.readyChannel()
	if err != nil {
		return err
	}

	declare := channel.ExchangeDeclare
	if exchange.Passive {
		declare = channel.ExchangeDeclarePassive
	}

	return declare(exchange.Name, exchange.Type, exchange.Durable, exchange.AutoDelete, exchange.Internal, exchange.NoWait, toTable(exchange.Args))
}

// BindQueue binds a queue to an exchange from the given declaration (ctx: pre-flight check, see DeclareQueue).
func (c *AMQPClientImpl) BindQueue(ctx context.Context, binding *BindingDeclaration) error {
	if binding == nil {
		return errNilDeclaration
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	channel, err := c.readyChannel()
	if err != nil {
		return err
	}

	return channel.QueueBind(binding.Queue, binding.RoutingKey, binding.Exchange, binding.NoWait, toTable(binding.Args))
}

// isClosed reports whether Close has begun. Close closes c.done under c.m, so
// a true answer here is final; a nil done (hand-built test client) reads open.
func (c *AMQPClientImpl) isClosed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Close gracefully shuts down the AMQP client.
func (c *AMQPClientImpl) Close() error {
	c.m.Lock()

	// Idempotency is keyed on closed, NOT isReady: a client whose initial
	// connect never succeeded is still running a reconnection goroutine that
	// Close must stop, even though it never became ready.
	if c.closed {
		c.m.Unlock()
		return errAlreadyClosed
	}
	c.closed = true

	close(c.done)
	c.isReady = false
	c.wakeChannelReady()

	var err error
	if c.channel != nil {
		if closeErr := c.channel.Close(); closeErr != nil {
			err = closeErr
		}
		tracking.RecordChannelEvent("close", nil)
	}
	if c.connection != nil {
		if closeErr := c.connection.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		tracking.RecordConnectionEvent("close", nil)
	}

	c.m.Unlock()

	// Close stays non-blocking: it signals the reconnection goroutine to stop
	// (via close(c.done)) but does not wait for it. Waiting here would let an
	// in-flight, uncancellable dial stall callers — and Close runs on the
	// shutdown, LRU-eviction, and idle-cleanup paths, so a blocking Close could
	// wedge the publish path. The goroutine exits on its own at its next
	// select; reconnectDone lets tests confirm that exit.
	c.log.Info().Msg("AMQP client closed")
	return err
}

// handleReconnect manages connection lifecycle and reconnection logic.
func (c *AMQPClientImpl) handleReconnect() {
	// Signal that this goroutine has fully exited (tests wait on reconnectDone
	// to confirm teardown; Close itself does not block on it). Guarded because
	// manually-constructed test clients may run handleReconnect without a
	// reconnectDone channel.
	if c.reconnectDone != nil {
		defer close(c.reconnectDone)
	}

	attempt := 0
	for {
		// Stop before starting another connect attempt once Close has fired, so
		// no connect/changeConnection runs while/after Close is tearing down.
		select {
		case <-c.done:
			return
		default:
		}

		c.m.Lock()
		c.isReady = false
		c.m.Unlock()

		c.log.Info().Str("broker_url", credurl.RedactForLog(c.brokerURL)).Msg("Attempting to connect to AMQP broker")

		var waited bool
		conn, err := c.connect()
		if err != nil {
			if attempt, waited = c.waitAfterDialFailure(attempt, err); !waited {
				return
			}
			continue
		}

		connectedAt := time.Now()
		if c.handleReInit(conn) {
			break
		}
		if attempt, waited = c.waitBeforeRedial(attempt, time.Since(connectedAt)); !waited {
			return
		}
	}
}

// waitAfterDialFailure climbs the dial-failure ladder and waits out its
// backoff. It returns the attempt the wait used, and false when Close has
// begun or ended the wait.
func (c *AMQPClientImpl) waitAfterDialFailure(attempt int, err error) (next int, waited bool) {
	if c.isClosed() {
		c.log.Debug().Err(err).Msg("AMQP connect ended after client close")
		return attempt, false
	}
	attempt++
	delay := computeBackoff(c.reconnectDelay, c.reconnectMaxDelay, attempt)
	c.log.Error().Err(err).
		Dur("backoff", delay).
		Int("attempt", attempt).
		Msg("Failed to connect to AMQP broker, retrying with exponential backoff")
	return attempt, c.waitUnlessClosed(delay)
}

// waitBeforeRedial paces the redial after a connection close. A connection
// that stayed up at least the reconnect base is stable: the ladder resets and
// the wait is U[0, base). A shorter one climbs the ladder toward the cap. It
// returns the attempt the wait used, and false when Close has begun or ended
// the wait.
func (c *AMQPClientImpl) waitBeforeRedial(attempt int, uptime time.Duration) (next int, waited bool) {
	// handleReInit's select can take a close notification over done, so a
	// Close that has begun must not start a wait.
	if c.isClosed() {
		return attempt, false
	}
	event := c.log.Info
	if uptime >= effectiveReconnectBase(c.reconnectDelay) {
		attempt = 0
	} else {
		attempt++
		event = c.log.Warn
	}
	delay := computeBackoff(c.reconnectDelay, c.reconnectMaxDelay, attempt)

	// Not ready for the whole wait: /ready reads it, and a publish waits in
	// waitForReady instead of taking the dead channel.
	c.m.Lock()
	c.isReady = false
	c.m.Unlock()

	event().Dur("uptime", uptime).
		Int("attempt", attempt).
		Dur("backoff", delay).
		Msg("AMQP connection closed, waiting before redial")
	return attempt, c.waitUnlessClosed(delay)
}

// waitUnlessClosed waits d and reports true, or returns false as soon as Close
// begins.
func (c *AMQPClientImpl) waitUnlessClosed(d time.Duration) bool {
	select {
	case <-c.done:
		return false
	case <-time.After(d):
		return true
	}
}

// effectiveReconnectBase is the reconnect backoff base with its default
// applied. It is also the stability window of waitBeforeRedial and of
// reopenBackoff, so the three cannot drift.
func effectiveReconnectBase(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultReconnectDelay
	}
	return d
}

// computeBackoff returns a duration in [0, min(base*2^attempt, cap)) for use as
// a reconnection/retry delay. Implements "full jitter" exponential backoff
// (https://aws.amazon.com/blogs/architecture/exponential-backoff-and-jitter/) —
// the upper bound grows exponentially with the attempt count but every actual
// wait is a uniform random sample below it, which spreads herd recovery
// after a broker outage instead of all clients reconnecting at exactly t=cap.
func computeBackoff(base, maxDelay time.Duration, attempt int) time.Duration {
	raw := reconnectBackoff(base, maxDelay, attempt)
	// Full jitter is a load-distribution mechanism, not a security primitive —
	// math/rand/v2 is the right tool here. crypto/rand would add system-call
	// overhead per reconnect attempt without changing the herd-spreading behavior.
	return time.Duration(rand.Int64N(int64(max(raw, 1)))) //#nosec G404 -- jitter randomness, not cryptographic
}

// reconnectBackoff is the raw (pre-jitter) reconnect/resubscribe series.
// Zero-value handling stays here, not in the shared helper.
func reconnectBackoff(base, maxDelay time.Duration, attempt int) time.Duration {
	base = effectiveReconnectBase(base)
	if maxDelay <= 0 {
		maxDelay = defaultReconnectMaxDelay
	}
	if maxDelay < base {
		maxDelay = base
	}
	return rawbackoff.Saturating(base, maxDelay, attempt)
}

// invalidBrokerURLReason replaces a broker-URL parse failure reason that quotes the URL.
const invalidBrokerURLReason = "invalid URL"

// connect dials the broker, installs the connection and returns it.
func (c *AMQPClientImpl) connect() (amqpConnection, error) {
	// SECURITY: a misread URL's host is password text; dialing it sends that text to
	// the resolver. The refusal is fixed text, and the retry loop treats it as any
	// other connect error.
	if err := credurl.CheckAuthority(c.brokerURL); err != nil {
		return nil, fmt.Errorf("messaging: broker URL %w: %s", err, credurl.AuthorityHint)
	}

	// Use pluggable dialer
	dial := getAmqpDialFunc()
	ac, err := dial(c.brokerURL)
	if err != nil {
		// Before the masking below, which may rebuild the error: the label is the
		// broker's reply code, never the error's text.
		tracking.RecordDialFailure(dialFailureReason(err))
		// SECURITY: a broker URL url.Parse rejects comes back rendered whole, password
		// included, and every reconnect attempt logs it. Masking here covers every dialer.
		return nil, credurl.RedactError(err, c.brokerURL, invalidBrokerURLReason)
	}
	// A dial that finished after Close must not be installed: Close already ran
	// its teardown, so nothing else would ever close this connection.
	if !c.changeConnection(ac) {
		_ = ac.Close()
		return nil, errAlreadyClosed
	}

	tracking.RecordConnectionEvent("create", nil)

	c.log.Info().Msg("Connected to AMQP broker")
	return ac, nil
}

// handleReInit opens channels on conn, one after another, until Close begins
// (true) or the connection closes (false). It is the only place that paces a
// re-open: whatever reacts to a new channel, such as the registry's redeclare
// pass, may close it again at once and relies on the wait here.
func (c *AMQPClientImpl) handleReInit(conn amqpConnection) bool {
	attempt := 0
	for {
		// The select below picks at random among ready cases, so a close
		// notification can win over done after Close; start no init then.
		if c.isClosed() {
			return true
		}

		delay := c.reInitDelay
		if err := c.init(conn); err != nil {
			// Any init error once Close has begun is shutdown noise, whatever
			// its value; the same error on an open client is a real failure.
			if c.isClosed() {
				c.log.Debug().Err(err).Msg("AMQP channel init ended after client close")
				return true
			}
			c.log.Error().Err(err).Msg("Failed to initialize AMQP channel, retrying...")
		} else {
			openedAt := time.Now()
			select {
			case <-c.done:
				return true
			case amqpErr := <-c.notifyConnClose:
				c.onConnClose(amqpErr)
				return false
			case amqpErr := <-c.notifyChanClose:
				c.onChanClose(amqpErr)
				attempt, delay = c.reopenBackoff(attempt, time.Since(openedAt))
			}
		}

		if closed, interrupted := c.waitBeforeInit(delay); interrupted {
			return closed
		}
	}
}

// reopenBackoff returns the wait before the channel that follows one which
// stayed open for uptime, and the attempt that wait used. Only a client marked
// by markRedeclares waits: there a new channel runs declares that can close it
// again, a loop nothing else bounds. Elsewhere a channel closes under a caller's
// publish, whose attempts are bounded, and a wait would only slow its failure.
//
// On a marked client a channel open at least the reconnect base is healthy: the
// ladder resets and the re-open is immediate. A shorter one climbs the ladder
// toward the cap, whatever closed it.
func (c *AMQPClientImpl) reopenBackoff(attempt int, uptime time.Duration) (next int, delay time.Duration) {
	// handleReInit's select can take the channel's close over done.
	if c.isClosed() {
		return attempt, 0
	}
	if !c.redeclares.Load() || uptime >= effectiveReconnectBase(c.reconnectDelay) {
		return 0, 0
	}
	attempt++
	delay = computeBackoff(c.reconnectDelay, c.reconnectMaxDelay, attempt)
	c.log.Warn().Dur("uptime", uptime).
		Int("attempt", attempt).
		Dur("backoff", delay).
		Msg("AMQP channel closed soon after it opened, waiting before re-open")
	return attempt, delay
}

// waitBeforeInit waits d before the next channel init. interrupted reports that
// Close or a connection close ended the wait, and closed which of the two it
// was, as handleReInit returns it.
func (c *AMQPClientImpl) waitBeforeInit(d time.Duration) (closed, interrupted bool) {
	// Not ready for the whole wait, so a publish waits in waitForReady instead
	// of taking the dead channel.
	c.m.Lock()
	c.isReady = false
	c.m.Unlock()

	select {
	case <-c.done:
		return true, true
	case amqpErr := <-c.notifyConnClose:
		c.onConnClose(amqpErr)
		return false, true
	case <-time.After(d):
		return false, false
	}
}

// onConnClose logs and counts a connection close notification.
func (c *AMQPClientImpl) onConnClose(amqpErr *amqp.Error) {
	closeErr := closeReason(amqpErr)
	c.log.Info().Err(closeErr).Msg("AMQP connection closed, reconnecting...")
	tracking.RecordConnectionEvent("close", closeErr)
}

// onChanClose logs and counts a channel close notification.
func (c *AMQPClientImpl) onChanClose(amqpErr *amqp.Error) {
	closeErr := closeReason(amqpErr)
	c.log.Info().Err(closeErr).Msg("AMQP channel closed, reinitializing...")
	tracking.RecordChannelEvent("close", closeErr)
}

// The AMQP reply codes are three digits; anything else is not a code a broker sends.
const (
	minReplyCode = 100
	maxReplyCode = 599
)

// dialFailureReason is the bounded metric label of a failed dial: the broker's reply
// code when the dial got far enough to receive one (530 for a refused vhost or a
// connection limit), else tracking.DialFailureUnknown.
func dialFailureReason(err error) string {
	var amqpErr *amqp.Error
	if !errors.As(err, &amqpErr) || amqpErr == nil {
		return tracking.DialFailureUnknown
	}
	if amqpErr.Code < minReplyCode || amqpErr.Code > maxReplyCode {
		return tracking.DialFailureUnknown
	}
	return strconv.Itoa(amqpErr.Code)
}

// closeReason keeps the nil *amqp.Error of a close without a reason (graceful,
// or one that landed before NotifyClose registered) from becoming a typed-nil
// error, whose Error method panics.
func closeReason(amqpErr *amqp.Error) error {
	if amqpErr == nil {
		return nil
	}
	return amqpErr
}

// init initializes the AMQP channel and sets up confirmation mode.
func (c *AMQPClientImpl) init(conn amqpConnection) error {
	ch, err := conn.Channel()
	if err != nil {
		return err
	}

	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		return err
	}

	if !c.changeChannel(ch) {
		_ = ch.Close()
		return errAlreadyClosed
	}
	c.markReady()

	tracking.RecordChannelEvent("create", nil)

	c.log.Info().Msg("AMQP client initialized and ready")
	return nil
}

// changeConnection updates the connection and sets up close notifications.
// The connection/notify fields are written under c.m so a concurrent Close
// (which reads c.connection under the same lock) cannot race this write. It
// reports false, installing nothing, when Close has already run.
func (c *AMQPClientImpl) changeConnection(connection amqpConnection) bool {
	c.m.Lock()
	if c.closed {
		c.m.Unlock()
		return false
	}
	c.connection = connection
	c.notifyConnClose = make(chan *amqp.Error, 1)
	notify := c.notifyConnClose
	c.m.Unlock()
	connection.NotifyClose(notify)
	return true
}

// confirmKey scopes a pending-publish entry to a single channel incarnation.
// The dispatcher matches on the full (generation, tag) pair so a late
// confirmation from a torn-down channel cannot hit a publish registered
// against the new channel (both channels start at DeliveryTag 1).
type confirmKey struct {
	generation uint64
	tag        uint64
}

// changeChannel updates the channel, rotates the generation, drains any
// pending publishes from the previous incarnation (synthetic NACK so their
// waiters retry on the new channel instead of hanging on a tag the new
// generation will never emit), registers the new channel's confirm and return
// listeners, and starts a fresh dispatcher pinned to the new generation.
// Acquires publishSerial unconditionally — this is the
// reconnect path, with no caller deadline — so it is mutually exclusive with
// in-flight publish-handshake critical sections. It reports false, installing
// nothing, when Close has already run.
func (c *AMQPClientImpl) changeChannel(channel amqpChannel) bool {
	c.publishSerial.acquireUncond()
	defer c.publishSerial.release()

	oldGen := c.generation
	c.drainPendingPublishesWithNack(oldGen)

	// Publish the channel pointer and its generation under c.m so a concurrent
	// Close and the c.m-guarded readers cannot race this write. Lock order is
	// publishSerial → c.m, matching publishBytes.
	c.m.Lock()
	if c.closed {
		c.m.Unlock()
		return false
	}
	c.generation++
	newGen := c.generation
	c.channel = channel
	c.m.Unlock()
	c.notifyChanClose = make(chan *amqp.Error, 1)
	// Buffer sized for a reasonable concurrent-publish burst. The dispatcher
	// goroutine drains it; the broker will block PublishWithContext if this
	// fills up, providing natural backpressure.
	c.notifyConfirm = make(chan amqp.Confirmation, defaultConfirmBufferSize)
	// Sized like the confirm buffer: amqp091 abandons a return its listener has
	// not taken within 5s, and a dropped return is a publish reported as routed.
	returns := make(chan amqp.Return, defaultConfirmBufferSize)
	channel.NotifyClose(c.notifyChanClose)
	channel.NotifyPublish(c.notifyConfirm)
	channel.NotifyReturn(returns)

	// Start the dispatcher for this channel incarnation, pinned to newGen
	// so late confirms and returns from a previous channel (read by the previous
	// dispatcher, which is still running until its source channel closes)
	// route only to entries of THAT generation — never to ours.
	go c.dispatchConfirms(c.notifyConfirm, returns, newGen)
	return true
}

// drainPendingPublishesWithNack signals every pending publish from the given
// generation that its confirmation will never arrive. Synthesizing a NACK
// (rather than closing the channel) lets the publisher's existing retry
// loop kick in cleanly — it captures a fresh DeliveryTag from the new
// channel/generation and tries again. A publish whose return was already
// recorded is answered as the broker would have: the return, then an ACK, so
// it classifies as unroutable rather than NACKed (ADR-122).
func (c *AMQPClientImpl) drainPendingPublishesWithNack(gen uint64) {
	c.pendingPublishes.Range(func(key, _ any) bool {
		k, ok := key.(confirmKey)
		if !ok || k.generation != gen {
			return true
		}
		p := c.untrackPending(k)
		if p == nil {
			return true
		}
		// Non-blocking send: if the publisher already gave up via ctx.Done,
		// nobody reads, and we'd otherwise block forever.
		returned := p.returned.Load()
		select {
		case p.confirm <- publishConfirm{Confirmation: amqp.Confirmation{DeliveryTag: k.tag, Ack: returned != nil}, returned: returned}:
		default:
		}
		return true
	})
}

// dispatchConfirms reads confirmations from the broker's notify channel and
// routes each to the in-flight publish that registered for its (generation,
// DeliveryTag). The generation parameter pins this dispatcher to one channel
// incarnation — late confirms from a previous channel are read by THAT
// channel's dispatcher (still running until amqp091 closes the old notify
// channel), looked up under the previous generation, and never touch entries
// from the new generation even though the tags collide.
//
// It takes each return off returns as it arrives, so amqp091's reader never
// waits on the listener. It also drains the buffered returns before routing
// each confirmation, so a returned publish's ACK carries its return (ADR-122).
//
// Exits when src is closed (channel teardown, after recording the returns still
// buffered) OR when c.done is closed (full client shutdown). Unmatched
// confirmations are silently dropped — they happen when a publish errored out
// before registering or when the publisher already drained via NACK after
// channel reinit.
func (c *AMQPClientImpl) dispatchConfirms(src <-chan amqp.Confirmation, returns <-chan amqp.Return, gen uint64) {
	for {
		select {
		case <-c.done:
			return
		case ret, ok := <-returns:
			if !ok {
				returns = nil
				continue
			}
			c.recordReturn(gen, &ret)
		case confirm, ok := <-src:
			if !ok {
				// Channel teardown. amqp091 closes the return listener before the
				// confirm listener, so every return it delivered is buffered now;
				// record them before exiting, as select may pick this arm first.
				c.drainReturns(gen, returns)
				return
			}
			returns = c.drainReturns(gen, returns)
			c.routeConfirm(gen, confirm)
		}
	}
}

// routeConfirm hands one confirmation, and the return recorded for its publish
// if any, to the publisher registered for its (generation, DeliveryTag).
func (c *AMQPClientImpl) routeConfirm(gen uint64, confirm amqp.Confirmation) {
	p := c.untrackPending(confirmKey{generation: gen, tag: confirm.DeliveryTag})
	if p == nil {
		return
	}
	// Non-blocking send: publisher may have abandoned via ctx.Done.
	select {
	case p.confirm <- publishConfirm{Confirmation: confirm, returned: p.returned.Load()}:
	default:
	}
}

// amqpHeaderAccessor implements trace.HeaderAccessor for AMQP headers. The
// receivers are values on purpose: the single field is a map, which is
// pointer-shaped, so the accessor rides inside the interface word instead of
// being heap-allocated once per delivery and once per publish. A nil table
// reads clean and absorbs writes without panicking; every caller that injects
// builds the table first (amqp.Publishing always carries an initialized one).
type amqpHeaderAccessor struct {
	headers amqp.Table
}

func (a amqpHeaderAccessor) Get(key string) any {
	return a.headers[key]
}

// Lookup reports the entry AND whether it was there, which Get cannot: a header
// written as nil is not the same as a header that was never written.
func (a amqpHeaderAccessor) Lookup(key string) (value any, present bool) {
	v, ok := a.headers[key]
	return v, ok
}

func (a amqpHeaderAccessor) Set(key string, value any) {
	if a.headers == nil {
		return
	}
	a.headers[key] = value
}
