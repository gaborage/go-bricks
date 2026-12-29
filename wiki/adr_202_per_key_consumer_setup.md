# ADR-202: Consumer Setup Excludes Per Key, Not Per Manager

**Status:** Accepted
**Date:** 2026-12-23 (amended 2026-12-29, #2612)
**Breaking:** no compile break; two silent-behavior atoms, `[C76.10]` and, for the amendment, `[C77.4]` in [migrations.md](migrations.md). No signature or configuration key changes and no error value is added. A custom `ClientFactory` or resource source must be safe for concurrent calls. Two returns change: an `EnsureConsumers` whose setup completes after `Close` began returns the existing `ErrManagerClosed` (one that fails still returns its own error), and a direct `Registry.StartConsumers(ctx)` whose `ctx` ends before the call returns gives back that context's error (a subscription that fails still returns its own); both returned nil.
**Related:** [ADR-029](adr_029_graceful_shutdown_order.md) (shutdown order and the bounded consumer stop; its known limit is lifted here) · [ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md) (topology repair driven by a pooled publisher) · [ADR-114](adr_114_critical_consumer_readiness.md) (consumer state in readiness)

> **Amended (2026-12-29, #2612):** a stop now also holds for a key set up after it. The manager
> remembered nothing of a `StopConsumers`, so the first setup of a new key after it, such as a tenant
> first touched while the service drained, dialed, declared and started consuming into modules that
> were shutting down. The manager now records the stop in the critical section that collects the
> setups in flight, and a setup reads it in the one that registers the setup, so none falls between
> the two. A setup that begins after the stop declares its topology and is installed stopped, as
> decision 5 already has it for one the stop lands on, so the key's publisher works. Nothing clears
> the stop: no path through the manager restarted a stopped key before either. Refusing the setup
> was rejected because a handler or a module's `Shutdown` that publishes on its way out would lose
> its publisher, and succeeding without a setup because the publish would meet an undeclared
> topology. See `[C77.4]` in [migrations.md](migrations.md).

## Context

`messaging.Manager` ran a key's whole first setup (dial, readiness wait, declares, first
subscriptions) under its manager-wide consumer lock. The budget for that is
`infraSetupTimeout`, 45s, and it is soft: a declare already on the wire can outlast it. While one
tenant's broker was slow:

- the first setup of every other tenant waited;
- `Manager.Stats`, `Manager.ConsumerStates` and `Manager.AnyConsumerGivenUp` waited, and `/ready`
  calls the last one when `messaging.consumers.critical` is on, so a readiness probe could time out
  on a tenant that has nothing to do with the instance's health;
- `StopConsumers` and `Close` waited for the lock before their own bound applied.

The hold was recorded as a known tradeoff when the 45s budget was introduced, not chosen for a
property. It did provide four, though, and removing it must keep them: one setup per key; a key's
consumers and its declaration hash recorded together, and never visible half-built; nothing
installed into a manager that `Close` has drained; and no consumer left running by a
`StopConsumers` or `Close` that lands during a setup.

## Decision

1. **The consumer lock is held only to read or write the maps**, never across broker I/O. A setup
   takes it to begin and again to install.
2. **Exclusion per key is the existing singleflight.** `EnsureConsumers` already admits one pass per
   key, so there is no second per-key lock and no order between keys to get wrong.
3. **Closed is checked again at install**, in the critical section that writes the entry and the
   hash. A pass that finds the manager closed stops and joins its own consumers, closes its client
   and returns `ErrManagerClosed`.
4. **A pass in flight is registered with the manager**, so a stop can reach consumers that no map
   holds yet. `StopConsumers` and `Close` cancel its consumers and join it under the same window as
   the installed consumers: 5s, or the caller's deadline when that is earlier. A stopped pass opens
   no further subscription. The stop does not cancel the pass's readiness wait or its declares.
5. **After `StopConsumers` the key is installed but stopped**, exactly as a key installed earlier, so
   a later `EnsureConsumers` does not dial again while the service drains. A pass that fails on its
   own is not a stopped one: a subscription the broker refuses while a stop is landing still returns
   that failure and leaves the key free.
6. **A start that ends midway keeps its supervisors joined.** Its first consumers may already be in a
   handler when a later subscription fails or the context ends. A registry counts them as members of
   its next start, so a stop joins both, and a failed setup joins them itself, for at most 5s,
   because it drops the registry no later stop could reach.
7. **A pooled publisher's new channel waits for its own key's setup.** Its repair pass needs the
   registry that setup installs, and skipping it would lose that repair. It waits for no other key.

## Alternatives rejected

- **A mutex per key.** Singleflight already excludes, so the mutex would never be contended, and the
  map holding it would grow with every key a caller presents.
- **Installing the entry before setup finishes.** A registry holds its own lock across its declares,
  so every reader of the map would wait on the broker again, one lock further down.
- **Checking only `closed` at install.** `StopConsumers` does not close the manager, so a setup that
  finished after it would deliver into modules that are already shutting down.

## Consequences

- First setups of different keys run at the same time. After a deploy, a burst of cold tenants opens
  its connections together instead of one after another. The `ClientFactory` and the broker URL
  source are therefore called concurrently for consumer clients, as they already were for
  publishers (`[C76.10]`).
- `StopConsumers` and `Close` can return while a setup is still blocked in a broker call. They log
  one WARN, and the pass stops itself and, after a `Close`, closes its client once the call returns.
  Before, they waited for the broker with no bound of their own.
- **Known limit:** a stop does not cut short a pass still waiting for its broker to become ready, and
  a shutdown runs both, so a setup that outlives the stop costs `Close` a second window of at most
  5s. The rule that `Close` does not wait again on what a stop gave up on covers supervisors only.
