# ADR-197: A Consumer Can Settle a Delivery the Framework Refused

**Status:** Accepted
**Date:** 2026-12-21
**Breaking:** no. `ConsumerOptions` and `ConsumerDeclaration` gain one optional field, and a consumer that does not set it settles, logs and errors exactly as before.
**Related:** [ADR-087](adr_087_messaging_tenancy_and_tenant_stamp.md) (decision 7, fail closed on an unusable tenant stamp; amended here) · [ADR-069](adr_069_pipeline_owns_settlement_timing.md) (the delivery pipeline owns when settlement happens) · [ADR-081](adr_081_recovered_panic_values_reported_by_type.md) (a recovered panic is reported by type) · [ADR-142](adr_142_dead_letter_topology_validation.md) (a dead-letter route that cannot park)

## Context

Under shared tenancy the delivery pipeline refuses a delivery whose tenant stamp is unusable
before any consumer code runs, and the classic lane nacks it without requeue (ADR-087,
decision 7).

On a queue whose dead-letter route is a terminal parking queue, that parks the message. On a
hand-built retry route (dead-letter exchange, delay queue, back onto the queue) the nack is one
more lap. The documented bound for such a route is a cap the handler reads with
`messaging.DeathCount`, and the handler never runs for a refused delivery, so nothing the
consumer could write ended the loop (#2582).

## Decision

1. **An opt-in refusal handler.** `ConsumerOptions.OnRefused` (copied to
   `ConsumerDeclaration.OnRefused`) is a `messaging.RefusalHandler`:
   `func(ctx context.Context, delivery *amqp.Delivery, cause error) error`. It is called once for
   a delivery the framework refused before the consumer's own code, and never for an error or a
   panic of the handler function.
2. **Nil disposes, anything else is today's nack.** A nil return means the consumer disposed of
   the delivery, and the lane acks it. An error or a panic nacks without requeue. The
   outcome line of an error carries the cause and the refusal handler's error. A panic is logged
   as a handler panic is, by type only (ADR-081), and the result's error keeps the cause.
3. **A disposed refusal is still a failure.** Its outcome line is an ERROR,
   `Message refused before its handler - settled by the refusal handler`, with the cause, and the
   consume is recorded as failed. Only the settlement differs.
4. **It runs inside the delivery pipeline**, in the handler's place: the consume span is open,
   the trace id and the per-message lease scope are in the context, and a panic in it cannot leave
   the delivery unsettled. Running it at settlement was rejected: settlement has no message
   context and runs after the span closed.
5. **The cause is the refusal's own error.** A stamp refusal matches the new sentinel
   `messaging.ErrTenantStampUnusable`, whatever its reason, and still renders the reason and the
   byte length only.
6. **A stamp refusal runs with no tenant.** The context carries none, so per-tenant accessors
   keep failing closed. ADR-087's rule that the handler never sees such a delivery is unchanged.
   The pipeline sheds any tenant before it calls the refusal handler (new
   `multitenant.WithoutTenant`), so this does not rest on what the context that started the
   consumers carried. What a handler inherits from that context is unchanged.
7. **Under `AutoAck`** the broker settled the delivery already. The refusal handler still runs
   and its return decides only what is reported.
8. **The replay hash covers its presence**, as it covers `TenantOptional`.
9. **Classic lane only.** On the streams lane a refused delivery leaves its offset uncommitted,
   is never parked by the hold, and a later success commits past it, so nothing cycles.
10. **Tenant-stamp refusals only, for now.** A typed consumer's decode or validation failure and a
    sealed consumer's open refusal are also raised before the consumer's function and are still
    nacked. A consumer can step around those by decoding inside a raw handler.

## Alternatives rejected

- **A framework-enforced death limit.** It would make the framework own a cap and a terminal
  action, which the retry-route helper (#1549) has not decided, and it would take custom parking
  away from the consumer.
- **Dropping a refusal that already carries an `x-death` entry for the queue.** It needs no
  interface, but a redrive from a terminal parking queue of still-refused messages would be
  dropped instead of parked again.
- **Refusing a looping dead-letter route at startup.** It breaks consumers that follow the
  documented `DeathCount` pattern, and only sees routes the declaration set shows.

## Consequences

- The default is unchanged: a consumer on a looping route that declares no refusal handler still
  loops on a refused delivery. The messaging guide says so next to the `DeathCount` section.
- The delivery handed to the refusal handler still holds the refused `x-tenant-id` value, which is
  producer-written and unauthenticated. The consumer must not log it or put it in an error, and
  must drop the header from a copy it publishes, since the publish doors refuse a caller-supplied
  stamp. Such a copy carries no stamp, so redriving it onto the queue of a `TenantOptional`
  consumer would run it as a tenant-less event: the consumer marks what it parks and keeps it off
  those queues. The framework writes no marker of its own.
