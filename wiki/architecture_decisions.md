# Architecture Decision Records (ADRs)

This document serves as an index to all architectural decisions made during the development of the GoBricks framework. Each ADR documents a significant design choice, its context, alternatives considered, and consequences.

## Overview

Architecture Decision Records help us:

- Document **why** decisions were made, not just what was decided
- Understand the context and trade-offs of past decisions
- Onboard new developers with historical architectural context
- Avoid revisiting settled decisions without new information

## ADR Index

### [ADR-001: Enhanced Handler System Implementation](adr_001_enhanced_handler_system.md)

**Date:** 2025-09-12 | **Status:** Accepted

Type-safe HTTP handler system with automatic binding, validation, and standardized response envelopes. Introduces generic handler wrappers, comprehensive request binding via struct tags, and hierarchical error handling.

**Key Benefits:** Eliminates boilerplate, compile-time type safety, consistent API responses

---

### [ADR-002: Custom Base Path and Health Route Configuration](adr_002_base_path_and_health_routes.md)

**Date:** 2025-09-15 (amended 2026-12-12, ADR-188) | **Status:** Accepted

Configurable base paths for all routes and customizable health check endpoints. Implements RouteRegistrar abstraction with intelligent path handling and nested group support. Amended by ADR-188: with `server.sys.port` set, `/_sys/job` is served on the internal sys listener without the base path.

**Key Benefits:** Deployment flexibility, infrastructure compatibility, automatic path inheritance

---

### [ADR-003: Database by Intent Configuration](adr_003_database_by_intent.md)

**Date:** 2025-09-17 | **Status:** Accepted

Explicit database configuration requirement with no framework defaults. Database functionality only enabled when explicitly configured, supporting database-free applications.

**Key Benefits:** Deterministic behavior, clear intent, database-free application support

---

### [ADR-004: Lazy Messaging Registry Creation in ModuleRegistry](adr_004_lazy_messaging_registry.md)

**Date:** 2025-09-24 | **Status:** Superseded by [ADR-014](adr_014_slim_module_interface.md)

Lazy initialization of messaging registry to support context-aware dependency resolution in multi-tenant architecture. Used singleflight protection for thread-safe initialization; that protection moved to `messaging.Manager.EnsureConsumers()` under the `MessagingDeclarer` duck-typing pattern introduced by ADR-014.

**Key Benefits:** Maintains encapsulation, context-aware, supports multi-tenant modes

---

### [ADR-005: Type-Safe WHERE Clause Construction](adr_005_type_safe_where_clauses.md)

**Date:** 2025-09-27 | **Status:** Accepted

Compile-time safe WHERE clause construction replacing string-based API. Introduces type-safe filter methods (`f.Eq`, `f.Lt`, etc. on `FilterFactory`) with automatic Oracle identifier quoting.

**Key Benefits:** Eliminates Oracle quoting bugs, compile-time safety, clear responsibility boundaries

---

### [ADR-006: OpenTelemetry Protocol (OTLP) Log Export Integration](adr_006_otlp_log_export.md)

**Date:** 2025-10-10 | **Status:** Accepted

Unified observability with OTLP log export via io.Writer bridge pattern. Automatic trace correlation, dual-mode logging (action logs 100%, trace logs WARN+), and deterministic sampling.

**Key Benefits:** Unified observability stack, automatic correlation, production-ready sampling

---

### [ADR-007: Struct-Based Column Extraction](adr_007_struct_based_columns.md)

**Date:** 2025-10-28 | **Status:** Accepted

Reflection-based column extraction from struct tags with lazy caching. Eliminates column name repetition, provides vendor-aware quoting, and enables refactor-friendly queries.

**Key Benefits:** DRY principle, type safety, Oracle reserved word auto-quoting, sub-nanosecond performance

---

### [ADR-008: Database Testing with Interface Segregation](adr_008_database_testing_interface_segregation.md)

**Date:** 2025-01-10 | **Status:** Accepted

Interface segregation for database testing utilities, enabling 73% less boilerplate with fluent expectation APIs, multi-tenant support, and vendor-agnostic row builders.

**Key Benefits:** Simplified mocking, transaction tracking, partial SQL matching

Amended 2026-10-04 (#1652): the duplication-over-abstraction trade-off is superseded — `TestTx` and `TestSession` share one expectation machinery, and `AssertAllExpectationsMet` reports every unmet expectation across the pool, transactions and sessions. See [migrations.md](migrations.md) `[C72.16]`.

---

### [ADR-009: Consumer Worker Pool Concurrency with NumCPU × 4 Default](adr_009_consumer_worker_pool_concurrency.md)

**Date:** 2025-01-13 | **Status:** Accepted

Auto-scaling consumer worker pools with `NumCPU * 4` default, replacing single-threaded message processing for 20-30x throughput improvement.

**Key Benefits:** Automatic I/O-bound scaling, configurable concurrency, resource safeguards

---

### [ADR-010: Convert Panic-Based Validation to Error Returns](adr_010_panic_to_error_conversion.md)

**Date:** 2025-11-29 | **Status:** Accepted

Converts panic-based fail-fast validation to idiomatic error returns for SonarCloud reliability compliance (S8148), improving the reliability rating from C to A.

**Key Benefits:** S8148 compliance, idiomatic error handling, improved reliability rating

---

### [ADR-011: Redis Cache Backend with CBOR Serialization](adr_011_redis_cache.md)

**Date:** 2025-11-09 | **Status:** Accepted

Redis-backed caching with type-safe CBOR serialization, multi-tenant isolation via CacheManager, and automatic lifecycle management (LRU eviction, idle cleanup, singleflight). Breaking change: introduces `ModuleDeps` extension (`Cache` field) which is a breaking API change and may require dependent modules to be updated.

**Key Benefits:** Type-safe serialization, tenant isolation, production-safe defaults

---

### [ADR-012: Remove MongoDB Support](adr_012_remove_mongodb_support.md)

**Date:** 2026-02-06 | **Status:** Accepted

Complete removal of MongoDB support to focus exclusively on PostgreSQL and Oracle. Eliminates ~5,000 lines of code, document-oriented interfaces, and MongoDB driver dependency.

**Key Benefits:** Reduced complexity, smaller dependency tree, clearer framework scope

---

### [ADR-013: Interface Naming Conventions (S8196)](adr_013_interface_naming_conventions.md)

**Date:** 2026-03-11 | **Status:** Accepted

Renames interfaces to follow Go's idiomatic naming per SonarCloud rule S8196. Interfaces renamed for clarity across scheduler, app, database, messaging, server, and cache packages.

**Key Benefits:** Idiomatic Go naming, improved readability, SonarCloud compliance

---

### [ADR-014: Slim Module Interface + Remove Stutter](adr_014_slim_module_interface.md)

**Date:** 2026-03-16 | **Status:** Accepted

Slims the `app.Module` interface from 5 methods to 3, making `RegisterRoutes` and `DeclareMessaging` optional via `RouteRegisterer` and `MessagingDeclarer` interfaces. Removes stuttered framework module names (`OutboxModule` → `Module`, etc.).

**Key Benefits:** Interface Segregation, eliminates no-op methods, removes `//nolint:revive` suppression

---

### [ADR-015: Echo v4 to v5 Migration](adr_015_echo_v5_migration.md)

**Date:** 2026-04-06 | **Status:** Accepted

Migrates the HTTP framework foundation from Echo v4 to v5 (~92 files affected) to stay within the supported window, unlock `otelecho` v5 support, and align with the Echo ecosystem.

**Key Benefits:** Long-term Echo support, OpenTelemetry instrumentation upgrade path, ecosystem alignment

---

### [ADR-016: Database Session Timezone Configuration](adr_016_database_session_timezone.md)

**Date:** 2026-04-23 | **Status:** Accepted

Establishes a session-level timezone setting (default `UTC`) applied to every PostgreSQL/Oracle connection in the pool, eliminating cross-environment time-zone drift. Opt out with `database.timezone: "-"`.

**Key Benefits:** Deterministic `time.Time` round-trips across dev/staging/prod, pool-wide consistency, Oracle host-TZ leak closed

---

### [ADR-017: Standardize on `ToSQL()` Across All Query Builders](adr_017_insert_query_builder.md)

**Date:** 2026-05-01 | **Status:** Accepted

Introduces `types.InsertQueryBuilder` so `qb.Insert*` constructors return a go-bricks-owned interface exposing idiomatic `ToSQL()` (S8179) instead of the upstream `squirrel.InsertBuilder` with lowercase `ToSql()`. Aligns the INSERT surface with `Select`/`Update`/`Delete`.

**Key Benefits:** Consistent public API, S8179-compliant naming, removes docs-vs-code drift

---

### [ADR-018: Multi-Tenant Migration CLI](adr_018_multi_tenant_migration_cli.md)

**Date:** 2026-05-09 | **Status:** Accepted

Introduces `migration.MigrateAll` plus the `go-bricks-migrate` CLI (`tools/migration/`) so CI/CD can roll out new Flyway migrations to every existing tenant. Defines a pre-defined HTTP listing contract using the standard go-bricks `APIResponse` envelope and an AWS Secrets Manager naming convention (`gobricks/migrate/<tenant_id>`) for credentials. Reuses `database.DBConfigProvider` so the existing tenant-store abstraction works unchanged.

**Key Benefits:** Documented multi-tenant migration story, secrets-free listing API, library + CLI parity, framework module stays AWS-SDK-free.

---

### [ADR-019: Migration Audit-Event Delivery — OpenTelemetry-first with Pluggable Sink Override](adr_019_migration_audit_delivery.md)

**Date:** 2026-05-12 | **Status:** Accepted

Resolves issue #381. Migration audit events (`migration.applied`, `state.transitioned`, `quiesce.set/cleared`) emit via the existing OpenTelemetry seam by default (span + structured log record); compliance-grade durability is opt-in via a `migration.AuditRecorder` interface that fans out in parallel. Publishes a stable `ErrorClass` taxonomy so downstream alerting can pin on string identifiers.

**Key Benefits:** Zero-config audit for the majority of adopters, durable opt-in path for PCI/SOC 2 customers, schema consistency across both emission paths via a single `AuditEvent` struct.

---

### [ADR-020: Shared Oracle Container for Integration Tests with Per-Test Schema Isolation](adr_020_oracle_integration_test_container_reuse.md)

**Date:** 2026-05-12 | **Status:** Accepted

Resolves the investigation in issue #402. The `database/oracle` integration suite consumes ~80% of integration-test wall time (572s of ~700s) because every test starts a fresh Oracle container (31 sequential cold starts × ~18.5s = ~573s, matching the measurement to within rounding). Replaces the per-test container with one container per test binary execution, plus per-test schema isolation via `CREATE USER` / `DROP USER ... CASCADE`. PostgreSQL is out of scope (PG cold-starts in ~3s, so the same anti-pattern costs ~60s — not worth changing).

**Key Benefits:** ~55% Oracle suite reduction (~572s → ~250s), clears the 10-minute Go test timeout with comfortable headroom, makes test isolation an explicit grep-able contract, unblocks future `t.Parallel()` adoption.

---

### [ADR-021: Provisioning State Machine — Diverge on the Model, Mirror the Patterns](adr_021_provisioning_state_machine.md)

**Date:** 2026-05-13 | **Status:** Accepted

Resolves issue #379. Per-tenant provisioning state machine with durable, crash-recoverable persistence (`pending → schema_created → role_created → migrated → seeded → ready`, with `cleanup → failed` branches). New `migration/provisioning/` package borrows the engineering patterns from `outbox/` (vendor-pluggable Store, bundled DDL, in-memory mock under `testing/`) but diverges on the data model: outbox is a fire-and-forget event queue; provisioning is a finite-state graph with blocking transitions and per-tenant scope. Rejects the alternatives of sharing storage tables, the Store interface, or extending the outbox package because the consumer APIs and table shapes don't overlap.

**Key Benefits:** Focused consumer surface, no outbox-side churn, mirrored patterns make adding new vendors cheap (Oracle equivalent follows the outbox-Oracle precedent under #385), the state transitions are durably auditable for #382's pending events.

---

### [ADR-022: Environment Policy — Free-Form `app.env` with Predicate-Based Branching](adr_022_env_policy.md)

**Date:** 2026-05-14 | **Status:** Accepted

Resolves issue #435. Replaces the strict `{development, staging, production}` allowlist in `config.validateApp` with a format check (lowercase alphanumeric + hyphen, ≤32 chars). Behavior switches in the framework's six call sites move from string equality against `EnvDevelopment` / `EnvProduction` to predicates (`config.IsDevelopment` / `config.IsProduction`) backed by documented alias maps (`{development, dev, local}` / `{production, prod, prd}`). Consumer projects can now use their own env conventions (e.g. `local/tst/stg/prd`) without forking the validator. Eliminates a latent dead-code path in `server/env.go` and the duplicated inline alias logic in `app/app.go`'s bootstrap logger.

**Key Benefits:** Org-specific naming conventions accepted out of the box, behavior switches read intent (`IsDevelopment()`) rather than enum equality, alias treatment is uniform across CORS + migration + handler call sites, format check still catches structural typos (uppercase, spaces, garbage).

---

### [ADR-023: Scheduler Timezone Configuration](adr_023_scheduler_timezone.md)

**Date:** 2026-06-02 | **Status:** Accepted

Adds `scheduler.timezone`, a single config field applied scheduler-wide via
gocron's `WithLocation`, mirroring the `database.timezone` contract from ADR-016
(default UTC, `"-"` opt-out for host-local, IANA-validated, fail-fast). Resolves
the absence of any timezone knob for scheduled jobs and removes the vestigial
`ScheduleConfiguration.Timezone` field. Breaking: an unset zone now means UTC
instead of host-local.

---

### [ADR-024: Flat-Smushed Config Keys (Underscore-Free for Env Reachability)](adr_024_config_key_flatsmush.md)

**Date:** 2026-06-05 | **Status:** Accepted

Renames 21 snake_case koanf leaf keys (e.g. `log.sensitive_fields`,
`keystore.secret_min_length`, `outbox.batch_size`) to the framework's
flat-smushed convention (`log.sensitivefields`, …). The env loader maps `_`→`.`
(koanf nesting), so underscored leaf keys were silently unreachable from
environment variables — the value landed at an orphan path and the default won.
Only struct tags change; Go field names are unchanged. A `Config`-tree reflection
test enforces underscore-free koanf tags so the bug class cannot recur. Breaking:
old snake_case YAML/env keys fall back to defaults.

---

### [ADR-025: Connection Pool Idle Connections Default to Track Max](adr_025_pool_idle_tracks_max.md)

**Date:** 2026-06-06 | **Status:** Accepted

Changes the default for `database.pool.idle.connections` from a fixed `2` to
tracking `database.pool.max.connections` (default 25). A fixed idle of 2 against a
max of 25 made the pool churn physical connections (TCP+TLS+auth) under sustained
load — profiling showed p95 16.25→1.46 ms and errors 8.15%→0% once idle tracked
max. `database/sql` caps idle at max, so the change is safe; an explicit idle
value still wins. Centralized in `applyConnectionCountDefaults` (called from `applyDatabasePoolDefaults`, covers PostgreSQL,
Oracle, named, and per-tenant DBs); effective pool settings are now logged at
startup. Behavioral change: idle footprint rises (notably per-tenant) and idle
metrics report max rather than 2.

**Key Benefits:** Eliminates connection churn, removes a class of connection-establishment errors, makes effective pool config observable

---

### [ADR-026: Zero-Overhead Request Path When Observability and Logging Are Disabled](adr_026_zero_overhead_request_path.md)

**Date:** 2026-06-06 | **Status:** Accepted

Makes the default-config request path genuinely allocation-free when features are
off, by gating on explicit booleans rather than the OTel no-op providers (which
are non-nil, so the framework was building and discarding span/metric attributes
on every DB query and HTTP request). Gates DB tracking (process-global flag set at
bootstrap) and the OTel HTTP middleware (explicit `SetupMiddlewares` param); adds
`logger.LogEvent.Enabled()` to short-circuit the per-request action log at disabled
levels; consolidates four counter `WithValue`s into one struct and two request
clones into one via `RequestEnrich`; adds `server.gzip.minlength` (default 1024).

**Breaking:** `logger.LogEvent` gains `Enabled()`; `server.SetupMiddlewares` gains
an `observabilityEnabled` param; gzip default 1024; standalone `database`-package
consumers must call `database.SetObservabilityEnabled(true)`.

**Key Benefits:** True zero overhead when observability/logging disabled, fewer per-request allocations, honest no-op contract

---

### [ADR-027: Wire `database.tls.cert/key/ca` Into the Drivers (Fail Closed on Oracle)](adr_027_database_tls_material.md)

**Date:** 2026-06-10 | **Status:** Accepted

`TLSConfig.cert/key/ca` were advertised but never consumed: the PostgreSQL DSN emitted
only `sslmode`, so `mode: require` + `ca:` was encrypted-but-unauthenticated (MITM-able)
and mTLS was impossible; Oracle ignored TLS entirely. PostgreSQL now wires
`sslrootcert`/`sslcert`/`sslkey` (all values `quoteDSN`-quoted, which also closes an
unquoted-`sslmode` DSN-injection vector); Oracle rejects `database.tls.cert/key/ca` at
config validation (tcps/wallet not implemented) rather than silently dropping it.

**Breaking:** a PostgreSQL deployment relying on the silent unauthenticated downgrade now
upgrades to CA verification (a wrong/missing CA now fails the connection); an Oracle
config that set `database.tls.cert/key/ca` now fails validation at startup.

**Key Benefits:** TLS material is actually honored (server auth + mTLS), no silent security degradation, fail-closed on the unsupported vendor

---

### [ADR-028: PostgreSQL `BuildUpsert` Binds Update Values (Parity With Oracle MERGE)](adr_028_pg_upsert_binds_update_values.md)

**Date:** 2026-06-10 | **Status:** Accepted

`BuildUpsert` takes separate insert/update value maps; Oracle's MERGE bound both, but the
PostgreSQL path emitted `DO UPDATE SET col = EXCLUDED.col`, silently ignoring the caller's
update values (updated to the *insert* value) and breaking update columns absent from the
insert set (`EXCLUDED.<not-inserted>`). PostgreSQL now binds the update values as
parameters (`col = $N`, numbered after the insert placeholders), matching Oracle.

**Breaking:** the generated SQL changes (`EXCLUDED.col` → `$N`); runtime behavior changes
only when update values differ from insert values (or an update column is absent from the
insert) — those now apply the caller's intended value.

**Key Benefits:** PostgreSQL/Oracle upsert parity, no silent data divergence, update-only columns work

---

### [ADR-029: Graceful Shutdown Phase Ordering (Stop Inbound Work Before Teardown)](adr_029_graceful_shutdown_order.md)

**Date:** 2026-06-10 | **Status:** Accepted

`App.Shutdown` tore down modules **first**, while the HTTP server was still serving and AMQP
consumers were still delivering — so in-flight handlers ran against already-shut-down modules
(shutdown-window panics). Reordered to stop inbound work first: **server → consumers →
modules → observability → closers**, with a new additive
`Manager.StopConsumers()` that quiesces consumers (idempotent) without closing connections.
Superseded in part by [ADR-067](adr_067_lifecycle_slots.md): the manager-cleanup-loop phase is
gone — each manager stops its own sweep in `Close()`, which the closers still run last.
Amended 2026-08-29: the observability phase is best-effort — its failures are warned, never
folded into the error `App.Run()` returns (#1225). Amended 2026-09-30 (breaking):
`StopConsumers(ctx)` joins the consumer supervisors within the caller's deadline, capped at 5s;
`Close()` joins within the 5s cap alone (#1685). Amended 2026-12-08: the observability phase
flushes and shuts down the trace, meter and logger providers concurrently, each with the caller's
whole context, so one signal's dead collector no longer costs the others their flush; until
2026-12-09, `Shutdown` followed the flush on the same context. Amended 2026-12-09 (breaking): the
observability phase makes one `Provider.Shutdown` call, bounded by `observability.shutdown.timeout`
(5s default), which the caller's context can shorten but never lengthen ([C75.11]).

**Behavioral change (not an API break at adoption; the 2026-09-30 amendment is breaking, [C70.14]):** the framework stops admitting new HTTP requests and
AMQP deliveries before modules are torn down (consumers were cancelled, not synchronously
joined, until the 2026-09-30 amendment made the stop join them within its window); no application
code had to change.
`messaging.Manager.StopConsumers()` was additive at adoption; it now takes a context (breaking, [C70.14]).

**Key Benefits:** No shutdown-window panics, in-flight work drains against live modules, consumer-quiesce hook

---

### [ADR-030: `PoolKeepAliveConfig.Enabled` Is Optional (`*bool`) So an Explicit `false` Is Honored](adr_030_keepalive_enabled_optional.md)

**Date:** 2026-06-16 | **Status:** Accepted

`PoolKeepAliveConfig.Enabled` was a plain `bool`, and `applyDatabasePoolDefaults` flipped it
back to `true` whenever `Interval` was zero — so the natural opt-out (`enabled: false` with
`interval` unset) was silently overridden and keep-alive ran anyway (M5). A `bool` can't tell
"absent" from "explicit false." Changed to `*bool` (nil → default true; `&true`/`&false` →
honored, independent of `Interval`), with a nil-safe `IsEnabled()` reader consumed by both
vendor connection layers.

**Breaking:** `PoolKeepAliveConfig.Enabled` is now `*bool` — direct struct construction must
use a `*bool` and reads must go through `IsEnabled()`. YAML/env config is unchanged.

**Key Benefits:** Explicit `enabled: false` is honored regardless of interval, nil/true/false are distinguishable, no silent re-enable

---

### [ADR-031: Validate Direct-String Identifier Arguments in the Query Builder (Close M9 SQL Injection)](adr_031_query_builder_identifier_validation.md)

**Date:** 2026-06-16 | **Status:** Accepted

The query builder's direct-string APIs (`From`, the JOIN family, `OrderBy`, `GroupBy`, `Set`, `SetMap`,
`DeleteQueryBuilder.OrderBy`) interpolated their string identifier arguments directly into the SQL, with
quoting applied **only for Oracle** — the PostgreSQL/default branch returned the argument verbatim. A
user-controlled identifier passed to one of
these APIs on PostgreSQL was therefore a SQL-injection vector (M9): `.OrderBy("name; DROP TABLE users--")`
was interpolated as an executable second statement. These identifier args are now validated against a safe
grammar (simple/qualified identifier, optional inline alias for `From`, optional `ASC/DESC [NULLS FIRST|LAST]`
for clauses) on **all vendors** before interpolation; violations surface as a `ToSQL()` error (never a panic).
Valid identifiers on PostgreSQL stay **unquoted** to avoid a case-folding regression.

**Breaking:** Identifiers outside the grammar — notably SQL **function expressions** passed as plain strings to
`OrderBy`/`GroupBy` — now error from `ToSQL()` and must move to `qb.Expr()`/`Raw()`.

**Key Benefits:** Closes the M9 injection vector on both vendors, no PostgreSQL case-folding regression, forces computed expressions through the annotated `Expr()`/`Raw()` escape hatch

---

### [ADR-032: Lease/Refcount Per-Tenant Resource Handles to Close the Eviction-While-In-Use Race](adr_032_lease_refcount_tenant_handles.md)

**Date:** 2026-06-17 | **Status:** Accepted

The per-tenant resource managers (`cache.CacheManager`, `database.DbManager`, `messaging.Manager`)
handed out the raw handle from `Get()`/`Publisher()` and later `Close()`d that same handle from LRU
eviction or idle cleanup with **no reference counting** — so a handle could be closed while a request
that obtained it was still mid-operation (M3, issue #606; PR #605 was the non-breaking mitigation).
The managers now **reference-count** each entry: `Get()`/`Publisher()` return `(handle, ReleaseFunc, error)`,
eviction/idle-cleanup **detach** an entry immediately but **defer its `Close()` until the last lease is
released**, and a brand-new entry carries a **seed lease** so concurrent eviction/`Remove` can only detach
(never close) it during the acquisition window. A private `internal/leasescope` package carries a per-unit
lease scope in `context.Context`; the framework installs it at three seams (HTTP `RequestEnrich`, message
`delivery.Run`, scheduler `runJobBody`), its fan-out jobs install their own per-tenant scope, and the
per-tenant accessors register each lease there — so **`deps.DB/Cache/Messaging` and `ResourceProvider` are
unchanged and applications do not change**.

**Breaking:** the raw managers' `Get()`/`Publisher()` return types gain a `ReleaseFunc` (third return).
Direct callers must capture and invoke it; unscoped contexts release immediately (non-leaking, unprotected).

**Key Benefits:** An in-use handle is never closed — the M3 race is closed on every concurrent multi-tenant path (HTTP, consumers, jobs, outbox relay, inbox); no application-facing API change; robust under heavy eviction/`Remove` churn via the seed-lease hand-off

Amended 2026-10-04 (#1866): `multitenant.ForEachTenant` runs a tenant-sweeping job's work in one fresh
scope per tenant; the scope itself stays private.

---

### [ADR-033: Bounded Publish Retries + Status-Driven Outbox Dead-Lettering](adr_033_outbox_retry_count_status_parking.md)

**Date:** 2026-06-30 | **Status:** Accepted

The outbox relay's per-row `retry_count` stayed frozen under negative conditions (broker down,
missing exchange) even though the relay logged that it was "retrying". Two defects: (1)
`AMQPClientImpl.PublishToExchange` retried in an **unbounded loop** whose counter was only logged,
never a ceiling — and the relay calls it with a deadline-free context, so it never returned to run
`MarkFailed`; (2) the relay **early-returned** when the broker was not ready, skipping the whole
batch. The fix bounds the publish loop (`messaging.reconnect.maxpublishattempts`, default 5) so it
always returns a **classifiable** error (new `ErrPublishRetriesExhausted` / `ErrPublishNacked` /
`ErrPublishConfirmTimeout` sentinels, wrapping the last cause), and reworks the relay to advance
`retry_count` on **every** failed attempt — including a full outage (outage fast-path) — under a
per-record `outbox.publishtimeout` (default 60s). Parking is decoupled from the counter:
`FetchPending` is status-gated only, and a new `MarkDeadLettered` sets `status = 'failed'` **only for
poison (undecodable headers) at `MaxRetries`** — a broker NACK is transient and a missing exchange
surfaces as a NACK, so both are connectivity and never park, meaning neither an outage nor a
recoverable broker fault can exhaust a healthy event. Shutdown/cancel does not count. No DB schema
migration.

**Amended (2026-08-29):** poison gains a second class — a publish refused with
`messaging.ErrInvalidPublishDestination` (a destination past the AMQP shortstr limit) is
message-intrinsic, so it parks at `MaxRetries` instead of retrying forever; and the bound moved to
the source, where `outbox.Publish` runs the exported `messaging.ValidatePublishDestination` before
the INSERT and `Init` refuses an over-long `outbox.defaultexchange` (#1229, `[C61.19]`).

**Breaking:** `PublishToExchange` returns after `maxpublishattempts` instead of looping forever
(observable to every publisher); the `outbox.Store` interface changed (`FetchPending` drops its
`maxRetries` param, gains `MarkDeadLettered`).

**Key Benefits:** the reported frozen-`retry_count` bug is fixed and operator-visible during outages; genuine poison becomes a visible `status = 'failed'` row instead of lingering `pending`; a prolonged broker outage can never permanently park healthy events; one stuck record can no longer starve the relay batch

---

### [ADR-034: Echo-Free Boundary Types](adr_034_echo_boundary_types.md)

**Date:** 2026-06-30 | **Status:** Accepted

> *Numbering note: ADR-033 is reserved for a concurrent change (outbox retry-count, PR #626) landing in parallel; this echo-boundary ADR took the next free number, 034.*

Resolves issue #623. Wraps every remaining `github.com/labstack/echo/v5` leak on the
public surface behind go-bricks boundary types while Echo stays the unchanged engine
inside `server/`. Introduces a flat `server.MiddlewareFunc func(c HandlerContext, next func() error) error`
and an untyped `server.Handler func(c HandlerContext) error`; replaces the
`HandlerContext.Echo` field with stdlib-typed accessors (`RequestContext()`,
`Request()`, `SetRequestContext()`, …); makes `RouteRegistrar` echo-free (drops the
`echo.RouteInfo` return); removes `ServerRunner.Echo()`, adds `RootGroup()`, and
retypes `RegisterReadyHandler` to `server.Handler`. `scheduler.CIDRMiddleware`, the
framework middleware-constructor class (call sites unchanged), `SkipperFunc`, and
`EscalateSeverity` all move to go-bricks types. Big-bang removal (no `// Deprecated:`).

**Breaking:** all six echo leak classes are removed from the consumer surface; custom
middleware moves to the flat shape and `HandlerContext.Echo` field accesses move to accessors. The
typed handler hot path stays echo-direct via an unexported `addEcho` seam (ADR-026
preserved); only middleware routes pay a bounded +1 baton alloc. Amended by ADR-133:
`NewHandlerContextForTest` takes `...TestContextOption`, and `NewHandlerContextForTestWithOptions`
is removed; amended by ADR-165: the option type is now the sealed `TestContextSeeder`.
Amended by ADR-166: the scope note that kept `SetupMiddlewares` exported is closed, and `WrapHandler`'s
`echo.HandlerFunc` return is the one remaining `echo.*` type on the consumer surface.

**Key Benefits:** No `echo.*` symbol on the consumer path, downstream services decoupled from Echo's version, security improvement (no spoofable `RealIP()` accessor), uniform flat middleware shape

---

### [ADR-035: Route Template and Path-Parameter Accessors on HandlerContext](adr_035_route_template_path_params.md)

**Date:** 2026-07-02 | **Status:** Accepted

Resolves issue #633. ADR-034's accessor set was scoped to "what handlers actually use
today" without checking capability parity against `echo.Context` — the matched route
template (`Path()`), ordered path parameters (`PathValues()`), and path-parameter
mutation (`SetPathValues()`) were dropped by silent omission, breaking template-keyed
registries, positional param substitution, and query-param→path-param promotion
middleware. Adds `RouteTemplate() string`, `PathParams() []PathParam` (defensive copy —
echo's `PathValues()` aliases the pooled context's backing array), and
`SetPathParams([]PathParam)` (always passes echo a non-nil `PathValues`; echo v5.2.1
panics on nil) plus the neutral `PathParam{Name, Value}` struct, delegating through the
unexported `echoContext()` hatch. Mutation had **no** public channel (`Set()`/
`SetRequestContext()`/stdlib `SetPathValue()` are all invisible to `Param()` and the
`param:"x"` binder), and blessing `Request().Pattern` for the template would re-couple
consumers to unpromised engine behavior. Purely additive — apidiff green, minor
v0.46.0, `feat(server):` not `feat!:`.

**Key Benefits:** Template-keyed registries, positional substitution, and param-rewriting middleware work through a supported vendor-neutral surface; no `reflect`+`unsafe` hacks against the escape hatch; echo's pooled-aliasing and nil-panic gotchas absorbed at the boundary

---

### [ADR-036: Module-Contributed Global Middleware](adr_036_global_middleware.md)

**Date:** 2026-07-05 (amended 2026-11-10, #2306) | **Status:** Accepted

Adds an optional duck-typed module interface `GlobalMiddlewareRegisterer` (mirroring
`RouteRegisterer` / `MessagingDeclarer`) so a module can contribute app-wide middleware —
canonically an auth gate — that runs once per request, after tenant resolution, before
handlers, and cannot be skipped per-route. The framework collects implementers after
`Init()` and registers them once on the **raw root echo chain** (`s.echo.Use`, not a group:
root `Use` recompiles the global chain and applies to every request regardless of
route-registration order, dissolving echo's group-scoping/order trap) via a new
`*server.Server.RegisterGlobalMiddleware`, wrapping each with the health/ready probe skipper.
The app invokes it through an optional type assertion, leaving the exported `ServerRunner`
interface byte-identical — purely additive, apidiff green, `feat:` not `feat!:`. Documented
limitations: runs after rate-limiting and before JOSE body decryption (header/token/tenant
auth only), and emits the standard envelope on raw-response routes. Amended by ADR-164: startup
refuses global middleware beside a tenant-owned route family, whose routes the root tenant seat
skips; after `Start`, `TenantOwnedGroup` panics, as does `RegisterGlobalMiddleware` beside a
family. So the after-tenant-resolution guarantee holds in every binary that passes the startup
check, except on the framework's `/_sys` and debug routes, which the seat skips under a
path-reading resolver (amended by ADR-169), so global middleware sees no tenant there. check. Reversed in part by ADR-170 (2026-11-03): under a path-reading resolver, a path tenant the
store does not hold is never written, so global middleware runs with no tenant in context and the
handler adapter answers 400 afterwards.

**Key Benefits:** Un-skippable app-wide auth/audit gates with the tenant already resolved (on every consumer route); single framework-controlled registration (no per-module duplication or order-fragility); no change to the `ServerRunner` contract

---

### [ADR-037: Minimum Database Password Length](adr_037_min_database_password_length.md)

**Date:** 2026-07-10 | **Status:** Accepted

Rejects a non-empty database password shorter than `config.MinDatabasePasswordLength` (8) at two boundaries: `config.Validate` (static config — fail-fast at startup) and the migrate path (`FlywayMigrator.runFor` → `ErrDatabasePasswordTooShort`, covering per-tenant configs that never pass through `config.Validate`). Closes the ADR-019 audit false-negative from #674, where a short-password migration's output was suppressed and audited as `Outcome=failed` even on success. Empty passwords (trust/IAM auth) are exempt. `migration.redactPassword`'s `minRedactablePasswordLength` is single-sourced from the new exported constant.

**Key Benefits:** Closes the migration audit false-negative for single- and multi-tenant paths; a clear startup / pre-flight error (never echoing the password) instead of a suppressed-output false failure; a single-sourced password-length floor.

---

### [ADR-038: Require Explicit Opt-In for Dev-Permissive CORS](adr_038_cors_dev_wildcard_opt_in.md)

**Date:** 2026-07-12 | **Status:** Accepted

Requires `CORS_DEV_WILDCARD=true` (raw process env, alongside `config.IsDevelopment(appEnv)`)
before `server/cors.go` grants the reflect-any-origin + `AllowCredentials=true` dev posture.
Without the flag, a development-alias (or koanf-defaulted) `APP_ENV` now fails closed exactly
like neutral and production envs — eliminating the *accidental* wildcard-by-omission default
that PR #696's WARN only made loud, not safe (a deployment that explicitly ships the flag with
an unset `APP_ENV` still gets the wildcard; the residual risk becomes a deliberate, grep-able,
named action). The flag is inert outside `config.IsDevelopment`
(a non-dev env with the flag set still fails closed, with a WARN noting it's ignored), and
unparseable values are treated as false with a WARN. Amends the CORS paragraph of
[ADR-022](adr_022_env_policy.md).

**Key Benefits:** Forgetting `APP_ENV` in a real deployment now fails CORS closed instead of
granting the most permissive posture available; the opt-in follows the existing raw-env
`CORS_ORIGINS` precedent rather than a committable Koanf config key; the containment property
(flag never weakens non-dev envs) is test-proven.

---

### [ADR-039: Require an Explicit Composite Tenant Resolver Order](adr_039_composite_resolver_order.md)

**Date:** 2026-07-14 | **Status:** Accepted

Makes `multitenant.resolver.order` **required** for `type: composite` — there is no implicit
default, and a composite config without it fails `config.Validate` at startup. Replaces the
hardcoded header → subdomain → path order, under which the `header` sub-resolver (the only one
that participates with zero configuration — it always exists and defaults to `X-Tenant-ID`)
unconditionally preempted whatever source the operator had explicitly configured, with no knob to
change it. All three sources are caller-written (the URL path is authored by the caller; `Host` is
itself a request header, constrained only if the ingress pins it), so no ordering makes any of them
trustworthy — and both candidate defaults silently harm a real population: header-first lets a
caller-supplied header override an explicitly-configured subdomain/path scoping, while a
subdomain-first default would silently escalate gateway-fronted deployments whose gateway owns
`X-Tenant-ID`. The framework therefore refuses to guess. `config.DefaultResolverOrder()` is demoted
to the *recommended* order (`[subdomain, path, header]`) plus a last-resort fallback in
`server/middleware.go` for configs that bypassed `config.Validate()` (preventing a fail-open
zero-sub-resolver composite). Validation rejects unknown/duplicate entries, `order` on a
non-composite type, and an order naming an unconfigured sub-resolver (`path` needs `path.segment`;
`subdomain` needs a real `domain`). Amended by ADR-164: the root tenant seat, and so the composite
chain, does not run on a tenant-owned route family's routes; the obligations hold for every route
the seat still serves. Amended by ADR-185: the fallback is removed, and a multitenant server whose
resolver cannot be built refuses to start.

**Key Benefits:** Precedence becomes an explicit operator decision instead of an unverifiable
framework bet on the deployment's edge topology; the zero-config header sub-resolver no longer
silently outranks an explicitly-wired subdomain/path; fails fast at startup with the env var, YAML
key, and both candidate orders in the error. Tenant resolution remains *identification, not
authorization* — the deployment still owes `Host` validation at the ingress, header stripping at
the gateway, and an entitlement check on the resolved tenant.

---

### [ADR-040: Forward Declaration `Args` to the Broker on Queue/Exchange/Binding Declares](adr_040_declaration_args_passthrough.md)

**Date:** 2026-07-17 | **Status:** Accepted

Appends a trailing `args map[string]any` parameter to `AMQPClient.DeclareQueue` /
`DeclareExchange` / `BindQueue` and forwards it to amqp091 at every implementation
(`AMQPClientImpl`), pass-through (`tenantAwarePublisher`), and replay call site
(`Registry.DeclareInfrastructure`). `QueueDeclaration.Args`, `ExchangeDeclaration.Args`, and
`BindingDeclaration.Args` were already deep-copied on registration and folded into the topology
hash, but `AMQPClientImpl` hardcoded a `nil` arguments table at the one place that talks to the
broker — silently discarding them. That meant handler errors/panics (which nack without requeue
by design) dropped messages permanently with no `x-dead-letter-exchange` escape hatch, and a
service could never attach to an ops-provisioned queue declared with `x-queue-type=quorum` or any
other broker argument, since RabbitMQ's declare-equivalence check would fail with `406
PRECONDITION_FAILED`. A deliberate, compile-time-enforced breaking change over the rejected
alternatives of parallel `...WithArgs` methods (equally apidiff-incompatible, and leaves the dead
field live) or a struct-based signature reshape (the scalar AMQP fields are stable; `Args` is
already the extensible unit).

**Key Benefits:** Closes a silent, permanent message-loss path (nacked-without-requeue deliveries
can now be parked via `x-dead-letter-exchange` instead of dropped); unblocks attaching to
operator-provisioned queues whose arguments must match at declare time; topology hash and actual
broker state agree again since `Args` now reaches both.

---

### [ADR-041: Shared (Control-Plane) Ledger Tenancy for Outbox/Inbox](adr_041_shared_ledger_tenancy.md)

**Date:** 2026-07-23 | **Status:** Accepted

Adds `outbox.tenancy` / `inbox.tenancy` (`"per-tenant"` default, unchanged; or `"shared"`) so a
**pool-model** deployment (one shared database, `multitenant.enabled: true` only for HTTP tenant
resolution) can use the outbox/inbox with one control-plane ledger, relayed in a single pass,
instead of the per-tenant fan-out the #581 guards otherwise require enumerable tenants for. Shared
mode resolves resources via the empty key (`""`) — the same key the built-in store already maps to
the root `database:`/`messaging:` blocks, unreachable from HTTP tenant resolution. No new public
`ModuleDeps` resource accessors: the two ledger modules receive the shared resolvers via an
unexported duck-typed setter (`sharedResolverSetter`, mirroring the existing `declarationSetter`
precedent), injected by `App.RegisterModule` before `Init` runs. Shared-mode outbox publishes
**require** a framework-originated transaction (`RunInSharedTx` + an opaque `sharedTx` marker type,
exposed to applications via `app.SharedTxRunner`) — `dbtypes.Tx` cannot otherwise be verified to
target the control-plane database, so a docs-only contract would reintroduce the exact silent-loss
class the #581 guards exist to prevent. Consumers on the shared broker are explicitly out of scope
(publisher-only). Additive-only; default tenancy behavior is byte-for-byte unchanged.

**Key Benefits:** Unblocks a legitimate topology (#758) that previously had no supported mode short
of disabling the outbox or a decorative static-tenant config lie — which was itself
attacker-reachable via a guessable `X-Tenant-ID`; `RunInSharedTx`'s marker enforcement makes
ledger/business co-location a build-time-adjacent guarantee instead of an operator-trust
convention; zero behavior change for every existing per-tenant/single-tenant deployment.

---

### [ADR-042: Server TLS Listener (Client Verification Deferred)](adr_042_server_tls.md)

**Date:** 2026-07-27 | **Status:** Accepted

Adds `server.tls.*` (`enabled`, `certfile`/`certvalue`, `keyfile`/`keyvalue`, `minversion`) so
`server.Start()` can serve HTTPS via Echo's `StartConfig.TLSConfig`, which go-bricks never
populated. PEM material loads through the same `internal/secretfile` guards the httpclient TLS
loader uses; TLS 1.2 is the floor; bad or unreadable material fails `Start()` fast rather than
degrading to plaintext. HTTP/1.1-only by design — advertising `h2` without the h2 server wired
(echo's `StartTLS`, which go-bricks does not use) would break handshakes. Client-certificate
verification was split out to a gated follow-up: an infrastructure review found every named
deployment sits behind an ALB that already terminates partner mTLS at the edge, so app-side
verification activates only once a deployment terminates partner TLS at the app itself
(NLB/static-IP ingress) — no such deployment exists yet. No raw `*tls.Config` escape hatch; the
framework owns the listener's posture. Additive-only; the zero value leaves every deployment on
plaintext, unchanged. Amended by ADR-130: client-certificate verification shipped as
`server.tls.clientauth`.

**Key Benefits:** Closes the config-surface gap ADR-034's engine seal created (a consumer could no
longer add TLS from outside); covers the ALB→target encryption-in-transit hop and any deployment
without an edge proxy; keeps the deferred mTLS half gated on a real deployment need instead of
shipped speculatively.

---

### [ADR-043: ALB Forwarded-Client-Cert Identity Middleware (`X-Amzn-Mtls-*`)](adr_043_forwarded_client_cert.md)

**Date:** 2026-07-27 | **Status:** Accepted

Adds `server.forwardedclientcert.*` (`enabled`, `require`) so a config-gated middleware can
parse ALB verify-mode `X-Amzn-Mtls-Clientcert-*` headers (`-Subject`, `-Issuer`,
`-Serial-Number`, `-Leaf`) and expose a typed `ForwardedClientCert` identity via
`ForwardedClientCertFromContext` — identification, not authorization (ADR-039's stance).
`-Leaf` is percent-encoded with `+=/` left literal per AWS's docs, so `url.PathUnescape` is
the correct decoder (`url.QueryUnescape` would corrupt a literal `+` into a space).
`Require` rejects (401) when both `-Subject` and `-Serial-Number` are absent, or when any
one of the four headers carries more than one value (duplicate check first, so a duplicated
`-Issuer` rejects even with a valid Subject); a present Subject whose `-Leaf` fails to
decode still passes (`Leaf == nil` + WARN). Health/
ready probes are exempt. AWS does not publicly document that the ALB strips or overwrites
client-supplied copies of these headers — verified across four ALB documentation pages and
the mTLS launch blogs — so the trust model rests entirely on the deployment posture (an
mTLS-verify listener, closed security groups, single ingress path to the target group), and
per-subject authorization is safe only where the trust store scopes a single partner CA. No
in-app IP/proxy trust (F23 precedent). Additive-only; the zero value leaves every
deployment unchanged.
Amended 2026-09-14 (#1611): a route family requires the identity with
`server.RequireForwardedClientCert` mounted on its group — it re-parses the headers under any
`enabled` setting, refuses on the same two conditions with the same 401, and exempts no probe;
YAML scoping of `require` was rejected (polymorphic bool, raw-path matching, client-written `Host`).
Corrected 2026-10-31 (#2221): the middleware runs on the root `e.Use` chain after routing, not
before it, so the raw-path reason does not hold; the other two are unaffected.

**Key Benefits:** Replaces per-service hand-rolled header parsing (and its URL-decoding
trap) with one audited implementation; corrects the ALB-stripping assumption ADR-042's
Consequences section had carried forward, replacing it with a documented-silence finding;
keeps the identification/authorization boundary explicit so a deployment can't mistake "the
ALB let it through" for application-level authorization.

---

### [ADR-044: `httpclient.Builder.Build` Fails Closed on Unsafe Transport Composition](adr_044_httpclient_build_fail_closed.md)

**Date:** 2026-08-01 | **Status:** Accepted

`Builder.Build()` changes from `Client` to `(Client, error)`: it now fails construction,
instead of logging an easily-missed WARN, when a `WithTransport`/`WithTLSConfig`/
`WithHTTPClient` composition would silently discard a client certificate, pinned roots, or a
caller-supplied transport. Two fixes precede the hard failure so it is neither unfixable nor
overly aggressive: `WithTLSConfig` now clones and composes onto an incumbent
`*http.Transport` in the base-transport slot instead of always displacing it with a fresh
`DefaultTransport` clone (so `WithTransport(custom).WithTLSConfig(cfg)` keeps `custom`'s
proxy/dialer settings *and* gets `cfg`'s TLS material — provided `custom` decides no TLS of
its own, meaning no meaningful `TLSClientConfig` and no `DialTLS`/`DialTLSContext`, both of
which `WithTLSConfig` replaces or clears), and the case-1 discard predicate is
suppressed when the displacing transport is itself a `*http.Transport` deciding its own TLS
(`transportCarriesTLSMaterial`, not a bare non-nil check —
an ALPN-only or nil config still reports) — the caller followed the old WARN's advice
literally, so the fix now actually works. An earlier draft (PR #839) shipped a separate `BuildStrict` entrypoint
instead; this ADR collapses to one `Build` rather than two doors into the same hazard. Error,
not panic, because the predicates are data-dependent on runtime config values, so a panic
would be green in staging and crash-looping in production from identical source. Validates
base-transport-slot displacement only — not `WithHTTPClient`'s deliberate override,
`InsecureSkipVerify`, a hand-built `tls.Config` missing `MinVersion`, `WithTLSConfig(nil)`
from a swallowed loader error, or a replaced `net/http.DefaultTransport`. `NewClient`'s
signature is unchanged. Landed within days of `WithTLSConfig`'s v0.55.0 release, before any
fleet accumulated call sites depending on the WARN-only behavior.

**Key Benefits:** Turns a silently-degraded TLS/transport posture into a compile-time
call-site error — for every site that captures the result by single-value assignment;
four other call shapes still compile and drop the error, so they need manual review
(see [migrations.md](migrations.md) `[C56.6]`, the authoritative list) — and, where the
builder runs at startup, a startup-time construction error instead of a runtime surprise;
fixes two real compositions (proxy+TLS, and the case-1 remedy) that were previously
either impossible or non-functional; keeps one builder entrypoint instead of a
`Build`/`BuildStrict` split.

---

### [ADR-045: Resource Managers Expose No Producer-Side Interface](adr_045_no_producer_side_manager_interfaces.md)

**Date:** 2026-08-04 | **Status:** Accepted

Deletes the exported `cache.Manager` interface and establishes that per-tenant resource
managers carry no consumer-facing interface. `cache.Manager` was implemented by nothing,
consumed by nothing, and had silently drifted from `*cache.CacheManager`: the concrete `Stats()`
returns `ManagerStats` where the interface demanded `map[string]any`, so
`var _ cache.Manager = (*cache.CacheManager)(nil)` would not have compiled had anyone written
it. Nobody did, and no consumer ever used the interface where the compiler would have checked
the two against each other, which is why the drift stayed invisible.
The two sibling managers, `database.DbManager` and `messaging.Manager`, are plain structs and
were already the precedent. Interface seams in go-bricks sit on manager **inputs**
(`Connector`, `ConfigProvider`), the **leaf resource** (`cache.Cache`, `database.Interface`,
`messaging.AMQPClient`), and the **app boundary** (`app.ResourceProvider`) — never on a
manager type. Interface Segregation does not apply: an interface with no client segregates
nothing. Repairing the signature instead was rejected because `apidiff` rates it Incompatible
too (identical `!` title, hop atom, and minor bump), every substitution need is already served
by `Connector` and `MockCache`, and the repair means either re-weakening `Stats()` — breaking
`app/health.go` — or making the interface a strict-subset shadow of the concrete method set.
Consumers wanting a seam declare a narrow one on their own side, where the compiler checks the
concrete manager's method set against it at every call that passes one as the other — the
guarantee is method-set compatibility, not behavior, and it only holds for an interface that is
actually used somewhere. Breaking despite zero in-repo implementations: a
consumer's own adapter over `*CacheManager` can satisfy it (see
[migrations.md](migrations.md) `[C56.9]`).

**Key Benefits:** Eliminates the drift class at the root rather than guarding it; makes all
three resource managers consistent; removes an exported symbol that cost documentation
maintenance and delivered no abstraction. The `CacheManager` → `Manager` rename that deletion
now permits is deliberately deferred — it is a separate exported-API break across five `app/`
files and nine `CacheManager` type references.

### [ADR-046: Cache Readiness Is Strict by Default, with a Visible Opt-Out](adr_046_cache_readiness_strict_default.md)

**Date:** 2026-08-04 | **Status:** Superseded in part by [ADR-094](adr_094_cache_readiness_non_critical_default.md) — the default is reversed and, per its 2026-09-02 amendment (#1316), the tri-state `*bool` is gone; the key, the opt line and the sanitized `503` stand

Flips `cache.critical` from opt-in to strict: an absent key now means the cache probe is
critical, so a cache-enabled service answers `/ready` with `503` while Redis is unreachable
instead of reporting ready with a dead cache. An opt-in fix for a silent-failure bug
protects only the operators who already suspected the problem. The escape hatch is kept
rather than removed, because the framework does not own the probe wiring: banning
`cache.critical: false` would push the lenient deployment into a `readinessProbe` →
`/health` manifest rewrite that is invisible to the framework, unauditable by `git grep`,
and silences the database probe too — a greppable one-line opt-out is the hardening
feature, and it emits a startup WARN on every boot (ADR-038's precedent), never a
validation error. `CacheConfig.Critical` is a `*bool` with no registered koanf default
(the `ServerConfig.LogRoutes` precedent): with a strict default a bare `bool`'s zero value
would mean the opposite of the shipped default, and any registered default would collapse
absent and explicit-`false` into one state, destroying the signal the WARN is gated on —
though `IsCacheCritical` deliberately returns `true` on a nil receiver where
`ShouldLogRoutes` returns `false`. The `503` body is sanitized per-probe to the constant
`cache unavailable` (the connector error names the Redis host, port and resolved IP on an
unauthenticated endpoint); the full error still reaches the application log and the
debug health endpoint (`<debug.pathprefix>/health-debug`, default `/_sys`). The database body was left byte-identical here and sanitized in turn by `[C57.1]` (fixed string `database unavailable`, same seam); messaging is never critical, so it never renders a `503` body. [ADR-048](adr_048_ready_sanitize_by_default.md) then reversed the per-probe shape itself: sanitization became the shared branch's default (`"<name> unavailable"`), the two constants were deleted, and `PublicErr` became an override — the emitted strings are unchanged. The
correlated-eviction risk — one Redis blip draining every replica at once — is accepted and
mitigated by `readinessProbe.failureThreshold`, deliberately not reimplemented in-framework.

**Key Benefits:** Makes the default safe for the services that most need it without
inventing a `degraded` status or a fatal startup path; keeps the weakened posture visible,
greppable, and scoped to one probe instead of pushed into an unauditable manifest; closes
the Redis-topology disclosure on an unauthenticated endpoint before a strict default makes
it default-on, while preserving the full diagnostic on the two channels operators actually
own.

---

### [ADR-047: Database absence is a config-resolution verdict, distinct from misconfiguration](adr_047_database_absence_vs_misconfiguration.md)

**Date:** 2026-08-04 | **Status:** Accepted | **Supersedes in part:** ADR-003

Splits two conditions the framework had conflated: a database that is absent (benign — a
DynamoDB-only or HTTP-forwarding service) versus one that is misconfigured (the operator
asked for something real and got it wrong). The verdict moves to config resolution, scoped
to the default `""` key, in `TenantStore.DBConfig` — which had a structurally dead
`defaultDB == nil` check, since `defaultDB` is `&cfg.Database` and never nil, while its
`BrokerURL`/`CacheConfig` siblings tested config *content*. Deliberately not placed in
`database.NewConnection`, which is key-blind and would stamp "absent" on a half-provisioned
tenant. `IsDatabaseConfigured` widens from three fields to every connection-identity field — the
seven shared ones plus Oracle's two target identifiers (`oracle.service.name`, `oracle.service.sid`) — so a partially delivered config fails startup instead of reading as intentional
absence; defaulted fields (timezone/pool/query) are excluded so the verdict is stable across
defaulting. The database probe stays `critical: true`, and multi-tenant deployments report a
distinct `per_tenant` status. A consequence worth stating plainly: in a multi-tenant deployment
the probe still resolves the fixed `""` key and stays `critical: true`, and `per_tenant` only
relabels a verdict of *not configured* — it never skips the lease. Where that key resolves nothing
the kind cannot block readiness (a cache-enabled service still has the critical cache probe from
ADR-046); where a root block does resolve under it, the probe is leased, can fail, and gates with
a `503` like any other critical kind.

**Key Benefits:** `/ready` returns 200 for a database-free service, which `app/health.go`
always intended; every static multi-tenant deployment stops returning a permanent 503; a
half-injected secret now fails at startup rather than at first query. Fixes
[#872](https://github.com/gaborage/go-bricks/issues/872); pairs with `app.DatabaseRequirer`
(#878) for the intent a config can never carry. See [migrations.md](migrations.md)
`[C56.14]`, `[C56.15]`.

---

### [ADR-048: `/ready` Error Sanitization Is the Default, Not an Opt-In](adr_048_ready_sanitize_by_default.md)

**Date:** 2026-08-05 | **Status:** Accepted | **Supersedes in part:** ADR-046

Inverts the seam ADR-046 built: `publicProbeError` now synthesizes `"<name> unavailable"`
when `HealthStatus.PublicErr` is empty instead of rendering `Err` verbatim, so a critical
probe is safe by omission and `PublicErr` becomes an override for probes wanting different
wording. Under the opt-in shape the safe path depended on memory — two probes each declared
a constant, and a third critical probe added later leaked its raw error into an
unauthenticated body by doing nothing, with only a prose contract and a test over
`createHealthProbes` (blind to a consumer's own `Prober`) standing in the way. The flip
emits byte-identical output today, because `componentDatabase` and `componentCache` are
literally `"database"` and `"cache"`; the `cacheUnavailableMessage` and
`databaseUnavailableMessage` constants are deleted, since two places agreeing on one string
is the drift being removed. `Err` is untouched and still carries the driver detail to the
app log and `<debug.pathprefix>/health-debug`, and `publicProbeError` no longer dereferences
it at all, so no future caller can panic it on an unauthenticated path. Rejected: fusing
`critical` and `PublicErr` into one field (conflates blocking readiness with disclosure, and
would make operator-set `cache.critical: false` change what leaks), and a required
constructor parameter (an in-package composite literal can always omit the field — a nudge,
not a guard).

**Key Benefits:** A critical probe added tomorrow needs no action to be safe; one function
decides what the unauthenticated `503` discloses instead of every probe constructor; the
invariant test now asserts the rendered string is safe rather than merely non-empty, which
also holds for probes the framework never constructs. See [migrations.md](migrations.md)
`[C57.2]`.

---

### [ADR-049: Debug endpoints refuse to register without access control](adr_049_debug_endpoints_fail_closed.md)

**Date:** 2026-08-05 | **Status:** Accepted | **Related:** ADR-038, ADR-046

`RegisterDebugEndpoints` now returns an error — fatal at startup — when
`debug.enabled: true` would expose one or more debug endpoints with neither
`debug.allowedips` nor `debug.bearertoken` set. That state used to register the
group behind a pass-through `ipWhitelistMiddleware` and a startup WARN naming the
exposed endpoints, leaving `/_sys/health-debug` (full probe errors incl.
connection identity, per-key pool detail) and `/_sys/goroutines` reachable by any
peer that could reach the port. A WARN is not a control. The two access controls
now compose explicitly: each middleware is applied only when its key is
configured, and the allowlist's pass-through branch is gone, so its residual
failure mode is deny-all. `len(exposed) > 0` gates the refusal, so an enabled
group with every endpoint flag off is unaffected, as is the `debug.enabled: false`
default.

**Key Benefits:** the exposure the WARN failed to prevent is no longer
deployable; every doc describing `/_sys/health-debug` as access-controlled
becomes unconditionally true. Follows the ADR-038 (CORS dev wildcard opt-in) and
ADR-046 (cache probe critical by default) precedent. Deploy-time break for a
service currently in that state — see [migrations.md](migrations.md) `[C57.7]`.

---

### [ADR-050: Infer `database.type` from the Connection-String Scheme, Fail Fast on What's Left Untyped](adr_050_connectionstring_type_inference.md)

**Date:** 2026-08-05 | **Status:** Accepted

A `database.connectionstring` with no `database.type` passed `config.Validate` and then
could never connect: `database.NewConnection` dispatches solely on `Type` and errors
`unsupported database type: ""` at first use — validation accepted a guaranteed-dead
config. `validateDatabaseWithConnectionString` now infers `Type` from a recognized DSN
scheme (`postgres://`/`postgresql://` → `postgresql`, `oracle://` → `oracle`) when `Type`
is empty, and rejects an explicit `Type` that conflicts with the inferred scheme. An
unrecognized scheme is not a validation error — whether it's fatal depends on who connects.
`app.Builder.ConfigureRuntimeHelpers` closes that residue: it fails startup when the root
`database:` block, a `databases.*` entry, or — only under `multitenant.enabled: true`, the
same gate `config.NewTenantStore` uses — a `multitenant.tenants.*` entry still carries a
connection string with no resolved type, but only for the built-in connector; a caller-supplied
`Options.DatabaseConnector` parses the DSN itself and is exempt, as is the quiesce CLI's
tolerated-empty-`Type` PostgreSQL path. Rejected: a hard `type` requirement (breaks both
exemptions), inference without the builder guard (leaves the boots-then-fails residue for
unrecognized schemes), and the guard without inference (forces redundant `type` on every
working DSN). Because inference makes Oracle's vendor validation run on a DSN-only config
for the first time, `validateOracleFields` waives its "exactly one of
`oracle.service.name` / `oracle.service.sid` / `database`" requirement when a connection
string is set — `buildOracleDSN` returns that string verbatim and never reads those fields.
The `count > 1` ambiguity error and the Oracle TLS rejection are not waived.

**Key Benefits:** A connstring-only config with a recognized scheme now connects instead of
booting into a dead database — including `oracle://…` with no separate identifier field; an
unrecognized scheme on the built-in connector fails fast
at startup instead of at first query; a `type`/scheme conflict is caught at validation.
Amended 2026-09-13: inference is no longer scheme-only — a string matching none of the three
URI prefixes now infers `postgresql` when it is pgx's keyword/value form by a positive
key-shape test, so "unrecognized scheme" above means "recognized by neither test" (`[C65.3]`),
and a raw PostgreSQL `connectionstring` is additionally judged by its own resolved host and
TLS claim (`[C65.2]`).
Amended 2026-09-16 (#1632): that TLS claim no longer has to be written into the DSN text —
`PGSSLMODE`, `PGSSLROOTCERT`, `PGSSLCERT`, `PGSSLKEY` and `PGSSLNEGOTIATION` are merged under
the DSN with pgx's own precedence (a present DSN key, empty included, shadows the variable),
so a unix-socket host under an env-sourced claim is refused too, closing the `PGSSL*`
residual `[C65.2]` left open (`[C66.1]`).
Amended 2026-09-16 (#1644): a DSN that resolves through a libpq service — any `service` key,
empty included, or a non-empty `PGSERVICE` when the DSN carries no `service` key — is refused ahead of both host
rules, because pgx lets the service file's host shadow `PGHOST` and config never reads the file
(`[C66.3]`).
`config.ApplyDatabasePoolDefaults` applies the same inference on the dynamic
multi-tenant resolution path, which bypasses `Validate` entirely. Inference is
unconditional on both paths — the `Options.DatabaseConnector` exemption covers the
startup guard only, and `config.Validate` has always been connector-blind — and the
seam also runs `validateVendorSpecificFields`, so Oracle's TLS rejection and
PostgreSQL's `sslcert`/`sslkey` pairing now apply to every dynamic config instead of
being silently dropped.
Fixes [#877](https://github.com/gaborage/go-bricks/issues/877). See
[migrations.md](migrations.md) `[C57.5]`, `[C59.6]`.

---

### [ADR-051: A Delivered-but-Empty Database Identity Field Fails Startup](adr_051_delivered_empty_database_identity.md)

**Date:** 2026-08-06 | **Status:** Accepted

`config.IsDatabaseConfigured` (ADR-047) infers intent from decoded values, so an identity
field delivered as an empty string — an empty `secretKeyRef`, `envsubst` over an unset
variable, `DATABASE_HOST=""` — is indistinguishable from one never set and reads as
absence: the service boots, `/ready` reports `not_configured`, and the first query fails.
`validateNoDeliveredEmptyDatabase` now runs inside `config.Validate`, immediately before
`validateMultitenant`, and consults the koanf instance `config.Load` already stores on
`cfg.k` before validating: for the root `database` section, each `databases.<name>`, and —
only when `multitenant.enabled: true` — each static `multitenant.tenants.<id>.database`, a
section that decodes as unconfigured but has any identity key present in koanf fails startup
naming every such key. A leftover `tenants:` block under disabled multitenancy stays inert, matching
`TenantStore` and `ManagerConfigBuilder`, which both ignore it. Sections with real
values short-circuit via `IsDatabaseConfigured` unchanged. Placement before
`validateMultitenant` means a delivered-empty tenant section gets the precise key path
instead of `validateMultitenantTenants`'s generic "configuration required" message. The
issue's original six-call-site `IsDatabaseConfigured` signature change was rejected as
strictly more churn for the identical verdict. Hand-built `Config` literals (no koanf
instance) and dynamic-source tenant configs (never routed through koanf) remain out of
reach, unchanged from ADR-047.

**Key Benefits:** A partially-injected Kubernetes secret now fails loudly at startup
instead of silently booting as database-free; `IsDatabaseConfigured`'s signature and all
six existing call sites are untouched — the fix is additive at the `Validate` level only.
Fixes [#880](https://github.com/gaborage/go-bricks/issues/880). See
[migrations.md](migrations.md) `[C57.6]`.

---

### [ADR-052: Delete `jose.PolicyRegistry` rather than wire it up](adr_052_remove_jose_policy_registry.md)

**Date:** 2026-08-07 | **Status:** Accepted

`jose.PolicyRegistry` was a `sync.Map`-backed cache of scanned-and-resolved JOSE policies keyed
by `(reflect.Type, Direction)`, fully tested, exporting four symbols, and called by nothing. Its
doc comment justified the design with a claim that does not hold: that the nil-caching avoids
"re-scanning untagged types on every request, which would otherwise dominate the request hot
path for non-JOSE routes". `jose:` tag scanning happens in `server.scanRouteJOSE`, which
`RegisterHandler` calls once per route at startup; it resolves every kid and writes the policies
onto the route descriptor (`InboundJOSE`/`OutboundJOSE`), and the request path reads those
fields. There is no per-request scan, so the cache had nothing to serve. That measurement is what
rejected the alternative of wiring it into `scanRouteJOSE` — it would memoize a startup-time
operation that runs a handful of times per process — and keeping it as an "extension point" would
preserve four exported symbols whose only justification was the disproved claim. A stale second
copy of the same claim in `jose/policy.go` (a `Policy` described as "cached in the registry",
which no grep for the deleted identifiers would find) is corrected in the same change. No security
control moves: the algorithm allowlist, bidirectional-symmetry check and fail-fast kid resolution
all live in `scanRouteJOSE`, independent of the registry.

**Key Benefits:** Removes four exported symbols and, more importantly, a doc comment asserting a
performance property the framework does not have — which would have misled the next reader
reasoning about JOSE request cost. Fixes
[#817](https://github.com/gaborage/go-bricks/issues/817). See [migrations.md](migrations.md)
`[C58.1]`.

---

### [ADR-053: Delete `server`'s exported test-timeout constants](adr_053_remove_server_test_timeout_constants.md)

**Date:** 2026-08-07 | **Status:** Accepted

`server/constants.go` exported `TestShortTimeout` (100ms), `TestMediumTimeout` (1s) and
`TestLongTimeout` (5s) under a header asserting they "are used exclusively in test files for
simulating timeout scenarios and synchronization". Nothing in the repository referenced them, in
production or test code, for their whole life — the header described a convention that was never
adopted rather than one that lapsed. Adopting them was counted before being rejected: 14
occurrences of `100 * time.Millisecond`, 10 of `1 * time.Second`, 3 of `5 * time.Second`, but most
of the one-second hits are `SlowRequestThreshold` values (a threshold, not a timeout) and several
100ms hits are rate-limiter refill sleeps, so substituting a shared constant would name each value
after something it is not. Deprecating in place was rejected as the compatibility shim the
manifesto forbids. Where a shared test vocabulary is genuinely wanted, an unexported constant in
the test file is the right home — a framework exporting test-timing values constrains nothing,
since no production code ever read them.

**Key Benefits:** Three exported symbols leave the public surface along with a comment asserting a
convention the codebase never followed; nothing behavioral changes, since no framework code read
these values. Fixes [#818](https://github.com/gaborage/go-bricks/issues/818). See
[migrations.md](migrations.md) `[C58.2]`.

---

### [ADR-054: A cache the framework cannot construct aborts startup](adr_054_cache_construction_fails_startup.md)

**Date:** 2026-08-07 | **Status:** Accepted

`ResourceManagerFactory.CreateCacheManager` logged a WARN and returned a bare `nil` when
`cache.NewCacheManager` rejected its options — defeating the intent `BuildCacheOptions`
documents one function away, that a negative `cache.manager.*` value "must pass through and
fail loudly there instead of being silently swallowed into a live pool". The nil then
bypassed ADR-046 entirely: the probe walk of the time (`createHealthProbes`) registered a
cache probe only when the manager was non-nil, so with no manager there was no probe (since
ADR-067 the cache slot always registers its probe and a nil manager is the probe's `disabled`
result), `/ready` reported the cache `disabled`, and the pod answered `200` — a service that asked for a cache, got none, and
joined the rotation. Two paths reached it, and neither is the obvious one:
`app.NewWithConfig` with a hand-assembled `*config.Config` (that constructor never runs
`config.Validate`, so nothing checks the pool values), and `cache.enabled: false` carrying a
leftover negative (`validateCache` returns early for a disabled cache). A `config.Load`
deployment with the cache enabled was already caught by `applyCacheManagerDefaults`.
`CreateCacheManager` now returns `(*cache.CacheManager, error)`,
`appBootstrap.dependencies` propagates it, and `Builder.ResolveDependencies` records it in
`b.err`, so startup aborts. Promoting the WARN to a fatal inside the factory was rejected —
an exported constructor that terminates the process is a worse contract than one that
returns an error. Reaching the cache stays best-effort: the cache pre-init (now `Builder.performPreInitialization` over the cache slot, ADR-067) still WARNs and
continues on an unreachable Redis, which is a runtime condition, not a construction one.

**Key Benefits:** A cache misconfiguration fails at boot rather than at the first
cache-dependent request; the exported factory stops handing out a bare `nil` that panics on
use (the #859 zero-value guards cover `&cache.CacheManager{}`, not a nil pointer); and
ADR-046's critical-by-default posture stops being bypassable by breaking the cache badly
enough that no manager exists to probe. Fixes
[#861](https://github.com/gaborage/go-bricks/issues/861). See
[migrations.md](migrations.md) `[C58.3]`.

---

### [ADR-055: Reserve resource-identity namespaces in the OTel log bridge](adr_055_reserved_log_attribute_namespaces.md)

**Date:** 2026-08-07 | **Status:** Accepted

The OTel log bridge copied every zerolog field key verbatim into record attributes, and the
resource-attribute exporter deliberately lets record attributes win over resource attributes on
collision (that precedence keeps a caller-set `log.type` authoritative for dual-mode routing) — so
a log call could set a record-level `service.name` that shadows the service's identity on backends
that flatten record attributes over resource attributes. The bridge now reserves `service.*`,
`telemetry.sdk.*`, and `deployment.environment.name` at the boundary where field names become
attributes: a colliding top-level key is remapped under the `app.` prefix with its value preserved,
and the first remap per bridge instance (one bridge per process in practice) emits a one-time WARN
naming the keys (never the values — the WARN bypasses zerolog, and therefore the
`SensitiveDataFilter`, to avoid writer-chain recursion). Dropping the field was rejected as
anti-forensic and data-destroying; a per-key WARN dedup map was rejected as an unbounded allocation
under caller-influenced key churn. `log.type` stays caller-settable; the exporter's precedence and
the resource-level identity are untouched.

**Key Benefits:** Record-level identity spoofing neutralized for every backend; the no-collision
hot path stays allocation-free; the remap is self-evidencing per record. Fixes
[#915](https://github.com/gaborage/go-bricks/issues/915). See
[migrations.md](migrations.md) `[C58.4]`.

---

### [ADR-056: The log enricher stamps only the `log.type` delta](adr_056_log_enricher_delta_attributes.md)

**Date:** 2026-08-07 (amended 2026-12-16, by [ADR-193](adr_193_dual_mode_single_batch_processor.md)) | **Status:** Accepted

OTel's `LoggerProvider` holds one resource for all processors, so dual-mode logging wraps each batch
processor's exporter to stamp its own `log.type` on records. That wrapper was handed the **merged**
resource instead of the delta, so it worked from the resource's whole attribute set — `service.name`,
`service.version`, `deployment.environment.name` and the `telemetry.sdk.*` triplet, plus anything
`OTEL_RESOURCE_ATTRIBUTES` injects — adding to every exported log record each of those keys the
record did not already carry,
duplicating what the OTLP `ResourceLogs.resource` block already ships once per batch, while
dropping the one attribute it existed for, because every record leaves the bridge already carrying
`log.type` and the record-wins collision branch therefore fired every time. The wrapper (renamed
`processorAttributeExporter`) is now constructed with the delta alone, and `createLogResource` is
deleted. Record-wins precedence is unchanged: a caller-set `log.type` stays authoritative for
dual-mode routing, and a third-party record emitted straight through the OTel API — carrying no
`log.type` — still gets stamped on the trace route. (Since
[ADR-193](adr_193_dual_mode_single_batch_processor.md) that stamp happens in the trace slot's
`OnEmit`, before the queue, and the wrapper is gone.)

**Key Benefits:** At least six fewer attributes per log record emitted through the go-bricks
logger — ADR-055's bridge remaps colliding caller fields under `app.` first, so those six were
always being added — and more wherever `OTEL_RESOURCE_ATTRIBUTES` adds to the resource, since the
full resource attribute set is affected. A record that already carries `log.type`, which is every
record the bridge emits, now skips enrichment entirely (no `Clone`, no `AddAttributes`); a record
without one still takes exactly one of each. The framework-provided service identity appears
exactly once on the wire, in the resource block where it was never spoofable,
strengthening [ADR-055](adr_055_reserved_log_attribute_namespaces.md). Fixes
[#914](https://github.com/gaborage/go-bricks/issues/914). See
[migrations.md](migrations.md) `[C58.5]`.

### [ADR-057: The client IP is derived through trusted proxies, not raw `X-Forwarded-For`](adr_057_trusted_proxy_ip_extraction.md)

**Date:** 2026-08-10 (amended 2026-10-31, #2167; 2026-12-11, ADR-187) | **Status:** Accepted

[ADR-015](adr_015_echo_v5_migration.md) installed `echo.LegacyIPExtractor()` to restore v4-compatible
`RealIP()` across the echo v5 hop and recorded replacing it with trusted-proxy-aware extraction as a
follow-up. The shim returns the left-most `X-Forwarded-For` entry with no validation, else `X-Real-IP`,
else the peer — so the identifier both rate limiters throttle on was a string the caller writes. The IP
pre-guard keys on nothing else and was defeated outright by rotating the header; the global limiter was
defeated for exactly the untenanted traffic its IP fallback covers, including every `/health` and
`/ready` request, whose per-IP ceiling the framework documents as the only throttle on an
unauthenticated database round trip. Because the bucket key was attacker-chosen, so were collisions: a
caller could consume the prober's budget and push `/ready` to `429`, dropping the instance from the load
balancer's rotation. [ADR-043](adr_043_forwarded_client_cert.md) had already named this finding (F23) as
the anti-pattern it refused to repeat. `New` now installs
`echo.ExtractIPFromXFFHeader`, which walks the chain right-to-left and returns the first untrusted hop,
plus the new `server.trustedproxies` CIDR list as additive trust. Echo's loopback/link-local/RFC1918
defaults are kept, so an in-VPC ALB deployment is correct with zero configuration; a malformed entry —
unparseable, host bits set, or a default route — aborts startup rather than silently changing who is
trusted. `X-Real-IP` is deliberately not honored.

**Key Benefits:** Both limiters throttle on an address that only a caller already inside loopback,
link-local, RFC1918, or IPv6 unique-local space can choose — the trust boundary moved rather than
vanished — so the pre-guard's per-IP ceiling on `/ready` holds against the public internet and
`client_ip` in access logs stops being authored by an arbitrary caller.
No access-control decision was ever affected — the debug allowlist and scheduler CIDR middleware already
used the safe `server.ClientIP` path. **Watch:** rate-limit buckets and the client address logged at all
five `RealIP()` sites change value; a proxy on a public address now needs a `server.trustedproxies`
entry; and a proxy that writes a non-IP XFF entry (AWS ALB's `routing.http.xff_client_port.enabled`)
makes echo abandon the chain and key the whole fleet on the load balancer — a deployment-side fix that
`server.trustedproxies` cannot rescue. The tenant-keyed half of F23 is closed by
[ADR-160](adr_160_rate_limit_keys_on_client_ip.md), which keys the global limiter on the client IP
alone. See [migrations.md](migrations.md) `[C59.1]`. Amended by ADR-187: on the two `/_sys`
access controls a relay marker is counted against a loopback grant, never believed
(`[C75.18]`, `[C75.19]`).

### [ADR-058: Consumers carry per-consumer AMQP arguments, at the cost of struct comparability](adr_058_consumer_scoped_amqp_arguments.md)

**Date:** 2026-08-11 | **Status:** Accepted

[ADR-040](adr_040_declaration_args_passthrough.md) made declaration `Args` reach the broker, which was
enough to **declare** a RabbitMQ stream queue (`x-queue-type: stream`) but not to **consume** one:
`ConsumeFromQueue` passed a hardcoded `nil` args table, so `x-stream-offset` — a per-consumer argument on
`basic.consume`, not a queue argument — had nowhere to go. Every consumer silently attached at the broker
default `next`, so a stream declared for replay delivered only what was published after the consumer
connected. `Args map[string]any` is added to `ConsumerOptions`, `ConsumerDeclaration` and `ConsumeOptions`,
deep-copied on register/clone and folded into `Declarations.Hash()` so two consumers differing only in
start offset are not treated as a duplicate replay. `DeclareStreamQueue` adds the queue-type and opt-in
retention args; `Validate` rejects four shapes the broker would otherwise refuse with an opaque channel
error (non-durable, exclusive/auto-delete, `AutoAck` on a stream, `x-stream-offset` on a non-stream queue);
a declared `int` offset is widened to `int64` because amqp091 encodes Go `int` as a 32-bit field; and the
flap-resume re-subscribes at `last + 1` on a copied args map, correct because `handleMessages` drains its
worker pool before returning.

**Key Benefits:** Stream queues become declarable *and* correctly consumable over the existing AMQP
connection, port, tenant manager, worker pool and OTel instrumentation — no second messaging stack and no
new dependency. The `Args` field is general, so `x-priority` and future per-consumer arguments need no
further struct widening. **Watch:** a map field makes a struct non-comparable, so `==` and map-key use on
those three types **stop compiling** — accepted and documented rather than shimmed, since a pointer-to-map
would restore only pointer identity and silently change meaning. This lane has no server-side offset
tracking, no single active consumer and no super streams; those are stream-protocol features and are
ADR-059's subject. See [migrations.md](migrations.md) `[C59.2]`.

### [ADR-059: Native stream consumption commits offsets only after successful handling](adr_059_streams_consumption.md)

**Date:** 2026-08-12 | **Status:** Accepted

ADR-058 added the AMQP 0.9.1 stream-queue lane, which cannot reach what streams are for:
AMQP has no server-side offset store, no single active consumer, and no super streams. The new
`messaging/streams` package speaks the native stream protocol (port 5552) through
`rabbitmq-stream-go-client` v1.8.3, for **consumption only** — publishing stays out, and a future
producer must reuse this manager's Environment rather than open a second connection path. The
client's `SetAutoCommit` is deliberately unused because it advances offsets for *delivered*
messages: instead the framework commits the last offset whose handler returned `nil`, on a
count/interval policy plus a final flush before each consumer closes — a flush that narrows the
replay window rather than closing it, since nothing joins an in-flight callback. A handler error or
recovered panic skips the commit, so the failed message is skipped — streams have no nack — only
once a later success commits a higher offset; restart before that and it replays. Handlers run
**inline and sequentially**, the deliberate opposite of the AMQP lane's `NumCPU*4` pool, because a
worker pool would break log order and make a committed offset claim work it had not finished.
`messaging.streams.uri` is configured, never derived from `messaging.broker.url`, and
`multitenant.enabled` beside it fails startup.

**Key Benefits:** A restart resumes from the last stored offset with no client-side offset store to
operate — delivery is at-least-once, so handlers must be idempotent — and SAC gives failover (not
throughput) without a second coordination mechanism. **Watch:** a new
dependency (snappy, lz4, murmur3, pkg/errors, a `klauspost/compress` bump) that Renovate will track
and whose go.mod churns OTel versions; per-consumer throughput is bounded by one handler; a failed
message is lost to the consumer until failed-message parking exists; and multi-tenant deployments
keep the AMQP lane. New keys: `messaging.streams.uri`, `messaging.streams.addressresolver.*`,
`messaging.streams.offsetstore.*`. See [streams.md](streams.md).

### [ADR-060: `CompareAndDelete` gives the cache interface a safe conditional release](adr_060_cache_compare_and_delete.md)

**Date:** 2026-08-12 | **Status:** Accepted

`cache.Cache` has advertised `CompareAndSet` as the distributed-locking primitive since
[ADR-011](adr_011_redis_cache.md) while offering no safe release: the only one was unconditional
`Delete`, so a worker whose work outran the TTL cleared the *next* holder's lock, and the interface's
own godoc told callers to live with it. Two independent reporters asked for the same method — #823
from the locking side, #966 item 2 from conditional eviction — and it could not be emulated, since
`casScript` has no `DEL` branch and `CompareAndSet(…, workerID, nil, 0)` writes an empty string that
still occupies the key, with no expiry. `CompareAndDelete(ctx, key, expectedValue) (deleted, err)`
removes the key only while `expectedValue` is what is stored, via a sibling single-purpose
`cadScript` (rather than a third mode on `casScript`, departing from plan 071's note: a
single-behavior script needs no mode discriminator, which is the stronger reading of what #830
fixed). A nil `expectedValue` is rejected with the new `cache.ErrNilExpectedValue` before any round
trip, because go-redis renders a nil `[]byte` as a zero-length bulk string that would silently match
a key holding the empty string.

**Key Benefits:** The locking contract is completable — a lock that lapsed mid-work is left alone
instead of stolen back — and conditional eviction no longer needs an undecodable tombstone. A new
mock↔client parity test (with an expiry case) pins both implementations to the same answers.
**Watch:** a method on an exported interface **stops external implementers compiling**, and the break
usually surfaces in *test doubles*, which `go build ./...` does not compile — use `go vet ./...`. Two
new caller hazards: a lock acquired with `ttl == 0` is held forever once its token-verified release
returns false, with no expiry to recover it, and `false`/error are both **terminal** — falling back
to `Delete` reinstates the original hazard behind an API that reads as safe. `false` does not
distinguish a failed comparison from an already-gone key, which is why the result is named
`deleted`. See [migrations.md](migrations.md) `[C59.3]`.

### [ADR-061: Redact Role Passwords Before the First-Line Split, and Reject Control Characters in Them](adr_061_role_password_control_chars.md)

**Date:** 2026-08-14 | **Status:** Accepted

`summarizeStmt` exists to keep a resolved role password out of the provisioning errors callers log,
but it split the statement at its first newline **before** applying the redaction regex — and that
pattern, `(?i)(PASSWORD\s+)'(?:[^']|'')*'`, is anchored on the closing quote. A password containing
a newline (the trailing `\n` a file-sourced or `echo`-piped secret normally carries) produced a
multi-line `ALTER ROLE … PASSWORD '…` whose first-line fragment ended mid-literal, matched nothing,
and reached the returned error verbatim. Nothing upstream normalized: `quotePGStringLiteral` passes
newlines through, and `PGRoleSpec` has no in-repo producer, so `Validate` is the only boundary the
framework owns. The redaction now runs over the whole statement before the split and the truncation
(Go's RE2 `[^']` matches `\n`, so no `(?s)` is needed), and `PGRoleSpec.Validate` additionally
rejects CR/LF/NUL in either password field with the new `ErrPGRolePasswordHasControlChar`, naming
the field and never the value.

**Key Benefits:** The redaction holds for the input shape secrets pipelines most commonly produce,
and a value the provisioning path cannot carry on one line is refused at the boundary rather than
trusted to every downstream formatter. The character set (CR/LF/NUL, not "all control characters")
deliberately matches `flyway.go`'s `ErrEnvFieldHasControlChar` so the two boundaries agree.
**Watch:** this is **breaking** — a spec carrying such a password used to provision successfully, so
`ProvisionPGRoles` and `PGRoleProvisioningSQL` now return an error, and callers reading a password
from a file or command substitution must `strings.TrimSpace` it first. Empty passwords stay valid.
Normalization was rejected because trimming silently changes a credential, and no
`minRedactablePasswordLength`-style floor is imported: this redaction is *structural*, never
comparing against the secret's bytes. The fix stops future leaks, not past ones — rotate any
credential whose provisioning failure was logged. See [migrations.md](migrations.md) `[C59.5]`.

**Amended (2026-09-13, #1061):** the same `Validate` now refuses a reserved PostgreSQL name in any
identifier field — `public` and the `pg_` prefix in `Schema`, `MigratorRole` and `RuntimeRole`, plus
`information_schema` in `Schema` alone — matched case-insensitively even though this path quotes
identifiers, because anything spelling the name unquoted folds it to the shared one. The sentinel is
the new `ErrReservedPGIdentifier`, wrapped inside `ErrInvalidPGIdentifier` with the field and value,
so existing matchers keep matching. Provisioning a tenant into `public` passed every charset check
and landed that tenant's tables in the schema every role on the instance can reach; a role named
`public` is worse still, because PostgreSQL's `RoleSpec` maps that name — quoted included — onto the
PUBLIC pseudo-role, so the template's `GRANT … TO "public"` hands tenant DML to every role on the
instance, and the operator-script path `PGRoleProvisioningSQL` has no server backstop. The rule runs
before any caller `IdentifierPolicy`, which therefore cannot waive it. Also **breaking**: rename such
a schema or role before upgrading. See [migrations.md](migrations.md) `[C65.4]`.

**Amended (2026-10-04, #1704):** opt-in `PGPasswordSCRAMSHA256` mode also requires printable-ASCII
passwords (`ErrPGRolePasswordNotSCRAMSafe`), the only range where PostgreSQL's SASLprep and pgx's
normalization agree.

### [ADR-062: Fail Closed on `database.tls` Misconfiguration (Mode Allowlist + Material/Mode Coherence)](adr_062_database_tls_fail_closed.md)

**Date:** 2026-08-14 (amended 2026-11-10, #2310; 2026-11-12, #2376; 2026-12-29, #2393) | **Status:** Accepted

`database.tls` reached pgx unvalidated apart from the cert/key pairing check, so five shapes booted
green while doing something other than what was configured: `disable`/`allow`/`prefer`/unset plus
`cert`+`key` connected with **no client certificate**; a path-valued `ca:` with no mode ran with
**no server authentication** (pgx defaults to `prefer`, which sets `InsecureSkipVerify`; the
`ca: system` sentinel was instead force-upgraded to `verify-full`); a typo'd mode passed
validation and died inside `NewConnection` behind go-bricks' deliberate parse-error redaction —
lazily, at first request, for multi-tenant deployments; a `tls:` block alongside `connectionstring`
was silently ignored entirely; and Oracle accepted `database.tls.mode`, implying TLS go-ora never
negotiates. Validation — at startup on every path that runs `config.Validate` (root block, named
databases, static tenants) and, since #1002, at connection acquisition on the dynamic seam — now
enforces an sslmode allowlist, requires
`require`/`verify-ca`/`verify-full` wherever cert/key/ca are set, rejects the block alongside a
connection string, and rejects it wholesale on Oracle — with all four fields trimmed once at the
vendor-dispatch seam.

**Key Benefits:** Every remaining accepted `database.tls` shape does what it says. Failures move
from a redacted connect-time parse error (or no error at all) to a validation error naming
`database.tls` and the fix — at boot for static configs, at acquisition for dynamic records. **Watch:** this is **breaking** — previously-booting configurations now
abort. A valid mode *without* material stays allowed, `disable` included, and a `connectionstring`
with ssl parameters embedded remains the escape hatch for pgx-native semantics the rules refuse.
Not covered: a DSN that infers no vendor at all (the vendor dispatch's `default` arm) — narrowed
2026-09-13, since a keyword/value DSN now infers `postgresql` (`[C65.3]`). Dynamic
`DBConfigProvider` records ARE covered since #1002 routed that seam through the vendor gate, and
the `tools/migration` CLI since #1006 wrapped its provider in the same validation. See
[migrations.md](migrations.md) `[C59.11]`.

### [ADR-063: Native stream publishing is synchronous and confirmed, correlated by message pointer](adr_063_streams_native_publishing.md)

**Date:** 2026-08-15 | **Status:** Accepted

[ADR-059](adr_059_streams_consumption.md) shipped `messaging/streams` for consumption only and left
native publishing as future work with one constraint: it must reuse that manager's Environment. It
now does. `DeclarePublisher` and `DeclareSuperStreamPublisher` return an inert handle at declaration
time that `Manager.Start` binds to a client producer — before any consumer starts, because a handler
may publish from its first delivery. The surface is **sync-confirmed only**: the client's `Send` is
asynchronous and its `checkWriteError` swallows every write error except `FrameTooLarge`, so a `nil`
from it proves nothing and the broker confirmation is the only observable truth. Confirmations are
correlated by the **message pointer** the client hands back, which is valid only at the default
`SubEntrySize` of 1 — the reason the producer options are the client's defaults verbatim, with no
deduplication, batching or compression. Because the client's send path parks on a bare `sync.Cond`
during a reconnect, the send runs on a goroutine the caller's context can abandon; a context expiry
**tombstones** the correlation entry rather than removing it, so a send that has not routed yet still
finds its routing key instead of hashing `""` onto one partition. Super streams route by murmur3 with
RabbitMQ's shared seed, interoperable with the Java/.NET/Python clients; `RoutingKey` is required
non-empty there and rejected on a plain stream.

**Key Benefits:** A natively-consuming service can publish over the same connection with a confirmed
result, and super-stream partitioning reaches the framework surface for the first time. No new config
keys — the client's defaults and the caller's context are the only settings in play, and that context
bounds the caller's wait rather than the send behind it. **Watch:** that wait is only as bounded as
the context passed to it, so background callers must supply a deadline; a context
timeout is **not** proof of failure, delivery stays at-least-once and consumers must be idempotent;
an abandoned send leaks a vendor goroutine and holds its map entry until the publisher closes, **with
no cap on how many accumulate** during a reconnect (the client's `QueueSize` cannot bound them — a
send parked in `isReadyToSend` never reaches the queue), so the growth is publish-rate × outage; and
the correlation rests on a vendor-internal guarantee that a client upgrade must re-verify (the
integration round trip is what fails loudly if it stops holding). Publisher close sweeps every
outstanding waiter with `ErrPublisherClosed`, because the client's `entityClosed` confirmations cannot
reach a send that never enqueued. An outstanding-send limit, deduplication, key routing, sub-entry
batching and compression stay deferred. The outbox relay to super streams has since shipped under
[ADR-088](adr_088_outbox_ordered_leader_relay.md) (`outbox.superstreams`); its readiness is checked
per target producer inside `Ship`, not by a lane-wide pre-flight. See [streams.md](streams.md).

### [ADR-064: The App Validates Every Config It Is Handed](adr_064_app_validates_every_config.md)

**Date:** 2026-08-16 | **Status:** Accepted

`config.Load` validates; `app.NewWithConfig` did not. ADR-050 documented the obligation — hand-built
configs must run `config.Validate` before `NewWithConfig` — but nothing enforced it, so parallel
machinery softened the bypass instead: `app.Builder.ConfigureRuntimeHelpers` re-walked the database
tree for untyped DSNs, `app/managers.go` mirrored config defaults, `messaging.NewMessagingManager`
carried a single-tenant-only fallback, and `app/lifecycle.go` guarded cleanup intervals for
Validate-bypassing callers only. `app.Builder.WithConfig` now runs `config.Validate` itself, so every
construction path — `New`, `NewWithOptions`, `NewWithConfig`, direct `Builder` use — validates and
stamps defaults the same way.

**Key Benefits:** One validation path instead of four drifting mirrors, and multi-tenant defaults
reach every construction path instead of only `config.Load` output. `Validate` is idempotent, so
revalidating already-loaded config costs microseconds. **Watch:** this is **breaking** — a hand-built
config that `config.Validate` rejects (missing `app.name`/`app.version`, zero server timeouts, an
invalid vendor) now fails at construction instead of booting on whatever the mirrors papered over;
the fix is named in the `ConfigError`'s action line. The app-side mirrors themselves became dead
weight and were deleted in the follow-up #1021. See [migrations.md](migrations.md) `[C59.12]`.

---

### [ADR-065: keystore.secretminlength Is a Tri-State Setting](adr_065_keystore_secretminlength_tristate.md)

**Date:** 2026-08-16 | **Status:** Accepted

ADR-064 exposed a pre-existing bug: `KeyStoreConfig.SecretMinLength` was a plain `int`, so a
hand-built config that never set it booted with the symmetric-secret floor silently off, while the
same absence through `config.Load` meant 32. The `int` encoding could not tell "explicitly off"
apart from "never set". `SecretMinLength` becomes `*int` — the same tri-state pattern `cache.critical`
established (ADR-046): `nil` means "apply the default" (32, the new `config.DefaultKeyStoreSecretMinLength`),
`0` is an explicit, deprecated opt-out, `N > 0` sets the floor to `N`. `normalizeKeyStore` fills the nil
case and `KeyStoreConfig.SecretFloor()` reads it (config owns the nil semantics, as `IsCacheCritical` does); `Module.Init` WARNed once when the
floor was disabled and once per admitted secret under 32 bytes, naming the key and length, never the
material — both WARNs are gone with the opt-out (ADR-095). Go literals write `new(n)`.

**Key Benefits:** Both configuration doors render one value for "nothing configured", and a hand-built
config can no longer silently disable the floor by omission. **Watch:** this is **breaking** for Go
literals only — `SecretMinLength: 0` or `: N` no longer compiles; write `new(0)` / `new(N)`. YAML and
env config are unchanged. A hand-built config that relied on the absent field meaning "off" now enforces
32 bytes, so a shorter secret that used to boot now fails startup — the fix, not a regression. The `0`
opt-out this ADR deprecated was removed by
[ADR-095](adr_095_keystore_secret_floor_mandatory.md) (#1036), which made the 32-byte floor
mandatory. See
[migrations.md](migrations.md) `[C59.13]` and `[C59.14]`.

---

### [ADR-066: Readiness Is One Module — One Status Vocabulary, One Gate, One Body Rule](adr_066_readiness_one_module.md)

**Date:** 2026-08-16 | **Status:** Accepted

Readiness was written once per kind: three copies of the lease → liveness → status machine in
`app/health.go`, each inventing its own sub-status strings, plus two different readiness
*models* reading them — `/ready` gated on `Err != nil && Critical` while the debug summary gated
on a status list — so a not-ready messaging client or a streams manager with closed consumers
was 200 on `/ready` and `overall_status: unknown` on the debug view. Readiness becomes one
module (`app/readiness.go`): every kind hands it a **probe description** (name, criticality
decided once, absence, per-tenancy, how to lease, how to check liveness, statistics) and one
machine judges all of them. One status vocabulary (`healthy · unhealthy · not_configured ·
disabled · per_tenant`, `unhealthy` always with an `Err`) ships with the module; the second
slice of the same stack lands one gate (*failing && critical*) shared by `/ready` and the
debug summary and one body rule (`<name>` + `<name>_stats` per kind, public allowlist,
ADR-048 sanitized error text). `Prober`/`HealthStatus` are unchanged.

**Key Benefits:** The next readiness rule lands in one file; adding a kind is one description.
**Watch:** visible strings move — streams `not_ready` → `unhealthy`, the `details.status`
sub-strings collapse into the vocabulary, messaging/cache read `per_tenant` in multi-tenant
deployments, a disabled kind's stats render `{"status":"disabled"}`, and `db_stats`
becomes `database_stats`. No Go API change. See [migrations.md](migrations.md) `[C60.3]`.
Amended by ADR-136: `Prober` is deleted; `HealthStatus` is the only exported readiness type.

---

### [ADR-067: Slots Own the Per-Kind Lifecycle](adr_067_lifecycle_slots.md)

**Date:** 2026-08-17 | **Status:** Proposed (first slice shipped; Accepted when the last slot slice merges)

Every resource kind's lifecycle facts — construct, expose, pre-init, probe, maintenance,
close, render — live in about ten `app/` files that each hand-enumerate the kind set, which
is why adding the streams kind touched six files and still needed a runtime-registration
exception. A **slot** owns one kind's whole lifecycle: an unexported `resourceSlot`
interface with four per-kind structs (compiler-checked completeness), phases
`probe · preInit(fatal) · start · stop · close`, one registration order
`database → messaging → cache → streams` with FIFO close, and maintenance moved
manager-side so `DbManager`/`messaging.Manager` self-start idle cleanup at construction.
`App` keeps its typed manager fields; the Builder steps keep their names and iterate slots;
the streams slot exists at build time with a nil manager and constructs in `start`. Ships
as stacked PRs — the first deletes the pass-through helpers the slots replace.

**Key Benefits:** Adding a resource kind becomes one slot file instead of ten edits, and
the compiler enforces that every phase was considered. **Watch:** the first PR removes
sixteen `app` symbols nothing outside `app/` referenced (`MessagingInitializer` and
`ConnectionPreWarmer` and their methods, `Options.Database`, `Options.MessagingClient`) and
unexports eight debug response types with their JSON unchanged. See
[migrations.md](migrations.md) `[C60.4]`.

---

### [ADR-094: Cache Readiness Is Non-Critical by Default; `critical: true` Opts In](adr_094_cache_readiness_non_critical_default.md)

**Date:** 2026-09-01 | **Status:** Accepted | **Supersedes in part:** ADR-046 | **Breaking:** an absent `cache.critical` no longer fails `/ready` during a Redis outage

Reverses ADR-046's default. Four weeks of the strict posture showed the cost landing on the common
shape — a cache in front of an origin the service can still serve from — where one Redis blip became
a fleet-wide `/ready` `503` (every replica leaving the endpoints at once) and every local or CI boot
without a Redis failed readiness; the deployment that opted out paid an unsuppressible WARN on every
boot for the safer choice. An absent key now leaves the probe informational (`cache: "unhealthy"` in
the `200` body, no `503`, no ERROR line), `critical: true` is the only way into readiness gating, and
an explicit `false` is a decision, not a smell — the WARN is deleted. No koanf default is registered
for the key, and ADR-048's sanitized `503` body stays for the opted-in case. Amended 2026-09-02
(#1316): `CacheConfig.Critical` is a plain `bool` — under this ADR's default absent and `false` are
one state (under ADR-046 nil meant strict, so the pointer did carry a distinction then), so the
`*bool` the original text kept no longer encoded anything; a compile-break for code setting the field. Deriving criticality from a declared fallback was considered and
rejected as implicit. Migration: `[C62.2]`.

**Key Benefits:** a Redis outage degrades the service instead of evicting the fleet; a boot without
Redis reports ready; the deployment that needs the `503` says so in one greppable line, and the one
that does not is no longer told off for it.

---

### [ADR-093: The Literal `Local` Timezone Is Refused; `"-"` Is the Only Documented Opt-Out](adr_093_reject_literal_local_timezone.md)

**Date:** 2026-09-01 | **Status:** Accepted | **Breaking:** yes — behavioral; a config that booted with `timezone: Local` now fails startup

Go's `time.LoadLocation` resolves the exact spelling `Local` to the host zone without consulting the
IANA database, so every timezone key — `scheduler.timezone`, `database.timezone`, the named and
per-tenant database keys — silently accepted it as a second spelling of the deliberate `"-"` opt-in,
and on a database key it meant something else again (the application host's zone, not the server's
default). The shared normalizer now refuses exact `Local` ahead of the loader probe, with a
`*ConfigError` naming the key and steering to `"-"`. `local`/`LOCAL` already failed as unknown zones
and a test pins that they still do.

**Key Benefits:** one documented opt-out spelling per key — `"-"` is host-local on the scheduler and
the server's default zone on a database session — greppable and never chosen by accident. See
[migrations.md](migrations.md) `[C62.1]`.

---

### [ADR-092: A Typed Stream Consumer's Payload Failure Is Skipped, Never Held](adr_092_typed_stream_consumers_skip_poison.md)

**Date:** 2026-08-31 | **Status:** Accepted | **Breaking:** no — additive; `DeclareConsumer` and a hand-written `Handler` are unchanged

`streams.Handler` handed every consumer raw bytes, so each one re-wrote the decode, validation and
error branches the AMQP lane's `DeclareTypedConsumer` exists to end — including the
payload-bytes-in-error-text hazard #1176 had to fix. `streams.DeclareTypedConsumer[T]` (plus the
`WithMeta` and super-stream siblings) now mirrors that shape, and the payload-error core hoists into
`messaging/internal/payloaderr` so the two deliberately decoupled lanes share the rules rather than
the package. A decode or validation failure is **deterministic poison**: returned `Permanent` so no
`RetryOptions` re-runs it, bypassed by `consumerRunner.parks` so ADR-089's hold never takes it, and
screened BEFORE the hold's gate so a message for an already-held tenant is not parked either —
parking one would defer that tenant on every drain pass, forever. The offset is skipped, which is
ADR-059's settlement. There is deliberately no exported `NewTypedHandler` on this lane: a bare
`Handler` cannot carry the screen, so the declaration is the only typed entry point.

**Key Benefits:** a stream consumer declares a struct instead of a decode branch, the framework's
rendering carries no partner bytes on either lane, and one malformed message can no longer stop a
tenant indefinitely.

---

### [ADR-095: The keystore Secret-Length Floor Is Mandatory](adr_095_keystore_secret_floor_mandatory.md)

**Date:** 2026-09-01 | **Status:** Accepted | **Breaking:** a `keystore.secretminlength` below 32 — the former `0` opt-out included — now fails startup

ADR-065 kept `0` as a deprecated opt-out behind two startup WARNs so a consumer with a
genuinely short partner key could surface the need before the floor became mandatory. None
did, and what the opt-out protected was the silently weak HMAC/HKDF key the floor exists to
reject. `config.Validate` now rejects any set value below `DefaultKeyStoreSecretMinLength`
(32) with a `*ConfigError` on `keystore.secretminlength` naming the floor and the ADR, judged
before the empty-keys return; nil still means 32; the pointer stays so the koanf door can tell
an explicit `0` from an absent key and reject it rather than silently correct it. `Module.Init`
repeats the bound as a backstop for the one door that skips `Validate` — a hand-built
`*app.ModuleDeps` — refusing rather than clamping, since `0` is a widening value. Both WARNs,
`belowRecommended` and the `0`-means-off branch are deleted. A secret shorter than 32 bytes has
no keystore path — the consumer loads such a partner key itself. See
[migrations.md](migrations.md) `[C62.3]`.

**Key Benefits:** the floor is a control rather than a suggestion, one less startup WARN an
operator learns to ignore, and the `keystore` package no longer carries a deprecation branch.

### [ADR-096: The Typed Publish Door Replaces Raw Byte Publishing](adr_096_typed_publish_door.md)

**Date:** 2026-09-04 | **Status:** Accepted | **Breaking:** `Client.Publish`, `AMQPClient.PublishToExchange` and `PublishOptions` leave the exported surface; `ValidatePublishDestination` takes `(exchange, routingKey, headers)`; `JobContext.Messaging()` returns `messaging.AMQPClient`; `testing/mocks` loses its byte publish doubles

`DeclarePublisher` registered a destination and handed back nothing, so every module
re-spelled exchange and routing key in a `PublishOptions` literal beside a `[]byte` it had
marshaled itself, and a seal-tagged type (ADR-097) could always be pushed through that raw
door in clear. `DeclareTypedPublisher[T]` → `Publisher[T]` is now the ONLY module-facing
publish door: bound at declaration, JSON-marshaling `T`, publishing through the stamped
client a handler already holds. The bytes door survives as the unexported `bytePublisher`
inside `messaging` — implemented by the framework client and the stamping wrapper, asserted
by `Publisher[T].Publish` (a client without it fails with `ErrPublishDoorUnavailable`) and
reached by the outbox relay through the init-registered `internal/publishdoor` seam (the
ADR-091 pattern). Additive: `messaging.EventPublisher[T]` and
`messaging/testing.CapturePublisher[T]` give a module's tests a typed capture instead of a
byte frame. The streams lane's `Publisher.Publish(*PublishMessage)` is untouched. See
[migrations.md](migrations.md) `[C63.1]`.

### [ADR-103: The Publish Bound Governs Every Wait It Can Reach](adr_103_publish_bound_governs_waiting.md)

**Date:** 2026-09-06 | **Status:** Accepted

`messaging.publishtimeout` bounds waiting, not an in-flight socket write — but the client's
publish serialization primitive was a plain `sync.Mutex` held across `amqp091-go`'s blocking
`PublishWithContext`, so a publisher queued behind a stuck write learned of its own expiry
only after that write returned (~8x late). The slot is now a one-place channel acquired under
the caller's context, so a queued publisher is released at its deadline with the same wrapped
`context.DeadlineExceeded` the late path already returned — no new sentinel, no exported
surface moved. The reconnect path keeps an unconditional acquire, and the one publish already
inside the write remains the documented residual.

### [ADR-104: Key Presence Is Recorded Once, at the Merge Seam](adr_104_key_presence_recorded_at_merge_seam.md)

**Date:** 2026-09-06 | **Status:** Accepted

Whether a key was DELIVERED by the deployment's own layers — as opposed to filled by a
framework default — was judged by four different substrates (the configdecode target kind,
koanf `Exists`, a raw koanf `Get`, the decoded value), three of which went inert on a
struct-literal `Config` through their own `cfg.k == nil` guards. koanf keeps no per-layer
provenance, so `Exists` could not tell a preloaded default from a delivery and the framework
paid for the distinction with `preloadDeniedPrefixes`, a deny-list that bent defaulting
around one door's reading habit. Presence is now recorded once inside `config.Load`: each
user-layer load carries a merge function that records the leaf keys which actually reached
the tree, and the koanf instance and that set are one unexported source value. A literal
`Config` has no source and therefore delivers nothing — a declared property replacing
ADR-051's "blind spot 1". The ADR-051 identity door and the ADR-078 `debug.allowedips` door
ask Presence; `InjectInto`, the lenient getters, `RequiredString` and the ADR-074/077
empty-scalar hook deliberately do not, because "is there a resolvable value" must include
defaults. `preloadDeniedPrefixes` is retired; `derivationDeniedPrefixes` stays. Non-breaking:
no exported identifier or error string moves.

### [ADR-111: JWS-of-JWE Is a Third Seal Mode, Not a Second Door](adr_111_jose_jws_of_jwe_mode.md)

**Date:** 2026-09-13 | **Status:** Accepted

The Visa Token Service **Issuer** API inverts the nesting `jose` already spoke: its bodies are a
compact JWS whose payload is a compact JWE, so the signature is the outer layer. `Policy.Mode`
gains `SealModeJWSofJWE` on ADR-107's precedent — a wire shape is a field on the Policy, not a
second door, so `jose.Seal` / `jose.Open` and `httpclient.Builder.WithJOSE` speak it in both
directions and no signing primitive is exported. `Seal` reuses the bare-mode JWE builder minus
`cty` (the shape carries none, and `WithJOSE` fills `Policy.Cty` for every mode) and signs that
compact string verbatim under a header the mode fixes: `typ: JOSE`, `cty: JWE`, `kid`, `alg`, and
`iat` in epoch SECONDS whatever `Policy.IATMillis` says about the inner JWE. `Open` verifies
before it decrypts, pins the outer `alg` to exactly `Policy.SigAlg` — stricter than the nested
path's allowlist verify — requires `cty: JWE` on the verified header, and refuses any body that is
not a 3-segment compact JWS with the new `JOSE_OUTER_NOT_JWS`; a 5-segment JWE-outer body is
poison, never a fallback to another mode. Neither `iat` is judged. Not breaking: an appended enum
member with no config key and no tag key.

### [ADR-107: Bare-JWE Mode Is a Field on the Policy, Not a Second Door](adr_107_jose_bare_jwe_mode.md)

**Date:** 2026-09-09 (amended 2026-09-13, #1579; 2026-09-29, #1857) | **Status:** Accepted | **Breaking:** `jose.Policy` gains a `map[string]any` field and stops being comparable — `==` and map-key use on it no longer compile; per the first amendment, a 2xx response `JOSETransport` did not unwrap is now a transport error; and per the second, every 2xx it rejects is terminal and an over-cap body reads as `ValidationError` through the client

`jose` shipped one wire shape, nested JWE-of-JWS, and Visa Message Level Encryption does not
have it: a single compact JWE with no inner JWS, `A128GCM` content encryption, `typ: "JOSE"`,
an `iat` protected header in epoch MILLISECONDS, and a sender authenticated out of band
(`X-Pay-Token`, mTLS) rather than by a signature. `Policy` now carries `Mode SealMode`, whose
zero value `SealModeJWEofJWS` keeps today's posture byte-for-byte, plus `Typ`,
`ProtectedHeaders map[string]any` and `IATMillis` — the last three bare-mode OUTBOUND only,
refused on a nested policy with `JOSE_POLICY_MODE_MISMATCH` and on a bare inbound one with
`JOSE_POLICY_DIRECTION_MISMATCH`. `Seal` and `Open` stay the only doors and
read the mode; there is no second policy type and no second entry point. `A128GCM` is admitted
by MODE through the new `IsAllowedEncFor`/`AllowedContentEncsFor`, so the nested path's floor
stays `A256GCM` (`IsAllowedEnc` keeps that meaning) and `jose/sealed` (ADR-097) is untouched;
`RSA1_5`, `alg=none` and ECDSA stay rejected in both modes, and an unknown mode resolves to an
empty allowlist that rejects every token. `typ` is its own field because
`cryptoadapter.CheckExtra` — now exported and run at policy-validation time, yielding
`JOSE_POLICY_HEADER_COLLISION` — owns it, and a static map plus a bool was chosen over a
per-request callback so a colliding header is caught wherever `Validate` runs, at startup;
`Seal` re-validates, so a policy that skipped a registration seam fails per request instead. `Open` in
bare mode decrypts and reports `OpenHeader.JWE.IATMillis` without judging freshness, the stance
ADR-097 set for replay; `Header` gained scalar fields rather than a map so it stays comparable.
`Seal` now runs mode, algorithm and direction validation before touching the keystore in both
modes. Compiler-caught on the consumer side: comparing two `jose.Policy` values or keying a map
on one stops building — compare the fields you care about, or key on the kids. The `httpclient`
envelope hooks (`BodyEnvelope`, `VisaMLEEnvelope`, `JOSEConfig.Envelope`) landed alongside, so
bare mode is reachable through a built client as well as through `jose.Seal`/`jose.Open`.

**Amendment (2026-09-13, #1579):** `JOSETransport` no longer passes an unrecognized 2xx body
through. Under an `Inbound` policy a successful response must have been unwrapped — in nested
mode `application/jose` plus a successful `jose.Open`, in envelope mode `Unwrap` ok plus the
same — or `RoundTrip` returns `httpclient.ErrJOSEPlaintextResponse` wrapped with the status
and the peer name, with the body closed and never handed to the caller or to a response
interceptor, and — when the transport has a usable `Logger` — one WARN carrying the direction and the
same status and peer, plus the request id when a valid one is readable, never body bytes.
Non-2xx pass-through is unchanged; 204/304/HEAD stay skipped; every crypto failure keeps
failing closed as before. `AllowPlaintextSuccess` on `JOSETransport`/`JOSEConfig` is the Strangler-migration opt-out.
See [migrations.md](migrations.md) `[C64.15]` and `[C65.8]`.

**Amendment (2026-09-29, #1857):** every 2xx `JOSETransport` rejects — plaintext, over
`MaxResponseBytes`, or refused by `jose.Open` as malformed or tampered — is terminal, never
retried; the same rejection on a non-2xx status still retries. The client's terminal path
returns the `ClientError` a transport error already carries, itself, so the over-cap
`ValidationError` is no longer re-typed `NetworkError`; the plaintext refusal and JOSE
failures keep the `NetworkError` wrap. See [migrations.md](migrations.md) `[C70.12]`.

---

### [ADR-112: The Session Door Is a Method on `database.Interface`, Not a Capability Assertion](adr_112_database_session_door.md)

**Date:** 2026-09-13 | **Status:** Accepted | **Breaking:** `types.Interface` gains `Session(ctx) (Session, error)` — every implementation outside the framework stops compiling until it adds the method or embeds a framework connection

Session-scoped state — `pg_advisory_lock`, `SET`, a temp table, `DBMS_SESSION` — belongs to one
physical backend, and a pool is free to run the next statement on a different one, so the lock a
service takes is released on a connection that never held it and both statements succeed. The
preceding link added the handle (`types.Session` = Querier + Transactor + Close, a `*sql.Conn`
implementation, tracking parity, vendor `Session(ctx)` doors) but left the door off
`types.Interface`, so reaching it meant asserting to an anonymous
`interface{ Session(ctx context.Context) (Session, error) }` — in consumer code and, through a
private `sessionOpener`, inside the tracking wrapper too. The method is now declared on
`Interface`: the assertion and the runtime "does not support dedicated sessions" error are
deleted, and `deps.DB(ctx)` reaches the door directly. The surface stays deliberately small —
no `Prepare`, `Health`, `Stats` or migration-table methods, none of which mean anything on one
pinned connection. `database/testing` grows a strict `TestSession` (own query/exec/tx queues,
`ExpectSession()` popped in declaration order, an unexpected `Session()` is an error) plus
`AssertSessionClosed`, and `testing/mocks.MockDatabase.Session` hands back the test's own
`types.Session` rather than a second mock type. The contract itself stays in the `types.Session`
godoc, quoted verbatim in the ADR: a dead backend's FIRST error may be the driver's raw one, every
subsequent call satisfies `errors.Is(err, sql.ErrConnDone)`, and a failure surfacing during
`*sql.Rows` iteration is never translated. See [migrations.md](migrations.md) `[C65.5]`.

**Key Benefits:** a compile-time door instead of a string-matched runtime assertion; one fewer
duck-type inside the framework; and a handler that opens a session is testable with the
framework's own fakes.

---

### [ADR-109: Bearer Credential Verification Is a Top-Level RSA-Only `auth` Package](adr_109_bearer_credential_verification.md)

**Date:** 2026-09-12 | **Status:** Accepted

GoBricks had good seams for an auth gate (`GlobalMiddlewareRegisterer`, `RouteRegistrar.Use`/`Group`)
and nothing to put in them, so every service hand-rolled bearer verification — ~450 lines whose hard
parts (bounding the JWKS body while it still streams, rate-flooring the attacker-chosen unknown-`kid`
refresh, keeping an unreachable issuer's 503 distinct from a bad credential's 401, failing a
credential with no `exp`) are general, and silently wrong rather than loudly broken. `auth` is a
top-level package because verification is transport-neutral: `Verify` takes a credential string and
returns a `Principal`, and `ContextWithPrincipal` is exported so a non-HTTP interceptor can publish
one. It is RSA-only (RS256/PS256) with the closed allowlist threaded into `jose.ParseSignedCompact`,
so `alg=none`, `HS*` and `ES*` die inside the parser before any key lookup; its `PublicKeyResolver`
deliberately is not `jose.KeyResolver`, whose `PrivateKey` method a remote key source must never be
able to satisfy; and `auth.jwt.jwksuri` is explicit, with no OIDC discovery in v1 and therefore no
second attacker-influenced document to origin-check. `auth.Middleware` attaches per route group, never
globally and with no path allowlist, so an open route is exempted by not attaching it. The key set is
fetched fail-fast at construction, refreshed on a ticker and on an unknown `kid` (singleflight,
rate-floored, detached from the caller's cancellation), and served past its TTL only until
`staleceiling`, after which every lookup answers `ErrKeySetUnavailable` → 503. Deliberately absent:
ECDSA, a claim/authorization hook, a `ModuleDeps` slot, and cookie or query-string credentials.
Amended 2026-09-30 (#1752): `auth.WithDeferredKeySet()`, a `NewVerifier`-only option, lets a
partially guarded service start through an issuer outage — an outage-class first-fetch failure
(refused, timeout, temporary DNS, 5xx, 429) leaves a never-fetched key set answering 503 until a
fetch fills it; configuration-class failures still abort startup, and fail-fast stays the default.

**Key Benefits:** framework bearer verification in three lines instead of a 450-line hand-roll; a
401/503 split the caller can act on, with an RFC 6750 challenge and a `Retry-After` derived from the
refresh floor of a JWKS resolver the verifier owns (one second over pinned keys, where nothing
refetches); rejection reported by a closed `Class` vocabulary that never carries the credential,
the cause or the subject.

---

### [ADR-110: The Sensitive-Data Filter Consults a `logger.Redactor` Before Reflecting](adr_110_log_filter_redactor_hook.md)

**Date:** 2026-09-12 | **Status:** Accepted

The filter judged values by field NAME and reflected structs field by field, so a type that hid
fields from its own rendering had them logged anyway through `Interface` and `WithFields`. A
dedicated `logger.Redactor` (`RedactedForLog() any`, implemented with a value receiver) is now
consulted in the shared dispatch — after the sensitive-key match, nil and depth handling, before the
opaque-payload door and any reflection — so a filtered `Interface` or `WithFields` call honors it,
nested values included. `json.Marshaler` was
rejected: it serves the wire, not logs, and honoring it would silently change existing output. The
returned value is filtered at depth minus one with the hook consulted only on its children, so a
hook returning its own type terminates. `Err` and `ErrorRedactor` are untouched; non-implementing
types render byte-identically.

**Key Benefits:** a type author makes a value log-safe once, everywhere it is logged, with the
needle list still backstopping the returned shape.

---

### [ADR-108: Redis TLS Is a Nested Config Block Over a Shared Client-TLS Loader](adr_108_cache_redis_tls.md)

**Date:** 2026-09-11 | **Status:** Accepted

The database (ADR-027/ADR-062), the HTTP client and the server listener (ADR-042) could all be
encrypted from configuration; `cache/redis` built `*redis.Options` with no `TLSConfig`, so a
deployment whose cache endpoint requires TLS — as many managed Redis offerings do — sent its
session material, cached tokens and cached PII in clear or could not connect at all.
`cache.redis.tls` is now an additive nested block mirroring `ServerTLSConfig`'s shape (`enabled`,
the file-or-value pairs `cafile`/`cavalue`, `certfile`/`certvalue`, `keyfile`/`keyvalue`, plus
`servername`, defaulted to `cache.redis.host`, and `minversion`), every field a comparable scalar,
loaded by one shared `internal/clienttls` rather than a third hand-rolled copy. Four rules fail
closed in both `config/cache_section.go` — so the per-tenant path inherits them — and
`(*redis.Config).Validate()`: staged material while `enabled` is false, both a `*file` and a
`*value` on one piece, a certificate without its key, and a `minversion` outside
`{"", "1.2", "1.3"}`; the first is an ERROR where ADR-042 chose a WARN, because a cache client has
no provision-then-flip rollout and a mis-flagged `enabled` dials plaintext at a TLS-only endpoint.
There is no `insecureskipverify` key, no raw `*tls.Config` option and no `rediss://` — CA pinning
is the supported path for a self-signed endpoint — and with `enabled` false the built options are
byte-identical to before, so there is no migrations atom.

**Key Benefits:** encrypted and mutually-authenticated Redis connections from YAML; one
client-TLS loader shared by `httpclient` and `cache/redis` instead of a third copy; four
fail-closed startup rules that cannot silently downgrade a TLS-only endpoint to plaintext.

---

### [ADR-113: AMQP Topology Is Re-declared Once per Channel Generation After a Reconnect](adr_113_amqp_topology_redeclare_on_reconnect.md)

**Date:** 2026-09-14 | **Status:** Accepted

The registry declared its topology once, behind a process-lifetime latch, and the consumer supervisor
re-subscribed after a reconnect without re-declaring, so a broker that lost a queue left the consumer
retrying a channel-level `404` forever at Debug. Before re-subscribing, the registry now reads the
client's channel generation through an unexported optional interface (`AMQPClient` is unchanged)
and, once per new ready generation, records it and re-runs its exchange, queue and binding
declarations; `DeclareInfrastructure` records its own generation, and a client without the accessor
keeps the old behavior. The first failure ends the pass with a WARN and the next channel retries —
except `PRECONDITION_FAILED`, which closes the channel on every attempt: that declaration is skipped
until the process restarts, logged once, and never deleted or recreated. Re-subscribe failures
escalate to WARN from the fifth attempt, with the broker's reply code and text when it gave one. No
configuration key. See [migrations.md](migrations.md) `[C65.10]`.
Amended 2026-09-19 (#1761): the pass is no longer consumer-driven. A client announces every channel
it becomes ready on over a second unexported seam, and the registry observes its own client on it
until StopConsumers ends repair — so a service that declares but consumes nothing re-declares too,
where before it never did and published into lost topology until a restart. The guard becomes per
`(source, generation)`, since sources number their channels independently, and a source's first
sighting declares rather than being adopted. `DeclareInfrastructure` is the latch: a sighting before
it does nothing, one during it queues behind the whole call — a 30s `readyTimeoutDuration` readiness
wait (not `reconnect.readytimeout`, which bounds the publish pre-flight) plus declare round-trips
amqp091 does not cancel on the wire. A client carrying neither seam still never re-declares.

**Key Benefits:** a broker that lost topology recovers without a restart; a consumer that cannot
re-attach is visible at WARN with the broker's reason; a healthy reconnect costs one idempotent pass.

---

### [ADR-114: A Consumer That Gave Up Re-subscribing Fails Readiness, Opt-in and Threshold-gated](adr_114_critical_consumer_readiness.md)

**Date:** 2026-09-15 | **Status:** Accepted

The messaging `/ready` probe leased the control-plane publisher and asked it `IsReady()`, so a
service whose consumers were all detached — a deleted queue, a re-subscribe loop failing for hours —
stayed in the load balancer while its queues drained into nothing. The new opt-in
`messaging.consumers.critical` makes the messaging kind critical, on both of its arms at once (one
critical bit per slot, decided at describe time, ADR-066), and its live closure checks the consumer
arm FIRST, as a LEASE-INDEPENDENT live check: any declared consumer whose supervisor has given up —
unsubscribed with its consecutive re-subscribe failures at `consumerResubscribeWarnFromAttempt`, the
same threshold that escalates the log to WARN — fails the probe before the publisher lease is taken.
That required `probeDescription.live` to mean what its name says: the judge used to discard it
whenever `acquire` was set, which left the arm unreachable under per-tenant tenancy, where the lease
resolves to nothing and the judge short-circuits to `per_tenant`. The threshold is what
answers the restart-loop objection a broker-aware probe usually earns: a reconnect that recovers
inside the streak never reaches the verdict, and the intermediate state shows in `messaging_stats`
instead — `subscribed_consumers` below `declared_consumers`, plus the new
`consumer_max_fail_streak`, a bare count of the worst current outage that names no consumer. Absent, the key changes nothing. The `503` renders ADR-048's fixed
`messaging unavailable`, with no queue name or consumer tag in it. See
[migrations.md](migrations.md) `[C65.12]`.

**Key Benefits:** a detached consumer can take its own pod out of rotation, behind one greppable
key, without turning every broker flap into a restart loop.

---

### [ADR-115: A Fleet Migration Run Carries a Three-Way Verdict, and Never-Dispatched Tenants Are Counted, Not Rowed](adr_115_fleet_migration_run_verdict.md)

**Date:** 2026-09-17 | **Status:** Accepted | **Breaking:** `MigrateAllResult` gains `NeverDispatched` and `Listed()`, and a parallel `MigrateAll` under an already-done context dispatches no tenant where it used to dispatch a random prefix

`MigrateAll` keeps one `Results` row per dispatched tenant, but the result never recorded how many
tenants were listed, so an empty listing read as a clean zero-failure run and a run stopped before
its first dispatch looked like one stopped halfway. The result now carries `Listed()` and the
never-dispatched IDs (the listing's tail, in order), and `Verdict()` classifies the run by dispatch:
nil when at least one tenant was listed and every listed tenant was dispatched and none failed, `ErrFleetSplit` when at least one was
dispatched and at least one failed or was never dispatched, and `ErrNothingAttempted` when none was
dispatched, a nil result included. A Flyway timeout or cancel on a dispatched tenant stays a
failure. The per-tenant outcome enum and the `Prepare` skip sentinel were rejected, and the quiesce
pins on `Results` stand. Both runners check the context before and after the quiesce check; parallel
dispatch checks the context before it contends for a worker slot and judges both again once it holds
one. The CLI's 0/1/2 mapping is decided here and
shipped separately (#1692, amendment 2026-09-19): `go-bricks-migrate` exits 0 clean, 1 split, 2 when
no tenant was dispatched — misuse included, so exit 1 means a split fleet and nothing else — and its
summary record keeps `total` while adding listed/attempted/failed/not_attempted plus the verdict,
which names the fleet where the exit code names the run.
See [migrations.md](migrations.md) `[C66.5]`, `[C67.1]`.

**Key Benefits:** a pipeline can tell "nothing was touched" from "the fleet is split" and knows
which tenants a re-run still has to reach.

---

### [ADR-116: Declarations Refuse an Unknown Exchange Type at Startup](adr_116_exchange_type_validation.md)

**Date:** 2026-09-16 | **Status:** Accepted | **Breaking:** `Declarations.Validate()` refuses an exchange whose `Type` is neither an AMQP core type nor an `x-` plugin type, where it used to boot and fail at the broker

`ExchangeDeclaration.Type` is a plain string that `Validate()` never read, so `Type: "Direct"`,
a typo or an omitted type passed startup. The broker then refused the declare on replay with a
channel exception naming no call site. `Validate()` now refuses any type that is not exactly
`direct`, `topic`, `fanout` or `headers` and does not start with `x-`, the prefix RabbitMQ gives
plugin exchanges. Every violation is reported, and each error names the exchange and the type.
`ExchangeTypeDirect`/`Topic`/`Fanout`/`Headers` are exported, and `NewDirectExchange` and
`DeclareDirectExchange` mirror the topic helpers. `Type` stays `string`, so the API change is
additions only. See [migrations.md](migrations.md) `[C66.4]`.

**Key Benefits:** a misspelled exchange type fails at boot and names its declaration.

---

### [ADR-117: Cache Key Namespace and Cluster Mode](adr_117_cache_key_namespace_and_cluster_mode.md)

**Date:** 2026-09-18 (amended 2026-10-05, #2045) | **Status:** Accepted | **Breaking:** `cache.redis.keyprefix` defaults to `app.name`, so namespacing is the DEFAULT and a cache-enabled deployment's keys move under it once on the upgrade — the explicit root opt-out `cache.redis.keyprefix: ""` keeps the old layout (`cache.redis.username` and `cache.redis.mode` are additive); per the amendment, a hand-built `redis.Config` reports its validation errors in config wording (`[C72.22]`), the startup keyprefix grammar runs after the shared rules (`[C72.23]`) and two cache messages name their sibling key relatively (`[C72.24]`)

The Redis cache dialed one address with one password, selected a database number, and wrote the
key it was handed. A managed endpoint grants none of that: ElastiCache Serverless speaks cluster
protocol only, authenticates named RBAC users rather than a shared password, and offers one
logical database — which dissolves ADR-011's promise of per-tenant isolation by separate Redis
database. Three additions answer it. `cache.redis.username` carries an ACL identity sent as
`AUTH <username> <password>` and refused without one, because go-redis sends no AUTH at all
when the password is empty and the connection would then run as the default user.
`cache.redis.mode` selects `standalone` (default) or `cluster` through
one `redis.NewUniversalClient` path, with `mode: cluster` plus a non-zero `database` rejected at
startup because the cluster client drops `DB` rather than refusing it. `cache.redis.keyprefix`
namespaces every key as `<prefix>:<key>`, defaults to `app.name`, folds a tenant in so its stored
keys are `<prefix>:<tenantID>:<key>`, and is applied as a `cache.Cache` decorator above whichever connector is in
play — so a consumer-supplied `Options.CacheConnector` is namespaced too, and the prefix never
reaches the transport. The key is a tri-state `*string`: absent takes `app.name`, an explicit
empty string opts out at the root and still leaves the tenant id under a tenant. Prefixing inside
`cache/redis`, and leaving the whole problem to a custom consumer connector, were both rejected. Read-from-replica knobs stay unexposed: eventual
consistency breaks `GetOrSet`'s leader/follower semantics.

**Key Benefits:** a serverless endpoint is four keys of YAML instead of a forked cache layer, and
tenant isolation rests on a mechanism that holds on every deployment shape rather than on a
database number a cluster endpoint does not have.

---

### [ADR-118: Declarations Merge a Compatible Exchange Re-Declaration and Refuse the Rest](adr_118_exchange_redeclaration_conflicts.md)

**Date:** 2026-09-18 | **Status:** Accepted | **Breaking:** two declarations of one exchange name that disagree on `Type`, a flag, or a shared `Args` value fail `Validate()` at startup, where the later one used to overwrite the earlier one silently

`RegisterExchange` had no existence check, so re-declaring a name replaced the earlier
declaration whatever its shape. `DeclareQueueWithDLQ` registers its dead-letter exchange as a
**fanout** bound with an empty routing key, so a `DeclareTopicExchange` or
`DeclareDirectExchange` of that same name let registration order pick the broker's type: the
typed exchange winning dropped every dead-lettered message carrying a routing key, the fanout
winning fanned the module's own traffic out. A compatible repeat now merges — `Type` and the
four flags equal, shared `Args` values equal, the `Args` union stored — and an incompatible one
keeps the FIRST declaration and records a conflict `Validate()` reports, aborting startup with
every conflict named in one boot. The mechanism is the queue merge's sibling field for field,
`Type` first because it is what the broker routes on. See [migrations.md](migrations.md) `[C66.7]`.

**Key Benefits:** a shared exchange name can no longer hand the broker a type neither call site
asked for, and the failure names both declarations instead of surfacing as lost messages.

---

### [ADR-119: A Declaration Set May Reference an Exchange Another Service Owns, Verified Passively](adr_119_external_exchange_passive_verification.md)

**Date:** 2026-09-19 | **Status:** Accepted

`Validate()` required every binding's exchange — and every typed publisher's — to be declared in
the same set, so the single-declarer pattern could not be expressed: a non-owner had to repeat the
owner's declaration and accept the shape race at the broker, which ADR-118 can only settle within
one process. `DeclareExternalExchange(name)` now records a name this service references but does
not own. It is name-only, because a passive `exchange.declare` ignores every field except the name,
and it is VERIFIED on every declare pass — the startup pass and each ADR-113 redeclare pass — with
`passive=true` rather than created, so the owner's shape is never raced and a later declare of the
real shape still succeeds. The marker rides on the declaration (`ExchangeDeclaration.Passive`), so
`AMQPClient` is unchanged and only the internal channel adapter gains the passive door. A missing
exchange is the broker's own 404, which ends the pass and is retried on the next channel
generation; nothing external reaches ADR-113's 406 skip set, by the protocol rather than by a code
exemption, since a passive declare answers declare-ok or 404 and never `PRECONDITION_FAILED`. One
name both declared locally and marked external is a conflict class of its own,
reported in the ADR-118 aggregate style under its own header. The reference errors were reworded to
say they are a local check that never contacted the broker. Boot-and-converge was declined; the
bounded opt-in startup wait is decided in the ADR and shipped separately. No migration: both new
refusals need a call site that did not exist before.

**Key Benefits:** a service can bind to or publish through an exchange it does not own without
duplicating the owner's declaration, and a dangling reference no longer reads as a broker fact.

---

### [ADR-120: Probes May Be Served on an Internal Listener, and `/ready` Answers Status Only](adr_120_internal_probe_listener_and_minimal_ready_body.md)

**Date:** 2026-09-23 | **Status:** Accepted | **Breaking:** `/ready` answers `{"status":"ready"}` / `{"status":"not ready"}` and nothing else — `time`, `app`, every per-kind status key, every `<kind>_stats` object and ADR-048's `"<kind> unavailable"` text leave both bodies — and the exported field `HealthStatus.PublicErr` is deleted

`/health` and `/ready` shared the application's engine, port, base path and rate limiters, so an
internet-facing service exposed its probes, and the `/ready` 200 body told an anonymous caller the
service's name, environment and version, its backends, and their pool and consumer counters. Part 1
adds an opt-in probe listener: `server.probes.port` (`0` = off) binds a second, plain-HTTP server
inside `Server.Start`, immediately before the application listener, that serves only the probes on
unprefixed paths, with its own Echo engine and no limiter, tenant resolution, CORS or TLS; the
application listener then stops serving them. `dispatchReady` answers `503` while stopping, until
the application listener has bound, and when a `HEAD` sent to the application listener gets no
live answer, so a wedged application listener leaves rotation; the probe listener stops last. Part 2 trims `/ready`
to `{"status":"ready"}` / `{"status":"not ready"}` and deletes the public projection, shipping in
the same PR a per-kind readiness gauge, consumer and streams gauges for the counters the body
carried, and a rate-limited WARN for an unhealthy non-critical kind. It amends ADR-002 (base path),
ADR-048 (503 text), ADR-066 (rule 3), ADR-094 and ADR-114. An IP allowlist, a probe bearer token
and a flag-gated detailed body were declined.

**Key Benefits:** probes stop being reachable through the public listener and stop competing for
application rate-limit budget, and readiness detail moves to metrics and an access-controlled debug
endpoint instead of an unauthenticated body.

---

### [ADR-121: A Typed Handler's Request Type Must Be a Struct, Checked at Registration](adr_121_typed_handler_request_type_must_be_struct.md)

**Date:** 2026-09-27 | **Status:** Accepted | **Breaking:** a typed handler whose request type, after one pointer level, is not a struct, or is `time.Time` or a type convertible to it, panics at registration, where it used to boot and fail every request to that route

A `string`, slice, map, `json.RawMessage`, `any` or `**Req` request type registered without
complaint and then failed every request: the tag binder panicked, which Echo's `Recover` answered
with a 500, unless echo's JSON binder rejected the body first with a 400; `time.Time`, a struct
the validator refuses, answered 400 on every request.
`RegisterHandler` (and `GET`/`POST`/…) now panics before the route reaches `DefaultRouteRegistry`
or the router, naming the method, the full path and the type. The refusal mirrors
`validator.StructCtx`, so registration refuses exactly the types validation would refuse.
`WrapHandler` panics the same way when the wrapper is built, and the per-request fallback to the
legacy reflect-per-request binder is removed. Decoding a non-struct body into `T`
was rejected: the validator refuses every non-struct pointer, so it would only turn the 500 into a
400. See [migrations.md](migrations.md) `[C69.4]`.

**Key Benefits:** a route that can never answer fails startup with its method, path and type named,
instead of failing every request at runtime.

### [ADR-122: A Returned Mandatory Publish Fails Instead of Reporting Success](adr_122_returned_mandatory_publish_fails.md)

**Date:** 2026-09-27 | **Status:** Accepted | **Breaking:** a `Mandatory: true` publish the broker returns as unroutable fails with `ErrPublishRetriesExhausted` wrapping the new `ErrPublishUnroutable`, where it returned nil

The broker answers a `Mandatory` publish that no queue is bound to receive with `basic.return` and
then `basic.ack`. The client never registered a return listener, and amqp091 drops a return that
has no listener, so the ack reported success. The client now registers a buffered return listener
on every channel generation. Before routing each ack, the dispatcher drains the buffered returns
without blocking; amqp091 delivers a publish's return before its ack, so the return is always
recorded in time. A return is matched by `message_id` through an index of pending Mandatory
publishes keyed by `(generation, message_id)`, so it costs one lookup, and a torn-down
generation's return cannot reach a live publish. A returned publish is retried within the
attempt limit on the NACK arm's 100ms backoff, which rides out a redeclare that finishes within
the retry budget, and then fails as unroutable. The retry is counted as `returned`, and the WARN
never carries the body. For every cause, the attempt that reaches the limit is no longer counted or
logged as a retry.
Non-mandatory publishes are unchanged, and the outbox relay is out of scope (#1819). The comments
that described unroutable publishes as NACKed are corrected.

**Key Benefits:** a publisher that asks the broker to refuse an unroutable message is finally told
when it was refused, instead of being told it was delivered.

---

### [ADR-123: The Streams Lane Reports a Stream the Broker Lost](adr_123_streams_lost_topology_supervisor.md)

**Date:** 2026-09-27 | **Status:** Accepted

The streams lane declared its topology once, at startup, and the client's HA layer gives a handle up
(`StatusClosed`, no callback; at client v1.9.0 that is final for every handle but a super-stream
producer) when its stream no longer exists, so a deleted stream stopped
consumption and publishing until the process restarted, with only an unstructured vendor log line to
show for it. A supervisor owned by the manager now polls every handle's status and reports each one
that closed without the manager closing it, once, at ERROR, naming the stream and the consumer or
publisher. Nothing is re-declared: the non-critical `streams` component stays unhealthy until a
restart, and a lost consumer's shutdown flush is skipped, since another replica may have re-created
its stream under the same name. An orderly shutdown is never reported: the stop path cancels the
supervisor and empties the handle lists under the manager lock before releasing it, and waits for
the supervisor to exit within the same flush budget.

**Key Benefits:** a lost stream is a structured, alertable ERROR instead of a silent outage.

---

### [ADR-124: The Server Keeps the First Registration of a Route and Refuses to Start on a Duplicate](adr_124_server_level_duplicate_route_refusal.md)

**Date:** 2026-09-27 (amended 2026-11-10, #2306) | **Status:** Accepted | **Breaking:** a service built on `server.New` that registers one route twice now keeps the first handler and fails `Start`, where the later handler used to serve; templates differing only in a parameter or wildcard name now conflict under `app` too; `RouteConflict` gains `FirstPath`, so an unkeyed `server.RouteConflict{...}` literal no longer compiles

`echo.New()` sets `AllowOverwritingRoute`, so a second `Add` of one route replaced the handler
under the kept template, and only `app` checked for duplicates — by literal template string,
while echo identifies a route by its router node, where parameter and wildcard names do not
count. The tracker now keys on that node identity, a duplicate is never added on any engine so
the first registration keeps the route, and `Server.Start` refuses before either bind with a
`*server.DuplicateRouteError` matching `server.ErrDuplicateRoute`. `app` keeps its
registration-time check, so `PostRegisterRoutes` still runs after it. Building the engines with
`AllowOverwritingRoute: false` was declined: echo's `*echo.AddRouteError` names the method and
path but neither registrant, so naming both still needs the tracker, and echo's guard compares
literal paths. See [migrations.md](migrations.md) `[C69.3]`.

**Key Benefits:** the probe exemption's template-identifies-handler invariant holds by
construction, without `app`, and every duplicate is named in one boot.

---

### [ADR-125: `source.type` Must Agree with the Resource Source](adr_125_source_type_agrees_with_resource_source.md)

**Date:** 2026-09-28 | **Status:** Accepted | **Breaking:** the build fails when `source.type` is `dynamic` without an `Options.ResourceSource` reporting `IsDynamic()`, or `static` with one that does; a single-tenant `source.type` outside `static`/`dynamic` fails `config.Validate`

`source.type` and `Options.ResourceSource.IsDynamic()` both say whether the resource keys resolve at
runtime, and nothing made them agree. The ledger modules can read only `source.type`, the app
builder reads both, and the store that serves the keys is the resource source, or the static
built-in one when there is none. `source.type: dynamic` with no resource source booted green
while every accessor failed, and a dynamic store behind `source.type: static` was probed by the
outbox and inbox `Init` but exempted by the app. An empty `source.type` (hand-built, or delivered
empty) now normalizes to `static` in every mode, a delivered value outside the enum is refused in every mode, and
`Builder.WithConfig` refuses any disagreement with a `*config.ConfigError` naming both inputs,
before anything is dialed. The readers are unchanged. See [migrations.md](migrations.md)
`[C70.1]`.

**Key Benefits:** the two inputs cannot disagree, so every reader's answer is the same whichever
one it reads.

---

### [ADR-126: A Resource Plan Decides Each Kind's Tenancy and Presence Once](adr_126_resource_plan.md)

**Date:** 2026-09-29 | **Status:** Accepted | **Breaking:** none

Each startup reader re-derived where a resource kind resolves and whether the control-plane key
`""` holds it, from raw config and `Options`, with its own exemption set, and the sets drifted
apart. An unexported Resource plan in `app/` now holds, per kind, its Tenancy and the presence of
`""` (known present, known absent, knowable only at runtime), computed once before any manager,
and derives the answers readers need: unavailable, configured, pre-init, pre-warm, the readiness
probe's lease and label, and the messaging row's stamps, streams refusal and seal tenancy. A
temporary drift ledger of eight named rows pins today's answer wherever it differs from the rule,
so behavior is unchanged; ADR-127 deletes it. `ModuleDeps.*Configured` is its first reader.
Amended by ADR-128: a row holds a third fact, what the tenant keys hold, and per-tenant messaging
whose tenant keys are known absent is unavailable too.

**Key Benefits:** one place decides each kind, and the rule's difference from today is a named,
tested list.

---

### [ADR-127: Resource Availability Follows What the Control-Plane Key Holds](adr_127_resource_plan_rule.md)

**Date:** 2026-09-29 | **Status:** Accepted | **Breaking:** a static `Options.ResourceSource` is asked for `""` at build and a lookup error fails startup; a caller store's `""` answer, not the root blocks, decides the absence WARN, the `DatabaseRequirer` abort, the #366 declarations gate and `ModuleDeps.*Configured`; shared messaging is pre-initialized, reads `not_configured` without a root broker, and refuses its declarations there; the cache pre-warms

ADR-126's drift ledger is deleted and the Resource plan's rule decides every startup answer: a kind
is unavailable when it resolves on the control-plane key `""` and `""` is known absent, pre-inits
when `""` is known present, and pre-warms unless `""` is known absent. Presence is what the store
serving `""` answers: a dynamic store is never asked, a `CacheConnector` makes the cache present,
and any other store is asked once per kind at build under `app.startup.<kind>`, with an error other
than not-configured failing startup. Amends ADR-047's exemption set, ADR-066 rule 1 (`per_tenant`
follows Tenancy) and ADR-041's startup trade-offs beside a static caller store and under shared
messaging. Amended by ADR-128: per-tenant messaging on the built-in store with static tenants none
of which sets `messaging.url` is unavailable too. See [migrations.md](migrations.md)
`[C70.2]`–`[C70.6]`.

**Key Benefits:** every startup gate, flag, lease and label asks one rule, and a caller store's own
answer for `""` is what counts.

---

### [ADR-128: The Outbox Broker Check Reads the Resource Plan](adr_128_outbox_broker_check_reads_the_resource_plan.md)

**Date:** 2026-09-29 | **Status:** Accepted | **Breaking:** a per-tenant-ledger outbox refuses `Init` exactly when `ModuleDeps.MessagingConfigured` is false, so multi-tenant `messaging.tenancy: shared` without a control-plane broker (stream-only outboxes included) and a caller static store not serving `""` beside a root broker now abort, and a hand-built `ModuleDeps` must set the flag; a shared-ledger outbox refuses exactly when the new `ModuleDeps.ControlPlaneMessagingAbsent` is true, so a caller static store not serving `""` beside a root broker now aborts it; multi-tenant `messaging.tenancy: per-tenant` on the built-in store with static tenants none of which sets `messaging.url` reads `MessagingConfigured` false, so a per-tenant-ledger outbox aborts and messaging declarations refuse startup

The outbox's #366 broker check rebuilt its answer from root config, so since ADR-127 it disagreed
with the Resource plan both ways: multi-tenant shared messaging with no root broker booted while
every relay resolve failed (#1853), and a caller store serving `""` beside an empty root block, or a
single-tenant dynamic store, was refused. The per-tenant ledger now reads
`ModuleDeps.MessagingConfigured`, runs its fan-out guard first, and names the tenants' broker or the
control-plane one by where messaging resolves; the shared ledger reads the new
`ModuleDeps.ControlPlaneMessagingAbsent`, the plan's `""` fact, instead of the root block and
`source.type`. The plan also marks per-tenant messaging unavailable on the built-in store when static
tenants exist and none sets `messaging.url`, and the #366 error then names the tenants' key. Amends
ADR-126 and ADR-127. See [migrations.md](migrations.md) `[C70.7]`–`[C70.11]`.

**Key Benefits:** the outbox and the app answer "can this relay publish?" from the same store.

### [ADR-129: httpclient Refuses a Credential-Carrying https→http Redirect Client-Wide](adr_129_httpclient_refuses_credentialed_https_downgrade.md)

**Date:** 2026-09-29 | **Status:** Accepted | **Breaking:** a followed `https`→`http` redirect whose hop carried `Authorization`, `Cookie` or `Proxy-Authorization` now fails with `ErrRedirectDowngrade`; the redirect-cap error reads `httpclient: stopped after 10 redirects`

net/http strips credential headers on a redirect by hostname only, never scheme or port. Every
client whose `*http.Client` has no `CheckRedirect` now gets the policy bearer-token-file clients
had: a hop from an `https` URL to an `http` one, carrying any of the three
request-credential headers of net/http's six sensitive ones, is refused, terminally, with the
exported `httpclient.ErrRedirectDowngrade`; ten redirects stay the cap. A caller's
`CheckRedirect` governs entirely. See [migrations.md](migrations.md) `[C70.13]`.

**Key Benefits:** no credential source reaches a cleartext hop by default, whichever option set it.

---

### [ADR-130: App-Terminated mTLS Verifies Client Certificates Against a Configured CA Bundle](adr_130_server_mtls_client_verification.md)

**Date:** 2026-09-29 | **Status:** Accepted | **Breaking:** none

Amends ADR-042's deferred client-verification split. `server.tls.clientauth` takes `""` (off),
`verify` (`VerifyClientCertIfGiven`) or `require-verify` (`RequireAndVerifyClientCert`); Go's
unverifying `request`/`require` are refused naming the valid values. On an enabled listener a
verifying policy needs exactly one of `server.tls.clientcafile`/`clientcavalue`, a client CA
without a policy is refused, and an empty, unreadable or corrupt bundle fails `Start`; staged keys
under a disabled listener WARN, as ADR-042's material does. The `MinVersion` floor is unchanged.
Only a presented, verified client certificate identifies the caller (`verify` admits a client
with none, so handlers read `VerifiedChains`); the deployment still authorizes. It composes with
`server.forwardedclientcert`: the mTLS leaf identifies the hop, the forwarded certificate the end
client. A leaf-validation hook (`server.Options.TLSVerifyPeerCertificate`, via
`server.NewWithOptions` or `app.Options.ServerOptions`) runs after chain verification and again
from `VerifyConnection` on a resumed session, skips a certless client, and fails `Start` under a
non-verifying policy. `require-verify` (not `verify`) is refused beside the probe listener.

**Key Benefits:** app-terminated partner mTLS without an LB, fail-fast on every half-configured
shape.

---

### [ADR-131: A Verified Door Republishes Stored Sealed Bytes, and `Seal` Returns Its `jti`](adr_131_sealed_bytes_publish_door.md)

**Date:** 2026-09-30 (amended 2026-10-03, #1898) | **Status:** Accepted | **Breaking:** `Publisher[T].Seal`, `jose/sealed.Seal`, `jose/sealed.SealDocument` and `messaging.Sealer.Seal` return `(data []byte, jti string, err error)`; and per the amendment, `PublishSealed` refuses at runtime an authentic body under a sign generation the producer holds without its private key

A producer that persists sealed bytes could not publish them itself. ADR-096 left no exported
bytes door, the outbox relay publishes without `Mandatory` and reports nothing back, and every
caller-side `Publish` retry minted a new `jti`. `Seal` now returns the `jti` it signed.
`Publisher[T].PublishSealed` republishes bytes the handle's own `Seal` produced, through the same
internal door as `Publish`, after three checks: `jose/sealed.Verify` (the opener's rules 1–9 and
rule 10 up to the decrypt, keys resolved as PUBLIC by entry name), that the verified sign
generation is held with its private key, and a strict equality check on the signed `tid`. Amends ADR-096 and ADR-097. See [migrations.md](migrations.md) `[C70.15]`.

**Key Benefits:** a batch producer learns synchronously that a publish failed, and a retry of
stored bytes keeps its `jti`, so the consumer's ledger dedups it.
Amended by ADR-139: `messaging.Sealer`, `RegisterSealCodec` and the verifier/opener provider
aliases are deleted; the seam is root `internal/sealruntime`, see `[C72.9]`.

**Amendment (2026-10-03, #1898):** after `jose/sealed.Verify` succeeds, `PublishSealed` admits the
body only if the producer's keystore indexes the verified sign kid's generation as
`keystore.RolePrivate`, reading the role and never the key. A public-only or absent generation is
`ErrSealedBytesRejected` with `SEAL_KID_UNKNOWN_GENERATION`, `Recoverable` true, before any broker
I/O; every earlier refusal keeps its code, and there is no opt-out. Destroying a sign private key
before the stored backlog drains now stops those republishes. See [migrations.md](migrations.md)
`[C72.10]`.

---

### [ADR-132: HTTP Server Instrumentation Moves to `echo-otel/v5`, Sanitized Inside It](adr_132_http_server_instrumentation_echo_otel.md)

**Date:** 2026-10-01 | **Status:** Accepted | **Breaking:** the HTTP server instrumentation scope becomes `github.com/labstack/echo-otel/v5`, and HTTP server metrics lose `server.address`/`server.port`

`echo-opentelemetry` is deprecated in favor of `echo-otel/v5`, which keeps its API but renames the
instrumentation scope, drops the client-chosen `server.address`/`server.port` from metrics, adds
derives span `error.type` from the status, and recovers panics, recording `panic: <value>` as the span status before
re-panicking. A second `sanitizePanicValue()` registered immediately inside the instrumentation
re-panics every panic below it as its type first, so a panic in a middleware between the
instrumentation and `Recover` cannot put its value on a span (ADR-081). See
[migrations.md](migrations.md) `[C70.17]`.

**Key Benefits:** a maintained instrumentation library, with ADR-081 kept on its new recover path.

---

### [ADR-133: Remove Compatibility Shims from the Public API](adr_133_remove_compatibility_shims.md)

**Date:** 2026-10-01 | **Status:** Accepted | **Breaking:** `logger.WithAMQPCounter`/`WithDBCounter`, `FactoryResolver.MessagingClientFactory`, `RouteRegistry.AddRoute`/`RoutesByModule`, `server.NewHandlerContextForTestWithOptions` and the `postgresql`/`oracle` `Statement`/`Transaction` aliases are removed

Five groups of exported names were documented as compatibility layers ("Retained for backward
compatibility", "kept byte-identical for apidiff compatibility", "for consistency with test
expectations"), which the manifesto's Backward Compatibility principle forbids. Each one
forwarded to a name that stays, and `MessagingClientFactory(ct, n)` forwarded less than that name does: it silently
dropped `ReadyTimeout` and the reconnect delays. They are deleted, and
`NewHandlerContextForTest` takes the variadic `...TestContextOption` signature, so every
existing call compiles unchanged. See [migrations.md](migrations.md) `[C71.1]`–`[C71.5]`.

**Key Benefits:** one spelling per operation; no deprecated door that does less than its successor.

---

### [ADR-134: Remove the Dead Database Tracking Surface](adr_134_database_dead_tracking_surface.md)

**Date:** 2026-10-01 | **Status:** Accepted | **Breaking:** ten `database` tracking re-exports (`TrackingContext`, `TrackedStatement`/`TrackedStmt`, `TrackedTransaction`/`TrackedTx`, `TrackDBOperation`, `NewTrackingSettings`, `RegisterConnectionPoolMetrics`, `DefaultSlowQueryThreshold`, `DefaultMaxQueryLength`) and `TrackedDB`/`NewTrackedDB` are removed

`database/tracking.go` re-exported the internal tracking package, and ten of those names had
no caller outside package `database`'s own tests; they are deleted. `TrackedDB`/`NewTrackedDB`
exposed `tracking.DB`, a raw-`*sql.DB` wrapper from the framework's first commits that was never
called outside its own tests; it is deleted too.
`NewTrackedConnection` over a `types.Interface` is the one tracking entry point consumers
keep. See [migrations.md](migrations.md) `[C71.6]`–`[C71.7]`.

**Key Benefits:** one public tracking wrapper instead of two; the tracking internals stop leaking through aliases.

---

### [ADR-135: Dead Public Surface Is Deleted, Not Deprecated](adr_135_dead_public_surface.md)

**Date:** 2026-10-01 | **Status:** Accepted | **Breaking:** `httpclient`'s three trace header constants, eight trace forwarders and `IsJOSEError`; 46 `testing` constants; `messaging.Client.Consume` and the mock's `Consume`/`ExpectConsume*`; `cache/testing.AssertOperationCountGreaterThan`

Names that only forward to another exported name, or that nothing references, fail the deletion
test and are deleted with no `Deprecated:` window. `httpclient`'s trace constants and forwarders
become `trace.*` (`TraceIDFromContext`, `TraceParentFromContext` and `TraceStateFromContext` become
`trace.IDFromContext`, `ParentFromContext` and `StateFromContext`), so ADR-070's detection grep,
which could not match `httpclient.WithTraceID(`, sees every call site again unless `trace` is imported
under an alias that does not end in `trace`; `httpclient.IsJOSEError` becomes `jose.IsError`.
`messaging.Client` keeps `Close` and `IsReady` and drops only `Consume`; three
`testing/fixtures` constructors return `*mocks.MockAMQPClient`, with the new
`ExpectConsumeFromQueueAny`. A consumer inlines the literal of any removed `testing` constant, and
the deprecated cache assertion becomes `AssertOperationCountAtLeast`. See [migrations.md](migrations.md) `[C71.13]`–`[C71.17]`. Amended 2026-12-31:
the `testing/fixtures` and `testing/mocks` helpers with no known caller are deleted too (`[C78.5]`).

**Key Benefits:** one spelling per name, so a consumer's grep for a call site finds all of them.

---

### [ADR-136: `app` Drops Its Hypothetical Public Seams](adr_136_app_hypothetical_seams.md)

**Date:** 2026-10-01 | **Status:** Accepted | **Breaking:** `TimeoutProvider`, `StandardTimeoutProvider`, `Options.TimeoutProvider`, `SignalHandler.WaitForSignal`, `Prober`, `RegisterStreamRuntime`, `StreamRuntime` and `App.MessagingDeclarations()` are removed from `app`

Five exported seams in `app` had no variation behind them: a timeout provider whose one
adapter was `context.WithTimeout`, an interface method nothing called, a probe interface
nothing accepted, a stream registration door no outside code could satisfy, and a getter
nothing read. Each is deleted. The shutdown timeout stays configurable through
`server.timeout.shutdown`, `SignalHandler.Notify` stays the test seam, the `/ready` SECURITY
rule moves onto `HealthStatus`, and a blank import of `messaging/streams` remains the only
stream registration. See [migrations.md](migrations.md) `[C71.8]`–`[C71.12]`.

**Key Benefits:** a smaller `app` surface with no exported name that promises a variation
the framework never offers.

---

### [ADR-137: OTLP Endpoint and TLS Config Are Authoritative Over `OTEL_*` Env](adr_137_otlp_transport_config_authoritative.md)

**Date:** 2026-10-02 (amended 2026-12-08, ADR-180, ADR-181; 2026-12-09, ADR-182) | **Status:** Accepted | **Breaking:** `OTEL_EXPORTER_OTLP_*` endpoint, insecure and trace protocol variables no longer reach the OTLP exporters, and malformed OTLP endpoints fail `Validate`; per the amendments, `*_TIMEOUT` reaches no OTLP exporter (HTTP since ADR-180, gRPC since ADR-181)

The OTLP exporters read `OTEL_EXPORTER_OTLP_*` themselves, and GoBricks never marked a
transport secure, so `*_INSECURE=true` or an `http://` env endpoint silently turned an
`insecure: false` exporter into plaintext, vendor headers included. The HTTP exporters now get
an explicit URL built from the endpoint's parsed parts with the scheme taken from `insecure`,
the trace HTTP exporter pins protobuf, and the gRPC exporters mark TLS explicitly with a
constant placeholder URL before their real target. `Validate` rejects HTTP endpoints with
userinfo, a query, a fragment, an encoded slash or no host, and gRPC `grpc://`. `*_HEADERS`,
`*_CERTIFICATE` and gRPC compression (when the config compression is not gzip) stay; `*_TIMEOUT`
is cut on HTTP by [ADR-180](adr_180_opentelemetry_go_v148.md) and on gRPC by [ADR-181](adr_181_otlp_grpc_export_timeout.md). See [migrations.md](migrations.md)
`[C72.3]` (endpoint rejections) and `[C72.4]` (environment channels).

**Key Benefits:** TLS comes from the `insecure` key alone, as documented, whatever the
process environment holds.

---

### [ADR-138: Trace Sampling Honors the Parent's Decision](adr_138_parent_based_sampling.md)

**Date:** 2026-10-02 | **Status:** Accepted | **Breaking:** an inbound `traceparent` marked not sampled now drops this service's spans at every nonzero `trace.sample.rate`, including the default `1.0`

The trace provider installed a bare ratio sampler, so a span under an upstream not-sampled
parent was recorded, exported as an orphan and propagated as sampled. The sampler is now
`ParentBased` with all four delegates written out: root spans and remote-sampled parents go
through the ratio, remote-unsampled parents are dropped, and local parents keep their
decision. Re-judging a remote sampled flag neutralizes the httpclient fallback's synthetic
`-01` `traceparent`, and `0.0` stays an off switch. See [migrations.md](migrations.md) `[C72.6]`.

**Key Benefits:** traces stay whole across services, and no caller-written flag decides
whether this service records.

---

### [ADR-139: The Sealing Seam Is Framework-Only](adr_139_sealing_seam_framework_only.md)

**Date:** 2026-10-03 | **Status:** Accepted | **Breaking:** `messaging.RegisterSealCodec`, `ConfigureSealing`, `SealingRuntime`, twelve `Seal*` type aliases and the three `SealTenancy*` constants are removed

The seal-runtime seam lived in `messaging/internal/sealruntime`, which `app` could not import, so
`messaging` re-exported it, and any package in the build could register a replacement codec or
re-aim the key store, Activation and `tid` rule for every seal-tagged handle declared after it.
The seam moves to root `internal/sealruntime` (the ADR-091 placement), `messaging/sealed`'s `init`
and the app bootstrap call it directly, and every exported door is deleted;
`SealOpenRefusedError` and `ErrSealingNotLinked` stay. Amends ADR-097 and ADR-131. See
[migrations.md](migrations.md) `[C72.9]`.

Amended 2026-10-17 (#2010): each App binds its own seal runtime (facts and instruments) to the
`*messaging.Declarations` it builds, so a second App's `Run`, successful or failed, re-aims no
handle of another App, and a seal-tagged declaration on a Declarations no App bound fails
`Validate` with the not-configured error. A module's `Init` writing `ModuleDeps` or the shared
config is refused by [ADR-205](adr_205_shared_deps_write_refusal.md), within the limits it lists; a pull `go:linkname` is below the bar. See
[migrations.md](migrations.md) `[C73.2]`.

**Key Benefits:** the blank import of `messaging/sealed` is the only codec, and no exported
symbol can install a replacement sealer or opener.

---

### [ADR-140: `X-Forwarded-Host` Counts Only From a Trusted Peer](adr_140_forwarded_host_peer_gate.md)

**Date:** 2026-10-03 | **Status:** Accepted | **Breaking:** with `multitenant.resolver.proxies: true`, `X-Forwarded-Host` from a peer outside loopback, link-local, private, unix-socket and `server.trustedproxies` fails the request with 400, and the tenant host is the header's last entry instead of its first

`SubdomainResolver` believed `X-Forwarded-Host` from any peer and took its first entry,
which behind an appending proxy is the caller's. It now applies the peer rule echo uses for
`X-Forwarded-Proto`, rebuilt from the same vetted `server.trustedproxies` list, and reads the
last entry of the last line. An untrusted peer that sends the header gets
`ErrUntrustedForwardedHost`, which `CompositeResolver` treats as terminal. Amends ADR-039
obligation 1 and extends ADR-057's trust. See [migrations.md](migrations.md) `[C72.8]`.

**Key Benefits:** one trust rule for every forwarded header, and an unlisted proxy fails
loudly instead of falling through to a caller-written tenant header.

---

### [ADR-141: Delta Temporality Keeps UpDownCounters and Gauges Cumulative](adr_141_delta_temporality_per_kind.md)

**Date:** 2026-10-03 | **Status:** Accepted | **Breaking:** under `observability.metrics.temporality: delta`, UpDownCounters, ObservableUpDownCounters and gauges export as Cumulative on OTLP endpoints, where every kind exported as Delta

The delta selector returned Delta for every instrument kind, so non-monotonic sums exported
their change per interval: constants such as `db.client.connection.max` read `0` after the first
export, and New Relic rejects delta non-monotonic sums as not meaningful. Both OTLP exporters now
take `sdkmetric.DeltaTemporalitySelector`, the OTel spec's delta preference: counters and
histograms export as Delta, the other kinds as Cumulative. The cumulative path still passes no
selector, so `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` keeps working there. See
[migrations.md](migrations.md) `[C72.12]`.

**Key Benefits:** levels export as levels, and `delta` matches the mapping every OTLP backend
expects from the spec preference.

---

### [ADR-142: Declarations Refuse a Dead-Letter Route the Set Shows Cannot Park](adr_142_dead_letter_topology_validation.md)

**Date:** 2026-10-04 | **Status:** Accepted | **Breaking:** `Declarations.Validate()` refuses a queue whose `x-dead-letter-exchange` is absent from the declaration set, or is a locally declared fanout, direct or topic exchange with no binding that delivers the dead-lettered message

Nothing read a queue's dead-letter arguments, so a raw-`Args` route, or a mutation through
`d.Exchanges`/`d.Queues`, booted green while dropping every dead-lettered message. Validation
now refuses an absent DLX with the dangling-reference remedy, a DLX with no binding, a direct
or topic DLX whose bindings cannot match `x-dead-letter-routing-key`, and one whose bindings all
use `""` when that key is unset. External, `headers`, `x-` plugin and `alternate-exchange` DLXs
pass, as do `""` and non-string arguments; every offending queue is named in one error. It
complements ADR-118. See [migrations.md](migrations.md) `[C72.13]`.

**Key Benefits:** a dead-letter route that cannot park fails at startup instead of dropping
messages silently in every tenant.

---

### [ADR-143: A Fleet Run Refuses a Tenant Whose Migration Target Another Tenant Claimed](adr_143_duplicate_migration_target_refusal.md)

**Date:** 2026-10-04 (amended 2026-10-17, ADR-149; 2026-12-29, ADR-204) | **Status:** Accepted | **Breaking:** a `MigrateAll` run in which two tenants resolve to one migration target now ends `ErrFleetSplit` instead of clean

Two tenants on one target both reported success: the second found the shared history at head,
a false green. Each `MigrateAll` call now keeps a mutex-guarded claim set; a tenant whose
target an earlier tenant of the same call claimed starts no Flyway process, and its
`TenantResult.Err` wraps `migration.ErrDuplicateMigrationTarget`, naming both tenant IDs and
never the host or credentials. The key comes from the post-`MigratorIdentity` config:
PostgreSQL with a framework-built URL is host, port, database and schema, or the effective
username when the schema is empty; Oracle is host, port, PDB and username. Conf-owned
targets and unresolved vendors are not keyed, and DNS aliases are missed. The verdict follows
[ADR-115](adr_115_fleet_migration_run_verdict.md) unchanged. See [migrations.md](migrations.md)
`[C72.14]`.

**Key Benefits:** a fleet that points two tenants at one schema no longer reports clean, and
the error says the fix is configuration, not a re-run.

---

### [ADR-144: Keystore Entry Names Are Dotted Paths, Written Nested](adr_144_dotted_keystore_entry_names.md)

**Date:** 2026-10-04 | **Status:** Accepted | **Breaking:** a key under a keystore entry that is not a field or source, or an entry nested under another entry, now fails startup instead of being dropped

A `keystore.keys` name may be a dotted path written as nested YAML, so `KEYSTORE_KEYS_TOKENS_OUR_*`
reaches entry `tokens.our` from any shell; the joined path is the name verbatim, the JOSE kid on
the wire and, for a generation, the sealed kid and inbox family. Entries must be prefix-free and
fold-distinct (`-` versus `.`); a dotted family names generations `<family>.v<N>`, an undotted one
keeps `-v<N>`, so `Generation.Kid` stays pure and no existing kid, inbox key or vector moves. One
`internal/keyname` grammar replaces four copies. Amends ADR-090 (`keystore.keys` only) and
ADR-097 (generation grammar and the selector env door). See [migrations.md](migrations.md)
`[C72.17]`.

**Key Benefits:** POSIX-settable key names and selectors without a second naming grammar.

---

### [ADR-145: A Tenant Cache Refuses a `manager` Block](adr_145_tenant_cache_manager_refusal.md)

**Date:** 2026-10-05 | **Status:** Accepted | **Breaking:** `config.Validate` refuses a static tenant's `multitenant.tenants.<id>.cache.manager` block, enabled or not, where it was accepted and never read

The single cache manager reads only the root `cache.manager`, yet a tenant cache's manager
block was accepted and, for an enabled tenant, filled with defaults nothing read, so
`multitenant.tenants.<id>.cache.manager.maxsize` changed nothing. A non-zero tenant block, judged
as written before any fill, now fails with `cache.manager.* is only supported on the root cache`,
mirroring the database's `database.manager.*` refusal; tenant blocks are no longer filled. A
tenants block that is inert (multitenancy disabled, or a dynamic source) is not judged, and the
root `cache.manager` is accepted and filled as before. See [migrations.md](migrations.md)
`[C72.25]`.

**Key Benefits:** a tenant pool setting that could never take effect fails at startup instead of
reading as tuned.

---

### [ADR-146: A Windowed Job Writes One Summary Line per Window](adr_146_windowed_job_summary.md)

**Date:** 2026-10-13 (amended 2026-12-08, ADR-180) | **Status:** Accepted | **Breaking:** none — additive; plain jobs and every other schedule door are unchanged

A `FixedRate` job's per-run action line cannot be sampled: 17,280 lines a day per replica at 5s,
plus a skip WARN per trigger while a run hangs and an ERROR stack line per panic, none carrying
domain outcomes. The opt-in `scheduler.Windowed(run, counters...)` door hands the run a typed
`Recorder` (`Count`/`Fail` against declared Counters), and the scheduler writes one fixed-key
action line per UTC-aligned `scheduler.summary.window` (default 5m), attributing each run to the
window it completes in, plus at most two edge lines per window when the failing set turns `new` or
`grew`. Per-run lines, skips and unedged panic stacks drop to DEBUG; manual triggers keep today's
line; Shutdown seals windows as partial; each Counter is an exact `Int64Counter`. Counter names
holding a default log-filter needle are refused; `log.sensitivefields` needles are not checked, a
recorded residual risk. See [migrations.md](migrations.md) `[C72.28]`.

**Key Benefits:** a high-frequency job's log volume is bounded per window, and a clean-to-failing
change is still reported at once.

---

### [ADR-147: A Predicate Operand Refuses an Aliased RawExpression](adr_147_predicate_alias_refusal.md)

**Date:** 2026-10-15 | **Status:** Accepted | **Breaking:** a `jf` value door refuses an aliased `RawExpression` with `ErrAliasInPredicate` at `ToSQL()`, where it spliced the body and dropped the alias

An alias renders only where a column is projected, and `Having` and the SET/VALUES cells already
refuse one rather than drop it. The ten `jf` predicate positions (six compare doors, both `Between`
bounds, `In`, `NotIn`) spliced an aliased expression's body and dropped the alias silently. The
shared `expressionOperand` now refuses it with the new `dbtypes.ErrAliasInPredicate`, judged on the
resolved operand after the family refusal (an `f` door still reports `ErrExpressionInFilter`) and
before `Validate()` (an alias outside the grammar reports the same sentinel). `GroupBy` and
`OrderBy` keep rendering the body without the alias by design, so one aliased expression serves
`Select`, `GroupBy` and `OrderBy`. See [migrations.md](migrations.md) `[C72.34]`.

**Key Benefits:** no predicate drops an alias the caller wrote, and the refusal names the operator
it was judged for.

---

### [ADR-148: Every Subquery Door Refuses a Vendor-Rendered Placeholder](adr_148_insubquery_placeholder_guard.md)

**Date:** 2026-10-15 | **Status:** Accepted | **Breaking:** `f.InSubquery` refuses a subquery from another `SelectQueryBuilder` implementation whose SQL carries `$N` or `:N`, where it embedded it verbatim

The outer statement numbers only `?`, so a `$1` or `:1` a foreign subquery already rendered
collides with its numbering or is invalid on the other vendor. `f.Exists`, `f.NotExists` and
`SubqueryColumn` refused it through `renderSubquery`; `f.InSubquery` kept its own copy of the
concrete branch and embedded a foreign `ToSQL()` unchecked. It now renders only through
`renderSubquery`, the one place a subquery becomes embedded SQL: a foreign `$N`/`:N` subquery
fails `ToSQL()` on either vendor under SELECT, UPDATE and DELETE, a foreign `?` subquery is
numbered by the outer statement, and this package's subqueries render as before. See
[migrations.md](migrations.md) `[C72.35]`.

**Key Benefits:** all four subquery doors share one rendering rule, so a placeholder collision
fails at `ToSQL()` instead of reaching the database.

---

### [ADR-149: A Type-less Tenant Runs With the Runner's Vendor, and an Undeliverable Migrator Identity Is Refused](adr_149_typeless_tenant_runs_with_runner_vendor.md)

**Date:** 2026-10-17 (amended 2026-12-10, ADR-183; 2026-12-29, ADR-204) | **Status:** Accepted | **Breaking:** a type-less tenant now receives its `DB_*`/`ORACLE_*` variables from its own fields or the `MigratorIdentity` overlay, and `MigrateAll` refuses an overlay whose tenant vendor is neither `postgresql` nor `oracle`

The Flyway run path resolved a type-less tenant's vendor from the runner for the URL, schema
args, conf and duplicate-target key, but the environment builder switched on the tenant's raw
`type`, so no connection variable reached Flyway: the conf's or the parent's credentials (and, on
Oracle, host and PDB) were used, with or without an overlay. The shared `MigrateFor`/`ValidateFor`/
`InfoFor` path now hands every step a copy typed with the resolved vendor, which
`TenantResult.Vendor` also reports. With `MigratorIdentity` set, a tenant whose vendor resolves to
neither is refused before the claim and before Flyway with
`migration.ErrMigratorIdentityUndeliverable`, naming only the tenant ID and type. Closes
ADR-143's type-less blind spot. See [migrations.md](migrations.md) `[C73.1]`.

**Key Benefits:** a type-less tenant connects as the identity the framework keyed and redacts,
and an overlay is either delivered or refused, never silently dropped.

---

### [ADR-150: A Missing Kid Is a Policy Opt-In, and a Kid-less Inbound Peer Is Served Imperatively](adr_150_jose_missing_kid_policy_opt_in.md)

**Date:** 2026-10-18 | **Status:** Accepted

Peers that name keys out of band send no `kid` on either JOSE object and expect kid-less
replies, but the crypto adapter refused a missing `kid` unconditionally and `Seal` always wrote
one: strictness about the peer's profile, since a bare `Open` never picks its key from the wire.
`jose.Policy` gains two bare-mode opt-ins: `AcceptMissingKid` (inbound) opens a JWE with no
`kid` member at all, and `OmitKid` (outbound) writes neither the member nor a recipient key id.
Only a literally absent member counts as missing; a written `""` or `null` is compared and
refused as `JOSE_KID_UNKNOWN`, failing closed where go-jose reads `null` as absent, and
`DecryptKid` / `EncryptKid` stay required. Either field outside bare mode is
`JOSE_POLICY_MODE_MISMATCH`, except `AcceptMissingKid` in the minimal JWS-of-JWE mode, and in the
wrong direction `JOSE_POLICY_DIRECTION_MISMATCH`. The ADR also records what #2142 implements (an
open-only `RS512` minimal JWS-of-JWE mode, where `AcceptMissingKid` covers both tokens, and
detachment as an envelope a pure helper reattaches, so `Seal` / `Open` stay the only two doors),
why the server path stays imperative (#2165's recipe), and the non-goals (`A256CBC-HS512`, SHA-1
RSA-OAEP, PEM loading, a server-first-class door, replay judgment). Not breaking.

**Key Benefits:** a kid-less peer is served through the existing doors and `WithJOSE` with no
new surface, and every existing peer keeps the strict kid refusal.

---

### [ADR-152: An Over-Limit Request Body Answers 413 `BODY_TOO_LARGE` at Any Length](adr_152_body_too_large_one_code.md)

**Date:** 2026-10-25 | **Status:** Accepted | **Breaking:** a 413 carries `BODY_TOO_LARGE` instead of `INTERNAL_ERROR`, and an oversize chunked body to a typed `application/json` route answers 413 instead of 400

An over-limit body answered 413 `INTERNAL_ERROR` when its `Content-Length` was known
(`statusToErrorCode` had no 413 arm) and 400 `BAD_REQUEST` when it was not (every bind failure
mapped to 400). Every over-limit rejection outside the JOSE pre-trust read now answers 413
`BODY_TOO_LARGE`, "Request Entity Too Large", with no details in production. `isRequestTooLarge` moves to
`server/errors.go` as the one predicate the JOSE read and the bind path share, and also matches
echo's 413 sentinel wrapped in a 400 `HTTPError`. An unknown-length JOSE overflow keeps
`JOSE_BODY_TOO_LARGE`; raw-response routes keep a length-dependent envelope shape (#2177). See
[migrations.md](migrations.md) `[C73.6]`.

**Key Benefits:** one code for one condition, whatever the client sent, with no new exported
surface.

---

### [ADR-153: Retired Messaging Keys Fail Startup Instead of Being Ignored](adr_153_retired_messaging_keys_refused.md)

**Date:** 2026-10-25 | **Status:** Accepted

No framework code ever read `messaging.broker.virtualhost`, `messaging.routing.exchange`,
`messaging.routing.key` or `messaging.headers`. The AMQP client dials `messaging.broker.url`
verbatim, so a path-less URL beside `virtualhost: orders` connected to `/`, while the shipped
templates advertised all four keys. The fields are removed (`BrokerConfig.VirtualHost`,
`MessagingConfig.Routing` with `RoutingConfig`, `MessagingConfig.Headers`). A presence check on the
ADR-104 record, run beside the delivered-empty rejections, fails startup on any delivery of one,
an empty value, a YAML null and any key under `messaging.headers` included. Each refusal names the
key and where the setting belongs: the URL path for the vhost, with each `/` encoded as `%2F`, and
`messaging.PublisherOptions` for the rest. It never echoes the broker URL. `LoadFromMap` stays
silent because it skips `Validate`. This departs from ADR-024's silent fallback for old keys, as
ADR-091 and ADR-144 did. Breaking.

**Key Benefits:** a vhost written where nothing reads it fails at startup instead of connecting to
`/`, and the templates stop advertising settings that do not exist.

---

### [ADR-154: A Zero Server Idle Timeout Takes the Default, and a Negative Fails](adr_154_server_idle_timeout_zero_takes_default.md)

**Date:** 2026-10-25 | **Status:** Accepted | **Breaking:** a zero `server.timeout.idle`, explicit or left unset in a hand-built config, takes the 75s default instead of running at `server.timeout.read`, and a negative fails startup instead of disabling the idle timeout

Config validation never read the idle key, so net/http decided its edge values on both listeners:
a zero ran at `ReadTimeout` and a negative disabled the idle timeout, with no error or log line.
`normalizeServer` now applies ADR-075's duration rule through `applyNonNegativeDefault` on every
config door (`config.Load`, `config.Validate`, `app.NewWithConfig`, `Builder.WithConfig`): a zero
becomes `DefaultServerIdleTimeout`, a negative fails with `server.timeout.idle: must be
non-negative`. The key moves to `derivedDefaultKeys`, so the koanf default is rendered from that
fill. Read, write, middleware and shutdown stay fail-on-zero; the `server` package does not change.
See [migrations.md](migrations.md) `[C73.8]`.

**Key Benefits:** one constant decides the idle default on every config door listed above, and a
value net/http would reinterpret is filled or refused at startup. A config handed to `server.New`
or `server.NewWithOptions` without `config.Validate` is outside this rule.

---

### [ADR-155: Framework-Built Route Doors Refuse Echo's Reserved Engine Methods](adr_155_reserved_engine_methods_refused.md)

**Date:** 2026-10-28 (amended 2026-11-10, #2306) | **Status:** Accepted | **Breaking:** a route registered with `echo_route_not_found` or `echo_route_any` through a framework-built route door now fails the framework server's `Start`, and app startup when its server reports `RouteConflicts()` (an injected `ServerRunner` without that method is left to its own `Start`), where `echo_route_not_found` replaced, or was replaced by, a middleware-bearing group's catch-all in registration order and `echo_route_any` answered every method there without the group's middleware; `RouteConflict` gains `Reason`, so an unkeyed `server.RouteConflict{...}` literal no longer compiles

Every route door accepted echo's two sentinel methods, so a module's not-found handler at a
middleware-bearing group's `<prefix>/*` and the group's own catch-all replaced each other in
registration order, outside the duplicate-route tracker, and `echo_route_any` there answered every
method without the group middleware. ADR-124's premise that catch-alls serve no module handler was
false. `routeAdmission.admit` now refuses both methods before keying, records the refusal with
`Reason` `RouteConflictReasonReservedMethod`, and neither describes nor adds the route.
`RegisterHandler` given a registrar the framework did not build (a test fake) skips admission, so
the refusal does not apply there.
`*server.DuplicateRouteError` stays the one error and `errors.Is(err, server.ErrDuplicateRoute)`
holds for both reasons; a duplicate-only error reads as before. Echo's own catch-alls never pass
through admission and are unaffected. Per-module custom 404 handlers are unsupported, and no
replacement is provided. See [migrations.md](migrations.md) `[C73.12]`.

**Key Benefits:** the catch-all premise ADR-124 assumed now holds by construction: no route
registered through a framework-built door can take a group's catch-all over, so a group's gates
run on every sub-path that no route claims. A route registered outside the group, such as
`GET <prefix>/*` on `ModuleGroup()`, is admitted and skips the group's middleware, as before, so a
route that needs a group's gate must register on that group.

---

### [ADR-156: Delivered-Empty Checks Find a Key Under Every Spelling Decode Accepts](adr_156_delivered_empty_checks_match_every_spelling.md)

**Date:** 2026-10-28 | **Status:** Accepted | **Breaking:** a mixed-case empty or null `server.probes.host`, `debug.allowedips` or database identity key, or two spellings of one with one empty, fails startup where it booted

mapstructure decodes a key whose segments differ only by case, falling back to
`strings.EqualFold`, but the delivered-empty checks of ADR-051, ADR-078 and ADR-120 asked the
ADR-104 presence record for the lowercase spelling only, and ADR-153's retired-key check folded
with `strings.ToLower`. One key lookup, `Config.deliveries`, now matches every recorded path
segment by segment with `EqualFold` and returns each match with its raw value. Emptiness is read
at the matched path; two spellings of one key are refused at decode as ADR-157 twins. A named
database section
reports ADR-051's message instead of "incomplete". See [migrations.md](migrations.md) `[C73.13]`.

**Key Benefits:** the checks see what decode sees, so a template that renders `Host: ""` fails at
startup instead of widening a bind or emptying an allowlist.

### [ADR-157: A Config Key Decode Would Read Under Another Spelling Fails Startup](adr_157_config_key_spelling_refused.md)

**Date:** 2026-10-28 | **Status:** Accepted | **Breaking:** a root key that case-folds to a framework section name without being spelled as it (`App:`, `Observability:`) fails `config.Load` and `config.LoadFromMap`, and so do two keys of one map node that differ only by case, a mixed-case override of a framework default included

mapstructure decodes a key into a field by an exact match first and `strings.EqualFold` otherwise,
while `Config.Exists`, the getters and the observability bootstrap name a key by its exact
spelling. So `Observability:` booted the no-op telemetry provider, `App:` was dropped beside the
lowercase `app` defaults, and of two twins such as `Port` and `port` one was dropped, possibly a
different one per run. `configSource.decode` now refuses, before it unmarshals, a root key that
folds to a `configSections` name without equaling it (`config_invalid: app is spelled App; …`),
naming every spelling and never a value, so `go-bricks-migrate --source-config` refuses too. The
fold-twin rule refuses two such keys at any map node, from any layer, framework defaults
included, naming each spelling and the variable that reaches the lowercase one (`[C73.19]`).
Refuse, not normalize: lowercasing at load would break ADR-090's check and change keystore kids
and header names. Environment variables alone and a lone mixed-case key below the root with no
twin are unaffected. See [migrations.md](migrations.md) `[C73.14]`, `[C73.19]`.

**Key Benefits:** a framework section is read under one spelling by decode and by every exact-name
lookup, and a misspelled section, or a mixed-case override beside its default, that the framework
would have ignored fails at startup instead.

---

### [ADR-158: The Unjudged `QueryBuilder` Comparator Methods Are Deleted](adr_158_unjudged_qb_comparators_deleted.md)

**Date:** 2026-10-28 | **Status:** Accepted | **Breaking:** `Eq`, `NotEq`, `Lt`, `LtOrEq`, `Gt` and `GtOrEq` on `*database.QueryBuilder` are removed, so a call fails to compile

The six methods, promoted onto the exported builder by embedding and absent from
`types.QueryBuilderInterface`, quoted their column through the ADR-082 funnel and returned the
matching squirrel map with the value stored as written. The value skipped the operand judge every
Filter value door runs: a `RawExpression` was bound as an argument the driver rejected, where `f`
refuses it with `ErrExpressionInFilter`; a `driver.Valuer` was asked before a nil check; and a
list's elements reached the driver unjudged. The maps could not reach the framework's `Where`, and
nothing in the framework called them. They are deleted, as ADR-135 deletes dead surface, rather
than routed through the judge or deprecated; `qb.Filter().Eq/NotEq/Lt/Lte/Gt/Gte` replace them.
See [migrations.md](migrations.md) `[C73.17]`.

**Key Benefits:** every comparison built through go-bricks passes the operand judge, and the
exported builder loses six names that duplicated the Filter doors under weaker rules.

---

### [ADR-159: One Credential-URL Posture](adr_159_one_credential_url_posture.md)

**Date:** 2026-10-28 (amended 2026-11-09, #2262; 2026-12-11) | **Status:** Accepted

`internal/credurl` is the one credential-URL renderer, and `Redact` gives its posture: scheme,
host, port and path kept, the password `xxxxx`, the username kept only beside a non-empty password
and only when it holds no `@`, `/`, `?` or `#`,
a non-empty query `?xxxxx`, the fragment dropped. `RedactError`, behind the AMQP `connect()` dial
error, the streams environment and start errors and the Oracle DSN error, renders through the same
rules, where it kept the query and a lone username and trusted url.Parse once it accepted the URL.
`RedactURLError` does the same, with the userinfo dropped, behind the httpclient transport and
request-build errors and the migration control-plane source's errors.
An unencoded `/`, `?` or `#` in a password makes url.Parse end the authority early, so the userinfo
now runs to the last `@` after `://`, across the `#` url.Parse cut on the `*url.Error` path, with
all after it masked when a `?` precedes it, and a rejected URL with no `@` is masked from its first
`:` to the end of its authority. Input without a
scheme separator renders `xxxxx`. Refusing a misparsed URL before the dial is left open. See
[migrations.md](migrations.md) `[C73.18]`. Amended 2026-12-11: a value an enum-valued config key
refuses (`database.type`, `cache.type`, …) is echoed only when it is a plain identifier,
`[C75.21]`.

Amended 2026-11-09 (#2274, #2272, #2271, #2273): a URL url.Parse rejects, or reads with no host,
renders whole as `xxxxx` at every door, the error doors included, so the rejected-without-`@` rule
is gone. Vendor text is also masked where it echoes a digit-only port as the integer a driver
dials, or text the driver percent-decoded (a hostname, a path, a query key or value), and the
stream client's rebuilt URI is recognized under a substituted username. See `[C74.1]`.

**Key Benefits:** a password that url.Parse misreads as host, port or path no longer reaches error
text, and the query, a lone username and a non-URL DSN are masked with it.

### [ADR-160: The Global Rate Limiter Keys on the Client IP Only](adr_160_rate_limit_keys_on_client_ip.md)

**Date:** 2026-10-31 | **Status:** Accepted | **Breaking:** `app.rate.limit` becomes a per-client-IP budget for every request, whether or not a tenant resolved (before, a resolved tenant had its own bucket); `server.RateLimit` keys the same way

The built-in limiter keyed on the resolved tenant when there was one, and the tenant is whatever the
caller wrote. Rotating tenant values bought one address a fresh bucket per value, naming a victim
tenant drained its bucket and read its `X-RateLimit-Remaining`, and the store grew by one entry per
value. The built-in limiter and `server.RateLimit` now key on `RealIP()` alone; burst, cleanup and
`<= 0` disabling are unchanged. The new `server.TenantRateLimit` limits per context tenant with the
same derivation, passes a tenant-less request through uncharged, and is never installed by the
framework: it goes in the same `RouteRegistrar.Group` call as `auth.Middleware`, listed after it and
after the application's tenant-authorization check.
Every client behind one NAT or gateway now shares a bucket, and `server.trustedproxies` decides the
key. Closes the tenant-keyed half of F23 that [ADR-057](adr_057_trusted_proxy_ip_extraction.md) left
open. See [migrations.md](migrations.md) `[C73.20]`. Amended by ADR-164: on a tenant-owned route
family, `server.TenantRateLimit` goes in the family's `Use`, before the family's routes are
registered, not beside `auth.Middleware` in `TenantPolicy.Authenticate`, where no tenant exists yet.

**Key Benefits:** no caller-chosen string keys a framework rate-limit bucket by default, limiter memory
is bounded by client addresses, and a per-tenant budget is an explicit, post-authentication choice.

### [ADR-161: An Unknown Tenant Is a Client Fault](adr_161_unknown_tenant_is_a_client_fault.md)

**Date:** 2026-10-31 | **Status:** Accepted | **Breaking:** a well-formed tenant absent from the built-in store answers 400 `BAD_REQUEST` "Invalid tenant" plus a WARN at its first per-tenant accessor, from a raw handler or a middleware, instead of 500 `INTERNAL_ERROR` and `ERROR "unhandled error"`

The tenant seat checks form, not existence, so a well-formed unknown tenant reached the handler, and
the built-in store's error for it, a `*config.ConfigError` no sentinel matched, became a 500. The store
now joins `multitenant.ErrUnknownTenant` on its absent-key branch only, and `classifyError` answers it
with the seat's malformed-tenant 400 and one WARN with `reason="unknown tenant"` and the route template
as `path`, never the tenant ID. Typed handlers reach the same answer through
`server.NewUnknownTenantError(err)`, which is fail-closed: any cause that is not the sentinel answers
500. One refusal writer serves `classifyError` and `handlerWrapper.dispatchResponse`; a raw-response or
JOSE route renders the answer in its own shape. A dynamic store wraps the sentinel only when it knows
the tenant does not exist. The seat still does no existence check (until ADR-170, for a path-read tenant). Amended by ADR-167: the WARN's
`path` is the masked template rendering (`/REDACTED/orders`), not the template. Amended by ADR-170:
under a path-reading resolver the seat writes a path-read tenant only when the store holds it, and
the handler adapters answer this 400 for any other, the raw adapter through the same writer. See
[migrations.md](migrations.md) `[C73.21]`.

**Key Benefits:** a caller's unknown tenant is a client fault on every handler shape, it no longer
pages an operator, and a store error that does not wrap `multitenant.ErrUnknownTenant` never
earns the unknown-tenant 400.

### [ADR-162: The Tenant-ID Grammar Is Fixed and Enforced at Every Write Door](adr_162_tenant_id_grammar_is_fixed.md)

**Date:** 2026-10-31 | **Status:** Accepted | **Breaking:** a static `multitenant.tenants` key over 64 bytes fails startup, a publish whose context tenant or replay key fails the grammar returns an error wrapping `multitenant.ErrInvalidTenantID` and sends or persists nothing, and a pending outbox row stored under such a stamp parks at `MaxRetries`

`^[a-z0-9-]{1,64}$`, applied through `multitenant.ValidateTenantID`, is the one tenant-ID grammar
and is never configurable. It is the fleet-wide wire contract of the `x-tenant-id` stamp, which
per-service configuration cannot keep in agreement, and the isolation invariant for the key spaces a
tenant ID shares: the `named:` database keys, the cache key delimiter `:` (ADR-117) and the 64-byte
`jose/sealed` `MaxTenantIDLen`. Only the HTTP seat and the stamp read enforced it, so a static key
over 64 bytes booted unreachable, and a publish stamped an off-grammar tenant that a shared-tenancy
consumer refused on another service. `checkMultitenantTenantEntry` now applies it after the ADR-090
section-name check, `tenantstamp.Resolve` applies it to a non-empty decided stamp after the conflict
rule, and both outbox shippers park a stored off-grammar stamp as poison. A tenant identity that
does not fit is mapped into the grammar where it is set: at the `multitenant.SetTenant` caller today,
in a route family's `Tenant` step once #2166 lands. The unread
`multitenant.validation.pattern` leaves `config.example.yaml`. See [migrations.md](migrations.md)
`[C73.22]`.

**Key Benefits:** an off-grammar tenant fails where it is written, at startup or at the publish call,
instead of as a dead letter on the consuming service, and the rule that keeps a tenant ID out of the
named-database and other tenants' cache key spaces is a recorded contract, not a convention.

### [ADR-163: Migration Tenant IDs Follow the Framework Grammar](adr_163_migration_tenant_ids_follow_framework_grammar.md)

**Date:** 2026-10-31 | **Status:** Accepted | **Breaking:** `SecretsProvider.DBConfig` refuses a tenant ID outside `^[a-z0-9-]{1,64}$` where it admitted `^[A-Za-z0-9_-]{1,128}$`, and `migration.ErrInvalidTenantID` is removed; the HTTP tenant source fails a listing that holds such an ID

Migration checked tenant IDs with its own, wider rule, so a run provisioned tenants the HTTP seat and
the stamp reader refuse, and the HTTP tenant source passed whatever the control plane listed. Both
doors now call `multitenant.ValidateTenantID`: the secrets provider before `NameFor` or `Fetch`, the
source per non-blank trimmed `id`, failing the whole listing with the page and entry, never the
value, so `MigrateAll` dispatches nothing. `ContractError.Error()` quotes the envelope's `code` and
`message`. Amends [ADR-018](adr_018_multi_tenant_migration_cli.md). See
[migrations.md](migrations.md) `[C73.23]`.

**Key Benefits:** migration provisions only tenants the runtime can resolve, and no control-plane
text reaches an operator terminal or CI log unescaped through the source.

---

### [ADR-164: A Tenant-Owned Route Family Resolves Its Own Tenant](adr_164_tenant_owned_route_family.md)

**Date:** 2026-11-02 (amended 2026-11-10, #2306) | **Status:** Accepted

Tenant resolution was one seat on the root chain, ahead of every group and route middleware, with
its resolver from `multitenant.resolver.*` only, so no module could name the tenant from a catalog
lookup built in `Init` or from a claim its own authentication verified, and the seat's 400 answered
before a family's own authentication. `server.TenantOwnedGroup(r, prefix, server.TenantPolicy{...})`
mounts a family whose optional `Authenticate` steps run first, whose required `Tenant` step returns
the tenant ID without writing the response, and whose optional `Deny` (`DenyBodyless` by default)
is the only writer of client-fault bytes; five ordered rules pick which faults are the client's,
and server faults and every error after the publish stay framework-rendered. The framework checks the ID
against the ADR-162 grammar, answering 500 when it fails, and publishes it. The root seat skips
owned routes and leaves evidence that a leaf guard around every family handler requires, with
exactly the published tenant. `auth.TenantClaim` reads the tenant from a verified claim. Call-site
mistakes panic, and a route or middleware-bearing group under an owned prefix that did not come
through the family is a `RouteConflictReasonTenantOwned` conflict that fails startup.
Amends ADR-036 (startup refuses global middleware beside a tenant-owned family), ADR-039 (the root
seat and its composite chain skip family routes) and ADR-160 (`server.TenantRateLimit` goes in the
family's `Use`).

**Key Benefits:** a family can name its tenant from a path key, a catalog lookup or a verified claim
and answer its own client faults in its own bytes, a skipped seat stays fail-closed, and a binary
without a family keeps its request path and allocations unchanged.

---

### [ADR-165: `server.TestContextOption` Becomes the Sealed `server.TestContextSeeder`](adr_165_test_context_seeder_opaque.md)

**Date:** 2026-11-03 | **Status:** Accepted | **Breaking:** `server.TestContextOption` is removed for `server.TestContextSeeder`, an interface with one unexported method, so every spelling of the old name, a consumer-written option, a conversion `server.TestContextOption(f)` or a direct call `opt(&c)` fails to compile

The option type behind `NewHandlerContextForTest` was a public func type, so a consumer could write
its own option, although one could do nothing a caller cannot do through `cfg` or on the returned
context, and the framework could not change how an option seeds the synthetic context without breaking
consumers. The type is renamed `TestContextSeeder`, the -er name an exported single-method
interface takes (ADR-013), and only package `server` can define its seeding method. `WithRouteTemplate` and
`NewHandlerContextForTest` keep their names and behavior and now spell the new type. See
[migrations.md](migrations.md) `[C73.27]`.

**Key Benefits:** the framework can change how an option seeds the synthetic context without
breaking a consumer, `WithRouteTemplate` is the whole option surface, and the S8196 rename rides
the break this change already makes.

---

### [ADR-166: `server.SetupMiddlewares` Is Unexported](adr_166_setup_middlewares_unexported.md)

**Date:** 2026-11-03 | **Status:** Accepted | **Breaking:** `server.SetupMiddlewares` is removed, so a call fails to compile

`server.SetupMiddlewares` installed the framework chain on any `*echo.Echo`, so a consumer could
build an engine without the masking router every framework engine carries, where each inbound path
would render as the bare `REDACTED` (#2212). It is removed with no replacement export: only
`newServer`, which `server.New`, `server.NewWithOptions` and so the App reach, installs the chain,
through the unexported `setupMiddlewares` on an engine `newEngine` built. The chain, its order and
every consumer middleware door are unchanged. Amends ADR-034, closing its scope note; the one
remaining `echo.*` type on the consumer surface is `WrapHandler`'s `echo.HandlerFunc` return.
See [migrations.md](migrations.md) `[C73.28]`.

**Key Benefits:** the last exported signature taking `*echo.Echo` leaves the consumer surface;
calls to `SetupMiddlewares` fail to compile instead of rendering unusable paths at run time. An
engine a consumer builds directly with `echo.New()` still runs, without the masking router or the
framework chain, so it is outside the framework's guarantees.

---

### [ADR-167: Inbound Paths Render From the Matched Route Template](adr_167_inbound_paths_render_from_route_template.md)

**Date:** 2026-11-03 (amended 2026-11-10) | **Status:** Accepted | **Breaking:** `url.path`, the access-log message and every framework WARN and ERROR `path` print the masked route template, never the request path

A request path is caller-written, so a card number in a segment reached the access log's
`url.path` and message, the span's `url.path` and six framework WARN and ERROR lines as sent; the
log filter matches field names and cannot catch it. Every one of those sinks now prints
`maskedPath(c)`: the matched template with each parameter and the wildcard tail replaced by
`REDACTED` (`GET /cards/<PAN>` prints `/cards/REDACTED`), the bare `REDACTED` when no template
matched. The unknown-tenant WARN (ADR-161) and the family refusal ERROR (ADR-164) print the same
rendering instead of the template. Each engine logs one `[server.paths]` INFO line at startup
naming the rule, the listener and the token. `http.route` is unchanged. The probe skip keeps its raw-path comparison key inline, and the helper
that also fed the access log and span is deleted. See [migrations.md](migrations.md) `[C73.29]`.

**Key Benefits:** no request path byte reaches a framework-owned inbound sink, at zero allocations,
and every seat prints one rendering. Out of scope, and unchanged: consumer reads of `Request().URL`
or `HandlerContext.Param`, consumer error text, the request method token, and path-read tenant IDs
(later #2212 links).

---

### [ADR-168: Framework Route Roots Are Reserved Under a Path-Reading Resolver](adr_168_framework_route_roots_reserved.md)

**Date:** 2026-11-04 | **Status:** Accepted | **Breaking:** under a path-reading tenant resolver, a consumer route, middleware-bearing group or tenant-owned family at or below `<base>/_sys` or the enabled debug prefix fails startup, as does an enabled `debug.pathprefix` at the engine root or at or above `server.path.base`; under every resolver `RouteDescriptor.Package` names the handler's package

Under a resolver that may read the path (`multitenant.MayReadPath`), route admission reserves the
framework route roots, the scheduler's `<base>/_sys` (`internal/pathutil.SystemPrefix`) and, with
`debug.enabled`, `debug.pathprefix`: a route, middleware-bearing group or `TenantOwnedGroup`
family at or below one, from any package but `scheduler` or `app`, other than the server's `GET`
and `HEAD` probes, is a `RouteConflictReasonFrameworkRoot`
conflict in the `*DuplicateRouteError`, or a panic after Start. A route's package is its handler
function's, set before the `RouteOption`s and stamped again after them (an embedding registrar's typed fallback admits as
`server`, which is not admitted); a caller frame named
`app` or `server` for a direct `RegisterHandler` call or an embedding registrar. `server.New`
refuses a debug prefix that would cover the module routes, naming `debug.pathprefix` and
`server.path.base`. See [migrations.md](migrations.md) `[C73.34]`.

**Key Benefits:** only framework handlers, and middleware on groups at or below a root, sit under
the roots, which ADR-169's tenant skip relies on; middleware above a root and global middleware
still run there.

---

### [ADR-169: Framework Routes Skip Tenant Resolution Under a Path-Reading Resolver](adr_169_framework_routes_skip_path_tenant.md)

**Date:** 2026-11-03 | **Status:** Accepted | **Breaking:** under a path-reading tenant resolver, the framework's `/_sys` and debug routes carry no tenant, so global middleware sees none there, a composite chain's header or subdomain tenant included

A path resolver read a tenant out of the framework's own routes: `<base>/_sys/job` failed the tenant
grammar (400), and a segment such as `job` could be taken for a tenant. Under a resolver that may
read the path (`multitenant.MayReadPath`), the tenant seat now skips every matched template under
the framework route roots ADR-168 reserves, the scheduler root `<base>/_sys` and, with
`debug.enabled`, `debug.pathprefix`, as it skips the probes; admission and the seat read one list,
so the skip never reaches a consumer handler. See [migrations.md](migrations.md) `[C73.35]`.

**Key Benefits:** the framework's own routes answer under path tenancy, and the skip is total over
roots no consumer can register under.

---

### [ADR-170: A Path-Read Tenant Is Written Only When the Store Holds It](adr_170_path_tenant_written_only_when_store_holds_it.md)

**Date:** 2026-11-03 | **Status:** Accepted | **Breaking:** under a path-reading tenant resolver, a path tenant the store does not hold answers 400 "Invalid tenant" from the handler adapter and is never written to the request

A path resolver's tenant is caller-written, and the seat checked its form, not whether the store
holds it, before writing it to the request. The framework seat
now resolves through `multitenant.Resolve` and writes a path-read id only when
`server.Options.TenantChecker.HasTenant` answers true; the App sets that checker from its resource
source. Any other path id is never written: the request runs on with an id-free marker, and the
typed and raw handler adapters answer 400 after route-group middleware and JOSE inbound
verification, before binding, with the seat's `reason="unknown tenant"` WARN. A path-reading
server with no checker fails `Start`; one with a checker writes a `[server.tenant]` startup line
naming the store. Header- and subdomain-won tenants are unchanged, and so was the public `server.TenantMiddleware` until ADR-172 gave it the same check. Reverses ADR-036's
"tenant already in context" for such requests. See [migrations.md](migrations.md) `[C73.36]`.

**Key Benefits:** a caller-written path segment reaches no framework sink unless the store vouches
for it, and no response before the adapter differs by tenant existence.

---

### [ADR-171: app.New Refuses Tenant Wiring the Resource Source Cannot Vouch For](adr_171_app_refuses_tenant_wiring_store_cannot_vouch_for.md)

**Date:** 2026-11-08 | **Status:** Accepted | **Breaking:** `app.New` refuses `ServerOptions.TenantChecker`, and under path tenancy `Options.Server`, a resource source without `HasTenant` and an empty built-in store; `Start` refuses a check that is a nil pointer, panics or answers true for `""`

ADR-170 made the resource source the one authority on which tenants exist, but the App replaced a
`ServerOptions.TenantChecker` without a word and used a supplied `Options.Server` with its own
checker. `checkPathTenantExistence` now runs in `Builder.WithConfig`, before any dial, and refuses
`ServerOptions.TenantChecker` under any resolver; under `multitenant.enabled` with a resolver that
reads the path (`ResolverConfig.ReadsPath`) it also refuses `Options.Server`, a resource source
without `HasTenant`, and a built-in store holding no tenant. The server probes its check once at
construction (`vetExistence`): a nil pointer, a `HasTenant("")` that panics or one that answers
true refuses `Start`. Amends ADR-170 decision 3. See [migrations.md](migrations.md) `[C73.38]`.

**Key Benefits:** one existence authority, and wiring that cannot answer fails before anything is
dialed.

---

### [ADR-172: Every Tenant Door Asks the Tenant Existence Check](adr_172_public_tenant_middleware_takes_existence_check.md)

**Date:** 2026-11-08 | **Status:** Accepted | **Breaking:** `server.TenantMiddleware` takes a third parameter, `exists multitenant.TenantChecker`, and nil panics at construction for a resolver that may read the path; `TenantOwnedGroup` panics on a Server with no tenant existence check; a path tenant the check does not hold, a family tenant it does not hold, or a resolved tenant that disagrees with the seated one answers 400

The public `server.TenantMiddleware` wrote any id its resolver returned, and a tenant-owned
family's `Tenant` step published any id that passed the grammar, where the framework seat has
checked a path-read id since ADR-170. The public door now takes the check as its third argument
and asks it the same way; `exists` may be nil only for the framework header and subdomain
resolvers, and a check that fails ADR-171's construction probe panics at construction. A family
publishes its tenant only when the Server's `Options.TenantChecker` holds it: a grammar-valid id it
does not hold reaches its policy's `Deny` (400), a grammar-failing id a framework 500, and `TenantOwnedGroup` panics on a Server with no check. In the seat and the
public door a resolved id that differs from a tenant already in context writes nothing and the
adapter answers 400. Every door validates the tenant-ID grammar, wrapping a hand-built resolver in
the default pattern, refuses reserved-prefix ids, and asks only about plain tenant keys. Refusals come from the adapter
so that no response before it differs by tenant existence. See [migrations.md](migrations.md) `[C73.39]`.

**Key Benefits:** every door to the request context applies one rule for a tenant, and a door
wired without a check fails at construction instead of serving.

---

### [ADR-173: Typed Handlers Bind Every Promoted URL and Header Field From One Plan](adr_173_promoted_field_binding.md)

**Date:** 2026-11-08 | **Status:** Accepted | **Breaking:** embedded `param`/`query`/`header` fields bind under every Content-Type and beat the JSON body; case-variant keys stop binding; a URL or header tag in a named nested struct or on a struct-typed field fails registration

The binding plan read top-level fields only, and the JSON step ran echo's `BindPathValues` and
`BindQueryParams`, which recurse into embeds and match keys case-insensitively. An embedded field
therefore bound only under a JSON Content-Type, and on POST, PUT and PATCH the body decode
overwrote its path value. The plan now walks every Go-promoted field (`reflect.VisibleFields`:
value, pointer and unexported-type embeds), the JSON step only decodes the body, and the URL and
header overlay runs after it at every depth with exact key matching. Registration refuses a URL or
header tag inside a named nested struct, on a struct-typed field, or behind an embedded pointer to
an unexported type. See [migrations.md](migrations.md) `[C73.41]`.

**Key Benefits:** one binding rule under every Content-Type, and a bound URL or header value is
never replaced by the body.

---

### [ADR-174: `PathResolver` Reads the Path the Router Matches](adr_174_path_resolver_reads_routed_path.md)

**Date:** 2026-11-08 | **Status:** Accepted | **Breaking:** a tenant segment or `PathResolver.Prefix` that arrives percent-encoded no longer resolves: `/%61cme/...` reads `%61cme`, which the tenant-ID grammar refuses with 400, and an encoded prefix no longer matches

`multitenant.PathResolver` split the decoded `URL.Path` while echo's router matches `URL.RawPath`
whenever net/url keeps one, so an encoded slash in an earlier segment shifted the resolver's
segment index but not the router's, and the tenant in context and the route's own path parameter
could name different segments. The resolver now splits `cmp.Or(RawPath, Path)`, the router's own
selection, and returns the segment as sent, still escaped, as the router binds parameter values.
No signature or configuration key moves. See [migrations.md](migrations.md) `[C73.42]`.

**Key Benefits:** the tenant and a route parameter at the same position always name the same
segment, which ADR-170's existence check cannot guarantee when both ids are tenants the store
holds.

---

### [ADR-175: A Broker URL the AMQP Client Cannot Parse Fails Startup](adr_175_malformed_broker_url_fails_startup.md)

**Date:** 2026-11-09 | **Status:** Accepted | **Breaking:** a `messaging.broker.url` or static tenant `messaging.url` that `amqp.ParseURI` refuses, or that writes a port outside 1-65535, fails `config.Validate` instead of failing at the dial

Startup checked the broker URLs only for being non-empty, so a URL the client could never parse
surfaced at the first dial and was retried forever: consumers failed after the 30s readiness wait
with a generic timeout, and a publisher-only or per-tenant service booted. Every statically
configured AMQP URL now passes the client's own parser plus a port range check at startup, and
`messaging.Manager` applies the same check to a URL a dynamic source resolves, before the client
factory runs. The message is fixed text: the key, one reason class and the percent-encoding
remedy, never the URL. See [migrations.md](migrations.md) `[C74.2]`.

**Key Benefits:** a malformed broker URL names its key at startup instead of hiding behind a
readiness timeout, with no part of the URL or its credentials in the message.

### [ADR-176: A Broker URL With an Unencoded `@` After Its Authority Is Refused](adr_176_broker_url_with_at_after_authority_refused.md)

**Date:** 2026-11-09 | **Status:** Accepted | **Breaking:** a broker URL, static tenant `messaging.url` or `messaging.streams.uri` with an unencoded `@` in its path, query or fragment is refused before anything is dialed, including a valid vhost or query value; write that `@` as `%40`

`url.Parse` ends the authority at the first `/`, `?` or `#`, so one left unencoded in a password
turns password text into the host, and the real `@host` lands after the authority: the client
dialed the misread host, and ADR-159 masked only the rendered error. One predicate,
`credurl.CheckAuthority`, refuses an unencoded `@` after the authority at `config.Validate`, at
`messaging.Manager`, at a hand-built AMQP client's connect step and at `streams.Manager.Start`,
with fixed text that carries no part of the URL. See [migrations.md](migrations.md) `[C74.3]`.

**Key Benefits:** a URL whose password `url.Parse` split is refused before its password text is
looked up or dialed as a host.

---

### [ADR-177: `Having` Accepts a Closed Set of Predicate Forms](adr_177_having_accepts_closed_predicate_forms.md)

**Date:** 2026-11-10 | **Status:** Accepted | **Breaking:** a `Having` predicate that is not a string, a `RawExpression` (or a non-nil pointer to one) or a `dbtypes.Filter`, and a Filter followed by trailing arguments, fail `ToSQL()` with `ErrUnsupportedHavingPredicate`

`Having` judged only a `RawExpression` value and passed every other predicate to squirrel: a map
or squirrel literal rendered its keys as unvalidated, unquoted columns and bound its values
unjudged, any other Sqlizer was spliced, nil rendered an empty `HAVING`, a pointer to an
expression failed with squirrel's untyped text, and arguments after a Filter were dropped. It now
accepts a string, a `RawExpression` or a non-nil pointer to one (judged alike), or a Filter
rendered through its own `ToSql`, the bar `Where` applies; anything else fails with one sentinel
whose message names the received type (`%T`) and the accepted forms. Extends ADR-082 and ADR-158
to `Having`, where an unjudged map still reached SQL. See [migrations.md](migrations.md) `[C74.6]`.

**Key Benefits:** a HAVING comparison passed as a `qb.Filter()` predicate passes the column funnel
and the operand judge, a string or `qb.MustExpr` body stays raw SQL under manual review, and every
refused shape fails at `ToSQL()` with one matchable error.

### [ADR-178: A `squirrel.Sqlizer` Operand Is Refused Where the Builder Spliced It](adr_178_sqlizer_operand_refused_where_spliced.md)

**Date:** 2026-11-11 | **Status:** Accepted | **Breaking:** a `RawExpression` is the only spliceable operand; any other `squirrel.Sqlizer` where the builder would splice it (a `jf` compare door, a `jf.Between` bound, a SET/VALUES cell), or in an Oracle `BuildUpsert` value, fails `ToSQL()` or `BuildUpsert` with `ErrSqlizerOperand`

The six `jf` compare doors and both `Between` bounds rendered a resolved scalar through
`squirrel.Expr`, and the SET / VALUES cells handed theirs to squirrel's SET / VALUES rendering;
both expand a Sqlizer argument in place, so `jf.Eq("c", f.Eq("x", 1))` rendered `c = x = $1` and
`Set("c", squirrel.Expr("NOW()"))` rendered `SET c = NOW()`, with none of the `RawExpression`
checks run. Those positions now refuse one with `dbtypes.ErrSqlizerOperand`, naming the operator
or the cell and the operand's type; a position that bound one still does, except an Oracle
`BuildUpsert` value (amended 2026-11-11, so both vendors refuse one). Option A, binding it at `jf` as `f` does, was rejected: the cells would keep
splicing and a bound Sqlizer fails only at execution. Relates ADR-147 and ADR-158. See
[migrations.md](migrations.md) `[C74.7]`.

**Key Benefits:** at a `jf` value door and a SET / VALUES cell a `RawExpression` is the only operand
the builder splices, so a fragment spliced there is one written as an expression, whose call site
owes the `// SECURITY:` review annotation. `SetExpr`'s arguments and the raw doors still expand a
Sqlizer.

### [ADR-179: Start Seals Every Route, Group and Global-Middleware Registration](adr_179_registration_sealed_at_start.md)

**Date:** 2026-11-10 | **Status:** Accepted | **Breaking:** after `Start`, served or not, a route, `Group` or `Use` (even with no middleware) on any registrar, and an installing `RegisterGlobalMiddleware`, panic with an error matching the new `server.ErrRegistrationAfterStart` where they used to take effect on the live engine; a late duplicate or reserved-method route panics instead of being recorded in `RouteConflicts()`

Registration after `Start` mutated a serving echo engine and raced request serving; a late
conflict was recorded where nothing reads it; and neither route admission (which added a claimed
route after releasing its lock) nor `RegisterGlobalMiddleware` (an unlocked started check and
counter) was atomic with Start's seal. Every registration now runs under the admission lock and
panics once the seal has run; the seal returns the conflicts, family prefixes and
global-middleware count Start judges as one snapshot. The `RegisterHandler` fallback describes a
route only after the registrar's `Add` returns. Amends ADR-036, ADR-124, ADR-155 and ADR-164.
See [migrations.md](migrations.md) `[C74.8]`.

**Key Benefits:** the engine never changes after Start's checks, so what Start verified is what
serves, and a late registration fails loudly at its call site.

---

### [ADR-180: OpenTelemetry Go v1.48.0 — a Framework-Built OTLP/HTTP Client Keeps Per-Attempt Timeouts](adr_180_opentelemetry_go_v148.md)

**Date:** 2026-12-08 (amended 2026-12-08, ADR-181; 2026-12-09, ADR-182) | **Status:** Accepted | **Breaking:** on OTLP/HTTP, `OTEL_EXPORTER_OTLP_*TIMEOUT` no longer reaches the exporters (new key `observability.<signal>.export.attempt.timeout`, default 10s), and a negative attempt key on an enabled OTLP/HTTP signal fails `Validate`, which inside an App fails startup (ADR-182); upstream stopped reading `OTEL_GO_X_CARDINALITY_LIMIT` and removed the `runtime.go.*`/`runtime.uptime` metrics, and the OTLP/HTTP trace exporter retries a refused or reset connection inside `trace.export.timeout`

OpenTelemetry Go v1.48.0 made the OTLP/HTTP exporters' one timeout bound the whole export as well
as each attempt (#9080), which would have silently capped the framework's 60s key at 10s and lost
the retry after a stalled attempt. The three HTTP exporters now run on a framework-built client
whose timeout is the per-attempt key, while `export.timeout` stays the SDK's deadline for one export
([observability.md](observability.md#export-timeouts)); the framework applies the env TLS channels
to that client itself, mirroring the exporters. The gRPC exporters are unchanged (ADR-181 later
bounds them by `export.timeout`).
`metrics.cardinalitylimit` stays the only cardinality seam and still rejects zero; the runtime read
floor moves to `WithMinimumRefreshInterval`; `metrics.max.batch.size: 0` lets
`OTEL_METRIC_EXPORT_MAX_BATCH_SIZE` apply. Upstream, the OTLP/HTTP trace exporter now retries a
refused or reset connection, where v0.74.0 failed it at once; metrics and logs still fail it at
once (#9300). `WithHeaders` drops a header whose name is invalid, where every export failed. Amends
ADR-137. See [migrations.md](migrations.md) `[C75.2]`–`[C75.8]`.

**Key Benefits:** an OTLP/HTTP attempt stays short while its retries use the rest of the export
budget, and the attempt bound is an explicit key instead of an environment variable.

---

### [ADR-181: OTLP/gRPC Exports Are Bounded by `export.timeout`](adr_181_otlp_grpc_export_timeout.md)

**Date:** 2026-12-08 (amended 2026-12-09, ADR-182) | **Status:** Accepted | **Breaking:** an OTLP/gRPC export is bounded by the signal's `export.timeout` instead of the exporter's 10s default, so against an unreachable collector it retries for up to 60s outside `development`; `OTEL_EXPORTER_OTLP_*TIMEOUT` no longer reaches the gRPC exporters; a negative `export.timeout` on an enabled signal fails `Validate`, which inside an App fails startup (ADR-182)

GoBricks passed the OTLP/gRPC exporters no timeout, so each ended an export at its own 10s default
(or `OTEL_EXPORTER_OTLP_*TIMEOUT`) underneath the documented `export.timeout`, silently capping a
production 60s key. The three gRPC exporters now take the signal's `export.timeout` through
`WithTimeout`, which wins over the environment variables, so the key bounds a gRPC export,
retries included ([observability.md](observability.md#export-timeouts)). A negative
`export.timeout`, which
the SDK read as no deadline or its 30s default, now fails `Validate` with
`ErrInvalidExportTimeout` on every enabled signal. Amends ADR-180 and ADR-137. See
[migrations.md](migrations.md) `[C75.9]`, `[C75.10]`.

**Key Benefits:** one key bounds an export on every OTLP path, and no undocumented environment
variable decides it.

---

### [ADR-182: An Observability Config That `Validate` Rejects Fails Startup](adr_182_observability_invalid_config_fails_startup.md)

**Date:** 2026-12-09 | **Status:** Accepted | **Breaking:** a value `Validate` rejects aborts startup with `observability configuration is invalid`, where it booted with a no-op provider; a negative `trace.batch.timeout`, `logs.batch.timeout` or `metrics.interval` is rejected

The bootstrap calls `Validate` after `ApplyDefaults` and returns its error before provider
construction; a construction failure afterwards is an environment problem and keeps the WARN and
the no-op provider. Two new sentinels reject a negative batch timeout or metric interval. A
disabled signal's keys, trace included, are never judged (except `trace.protocol`, which a
metrics or logs signal with no protocol of its own inherits), and `export.attempt.timeout` only on an
OTLP/HTTP signal; an attempt key above `export.timeout` on an enabled one starts with one WARN
([observability.md](observability.md#export-timeouts)). Amends ADR-180, ADR-181 and ADR-137. See
[migrations.md](migrations.md) `[C75.12]`.

**Key Benefits:** a configuration mistake stops the deploy instead of silently removing all
telemetry, while a collector outage still never blocks one.

---

### [ADR-183: The Flyway Run Path Refuses an Unsupported Database Type](adr_183_unsupported_migration_type_refused.md)

**Date:** 2026-12-10 | **Status:** Accepted | **Breaking:** a tenant (or a runner's own config) whose `database.type` is set to anything but exactly `postgresql` or `oracle` (`postgres`, `PostgreSQL`, ` postgresql `, `mysql`) fails every Flyway verb with `migration.ErrUnsupportedDatabaseType`, where it ran against the conf's target without its `-url`, `DB_*` or schema args

`dbVendor` returned a non-empty type verbatim, so a verb handed an alias ran with none of
the framework's connection wiring and skipped `WithSharedMigrator`'s guard. The shared run path
now refuses it before any Flyway argument is built, with or without the guard, for migrate,
validate and info, through `MigrateAll` and direct calls alike, judged byte-exact by
`database.ValidateDatabaseType`. An empty type still inherits the runner's (ADR-149), and the
overlay refusal still comes first. Reverses ADR-149's "Unchanged" clause for a non-empty
unsupported type; cites ADR-047. See [migrations.md](migrations.md) `[C75.13]`.

**Key Benefits:** a type typo fails loudly instead of silently turning the shared-migrator guard
off and migrating with inherited credentials.

---

### [ADR-184: A Route Option Cannot Set or Change a Route's JOSE Policy](adr_184_route_option_cannot_plant_jose_policy.md)

**Date:** 2026-12-10 | **Status:** Accepted | **Breaking:** a `RouteOption` that sets `InboundJOSE` or `OutboundJOSE` makes registration panic, where an untagged route took the policy unchecked and a tagged one overwrote it silently; a route whose option rewrote `RequestType`/`ResponseType` now enforces its handler's own tags

`scanRouteJOSE` reads the `T` and `R` of `HandlerFunc[T, R]` captured before the route options
run, so an option rewriting `RequestType`/`ResponseType` no longer changes the route's JOSE
policy. Only its result is enforced: a pre-set either one, tagged route or not, panics through `panicJOSERegistration`, naming the method and path, before the
route reaches the registry or the router. Tagged routes without such an option are unchanged.
See [migrations.md](migrations.md) `[C75.14]`.

**Key Benefits:** every JOSE policy a route enforces has passed the registration checks, and
the route table reports a policy only where one is enforced.

---

### [ADR-185: A Multitenant Server Whose Tenant Resolver Cannot Be Built Refuses to Start](adr_185_unbuildable_tenant_resolver_refuses_startup.md)

**Date:** 2026-12-10 | **Status:** Accepted | **Breaking:** `server.New`/`NewWithOptions` with `multitenant.enabled` and a resolver config `config.Validate` refuses fails `Start` before binding, where it started without a tenant seat or, for a composite, on the default order's buildable members

The new `config.ValidateResolver` normalizes a copy of a `ResolverConfig` and checks it with
`config.Validate`'s own rules; the server builds its resolver from that copy, so a refused config
is an error naming the field, never a nil resolver. Middleware setup builds the resolver before
mounting anything, and the error joins the construction-time setup error beside the `app.name`
one, so `Start` refuses with both. The composite fallback to `config.DefaultResolverOrder()` and
the WARN-and-skip branch are removed. Amends ADR-039. See [migrations.md](migrations.md)
`[C75.15]`.

**Key Benefits:** a direct `server.New` caller gets the same fail-fast answer as the App instead
of a multitenant server that serves every request with no tenant.

---

### [ADR-186: Every Compact a jose Door Opens Must Be Canonical Base64url](adr_186_jose_canonical_base64url.md)

**Date:** 2026-12-10 | **Status:** Accepted | **Breaking:** an inbound peer whose encoder emits non-zero spare trailing bits in a compact segment is refused with its door's existing code, where it opened

go-jose decodes compact segments leniently, ignoring the spare bits past a segment's last whole
byte, so a segment had up to 16 spellings of the same bytes and a token re-spelled there still
verified or decrypted, defeating a ledger keyed on the outer string. The shared compact pre-check
now refuses non-zero spare bits before any decode, as `ErrNotCompact` wrapping the internal
`ErrNonCanonicalEncoding`, so every door keeps its wire code; empty segments pass, surrounding
whitespace stays trimmed, and the `auth` bearer verifier is unchanged. See
[migrations.md](migrations.md) `[C75.16]`.

**Key Benefits:** a compact a jose door opens has one spelling per segment, so a re-spelled copy
of it no longer opens; replay identity stays in the signed `jti`, and the `auth` bearer verifier is
not a jose door, so a bearer denylist keys on `jti`.

---

### [ADR-187: A Loopback Grant Requires No Relay Marker](adr_187_loopback_grant_requires_no_relay_marker.md)

**Date:** 2026-12-11 (amended 2026-12-12, ADR-188) | **Status:** Accepted | **Breaking:** with an empty `scheduler.security.cidrallowlist`, `/_sys/job` admits exactly `127.0.0.1` and `::1`, where it admitted all of `127.0.0.0/8`; and on `/_sys/job` and the debug endpoints a request granted on a loopback address that carries a relay marker gets the surface's 403; and a CIDR entry with host bits in `scheduler.security.cidrallowlist`, `scheduler.security.trustedproxies` or `debug.trustedproxies` fails startup, where it was read as its wider network

A same-host relay connects from a loopback peer, so relayed traffic looked like a local caller:
an Istio sidecar (1.10+, default REDIRECT and PASSTHROUGH, IPv4) connects from `127.0.0.6`, which
`IsLoopback()` accepts, so the scheduler's localhost-only default admitted every inbound mesh and
gateway request on an unauthenticated job API. The default now admits exactly `127.0.0.1` and
`::1`, and both `/_sys` controls refuse a loopback grant whose request carries `Forwarded`,
`X-Forwarded-For`, `X-Real-IP`, `X-Forwarded-Host`, `X-Forwarded-Proto` or `Via`, keyed on the
granted address, with a rate-limited WARN naming the marker. No key turns it off. The guard is a
heuristic: a relay from `127.0.0.1` that adds no marker passes; the loopback-bound `/_sys` listener
is ADR-188. An entry such as `127.0.0.1/8`, which `net.ParseCIDR` silently widened to
`127.0.0.0/8` and so undid the narrowing (or trusted the sidecar as a proxy), now fails startup
in the three lenient keys; the runtime parsers, called directly, still widen it. Amends ADR-057 and ADR-080. See
[migrations.md](migrations.md) `[C75.18]`, `[C75.19]`, `[C75.20]`.

### [ADR-188: `/_sys` May Be Served on an Internal Loopback Listener](adr_188_sys_loopback_listener.md)

**Date:** 2026-12-12 | **Status:** Accepted | **Breaking:** `scheduler.Module.RegisterRoutes` is gone, the module registers its routes through a framework-only seam and is no longer an `app.RouteRegisterer`; nothing else changes at the default `server.sys.port: 0`

ADR-187's relay-marker guard is a heuristic: a same-host relay that connects from `127.0.0.1` and
adds no marker is still a local caller while `/_sys` shares a port with module routes. An opt-in
sys listener, `server.sys.port` with `server.sys.host` (default `127.0.0.1`, never the
`server.host` fallback), serves the scheduler's job API and the debug endpoints on a second
plain-HTTP listener, on the probe listener's pattern (ADR-120). The bind host must be a loopback
IP literal, so a host name, `localhost` included, fails startup, and the port may equal neither
`server.port` nor `server.probes.port`. One key moves both surfaces with no dual-serve: they are
served without `server.path.base`, and the application listener answers 404 at the paths they
would have had, for every method. The allowlists, the bearer token and the relay-marker guard
stay on the routes; the rate limiter, tenant resolution and module global middleware do not run
there. `Shutdown` drains the listener beside the application listener within the caller's
context. The listener isolates by address, not by caller: anything that can open a loopback
socket in its network namespace reaches it. Amends ADR-002 and ADR-187. See
[migrations.md](migrations.md) `[C75.22]`.

**Key Benefits:** the zero-config scheduler API no longer trusts a mesh sidecar as a local caller,
and a relay marker can now only remove a loopback grant, never create one.

### [ADR-189: Published Messages Keep the Request's Id](adr_189_published_messages_keep_the_request_id.md)

**Date:** 2026-12-15 | **Status:** Accepted | **Breaking:** silently, a message published from a context with a valid id carries that id as `X-Request-ID` and, on the classic lane, `CorrelationId`, where it carried the emitted `traceparent`'s trace-id, unless a valid pre-set `traceparent` brings its own

`trace.InjectIntoHeaders` wrote the outbound `X-Request-ID` as the trace-id of the `traceparent`
it emits, so when a POST handler published a message the same service consumes, the handler
logged the request's id and the consumer logged a trace-id, and the two lines could not be
joined on `correlation_id`. The seam now keeps the context's own id when `ValidateRequestID`
accepts it, unless a valid pre-set `traceparent` brings its own, and falls back to the old
alignment otherwise. One rule covers the classic AMQP
publish (whose `CorrelationId` reads the header back), the streams publisher and the outbox
(whose relay rehydrates the id from the row). The `traceparent` and `tracestate` rules are
unchanged. Real W3C trace propagation over RabbitMQ is left to a possible future ADR. Amends
ADR-070. See [migrations.md](migrations.md) `[C75.23]`.

**Key Benefits:** both ends of a hop log one `correlation_id`, on every publish lane, unless the publisher pre-sets a valid `traceparent`.

---

### [ADR-190: Context-Bound Log Lines Carry the Correlation and Action Ids](adr_190_context_log_line_ids.md)

**Date:** 2026-12-15 | **Status:** Accepted | **Breaking:** no; `logger.FieldActionID` is new, and context-bound lines gain two keys (a silent behavior change)

A handler's `log.WithContext(ctx)` line carried only `trace_id`/`span_id`, so it could not be
joined on `correlation_id` to its request's access line or to the lines of a message it
published, and nothing named the unit of work. `action_id` is the id of the request, consumed
message or job run (`internal/action`): the unit's span id when a local span exists, otherwise a
random id drawn on first use. Every
`WithContext` line carries `correlation_id`, `action_id` and, under a span, `trace_id`/`span_id`.
A value the line sets itself wins and a missing id is written once when the line is sent.
`correlation_id` and `action_id` pass the same name masking as any other field; `trace_id` and
`span_id` stay unmasked, as before, so no needle breaks log-trace correlation. A line without
`WithContext`, or through a zerolog logger the application put in the context, gets no ids. See
[migrations.md](migrations.md) `[C75.24]`.

**Key Benefits:** a handler's lines join the access line and the consumer's lines with tracing
on or off (except a publish whose own headers pre-set a valid `traceparent`, which brings its own
id), and binding a logger under a span no longer allocates id strings.

---

### [ADR-192: One Action Record per Consumed RabbitMQ Message](adr_192_one_action_record_per_consumed_message.md)

**Date:** 2026-12-16 | **Status:** Accepted | **Breaking:** no; the messaging outcome lines gain the action-record fields (a silent behavior change)

A consumed message had no action record: its outcome line carried no counters, tenant or
`log.type`, so a success was sampled away and nothing said how much work the message did.
`internal/actionline` now holds the fields every action record shares (`tenant`, `log.type`,
`result_code`, the four counters); the access line adopts it, and `delivery.AppendOutcome`
writes it on both lanes' outcome lines, adding `action` (`consume:<destination>`) and
`messaging.message.body.size`. The lines keep their texts; the streams lane still logs no
success. `result_code` is `INFO` or `ERROR` from the outcome alone, and a panic while writing the
outcome line leaves no record. See [migrations.md](migrations.md) `[C75.28]`.

**Key Benefits:** a consumed message can be counted, timed and attributed to a tenant from one
record with the same keys as a request, and the shared fields have one definition.

---

### [ADR-193: Both Dual-Mode Log Routes Share One Batch Processor](adr_193_dual_mode_single_batch_processor.md)

**Date:** 2026-12-16 | **Status:** Accepted | **Breaking:** no; no name or config key moves, and the log queue bounds both routes together, its default doubled to 4096 (a silent behavior change)

The action and trace log routes each ran a batch processor over the one log exporter, so their two
workers called `Export` at the same time, which the OTel SDK forbids (on `stdoutlog` it was a
data race). Both routes now feed one batch processor that the action slot owns. The trace slot
stamps `log.type="trace"` on an unlabeled record in `OnEmit`, before the queue, where a
per-route exporter wrapper used to stamp it at export. Routing, sampling and the stamp's
record-wins precedence are unchanged. A lock around `Export` was rejected because the waiting
route's export timeout runs during the wait. `logs.max.queue.size` and `logs.max.batch.size` now
bound both routes together, and a full queue drops the oldest record of either route. The
`logs.max.queue.size` default rises from 2048 to 4096, so the default total buffer is unchanged;
an explicitly set value now bounds both routes. See
[migrations.md](migrations.md) `[C75.29]`. Fixes [#2494](https://github.com/gaborage/go-bricks/issues/2494).

**Key Benefits:** one `Export` at a time on the log exporter, a slow collector that no longer
costs either route its batch, and one shutdown drain where there were two.

---

### [ADR-194: Telemetry Starts Before the Resource Managers](adr_194_startup_telemetry_before_managers.md)

**Date:** 2026-12-18 | **Status:** Accepted | **Breaking:** no; the resource managers' lines, and those of every logger they hand down, now reach OTLP (a silent behavior change)

The dependency step built the database, messaging and cache managers before it started the
observability provider. The enhanced logger is a copy, so the managers, and the AMQP client, the
consumer registry, the database connection, the cache connector wrapper and any custom connector
they hand a logger to, kept the stdout-only logger. None of their lines reached OTLP, including
ADR-192's per-message action records. Telemetry now starts first, inside `ResolveDependencies`.
The bootstrap holds no logger, so `dependencies` and `coreComponents` take the enhanced logger as
an argument, and the wrong order no longer compiles. The Builder owns the provider until `Build`
returns an App and shuts it down on every startup abort, then returns the raw logger. The shutdown
order (ADR-029) is unchanged, so with `logs.disablestdout: true` the managers' close lines reach
no sink. See [migrations.md](migrations.md) `[C75.30]`.

**Key Benefits:** manager, query tracking and consumed-message lines reach OTLP like the rest of
the framework, and a failed startup no longer leaks a provider.

---

### [ADR-195: A Keyed Outbox Event Takes a Derived, Idempotent ID](adr_195_outbox_caller_dedup_key.md)

**Date:** 2026-12-20 | **Status:** Accepted | **Breaking:** compile-time only; `app.OutboxEvent` gains `DedupKey`, so an unkeyed `app.OutboxEvent{...}` literal stops compiling

`Publish` gave every row a random UUID, so a producer whose input is retried wrote a second row
under a new id each time and every consumer saw two events. `app.OutboxEvent` gains `DedupKey`:
any string, which the framework turns into a version-5 UUID over the lane, the tenant stamp, the
event type, the resolved destination and the key, each length-prefixed, under a fixed namespace.
A keyed row is written by an insert that skips an id already in the ledger and leaves the
caller's transaction usable (`ON CONFLICT DO NOTHING` on PostgreSQL, ORA-00001 caught on
Oracle), so a duplicate writes nothing and returns the same id with a nil error, whatever the
existing row's status; under SERIALIZABLE a concurrent duplicate returns an error and a retry in
a new transaction skips it. The id leaves out the aggregate and the producing service, so a key
names one event. `outbox.Store` and `outbox.Record` do not change. An unkeyed event keeps
the random id and the plain insert. See [migrations.md](migrations.md) `[C76.4]`.

**Key Benefits:** a retried producer publishes once per key, and consumers deduplicate the retry
on the event id they already use.

---

### [ADR-196: An Upsert Conflict Target Can Carry a Predicate That Binds No Value](adr_196_upsert_conflict_predicate.md)

**Date:** 2026-12-20 (amended 2026-12-23, ADR-200) | **Status:** Accepted | **Breaking:** for implementers only; `QueryBuilderInterface.BuildUpsert` gains a trailing `opts ...UpsertOption`, and every call compiles and renders unchanged

`BuildUpsert` could not target a partial unique index: its conflict target named columns only.
`types.WithConflictPredicate(f)` now gives it a predicate, rendered on PostgreSQL as
`ON CONFLICT (cols) WHERE <predicate>`. Only a predicate that binds no value is accepted, because
PostgreSQL proves the index match at plan time and a bound value stops proving it once pgx's
cached statement runs on a generic plan; one that binds a value is refused at build with
`ErrUpsertConflictPredicateBindsValue`. Oracle, which has no partial indexes, accepts only
`NotNull` on its single conflict column and renders nothing for it, since its unique index and
`MERGE` already skip null keys; everything else is `ErrUpsertConflictPredicateUnsupported`.
A partial index that compares to a constant stays on the `Suffix` route. See
[migrations.md](migrations.md) `[C76.5]`.

**Key Benefits:** a partial unique index reachable through the builder, with its quoting and
tracing, and a refusal at build time instead of a failure after the plan cache switches.

---

### [ADR-197: A Consumer Can Settle a Delivery the Framework Refused](adr_197_consumer_refusal_handler.md)

**Date:** 2026-12-21 | **Status:** Accepted | **Breaking:** no; `ConsumerOptions` and `ConsumerDeclaration` gain an optional `OnRefused`

The classic lane refuses some deliveries before any consumer code runs (an unusable tenant
stamp, a typed consumer's decode or validation failure, a sealed consumer's open refusal) and
nacks each without requeue. On a hand-built retry route that nack is one more lap, and the cap a
handler reads with `DeathCount` never runs, so the delivery cycled with no end.
`ConsumerOptions.OnRefused` is a `messaging.RefusalHandler` the pipeline calls in the handler's
place for such a delivery: nil means the consumer disposed of it and the lane acks, an error or a
panic nacks as before. A disposed refusal is still logged at ERROR and recorded as a failed
consume. A stamp refusal matches the new `messaging.ErrTenantStampUnusable`, and with tenant
stamps on every refusal runs with no tenant in the context. A consumer that declares no refusal
handler behaves as before.

**Key Benefits:** every failure of a consumer on a retry route can be bounded by the consumer,
including the ones its handler never sees.

---

### [ADR-198: A Long-Lived Consumer Keeps Nothing of the Context That Started It](adr_198_consumer_context_root.md)

**Date:** 2026-12-23 | **Status:** Accepted | **Breaking:** silent-behavior; a message handler no longer finds the values of the context its consumer was started under

A consumer's context was the starting caller's with cancellation removed and every value kept,
and each delivery's context derives from it. In a per-tenant deployment the starter is the HTTP
request that first resolved messaging for the tenant, so its `auth.Principal`, request id, span
and every other value reached each later message handler for that tenant. A consumer now starts
from a root of the framework's own: the classic lane keeps the consumer's tenant (the manager's
key, or the tenant on the context given to `Registry.StartConsumers`, with that context's
cancellation), and the streams lane and topology repair keep nothing. A
delivery that brings no trace gets a request id and a root span of its own. There is no
pass-through: a value every handler needs is held by the handler.

**Key Benefits:** a message handler's context holds what the delivery and the consumer
established, and nothing a request left behind.

---

### [ADR-199: An Embedded Predicate Keeps the Arguments It Rendered With](adr_199_embedded_predicate_binds_as_written.md)

**Date:** 2026-12-23 | **Status:** Accepted | **Breaking:** a `squirrel.Sqlizer` operand bound by an `f` door or a list is also bound under `Not`, `Exists`, `NotExists`, `InSubquery` and `SubqueryColumn`, where it was spliced; `ToSQL()` reports nothing

Those doors render a predicate or subquery and embed the result. They embedded it through
`squirrel.Expr`, which expands an argument that is itself a Sqlizer, so
`f.Not(f.Eq("c", squirrel.Expr("NOW()")))` rendered `NOT (c = NOW())` while the un-nested `f.Eq`
bound the operand (ADR-178). They now carry the arguments as written, so a nested predicate
renders what it renders un-nested, inside its wrapper, and so does an argument trailing a `Having`
in an embedded subquery. A `RawExpression` at a `jf` door and a Sqlizer argument of
`f.Raw`/`jf.Raw` still splice under them. Extends ADR-178. See
[migrations.md](migrations.md) `[C76.7]`.

**Key Benefits:** the operand judge alone decides what reaches the SQL text, so no fragment gets
there through nesting without a review annotation at its call site.

---

### [ADR-200: A Nil Predicate Is Refused at Every Door](adr_200_nil_predicate_refused.md)

**Date:** 2026-12-23 | **Status:** Accepted | **Breaking:** `Where`, `Not` and the four JOIN doors refuse a nil filter, and `And`/`Or` refuse a call with no non-nil member, with `ErrPredicateRequired` from `ToSQL()`

`Select.Where(nil)` dropped the filter and read every row, `Update`/`Delete` rendered a bare
`WHERE`, `Not(nil)` and `JoinOn(table, nil)` panicked, and an empty `And`/`Or` rendered `(1=1)` or
`(1=0)`. One function now judges a predicate before it enters a clause, and the refusal is deferred
to `ToSQL()`, naming the door, wherever the refused filter is nested. A nil member of `And`/`Or`
beside a non-nil one is still skipped; a typed-nil pointer never is. Extends ADR-177, amends
ADR-196. See [migrations.md](migrations.md) `[C76.8]`.

**Key Benefits:** a forgotten filter or an empty condition slice is a build error, not an
unfiltered statement.

---

### [ADR-201: The AMQP Client Alone Paces a Channel Re-open](adr_201_channel_reopen_pacing.md)

**Date:** 2026-12-23 (amended 2026-12-29, #2611) | **Status:** Accepted | **Breaking:** silently, on the registry's own client a channel that closes within `messaging.reconnect.delay` of opening is re-opened after a backoff, where it was re-opened at once

An exchange another service owns that disappeared at runtime made each redeclare pass close the
registry client's channel with a 404, and the client re-opened it at once, about 1,600 times a
second. That client now decides from how long the last channel stayed open: at least
`messaging.reconnect.delay` and the next one opens at once, less and it waits a full-jitter backoff
capped by `messaging.reconnect.maxdelay`. It is not ready during the wait, which covers every
consumer sharing it. Only the client a registry redeclares through is paced: pooled publishers'
clients re-open at once, because a publish gives up after a bounded number of attempts. The redial
after a connection close is unchanged. Amends ADR-113 and ADR-119. See [migrations.md](migrations.md) `[C76.9]`.

**Key Benefits:** a missing exchange no longer floods the log or churns channels, and the topology
is still restored without a restart once the exchange is back.

---

### [ADR-202: Consumer Setup Excludes Per Key, Not Per Manager](adr_202_per_key_consumer_setup.md)

**Date:** 2026-12-23 (amended 2026-12-29, #2612) | **Status:** Accepted | **Breaking:** no compile break; two silent-behavior atoms

`messaging.Manager` held its manager-wide consumer lock through a key's whole first setup, up to 45s
or more against a slow broker, and every other tenant's first setup, the consumer stats, the
readiness check and a shutdown stop waited behind it. The lock is now held only to read or write the
maps. Singleflight, already keyed per key, is the setup exclusion; closed is checked again where the
entry and its declaration hash are installed; and a setup in flight is registered with the manager,
so `StopConsumers` and `Close` cancel it and join it within their 5s window. A setup that finds the
manager closed rolls itself back and returns `ErrManagerClosed`. First setups of different keys now
overlap, so a custom client factory or resource source is called concurrently. A stop also holds for
a key set up after it: its topology is declared and it is installed stopped. See
[migrations.md](migrations.md) `[C76.10]` and `[C77.4]`.

**Key Benefits:** one tenant's slow broker delays that tenant alone, and a stop is bounded even when
it lands during a setup.

---

### [ADR-204: A Fleet Run Refuses a Tenant Configured With a Connection String](adr_204_connection_string_tenant_refused.md)

**Date:** 2026-12-29 | **Status:** Accepted | **Breaking:** `MigrateAll` refuses a tenant with a non-empty `database.connectionstring` before Flyway runs, where it migrated the conf's target and reported success; `go-bricks-migrate` does too once its go-bricks pin includes this

The framework does not parse a connection string, so nothing about the database it names reaches
Flyway: two tenants with different strings got one identical run each, both succeeded, and the
second tenant's database was never migrated. `MigrateAll` now refuses such a tenant for migrate,
validate and info with `migration.ErrConnectionStringTenant`, whatever its type, schema or discrete
fields, after the undeliverable-identity and unsupported-type refusals. `MigrateFor` and the other
single-configuration verbs, and the CLI's `quiesce`, still accept a string. Amends ADR-085, ADR-143
and ADR-149. See [migrations.md](migrations.md) `[C77.2]`.

**Key Benefits:** a clean fleet verdict no longer covers a database Flyway never reached.

---

### [ADR-205: Startup Refuses a Module That Writes to the Shared Dependencies](adr_205_shared_deps_write_refusal.md)

**Date:** 2026-12-29 | **Status:** Accepted | **Breaking:** a module that assigns a `ModuleDeps` field or writes through `deps.Config` during startup now stops it, where every later module and framework read saw the write

One `*ModuleDeps` and one `*config.Config` go to every module, so a module could swap the key store,
rewrite the keys the keystore module loads, re-aim a token verifier or a connection, or silence the
metrics, by accident or not. The registry now compares both after each startup callback of a
module (once for all of them after `DeclareStreams`) and at the start and end of runtime
preparation: every config section by fingerprint, its
loaded source by identity, every field but the four resolver funcs by identity or value. A difference
is refused with an error naming the field or section and, where known, the module, never a value. It does not contain
malicious code. Closes the path ADR-139 left open. See [migrations.md](migrations.md) `[C77.3]`.

**Key Benefits:** what a module is configured with is what the deployment configured, or the service
does not start.

### [ADR-206: A Blank Raw Condition Is Refused](adr_206_blank_raw_condition_refused.md)

**Date:** 2026-12-29 | **Status:** Accepted | **Breaking:** `f.Raw`, `jf.Raw` and a string `Having` refuse a blank condition with `ErrEmptyExpressionSQL` from `ToSQL()`

A blank condition rendered a bare `WHERE`, `ON` or `HAVING` that the database rejected, and beside a
real member of `And`/`Or` it was dropped, so a `DELETE` ran with one condition fewer than its caller
wrote. A condition that is empty or only whitespace is now refused with the sentinel a blank
`RawExpression` already used. The refusal is deferred to `ToSQL()`, names the door and never an
argument, and surfaces wherever the filter is nested. See [migrations.md](migrations.md) `[C77.6]`.

**Key Benefits:** raw text that went missing is a build error, not a wider statement.

### [ADR-207: The JOSE Scan Reads the Tag Inside a Result Wrapper](adr_207_jose_tag_inside_result_wrappers.md)

**Date:** 2026-12-30 | **Status:** Accepted | **Breaking:** an untagged request whose handler returns `Result[R]` or `ResultWithMeta[R]` over a tagged `R` is refused at startup

The registration scan looked for the response's `jose:` tag on the return type itself, so a tag on
the payload of `Result[R]` or `ResultWithMeta[R]` went unseen: a properly tagged route panicked as
asymmetric, and one with an untagged request started and answered plaintext. The scan now reads the
payload type when the return type declares no tag. See [migrations.md](migrations.md) `[C78.1]`.

**Key Benefits:** a JOSE route can set a status, headers or envelope `meta`, and a tagged payload
inside either wrapper no longer goes out in plaintext.

### [ADR-208: `query.slow.enabled` Works, and Two Keys Nothing Read Are Retired](adr_208_config_keys_nothing_read.md)

**Date:** 2026-12-31 | **Status:** Accepted | **Breaking:** a delivered `app.namespace` or `log.output.file` fails startup, `SlowQueryConfig.Enabled` is a `*bool`, and `database.query.slow.enabled: false` stops the slow query WARN

Three config keys loaded while nothing read them. `database.query.slow.enabled: false` now turns the
slow query WARN off, and only an explicit `false` does: an absent key keeps it. `app.namespace` and
`log.output.file` had no behavior to restore, so they join the retired keys of ADR-153. See
[migrations.md](migrations.md) `[C78.3]` and `[C78.4]`.

**Key Benefits:** every key the shipped templates list does something, and a leftover one says so.

---

### [ADR-106: The Dead-Letter Helper Declares Quorum Queues on Both Sides](adr_106_dlq_helper_declares_quorum_queues.md)

**Date:** 2026-09-08 (amended 2026-10-04, #1568) | **Status:** Accepted | **Breaking:** `DeclareQueueWithDLQ` declares the primary queue AND the derived `<queue>.dlq` parking queue as QUORUM queues by default, where both used to take the broker's default queue type; the amendment is additive

`Declarations.DeclareQueueWithDLQ` invents a parking queue whose whole purpose is retaining a
message nobody could handle, but it set no `x-queue-type` on either queue it touches, so both
took whatever the broker defaults to for the vhost — while ADR-040 already names
`Args["x-queue-type"] = "quorum"` as the sanctioned passthrough and quorum as RabbitMQ's
recommended production queue type, reachable only on a hand-built declaration or a
post-registration `Args` mutation. `DeadLetterSpec` now carries `QueueType`, applied as
`x-queue-type` to the primary queue and the parking queue alike, with an empty value —
`nil` spec and `&DeadLetterSpec{}` included — resolving to `QueueTypeQuorum`; explicit
`QueueTypeClassic` is honoured on both. A queue that already carries an `x-queue-type` keeps
it, so the ADR-040 passthrough is never overwritten and stays the only way to give the two
halves of one route different types. An unknown value is a declaration-time validation error
rather than a passthrough, and a quorum-resolved queue whose shape the broker rejects
(non-durable, auto-delete or exclusive, `x-max-priority`, `x-queue-mode`) is refused by name
at declaration time instead of by the broker's `PRECONDITION_FAILED` mid-startup. Both checks
live in the validate-once path, so per-tenant replay is unchanged. Every broker this framework is
deployed against is quorum-capable (maintainer, triage 2026-09-08); CI declares against
`rabbitmq:4.3.5-management-alpine`. Compiler-invisible: an existing classic primary, or classic
parking queue (`ParkingQueue` when the spec sets it, else `<queue>.dlq`), cannot be redeclared as
quorum, so set `QueueType: messaging.QueueTypeClassic` to keep today's topology or delete/migrate
the queue. See [migrations.md](migrations.md) `[C64.12]`.

**Amendment (2026-10-04, #1568):** `DeadLetterSpec.DeadLetterStrategy` set to
`messaging.DeadLetterStrategyAtLeastOnce` writes `x-dead-letter-strategy=at-least-once` and
`x-overflow=reject-publish` on the PRIMARY only — an exception to one field, both queues, since
both are source-queue properties. Empty writes nothing and keeps the at-most-once default, and
any other value, `"at-most-once"` included, fails `Validate`. An opted-in primary is judged on
its final declaration and refused by queue and key, never value, when it is not quorum or its
`x-overflow` is anything but exactly `reject-publish` — an exception to an existing value wins,
because the broker accepts those shapes and silently falls back to at-most-once. Additive, no
atom; opting in on an existing primary meets `406 PRECONDITION_FAILED` until it is drained and
recreated or the strategy is applied as an operator policy instead.

---

### [ADR-105: The Framework Writes Every AMQP 0-9-1 Publish Property, or None](adr_105_framework_writes_every_publish_property.md)

**Date:** 2026-09-07 | **Status:** Accepted | **Breaking:** every publish becomes persistent, and `content_type` stops always reading `application/octet-stream`

`preparePublishing` set a hard-coded `application/octet-stream`, a body and a headers table,
and left `DeliveryMode` at its zero value — so every framework publish was transient and lost
on a broker restart, which NKH1 §6.2 does not allow, while §6.5's identifying properties
(`app_id`, `timestamp`, `type`) were never set and the one property that was set was wrong for
the JSON and compact-JWS bodies the typed door produces. Each property is now written by the
framework at the seam that knows the answer, with no caller knob: `amqp.Persistent`
unconditionally; `app_id` from `app.name` on a client the framework's own bootstrap built, through the new
exported `messaging.WithAppName` — only `newFactoryResolverForConfig` sets that name, so a
`NewFactoryResolver` a caller constructs publishes no `app_id` unless its factory calls the
option itself;
`timestamp` from `time.Now()` read at the publish, deliberately neither an injectable clock
nor a `ClientOption`; `type` from the typed handle's `EventType` or the outbox row's;
`message_id` from the outbox row id on a relayed publish,
MIRRORING `x-outbox-event-id` rather than replacing it as the ledger key (ADR-097), and a
framework-minted UUID on every other publish — minted once per logical publish above
the retry loop (#1556), so every attempt of it carries the same id; and `content_type`
claimed only where
it is known — `application/json` or `application/jose` from the typed handle, octet-stream on
the raw bytes path. The relay cannot recover the encoding, because `marshalPayload` passes a
caller `[]byte` through unexamined and a persisted-sealed compact JWS arrives as exactly one,
so the encoding is recorded AT ENQUEUE as the unexported `x-gobricks-content-type` header
stamp — nothing for the `[]byte` arm, which therefore ships as octet-stream rather than
mislabelled — and both lanes strip it in `Plan` like the tenant stamp. On the outbox side a
relayed publish carries the ledger row's id as its `message_id`, the record's event type as
its `type`, and the content type the enqueue side recorded in that stamp. Payload sniffing was
rejected; a real ledger content-type column is a schema migration and out of scope.
See [migrations.md](migrations.md) `[C64.10]`.

---

### [ADR-102: A Key-Absence Helper Checks the Returned Key, Not Only the Error](adr_102_key_not_found_helper_checks_the_value.md)

**Date:** 2026-09-06 | **Status:** Accepted | **Breaking:** `keystore/testing.AssertKeyNotFound` fails when a lookup hands back a key alongside its error, instead of reading error-ness alone

The helper discarded both lookups' returned keys, so a consumer `app.KeyStore` that
returns a cached key TOGETHER with an error — a refresh failure falling back to what it
holds — passed the helper while handing the key back. Each lookup's returned key is now
checked inside a nil guard and a non-nil key fails the test, with the stray key reported by
dynamic TYPE (`%T`) only, never by value. The verbs follow ADR-101's
positional rule — the public-key arm aborts, the private-key arm records. The exported
signature is unchanged, and `app.KeyStore`'s interface doc now states that a lookup
returning an error returns no key. See [migrations.md](migrations.md) `[C64.6]`.

---

### [ADR-101: A Shipped Test Helper Aborts on the Failure That Invalidates the Rest](adr_101_test_helpers_abort_on_first_failure.md)

**Date:** 2026-09-05 | **Status:** Accepted | **Breaking:** `keystore/testing.AssertKeyNotFound` aborts the caller's test when the public key is unexpectedly found, instead of recording the failure and judging the private key too

`assert.Error` records and continues, so the helper went on to assert about the private key
of a keystore already known to be in the wrong state — and that second result, pass or fail,
is noise in a consumer's test output. The public-key check is now `require.Error`; the
private-key check stays `assert.Error` because it is the last statement and invalidates
nothing. The exported signature is unchanged. See [migrations.md](migrations.md) `[C64.4]`.

---

### [ADR-100: The Vendor's Identifier Grammar Lives Behind the Renderer Seam](adr_100_vendor_identifier_grammar_behind_renderer.md)

**Date:** 2026-09-05 | **Status:** Accepted | **Breaking:** a PostgreSQL identifier argument containing `#` is refused at `ToSQL()` instead of failing at execution

The builder judged every identifier argument against `sqllex.IdentifierSegment`, the UNION of
both vendors' alphabets, so `#` — an identifier character on Oracle, an operator on
PostgreSQL — passed every door and `qb.MustExpr("1", "a#b")` rendered `SELECT 1 AS a#b` for
the server to reject. `vendorRenderer` now supplies `ValidateSegment` over
`database/identifier`, and each door runs the shape grammar first and then the vendor's
alphabet on every unquoted segment of every identifier position, reading the patterns' named
groups to know which tokens those are. Quoted segments and the wildcard are skipped, an
unknown vendor inherits PostgreSQL's grammar by embedding, and Oracle is unchanged. Amended
2026-09-06: each door judges the shape, then the vendor's per-segment byte cap (`MaxBytes()` —
63 on PostgreSQL, 128 on Oracle, a quoted segment's interior included), then the vendor alphabet
(#1437); `InsertStruct` and `InsertFields` judge struct db-tag names through the same
`validateInsertColumns` funnel (#1449); and the outbox store bounds its schema segment by the
store's vendor (#1495). See [migrations.md](migrations.md) `[C64.3]`.

Amended 2026-11-27 (#1543): the outbox and inbox store constructors also judge every segment of
the table name by the store vendor's alphabet, so a `#` name is refused at construction on
PostgreSQL instead of at the first statement. See `[C75.1]`.

---

### [ADR-099: One Column Order for Map-Shaped Doors, One Inequality Spelling for the Filter Families](adr_099_one_column_order_one_inequality_spelling.md)

**Date:** 2026-09-05 | **Status:** Accepted | **Breaking:** Oracle `SetMap` UPDATEs order their SET pairs by the caller's column names, moving the bind positions; `jf.NotEq` and `jff.NotEqColumn` render `<>` instead of `!=`

The two `SetMap` doors took the same map and rendered it in two orders: INSERT sorted the
caller's names, UPDATE sorted the QUOTED spellings, which on Oracle puts a reserved word's
leading double quote ahead of every bare name. One shared helper,
`quotedColumnsInNameOrder`, now sorts by name, validates under the caller's own error
context and quotes in that order for both doors, so a third map-shaped door cannot pick a
third answer and PostgreSQL output is unchanged. In the same record the last spelling
difference between the filter families goes: `opNotEqual` is `<>`, and `NotEqColumn`
renders through the constant, so `jf.NotEq`, `jff.NotEqColumn` and `f.NotEq` agree — nil
and list operands were already aligned by #1167. See [migrations.md](migrations.md)
`[C64.1]`.

---

### [ADR-098: Builder Clauses for the Ledger Stores](adr_098_builder_clauses_for_ledger_stores.md)

**Date:** 2026-09-04 | **Status:** Accepted | **Breaking:** `SelectQueryBuilder` gains `ForUpdate`, `ForUpdateNoWait` and `SubqueryColumn`; `UpdateQueryBuilder` gains `SetExpr` — a consumer type implementing either stops compiling until it grows them; amended 2026-11-14 (#2403): `ForUpdateSkipLocked`; BREAKING for implementers `[C74.10]`

The outbox and inbox ledger stores hand-write their SQL because four recurring shapes had
no builder form: a row lock (`FOR UPDATE [NOWAIT]`), a SET assigning an expression with a
bound argument, scalar subqueries in a projection, and Oracle's table-less `SELECT`. Rather
than wrap them in `qb.Expr` (raw SQL in a builder's coat, rejected by #1255), the builder gains
`ForUpdate()`/`ForUpdateNoWait()` (rendered after pagination; refused with
`ErrRowLockWithPagination` on Oracle, whose row_limiting_clause cannot take a for_update_clause,
and refused as a subquery), `SetExpr(column, expr, args...)` (a raw-SQL door, annotated like
`f.Raw`), `SubqueryColumn(sub, alias)`, and an implicit `FROM dual` on Oracle. Interfaces grow
rather than fork into optional side interfaces, per the C61.23 precedent. See
[migrations.md](migrations.md) `[C63.3]`.

---

### [ADR-097: Sealed AMQP Messages — Field-Level JOSE Payload Protection](adr_097_sealed_amqp_messages.md)

**Date:** 2026-09-03 | **Status:** Accepted | **Breaking:** none at adoption — sealing is additive and import-gated; the header-id grammar it relies on is `[C63.2]`, the typed-door removal ADR-096's `[C63.1]`; amended 2026-09-08 (#1547): the unsealed dedup key falls back to the `message_id` property, `[C64.11]`; amended 2026-09-12 (#1558): the ledger key is a typed `messaging.DedupKey` carrying its provenance, `[C65.7]`; amended 2026-09-16 (#1634), BREAKING: a sealed key must equal the one bound to the delivery in hand, so one whose `<SignFamily>:<jti>` differs is refused before the ledger row and the handler, `[C66.2]`; amended 2026-10-03 (#1897), BREAKING: `Open`, `OpenDocument` and `Verify` refuse a clear case-fold twin of the Subject as `SEAL_PAYLOAD_UNDECODABLE` rule 10, `[C72.11]`; amended 2026-11-14 (#2400), BREAKING: only a kid the resolver reports `jose.ErrKidUnknown` is the recoverable unknown generation, and any other key-lookup failure or nil key is the non-recoverable resolver fault `SEAL_KEY_RESOLUTION` (a bare `*jose.Error` matching `jose.ErrKeyResolution`), `[C74.11]`

Payment events cross a broker that ops, tooling and other tenants' consumers can read, and an
AMQP publish ACL says who may write to an exchange, not who wrote a given message. A sealed
event is ONE compact JWS whose payload is the business JSON with the single `seal:"subject"`
field replaced in place by a compact JWE (encrypt-subset-then-sign-whole, so the signature
covers ciphertext and never a plaintext PAN — a cleartext signature would be a confirmation
oracle). The outer header carries `typ: vnd.gobricks.sealed.v1+json`, the signed `sp`
manifest and the `jti`/`iat`/`etyp`/`tid` slots; the inner JWE's `iss` equals the outer `kid`
(authorship binding). Tags carry stable Logical kids; the keystore holds `<logical>-v<N>`
Generations, the local keystore IS the accept set, and `messaging.seal.active` picks the
producer's generation. The seal layer never judges replay — `inbox.ProcessOnce` keyed on the
framework-composed `<SignFamily>:<jti>` does — and there is no accept-unsealed mode: sealing
is greenfield. Deep dive: [sealing.md](sealing.md).

**Key Benefits:** broker confidentiality and producer authenticity from one declaration
shared by both sides, rotation without touching a tag, and a dedup key no header can forge.
Amended by ADR-139: `RegisterSealCodec`, `ConfigureSealing` and `SealingRuntime()` are deleted;
the blank import registers, the app configures, and modules read the facts from `ModuleDeps`.
Amended by ADR-144: a dotted family names its generations `<family>.v<N>`, and a selector for
it is written nested or set as `MESSAGING_SEAL_ACTIVE_PAYMENTS_SIGN=v2`.

---

### [ADR-090: User-Named Config Sections Must Be Reachable By Environment Variable](adr_090_env_reachable_section_names.md)

**Date:** 2026-08-30 | **Status:** Accepted | **Breaking:** a `databases` / `multitenant.tenants` / `keystore.keys` key outside `^[a-z0-9-]+$` now fails startup

`Load` lowercases an environment variable and maps `_` to `.`, koanf's delimiter — a transform that
is not injective. ADR-024 fixed that for FRAMEWORK leaf keys by renaming them; the keys an operator
chooses were never judged. Verified on `main`: a lone `databases.report_db` plus
`DATABASES_REPORT_DB_PORT` fails startup blaming a phantom `databases.report`, and with a real
sibling `databases.report` present the same variable is applied SILENTLY to the sibling's subtree
while `report_db` keeps its YAML value — dropped where the remaining segments name no field, landing
on the sibling's own setting where they do (`report_pool` beside `report` reaches
`databases.report.pool.max.connections`), and the pod comes up green either way. The decision rejects the name instead: a key under `databases`,
`multitenant.tenants` or `keystore.keys` must match `^[a-z0-9-]+$`, checked in `config.Validate`, so
the existing transform is injective over every key that survives startup. The `ConfigError.Field` is
the key path and the action says rename. Hyphen is legal (the resolver's tenant-ID grammar, minus its
length bound); whether a hyphenated name is settable is the runtime's business — Docker and
Kubernetes allow `-`, POSIX `export` does not — and the docs say so. Header maps are excluded:
a header name is a protocol identifier. Dynamic tenant sources are gated by the resolver at request
time, not here. Rejection rather than a warning because the failure it replaces is silent: a warning
is read only when someone is already looking.

**Key Benefits:** a section that cannot be driven from the environment can no longer reach
production, and the silent-sibling collision becomes a startup error naming the offending key.
**Migration:** [migrations.md](migrations.md) `[C61.22]`. Amended by ADR-144: a `keystore.keys`
name may be a dotted path of `[a-z0-9-]` segments, written nested; `databases` and
`multitenant.tenants` keep `^[a-z0-9-]+$`.

---

### [ADR-089: A Failed Stream Delivery Is Retried, Then Held Per Tenant](adr_089_per_tenant_hold_on_the_streams_lane.md)

**Date:** 2026-08-29 | **Status:** Accepted | **Breaking:** no — a consumer that does not declare `Hold` keeps ADR-059's skip

ADR-059 settled a failed stream delivery by skipping it, which is right for independent events and
wrong for dependent ones: the funding that follows a failed account creation applies to an account
that does not exist. Stalling the partition instead punishes every tenant that hashes to it. A
consumer declaring `Hold: true` now retries in place under a bounded policy (`streams.RetryOptions`,
capped at 10 attempts and 1m of waiting; `streams.Permanent(err)` ends it early; a panic is never
retried), then **parks the tenant**: the message and a tenant marker go to the `inbox` hold ledger in
one durable write, and the offset commits only after it. A held tenant's later messages are gated —
parked, not delivered — so the tenant's order survives. The `inbox-hold-drain` job takes each due
tenant under a lease and replays its rows through the consumer's own handler in ledger order,
deleting each only after its replay succeeds and releasing the tenant when the last row drains. The
ledger is control-plane (`inbox.tenancy: shared`), because the tenant's own database may be exactly
what is down; a held message is never auto-dropped.

**Key Benefits:** a tenant's dependent events survive a failure in order, isolated from its partition
mates, with `inbox.hold.{tenants,rows,oldest_age}` and a max-age WARN over the backlog.

---

### [ADR-091: The Native Streams Lane Is Opt-In at the Build Graph](adr_091_streams_opt_in_registration.md)

**Date:** 2026-08-31 | **Status:** Accepted | **Breaking:** `app.StreamDeclarer` and `ModuleRegistry.DeclareStreams` are removed; a `messaging.streams.uri` without a `messaging/streams` import fails startup

`app` statically imported `messaging/streams`, so every consumer of `app` pulled
`rabbitmq-stream-go-client` and its transitive tail after `go mod tidy`. The lane is now
link-time opt-in: `messaging/streams` registers a factory into `internal/streamruntime` at
init (a blank import is enough), and `app` starts the manager through that seam. A
configured URI with no registration fails startup naming the import; an absent URI with
no registration starts clean. Declaration methods, config keys and the manager lifecycle
are unchanged. The hold port types move onto the same seam so `inbox` does not import the
vendor package. A build tag and a `go.mod` sub-module were rejected at triage.

**Key Benefits:** a service that never imports `messaging/streams` carries none of the
stream client; a leftover URI cannot boot as a silent no-op.
**Migration:** [migrations.md](migrations.md) `[C61.25]`.
Amended by ADR-136: `app.RegisterStreamRuntime` and `app.StreamRuntime` are deleted; the blank
import is the only registration.

---

### [ADR-088: The Outbox Ledger Is Sequenced, Laned, and Drained by One Leader](adr_088_outbox_ordered_leader_relay.md)

**Date:** 2026-08-30 | **Status:** Accepted | **Breaking:** `config.OutboxConfig` stops being comparable; `outbox.Store` gains `Lead`; a migrated ledger needs an explicit `seq` backfill before the new relay runs

The relay ordered by `created_at`, which TIES under concurrent inserts, and preserved no order
across a failure at all — a row that failed was retried later while the rows behind it went out
immediately, so an aggregate's second event could reach the broker before its first. Nothing
stopped two replicas draining the same ledger either, so the duplicate rate scaled with the
replica count and ordering had no meaning even within one key. Both gaps are invisible in a
single-replica deployment with a healthy broker, which is why they survived. Every row now
carries a database-assigned per-ledger `seq` that `FetchPending` orders by, plus a `lane`
column; a cycle takes a companion `<table>_leader` row `FOR UPDATE NOWAIT` before fetching —
before, so it cannot inherit rows the previous leader published between the read and the lock —
and probes that claim before every record, so a deposed leader stops within one record. A row
that FAILS parks its key's later rows for the cycle without publishing or marking them, keyed by
the scope it competes in: the tenant stamp, the destination, or the stream and partition key.

**Key Benefits:** at-least-once stops meaning "duplicated per replica", and a failing key no
longer lets its own later events overtake it.
**Migration:** [migrations.md](migrations.md) `[C61.23]`.

---

### [ADR-087: The Messaging Kind Has a Tenancy, and the Tenant Travels as a Stamp](adr_087_messaging_tenancy_and_tenant_stamp.md)

**Date:** 2026-08-30 | **Status:** Accepted | **Breaking:** no — `messaging.tenancy` defaults to `per-tenant`, which is the existing behaviour; a caller-supplied `x-tenant-id` publish header is now an error rather than being silently overwritten

The multi-tenant messaging shape was one client per tenant, which is **vhost-per-tenant**: a
connection per vhost per replica, vhost cost that hurts in the thousands, and per-tenant quorum
queues against a Raft ceiling. It is also unusable for a consume-only service, which has no
per-tenant broker to name and had to invent tenant messaging blocks to satisfy a check.
`messaging.tenancy: shared` gives the KIND a tenancy: consumers replay once at boot on the
control-plane key, `deps.Messaging(ctx)` resolves the control-plane publisher with no tenant, and
the tenant travels instead as the `x-tenant-id` **tenant stamp** — an AMQP 0.9.1 header or an AMQP
1.0 application property, written by the framework alone from the publishing context, read back by
the delivery pipeline both lanes share so neither can drift. **Stated goal: zero broker objects per
tenant** — onboarding touches the database side only. A missing or malformed stamp fails closed
before the handler, naming the reason and the byte length but never the value;
`ConsumerOptions.TenantOptional` exempts a control-plane consumer from needing one, never from
refusing a malformed one. The accepted cost is stated plainly: the stamp is identification, not
authorization, so under shared tenancy **the shared queue's publish ACL is the tenant-isolation
boundary**.

Amended 2026-10-04 (#1854): shared messaging takes the single-tenant publisher-pool defaults (`idlettl` 1h, `maxcached` 50) and skips the messaging tenant-count WARN; the static tenant count is taken only under `source.type: static`. See [migrations.md](migrations.md) `[C72.15]`.

### [ADR-086: The Sensitive-Data Filter Masks Inside Opaque Payloads](adr_086_mask_inside_opaque_payloads.md)

**Date:** 2026-08-28 | **Status:** Accepted | **Breaking:** a masked payload is re-encoded (key order, whitespace); an unreadable JSON-looking payload renders as the mask value

The filter masks by field NAME, so an **opaque payload** — bytes or a string whose structure it
cannot see into — was one leaf however many named fields it carried. Verified with the default
config: a `json.RawMessage` `{"password":"pw"}` logged in clear through `Interface`, `WithFields`
and `Bytes`; a root JWK logged its `d`; a plain JWKS leaked (ADR-072's `log.sensitivefields: [keys]`
is opt-in). The decision parses what looks like JSON — first non-space byte `{` or `[` — walks it
with the same needles, and re-encodes ONLY when something was masked, so a clean payload keeps its
key order and number spelling. Two shape rules sit on top of names: an object carrying `kty` has
`d p q dp dq qi k oth` masked wherever it sits, matched exactly rather than by substring; a PEM
block whose label ends in `PRIVATE KEY` is masked whole, while a certificate stays readable.
Unparseable, too deep, or over `FilterConfig.MaxPayloadBytes` (64 KiB default) masks whole — fail
closed, since the filter cannot say what is inside. JWTs, XML, form-encoded bodies and the `Msg`
text are deliberately not inspected.

**Key Benefits:** the needle list finally reaches the pre-encoded bodies consumers actually log, and
key material is caught by shape where no name needle could match.
**Migration:** [migrations.md](migrations.md) `[C61.18]`.

---

### [ADR-085: The Framework Owns the PostgreSQL Flyway JDBC URL](adr_085_framework_owned_flyway_url.md)

**Date:** 2026-08-24 (amended 2026-12-29, ADR-204) | **Status:** Accepted | **Breaking:** `flyway.url` in a conf is outranked for PG discrete-field configs; PG mTLS migrations refused

`database.tls` reached Flyway only as `DB_SSL*` environment variables that the operator's
`flyway.conf` may or may not have interpolated into its own JDBC URL — so a conf naming no
`sslmode` migrated in cleartext while `database.tls.mode: verify-full` validated cleanly, and a
conf naming a different host migrated a different database than the runtime connects to. The
only signal was a once-per-migrator WARN. The decision has the framework build
`jdbc:postgresql://host[:port]/db?ApplicationName=…[&sslmode=…][&sslrootcert=…]` from
`database.*` and pass it as `-url=`, which outranks the conf, for every PostgreSQL
discrete-field config — TLS configured or not, with no escape hatch. Credentials stay
environment-delivered (argv is world-readable); the WARN and the whole `DB_SSL*` export are
removed; `database.tls.cert`/`key` fail closed on `ErrMigrationMTLSUnsupported` rather than
connecting without the client certificate, because the framework does not forward them as
`sslcert`/`sslkey` — the limit is ours, not a pgjdbc format rule. Oracle and TLS-free
`connectionstring` configs keep the conf-owned URL; a `connectionstring` carrying
`database.tls.*` fails on `ErrMigrationTLSWithConnectionString`, since the migrator cannot
assume the per-tenant config passed `config.Validate`. In a `MigrateAll` run every
`connectionstring` tenant is refused before that, on `ErrConnectionStringTenant` (ADR-204), or on
an unsupported type or an undeliverable `MigratorIdentity`, which are checked first.

**Key Benefits:** a `database.tls` setting that is a guarantee rather than an advisory, one
source of truth for the migration target, and `ApplicationName` without a per-conf hand-edit.
**Migration:** [migrations.md](migrations.md) `[C61.4]`.

---

### [ADR-084: Response Error Details Carry No Request Input](adr_084_response_error_details_carry_no_request_input.md)

**Date:** 2026-08-24 | **Status:** Accepted | **Breaking:** `server.FieldError.Value` removed

The framework's own 400 details echoed caller text twice: `FieldError.Value` was the rejected
input for any failed tag, and `FieldError.Field` carried a `dive`-validated map's input key
verbatim (`Limits[4111111111111111-SECRET]`), as did the message built from it. A bind failure
rendered `bindErr.Error()` — the JSON decoder's field path, or a strconv error quoting the
rejected value. All of it was gated on `IsDevelopment()` alone, and response bodies never pass
through the log path's `SensitiveDataFilter`. The decision moves messaging's safe-rendering
primitives into `internal/saferender` unchanged, removes `Value` rather than redacting it,
redacts the bracketed namespace span at both doors, renders bind failures as a summary naming
the binding source and the destination field by struct tag, and puts every response detail map
behind `Debug && IsDevelopment` at the single `devDetails` funnel — the `[C60.30]` posture, now
at every status and on both renderers.

**Key Benefits:** one owner for a rule two transports need; a `FieldError` that cannot leak
because it holds nothing to leak; and a bind summary whose inputs are all author-written.
Amended 2026-09-05: the JOSE post-trust envelope was the third renderer and was left ungated
here on the grounds that ciphertext to an authenticated peer is not disclosure; the peer
decrypts and logs the body, so `buildErrorEnvelope` now renders `details` through the same
`devDetails` funnel and a production JOSE error carries `code`, `message` and `meta` only
(#1163).
**Migration:** [migrations.md](migrations.md) `[C61.1]`, `[C61.2]`, `[C64.2]`.

---

### [ADR-083: Every Framework Span Sink Records an Error By Type, Through One Helper](adr_083_span_sinks_record_errors_by_type.md)

**Date:** 2026-08-24 | **Status:** Accepted | **Breaking:** span `exception.message` and
message-bearing span status descriptions removed at four sinks; amended 2026-12-10 (#2218): the
HTTP server span's status description is the handler error's Go type, `[C75.17]`

`span.RecordError(err)` shipped a consumer-authored `err.Error()` to the tracing backend, and
every site copied the same text into the span status description. Both are off-platform sinks —
the vendor owns their retention and export path, and the logger's `SensitiveDataFilter` never
sees either — while the message is a string the framework did not write: a job's `Execute`
error, a handler's error, an interceptor's error, a caller's `RoundTripper` error. Two sites had
already worked this out in place and in two different spellings (the database sink's `%T`, the
HTTP client's query-stripped message, which still trusted the rest of the stringification). The
decision makes `observability.RecordErrorByType` the only spelling of "record an error on a
span" in framework code: one `exception` event with `exception.type` = the outer `%T`, no
`exception.message`, and `codes.Error` with that type as the description. Log lines at every
converted site are unchanged — that sink is on-platform, and #1168 gives it a consumer redactor.

**Key Benefits:** one rule a reader can predict without opening the site; a `git grep` that
enforces it; and a leak class closed at the seam instead of per-site. **Migration:**
[migrations.md](migrations.md) `[C61.3]`.

---

### [ADR-082: Identifier Arguments Are Validated At Every Door, and the Renderer Escapes Wherever It Quotes](adr_082_identifier_arguments_validated_at_every_door.md)

**Date:** 2026-08-23 | **Status:** Accepted; implemented in stages — the renderer escape and table
arguments (#1104), the `Select`/`Insert` columns (#1155), and the Filter/JoinFilter columns (#1159,
closing #1143) |
**Supersedes:** the Filter exclusion in ADR-031

ADR-031 closed the M9 identifier-injection class on `From`, the JOIN family, `OrderBy`,
`GroupBy`, `Set`/`SetMap` and `DeleteQueryBuilder.OrderBy`, and excluded the Filter API
because "those are already parameterized". `f.Eq(column, value)` takes TWO arguments: the
value is parameterized, the column is interpolated — verbatim on PostgreSQL. One sentence
excluded thirty methods, and is why database.md lists the guarded doors and is silent on the
rest. Separately both renderers wrapped an identifier without doubling the quotes inside it
(#1104), so `role" = 'admin', "name` rendered as a second assignment rather than a name. The
decision is BOTH remedies: validate every identifier argument at its door, and double
interior quotes wherever the renderer already quotes — narrow, since quoting a bare
PostgreSQL identifier would refold its case (ADR-007/M7). Table arguments join the rule on
all five INSERT and upsert doors. `Having` takes a predicate, not an identifier, so it is
documented as a raw-SQL door instead (#1146) rather than validated against a grammar no real
call could satisfy. Landed in stages; the last, the Filter and JoinFilter columns, closed #1143.

**Key Benefits:** one rule at every door instead of a per-method accident; a renderer that is correct for
every shape, the function-shaped pass-through it documented as a known gap having since been
deleted (#1149); and a glossary that now names identifier
argument and bound value apart, so the conflation cannot be restated without contradicting
it. **Migration:** [migrations.md](migrations.md) `[C60.24]`, `[C60.25]`.

---

### [ADR-081: A Recovered Panic Value Is Reported By Type, Never By Value](adr_081_recovered_panic_values_reported_by_type.md)

**Date:** 2026-08-22 | **Status:** Accepted | **Corrects:** ADR-079

ADR-079 reported a recovered panic value through the sensitive-data filter and called it
"masked by field name exactly as any other logged value". The filter matches FIELD names and
the field is `panic`, which is no needle — so a bare `panic("secret")` was emitted in clear,
as was a map key the needle list does not name, while a key it names was masked. Protection
varied with the shape of a value chosen by consumer code. All four recovery sites — `migration/audit_emitter.go`,
`scheduler/module.go`, and `messaging/internal/delivery`'s `AppendOutcome` and `settleOnce` —
now report the value's TYPE only. `AppendOutcome` is the delivery spine shared by both
messaging lanes, so the rename reaches every consumer whose message handler panics.
The audit emitter's two-tier report collapses to one, its fallback having existed solely
because rendering the value could panic.

**Key Benefits:** no consumer-chosen value reaches any sink from a FRAMEWORK recovery site,
whatever its shape — log field, span exception, span status and returned error alike. The
qualifier is exact — and the HTTP lane is INSIDE it, not carved out: Echo's `middleware.Recover`
renders the value with its own `%v` and the request logger stamps it on the action line, a path
with no first-party `recover()` of its own, so `sanitizePanicValue` is registered immediately
INSIDE Recover to catch the raw value before Echo can render it. That closes the action line, the
error handler's own lines and the server span here rather than deferring them. Getting
there took a second class of site the first draft missed: three paths rendered `recover()`'s
value with `%v` into an ERROR that later reached a span (`delivery.go:38`'s shared
`panicMessage`, `multitenant/cleanup.go:61`, `messaging/manager.go:213`), so a guard installed
on the panic path never saw them. **The rule binds at the point of CONVERSION**, wherever a
recovered value becomes an error — `httpclient/client.go:750,812` is the model and had it
first. **Watch:** `[C60.23]`'s `scope` table is the surface-by-surface list, and the RULE rather than any
total is the contract — the count grew three times while that atom was written. The `panic` log
field becomes `panic_type` on the audit, scheduler, settle and both delivery-outcome lines; the
`(value unrenderable)` message is retired; both messaging lanes' `exception.message` and span
status description change text; and the HTTP lane changes on every service, which is the half a
messaging-focused reading misses. A span-based alert breaks even if no log-based one does, and
two consumer classes break with no text change at all — a changed `error_type` VALUE, and SDK
exception EVENTS that stop being emitted. The stack trace is retained wherever it was emitted
before, though not under a uniform field name. All of it breaks SILENTLY. See
`[C60.23]` in [migrations.md](migrations.md).

---

### [ADR-080: `server.ClientIP` Answers From Observed Hops Only, and Trusted-Proxy Lists Refuse Total Address-Family Coverage](adr_080_client_ip_answers_only_from_observed_hops.md)

**Date**: 2026-08-21 (amended 2026-12-11, ADR-187) | **Status**: Accepted | **Completes**: ADR-057

`debug.trustedproxies: ["0.0.0.0/0"]` was accepted where the same value on
`server.trustedproxies` aborts startup — the first two keys routed to the lenient CIDR
parser, the third to the strict one. Trusting every address makes every peer a trusted
proxy, so a caller connecting DIRECTLY had their forwarding headers believed: `RemoteAddr:
203.0.113.9:5555` plus `X-Real-IP: 127.0.0.1` returned `127.0.0.1` and satisfied the
shipped `debug.allowedips` default. Reproduced against `/_sys/job` too, on both doors, with
the shipped empty (localhost-only) allowlist. No proxy transit is required, which is what
makes it P0 rather than a hardening item. `server.ClientIP` now answers with either an
identified untrusted hop or the peer it observed, never a caller-written value: every XFF
field line is read, brackets are stripped, an unparseable hop stops the walk, an
all-trusted chain yields the peer, and `X-Real-IP` is not consulted at all — which is what
ADR-057 already decided and this function never implemented. All three trusted-proxy keys
reject a default route; `debug.allowedips` gains CIDR-syntax validation accepting bare
addresses.

**Key Benefits:** One rule for the whole walk, and the same default-route refusal on every
trust key rather than one of three.
**Watch:** a default route in `debug.trustedproxies` or
`scheduler.security.trustedproxies` now FAILS STARTUP — see `[C60.22]`. Allowlists are
deliberately exempt (`["0.0.0.0/0"]` on `debug.allowedips` stays valid; ADR-049 recommends
it). Residual: a trust list that correctly describes its topology still believes whatever
those proxies append — identification, not authorization (ADR-043).
Amended by ADR-187: a loopback answer is not the whole decision. Both `/_sys` controls refuse a
loopback grant whose request carries a relay marker, and the empty allowlist now admits exactly
`127.0.0.1` and `::1`; the two lenient trusted-proxy keys and the scheduler allowlist refuse an
entry with host bits (`[C75.18]`, `[C75.19]`, `[C75.20]`).

---

### [ADR-079: The Log Filter Decides Slice Passthrough By Type, And Panic Reporting Cannot Panic](adr_079_log_filter_walks_slices_without_comparing.md)

**Date:** 2026-08-21 | **Status:** Accepted

The sensitive-data filter compared each filtered slice element with the original to preserve
the slice's concrete type. Both sides are `any`, so it panicked on any uncomparable dynamic
type — which is every `map[string]any` or `[]any` inside a list, i.e. every JSON body shaped
`{"…":[{…}]}`, at BOTH doors (`.Interface()` and `WithFields`). The decision now reads the
ELEMENT TYPE before descending. Needle normalization moves into
`NewSensitiveDataFilter`, so `app.Options.LoggerFilterConfig` — which replaces the whole
config and bypassed the old normalizer — can no longer ship a single empty needle that masks
the ENTIRE log stream. And the panic-reporting call in two recovery defers is wrapped in its
own recover: those defers have already spent theirs, so from `deliverToSink` the escape
reached a bare goroutine and killed the process, defeating #686's shipped guarantee.

**Key Benefits:** a list-of-objects payload stops crashing the log path; the code-level needle
door gets the rule the YAML door already had. **Watch:** a slice whose elements the filter
rewrites now emits as `[]any` (serialized output unchanged — only code keyed on the concrete type of
`FilterValue` sees it), and a stray empty needle stops masking everything, so fields that were
being masked by accident reappear. The guard wraps the reporting CALL, not the handler — a
whole-handler recover would contain the crash and still skip `incrementFailed`, losing the job
outcome. See `[C60.21]` in [migrations.md](migrations.md).

---

### [ADR-078: A Delivered-Empty `debug.allowedips` Fails Configuration Resolution](adr_078_delivered_empty_allowedips.md)

**Date:** 2026-08-21 | **Status:** Accepted

`debug.allowedips` is the only list key whose default is a CONTROL (`["127.0.0.1", "::1"]`),
so an empty value removes protection instead of relaxing it. ADR-049's registration gate is a
conjunction, so `debug.bearertoken` alone satisfied it and registration then skipped
`ipWhitelistMiddleware` — a manifest asking for allowlist AND token ran with token only, and
booted. A validate-phase presence check now rejects the key when its RAW koanf value is an
empty string (`DEBUG_ALLOWEDIPS=`, `allowedips: ""`), while an empty SEQUENCE
(`allowedips: []`) stays legal as ADR-049's sanctioned token-only clear — the shape is the
discriminator because no rendering accident produces a sequence.

**Key Benefits:** the one list key that fails open can no longer be emptied by an unset Helm
value or an `envsubst` miss. **Watch:** deployments using an empty env var to mean "token
only" must switch to `allowedips: []`; the error names both routes. ADR-049 carries an
addendum amending two premises this falsified. See `[C60.20]` in [migrations.md](migrations.md).

---

### [ADR-077: A Delivered-Empty Bool Config Value Fails Startup](adr_077_delivered_empty_bool_config.md)

**Date:** 2026-08-21 | **Status:** Accepted

ADR-074 closed `FOO=` for numeric keys and named what it left open: the same empty string
bound to a **bool** still decoded as a legal `false`, because `WeaklyTypedInput` reaches
`SetBool(false)` by an explicit branch rather than a parse failure. Measured on `main`,
that flipped `database.pool.keepalive.enabled` from its default **true** to false, and
`cache.critical` to a non-nil `*false` that defeated ADR-046's strict readiness — `/ready`
answering 200 through a Redis outage. `config.Load` also contradicted `InjectInto`, which
had rejected `""` for a bool all along. The guard now judges bool on ADR-074's exact terms
across all four decoder seams; `EmptyStringToNumericGuardHookFunc` is renamed
`EmptyStringToScalarGuardHookFunc` (internal, never released) to match what it guards.

**Key Benefits:** one delivered-empty rule for every target kind `WeaklyTypedInput` fills
from a string; `Load` and `InjectInto` finally agree. **Watch:** a bool key rendered empty
now fails startup where it used to boot on `false` — including the keep-alive flip that was
silently degrading. YAML null is still absence; explicit `true`/`false`/`1`/`0` unchanged.
See `[C60.18]` in [migrations.md](migrations.md).

---

### [ADR-076: A Database Section's Errors Are Addressed to That Section](adr_076_section_qualified_config_error_field.md)

**Date:** 2026-08-20 | **Status:** Accepted

Root, `databases.<name>`, and `multitenant.tenants.<id>.database` share one normalization module
and therefore one set of error constructors, all spelling their fields against the root
(`database.host`). The startup door used to attach the section path by WRAPPING, so the message
read `databases.reporting: … database.database required` while the `*ConfigError` behind
`errors.As` still said `Field = "database.database"` — a consumer switching on `Field` could not
tell which section failed, and the spelling disagreed with the path-qualified keys
`UntypedDatabaseSections` and ADR-051's delivered-empty check already emit. The path now lives in
`Field` and nowhere else: `databases.reporting.host`, `multitenant.tenants.acme.database.host`,
rewritten on a copy so the connect door — which has no section — keeps the root spelling.

**Key Benefits:** one spelling for one key across the package; the typed error names the section.
**Watch:** `field == "database.host"` matchers break for non-root sections — replace them with
a predicate scoped to the `database.` / `databases.` / `multitenant.tenants.` families, since a
bare suffix match also catches `cache.redis.host` — and the message loses its
`databases.reporting: ` prefix. See
`[C60.16]` in [migrations.md](migrations.md).

**Addendum (2026-08-21, `[C60.19]`):** the two deferrals above are closed.
`normalizeDatabaseValues` takes the section and a new `ApplyDatabasePoolDefaultsForKey`
takes the `DBConfigProvider` resource key — additive, since the pinned `tools/migration`
module could not compile an arity change until the next tag — so the RUNTIME door addresses a
dynamic tenant exactly as a static one, and `database.DbManager` stops wrapping the key back
in. `Action` is re-pointed with `Field`, emitted only when the variable
round-trips to the same key: the old root-spelled hint sent operators to write a partial root
block that ADR-047 then rejected. Three sibling tenant-tree spellings join the rule.
Closes #1113 and #1114; unreachable underscore names are #1124.

**Addendum (2026-08-30, `[C61.24]`):** the runtime CACHE door joins the rule. It held the key and
still reported `cache.redis.host` with a root `CACHE_REDIS_HOST` hint for a resolved tenant, so the
two cache doors disagreed for the same tenant. Both now route through the exported
`config.QualifyCacheConfigErrorForKey` (`""` is the root and returns the error untouched; any other
key is a tenant — caches have no named siblings). `requalifyAction` reads the YAML key out of the
hint rather than rebuilding it from `Field`, which is what lets the not-configured hint
(`cache.enabled` under `Field` `cache`) travel; hints naming a key outside the field, and
hand-written actions, are still untouched. Closes #1125.

**Addendum (2026-10-05, `[C72.18]`–`[C72.21]`):** the cache CONNECT door joins the rule. A section
`config.Validate` never saw (a custom or dynamic `ResourceSource`, `TenantStore.AddTenant`) reached
the Redis client without Normalization. Every key now passes `config.ResolveCacheSectionForKey`
before the dial — nil, disabled, the Normalization step startup shares, then the type and config's
Redis rules minus the keyprefix grammar and the TLS file read — and gets an owned clone with its
errors addressed by key (root byte-identical). No Strictness: a cache section infers nothing; the
key namespace stays the connector's, after the dial. Closes #2044.

### [ADR-075: One Normalized Default per Scheduler Timeout Key](adr_075_scheduler_timeout_single_default.md)

**Date:** 2026-08-20 | **Status:** Accepted

`scheduler.timeout.shutdown` and `scheduler.timeout.slowjob` each had two defaults — the koanf
loader's (30s/25s) and the scheduler module's use-time constants (30s/**30s**) behind `> 0` guards —
and they had already drifted: a YAML deployment ran a 25s slow-job threshold where a config
assembled in Go ran 30s. Normalization now owns both keys through `applyNonNegativeDefault` (zero
applies the default, negative fails validation naming the key), the koanf loader DERIVES its default
from that fill rather than rendering the constants a second time, and the module reads the normalized
config with no fallback. Trusting the config needs an
enforced precondition, so `Init` rejects a nil `deps.Config` and the module's two remaining
`m.config != nil` guards are gone — a nil config was otherwise a panic in `Shutdown` and, in
`determineJobSeverity`, a recovered panic that reported every SUCCESSFUL job as a panicking failure.

**Key Benefits:** one edit moves a default; the divergence class is removed, not re-set.
**Watch:** hand-built configs move 30s → 25s for slowjob, a negative value now aborts startup (the
v0.59 `SlowJob` godoc suggested one, and that disable path was never reachable), and a
`*config.Config` handed straight to `Module.Init`/`NewModuleRegistry` is never normalized — see
`[C60.12]`.

### [ADR-073: The `TestKey*` Config-Key Constants Are Removed, Not Corrected](adr_073_test_key_constants_removed.md)

**Date:** 2026-08-20 | **Status:** Accepted

`config/testkeys.go` exported 33 constants naming config keys "to eliminate string literal
duplication" in tests, and not one had a call site anywhere in the repository. Five named keys
the loader does not read: `TestKeyDatabaseConnectionString` said `database.connection_string`
where the koanf tag is `connectionstring`, and the four broker constants named
`messaging.broker.host`/`.port`/`.username`/`.password`, which have never existed —
`BrokerConfig` has only ever carried `url` and `virtualhost`. A test written against one of
those sets a key nothing reads, takes the zero value, and passes. The file is deleted with no
replacement.

**Key Benefits:** Thirty-three unused exported symbols and five false statements about the
config schema leave the repository at once. **Watch:** apidiff-INCOMPATIBLE — a consumer
importing any `config.TestKey*` stops compiling, which is the compiler-caught kind of break.
The atom carries a correction table so nobody inlines one of the five wrong values on the way
out. See [migrations.md](migrations.md) `[C60.14]`.

---

### [ADR-072: The Default Log Filter Names Key Material Explicitly, Not by a Bare "key"](adr_072_default_log_filter_names_key_material_explicitly.md)

**Date:** 2026-08-20 | **Status:** Accepted

`logger.DefaultFilterConfig` matches field names by case-insensitive SUBSTRING, so its bare
`key` needle masked every field merely containing the word — `keys`, `tenant_key`, `cache_key`,
and the plain `key` the framework logs at fifteen of its own sites, all of them tenant or
resource identifiers. The YAML seam only adds needles, so no consumer could unmask one without
abandoning the whole default list. Key material is now named needle by needle instead — all three
of the `api_key`, `apikey` and `api-key` spellings of each, since the matcher relates them not at
all, and the hyphenated ones because `httpclient` logs whole `http.Header` maps through this
filter under `LogPayloads` — and the bare needle is gone.

**Key Benefits:** Identifiers log in clear without renaming a single field, and the list states
its coverage instead of leaning on a word that happens to appear inside secrets.
**Watch:** this UN-MASKS. A field the new list does not name — `license_key`, `hmac_key`,
`Ocp-Apim-Subscription-Key`, or the JWKS container `keys` — starts logging in clear on upgrade,
silently; the remedy is one `log.sensitivefields` entry. `secret_key` needs no needle: `secret`
already covers it. See [migrations.md](migrations.md) `[C60.13]`.

---

### [ADR-074: A Delivered-Empty Numeric Config Value Fails Startup](adr_074_delivered_empty_numeric_config.md)

**Date:** 2026-08-20 | **Status:** Accepted

`FOO=` — an empty `secretKeyRef`, an `envsubst` over an unset variable — delivers a set-but-empty
string that koanf keeps and mapstructure's `WeaklyTypedInput` rewrites to `0` for any numeric
target. Measured on `main`: `KEYSTORE_SECRETMINLENGTH=` decoded as `*0` and DISABLED the secret
floor, defeating ADR-065's tri-state (normalization fills a nil pointer; the decoder handed it a
non-nil pointer to zero). A decode hook now rejects an empty or whitespace-only string bound to a
numeric field — pointer targets included — in both decoder seams, so the failure names the key
instead of booting a config nobody wrote. Pruning empty keys from the koanf tree was rejected: the
ADR-051 identity check reads key presence, so dropping them boots the very misconfiguration it
exists to catch. `time.Duration` is exempt (it already fails loudly) and YAML null stays absence.

**Key Benefits:** one rule for every numeric key, instead of a `<= 0` fallback each key must
remember.
**Watch:** `FOO=` no longer means `0` — a deployment relying on it, or carrying an empty
`secretKeyRef` it never noticed, now fails startup; `FOO=0` is unchanged. See `[C60.15]`
in [migrations.md](migrations.md).

### [ADR-071: Upsert Column Sets Name Each Column Once, in a Form the Vendor Can Name](adr_071_upsert_column_sets_name_each_column_once.md)

**Date:** 2026-08-20 | **Status:** Accepted

The C59 series taught `BuildUpsert` to judge sameness by vendor identity but stopped at
`conflictColumns`, and `[C59.10]` recorded the rest of the class rather than closing it: two
different INSERT or UPDATE keys can still fold to one Oracle column, so the MERGE declared one
alias twice (ORA-00957 at parse) and the builder returned no error. `BuildUpsert` now requires
each of `insertColumns` and `updateColumns` to name every column at most once by the column each
key NAMES, keys its membership and overlap checks on that same rule, and requires every key to be
a single column name: no qualifier, no function call and no empty name on Oracle, and — on **both**
vendors — no quote that ends the identifier early, since neither escaper doubles the quotes inside
a name.

**Key Benefits:** One identity rule answers every question the call asks about a column, so a
conflict column spelled `"ID"` can no longer be updated as `id` and reach Oracle as ORA-38104.
**Watch:** PostgreSQL is unchanged apart from that interior-quote rejection; the Oracle-identity
fold also flips two shipped outcomes, `[C59.7]` accepting a cross-spelling pairing it refused and
`[C59.9]` refusing one it let through. See [migrations.md](migrations.md) `[C60.11]`.

---

### [ADR-070: Inbound Trace Identifiers Are Validated at the Trace Seam](adr_070_inbound_trace_identifier_validation.md)

**Date:** 2026-08-19 (amended 2026-12-15, ADR-189) | **Status:** Accepted

`trace.ExtractFromHeaders` stored every inbound identifier verbatim, tested only for non-emptiness.
That is a remote availability attack on a shared resource: an `X-Request-ID` over 255 bytes reaches
`amqp.Publishing.CorrelationId`, amqp091's `writeShortstr` refuses it, and amqp091 answers any
frame-write error by tearing down the whole `Connection` every publisher in the process shares — and
the outbox persists and replays the poisoned header forever. The validator moves down into `trace`,
exported, reusing `server`'s `^[A-Za-z0-9_-]{1,128}$` byte-for-byte; `traceparent` gets spec-exact
validation; `tracestate` is kept only when the same carrier supplied a valid `traceparent` — discarded
otherwise, including when the context holds an inherited one — then capped, with deliberately no
grammar; and `CorrelationId` is capped again at its assignment site because the exported
`WithTraceID`/`EnsureTraceID` bypass the seam. A rejected
id is discarded and regenerated, never truncated — truncation silently forges correlation.

**Amended (2026-08-20):** the doors the original decision did not reach are closed on the same
terms — the HTTP ingress `traceparent`/`tracestate` (`enrichTraceContext` read `req.Header`
directly, bypassing the seam; invalid ⇒ drop-and-mint, never reject), the response reflection
`ensureTraceParentHeader` performs at six call sites plus the access-log metadata reader, and the
classic AMQP lane's four delivery identity fields — `CorrelationId` and `MessageId` (content-header
PROPERTIES) plus `RoutingKey` and `Exchange` (`basic.deliver` ENVELOPE metadata) — none of which a
header extractor reaches. All four are resolved once in
`processMessage` and the one verdict is threaded to every FRAMEWORK sink; a field that fails is omitted
rather than substituted. The routing key answers to a distinct printable-ASCII rule, because the
request-id charset would discard every dotted key. Streams lane untouched. See `[C60.17]`.

**Key Benefits:** The HEADER rules (`ValidateRequestID`, `ValidateTraceParent`,
`ValidateTraceState`) are shared by every ingress door — HTTP, the AMQP classic and streams lanes,
the outbox relay and the exported extractor — as functions rather than constants, so a later clause
cannot reach one door and miss another. The C60.17 delivery-identity checks are narrower: they apply
to the classic AMQP lane only, since streams surfaces none of those fields today. The emit side, first left
uncovered, is closed by the 2026-08-28 amendments: a pre-set outbound `traceparent` is validated
before reuse (#1121, `[C61.14]`), and the publish frame's other shortstrs are length-checked
(#1123, `[C61.17]`); only the context's own parent, first-party API, goes out unvalidated.
**Watch:** previously-accepted identifiers are now discarded — see `[C60.8]` and `[C60.17]`; an
upstream gateway emitting a long or punctuated request id falls through to the id derived from its
`traceparent`, and only to a framework-minted one when no valid traceparent accompanies it.

### [ADR-069: The Delivery Pipeline Owns Settlement Timing](adr_069_pipeline_owns_settlement_timing.md)

**Date:** 2026-08-18 | **Status:** Accepted | **Supersedes in part:** ADR-068

ADR-068 left containment with the lanes, and it drifted immediately: the classic lane grew a
`settling` flag plus a deferred recover with a nested recover, the streams lane grew nothing — an
unrecovered panic in its delivery tail terminated the process and stranded up to 500
handled-but-uncommitted messages per partition. `delivery.Request` now carries `Settle func(*Result)`
and `Run` owns when it runs: the guard is deferred FIRST so it runs LAST, making the order span end →
lease drain → settle. A panic anywhere in the tail still settles, as `Panicked`, so the lane nacks
rather than acks a delivery it could not finish reporting; a panic inside `Settle` is logged and not
retried. Settlement POLICY stays lane-side exactly as ADR-068 decided — only timing and the
at-most-once invocation guarantee move: the pipeline gives the lane exactly one attempt with a decided
result, while the broker completion inside that attempt may still fail, time out, or panic.

**Key Benefits:** A guarantee owned by a structure instead of stated in prose, and a lane that gains
it without writing a guard.
**Watch:** a delivery whose handler SUCCEEDED but whose outcome line panicked is now `Panicked`, so
it nacks — the same action the classic lane's fallback already performed, and new behavior for any
lane that had no fallback.

### [ADR-068: One Delivery Pipeline for Both Messaging Lanes](adr_068_delivery_pipeline.md)

**Date:** 2026-08-17 | **Status:** Accepted

Both lanes implemented span → invoke → recover → record independently, and the copies drifted: the
classic lane counted `messaging.client.consumed.messages` at receive with a hardcoded nil error, the
streams lane at completion with `error.type`; the streams lane extracted no trace context and
installed no per-message lease scope; three issues rewrote `processMessage` in a month without
reaching the streams copy. `messaging/internal/delivery` now owns everything between "bytes arrived"
and "outcome recorded" — both lanes run on it, the streams lane since the 2026-08-19 amendment — carrier extraction, the Consumer span, the lease scope, `EnsureTraceID`, the
handler, panic-to-error, one `RecordConsume`, the lane's outcome line — behind
`Run(ctx, *Request) *Result`. Settlement stays lane-side, so "never requeue" and ADR-059's "commit
only after success" do not move.

**Key Benefits:** One body to fix instead of two that drift, and one meaning for the consumed counter.
**Watch:** this is **breaking** — `messaging.StartConsumeSpan` is removed with no replacement export
(a service driving its own consume loop owns its own span), and the classic lane's consumed counter is
recorded at completion with `error.type` instead of at receive without it. OTel span parenting is
deliberately unchanged: a consume span is still a root span. See [migrations.md](migrations.md)
`[C60.6]`.
Amended 2026-10-13 (#2097): a hold replay, which runs under the drain job's context, starts its
consume span as a new root linked to the drain run's span (`delivery.Request.NewRoot`, set only by the
streams replay). See [migrations.md](migrations.md) `[C72.29]`.

---

## ADR Lifecycle

- **Proposed**: Under discussion, not yet implemented
- **Accepted**: Decision made and implementation complete
- **Deprecated**: Superseded by newer decision (see related ADRs)
- **Superseded**: Replaced by specific ADR (reference provided)

### [ADR-191: Outbound URLs Render as Scheme and Authority Only](adr_191_outbound_urls_render_scheme_and_authority.md)

**Date:** 2026-12-15 | **Status:** Accepted | **Breaking:** silently, the `httpclient` log `url` field reads `scheme://host/REDACTED`, client spans carry no `url.path`, and a returned transport error names the request's own scheme and host and prints its reason only when the reason cannot hold a path

An outbound URL path is caller data: `GET /accounts/<number>` put the number in the INFO
`REST client request` line, in `url.path` on the call span and each attempt span, and in the text
of the error a failed request returns. The log filter matches field names and cannot see inside a
URL. The client now renders an outbound URL as its scheme and authority followed by `/REDACTED`,
from the request it sent and never from the URL inside net/http's error, which after a redirect
is the peer's. A URL whose authority cannot be trusted (no host, a scheme other than `http` or
`https`, opaque, a port outside 1-65535, or an unencoded `@` after the authority, the mark of a
password read as a host) renders as the bare `REDACTED`, and an IPv6 zone is never rendered. A transport or body-read reason is printed only when its text is fixed or names
an address the caller wrote, which excludes certificate errors, since they print names from
the peer's certificate; any other prints `transport error detail withheld (<Go types>)`,
while `errors.Is`, `errors.As`, `Timeout()` and retry classification answer as before. The
framework redirect policy drops the `Referer` net/http derives from the previous URL. No key
turns any of this off. The inbound counterpart is ADR-167. See [migrations.md](migrations.md)
`[C75.25]`, `[C75.26]`, `[C75.27]`.

**Key Benefits:** a value a service places in an outbound path no longer reaches its log store,
its trace backend or its error reporters through the client, and a peer can no longer write
into the client's error text through a redirect.

---

### [ADR-203: WebSocket Routes Run by the Framework](adr_203_websocket_routes.md)

**Date:** 2026-12-26 | **Status:** Accepted

`websocket.Handle` registers a GET route that upgrades to a WebSocket. The framework runs the
connection and calls the module's `Session` one call at a time, each call with its own deadline,
trace and leases, all released before anything is sent. An error keeps the connection open and the
next poll is the retry. `Server.Shutdown` now drains upgraded connections, spreading their closes
over half its budget, and gzip leaves WebSocket handshakes alone. Bounds sit under `websocket.*`.
See [websocket.md](websocket.md).

**Key Benefits:** a slow or dead client never holds a tenant database, a deploy does not bring
every client back at once, and a module's session is tested as two plain functions.

### Numbering Policy

ADR numbers (ADR-001 through ADR-208) reflect **decision/adoption sequence**, not strict chronological order. The authoritative timeline for each decision is the date in its individual ADR header (e.g., ADR-008 is dated 2025-01-10 while ADR-011 is dated 2025-11-09). When reviewing historical chronology, sort by the dates in the ADR index rather than by number. For example, [ADR-011](adr_011_redis_cache.md) introduced the `ModuleDeps` Cache extension — a breaking API change — and its number simply indicates it was the eleventh decision adopted, not that it followed ADR-010 temporally.

## Writing New ADRs

When creating a new ADR:

1. **Use the template structure**:
   - Problem Statement
   - Options Considered (with pros/cons)
   - Decision (what was chosen and why)
   - Implementation Details
   - Consequences (positive, negative, neutral)
   - Migration Impact
   - Related ADRs

2. **Create individual file**: `adr_XXX_short_title.md`

3. **Update this index**: Add entry with summary and key benefits

4. **Reference in CLAUDE.md**: If it affects developer workflows or key architecture

## Related Documentation

- **[CLAUDE.md](../CLAUDE.md)**: Development guide and quick reference
- **[llms.txt](../llms.txt)**: Code examples for LLM code generation
- **[CLAUDE.md → Developer Manifesto](../CLAUDE.md#developer-manifesto)**: Project governance — principles, security guidelines, engineering practices
- **[Demo Project](https://github.com/gaborage/go-bricks-demo-project)**: Working examples

---

*ADRs document the "why" behind our architecture. They're living documents—update them when new information changes our understanding of past decisions.*
