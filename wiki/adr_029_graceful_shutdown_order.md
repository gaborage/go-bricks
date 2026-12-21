# ADR-029: Graceful Shutdown Phase Ordering (Stop Inbound Work Before Teardown)

**Status:** Accepted
**Date:** 2026-06-10

> **Amended (2026-12-20, the shutdown supersedes a flush in flight):** the first
> `Provider.Shutdown` call cancels every `Provider.ForceFlush` still in flight before it shuts the
> signals down, and a `ForceFlush` that starts once `Shutdown` has begun returns at once without
> reaching a signal; both return an error matching `context.Canceled`, even while the flush's own
> context is alive, and so does a flush that `Shutdown` cancels after its signals have returned
> but before it has returned itself. Admitting a flush and starting the shutdown are atomic with respect to each
> other, so no flush is admitted after the cancel, and concurrent flushes still run concurrently.
> Before, the pinned SDK's trace and logger providers waited for a flush in flight inside the
> shutdown bound; a flush that outlasted it made `Shutdown` return `context deadline exceeded`
> without shutting their processors and exporters down, and a later call could not finish the
> job, since each SDK provider was already marked shut down. The meter provider never waited.
> Accepted cost: the batch a canceled flush was exporting can be lost, even when the flush would
> have finished inside the bound, and it is not retried; telemetry still queued is exported by
> the shutdown's own final drain. Not breaking: no signature changes, and a flush that finishes
> before the shutdown starts is unaffected. The App makes no `ForceFlush` call, so phase 4 is
> unchanged. See [observability.md](observability.md#export-timeouts) and #2499.
>
> **Amended (2026-12-09, the observability phase is bounded — breaking):** phase 4 makes one
> `Provider.Shutdown` call; the separate `ForceFlush` is gone, because `Shutdown` exports what is
> pending. `Provider.Shutdown` bounds itself by `observability.shutdown.timeout` (5s by default):
> the caller's context can shorten the bound, never lengthen it, as the consumer stop's 5s cap
> does (2026-09-30 amendment), so a collector that is gone no longer holds the phase to the end
> of `server.timeout.shutdown`. The closers take no context, so the bound protects the total
> shutdown time and the headroom before the hard stop; it is not a closer budget. Accepted
> limit: the earlier phases still spend from the same shutdown context, and nothing reserves a
> floor for the teardown, since a floor would eat the hard-stop headroom; a final export that
> needs longer than the bound is cut (raise the key, which `server.timeout.shutdown` still caps).
> Also accepted: a final trace batch the collector rejects is no longer a framework WARN, since
> the SDK's span processor hands that error to the OpenTelemetry error handler at `Shutdown`,
> where `ForceFlush` returned it.
> Only the first `Shutdown` call reaches the SDK: a concurrent or later caller waits for it
> within its own bound and returns the first call's result once that call has finished, even
> on an ended context, and otherwise an error wrapping its own context's error, where the
> pinned SDK's meter provider held a second caller until the first call
> returned. See `[C75.11]` in [migrations.md](migrations.md) and
> [observability.md](observability.md#export-timeouts).
>
> **Amended (2026-12-08, the signals flush concurrently):** inside phase 4, `Provider.ForceFlush`
> and `Provider.Shutdown` run the trace, meter and logger providers concurrently, each with the
> caller's whole context, and join their errors in that fixed order, so a signal whose collector
> is down no longer costs the others their flush; before, they ran one after another, and the
> signals after a blocked one got an expired context. Until the 2026-12-09 amendment above, the
> App called `ForceFlush` and then `Shutdown` on one shutdown context, so after a signal had held
> the flush to the deadline, `Shutdown` ran on an expired context and telemetry emitted after the
> flush was not guaranteed to be exported: the trace and logger providers returned before
> shutting down their batch processors, and the periodic reader's final collection and export
> ran on the expired context.
> The signals also no longer flush in trace, meter, logger order, so metrics that another
> signal's final export records (the SDK's experimental self-observability instruments under
> `OTEL_GO_X_OBSERVABILITY`) may miss the meter's final collection, and the logger no longer
> shuts down last, so a record logged from another signal's final export or collect (a consumer's
> observable callback logging through the framework logger, say) may arrive after it has stopped.
> A signal's panic has its stack written to stderr at once and is re-raised on the caller only once
> every signal has returned; the other signals' errors are then dropped. The phase order is unchanged.
>
> **Amended (2026-09-30, the consumer stop joins its handlers — breaking):** phase 2 no longer
> only cancels. `Manager.StopConsumers(ctx)` — and `Registry.StopConsumers(ctx)` and
> `RegistryInterface`, which gain the same `context.Context` parameter — cancels every consumer,
> then waits until every consumer supervisor has exited, so, when the join completes within the window, no handler runs and no consumer state
> is written after it returns. The wait is bounded by the EARLIER of the caller's deadline and a
> fixed 5s cap mirroring the streams shutdown flush budget ([ADR-123](adr_123_streams_lost_topology_supervisor.md), which joins the streams supervisor within that budget):
> the caller's context can shorten the join but never lengthen it, so the one `App.Shutdown`
> context the phase is handed is not spent whole on a stuck handler before modules and the
> telemetry flush run. On expiry it logs a WARN naming how many supervisors are still running and
> the window it allowed, and returns while those supervisors may still run handlers and write consumer
> state. Known limit: `Manager.StopConsumers(ctx)` acquires the manager's consumer lock before its
> context applies, and an in-flight `EnsureConsumers` setup holds that lock for up to
> `infraSetupTimeout` (45s, `messaging/constants.go`), so a stop that races a consumer setup can wait
> on the lock past its deadline; the context bounds the join, not that lock wait. `Manager.Close()` keeps no context and joins within the
> fixed cap alone; a join the stop phase already gave up on is not waited on again, so Close goes
> on to close the clients. The context parameter is a compile break (`fix(messaging)!:`) rather
> than an additive `StopConsumersContext`: the no-argument form would have joined on a budget the
> caller could not see or shorten. See `[C70.14]` in [migrations.md](migrations.md) and #1685.
>
> **Amended (2026-08-29, the observability phase is best-effort):** phase 4 no longer
> contributes to the error `App.Shutdown` — and therefore `App.Run()` — returns. A provider
> `Shutdown` failure of any kind is logged once at WARN with the error and the phase duration,
> and the walk proceeds to the closers; only the ORDER this ADR fixed was ever load-bearing,
> and it is unchanged. The fold could not be satisfied with the framework's own defaults: the
> batch processor's in-flight export runs on a context of the SDK's own, bounded by
> `observability.*.export.timeout` (10s in `development`, 60s otherwise), while the phase's
> budget is whatever the HTTP drain, the slot stop and module shutdown left of the one
> `App.Shutdown` context (`server.timeout.shutdown`, 10s) — every phase ahead of it spends
> from the same budget, so a slow module shortens the flush as surely as a slow drain does. A collector that
> is down therefore failed a graceful shutdown in which nothing but the telemetry sink had
> failed. `App.Run()`'s error now reflects application failures — server, modules, closers, the
> hard-stop timeout — not the availability of the telemetry sink. See `[C61.20]` in
> [migrations.md](migrations.md) and issue #1225.
>
> **Superseded in part by [ADR-067](adr_067_lifecycle_slots.md) (2026-08-17):** phase 5's separate
> "manager cleanup loops" step no longer exists. `DbManager` and `messaging.Manager` start idle
> cleanup at construction and stop it inside their own `Close()`, which the closers run — so the
> ordering this ADR established is preserved, with one fewer phase to keep in sync.

## Context

`App.Shutdown` tore phases down in this order:

1. **modules** (`registry.Shutdown()`)
2. HTTP server (`server.Shutdown`)
3. observability flush/shutdown
4. manager cleanup loops
5. closers (DB pools, **messaging connections — which is where consumers were stopped**, inside `Manager.Close()`)

So modules were shut down **first**, while the HTTP server was still serving requests and AMQP consumers were still delivering messages. In-flight HTTP handlers and message handlers then ran against **already-shut-down modules** — nil services, closed caches, released resources — producing panics and errors precisely during the shutdown window (a High finding from the 2026-06-10 audit). The longer module/observability/closer teardown took, the wider the window in which consumers kept handing work to dead modules.

## Decision

Reorder `App.Shutdown` to stop **inbound work first**, then tear down what it depends on:

1. **HTTP server** — stop accepting new requests; drain in-flight handlers.
2. **AMQP consumers** — stop delivering new messages (new `App.shutdownConsumers()` → `Manager.StopConsumers()`), *without* closing connections. Since the 2026-09-30 amendment the phase passes its context and joins in-flight handlers within it, capped at 5s.
3. **modules** — no new HTTP requests or AMQP deliveries are admitted, and since the 2026-09-30 amendment no AMQP handler is still running unless the consumer join ran out of its window; no fresh work is handed to modules being torn down.
4. **observability** — one `Provider.Shutdown` call, bounded by `observability.shutdown.timeout` (2026-12-09 amendment above), best-effort: failures are warned, never folded into the shutdown error (2026-08-29 amendment above).
5. **closers** (DB pools, messaging connections). Manager cleanup loops were a separate phase
   here until [ADR-067](adr_067_lifecycle_slots.md); each manager now stops its own sweep in
   `Close()`, which the closers still run last.

`Manager.StopConsumers()` is a new public method that cancels each consumer registry's consume context (idempotent — `Registry.StopConsumers` guards on its active flag) without closing the AMQP clients. `Manager.Close()` (run later via the messaging-manager closer) still stops consumers and closes connections, so the two compose safely.

## Consequences

**Behavioral change (not an API break at adoption; the 2026-09-30 amendment later made `StopConsumers` take a context, which is breaking, [C70.14]):**

- Shutdown now drains the HTTP server and stops consumers **before** modules are torn down. Applications whose module `Shutdown()` implicitly relied on the server still serving, or on consumers still running, will see the corrected order. No application code had to change at adoption; `Manager.StopConsumers` was purely additive then (since broken by the 2026-09-30 amendment, [C70.14]).
- The framework stops handing **new** HTTP requests and AMQP messages to modules before they shut down — closing the dominant race (a message pulled and handled entirely against a shut-down module during a slow shutdown). `Manager.StopConsumers` cancels each consumer's context, which propagates to in-flight handlers, but does **not** synchronously join them; a handler already executing at the moment of cancellation may still briefly overlap module teardown. A fully synchronous drain (joining worker goroutines, with a bounded deadline so a stuck handler cannot hang shutdown) is possible future work. *(Done by the 2026-09-30 amendment: the stop now joins, bounded by the caller's context and a 5s cap; only a handler that outlives that window can still overlap teardown.)*

**Additive API (at adoption; superseded by the 2026-09-30 amendment, breaking, [C70.14]):**

- `messaging.Manager` gained `StopConsumers()` (now `StopConsumers(ctx)`) for callers that want to quiesce consumers without tearing down the manager.

See [migrations.md](migrations.md) for the operator-facing note.
