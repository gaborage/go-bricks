# Startup Timeout Defaults

GoBricks applies component-specific startup timeouts for graceful initialization, with a documented fallback hierarchy that lets you override per-component or set a single global cap.

## Startup Timeout Defaults

GoBricks applies component-specific startup timeouts for graceful initialization:

| Setting | Default | Purpose |
| --------- | --------- | --------- |
| `app.startup.timeout` | 10s | Overall startup timeout (also serves as fallback for unset components) |
| `app.startup.database` | 10s | Database connection establishment |
| `app.startup.messaging` | 10s | AMQP broker connection |
| `app.startup.cache` | 5s | Redis connection |
| `app.startup.observability` | 15s | OTLP endpoint connection (higher for TLS handshake) |

**Fallback Hierarchy:**

1. Explicit component value (e.g., `app.startup.database: 15s`) → preserved
2. Global timeout (if set): `app.startup.timeout: 30s` → applied to all unset components
3. Per-component default (shown in table) → used when neither is set

**Example - Global fallback:**

```yaml
app:
  startup:
    timeout: 30s  # All components inherit 30s (database, messaging, cache, observability)
```

**Override defaults** in `config.yaml`:

```yaml
app:
  startup:
    timeout: 30s          # Longer overall timeout
    database: 15s         # More time for slow databases
    observability: 30s    # More time for remote OTLP endpoints
```

## Server Request Body Limit

`server.bodylimit` (int64 bytes; env `SERVER_BODYLIMIT`) caps the accepted HTTP request body size, rejecting an over-cap request with `413 Request Entity Too Large` and error code `BODY_TOO_LARGE` (no details in production). A request with a known `Content-Length` above the cap is rejected up front, before the handler runs; a chunked / unknown-length body is bounded by a limited reader instead, so the 413 surfaces when the read crosses the cap while the handler consumes the body. Both answer the same code on typed routes and on raw `server.Handler` routes that return their read error; JOSE routes answer an unknown-length overflow with `JOSE_BODY_TOO_LARGE` instead ([jose.md](jose.md)), and raw-response routes answer it in their flat shape (ADR-152):

| Setting | Default | Purpose |
| --- | --- | --- |
| `server.bodylimit` | 10 MB (10485760 bytes) | Maximum accepted HTTP request body size |

The default is applied by config normalization: an unset (zero) value becomes 10 MB during `config.Validate`, and a negative value is rejected there rather than quietly reverting to the default.

Raise it for endpoints that accept large uploads or bulk imports, or lower it to tighten the boundary:

```yaml
server:
  bodylimit: 26214400   # 25 MB — allow larger uploads
```

## Server TLS Listener

`server.tls.*` enables HTTPS on the application listener (ADR-042); the probe listener stays plain HTTP (see [Internal Probe Listener](#internal-probe-listener)). The default posture is **disabled** — every field defaults to its zero value, which leaves the listener plaintext, byte-for-byte unchanged from prior behavior:

| Setting | Default | Purpose |
| --------- | --------- | --------- |
| `server.tls.enabled` | `false` | Enable the HTTPS listener |
| `server.tls.certfile` / `server.tls.certvalue` | `""` | Server certificate: file path or base64-encoded PEM (exactly one) |
| `server.tls.keyfile` / `server.tls.keyvalue` | `""` | Server private key: file path or base64-encoded PEM (exactly one) |
| `server.tls.minversion` | `""` (resolves to a TLS 1.2 floor) | TLS floor; `""` and `"1.2"` are equivalent, `"1.3"` opts up |
| `server.tls.clientauth` | `""` (off) | Client-certificate verification: `verify` (if given) or `require-verify` (mandatory), ADR-130 |
| `server.tls.clientcafile` / `server.tls.clientcavalue` | `""` | Client-CA bundle: file path or base64-encoded PEM (exactly one, required by a verifying `clientauth`) |

Bad or unreadable material fails `Start()` fast — it never silently falls back to plaintext. Staging cert/key material ahead of a flip (`server.tls.enabled: false` with material already set) is fail-open but not silent: startup emits one WARN naming `server.tls.enabled`; staged `clientauth`/client-CA keys count as material. With TLS enabled, `clientauth` values other than `""`, `verify` and `require-verify` (including Go's unverified `request`/`require`), a verifying `clientauth` without exactly one client-CA source, a client CA without a `clientauth`, and an unreadable, empty or corrupt bundle all fail startup; so does a leaf-validation hook (`app.Options.ServerOptions`) under an empty `clientauth`, while a hook with TLS disabled only WARNs. See [server_tls.md](server_tls.md) for the full config reference and deployment guidance (ALB-terminated partner mTLS vs. app-terminated mTLS).

## ALB Forwarded-Client-Cert Identity Middleware

`server.forwardedclientcert.*` (ADR-043) parses ALB verify-mode `X-Amzn-Mtls-Clientcert-*` identity headers. The default posture is **disabled** — the middleware is not wired into the request path at all:

| Setting | Default | Purpose |
| --- | --- | --- |
| `server.forwardedclientcert.enabled` | `false` | Wire the middleware; parse and expose the identity |
| `server.forwardedclientcert.require` | `false` | Reject (401) requests missing both `-Subject` and `-Serial-Number` (a malformed `-Leaf` alone never rejects); requires `enabled: true` |

On the application listener, health/ready probes — or, with `server.probes.port` set, their reserved `<base><path>` — always skip this middleware regardless of `require`; the probe listener does not install it at all. See [forwarded_client_cert.md](forwarded_client_cert.md) for the config reference, the trust model (including the AWS doc-silence finding on header spoofing), and an authorization recipe.

## Messaging Pre-Warm Readiness Wait

In single-tenant mode, startup pre-warms the messaging publisher and then waits for it to report `IsReady()`, bounded by `messaging.reconnect.readytimeout` (default 5s — the same key and budget as the per-publish readiness pre-flight; see [context_deadlines.md](context_deadlines.md)). A publisher that isn't ready in time logs a WARN and startup continues — the wait never fails startup; the publish-time pre-flight still absorbs a slow first publish. The wait (`App.awaitPublisherReady`, `app/prewarm.go`) is context-aware and reports a distinct cancellation outcome when its `ctx` is canceled, rather than mislabeling it as a readiness timeout — but that path only fires for callers that pass a cancelable context. Pre-warm runs on `prepareRuntime`'s own `ctx` parameter, not a context it creates itself; on the framework's own boot path, `Run()` seeds `prepareRuntime` with `context.Background()` (never canceled) and installs the OS signal handler only after `prepareRuntime` returns (`waitForShutdownOrServerError`), so a shutdown signal received during pre-warm does **not** abort the wait — it runs to ready-or-`readytimeout` regardless.

**Consumer-side readiness is opt-in and off by default.** The messaging `/ready` probe reads the publisher's `IsReady()` and nothing else unless `messaging.consumers.critical: true` is set, which makes the kind critical and folds in a consumer that has given up re-subscribing (five consecutive failed attempts — the threshold that escalates the log to WARN). Pre-warm is unaffected either way: it waits on the publisher, and the key governs the probe, not the boot window. Gate `livenessProbe` on `/health` before turning it on, or a long broker outage restarts the pod instead of only draining it. `cache.critical` is the same shape for the cache probe — see [cache.md](cache.md#readiness). Details: [messaging.md](messaging.md#failing-readiness-when-a-consumer-gives-up-messagingconsumerscritical), [ADR-114](adr_114_critical_consumer_readiness.md).

**Waiting for an exchange another service owns is opt-in and off by default.** `messaging.declare.externalwait` (duration, default `0`, env `MESSAGING_DECLARE_EXTERNALWAIT`) bounds an in-process wait for an external exchange that does not exist yet, so a consumer can deploy before its owner. On a 404 the control-plane startup declare pass — single-tenant, or multi-tenant under `messaging.tenancy: shared` — is re-run with backoff (first gap `min(1s, externalwait/4)`, doubling to a 5s ceiling) until it succeeds or the wait elapses, then startup aborts with the broker's own 404 naming the exchange. `0` aborts at once, which is the pre-key behavior. The wait only delays an abort that would otherwise happen, so a publisher-only service is never held, only a 404 is retried, and per-tenant lazy passes never wait. **Size a `startupProbe` from more than this number:** the key bounds when the last attempt *starts*, so the worst-case boot window is the first attempt, plus `externalwait`, plus one final attempt that runs to its own infrastructure-setup timeout. Details: [messaging.md](messaging.md#startup-wait), [ADR-119](adr_119_external_exchange_passive_verification.md).

**Operator guidance:** because neither the application listener nor the probe listener starts until pre-warm completes, raising `messaging.reconnect.readytimeout` directly stretches the pre-listen boot window whenever the broker is unreachable. `messaging.declare.externalwait` adds its own budget on top, but under the opposite condition — a REACHABLE broker that answers 404 for a missing external exchange; an unreachable broker is not a 404, so that failure still aborts at once. Size Kubernetes `startupProbe`/`livenessProbe` initial-delay and failure-threshold settings (or any other external "is it up yet" check) to comfortably exceed the whole pre-listen budget, not just the steady-state startup time: `readytimeout` when the broker is unreachable, and — when `externalwait` is set — the first declare attempt plus `externalwait` plus one final attempt that runs to its own infrastructure-setup timeout. The two are alternatives, not addends: a given boot hits one condition or the other. A single-tenant cache adds its own term: with Redis unreachable, the cache pre-warm redials after the failed pre-init, outside `app.startup.cache`, so budget one more Redis connect timeout (about 5s) on top ([ADR-127](adr_127_resource_plan_rule.md)).

## Startup Route Logging

Set `server.logroutes` (bool; env `SERVER_LOGROUTES`) to emit one `Info` line per registered HTTP route at startup:

```text
Route registered  module=events method=POST path=/v1/events listener=application
```

It is a **tri-state** flag: an explicit `server.logroutes` value always wins; when the key is absent it defaults to `app.env` being development (on in `dev`/`development`/`local`, off in `prod`/`staging` per ADR-022). So routes are visible at first `go run` while production stays silent — an N-route service pays **zero** extra boot lines in prod unless an operator opts in. Turn it on in production for a smoke-check with `server.logroutes: true`; silence a dev boot with `server.logroutes: false`.

Attribution is by **registration order** (`module.Name()`), covering both typed (`server.GET/POST`) and raw (`RouteRegistrar.Add`) routes — the log ignores `RouteDescriptor.ModuleName` and derives the module from the registration span. Routes registered before the module loop — the `health`/`ready` probes (one line per method, GET and HEAD) and debug / `_sys` — are attributed to `framework`.

Every line carries `listener`: `application`, or `probes` for the probes when `server.probes.port` is set, which then log their unprefixed paths (`path=/ready`) and no line for the application listener's `404` reservation at `<base><path>` ([ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md)). With `server.sys.port` set, the scheduler's job API and the debug endpoints log `listener=sys` and their sys-listener paths (`path=/_sys/job`), again with no line for the reservation ([ADR-188](adr_188_sys_loopback_listener.md)).

## Duplicate Route Detection

Startup fails when two registrations claim the same **method + full path**, compared the way echo's router identifies a route: templates that differ only in a parameter or wildcard name (`/users/:id` vs `/users/:uid`, `/files/*` vs `/files/*rest`) are the same route. Echo v5's router refuses a duplicate only when `AllowOverwritingRoute` is off; `echo.New()` turns it on, and go-bricks builds its engines with `echo.New()`, so `Add` overwrites the handler while keeping the route template — and a service built on `server.New` without `app` used to boot with the later registration serving and the first handler dead on arrival. The check now lives in the server, at its registration seam (`server.RouteRegistrar`): a duplicate is recorded and **not** added, so the first registration keeps the route, and `server.Start` refuses to serve while any conflict is recorded — no listener binds. It holds without `app`; `app` still fails earlier, at registration time, before the route table hook runs, when its server reports `RouteConflicts()` (the framework's does; an injected `ServerRunner` without that method is left to its own `Start`). It covers typed (`server.GET/POST`) and raw (`RouteRegistrar.Add`) routes, plus anything registered through nested `Group()`s.

**Coverage notes:**

- `health`/`ready` probes register directly on the HTTP engine (not through `RouteRegistrar`), but `server.New` admits their method+path pairs (and writes a descriptor per method in `server.DefaultRouteRegistry` — at the unprefixed path on the probe listener when `server.probes.port` is set, with none for the reservation) explicitly and first, so a module claiming `GET /health` (or the configured probe paths) is the refused duplicate: the probe keeps its handler, and startup fails like any other collision. Deleting the probe is no exit: serve custom readiness through `Server.RegisterReadyHandler`, move the probe with `server.path.health`/`server.path.ready`, or move the module route.
- `server.path.health` equal to `server.path.ready` is a duplicate too — nothing validates the pair, so readiness (`dispatchReady`) is the refused second registration and startup fails until the two paths differ.
- Param-name-differing route templates (e.g. `/users/:id` vs `/users/:uid`) are detected: admission keys a route by echo's node identity, so the conflict line names the duplicate's template and, where it differs, the first one's (`first: getUser (pkg) at /users/:id`). A static segment and a parameter (`/users/me` vs `/users/:id`) are distinct routes and do not conflict.
- An inline verb is its own route (echo v5.4.1): a `\:` directly after a parameter name ends the name when the name holds no `:` or `*` and the rest of the segment holds no `*` and no unescaped `:`, so `/v1/orders/:id\:cancel` matches only `<value>:cancel` and boots beside `/v1/orders/:id`, and `GET /v1/orders/42:cancel` reaches it with `id` = `42`. Two verbs on one parameter (`:id\:cancel`, `:id\:approve`) are distinct routes; verbs that differ only in the parameter name (`:id\:cancel`, `:uid\:cancel`) are one. Every other `\:` is a literal colon, or part of the name, as before. A percent-encoded colon is not a verb: `GET /v1/orders/42%3Acancel` reaches `/v1/orders/:id` with `id` = `42%3Acancel`, as on bare echo.
- Echo's sentinel methods are refused before any keying ([ADR-155](adr_155_reserved_engine_methods_refused.md)). A route registered with `echo_route_not_found` or `echo_route_any` (echo's `RouteNotFound`/`RouteAny`) through any registrar the framework built (`ModuleGroup()`, `RootGroup()`, or a registrar returned by their `Group` method) is recorded, never added or described, and fails startup the same way; `RegisterHandler` given a test-fake registrar has no admission step. Echo's own catch-alls, which a middleware-bearing group registers at `<prefix>` and `<prefix>/*`, never pass through the check, so the group's middleware still runs on unmatched sub-paths. Per-module custom 404 handlers are unsupported, and no replacement is provided.

**Error shape:** `server.Start`, and `app` at registration when its server reports `RouteConflicts()`, abort with one aggregate error naming every refused registration: both registrants for a duplicate, and the refused registrant alone (`RouteConflict.Duplicate`, with `First` and `FirstPath` empty) for a reserved method. A registrant is its `HandlerName` plus `Package`, the handler function's package ([ADR-168](adr_168_framework_route_roots_reserved.md)); the module name is not reported:

```text
duplicate route registration (1 conflict(s))
GET /v1/events — first: createEvent (github.com/example/events), duplicate: legacyCreateEvent (github.com/example/legacy)
```

Each conflict carries `Reason`: `server.RouteConflictReasonDuplicate`, or `server.RouteConflictReasonReservedMethod` for a sentinel method, whose line names the method, the template and the refused registrant. When any conflict is not a duplicate, the head reads `route registration refused`:

```text
route registration refused (1 conflict(s))
echo_route_not_found /partner/v2/* — reserved engine method, refused: notFound (github.com/example/partner)
```

The error is a `*server.DuplicateRouteError` whatever the reasons: `errors.As` recovers it and its `Conflicts` field lists every collision structurally, and `errors.Is(err, server.ErrDuplicateRoute)` matches the sentinel. Its `Unwrap() []error` still exposes the children — the head line (which matches the sentinel), then one error per conflict line.

There is no disable knob — a colliding route is always a startup-blocking bug, never a warning. Fix by removing or renaming the colliding route.

## Tenant-Owned Route Families

`server.TenantOwnedGroup` ([ADR-164](adr_164_tenant_owned_route_family.md)) mounts a route family that resolves its own tenant instead of passing the root tenant seat. Startup holds it to three refusals:

- **At the call site:** `TenantOwnedGroup` panics on a misuse its own registrar, prefix, policy and configuration already show; [ADR-164's boot refusals](adr_164_tenant_owned_route_family.md#boot-refusals) list each one.
- **Trespass:** any route, or any group carrying middleware (its own or inherited), at or below a family's prefix that did not come through the family is a `RouteConflictReasonTenantOwned` conflict, the owning module's plain registrar included. It travels in the same `*server.DuplicateRouteError` as [Duplicate Route Detection](#duplicate-route-detection). App startup refuses it before the route table hook, and `server.Start` refuses before binding.
- **Global middleware:** any installed global middleware beside a family fails startup with `server.ErrTenantFamilyWithGlobalMiddleware` ([global_middleware.md](global_middleware.md#fail-closed-startup)).

After `Start`, `TenantOwnedGroup` panics, and so does every other registration ([ADR-179](adr_179_registration_sealed_at_start.md), [below](#registration-after-start)): a trespass panics with an error matching `server.ErrDuplicateRoute` as well as `server.ErrRegistrationAfterStart`, and `RegisterGlobalMiddleware` beside a family also matches `server.ErrTenantFamilyWithGlobalMiddleware`.

## Framework Route Roots

Under a tenant resolver that may read the path (`multitenant.resolver.type: path`, or `composite` with `path` in `order`), `<server.path.base>/_sys` and, with `debug.enabled`, `debug.pathprefix` are reserved for framework routes ([ADR-168](adr_168_framework_route_roots_reserved.md)). Startup holds them to two refusals:

- **Consumer route under a root:** any route, any group carrying middleware, or any `TenantOwnedGroup` family (with or without routes), at or below a root whose handler package (for a group or family, its caller's) is not `scheduler` or `app` is a `RouteConflictReasonFrameworkRoot` conflict (`GET /api/_sys/mine — under a framework route root at /api/_sys, refused: <handler> (<pkg>)`), in the same `*server.DuplicateRouteError` as [Duplicate Route Detection](#duplicate-route-detection). The probes (`GET` and `HEAD` at the health and ready paths) are exempt, and a refused family's steps are not mounted. Move the route outside both roots (`/_sys/reports` to `/internal/reports`); only the scheduler's job API and the App's debug group may register there.
- **Debug prefix covering the module routes:** an enabled `debug.pathprefix` at the engine root (`""` or `/`) or at or above `server.path.base` fails startup before binding with `server: debug.pathprefix "/api" is at or above server.path.base "/api/v1": …`. Set it to a non-root path below the engine root that neither equals nor covers a non-empty `server.path.base` (`/_debug` over `/api`).

After `Start`, a consumer route, middleware-bearing group or family at or below a root panics at registration with an error matching `server.ErrDuplicateRoute` and `server.ErrRegistrationAfterStart`.

## System Endpoint Access Defaults

Both `/_sys` surfaces sit on the application listener, unless `server.sys.port` moves them to the [internal sys listener](#internal-sys-listener), and on either they judge the address `server.ClientIP` returns:

| Surface | Key | Default | Meaning |
| --- | --- | --- | --- |
| `/_sys/job` (scheduler) | `scheduler.security.cidrallowlist` | `[]` | localhost-only: exactly `127.0.0.1` and `::1`, not the rest of `127.0.0.0/8`; entries, when set, are CIDRs, and one with host bits (`127.0.0.1/8`) fails startup |
| debug endpoints | `debug.allowedips` | `["127.0.0.1", "::1"]` | bare addresses or CIDRs without host bits; composes with `debug.bearertoken` when both are set |

On both, a loopback grant requires no relay marker: a request granted on an address in `127.0.0.0/8` or `::1` that carries `Forwarded`, `X-Forwarded-For`, `X-Real-IP`, `X-Forwarded-Host`, `X-Forwarded-Proto` or `Via` is refused with the surface's 403, and no key turns that off ([ADR-187](adr_187_loopback_grant_requires_no_relay_marker.md)). Behind a same-host proxy that appends `X-Forwarded-For`, allowlist the real client range and list the proxy in the matching `trustedproxies` key. `scheduler.security.trustedproxies` and `debug.trustedproxies` also refuse an entry with host bits at startup ([migrations.md](migrations.md) `[C75.20]`); see [scheduler.md](scheduler.md#system-api-access) and [troubleshooting.md](troubleshooting.md#403-on-_sys-behind-a-proxy-or-sidecar).

## Registration After Start

`Server.Start` seals registration before anything else, whether or not it goes on to serve (a setup error, or a `Shutdown` before `Start`, count) ([ADR-179](adr_179_registration_sealed_at_start.md)). From then on a route (`Add`, `server.RegisterHandler` and the verb helpers), `Group` or `Use` (even with no middleware) on any registrar the server handed out, retained, fresh or inside a tenant-owned family, and a `RegisterGlobalMiddleware` that would install middleware, panic at the call site with an `error` matching `server.ErrRegistrationAfterStart` that names the call (`server: registration after Start: route GET /orders`, `... Group /admin`, `... Use /api`, `... RegisterGlobalMiddleware`), and change nothing: no route, descriptor, conflict, middleware or count. A late duplicate or reserved-method route panics too, instead of being recorded in `RouteConflicts()`. A registration racing `Start` lands whole before Start's duplicate and family checks or panics. `ModuleGroup()`, `RootGroup()`, `RegisterReadyHandler`, `RouteConflicts()` and an empty `RegisterGlobalMiddleware` stay callable. An `app`-built service registers everything before it starts.

## Route Table Hook

`app.Options.PostRegisterRoutes func([]server.RouteDescriptor) error` lets a service veto its own route table before traffic arrives — for example, reject a route outside the versioned prefix, or a raw route (nil `RequestType`) where only typed handlers are allowed. It runs once per `App.Run`, after every module's `RegisterRoutes`, the route log and the duplicate-route check above, and before either listener opens. A non-nil error aborts startup the same way a route conflict does, wrapped as `app.Options.PostRegisterRoutes rejected the route table: <err>`. A nil hook changes nothing.

The slice holds every route this `App` registered and, as long as `App`s start one at a time, no other `App`'s — so several `App`s built in one test binary each see their own:

- module routes, typed and raw — the scheduler's `/_sys/job*` included;
- debug `/_sys/*` endpoints;
- the `health`/`ready` probes, **one descriptor per method** (GET and HEAD, so four), with `Package` set to `github.com/gaborage/go-bricks/server` and nil `RequestType`/`ResponseType`. At `server.probes.port: 0` they are base-path-qualified with an empty `Listener`; with the port set they carry `Listener: server.ListenerProbes` (`"probes"`), the unprefixed path and a `HandlerID` carrying the `probes:` prefix (`probes:GET:/ready`), so it stays unique across listeners — a `RootGroup` route at the same unprefixed path keeps `GET:/ready` — and the application listener's `404` reservation at `<base><path>` has no descriptor ([ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md)). With an injected `app.Options.Server`, the slice carries no probe descriptors.

`ModuleName` on this slice is the registering module's `Name()`, taken from the registration span, unless the route set its own with `server.WithModule`; routes the framework registers itself (probes, debug) carry an empty `ModuleName`. `Listener` is empty for every route but the probe listener's and, with `server.sys.port` set, the sys listener's: the scheduler's job API and the debug endpoints then carry `Listener: server.ListenerSys` (`"sys"`), their sys-listener path and a `HandlerID` with the `sys:` prefix (`sys:GET:/_sys/job`). The framework stamps `Listener` after every route option, so an option cannot claim or clear it. The descriptors in `server.DefaultRouteRegistry` are not changed.

## Internal Probe Listener

`server.probes.*` ([ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md)) serves `/health` and `/ready` on a second, plain-HTTP **probe listener**, so they are never reachable where module routes are. The default posture is **disabled**:

| Setting | Default | Purpose |
| --- | --- | --- |
| `server.probes.port` | `0` (off) | Probe port, `1..65535`; `0` keeps the probes on the application listener at `<base><path>` |
| `server.probes.host` | unset (takes `server.host`) | Probe listener bind host; `127.0.0.1` for a loopback-only prober such as a sidecar |

The env vars are `SERVER_PROBES_PORT` and `SERVER_PROBES_HOST`. A delivered-empty `server.probes.host` — `SERVER_PROBES_HOST=`, or YAML `host: ""`, a bare `host:`, or a whitespace- or comma-only value, in any letter case (`Host: ""`, [ADR-156](adr_156_delivered_empty_checks_match_every_spelling.md)) — fails configuration resolution instead of widening a loopback bind to `server.host`; remove the key to take the default. The probe port may equal `server.port` only when the two effective hosts are distinct specific addresses: equal hosts, or either one unspecified (`""`, `0.0.0.0`, `::`), fail startup naming `server.probes.port` — at config validation, and again in `Start` before either bind for a config assembled in Go. The same two checks refuse the port beside `server.tls.clientauth: require-verify`, naming both keys: the application-listener check below presents no client certificate, so `/ready` could never pass; `verify` is allowed ([server_tls.md](server_tls.md#d-the-probe-listener-stays-plain-http), ADR-130). With the port set, an injected `app.Options.Server` that does not implement the probe seam (`ProbeErrors()`, `ProbeBoundAddr()`) also fails startup.

**What moves.** The probe listener serves `server.path.health` and `server.path.ready` exactly, **without** `server.path.base` (`/api/v1/ready` becomes `/ready`), and nothing else. The application listener keeps `<base><path>` reserved for `GET` and `HEAD` and answers `404` there; there is no dual-serve mode. The probe listener runs recover, request ID, the access logger (probe paths skipped), Secure headers and the `server.timeout.middleware` deadline — no rate limiter or IP pre-guard, tenant resolution, forwarded client certificate, CORS, gzip, body limit, OTel or module global middleware, and no TLS ([server_tls.md](server_tls.md#d-the-probe-listener-stays-plain-http)). It reuses `server.timeout.read`, `.write`, `.idle` and `.middleware`. Both listeners bind in `Start`, after pre-warm, the probe listener first; on shutdown it stops last, within a 1s budget of its own, so `/ready` answers `503` instead of refusing connections across the application drain.

**`/ready` gates.** Before the registered handler runs, `/ready` answers `503` `{"status":"not ready"}` when:

| Gate | Probe listener | Application listener (`server.probes.port: 0`) |
| --- | --- | --- |
| Shutdown has begun | Yes | Yes |
| The application listener is not serving yet (`ReadyCh` still open) | Yes | No |
| The application-listener check fails | Yes, with WARN `Application listener unresponsive` | No |

The check is a `HEAD` of the reserved `<base><ready path>` on the application listener with a fixed 500ms timeout, dialing `127.0.0.1` or `::1` when `server.host` is unspecified, else `server.host`. Any answer below `500` passes — the reservation's `404`, or a limiter's `429`; a timeout, connection error or `5xx` fails. Under `server.tls` it speaks HTTPS pinned to the listener's own leaf. No WARN is logged when the failure comes from shutdown beginning mid-check or from the prober abandoning its request. The check runs before the judgment inside the same `server.timeout.middleware` deadline, so the two share that budget. Concurrent requests share one in-flight check, never a finished result; for the judgment and a `RegisterReadyHandler` override see [observability.md](observability.md#readiness-endpoint).

**`/health` means the process is alive; `/ready` also watches the application listener.** A wedged application listener fails `/ready`, so the instance leaves rotation, but `/health` keeps passing and nothing restarts it — alert on an instance that stays unready.

**Operator guidance:**

- **Retarget port and path.** Kubernetes probes get `port: <probes.port>` and the unprefixed path ([manifest](cache.md#wiring-kubernetes-probes)); an ALB target group gets a health-check port override instead of `traffic-port`, and the unprefixed path; GKE Ingress needs a `BackendConfig` `healthCheck` with the port and path; the AWS Load Balancer Controller needs the `healthcheck-port` and `healthcheck-path` annotations. Under `server.tls`, also switch the probe scheme or `HealthCheckProtocol` to HTTP. External monitors that probed the public URL lose `/ready`, by design.
- **HTTP against `/ready`, never TCP.** A TCP connect succeeds as soon as the probe listener binds and throughout the application drain, so it says nothing about the application listener. A deployment limited to TCP health checks keeps `server.probes.port: 0`.
- **Load-balancer cutover.** A target group health-checks one port for every target, so during a rolling deploy old targets (no probe port) and new ones (no probes on the traffic port) cannot both pass. Cut over with blue/green or weighted target groups, or relax the unhealthy threshold for the rollout window. Kubelet probes are per-pod and need no cutover. ECS bridge mode with dynamic host ports is unsupported, since the health-check port override is fixed; use `awsvpc` or a static host port.
- **Network posture is the deployment's.** The framework binds the probe port; it does not restrict who reaches it, and `server.probes.host` defaults to `server.host`, typically `0.0.0.0`. Expose the port in the container but not on the public Service or Ingress, and restrict it with a NetworkPolicy, security groups admitting only the load balancer's subnets, or a host firewall; `docker -P`, NodePort and `hostNetwork` publish it unless excluded. Under a mesh that rewrites probes, check that the rewritten probe targets the probe port.
- **Plain HTTP, and a body that discloses nothing.** The probe listener carries no TLS ([server_tls.md](server_tls.md#d-the-probe-listener-stays-plain-http)), so its traffic is unencrypted — but since ADR-120 Part 2 that traffic is the verdict alone: `/ready` answers `{"status":"ready"}` or `{"status":"not ready"}` and `/health` `{"status":"ok"}`. The service name, version, backend kinds and pool statistics the old body carried are off the wire entirely; that detail now lives behind the access-controlled debug endpoints ([ADR-049](adr_049_debug_endpoints_fail_closed.md)).

## Internal Sys Listener

`server.sys.*` ([ADR-188](adr_188_sys_loopback_listener.md)) serves both `/_sys` surfaces, the scheduler's job API and the debug endpoints, on a second, plain-HTTP **sys listener** bound to loopback, so they are never reachable where module routes are. The default posture is **disabled**:

| Setting | Default | Purpose |
| --- | --- | --- |
| `server.sys.port` | `0` (off) | Sys port, `1..65535`; `0` keeps both surfaces on the application listener |
| `server.sys.host` | `127.0.0.1` | Bind host; a loopback IP literal only |

The env vars are `SERVER_SYS_PORT` and `SERVER_SYS_HOST`. Startup fails, at config validation and again in `Start` before any bind for a Go-assembled config (the sys host and port are judged as the server was built with them, against `server.port` and `server.probes.port` as they read at `Start`), when:

- `server.sys.host` is not a loopback IP literal (`server.sys.host "0.0.0.0" is not a loopback IP address`; a refused value that is neither an IP literal nor a plain identifier is rendered as `<withheld: not a plain identifier, N bytes>`). `127.0.0.0/8` and `::1` are accepted, bracketed or not, and `::ffff:127.0.0.1` counts as `127.0.0.1`; `0.0.0.0`, `::` and every host name are refused, `localhost` included, because a name is resolved at bind time. A set host is judged even at port `0`. The default never falls back to `server.host`, and a delivered-empty value (`SERVER_SYS_HOST=`) resolves to `127.0.0.1`.
- `server.sys.port` equals `server.port` or a set `server.probes.port`, whatever the hosts (`server.sys.port <n> is also server.port`).
- `server.sys.port` is set and a server injected through `app.Options.Server` cannot serve the listener (`server.sys.port is set (<n>) but the configured server does not support the sys listener`).

**What moves.** One key moves both surfaces; there is no dual-serve mode. The sys listener serves them at their own paths **without** `server.path.base`: `<base>/_sys/job` becomes `/_sys/job`, and the debug endpoints stay under `debug.pathprefix`. The application listener keeps the path each route would have had reserved and answers its ordinary `404` there for every method no application route claims, with no `Allow` header. The controls on the routes stay: `scheduler.security.*`, `debug.allowedips`, `debug.trustedproxies`, `debug.bearertoken` and the relay-marker guard ([System Endpoint Access Defaults](#system-endpoint-access-defaults)) run on the sys listener as they do on the application listener.

The sys listener runs recover, request ID, the access logger (which records the socket peer, not a forwarding header), panic recovery, Secure headers, the `server.timeout.middleware` deadline and the body limit: no rate limiter or IP pre-guard, tenant resolution, forwarded client certificate, CORS, gzip, OTel HTTP instrumentation or module global middleware, and no TLS. A global middleware that authorized or observed `/_sys` on the application listener does not run there; check for one before setting the key.

**Lifecycle.** The sys listener binds after the probe listener and before the application listener, and logs `Starting sys listener...` with its address; a failed bind fails `Start`. `Shutdown` drains it beside the application listener within the caller's context, so it stops accepting when the application listener does; a request still in flight when that context ends is cut off with the WARN `Sys listener did not drain before the shutdown context ended; closing it`, which is not a shutdown error. A serve failure on it ends `App.Run`, as one on the probe listener does.

**Reaching it.** The listener isolates by address, not by caller: anything that can open a loopback socket in the pod or host reaches it, and nothing else does. Operate it from inside (`kubectl exec`, a sidecar container) or through `kubectl port-forward`. Under Istio's default inbound mode the mesh cannot reach a `127.0.0.1` bind; a mesh or `Sidecar` configured to deliver inbound traffic to localhost can, and the allowlists and the relay-marker guard are then what remains ([ADR-188](adr_188_sys_loopback_listener.md#limits)).

## Probe Endpoints and Rate Limiting

`/health` and `/ready` on the application listener are **not** exempt from the framework's rate limiters. Both limiters are installed engine-globally with echo's never-skip skipper, so probe requests consume limiter budget like any other route:

| Setting | Default | Applies to probes |
| --- | --- | --- |
| `app.rate.limit` | 100 rps per client IP | Yes — global limiter; a value `<= 0` disables it entirely |
| `app.rate.ippreguard.enabled` | `true` | Registers the per-IP pre-guard |
| `app.rate.ippreguard.threshold` | 2000 rps/IP | Yes — per-IP abuse ceiling |

No path is exempt from either limiter. With `server.probes.port` set, `/health` and `/ready` leave both by moving to the probe listener, which has none; on the application listener the reserved probe paths stay inside both, the `HEAD` the application-listener check sends included, and a `429` there still counts as a live listener ([ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md)).

Those per-IP budgets are only budgets because the client IP is derived through the trusted-proxy chain (`echo.ExtractIPFromXFFHeader` in `server.New`, plus `server.trustedproxies` for a proxy on a public address) — before [ADR-057](adr_057_trusted_proxy_ip_extraction.md) the key was the caller-written left-most `X-Forwarded-For` entry, which any client could rotate to get a fresh bucket per request.

Both limiters key **every** request by **client IP**, probe or tenant-resolved, whatever its tenant ([ADR-160](adr_160_rate_limit_keys_on_client_ip.md)). `app.rate.ippreguard.threshold` (`ipPreGuardEcho`) runs *before* tenant resolution and `app.rate.limit` (`rateLimitEcho`) *after* it, but neither reads the tenant, so each is one shared per-IP budget across all traffic from that address.

**Operational consequence.** A saturating client that shares a source IP with the prober — an L3/L4 NAT, or any hop that forwards without rewriting the client address — can push the probes themselves to `429` on either limiter, whatever that client's tenant. Before ADR-160 a tenant's own traffic drew on a separate tenant budget and spared the global limiter's probe bucket; it no longer does, so `server.probes.port` matters more. The two outcomes differ: a rejected `/ready` drops the instance from the load balancer's rotation, while a rejected `/health` fails one liveness probe; per the wiring documented under [Wiring Kubernetes probes](cache.md#wiring-kubernetes-probes), repeated `/health` failures — `failureThreshold` consecutive ones, not a single `429` — can restart the container, and a failing readiness probe never restarts anything. Mitigate by raising `app.rate.limit` / `app.rate.ippreguard.threshold` for that deployment, or by giving probe traffic a path to the instance that does not share a source IP with application traffic — structurally, [`server.probes.port`](#internal-probe-listener), which takes the probes out of both limiters.

**Shared addresses and trusted proxies.** Every client behind one NAT, partner gateway or load balancer shares one bucket of each limiter, so every tenant behind such an address shares one `app.rate.limit` budget. A correct `server.trustedproxies` is load-bearing for both: a missing entry for a proxy on a public address keys the whole fleet on the proxy's address, and an over-broad entry lets a caller pick its own key through `X-Forwarded-For` ([ADR-057](adr_057_trusted_proxy_ip_extraction.md)).

**Per-tenant budgets.** The framework installs no tenant-keyed limiter. `server.TenantRateLimit(rps)` keys on the context tenant with the global limiter's rate and burst derivation; attach it in the same `RouteRegistrar.Group` call as `auth.Middleware`, listed after authentication and after your tenant-authorization check:

```go
// authorizeTenant is application-supplied: it refuses a principal the resolved tenant does not admit.
r.Group("/orders", auth.Middleware(verifier), authorizeTenant, server.TenantRateLimit(20))
```

`auth.Middleware` verifies the credential, not the tenant, so without the tenant check a credentialed caller can drain any tenant it names. A request with no tenant passes through without charging any bucket. Its `X-RateLimit-*` headers overwrite the global limiter's, so a response's headers describe the innermost limiter that ran.

These are *koanf* defaults. A `*config.Config` assembled in Go rather than loaded through configuration leaves both at zero, and the global limiter is a pass-through at `<= 0` — such a deployment has no ceiling at all (see [ADR-049](adr_049_debug_endpoints_fail_closed.md)).
