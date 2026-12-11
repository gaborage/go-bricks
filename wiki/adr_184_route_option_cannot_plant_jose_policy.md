# ADR-184: A Route Option Cannot Set or Change a Route's JOSE Policy

**Status:** Accepted
**Date:** 2026-12-10
**Issue:** #2162

## Context

`RegisterHandler` builds a `RouteDescriptor`, runs every `RouteOption` on it, and then calls
`scanRouteJOSE`. `RouteOption` is an exported `func(*RouteDescriptor)`, and every descriptor field
it can reach is exported, including `InboundJOSE`, `OutboundJOSE`, `RequestType` and
`ResponseType`. The scan trusted two of them:

- **It read the descriptor's type fields.** An option that swapped `RequestType`/`ResponseType`
  for other types gave the route their policy instead of the handler's: a `jose:`-tagged route
  registered with JOSE off and served plaintext, or an untagged one was sealed, or other kids
  applied.
- **It returned early on untagged types and left the JOSE fields as it found them.**
  `RegisterHandler` then built the route's JOSE wrapping from whatever an option had set, with
  none of the registration checks: the symmetry rule (an inbound-only plant decrypted the request
  and answered in plaintext), the `WithRawResponse` exclusion, the missing-resolver panic (every
  request answered 500 `JOSE_KEYSTORE_UNAVAILABLE`) and startup kid resolution (a ghost kid, an
  `HS256` policy or a policy of the wrong direction each answered 500 per request). An
  outbound-only plant enforced nothing, while `DefaultRouteRegistry` and
  `app.Options.PostRegisterRoutes` still reported the policy. On a tagged route the scan
  overwrote a plant without notice.

No exported option sets these fields and no remote caller can reach the seam, so this was a gap
in fail-fast and in the symmetry invariant, reachable only from consumer code writing its own
`RouteOption`. Nothing treated it as supported: the `RouteDescriptor` doc said both policies are
resolved from the `jose:` tag, [ADR-052](adr_052_remove_jose_policy_registry.md) names the scan
as their writer, [wiki/jose.md](jose.md) promises that JOSE misconfiguration panics at startup,
and [ADR-150](adr_150_jose_missing_kid_policy_opt_in.md) rejects a `server.WithJOSEPolicy` route
option.

## Decision

- **The scan reads the handler's own types.** `scanRouteJOSE` takes the `T` and `R` of
  `HandlerFunc[T, R]`, captured in `RegisterHandler` before any option runs, as parameters. An
  option that rewrites `RequestType`/`ResponseType` no longer affects JOSE enforcement; the
  registry still shows the types the option wrote.
- **Only the scan's result is enforced.** When `InboundJOSE` or `OutboundJOSE` is
  non-nil as the scan starts, registration panics, whether or not the handler's types carry
  `jose:` tags. The refusal is about the pre-set itself, not its content.
- **The route serves copies.** The JOSE wrapping is built from clones of the resolved
  policies, so an option that kept the descriptor pointer cannot change what the route enforces
  after the checks have passed.
- **Same class, same shape.** The refusal goes through `panicJOSERegistration`, like every other
  JOSE registration panic, and fires before the route reaches `DefaultRouteRegistry` or the
  router: `server: jose registration failed for POST /tokens: a RouteOption set InboundJOSE or
  OutboundJOSE; only the jose: tags on the handler's request and response types declare a JOSE
  policy`.

Tagged routes registered without such an option are unchanged, and [ADR-121](adr_121_typed_handler_request_type_must_be_struct.md)
is the precedent for classing a new registration panic as breaking.

## Alternatives considered

**Clear both fields before scanning.** Rejected: it discards a consumer's intent without a word,
the silent overwrite this ADR removes on tagged routes (Explicit > Implicit, Fail Fast).

**Refuse a pre-set only, as the issue first proposed.** Rejected as incomplete: an option
rewriting the type fields switches JOSE off on a tagged route without touching either JOSE field.

**Re-stamp `RequestType`/`ResponseType` after the options, as `Package` is (ADR-168).** Not
part of this change: enforcement no longer reads those fields, so whether the route table should
show the handler's types or the option's is left open.

**A supported route-level policy door.** ADR-150 rejects one; if one is ever added, it runs the
same checks rather than reopening this seam.

## Consequences

- **A service whose own `RouteOption` sets a JOSE field now fails startup.** Every such route
  was already either unchecked (untagged types) or silently overwritten (tagged types).
  Migration: delete the assignment and declare the policy with `jose:` tags on the request and
  response types.
- **An option that rewrites the type fields no longer changes the route's JOSE policy.** Each
  route enforces its handler's own tags, whatever the option wrote, so a route whose rewrite
  made it plaintext, sealed or keyed differently changes on upgrade with no startup error.
  Diffing the route table before and after is the detect for registration-time writes; it cannot
  see an option that keeps its `*RouteDescriptor` and changes a policy after startup,
  [migrations.md](migrations.md) `[C75.14]`.
- **Out of scope:** options rewriting the identity fields (`Method`, `Path`, `HandlerID`,
  `Listener`); the panic names the method and path as the descriptor holds them.

## References

- [ADR-052](adr_052_remove_jose_policy_registry.md): `scanRouteJOSE` as the policies' writer
- [ADR-121](adr_121_typed_handler_request_type_must_be_struct.md): a registration panic classed as breaking
- [ADR-150](adr_150_jose_missing_kid_policy_opt_in.md): no `server.WithJOSEPolicy` route option
- [wiki/jose.md](jose.md): the Fail-Fast guarantee
