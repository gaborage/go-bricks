package messaging

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/gaborage/go-bricks/messaging/internal/payloaderr"
)

// errNilDelivery is the cause a nil *amqp.Delivery is reported with. The
// framework's worker loop never produces one, so this only guards a hand-driven
// Handle call; it stays unexported because no consumer can branch on it usefully.
var errNilDelivery = errors.New("messaging: nil delivery")

// nilDeliverySummary renders errNilDelivery. It is a constant, so the no-payload
// -bytes guarantee holds trivially.
const nilDeliverySummary = "nil delivery"

// Metadata exposes read-only delivery facts to a typed consumer without
// widening fn's payload contract. It is a per-delivery value constructed by
// the adapter AFTER the nil-delivery guard; the zero value is inert (every
// accessor returns its zero). Headers returns the live amqp.Table — treat it
// as read-only, it is shared with the worker loop.
type Metadata struct {
	delivery *amqp.Delivery
	// sealed is the verified envelope when the delivery came through the sealed
	// typed door; nil on every plain consumer, so Sealed and DedupKey answer by
	// consumer TYPE and no header can steer them.
	sealed *SealedEnvelope
}

// Headers returns the AMQP delivery headers. Nil when no headers were
// published. For the outbox dedup key prefer DedupKey, which validates as it
// extracts. The table is
// the delivery's own, not a copy — read it, do not mutate it. Values are
// publisher-controlled, so treat them as untrusted input on a queue fed from
// outside this service.
func (m Metadata) Headers() amqp.Table {
	if m.delivery == nil {
		return nil
	}
	return m.delivery.Headers
}

// EventType returns the wire-level message type stamped by the publisher.
func (m Metadata) EventType() string {
	if m.delivery == nil {
		return ""
	}
	return m.delivery.Type
}

// MessageID returns the AMQP message_id property the publisher set, or empty
// when the delivery carries none. It is exposed for a consumer making its OWN
// judgement about an unstamped delivery, never as a ledger key: take DedupKey's
// answer for inbox.ProcessOnce. Passed through WireDedupKey it can only become a
// wire key, never a Sealed one (ADR-097 §4).
func (m Metadata) MessageID() string {
	if m.delivery == nil {
		return ""
	}
	return m.delivery.MessageId
}

// Redelivered reports the broker's redelivery flag.
func (m Metadata) Redelivered() bool {
	if m.delivery == nil {
		return false
	}
	return m.delivery.Redelivered
}

// DeathCount is the package-level DeathCount over this delivery's headers; a
// zero Metadata answers (0, false).
func (m Metadata) DeathCount(queue, reason string) (int64, bool) {
	return DeathCount(m.Headers(), queue, reason)
}

// typedHandler adapts a typed function to MessageHandler. Every field is set
// once at construction and read-only afterwards: one instance is shared by every
// worker goroutine of a consumer AND by every tenant replaying the same
// declarations, so any mutable state here would be a data race. fn always
// carries the metadata-aware shape; NewTypedHandler wraps a metadata-less fn
// so Handle has a single dispatch path. Metadata itself is a per-delivery
// value, not adapter state, so this does not reopen the race the comment warns
// about.
type typedHandler[T any] struct {
	eventType string
	decoder   *payloaderr.Decoder[T]
	fn        func(context.Context, T, Metadata) error
}

// newTypedHandler is the single construction point, so the decoder cannot be
// forgotten on one of the two exported entry points.
func newTypedHandler[T any](eventType string, fn func(context.Context, T, Metadata) error) *typedHandler[T] {
	return &typedHandler[T]{
		eventType: eventType,
		decoder:   payloaderr.NewDecoder[T](),
		fn:        fn,
	}
}

// NewTypedHandler adapts a typed function to the MessageHandler contract:
// decode (JSON) → validate (go-playground struct tags) → fn. It is the consumer
// mirror of the typed HTTP handlers registered with server.POST.
//
// Failures short-circuit with a *PayloadError, which the worker loop nacks
// WITHOUT requeue like any other handler error — decode and validation failures
// are not retryable, so pair the queue with DeclareQueueWithDLQ to park them.
// Match them with errors.Is against ErrPayloadUndecodable or ErrPayloadInvalid.
// fn's own error is returned unwrapped, so a consumer's errors.Is against its
// business sentinels still works.
//
// The returned handler holds no mutable state and is safe to share across
// workers and tenants. fn must therefore be safe for concurrent use too.
func NewTypedHandler[T any](eventType string, fn func(context.Context, T) error) MessageHandler {
	if fn == nil {
		panic("messaging: NewTypedHandler requires a non-nil handler function (event_type=" + eventType + ")")
	}

	return newTypedHandler(eventType, func(ctx context.Context, payload T, _ Metadata) error { return fn(ctx, payload) })
}

func (h *typedHandler[T]) Handle(ctx context.Context, delivery *amqp.Delivery) error {
	_, err := h.handle(ctx, delivery)
	return err
}

func (h *typedHandler[T]) handle(ctx context.Context, delivery *amqp.Delivery) (refused bool, err error) {
	if delivery == nil {
		return true, newPayloadError(h.eventType, payloaderr.NewDecode(errNilDelivery, nilDeliverySummary))
	}

	// A fresh payload per delivery: workers share the handler, not the value.
	var payload T
	if body := h.decoder.Decode(delivery.Body, &payload); body != nil {
		return true, newPayloadError(h.eventType, body)
	}

	return false, h.fn(ctx, payload, Metadata{delivery: delivery})
}

func (h *typedHandler[T]) EventType() string {
	return h.eventType
}

// DeclareTypedConsumer registers a consumer whose handler is built by
// NewTypedHandler from fn, so T is inferred from fn and never spelled out.
//
// The queue is not declared here: pass it to DeclareQueue or
// DeclareQueueWithDLQ separately, exactly as an untyped DeclareConsumer with a
// nil queue does. A consumer naming a queue nobody declared surfaces at
// Declarations.Validate() as "consumer references queue ... absent from this declaration set", not here.
//
// It panics on a nil decls, a nil opts, or an opts that already carries a
// Handler — all three are declaration-time wiring mistakes, and the package
// already fails startup that way for duplicate consumer registrations.
//
// Failure and concurrency semantics are NewTypedHandler's: decode and validation
// failures return a *PayloadError that nacks WITHOUT requeue, so pair the queue
// with DeclareQueueWithDLQ, and fn must be safe for concurrent use.
func DeclareTypedConsumer[T any](decls *Declarations, opts *ConsumerOptions, fn func(context.Context, T) error) *ConsumerDeclaration {
	checkTypedConsumerArgs(decls, opts, "DeclareTypedConsumer")

	// A seal-tagged T on the meta-less door is a startup error (ADR-097 S4): the
	// dedup key lives on Metadata, and a sealed consumer that cannot reach it
	// double-processes every redelivery silently. The declaration still
	// registers so the error names it from Validate.
	var zero T
	t := reflect.TypeOf(zero)
	if err := misplacedConsumerSealTag(t, opts.EventType); err != nil {
		decls.recordSealError(err)
	} else if hasSealTag(t) {
		decls.recordSealError(fmt.Errorf(
			"messaging: %v carries seal tags, so its consumer must use DeclareTypedConsumerWithMeta (the dedup key is on Metadata)\n"+
				"  queue=%s consumer=%s event_type=%s", t, opts.Queue, opts.Consumer, opts.EventType))
	}

	opts.Handler = NewTypedHandler[T](opts.EventType, fn)

	return decls.DeclareConsumer(opts, nil)
}

// checkTypedConsumerArgs holds the three declaration-time wiring guards shared
// by DeclareTypedConsumer and DeclareTypedConsumerWithMeta. entry names the
// caller in every panic message, so a panic always points at the entry point
// actually used.
func checkTypedConsumerArgs(decls *Declarations, opts *ConsumerOptions, entry string) {
	if decls == nil {
		panic("messaging: " + entry + " requires a non-nil *Declarations")
	}
	if opts == nil {
		panic("messaging: " + entry + " requires non-nil *ConsumerOptions")
	}
	if opts.Handler != nil {
		panic(fmt.Sprintf(
			"messaging: %s builds the handler itself, so ConsumerOptions.Handler must be nil\n"+
				"  queue=%s consumer=%s event_type=%s\n"+
				"  Use DeclareConsumer for a hand-written MessageHandler, or build a fresh\n"+
				"  ConsumerOptions if this one was already passed to %s",
			entry, opts.Queue, opts.Consumer, opts.EventType, entry,
		))
	}
}

// NewTypedHandlerWithMeta is NewTypedHandler for consumers that also need
// delivery metadata — the outbox-dedup shape: take meta.DedupKey() (a wire key
// holding the grammar-validated x-outbox-event-id, or the message_id property
// when no such header is present, or an error to return) and wrap the business logic in
// inbox.ProcessOnce. Failure and concurrency semantics are identical
// to NewTypedHandler; fn must be safe for concurrent use.
func NewTypedHandlerWithMeta[T any](eventType string, fn func(context.Context, T, Metadata) error) MessageHandler {
	if fn == nil {
		panic("messaging: NewTypedHandlerWithMeta requires a non-nil handler function (event_type=" + eventType + ")")
	}
	return newTypedHandler(eventType, fn)
}

// DeclareTypedConsumerWithMeta is DeclareTypedConsumer for a metadata-aware
// fn. Same panics, same queue rules, same PayloadError semantics.
//
// For a seal-tagged T this is the sealed typed door (ADR-097): every delivery
// is opened — verified, tid-judged, decrypted — BEFORE decode and validation,
// a refused one is a *PayloadError at PayloadStageOpen (nacked without
// requeue), and fn's Metadata carries the verified envelope, so
// meta.Sealed() is (envelope, true) and meta.DedupKey() is a Sealed key
// spelled `<SignFamily>:<jti>`. A sealed consumer that cannot start — codec not
// linked, runtime not configured, no key material, a family missing a
// provisioned generation in its inherited role — fails Validate.
func DeclareTypedConsumerWithMeta[T any](decls *Declarations, opts *ConsumerOptions, fn func(context.Context, T, Metadata) error) *ConsumerDeclaration {
	checkTypedConsumerArgs(decls, opts, "DeclareTypedConsumerWithMeta")
	if fn == nil {
		panic("messaging: DeclareTypedConsumerWithMeta requires a non-nil handler function (event_type=" + opts.EventType + ")")
	}

	var zero T
	t := reflect.TypeOf(zero)
	if err := misplacedConsumerSealTag(t, opts.EventType); err != nil {
		decls.recordSealError(err)
	} else if hasSealTag(t) {
		handler, err := newSealedHandler[T](decls.seal, t, opts, fn)
		if err != nil {
			decls.recordSealError(err)
		}
		if handler != nil {
			opts.Handler = handler
			return decls.DeclareConsumer(opts, nil)
		}
	}

	opts.Handler = NewTypedHandlerWithMeta[T](opts.EventType, fn)
	return decls.DeclareConsumer(opts, nil)
}
