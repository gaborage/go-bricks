# ADR-198: A Long-Lived Consumer Keeps Nothing of the Context That Started It

**Status:** Accepted
**Date:** 2026-12-23
**Breaking:** yes, silent-behavior. A message handler no longer finds the values of the context its consumer was started under: on a delivery that brings no trace of its own, the request id and the span are the delivery's own, and a principal or any other request-scoped value is absent. See `[C76.6]`.
**Related:** [ADR-197](adr_197_consumer_refusal_handler.md) (decision 7 shed the starter's tenant for a refusal only; amended here) · [ADR-087](adr_087_messaging_tenancy_and_tenant_stamp.md) (the tenant stamp a shared-tenancy delivery brings) · [ADR-029](adr_029_graceful_shutdown_order.md) (consumers outlive the startup call) · [ADR-192](adr_192_one_action_record_per_consumed_message.md) (a consumed message is its own unit of work) · [ADR-109](adr_109_bearer_credential_verification.md) (the principal a verified request carries) · GHSA-8pqr-9v2f-f484

## Context

A consumer runs for as long as its registry does, and every delivery's context is derived from
the one context the consumer was started under. Both lanes built that context from the caller's:
the classic lane as `multitenant.SetTenant(context.WithoutCancel(ctx), key)`, the streams lane as
`context.WithCancel(context.WithoutCancel(ctx))`. `WithoutCancel` drops cancellation and keeps
every value, and the comments at both sites said so on purpose: the trace and the tenant were
kept so handler logs and spans stayed attributable.

The delivery pipeline replaces only what a delivery brings. It plants the request id and the span
parent a delivery's headers carry, and the tenant a usable stamp names under shared tenancy.
Everything else the starting context held reached every handler unchanged.

That is harmless when the starter is the application's startup, whose context is a
`context.Background()` root. It is not when the starter is a request. In a per-tenant deployment
a tenant's consumers start lazily: the first `deps.Messaging(ctx)` for the tenant starts them
from that HTTP request's context. From then until the consumers restart, every message handler
for the tenant ran with:

- the `auth.Principal` of that one request's caller, when the route sits behind
  `auth.Middleware`. `auth.PrincipalFromContext` in a message handler returned it as though it
  were the message's. Code shared between an HTTP handler and a message handler that authorizes
  or audits by the principal then acted for the wrong identity, and any producer able to publish
  to the tenant's queue triggered work under it;
- that request's id and span, for a delivery whose headers carry no trace context, so logs and
  spans of unrelated deliveries attached to a request that ended long before;
- any other value the request context held.

The tenant was correct on that path, since the key overwrites it, and the effect stayed inside
one tenant. Two narrower paths existed for a caller that drove the managers directly with a
context that carried values: `Manager.EnsureConsumers(ctx, "", …)` kept the caller's tenant too,
because `SetTenant(ctx, "")` is a no-op, and streams `Manager.Start(ctx, …)` kept everything.
The registry's topology repair, which also lives as long as the registry, kept the values of the
setup call the same way.

## Decision

1. **A consumer's context starts from a root of the framework's own.** Nothing of the starting
   context is copied by default; what a consumer needs is named and set on the new root. The
   rule is an allow-list because a context cannot shed values it does not know the keys of: a
   strip-list would remove the tenant, the request id and the principal and still hand over the
   next request-scoped value somebody adds.
2. **Classic lane, through the manager:** the consumers of a key run under that key as their
   tenant and nothing else. An empty key leaves no tenant at all, where the starter's used to
   survive.
3. **Classic lane, through `Registry.StartConsumers(ctx)`:** the registry has no key, so the
   tenant on `ctx` is the caller's statement of whose consumers these are, and it is kept. The
   cancellation of `ctx` is kept as well, as before: a caller that cancels the context it
   started the consumers under still stops them. No other value of `ctx` is. The cancellation
   travels through `context.AfterFunc`, so it lands just after the caller's cancel returns,
   where a derived context was canceled before it returned.
4. **Streams lane:** `Manager.Start(ctx, …)` keeps nothing of `ctx`. The lane is single-tenant,
   or shared with the tenant read off each delivery's stamp, so it has no tenant to keep. `ctx`
   still bounds the startup work.
5. **Topology repair keeps nothing.** A redeclare pass that runs after the setup call returned
   serves no caller, so it carries nothing of that call, its tenant included: under the
   manager's empty key the setup call can be a tenant's request, and its tenant is not the
   repair's. The pooled-publisher observer already ran this way.
6. **The declare pass itself keeps the caller's values.** Declaring the topology happens inside
   the call that asked for it, so its log lines and spans belong to that call. Subscribing
   already runs under the consumers' own context, and nothing that outlives the call runs under
   the caller's values.
7. **Each delivery establishes its own.** The pipeline already gives a delivery the request id
   and span parent its headers carry, or a fresh request id and a root span when it brings none,
   its own action record and lease scope, and under shared tenancy the tenant its stamp names.
   That is now all a handler's context holds beside the consumer's tenant.
8. **No pass-through.** There is no option to hand a starting context's values to the handlers.
   A consumer that wants a value in every handler holds it in the handler itself (a struct field
   or a closure), where it is visible at the declaration. The application's own startup context
   is a `context.Background()` root, so no framework path loses anything.

## Consequences

- A message handler sees no principal. A message has no bearer credential, so any principal
  found in a handler's context was never the message's; code shared with HTTP handlers must take
  the identity it acts for as an argument.
- A delivery whose headers carry no trace context logs under a request id of its own and starts
  a root span, where a lazily started per-tenant consumer logged every such delivery under the
  id and trace of the request that started it. A query or dashboard that found those deliveries
  through that request's id stops finding them.
- A caller that drove `Manager.EnsureConsumers`, `Registry.StartConsumers` or streams
  `Manager.Start` with a context built to carry values into handlers finds them absent, the
  tenant under the manager's empty key and on the streams lane included.
- ADR-197's decision 7 still sheds the tenant before a refusal handler runs with tenant stamps
  on. It rested on the starter's tenant reaching the pipeline; that now happens only through the
  registry's own door, where the tenant is the caller's statement.
- A held stream message is replayed under the drain run's context, which the framework builds
  per run and whose request id the replay already shadows. That path is a call, not a consumer's
  lifetime, and is unchanged.
- `context.WithoutCancel(ctx)` stays the right tool for work a request spawns and that belongs
  to that request ([context_deadlines.md](context_deadlines.md)). It is the wrong root for work
  that outlives the request and then serves others.

## Alternatives considered

- **Strip the known keys** (tenant, request id, span, principal). Rejected: it protects exactly
  the values somebody thought of, and the next request-scoped key leaks the same way with no
  test to notice.
- **Keep the values and document that a handler must not read them.** Rejected: the principal is
  read through an accessor that cannot tell a message handler from an HTTP handler, and shared
  service code calls it without knowing which one it serves.
- **An opt-in base context on the managers.** Rejected for now: nothing in the framework needs
  it, and a handler field states the same thing where the consumer is declared.
- **Start per-tenant consumers eagerly at startup.** It removes the request from the start path
  without changing the rule, and a dynamic tenant source has no list to start from.
