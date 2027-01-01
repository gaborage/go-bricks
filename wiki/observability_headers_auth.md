# Observability Headers & Authentication

**IMPORTANT:** OTLP headers (API keys, bearer tokens) are declared in YAML under `observability.{trace,metrics,logs}.headers`. An environment variable can also set one, but a hyphenated name such as `api-key` needs a `-` in the variable name, which a shell's `export` refuses ([details](#setting-a-header-from-an-environment-variable)).

**The 12-factor pattern still applies:** declare the header *structure* in YAML; keep the *secret value* out of committed YAML. Hardcoded secrets in committed YAML are forbidden.

## Recommended Approach (Production)

Reference env vars from YAML using `${VAR_NAME}` placeholders — **but render them before GoBricks reads the file; GoBricks itself does not.** `config.Load()` (backed by Koanf) loads the YAML file verbatim via `file.Provider` and layers env vars onto the config tree only by matching variable *names* onto config key paths — it never scans an already-loaded string value for a `${...}` token. Left un-rendered, `api-key: ${NEW_RELIC_API_KEY}` is read back as the literal string `${NEW_RELIC_API_KEY}`, not the secret. Resolve the placeholder with an external render step — `envsubst`, a Vault Agent template, Helm/Kustomize, or an init container — that writes the real value into the file *before* the process starts.

```yaml
# config.production.yaml.tmpl — committed template (placeholders only);
# rendered to config.production.yaml (gitignored) before startup
observability:
  enabled: true
  service:
    name: my-service
    version: v1.0.0

  trace:
    enabled: true
    endpoint: otlp.nr-data.net:4317  # No https:// for gRPC
    protocol: grpc
    headers:
      api-key: ${NEW_RELIC_API_KEY}  # SAFE: rendered from env before GoBricks reads this file

  metrics:
    enabled: true
    endpoint: otlp.nr-data.net:4317
    protocol: grpc
    headers:
      api-key: ${NEW_RELIC_API_KEY}

  logs:
    enabled: true
    endpoint: otlp.nr-data.net:4317
    protocol: grpc
    headers:
      api-key: ${NEW_RELIC_API_KEY}
```

The actual secret lives in the deployment environment (Kubernetes Secret, AWS Secrets Manager → env, HashiCorp Vault → env, `.env` file in dev) — not in source control.

## Security Best Practices

1. **Never hardcode secrets in YAML.** Always use `${VAR}` references for credentials, even in non-production configs.

   ```yaml
   # SAFE
   api-key: ${NEW_RELIC_API_KEY}

   # FORBIDDEN — a literal key value committed to git
   api-key: <the actual New Relic ingest key>
   ```

2. **Separate config files per environment** (no secrets in any of them):
   - `config.yaml` — Base config (committed)
   - `config.production.yaml.tmpl` — Production overrides template (committed; references `${VAR}`); rendered to `config.production.yaml` (gitignored) before startup
   - `config.development.yaml` — Dev settings (committed; references `${VAR}` or default literals for local-only test keys)

3. **Programmatic secret injection** (when a sidecar or secret manager provides the value at process start — e.g., rotating tokens): render the YAML file itself before calling `config.Load()` / `app.Run()`. GoBricks has no `${VAR}` interpolation step, so the placeholder must already be a literal by the time the file is read.

   ```go
   // In main.go, before app.Run()
   apiKey, err := vault.GetSecret(ctx, "otel/api-key")
   if err != nil { return err }
   tmpl, err := os.ReadFile("config.production.yaml.tmpl")
   if err != nil { return err }
   // strconv.Quote yields a valid YAML double-quoted scalar, so secrets containing
   // quotes, ':', '#', or newlines cannot corrupt the rendered document.
   rendered := strings.ReplaceAll(string(tmpl), "${NEW_RELIC_API_KEY}", strconv.Quote(apiKey))
   // The rendered target is gitignored — the real value never lands in a tracked file.
   // os.WriteFile applies 0o600 only when it CREATES the file; remove any stale
   // rendered copy first so a pre-existing looser-permissioned file can't expose the secret.
   _ = os.Remove("config.production.yaml")
   if err := os.WriteFile("config.production.yaml", []byte(rendered), 0o600); err != nil { return err }
   // GoBricks reads the rendered file when config.Load() runs inside app.Run() —
   // no ${VAR} placeholder left to resolve.
   ```

   Note: `config.Config` has no `Observability` struct field, and there is no programmatic override for `observability.*` values — the secret must already be in the file GoBricks loads, or in an environment variable that reaches its key.

## Vendor-Specific Header Examples

All examples assume the secret is set in the deployment environment.

```yaml
# New Relic
headers:
  api-key: ${NEW_RELIC_API_KEY}

# Honeycomb
headers:
  x-honeycomb-team: ${HONEYCOMB_API_KEY}

# Datadog
headers:
  dd-api-key: ${DATADOG_API_KEY}

# Grafana Cloud
headers:
  authorization: ${GRAFANA_CLOUD_BASIC_AUTH}    # "Basic <base64>" pre-encoded in env

# Generic Bearer Token
headers:
  authorization: ${OTEL_BEARER_AUTHORIZATION}   # "Bearer <token>" pre-formatted in env
```

## `OTEL_EXPORTER_OTLP_HEADERS`

The exporters' own `OTEL_EXPORTER_OTLP_HEADERS` (and `OTEL_EXPORTER_OTLP_<SIGNAL>_HEADERS`) still applies, but only to a signal that ends up with no `headers`: metrics and logs inherit `trace.headers` when they set none, so a configured or inherited `headers` map replaces it whole. Unlike the endpoint and insecure variables, which no longer apply ([ADR-137](adr_137_otlp_transport_config_authoritative.md)), it never changes where or how data is sent.

## Setting a Header from an Environment Variable

A variable name is lowercased and each `_` becomes `.`, for `observability.*` as for every other key:

| Variable | Result |
| --- | --- |
| `OBSERVABILITY_TRACE_HEADERS_AUTHORIZATION` | sets the header `authorization` |
| `OBSERVABILITY_TRACE_HEADERS_API-KEY` | sets `api-key`; Docker and Kubernetes accept the `-`, and so does `env 'OBSERVABILITY_TRACE_HEADERS_API-KEY=value' ./app`; a POSIX `export` does not |
| `OBSERVABILITY_TRACE_HEADERS_API_KEY` | spells `headers.api.key`, a map where a header value belongs, so the observability config fails to decode |

GoBricks never turns `_` into `-`, because it cannot know which header you meant (`api-key`? `x-api-key`?). For a hyphenated name, declaring the header *structure* in YAML and rendering *values* from env vars before GoBricks reads the file (via your deployment tooling — see Recommended Approach above) gives you the best of both:

- ✅ Explicit header names — no automatic `_` → `-` conversion
- ✅ Secrets never live in YAML or source control (12-factor)
- ✅ Aligns with the "Explicit > Implicit" manifesto principle
- ✅ Matches industry standard (Docker Compose, Kubernetes ConfigMaps with secret refs)
- ✅ Simpler implementation, fewer edge cases
