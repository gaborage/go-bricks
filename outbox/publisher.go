package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/gaborage/go-bricks/app"
	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/internal/publishdoor"
	"github.com/gaborage/go-bricks/messaging"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// outboxPublisher implements app.OutboxPublisher by writing events to the outbox table
// within the caller's database transaction.
type outboxPublisher struct {
	store           Store
	defaultExchange string
	streamTargets   []string
}

func newPublisher(store Store, defaultExchange string, superStreams []string) app.OutboxPublisher {
	return &outboxPublisher{
		store:           store,
		defaultExchange: defaultExchange,
		streamTargets:   superStreams,
	}
}

func (p *outboxPublisher) Publish(ctx context.Context, tx dbtypes.Tx, event *app.OutboxEvent) (string, error) {
	if tx == nil {
		return "", errors.New("outbox: transaction must not be nil")
	}

	if event == nil {
		return "", errors.New("outbox: event must not be nil")
	}

	if err := validateEvent(event); err != nil {
		return "", err
	}

	// The tenant is resolved once, for both lanes, before anything else is judged: the
	// relay runs detached, and under outbox.tenancy=shared its cycle carries no tenant,
	// so Publish is the only point that still knows it — the same reason it snapshots
	// the trace keys (below). The rule is the publisher's own (ADR-087 §3): a
	// caller-supplied x-tenant-id is refused whatever the lane, then the context tenant
	// is the stamp. Where it is persisted differs by lane: an AMQP row carries it in its
	// headers, a stream row as its partition key (applyStreamTarget).
	stamp, err := messaging.ResolveTenantStamp(ctx, event.Headers)
	if err != nil {
		return "", fmt.Errorf("outbox: %w", err)
	}

	var exchange, routingKey string
	if event.Stream == "" {
		if exchange, routingKey, err = p.resolveAMQPDestination(event); err != nil {
			return "", err
		}
	}

	payload, contentType, err := marshalPayload(event.Payload)
	if err != nil {
		return "", fmt.Errorf("outbox: failed to marshal payload: %w", err)
	}

	// Capture trace context (traceparent / X-Request-ID / tracestate) from the
	// publish context into the persisted headers. The relay runs later as a
	// detached scheduled job that never lends its own run's id to a row, so Publish — the
	// only point where the originating request context is still live — must
	// snapshot it. Persisting it here lets the relay replay the SAME trace to
	// the broker (messaging.preparePublishing honors an existing traceparent
	// header), so the consumer's message-scoped logger reports the originating
	// trace id instead of a freshly generated one. Mirrors the injection the
	// direct AMQP fast-path performs, keeping outbox + direct publishes
	// trace-equivalent. Untraced publishes (no trace in context) are left as-is;
	// a scheduled job's context carries its run's id, so its rows are traced.
	headers, err := marshalHeaders(ctx, event.Headers, stamp, contentType)
	if err != nil {
		return "", fmt.Errorf("outbox: failed to marshal headers: %w", err)
	}

	record := &Record{
		EventType:   event.EventType,
		AggregateID: event.AggregateID,
		Payload:     payload,
		Headers:     headers,
		Status:      StatusPending,
		CreatedAt:   time.Now(),
	}

	if event.Stream != "" {
		if err := p.applyStreamTarget(stamp, event, record); err != nil {
			return "", err
		}
	} else {
		record.Lane = LaneAMQP
		record.Exchange = exchange
		record.RoutingKey = routingKey
	}

	if err := p.insert(ctx, tx, stamp, record, event.DedupKey); err != nil {
		return "", err
	}

	return record.ID, nil
}

// insert assigns the record's ID and writes it. An unkeyed event keeps a random ID and
// the plain insert; a keyed one takes the ID derived from its resolved destination and
// the idempotent insert, so a duplicate writes nothing and returns the same ID.
func (p *outboxPublisher) insert(ctx context.Context, tx dbtypes.Tx, stamp string, record *Record, key string) error {
	if key == "" {
		record.ID = uuid.New().String()
		return p.store.Insert(ctx, tx, record)
	}
	record.ID = dedupEventID(stamp, record, key)
	return insertKeyed(ctx, p.store, tx, record)
}

// validateEvent judges what the caller supplied, before anything is resolved and
// before any row is written: the fields a row cannot do without, then the reserved
// header namespace.
func validateEvent(event *app.OutboxEvent) error {
	if event.EventType == "" {
		return errors.New("outbox: event type must not be empty")
	}
	if event.AggregateID == "" {
		return errors.New("outbox: aggregate ID must not be empty")
	}
	// The x-gobricks- prefix is the framework's own, and a caller header claiming it
	// is a bug or an attempt, either of which a silent drop would hide.
	if key, found := firstReservedHeader(event.Headers); found {
		return fmt.Errorf("%w: %q", ErrReservedHeaderPrefix, key)
	}
	return nil
}

// resolveAMQPDestination applies the exchange and routing-key fallbacks and judges the
// result — plus the event type that travels beside it — for the AMQP lane only. A stream-lane row carries no exchange or routing key, so
// applying the fallbacks to it would invent a destination it will never be published to —
// and then refuse the event when that invented destination happens to be too long for a
// frame it never enters.
//
// The values returned are the ones the relay later puts on the wire, so the publish rule
// runs on the post-fallback destination BEFORE the INSERT: a row the AMQP frame can never
// carry is refused at its source rather than parked by the relay after MaxRetries. Only
// the caller's header keys are judged — the trace keys the framework adds are literals. It
// runs before the payload and header marshaling because it needs none of it.
func (p *outboxPublisher) resolveAMQPDestination(event *app.OutboxEvent) (exchange, routingKey string, err error) {
	exchange, routingKey = event.Exchange, event.RoutingKey
	if exchange == "" {
		exchange = p.defaultExchange
	}
	if routingKey == "" {
		routingKey = event.EventType
	}
	if err = messaging.ValidatePublishDestination(exchange, routingKey, event.Headers); err != nil {
		return "", "", fmt.Errorf("outbox: %w", err)
	}
	// The event type rides the same content-header frame as the header keys above, as the
	// `type` property (ADR-105), while the ledger's column bounds 255 of whatever the vendor
	// counts: PostgreSQL `VARCHAR(255)` counts characters, Oracle `VARCHAR2(255)` counts
	// bytes by default and characters under CHAR semantics — so on PostgreSQL, and on a
	// CHAR-semantics Oracle, a multibyte type the column accepts can still exceed the
	// frame's byte ceiling and be unwritable. Judged after the destination, so
	// the routing-key fallback still names the field it filled.
	if err = messaging.ValidatePublishEventType(event.EventType); err != nil {
		return "", "", fmt.Errorf("outbox: %w", err)
	}
	return exchange, routingKey, nil
}

// applyStreamTarget validates a stream-targeted event and fills the record's stream
// lane fields. The partition key is the tenant stamp Publish resolved, refused here at
// Publish where the developer sees it, rather than as poison cycles later in the relay.
func (p *outboxPublisher) applyStreamTarget(stamp string, event *app.OutboxEvent, record *Record) error {
	if event.Exchange != "" || event.RoutingKey != "" {
		return ErrConflictingTargets
	}
	if !slices.Contains(p.streamTargets, event.Stream) {
		return fmt.Errorf("%w: %q", ErrStreamNotAnOutboxTarget, event.Stream)
	}
	if stamp == "" {
		return ErrStreamTargetRequiresTenant
	}
	record.Lane = LaneStream
	record.Stream = event.Stream
	record.PartitionKey = stamp
	return nil
}

// marshalHeaders JSON-encodes the AMQP headers, first capturing the trace
// context from ctx so it survives to the relay and consumer, then the tenant
// stamp the caller resolved, then the payload's content type. Nothing needs to
// be unset first: Publish has already refused every caller header under the
// reserved prefix, so the stamp's key is the framework's alone by the time this
// runs. The caller's map is never mutated — the framework's keys are written to
// a fresh copy. Returns nil
// (a SQL NULL) when there are neither caller headers, nor a trace context, nor a
// stamp, nor a content type to persist — so a row whose payload the publisher
// marshaled itself now always persists at least the content-type stamp.
//
// An empty stamp writes NOTHING, not an empty-valued header: the relay strips the
// stamp on presence and the conflict check keys on presence, so an empty value
// persisted here would be a present, malformed stamp. An empty content type is the
// same: caller-supplied bytes are opaque, and a present empty value would name an
// encoding nobody established.
func marshalHeaders(ctx context.Context, eventHeaders map[string]any, stamp, contentType string) ([]byte, error) {
	traced := hasTraceContext(ctx)

	// Common path: an untraced, tenant-less publish of opaque bytes with no caller
	// headers. Store SQL NULL without allocating a map.
	if len(eventHeaders) == 0 && !traced && stamp == "" && contentType == "" {
		return nil, nil
	}

	// Sized to the caller's headers only: the map grows itself for the trace keys
	// and the stamp, and a +N in the hint is unobservable — the same reason the
	// stamping publisher sizes its map this way, and the mutation gate's proof of it
	// (an operator swap in the hint changes nothing any test can see).
	headers := make(map[string]any, len(eventHeaders))
	maps.Copy(headers, eventHeaders)
	if traced {
		gobrickstrace.InjectIntoHeaders(ctx, &mapHeaderAccessor{headers: headers})
	}
	if stamp != "" {
		headers[messaging.TenantStampHeader] = stamp
	}
	if contentType != "" {
		headers[headerContentTypeStamp] = contentType
	}
	return json.Marshal(headers)
}

// hasTraceContext reports whether ctx carries an inbound trace identity worth
// persisting (a W3C traceparent or an X-Request-ID derived trace id).
func hasTraceContext(ctx context.Context) bool {
	if _, ok := gobrickstrace.ParentFromContext(ctx); ok {
		return true
	}
	_, ok := gobrickstrace.IDFromContext(ctx)
	return ok
}

// mapHeaderAccessor adapts a map[string]any to trace.HeaderAccessor, letting the
// publisher reuse the same centralized trace injection the AMQP client uses.
type mapHeaderAccessor struct {
	headers map[string]any
}

func (m *mapHeaderAccessor) Get(key string) any {
	if m.headers == nil {
		return nil
	}
	return m.headers[key]
}

func (m *mapHeaderAccessor) Set(key string, value any) {
	if m.headers == nil {
		m.headers = make(map[string]any)
	}
	m.headers[key] = value
}

// marshalPayload encodes the event's payload and names the encoding, which is the
// only point that knows it: the relay reads the name back from the persisted
// headers to set the AMQP content_type property (ADR-105). Caller-supplied bytes
// are returned unexamined and named NOTHING — a persisted-sealed compact JWS
// arrives that way and is indistinguishable from a hand-marshaled body, and the
// bytes are never sniffed.
func marshalPayload(payload any) (data []byte, contentType string, err error) {
	if payload == nil {
		return []byte("null"), publishdoor.ContentTypeJSON, nil
	}

	if b, ok := payload.([]byte); ok {
		return b, "", nil
	}
	if sealErr := rejectSealedPayload(payload); sealErr != nil {
		return nil, "", sealErr
	}

	data, err = json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	return data, publishdoor.ContentTypeJSON, nil
}
