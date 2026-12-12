# ADR-188: `/_sys` May Be Served on an Internal Loopback Listener

**Status:** Accepted
**Date:** 2026-12-12
**Issue:** #2517
**Breaking:** yes — `scheduler.Module.RegisterRoutes` is gone; the module registers its routes through a framework-only seam (decision 9). Nothing else changes at the default `server.sys.port: 0`.
**Amends:** [ADR-002](adr_002_base_path_and_health_routes.md) (on the sys listener `/_sys/job` is served without `server.path.base`), [ADR-187](adr_187_loopback_grant_requires_no_relay_marker.md) (the listener its Limits section planned)
**Related:** [ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md) (the internal-listener pattern) · [ADR-049](adr_049_debug_endpoints_fail_closed.md) (debug endpoints fail closed) · [ADR-036](adr_036_global_middleware.md) (module global middleware) · [ADR-168](adr_168_framework_route_roots_reserved.md) (framework route roots)

## Context

The `/_sys` surfaces are the scheduler's job API (`GET /_sys/job`, `POST /_sys/job/:jobId`) and
the debug endpoints (`debug.pathprefix`, default `/_sys`). Both are served on the application
listener, on the port module routes use, and each is protected by an IP allowlist; the scheduler
API has no credential at all.

[ADR-187](adr_187_loopback_grant_requires_no_relay_marker.md) narrowed the scheduler's
localhost-only default to exactly `127.0.0.1` and `::1` and made both surfaces refuse a loopback
grant whose request carries a relay marker. Its Limits section says what that leaves open: the
guard is a heuristic. A same-host relay that connects from `127.0.0.1` or `::1` and adds none of
the six headers (nginx `proxy_pass` defaults, HAProxy without `option forwardfor`, any TCP relay)
is a local caller to both controls, and so is a request through a proxy that lets its caller
strip those headers with a `Connection` header. While `/_sys` shares a port with module routes,
whatever can relay to that port from the same host can reach `/_sys` as a local caller.

[ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md) solved the same shape of
problem for the probes by moving them to their own listener.

## Decision

1. **Two keys, off by default.** `server.sys.port` (`SERVER_SYS_PORT`, default `0`) enables the
   sys listener when it is greater than zero. `server.sys.host` (`SERVER_SYS_HOST`, default
   `127.0.0.1`) is its bind host. The default is fixed: unlike `server.probes.host`, it never
   falls back to `server.host`.
2. **Loopback only.** The bind host must be a loopback IP literal: an address in `127.0.0.0/8`
   or `::1`, with or without brackets (`[::1]`); the IPv4-mapped `::ffff:127.0.0.1` counts as
   `127.0.0.1`. Everything else fails startup with `server.sys.host <value> is not a loopback IP
   address`: an unspecified address (`0.0.0.0`, `::`), a zoned address, and any host name. The
   refused value is echoed only when it is an IP literal or a plain identifier; anything else
   renders `<withheld: not a plain identifier, N bytes>`, so a connection string put under the
   wrong key is not printed (ADR-159's amendment).
   `localhost` is refused because a name is resolved at bind time and can resolve to anything. A
   set `server.sys.host` is judged even while the port is `0`, so a typo does not wait for the
   day the listener is enabled. Delivered empty (`SERVER_SYS_HOST=`, `host: ""`) it resolves to
   the default, which widens nothing.
3. **Its own port.** `server.sys.port` equal to `server.port`, or to a set `server.probes.port`,
   fails startup whatever the hosts are (`server.sys.port <n> is also server.port`, `… is also
   server.probes.port`). The rule is stricter than the probe listener's collision table on
   purpose: it is simpler and can be loosened later without a break.
4. **One key moves both surfaces, with no dual-serve.** With the listener enabled, the scheduler
   job API and the debug endpoints are served on it alone. The application listener answers 404
   at the paths they would have had.
5. **Paths.** On the sys listener a system route is served at its own path with no
   `server.path.base`: `/_sys/job` and `/_sys/job/:jobId`, and the debug endpoints under
   `debug.pathprefix` as before. The application listener reserves the path each route would
   have had there (`<base>/_sys/job`, `<debug.pathprefix>/info`, and so on) for every method no
   application route claims, and answers the engine's 404 with no `Allow` header. That
   application path stays the route's admission key, so enabling the listener never changes
   which module routes are legal.
6. **The controls on the routes stay.** `scheduler.security.cidrallowlist` and
   `trustedproxies`, `debug.allowedips`, `debug.trustedproxies`, `debug.bearertoken`, the
   fail-closed debug refusal (ADR-049) and the relay-marker guard (ADR-187) run on the sys
   listener exactly as on the application listener. The listener is a second boundary, not a
   replacement for them.
7. **Its own engine and a shorter chain.** The sys engine shares the application engine's error
   handler and validator. It reads the client address and the scheme from the connection: every
   peer is a loopback one, so a forwarding header there would let any local caller choose the
   address in the access log, or have a plain-HTTP answer carry `Strict-Transport-Security`.
   The allowlists are not affected, since each resolves the client itself with its own
   trusted-proxy list. Its middleware is the outermost recover, request
   ID, request enrichment, the access logger, panic recovery, the `Secure` headers,
   `server.timeout.middleware` and the body limit. It has no rate limiter, IP pre-guard, OTel
   HTTP instrumentation, CORS, tenant resolution, forwarded client certificate, gzip, timing or
   module global middleware (ADR-036). It is plain HTTP whatever `server.tls.*` says.
8. **Route table.** A system route's descriptor has `Listener: "sys"` (`server.ListenerSys`), its
   sys path, and `HandlerID` `sys:<METHOD>:<path>`; the framework stamps `Listener` after every
   route option, on sys and application registrars alike. `app.Options.PostRegisterRoutes`
   receives these descriptors and the startup route log (`server.logroutes`) prints
   `listener=sys` for them. The reservation on the application listener has no descriptor.
9. **Registration seams.** `*server.Server` exposes `SysRootGroup()` and `SysModuleGroup()`, the
   counterparts of `RootGroup()` and `ModuleGroup()`; both return nil while the listener is
   disabled. The debug endpoints use the first. A framework module reaches the second through an
   unexported app interface, `RegisterSystemRoutes`, which receives the sys module registrar
   when the listener is enabled and the ordinary module registrar otherwise. Its first parameter
   is a token type from the framework's `internal/` tree. Code outside the framework cannot name
   the type, so no method of an application module matches the seam by accident, and it cannot
   mint the token: the scheduler's method panics on one the framework did not mint, the zero
   value included. The scheduler module registers its routes there, so
   `scheduler.Module.RegisterRoutes` is gone and the module no longer implements
   `app.RouteRegisterer` (breaking, `C75.22`). The exported `app.ModuleRegistry.RegisterRoutes`
   has no sys listener to offer: with `server.sys.port` set it panics when a registered module
   has system routes, instead of leaving them on the registrar it was given. A tenant-owned
   family cannot be built on a sys registrar: `TenantOwnedGroup` panics there, since the sys
   engine has no tenant seat.
10. **An injected server must carry the seam.** With `server.sys.port` set, a server passed in
    `app.Options.Server` that does not implement the sys seam fails startup (`server.sys.port is
    set (<n>) but the configured server does not support the sys listener`), and so does one that
    implements it and returns no registrars (`… has no sys listener enabled`). The key is never
    silently ignored.

### Lifecycle

| Concern | Rule |
| --- | --- |
| Start-time refusals | Before any bind, `Start` applies the rule `config.Validate` applies, for a Go-assembled config that skipped it: a port outside 0..65535 and a set non-loopback host are refused even with the listener off, and an enabled listener that breaks decision 2 or 3 is refused. The host and port verdict is taken when the server is built, from the values its bind address is built from, so a config changed afterwards moves neither. The port the sys listener will bind is then compared with `server.port` and `server.probes.port` as they read at `Start`, since the application listener binds from the config at that moment. |
| Bind order | The probe listener, then the sys listener, then the application listener. |
| A side bind fails | `Start` returns the error; the side listeners already serving are closed and the application listener never binds. |
| The application start fails | Both side listeners are closed before `Start` returns, unless a `Shutdown` vetoed the start: that `Shutdown` owns them and drains them. |
| Registration after `Start` | Panics, as on every framework registrar. |
| Error fan-in | `App.serve()` has one sender per listener: `Start`, and a forwarder for each side listener's error channel. A sys serve failure ends `Run` as a probe one does; a clean stop sends nothing. |
| Shutdown | The sys listener drains beside the application listener, within the context `Shutdown` received, so both stop accepting at once and each has the caller's whole deadline. The probe listener stops last, on its detached one-second budget (ADR-120), so `/ready` answers 503 throughout. |
| Stop overrun | A sys request still in flight when the caller's context ends is cut off; the listener is closed with the WARN `Sys listener did not drain before the shutdown context ended; closing it`. The overrun is not a `Shutdown` error. |

## Limits

- **The listener isolates by address, not by caller.** Any process that can open a socket to
  loopback in the listener's network namespace reaches it: another container in the same pod, a
  sidecar, a same-host relay configured to forward to the sys port. The allowlists and the
  relay-marker guard stay on the routes for those; the scheduler API still has no credential.
- **Istio.** Since 1.10 the sidecar's default inbound mode (`PASSTHROUGH`) forwards to the pod
  address, so a `127.0.0.1` bind is not reachable from the mesh. A mesh or `Sidecar` that sends
  inbound traffic to localhost (`inboundTrafficPolicy.mode: LOCALHOST`,
  `PILOT_ENABLE_INBOUND_PASSTHROUGH=false`, or a `Sidecar` ingress `defaultEndpoint` of
  `127.0.0.1:<port>`) delivers to loopback again; there the listener is reachable for any port
  the sidecar forwards, and ADR-187's guard is what remains.
- **Plain HTTP.** The listener has no TLS and no client-certificate verification. On loopback
  the debug bearer token never crosses a network.
- **What no longer runs on `/_sys`.** The rate limiter, module global middleware, tenant
  resolution, the forwarded-client-certificate middleware and OTel HTTP instrumentation are
  application-chain middleware. A deployment that relied on one of them to guard or observe
  `/_sys` loses that on the sys listener; a global middleware that authorized `/_sys` is the
  case to check before enabling the key.
- **The 404 on the application listener is not uniform in every configuration.** A reserved
  path answers the engine's 404 for every unclaimed method. An unknown sibling path can answer
  differently where something else answers first: a middleware-bearing application group that
  covers the path, or a path-reading tenant resolver that refuses an unresolvable tenant with a
  400. A caller on the application port can then tell a reserved path from an unknown one. It
  still cannot reach the handler.
- **Two sys groups at one prefix share echo's group catch-all.** The debug endpoints and the
  scheduler API both mount at `/_sys` on the sys engine. Each matched route runs its own group's
  middleware; an unmatched path under the prefix runs the later group's middleware and answers
  404. The application engine behaves the same today with an empty base path.
- **The probe reservations are unchanged.** With `server.probes.port` set, a method other than
  `GET` or `HEAD` at a probe path on the application listener still answers 405 with an `Allow`
  header.

## Alternatives considered

- **One internal listener for probes and `/_sys`.** Rejected: probes are called from outside the
  pod (the kubelet, a load balancer), so the shared listener could not be loopback-only.
- **A non-loopback bind, as `server.probes.host` allows.** Rejected for now: the listener is
  plain HTTP and the scheduler API is unauthenticated, so off loopback the boundary would again
  be an address filter. Allowing it later is not a breaking change.
- **Dual-serve (both listeners answer `/_sys`).** Rejected: a surface reachable on both ports is
  the exposure the key exists to remove (ADR-120 made the same call).
- **A key per surface.** Rejected: more states to test for no deployment that needs one surface
  isolated and the other not.
- **Diverting `Group("/_sys")` on the module registrar.** Rejected: it would move any module's
  routes by path, silently.
- **Keeping `RegisterRoutes` on the scheduler module and passing the sys registrar through
  `app.RouteRegisterer`.** Rejected: every module's routes would have to choose a listener, and
  an exported seam would invite application modules onto a listener with no tenant seat and no
  global middleware.
- **An unexported interface with an ordinary method.** Rejected: Go matches an interface by
  method set from any package, so an application module that happened to have a
  `RegisterSystemRoutes(hr, r)` method would be called by the framework. The token parameter
  rules that out at compile time.
- **A fixed stop budget for the sys listener, as the probe listener has.** Rejected: its routes
  do real work, and one second would cut a debug request or a job trigger off during an
  otherwise clean drain.

## Consequences

- **Breaking (`C75.22`):** code that calls `scheduler.Module.RegisterRoutes` directly, or asserts
  the module to `app.RouteRegisterer`, no longer compiles or no longer matches, and the method
  that replaces it panics when called from outside the framework. A service that registers the
  module through `app.RegisterModule` is unaffected. A harness with its own
  `app.ModuleRegistry` calls `RegisterRoutes(registrar)` on it while `server.sys.port` is 0;
  with the key set that call panics (decision 9), and the harness registers through `App`.
- At the default `server.sys.port: 0` nothing else changes: both surfaces stay on the
  application listener at the paths they had.
- With the key set, `/_sys/job` moves from `<server.path.base>/_sys/job` on the application port
  to `/_sys/job` on the sys port. Tooling that calls it must change both the port and, where a
  base path is set, the path.
- The sys port is reached from inside the listener's network namespace: `kubectl exec`, a
  sidecar container, or `kubectl port-forward`, which connects inside the pod. None of them adds
  a relay marker, so ADR-187's guard does not refuse them.
- A relay or sidecar that forwards only the application port can no longer reach `/_sys`, marker
  or not. That closes the gap ADR-187's Limits left open for those deployments.

## References

- `config/server_section.go` (`CheckSysListener`, `EffectiveSysHost`, `validateServerSys`),
  `config/types.go` (`SysConfig`)
- `server/side_listener.go` (`sideListener`, `startSideListener`, `stopSideListener`),
  `server/server.go` (`SysRootGroup`, `SysModuleGroup`, `SysErrors`, `SysBoundAddr`,
  `Shutdown`), `server/middleware.go` (`setupSysMiddlewares`), `server/route_registrar.go`
  (`admitRoute`, `addAdmitted`), `server/descriptor.go` (`ListenerSys`)
- `app/interfaces.go` (`sysRunner`), `app/lifecycle.go` (`requireSysSeam`, `debugRegistrar`,
  `serve`), `app/module.go` (`systemRouteRegisterer`), `app/module_registry.go`
  (`registerRoutes`), `internal/sysroute` (`Token`)
- `scheduler/module.go` (`RegisterSystemRoutes`)
- Research: [docs/design/sys-loopback-guard-proxy-headers.md](../docs/design/sys-loopback-guard-proxy-headers.md)
- See [migrations.md](migrations.md) `[C75.22]`.
