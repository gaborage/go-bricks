# ADR-193: Both Dual-Mode Log Routes Share One Batch Processor

**Status:** Accepted
**Date:** 2026-12-16
**Breaking:** no — no exported name is removed or changes signature, and no config key moves. A silent behavior change (`[C75.29]`): the `logs.max.queue.size` default rises from 2048 to 4096.
**Related:** [ADR-006](adr_006_otlp_log_export.md) (dual-mode routing and sampling) · [ADR-056](adr_056_log_enricher_delta_attributes.md) (the `log.type` stamp, amended here) · #2494

## Context

Dual-mode logging gave the action route and the trace route one `sdklog.BatchProcessor` each, and
both were built over the one log exporter. Each batch processor runs its own worker on its own
`logs.batch.timeout` timer, so whenever both routes held records the two workers called `Export`
on the shared exporter at the same time. The SDK forbids that: an exporter may assume `Export` is
never called concurrently. `stdoutlog`, the `logs.endpoint: stdout` default, shares one JSON
encoder without a lock, so concurrent exports were a data race and could interleave the JSON it
writes. The OTLP exporters are covered by the same contract.

Two other fixes were weighed and rejected:

- **A lock around `Export`.** The batch processor starts `logs.export.timeout` before calling
  `Export`, so the route waiting on the lock spends its own deadline on the wait. With collector
  latency above half the timeout its batch is dropped (the SDK does not retry), and at shutdown
  the second route's tail is cut.
- **One exporter per route.** That costs a second collector connection, and for stdout the two
  exporters still need one shared writer lock.

## Decision

1. **One batch processor feeds both routes.** `createDualModeProcessor` builds a single
   `sdklog.BatchProcessor` over the exporter and hands it to both slots of
   `DualModeLogProcessor`. One queue and one worker mean one `Export` at a time, and `Shutdown`
   drains both routes from the shared queue, in as many exports as `logs.max.batch.size`
   requires.
2. **The trace slot stamps before the queue.** Records from both routes share one queue, so the
   `log.type="trace"` label can no longer be added per exporter. The trace slot is
   `traceRouteStamper`, which adds `log.type="trace"` in `OnEmit` to a record that carries no
   `log.type` key, then hands it to the shared processor. The stamp itself is unchanged: absent key
   only, a record's own value of any type wins, and a record already at the 128-attribute cap
   counts the stamp as dropped. The action slot needs no stamp, because a record reaches it only by
   carrying `log.type="action"`.
3. **The action slot owns the processor.** `traceRouteStamper`'s `Shutdown` and `ForceFlush` do
   nothing, so the shared processor is shut down and flushed once.
4. **Routing and sampling do not move.** `DualModeLogProcessor.OnEmit` routes and samples exactly
   as before, and `NewDualModeLogProcessor` keeps its signature and behavior.
   `processorAttributeExporter` and `sharedLogExporter` are deleted.
5. **The logs queue default doubles.** `logs.max.queue.size` now sizes the one queue both routes
   share, so its default rises from 2048 to 4096, the total the two per-route queues held. At the
   default no buffer is lost. The trace default stays 2048.

## Consequences

**Positive.** The exporter never sees overlapping `Export` calls, so stdout output no longer
races. A slow collector delays one export that carries both routes, so neither route's batch
waits out the other's deadline. Shutdown runs one drain, not two back to back. An unlabeled record
is stamped in place before the batch processor's own enqueue clone, with no second clone at export.

**Negative.** `logs.max.queue.size` and `logs.max.batch.size` now bound the two routes together:

- An explicitly set `logs.max.queue.size` is now the total buffer, so at the same value it holds
  half of what the two per-route queues did. At the default nothing shrinks: 4096 is the old total.
- When the queue is full, the SDK drops the oldest record from either route, so a burst of trace
  WARN lines can evict action lines it used to leave alone. That holds at any size.

A deployment that set `logs.max.queue.size` doubles it to keep v0.74.0's total buffer, though not
the separation between the routes. See [migrations.md](migrations.md) `[C75.29]`.

**Neutral.** One OTLP request can now carry records of both `log.type` values. A consumer that
builds its own `DualModeLogProcessor` from two processors is unaffected.

## References

- `observability/logs.go` — `createDualModeProcessor`, `createBatchProcessor`
- `observability/trace_route_stamper.go` — the pre-queue stamp
- `observability/dual_mode_export_test.go` — the overlap and slow-collector pins
- [migrations.md](migrations.md) `[C75.29]`
