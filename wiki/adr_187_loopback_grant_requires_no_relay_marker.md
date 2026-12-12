# ADR-187: A Loopback Grant Requires No Relay Marker

**Status:** Accepted
**Date:** 2026-12-11 (amended 2026-12-12, ADR-188)
**Amends:** [ADR-057](adr_057_trusted_proxy_ip_extraction.md) (a relay marker is counted against a loopback grant, not only ignored), [ADR-080](adr_080_client_ip_answers_only_from_observed_hops.md) (the address `server.ClientIP` answers is not the whole access decision for a loopback answer)
**Related:** [ADR-043](adr_043_forwarded_client_cert.md) (an IP is identification, not authorization) · [ADR-049](adr_049_debug_endpoints_fail_closed.md) (debug endpoints fail closed) · [ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md) (the internal-listener pattern the planned `/_sys` listener follows)

> **Amended (2026-12-12, by [ADR-188](adr_188_sys_loopback_listener.md)):** the loopback-bound
> `/_sys` listener this ADR's Limits section planned exists as `server.sys.*`. With
> `server.sys.port` set, both `/_sys` surfaces leave the application listener, so a relay that
> forwards only the application port no longer reaches them, marker or not. The decisions below
> are unchanged and still run on that listener.

## Context

Two `/_sys` access controls judge the address `server.ClientIP` returns: the scheduler's CIDR
middleware on `GET /_sys/job` and `POST /_sys/job/:jobId`, and the debug endpoints'
`debug.allowedips` check. Neither authenticates the caller, and the scheduler surface has no
other control.

With `scheduler.security.cidrallowlist` empty, which is the default, the scheduler middleware runs
in localhost-only mode. That mode admitted any address for which Go's `net.IP.IsLoopback()` is
true: all of `127.0.0.0/8` plus `::1`. A loopback peer is an observation about the TCP connection,
not an identity, and a same-host relay makes relayed traffic arrive from one:

- **Istio.** Since 1.10, with the default REDIRECT interception and the default PASSTHROUGH
  inbound policy, the sidecar connects to the app from `127.0.0.6` on IPv4. `IsLoopback()` accepts
  it, so the default treated every inbound mesh call and every gateway-routed request as a local
  caller, on an unauthenticated job-listing and job-trigger API.
- **Any reverse proxy on the same host or pod** (nginx, HAProxy, Caddy, Traefik, a Go
  `httputil.ReverseProxy`) connects from `127.0.0.1` or `::1` and is granted by both the
  localhost-only default and the shipped `debug.allowedips` default `["127.0.0.1", "::1"]`.

ADR-057 and ADR-080 settled which address the controls judge: forwarding headers from an untrusted
peer are ignored, and the answer is an identified untrusted hop or the observed peer. That is
correct for the address, and it is exactly why a relay on loopback wins: the relay is the peer.

Evidence for what each relay adds and from which address it connects is in
[docs/design/sys-loopback-guard-proxy-headers.md](../docs/design/sys-loopback-guard-proxy-headers.md).

## Decision

Vocabulary, as in `CONTEXT.md`: a **loopback peer** is a TCP peer address in `127.0.0.0/8` or
`::1`; a **local caller** is a process on the same host connecting directly, with no relay; a
**relay marker** is a header from the fixed list below; a **loopback grant** is an access decision
whose granted address is a loopback peer.

1. **The localhost-only default admits exactly `127.0.0.1` and `::1`.** An IPv4-mapped
   `::ffff:127.0.0.1` counts as `127.0.0.1`. The rest of `127.0.0.0/8` is a loopback peer but not
   a local caller under the default. An operator who writes `127.0.0.0/8` (or any other range) in
   `scheduler.security.cidrallowlist` keeps it as written.
2. **A loopback grant requires no relay marker.** When the address an allowlist grants is a
   loopback peer and the request carries any of `Forwarded`, `X-Forwarded-For`, `X-Real-IP`,
   `X-Forwarded-Host`, `X-Forwarded-Proto` or `Via`, the request is refused with the 403 body that
   surface already returns. Presence counts, an empty value included. This applies to both `/_sys`
   controls: the scheduler CIDR middleware, in localhost-only and allowlist modes alike, and the
   `debug.allowedips` check.
3. **The test keys on the granted address, not the raw peer.** A trusted loopback proxy (listed in
   `scheduler.security.trustedproxies` or `debug.trustedproxies`) whose `X-Forwarded-For` resolves
   to a non-loopback client is judged on that client and is untouched. A chain that ADR-080
   answers with the peer (an all-trusted chain, or a loopback entry such as `X-Forwarded-For:
   127.0.0.1`) is a loopback grant carrying a marker, so it is refused. A wide entry such as
   `0.0.0.0/0` is covered, because the test is on the granted address, not on which entry matched.
4. **Non-loopback grants are unchanged.** Markers are still ignored there, as before.
5. **A refusal logs one WARN, at most once a minute per surface:** message `Loopback grant
   refused: request carries a relay marker`, fields `surface` (`scheduler` or `debug`),
   `relay_marker` (the first marker found, by name from the fixed list, never its value) and
   `client_ip` (the granted address). The 403 body says nothing more than before.
6. **No key turns the guard off.** The supported ways to reach `/_sys` through a same-host proxy
   are: list the real client range in the allowlist and the proxy in the matching
   `trustedproxies` key, with the proxy appending `X-Forwarded-For`; or, for the debug endpoints,
   authenticate with `debug.bearertoken` and clear `debug.allowedips` (`[]`), since the two
   controls compose and a bearer token does not lift an IP refusal. Only a hop that itself
   appends the address it observed may be trusted. The Istio inbound sidecar appends nothing to
   `X-Forwarded-For`, so trusting `127.0.0.6` would let any mesh caller name an allowlisted
   address: under Istio REDIRECT on IPv4, `/_sys/job` has no supported relayed path, and is
   operated from inside the pod.
7. **A CIDR entry with host bits is refused at startup, never widened.** `net.ParseCIDR("127.0.0.1/8")` keeps
   only the network, so that entry was read as `127.0.0.0/8`, the form `ip addr` prints for
   loopback. In `scheduler.security.cidrallowlist` that undoes decision 1 in the very key an
   operator writes to restore a caller: it re-admits a sidecar's `127.0.0.6`, and an Istio TCP or
   opaque port adds no relay marker. In `scheduler.security.trustedproxies` or
   `debug.trustedproxies` it trusts all of `127.0.0.0/8`, the sidecar included, so a mesh
   caller's `X-Forwarded-For` naming an allowlisted non-loopback address is believed, and that
   grant is not a loopback grant, so decision 2 does not see it. `config.Validate` now fails on
   such an entry in any of these three keys, whatever its neighbors, with `'<entry>' has host bits
   set, which silently widens the allowed range to <network>` and the action `write the network
   address (<network>) or the single host with a full-length prefix (/32 or /128)`. An unparseable
   entry is still dropped with a WARN while at least one entry parses; a host-bits entry is not a
   typo but a range other than the one written. The check is startup-only: the runtime parsers
   keep their v0.74.0 behavior (see Limits), because startup validation is where configuration
   reaches these keys and a parser with no error return has no safe answer for a range other
   than the one written. `debug.allowedips` (at startup) and `server.trustedproxies` already
   refused host bits; these three keys were the lenient ones.

The guard lives in `internal/loopbackgrant`; nothing is exported from `server`.

**How this amends ADR-057 and ADR-080.** Their contract was "a forwarding header from an untrusted
peer is ignored". It becomes: a relay marker is never believed, only counted against. A
caller-written header still cannot grant access; it can now only remove it, and only from the
caller's own request.

## Limits

The relay-marker guard is a heuristic, not a boundary. It is only as good as the last same-host
hop, and it fails open for a relay that connects from exactly `127.0.0.1` or `::1` and adds none
of the six headers:

- nginx `proxy_pass` with default settings, which changes only `Host` and `Connection`;
- HAProxy in HTTP mode without `option forwardfor`, and HAProxy in TCP mode;
- any TCP or L4 relay (nginx `stream`, socat, a pass-through balancer), since the PROXY protocol
  is not an HTTP header;
- Istio TCP or opaque ports. On IPv4 these come from `127.0.0.6`, which decision 1 now refuses, but
  not where the relay's source is `127.0.0.1` (for example Istio's `LOCALHOST` inbound mode, whose
  source address is unverified).

`Via` is added by default only by Caddy among the proxies studied, so it is a weak signal. Linkerd's
inbound proxy adds none of the six (only `l5d-client-id`, under mTLS), and the peer address it
uses since 2.11 is unverified: if it is loopback, the guard fails open. A caller who reaches
loopback some other way simply sends no marker.

The guard sees only the headers that survive the last same-host hop, and on some proxies the
remote caller can remove them: a `Connection` header naming a marker asks the proxy to drop it as
hop-by-hop. Current Envoy, Caddy and Traefik do not let a caller erase what they add this way
(Envoy answers 400; Caddy and Traefik add their headers after the strip). Traefik before 2.11.9
and 3.1.3 lets a caller strip some of them (CVE-2024-45410) but still appends `X-Forwarded-For`
afterwards, so the guard still refuses. Apache httpd up to 2.4.53 (CVE-2022-31813) and a Go
`httputil.ReverseProxy` whose only marker is set in its `Director` do let a caller erase them,
and there the guard fails open for a caller who sends that header. nginx and HAProxy are
unverified.

Decision 7 is startup-only. Code that calls the exported `scheduler.CIDRMiddleware`,
`server.ParseCIDRs` or `app.NewIPWhitelist` directly, with a list that never passed
`config.Validate`, still gets a host-bits entry read as its network, as on v0.74.0. Such callers
must validate their own lists.

What decision 1 closes is the Istio `127.0.0.6` case on IPv4. Decision 2 is hardening. The real
boundary is network isolation: an opt-in `/_sys` listener bound to loopback, on the pattern of
`server.probes.*` (ADR-120). It was planned when this ADR was accepted and is `server.sys.*`,
[ADR-188](adr_188_sys_loopback_listener.md).

## Alternatives considered

- **The header guard alone, without narrowing the default.** Rejected: it leaves Istio TCP and
  opaque ports open, since they add no header and arrive from `127.0.0.6`.
- **A config key to opt out of either change.** Rejected: a switch back to the unsafe default is a
  compatibility shim. The supported paths in decision 6 reach `/_sys` through a proxy without one.
- **Exporting the helper from `server`.** Rejected: a security fix should not add public API. Both
  call sites are in this module, so `internal/loopbackgrant` serves them.
- **Vendor markers** (`X-Envoy-*`, `l5d-*`, `X-Forwarded-Client-Cert` and the like). Rejected: the
  list stays a fixed set of standard and de facto standard names, with no vendor names to track.
  Each vendor header is also client-writable on a direct connection, so it adds nothing a
  same-host relay is guaranteed to write.
- **Keying on the raw peer instead of the granted address.** Rejected: it misses the cases where
  ADR-080 answers with the peer through a trusted loopback proxy, and it would refuse a trusted
  loopback proxy that correctly names a non-loopback client.
- **Host bits: WARN and widen, as before.** Rejected: a WARN does not stop the wider range from
  applying, and the widening is the defect.
- **Host bits: drop with a WARN at startup, like a typo.** Rejected for the startup path: a dropped
  allowlist entry silently denies the host the operator meant, and a dropped trusted-proxy entry
  silently stops believing a real proxy. Failing fast names the entry and the two ways to write
  it.
- **Host bits: drop with a WARN at runtime, in the parsers.** Rejected: dropping is not fail-closed
  there. An allowlist whose only entries have host bits would fall back to localhost-only and
  admit `127.0.0.1`/`::1`, which the written list never did. A dropped trusted-proxy entry makes
  the proxy itself the judged client, which an allowlist covering the proxy's address then grants
  for every request it relays. And dropping before the whole-address-family check would let a
  list once treated as "trusts everyone, so trust no one" yield a real trusted range. Refusing to
  start is the only safe answer, so the check lives in `config.Validate`.
- **The loopback-bound listener instead of the guard.** Deferred: it is the real boundary but a
  larger change (a second listener, its config and its routing). The guard ships now; the
  listener followed as [ADR-188](adr_188_sys_loopback_listener.md).

## Consequences

- **Breaking (`C75.18`):** with an empty `scheduler.security.cidrallowlist`, a caller reaching
  `/_sys/job` from a `127.x` address other than `127.0.0.1` gets `403 Access denied:
  localhost-only`, where v0.74.0 served it. Writing the narrowest CIDR the caller needs restores
  it for callers that send no relay marker; writing all of `127.0.0.0/8` also re-admits
  `127.0.0.6`, reopening Istio TCP and opaque ports. An Istio HTTP port adds
  `X-Forwarded-Proto`, so decision 2 refuses those callers either way.
- **Breaking (`C75.19`):** a request granted on a loopback address that carries a relay marker gets
  the surface's 403 and the WARN in decision 5, on `/_sys/job` and on the debug endpoints. A local
  caller that sends none of the six (`curl` from the host, `kubectl exec`, `kubectl port-forward`)
  is unaffected.
- **Breaking (`C75.20`):** a host-bits entry in `scheduler.security.cidrallowlist`,
  `scheduler.security.trustedproxies` or `debug.trustedproxies` fails startup, where v0.74.0
  started cleanly, with no WARN, on the entry's network. The check runs whether or not the
  scheduler module is registered or `debug.enabled` is set. Direct callers of the runtime parsers
  are unchanged (see Limits).
- A debug deployment using only `debug.bearertoken`, with `debug.allowedips` cleared, makes no
  loopback grant and is unaffected. Non-loopback grants are unaffected.
- A caller who writes a marker can only refuse their own request, and the WARN is rate-limited, so
  the guard gives a caller no grant and no unbounded log volume.

## References

- `internal/loopbackgrant/loopbackgrant.go` (`Guard.Refuses`, `relayMarkers`),
  `scheduler/cidr_middleware.go` (`CIDRMiddleware`, `localhostNets`), `app/debug_handlers.go`
  (`createIPCheckHandler`)
- `config/cidr.go` (`validateCIDRList`, `newHostBitsError`)
- `scheduler/cidr_middleware_test.go`, `app/debug_handlers_test.go`,
  `config/scheduler_section_test.go` (`TestValidateSchedulerCIDRListRejectsHostBits`),
  `config/debug_section_test.go` (`TestValidateDebugTrustedProxiesRejectsHostBits`)
- Research: [docs/design/sys-loopback-guard-proxy-headers.md](../docs/design/sys-loopback-guard-proxy-headers.md)
- See [migrations.md](migrations.md) `[C75.18]`, `[C75.19]`, `[C75.20]`.
