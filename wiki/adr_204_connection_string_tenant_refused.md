# ADR-204: A Fleet Run Refuses a Tenant Configured With a Connection String

**Status:** Accepted
**Date:** 2026-12-29

## Context

The framework does not parse a connection string
([ADR-085](adr_085_framework_owned_flyway_url.md)), so a tenant configured with
`database.connectionstring` gets no `-url=`, and nothing about the database that
string names reaches Flyway. The run goes to whatever `flyway.url` the conf names.

A probe ran `MigrateAll` over two such tenants against a stub Flyway:

| Two tenants | Flyway runs | Result |
| --- | --- | --- |
| PostgreSQL, strings naming different hosts and databases | identical command lines and environments | both succeed, the verdict is clean |
| the same, with different `postgresql.schema` values | differ only in the schema flags | both succeed, the verdict is clean |
| Oracle, strings naming different hosts and users | identical command lines and environments | both succeed, the verdict is clean |

With a fixed `flyway.url`, the second tenant finds the shared history up to date and
reports success while its own database is never migrated.
[ADR-143](adr_143_duplicate_migration_target_refusal.md) refuses that false success for
other shared targets, but left connection strings out because it cannot key them.

The empty `DB_HOST=`, `DB_PORT=0` and `DB_NAME=` such a tenant exported
([ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md)) are a symptom. Dropping
them would let the parent process's values through instead.

## Decision

**`MigrateAll` refuses every tenant whose resolved config has a non-empty
`ConnectionString`**, for migrate, validate and info, before any Flyway process starts and
before the duplicate-target claim. Its `TenantResult.Err` wraps the new sentinel
`migration.ErrConnectionStringTenant`. The rule covers PostgreSQL, Oracle and a type-less
tenant, with or without `postgresql.schema`, and applies when discrete fields are set
beside the string: the runtime connects with the string, so the fields do not say where
the tenant's data is.

The message names the tenant and tells the operator to use the discrete fields. It never
carries the string, host, username or password.

A refused tenant was dispatched and failed, so `Verdict()` is `ErrFleetSplit`
([ADR-115](adr_115_fleet_migration_run_verdict.md)). Fail-fast stops there and
`ContinueOnError` runs the rest.

**Precedence.** The refusals that existed keep theirs: `ErrMigratorIdentityUndeliverable`
first, then `ErrUnsupportedDatabaseType`
([ADR-183](adr_183_unsupported_migration_type_refused.md)). A connection string beside
`database.tls` now gets this refusal under `MigrateAll`, where it got
`ErrMigrationTLSWithConnectionString`.

Unchanged: `Migrate`, `MigrateFor`, `Validate`, `ValidateFor`, `Info`, `InfoFor` and
`RunMigrationsAtStartup`, which run one configuration on purpose against one conf; the
CLI's `quiesce`, which connects with the string itself; every signature and config key.

## Alternatives considered

- **Keep the behavior and document it.** Rejected: a clean verdict over an unmigrated
  database is what a fleet run exists to prevent.
- **Exempt a tenant that sets `postgresql.schema`.** Rejected: it still reports success
  when the strings name different databases.
- **Parse the string for host, port and database.** Rejected: it reverses ADR-085, and a
  URL parser does not cover the libpq keyword form.
- **Refuse in a config provider.** Rejected: the CLI shares its provider with `quiesce`,
  which must keep accepting the string.

## Consequences

- **Breaking.** A fleet with connection-string tenants now ends `ErrFleetSplit`. That
  includes a fleet that worked because `flyway.conf` names the one database every tenant
  shares and tenants differ only by schema. This cost is accepted.
- `go-bricks-migrate` always runs through `MigrateAll`, so it refuses such a tenant even
  with a single `--tenant`, once its go-bricks pin is bumped.
- A service that wants a string at runtime gives the migration discrete fields through its
  own `DBConfigProvider`, which returns a copy with the string cleared
  ([example](multi_tenant_migration.md#connection-string-tenants)).
- The discrete fields must carry what the string said: `type`, and its TLS settings, because
  the framework-built URL outranks an `sslmode` in the conf. An Oracle target stays the
  conf's, so its conf must interpolate the `ORACLE_*` variables.
- A tenant whose string needs a client certificate, `sslrootcert=system` or a CA without a
  verifying mode has no fleet path, because the framework-built URL refuses those shapes. It
  is migrated with a direct `MigrateFor` and its own conf; `go-bricks-migrate` cannot run it.
- ADR-143's blind spots lose the connection string. A block that names no host or
  database, and an Oracle target the conf sets, remain.

## References

- `migration/multi_tenant.go` — `runOne`, `ErrConnectionStringTenant`
- Amends [ADR-085](adr_085_framework_owned_flyway_url.md),
  [ADR-143](adr_143_duplicate_migration_target_refusal.md) and
  [ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md)
- [multi_tenant_migration.md](multi_tenant_migration.md#connection-string-tenants)
- See [migrations.md](migrations.md) `[C77.2]`. Fixes #2161.
