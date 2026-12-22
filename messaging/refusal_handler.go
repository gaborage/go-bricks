package messaging

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"
)

// RefusalHandler settles a delivery the framework refused before the consumer's
// handler ran, which a cap kept inside the handler can never bound. cause matches
// ErrTenantStampUnusable for a tenant-stamp refusal.
//
// Returning nil means the consumer disposed of the delivery (parked a copy, or
// chose to drop it): it is acked, and still logged and recorded as a failure.
// Returning an error, or panicking, nacks it without requeue, as with no refusal
// handler at all. Under AutoAck the broker settled the delivery already: the
// handler still runs, and its return decides only what is reported. It is called
// once per refused delivery, never retried, and must be safe for concurrent use.
//
// On a stamp refusal ctx carries no tenant, so per-tenant accessors fail.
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
