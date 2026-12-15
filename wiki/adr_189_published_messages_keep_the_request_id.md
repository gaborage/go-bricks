# ADR-189: Published Messages Keep the Request's Id

**Status:** Accepted
**Date:** 2026-12-15
**Breaking:** yes, silently — a message published from a context that carries a valid id now
carries that id as `X-Request-ID` (and, on the classic AMQP lane, as `CorrelationId`), where it
carried the trace-id of the emitted `traceparent`. No signature or config key moves.
**Amends:** [ADR-070](adr_070_inbound_trace_identifier_validation.md) (the outbound
`X-Request-ID` is the context's own id when it is valid; the alignment its 2026-08-28 amendment
judges is now the fallback)
**Related:** [ADR-068](adr_068_delivery_pipeline.md) (the delivery pipeline that extracts the
consumed carrier) · [outbox.md](outbox.md#trace-propagation) (the outbox row that persists the
publish context)

## Context

The framework's correlation id is the value logged as `correlation_id`. On an HTTP request it is
the caller's `X-Request-ID` when `ValidateRequestID` accepts it, otherwise a minted UUID. On a
consumed message it is the carrier's `X-Request-ID` when valid, otherwise the trace-id of the
carrier's `traceparent`.

`trace.InjectIntoHeaders` is the one emit seam for all three publish lanes: the classic AMQP
publish (`preparePublishing`), the streams publisher, and the outbox, which persists the injected
headers into the row so the relay can rehydrate them. It wrote `X-Request-ID` as the trace-id of
the `traceparent` it emits, and the context's own id only when that `traceparent` carried no
trace-id it could vouch for. Every publish emits a `traceparent` (the context's, or a generated
one), so in practice the published id was always a trace-id.

So when a POST handler publishes a message that the same service consumes, the handler's log
line carries the request's id and the consumer's log line carries a 32-hex trace-id. The two
lines describe one unit of work and cannot be joined on `correlation_id`. The trace-id does not
help either: the handler never logs it under that key.

## Decision

1. **Keep a valid context id.** `InjectIntoHeaders` writes `X-Request-ID` as the context's own id
   (`IDFromContext`) when `ValidateRequestID` accepts it.
2. **Otherwise, align as before.** With no id on the context, or one `ValidateRequestID` refuses,
   `X-Request-ID` is the trace-id of the emitted `traceparent`, judged by `ValidateTraceParent`'s
   charset (ADR-070's 2026-08-28 amendment), and the context's id only when that `traceparent`
   carries none.
3. **Re-validate at the emit seam.** Every framework ingress already validated the context's id,
   but `WithTraceID` and `EnsureTraceID` are exported, so a context id may never have passed a
   door. Judging it again here means an id the seam would refuse never wins step 1; it takes
   the fallback it took before, and the publish-side `CorrelationId` guard keeps the reach it had.
4. **One rule for every lane.** The classic AMQP lane reads `CorrelationId` back from the header
   the injection wrote, so it follows (the single derivation of `[C60.10]` is unchanged). The
   outbox persists the id into the row; the relay rehydrates the publish context with
   `ExtractFromHeaders`, which keeps the carrier's valid `X-Request-ID`, so the relayed message
   carries the same id. The consume side is unchanged: it already preferred a valid carrier
   `X-Request-ID` over the `traceparent`-derived id.

### What still holds

- The `traceparent` and `tracestate` rules are unchanged: a valid pre-set `traceparent` outranks
  the context's, an invalid one is discarded, a generated one fills the gap, and `tracestate`
  travels only beside the `traceparent` it annotates.
- `X-Request-ID` is still always overwritten, never preserved from a pre-set header value.
- `CorrelationId` still equals the `X-Request-ID` header, and is still empty when that id fails
  `ValidateRequestID`.
- The fallback is the alignment ADR-070 judged, byte for byte.

## Limits

- **`X-Request-ID` and the `traceparent` no longer agree on most publishes.** Out of an HTTP
  handler the message carries the request's id as `X-Request-ID` and the trace's id inside the
  `traceparent`. They are two identifiers with two jobs: the first joins log lines on
  `correlation_id`, the second joins spans in a tracing backend.
- **This is correlation, not tracing.** The framework still carries W3C context over RabbitMQ in
  its own headers, not through the OpenTelemetry propagator, and starts no span link between the
  publish and the consume. Real W3C trace propagation over RabbitMQ would be a separate decision
  and a possible future ADR; this one does not take it.

## Alternatives considered

- **Log the trace-id on the HTTP side as well.** Rejected: it adds a second key to every request
  line and still leaves `correlation_id` different on the two ends of the hop, which is the field
  operators join on.
- **Make the HTTP ingress adopt the `traceparent`'s trace-id as its id.** Rejected: it would
  discard a caller's valid `X-Request-ID`, which ADR-070 preserves on purpose, and change the
  `X-Request-ID` every response returns.
- **Preserve a pre-set `X-Request-ID` header.** Rejected: the header map is caller-supplied, and
  the publish context, not the map, is where the framework's id lives.

## Consequences

- **Silent behavior change (`[C75.23]`, superseding `[C60.10]`'s "aligned" value):** the
  published `X-Request-ID`, the classic lane's `CorrelationId`, and the consumer's
  `correlation_id` are the publishing context's id. A query, dedup key or test that expected them
  to equal the `traceparent`'s trace-id must read the `traceparent` instead.
- A handler's log line and the log line of a consumer of a message it published share one
  `correlation_id`, on all three lanes, the outbox relay included.
- A consumer that republishes keeps the id it consumed: its context id is the carrier's valid
  `X-Request-ID`, so the id survives every hop.

## References

- `trace/trace.go` (`InjectIntoHeaders`, `alignTraceID`)
- `messaging/amqp_client.go` (`preparePublishing`), `messaging/streams/publisher.go`
  (`buildMessage`), `outbox/publisher.go` (`marshalHeaders`), `outbox/relay.go` (`ship`)
- See [migrations.md](migrations.md) `[C75.23]`.
