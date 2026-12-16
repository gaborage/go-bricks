# ADR-190: Context-Bound Log Lines Carry the Correlation and Action Ids

**Status:** Accepted
**Date:** 2026-12-15
**Breaking:** no — no exported name is removed or changes signature; `logger.FieldActionID` is new. A silent behavior change (`[C75.24]`).
**Related:** [ADR-070](adr_070_inbound_trace_identifier_validation.md) (the request id is validated before use) · [ADR-068](adr_068_delivery_pipeline.md) (the delivery pipeline both messaging lanes share) · [ADR-006](adr_006_otlp_log_export.md) (the OTel log bridge reads `trace_id`/`span_id`)

## Context

A POST handler logs through `log.WithContext(ctx)`, publishes a message, and the same service
consumes it. Three kinds of line come out of that: the request's access line, the handler's own
lines, and the consumer's lines. The access line and both messaging lanes' outcome lines carry
`correlation_id`, the framework's cross-service id. The handler's own lines did not: a
context-bound line carried only `trace_id` and `span_id`, and only while a tracer provider was
registered. With tracing off, a handler's line could not be joined to its request at all; with
tracing on, it joined the trace but not the access line or the consumer's lines, which are
searched by `correlation_id`.

Nothing on those lines named the unit of work either. A request and the message it caused share
a `correlation_id` by design, so that id cannot tell the request's lines from the consumer's.

## Decision

1. **`action_id` is the id of the unit of work.** Every HTTP request, every consumed message and
   every scheduled job run is one unit (`internal/action`), started by the server's request
   enrichment, by `delivery.Run` and by the scheduler's `executeJob`, after the unit's span has
   started. Its id is that span's id when a local span exists, so a handler line under a child
   span still carries the unit's id in `action_id` while `span_id` names the child. Otherwise
   (tracing off, or only a remote parent) it is a random id of the same 16-hex shape, drawn on
   first use, so a unit whose lines are all disabled draws nothing. A remote parent never
   supplies it: every consumer of one message would otherwise share the publisher's span id.
2. **Every `WithContext` line carries the ids the context holds.** `correlation_id` (the request
   id in the context, `trace.IDFromContext`), `action_id`, and `trace_id`/`span_id` when a span
   is active. One rule decides each of the four keys:
   - a value the line sets itself wins, through any setter, or through `WithFields` bound before
     or after `WithContext`;
   - a missing id is written when the line is sent, exactly once;
   - `correlation_id` and `action_id` go through the same name masking as any other field, so a
     `log.sensitivefields` needle that names one masks it, and the correlation id from the
     context passes the opaque-payload door ([ADR-086](adr_086_mask_inside_opaque_payloads.md)) like
     any string. `trace_id` and `span_id` from the context are never masked: the OTel log bridge
     reads them to tie the line to its trace, and no needle may cut that.
   Rebinding with another context replaces the ids. A line that set `trace_id` or `span_id`
   itself used to carry the key twice; it now carries its own value once.
3. **The only new exported name is `logger.FieldActionID`.** The `Logger` and `LogEvent`
   interfaces are unchanged.

## Limits

- A line whose application sets its own, different `correlation_id` keeps it and does not join.
- A line written without `WithContext`, or through a zerolog logger the application put in the
  context (`zerolog.Ctx`), which `WithContext` returns as it is, gets no ids.
- The name filter matches needles as case-insensitive substrings. A needle such as `_id` masks
  `correlation_id` and `action_id` on context-bound lines, as it already masked the access line's
  `correlation_id`; the line then joins nothing by those keys. A `trace_id` or `span_id` the line
  sets itself is filtered like any other field of the line.
- The ids are written last, after the line's own fields, where `trace_id`/`span_id` used to come
  first. JSON readers are unaffected; a reader that matches raw text by position is not.

## Alternatives considered

- **Bake the ids into the bound logger with zerolog's `With()`, as `trace_id`/`span_id` were.**
  Rejected: a line that sets the key itself then writes it twice, and `With()` fields bypass the
  name filter, which `correlation_id` and `action_id` must pass.
- **Mask all four ids.** Rejected: a common needle such as `_id` would then mask `trace_id` and
  `span_id` and silently break log-trace correlation in the OTel bridge, which never depended on
  the needle list before.
- **Drop the context's value when the line sets its own, by rewriting the line.** Rejected: the
  logger cannot remove a field zerolog has already encoded; deciding at send time, from what the
  line set, is the only order that never loses the application's value.
- **Write the ids as strings.** Rejected for the three OTel-shaped ids: they are kept raw and
  hex-encoded straight into the line, so binding a logger allocates no id strings.

## Consequences

- A handler's context-bound lines join the access line, and the consumer's lines, on
  `correlation_id`, with tracing on or off; `action_id` tells the request's lines from the
  consumer's. The exception is a publish whose own headers pre-set a valid `traceparent`: it
  brings its own id (the `X-Request-ID` preset beside it when valid, else its trace-id), so the
  consumer's lines carry that id instead ([ADR-189](adr_189_published_messages_keep_the_request_id.md)).
- Binding a logger is one 96-byte allocation with or without a span, and takes about 90 ns. The
  old binding took 40 ns without a span, and 180 ns and three allocations (656 B) under one, for a
  logger context and two id strings from `With()`. The masking decisions for `correlation_id` and
  `action_id` are made once per filter, and the correlation id passes the payload door once per
  bind, so a line repeats neither. A bound line costs about 100 ns without a span and 130 ns under
  one, against 70 ns before, which is the time spent encoding the ids it now carries. An unbound
  line keeps its cost, and its one event allocation shrinks from 32 to 24 B. Measured on one
  developer machine.
- A bound logger holds its unit of work, and so the unit's context, for as long as the logger
  lives.
- The pinned request rows do not move (their logger double ignores the context); the
  per-delivery number falls where a tracer is live.

## References

- `logger/context_ids.go` (`fillIDs`) · `logger/logger.go` (`WithContext`, `WithFields`) ·
  `internal/action` (`Start`)
- [migrations.md](migrations.md) `[C75.24]` · [observability.md](observability.md#correlation-fields-and-exemplars)
