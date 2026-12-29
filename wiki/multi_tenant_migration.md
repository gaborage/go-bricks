# Multi-Tenant Migration Guide

This guide explains how to roll out Flyway migrations to every tenant in a
go-bricks deployment using the `go-bricks-migrate` CLI or the
`migration.MigrateAll` library entry point. Background and design rationale
live in [ADR-018](adr_018_multi_tenant_migration_cli.md).

## Architecture at a glance

```text
┌─────────────┐    list IDs       ┌─────────────────────┐
│ CI/CD job   │───────────────────▶│ go-bricks-migrate   │
└─────────────┘                   └─────────┬───────────┘
                                            │
                  ┌─────────────────────────┼─────────────────────────┐
                  ▼                         ▼                         ▼
   ┌──────────────────────────┐  ┌─────────────────────┐  ┌────────────────────────┐
   │ Control-plane API        │  │ AWS Secrets Manager │  │ Flyway CLI             │
   │ GET /tenants (envelope)  │  │ gobricks/migrate/<id│  │ flyway migrate ...     │
   └──────────────────────────┘  └─────────────────────┘  └────────────────────────┘
```

For each tenant ID returned by the control-plane API, the CLI fetches the
matching secret, parses the credentials, and runs Flyway against the tenant
database.

## Pre-defined HTTP listing contract

Implement this on your back-office or any control-plane service. The shape
matches the standard go-bricks `APIResponse` envelope so you can serve it
with a normal `server.GET(handlerRegistry, e, "/tenants", h.listTenants)`.

```text
GET <base>/tenants?limit=<int>&cursor=<opaque>
Authorization: Bearer <optional>

200 OK
{
  "data": {
    "tenants":     [ { "id": "tenant-a" }, { "id": "tenant-b" } ],
    "next_cursor": "opaque-or-empty"
  },
  "meta": { "timestamp": "...", "traceId": "..." }
}

4xx / 5xx
{ "error": { "code": "...", "message": "..." }, "meta": { ... } }
```

Rules:

- `id` is the only required field per tenant; extra fields are ignored.
- `id` must match `^[a-z0-9-]{1,64}$` (`multitenant.ValidateTenantID`) after trimming. A blank
  `id` is skipped; any other non-conforming `id` fails the whole listing with an error naming its
  page and entry, never its value, so no tenant is migrated.
- A non-2xx reply surfaces as `ContractError`, whose message quotes the envelope's `code` and
  `message`.
- Empty/absent `next_cursor` ends iteration.
- `limit` is advisory; the CLI defaults to 100.
- `Authorization: Bearer ...` is sent when `--source-token` (or the
  `GOBRICKS_MIGRATE_SOURCE_TOKEN` env var) is set.

### Reference handler (Go/Echo, on top of go-bricks)

```go
type ListTenantsReq struct {
    Limit  int    `query:"limit"  validate:"omitempty,min=1,max=500"`
    Cursor string `query:"cursor" validate:"omitempty"`
}

type Tenant struct {
    ID string `json:"id"`
}

type ListTenantsResp struct {
    Tenants    []Tenant `json:"tenants"`
    NextCursor string   `json:"next_cursor"`
}

func (h *Handler) listTenants(req ListTenantsReq, ctx server.HandlerContext) (server.Result[ListTenantsResp], server.IAPIError) {
    ids, next, err := h.tenants.Page(ctx.RequestContext(), req.Limit, req.Cursor)
    if err != nil {
        return server.Result[ListTenantsResp]{}, server.NewInternalServerError(err.Error())
    }
    out := ListTenantsResp{NextCursor: next, Tenants: make([]Tenant, 0, len(ids))}
    for _, id := range ids {
        out.Tenants = append(out.Tenants, Tenant{ID: id})
    }
    return server.NewResult(http.StatusOK, out), nil
}
```

## AWS Secrets Manager convention

Default secret name (configurable via `--secrets-prefix`):

```text
gobricks/migrate/<tenant_id>
```

The payloads in this guide carry the tenant's runtime role (`tenant_a_app`) and
assume a [migrator identity](#migrator-identity) is set, so Flyway connects as
the migrator instead — `MigrateAllOptions.MigratorIdentity` in process, or
`GOBRICKS_MIGRATE_MIGRATOR_USER` / `GOBRICKS_MIGRATE_MIGRATOR_PASSWORD` on
`go-bricks-migrate`. Without one, Flyway connects with each tenant secret's
`username` *and* `password` as stored, so the fleet must carry the shared
migrator's own username and password in every tenant secret; swapping in the
migrator's username alone authenticates it with the runtime role's password, and
a secret left on the runtime role connects without DDL rights on the tenant
schema.

Secret payload — canonical shape (preferred):

```json
{
  "type":     "postgresql",
  "host":     "tenant-a.db.example.com",
  "port":     5432,
  "database": "tenant_a",
  "username": "tenant_a_app",
  "password": "..."
}
```

RDS rotation fallback (existing AWS-managed secrets work as-is):

```json
{
  "engine":   "postgres",
  "host":     "...",
  "port":     5432,
  "dbname":   "...",
  "username": "...",
  "password": "..."
}
```

Engine normalization: `postgres`/`postgresql`/`aurora-postgresql` →
`postgresql`; `oracle`/`oracle-se2`/`oracle-ee` → `oracle`.

Minimum IAM for the runner role:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect":   "Allow",
      "Action":   "secretsmanager:GetSecretValue",
      "Resource": "arn:aws:secretsmanager:<region>:<account>:secret:gobricks/migrate/*"
    }
  ]
}
```

## Database type

Each run resolves its vendor from the config being run: its own `type`, or the
runner's `database.type` when that is empty
([ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md)). Every run
follows this table, through `MigrateAll` and direct
`MigrateFor`/`ValidateFor`/`InfoFor` calls alike, with or without
`WithSharedMigrator`, and every refusal in it happens before any Flyway argument
is built ([ADR-183](adr_183_unsupported_migration_type_refused.md)):

| `type` being run | Runner `database.type` | Outcome |
| --- | --- | --- |
| `postgresql` or `oracle` | any | runs as that vendor: see [Schema targeting](#schema-targeting-postgresql) and [Duplicate targets](#duplicate-targets) |
| set to anything else (`postgres`, `PostgreSQL`, `" postgresql "`, `mysql`), a `connectionstring` tenant included | any | refused before Flyway runs: under `MigrateAll` with a `MigratorIdentity`, `TenantResult.Err` matches `ErrMigratorIdentityUndeliverable` and not `ErrUnsupportedDatabaseType`; otherwise it matches `migration.ErrUnsupportedDatabaseType`. Never normalized or trimmed |
| empty | `postgresql` or `oracle` | runs typed with the runner's vendor, as a tenant typed that way does |
| empty | empty or unsupported | under `MigrateAll` with a `MigratorIdentity`, refused with `ErrMigratorIdentityUndeliverable`; otherwise not refused: runs with no `-url`, no `DB_*`/`ORACLE_*`, no schema args and no `WithSharedMigrator` guard, against the conf `Config.ConfigPath` names (by default `flyway/flyway-unknown.conf`) |

A tenant the table lets run is still refused by `MigrateAll` when it carries a
`connectionstring` (see [Connection-string tenants](#connection-string-tenants)).

The [`MigratorIdentity`](#migrator-identity) refusal is checked before the type,
so it wins wherever both apply. The runner's own config, run by `Migrate`,
`Validate`, `Info` or `RunMigrationsAtStartup`, follows the same table with its
`database.type` in both columns. Setting each
tenant's `type` to exactly `postgresql` or `oracle` puts it in the first row
whatever the runner is; `go-bricks-migrate`'s runner is always untyped.

A refused or inherited `type` is echoed, in an error, in `TenantResult.Vendor`, and
in the run's log line and `migration.vendor` audit attribute, only when it is a
plain identifier: at most 32 bytes and, surrounding spaces aside, made of
ASCII letters, digits, `-` and `_`. Any other value appears as
`<withheld: not a plain identifier, N bytes>`, since it may be a connection string
put under the wrong key. `database.NewConnection`, `database.ValidateDatabaseType`
and the manager's "Created new database connection" log line apply the same rule to
`database.type`, and `config.Validate` applies it to its `'<value>' is not
supported` refusal of `database.type`, `cache.type`, `log.level`, `source.type`,
`messaging.tenancy`, `multitenant.resolver.type` and `.order`
([ADR-159](adr_159_one_credential_url_posture.md), amended). The rule is not a
secret detector: a secret that fits the alphabet is echoed.

### Connection-string tenants

`MigrateAll` refuses every tenant whose resolved config has a non-empty
`connectionstring`, for `migrate`, `validate` and `info`, before any Flyway process
starts ([ADR-204](adr_204_connection_string_tenant_refused.md)). The framework does
not parse the string, so Flyway would migrate the database the conf's `flyway.url`
names and report success for a tenant whose own database it never reached. The rule
holds for PostgreSQL, Oracle and a type-less tenant, with or without
`postgresql.schema`, and when discrete fields are set beside the string.

The tenant's `TenantResult.Err` wraps `migration.ErrConnectionStringTenant` and names
only the tenant ID. It is checked after the `MigratorIdentity` and unsupported-type
refusals and before [Duplicate targets](#duplicate-targets), and it counts as
dispatched and failed: fail-fast stops there, `ContinueOnError` runs the rest, and
`res.Verdict()` is `ErrFleetSplit`. Direct `MigrateFor`/`ValidateFor`/`InfoFor` calls
and `quiesce` still accept a string.

Give such a tenant discrete fields, and carry over everything the string says:

- Set `type`. The runtime can infer it from the string; `MigrateAll` cannot, and a
  type-less tenant under an untyped runner runs against the conf's target
  ([Database type](#database-type)).
- Move the string's `sslmode` and `sslrootcert` to `tls.mode` and `tls.ca`. A
  PostgreSQL tenant with discrete fields gets the framework-built `-url=`, which
  outranks the conf's `flyway.url` and any `sslmode` in it, so a tenant with no
  `tls.mode` migrates under the driver's `prefer`.
- Give `username` and `password` too, unless a [`MigratorIdentity`](#migrator-identity)
  supplies them: a string usually holds them itself. A tenant secret needs a non-empty
  `username` even then, because the secrets provider refuses the secret before the
  identity is applied.
- A string whose TLS the framework-built URL refuses (a client certificate, a CA without
  `verify-ca` or `verify-full`, or `sslrootcert=system`; see
  [ADR-085](adr_085_framework_owned_flyway_url.md)) has no fleet path, `go-bricks-migrate`
  included. Migrate that tenant with a direct `MigrateFor` and a conf of its own, whose
  `flyway.url` names the tenant's database and carries those settings, and leave the tenant
  out of the fleet's list, where it would fail every run.
- For Oracle the conf still owns the URL. The fields reach Flyway only as `ORACLE_*`
  variables, so the conf must take its URL, user and password from them, as the one
  under [Duplicate targets](#duplicate-targets) does. A conf with a fixed
  `flyway.url` still sends every tenant to one database, unrefused.

When the service itself needs the string at runtime, hand the migration its fields
through a provider that returns a copy with the string cleared. This one is for
PostgreSQL tenants and refuses another vendor's: for Oracle, set `config.Oracle` and
the Oracle fields, under a conf that reads them as above. It takes a type-less tenant
for PostgreSQL, so set the type of an Oracle one first. It leaves the credentials
unchecked, because a `MigratorIdentity` overlays them after the provider returns; without
one, have `target` refuse a tenant whose username or password is empty.

```go
// migrationTarget is what the connection string would have said.
type migrationTarget struct {
    Host, Database     string
    Port               int
    Username, Password string
    TLS                config.TLSConfig
}

type migrationFieldsProvider struct {
    inner  database.DBConfigProvider
    target func(tenantID string) (migrationTarget, error)
}

func (p migrationFieldsProvider) DBConfig(ctx context.Context, tenantID string) (*config.DatabaseConfig, error) {
    cfg, err := p.inner.DBConfig(ctx, tenantID)
    if err != nil {
        return nil, err
    }
    if cfg == nil {
        return nil, database.ErrNoDatabaseConfig
    }
    if cfg.ConnectionString == "" {
        return cfg, nil
    }
    if cfg.Type != "" && cfg.Type != config.PostgreSQL {
        return nil, fmt.Errorf("tenant %q: not a PostgreSQL tenant", tenantID)
    }
    target, err := p.target(tenantID)
    if err != nil {
        return nil, err
    }
    if target.Host == "" || target.Database == "" || target.TLS.Mode == "" {
        return nil, fmt.Errorf("tenant %q: incomplete migration target", tenantID)
    }
    out := *cfg // copy: the inner provider may cache its document
    out.ConnectionString = ""
    out.Type = config.PostgreSQL // never inferred once the string is gone
    out.Host, out.Port, out.Database, out.TLS = target.Host, target.Port, target.Database, target.TLS
    out.Username, out.Password = target.Username, target.Password
    return &out, nil
}
```

## Migrator identity

`MigrateAllOptions.MigratorIdentity` makes Flyway connect as one shared migrator
role across the fleet (see [library usage](#library-usage-in-process-from-your-back-office)).
For each tenant, `MigrateAll` copies the resolved `DatabaseConfig` and replaces
only `username` and `password`; host, port, database, schema targeting and TLS
stay the tenant's, and the provider's own value is never mutated. It applies to
migrate, validate and info on PostgreSQL and Oracle. A tenant whose vendor (its
`type`, or the runner's when that is empty) is neither is refused before Flyway
runs, since the overlay could not reach it: its `TenantResult.Err` wraps
`migration.ErrMigratorIdentityUndeliverable` and names only the tenant ID and the
quoted type; set the tenant's `type` to `postgresql` or `oracle`
([ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md)). On
`go-bricks-migrate`, whose runner is untyped, that covers a type-less tenant, an
untyped `connectionstring` with an unrecognized scheme (one with a recognized scheme gets
[its own refusal](#connection-string-tenants)) and a non-canonical type
(`postgres`), and the run exits `1` once its routine go-bricks pin bump lands.
An empty username or password, a password shorter than
`config.MinDatabasePasswordLength` (too short to redact from Flyway output), or a
CR, LF or NUL in either fails `MigrateAll` with
`migration.ErrInvalidMigratorIdentity` before any tenant is listed. The role-separation model in
[migration_roles.md](migration_roles.md) needs the overlay. `go-bricks-migrate`
reads it from `GOBRICKS_MIGRATE_MIGRATOR_USER` and
`GOBRICKS_MIGRATE_MIGRATOR_PASSWORD` — both or neither, and no flag carries the
password.

Its pair is [`WithSharedMigrator`](#schema-targeting-postgresql). Setting
`MigratorIdentity` does **not** arm that guard: database-per-tenant PostgreSQL
with one migrator role across every database and the target schema (typically
`public`) in each is a legitimate deployment where the role-level `search_path`
is correct everywhere, so inferring the requirement here would break real
setups. Two tenants the overlay leaves on one keyed target are refused anyway: see
[Duplicate targets](#duplicate-targets).

The overlay presents one credential with DDL rights on every tenant schema to
every tenant's host, so a tenant document naming a wrong or hostile host exposes
that shared credential rather than one tenant's. Keep tenant host fields under
the same control as the secret store, and set `tls.mode: verify-full` on
PostgreSQL tenant documents so Flyway verifies the server before authenticating.

## Schema targeting (PostgreSQL)

When the target `DatabaseConfig` carries a non-empty `postgresql.schema`, the
runner passes `-schemas=<schema> -defaultSchema=<schema>` to every Flyway
invocation (migrate, info, validate). Flyway CLI args override any
`flyway.schemas` in a shared conf file, so one conf cannot misroute a tenant —
the schema on the tenant's `DatabaseConfig` always wins, and
`flyway_schema_history` is created inside that same target schema. This is what
makes schema-per-tenant topologies safe: without it, every tenant's tables land
wherever the connection's `search_path` resolves (typically `public`) and report
success regardless.

The per-tenant secret already carries the canonical `DatabaseConfig` shape, so
targeting a schema is the whole wiring — add a `postgresql` block to the secret:

```json
{
  "type":     "postgresql",
  "host":     "tenant-a.db.example.com",
  "port":     5432,
  "database": "tenant_a",
  "username": "tenant_a_app",
  "password": "...",
  "postgresql": { "schema": "tenant_a" }
}
```

An empty schema keeps legacy behavior unchanged **by default**: Flyway's own
settings decide where migrations land. `flyway.defaultSchema` wins when set,
otherwise the first entry of `flyway.schemas`, otherwise the connection's
`search_path`. Each setting is resolved on its own, its environment variable
(`FLYWAY_DEFAULT_SCHEMA`, `FLYWAY_SCHEMAS`) overriding its conf value, so a
conf-owned `flyway.defaultSchema` still beats `FLYWAY_SCHEMAS`. The
[duplicate-target check](#duplicate-targets) sees neither setting. A migrator
shared across tenants has no role-level `search_path` to fall back on (see
[Shared and out-of-band migrators](migration_roles.md#shared-and-out-of-band-migrators)),
so build that runner with `migration.NewFlywayMigrator(cfg, log).WithSharedMigrator()`:
an empty `postgresql.schema` is then refused with `ErrSharedMigratorSchemaRequired`
before Flyway runs, for `migrate`, `validate` and `info` alike, rather than
silently targeting `public` and reporting success. The flag is not limited to a
shared role — a hand-provisioned migrator, a partially applied
`PGRoleProvisioningSQL` script, or `search_path` drift under `SkipFloorReassert`
leave the same gap. The guard binds a config whose resolved vendor is exactly
`postgresql` (see [Database type](#database-type)). On
`go-bricks-migrate` the guard is [`--shared-migrator`](#flag-reference), which
also refuses an unsupported type itself, ahead of the library (which reaches the
CLI at its routine go-bricks pin bump), and an empty type not inferred from a
`connectionstring`, since the CLI's runner is untyped and has none to lend. Run `validate --shared-migrator --continue-on-error` as a
pre-flight: it lists every offending tenant before a `migrate` touches any.

The guard is deliberately fail-closed on one legitimate shape: a `flyway.conf`
owning `flyway.defaultSchema` also aims a run, but the framework never reads
`flyway.conf` (the same boundary `ErrIncompleteMigrationTarget` draws), so it
cannot see that target and refuses anyway. Under this flag,
`postgresql.schema` is what must carry the target. Note this koanf key
(`database.postgresql.schema`) now has two consumers: the observability
namespace and this migration-targeting path.

Under `MigrateAll` the refusal is per tenant: it lands as that tenant's
`TenantResult.Err`, whose `TenantID` names it, and `res.Verdict()` is
`ErrFleetSplit` — a refused tenant was dispatched and failed, and
[ADR-115](adr_115_fleet_migration_run_verdict.md) classifies strictly by
dispatch, with no "skipped" state. Fix the tenant's `postgresql.schema` and
re-run.

Schema names must match `^[A-Za-z_][A-Za-z0-9_$]*$` within 63 bytes; an invalid name fails
fast with `ErrInvalidPGIdentifier` before Flyway runs (the value is formatted
into subprocess argv, and `-schemas` is comma-separated, so an unvalidated name
could smuggle a second schema). Oracle is not applicable — its schema is the
connecting user. That is per-tenant only without a `MigratorIdentity` overlay:
under one, every Oracle tenant in one PDB connects as the same user, hence the
same schema, and `MigrateAll` refuses every tenant after the first (see
[Duplicate targets](#duplicate-targets)).

### Duplicate targets

Within one `MigrateAll` call, a tenant whose migration target an earlier tenant
of the same call already claimed is refused before any Flyway process starts,
for `migrate`, `validate` and `info` alike
([ADR-143](adr_143_duplicate_migration_target_refusal.md)). Without the check,
the second tenant's run finds the shared history at head and reports success
while its real schema is never migrated — a false green. Its
`TenantResult.Err` wraps `migration.ErrDuplicateMigrationTarget` and names both
tenant IDs (`tenant "t2" resolves to the same migration target as tenant "t1"`,
or `tenant "t1" is listed more than once`), never the host, username or
password.

The key is computed from the tenant's effective database section alone, after the
`MigratorIdentity` overlay, and equals Flyway's target exactly when Flyway takes
every target part from that section:

- **PostgreSQL with a framework-built URL** (discrete host and database): host,
  port, database and `postgresql.schema`; with the schema empty, host, port, database and the effective username, because the
  connecting role's `search_path` then picks the schema. Distinct per-tenant
  migrator roles in one database therefore keep passing.
- **Oracle:** host, port, PDB and the effective username.

The host compares lowercased and without IPv6 brackets, a PostgreSQL port of 0
equals 5432, and database, schema and username compare byte-exact.

Blind spots: a conf-owned target (no host or database) and a tenant whose
vendor resolves to neither are not keyed, even when the same
tenant ID is listed twice, since the claim is per target. Being unkeyed exempts
a tenant from this check only: whether it runs at all is decided by its type
([Database type](#database-type)), the overlay
([Migrator identity](#migrator-identity)) and whether it carries a
[`connectionstring`](#connection-string-tenants). Also missed: DNS aliases (a CNAME, or
an IP against a name), an Oracle port of 0 against 1521, Oracle's
case-insensitive unquoted user and service names (`app` against `APP`), distinct
PostgreSQL roles with no role-level `search_path` (all land in `public`), and two
separate `MigrateAll` calls, which rely on Flyway's own lock. A type-less tenant
under a runner typed `postgresql` or `oracle` runs typed with the runner's vendor
([ADR-149](adr_149_typeless_tenant_runs_with_runner_vendor.md)) and is keyed as
a typed tenant is.

Tenants keyed apart also migrate one target, unrefused, when the conf or the
inherited environment supplies a part of it:

- **PostgreSQL with an empty `postgresql.schema`:** the conf or the environment
  sets `flyway.schemas` or `flyway.defaultSchema` (`FLYWAY_SCHEMAS`,
  `FLYWAY_DEFAULT_SCHEMA`), the conf fixes `flyway.user`, or the parent sets
  `FLYWAY_USER` (observed only with `FLYWAY_PASSWORD` set too). An explicit
  `postgresql.schema` reaches Flyway's arguments, which outrank both, so set it on
  every tenant sharing a host, port and database, in its config or a
  [provider decorator](#decorating-the-config-provider), or arm
  [`WithSharedMigrator`](#schema-targeting-postgresql) to refuse a tenant without it.
- **Oracle**, whose target is conf-owned: the conf fixes `flyway.url` or
  `flyway.user` or interpolates only some `ORACLE_*` variables, an inherited
  `FLYWAY_URL` or `FLYWAY_USER` overrides the conf, or either sets one of the same
  two schema settings. Oracle tenants that share a key always share the target, so
  that key can only miss a collision, never invent one.

In the shared-migrator empty-schema case the first tenant is a false green too, and only
[`WithSharedMigrator`](#schema-targeting-postgresql) catches it. A tenant that
claims a target and then fails its own run still holds the claim.

For the Oracle key to name Flyway's target, the conf every tenant's run reads
must take the whole target from the exported variables, as this
`flyway/flyway-oracle.conf` does:

```properties
flyway.url=jdbc:oracle:thin:@//${env.ORACLE_HOST}:${env.ORACLE_PORT}/${env.ORACLE_PDB}
flyway.user=${env.ORACLE_USER}
flyway.password=${env.ORACLE_PASSWORD}
```

It sets neither `flyway.schemas` nor `flyway.defaultSchema`, so each run
migrates the connecting user's schema, the one the key names. Flyway reads
environment variables over configuration files, so a `FLYWAY_URL`,
`FLYWAY_USER`, `FLYWAY_SCHEMAS` or `FLYWAY_DEFAULT_SCHEMA` in the runner's
environment overrides this file for every tenant's run: unset them where the
fleet runs.

The refusal is per tenant and classified like any failure under
[ADR-115](adr_115_fleet_migration_run_verdict.md): the refused tenant was
dispatched and failed, so `res.Verdict()` is `ErrFleetSplit`. Fail-fast returns
the refusal, and under `Parallelism > 1` it usually cancels the in-flight
claimant; with `ContinueOnError` every later collider is refused. Sequentially
the claimant is the first tenant in listing order; in parallel it is whichever
tenant claims first. The refused tenant's schema is untouched. The remedy is
configuration, not a re-run, which collides again: give each tenant a distinct
`postgresql.schema`, or a migrator role whose role-level `search_path` selects
that tenant's schema, or de-list the alias or repeated ID.
`go-bricks-migrate` gets the check at its routine go-bricks pin bump.

## Installing the CLI

```bash
cd tools/migration
make install
go-bricks-migrate version
```

## CLI usage

```bash
# Migrate every tenant returned by the control-plane API
go-bricks-migrate migrate \
  --source-url https://control-plane.example.com/api \
  --source-token "$GOBRICKS_MIGRATE_SOURCE_TOKEN" \
  --secrets-prefix gobricks/migrate/ \
  --aws-region us-east-1 \
  --flyway-config flyway/flyway-postgresql.conf \
  --migrations-dir migrations/postgresql

# Validate without applying (CI gate before merging migrations)
go-bricks-migrate validate \
  --source-url https://control-plane.example.com/api \
  --aws-region us-east-1

# Inspect status across the fleet
go-bricks-migrate info \
  --source-url https://control-plane.example.com/api \
  --aws-region us-east-1

# Smoke-test the listing endpoint without touching credentials or DBs
go-bricks-migrate list \
  --source-url https://control-plane.example.com/api

# Run for one tenant (debugging, manual remediation)
go-bricks-migrate migrate \
  --tenant tenant-a \
  --aws-region us-east-1

# JSON progress for CI/CD log parsing
go-bricks-migrate migrate \
  --source-url https://control-plane.example.com/api \
  --aws-region us-east-1 \
  --json

# Manage the deployment quiesce flag (pauses worker pickup and tenant fan-out)
go-bricks-migrate quiesce set    --source-url https://control-plane.example.com/api
go-bricks-migrate quiesce status --source-url https://control-plane.example.com/api
go-bricks-migrate quiesce clear  --source-url https://control-plane.example.com/api
```

> See [wiki/migration_quiesce.md](migration_quiesce.md) for the full `quiesce set|clear|status` subcommand reference, TTL auto-release, and fail-open behaviour.

### Flag reference

| Flag | Default | Description |
| --- | --- | --- |
| `--source-url` | | Control-plane base URL (required for fleet runs) |
| `--source-token` | `$GOBRICKS_MIGRATE_SOURCE_TOKEN` | Bearer token for the control-plane API |
| `--source-config` | | YAML file with `multitenant.tenants` (dev fallback) |
| `--secrets-prefix` | `gobricks/migrate/` | Secret-name prefix (final = prefix + tenant_id) |
| `--aws-region` | `$AWS_REGION` | AWS region |
| `--aws-profile` | `$AWS_PROFILE` | AWS profile |
| `--aws-endpoint` | | LocalStack / private VPC endpoint override |
| `--credentials-from` | `aws-secrets-manager` | `aws-secrets-manager` or `config-file` |
| `--flyway-path` | `flyway` | Flyway executable |
| `--flyway-config` | (per-vendor default) | `flyway.conf` path |
| `--migrations-dir` | (per-vendor default) | Migrations directory |
| `--continue-on-error` | `false` | Don't stop after the first per-tenant failure |
| `--shared-migrator` | `$GOBRICKS_MIGRATE_SHARED_MIGRATOR` (`false`) | Arm [`WithSharedMigrator`](#schema-targeting-postgresql) and refuse a tenant with an unsupported database type; `migrate`, `validate` and `info` only |
| `--parallel <N>` | `1` | Concurrent tenants (1 = sequential, max 32) |
| `--tenant <id>` | | Run for a single tenant; bypasses listing |
| `--json` | `false` | NDJSON progress + summary records |
| `--applied-by` | `$GOBRICKS_MIGRATE_APPLIED_BY` | Principal recorded in `migration.applied` audit events |
| `--git-sha` | `$GOBRICKS_MIGRATE_GIT_SHA` | Source commit SHA recorded in the audit event |
| `--pipeline-run-id` | `$GOBRICKS_MIGRATE_PIPELINE_RUN_ID` | CI/CD run ID recorded in the audit event |
| `--allow-insecure-scheme` | `false` | Allow `http://` base URLs for `--source-url` (dev/LocalStack only; bearer token would be cleartext) |
| `--verbose` / `-v` | `false` | Enable debug-level logging |
| `--timeout` | `0` (vendor default, 5m) | Per-tenant Flyway timeout override (e.g. `30m`); raise for large index builds/backfills |

The [migrator identity](#migrator-identity) has no flag, because no flag carries
a password. Set both `GOBRICKS_MIGRATE_MIGRATOR_USER` and
`GOBRICKS_MIGRATE_MIGRATOR_PASSWORD`, or neither; exactly one set is a startup
error naming the missing variable, and a set-but-empty value fails with
`migration.ErrInvalidMigratorIdentity` before any tenant is listed. It applies to
`migrate`, `validate` and `info`; `quiesce` opens its control plane with the
tenant secret's own credentials and ignores both variables.

`GOBRICKS_MIGRATE_SHARED_MIGRATOR` takes Go boolean forms (`true`, `false`,
`1`, `0`, …); an explicit `--shared-migrator` or `--shared-migrator=false` wins
over it, and with the flag passed the variable is not read at all. Otherwise an
unparseable value exits `2` before any tenant is listed. Each
refused tenant is a per-tenant failure, so a run with one exits `1`. `quiesce`
and `list` ignore both the flag and the variable. The flag is never inferred
from the migrator identity: database-per-tenant PostgreSQL with `public` in each
database is a legitimate shape it would refuse.

## CI/CD recipe (GitHub Actions, OIDC → AWS)

```yaml
name: migrate-tenants
on:
  push:
    branches: [main]
    paths:
      - 'migrations/**'

permissions:
  id-token: write   # OIDC for AWS auth
  contents: read

jobs:
  migrate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7

      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: arn:aws:iam::123456789012:role/gobricks-migrate
          aws-region: us-east-1

      - name: Install Flyway
        run: |
          set -euo pipefail
          # Flyway 13.x is distributed from Redgate's server — Maven Central
          # stopped publishing the self-contained -linux-x64.tar.gz mid-11.x.
          # Pin the SHA256 and verify before extracting (fail-closed) so a
          # tampered or swapped tarball aborts the job — never pipe curl|tar.
          # Keep in sync with .github/workflows/ci-v2.yml (source of truth for these pins).
          FLYWAY_VERSION=13.15.0
          FLYWAY_SHA256=6ffdf06dbc60f882a3dada2fc52df9d2a6d51f6978a1df4b41dff29c0624f564
          url="https://download.red-gate.com/maven/release/com/redgate/flyway/flyway-commandline/${FLYWAY_VERSION}/flyway-commandline-${FLYWAY_VERSION}-linux-x64.tar.gz"
          curl -fsSL "$url" -o flyway.tar.gz
          echo "${FLYWAY_SHA256}  flyway.tar.gz" | sha256sum -c -
          tar xzf flyway.tar.gz
          echo "$PWD/flyway-${FLYWAY_VERSION}" >> "$GITHUB_PATH"

      - name: Build go-bricks-migrate
        run: |
          cd tools/migration
          go build -o ../../go-bricks-migrate ./cmd/go-bricks-migrate

      - name: Apply migrations to every tenant
        env:
          GOBRICKS_MIGRATE_SOURCE_TOKEN: ${{ secrets.CONTROL_PLANE_TOKEN }}
          # The tenant secrets carry each tenant's runtime role, which has no DDL
          # rights; these two make Flyway connect as the migrator instead.
          GOBRICKS_MIGRATE_MIGRATOR_USER: ${{ secrets.MIGRATOR_USER }}
          GOBRICKS_MIGRATE_MIGRATOR_PASSWORD: ${{ secrets.MIGRATOR_PASSWORD }}
        run: |
          ./go-bricks-migrate migrate \
            --source-url https://control-plane.example.com/api \
            --aws-region us-east-1 \
            --flyway-config flyway/flyway-postgresql.conf \
            --migrations-dir migrations/postgresql \
            --json
```

## Library usage (in-process from your back-office)

The CLI's AWS Secrets Manager wrapper at `tools/migration/internal/awssm/`
lives under `internal/` and is not importable. Library callers implement the
`migration.SecretFetcher` function type themselves — typically a 30-line
adapter over the AWS SDK (or HashiCorp Vault, GCP Secret Manager, etc.):

```go
import (
    "context"
    "errors"
    "fmt"
    "os"

    "github.com/aws/aws-sdk-go-v2/aws"
    awsconfig "github.com/aws/aws-sdk-go-v2/config"
    "github.com/aws/aws-sdk-go-v2/service/secretsmanager"

    "github.com/gaborage/go-bricks/migration"
    httpsource "github.com/gaborage/go-bricks/migration/source/http"
)

// awsSecretFetcher is a public-API equivalent of the CLI's awssm package.
func awsSecretFetcher(ctx context.Context, region string) (migration.SecretFetcher, error) {
    awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
    if err != nil {
        return nil, err
    }
    sm := secretsmanager.NewFromConfig(awsCfg)
    return func(ctx context.Context, name string) ([]byte, error) {
        out, err := sm.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
            SecretId: aws.String(name),
        })
        if err != nil {
            return nil, fmt.Errorf("get secret %q: %w", name, err)
        }
        if out.SecretString != nil {
            return []byte(*out.SecretString), nil
        }
        return out.SecretBinary, nil
    }, nil
}

func RunReleaseMigrations(ctx context.Context) error {
    lister, err := httpsource.New("https://control-plane.example.com/api", httpsource.Options{
        BearerToken: os.Getenv("CONTROL_PLANE_TOKEN"),
    })
    if err != nil { return err }

    fetcher, err := awsSecretFetcher(ctx, "us-east-1")
    if err != nil { return err }

    provider := &migration.SecretsProvider{Fetch: fetcher}
    if err := provider.Validate(); err != nil { return err }

    fm := migration.NewFlywayMigrator(myCfg, myLogger)

    res, err := migration.MigrateAll(ctx, fm, lister, provider, migration.ActionMigrate, migration.MigrateAllOptions{
        Logger: myLogger,
        MigratorIdentity: &migration.MigratorIdentity{Username: migratorUser, Password: migratorPassword},
        Hook: func(r migration.TenantResult) {
            myLogger.Info().Str("tenant", r.TenantID).Dur("dur", r.Duration).Msg("tenant migrated")
        },
    })
    // An empty listing returns a nil error and an empty Failed(); only the
    // verdict says the run attempted nothing.
    if verdict := res.Verdict(); verdict != nil {
        return errors.Join(verdict, err)
    }
    return err
}
```

### Plugging in a non-AWS secret store

`migration.SecretFetcher` is a function type. Wire any store you already use:

```go
provider := &migration.SecretsProvider{
    Prefix: "vault/migrate/",
    Fetch: func(ctx context.Context, name string) ([]byte, error) {
        return myVaultClient.ReadJSON(ctx, name)
    },
}
```

## Running more than one migration tree

The defaults assume one tree per vendor: `flyway/flyway-<vendor>.conf` plus
`migrations/<vendor>/`. A second tree for the same vendor — for example a
control-plane tree applied once and a tenant tree applied to every tenant —
needs no extra API: give each tree its own `migration.Config`, copied from the
vendor defaults and overridden.

```go
fm := migration.NewFlywayMigrator(myCfg, myLogger)
defaults := fm.DefaultMigrationConfigForVendor("postgresql")

tenantTree := *defaults
tenantTree.ConfigPath = "flyway/tenant-postgresql.conf"
tenantTree.MigrationPath = "migrations/tenant/postgresql"

controlTree := *defaults
controlTree.ConfigPath = "flyway/control-plane-postgresql.conf"
controlTree.MigrationPath = "migrations/control-plane/postgresql"
controlTree.Audit.Target = "control-plane"
```

Run the tenant tree across the fleet through `BaseConfig`:

```go
_, err := migration.MigrateAll(ctx, fm, lister, provider, migration.ActionMigrate, migration.MigrateAllOptions{
    BaseConfig: &tenantTree,
    Logger:     myLogger,
})
if err != nil { // fail-fast: the first tenant failure stops the run and is returned here
    return err
}
```

> **Always set `ConfigPath` and `MigrationPath` together** (on the CLI,
> `--flyway-config` and `--migrations-dir`). `BaseConfig` is merged over the
> vendor defaults field by field, so supplying only `ConfigPath` silently pairs
> your conf with the default `migrations/<vendor>` directory. For the same
> reason, don't name a tree-specific conf `flyway-<vendor>.conf`: that basename
> is the vendor default, so a run that dropped the path still looks correct.

`BaseConfig` paths are used as given for every listed tenant, with no vendor
interpolation, so in a mixed-vendor fleet each run — library or CLI — needs a
tenant source that returns only the tenants of the vendor its tree targets.

Run a single-database tree with `MigrateFor`, `ValidateFor` or `InfoFor`. These
use the `Config` exactly as passed, with no merge — which is why the trees above
start from a copy of the defaults:

```go
controlDB, err := provider.DBConfig(ctx, "control-plane")
if err != nil {
    return err
}
if _, err := fm.MigrateFor(ctx, controlDB, &controlTree); err != nil {
    return err
}
```

`ValidateFor` and `InfoFor` take the same arguments and return only an error.

`Audit.Target` labels which tree a `migration.applied` event came from; when
empty it defaults to the database name. Set it on a single-database run only:
`BaseConfig.Audit.Target` gives every tenant's event the same label instead of
its database name (the Flyway target is unaffected), which is why `tenantTree`
leaves it empty.

On the CLI, `migrate`, `validate` and `info` accept the same path flags.
`--tenant` runs one database through the same credential lookup (with the
default source, the secret `<prefix>control-plane`):

```bash
# Tenant tree across the fleet
go-bricks-migrate migrate \
  --source-url https://control-plane.example.com/api \
  --aws-region us-east-1 \
  --flyway-config flyway/tenant-postgresql.conf \
  --migrations-dir migrations/tenant/postgresql

# Control-plane tree, one database
go-bricks-migrate migrate \
  --tenant control-plane \
  --aws-region us-east-1 \
  --flyway-config flyway/control-plane-postgresql.conf \
  --migrations-dir migrations/control-plane/postgresql
```

The CLI has no flag for `Audit.Target`; its events carry each database name.

## Decorating the config provider

`MigrateAll` resolves each tenant through its `database.DBConfigProvider`
before running Flyway for that tenant. Wrapping the provider is the supported
pre-Flyway seam; the CLI wraps its own provider the same way to validate each
resolved configuration.

```go
var ErrTenantRefused = errors.New("tenant refused by migration guard")

type guardedProvider struct {
    inner        database.DBConfigProvider
    allowedHosts map[string]bool
}

func (p guardedProvider) DBConfig(ctx context.Context, tenantID string) (*config.DatabaseConfig, error) {
    cfg, err := p.inner.DBConfig(ctx, tenantID)
    if err != nil {
        return nil, err
    }
    if cfg == nil {
        return nil, database.ErrNoDatabaseConfig
    }
    out := *cfg // copy: the inner provider may cache its document
    // Host is Flyway's target only for PostgreSQL discrete fields; refuse what it cannot judge.
    if out.Type != config.PostgreSQL || out.ConnectionString != "" || !p.allowedHosts[out.Host] {
        return nil, fmt.Errorf("%w: tenant %q", ErrTenantRefused, tenantID)
    }
    return &out, nil
}
```

Pass `guardedProvider{inner: provider, allowedHosts: map[string]bool{"tenants.db.internal": true}}`
to `MigrateAll` in place of `provider`. A decorator guards only the calls that
go through it: resolve a single-database `MigrateFor` target through the same
wrapper. The example judges `Host` only where Flyway targets it — a PostgreSQL
config with discrete fields, whose framework-built `-url=` outranks the conf
([ADR-085](adr_085_framework_owned_flyway_url.md)) — and refuses every other
shape. For Oracle the conf's `flyway.url` sets the target, so a guard that admits it
must validate that URL instead. `MigrateAll` itself refuses a tenant that still has a
`connectionstring` ([Connection-string tenants](#connection-string-tenants)); the
example's own check also covers a `MigrateFor` resolved through it.

What a decorator can do:

- Validate or overlay a tenant's coordinates, always on a copy. A decorator is
  not needed to run Flyway as a dedicated migrator role: use
  [`MigrateAllOptions.MigratorIdentity`](#migrator-identity) in process, or
  `GOBRICKS_MIGRATE_MIGRATOR_USER` / `GOBRICKS_MIGRATE_MIGRATOR_PASSWORD` on
  `go-bricks-migrate` ([#1694](https://github.com/gaborage/go-bricks/issues/1694)).
- Refuse a tenant. Flyway never starts for it, and the error lands in that
  tenant's `TenantResult.Err` wrapped with `%w`, so
  `errors.Is(r.Err, ErrTenantRefused)` holds on `res.Failed()` entries.

What it cannot do:

- Run anything after Flyway: it returns before Flyway starts.
  `MigrateAllOptions.Hook` observes each tenant's result afterwards but cannot
  change it.
- See which action is running. `DBConfig` receives only the context and tenant
  ID, so build a separate provider per action when the check differs.
- Mark a tenant "skipped". Any error it returns is a per-tenant failure, and
  under the default fail-fast mode the first one stops the run — in a parallel
  run that cancels other tenants' in-flight Flyway processes, leaving their
  schema state unknown. Set `ContinueOnError` whenever refusals are expected. The run-level outcome
  is reported by [`Verdict()`](#run-verdicts), not by this callback.

A caller that needs a pre/post protocol around Flyway — a lock held across its
own DDL and the Flyway run, say — should loop over tenants and call `MigrateFor`
itself. `MigrateAll` will not grow `Prepare`/`Finish` interceptor callbacks; see
[the rejected interceptor proposal](../.out-of-scope/migrateall-tenant-interceptor.md).

When the need is only a different secret-name grammar, no decorator is needed:
set `SecretsProvider.NameFor` (for example to compose `/env/platform/<id>/db`).
It replaces the default `Prefix + tenantID` composition, receives the tenant ID
already trimmed and checked by `multitenant.ValidateTenantID`, and is library-only; the CLI exposes
`--secrets-prefix`.

## Run verdicts

`MigrateAll`'s `Results` hold one row per tenant it **dispatched**. A listed tenant that the run
stopped before dispatching (context done, quiesce flag, fail-fast) has no row; its ID is in
`NeverDispatched`, and `Listed()` says how many IDs the lister returned. `res.Verdict()` classifies
the whole run ([ADR-115](adr_115_fleet_migration_run_verdict.md)):

| Verdict | When | Schema state | Operator action |
| --- | --- | --- | --- |
| `nil` (clean) | At least one tenant listed, every listed tenant dispatched, none failed | The action succeeded on every tenant (for a non-dry-run `ActionMigrate`, the fleet is at head) | Proceed |
| `migration.ErrFleetSplit` | At least one tenant dispatched, and at least one failed or was never dispatched | Mixed versions possible; a failed tenant's state may be unknown | Repair the failed tenants, then re-run; the never-dispatched IDs still need the new SQL. A tenant refused with `ErrDuplicateMigrationTarget` is untouched and needs a configuration fix, not a re-run ([Duplicate targets](#duplicate-targets)) |
| `migration.ErrNothingAttempted` | No tenant dispatched: empty listing, listing failure (nil result), context done or quiesce set before the first dispatch | Untouched | Fix the cause outside the database, then re-run |

A dispatched tenant that ends in `ErrFlywayTimeout` or `ErrFlywayCanceled` is a failure, not a
never-dispatched tenant: its schema state is unknown. The verdict does not replace `MigrateAll`'s
error, so check both.

The `go-bricks-migrate` CLI exits on the same three classes:

| Exit | Verdict | Meaning |
| --- | --- | --- |
| `0` | clean | Every listed tenant was dispatched and succeeded |
| `1` | `ErrFleetSplit`, or any run error | At least one tenant was dispatched and at least one failed or was never reached — or the run itself errored while the fleet stayed consistent. A tenant refused with `ErrDuplicateMigrationTarget` or `ErrMigratorIdentityUndeliverable` (once the CLI's go-bricks pin includes the check) is an exit-1 cause fixed by configuration, not a re-run |
| `2` | `ErrNothingAttempted` | No tenant was dispatched — empty listing, listing failure, unreadable tenant store, a credential provider that could not be built, a half-set `GOBRICKS_MIGRATE_MIGRATOR_USER`/`_PASSWORD` pair, an unparseable `GOBRICKS_MIGRATE_SHARED_MIGRATOR`, or a misuse (unknown flag, stray argument, flag combination that does not resolve). No schema was touched |

Exit `1` is reserved for a split fleet so a pipeline can trust it: every misuse exits `2`, because a
command that never ran dispatched nothing — an unknown command or flag, a stray argument, or a flag
combination that does not resolve, on any subcommand. `list` and `quiesce` follow the same rule: anything failing
before they do their work exits `2`, since nothing was attempted, and a failure of the work itself
exits `1`, carrying no fleet meaning. The boundary sits where each command starts working — `list`'s
setup is flag resolution and building the tenant source, its work is the listing call and printing
the result; `quiesce`'s setup runs through connecting to the control plane and constructing the
controller, its work is the `set`/`clear`/`status` operation. The record's `verdict` describes the FLEET and is derived
from the dispatch counts, so it never contradicts them; the exit code describes the RUN. The two
coincide except in one state — a parallel run whose every tenant was dispatched and succeeded still
returns the parent context's error, so the record reads `clean` while the process exits `1`. On the
exit-2 paths `listed` is what the run observed, and is 0 when the listing itself failed. Every
invocation that reaches `migrate`/`validate`/`info` emits exactly one summary record — text, or one NDJSON object under `--json` — the
exit-2 paths included, so a pipeline always has one record to parse:

```json
{"event":"summary","action":"migrate","verdict":"fleet_split","total":1,"listed":3,"attempted":1,"failed":1,"not_attempted":2}
```

A deploy gate that must never run against an unconsidered fleet treats `2` as a failure; an
environment that may legitimately hold zero tenants has to accept it explicitly.

## Operational notes

- **Idempotency**: Flyway tracks applied migrations in
  `flyway_schema_history`. Re-running `migrate` is safe.
- **Partial failures**: Default fail-fast halts after the first error so the
  failure is obvious. Use `--continue-on-error` when you'd rather see every
  failure at once (e.g., to triage).
- **Backwards compatibility**: The contract is versioned implicitly via the
  base URL. Breaking changes will be served at `/v2/tenants` with the existing
  `/tenants` kept on the v1 shape.
- **Observability**: ERROR-level lines from the CLI include the failing
  tenant ID and the resolved secret name to help with triage.
