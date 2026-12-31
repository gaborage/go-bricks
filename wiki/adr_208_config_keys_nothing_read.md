# ADR-208: `query.slow.enabled` Works, and Two Keys Nothing Read Are Retired

**Status:** Accepted
**Date:** 2026-12-31
**Breaking:** yes. `app.namespace` and `log.output.file` fail startup when delivered (`[C78.3]`), and `SlowQueryConfig.Enabled` is a `*bool` that now takes effect (`[C78.4]`).
**Related:** [ADR-153](adr_153_retired_messaging_keys_refused.md) (retired keys fail startup) · [ADR-077](adr_077_delivered_empty_bool_config.md) (an empty bool is refused)

## Context

Three config keys decoded into `Config` while no framework code read them:

| Key | What an operator expects | What happened |
| --- | --- | --- |
| `database.query.slow.enabled` | `false` stops the slow query WARN | the WARN was still written, and still raised the request's access line to WARN |
| `log.output.file` | the log goes to that file | no file was written; the logger writes to stdout |
| `app.namespace` | nothing documented | nothing |

`config.example.yaml` and `.env.example` advertised all three.

## Decision

1. **`database.query.slow.enabled: false` stops the slow query WARN.** A successful operation above
   the threshold then logs at DEBUG like any other success, so it does not raise the request's
   access line either. Errors, spans and metrics do not change.
2. **`SlowQueryConfig.Enabled` is a `*bool`, and nil means enabled.** With a plain `bool`, a section
   that omits the key, a tenant secret and a `DatabaseConfig` built in code would all read as
   `false`, and lose a WARN they have today. `IsEnabled()` is the nil-safe read, as
   `PoolKeepAliveConfig` has. Absence is not filled in: every reader goes through `IsEnabled()`.
3. **`AppConfig.Namespace` and `OutputConfig.File` are removed, and both keys join ADR-153's retired
   keys.** Any delivery, an empty value included, fails startup with an error that names the key and
   its environment variable.

## Alternatives considered

- **Remove `slow.enabled` too.** Rejected: turning the WARN off is a real need, and the only way was
  an artificially high threshold.
- **Write the log to `log.output.file`.** Rejected: containers collect stdout, and rotation,
  permissions and disk limits would become the framework's to own.
- **Ignore the two retired keys.** Rejected for ADR-153's reason: configuration an operator wrote
  would be dropped in silence.

## Consequences

- A config copied from the shipped template carries both retired keys and must drop them.
- `APP_NAMESPACE` is a name that a platform or another tool may set for its own use. In a service's
  environment it now fails startup, so rename it or unset it for that process.
- Code that assigns a `bool` to `SlowQueryConfig.Enabled` stops compiling. A tenant store that copies
  the value from its own `bool` field must keep absence apart from `false`.
- A deployment that already sets `slow.enabled: false` stops getting the WARN.
- `LoadFromMap` skips the retired-key check, as in ADR-153.

## References

- `config/types.go` (`SlowQueryConfig`), `config/retired_keys.go` (`retiredKeys`)
- `database/internal/tracking/settings.go` (`isSlow`)
- [migrations.md](migrations.md) `[C78.3]`, `[C78.4]`
