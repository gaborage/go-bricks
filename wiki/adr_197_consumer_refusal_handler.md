# ADR-197: A Consumer Can Settle a Delivery the Framework Refused

**Status:** Accepted
**Date:** 2026-12-21
**Breaking:** no. `ConsumerOptions` and `ConsumerDeclaration` gain one optional field, and a consumer that does not set it settles, logs and errors exactly as before.
**Related:** [ADR-087](adr_087_messaging_tenancy_and_tenant_stamp.md) (decision 7, fail closed on an unusable tenant stamp; amended here) · [ADR-069](adr_069_pipeline_owns_settlement_timing.md) (the delivery pipeline owns when settlement happens) · [ADR-081](adr_081_recovered_panic_values_reported_by_type.md) (a recovered panic is reported by type) · [ADR-142](adr_142_dead_letter_topology_validation.md) (a dead-letter route that cannot park)

## Context

The classic lane refuses some deliveries before any consumer code runs, and nacks each without
requeue:

- the delivery pipeline's tenant-stamp refusal under shared tenancy (ADR-087, decision 7);
- a typed consumer's decode or validation failure;
- a sealed consumer's open refusal.

On a queue whose dead-letter route is a terminal parking queue, that parks the message. On a
hand-built retry route (dead-letter exchange, delay queue, back onto the queue) the nack is one
more lap. The documented bound for such a route is a cap the handler reads with
`messaging.DeathCount`, and the handler never runs for a refused delivery, so nothing the
consumer could write ended the loop (#2582). A consumer could step around the typed and sealed
refusals by decoding inside a raw handler. It could not see a stamp refusal at all.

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
   byte length only. A typed or sealed refusal is the `*PayloadError` the door built.
6. **A refusal is marked where it is built**, never inferred from the error's type. The typed and
   sealed handlers report their own refusals to the lane through an unexported method, so their
   exported `Handle` returns what it always has, and a `*PayloadError` the consumer's function
   returns is that function's error, not a refusal. A typed handler wrapped in a `MessageHandler`
   of the consumer's own is the consumer's code for the same reason.
7. **With tenant stamps on, a refusal runs with no tenant.** The pipeline sheds any tenant before
   it calls the refusal handler (new `multitenant.WithoutTenant`), so per-tenant accessors keep
   failing closed and nothing rests on what the context that started the consumers carried. That
   includes a typed or sealed refusal, whose stamp the pipeline accepted: the door that ran under
   it turned the delivery away, and a sealed one may have been refused because its signed tenant
   contradicts that very stamp. With stamps off the delivery supplies no tenant, so the refusal
   handler gets the consumer's own context: on a per-tenant consumer that is its key's tenant,
   and it can park in that tenant's store. The log record differs on purpose: a stamp refusal's
   record names no tenant, while a typed or sealed refusal's keeps the stamp the pipeline
   accepted, as a handler failure on that delivery would, because it says whose producer sent
   the payload. What a handler inherits from the context that started the consumers was left
   unchanged here; [ADR-198](adr_198_consumer_context_root.md) since leaves it the consumer's
   tenant and nothing else. ADR-087's rule that the handler never sees a stamp-refused delivery
   is unchanged.
8. **Under `AutoAck`** the broker settled the delivery already. The refusal handler still runs
   and its return decides only what is reported.
9. **The replay hash covers its presence**, as it covers `TenantOptional`.
10. **Classic lane only.** On the streams lane a refused delivery leaves its offset uncommitted,
    is never parked by the hold, and a later success commits past it, so nothing cycles.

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
- A refusal is not retried in place by a retry policy. That is a rule of the shared pipeline
  with no effect today: only the classic lane marks a refusal, and only the streams lane has a
  retry policy.
- The framework does not grade refusals. A sealed delivery that could open on a later lap (an
  unknown key generation during a rotation, a key-resolver fault) is handed over like any other,
  because on a retry route the consumer is the only code that can bound its laps.
  `SealOpenRefusedError.Recoverable` and `Code` tell it apart, and a refusal handler that
  disposes of one drops a message that was about to become readable.
