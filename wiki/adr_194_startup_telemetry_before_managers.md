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

- the AMQP client and the classic consumer registry, which writes each consumed message's action
  record (ADR-192; the streams lane already logged through the exporting logger);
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
3. **The provider is published once the managers exist.** It is built with
   `observability.NewUnpublishedProviderWithContext`, which leaves `otel.GetTracerProvider`,
   `otel.GetMeterProvider` and the global propagator as they were. `ResolveDependencies` calls
   `observability.RegisterGlobals` after `dependencies` returns, where the provider was published
   before this change, and before `CreateApp` builds the server, whose HTTP instrumentation
   captures the globals at construction.
4. **A failed startup releases the provider by whether it was published.** An abort before or
   inside `dependencies` (a resource-plan lookup failure, a cache manager that cannot be built)
   shuts down a provider no global ever referenced, exactly once, so a host's own provider stays
   published and a host that retries `app.New` no longer leaks a provider and its exporters on
   each attempt; `Build` then returns the raw logger, because the enhanced one exports through a
   provider that no longer runs. A later abort (the untyped connection string refusal, a fatal
   pre-initialization, an incomplete chain) closes the managers and leaves the published provider
   running, as before: the globals and the database, AMQP, cache and HTTP client meters, which
   bind through them once per process, reference it, and shutting it down would silence them for
   the rest of the process. `Build` returns the enhanced logger there. The pretty-mode fail-fast
   panic fires inside `startTelemetry`, now before any manager exists; it is a panic, not an
   abort, and `startTelemetry` shuts the provider down before it propagates, as
   `ResolveDependencies` does for a panic inside `dependencies`. After `Build` returns an App the
   Builder refuses every step, and a second `ResolveDependencies` before `Build` is refused
   without starting or closing anything.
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
- Every manager WARN and ERROR written while the provider runs exports at every sampling rate,
  including the AMQP client's
  reconnect ERRORs (one per backoff attempt during a broker outage) and each slow-query WARN.
- Slow (WARN) and failed (ERROR) query lines carry the statement text (credential clauses
  scrubbed by `database/sqlredact`, any other inline literal as written, truncated at
  `database.query.log.max`), which a sampled db span's `db.query.text` also
  carries; with tracing off or the trace unsampled, that text is new to the
  backend. With `query.log.parameters: true` every tracked line the level writes also carries
  `args`: under `log.level: debug` and a `samplingrate` above 0 that includes sampled DEBUG
  lines. The bind values reach OTLP with no name masking (`args` matches no default needle; a
  `[]byte` arg is logged as its length, and a JSON-looking string is still needle-walked); spans
  never carry them.
- The startup WARN `database.query.log.parameters is enabled` now also says the values are
  exported with the logs when OTLP log export is on.
- A startup that fails after the managers exist still leaks its provider, as before: the
  globals reference it.
- An `observability:` section that `Validate` rejects now fails startup before the resource plan
  runs, so it hides a resource-plan or cache-config error that would otherwise have been reported
  first.

**Neutral.** Lines written before telemetry starts, such as "Starting application" and the
observability setup lines, never reach OTLP; neither do lines from the logger `app.New` returns
after a startup that failed before `ResolveDependencies` published the provider, such as a
resource-plan or cache-manager failure (the stdout-only logger), nor lines written after the
provider shuts down.
`App.Run` is unchanged: when its runtime preparation fails, `Run` returns the error without
calling `App.Shutdown`, so the provider and managers are released only if the caller shuts the
App down. That path is out of scope here.

**Amendment (2026-12-20, #2543).** The database, AMQP, cache and HTTP client meters, and the
messaging receive-span and HTTP client tracers, no longer bind once per process: each re-binds
when a different global provider is installed, so a retried `app.New` or a second App reports
through the provider installed last. The database connection-pool and cache-manager metrics
are the exception: they report through callbacks, gauges and observable counters alike (for
example `db.client.connection.wait_count` and `cache.manager.evictions`), and each stays on
the provider installed when it was registered. A published provider is still left running
after a later abort: the globals reference it until another provider is installed, and otel's
default delegate forwards to it for the rest of the process when it was the first one installed.

## References

- `app/bootstrap.go`: `startTelemetry`, `dependencies`, `coreComponents`
- `app/app_builder.go`: `ResolveDependencies`, `Build`, `closeStartupResources`, `shutdownStartupProvider`
- `observability/provider.go`: `NewUnpublishedProviderWithContext`, `RegisterGlobals`
- `app/startup_telemetry_test.go`: the manager-line, server-line, provider-shutdown, global
  publication and second-resolution tests
- [migrations.md](migrations.md) `[C75.30]`
