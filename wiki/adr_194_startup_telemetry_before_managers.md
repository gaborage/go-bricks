# ADR-194: Telemetry Starts Before the Resource Managers

**Status:** Accepted
**Date:** 2026-12-18
**Breaking:** no. No exported name changes signature and no config key moves. This is a silent behavior change (`[C75.30]`): the resource managers' lines, and the lines of every logger they hand down, now reach OTLP.
**Related:** [ADR-006](adr_006_otlp_log_export.md) (OTLP log export and the logger enhancement) · [ADR-029](adr_029_graceful_shutdown_order.md) (shutdown order, unchanged here) · [ADR-067](adr_067_lifecycle_slots.md) (each manager owns an idle-cleanup sweep) · [ADR-192](adr_192_one_action_record_per_consumed_message.md) (one action record per consumed message)

## Context

The App's dependency step built the database, messaging and cache managers first, then started
the observability provider and replaced the bootstrap logger with one that also exports over
OTLP. `ZeroLogger.WithOTelProvider` returns a copy, so each manager kept the stdout-only logger
it was built with, and so did every logger handed down from it:

- the AMQP client and the consumer registry, which writes each consumed message's action record
  (ADR-192);
- the database connection, whose query tracking writes slow and failed query lines;
- the framework's cache connector wrapper;
- a custom `Options.DatabaseConnector` or `Options.MessagingClientFactory`, which receive the
  manager's logger. A custom `Options.CacheConnector` takes no logger.

None of those lines reached OTLP. The HTTP server exported only because it was built later and
read the replaced logger. Nothing in the code expressed that ordering, and getting it wrong failed
silently.

## Decision

1. **Telemetry starts first.** Inside `Builder.ResolveDependencies`, `startTelemetry` builds the
   provider and returns the enhanced logger before any manager exists. No builder step or exported
   signature changes.
2. **The logger is passed explicitly.** `appBootstrap` no longer holds a logger. `dependencies`
   takes the telemetry result and builds the manager factory, `ModuleDeps.Logger`, the tracer and
   the meter provider from it, and `coreComponents` takes the logger it hands the server. No
   component can pick up the stdout-only logger by running too early, because no shared logger
   field exists for it to read. The "OTLP log export enabled" line is still written by the raw
   logger. In OTLP-only mode, on a startup that succeeds, it is the last line stdout receives, and
   it explains why stdout goes quiet.
3. **A failed startup shuts the provider down.** The Builder owns the provider until `Build`
   returns an App. Every abort in between shuts it down exactly once, such as a resource-plan
   lookup failure, a cache manager that cannot be built, the untyped connection string refusal, a
   fatal pre-initialization or an incomplete chain. The managers close first, so their close lines are
   flushed, and then the provider shuts down within `observability.shutdown.timeout`. `Build` then
   returns the raw logger, because the enhanced one exports through a provider that no longer runs,
   and in OTLP-only mode it would print nowhere. A host that retries `app.New` no longer leaks a
   provider and its exporters on each attempt. The pretty-mode fail-fast panic fires inside
   `startTelemetry`, now before any manager exists; it is a panic, not an abort, and the provider
   is not shut down on it, as before.
4. **The provider is published only when `Build` returns an App.** It is built with
   `observability.NewUnpublishedProviderWithContext`, which leaves `otel.GetTracerProvider`,
   `otel.GetMeterProvider` and the global propagator as they were; `Build` calls
   `observability.RegisterGlobals` once the App exists, the point after which startup can no
   longer abort. An abort therefore shuts down a provider no global ever referenced: a host's own
   provider stays published, and the instruments otel delegates from its default globals (the
   database, AMQP, cache and HTTP client meters bind through them once per process) bind to the
   provider of the attempt that succeeds, so in a process that still has otel's default globals a
   host that retries `app.New` loses no metrics. The
   Builder hands the managers and the provider to the App at that point and refuses every later
   step; a second `ResolveDependencies` before `Build` is refused without starting or closing
   anything.
5. **The shutdown order is unchanged.** `App.Shutdown` still shuts the provider down before the
   closers run (ADR-029). With `logs.disablestdout: true`, the managers' close lines
   (`Closing <name> database connection`, `AMQP client closed`) are written after the logger
   provider stops, so no sink receives them. The App's own closer lines already behaved this way.

## Consequences

**Positive.** Manager lines, query tracking lines, and each classic consumed message's action
record now reach OTLP. Before this change, ADR-192's records existed only on stdout. Lines written
by a custom connector through the logger it receives export as well. The startup order is now
enforced by the function signatures instead of a convention.

**Negative.**

- With `logs.disablestdout: true`, manager INFO lines leave stdout. At the default
  `observability.logs.samplingrate` of 0.0 the trace route drops them. WARN and ERROR lines are
  still exported.
- Under `logs.disablestdout: true`, the managers' close lines at shutdown reach no sink.
- OTLP log volume grows by one action record per message consumed on the classic lane, exported
  at every sampling rate, unless a sensitive-field needle masks `log.type` (`[C75.28]`).
- Every manager WARN and ERROR exports at every sampling rate, including the AMQP client's
  reconnect ERRORs (one per backoff attempt during a broker outage) and each slow-query WARN.
- Slow (WARN) and failed (ERROR) query lines carry the statement text (credential clauses
  scrubbed by `database/sqlredact`, any other inline literal verbatim), which a sampled db span's
  `db.query.text` also carries; with tracing off or the trace unsampled, that text is new to the
  backend. With `query.log.parameters: true` every tracked line the level writes also carries
  `args`: under `log.level: debug` and a `samplingrate` above 0 that includes sampled DEBUG
  lines. The bind values reach OTLP with no name masking (`args` matches no default needle; a
  `[]byte` arg is logged as its length, and a JSON-looking string is still needle-walked); spans
  never carry them.
- The startup WARN `database.query.log.parameters is enabled` now also says the values are
  exported with the logs when OTLP log export is on.
- A span or measurement made through the otel globals while `app.New` runs, after the managers
  exist (for example during database pre-initialization), is no longer recorded: before, the
  provider was published as soon as the managers were built. Where a host already published its
  own meter provider, a framework meter first used in that window (the database meter, on a
  pre-initialization query) binds to the host's provider for the rest of the process.
- An `observability:` section that `Validate` rejects now fails startup before the resource plan
  runs, so it hides a resource-plan or cache-config error that would otherwise have been reported
  first.

**Neutral.** Lines written before telemetry starts, such as "Starting application" and the
observability setup lines, never reach OTLP; neither do lines from the logger `app.New` returns
after a failed startup (the stdout-only logger), nor lines written after the provider shuts down.
`App.Run` is unchanged: when its runtime preparation fails, `Run` returns the error without
calling `App.Shutdown`, so the provider and managers are released only if the caller shuts the
App down. That path is out of scope here.

## References

- `app/bootstrap.go`: `startTelemetry`, `dependencies`, `coreComponents`
- `app/app_builder.go`: `ResolveDependencies`, `Build`, `closeStartupResources`, `shutdownStartupProvider`
- `observability/provider.go`: `NewUnpublishedProviderWithContext`, `RegisterGlobals`
- `app/startup_telemetry_test.go`: the manager-line, server-line, provider-shutdown, global
  publication and second-resolution tests
- [migrations.md](migrations.md) `[C75.30]`
