# ADR-189: Published Messages Keep the Request's Id

**Status:** Accepted
**Date:** 2026-12-15
**Breaking:** yes, silently — a message published from a context that carries a valid id now
carries that id as `X-Request-ID` (and, on the classic AMQP lane, as `CorrelationId`), where it
carried the trace-id of the emitted `traceparent`, unless a valid pre-set `traceparent` brings its
own (Decision 4). No signature or config key moves.
**Amends:** [ADR-070](adr_070_inbound_trace_identifier_validation.md) (the outbound
`X-Request-ID` is the context's own id when it is valid and no pre-set `traceparent` brings its
own; the alignment its 2026-08-28 amendment judges is now the fallback)
**Related:** [ADR-068](adr_068_delivery_pipeline.md) (the delivery pipeline that extracts the
consumed carrier) · [outbox.md](outbox.md#trace-propagation) (the outbox row that persists the
publish context)

## Context

The framework's correlation id is the value logged as `correlation_id`. On an HTTP request it is
the caller's `X-Request-ID` when `ValidateRequestID` accepts it, otherwise a minted UUID. On a
consumed message it is the carrier's `X-Request-ID` when valid, otherwise the trace-id of the
carrier's `traceparent`, otherwise a minted UUID.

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
   (`IDFromContext`) when `ValidateRequestID` accepts it. The id is judged again at this seam
   because `WithTraceID` is exported, so a context id may never have passed an ingress door; one
   the seam refuses never wins this step.
2. **Otherwise, align as before.** With no id on the context, or one
   `ValidateRequestID` refuses, `X-Request-ID` is the trace-id of the emitted `traceparent`, judged
   by `ValidateTraceParent`'s charset (ADR-070's 2026-08-28 amendment). When that `traceparent`
   carries none, it is now a fresh id: the seam never writes an id `ValidateRequestID` refuses, so the
   classic lane's `CorrelationId` is never left empty.
3. **One rule for every lane.** The three publish lanes in Context all emit through this seam, so
   each follows it. The classic lane's `CorrelationId` reads the header back (`[C60.10]`'s single
   derivation is unchanged), and the consume side already preferred a valid carrier
   `X-Request-ID`.
4. **A pre-set `traceparent` brings its own id.** When a valid `traceparent` is already in the
   outgoing headers (a caller's own headers or properties, or an outbox row the relay replays),
   `X-Request-ID` comes from that same carrier, ahead of steps 1 and 2: its pre-set `X-Request-ID`
   when that is a string `ValidateRequestID` accepts, otherwise the `traceparent`'s trace-id, so a
   message never straddles two traces (ADR-070).

### What still holds

The `traceparent` and `tracestate` rules are unchanged: a valid pre-set `traceparent` outranks the
context's, an invalid one is discarded, a generated one fills the gap, and `tracestate` travels
only beside the `traceparent` it annotates. The rest of what is unchanged is listed in `[C75.23]`.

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
- **Preserve every pre-set `X-Request-ID` header.** Rejected: without its own pre-set
  `traceparent` it belongs to no trace this hop emits, and the publish context is where the
  framework's id lives. It is kept only beside that `traceparent` (Decision 4).

## Consequences

- **Silent behavior change (`[C75.23]`, superseding `[C60.10]`'s "aligned" value):** the
  published `X-Request-ID`, the classic lane's `CorrelationId`, and the consumer's
  `correlation_id` are the publishing context's valid id unless a pre-set `traceparent` brings its
  own (Decision 4). A query or test that expected them to equal the `traceparent`'s trace-id must
  read the `traceparent` instead; a dedup key moves to a per-message id (below).
- A handler's log line and the log line of a consumer of a message it published share one
  `correlation_id`, on all three lanes, the outbox relay included, unless the handler's own
  headers or properties pre-set a valid `traceparent`: that carrier brings its own id (Decision
  4), so the consumer logs its valid pre-set `X-Request-ID`, or else its trace-id.
- A consumer that republishes keeps the id it consumed: its context id is the carrier's valid
  `X-Request-ID`, so the id survives every hop whose republish pre-sets no valid `traceparent`.
  One that does gets that carrier's id instead (Decision 4).
- Two publishes from one request now share one `CorrelationId`, where each publish from a context
  with no inbound `traceparent` carried a freshly generated trace-id, so code that relied on
  `CorrelationId` being unique per publish needs a per-message id instead. To deduplicate on the
  classic lane, use `Metadata.DedupKey()` (a sealed event's `<sign family>:<jti>` key, else the
  outbox event-id stamp, else `MessageId`). The `MessageId` fallback is checked for shape, not
  uniqueness: a producer that reuses one `MessageId` across distinct events makes the ledger skip
  the later ones, so such a queue needs the outbox stamp or a key of the consumer's own. To match a
  reply to its request, the requester sends its own per-request id in a header or the payload and
  the replier echoes it back: a reply's `DedupKey()` names the reply, not the request. A streams
  handler gets no `Metadata`, so on that lane the publisher puts its own id in a header or the
  payload for either use. The framework's own confirm, return and dedup matching never keyed on
  `CorrelationId`.

## References

- `trace/trace.go` (`InjectIntoHeaders`)
- `messaging/amqp_client.go` (`preparePublishing`), `messaging/streams/publisher.go`
  (`buildMessage`), `outbox/publisher.go` (`marshalHeaders`), `outbox/relay.go` (`ship`)
- See [migrations.md](migrations.md) `[C75.23]`.
