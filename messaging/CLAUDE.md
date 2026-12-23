# messaging/ — GoBricks package rules

Repo-wide rules stay in the root [CLAUDE.md](../CLAUDE.md).

## Messaging Architecture

AMQP-based messaging with **validate-once, replay-many** pattern. Declarations validated upfront, replayed per-tenant for isolation. Automatic reconnection with exponential backoff. Context propagation for tenant IDs and tracing.

**Concise declaration pattern (use the helpers, not raw structs):** in `DeclareMessaging`, use `decls.DeclareTopicExchange` / `decls.DeclareDirectExchange` / `decls.DeclareQueue` / `decls.DeclareBinding` / `messaging.DeclareTypedPublisher[T]` (returns the `Publisher[T]` handle publishes go through) / `decls.DeclareConsumer` (full example in [llms.txt](../llms.txt)).

**Critical Rules:**

- Each `queue + consumer_tag + event_type` triple must be registered exactly **once** — duplicates panic at startup.
- Handler errors and panics → message nacked WITHOUT requeue (no infinite retry loops). Make handlers thread-safe and idempotent; use `DeclareQueueWithDLQ` to park failures in a dead-letter queue instead of dropping them (raw `Args["x-dead-letter-exchange"]` remains the custom-topology escape hatch — set Args before registration, and `Validate()` refuses a route the set shows cannot park: a DLX absent from the set, one with no binding, or a direct/topic one no binding delivers to — complete the route or `DeclareExternalExchange` a DLX another service owns (ADR-142); see [wiki/messaging.md](../wiki/messaging.md)).
- A delivery the framework refuses before the handler (unusable tenant stamp, typed decode or validation, sealed open) never reaches a cap the handler keeps, so on a retry route it loops: declare `ConsumerOptions.OnRefused` to settle it (nil acks, an error nacks, and under `AutoAck` the return only decides what is reported; with tenant stamps on ctx carries no tenant; a `Recoverable` sealed refusal should take another lap, not be disposed of; never log the refused `x-tenant-id`; ADR-197).
- A handler's context holds the consumer's tenant and what the delivery established, and nothing of the context the consumer was started under: no principal, no request-scoped value, and a delivery without trace headers gets a request id and a root span of its own. Never derive a long-lived consumer or repair context from a caller's with `context.WithoutCancel`; start from a new root, and for a consumer copy the tenant only (`lifetimeContext`, ADR-198). A value every handler needs lives in the handler, not in the starting context.
- `Manager.consMu` guards the consumer maps only: never hold it across broker I/O or a wait, or one tenant's slow broker stalls every other tenant's setup and the readiness check. Per-key exclusion is `EnsureConsumers`' singleflight, and a setup in flight is registered so a stop can reach it (ADR-202).
- Re-declaring one exchange or queue name merges only when the shapes agree (`Type` and the flags equal, shared `Args` values equal); an incompatible repeat keeps the FIRST declaration and fails startup with an aggregate conflict error — watch `DeclareQueueWithDLQ`'s fanout DLX against a `DeclareTopicExchange`/`DeclareDirectExchange` of the same name.
- Default consumer concurrency is `runtime.NumCPU() * 4` workers. Set `Workers: 1` explicitly when message ordering matters.
- An exchange another service OWNS is referenced with `decls.DeclareExternalExchange(name)` — name only, verified with a passive declare on every declare pass and never created, so this service cannot race the owner's shape; verification is existence only, a missing exchange is the broker's 404 and the same name declared locally and as external fails startup (ADR-119).
- The registry re-declares its topology once per new channel of EVERY client the manager builds for its key — its own and each pooled publisher's, driven by the client's new-channel announcement as well as by a consumer re-subscribe — but always DECLARES through its own client; the publisher source is the one that matters when an operator deletes an exchange under a live connection, since only the publisher's channel takes the 404. The guard is keyed per `(source, generation)`, and a pooled publisher's entry is dropped when the pool retires it. Sources are only clients that are, or embed, the one `NewAMQPClient` returns; a declaration refused with `PRECONDITION_FAILED` is skipped until the process restarts (ADR-113).
- The client alone paces a channel re-open (`handleReInit`, ADR-201): a channel that closed within `reconnect.delay` of opening is replaced after a backoff, a healthier one at once. Code that reacts to a new channel adds no wait of its own.

For helper API, error handling deep dive, panic recovery, concurrency tuning, and reconnection defaults, see [wiki/messaging.md](../wiki/messaging.md).
