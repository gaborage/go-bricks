# ADR-182: An Observability Config That `Validate` Rejects Fails Startup

**Status:** Accepted
**Date:** 2026-12-09
**Related:** [ADR-074](adr_074_delivered_empty_numeric_config.md) (an undecodable `observability` section fails startup) · [ADR-180](adr_180_opentelemetry_go_v148.md) (OTLP/HTTP attempt timeout; amended) · [ADR-181](adr_181_otlp_grpc_export_timeout.md) (negative `export.timeout` rejected; amended) · [ADR-137](adr_137_otlp_transport_config_authoritative.md) (endpoint rejections; amended)

## Context

The App bootstrap decoded `observability.*`, applied defaults and built the provider through
`observability.NewProviderWithContext`, which runs `Validate`. Any construction error became one
WARN (`Failed to initialize observability, using no-op provider`) and a no-op provider for every
signal, so one bad key meant no traces, metrics or OTLP logs for the life of the process while
the service reported healthy. ADR-074 already made an undecodable section fail startup; a
decodable value that `Validate` rejects still took the silent path.

`Validate` also had gaps of its own. A negative `trace.batch.timeout`, `logs.batch.timeout` or
`metrics.interval` passed (`ApplyDefaults` only fills zero) and reached the SDK. Trace keys were
judged with `trace.enabled: false`, unlike metrics and logs. `export.attempt.timeout` was judged on
every enabled signal, though only the OTLP/HTTP exporters read it (#2479).

## Decision

1. **A config `Validate` rejects fails startup.** `initializeObservability` calls `Validate`
   itself after `ApplyDefaults` and returns the error, wrapped once as `observability
   configuration is invalid: <cause>`, before construction. Whatever construction returns
   afterwards is an environment failure (resource probe, exporter setup, the
   `app.startup.observability` budget) and keeps the WARN and the no-op provider, so a telemetry
   outage never blocks a deploy. The seam is the call order, not error matching: no shared
   sentinel is needed, and the injected constructor stays a pure environment seam.
2. **Negative timing keys are rejected** with `ErrInvalidBatchTimeout` (trace and logs) and
   `ErrInvalidMetricsInterval`, prefixed `trace:`, `logs:` or `metrics:` like the export-timeout
   sentinels, so the message names the signal once.
3. **A key is judged only where it is read.** With `observability.enabled: false` nothing is
   judged. A disabled signal's keys are never judged; trace now follows metrics and logs here.
   One exception: a metrics or logs signal with no protocol of its own inherits
   `trace.protocol`, and its exporter is built with it, so a disabled trace's protocol can still
   fail an enabled metrics or logs signal, under that signal's name.
   `export.attempt.timeout` is judged only on an enabled signal that exports over OTLP/HTTP
   (endpoint not `stdout`, protocol resolved as the exporter resolves it).
4. **An attempt timeout above `export.timeout` is accepted with a WARN.** The defaults produce it
   when a consumer lowers only `export.timeout`, so rejecting it would fail a config that never
   set the attempt key. `Config.AttemptTimeoutOverruns` lists the offending OTLP/HTTP signals and
   the bootstrap logs one WARN per signal with both values; equal values are silent. Why the
   relation matters is stated once, in [observability.md](observability.md#export-timeouts).

## Alternatives considered

- **Keep the WARN and no-op fallback for every construction error.** Rejected: a typo silently
  removes all telemetry, the failure ADR-074 already refused for decode errors.
- **Fail startup on every construction error.** Rejected: a collector or resource-probe outage
  would then block deploys of services that run fine without telemetry.
- **Tell the two apart by matching the constructor's error.** Rejected: string matching is
  fragile, and a shared sentinel every rejection wraps would add API surface for what call order
  already decides.
- **Reject an attempt timeout above `export.timeout`.** Rejected: the shipped defaults reach it
  whenever `export.timeout` is lowered alone.

## Consequences

- **Breaking:** a value `Validate` rejects aborts startup with `observability configuration is
  invalid`, where v0.74.0 booted with a no-op provider.
- **Breaking:** a negative `trace.batch.timeout`, `logs.batch.timeout` or `metrics.interval` is
  rejected, where v0.74.0 passed it to the SDK.
- A disabled trace signal's keys and a gRPC or stdout signal's `export.attempt.timeout` no longer
  fail validation.
- `NewProvider` and `NewProviderWithContext` still validate and return the same sentinels, but
  a protocol, endpoint or compression rejection now names its signal (`trace:`, `metrics:`,
  `logs:`), so match it with `errors.Is`, not `==` or its text.
- Amends ADR-180, ADR-181 and ADR-137, whose rejections inside an App were a WARN and a no-op
  provider.

## References

- `app/bootstrap.go` (`initializeObservability`, `warnAttemptTimeoutOverruns`), `observability/config.go` (`Validate`, `validateExportTimeouts`, `AttemptTimeoutOverruns`), `observability/errors.go`
- `app/bootstrap_test.go` (`TestInitializeObservabilityFailsOnRejectedConfig`, `TestInitializeObservabilityIgnoresRejectedValueOutsideAnEnabledSignal`, `TestInitializeObservabilityWarnsOnAttemptTimeoutOverrun`, `TestInitializeObservabilityConstructorErrorFallsBackToNoop`), `observability/config_test.go` (`TestConfigValidateBatchTimeoutsAndMetricsInterval`, `TestConfigValidateExportAttemptTimeout`, `TestConfigValidateExportAttemptTimeoutIgnoredOffOTLPHTTP`, `TestConfigValidateSkipsDisabledTrace`, `TestConfigAttemptTimeoutOverruns`), `observability/provider_test.go` (`TestNewProviderInvalidConfig`)
- See [migrations.md](migrations.md) `[C75.12]`.
