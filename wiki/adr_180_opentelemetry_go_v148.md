# ADR-180: OpenTelemetry Go v1.48.0 — a Framework-Built OTLP/HTTP Client Keeps Per-Attempt Timeouts

**Status:** Accepted
**Date:** 2026-12-08
**Related:** [ADR-137](adr_137_otlp_transport_config_authoritative.md) (OTLP transport config authoritative over env; amended) · [ADR-146](adr_146_windowed_job_summary.md) (names the removed cardinality variable) · [ADR-029](adr_029_graceful_shutdown_order.md) (best-effort observability teardown) · Renovate #2457, #2458

## Context

The bump moves `go.opentelemetry.io/otel` and its SDK and exporters to v1.48.0, the v0 OTLP log
exporters and `sdk/log/logtest` to v0.24.0, `exporters/stdout/stdoutlog` to v1.48.0 (its first
stable release) and `contrib/instrumentation/runtime` to v0.73.0. Upstream changed seven things a
GoBricks deployment can observe:

1. **The OTLP/HTTP exporters bound the whole export, retries included, with their own timeout**
   (#9080). Their one `WithTimeout` (default 10s, or `OTEL_EXPORTER_OTLP_*TIMEOUT`) used to be only
   each attempt's `http.Client.Timeout`; it is now also the deadline of the whole export. GoBricks
   never set it, so a production 60s `observability.<signal>.export.timeout` would have been cut
   to 10s underneath, silently, and a stalled attempt would use up that budget with no retry where
   v0.74.0 timed the attempt out at 10s and retried it inside the key.
2. **`OTEL_GO_X_CARDINALITY_LIMIT` is no longer read** (#9210). The SDK default stays 2000 and
   only `WithCardinalityLimit` changes it.
3. **The deprecated runtime metrics are gone** (contrib #10060). `runtime.go.*` and
   `runtime.uptime`, and the `OTEL_GO_X_DEPRECATED_RUNTIME_METRICS` variable that enabled them,
   no longer exist. `WithMinimumReadMemStatsInterval` is deprecated in favor of
   `WithMinimumRefreshInterval`, which returns a `runtime.ProducerOption` directly.
4. **The periodic metric reader reads `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE`** (#9316) when
   `WithMaxExportBatchSize` is not positive, and reuses a pooled `ResourceMetrics` buffer whose
   producer-owned scopes it clears as soon as `Export` returns.
5. **The OTLP/HTTP trace exporter retries a refused or reset connection** (#9300). Its
   `retryableNetworkError` classifies connection refused, connection reset and EOF as retryable,
   so a trace export against a collector that refuses connections retries until the export's
   deadline, where v1.47.0 failed it at once. The exporters' one-minute retry budget is not a
   deadline: it is compared with the next backoff only after an attempt has returned, and ends
   the retries with `max retry time would elapse` when that backoff would cross it. The
   metric and log HTTP exporters still fail it at once.
6. **`WithHeaders` drops a header whose name is invalid** (GHSA-g3pw-h497-xqr9) on all six OTLP
   exporters and reports `invalid header key` without the name, where v1.47.0 sent it and every
   export of the signal failed. GoBricks feeds `observability.<signal>.headers` into it. The
   gRPC exporters judge a name by gRPC's metadata alphabet, in `OTEL_EXPORTER_OTLP_*HEADERS`
   too.
7. **`TracerProvider.Shutdown` waits for in-flight `OnStart`, `OnEnd` and `ForceFlush` calls**
   (#9070) before shutting a span processor down, and returns `ctx.Err()` without shutting
   down any processor if the context ends first.

## Decision

1. **The three OTLP/HTTP exporters get a framework-built `http.Client`** (`WithHTTPClient`), whose
   `Timeout` is the new per-signal key `observability.<signal>.export.attempt.timeout` (env
   `OBSERVABILITY_<SIGNAL>_EXPORT_ATTEMPT_TIMEOUT`, default 10s in every environment). With a
   supplied client the exporter sets no deadline of its own, so each attempt is bounded by the
   attempt key and the whole export, retries included, by the SDK processor's or reader's
   `export.timeout`, as on v0.74.0. The exporters' one-minute retry budget never cancels a
   request in flight: it only stops a retry whose backoff would cross it, so with
   `export.attempt.timeout: 90s` and `export.timeout: 120s` a stalled first request runs 90s.
   Retry depends on where the attempt times out: a timeout returned by the request round trip
   is retried, one that fires while the response body is read is returned without retry. That
   retry has room only when `export.timeout` exceeds the
   attempt key, which the equal 10s defaults of `observability.environment: development` do not.
   As each upstream exporter package does, the framework keeps one package-level transport per
   signal, built from the exporters' own settings (proxy from the environment, the same dialer,
   idle and handshake limits), not `http.DefaultTransport`, which another package may replace:
   one pool per signal for the life of the process. A client whose signal has an env TLS
   config uses a clone of that transport carrying it, as upstream does.
   - A supplied client bypasses the exporters' construction of TLS from the environment, so the
     framework now reads `OTEL_EXPORTER_OTLP_[<SIGNAL>_]CERTIFICATE`, `..._CLIENT_CERTIFICATE`
     and `..._CLIENT_KEY` itself, mirroring each exporter (the trace and metric exporters apply
     generic then per-signal values, a value that fails to load skipped; the log exporter takes
     the first set key, per-signal first, and drops the env TLS config whole on any failure) and
     sets the result on the client's transport. The exporter, which still parses the same
     variables, reports a load failure.
     The exporters still reject an env CA beside an `http://` (insecure) URL at construction.
   - `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_TIMEOUT` fed only
     the client the exporter built, so they no longer reach the HTTP exporters; the attempt key
     replaces them.
   - A negative attempt key fails `Validate` with `observability.ErrInvalidExportAttemptTimeout`,
     prefixed `trace:`, `metrics:` or `logs:`, judged only when that signal is enabled (tracing
     counts as enabled unless `trace.enabled` is explicitly false). Inside an App `Validate` runs
     during provider construction, so the rejection is a WARN and a no-op provider for every
     signal, not a failed start.
   - The gRPC exporters are unchanged by this ADR: they have no per-attempt bound, ignore the
     attempt key, and still end an export at their own 10s default (or `*_TIMEOUT`); lifting
     that cap is planned follow-up work.
2. **`observability.metrics.cardinalitylimit` stays the only seam and keeps rejecting zero.**
   Unset passes no option, so the SDK default of 2000 applies; there is no unlimited mode, even
   though the SDK now offers one through `WithCardinalityLimit(0)`.
3. **The runtime read floor uses `WithMinimumRefreshInterval`.** The type assertion that guarded
   the old option, and its startup error, are removed.
4. **`metrics.max.batch.size: 0` is documented as an environment passthrough:** it passes no cap,
   so `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` applies when set, and then each batch gets its own
   `metrics.export.timeout` during periodic export and `ForceFlush` (during a `Shutdown` whose context has a deadline the reader applies none, and that deadline bounds the final collection and each batch), as with a positive key. A positive key wins. No code changes; a test
   pins both halves.

## Alternatives considered

- **A single bound through the exporter's `WithTimeout`.** Rejected: on HTTP it sets the attempt
  and the whole export to one value, so an attempt that stalls after connecting consumes the whole
  budget and the retry v0.74.0 made is lost.
- **Leave the exporter default.** Rejected: a production 60s key would be capped at 10s underneath,
  silently, and a stalled attempt would end the export with no retry.
- **A constant per-attempt timeout instead of a key.** Rejected: `OTEL_EXPORTER_OTLP_*TIMEOUT` was
  the per-attempt seam on HTTP and stops working with a supplied client, so an explicit key
  replaces it rather than removing the knob.
- **Accept `cardinalitylimit: 0` as unlimited.** Rejected by the maintainer: an unbounded
  attribute set is a memory hazard, and keeping zero invalid keeps the failure loud.
- **Pass an explicit uncapped size when `metrics.max.batch.size` is 0, so the variable never
  applies.** Rejected: sdk/metric v1.48.0's `collectAndExport` (periodic_reader.go:268-297) gives
  every batch its own export timeout whenever the size is positive, so every default deployment
  would move from one collect-and-export timeout shared per cycle to up to twice the key. The
  passthrough reaches only a deployment that sets a variable new in v1.48.0.

## Consequences

- **Behavior kept:** on all three OTLP/HTTP signals each attempt times out at 10s by default and
  an attempt whose request round trip times out is retried until the signal's `export.timeout`
  ends the export, as on v0.74.0; a timeout while the response body is read is returned without
  retry (`otlptracehttp`/`otlpmetrichttp` v1.48.0 and `otlploghttp` v0.24.0 `client.go`). The
  exporters' one-minute retry budget is checked only after an attempt returns: a retry whose
  backoff would cross it is abandoned before waiting, with `max retry time would elapse`
  (#9632), and a request in flight is never cut by it. The
  retry has room only when `export.timeout` exceeds `export.attempt.timeout`; with the equal 10s
  defaults of `observability.environment: development` the first attempt uses the whole budget.
- **Upstream, passed through:** an OTLP/HTTP trace export retries a refused or reset connection
  (backoff starting near 5s, randomized) until the export's deadline, or until the exporter's
  one-minute retry budget abandons a backoff that would cross it, where v0.74.0 failed it at
  once. The deadline depends on what started the export. A timer- or size-triggered export and
  the final drain on `Shutdown` run on the batch span processor's own context, derived from
  `context.Background()`, bounded by `trace.export.timeout`: `Shutdown` returns `ctx.Err()`
  when its context ends while the drain keeps exporting, and its context reaches only the
  exporter's own `Shutdown`, after the drain. `ForceFlush` passes its context into the export,
  so the earlier of that context and `trace.export.timeout` ends it (`sdk/trace`
  `batch_span_processor.go`). While it retries the batch span processor exports nothing else, so against a dead
  collector each failed batch holds the exporter until that bound, and a trace flush can use
  the whole shutdown budget; metrics and logs still flush, because the provider
  flushes the three signals concurrently, each with the caller's whole context. The App then
  calls `Shutdown` with that same context, so after such a flush `Shutdown` starts on an expired
  context, and its final metric collection and late log exports may not be exported.
  Metric and log export still fail a refused connection at once. To fail faster, lower
  `observability.trace.export.timeout`.
- **Flush and shutdown deadlines of the other signals (SDK v1.48.0):** the log batch processor's
  `ForceFlush` and `Shutdown` pass the caller's context into the final export, each chunk also
  bounded by `logs.export.timeout`; only its timer- or size-triggered exports run on
  `context.Background()` with that timeout (`sdk/log` `batch.go`). The periodic metric reader's
  `ForceFlush` runs the collect-and-export on the reader's own context with
  `metrics.export.timeout`, the caller's context bounding only the wait; its `Shutdown` stops the
  reader's loop, canceling an export that loop is running, then collects and exports on the
  caller's context, and applies no `metrics.export.timeout` when that context carries a deadline
  (`sdk/metric` `periodic_reader.go`). Observable callbacks run inline in that collection, and
  `Shutdown` also waits for a collection its loop is running, so a callback that ignores its
  context holds `Shutdown` past the deadline (`pipeline.go` `produce`).
- **Breaking:** on OTLP/HTTP, `OTEL_EXPORTER_OTLP_TIMEOUT` and the per-signal variants have no
  effect; set `observability.<signal>.export.attempt.timeout`, converting the variable's integer
  milliseconds to a duration (`5000` is `5s`). Only a positive value carries over: a zero or
  negative variable meant no attempt timeout, which the key cannot express, and a negative key
  fails `Validate` ([C75.4](migrations.md)). They still reach the gRPC
  exporters.
- **Breaking:** a negative `export.attempt.timeout` on an enabled signal fails `Validate`, which
  inside an App is a WARN and a no-op provider for every signal.
- **Upstream, passed through:** with `metrics.max.batch.size` at 0, a set
  `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` now caps and splits every metric export, each batch with its
  own export timeout during periodic export and `ForceFlush` (during a `Shutdown` whose context has a deadline the reader applies none, and that deadline bounds the final collection and each batch).
- **Upstream, passed through:** a configured header name the exporter's protocol refuses (an
  `observability.<signal>.headers` name, or an `OTEL_EXPORTER_OTLP_*HEADERS` one on gRPC) is
  dropped, reported as `invalid header key` on stderr, and exports run
  without that header where v0.74.0 failed every export of the signal; correct the name.
- **Breaking (upstream):** a deployment that set only `OTEL_GO_X_CARDINALITY_LIMIT` returns to the
  2000 default; set `observability.metrics.cardinalitylimit`.
- **Breaking (upstream):** `runtime.go.*` and `runtime.uptime` series stop; use the `go.*` runtime
  metrics.
- Informational: the stdout exporters' JSON changes shape (span, event and metric attributes as
  one-key objects; log bodies and attributes in the non-OTLP AnyValue representation). The
  endpoint (`stdout`, the default), not the environment, selects that exporter, so a parser of
  its output needs checking in any environment. The resource schema URL moves from semconv 1.43.0 to 1.45.0 through `resource.Default()`.
  `otel/log/global` moved to its own deprecated module; GoBricks does not import it.
  `TracerProvider.Shutdown` waits for in-flight processor calls and returns `ctx.Err()` without
  shutting down any processor if the context ends first; teardown stays best-effort (ADR-029).
- Test exporters that retain a `*metricdata.ResourceMetrics` past `Export` copy its scope and
  metric slices, as the `Exporter` contract requires.

**Amendment (2026-12-08, [ADR-181](adr_181_otlp_grpc_export_timeout.md)).** The gRPC exporters
are no longer unchanged: they take the signal's `export.timeout` through `WithTimeout`, so a gRPC
export is bounded by the key instead of the exporter's 10s default, and the `*_TIMEOUT` variables
reach no OTLP exporter. A negative `export.timeout` on an enabled signal also fails `Validate`;
`validateAttemptTimeout` became `validateExportTimeouts`, which judges both keys. See
[migrations.md](migrations.md) `[C75.9]`, `[C75.10]`.

## References

- `observability/otlp_http_client.go` (`newOTLPHTTPTransport`, `newOTLPHTTPClient`, `otlpEnvTLSConfig`, `otlpLogsEnvTLSConfig`), `observability/provider.go` (`createOTLPHTTPExporter`), `observability/metrics.go` (`createOTLPHTTPMetricExporter`, `newRuntimeReadFloorOption`), `observability/logs.go` (`createOTLPHTTPLogExporter`), `observability/config.go` (`AttemptConfig`, `validateExportTimeouts`), `observability/errors.go` (`ErrInvalidExportAttemptTimeout`)
- `observability/export_timeout_test.go` (`TestOTLPHTTPExportersBoundEachAttemptByTheAttemptKey`, `TestExportTimeoutBoundsTheWholeHTTPExport`), `observability/otlp_http_client_test.go`, `observability/metrics_test.go` (`TestMetricsMaxBatchSizeZeroLetsTheEnvironmentCap`, `TestMetricsMaxBatchSizePositiveWinsOverTheEnvironment`)
- See [migrations.md](migrations.md) `[C75.2]`, `[C75.3]`, `[C75.4]`, `[C75.5]`, `[C75.6]`, `[C75.7]`, `[C75.8]`.
