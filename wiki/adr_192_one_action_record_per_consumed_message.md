# ADR-192: One Action Record per Consumed RabbitMQ Message

**Status:** Accepted
**Date:** 2026-12-16
**Breaking:** no — no exported name or config key moves. A silent behavior change (`[C75.28]`).
**Related:** [ADR-068](adr_068_delivery_pipeline.md) (the delivery pipeline both messaging lanes share) · [ADR-190](adr_190_context_log_line_ids.md) (every message is its own unit of work) · [ADR-081](adr_081_recovered_panic_values_reported_by_type.md) (a panic is reported by type) · [ADR-059](adr_059_streams_consumption.md) (the streams lane logs no success)

## Context

An HTTP request ends in one action record, the access line: `log.type: action`, which the
dual-mode log processor exports at every severity and every sampling rate, with the request's
`tenant`, a `result_code` and four counters (`amqp_published`, `amqp_elapsed`, `db_queries`,
`db_elapsed`). A consumed message had no record of that kind. Its outcome line carried
`correlation_id` and `processing_time`, but no counters, no tenant and no `log.type`, so a
success line was an ordinary INFO line that never reached OTLP (the registry kept the stdout-only
logger, [ADR-194](adr_194_startup_telemetry_before_managers.md)), and the default
`observability.logs.samplingrate` of 0.0 would have sampled it away; nothing on it said how much
work the message did.
Since ADR-190 the message's unit of work holds those counters; nothing wrote them.

The access line and the scheduler's job line each wrote the shared fields by hand. A third copy
would let the three drift apart in exactly the keys a log query joins them on.

## Decision

1. **`internal/actionline` holds the fields every action record shares**: `tenant` (only when
   the unit had one), `log.type: action`, `result_code` and the four counters, read once from the
   unit's context when it finishes (`From`) and written in one place (`Stamp`). The access line
   adopts it now. The scheduler's job line keeps writing them by hand for the moment: its DEBUG
   variant leaves out `log.type` on purpose.
2. **`delivery.AppendOutcome` writes the record**, so both lanes and every outcome get it from
   the one place they already share. Beyond the shared fields it adds `action` (`consume:<queue
   or stream>`) and `messaging.message.body.size`. `delivery.Run` reads the summary from the
   message's context after the handler finishes, so the tenant is the one the delivery ran under
   (a stamp it refused is never it) and the counters are the handler's own calls.
3. **The existing result lines become the records.** Their message texts and levels are
   unchanged, so saved queries still match. On the classic lane that is the success, failure and
   panic lines. The streams lane still writes nothing for a success (a stream is a
   high-throughput ordered log); its failure and panic lines, and a failed hold replay's line,
   become records. Each failed replay is its own record, and its `tenant` is the held row's.
4. **`delivery.Result` carries plain values, never a context.** The summary is copied onto it
   as strings and integers, so the field-by-field guard that proves no panic value is kept
   (ADR-081) still inspects all of it.

## Limits

- **`result_code` is `INFO` or `ERROR`.** It follows the outcome alone. On HTTP a WARN or ERROR
  line the handler logs through the request context raises the access line's level and code; a
  delivery has no such hook, so a consumer that logs a WARN still gets `INFO` on success.
- **A panic while writing the outcome line leaves no record.** The pipeline recovers it and
  settles the delivery as a failure, but writes no outcome line for it: a nack without requeue on
  the classic lane; on the streams lane no offset commit, or, with a hold enabled, a park in the
  hold, after which the offset commits.
- **Cost.** One record per consumed message on the classic lane, and one per failure on the
  streams lane. Where the consumer's logger exports over OTLP, `log.type: action` routes it past
  sampling, so it is exported at every `observability.logs.samplingrate`. `log.level: warn`
  turns off the success records; failure records stay. A sensitive-field needle, from
  `log.sensitivefields` or `app.Options.LoggerFilterConfig`, that matches one of the record's keys
  masks that field: a masked size or counter holds the mask string, and a masked `log.type`
  (`type`, say) routes the record as a trace record, so its success records are sampled like any
  INFO line. No default needle matches.
- The access line's keys keep their set, but `tenant`, `log.type`, `result_code` and the four
  counters now come before `request_id`. JSON readers are unaffected.

## Alternatives considered

- **Write the record in `messaging/registry.go`.** Rejected: that is the classic lane alone, so
  the streams lane would need a second copy, which is the drift this ADR removes.
- **Put the message's context on `Result` and read the fields in the lane.** Rejected: `Result`
  crosses both lanes and is guarded field by field against keeping a panic value; a context is
  opaque to that guard.
- **Raise `result_code` on a WARN the handler logs, as HTTP does.** Rejected for now: it needs a
  severity hook on every message's context, which no lane needs for anything else.
- **Log a success record on the streams lane too.** Rejected: one line per message on a stream
  would dwarf every other line the service writes, and its duration is already on the span and
  the histogram.

## Consequences

- A consumed message can be counted, timed and attributed to a tenant from its log record alone,
  with the same keys as a request, and joined to the request that published it on
  `correlation_id` and to its own handler lines on `action_id` (ADR-190). The exception is a
  publish whose own headers pre-set a valid `traceparent`: it brings its own id, so the
  consumer's `correlation_id` is that id instead ([ADR-189](adr_189_published_messages_keep_the_request_id.md)).
- The access line and the messaging records share one definition of their common fields.
- A disabled success line skips building its fields, so `log.level: warn` costs no allocation
  per message for it.

## References

- `internal/actionline` (`Summary`, `From`, `Stamp`) · `messaging/internal/delivery/delivery.go`
  (`AppendOutcome`, `Run`) · `server/logger.go` (`buildLogEvent`) · `messaging/streams/hold.go`
  (`replay`)
- [migrations.md](migrations.md) `[C75.28]` · [messaging.md](messaging.md#message-error-handling)
