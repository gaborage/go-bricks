# Observability (Deep Dive)

GoBricks provides production-grade observability built on OpenTelemetry: distributed tracing with W3C traceparent propagation, runtime and custom metrics, structured logging with dual-mode export, and health endpoints. This page captures the framework-level details, the custom metrics API exposed to modules, and pointers to the vendor-specific configuration guides.

## Observability

**Key Features:** W3C traceparent propagation, OpenTelemetry metrics (database/HTTP/AMQP/readiness/Go runtime), health endpoints (`/health`, `/ready`), dual-mode logging with conditional sampling, batching and export timeouts gated on `observability.environment` (500ms/10s for `development`, 5s/60s otherwise — see [Export timeouts](#export-timeouts))

**Per-Subsystem Instrumented Meters:** The framework ships four automatically-instrumented meters alongside the Go runtime meter. `go-bricks/database` records query durations and pool utilisation. `go-bricks/messaging` records AMQP publish and consume durations, `messaging.settlement.total` (`lane`, `outcome`) and `messaging.connection.dial.failures` (`failure.reason`). `go-bricks/httpclient` records five outbound HTTP instruments: `http.client.request.duration`, `http.client.active_requests`, `http.client.request.body.size`, `http.client.response.body.size`, and `http.client.retries.total`. `go-bricks/app` records the readiness and manager gauges (see "Readiness and Manager Gauges" below). When `observability.enabled` is false no metrics are emitted; the `database` meter additionally short-circuits before building any attributes (true zero overhead), while `messaging`/`httpclient` route into the global no-op provider (data discarded, attribute construction not yet skipped — a tracked follow-up). See [httpclient.md#metrics](httpclient.md#metrics) for the full attribute reference.

**Per-Subsystem Instrumented Tracers:** The framework ships three OTel tracers under matching scopes. `go-bricks/database` emits CLIENT-kind spans per query. `go-bricks/messaging` emits PRODUCER/CONSUMER spans per AMQP publish/consume. `go-bricks/httpclient` emits CLIENT-kind spans per outbound HTTP call — one parent "Do" span (the logical request rollup) and one child attempt span per retry attempt — and injects `traceparent` headers via the OTel propagator so downstream services join the trace. When `observability.enabled` is false no spans are emitted; the `database` tracer additionally short-circuits before building any span attributes (true zero overhead), while `messaging`/`httpclient` route into the global no-op provider (spans dropped, attribute construction not yet skipped — a tracked follow-up). See [httpclient.md#tracing](httpclient.md#tracing) for the span tree, attribute reference, and status-mapping rules.

**Trace Sampling:** `observability.trace.sample.rate` (default `1.0`) applies where this service makes the sampling decision: to root spans, and to spans whose remote parent arrived marked sampled, so neither an upstream `-01` flag nor the httpclient fallback `traceparent` can force recording. A remote parent marked not sampled (a `traceparent` ending `-00`) always drops the span at any rate, and a span under a local parent inherits that parent's decision. `0.0` records nothing unless another `TracerProvider` in the process supplies a sampled local parent. Below `1.0`, a trace sampled upstream at a higher rate, or by a different algorithm, can lose this service's spans. See [ADR-138](adr_138_parent_based_sampling.md).

**Group-Scoped 404 Route Labels (echo v5.3.0):** After the echo v5.3.0 upgrade, a 404 for an unmatched sub-path (or a wrong-method request) under a middleware-bearing group — e.g. the scheduler `/_sys` CIDR-gated group or the debug group — now resolves to that group's implicit `/*` catch-all, so its incoming-request span and metrics carry `http.route = "/<group-prefix>/*"` (span name `<METHOD> /<group-prefix>/*` — the span keeps the request method, e.g. `GET /<group-prefix>/*`, or `POST /<group-prefix>/*` for a wrong-method request) instead of the previous empty-route / bare-`GET` bucket. This is a low-cardinality change (one new series per middleware-bearing group prefix); operators with dashboards or alerts keyed on `http.route` for those 404s should expect the new series and re-point any query that matched the old empty/`GET` bucket.

**Masked `url.path`:** The access log (its `url.path` field and its message) and the incoming-request span report `url.path` as the matched route template with each parameter value and the wildcard tail replaced by `REDACTED`, never the request path: `GET /cards/<PAN>` on `/cards/:pan` logs `url.path=/cards/REDACTED` beside `http.route=/cards/:pan`, whether the value arrived plain or percent-encoded. A request that matched no template (a root 404) logs the bare `REDACTED`. The framework's WARN and ERROR lines (tenant rejection, tenant-owned family refusal, IP pre-guard, forwarded client cert, panic guard) print the same rendering as `path`. Each engine logs one `[server.paths]` INFO line as its listener starts, naming the rule, the listener (`application`, or `probe`) and the token (`REDACTED`). Key dashboards and alerts on `http.route`; read concrete paths at the edge. See [ADR-167](adr_167_inbound_paths_render_from_route_template.md).

**Go Runtime Metrics:** Auto-exports memory, goroutines, GOMAXPROCS, scheduler latency, GC config when `observability.enabled: true`. Follows [OpenTelemetry semantic conventions](https://opentelemetry.io/docs/specs/semconv/runtime/go-metrics/)

- **Freshness:** every periodic export carries a fresh `runtime/metrics` read. GoBricks sets the runtime read floor to half of `observability.metrics.interval` for both the `go.*` instruments and the `go.schedule.duration` producer, instead of upstream's 15s default, which would repeat a sample at any interval below 15s.
- A ForceFlush, including the final collect at Shutdown, within half an interval of the last export repeats that export's runtime values; the periodic cadence restarts from the flush, so later exports stay fresh.
- **Only the `go.*` names:** the deprecated `runtime.go.*` and `runtime.uptime` instruments, and the `OTEL_GO_X_DEPRECATED_RUNTIME_METRICS` variable that enabled them, are gone upstream, so no export calls the stop-the-world `runtime.ReadMemStats` ([ADR-180](adr_180_opentelemetry_go_v148.md)).

**Metric Export Batching:** `observability.metrics.max.batch.size` (env `OBSERVABILITY_METRICS_MAX_BATCH_SIZE`) caps the metric data points per Export call. With a positive size, one collection cycle splits into `ceil(points/size)` calls; [Export timeouts](#export-timeouts) says how `metrics.export.timeout` applies to them. Its default `0` passes **no cap**, the opposite of `trace.max.batch.size` and `logs.max.batch.size`, where `0` becomes 512, so the SDK's `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` caps exports when set and they stay uncapped otherwise; a positive key wins over that variable, and a negative value fails validation. The OTLP metric exporters reject any single export request over 64 MiB, and uncapped that request is the whole cycle; batching is the only lever against it, since each batch is exported on its own and one oversized batch fails without the rest, though a point cap cannot guarantee a byte size. The key replaces the experimental `OTEL_GO_X_METRIC_EXPORT_BATCH_SIZE`, which the SDK no longer reads.

**Metric Cardinality Limit:** `observability.metrics.cardinalitylimit` (env `OBSERVABILITY_METRICS_CARDINALITYLIMIT`) caps the attribute sets each instrument keeps per reader. A limit of L keeps L-1 sets plus one `otel.metric.overflow=true` series that absorbs the rest, silently. For synchronous instruments under cumulative temporality every set lives for the whole process, so it is a lifetime cap; under `temporality: delta` it applies per cycle to counters and histograms, which is the mitigation when a dimension churns, while UpDownCounters and gauges stay cumulative and keep the lifetime cap. GoBricks itself adds dimensions that can pass the SDK default of 2000: the tenant as `db.namespace` on cache metrics, `server.address` on httpclient metrics, and AMQP routing keys. Unlike every other metrics key it has no explicit default: unset passes no option, so the SDK default of 2000 applies; no environment variable changes it (the SDK stopped reading `OTEL_GO_X_CARDINALITY_LIMIT`, [ADR-180](adr_180_opentelemetry_go_v148.md)). Zero or negative fails validation: there is no unlimited mode. A per-instrument-kind limit (`WithCardinalityLimitSelector`) is not offered, and because this key is a scalar leaf, one would need a sibling key rather than a nested form.

**Which loggers export:** with OTLP log export on, `deps.Logger`, the App, the HTTP server and the resource managers all write through the bridge. So does every logger a manager hands down: the AMQP client, the consumer registry and its per-message action records, query tracking, the framework's cache connector wrapper, and the `logger.Logger` a custom `Options.DatabaseConnector` or `Options.MessagingClientFactory` receives. Lines written before telemetry starts, such as `Starting application` and the observability setup lines, never reach OTLP; neither do lines from the logger `app.New` returns after a startup that failed before `ResolveDependencies` published the provider, such as a resource-plan or cache-manager failure (the stdout-only logger), nor lines written after the provider shuts down ([ADR-194](adr_194_startup_telemetry_before_managers.md)).

**Dual-Mode Logging:** `DualModeLogProcessor` routes logs by `log.type`:

- **Action logs** (`log.type="action"`): Always exported at 100% (request summaries)
- **Trace logs** (`log.type="trace"`): ERROR/WARN always exported, INFO/DEBUG sampled by `samplingrate`
- Configure via `observability.logs.samplingrate` (0.0-1.0, default 0.0 drops INFO/DEBUG; resolution 0.01%, so a rate below 0.00005 exports nothing)
- Sampling is deterministic per trace (all logs in same trace sampled together)
- Both routes feed **one** batch processor, so the log exporter gets one `Export` at a time, as the SDK requires. `observability.logs.max.queue.size` (default 4096, the total two per-route queues of 2048 used to hold) and `logs.max.batch.size` bound the two routes together, and when the queue is full the SDK drops the oldest record from either route ([ADR-193](adr_193_dual_mode_single_batch_processor.md))
- **All** resource attributes ride the OTLP `ResourceLogs.resource` block once per batch — the identity keys (`service.*`, `deployment.environment.name`, `telemetry.sdk.*`) and anything your deployment injects via `OTEL_RESOURCE_ATTRIBUTES` / `OTEL_SERVICE_NAME` alike. `log.type` is the only record-level attribute the framework injects (the trace route stamps `"trace"` when a record is emitted), and only on records that don't already carry one; log fields your own code sets are untouched ([ADR-056](adr_056_log_enricher_delta_attributes.md))
- The log exporters are still pre-1.0 while the Logs API and SDK are stable; GoBricks uses them only inside `observability/logs.go`.
- Depth limit: the SDK replaces array/map attribute values nested deeper than 64 with an empty value; GoBricks passes no override and exposes no key.

**Reserved log attribute namespaces:** a record attribute deliberately wins over the attribute a processor would stamp on key collision, so the OTel bridge reserves the resource-identity namespaces at the boundary where zerolog field names become record attributes. A top-level log field whose key starts with `service.` or `telemetry.sdk.`, or equals `deployment.environment.name`, is remapped under the `app.` prefix with its value preserved (`service.name` → `app.service.name`), and the first remap per bridge instance (one bridge per process in practice) emits a one-time WARN record (`reserved.keys` names the offending keys — never their values). `log.type` is intentionally not reserved. `app.*` keys are caller-supplied and unauthenticated — never treat them as service identity. Nested map values are not remapped: they flatten under their parent key and cannot collide with bare resource keys. See [ADR-055](adr_055_reserved_log_attribute_namespaces.md).

**Request Logging:** every HTTP request that is not a probe writes one access line (the action log summary), at the level its status and escalation give it; `log.level` still drops a line below it, so under `log.level: warn` a healthy fast 2xx writes none. HTTP requests track severity escalation via `requestLogContext`, which sets that line's level and `result_code`. Automatic escalation from status codes (4xx→WARN, 5xx→ERROR). Explicit: `c.EscalateSeverity(zerolog.WarnLevel)` (the `HandlerContext` method; a level below WARN changes nothing). A WARN or ERROR line logged through the request context during the request (your own `log.WithContext(ctx).Warn()`, or a database query-tracking line such as a slow-query WARN) escalates the same way, even when `log.level` disables that line. None of them replaces the access line. The framework's own correlated lines (the JOSE failure line, the envelope meta-key WARN, and the lines in [Correlation Fields](#correlation-fields-and-exemplars)) are not bound to the request context, so they leave the access line status-derived: a plaintext POST to a JOSE route logs its access line at WARN for the 415. Configure `observability.logs.slowrequestthreshold` for slow request detection.

**Testing:** Use `observability/testing` package:

```go
tp := obtest.NewTestTraceProvider()
spans := tp.Exporter.GetSpans()
obtest.AssertSpanName(t, &spans[0], "operation")

mp := obtest.NewTestMeterProvider()
rm := mp.Collect(t)
obtest.AssertMetricExists(t, rm, "my.counter")
```

Span helpers: `AssertSpanName`, `AssertSpanAttribute`, `AssertSpanStatus`, `AssertSpanStatusDescription`, `AssertSpanError`, plus `NewSpanCollector(t, exporter)` for filtering. Metric helpers: `AssertMetricExists`, `AssertMetricValue`, `AssertMetricCount`, `AssertMetricDescription`, `FindMetric`, `GetMetricSumValue`, `GetMetricHistogramCount`. There is no in-memory log exporter today — capture zerolog output via an `io.Writer` sink for action/trace log assertions.

**Debug Mode:** Set `GOBRICKS_DEBUG=true` for `[OBSERVABILITY]` logs (provider init, exporter setup, span lifecycle)

**Common Issues:** Spans not appearing (check `observability.enabled`, wait for batch timeout), logs not exported (verify `observability.logs.enabled`, set `log.pretty: false`), pretty mode conflict (fails fast at startup). See the Troubleshooting section in [wiki/troubleshooting.md](troubleshooting.md#observability-issues) for details

**Log format selection (`log.output.format`):** Defaults to `auto`, which resolves to console (colored) output when stdout is a terminal AND OTLP log export is not active; otherwise structured JSON. Explicit values: `console` / `pretty` (always colored), `json` / `structured` (always JSON). The legacy `log.pretty: true` still works and overrides `log.output.format`. Combining pretty output with `observability.logs.enabled: true` still panics at startup — `auto` is the safe default that keeps local dev colored and production JSON without manual configuration. Console mode renders a message containing a control byte (below 0x20, or 0x7f) Go-quoted, so a single event cannot span lines; messages without control bytes render unquoted.

### Export timeouts

Each signal has its own export timeout, `observability.<signal>.export.timeout` (`trace`, `metrics`, `logs`; no global override), for example `observability.trace.export.timeout: "90s"`. Its default is gated on `observability.environment` and the signal's endpoint:

- **`observability.environment: development` (the default) or `endpoint: stdout`:** 10s, for quick failure detection.
- **Any other environment with a network endpoint:** 60s, for cross-region latency, TLS negotiation and 512-span batches.
- **⚠️ `observability.environment` is not derived from `app.env`.** A service running `app.env: production` against a remote OTLP collector keeps 10s until it sets `observability.environment` explicitly.

Each OTLP/HTTP signal also has `observability.<signal>.export.attempt.timeout` (env `OBSERVABILITY_<SIGNAL>_EXPORT_ATTEMPT_TIMEOUT`, default 10s in every environment; zero takes the default). It replaces `OTEL_EXPORTER_OTLP_TIMEOUT` and `OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_TIMEOUT`, which reach no exporter. A negative attempt key on an enabled OTLP/HTTP signal fails validation with `ErrInvalidExportAttemptTimeout` (gRPC and stdout signals never read the key, so it is not judged there), and a negative `export.timeout` on an enabled signal with `ErrInvalidExportTimeout`. A config that validation rejects fails App startup, and comes back as the error of a direct `NewProvider` or `NewProviderWithContext` call; only an environment failure during provider construction keeps the WARN and the no-op provider ([ADR-182](adr_182_observability_invalid_config_fails_startup.md)). An attempt key above `export.timeout` on an enabled OTLP/HTTP signal is accepted, and the App logs one startup WARN naming the signal and both values (a direct provider constructor call logs none), for the reason in the attempt-versus-export bullet below.

- **What `export.timeout` bounds.** One SDK export: the batch processor's export for traces and logs; for metrics the periodic reader's collect-and-export, or the collection and then each batch separately when metric exports are capped (`metrics.max.batch.size`, or `OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` when the key is 0). That covers every attempt and retry of the export, on OTLP/HTTP and OTLP/gRPC. A flush or shutdown that passes the caller's context into the export can end it sooner; [ADR-180](adr_180_opentelemetry_go_v148.md) lists which do.
- **Metric `Shutdown`.** The periodic reader applies `metrics.export.timeout` at `Shutdown` only when the caller's context has no deadline. `Provider.Shutdown` always hands it one (the shutdown bound below), so that deadline bounds the final collection and each batch, or the single uncapped export, instead. Periodic export and `ForceFlush` always apply the timeout, per batch when capped. On OTLP/gRPC the exporter also applies the key to each export, `Shutdown` included.
- **Attempt versus export (OTLP/HTTP).** `export.attempt.timeout` bounds one attempt (it is the timeout of the `http.Client` the framework supplies); `export.timeout` bounds the whole export. An attempt that times out before its response arrives is retried only when the backoff (starting near 5s, randomized) ends before the export's deadline, so with the attempt key at or above `export.timeout`, the equal 10s development defaults included, the export's deadline ends a stalled first attempt and nothing is retried, wherever `export.timeout` applies; at a metric `Shutdown` with a deadline the shutdown deadline takes its place. An attempt that times out while the response body is read is not retried. A fast retryable failure (an HTTP 429, 502, 503 or 504 on every signal; a refused or reset connection on traces only, [C75.7](migrations.md)) is retried inside the export's deadline whatever the attempt key.
- **Retry limit.** The OTLP exporters' retry limit (one minute by default) is checked between attempts. It stops further retries, so on OTLP/HTTP with `export.timeout: 2m` and repeated short attempt timeouts an export can end after about one minute; it never cancels an attempt in flight, so an `export.attempt.timeout` of 90s under that key still runs its full 90s, and a stalled gRPC attempt runs until `export.timeout` ends it, holding its processor or reader past 60s under `export.timeout: 2m`. It does not bound an export's duration: size `observability.shutdown.timeout` from `export.timeout`.
- **OTLP/gRPC.** The gRPC exporters have no per-attempt bound and ignore the attempt key. They take `export.timeout` as their own export deadline through `WithTimeout`, which wins over `OTEL_EXPORTER_OTLP_*TIMEOUT` ([ADR-181](adr_181_otlp_grpc_export_timeout.md)).
- **Shutdown is bounded by `observability.shutdown.timeout`.** `Provider.Shutdown(ctx)` flushes and shuts down the three signals concurrently, each on a context bounded by `observability.shutdown.timeout` (env `OBSERVABILITY_SHUTDOWN_TIMEOUT`, default 5s; zero takes the default, and a negative value fails validation with `ErrInvalidShutdownTimeout`). Your context can shorten the bound, never lengthen it. `ForceFlush` is not bounded by the key, and `Shutdown` does not wait one out: the first `Shutdown` call cancels every `ForceFlush` still in flight, and a `ForceFlush` that starts once `Shutdown` has begun returns at once without flushing. Either returns an error matching `context.Canceled`, even while its own context is alive. Telemetry still queued is exported by the shutdown's own final drain, but the batch a canceled flush was exporting can be lost, even when the flush would have finished inside the bound, and it is not retried. For traces and logs, an exporter that ignores the canceled flush's context still holds that signal's final drain, as an export the batch processor's timer started does (below). The App makes one `Shutdown` call, in the observability phase of `App.Shutdown`, on what the earlier phases left of `server.timeout.shutdown`, so the phase ends at the earlier of the two. `Shutdown` returns when the bound ends; it does not block past it, with two exceptions, both on metrics: the SDK runs metric observable callbacks inline and waits for them, both in the final collection and in a periodic collection already in flight, so a callback that ignores its context holds `Shutdown` past the bound. Callbacks must honor cancellation. `metrics.endpoint: stdout`, also the default when the key is unset, is a second case: the reader calls the stdout exporter inline, and a write to a stdout that nothing drains cannot be interrupted, so it holds `Shutdown` the same way. An export the batch processor's timer already started, and the trace processor's final drain, run on a context of the SDK's own, never derived from yours, bounded only by that signal's `export.timeout`; `Shutdown` races it and, against an unreachable collector, returns `context deadline exceeded` at the bound while the export keeps retrying in the background. Only the first call shuts the signals down: a concurrent or later caller waits for it within its own bound and returns its result once it has finished, even on an ended context; otherwise an error wrapping its own context's error. The teardown is best-effort: the failure is one WARN line (`Observability shutdown failed; telemetry may have been lost`), telemetry still queued past the bound is lost once the process exits, and the phase never contributes to the error `App.Run()` returns ([ADR-029](adr_029_graceful_shutdown_order.md) amendment). With `logs.disablestdout: true` the App logs only through the OTLP bridge, so that WARN and every line after it are written after the logger provider has stopped and reach no sink, the resource managers' close lines (`Closing <name> database connection`, `AMQP client closed`) included, since the closers run after the teardown ([ADR-194](adr_194_startup_telemetry_before_managers.md)).
- **What the bound buys, and what it costs.** The resource closers that run after the teardown take no context, so the bound is not a closer budget: it caps how long a dead collector can hold the shutdown, which protects the total shutdown time and the 5s headroom before `Run` forces the exit. What it costs: a final export that needs longer than the bound (a slow but live collector, or a queue that drains as several exports) is cut. To keep it, raise `observability.shutdown.timeout`; `server.timeout.shutdown` still caps it. The phases before the teardown (HTTP drain, consumer stop, module shutdown) spend from that same shutdown context first, and nothing reserves a floor for the teardown, so size `server.timeout.shutdown` above those phases plus the key. To size the key, count the final exports, not the trace timeout alone: one `export.timeout` covers one export, a trace queue deeper than one batch (`trace.max.batch.size`, 512 by default) drains as several exports in sequence, and with capped metric exports the final collection and each batch are separate exports. In dual-mode logging both log routes share one queue, which drains as several exports when it holds more than `logs.max.batch.size` records (512 by default), so size the key for the exports both routes produce together. With a shorter key, the WARN is how you learn telemetry was lost (unless `logs.disablestdout` is true, when it reaches no sink); sizing the key for the exports the phase has to make is how you KEEP it. The WARN covers a `Shutdown` that returned an error: a bound that ran out, or a failed final metric or log export. A final trace batch the collector rejects is not one: the SDK's span processor reports it through the OpenTelemetry error handler (Go's standard logger, so stderr by default), as it does for a failed trace export during normal running, so watch that output too.

## Readiness Endpoint

`/ready` is one framework-owned judgment ([ADR-066](adr_066_readiness_one_module.md)): it walks the four resource slots (`database`, `messaging`, `cache`, `streams`) and answers 503 for the first component that is both failing and critical. Its body is the verdict alone — `{"status":"ready"}` or `{"status":"not ready"}` — since [ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md); each kind's status, its statistics and its error text left the body for the readiness gauge below, the `Readiness check failed` log line and `/_sys/health-debug`. There is no registration door for a consumer-supplied probe and no exported probe interface: the judge walks only the framework's own probe descriptions ([ADR-136](adr_136_app_hypothetical_seams.md)). The reasoning and the reopen triggers live in `.out-of-scope/readiness-contribution-door.md`.

A service with a non-framework dependency that must gate traffic has one path today: `Server.RegisterReadyHandler` replaces the framework's `/ready` handler. It is a replacement, not an extension. The handler you install loses the slot walk and the critical gate, and — because the framework's verdict recording sits inside the handler it replaced — a `/ready` poll no longer feeds `app.readiness.status` or the non-critical WARN either; only a `/_sys/health-debug` request still does. Re-implement whichever of those the service still wants. Prefer expressing the dependency as framework configuration where one exists (`cache.critical`, `messaging.consumers.critical`) before reaching for the replacement. Either handler sits behind a shutdown gate: once shutdown begins, `/ready` answers `503` `{"status":"not ready"}` instead of running the registered handler. With `server.probes.port` set, the probe listener adds two more gates before the handler runs — the application listener must be serving and must answer the application-listener check ([startup_defaults.md](startup_defaults.md#internal-probe-listener)). Concurrent `/ready` requests share one in-flight framework judgment, but an override is not coalesced: it runs once per request, so one that reaches a backend bounds its own cost.

## Sensitive Data Filtering

Every log line emitted via the framework logger passes through a `logger.SensitiveDataFilter` that masks values whose **field names** match an allowlist (case-insensitive substring). The filter is applied uniformly — including in the framework's own request/response middleware, AMQP consumer panic recovery, slow-request warnings, scheduler job traces, and any module-level `log.Info()/Error()/...` call. **It never protected a recovered panic's VALUE**, which is why [ADR-081](adr_081_recovered_panic_values_reported_by_type.md) reports those by type instead: the filter matches FIELD names, the field was `panic` — no needle — and a bare `panic("secret")` has no inner field name to match at all. There is no opt-in surface to wrap "after the fact" — the filter is wired into the logger before any subsystem captures a reference to it.

The same field-name limit applies to SQL: the database tracking wrapper's `query` log field and the `db.query.text` span attribute carry statement text the filter cannot see into, so two clause shapes — a PostgreSQL `PASSWORD '<literal>'` and an Oracle `IDENTIFIED BY <password>` — are cut at the keyword by `database/sqlredact`, before truncation on both paths, with the value and everything after it replaced by `[REDACTED]`. A password inside a connection-string literal is not recognized, and no other statement-embedded literal is scrubbed at all, so keep values in bind parameters.

### Default field list

`logger.DefaultFilterConfig()` (in [`logger/filter.go`](../logger/filter.go)) ships these names (all matched case-insensitive substring, so `password` matches `Password`, `db_password`, `oldPasswordHash`, etc.):

| Category | Default names |
| --- | --- |
| Credentials | `password`, `passwd`, `pwd`, `secret`, `token`, `access_token`, `refresh_token` |
| Key material | `api_key`, `apikey`, `api-key`, `private_key`, `privatekey`, `private-key`, `signing_key`, `signingkey`, `signing-key`, `encryption_key`, `encryptionkey`, `encryption-key`, `keyvalue` |
| Auth headers | `auth`, `authorization` |
| Generic | `credential`, `credentials` |
| Connection strings | `broker_url`, `database_url`, `db_url` |
| Card data (PCI) & PII | `cardholder`, `card_number`, `cardnumber`, `primary_account_number`, `cvv`, `cvc`, `track1`, `track2`, `track_data`, `iban`, `otp` |

A URL value on the sensitive path is masked in full, never structure-preserved — query strings and fragments routinely carry the secret itself. The default mask value is `***`.

Bare `key` is deliberately absent too, and was removed in v0.60.0: it masked every field whose name merely contained the word — `keys`, `tenant_key`, `cache_key`, and the framework's own `key` identifier on tenant and resource log lines — with no way to unmask one short of replacing the whole list. Key material is named needle by needle instead, in both spellings, because substring matching treats them as unrelated: `api_key` does not contain `apikey`, nor the reverse. `secret_key` and `secretkey` need no entry — the `secret` needle already covers both. The hyphenated spellings are there because `httpclient` logs whole `http.Header` maps through this filter under `LogPayloads`, and a header is spelled `X-Api-Key`; a bare `-key` needle would catch every such header and also mask `routing-key`, so the shapes are named instead. A spelling the table does not name — `license_key`, `hmac_key`, `master_key`, `session_key`, or a vendor header like `Ocp-Apim-Subscription-Key` — logs in clear until you add it via `log.sensitivefields`. `keyvalue` is there for the inline half of a TLS client-certificate block — `server.tls.keyvalue`, `cache.redis.tls.keyvalue` and `httpclient`'s `KeyValue` all carry a base64 PEM private key; its `certvalue` and `cavalue` siblings carry public material and are deliberately absent.

Bare `pan`, `card`, `pin`, and `track` are deliberately absent: substring matching would mask `span_id`, `discard_reason`, `pinned_at`, and `tracking_id`, so differently-named PAN fields still need a per-service entry via `log.sensitivefields`. `otp` does over-mask camelCase `…otP…` names (e.g. `snapshotPath`) and that trade is intentional — masking a debugging detail costs less than leaking an OTP. Needle lists are normalized where they become a filter, so EVERY door gets the same rule: entries are trimmed, de-duplicated, and dropped when empty afterwards. That matters most for `app.Options.LoggerFilterConfig`, which replaces the whole config — a single empty entry there used to make `strings.Contains` true for every field name and mask the entire log stream. Setting `app.Options.LoggerFilterConfig` (or calling `logger.NewWithFilter` directly) with a `SensitiveFields` that is empty — or whose entries all normalize away — logs a WARN at startup (suppressed at `log.level: error` and above) — an empty YAML `log.sensitivefields` list is not this case: it resolves to `nil` and falls back to the defaults, so it neither disables masking nor warns.

### Extending the filter (two seams)

For regulated payloads — PCI-DSS (bare PAN field names), PII (SSN, tax ID) — extend the list at bootstrap. The two seams differ in how they combine with the defaults: YAML merges into them, `LoggerFilterConfig` replaces them wholesale (Seam 2 below). Adopting a seam is opt-in; the default list itself is not — this release widened it, so every app that leaves the defaults in place, YAML extenders included, picks up the new card-data masking with no config change. A non-nil `app.Options.LoggerFilterConfig` is the one configuration that doesn't (see [Migration notes](#migration-notes)).

**Seam 1 — YAML config (recommended for static lists):**

```yaml
log:
  level: info
  sensitivefields:                     # NEW: appended to DefaultFilterConfig
    - pan                               # masks "pan", "PAN", "card_pan"
    - ssn
    - tax_id
```

No Go code changes. The framework reads `cfg.Log.SensitiveFields` during `Builder.CreateLogger`, merges it into `DefaultFilterConfig().SensitiveFields`, and threads the resulting filter through `logger.NewWithFilter(...)` before any module's `Init(deps)` runs. Every default name remains in effect; your custom entries are appended.

**Seam 2 — `app.Options.LoggerFilterConfig` (full replacement, code-level):**

Use this when YAML can't express what you need:

- Custom `MaskValue` (e.g., `[REDACTED]`, `<hidden>`, vendor-specific).
- Opting out of every default field (testing, deterministic-output fixtures).
- Composing the list at startup from a secret manager, feature flag, or remote config.
- Different policies per deployment compiled from one binary.

```go
import (
    "github.com/gaborage/go-bricks/app"
    "github.com/gaborage/go-bricks/logger"
)

// Common pattern: extend defaults + override mask value.
base := logger.DefaultFilterConfig()
base.SensitiveFields = append(base.SensitiveFields,
    "pan", "ssn", "tax_id",
)
base.MaskValue = "[REDACTED]"

fw, _, err := app.NewWithOptions(&app.Options{
    LoggerFilterConfig: base,
})
if err != nil { log.Fatal(err) }
fw.RegisterModule(myModule)
log.Fatal(fw.Run())

// Opt-out variant (no masking at all — use only for test fixtures or
// environments where structured logs are sandboxed):
fw, _, err = app.NewWithOptions(&app.Options{
    LoggerFilterConfig: &logger.FilterConfig{SensitiveFields: nil},
})
```

**Precedence** when both are set: `Options.LoggerFilterConfig` wins. The YAML `log.sensitivefields` value is **ignored entirely** in that case (no silent merge — the consumer is in full control). Mention this in your runbook if your deployment pattern mixes both.

### Matching semantics — what gets masked

- **Field names**, not field values. The filter never scans string contents for PAN-shaped digit sequences or Luhn-valid numbers. Value scanning is a defense-in-depth concern that belongs in application code (see *Defense in depth*, below).
- **Case-insensitive substring**. `pan` matches `pan`, `PAN`, `Pan`, `card_pan`, `primary_account_number`. This is intentional — it survives typos, naming-convention drift, and underscored-vs-camelCase variants in different modules.
- **Recursive into structures**. All log-event methods are covered — `Str`, `Int`, `Int64`, `Uint64`, `Dur`, `Bytes`, and `Interface(...)` — as well as nested `map[string]any`, `map[string]string`, `http.Header` (`map[string][]string`), struct fields (using `json` tags when present), slice/array elements, and whatever a non-nil pointer points at (a pointer is filtered as its element would be by value; a pointer to a scalar other than a string is left as is). Recursion is bounded (`logger.DefaultMaxDepth = 8`) and cycle-safe (visited pointer set). Depth exhaustion fails **closed** — values past the depth limit are replaced with the mask rather than logged verbatim. A slice whose elements the filter can rewrite (maps, slices, arrays, structs, pointers, `[]any`) is emitted as `[]any`; a typed nil slice stays `null`; one it cannot (scalars, `[]byte`, which stays base64) keeps its concrete type, except a `[]string` or `[N]string` holding a JSON document or a PEM block, which is walked element by element and emitted as `[]any`. Serialized output is the same either way — the distinction is visible only to a caller type-asserting the result of the public `FilterValue`.
- **URLs are masked in full, not partially**. A masked field whose value is an HTTP/AMQP URL (e.g. `database_url`, `broker_url`) is replaced with the default mask value (`***`) in its entirety — host, path, query string, and fragment included, not just the `user:password@host` component. Query strings and fragments routinely carry the secret itself, so partial masking would leave it exposed.

### What this does *not* do

- **No content-pattern scanning.** A PAN embedded in a free-text error message (e.g., `errors.New("card 4111111111111111 failed")` logged via `log.Err(err)`) is *not* caught by field-name masking — the filter cannot see inside a value unless the value's type supplies its own log-safe shape (see *Self-redacting values*, below). One exception, and it is whole-field rather than content-aware: naming `error` in `log.sensitivefields` masks the ENTIRE message at `Err`, message and all, so nothing of it reaches the sink. For anything short of that, wire an error redactor at the `Err(err)` seam (see *Redacting error messages*, below); elsewhere, build a `sensitive.Scrub(...)` helper in your service layer.
- **No per-tenant policies.** The filter is configured once at bootstrap and applied uniformly to every log line, regardless of tenant context. If different tenants have different masking requirements, you need either separate deployments or a custom logger wrapper at the handler layer.
- **No metric masking, and no trace masking by the filter.** The filter only intercepts log records. OTel span attributes and metric labels go through different code paths. The framework's own inbound `url.path` span attribute is the masked route template ([ADR-167](adr_167_inbound_paths_render_from_route_template.md)), not the filter's doing; a span attribute you add yourself stays your responsibility: ask "would I publish this on a dashboard?" and never put a PAN in one.
- **The framework's OWN span sinks never carry an error message, and that is not the filter's doing.** Every framework site that records an error on a span goes through `observability.RecordErrorByType`, which emits one `exception` event carrying `exception.type` (the error's outer `%T`) and NO `exception.message`, and sets `codes.Error` with that same type as the status description ([ADR-083](adr_083_span_sinks_record_errors_by_type.md)). The status DESCRIPTION is framework-authored rather than always the Go type: the HTTP client prefers its own classification (`transport_error`, `interceptor_failed`, …) and a 5xx's `HTTP 503`, and a scheduler job panic reads `panic` with the recovered value's type in the `job.panic_type` attribute. Every one of those is a framework constant; none is consumer text. A span exception event and a span status description leave the platform with the tracing exporter, under the vendor's retention and access model, so an error message the framework did not write — a job's, a handler's, an interceptor's — is not put there at all. The corresponding LOG line still carries the message: that sink is on-platform, and what it writes is the operator's to control — including through `FilterConfig.ErrorRedactor` below.
- **Span attributes a consumer adds stay the consumer's responsibility.** The rule above covers the framework's own sinks only. `RecordErrorByType` is exported and available for a span your code started, but nothing enforces its use, and nothing scrubs an attribute you set.

### Redacting error messages

`FilterConfig.ErrorRedactor func(error) string` is the one seam that sees error *content* — field-name masking also applies at `Err`, but only to replace the whole field, never to rewrite part of a message. When it is non-nil, every `LogEvent.Err(err)` call at an enabled level — the framework's own included — writes its return value under the `error` field instead of `err.Error()`, except for a nil or typed-nil pointer error, which emits no field (see **Scoped to `Err`** below). That matters because the framework calls `Err(err)` with consumer-authored errors at dozens of sites (handler failures, job failures, message-handler failures), which no service-layer scrub helper can reach.

```go
var panRegexp = regexp.MustCompile(`\d{13,19}`) // package level: compile once

base := logger.DefaultFilterConfig()
base.ErrorRedactor = func(err error) string {
    return panRegexp.ReplaceAllString(err.Error(), "****")
}

fw, _, err := app.NewWithOptions(&app.Options{LoggerFilterConfig: base})
```

- **Code door only.** `Options.LoggerFilterConfig` replaces the whole config, so start from `logger.DefaultFilterConfig()` and set the field — a bare struct literal drops the default needle list. There is no YAML key: the value is a function, so the `log.sensitivefields` merge path always leaves the redactor nil.
- **Nil is the default.** With no redactor, and with `error` not marked sensitive, `Err` output is byte-identical to zerolog's own. The framework ships no scrubbing pattern.
- **Field-name masking applies at `Err` too.** Naming `error` in `log.sensitivefields` masks the message at this door exactly as it does at `Str`, so the two agree; with both a needle and a redactor configured the mask wins, the redactor's output being a value under a field the operator called sensitive. `error` is not a default needle, so this changes nothing unless you ask for it.
- **Scoped to `Err`.** A nil error still emits nothing and never reaches the redactor. Neither does a typed-nil pointer error (a nil pointer inside a non-nil `error`, such as `(*amqp091.Error)(nil)`): with a redactor or an `error` needle configured it emits no field and is never rendered; with neither, `Err` hands it to zerolog unrendered, which drops it the same way (or writes a custom `zerolog.ErrorMarshalFunc`'s output). `Interface`, `WithFields` and `Msgf` never reach the redactor — an error logged through those goes through field-name masking only; `WithFields` writes a top-level typed-nil pointer error as `null`, or as a custom `ErrorMarshalFunc` renders it, where zerolog v1.35.1 wrote the key with no value and left every later line from the derived logger invalid JSON (#2147). Recovered panic values are governed by ADR-081 (reported by type, never by value) and are not routed to the REDACTOR (field-name masking still applies, as everywhere). Read that precisely: the panic VALUE never reaches the redactor, but the server's recovered-panic log line does hand its ADR-081 type-rendered error to `Err` under `app.debug` (#1182), so a redactor sees `panic (type: string)` — the framework's own rendering — and not the value the handler panicked with.
- **Runs inside the log call**, so a panicking redactor is covered by the same guards that already wrap framework log calls in deferred paths.
- **Covers the OTLP sink too.** The OTel log bridge is an `io.Writer` over zerolog's emitted JSON, so the redacted string is what the log exporter receives — the raw message never reaches it.

### Opaque payloads (JSON bodies, JWKs, PEM keys)

Field-name masking sees a tree of named Go fields. An **opaque payload** — bytes or a string
whose structure the filter cannot see into — used to be a single leaf named by whatever key
carried it, so a marshalled request body logged its own `password` in clear. Since
[ADR-086](adr_086_mask_inside_opaque_payloads.md) the filter looks inside.

**What is inspected.** A `json.RawMessage`, `[]byte`, `[]json.RawMessage` or a string — and a
DEFINED type over either builtin (`type Blob []byte`, `type JSONText string`), since the test is on
the value's KIND and not on the two spellings a type switch happens to name — at every
door — the check lives in the filter's shared type dispatch, so `Interface`, `WithFields`,
`Bytes`, `Str`, nested struct, map and slice values, the elements of a string slice and the target
of a pointer all inherit it. A value is parsed only if
its first non-space byte is `{` or `[`; one that is not JSON-shaped is asked only whether it is
itself a PEM private key. The payload is parsed, walked with the same needle list, and
re-encoded **only when something was masked** — so a payload with
nothing to mask ships the bytes it arrived with, key order and number spelling intact. Nothing
else is parsed: an id, a message, a bare number and a non-JSON byte slice never reach the
decoder, and a benchmark pins zero extra allocations for a non-JSON string field.

**Shape rules.** Two kinds of key material carry names no needle can match, so they are
matched by shape instead:

| Shape | Marker | Masked |
| --- | --- | --- |
| JWK / JWKS | an object carrying `kty`, at the root, inside a `keys` array, or nested | `d`, `p`, `q`, `dp`, `dq`, `qi`, `k`, `oth` — matched exactly, never by substring |
| PEM block | a header whose label ends in `PRIVATE KEY` | the whole value when the payload IS the key; only that member when it sits inside a JSON document. A `CERTIFICATE` or `PUBLIC KEY` block stays readable |

If you added `log.sensitivefields: [keys]` for JWKS on ADR-072's advice, the `kty` rule now
covers it; leaving the needle in place costs only a masked field named `keys`.

**Fail-closed.** A payload that looks like JSON and does not parse, is not exactly one JSON
document, nests deeper than `logger.DefaultMaxDepth`, or exceeds `FilterConfig.MaxPayloadBytes`
is masked **whole** — the filter cannot say
what is inside it, and that is exactly the case this door exists for.
`MaxPayloadBytes` defaults to 64 KiB (`logger.DefaultMaxPayloadBytes`): zero means the default,
so a bare struct literal cannot silently opt out, and a negative value disables the payload
door entirely, restoring name-only filtering. Raise it through
`app.Options.LoggerFilterConfig`, which REPLACES the whole config — start from
`logger.DefaultFilterConfig()` and set the field.

**Deliberately not inspected.** JWT strings (recognizing one means decoding it, and its claims
are usually what the operator needs — the signing key is covered where it appears as a JWK or
a PEM block), XML and form-encoded bodies, and the log MESSAGE text: `Msg` is a format string
the caller wrote, and the field seam is where the filter has names to judge.
`FilterConfig.ErrorRedactor` ([ADR-083](adr_083_span_sinks_record_errors_by_type.md)) remains
the seam for error text.

### Self-redacting values

A type that knows which of its fields are secret implements `logger.Redactor`
([ADR-110](adr_110_log_filter_redactor_hook.md)), and the filter logs the method's result in place
of the value — through `Interface` and `WithFields`, at any depth inside a struct, map or slice:

```go
func (c Card) RedactedForLog() any {
    return map[string]any{"holder": c.Holder, "last4": c.PAN[max(len(c.PAN)-4, 0):]}
}
```

- **Value receiver.** Both `Card` and `*Card` are then recognized; a pointer-receiver method leaves
  a bare `Card` unrecognized, and it is walked field by field as before.
- **The result is still filtered.** Needles, the opaque-payload door and depth limits apply to it,
  so a forgotten `password` key is still masked. The hook runs once per value: it is not called
  again on its own result (a method returning its own type terminates), only on values nested in it.
  That includes a different `Redactor` returned directly — call its method yourself instead.
- **Filtered logger, `Interface`/`WithFields` only.** Without a filter, at `Err`, and through `Msgf`
  the method is not consulted. It runs inside the log call with no recover, so a panic propagates.
- **A sensitive key still wins.** A value logged under a key the filter names is masked whole
  without calling the method. `Err` is unaffected — `ErrorRedactor` remains the error-text seam.
- **Opt-in.** `json.Marshaler` and `fmt.Stringer` are not consulted; a type without the method
  renders exactly as before.

### Defense in depth (recommended for PCI workloads)

Field-name masking is *one* layer. A complete PCI-DSS 3.3/3.4/3.5 posture combines it with:

1. **Don't log raw payloads.** Use validated DTOs in handlers, mask at the source: `log.Str("pan_last4", req.PAN[len(req.PAN)-4:])` is safer than relying on field-name masking to catch a `log.Interface("payload", req)` call.
2. **Mask in error wrapping.** When wrapping errors that may include sensitive context, redact before `fmt.Errorf`. Helper pattern: `func MaskPAN(s string) string`.
3. **Scrub free-text values.** Outside of structured logging, regex-scan any `log.Msg("...")` argument for digit sequences with Luhn validity. Implement as a `LogFilter` wrapper if your compliance auditor requires evidence.
4. **Audit your default list.** Run `git grep -E '\.(Str|Int|Int64|Uint64|Dur|Bytes|Interface)\("([^"]+)"' --include='*.go'` periodically. Anything that looks PII-shaped should be in the allowlist. All these typed methods pass through the filter when the field name is sensitive.
5. **Test that masking is active.** Add at least one integration test that emits a sensitive value and asserts the captured log line contains `***` (or your configured mask value). See `logger.TestNewWithFilter` for the pattern.

### Migration notes

- **Apps on the defaults pick up the widened list automatically.** This release added the card-data and PII names in the table above (`cardholder`, `card_number`, `cardnumber`, `primary_account_number`, `cvv`, `cvc`, `track1`, `track2`, `track_data`, `iban`, `otp`) to `DefaultFilterConfig()`. Any deployment that leaves `Options.LoggerFilterConfig` unset gets them: with `cfg.Log.SensitiveFields` also absent the logger calls `NewSensitiveDataFilter(DefaultFilterConfig())` directly, and with it set the custom names are merged *into* the widened defaults (`resolveLoggerFilterConfig`, [`app/app_builder.go`](../app/app_builder.go)). A field that logged a value before now logs `***`, so check log-driven alerts, dashboards, and any test asserting on those field values before upgrading. **A non-nil `Options.LoggerFilterConfig` is unaffected** — it replaces the list, so those deployments keep masking exactly what they enumerated; re-derive the list from `logger.DefaultFilterConfig()` to take the new names.
- **Removing the in-module wrapper anti-pattern**: if your codebase previously wrapped `deps.Logger` per-module to apply a filter, you can delete that wrapper after migrating to YAML or `Options.LoggerFilterConfig`. The bootstrap-level filter covers every framework subsystem; the per-module wrapper covered only your code.
- **Upgrading from v0.30.0**: the wiring change is the constructor (`logger.New` → `logger.NewWithFilter` inside `Builder.CreateLogger`). When called with a `nil` filter config, `NewWithFilter` is byte-for-byte equivalent to the legacy `New` — both resolve to `DefaultFilterConfig()`. No flag, no environment variable, no migration step; the observable difference is the widened default list above.

## Correlation Fields and Exemplars

A log line from a consumed message, an HTTP request or a scheduled job run can carry
four different identifiers, and they hold **different values by design**:

| field | what it is | when it appears |
| --- | --- | --- |
| `correlation_id` | the framework's cross-service id — what travels as `X-Request-ID`, what both messaging lanes stamp on every outcome line, and what the scheduler stamps on every job summary line and plants in the job's context | always |
| `action_id` | the unit of work the line belongs to: one HTTP request, one consumed message or one scheduled job run. It is the unit's span id when a local span exists (the server, consume or `job.execute` span), otherwise a random id of the same shape drawn on first use, so a request and the message it caused share `correlation_id` but not `action_id` | on every line bound with `log.WithContext` inside a unit |
| `trace_id` | the OpenTelemetry trace id of the span the line was written under | only when a tracer provider is registered |
| `span_id` | the OpenTelemetry span id | only when a tracer provider is registered |

`correlation_id` is not the OTel `trace_id` and is not meant to be. The keys have one
definition — `logger.FieldCorrelationID`, `logger.FieldActionID`, `logger.FieldTraceID`,
`logger.FieldSpanID` — and every stamping site in the framework writes through them. The framework
mints or forwards its own id so correlation survives with tracing switched off;
the OTel ids exist only while a provider is registered. Inbound identifiers are
validated before either is used ([ADR-070](adr_070_inbound_trace_identifier_validation.md)):
a non-conforming one is discarded and replaced, so a value you sent may not be
the value you see.

**Context-bound lines.** A line written through a logger `log.WithContext(ctx)` returned
carries every id the context holds: `correlation_id` (the request id), `action_id`, and
`trace_id`/`span_id` under an active span. So a POST handler's own lines join its access line,
and the lines of a message it published and the same service consumed, on `correlation_id`,
with tracing on or off; `action_id` tells the request's lines from the consumer's. A publish
whose own headers pre-set a valid `traceparent` is the exception: it brings its own id (the
`X-Request-ID` preset beside it when valid, else its trace-id), so the consumer's lines carry
that id instead. A scheduled job's context carries its run's id, the summary line's
`correlation_id`, so the job's own context-bound lines, its `httpclient` calls and its publishes
share it ([scheduler.md](scheduler.md#correlation-id)). A key the
line sets itself, through any setter or a `WithFields` binding, keeps the line's value and is
not written again. `correlation_id` and `action_id` pass the same name masking as any other
field, so a `log.sensitivefields` needle naming one masks it; `trace_id` and `span_id` are
never masked, so log-trace correlation survives any needle. A line written without `WithContext`, or
through a zerolog logger put in the context with `zerolog.Ctx`, gets no ids
([ADR-190](adr_190_context_log_line_ids.md)).

The framework's own lines about one HTTP request that are correlated (the
`[server.tenant]` rejection WARN; the `[server.ip_preguard]` WARN; the three
`[server.forwardedclientcert]` WARNs; both `Panic recovered` ERRORs, the error
handler's for a handler panic and the outermost panic guard's; the error
handler's `unhandled error`; the JOSE failure line `jose: operation failed`; and
the envelope meta-key collision WARN) carry the same correlation: `http.route`,
`request_id`, `correlation_id`, and `trace_id`/`span_id` when the request's
span context is valid, so each joins its request's span and the response's
`X-Request-ID`. The tenant seat and the outermost panic guard run outside the
access logger, so their lines have no access line to join; the error handler's
lines report a panic or error that passed through the access logger, and a
handler's `server.NewUnknownTenantError` refusal comes from inside it, so they
also join that request's access line. On these lines `http.route` is the
registered route template (`/cards/:id`), the same value the access line and
the JOSE failure line carry, so one filter on it finds all of them (the JOSE line omits it where no template matched, as its failure counter does); the lines
that carry a `path` field (the tenant WARN and the guard's line) carry the
masked rendering
(`/cards/REDACTED`, [ADR-167](adr_167_inbound_paths_render_from_route_template.md)).
`request_id` and `correlation_id` hold the same value, read without minting one,
so a panic-guard line written before the request-id middleware ran carries the
caller's `X-Request-ID` when it is valid and is empty otherwise. With a nil
logger the stdlib fallback appends the same fields as `key=value` text: the
tenant WARN takes it under the public `TenantMiddleware` construction,
`unhandled error` under a `server.NewHandlerRegistry` built without
`server.WithLogger`, and the IP pre-guard and forwarded-client-cert WARNs under
`IPPreGuard` and `RequireForwardedClientCert(nil)`. A WARN whose level is
disabled returns before it is formatted or reads the client address. The
forwarded-client-cert WARNs print `client=` as the access line's
`client.address` (behind a trusted proxy, the `X-Forwarded-For` client) and
`peer=` as the TCP peer. None of these lines is bound to the request context, so
none raises the request's access line. A line logged through the request context
does: a database query-tracking line (a slow-query WARN, a query ERROR), the
HTTP client's JOSE plaintext-refusal WARN and a handler's or middleware's own `log.WithContext(ctx)` WARN or ERROR, enabled or
not, as does `HandlerContext.EscalateSeverity` (see Request Logging above).

### Runbook: from a framework line to its request

Paths are masked in every framework sink
([ADR-167](adr_167_inbound_paths_render_from_route_template.md)), so on-call joins
lines by identifier, not by path:

1. **Start from the framework line** (a `[server.tenant]`, `[server.ip_preguard]`
   or `[server.forwardedclientcert]` WARN, a `Panic recovered` or `unhandled error`
   ERROR, a `jose: operation failed` line, or the meta-key WARN). `http.route`
   names the route; `path` shows its shape with every value `REDACTED`.
2. **Or start from the response** a caller reports. Every enveloped response,
   success or error, carries the request id as `meta.traceId` (the request id,
   not the OTel `trace_id`), the response carries it as `X-Request-ID`, and the
   IP pre-guard's and the rate limiter's 429 bodies carry it as
   `error.request_id`. Search `request_id` or `correlation_id` for it.
3. **Find the access line** (`log.type=action`) with the same `request_id`
   (`correlation_id` holds the same value). Every non-probe request that reaches
   the access logger writes one, at the level its status and escalation give it,
   and no line replaces it. The framework lines in step 1 leave its level
   status-derived; a line logged through the request context (a query-tracking
   slow-query WARN or query ERROR, a handler's own WARN or ERROR, enabled or not)
   and `EscalateSeverity` raise it, so a 200 can read `level=warn` or
   `level=error`. These requests have none:
   - a CORS preflight, which the CORS middleware answers before the access
     logger runs (its span is its only record);
   - a request the IP pre-guard refused (429);
   - a request the tenant seat refused (400 `Invalid tenant`, with its
     `[server.tenant]` WARN) or the engine-level forwarded-client-cert seat
     refused (401, with its `request rejected: missing identity` WARN); both run
     outer to the access logger, while a route group's
     `RequireForwardedClientCert` runs inside it, so its 401 has one;
   - a request whose panic the outermost guard caught (see below);
   - a request whose access line `log.level` disables (an INFO line under
     `log.level: warn`, such as a 200 that only drew a forwarded-client-cert
     WARN).

   The outermost guard's `Panic recovered` line carries `panic_type`, `method`
   and `path` and no `stack`; the error handler's line for a handler panic
   carries `stack`, and its request has an access line. The guard catches a
   panic in a middleware outside the access logger's recovery (request id, OTel,
   request enrich, CORS, IP pre-guard, the tenant and forwarded-client-cert
   seats, or the access logger itself), so its request has no access line. Its
   `request_id` is the request's own whenever the request-id middleware had run,
   which is every such panic except one inside that middleware; then it is the
   caller's `X-Request-ID` when valid, and empty otherwise. Tell a guard line by
   its fields, not by its `request_id`.
4. **Check the status against the caller's.** The access line's
   `http.response.status_code` is the status the caller received (#2213). A
   response already sent, by a write or a flush, logs its sent status even when
   the handler then returned an error; otherwise a returned error logs the status
   the error handler answers it with, from the same classification. A status no
   response can carry is answered and logged as 500. Where they still disagree
   (a hijacked connection has no HTTP status), trust the caller's status and
   the framework line.
5. **Follow `trace_id` to the span** when tracing is on: every correlated line
   carries the span's `trace_id`/`span_id` when the request's span context is
   valid. With `observability.enabled: false` no span is created, and with
   `observability.trace.enabled: false` no line carries them (see below): join on
   `request_id` alone.
6. **Identify the caller** from the access line's `client.address` and
   `user_agent.original`, or the WARN's `client=`; on a forwarded-client-cert WARN
   `peer=` is the load balancer, not the caller.
7. **Join a business record through your own line.** Framework lines carry no
   business key (an order or account reference). Log it on your own line through
   `log.WithContext(ctx)`, which adds `correlation_id` and `action_id`, and
   `trace_id`/`span_id` when the span is valid, so the line joins the access line
   on `correlation_id` (the value `request_id` holds) with tracing off too. The business key must never be a card number or another value
   the log filter masks.
8. **Expect unmatched requests to collapse.** A request no route matched carries
   its group's catch-all as `http.route` under a middleware-bearing group
   (`<prefix>/*`, `path` `<prefix>/REDACTED`), and otherwise no template:
   `http.route` is empty on the access line and omitted on a correlated line, and
   `path` is the bare `REDACTED`. Every such request shares that one key, so tell
   them apart by `request_id`, and read what each targeted at the edge (next
   step).
9. **Need the concrete path?** Read it at the edge (load balancer or WAF access
   logs) by timestamp and client address, under the same data controls as any
   card-data store; the framework keeps no copy.

The scheduler's job summary line (`log.type=action` with `job.id`) stamps the
run's framework id: a UUID minted once per run and shared by the normal-return and
panic-recovery lines (a framework id already on the run's context wins, though no
framework path sets one today). Its
`traceparent` carries the run span's real flags, and is `""` (key kept) when the
run has no valid span context.

**Metric exemplars** link a metric data point back to a trace. The messaging
consume metrics record inside the delivery span, so their data points carry an
exemplar naming that span. Note the consume span is a **root** on both lanes:
re-parenting a consume trace onto its producer is deliberately out of scope, so
an exemplar resolves to a per-message trace containing that one delivery. That is
expected, not a gap. Scheduler job metrics behave the same way: `job.execution.total`,
`job.execution.duration`, and `job.panic.total` record inside the `job.execute`
span, which is a root on both the scheduled and the manually-triggered path —
an exemplar on a hand-triggered job resolves to that job's own trace, not to the
`POST /_sys/job/:jobId` request's.

**One configuration is worth naming**, because it fails quietly:
`observability.enabled: true` with `observability.trace.enabled: false` leaves
metrics flowing while every exemplar is silently dropped and `trace_id`/`span_id`
vanish from log lines — leaving `correlation_id` as the only correlation
anywhere. Nothing errors and nothing warns.

## Readiness and Manager Gauges

The `go-bricks/app` meter publishes eight Int64 observable gauges: each component's last readiness verdict, and the manager counters no other instrument covers. [ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md) trimmed the `/ready` 200 body to `{"status":"ready"}`; these gauges shipped first so the replacement was in place before the per-kind status and `<kind>_stats` keys went. They are what replaced them. They are registered once every resource slot has started — the first point at which the streams manager exists if the lane runs at all — and unregistered before those slots stop, so no collection can land inside a manager's own teardown. With `observability.enabled: false` they land on the no-op provider and export nothing; a failed registration is one WARN (`Readiness gauges unavailable`), never fatal.

`app.readiness.status` reports each component's **last verdict** — the status the most recent readiness judgment (`/ready` or `/_sys/health-debug`) recorded for it — with attributes `readiness.kind` (`database`, `messaging`, `cache`, `streams`) and `readiness.critical` (that kind's critical setting). The value is `1` for `healthy` and `0` for `unhealthy`. A component has a series only while its last verdict is one of those two: `disabled`, `not_configured`, `per_tenant`, and a component no judgment has reached yet, have no series at all — so a dashboard never shows an unused component as healthy, and a deploy never starts at `0`.

**⚠️ The last verdict is a view, never an input, so alerting keys on the probe itself and not on this series alone.** Judging never consults it and the callback never runs a probe — collection reads what a judgment already decided, adding no backend round-trip — which means the series is only as fresh as the last judgment: with nothing polling `/ready`, it holds a stale value indefinitely.

The remaining seven gauges read their manager's in-memory `Stats()` at collection time:

| Metric | Reports | `/ready` key it replaces |
| --- | --- | --- |
| `messaging.consumer.registries` | Tenant keys holding a consumer registry | `messaging_stats.consumer_registries` |
| `messaging.consumer.declared` | Consumers declared across those registries | `messaging_stats.declared_consumers` |
| `messaging.consumer.subscribed` | Declared consumers currently subscribed to their queue | `messaging_stats.subscribed_consumers` |
| `messaging.consumer.resubscribes` | Re-subscribe attempts across those consumers since start | `messaging_stats.consumer_resubscribes` |
| `messaging.consumer.max_fail_streak` | Largest current re-subscribe failure streak across those consumers | `messaging_stats.consumer_max_fail_streak` |
| `messaging.streams.consumers` | Native stream consumers running on this process | `streams_stats.consumers` |
| `messaging.streams.publishers` | Native stream publishers open on this process | `streams_stats.publishers` |

A group reports nothing while its manager does not exist — messaging unconfigured, or the native streams lane never started — and, as with the verdict gauge, absent means **no series, not a zero**: a reported `0` would read as an idle consumer rather than an absent one. The cache manager's counters already have their own instruments (`cache.manager.*`); `db.client.connection.*` covers the DRIVER's pool, not `DbManager`'s resourcepool, whose counters no instrument reads, and the manager counters that no gauge covers stay on the access-controlled `/_sys/health-debug`, which remains the place for per-component detail and full error text.

## Custom Metrics

GoBricks exposes `MeterProvider` via `ModuleDeps` for creating application-specific metrics. When `observability.enabled: false`, a no-op provider is used with zero overhead.

**Available in ModuleDeps:**

- `deps.MeterProvider` - OpenTelemetry MeterProvider for creating custom instruments

**Helper Functions (observability/metrics.go):**

- `CreateCounter(meter, name, description)` - Monotonically increasing values (requests, errors)
- `CreateHistogram(meter, name, description)` - Distributions (latency, size)
- `CreateUpDownCounter(meter, name, description)` - Values that increase/decrease (connections, queue depth)

**Pattern:**

1. Store `MeterProvider` in module struct
2. Create instruments in `Init()` (one-time, cached)
3. Record values in business logic with attributes

**Quick Example:**

```go
type OrderModule struct {
    meterProvider metric.MeterProvider
    orderCounter  metric.Int64Counter
}

func (m *OrderModule) Init(deps *app.ModuleDeps) error {
    m.meterProvider = deps.MeterProvider
    if m.meterProvider != nil {
        meter := m.meterProvider.Meter("orders")
        m.orderCounter, _ = observability.CreateCounter(meter, "orders.created.total", "Total orders created")
    }
    return nil
}

func (s *OrderService) CreateOrder(ctx context.Context, req CreateOrderRequest) (*Order, error) {
    // Record metric with attributes
    if s.orderCounter != nil {
        s.orderCounter.Add(ctx, 1,
            metric.WithAttributes(
                attribute.String("order_type", req.Type),
                attribute.String("status", "success"),
            ),
        )
    }
    // ... business logic
}
```

**Metric Types:**

| Type | Use Case | Example |
| ------ | ---------- | --------- |
| `Int64Counter` | Monotonically increasing counts | Requests, errors, events |
| `Float64Histogram` | Value distributions | Latency (seconds), payload size (bytes) |
| `Int64UpDownCounter` | Values that increase/decrease | Active connections, queue depth |
| `Int64ObservableGauge` | Current state via callback | Memory usage, pool size |

**Best Practices:**

- Pre-create instruments in `Init()` for performance (avoid per-request creation)
- Use semantic naming: `<namespace>.<entity>.<measurement>` (e.g., `orders.processing.duration`)
- Add attributes for dimensions: `status`, `tenant_id`, `operation_type`
- Nil-check instruments when recording (safe when observability disabled)
- Test with no-op provider: `noop.NewMeterProvider()` from `go.opentelemetry.io/otel/metric/noop`

**Real-World Example:** See `scheduler/module.go` for production usage with counter, histogram, and panic tracking.

See [llms.txt](../llms.txt) Custom Metrics section for complete code examples including observable gauges and testing patterns.

## Observability Headers & Authentication

The OTLP exporter reads headers from `observability.trace.headers` (and the equivalent `metrics.headers` / `logs.headers`) in YAML. An environment variable can set a header too: `OBSERVABILITY_TRACE_HEADERS_AUTHORIZATION` sets `authorization`, but a hyphenated name such as `api-key` needs a `-` in the variable name, which a shell's `export` refuses ([why](observability_headers_auth.md#setting-a-header-from-an-environment-variable)). **Otherwise, the header structure goes in YAML; the secret value is rendered into the runtime file before startup** — GoBricks has no `${VAR}` interpolation inside YAML values, so an un-rendered placeholder would be sent to the vendor as-is. Hardcoding API keys or bearer tokens directly in committed YAML is forbidden.

```yaml
# config.production.yaml.tmpl — committed template; rendered to config.production.yaml (gitignored) before startup
observability:
  trace:
    headers:
      api-key: ${NEW_RELIC_API_KEY}   # placeholder — rendered before startup, see observability_headers_auth.md

# UNSAFE — never commit:
#   api-key: "nrak-ABC123..."         # hardcoded secret
```

**Supported vendors:** New Relic, Honeycomb, Datadog, Grafana Cloud, generic Bearer tokens.

**`OTEL_EXPORTER_OTLP_*` variables:** they never choose the endpoint, its path or TLS; the configured `endpoint` and `insecure` keys alone do ([ADR-137](adr_137_otlp_transport_config_authoritative.md)). Separately, the HTTP trace exporter always sends protobuf, whatever `*_PROTOCOL` says. Still applied: `*_HEADERS` when the signal has no headers of its own or inherited (metrics and logs inherit `trace.headers`), `*_CERTIFICATE`/`*_CLIENT_CERTIFICATE`/`*_CLIENT_KEY` on the TLS path (on HTTP the framework applies them to the client it supplies, mirroring the exporters), and gRPC compression when the config compression is not gzip. `*_TIMEOUT` reaches no exporter: on HTTP `observability.<signal>.export.attempt.timeout` replaces it ([ADR-180](adr_180_opentelemetry_go_v148.md)), on gRPC `observability.<signal>.export.timeout` ([ADR-181](adr_181_otlp_grpc_export_timeout.md)); both keys take a duration (`5s`) where the variable counted milliseconds (`5000`). To set an endpoint or TLS from the environment, use `OBSERVABILITY_<SIGNAL>_ENDPOINT` / `OBSERVABILITY_<SIGNAL>_INSECURE`.

For complete configuration examples, security best practices, and vendor-specific headers, see [Headers & Authentication](observability_headers_auth.md).

## New Relic OTLP Integration (Optimized)

GoBricks supports all New Relic OTLP optimizations: gzip compression (~70% bandwidth reduction), delta temporality for monotonic counters and histograms (~50% memory savings; UpDownCounters and gauges stay cumulative), and exponential histograms (~90% memory savings).

**Endpoint Format Rules (CRITICAL):**

| Protocol | Endpoint Format | Example |
| --- | --- | --- |
| `grpc` | `host:port` (NO scheme) | `otlp.nr-data.net:4317` |
| `http` | `https://host:port[/path]` | `https://otlp.nr-data.net:4318/v1/traces` |

An HTTP path is the export path, used exactly: the signal suffix is never appended, so a gateway prefix is written out in full (`https://gateway:4318/otlp/v1/traces`). With no path, or `/`, the exporter sends to `/v1/traces`, `/v1/metrics` or `/v1/logs`. An HTTP endpoint carrying userinfo, a query, a fragment, an encoded slash (`%2F`) or no host fails `Validate` with `ErrInvalidEndpointFormat`, and so does a gRPC endpoint starting with `grpc://`.

**Common Mistakes:**

- `https://otlp.nr-data.net:4317` with `protocol: grpc` → ERROR
- `otlp.nr-data.net:4317` with `protocol: grpc` → Correct

For complete gRPC/HTTP configs, port 443 alternatives, and performance benchmarks, see [New Relic OTLP](new_relic_otlp.md).

## OpenTelemetry Collector (Recommended for Production)

For high-volume production, use an OTEL Collector as a vendor-agnostic proxy. Benefits: advanced retry/buffering, multi-backend support, data transformation, no vendor lock-in.

**Deployment patterns:** Sidecar (per-pod), DaemonSet (per-node), Gateway (centralized). When using a collector, the GoBricks app points to the collector endpoint with `insecure: true` and no vendor headers.

For deployment patterns, collector configs, and when-to-use guidance, see [OTEL Collector](otel_collector.md).
