# ADR-181: OTLP/gRPC Exports Are Bounded by `export.timeout`

**Status:** Accepted
**Date:** 2026-12-08
**Related:** [ADR-180](adr_180_opentelemetry_go_v148.md) (OpenTelemetry Go v1.48.0; amended) · [ADR-137](adr_137_otlp_transport_config_authoritative.md) (OTLP transport config authoritative over env; amended) · [ADR-029](adr_029_graceful_shutdown_order.md) (best-effort observability teardown)

## Context

`observability.<signal>.export.timeout` (10s when `observability.environment` is `development` or
the endpoint is `stdout`, 60s otherwise) is the documented bound of one export. ADR-180 made it
hold on OTLP/HTTP by giving the HTTP exporters a framework-built client, and left the three
OTLP/gRPC exporters as they were: GoBricks passed them no `WithTimeout`, so each gRPC exporter set
its own export deadline of 10s (or `OTEL_EXPORTER_OTLP_[<SIGNAL>_]TIMEOUT`) underneath the
processor's. A production 60s key was therefore silently capped at 10s on gRPC, and an
environment variable the framework does not document decided the real bound.

In `otlptracegrpc`, `otlpmetricgrpc` and `otlploggrpc` v1.48.0 the exporter's timeout is the
deadline of the whole export, retries included (`exportContext`); a zero or negative timeout sets
no deadline. Measured against an unreachable collector with `WithTimeout(25s)`, the exporter
retries for the whole 25s, where without the option it stops at 10s.

ADR-180 rejected a negative `export.attempt.timeout`, but `export.timeout` itself was never
validated: a negative value passed `ApplyDefaults` (which only fills zero) and reached the SDK,
where the batch span processor treats it as no deadline and the periodic metric reader and batch
log processor fall back to their 30s default. Handed to the gRPC exporters as their timeout, it
would also remove the exporter's deadline.

## Decision

1. **The three OTLP/gRPC exporters take the signal's `export.timeout` through `WithTimeout`**
   (`createOTLPGRPCExporter`, `createOTLPGRPCMetricExporter`, `createOTLPGRPCLogExporter`). The
   key now bounds a gRPC export, retries included, as it does on HTTP. The exporters' one-minute
   retry budget is not a deadline: it is compared with the next backoff only after an attempt
   has returned, and ends the retries when that backoff would cross it; with no per-attempt
   bound on gRPC, a stalled attempt runs until the key ends the export. The option wins over `OTEL_EXPORTER_OTLP_TIMEOUT` and the
   per-signal variants, so those variables reach no OTLP exporter.
2. **A negative `export.timeout` fails `Validate`** with the new
   `observability.ErrInvalidExportTimeout`, prefixed `trace:`, `metrics:` or `logs:`, under the
   same gating as the attempt key: tracing is judged unless `trace.enabled` is explicitly false,
   metrics and logs when enabled, which inside an App includes an unset `enabled`, because
   `ApplyDefaults` turns every unset signal on before `Validate` runs. One helper, `validateExportTimeouts`, judges both keys of
   a signal. Inside an App `Validate` runs during provider construction, so the rejection is a
   WARN and a no-op provider for every signal, not a failed start.
3. The OTLP/HTTP exporters are unchanged: they keep the framework-built client and its
   per-attempt key from ADR-180. The gRPC exporters get no per-attempt bound.

## Alternatives considered

- **Leave the gRPC exporters on their own 10s default.** Rejected: the key the framework
  documents as the export bound would not bound gRPC exports, and an undocumented environment
  variable would.
- **Pass `min(export.timeout, 10s)` to keep today's hold time.** Rejected: an implicit cap the
  operator cannot see or configure; a deployment that wants a shorter hold lowers the key.
- **A separate gRPC timeout key.** Rejected: a second knob for the same bound; `export.timeout`
  already means the bound of one export on every other path.
- **Clamp a negative `export.timeout` to the default.** Rejected: a silent fallback; a negative
  duration is a configuration error and is reported as one.

## Consequences

- **Breaking (silent):** against an unreachable collector a gRPC export retries until the
  signal's `export.timeout` ends it, or until the one-minute retry budget abandons a backoff that
  would cross it, so for up to 60s outside `development` where it ended at 10s. While it retries the batch span and log processors export nothing else and the
  periodic metric reader starts no new collection, so each failed export holds its signal for up
  to the whole key (a capped metric flush takes one key for the collection and one per batch),
  and a flush against a dead collector can use the caller's whole context. The three signals
  flush concurrently, so one signal's hold does not cost the others their flush, but the App
  then calls `Shutdown` with the same context, which starts expired, so its final metric
  collection and late log exports may not be exported. The exporter applies the key to each
  export during `Shutdown` too, where the periodic reader applies no export timeout of its own
  when the context has a deadline. To fail faster, lower the key.
- **Breaking (silent):** `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_TIMEOUT`
  no longer reach the gRPC exporters. The old per-export bound was whichever ended first of the
  exporter's timeout (the variable; 10s when unset; none when zero or negative) and the caller's deadline
  (`export.timeout`; for the periodic reader's `Shutdown` export, the shutdown context alone). To
  keep it, set `observability.<signal>.export.timeout` to the smaller of a positive variable and
  the key's current value, and keep the key when the variable is zero or negative (a zero key
  becomes the environment default; a negative key fails `Validate`, so never carry a negative
  variable over). For metrics, keeping the key keeps the periodic and `ForceFlush` bound, not
  necessarily the `Shutdown` one: with no exporter deadline, the final export at `Shutdown` ran
  until the shutdown context ended, and the key now bounds it (a 60s key with 120s left on the
  shutdown context: up to 120s before, 60s now). With a positive variable, on a metrics signal one key cannot keep both the periodic and `ForceFlush`
  bound (the smaller) and the `Shutdown` bound (the variable): the smaller keeps the first and
  shortens the second, the variable keeps the second and lengthens the first. Convert the
  variable's integer milliseconds to a duration (`5000` is `5s`; a bare `5000` fails to decode
  and the App fails to start), and move a value an OTLP/HTTP signal also read to its attempt key
  (ADR-180) before deleting the variable.
- **Breaking:** a negative `export.timeout` on an enabled signal fails `Validate`, which inside an
  App is a WARN and a no-op provider for every signal.
- With the `development` default (10s) the gRPC hold is unchanged unless a `*_TIMEOUT` variable
  was set.

## References

- `observability/provider.go` (`createOTLPGRPCExporter`), `observability/metrics.go` (`createOTLPGRPCMetricExporter`), `observability/logs.go` (`createOTLPGRPCLogExporter`), `observability/config.go` (`validateExportTimeouts`), `observability/errors.go` (`ErrInvalidExportTimeout`)
- `observability/export_timeout_test.go` (`TestOTLPGRPCExportersAreBoundedByTheExportTimeoutKey`), `observability/config_test.go` (`TestConfigValidateExportTimeout`), `observability/provider_test.go` (`TestNewProviderInvalidConfig`, case `negative_export_timeout`)
- See [migrations.md](migrations.md) `[C75.9]`, `[C75.10]`.
