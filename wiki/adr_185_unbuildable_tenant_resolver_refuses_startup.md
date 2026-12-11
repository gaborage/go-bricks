# ADR-185: A Multitenant Server Whose Tenant Resolver Cannot Be Built Refuses to Start

**Status:** Accepted
**Date:** 2026-12-10
**Related:** [ADR-039](adr_039_composite_resolver_order.md) (composite order required; amended) · [ADR-064](adr_064_app_validates_every_config.md) (the App validates every config) · [ADR-166](adr_166_setup_middlewares_unexported.md) (`SetupMiddlewares` unexported)

## Context

With `multitenant.enabled` true, the server mounted its tenant seat only when the resolver
builder returned a resolver. On nil it logged one WARN (`Tenant resolver could not be
constructed; skipping tenant middleware`) and started, so every request reached its handler
with no tenant in context and no `400 Invalid tenant`. The builder returned nil for a type that
is not an exact, case-sensitive match (`""`, `"Header"`, `" header "`), a `subdomain` with an
empty or `"."` domain, and a `path` with `segment <= 0`. A `composite` never returned nil: an
unbuildable order (`[path]`, `[subdomain]`, `[]`, `[bogus]`) fell back to
`config.DefaultResolverOrder()` and built whichever of its members the config could: the
`X-Tenant-ID` header alone unless a domain or a path segment was set. That is the silent default
ADR-039 refuses.
A whitespace-only domain built `RootDomain: "  "`, because the builder stripped only the dot
while `config.Validate` also trims spaces.

`config.Validate` rejects all of these, so normal App startup cannot reach the branch. The paths
that skip it are `server.New` or `server.NewWithOptions` called directly, and a pre-built server
passed through `app.Options`. An `app.Builder` sets its config only after `Validate` has run, so
"a Builder assembled without `WithConfig`", which four code comments named, is not one of them.

## Decision

1. **One door for the resolver rules.** `config.ValidateResolver(*ResolverConfig)` normalizes a
   copy with the normalization `config.Validate` applies, checks it with the same rules, and
   returns the normalized copy; the caller's config is untouched. It is not a second copy of the
   rules, so validation and the server agree on type spelling, domain trimming and the path
   segment.
2. **The builder reports an error, never nil.** The server builds the resolver from the copy
   `ValidateResolver` returns, so a config the rules refuse is an error naming the field.
3. **No composite fallback.** An unbuildable composite order is an error. `DefaultResolverOrder()`
   stays as the documented recommended order and is applied nowhere.
4. **Refuse before mounting.** Server middleware setup builds the resolver before it mounts
   anything and returns the error, so nothing partial is mounted. `newServer` joins it into the
   construction-time setup error beside the `app.name` and framework-roots errors, so `Start`
   returns all of them before binding and none hides another.

The trusted-proxy re-vet on the same paths stays skip-with-ERROR: dropping a trusted proxy only
narrows trust, while a missing tenant seat fails open.

## Alternatives considered

- **Keep the WARN and skip.** Rejected: a multitenant server serving every request tenant-less
  is the fail-open the framework refuses, and a WARN is the only signal.
- **Copy the rules into the server.** Rejected: two copies drift, which is how the whitespace
  domain diverged.
- **Change `SetupMiddlewares`' exported signature.** Moot: ADR-166 already unexported it, so the
  error return is internal and no consumer signature moves.

## Consequences

- **Breaking:** `server.New` or `server.NewWithOptions` with `multitenant.enabled` true and a
  resolver config `config.Validate` refuses now fails `Start` before binding, with an error
  naming the field, where v0.74.0 started without a tenant seat or, for a composite, on the
  default order's buildable members.
- Valid resolver configs build the same resolvers as before. A domain with surrounding spaces,
  which `Validate` admits, now matches hosts on the trimmed domain on these paths too.
- The WARN text is gone. A module registering a tenant-owned family on a refused server still
  gets the "tenant seat is not installed" refusal before `Start`.
- Amends ADR-039, whose fallback for configs that skipped `Validate` is removed.

## References

- `config/resolver_section.go` (`ValidateResolver`), `server/middleware.go` (`setupMiddlewares`, `buildTenantResolver`, `newSubResolver`), `server/server.go` (`newServer`)
- `config/resolver_section_test.go` (`TestValidateMultitenantResolver`, `TestResolverOrderValidationRejectsUnknown`, `TestValidateResolverReturnsNormalizedCopy`), `server/middleware_test.go` (`TestSetupMiddlewaresRefusesAnUnbuildableTenantResolver`, `TestBuildTenantResolver`, `TestBuildAdmittedResolverRefusesAnUnbuiltName`), `server/server_test.go` (`TestStartRefusesAnUnbuildableTenantResolver`, `TestStartReportsAppNameAndTenantResolverErrors`)
- See [migrations.md](migrations.md) `[C75.15]`.
