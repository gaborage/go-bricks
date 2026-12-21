# Troubleshooting

## Build/Test Failures

```bash
# "cannot find package" errors
go mod tidy && go mod download

# "Docker not running" during integration tests
make docker-check
docker info

# Race condition failures
go test -race -run TestSpecificFailing ./package

# Linting errors (force a cold run if results look stale)
LINT_CLEAN=1 make lint
```

### Alloc guards fail after a toolchain change

The ADR-026 alloc guards (`make test-alloc`, run inside `make check`) are
tripwire guards (CONTEXT.md § Testing). A Go toolchain change can shift the
measurement uniformly (go1.26.6 → go1.27.0 was +3 on every request
path, #1177); the fix is to re-measure under the new toolchain and re-pin
the baseline constants in the bump's own PR. Locally, remember `GOTOOLCHAIN=auto`
lets a newer installed Go outrank the go.mod pin, so a guard that fails only
on your machine usually means your toolchain, not the code.

### Faster local Oracle integration runs (`GO_BRICKS_ORACLE_CONTAINER`)

Since ADR-020, the Oracle integration suite provisions one container per `go test` invocation (~18.5s cold-start) and runs every test in an isolated schema. For tight local iteration where you re-run the suite many times in a row, a long-lived developer container saves the 18.5s on each invocation.

**Pattern** — point a local developer container at a stable port (e.g. 1521) and let a thin wrapper script export the connection details so the test binary reads them via `os.Getenv` and skips the container start:

```bash
# 1) Start a long-lived container once
docker run -d --name gobricks-oracle-dev \
    -p 1521:1521 \
    -e ORACLE_PASSWORD=testpass \
    -e APP_USER=testuser \
    -e APP_USER_PASSWORD=testpass \
    gvenzl/oracle-free:23.26.2-slim
docker logs -f gobricks-oracle-dev | grep -m1 "DATABASE IS READY TO USE!"

# 2) Wrap go test in a script that exports the existing endpoint
export GO_BRICKS_ORACLE_CONTAINER="oracle://system:testpass@localhost:1521/FREEPDB1"
go test -tags=integration ./database/oracle/...
```

Currently this is a documented developer convenience: TestMain always spins up a container regardless of `GO_BRICKS_ORACLE_CONTAINER`. If you want to plumb it through your own fork, override TestMain in `database/oracle/integration_main_test.go` to check the env var before calling `containers.StartOracleContainerForTestMain` and construct a synthetic `OracleContainer` against the existing endpoint instead. The per-test `NewSchema` helper works against any reachable container regardless of how it was provisioned — DROP USER ... CASCADE keeps the long-lived container clean between runs.

## Database Issues

```bash
# Oracle: ORA-00936 "missing expression"
# → Use type-safe filter methods (f.Eq, f.Lt, f.In, etc.) instead of f.Raw() for auto-quoting

# PostgreSQL: "syntax error at or near $1"
# → Check placeholder numbering (PostgreSQL: $1,$2; Oracle: :1,:2)

# "database not configured" errors
# → Provide a COMPLETE database section: type + host + port + username + a target
#   (database, or for Oracle oracle.service.name / oracle.service.sid). A
#   connectionstring still needs a type. A partial one now fails startup
#   (see ADR-003, ADR-047)

# /ready returns 200, and /_sys/health-debug shows data.components.database.status
# "not_configured"
# → Expected for a service with NO database: block. /ready's body carries the
#   verdict alone since ADR-120, so the kind is read off the debug view (or off
#   app.readiness.status, which has NO series for a not_configured kind). If the
#   service DOES need a database, its config never reached the process —
#   implement app.DatabaseRequirer so this aborts startup instead of going green
#   (see ADR-047)

# /ready returns 200, and /_sys/health-debug shows data.components.database.status
# "per_tenant"
# → Multi-tenant, and the fixed "" key does not resolve — no tenant database has
#   ever been probed, so nothing gates on a database for this deployment (and,
#   like not_configured, the kind has no app.readiness.status series).
#   A multi-tenant service that DOES configure a root block (a shared-ledger
#   control plane) is still probed and still 503s when that database is down

# Startup fails: config_invalid: database.type '' is not supported
# → A PARTIAL database: block. Any one of type/host/port/database/username/
#   password/connectionstring/oracle.service.name/oracle.service.sid marks the
#   section as intended, and an intended section must be complete (type + host +
#   port + username + a target). Complete it, or remove the block entirely

# "failed to parse PostgreSQL config" (constant, no detail)
# → The DSN is redacted on purpose. errors.As the error to *pgconn.ParseConfigError
#   for pgx's message; since pgx v5.11 a raw connectionstring follows libpq rules
#   exactly (double backslashes, %20 not +, first @ ends userinfo) — see database.md
#   An invalid or empty sslcertmode / PGSSLCERTMODE is refused at startup instead
#   ([C74.9]), naming its source, never the value

# config_invalid naming sslcertmode or PGSSLCERTMODE
# → The effective value (DSN key, else a SET variable, empty included) must be
#   exactly disable/allow/require, and not disable beside a client certificate.
#   Unset the variable, or shadow it with sslcertmode=allow in the DSN ([C74.9])

# config_missing: database.host on a DBConfigProvider result
# → The connect seam refuses an empty PostgreSQL host since pgx v5.11 would dial a
#   unix socket with TLS dropped; set Host (ADR-050 amendment, [C64.8]). Host is
#   trimmed first, so a whitespace-only value — a secret mount that delivered a
#   newline — reports as missing rather than failing later at DNS resolution
```

## Connection Pool Issues (ORA-01013, connection reset)

```bash
# ORA-01013: "user requested cancel of current operation" after idle period
# → Stale connections being used after NAT/firewall timeout
# → GoBricks applies production-safe defaults automatically:
#   - Pool.KeepAlive.Enabled: true (60s probes prevent silent drops)
#   - Pool.Idle.Time: 5m (recycle idle connections before timeout)
#   - Pool.Lifetime.Max: 30m (periodic connection recycling)
# → For custom configuration, ensure keepalive interval < NAT timeout
```

**Override defaults for aggressive environments (e.g., strict firewall):**

```yaml
database:
  pool:
    keepalive:
      enabled: true
      interval: 30s       # Probe every 30s for strict firewalls
    idle:
      time: 2m            # Close idle after 2 minutes
    lifetime:
      max: 15m            # Recycle all connections every 15 minutes
```

**On-premises with no NAT/firewall concerns, opt-out of recycling:**

```yaml
database:
  pool:
    idle:
      time: 0             # 0 = no idle timeout (not recommended for cloud)
    lifetime:
      max: 1h
```

## HTTP Server Issues

### ALB `HTTPCode_ELB_502_Count` with zero target 5xx

The load balancer reports 502s while the service logs no error and its own 5xx count stays at zero. With ALB access logs on, each of these requests reads:

```text
elb_status_code           502
target_status_code        -
request_processing_time   -1
target_processing_time    -1
response_processing_time  -1
error_reason              -
```

`error_reason` stays `-` for this failure: the ALB fills it only for authentication, JWT, weighted-target-group, Lambda and WAF failures. The three `-1` processing times with a `-` target status mean the ALB could not dispatch the request to a target. A target the ALB cannot connect to logs the same fields, so rule that out (target health, connection errors) before changing the idle timeout.

**Likely cause:** a keep-alive race. The ALB sent a request on a pooled connection at the moment the service closed it as idle. When `server.timeout.idle` is equal to or below the proxy's upstream idle, the service can close first: net/http arms the idle deadline as soon as it finishes writing a response, before the proxy has received the last byte. AWS's ALB 502 guidance names it: "The target closed the connection with a TCP RST or a TCP FIN while the load balancer had an outstanding request to the target."

**The rule:**

- Keep `server.timeout.idle` (default 75s; a zero takes the default and a negative fails startup, [ADR-154](adr_154_server_idle_timeout_zero_takes_default.md)) ABOVE the upstream (backend) idle timeout of any L7 proxy in front of the service:
  - AWS ALB: 60s by default, configurable from 1 to 4000s. Raising the ALB idle means raising this key too.
  - ingress-nginx: `upstream-keepalive-timeout` defaults to 60s.
  - GCP external Application Load Balancer: the backend keepalive is fixed at 600s, so this key must be above 600s.
  - Envoy/Istio: the upstream idle defaults to 1h, so lower the mesh's upstream idle below this key instead.
- Keep it BELOW the flow idle timeout of an L4 load balancer: 350s by default on an AWS NLB, 4 minutes on Azure Load Balancer. An L4 balancer drops an idle flow without telling either end, so the service must close its idle connections first.

This is the opposite direction from the database pool rule in [Connection Pool Issues](#connection-pool-issues-ora-01013-connection-reset): a client-side pool stays SHORTER than the NAT/LB idle, while a server listener stays LONGER than the L7 proxy's upstream idle.

502s and 504s clustered in the minute a replica is removed have a different cause: the load balancer keeps routing to an instance that is shutting down. Endpoint removal or target deregistration takes it out of rotation; a `preStop` sleep keeps it serving until that update reaches the load balancer, and the deregistration delay drains the requests already in flight ([ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md)).

### 404 on `/_sys` after setting `server.sys.port`

`GET <base>/_sys/job`, or a debug endpoint, answers `404 NOT_FOUND` on the application port, and
the startup log has `Starting sys listener...`.

**Cause:** `server.sys.port` moved both `/_sys` surfaces to the internal sys listener
([ADR-188](adr_188_sys_loopback_listener.md)). There is no dual-serve: the application listener
answers 404 at the paths they had, for every method.

**Fix:** call the sys port on loopback, at the path without `server.path.base`
(`curl http://127.0.0.1:<server.sys.port>/_sys/job`), from inside the pod or host or through
`kubectl port-forward`. See
[startup_defaults.md](startup_defaults.md#internal-sys-listener).

### 403 on `/_sys` behind a proxy or sidecar

`/_sys/job` answers `403 Access denied: localhost-only` or `Access denied: IP not in allowlist`
(the latter even when the address is in the list), or a debug endpoint answers `403 Access
denied`, and the app logs:

```text
Loopback grant refused: request carries a relay marker
  surface=scheduler  relay_marker=X-Forwarded-Proto  client_ip=127.0.0.1
```

(Message and fields only; the line's layout follows your log format.)

**Cause:** the request reached the app from a loopback address through a proxy on the same host
or pod, and carries a relay marker (`Forwarded`, `X-Forwarded-For`, `X-Real-IP`,
`X-Forwarded-Host`, `X-Forwarded-Proto` or `Via`). A loopback grant requires no relay marker
([ADR-187](adr_187_loopback_grant_requires_no_relay_marker.md)). `relay_marker` names the first
marker found, and `client_ip` is the address the allowlist
granted. The line is written at most once a minute per surface, so a 403 without a fresh line can
still be this. A debug refusal of this kind writes no `Debug endpoint access denied` line.

A 403 `Access denied: localhost-only` with no such WARN and a `127.x` caller other than
`127.0.0.1`, typically an Istio sidecar on IPv4 connecting from `127.0.0.6`, is the narrowed
default instead: the empty `scheduler.security.cidrallowlist` admits exactly `127.0.0.1` and `::1`.

**Fix**, per path (no key turns the check off):

- List the real client range in `scheduler.security.cidrallowlist` or `debug.allowedips`, list the
  proxy's address in `scheduler.security.trustedproxies` or `debug.trustedproxies`, and have the
  proxy append `X-Forwarded-For`. The allowlist then judges the client, not the proxy. Trust only
  a hop that itself appends the address it observed. The Istio inbound sidecar appends nothing,
  so do not list `127.0.0.6`: under Istio REDIRECT on IPv4, reach `/_sys/job` from inside the pod
  (below), and the debug endpoints with the bearer token.
- For the debug endpoints, use `debug.bearertoken` and set `debug.allowedips: []` in YAML; with
  both set, a request must pass both.
- From the host or pod (`kubectl exec`, `kubectl port-forward`), call `127.0.0.1` directly and send
  none of the six headers.

`scheduler.security.cidrallowlist` takes CIDRs only (`127.0.0.1/32`, `::1/128`): a list of bare
IPs fails startup with `no valid CIDR entries`, and bare entries in a mixed list are dropped with a
WARN. An entry with host bits fails startup (next entry). See [migrations.md](migrations.md)
`[C75.18]`, `[C75.19]`.

### Startup fails: `has host bits set, which silently widens the allowed range`

```text
'127.0.0.1/8' has host bits set, which silently widens the allowed range to 127.0.0.0/8
```

**Cause:** an entry in `scheduler.security.cidrallowlist`, `scheduler.security.trustedproxies` or
`debug.trustedproxies` whose address is not its prefix's network address. Go reads it as the whole
network, so `127.0.0.1/8` (the form `ip addr` prints for loopback) allowlisted or trusted all of
`127.0.0.0/8`, a mesh sidecar's `127.0.0.6` included. It fails whatever the other entries are, and
whether or not the scheduler module or `debug.enabled` is in use.

**Fix:** write what you meant: the single host with a full-length prefix (`127.0.0.1/32`,
`::1/128`), or the network address (`127.0.0.0/8`). For a loopback range prefer the host; the
whole range re-admits the sidecar ([ADR-187](adr_187_loopback_grant_requires_no_relay_marker.md),
`[C75.20]`).

## Cache Issues

```bash
# "cache not configured" errors
# → Set cache.enabled: true AND cache.redis.host in config
# → OR verify multi-tenant cache config in multitenant.tenants.<tenant_id>.cache

# Connection failures
# → Check Redis server running: redis-cli ping
# → Verify cache.redis.port matches Redis instance (default: 6379)
# → Check firewall rules if Redis on different host

# Multi-tenant cache issues
# → Use deps.Cache(ctx) (function-based, resolves tenant from context)
# → Ensure tenant context set: multitenant.SetTenant(ctx, tenantID)

# Cache timeout errors
# → Increase operation timeout: ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
# → Check network latency if Redis on different host
# → Verify pool size adequate: cache.redis.poolsize >= NumCPU * 2

# CacheManager eviction issues
# → Increase maxsize if seeing unexpected evictions: cache.manager.maxsize
# → Increase idlettl if caches closing too quickly: cache.manager.idlettl
# → Monitor stats: cacheManager.Stats() — check Evictions/IdleCleanups counters
```

## Observability Issues

```bash
# "cannot use OTLP logs with pretty=true"
# → Set log.pretty: false when observability.logs.enabled: true
# → Or omit log.pretty entirely and rely on log.output.format: auto (default)
#   which picks JSON automatically when OTLP logs are active.

# Local logs are not colored as expected
# → Default is log.output.format: auto, which colors stdout only when it's a TTY
#   AND OTLP logs aren't active. Force colors via log.output.format: console
#   (incompatible with observability.logs.enabled: true).

# Spans not appearing in collector
# → Check observability.enabled: true
# → Wait for batch timeout (500ms dev, 5s prod)
# → Or set trace.endpoint: stdout

# Missing trace_id in logs
# → Use logger.WithContext(ctx).Info()
# → Verify provider initialized before logger enhancement

# Noisy [OBSERVABILITY] debug logs
# → Unset GOBRICKS_DEBUG environment variable

# Startup fails: "observability configuration is invalid: <cause>"
# → Fix the key the cause names (e.g. "trace: ... must not be negative");
#   see wiki/observability.md#export-timeouts and ADR-182
# → "<signal>: observability: invalid endpoint format for protocol": a gRPC
#   endpoint with an http://, https:// or grpc:// scheme (use host:port), or
#   an HTTP endpoint without http:// or https://

# WARN "Observability export attempt timeout exceeds the export timeout"
# → The service runs; see wiki/observability.md#export-timeouts
```

### gRPC error: "frame header looked like an HTTP/1.1 header" (New Relic)

```text
ERROR: rpc error: code = Unavailable desc = connection error: desc = "error reading server preface:
       http2: failed reading the frame payload: http2: frame too large, note that the frame header
       looked like an HTTP/1.1 header"
```

**Root cause:** gRPC client connecting to HTTP endpoint (port mismatch).

**Solutions:**

1. Using port 4318 with `protocol: grpc` → WRONG (4318 is HTTP port). Change endpoint to `otlp.nr-data.net:4317` (gRPC port).
2. Missing TLS configuration → Check `insecure: false` (New Relic requires TLS).

An `http://`, `https://` or `grpc://` prefix on a gRPC endpoint no longer reaches this error: startup fails first (see "Startup fails" above).

**Correct New Relic gRPC config:**

```yaml
observability:
  trace:
    endpoint: otlp.nr-data.net:4317  # NO https://, port 4317 for gRPC
    protocol: grpc
    insecure: false  # TLS required
    compression: gzip
    headers:
      api-key: ${NEW_RELIC_API_KEY}  # rendered before startup — see observability_headers_auth.md
```

**HTTP endpoint format:**

- HTTP requires `https://` or `http://` scheme: `https://otlp.nr-data.net:4318/v1/traces`
- gRPC requires NO scheme, just `host:port`: `otlp.nr-data.net:4317`

## CI/CD Issues

```bash
# Windows-specific path failures
# → Check for /tmp vs D:\temp in test assertions
# → See: migration/multi_tenant_test.go, tools/migration/internal/commands/migrate_test.go for Windows path-handling patterns

# Coverage below 80%
# → Run: make test-coverage
# → Check SonarCloud quality gate requirements

# CodeQL job "Analyze (javascript-typescript)" fails: exit 32,
# "CodeQL detected code written in JavaScript/TypeScript but could not process any of it"
# → The only .js files in this repo are Claude Code workflow scripts
#   (.claude/workflows/*.js) in the Workflow-tool dialect — NOT valid
#   standalone JavaScript (top-level return) and never will be.
#   See .claude/workflows/README.md for the June 2026 incident record.
# → Fix lives in TWO places:
#   1. GitHub settings: CodeQL default setup analyzes an explicit language
#      list ["actions","go"] (set 2026-07-20). Inspect (read-only):
#      gh api repos/gaborage/go-bricks/code-scanning/default-setup
#   2. In-repo: .gitattributes marks the scripts linguist-detectable=false,
#      intended to keep language detection from re-classifying the repo as
#      containing JavaScript after a default-setup reset.
# → Do NOT re-add javascript-typescript as a remedy for THIS failure, and do
#   NOT edit the workflow scripts' syntax to appease the scanner. Re-enabling
#   it is only sensible once real, parseable JS/TS actually enters the repo
#   — see .claude/workflows/README.md for that case.

# Repo language bar / Languages API still shows "JavaScript"
# → Expected for a while after the .gitattributes change lands; GitHub
#   recomputes language stats asynchronously, so it may take one or more
#   pushes to the default branch to clear.
#   Check: gh api repos/gaborage/go-bricks/languages   # JavaScript key drops out
```

### Windows: `exception dispatched below goroutine stack bottom`

`framework-test (windows-latest)` dies in the Go runtime, with no test name in the log:

```text
fatal error: exception dispatched below goroutine stack bottom
runtime.sigtrampgo(...)  runtime/signal_windows.go:141
fatal error: unsafe.Slice: len out of range
panic during panic
```

This is a Go runtime defect, [golang/go#81238](https://github.com/golang/go/issues/81238),
not a property of the code or of one build. When a goroutine takes a hardware fault
(a nil-pointer dereference) on Windows, the OS writes an exception frame onto that
goroutine's stack. On Intel hosts with AMX enabled the frame is about 11.7 KiB and the
runtime reserves 4 KiB, so the write lands below the stack. GitHub's Windows pool mixes
CPUs: the same commit passes or fails depending on the host the job gets, and a re-run
clears it only when it lands on another kind of host. The second fatal comes from
printing the first traceback ([golang/go#83101](https://github.com/golang/go/issues/83101)),
which is why no test name appears.

Go 1.27.5 added the check that raises this error. Go 1.27.4 lacks it and corrupts memory
silently in the same situation, so downgrading to 1.27.4 hides the crash without fixing it.

Services are exposed too: a service on an affected Windows host that recovers a
nil-pointer fault, including through the framework's own panic recovery, can crash the
whole process. `recover()` cannot catch this runtime error.

In this repository, a test or table case that recovers a real hardware fault calls
`testutil.SkipOnWindowsHardwareFault(t)` (`internal/testutil`), which skips it on Windows
only. Where the fault is incidental, fix the fixture instead (a closable `*sql.Rows`, an
x509 error that carries its certificate). Remove the helper with the Go bump whose
toolchain contains the fix (the 1.27 backport is tracked in
[golang/go#82978](https://github.com/golang/go/issues/82978)).

To find every test that takes a hardware fault, run the suite on any Unix host against a
runtime that reports each one. Copy `src/runtime/signal_unix.go` from the resolved GOROOT
(`cd "$(go env GOROOT)" && pwd -P`), add a `print("GBFAULT ...")` (with the `callers`
stack) at the top of `sigpanic`, and map the original's resolved path to the copy in an
overlay file. Then run `go test -overlay ov.json -vet=off -count=1 -v ./...` and grep the
output for `GBFAULT`. Use `-v`: without it, `go test` drops a passing package's stderr.
The guarded tests still fault off Windows, so a run with no `GBFAULT` line means the
overlay did not apply.

## Multi-Tenant Issues

```bash
# "tenant ID not found in context"
# → Use deps.DB(ctx) (function-based, resolves tenant from context)
# → Ensure tenant resolver configured in multitenant.resolver

# Messaging registry initialization errors
# → Fatal Init error: "messaging declarations were registered ... but
#   messaging is not configured; no static tenant sets messaging.url under
#   messaging.tenancy: per-tenant; set multitenant.tenants.<id>.messaging.url"
# → Set multitenant.tenants.<id>.messaging.url for each tenant (ADR-128)
# → Under messaging.tenancy: shared the text ends "set messaging.broker.url
#   (or env MESSAGING_BROKER_URL)": set the control-plane broker instead
# → See ADR-014 for the MessagingDeclarer pattern details
```

## Messaging Issues

```bash
# "duplicate consumer declaration detected"
# → Review module's DeclareMessaging() for loops or conditional duplicates
# → Each queue+consumer+event_type must be registered exactly once

# "duplicate module 'X' detected"
# → Ensure app.RegisterModule() called exactly once per module in main.go
# → MUST use log.Fatal(err) to handle module registration errors

# "attempt to replay different declarations for key"
# → Declaration hash mismatch indicates configuration drift
# → Review DeclareMessaging() for conditional logic or environment-specific declarations

# Handler panics crashing service (v0.16+: auto-recovered)
# → Panics are now automatically recovered with stack trace logging
# → Messages nacked without requeue (same as errors)
# → Check ERROR logs for "Panic recovered in message handler" with stack traces
# → Service continues processing other messages (no downtime)
```

**Diagnostic commands:**

```bash
grep "Starting message consumers" logs/app.log
grep "Multiple consumers registered for same queue" logs/app.log
grep "Panic recovered in message handler" logs/app.log
```

### Decode errors read differently on a Go 1.27 build

`encoding/json` is backed by the v2 decoder from Go 1.27. It keeps v1 *acceptance*
semantics — duplicate object keys are still accepted (a struct destination merges
the two objects field by field, a map destination keeps the last value), invalid
UTF-8 is still replaced with U+FFFD, so a body that decoded before still decodes.
`encoding/json/v2` rejects duplicate names unless a caller opts back in. What does change is the error detail
a rejected body produces, so never match on a decode error's string.

`json.UnmarshalTypeError.Field` is the case that matters here: it carries the
offending **input** map key for a map destination (`limits.<key>`), and the inner
key alone for a field with its own `UnmarshalJSON`, where Go 1.26 reported the
destination field. That is why the framework's decode summary drops the field
path entirely for a payload type from which a map, an interface (including
`any`), or a `json.Unmarshaler` or `encoding.TextUnmarshaler` is reachable —
`time.Time` included — and reports only the wanted type and byte offset:

```text
messaging: decode failed for event "LimitsUpdated": json: type mismatch (want int, offset 47)
```

Which toolchain applies is **yours**, not the framework's: a service built on Go
1.26 keeps the 1.26 error text even against a GoBricks release built and tested
on 1.27.

## Outbox Issues

```bash
# "outbox not configured" or deps.Outbox is nil
# → Register outbox module BEFORE your application modules (its Init wires
#   OutboxPublisher into deps.Outbox; downstream modules see nil if it runs later)
# → Set outbox.enabled: true in config

# Events stuck in "pending" status
# → Check scheduler is running: GET /_sys/job (should list outbox-relay)
# → Check messaging is connected: verify messaging.broker.url
# → Manual trigger: POST /_sys/job/outbox-relay

# Duplicate events received by consumers
# → Expected behavior (at-least-once delivery)
# → Use x-outbox-event-id header for idempotency in consumer handlers

# Table creation fails
# → Set outbox.autocreatetable: false and create table manually
# → DDL provided in outbox/store_postgres.go and outbox/store_oracle.go
```

## Module Registration Issues

```bash
# "module X failed to initialize"
# → Check Init() error logs for specific dependency failures
# → Verify all required config keys present (Config.InjectInto validation)
# → Ensure database/messaging configured if module requires them

# Handler registration panics
# → Verify HandlerRegistry passed to RegisterRoutes()
# → Ensure request struct has proper validation tags

# "duplicate route registration (N conflict(s))"
# → The server recorded a duplicate method+path and kept the FIRST handler
# → Start (app startup, earlier) fails with *server.DuplicateRouteError
#   (errors.Is(err, server.ErrDuplicateRoute)), naming both registrants
# → Templates differing only in a param/wildcard name (/users/:id, /users/:uid)
#   are duplicates too — see wiki/startup_defaults.md#duplicate-route-detection

# "route registration refused (N conflict(s))" + "reserved engine method"
# → A module registered echo_route_not_found or echo_route_any (ADR-155)
# → echo_route_not_found: delete it; per-module custom 404 handlers are
#   unsupported, with no replacement
# → echo_route_any: register each HTTP method it served instead (C73.12)

# "route registration refused (N conflict(s))" + "inside a tenant-owned route family"
# → A route, or a group carrying middleware, sits at or below a server.TenantOwnedGroup
#   prefix without coming through the family (ADR-164), even from the family's own module
# → Register it through the family's registrar, or move the route or group off the
#   prefix (ancestor groups, ModuleGroup and RootGroup are fine)

# "route registration refused (N conflict(s))" + "under a framework route root"
# → Under a path-reading resolver (path, or composite with path), a route, a group
#   carrying middleware or a TenantOwnedGroup family sits at or below <server.path.base>/_sys or an enabled
#   debug.pathprefix, and its handler package is not scheduler or app (ADR-168)
# → Move the route, group or family outside both roots; only the scheduler's job API and the
#   App's debug group register there

# "server: debug.pathprefix ... is at or above server.path.base ..."
# → Under a path-reading resolver, an enabled debug.pathprefix of "", "/" or one at or
#   above server.path.base would reserve every module route (ADR-168)
# → Set debug.pathprefix to a non-root path below the engine root that neither equals nor
#   covers a non-empty server.path.base (/_debug over /api)

# "tenant-owned route family with global middleware: ..."
# → The binary installs global middleware AND builds a server.TenantOwnedGroup family
#   (errors.Is(err, server.ErrTenantFamilyWithGlobalMiddleware)). Global middleware would
#   run before the family resolves its tenant
# → Attach each gate per group instead: the family's Authenticate (before the tenant)
#   or Use (after it), and every other group that needs it

# "server: registration after Start: route GET /x" (or "Group /x", "Use /x", "RegisterGlobalMiddleware")
# → Panic: a route, Group, Use or installing RegisterGlobalMiddleware ran after Start, served
#   or not (a setup error or a Shutdown before Start counts), through any registrar, retained
#   or fresh (errors.Is(err, server.ErrRegistrationAfterStart), ADR-179). Nothing was added
# → Register it before Start: in Module.RegisterRoutes, or before your own Start call

# "server: registration after Start: route registration refused (N conflict(s))"
# → Panic: a late registration that would also have been a conflict (duplicate, reserved
#   method, tenant-owned trespass, framework root); it matches both
#   server.ErrRegistrationAfterStart and server.ErrDuplicateRoute, and is not recorded in
#   RouteConflicts()
# → Register it before Start AND clear the conflict, or Start refuses it there instead:
#   duplicate → keep one registration of that method and path; echo_route_not_found →
#   delete it; echo_route_any → register each HTTP method it served instead; tenant-owned
#   trespass → register through the family's registrar, or off its prefix; framework root →
#   move the route off the framework's prefix

# "server: tenant-owned group registration failed for ...: build tenant-owned families in RegisterRoutes, before Start"
# → Panic: server.TenantOwnedGroup was called after Start (any Start call, even one
#   that returned an error)
# → Build it in Module.RegisterRoutes, or before calling Start on a server-only setup

# "server: registration after Start: RegisterGlobalMiddleware: tenant-owned route family with global middleware (...)"
# → Panic: RegisterGlobalMiddleware was called after Start beside a server.TenantOwnedGroup
#   family (errors.Is(err, server.ErrTenantFamilyWithGlobalMiddleware) and
#   server.ErrRegistrationAfterStart)
# → Register global middleware before Start, or attach the gate per group
```
