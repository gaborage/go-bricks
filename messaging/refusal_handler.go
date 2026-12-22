package messaging

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"

	pipeline "github.com/gaborage/go-bricks/messaging/internal/delivery"
)

// RefusalHandler settles a delivery the framework refused before the consumer's
// handler ran, which a cap kept inside the handler can never bound. cause matches
// ErrTenantStampUnusable for a tenant-stamp refusal, and is the *PayloadError for
// a typed consumer's decode or validation failure and a sealed consumer's open
// refusal. A typed handler wrapped in a MessageHandler of the consumer's own is
// the consumer's code: what it returns is not a refusal.
//
// Returning nil means the consumer disposed of the delivery (parked a copy, or
// chose to drop it): it is acked, and still logged and recorded as a failure.
// Returning an error, or panicking, nacks it without requeue, as with no refusal
// handler at all; an error that is, or wraps, cause is reported as it is. Under
// AutoAck the broker settled the delivery already: the handler still runs, and
// its return decides only what is reported. It is called once per refused
// delivery, never retried, and must be safe for concurrent use.
//
// ctx never carries a tenant the delivery supplied, whatever the refusal. Where
// tenant stamps are read, under shared tenancy, it carries none, so per-tenant
// accessors fail. A per-tenant consumer reads no stamp and keeps its own tenant.
//
// A sealed refusal is not always final. One whose SealOpenRefusedError is
// Recoverable (a key generation this service has not been given yet) or whose
// Code is a key-resolution fault can open on a later lap: return an error for it,
// under a cap read with DeathCount, instead of disposing of it.
//
// SECURITY: delivery still holds the refused x-tenant-id value, which is
// producer-written and unauthenticated. Never log it or put it in an error, and
// drop the header from any copy published onward: the publish doors refuse a
// caller-supplied stamp. That copy then carries no stamp at all, so mark it as
// refused and never redrive it onto the queue of a TenantOptional consumer, which
// would run it as a tenant-less event.
type RefusalHandler func(ctx context.Context, delivery *amqp.Delivery, cause error) error

// settlesRefusals reports whether the consumer declared a refusal handler. The
// worker and the replay hash both ask here, so they cannot disagree.
func (c *ConsumerDeclaration) settlesRefusals() bool { return c.OnRefused != nil }

// refusingHandler is a framework door that can turn a delivery away before the
// consumer's function runs. It reports that itself, so an error the function
// returns is never mistaken for a refusal, whatever its type.
type refusingHandler interface {
	handle(ctx context.Context, delivery *amqp.Delivery) (refused bool, err error)
}

// handleDelivery runs the consumer's handler, marking a door's own refusal for
// the pipeline. The mark stays inside the lane: the exported Handle of a typed or
// sealed handler still returns the *PayloadError itself.
func handleDelivery(ctx context.Context, handler MessageHandler, delivery *amqp.Delivery) error {
	door, isDoor := handler.(refusingHandler)
	if !isDoor {
		return handler.Handle(ctx, delivery)
	}
	refused, err := door.handle(ctx, delivery)
	if refused {
		return pipeline.Refusal(err)
	}
	return err
}

// refusalFor binds the consumer's refusal handler to one delivery, or returns nil
// when the consumer declared none.
func refusalFor(consumer *ConsumerDeclaration, delivery *amqp.Delivery) func(context.Context, error) error {
	if !consumer.settlesRefusals() {
		return nil
	}
	return func(ctx context.Context, cause error) error {
		return consumer.OnRefused(ctx, delivery, cause)
	}
}
