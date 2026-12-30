# ADR-207: The JOSE Scan Reads the Tag Inside a Result Wrapper

**Status:** Accepted
**Date:** 2026-12-30
**Breaking:** yes, at startup (`[C78.1]`). A route with an untagged request whose handler returns `Result[R]` or `ResultWithMeta[R]` over a `jose:`-tagged `R` is refused, where it started and answered plaintext. No signature or configuration key moves.
**Related:** [ADR-184](adr_184_route_option_cannot_plant_jose_policy.md) (only the handler's own types declare a JOSE policy) · [ADR-121](adr_121_typed_handler_request_type_must_be_struct.md) (a registration panic classed as breaking)

## Context

`scanRouteJOSE` looked for the response's `jose:` tag on the handler's return type itself. When that
type is `Result[R]` or `ResultWithMeta[R]`, the tag sits on `R`, and the scan did not see it:

| Request | Response | Registration |
| --- | --- | --- |
| tagged | `Result[R]` or `ResultWithMeta[R]`, `R` tagged | panicked with `asymmetric jose policy`, though both sides declare one |
| untagged | the same | passed, and the route answered plaintext for a type that declares it must be sealed |

[jose.md](jose.md) documents both wrappers on JOSE routes, and the response path seals them
correctly. Its tests build the route without registering it, so none of them met the panic. The
second row is the silent plaintext the symmetry rule exists to prevent.

## Decision

1. **When the return type declares no tag, the scan reads the payload type of the wrapper.** That
   covers `Result[R]`, `ResultWithMeta[R]`, a pointer to either, and a struct embedding either. When
   a struct embeds several, the scan reads the one whose data the response path serializes, unless
   the struct declares its own `ResultEnvelope` or `ResultMeta` (see Consequences).
2. **A tag on the outer type wins.** A consumer's own result type that carries the sentinel keeps
   the policy it had.
3. **Every registration check then applies unchanged**: symmetry, the `WithRawResponse` exclusion,
   the missing resolver and startup kid resolution.

## Alternatives considered

- **Let the wrapper types carry the tag.** Rejected: they are generic framework types, and kids
  belong to the consumer.
- **Ask the handler's zero value through `ResultMeta()`.** Rejected: it runs consumer code at
  registration, and a payload of interface or pointer type comes back nil.
- **An exported interface that names the payload type.** Not needed: a consumer's wrapper can embed
  a framework one or carry the tag itself.
- **Accept `NoContentResult` on a JOSE route.** Rejected: it has no payload type to declare the
  policy that seals the route's errors. `Result[R]` with status 204 does.

## Consequences

- A JOSE route can set a status, headers or envelope `meta`, as documented.
- **Breaking:** the second row of the table fails startup. Tag the request type to protect the
  route, or return an untagged payload type to keep it plaintext.
- A payload that carries a request's tag, such as an echo of the request type, is refused too, as an
  invalid outbound tag.
- **Other shapes are read as before, so a tag inside them is not seen**: a list or map of a tagged
  type, a defined type over a wrapper (`type T server.Result[R]`), a handler declared to return an
  interface, and a result type of the consumer's own that embeds neither wrapper. Beside an untagged
  request such a route still starts and answers plaintext. Put the tag on a struct that the handler
  returns or wraps.

- **A result type that declares its own `ResultEnvelope` or `ResultMeta` must carry the tag itself.**
  Those methods return `any`, so registration cannot know which type they answer with, and the scan
  reads an embedded wrapper's payload or nothing. Refusing such a type would also stop services that
  use no JOSE.

## References

- `server/jose.go`: `scanRouteJOSE`, `scanResponseJOSE`
- `server/handler.go`: `resultPayloadType`
- See [migrations.md](migrations.md) `[C78.1]`.
