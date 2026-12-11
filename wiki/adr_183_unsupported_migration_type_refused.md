# ADR-183: The Flyway Run Path Refuses an Unsupported Database Type

**Status:** Accepted
**Date:** 2026-12-10
**Related:** [ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md) (its "Unchanged" clause for a non-empty unsupported type is reversed) · [ADR-047](adr_047_database_absence_vs_misconfiguration.md) (an unsupported type fails loudly) · [ADR-085](adr_085_framework_owned_flyway_url.md) · [ADR-115](adr_115_fleet_migration_run_verdict.md)

## Context

`FlywayMigrator.MigrateFor`, `ValidateFor` and `InfoFor` share one run path,
which `Migrate`, `Validate`, `Info` and `MigrateAll` reach. It resolves the
vendor with `dbVendor`, which returns a non-empty `DatabaseConfig.Type`
verbatim. Every step after it matches exact constants: the schema args and
`WithSharedMigrator`'s `ErrSharedMigratorSchemaRequired`, the framework-built
PostgreSQL `-url` (ADR-085) and the `DB_*`/`ORACLE_*` environment. Only the
conf and migrations path fall back to the runner's vendor through
`safeVendorSegment`.

A tenant typed `postgres`, `PostgreSQL`, ` postgresql ` or `mysql` under a
`postgresql` runner therefore ran with the PostgreSQL conf but with no `-url`,
no `DB_*` and no schema args. Flyway migrated whatever the conf named, with the
parent process's inherited credentials when the conf interpolates
`${env.DB_*}`. The shared-migrator guard was skipped, an explicit
`postgresql.schema` was dropped, and `MigrateAll` reported success. Nothing
upstream validates the field: `SecretsProvider` passes `type` through
unchanged, and a custom `DBConfigProvider` or the CLI's config file never meets
`config.Validate`. Only `go-bricks-migrate --shared-migrator` refused such a
type. ADR-149 kept this behavior when no `MigratorIdentity` overlay is set and
deferred it to #2145. ADR-047 already says an unsupported type should fail
loudly.

## Decision

**The run path refuses a non-empty unsupported type before building any
Flyway argument.** `runFor` first checks the config it was handed: when `Type`
is non-empty and `database.ValidateDatabaseType` rejects it, the verb returns
an error wrapping the new `migration.ErrUnsupportedDatabaseType` and no Flyway
process starts. The rule holds for:

- migrate, validate and info;
- `MigrateAll` and direct `MigrateFor`/`ValidateFor`/`InfoFor` calls;
- runners built with or without `WithSharedMigrator`;
- the runner's own `database.type`, which `Migrate`, `Validate`, `Info` and
  `RunMigrationsAtStartup` pass through the same path.

The match is byte-exact against the set `config.Validate` and
`database.NewConnection` accept, read from `database.ValidateDatabaseType`
rather than copied. Aliases are neither normalized nor trimmed. The message
names only the `%q`-quoted type and the supported set, never the host,
username or password. Under `MigrateAll` the tenant's `TenantResult.Err`
carries it, unless a `MigratorIdentity` refuses the tenant first, and
`TenantResult.Vendor` stays the raw type. A refused tenant was dispatched and
failed, so `Verdict()` is `ErrFleetSplit` (ADR-115).

Unchanged:

- An empty type inherits the runner's vendor (ADR-149) and still meets
  `ErrSharedMigratorSchemaRequired` under `WithSharedMigrator` when that vendor
  is `postgresql`. An untyped runner with a type-less tenant runs as before. So
  does a type-less tenant handed to a runner whose own `database.type` is
  unsupported, with no `-url`, `DB_*` or schema args and no schema guard: the
  check reads the config being run, and that tenant's is empty. Only the
  runner's own config, run through `Migrate`, `Validate` or `Info`, is refused.
- With a `MigratorIdentity` set, `MigrateAll`'s
  `ErrMigratorIdentityUndeliverable` refusal still comes first.
- Tenants typed `postgresql` or `oracle` run as before.
- `SecretsProvider` and its `engine` normalization are untouched, and no
  signature, config key, `MigrateAllOptions` or `MigrateAllResult` field
  moves.

## Alternatives considered

- **Normalize aliases (`postgres` to `postgresql`).** Rejected: in
  `SecretsProvider` it would cover only the shipped provider. Anywhere else, the
  framework would pick a guess about what an unknown spelling meant.
- **Refuse only under `WithSharedMigrator`, as the CLI's flag does.** Rejected:
  the lost `-url` and credentials do not depend on the guard. A runner without
  the guard would keep migrating the conf's target with the parent's
  credentials.
- **Refuse in `MigrateAll` only.** Rejected: a caller looping `MigrateFor`
  would keep the bypass.

## Consequences

- **Breaking.** A tenant config, or the runner's own config run through
  `Migrate`, `Validate` or `Info`, whose `type` is set to anything but exactly
  `postgresql` or `oracle` now fails every verb, where it ran against the conf's
  target and could report success. Fix the `type`, or leave it empty to inherit
  the runner's.
- `go-bricks-migrate` gets this at its routine go-bricks pin bump. On the unarmed
  CLI such a tenant then fails and the run exits `1`. Under `--shared-migrator`
  the CLI's own refusal still fires first.
- ADR-149's "Unchanged" clause for a non-empty unsupported type is reversed. Its
  type-less rule and overlay refusal stand.

## References

- `migration/flyway.go` — `runFor`, `refuseUnsupportedType`,
  `ErrUnsupportedDatabaseType`, `WithSharedMigrator`
- `database/factory.go` — `ValidateDatabaseType`
- [multi_tenant_migration.md](multi_tenant_migration.md#database-type) (the
  full type outcome table) ·
  [migration_roles.md](migration_roles.md#shared-and-out-of-band-migrators)
- See [migrations.md](migrations.md) `[C75.13]`. Fixes #2145.
