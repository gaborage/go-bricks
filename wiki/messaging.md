# Messaging Architecture (Deep Dive)

This document covers GoBricks' AMQP messaging subsystem in depth: declaration helpers, consumer registration rules, error handling and panic recovery, consumer concurrency (v0.17+), and the production-safe reconnection defaults.

## Messaging Architecture

AMQP-based messaging with **validate-once, replay-many** pattern:

- Declarations validated upfront, replayed per-tenant for isolation
- Automatic reconnection with exponential backoff
- Context propagation for tenant IDs and tracing

### Declarer Discovery

The framework discovers declarers by type assertion on `app.MessagingDeclarer`, so a
misspelled or mis-signatured `DeclareMessaging` is a silent no-op at startup rather than a
compile error — assert the interface next to the method to turn it into one:

```go
var _ app.MessagingDeclarer = (*Module)(nil)
```

At startup the log names each asserting module with the exchanges, queues, bindings,
publishers and consumers it **added** — "added", because `RegisterExchange` and
`RegisterQueue` both merge a compatible re-declaration and neither counts a repeat, so zeros
mean the module added nothing new, not that its declarer is empty. A module with the wrong method name or signature has no
line at all.

### Broker URL validation and percent-encoding

`messaging.broker.url` and every static `multitenant.tenants.<id>.messaging.url` are checked at
startup with the AMQP client's own parser (`amqp.ParseURI`), plus a 1-65535 range for a written
port; a URL that fails fails `config.Validate` before anything is dialed, and a URL a dynamic
source resolves gets the same check before its client is built (ADR-175). The error names the key
and a reason, never the URL. The usual cause is a reserved character left unencoded in the
credentials, so build the URL rather than concatenating it:

```go
u := url.URL{Scheme: "amqps", User: url.UserPassword(user, pass), Host: "broker:5671", Path: "/vhost"}
cfg.Messaging.Broker.URL = u.String() // or render it into the secret your deployment loads
```

An unencoded `/`, `?` or `#` in the password makes `url.Parse` read password text as the host, so
a URL with an unencoded `@` after its authority is refused at startup, at `messaging.Manager` and
at a hand-built client's connect step, before anything is dialed (ADR-176). Write a literal `@` in
a vhost or query value as `%40`.

## Helper Functions for Simplified Declarations

GoBricks provides production-safe defaults to reduce AMQP boilerplate (~50+ lines → ~15 lines):

**Concise Declaration Pattern:**

```go
exchange := decls.DeclareTopicExchange("issuance.events")
queue := decls.DeclareQueue("issuance.events.queue")
decls.DeclareBinding(queue.Name, exchange.Name, "issuance.*")

// Returns the handle publishes go through; keep it on the module or the service.
m.issuanceCreated = messaging.DeclareTypedPublisher[CreateBatchIssuanceRequest](decls,
    &messaging.PublisherOptions{
        Exchange: exchange.Name, RoutingKey: "issuance.created",
        EventType: "CreateBatchIssuanceRequest",
    })

decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue: queue.Name, EventType: "CreateBatchIssuanceRequest",
    Handler: m.handler, // a value implementing messaging.MessageHandler (Handle + EventType)
}, nil)
```

**Production-Safe Defaults:**

- Exchanges: `Durable: true`, `AutoDelete: false`, `Type: messaging.ExchangeTypeTopic` (`DeclareTopicExchange`) or `messaging.ExchangeTypeDirect` (`DeclareDirectExchange`)
- Queues: `Durable: true`, `AutoDelete: false`, `Exclusive: false`
- Publishers: `Mandatory: false`, `Immediate: false`
- Consumers: `AutoAck: false`, `Exclusive: false`, `NoLocal: false`

**Wire properties are the framework's, not the caller's** (ADR-105): every AMQP 0-9-1 publish carries
`delivery_mode: 2` (persistent, no opt-out), `app_id` from `app.name` on a client the
framework's own factory built — a consumer-supplied `MessagingClientFactory` receives
neither that name nor any other option, so its clients publish an empty `app_id` unless the
factory calls `messaging.WithAppName` itself, and so does the DEFAULT factory from a
`NewFactoryResolver` a caller built itself, since that exported constructor sets no app
name. It also carries a framework-minted `message_id` and a `timestamp`, both produced once
per logical publish and re-sent unchanged by every retry attempt of it, and a `type` — from
the declared `EventType` on a typed publish, from the ledger row's event type on a relayed
one, and absent on the raw bytes door, which declares no event type. Then a `content_type` the handle actually knows — `application/json`, `application/jose` when the handle seals the
event, or `application/octet-stream` for an outbox row whose `Payload` the caller handed over
as `[]byte`, which persists untyped. An outbox-relayed publish is the one exception to the
minted id: it carries the ledger row's own id instead. The streams lane
is untouched in the sense that matters here: it sets no AMQP message properties of its own,
its relay planning strips the framework's stamps like the AMQP lane's does, and it enforces
no shortstr byte limit, because nothing it publishes rides a shortstr.

`app_id` is unauthenticated provenance metadata — read it for tracing, dashboards and triage,
never as an authorization, routing-trust or identity input: any publisher on the bus can stamp
any string, and `user_id`, which the framework does not set, is the only field RabbitMQ
validates against the connection's authenticated user. Because it travels as an AMQP shortstr,
`app.name` is bounded at 255 bytes and a longer value fails config validation at startup; a
client you build yourself with `messaging.WithAppName` is judged per publish instead, and an
over-long value is refused with `messaging.ErrInvalidPublishDestination` rather than reaching
the frame.

RabbitMQ 4.3.0 denies `transient_nonexcl_queues` by default: a queue declared with both `Durable: false` and `Exclusive: false` gets the connection closed with a 541 instead of the queue created. The helpers above are unaffected — `NewQueue` defaults to `Durable: true` — but a hand-built `QueueDeclaration` using that transient shape needs the broker configured with `deprecated_features.permit.transient_nonexcl_queues = true`, which is what GoBricks' own RabbitMQ test container sets.

**Key Helpers:** `DeclareTopicExchange()`, `DeclareDirectExchange()`, `DeclareQueue()`, `DeclareBinding()`, `DeclareTypedPublisher[T]()`, `DeclareConsumer()`

**Exchange types:** a direct exchange routes on an exact routing-key match, for example a
`<domain>.commands` exchange. A hand-built `ExchangeDeclaration` names its `Type` with `messaging.ExchangeTypeDirect`,
`messaging.ExchangeTypeTopic`, `messaging.ExchangeTypeFanout` or `messaging.ExchangeTypeHeaders`, or with an `x-` plugin type
such as `x-delayed-message`. `Declarations.Validate()` refuses any other `Type` at startup, and
that includes an empty or wrong-case one. The error names the exchange and the type (ADR-116).

**Publishing** uses the handle from the declaration and the tenant-aware client:
`m.issuanceCreated.Publish(ctx, client, evt)`, where `client` comes from `deps.Messaging(ctx)`.
The handle carries the declared exchange, routing key, default headers and delivery flags, so the
call site never re-spells them; it JSON-marshals `evt` and is itself never written after
declaration, hence safe to share across goroutines and tenants. The declared headers are copied
one level deep, so keep those values scalars: a nested map or slice stays shared with the caller,
and writing to one races with every publish and reaches every tenant. A marshal failure publishes nothing and comes back wrapped; every
other error is the client's own, returned unwrapped. A named exchange must be declared or
`Validate` fails startup; the default exchange `""` is the exception — AMQP builds it in, so a
publisher declared with `Exchange: ""` and the queue name as its `RoutingKey` sends to that queue
directly and needs no exchange declaration. The routing key is then load-bearing, so a publisher
with both fields empty fails startup rather than publishing into a black hole.

**Re-declaring one queue name is allowed when the shapes are compatible.** Two declarations of the same queue *merge*: the four flags (`Durable`, `AutoDelete`, `Exclusive`, `NoWait`) must be equal, and any `Args` key they share must carry the same value; the union of their `Args` is what reaches the broker. So `DeclareQueueWithDLQ("orders.events.queue", nil)` and `DeclareQueue("orders.events.queue")` from two different modules now compose, instead of whichever ran last silently dropping the other's dead-letter args — declaration order across modules is invisible at any single call site, and the pre-merge behavior could revert a queue to dropping failed deliveries with no error and no WARN. Incompatible shapes (a differing flag, or one `Args` key with two values) keep the first declaration and fail startup with a single aggregate error naming every conflict:

```text
declaration validation failed: conflicting queue declarations (2 conflict(s)) — declarations merge only when compatible; align the call sites (DeclareQueueWithDLQ and DeclareQueue on one name must agree)
queue "orders.events.queue": Args["x-dead-letter-exchange"] kept "orders.dlx" vs rejected ""
queue "payments.events.queue": Durable kept "true" vs rejected "false"
```

`kept` is the incumbent — the declaration still in effect — and `rejected` is the one that was refused, so the message says which of the two call sites won. Repeats of one disagreement collapse: the count enumerates distinct conflicts, not rejected declarations.

Two caveats on `Args`. Values are compared with `reflect.DeepEqual`, which is **type-sensitive**: `int(1)` and `int64(1)` are a conflict, not a match, so give one `Args` key the same Go type at every call site. And the contested values are rendered into the startup error, which the framework logs — `Args` is broker topology, so never put credentials, tokens, or PII there.

**Re-declaring one exchange name follows the same rule.** Two declarations of the same exchange *merge*: `Type` and the four flags (`Durable`, `AutoDelete`, `Internal`, `NoWait`) must be equal, and any `Args` key they share must carry the same value; the union of their `Args` is what reaches the broker. `Type` is compared first, because it is the field the broker routes on and the one `DeclareQueueWithDLQ`'s fanout dead-letter exchange collides over — see [ADR-118](adr_118_exchange_redeclaration_conflicts.md) for why registration order used to decide that type and what it cost. An incompatible pair now keeps the first declaration and fails startup with a single aggregate error naming every conflict:

```text
declaration validation failed: conflicting exchange declarations (2 conflict(s)) — declarations merge only when compatible; align the call sites (DeclareQueueWithDLQ's fanout DLX and DeclareTopicExchange/DeclareDirectExchange on one name must agree)
exchange "orders.events.queue.dlx": Type kept "fanout" vs rejected "topic"
exchange "payments.events.exchange": Durable kept "true" vs rejected "false"
```

`kept` and `rejected` read exactly as they do for queues, and repeats of one disagreement collapse the same way. Both `Args` caveats above apply unchanged: `reflect.DeepEqual` is type-sensitive, and the contested values reach a logged startup error, so exchange `Args` must carry no credentials, tokens, or PII. Several primary queues sharing one DLX (via `DeadLetterSpec.Exchange`) stay silent — that repeat is identical.

A compatible repeat that only *adds* `Args` still changes what reaches the broker, because the union is what is declared. A broker that already holds that exchange refuses the new arguments with `PRECONDITION_FAILED`, which [ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md) skips until the process restarts. Drop the added `Args` where the argument is not actually required; where it is, follow the controlled migration in [migrations.md](migrations.md) `[C66.7]`. Do **not** simply delete and recreate the exchange: `exchange.delete` takes its bindings with it, and a publish made after the exchange is recreated but before its bindings are restored is unroutable and silently discarded, since `mandatory` defaults to `false`.

Bindings are unaffected: `RegisterBinding` still appends every declaration it is given (two identical bindings both reach the broker; neither replaces the other).

**For verbose before/after comparison**, see [messaging/declarations.go](../messaging/declarations.go)

### External exchanges

An exchange another service owns is referenced, not declared. `DeclareExternalExchange(name)`
records the name; it satisfies reference validation for bindings and typed publishers exactly as a
locally declared exchange does, and this service never creates it:

```go
// Another service owns billing.events and declares its shape.
billing := decls.DeclareExternalExchange("billing.events")
queue := decls.DeclareQueue("orders.invoices")
decls.DeclareBinding(queue.Name, billing.Name, "invoice.*")
```

The name is all there is to give. Every declare pass — the startup pass and each redeclare pass on
a new channel generation ([ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md)) — verifies it
with `exchange.declare` `passive=true`, and RabbitMQ ignores every field but the name on a passive
declare, so a type, a flag or an `Args` key on an external declaration would be a value nobody
reads. `Validate()` refuses one that carries any of them, naming every field set. The same name
declared locally *and* marked external is refused too, under its own header — no shape can be
aligned, so the remedy is to drop one call site:

```text
declaration validation failed: conflicting exchange declarations (1 conflict(s)) — a name is either declared by this service or marked external with DeclareExternalExchange, never both; drop one call site
exchange "billing.events": declared locally and marked external in the same declaration set
```

**What it buys, and what it does not.** The owner's shape is never raced: this service sends no
shape, so the owner's later declare of the real exchange still succeeds where a duplicated
declaration would have met `PRECONDITION_FAILED`. A passive declare needs no `configure`
permission, so the broker user can be scoped to the entities this service really owns. But
verification is **existence only** — a type or durability mismatch against the owner's exchange is
not detectable passively and is not detected. For a *binding* the passive step adds nothing
`queue.bind` does not already answer; it is the publisher-only service that gains a check it did
not have, whose first publish would otherwise be the check.

**When it is missing.** The broker answers 404 and closes the channel. At startup that ends the
declare pass and the error carries the broker's own reply code and text; a consumer-declaring
service aborts startup. After a reconnect the pass ends and the next channel generation retries it,
after the [re-open backoff](#topology-redeclare-and-consumer-re-subscribe) while it stays missing.
Nothing external reaches ADR-113's skip-until-restart set, and no code enforces that: a passive
declare answers declare-ok or 404, never `PRECONDITION_FAILED`, so the skip set has nothing to hold
and ADR-113's one rule still covers the step. See
[ADR-119](adr_119_external_exchange_passive_verification.md).

#### Startup wait

Two services that release independently have no ordering guarantee between them, so a consumer
starting before the service that owns its external exchange is ordinary rather than exceptional.
`messaging.declare.externalwait` (duration, default `0`, env `MESSAGING_DECLARE_EXTERNALWAIT`) buys
that case a bounded wait: on a 404 the control-plane startup pass is re-run with backoff — the first
gap is `min(1s, externalwait/4)`, doubling to a 5s ceiling, so a short budget still gets several
attempts instead of spending itself asleep — until it succeeds or the wait elapses. A service whose exchange appears
in time starts consuming with no restart; one whose exchange never appears aborts with the broker's
own 404 naming it. `0`, the default, aborts at once.

The wait may only **delay an abort that would otherwise happen; it never introduces one**. So a
publisher-only service is not held at startup — it warns and continues on this failure regardless —
and a per-tenant lazy pass never waits, since it fails one request and the next re-runs the pass.
Only a 404 is retried, which is a separate legibility call: it is the one refusal that plausibly
converges. Note the cost of setting this key: a **mistyped** external exchange name never converges
either, so it spends the whole budget before aborting. See
[ADR-119](adr_119_external_exchange_passive_verification.md).

#### Reference errors

A binding, consumer or publisher that names an entity absent from the declaration set now fails
with an error naming that entity and stating the broker was not contacted:

```text
binding references exchange "billing.events", absent from this declaration set (a local check; the broker was not contacted): declare it, or mark it external with DeclareExternalExchange when another service owns it
```

## Consumer Registration Best Practices

### CRITICAL: Deduplication Rules

GoBricks enforces **strict deduplication** to prevent message duplication bugs. Each unique `queue + consumer_tag + event_type` combination must be registered exactly once:

```go
func (m *Module) DeclareMessaging(decls *messaging.Declarations) {
    decls.DeclareConsumer(&messaging.ConsumerOptions{
        Queue:     "events.queue",
        Consumer:  "discover-pending",
        EventType: "discover-pending-events",
        Handler:   m.discoverHandler,
    }, nil)

    decls.DeclareConsumer(&messaging.ConsumerOptions{
        Queue:     "events.queue",
        Consumer:  "process-batch",  // Different consumer tag - OK
        EventType: "process-batch-events",
        Handler:   m.processHandler,
    }, nil)
}
```

**Common Mistakes:**

- Registering consumers in loops or conditional blocks (creates duplicates)
- Calling `app.RegisterModule()` multiple times for the same module
- Module registration errors are unrecoverable - MUST use `log.Fatal(err)` to handle

See the Troubleshooting section in [CLAUDE.md](../CLAUDE.md) for diagnosing duplicate consumer/module errors.

## Typed Consumers

> A `seal`-tagged event type engages field-level payload sealing from the typed doors and
> requires the `WithMeta` consumer; see [sealing.md](sealing.md).

`DeclareTypedConsumer` is the consumer mirror of `server.POST(hr, r, path, handler)`: it binds the message body to a struct, validates it against the same `validate` tags HTTP handlers use, and calls your function — so `json.Unmarshal`, the validation call, and the two error branches stop being copy-pasted into every `Handle`.

```go
type OrderCreated struct {
    OrderID  int64  `json:"orderId"  validate:"required"`
    Currency string `json:"currency" validate:"required,len=3"`
}

func (m *Module) DeclareMessaging(decls *messaging.Declarations) {
    exchange := decls.DeclareTopicExchange("orders.events")
    queue := decls.DeclareQueueWithDLQ("orders.events.queue", nil)
    decls.DeclareBinding(queue.Name, exchange.Name, "orders.*")

    messaging.DeclareTypedConsumer(decls, &messaging.ConsumerOptions{
        Queue:     queue.Name,
        Consumer:  "order-processor",
        EventType: "OrderCreated",
    }, m.svc.HandleOrderCreated) // func(context.Context, OrderCreated) error
}
```

`T` is inferred from the function, so it is never spelled out. `ConsumerOptions.Handler` must be nil — the helper builds the handler and panics at declaration time if one is already set (use `DeclareConsumer` for a hand-written `MessageHandler`). The queue argument is deliberately absent: declare the queue yourself, exactly as an untyped `DeclareConsumer(opts, nil)` does. A consumer naming a queue nobody declared surfaces at `Declarations.Validate()` as `consumer references queue "…", absent from this declaration set`, not at the call site.

`messaging.NewTypedHandler[T](eventType, fn)` builds the same adapter without registering anything, for a hand-assembled `ConsumerOptions`.

**Failure semantics.** Decode and validation failures return a `*messaging.PayloadError` before `fn` runs, and the worker loop nacks it WITHOUT requeue like any other handler error — which is right, since neither failure gets better on redelivery. Pair the queue with `DeclareQueueWithDLQ` so those messages park instead of being dropped. On a queue that dead-letters into a retry route instead, the nack repeats with no end, because a cap inside `fn` never runs: declare a refusal handler ([Settling a refused delivery](#settling-a-refused-delivery)). Discriminate the two with `errors.Is`:

```go
if errors.Is(err, messaging.ErrPayloadUndecodable) { /* malformed body */ }
if errors.Is(err, messaging.ErrPayloadInvalid)     { /* decoded, failed validation */ }
```

`fn`'s own error is returned **unwrapped**, so `errors.Is(err, ErrAlreadyProcessed)` against your own sentinels keeps working and never collides with the two above.

**No payload bytes in the error — and where that guarantee ends.** AMQP bodies carry partner PII/PCI, so `PayloadError.Error()` is composed from schema facts only: the event type, the stage, and the failing field namespaces. `Fields()` redacts every bracketed span (`Limits[4111111111111111]` → `Limits[*]`), because go-playground interpolates map keys verbatim. Both are safe to log. `Unwrap()` is **not** — it returns the raw decoder or validator error, which may quote a rejected literal, an offending byte, an unknown key, or a map key. It is the deliberate escape hatch; logging it is opt-in and on you.

The decode summary's field path is gated on the payload type, not on the error: a decoder reports a *map* destination's path with the input key in it (`limits.<key>`, from Go 1.27), and a `json.Unmarshaler` or `encoding.TextUnmarshaler` field's path with whatever that method decoded into. So if a map, an interface (including `any`), or either unmarshaler interface — `time.Time` included — is reachable from `T`, the summary drops the path and reports only the wanted type and byte offset. A `T` free of all three keeps the field name.

```text
messaging: decode failed for event "OrderCreated": json: type mismatch at field "orderId" (want int64, offset 15)
messaging: decode failed for event "LimitsUpdated": json: type mismatch (want int, offset 47)
messaging: validate failed for event "OrderCreated" (fields: OrderCreated.Currency)
```

**Delivery metadata.** `DeclareTypedConsumerWithMeta` / `messaging.NewTypedHandlerWithMeta[T](eventType, fn)` are the metadata-carrying siblings of `DeclareTypedConsumer` / `NewTypedHandler`: `fn` is `func(ctx context.Context, payload T, meta messaging.Metadata) error`, with the same decode → validate → `fn` pipeline and failure semantics. `Metadata` exposes read-only accessors — `Headers() amqp.Table`, `EventType() string`, `Redelivered() bool`, `DedupKey() (messaging.DedupKey, error)`, `MessageID() string`, `DeathCount(queue, reason string) (int64, bool)` and `Sealed() (SealedEnvelope, bool)` — so a typed consumer can take the ledger key and wrap its body in `inbox.ProcessOnce`, the canonical composition for an outbox-fed consumer. `MessageID` returns the AMQP `message_id` property for a handler's own policy about an unstamped delivery; it is not a `DedupKey` replacement, and only `DedupKey`'s answer belongs at the ledger door. A `messaging.DedupKey` is a value carrying which door produced it — `String()` is its persisted spelling, `Sealed()` says whether the sealed typed door composed it — and the zero value is invalid. On a plain typed consumer `DedupKey` returns a WIRE key holding the `x-outbox-event-id` header once it passes the ledger grammar `^[A-Za-z0-9_-]{1,128}$`; when the delivery carries no such header at all it falls back to the AMQP `message_id` property under that same grammar, so a producer that follows the standard without being go-bricks is still dedupable. A header that is PRESENT but malformed is an error rather than a fall-through — the stamp is framework-written and the property caller-written, so a caller must not be able to shadow the stamp by spoiling it — and an error wrapping `messaging.ErrInvalidEventID` is returned when both sources are absent or the chosen one is malformed. `inbox.ProcessOnce` takes the `messaging.DedupKey` itself, not a string, and judges it by PROVENANCE and then by VALUE: it refuses the zero key, admits every wire key unbound, and admits a sealed key only when it EQUALS the bound key the sealed door stored on the current delivery's context. That is an equality on the key's `<SignFamily>:<jti>`, never a comparison of delivery identity — a redelivery of the same sealed message composes the same key and is admitted, while a sealed key whose value differs from the bound key is not. The grammar is not re-run there — a wire key passed it at construction, in `DedupKey` or in `messaging.WireDedupKey(id)`, the exported door for an id you source or compose yourself (it applies the grammar, wraps `ErrInvalidEventID` on refusal, and never yields a sealed key). `Sealed` answers per-consumer type: a plain typed consumer gets `(zero, false)` for every delivery, whatever the publisher wrote.

```go
// Same DeclareMessaging body as above, with this call REPLACING the
// DeclareTypedConsumer one — the same queue + consumer tag + event type twice
// panics at startup. m.inbox is deps.Inbox, captured in Init; DeclareMessaging
// receives only decls.
messaging.DeclareTypedConsumerWithMeta(decls, &messaging.ConsumerOptions{
    Queue:     queue.Name,
    Consumer:  "order-processor",
    EventType: "OrderCreated",
}, func(ctx context.Context, evt OrderCreated, meta messaging.Metadata) error {
    key, err := meta.DedupKey()
    if err != nil {
        // No conforming id, no dedup key — processing here would repeat the
        // business write on every redelivery, so fail closed: the error is
        // nacked without requeue and the message parks on the DLQ.
        return err
    }
    return m.inbox.ProcessOnce(ctx, key, func(ctx context.Context, tx dbtypes.Tx) error {
        return processTx(ctx, tx, evt) // business write joins the dedup transaction
    })
})
```

**Mixed-queue variant.** A queue that also carries directly-published messages may have deliveries you want processed without dedup. A delivery with no stamp still has a ledger key whenever it carries a `message_id`, so an absent header does not imply an absent key — this path is for the deliveries you have decided to process undeduped, not for every unstamped one. Let a demonstrably ABSENT header through — `if _, present := meta.Headers()[messaging.HeaderEventID]; !present { return process(ctx, evt) }` placed BEFORE the `DedupKey` call — processed without dedup, so that handler must be idempotent on its own. Keep the `err != nil` branch as is, for the reason given above. A handler that instead composes its own ledger id for those deliveries builds the key with `key, err := messaging.WireDedupKey(svc.LedgerID(evt))` and returns that error the same way — `ProcessOnce` takes no string. An outbox-only queue keeps the fail-closed default above.

**Headers are publisher-controlled.** AMQP headers come from whoever published the message, so on a queue fed by an exchange outside this service `meta.Headers()` is caller-supplied input — reading it is identification, not authorization. In the dedup shape above the publisher therefore picks the ledger key: replaying a known `x-outbox-event-id` makes `ProcessOnce` skip the handler and ACK (a silent drop), and novel ids each cost a ledger row until retention sweeps them. Dropping the stamp is not a third lever, because it is not an opt-out. Three outcomes, not two: no stamp plus a grammar-conforming `message_id` DEDUPS on that property; a malformed chosen source — a present-but-spoiled stamp, or a property outside the grammar — returns `ErrInvalidEventID`; neither present returns the same error. That error is a rejection, which is why the example returns it rather than processing, and why the mixed-queue variant is the deliberate opt-in. A publisher that sets `message_id` picks the ledger key as surely as one that sets the header, and AMQP obliges nobody to make it unique, so a producer reusing one across distinct events has those events skipped as duplicates — on the deliveries where the property is the SELECTED key, since a present stamp wins and a collision behind one changes nothing. Broker-side publish authorization is what bounds all three.

**Concurrency.** One adapter instance serves every worker of the consumer and every tenant replaying the declarations. It holds no mutable state and allocates a fresh payload per delivery, so the concurrency rules below apply unchanged: the default is `NumCPU * 4` workers, and `Workers: 1` still buys sequential processing when ordering matters. Your `fn` must be safe for concurrent use.

**Non-struct `T`** (`[]int`, `map[string]int`, a bare scalar) fails closed on the first delivery with `ErrPayloadInvalid` and no field list — go-playground validates structs only, and skipping validation silently would be worse.

## The handler's context

A handler's context holds what the delivery and the consumer established, and nothing else
([ADR-198](adr_198_consumer_context_root.md)):

| Value | Where it comes from |
| --- | --- |
| Tenant | The consumer's key on a per-tenant deployment; the delivery's `x-tenant-id` stamp under `messaging.tenancy: shared`; none on a single-tenant one |
| Request id and span parent | The delivery's own trace headers; a delivery that brings none gets a request id and a root span of its own |
| Action record, lease scope | One per delivery, installed by the pipeline |

Nothing of the context that started the consumer is in it. That matters most on a per-tenant
deployment, where a tenant's consumers start lazily from the HTTP request that first calls
`deps.Messaging(ctx)` for the tenant: that request's `auth.Principal`, request id, span and any
value of its own never reach a later delivery.

- **A message has no principal.** `auth.PrincipalFromContext` reports none in a handler. Code
  shared between an HTTP handler and a message handler takes the identity it acts for as an
  argument instead of reading it from the context.
- **Hold handler-wide values in the handler.** A value every delivery needs (a client, a
  feature flag, a clock) belongs in a field of the handler or in its closure, not in the context
  the consumers are started under. `Manager.EnsureConsumers` keeps nothing of the context it is
  given beyond the key it is given beside it, and `Registry.StartConsumers(ctx)` keeps the
  tenant on `ctx` and its cancellation.

## Message Error Handling

**IMPORTANT:** GoBricks uses a **no-retry policy** for failed messages to prevent infinite retry loops.

**Behavior:** All handler errors → Message nacked WITHOUT requeue (message dropped). Prevents poison messages from blocking queues. Rich ERROR logs + OpenTelemetry metrics track all failures.

**Panic Recovery:** Handler panics are automatically recovered and treated identically to errors:

- Panic recovered with stack trace logging
- Message nacked WITHOUT requeue (consistent with error policy)
- Service continues processing other messages
- Metrics recorded with panic error type
- Other consumers remain unaffected (panic isolation)

**Error Handling Pattern:**

```go
func (h *Handler) Handle(ctx context.Context, delivery *amqp.Delivery) error {
    var order Order

    // Validation errors → message dropped (no retry)
    if err := json.Unmarshal(delivery.Body, &order); err != nil {
        return fmt.Errorf("invalid message format: %w", err)
    }

    // Business logic errors → message dropped (no retry)
    if err := h.orderService.Process(ctx, order); err != nil {
        return fmt.Errorf("processing failed: %w", err)
    }

    return nil // Success → message ACKed
}
```

**Observability:** ERROR logs ALWAYS include `queue`, `event_type`, `error`, `correlation_id` (the framework correlation ID) and `delivery_tag`. They include `amqp_correlation_id`, `message_id`, `routing_key` and `exchange` only when that field was both carried and accepted: these are the delivery's four identity fields — `amqp_correlation_id` and `message_id` are content-header properties the publisher sets, `routing_key` and `exchange` are `basic.deliver` envelope metadata the broker supplies — and they are validated once per delivery, since no header extractor reaches either kind. A field that fails is omitted from its log field, its span attribute and its own metric attribute; the derived `messaging.destination.name` is still emitted, with that segment empty, because it is always stamped. A line that dropped a field carries `identity_rejected: true`, and the failure and panic lines carry `delivery_tag` so the delivery stays identifiable. The handler still sees the raw `*amqp.Delivery` (ADR-070, C60.17). Each delivery opens a Consumer-kind span named `"<queue> receive"` and records `messaging.client.operation.duration` plus `messaging.client.consumed.messages` when it finishes — both carrying `error.type` when handling failed, so a failure is separable on the counter as well as the histogram (ADR-068). After ack or nack returns, the lane increments `messaging.settlement.total` with `lane=classic` and `outcome=acked`, `nacked`, or `failed`. The metric attributes are `messaging.rabbitmq.{exchange,routing_key,queue}`; spans name the routing key `messaging.rabbitmq.destination.routing_key`.

**Action record (ADR-192):** each delivery's outcome line — `Message processed successfully`, and the failure and panic lines above — is its action record, the consumer's counterpart of the HTTP access line. Beside `correlation_id` and `processing_time` it carries `log.type: action`, `result_code` (`INFO` on success, `ERROR` otherwise), `action` (`consume:<queue>`), `messaging.message.body.size`, the `tenant` the delivery ran under when it has one, and the handler's own `amqp_published`, `amqp_elapsed`, `db_queries` and `db_elapsed`. The texts and levels are unchanged. Unlike the access line, a WARN the handler logs does not raise `result_code`. Where the consumer's logger exports over OTLP, `log.type: action` exports the record at every `observability.logs.samplingrate`, one per consumed message; `log.level: warn` turns off the success records. A panic while writing the outcome line itself leaves that delivery with no record; it is still nacked. The streams lane writes records for failures only (see [streams.md](streams.md)).

**Best Practices:** Thorough handler testing, monitor ERROR logs with alerts, use trace IDs for manual replay.

**Breaking Change:** Previous behavior auto-requeued errors (infinite retry risk). New behavior drops failed messages with rich logging. Review handler error handling and set up monitoring.

### Dead-Lettering

Handler errors and panics nack without requeue. Without a dead-letter exchange
configured on the queue, that message is dropped (logged, but gone). Setting
`x-dead-letter-exchange` on the queue tells RabbitMQ to park the message on
that exchange instead of dropping it.

**`DeclareQueueWithDLQ` — the one-call form:**

```go
queue := decls.DeclareQueueWithDLQ("orders.queue", nil)
```

This declares a durable fanout exchange (`orders.queue.dlx`), a parking queue
(`orders.queue.dlq`) bound to it, and sets `x-dead-letter-exchange` on
`orders.queue` — the full route in one call. A fanout DLX is used
deliberately: a dead-lettered message keeps its original routing key, and a
direct/topic DLX whose binding key doesn't happen to match that routing key
silently drops the message on the floor instead of parking it. Fanout ignores
routing keys entirely, so the parking queue always receives it. Override the
derived names or set `x-dead-letter-routing-key` via `&messaging.DeadLetterSpec{
Exchange: "...", ParkingQueue: "...", RoutingKey: "..."}` as the second
argument. Inspect a parked message's `x-death` header (queue, exchange,
reason, count) for triage; `messaging.DeathCount` reads one entry's count (see
[Reading the x-death count](#reading-the-x-death-count)).

**Queue type — quorum by default, on both queues (ADR-106).** `DeadLetterSpec`
carries `QueueType`, applied as the `x-queue-type` argument to BOTH queues the
helper creates: the primary queue and the derived parking queue. An empty value —
which is what a `nil` spec and a `&messaging.DeadLetterSpec{}` both mean — resolves
to `messaging.QueueTypeQuorum`; `messaging.QueueTypeClassic` is honoured on both
queues. One field covers both sides deliberately: the primary decides whether a
failed message survives long enough to be dead-lettered, the parking queue whether it
survives after parking, and a route with one classic half is bounded by that half.
Neither half makes the HOP reliable: quorum replicates a queue's contents, but the
dead-letter republish keeps RabbitMQ's default `at-most-once` strategy, so a message can
still be lost between the two queues (opt into at-least-once below).

```go
queue := decls.DeclareQueueWithDLQ("orders.queue", &messaging.DeadLetterSpec{
    QueueType: messaging.QueueTypeClassic, // both queues classic; empty means quorum
})
```

**At-least-once dead-lettering — opt-in, quorum primary only (ADR-106 amendment).**
Setting `DeadLetterStrategy: messaging.DeadLetterStrategyAtLeastOnce` writes
`x-dead-letter-strategy=at-least-once` and `x-overflow=reject-publish` on the PRIMARY
only: both are source-queue properties, so the parking queue is left alone, and when
several primaries share one dead-letter exchange each carries its own strategy. The
broker then republishes a dead-lettered message with internal publisher confirms and
keeps it in the primary until the parking queue confirms it. Empty (a `nil` spec and
`&messaging.DeadLetterSpec{}` included) is the default: no argument is written and the
hop stays at-most-once. Any other value, the literal `"at-most-once"` included, is a
`Validate` error, because the broker treats an explicit at-most-once argument and an
absent one as inequivalent.

```go
queue := decls.DeclareQueueWithDLQ("orders.queue", &messaging.DeadLetterSpec{
    DeadLetterStrategy: messaging.DeadLetterStrategyAtLeastOnce, // primary only
})
```

The broker accepts a quorum queue with the strategy but no `x-overflow`, or with
`reject-publish-dlx` (which quorum queues do not support), and silently falls back to
at-most-once with only a warning in its log. So `Validate` judges each opted-in primary
on its FINAL declaration, after any `d.Queues[name].Args` edit, and refuses it by queue
name and argument key when its `x-dead-letter-strategy` is no longer `at-least-once`,
when it is not quorum (`QueueTypeClassic`, or a classic type already in its `Args`), or
when its `x-overflow` is anything other than exactly
`reject-publish` — absent, `drop-head` or `reject-publish-dlx`.

- **Prerequisite:** RabbitMQ ≥ 3.10 with a quorum primary. The `stream_queue` feature
  flag is Required from 3.11.0, so it matters only on a 3.10.x broker that never
  enabled it.
- **Costs:**
  - Dead-lettered messages stay in the primary until the parking queue confirms them,
    and they count toward its limits.
  - The broker's internal dead-letter consumer keeps message bodies in memory.
  - The parking queue can receive duplicates.
  - With a length limit set, `reject-publish` makes the broker NACK publishes to the
    primary, which framework publishers surface as `ErrPublishNacked`.
  - With an unroutable dead-letter exchange, messages pile up in the primary instead
    of being dropped.
- **Adopting it on an existing primary fails startup.** The framework redeclares the
  queue on every startup, and the broker refuses the new arguments with
  `406 PRECONDITION_FAILED` (inequivalent arg). Two remedies: drain and recreate the
  primary, or leave the field empty and apply an operator policy instead
  (`dead-letter-strategy=at-least-once`, `overflow=reject-publish`, applied to quorum
  queues), which takes effect without a redeclare. Pick one door per queue: `Args`
  added later override the policy and fail the redeclare again.

An `x-queue-type` already on the queue wins — the helper sets the argument only on a
queue that does not carry one, so the raw-`Args` route below (including
`decls.Queues["orders.queue.dlq"].Args["x-queue-type"]`) is never overwritten and is
how you give the two halves of one route different types: pre-setting the argument on
one queue leaves the other at the spec's resolved value, so a quorum primary with a
classic `.dlq` is reached by registering `NewQueue("orders.queue.dlq")` with
`x-queue-type: classic` before the helper runs. A `QueueType` that is
neither constant is a declaration-time validation error, not an argument forwarded
for the broker to reject. And because quorum queues do not support them, a queue
that resolves to quorum and is non-durable, auto-delete or exclusive, or carries
`x-max-priority` or `x-queue-mode` (lazy), is refused at declaration time naming the
conflict rather than reaching the broker and failing with `PRECONDITION_FAILED`
mid-startup. Both checks run where declarations are validated once, so per-tenant
replay is unchanged. Upgrading a deployment whose queues are already classic: see
[migrations.md](migrations.md) `[C64.12]` — the broker will not convert a queue's
type in place.

**Custom topology — the raw `Args` escape hatch:**

For DLX topology `DeclareQueueWithDLQ` doesn't fit (shared DLX across queues,
non-fanout exchange with a deliberately matching binding key, ...), set
`Args["x-dead-letter-exchange"]` directly and declare/bind the DLX and parking
queue yourself:

`Declarations.RegisterQueue` deep-copies `Args` at registration — and
`decls.DeclareQueue(name)` registers immediately — so `Args` must be set on the
declaration **before** registering:

```go
decls.DeclareTopicExchange("orders.dlx")
decls.DeclareQueue("orders.dlq")
decls.DeclareBinding("orders.dlq", "orders.dlx", "#") // "#" parks every key; "" would not
q := messaging.NewQueue("orders.queue")
q.Args["x-dead-letter-exchange"] = "orders.dlx" // failed deliveries park here
decls.RegisterQueue(q)
```

When another service owns the DLX and its parking queue, replace the first three
lines with `decls.DeclareExternalExchange("orders.dlx")`.

For a queue already registered elsewhere, mutate the stored copy instead:
`decls.Queues["orders.queue"].Args["x-dead-letter-exchange"] = "orders.dlx"`.

`Validate()` reads the stored `x-dead-letter-exchange` (X) and
`x-dead-letter-routing-key` (K), mutations included, and fails startup naming
every queue whose route the set shows cannot park (ADR-142):

- X absent from the set — declare it, or mark it external with
  `DeclareExternalExchange` when another service owns it;
- a fanout, direct or topic X with no binding — declare the parking queue and
  binding, or let `DeclareQueueWithDLQ` own the route;
- a direct or topic X with K set and no binding matching K (equality for direct,
  `*`/`#` patterns for topic) — bind a matching key, or make X fanout;
- a direct or topic X with K unset whose bindings all use `""` — a dead-lettered
  message keeps its original key, so make X fanout (`RegisterExchange` with
  `Type: messaging.ExchangeTypeFanout`), bind a key the messages carry, or set K to
  a bound key.

X `""`, an external, `headers` or `x-` plugin X, an X with an `alternate-exchange`
argument, and non-string values are not judged. Migration: [migrations.md](migrations.md)
`[C72.13]`.

Args participate in RabbitMQ's declare-equivalence check: redeclaring an
existing queue with different args fails the channel with 406
PRECONDITION_FAILED. Values must be amqp091-supported types (string,
int/int64, bool, float64, nested `amqp.Table`, ...).

Both forms only shape topology (Tier 1).

### Reading the x-death count

`messaging.DeathCount(headers, queue, reason) (int64, bool)` returns the `count`
of the `x-death` entry whose `queue` and `reason` both match, so a handler on a
hand-built retry route can bound redelivery itself; a typed consumer calls
`meta.DeathCount(queue, reason)` on its `Metadata`. It returns `(0, false)` when
the header is absent or not an array, no entry matches, or the first matching
entry's count is missing, negative or not an integer, and it never panics. The
reasons RabbitMQ writes are `messaging.DeathReasonRejected` (a nack without
requeue, which is what a handler error sends), `DeathReasonExpired`,
`DeathReasonMaxLen` and `DeathReasonDeliveryLimit`.

```go
if n, ok := meta.DeathCount("orders.work", messaging.DeathReasonRejected); ok && n >= 5 {
    // park or drop instead of cycling again
}
```

Observed on RabbitMQ 4.4 (the integration suite's broker), classic and quorum
work queues alike: `x-death` decodes as `[]any` of `amqp.Table`, most recent
entry first, one entry per (queue, reason) with `queue`, `reason`, `exchange`,
`routing-keys`, `time` and an `int64` `count` that grows 1, 2, 3 across
nack → retry-queue TTL → work-queue cycles. The header is publisher-writable: a
message published with a forged `x-death` reaches its first consumer untouched,
though the broker drops every forged entry once it dead-letters the message
from a classic or quorum queue. A
cap built on it bounds honest redelivery and is not a security control. Classic
AMQP lane only; stream messages carry no `x-death`. The framework builds no
retry topology and enforces no cap — the retry-queue helper is tracked in
[#1549](https://github.com/gaborage/go-bricks/issues/1549).

### Settling a refused delivery

A cap read in the handler bounds only the deliveries the handler sees. The framework refuses
some before any consumer code runs, and nacks each without requeue:

- an unusable tenant stamp under shared tenancy (missing on a consumer that needs one, not a
  string, or off the tenant-ID grammar);
- a typed consumer's decode or validation failure;
- a sealed consumer's open refusal.

With `DeclareQueueWithDLQ` that nack parks the message. On a retry route it is one more lap, with
no end, because the handler and its cap never run. `ConsumerOptions.OnRefused` is the consumer
code that does run for such a delivery ([ADR-197](adr_197_consumer_refusal_handler.md)):

```go
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:     "orders.work",
    Consumer:  "orders",
    EventType: "order.created",
    Handler:   handler,
    OnRefused: func(ctx context.Context, delivery *amqp.Delivery, cause error) error {
        // A sealed delivery this service cannot open YET takes another lap, under
        // the cap the handler keeps. Every other refusal is final: park it now.
        if openableLater(cause) {
            if laps, _ := messaging.DeathCount(delivery.Headers, "orders.work", "rejected"); laps < maxLaps {
                return cause // nacked without requeue: one more lap
            }
        }
        return parkRefused(ctx, delivery, cause) // nil acks; an error nacks without requeue
    },
}, queue)

func openableLater(cause error) bool {
    var seal *messaging.SealOpenRefusedError
    return errors.As(cause, &seal) && (seal.Recoverable || seal.Code == "SEAL_KEY_RESOLUTION")
}
```

- **Return nil** when the consumer disposed of the delivery (parked a copy, or chose to drop it):
  the framework acks. The delivery is still reported as a failure, on an ERROR line
  `Message refused before its handler - settled by the refusal handler`.
- **Return an error, or panic**, and it is nacked without requeue, as with no refusal handler.
  Returning `cause` itself keeps its error type on the consume metric. An error that wraps
  `cause` is reported as it is: it still matches `cause` with `errors.Is`, but the metric names
  the wrapper's type.
- **`cause`** matches `messaging.ErrTenantStampUnusable` for a stamp refusal and is the
  `*messaging.PayloadError` for a typed or sealed one (`errors.As`, or `errors.Is` against
  `ErrPayloadUndecodable`, `ErrPayloadInvalid`, `ErrPayloadOpenRefused`).
- **No tenant from the delivery.** Where tenant stamps are read, under shared tenancy, the
  context carries no tenant for any refusal, so `deps.DB(ctx)` and the other per-tenant
  accessors fail. That holds for a typed or sealed refusal too: the door ran under the stamp
  and turned the delivery away, so nothing has vouched for that tenant. A per-tenant consumer
  reads no stamp, and its refusal handler keeps the consumer's own tenant.
- **Not every sealed refusal is final.** A delivery signed with a key generation this service
  has not been given yet (`SealOpenRefusedError.Recoverable`, the rotation-lag case) or refused
  on a key-resolver fault (`Code` `SEAL_KEY_RESOLUTION`) can open on a later lap. Return an error
  for those, under a `DeathCount` cap as above. Disposing of one drops a message that was about
  to become readable.
- **SECURITY:** the delivery still holds the refused `x-tenant-id` value, which is
  producer-written and unauthenticated. Do not log it or put it in an error, and drop the header
  from any copy published onward: the publish doors refuse a caller-supplied stamp. That copy then
  carries no stamp at all. Mark it as refused (a header of your own naming the cause), and never
  redrive it onto the queue of a `TenantOptional` consumer, which would run it as a tenant-less
  event.
- It runs once per refused delivery, is never retried, and must be safe for concurrent use. A
  delivery that is nacked and comes back is refused again, so a park must tolerate a repeat. Under
  `AutoAck` it still runs, and its return decides only what is logged.
- A typed handler wrapped in a `MessageHandler` of your own is your code: an error it returns is
  not a refusal. Declare the consumer through `DeclareTypedConsumer` or
  `DeclareTypedConsumerWithMeta` for its payload refusals to reach `OnRefused`.

A consumer that declares no refusal handler is unchanged, so on a retry route it still loops on
a refused delivery. Classic AMQP lane only: a refused stream delivery leaves its offset
uncommitted and a later success commits past it.

## Stream Queues (AMQP lane)

A RabbitMQ **stream** is an append-only replicated log rather than a classic
queue: reads are non-destructive, so acking never deletes anything and each
consumer picks its own start position in the log. This lane speaks ordinary
AMQP 0.9.1 over the existing broker connection (port 5672) — no extra port, no
extra dependency.

**Declaring:**

```go
decls.DeclareStreamQueue("orders.events", &messaging.StreamQueueSpec{
    MaxAge:              7 * 24 * time.Hour, // x-max-age, whole seconds (floors at 1s)
    MaxLengthBytes:      10 << 30,           // x-max-length-bytes
    MaxSegmentSizeBytes: 500 << 20,          // x-stream-max-segment-size-bytes
})
```

A `nil` spec declares the stream with broker-default retention. Zero-valued
fields are omitted, so each retention arg is opt-in.

**Consuming** — pick the start position with the `x-stream-offset` consumer
argument:

```go
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:     "orders.events",
    Consumer:  "orders-projector",
    EventType: "order.created",
    Handler:   handler,
    AutoAck:   false,
    Args:      map[string]any{"x-stream-offset": "first"},
}, nil)
```

Legal `x-stream-offset` values: `"first"`, `"last"`, `"next"` (the broker
default when the arg is absent), an absolute offset (`int`/`int64` ≥ 0), a
`time.Time`, or an interval string such as `"7D"`. Each delivery carries its own
position in `delivery.Headers["x-stream-offset"]`.

An `int` offset is safe up to the platform's `int` range: AMQP encodes a Go
`int` as a 32-bit field, so the framework widens it to `int64` before it reaches
the broker. Without that, an offset past 2³¹ — the range a high-throughput
stream actually reaches — would truncate silently, and `1 << 32` would arrive as
`0` and replay the whole stream. Go's `int` is itself 32-bit on some platforms,
where such a value cannot be held at all and no widening can recover it, so use
`int64` for offsets beyond 2³¹.

**Startup validation** — `Declarations.Validate` rejects, by name, five shapes
the broker would otherwise refuse with an opaque channel error:

1. A stream queue that is not durable.
2. A stream queue that is exclusive or auto-delete.
3. A stream consumer with `AutoAck: true` — streams require manual acks,
   because acks act as consumer credit.
4. An `x-stream-offset` on a consumer whose queue is not a stream queue (the
   broker would silently ignore it).
5. An `x-stream-offset` value on a stream queue that isn't a valid position
   (not `"first"`/`"last"`/`"next"`, a non-negative int, a `time.Time`, or an
   interval like `"7D"`).

**Resume on broker flap:** when the broker drops the delivery channel, the
supervisor re-subscribes one past the last offset it handed to the worker pool
instead of replaying the whole stream from the declared start position. This is
best-effort and session-local: messages already in flight may be redelivered,
and a **process restart** re-attaches at the declared offset. AMQP 0.9.1 has no
server-side offset tracking, so handlers must be idempotent — the framework-wide
consumer rule.

Consumer concurrency is unchanged in this lane (see below), so a stream consumer
that must preserve log order needs `Workers: 1`.

Server-side offset tracking, single active consumer, and super streams need the
native stream protocol (port 5552), which this lane does not cover — see
[streams.md](streams.md).

**Publishing** to a stream queue here goes through an exchange bound to it, like
any other queue. The native lane publishes to the stream directly instead, with
one synchronous broker confirmation per message and murmur3 partition routing on
a super stream — see [streams.md#publishing](streams.md#publishing).

## Multi-tenant consumption

The messaging kind has a **tenancy**, `messaging.tenancy`, with the same two values the ledgers
use (ADR-041, ADR-087):

```yaml
messaging:
  tenancy: per-tenant   # default; or: shared
  broker:
    url: ""             # set MESSAGING_BROKER_URL (GoBricks does not expand ${VAR} in YAML)
```

- **`per-tenant`** (the default, and the behavior every existing deployment already has): one
  client per tenant, resolved from `multitenant.tenants.<id>.messaging` or the resource source and
  replayed lazily. Nothing below applies — the replay key already tells a consumer which tenant it
  is serving.
- **`shared`**: the whole kind resolves on the **control-plane key**. Declared consumers replay
  once at boot, `deps.Messaging(ctx)` returns the control-plane publisher with no tenant required,
  and the tenant travels per message instead.

Under `multitenant.enabled: false`, `shared` is a no-op: single-tenant already resolves the one
key, so the two values behave identically and a config can move between environments unchanged.

### The tenant stamp

Under shared tenancy the tenant travels as the **`x-tenant-id` tenant stamp** — an AMQP 0.9.1
header on the classic lane, an AMQP 1.0 application property on the streams lane, the same entry
either way.

**The framework is its only writer.** Every publish through `deps.Messaging(ctx)` — and the outbox
relay — stamps the tenant from the publishing context. A caller that sets `x-tenant-id` itself gets
a publish error, `messaging.ErrTenantStampConflict` (re-exported as
`streams.ErrTenantStampConflict`, the same value, so `errors.Is` holds across lanes). A value equal
to the one the framework would have written is refused too: guessing right is still claiming a
field the caller does not own.

**The stamp is checked on write as on read.** A publish whose context tenant (or, with none, the
client's pool key) fails the tenant-ID grammar `^[a-z0-9-]{1,64}$` returns an error wrapping
`multitenant.ErrInvalidTenantID`, carrying the byte length and never the value, and nothing is
sent: the classic and streams lanes, the typed and sealed doors, and outbox `Publish` all refuse
it before the wire or the ledger. The grammar is fixed
([ADR-162](adr_162_tenant_id_grammar_is_fixed.md)), so a consumer on another service never
receives a stamp it would refuse. A control-plane publish with no tenant carries no stamp and is
not judged.

**The consumer reads it back automatically.** Before the handler runs, the delivery pipeline both
lanes share reads the stamp, validates it against `multitenant.DefaultTenantIDPattern()`
(`^[a-z0-9-]{1,64}$`), and puts the tenant in the handler's context — so `deps.DB(ctx)`,
`deps.Cache(ctx)` and `multitenant.TenantID(ctx)` all resolve the right tenant with no handler
code at all:

```go
func (h *OrderHandler) Handle(ctx context.Context, delivery *amqp.Delivery) error {
    tenant, err := multitenant.TenantID(ctx)   // errors.Is(err, multitenant.ErrNoTenant) when none
    if err != nil {
        return err
    }
    db, err := h.deps.DB(ctx)                  // already this tenant's database
    ...
}
```

### Fail closed

A delivery whose stamp is **missing or malformed never reaches the handler**. The classic lane
nacks it without requeue (dead-lettered if the queue declares a DLQ); the streams lane leaves its
offset uncommitted. The failure line names the reason and the byte length and **never the value**,
because the stamp is producer-written and arrives unauthenticated.

On a queue that dead-letters into a retry route the nack repeats with no end. A consumer there
declares a refusal handler; see [Settling a refused delivery](#settling-a-refused-delivery). The
failure line then also carries whatever error that handler returns, so the handler must keep the
stamp value out of its errors.

A consumer whose events legitimately belong to no tenant — a control-plane consumer — opts out:

```go
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:          "platform.audit",
    Consumer:       "audit-writer",
    EventType:      "platform.audit",
    Handler:        auditHandler,
    TenantOptional: true,   // an ABSENT stamp is fine; a malformed one is still refused
})
```

`TenantOptional` relaxes only absence. A stamp that is present but unusable — a non-string, a value
outside the grammar, or one written as nil — is refused for every consumer.

### Configuration rules

- A `multitenant.tenants.<id>.messaging` block beside `messaging.tenancy: shared` **fails check**:
  nothing would ever read it.
- The root `messaging:` block is **legal beside static tenants** under shared tenancy — it is the
  control-plane broker.
- Stream consumption is refused only under **per-tenant** tenancy; `shared` admits it
  ([streams.md](streams.md)).

### What the stamp is not

The stamp is **identification, not authorization** — ADR-039's rule one layer down. Any producer
with publish rights to the queue can write any syntactically valid tenant id, so under
`messaging.tenancy: shared` **the queue's publish ACL is the tenant-isolation boundary**. The
framework tells you which tenant a message claims to be for; the deployment decides who may claim
it. Tenant existence is proven at the first `deps.DB(ctx)`, so an unknown tenant fails as a handler
error rather than being silently accepted.

## Consumer Concurrency (v0.17+)

**Breaking Change (v0.17.0):** Default worker count changed from 1 to `runtime.NumCPU() * 4` for optimal I/O-bound performance (20-30x throughput improvement).

**Smart Auto-Scaling:**
GoBricks automatically configures `Workers = runtime.NumCPU() * 4` to handle blocking I/O operations (database queries, HTTP calls, file operations). The 4x multiplier ensures CPU utilization while threads wait on I/O.

**Configuration:**

```go
// Auto-scaling (default): Workers = NumCPU * 4, PrefetchCount = Workers * 10
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:     "orders",
    Consumer:  "processor",
    EventType: "order.created",
    Handler:   handler,
}, queue)
// 8-core machine: 32 workers, 320 prefetch

// Explicit sequential (for message ordering)
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:     "ordered.events",
    Consumer:  "sequencer",
    EventType: "event.sequence",
    Workers:   1,  // Sequential processing
    Handler:   handler,
}, queue)

// Custom high concurrency
decls.DeclareConsumer(&messaging.ConsumerOptions{
    Queue:         "batch.processing",
    Consumer:      "batch-worker",
    EventType:     "batch.import",
    Workers:       100,          // Explicit
    PrefetchCount: 500,          // Explicit
    Handler:       handler,
}, queue)
```

**Thread-Safety Requirements:**

- Handlers MUST be thread-safe (no shared mutable state without locks/atomic operations)
- Database pools MUST be sized: `MaxOpenConns >= NumCPU * 4 * NumConsumers`
- External APIs: Add semaphore for rate limit enforcement if needed
- Test with `go test -race` to detect data races

**Resource Safeguards:**

- Workers capped at 200 per consumer (prevents goroutine explosion)
- PrefetchCount capped at 1000 (prevents memory exhaustion)
- Caps are applied silently (no warning is currently logged when a value is reduced)

**Performance Impact (8-core machine, 100ms handler):**

| Version | Workers | Throughput | Speedup |
| --- | --- | --- | --- |
| v0.16.x | 1 | 10 msg/sec | Baseline |
| v0.17.0 | 32 | 320 msg/sec | **32x** |

**When to Override Defaults:**

- **Workers=1**: Message ordering required (events must be processed sequentially)
- **Workers>NumCPU*4**: Very slow handlers (>1s per message) or high throughput needs
- **Workers<NumCPU*4**: CPU-bound handlers (rare - most handlers are I/O-bound)

**Observability:**

- Startup logs include `workers` and `prefetch` counts
- Each worker logs with `worker_id` for debugging
- OpenTelemetry metrics track per-consumer throughput

## Messaging Reconnection Defaults

GoBricks applies production-safe AMQP reconnection defaults unconditionally at startup — even when
`messaging.broker.url` is unset (multi-tenant deployments rely on this: per-tenant clients and
cross-field validators like the outbox `publishtimeout` guards read these effective values):

| Setting | Default | Purpose |
| --------- | --------- | --------- |
| `reconnect.delay` | 5s | Full-jitter backoff base and stability window: a redial after a connection up at least this long waits `U[0, delay)` (an upper bound, not a minimum spacing), and the registry client's channel is replaced at once after staying open this long |
| `reconnect.reinitdelay` | 2s | Delay after a channel that failed to open; one that opened and then closed is replaced at once, or paced by `reconnect.delay` on the registry's client |
| `reconnect.resenddelay` | 5s | Delay before resending failed messages |
| `reconnect.connectiontimeout` | 30s | Per-publish broker confirmation (ACK/NACK) timeout |
| `reconnect.readytimeout` | 5s | Bound on each wait a publish makes for a not-ready client: before it begins, and in any attempt that finds the client between channels (see below) |
| `reconnect.maxpublishattempts` | 5 | Max publish attempts before returning `ErrPublishRetriesExhausted` (see below) |
| `reconnect.maxdelay` | 60s | Cap of every backoff ladder: dial failures, and connections, or the registry client's channels, that close within `reconnect.delay` of opening |
| `messaging.publishtimeout` | unset (unbounded) | Aggregate bound on one whole publish — pre-flight plus the entire retry loop (see below). Spelled in full because it is the one key here that is NOT under `reconnect.` |
| `publisher.maxcached` | 50 single-tenant and multi-tenant `tenancy: shared` / unset multi-tenant `tenancy: per-tenant` (pool scales to `multitenant.limits.tenants`) | Maximum cached publisher channels, one cap across all keys |
| `publisher.idlettl` | 1h single-tenant and multi-tenant `tenancy: shared` / 10m multi-tenant `tenancy: per-tenant` | TTL for idle publisher channels |
| `publisher.cleanupinterval` | 2m | How often the idle-publisher cleanup goroutine runs |

The `publisher.idlettl` and `publisher.maxcached` defaults follow whether the publisher pool is
keyed per tenant: only `multitenant.enabled: true` with `messaging.tenancy: per-tenant` (or tenancy
unset) gets the shorter 10m TTL, to bound per-tenant publisher churn, and a cap that scales to the
tenant limit. Single-tenant and multi-tenant `tenancy: shared`, whose pool only ever holds the
control-plane key `""`, get 1h and 50 (see config/messaging_section.go: `applyMessagingDefaults`).
An explicit value always overrides either default.

**Override defaults** in `config.yaml`:

```yaml
messaging:
  reconnect:
    delay: 10s            # Larger backoff base and stability window
    maxdelay: 120s       # Higher backoff cap
  publisher:
    maxcached: 100       # More cached publishers for high-throughput
    idlettl: 2h          # Keep publishers longer than the default (1h, or 10m under multi-tenant per-tenant tenancy)
```

### Dial failures (`messaging.connection.dial.failures`)

Every failed dial is logged at ERROR and counted on `messaging.connection.dial.failures`, beside
`messaging.connection.create` and `.close`. The retry and its backoff are unchanged: the counter
only makes the loop visible. Its attributes are `messaging.system` and a bounded `failure.reason`:

| `failure.reason` | When |
| --- | --- |
| an AMQP reply code, `100`–`599` | the broker answered the dial with an `*amqp091.Error`: `403` for refused credentials, `530` for a refused vhost or a connection limit |
| `unknown` | everything else: DNS, TCP, TLS, or a URL the client cannot parse |

There is no tenant or URL attribute, so the series count stays bounded and no credential reaches a
metric. A steady `530` is usually a connection limit or a vhost permission, and is transient by
design: the client keeps retrying. Alert on the rate, not on a single increment.

### Bounded publish retries (`reconnect.maxpublishattempts`)

A publish through `Publisher[T].Publish` retries a failing publish — publish error,
broker NACK, a `Mandatory` publish the broker returned, or confirmation timeout — but the loop is **bounded** by
`reconnect.maxpublishattempts` (default 5). On exhaustion it returns
`messaging.ErrPublishRetriesExhausted` **wrapping the last cause**, so callers can classify the
failure.

The worst-case wall clock of one call **at default backoff settings** is
`readytimeout + maxpublishattempts × (readytimeout + connectiontimeout)` (**150s warm-client**,
**180s ceiling**). The confirmation-timeout path applies no extra backoff, so that product is
the timeout-path ceiling, not a mixed-mode estimate. A warm client skips the readiness
pre-flight (~0), so `5 × 30s = 150s`; a cold or mid-reconnect client can also burn the
full 5s `readytimeout`. A client that loses its channel again during the call can add up to
one more `readytimeout` to each attempt that finds it not ready, `5 × 5s = 25s` at most.
These figures leave out time queued for the client's publish slot and time in the socket
write itself; only the caller's deadline or `messaging.publishtimeout` bounds the wait for
the slot, and neither interrupts the write.

A publish-error retry waits `reconnect.resenddelay` (default 5s) between attempts —
up to `maxpublishattempts - 1` waits. At defaults that is 20s and does not outrun the
150s timeout-path figure. Raise `resenddelay` above `connectiontimeout` and the
publish-error path can exceed 150s/180s. NACK and return retries use the fixed 100ms
`nackBackoff`, which is not configurable.

When the caller's context carries a deadline and a confirmation timeout leaves less
budget than `connectiontimeout`, the retry loop does not arm another attempt — it returns
`context.DeadlineExceeded` (same `errors.Is` surface as a mid-wait expiry). A first
attempt, and a retry after a fast NACK or publish error, still start: a quick ACK can
finish inside a short deadline (HTTP handlers inherit `server.timeout.middleware`, 5s).
Callers with no deadline retry exactly as before — unless `messaging.publishtimeout`
gives them one.

### Aggregate publish bound (`publishtimeout`)

`messaging.publishtimeout` caps one whole publish. When set (> 0) the client derives a
context deadline of that duration covering the readiness pre-flight **and** the entire
retry loop, so a deadline-free caller — a scheduler job, an AMQP consumer handler — stops
riding the 150s figure above. It is layered under the caller's own deadline: the effective
bound is always the shorter of the two, and the deadline-aware retry skip described above
then does the rest.

```yaml
messaging:
  publishtimeout: 40s   # >= readytimeout + connectiontimeout (5s + 30s at defaults)
```

- **Unset or `0`** — unbounded, byte-identical to the behavior described above. The key is
  opt-in; no deployment acquires a deadline it did not configure.
- **Negative** — startup validation error.
- **Below `readytimeout + connectiontimeout`** — startup validation error naming all three
  keys. A shorter bound could truncate a healthy cold-path first attempt (readiness wait
  plus one confirmation) into a false failure, which for a retrying publisher means
  duplicate deliveries rather than a slow success — the same hazard
  `outbox.publishtimeout` refuses startup over.
- **Below `maxpublishattempts × connectiontimeout`** — accepted, with no warning. It
  deliberately lowers the effective retry count: the bound expires before the attempt
  ceiling is reached. That is the point of setting the key. At defaults, `40s` buys the
  pre-flight plus roughly one confirmation wait, not five.

The bound governs **waiting**, not an in-flight socket write: every cancellation-aware
wait on the publish path — the readiness pre-flight, the publish slot, and the retry
loop's confirmation and backoff waits — is bounded by the deadline; the socket write is
not. `amqp091-go`'s `PublishWithContext` checks the context once before it starts and
then performs a blocking write, so a broker that stops reading can hold **that one
publish** past the deadline until the write returns. The publishers queued behind it are
no longer held with it — the client's publish slot is acquired under the caller's
context, so each queued publisher is released at its own deadline with
`context.DeadlineExceeded`.
Within the client the deadline is observed at the next cancellation point: the
readiness pre-flight, the publish slot, the confirmation wait, and the retry-arming
guard. Size a hard end-to-end SLO with a transport-level control (a socket write
deadline or connection heartbeat), not this key alone.

Expiry surfaces as `context.DeadlineExceeded`, wrapping the last cause
(`ErrPublishNacked` / `ErrPublishUnroutable` / `ErrPublishConfirmTimeout`) exactly as a caller-supplied deadline
does, so nothing downstream has to distinguish the two.

The outbox relay keeps its own `outbox.publishtimeout` per-record wrapper; the two bounds
nest and the shorter one wins.

| Cause sentinel | Meaning |
| --- | --- |
| `messaging.ErrPublishNacked` | the broker received the message and returned `basic.nack` (a transient broker condition — disk alarm, mirror resync, failover; also how a missing exchange surfaces, since the broker closes the channel with a 404 and the reconnect fails the in-flight publish with a synthetic NACK — never a return) |
| `messaging.ErrPublishUnroutable` | a `Mandatory` publish the broker returned (`basic.return`) because no queue is bound to receive it, then ACKed |
| `messaging.ErrPublishConfirmTimeout` | no ACK/NACK arrived within `connectiontimeout` |

**A `Mandatory` publish the broker cannot route fails** (ADR-122). The broker answers it with
`basic.return` and then `basic.ack`. The client listens for the return on every channel, matches it
to the publish by `message_id`, retries the publish on `nackBackoff`, and after the last attempt
returns `ErrPublishRetriesExhausted` wrapping `ErrPublishUnroutable`. The retries ride out a
binding that a fresh channel's asynchronous redeclare (ADR-113) restores within the retry budget,
about `(maxpublishattempts − 1) × (round trip + 100ms)`, roughly 0.4s at the defaults; a longer
redeclare still fails the publish, and `reconnect.maxpublishattempts` is the key that widens the
window. Before ADR-122 the return was discarded and the ack reported
success. Each retry's WARN, metric reason and span event, and the terminal WARN and
`amqp.publish.exhausted` span event the last attempt records instead, are listed in
[ADR-122](adr_122_returned_mandatory_publish_fails.md). Without `Mandatory` (the default), the
broker drops an unroutable message and ACKs it, and the publish succeeds as before. The outbox
relay never publishes `Mandatory`.

`messaging.ErrInvalidPublishDestination` is refused **before** any of this. The exchange and routing key (basic.publish's
method frame) and every header key (the content-header frame beside
`CorrelationId`) are AMQP shortstrs, and amqp091 answers an over-long one with a
frame-write error by shutting down the whole `Connection` every publisher in the process shares —
so a publish carrying one is rejected up front, with zero channel attempts, no reconnect and no
retry: the frame is unwritable whatever the broker's state. The error names the field and its byte
length, never the value. The bound is 255 bytes (empty is legal), it is length only — the charset
is the *consume* side's rule, for a different reason (ADR-070) — and `Declarations.Validate`
applies the same bound at startup so an over-long declared name never reaches a publish.

> `messaging.ErrNotConnected` is **not** one of the wrapped causes above — it is returned directly
> by the [readiness wait](#cold-client-readiness-pre-flight-reconnectreadytimeout) below, and means
> "still not ready after the bounded wait," not "not connected right now." It is unwrapped until an
> attempt has failed, and wraps that attempt's cause afterwards.

Cancel / shutdown / deadline returns are also wrapped with the last cause, so a deadline that
fires after a NACK still reports `ErrPublishNacked` — **match with `errors.Is`, not `==`**
(`ErrNotConnected` included).
Between NACK or return retries the client waits a small cancelable `nackBackoff` (100ms) rather than
busy-spinning. These causes are informational for logging/observability; the outbox relay treats
**every** publish failure as a recoverable *connectivity* failure that retries and never parks —
NACK included, and likewise a raw `ErrNotConnected`, though the relay rarely sees one: it checks
`IsReady()` itself at the start of each cycle and routes a cold broker to its outage path
(advancing `retry_count` without attempting a publish at all). Only undecodable message
headers are poison — see
[outbox.md](outbox.md#retry--dead-lettering) and [ADR-033](adr_033_outbox_retry_count_status_parking.md).

> **Breaking change:** before this, a persistently-failing publish looped **forever** (returning
> only on cancel/shutdown/ACK). It now returns an error after `maxpublishattempts`. Direct
> publishers that relied on infinite blocking should handle the error; durable delivery should go
> through the outbox, which retries on its next cycle. See [migrations.md](migrations.md).

### Cold-client readiness pre-flight (`reconnect.readytimeout`)

`NewAMQPClient` starts connecting asynchronously and returns immediately — `IsReady()` only flips
true once the broker handshake and channel init finish. Before this pre-flight existed, the very
first publish against a freshly created (or mid-reconnect) client failed instantly with
`messaging.ErrNotConnected`, even though the client would have become ready a moment later
(issue #655).

A publish now runs a bounded, context-aware wait for readiness **before** entering the
retry loop described above. The wait polls every 100ms (the same cadence
`Registry.DeclareInfrastructure` uses) up to `reconnect.readytimeout` (default 5s):

- If the client becomes ready within the window, the publish proceeds normally into the retry loop.
- If `reconnect.readytimeout` elapses first, the publish returns the raw
  `messaging.ErrNotConnected` — the same unwrapped error **shape** pre-#655 callers received
  (only the timing changed: up to `readytimeout` instead of instant) — without consuming a
  `reconnect.maxpublishattempts` slot, since the wait happens entirely before the retry loop
  starts.
- If the context is canceled/deadlined, or the client is shutting down, while waiting, the
  pre-flight returns that error (`ctx.Err()` / `messaging.ErrShutdown`) instead.

An attempt inside the retry loop that finds the client between channels, for example while a closed
channel is being replaced, waits the same way before it publishes. Each attempt has one such wait
of up to `reconnect.readytimeout`, and it does not consume another attempt. When it expires, the
publish ends with `messaging.ErrNotConnected`.

There is no circuit breaker or single-flight coalescing at the client level: during a sustained
broker outage, every publish independently waits up to `min(readytimeout, ctx deadline)` before
failing — with `messaging.ErrNotConnected` when `readytimeout` expires first, or the ctx's own
error (`context.DeadlineExceeded` / `context.Canceled`) when the ctx deadline binds — so match
both when classifying. Prefer short ctx deadlines on latency-sensitive paths.

**Need fail-fast anyway?** Two working options:

- **Context deadline (preferred):** pass a `ctx` with a short deadline — the pre-flight is
  context-aware (third bullet above), so the effective wait is the *smaller* of the ctx deadline
  and `readytimeout`. This is the framework's context-first idiom, and the same deadline also
  bounds the publish attempts that follow.
- **Config:** set `reconnect.readytimeout` to a small positive value (e.g. `1ms`) for
  near-instant failure on a not-ready client.

> **Disabling the wait:** `reconnect.readytimeout: 0` in `config.yaml` is treated the same as
> leaving the key unset — like every other `reconnect.*` duration — and defaults to 5s. A
> **negative** value does not fall back to the default either: it fails startup with a validation
> error (`config_invalid: messaging.reconnect.readytimeout must be non-negative`). There is no
> way to reach a `readyTimeout <= 0` (the pre-#655 instant fail-fast) through the public API:
> `NewAMQPClient` always initializes it to the 5s default before applying `ClientOption`s, and
> `WithReadyTimeout` itself ignores non-positive values — the same guard `WithMaxPublishAttempts`
> applies to `reconnect.maxpublishattempts`' `<= 0` "unbounded retries" mode. Both zero-value
> sentinels are reachable only by building an `AMQPClientImpl` struct literal that bypasses
> `NewAMQPClient` — a dead end outside the `messaging` package: the fields are unexported, so only
> the package's own test suite can set them, and while a bare `&messaging.AMQPClientImpl{}` does
> compile externally, it is non-functional (nil unexported mutex and channels — the first method
> call panics). No *working* client with `readyTimeout <= 0` is constructible outside the
> `messaging` package. A custom `app.Options.MessagingClientFactory` supplying a
> different `AMQPClient` implementation sidesteps the concept entirely: it receives only
> `(url, log)`, so `reconnect.readytimeout` never reaches it.

### Topology redeclare and consumer re-subscribe

When the broker closes a consumer's delivery channel, the consumer re-subscribes with the same
consume options (a stream consumer resumes past its last delivery). A session that lasted under 5s
first waits out the rest of those 5s; the first attempt then runs at once, and a failed attempt
retries with full-jitter backoff on a fixed 5s base and 60s cap, not the `reconnect.*` keys, while
the client reconnects.
The client the registry redeclares through, which is also its consumers' client, paces its own
channel re-opens ([ADR-201](adr_201_channel_reopen_pacing.md)). A channel that stayed open for at
least `reconnect.delay` is replaced at once. One that closed sooner, such as the channel a missing
exchange closes with a 404 on every pass, is replaced after a full-jitter backoff that climbs to
`reconnect.maxdelay`, with one WARN carrying `uptime`, `attempt` and `backoff`. The client is not
ready during that wait, so it holds up every consumer sharing it, and the bindings to that exchange
come back at most `reconnect.maxdelay` after it does. A pooled publisher has a client of its own, which is
not paced: its channel is replaced at once, and `reconnect.maxpublishattempts` bounds a publish that
keeps closing it. The repair that publish may need still runs on the registry's client, so it does
not happen during a wait. A client you pass to `NewRegistry` and also publish on is paced for both.
On each new channel the registry re-declares every exchange, queue and binding it declared at
startup — once per channel, not once per attempt — so a broker that lost its topology (a restart
without durable definitions, a deleted queue or exchange) is repaired without a process restart.
A pass declares what this service owns first: its exchanges, its queues and the bindings between
them, then external exchanges, then every other binding. A missing external exchange therefore ends
the pass after the owned topology is restored, and a restored queue collects messages with no
consumer until a pass gets past that exchange.
Two drivers reach the pass and neither is privileged: a client announces every channel it becomes
ready on, and a consumer additionally asks before every re-subscribe attempt. Whichever arrives
first, the pass runs at most once per channel, because the guard is keyed per `(source, generation)`
— sources number their channels independently, so a per-registry counter would swallow a rotation
only one of them saw. Every client the manager builds for the key announces: the registry's own, and
each **pooled publisher**. That second source is the one that matters when an operator deletes an
exchange under a live connection — the channel that takes the broker's 404 is the publisher's, while
the registry's own client sits idle and never rotates — and together they cover a **publisher-only
service** (declarations, no consumers), which before this re-declared nothing at all. A pooled
publisher's entry leaves the guard when the pool retires the client (LRU eviction, the idle sweep,
`Close`), so the map does not grow one dead source per eviction. A newly pooled publisher is a
source the guard has never seen, so its first ready channel runs one pass — on creation, and again
on every RE-creation after an LRU eviction or the idle sweep retired the last one. That is the
deliberate cost of the repair, and it is what recovers a key whose exchange was deleted while no
publisher existed for it. Declares are idempotent for matching arguments, so the pass is a no-op at the broker
when nothing was lost. A stop/start cycle restarts the registry's own announcement observer: for a
publisher-only registry it is the only driver the registry owns. The consumer's ask is not a
redundant second driver — it runs under the same pass mutex, so a completed
pass on the current generation happens-before the `ConsumeFromQueue` that follows it, an ordering the
announcement cannot give because it is eventual.
The pass always DECLARES through the registry's own client: topology is broker-global, so repairing
it over the registry's connection is correct, and a declare that sat on the publishing path would
hold up the traffic it is restoring. The pass runs when a channel is replaced, never inside a
publish, so no publish waits on a declare. Declares are idempotent for matching arguments, so a
healthy reconnect costs one pass.
`DeclareInfrastructure` is both the startup declare and the latch: an announcement that lands before
it declares nothing and records nothing, and one that lands during it queues behind the whole call,
readiness wait included. That wait is the registry's own 30s `readyTimeoutDuration`, not
`reconnect.readytimeout` — that key bounds the publish pre-flight and never reaches the registry; the
two share the 100ms poll cadence, not the timeout. The declares after it are amqp091 RPCs the context
does not cancel on the wire, so the hold is that 30s plus their round-trips.

- A failed redeclare logs one WARN naming the declaration, with `amqp_reply_code` and
  `amqp_reply_text` when the broker refused it, and ends that pass; the next channel retries, after the backoff above. A pass
  cut short by shutdown logs nothing.
- A declaration refused with `PRECONDITION_FAILED` (406) — an existing queue or exchange whose
  arguments differ from the declaration — is logged once at WARN and skipped by every later pass.
  **The skip lasts until the process restarts**: fix the server-side definition (or the declaration)
  and restart. The framework never deletes or recreates a queue.
- A delivery channel closed while the channel itself survives (the broker canceled the consumer)
  re-subscribes without a pass; if that consume fails on the broker (a deleted queue is a
  channel-level 404), the channel closes and the next one re-declares.
- Re-subscribe failures log at Debug for the first four consecutive attempts and at WARN from the
  fifth, with the broker's reply code and text when the error carries one.
- Both seams — the new-channel announcement and the `channelGeneration` method — are unexported and
  carried only by the `*AMQPClientImpl` `messaging.NewAMQPClient` returns, or a struct embedding it.
  A client type without them from a custom `app.Options.MessagingClientFactory` — an external
  implementation, or a wrapper holding an `AMQPClient` in a field — is never a source and never
  re-declares, on either driver. That boundary is deliberate, not a gap.
- `StopConsumers` ends the passes: the observer stops, and the registry refuses any later pass
  outright, so a source that outlives the registry's consumers cannot restart one. A later
  `StartConsumers` re-arms the refusal AND starts a fresh observer, so a stop/start cycle leaves
  both drivers working — including for a publisher-only registry, which has no consumer
  re-subscribe standing behind its observer. A `StartConsumers` that fails re-arms nothing: repair
  stays halted on a stopped registry until a start succeeds. Each start on a stopped registry
  first re-declares the topology this service owns if the channel was replaced meanwhile, so a
  queue lost during the stop does not fail every start.

See [ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md).

#### Failing readiness when a consumer gives up (`messaging.consumers.critical`)

Set `messaging.consumers.critical: true` (bool, absent = `false`; env
`MESSAGING_CONSUMERS_CRITICAL`) to make the messaging `/ready` probe critical and fold the consume
side into it. The probe then checks the consumers FIRST — any declared consumer that is unsubscribed
with its re-subscribe failure streak at the fifth attempt, the same threshold that escalates the log
to WARN, answers `/ready` with `503 {"status":"not ready"}` — the body names no kind since ADR-120;
the blocking kind and its full error are on the `Readiness check failed` ERROR line — and only then
the publisher's `IsReady()` as before. The consumer arm is lease-independent, so it applies in every
tenancy mode — a per-tenant deployment with no root `messaging:` block, whose kind reports
`per_tenant`, is judged on its consumers all the same. What the key makes critical, and why it is
one bit rather than two, is [ADR-114](adr_114_critical_consumer_readiness.md). A consumer whose channel just
closed stays ready while its supervisor is still inside the streak; that intermediate state is
visible in the `messaging.consumer.*` gauges — `messaging.consumer.subscribed` below
`messaging.consumer.declared`, and `messaging.consumer.max_fail_streak` counting how far the worst
outage has got — and in the same counters under `data.components.messaging.details` on
`/_sys/health-debug`, not in the verdict, which is what keeps a healthy broker reconnect from
becoming a restart loop. Alert on `messaging.consumer.max_fail_streak` to see an outage climbing
before it reaches the verdict; neither counter says WHICH consumer, which is deliberate
(`ConsumerStates()` is the in-process door for that). Absent, the key changes nothing: the probe
leases the publisher, asks `IsReady()`, and is never critical. Gate `livenessProbe` on `/health`,
never on `/ready`, before turning it on. See
[ADR-114](adr_114_critical_consumer_readiness.md) and [startup_defaults.md](startup_defaults.md).

### Sizing the publisher pool for multi-tenant deployments

`publisher.maxcached` is the LRU cap on cached publisher clients (under `messaging.tenancy: per-tenant`, it falls back to `multitenant.limits.tenants` when unset), not a per-tenant guarantee. Under `messaging.tenancy: shared` the pool only ever holds the control-plane key `""`, so it takes the flat cap of 50 and none of this sizing applies: no messaging tenant-count WARN is emitted. When more tenants publish than the cap allows, every publish for a not-currently-cached tenant evicts the least-recently-used publisher and creates a fresh one — **eviction thrash** that silently degrades latency (each miss reopens a broker connection) without an error.

Size the cap to hold every concurrently-publishing tenant. For **statically-configured** tenants (`multitenant.tenants` under `source.type: static`) the framework counts them at startup and emits a **WARN** when the publisher pool's max size is below the configured tenant count. For **dynamic** tenant sources the count is unknown at startup, so no warning is emitted, even when a leftover `multitenant.tenants` map is still in the config — size the cap against your expected fleet manually.

Idle-TTL eviction is sweep-driven: publishers are only checked when the cleanup goroutine wakes every `publisher.cleanupinterval` (default 2m), so an idle publisher can outlive its `publisher.idlettl` by up to one full sweep interval — keep `cleanupinterval` well below `idlettl`. The sweep starts when the manager is constructed and stops in `Manager.Close()`; calling `StartCleanup` yourself is not required, and a second call while a loop is already running is a no-op.

Eviction churn is observable via counters, not logs: `Manager.Stats()` exposes cumulative `evictions` and `idle_cleanups` counters alongside `active_publishers` (there is no per-event log line for either removal path). Those three have no instrument of their own and, since ADR-120 trimmed the `/ready` body, reach an operator only as the `messaging` component's `details` in `GET /_sys/health-debug` (when debug endpoints are enabled, which needs at least one of `debug.allowedips` or `debug.bearertoken`; each configured control is enforced, so with both set a request must come from an allowlisted IP AND carry the token). A steadily climbing `evictions` count under normal load is the signature of an undersized cap.

> Eviction (and idle cleanup) closes the evicted publisher **outside** the manager lock, so a slow `Close()` on an evicted tenant never blocks concurrent `Publisher()` calls for other tenants.
>
> A publisher that is **still in use** when evicted (held by an in-flight request, message, or job) is detached immediately but its `Close()` is **deferred until the last borrower releases its lease** — so an in-use publisher is never closed under an active caller ([ADR-032](adr_032_lease_refcount_tenant_handles.md), the M3 fix). The lease is reference-counted by the messaging `Manager` and released by the framework at each request/message/job boundary; **application code is unchanged** (`deps.Messaging(ctx)` keeps its `(AMQPClient, error)` signature). Direct callers of `Manager.Publisher` see a new `ReleaseFunc` third return — see [migrations.md](migrations.md). (Consumers are long-lived and not leased.)

### Consumer subscription state and stats

`Manager.Stats()` — surfaced as the `messaging` component's `details` in `GET /_sys/health-debug`, and, unlike the publisher counters above, exported as five gauges too — carries five consumer counters beside the publisher ones:

| Key | Gauge | Counts |
| --- | --- | --- |
| `consumer_registries` | `messaging.consumer.registries` | tenant keys holding a consumer registry: one for a single-tenant service, whatever its consumer count |
| `declared_consumers` | `messaging.consumer.declared` | consumers declared across those registries, documentation-only ones without a handler included |
| `subscribed_consumers` | `messaging.consumer.subscribed` | those of them holding a live subscription right now |
| `consumer_resubscribes` | `messaging.consumer.resubscribes` | cumulative successful re-subscribes since startup |
| `consumer_max_fail_streak` | `messaging.consumer.max_fail_streak` | the largest CURRENT-outage re-subscribe failure streak across those consumers; `0` when none is failing, and the readiness threshold when one has given up |

`consumer_registries` replaces `active_consumers`, which counted tenant keys under a name that read like a consumer count — see [migrations.md](migrations.md) `[C65.11]`.

`StopConsumers(ctx)` — on the `Manager` and on a `Registry` — cancels every consumer and then waits until each consumer's supervisor, its worker pool and any re-subscribe it has in flight have exited, so when the join completes within the window no handler runs and no consumer state is written after it returns. The wait ends at the earlier of `ctx`'s deadline and a fixed 5s cap (the streams flush budget, ADR-123); past it the stop logs a WARN naming how many supervisors are still running and returns while they may still run handlers and write consumer state. A first `EnsureConsumers` setup still in flight is stopped and joined under the same window: its key ends installed but stopped (a setup that fails on its own, a refused subscription included, still returns its error and leaves the key free), and a setup stuck in a broker call past the window is left with a WARN and stops its own consumers when the call returns. On the `Manager` a stop is permanent: a key first set up after it, such as a tenant first touched while the service drains, has its topology declared and gets a working publisher, but is installed stopped, with no consumer started. Setup runs per key, so one tenant's slow broker delays neither another tenant's first setup nor the readiness check and stats ([ADR-202](adr_202_per_key_consumer_setup.md)). `Manager.Close()` joins within the 5s cap alone, before it closes the consumer clients, and does not wait again on supervisors a stop already gave up on (ADR-029 amendment, #1685).

`Registry.ConsumerStates()`, and `Manager.ConsumerStates()` across every key, returns the state behind those counters per consumer, in declaration order within each tenant key. Each row carries the consumer's full identity — `Key` (the manager key its registry was leased under: the tenant id under per-tenant replay, empty for the control plane, and empty on the registry-level accessor), `Queue`, `Consumer` (the tag) and `EventType`, since two consumers may legitimately share a queue — alongside `Subscribed`, `Resubscribes`, `LastResubscribeAt` and `FailStreak`. Those identity fields are for an operator reading `/_sys/health-debug` or a caller of the accessor: `Manager.Stats()` reduces the rows to counts, so none of them reaches the `messaging.consumer.*` gauges either (and nothing at all reaches the unauthenticated `/ready` body, which carries its verdict alone since ADR-120). `FailStreak` counts the current outage's consecutive failed re-subscribe attempts and the next success resets it; `ConsumerState.GivenUp()` is true once an unsubscribed consumer's streak reaches the fifth attempt, the same threshold that escalates the re-subscribe log to WARN. A consumer declared without a handler never subscribes and never reads as given up. A stopped registry reports every consumer unsubscribed with no streak, so a shutdown is never mistaken for an outage, and a restarted one starts a fresh session rather than inheriting the previous run's streak; the cumulative counters survive both.
