# GoBricks

Modern building blocks for Go microservices. GoBricks brings together configuration, HTTP, messaging, database, logging and observability primitives that teams need to ship production-grade services fast.

[![CI](https://github.com/gaborage/go-bricks/workflows/CI/badge.svg)](https://github.com/gaborage/go-bricks/actions)
[![Coverage](https://sonarcloud.io/api/project_badges/measure?project=gaborage_go-bricks&metric=coverage)](https://sonarcloud.io/summary/new_code?id=gaborage_go-bricks)
[![Reliability Rating](https://sonarcloud.io/api/project_badges/measure?project=gaborage_go-bricks&metric=reliability_rating)](https://sonarcloud.io/summary/new_code?id=gaborage_go-bricks)
[![Quality Gate Status](https://sonarcloud.io/api/project_badges/measure?project=gaborage_go-bricks&metric=alert_status)](https://sonarcloud.io/summary/new_code?id=gaborage_go-bricks)
[![Maintainability Rating](https://sonarcloud.io/api/project_badges/measure?project=gaborage_go-bricks&metric=sqale_rating)](https://sonarcloud.io/summary/new_code?id=gaborage_go-bricks)
[![Go Reference](https://pkg.go.dev/badge/github.com/gaborage/go-bricks.svg)](https://pkg.go.dev/github.com/gaborage/go-bricks)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/gaborage/go-bricks)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

---

## Table of Contents

1. [Why GoBricks?](#why-gobricks)
2. [Developer Resources](#developer-resources)
3. [Feature Overview](#feature-overview)
4. [Quick Start](#quick-start)
5. [Configuration](#configuration)
6. [Error Handling and Diagnostics](#error-handling-and-diagnostics)
7. [Modules and Application Structure](#modules-and-application-structure)
8. [HTTP Server](#http-server)
9. [HTTP Client](#http-client)
10. [Messaging](#messaging)
11. [Database](#database)
12. [Cache](#cache)
13. [Scheduler and Outbox](#scheduler-and-outbox)
14. [KeyStore](#keystore)
15. [JOSE (Sign-then-Encrypt Bodies)](#jose-sign-then-encrypt-bodies)
16. [Multi-Tenant Implementation](#multi-tenant-implementation)
17. [Observability and Operations](#observability-and-operations)
18. [Examples](#examples)
19. [Contributing](#contributing)
20. [License](#license)

---

## Why GoBricks?

- **Production-ready defaults** for the boring-but-essential pieces (server, logging, configuration, tracing).
- **Composable module system** that keeps HTTP, database, and messaging concerns organized.
- **Mission-critical integrations** (PostgreSQL, Oracle, RabbitMQ, Flyway) with unified ergonomics.
- **Modern Go practices** with type safety, performance optimizations, and Go 1.27 features.
- **Extensible design** that works with modern Go idioms and the wider ecosystem.

---

## Developer Resources

**For Contributors & Framework Developers:**

- **[CLAUDE.md](CLAUDE.md)** - Comprehensive development guide with architecture, commands, testing, and workflows
- **[llms.txt](llms.txt)** - Quick code examples optimized for LLMs and copy-paste development
- **[CONTRIBUTING.md](CONTRIBUTING.md)** - Coding standards, tooling, and contribution workflow

**For Application Developers:**

- **[go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project)** - Complete working examples and patterns
- **[MULTI_TENANT.md](MULTI_TENANT.md)** - Multi-tenant architecture and implementation guide
- **[Go Reference](https://pkg.go.dev/github.com/gaborage/go-bricks)** - Complete API documentation

**Quick Commands:**

```bash
make check              # Pre-commit: fmt + lint + markdownlint + test + alloc guards + vuln scan + gosec + verify-mod
make mutate             # Diff-scoped mutation gate (required before pushing)
make test-integration   # Integration tests (requires Docker)
go test -run TestName   # Run specific test
```

`make check` and `make mutate` are both required before pushing — see
[CONTRIBUTING.md](CONTRIBUTING.md#build-commands). `make check` runs
markdownlint through `npx`, so it needs Node available on PATH; `make lint-md`
runs that step on its own.

---

## Feature Overview

- **Modular architecture** with explicit dependencies and lifecycle hooks
- **Echo-based HTTP server** with typed handlers, standardized response envelopes, and raw response mode for legacy API migration
- **WebSocket routes** for native clients, where the framework owns pings, limits, database leases and shutdown ([wiki/websocket.md](wiki/websocket.md))
- **Production-ready HTTP client** with retries, exponential backoff, W3C trace propagation, and interceptor chains
- **AMQP messaging** with validate-once, replay-many pattern, auto-scaling consumer concurrency, and panic recovery
- **RabbitMQ streams** consumed and published over the native stream protocol, with server-side offset commits and single-active-consumer support (single-tenant, or multi-tenant under `messaging.tenancy: shared`)
- **Configuration loader** merging defaults, YAML, and environment variables with struct-based injection (`config:` tags)
- **Multi-database support** for PostgreSQL and Oracle with struct-based column extraction and type-safe query builders
- **Named databases** for accessing multiple databases (including mixed vendors) in single-tenant mode
- **Redis cache integration** with type-safe serialization, multi-tenant isolation, and automatic lifecycle management
- **Transactional outbox** for reliable at-least-once event publishing (dual-write problem solved)
- **Consumer-side inbox** for exactly-once *transactional* event processing (dedup ledger written atomically with the handler's DB writes via `InboxProcessor.ProcessOnce`)
- **Job scheduler** with gocron, overlapping prevention, panic recovery, and system APIs
- **Named RSA key pair and symmetric secret management** from DER/raw files or base64 environment variables
- **JOSE middleware** for nested JWE-of-JWS protection on HTTP request/response bodies via `jose:` struct tags, plus Policy-selected shapes: the encrypt-only bare JWE of Visa Message Level Encryption, the encrypt-then-sign JWS-of-JWE of the Visa Token Service Issuer API, and an open-only minimal JWS-of-JWE for kid-less inbound peers — all reached through the `jose.Seal` / `jose.Open` API only, not the struct tags (Visa-style integrations)
- **Multi-tenant architecture** with complete resource isolation and context propagation
- **Flyway migration integration** for schema evolution
- **Observability** with W3C trace propagation, custom metrics, dual-mode logs, and health endpoints
- **Enterprise-grade quality** with comprehensive linting, 80%+ test coverage, and security scanning

---

## Quick Start

### Requirements

- **Go 1.27** required
- Modern Go toolchain with module support
- Docker Desktop or Docker Engine (integration tests only)

### Install

```bash
go mod init your-service
go get github.com/gaborage/go-bricks@latest
```

### Bootstrap an application

```go
// cmd/main.go
package main

import (
    "log"

    "github.com/gaborage/go-bricks/app"
    "github.com/gaborage/go-bricks/config"
)

func main() {
    cfg, err := config.Load()
    if err != nil {
        log.Fatal(err)
    }

    framework, _, err := app.NewWithConfig(cfg, nil)
    if err != nil {
        log.Fatal(err)
    }

    // Register modules here
    if err := framework.RegisterModule(&users.Module{}); err != nil {
        log.Fatal(err)
    }

    if err := framework.Run(); err != nil {
        log.Fatal(err)
    }
}
```

### Configuration file

```yaml
app:
  name: "my-service"
  version: "v1.0.0"
  env: "development"
  rate:
    limit: 200

server:
  port: 8080

database:
  type: postgresql
  host: localhost
  port: 5432
  database: mydb
  username: postgres
  password: password

cache:
  enabled: true
  type: redis
  redis:
    host: localhost
    port: 6379
    database: 0
    poolsize: 10

log:
  level: info
  pretty: true
```

GoBricks loads defaults → `config.yaml` → `config.<env>.yaml` → environment variables. `app.env` controls the environment suffix and defaults to `development`.

---

## Configuration

GoBricks uses Koanf for configuration management with layered loading: defaults → `config.yaml` → `config.<env>.yaml` → environment variables. Framework section names at the root are lowercase: a root key spelled any other way (`App:`, `Observability:`) is refused at startup, and keys are lowercase: two keys of one map that differ only by case are refused anywhere, consumer and header maps included ([ADR-157](wiki/adr_157_config_key_spelling_refused.md)).

### Access Patterns

```go
cfg, err := config.Load()
if err != nil {
    log.Fatal(err)
}

// Simple values with defaults
host := cfg.String("server.host", "0.0.0.0")
port := cfg.Int("server.port", 8080)

// Required values with validation
apiKey, err := cfg.RequiredString("custom.api.key")
if err != nil {
    return fmt.Errorf("missing api key: %w", err)
}

// Structured configuration under custom.*: one nested struct per key segment
var custom struct {
    Feature struct {
        Flag bool `koanf:"flag"` // custom.feature.flag
    } `koanf:"feature"`
    API struct {
        Endpoint string `koanf:"endpoint"` // custom.api.endpoint
    } `koanf:"api"`
}
if err := cfg.Unmarshal("custom", &custom); err != nil {
    return fmt.Errorf("custom config: %w", err)
}
```

### Config Injection

Inject configuration directly into structs using `config:` tags with automatic validation:

```go
type ServiceConfig struct {
    APIKey   string        `config:"custom.api.key" required:"true"`
    Timeout  time.Duration `config:"custom.api.timeout" default:"30s"`
    Retries  int           `config:"custom.api.retries" default:"3"`
}

func (m *Module) Init(deps *ModuleDeps) error {
    var cfg ServiceConfig
    if err := deps.Config.InjectInto(&cfg); err != nil {
        return err // Fails fast if required keys are missing
    }
    m.service = NewService(cfg)
    return nil
}
```

**Supported tags:** `config:"key.path"` (required), `required:"true"` (fail if missing), `default:"value"` (fallback).
**Supported types:** string, int, int64, float64, bool, time.Duration, []string (comma-separated via env/`default`, native sequence via YAML).

### Environment Variables

Environment variables use uppercase with underscores and automatically map to dot notation:

```bash
DATABASE_HOST=prod-db.company.com          # maps to database.host
DATABASE_ORACLE_SERVICE_NAME=FREEPDB1      # maps to database.oracle.service.name
CUSTOM_API_TIMEOUT=30s                     # maps to custom.api.timeout
```

---

## Error Handling and Diagnostics

Clear, actionable error messages for configuration and startup failures.

### Error Format

```text
config_<category>: <field> <message> <action>
```

**Categories**: `missing` (required field), `invalid` (bad value), `not_configured` (optional feature), `connection` (resource failure)

### Examples

```text
config_missing: database.host required set DATABASE_HOST env var or add database.host to config.yaml

config_invalid: database.port invalid port; must be between 1 and 65535 must be one of: 1-65535

config_not_configured: messaging.broker.url (optional) to enable: set MESSAGING_BROKER_URL env var or add messaging.broker.url to config.yaml
```

### Features

- Dual paths: shows both env var and YAML path
- Semantic distinction: differentiates missing, invalid, and optional
- Multi-tenant context: includes tenant ID when applicable
- No error chains: single clear message per issue

---

## Modules and Application Structure

### Module interface

```go
type Module interface {
    Name() string
    Init(deps *ModuleDeps) error
    Shutdown() error
}

// Optional — implement to register HTTP routes (detected via duck-typing at startup)
type RouteRegisterer interface {
    RegisterRoutes(hr *server.HandlerRegistry, r server.RouteRegistrar)
}

// Optional — implement to declare AMQP exchanges, queues, and consumers
type MessagingDeclarer interface {
    DeclareMessaging(decls *messaging.Declarations)
}

// Optional — implement to contribute app-wide middleware that runs once per
// request (after tenant resolution, before handlers; no per-route opt-out).
// Startup refuses installed global middleware beside a tenant-owned family.
type GlobalMiddlewareRegisterer interface {
    GlobalMiddleware() []server.MiddlewareFunc
}

// Optional — implement to declare the module cannot function without a
// database; registration (and startup) fails when none is configured
type DatabaseRequirer interface {
    RequiresDatabase() bool
}
```

`ModuleDeps` injects shared services into every module:

```go
type ModuleDeps struct {
    Logger        logger.Logger                                          // Structured logging
    Config        *config.Config                                         // Configuration access
    Tracer        trace.Tracer                                           // Distributed tracing (no-op if disabled)
    MeterProvider metric.MeterProvider                                   // Custom metrics (no-op if disabled)
    Scheduler     JobRegistrar                                           // Job scheduling (nil if no scheduler module)
    Outbox        OutboxPublisher                                        // Transactional event publishing (nil if disabled)
    Inbox         InboxProcessor                                         // Durable consumer-side idempotency (nil if inbox module not registered)
    KeyStore      KeyStore                                               // Named RSA key pairs & symmetric secrets (nil if not configured)
    DB            func(ctx context.Context) (database.Interface, error)  // Tenant-aware database
    DBByName      func(ctx context.Context, name string) (database.Interface, error) // Named databases
    Messaging     func(ctx context.Context) (messaging.AMQPClient, error) // Tenant-aware messaging; publish through a messaging.Publisher[T] handle
    Cache         func(ctx context.Context) (cache.Cache, error)         // Tenant-aware cache
}
```

### Registering a module

```go
func register(framework *app.App) error {
    return framework.RegisterModule(&users.Module{})
}
```

`Init` is called once to capture dependencies and `Shutdown` releases resources. Route registration and messaging are opt-in: if your module implements `RouteRegisterer`, the framework calls `RegisterRoutes` to attach HTTP handlers; if it implements `MessagingDeclarer`, `DeclareMessaging` is called to declare AMQP infrastructure (validated once, replayed per-tenant). Modules that don't need HTTP or AMQP simply omit the interface. Both hooks are discovered by type assertion, so a drifted method name or signature is a silent no-op — pin the implementation with `var _ app.MessagingDeclarer = (*Module)(nil)` to make that drift a compile error. The framework ensures proper lifecycle ordering and error handling across all module hooks.

---

## HTTP Server

Echo v5-based server with typed handlers, standardized response envelopes, and comprehensive middleware (logging, recovery, rate limiting, CORS).

### Typed Handlers

```go
func (h *Handler) createUser(req CreateReq, ctx server.HandlerContext) (server.Result[User], server.IAPIError) {
    user := h.svc.Create(req)
    return server.Created(user), nil
}
```

Request structs use tags for binding/validation (`param`, `query`, `header`, `validate`). Responses follow consistent `{data:…, meta:…}` envelope structure. Use `server.WithRawResponse()` to bypass the envelope for legacy API migration (Strangler Fig pattern).

### Routing Configuration

```yaml
server:
  path:
    base: "/api/v1"     # All routes prefixed
    health: "/health"   # Liveness endpoint
    ready: "/ready"     # Readiness endpoint
  probes:
    port: 0             # >0 serves both probes only on this plain-HTTP port, unprefixed
```

Override with environment variables: `SERVER_PATH_BASE`, `SERVER_PATH_HEALTH`, `SERVER_PATH_READY`, `SERVER_PROBES_PORT`, `SERVER_PROBES_HOST`. The probe listener is opt-in; read [wiki/startup_defaults.md](wiki/startup_defaults.md#internal-probe-listener) before setting it. `SERVER_SYS_PORT` and `SERVER_SYS_HOST` likewise move the scheduler job API and the debug endpoints to an opt-in loopback-only listener ([wiki/startup_defaults.md](wiki/startup_defaults.md#internal-sys-listener)).

---

## HTTP Client

Production-ready HTTP client with built-in observability and resilience.

```go
client, err := httpclient.NewBuilder(logger).
    WithTimeout(10 * time.Second).
    WithRetries(3, 500 * time.Millisecond).
    WithDefaultHeader("Accept", "application/json").
    WithW3CTrace(true).
    Build()
if err != nil {
    return err
}

resp, err := client.Get(ctx, &httpclient.Request{
    URL: "https://api.example.com/users",
})
```

**Features:** Builder pattern, W3C trace propagation, exponential backoff with full jitter, request/response interceptor chains, structured logging. Methods: `Get`, `Post`, `Put`, `Patch`, `Delete`, `Do`.

See [llms.txt](llms.txt) for more examples and [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project) for working demos.

---

## Messaging

AMQP/RabbitMQ support with validate-once, replay-many declaration pattern:

- **Declarative Infrastructure**: Exchanges, queues, bindings, publishers, and consumers declared as data structures, validated upfront
- **Multi-Tenant Isolation**: Declarations replayed to tenant-specific registries for complete separation
- **Auto-Reconnection**: Exponential backoff for resilient operations
- **Context Propagation**: Tenant IDs and trace information flow automatically through messaging
- **Consumer Concurrency**: Auto-scaling workers (`NumCPU * 4`) with configurable overrides and resource safeguards
- **RabbitMQ Streams**: `messaging/streams` consumes and publishes streams over the native protocol (port 5552) — offsets committed server-side only after successful handling, single-active-consumer, confirmed publishes; single-tenant or `messaging.tenancy: shared`, never per-tenant ([wiki/streams.md](wiki/streams.md))

---

## Database

Unified interface supporting PostgreSQL and Oracle with vendor-specific optimizations and type-safe query building across all operations.

### Type-Safe Filter API

GoBricks provides a composable Filter API that works across SELECT, UPDATE, DELETE, and JOIN operations. The query-builder snippets below are fragments: they assume `db` is the request's `database.Interface`, obtained via `db, err := deps.DB(ctx)`.

```go
// qb is a *database.QueryBuilder instance (there is no "qb" package):
qb := database.NewQueryBuilder(db.DatabaseType()) // db from deps.DB(ctx)

// Build reusable filters
f := qb.Filter()

// SELECT with filters
users := qb.Select("id", "name", "email").
    From("users").
    Where(f.Eq("status", "active")).
    Where(f.Gt("created_at", startDate))

// UPDATE with filters
qb.Update("users").
    Set("status", "inactive").
    Where(f.Lt("last_login", cutoffDate))

// DELETE with filters
qb.Delete("users").
    Where(f.Eq("status", "deleted")).
    Where(f.Lt("deleted_at", retentionDate))

// JOIN with type-safe column comparisons
jf := qb.JoinFilter()
query := qb.Select("u.name", "p.bio").
    From("users u").
    LeftJoinOn("profiles p", jf.EqColumn("u.id", "p.user_id")).
    Where(f.NotNull("p.bio"))
```

**Filter Methods**: `Eq`, `NotEq`, `Lt`, `Lte`, `Gt`, `Gte`, `In`, `NotIn`, `Like`, `Regex`, `RegexI`, `NotRegex`, `NotRegexI`, `JSONContains` (PostgreSQL only), `Null`, `NotNull`, `Between`, `Exists`, `NotExists`, `InSubquery`, `And`, `Or`, `Not`, `Raw`

**JoinFilter Methods**: `EqColumn`, `NotEqColumn`, `LtColumn`, `LteColumn`, `GtColumn`, `GteColumn`, `Eq`, `NotEq`, `Lt`, `Lte`, `Gt`, `Gte`, `In`, `NotIn`, `Between`, `Like`, `Null`, `NotNull`, `And`, `Or`, `Raw`

All methods automatically handle:

- **Vendor-specific quoting** (Oracle reserved words like `NUMBER`, `DATE`)
- **Placeholder formatting** (`$1` for PostgreSQL, `:1` for Oracle)
- **Type safety** at compile time with refactor-friendly interfaces

### Struct-Based Column Extraction

Eliminate column repetition using `db:"column_name"` struct tags. Columns are extracted once via reflection and cached forever (~26ns access):

```go
type User struct {
    ID    int64  `db:"id"`
    Name  string `db:"name"`
    Level int    `db:"level"` // Oracle reserved word — auto-quoted
}

qb := database.NewQueryBuilder(db.DatabaseType()) // db from deps.DB(ctx)
cols := qb.Columns(&User{})
f := qb.Filter()

query := qb.Select(cols.Cols("ID", "Name")). // []string flattened by Select
    From("users").
    Where(f.Eq(cols.Col("Level"), 5))
// Oracle: SELECT id, name FROM users WHERE "level" = :1
// PostgreSQL: SELECT id, name FROM users WHERE level = $1
```

**Benefits:** DRY (define columns once), type-safe (panics on typos), vendor-aware (auto-quotes Oracle reserved words), refactor-friendly, zero overhead after first use. See [wiki/database.md](wiki/database.md) for table aliases, INSERT patterns, and advanced examples.

### Database Support

- **PostgreSQL**: `$1, $2` placeholders, pgx driver, advanced features
- **Oracle**: `:1, :2` placeholders, reserved word quoting, service name/SID support, SEQUENCE objects, UDT registration

### Features

- Connection pooling with production-safe defaults and health monitoring
- Named databases for multi-database single-tenant setups (`deps.DBByName(ctx, "legacy")`)
- Flyway integration for schema migrations (see below)
- Performance tracking via OpenTelemetry
- Type-safe query builders prevent runtime SQL errors

### Schema Migrations (Flyway)

The `migration` package wraps the Flyway CLI for repeatable schema versioning. It auto-selects the per-vendor migration scripts and config (`flyway/flyway-<vendor>.conf`, `migrations/<vendor>/`) and surfaces `Migrate`, `Info`, and `Validate` commands plus `RunMigrationsAtStartup` for opt-in startup migrations:

```go
m := migration.NewFlywayMigrator(cfg, logger)
_, err := m.Migrate(ctx, nil)     // nil → use vendor-aware defaults
if err != nil {
    log.Fatal(err)
}
```

Flyway must be installed and on `PATH` (the path is validated against a safe-path allowlist). Defaults can be overridden via a `*migration.Config` struct (FlywayPath, ConfigPath, MigrationPath, Timeout, DryRun).

#### Multi-Tenant Migrations (CI/CD)

For multi-tenant fleets, GoBricks ships a CLI (`go-bricks-migrate` in `tools/migration/`) and a library entry point (`migration.MigrateAll`) that fan migrations out across every tenant. Tenant IDs come from a control-plane HTTP API conforming to a pre-defined contract that uses the standard go-bricks `APIResponse` envelope; tenant database credentials are recovered from AWS Secrets Manager at the documented `gobricks/migrate/<tenant_id>` naming convention.

```bash
go-bricks-migrate migrate \
  --source-url https://control-plane.example.com/api \
  --aws-region us-east-1 \
  --secrets-prefix gobricks/migrate/
```

See [wiki/multi_tenant_migration.md](wiki/multi_tenant_migration.md) for the full HTTP contract, IAM policy, secret payload formats (canonical and AWS RDS rotation fallback), CI/CD recipe, and library usage. Architectural rationale lives in [ADR-018](wiki/adr_018_multi_tenant_migration_cli.md).

---

## Cache

GoBricks provides Redis-based caching with type-safe serialization, multi-tenant isolation, and automatic lifecycle management through the CacheManager.

### Quick Example

```go
import (
    "context"
    "fmt"
    "time"

    "github.com/gaborage/go-bricks/cache"
)

type UserService struct {
    getCache func(context.Context) (cache.Cache, error)
}

func (s *UserService) GetUser(ctx context.Context, id int64) (*User, error) {
    // Cache(ctx) resolves the tenant from context automatically
    c, err := s.getCache(ctx)
    if err != nil {
        return nil, err
    }

    cacheKey := fmt.Sprintf("user:%d", id)

    // Try cache first
    data, err := c.Get(ctx, cacheKey)
    if err == nil {
        return cache.Unmarshal[*User](data)
    }

    // Cache miss - query database
    user, err := s.queryDatabase(ctx, id)
    if err != nil {
        return nil, err
    }

    // Store in cache with TTL. Best-effort: never cache a failed marshal, and a
    // write-back failure must not fail a request that already has the value.
    if serialized, mErr := cache.Marshal(user); mErr == nil {
        _ = c.Set(ctx, cacheKey, serialized, 5*time.Minute)
    }

    return user, nil
}
```

### Key Features

- **Type-Safe Serialization**: CBOR encoding with compile-time type safety
- **Multi-Tenant Isolation**: Automatic tenant context resolution
- **Lifecycle Management**: Lazy initialization, LRU eviction (max 100 tenants), idle cleanup (15m default)
- **Atomic Operations**: `GetOrSet` for deduplication, `CompareAndSet` for distributed locking, `CompareAndDelete` for token-verified release (never a bare `Delete`)
- **Performance**: <1ms latency for Get/Set, 100k ops/sec throughput
- **Observability**: OpenTelemetry metrics (no distributed-tracing spans today), plus a `/ready` probe that pings Redis — a **cache** probe failure answers `503` only under `cache.critical: true` (the database probe is critical regardless). See [wiki/cache.md](wiki/cache.md#readiness)

### Configuration

```yaml
cache:
  enabled: true
  type: redis
  # critical: true            # opt-in; unset (the default) = the cache probe never changes
                              # the /ready status code (ADR-094)
  manager:
    maxsize: 100              # Max tenant cache instances (LRU-evicted)
    idlettl: 15m              # Close caches idle longer than this
    cleanupinterval: 5m       # How often the cleanup goroutine runs
  redis:
    host: localhost
    port: 6379
    password: ""              # Set via CACHE_REDIS_PASSWORD env var (GoBricks does not expand ${VAR} in YAML)
    database: 0
    poolsize: 10               # Default: 10
```

The `manager.*` keys tune the per-tenant lifecycle; tune them up if you serve many tenants or want connections to live longer between bursts.

### Operations

| Operation | Method | Use Case |
| ----------- | -------- | ---------- |
| **Basic read** | `Get(ctx, key)` | Query result caching |
| **Basic write** | `Set(ctx, key, value, ttl)` | Store computed data with TTL |
| **Deduplication** | `GetOrSet(ctx, key, value, ttl)` | Idempotency keys, atomic SET NX |
| **Distributed lock** | `CompareAndSet(ctx, key, expected, new, ttl)` | Cross-pod job coordination |
| **Lock release** | `CompareAndDelete(ctx, key, expected)` | Token-verified release, conditional eviction |
| **Type-safe store** | `Marshal(v)` + `Set()` | Struct serialization (CBOR) |
| **Type-safe retrieve** | `Get()` + `Unmarshal[T](data)` | Struct deserialization |

**For comprehensive examples**, see the Cache Operations section in [llms.txt](llms.txt).

### Testing with Mock Cache

GoBricks provides `cache/testing` package for unit tests without Redis dependencies:

```go
import cachetest "github.com/gaborage/go-bricks/cache/testing"

func TestMyService(t *testing.T) {
    mockCache := cachetest.NewMockCache()

    // Configure mock behavior
    mockCache.WithGetFailure(cache.ErrNotFound)

    // Inject into service
    deps := &app.ModuleDeps{
        Cache: func(ctx context.Context) (cache.Cache, error) {
            return mockCache, nil
        },
    }
    svc := NewService(deps)

    // Run tests
    result, err := svc.GetUser(ctx, 123)

    // Assert cache operations
    cachetest.AssertOperationCount(t, mockCache, cachetest.OpGet, 1)
}
```

**Features:** Fluent configuration API, operation tracking, 16 assertion helpers, TTL expiration testing, multi-tenant support.

**See also:** [database/testing](https://pkg.go.dev/github.com/gaborage/go-bricks/database/testing) for similar patterns.

---

## Scheduler and Outbox

### Job Scheduler

gocron-based job scheduling integrated with the module system. Lazy initialization, overlapping prevention (mutex per job), automatic panic recovery with stack trace logging, and system APIs (`GET /_sys/job`, `POST /_sys/job/:jobId`).

```go
func (m *Module) Init(deps *app.ModuleDeps) error {
    return deps.Scheduler.DailyAt("cleanup-job", &CleanupJob{}, scheduler.ParseTime("03:00"))
}

// Implement the Executor interface
type CleanupJob struct{}
func (j *CleanupJob) Execute(ctx scheduler.JobContext) error {
    // ctx provides: JobID(), TriggerType(), Logger(), DB(), Messaging(), Config()
    return nil
}
```

**Schedule types:** `FixedRate(duration)`, `DailyAt(time)`, `WeeklyAt(weekday, time)`, `HourlyAt(minute)`, `MonthlyAt(dayOfMonth, time)`.

### Transactional Outbox

Solves the dual-write problem: events are written to an outbox table in the **same database transaction** as business data, then reliably delivered to the message broker by a background relay. Delivery guarantee: **at-least-once** (consumers must be idempotent).

```go
func (s *OrderService) CreateOrder(ctx context.Context, req CreateOrderReq) error {
    db, err := s.getDB(ctx)
    if err != nil { return err }
    tx, err := db.Begin(ctx)
    if err != nil { return err }
    defer tx.Rollback(ctx)

    // 1. Write business data
    _, err = tx.Exec(ctx, "INSERT INTO orders (id, customer_id) VALUES ($1, $2)",
        req.ID, req.CustomerID)
    if err != nil { return err }

    // 2. Write event to outbox (SAME transaction — atomic!)
    // Publish returns the event UUID — propagated as the x-outbox-event-id
    // AMQP header so downstream consumers can deduplicate.
    payload, _ := json.Marshal(OrderCreatedEvent{OrderID: req.ID})
    eventID, err := s.outbox.Publish(ctx, tx, &app.OutboxEvent{
        EventType:   "order.created",
        AggregateID: fmt.Sprintf("order-%d", req.ID),
        Payload:     payload,
        Exchange:    "order.events",
    })
    if err != nil { return err }
    s.logger.Info().Str("event_id", eventID).Msg("order.created enqueued")

    return tx.Commit(ctx) // Event GUARANTEED to reach the broker eventually
}
```

The relay job polls for pending events every `pollinterval` (default 5s), publishes them to AMQP with an `x-outbox-event-id` header for deduplication, and a cleanup job removes published events after `retentionperiod` (default 72h). See [wiki/outbox.md](wiki/outbox.md#outbox-defaults) for full configuration options.

**Inbox (consumer side):** the `inbox` package is the outbox's mirror — `deps.Inbox.ProcessOnce(ctx, key, fn)` takes a `messaging.DedupKey` and records it in a ledger atomically with the handler's writes, giving exactly-once processing of the handler's transactional work on top of the broker's at-least-once delivery. Effects outside that DB transaction (HTTP calls, emails, broker publishes) can still repeat on redelivery — keep them idempotent. Register `inbox.NewModule()`; take the key from `meta.DedupKey()` on a metadata-carrying typed consumer, which reads the `x-outbox-event-id` stamp, or build one yourself with `messaging.WireDedupKey(id)`. Deduplication is per service, not per consumer: the ledger is keyed on (tenant, dedup key), so two consumers in one service that receive the same event id (one event fanned out to two queues) collide — only the first runs its handler, and the other is skipped and acknowledged (#1362). For wire keys, compose a per-consumer id with `messaging.WireDedupKey("<consumer>_" + id)`, still within the grammar `[A-Za-z0-9_-]`, at most 128 bytes. Sealed keys have no safe workaround: never rebuild a sealed event's key as a wire key (for example from its `jti`), which reopens the shared-ledger suppression ADR-097 §4 closes. See [wiki/outbox.md](wiki/outbox.md#inbox-consumer-side).

---

## KeyStore

Named key-material management for encryption, signing, and MAC/HKDF derivation: RSA key pairs plus raw symmetric secrets. Material is loaded at startup from files (DER for RSA, raw bytes for secrets) or base64-encoded environment variables.

```go
func (m *Module) Init(deps *app.ModuleDeps) error {
    // Sign a JWT
    privateKey, err := deps.KeyStore.PrivateKey("signing")
    if err != nil { return err }

    // Verify a signature
    publicKey, err := deps.KeyStore.PublicKey("signing")
    if err != nil { return err }

    // Fetch symmetric material (HMAC/HKDF)
    macKey, err := deps.KeyStore.Secret("webhook-hmac")
    if err != nil { return err }
    _ = macKey

    return nil
}
```

**Configuration:**

```yaml
keystore:
  keys:
    signing:
      public:
        file: certs/signing_public.der            # Local dev: path to DER file
      private:
        file: certs/signing_private.der
    encryption:
      public:
        value: ""    # Cloud/EKS: set via KEYSTORE_KEYS_ENCRYPTION_PUBLIC_VALUE env var (base64-encoded DER)
      private:
        value: ""    # Set via KEYSTORE_KEYS_ENCRYPTION_PRIVATE_VALUE env var (base64-encoded DER)
    webhook-hmac:
      secret:
        file: certs/webhook_hmac.key    # Raw bytes; or value: (base64) via env var
    tokens:                             # Nested names: entries "tokens.our" and "tokens.peer" (ADR-144)
      our:
        private:
          value: ""  # Set via KEYSTORE_KEYS_TOKENS_OUR_PRIVATE_VALUE — a dotted name is POSIX-exportable
        public:
          file: certs/tokens_our_public.der
      peer:
        public:
          file: certs/tokens_peer_public.der
    vts:
      pkcs12:
        file: certs/vts.p12             # Password-protected PKCS#12 bundle; or value: (base64)
        password:
          env: VTS_P12_PASSWORD         # The variable's NAME (or file: a mounted secret) — never the password
```

Each key pair has a `public` and `private` source. For required sources, set exactly one of `file:` (DER path) or `value:` (base64-encoded DER, typically referencing an environment variable). For verification-only services, the `private` entry may be omitted. A `secret:` entry supplies raw symmetric material through the same `file:`/`value:` sources, and a `pkcs12:` entry loads an RSA pair from a password-protected PKCS#12 bundle whose password comes from `password.env:` or `password.file:` (a literal is not expressible). An entry must be exactly one of the three shapes — mixed entries fail startup, and `keystore.secretminlength` (32 bytes, mandatory; a set value can only raise it — ADR-095) rejects weak material.

See [wiki/keystore.md](wiki/keystore.md) for full configuration and API documentation.

---

## JOSE (Sign-then-Encrypt Bodies)

> ⚠️ **Production requirement:** JOSE protects request/response *bodies*, not the transport. Routes using JOSE middleware must still be served over **HTTPS** in production — TLS continues to protect URLs, headers, traffic patterns, and the trust handshake itself.

The `jose` package adds nested **JWE-of-JWS** protection on HTTP request and response bodies — designed for **Visa Token Services**-style integrations and any partner API that requires sign-then-encrypt outbound and decrypt-then-verify inbound on every payload. It's struct-tag opt-in: the framework discovers JOSE-protected routes at registration time, validates every `kid` against the keystore, and panics fast if anything is misconfigured rather than failing per-request.

```go
type CreateTokenRequest struct {
    _   struct{} `jose:"decrypt=our-signing,verify=visa-vts-verify"`
    PAN string   `json:"pan" validate:"required"`
}

type CreateTokenResponse struct {
    _     struct{} `jose:"sign=our-signing,encrypt=visa-vts-encrypt"`
    Token string   `json:"token"`
}
```

**Key properties:**

- **Bidirectional symmetry enforced** — request and response must both carry tags, or neither (registration-time check).
- **Strict algorithm allowlist** — `RS256`/`PS256` for signing (`RS512` only in the open-only minimal JWS-of-JWE mode, below); `RSA-OAEP-256` + `A256GCM` for encryption. `alg=none`, `HS*`, and `RSA1_5` are rejected at parse time. `A128GCM` is admitted only in bare-JWE mode (below).
- **Hybrid error envelope** — pre-trust failures (decrypt failed, signature invalid) emit a plaintext minimal `{code,message}` envelope so nothing leaks to unauthenticated peers; post-trust handler errors emit the standard `APIResponse` envelope, encrypted with the route's outbound policy.
- **Fail-fast at startup** — every `kid` is resolved against the keystore at `RegisterHandler` time. Missing keys, asymmetric tags, and `WithRawResponse()` conflicts panic at startup, never at runtime.
- **Observability** — spans (`jose.decode_request`, `jose.encode_response`), failure counter (`jose.failures.total` by code/direction), duration histogram (`jose.operation.duration`).

**Bare-JWE mode (Visa Message Level Encryption).** A `jose.Policy` can also select the encrypt-only shape Visa MLE specifies — a single compact JWE with no inner JWS, `A128GCM`, a `typ` header and an `iat` in epoch milliseconds — via `Mode: jose.SealModeBareJWE`. Those are Visa's *profile*, not what bare mode requires: the mode allows `A128GCM` **and** `A256GCM`, writes `typ` only when `Policy.Typ` is set, and writes `iat` only when `Policy.IATMillis` is `true` — a bare `Open` accepts a token carrying neither. Nothing is signed there, so the peer must be authenticated out of band (`X-Pay-Token`, mTLS). Calling such a partner is `httpclient.Builder.WithJOSE` plus a body envelope (`httpclient.VisaMLEEnvelope()` supplies MLE's `{"encData": "<compact>"}` shape) — see [wiki/httpclient.md](wiki/httpclient.md#jose-body-envelopes-visa-message-level-encryption). An eligible, body-bearing 2xx response the inbound policy did not open is refused as `httpclient.ErrJOSEPlaintextResponse` rather than passed through — a `204` and any reply to `HEAD` stay exempt, net/http guaranteeing they carry no body; `AllowPlaintextSuccess` opts the whole transport out during a migration. See [wiki/jose.md](wiki/jose.md#bare-jwe-mode-visa-message-level-encryption) (ADR-107).

**JWS-of-JWE mode (Visa Token Service Issuer API).** `Mode: jose.SealModeJWSofJWE` inverts the nesting: the body is a compact JWS whose payload is the compact JWE, so the signature is the outer layer. The outer protected header is fixed by the mode (`typ: "JOSE"`, `cty: "JWE"`, `kid`, `alg`, and `iat` in epoch **seconds**), while `Policy.Typ` / `ProtectedHeaders` / `IATMillis` address the inner JWE. **Visa requires `PS256`, so set `SigAlg` explicitly — the package default is `RS256`.** See [wiki/jose.md](wiki/jose.md#jws-of-jwe-mode-visa-token-service-issuer-api) (ADR-111).

**Minimal JWS-of-JWE mode (kid-less inbound peers).** `Mode: jose.SealModeJWSofJWEMinimal` opens the same shape for an inbound peer that signs `RS512` with no `kid` on either token and no outer `cty`. It is open-only, and `AcceptMissingKid` makes the `kid` optional on both tokens. A detached signature (`header..signature`) is reattached with `jose.AttachDetachedJWS` before `Open`. See [wiki/jose.md](wiki/jose.md#minimal-jws-of-jwe-mode-kid-less-inbound-peers) (ADR-150).

Wire it by registering `keystore.NewModule()` **before** any module that declares JOSE-tagged routes — `app/module_registry.go` then auto-injects `KeyStore`, logger, tracer, and meter into the middleware. See [wiki/jose.md](wiki/jose.md#jose-middleware) for the complete failure-mode → `IAPIError` table and [llms.txt](llms.txt) for end-to-end examples.

---

## Multi-Tenant Implementation

Complete resource isolation with per-tenant database and messaging connections.

### Key Features

- **Tenant Resolution**: Header, subdomain, path-segment, or composite (first-match chain) resolvers — plus custom strategies — all validated
- **Resource Isolation**: Separate database/messaging connections per tenant
- **Context Propagation**: Tenant ID flows automatically through all operations
- **Declaration Replay**: Messaging infrastructure validated once, replayed per-tenant

### Quick Setup

```yaml
multitenant:
  enabled: true
  resolver:
    type: "header"
    header: "X-Tenant-ID"
  tenants:
    tenant1:
      database: { ... }
      messaging: { url: "..." }
```

Modules access tenant resources via `deps.DB(ctx)` and `deps.Messaging(ctx)`; the messaging client is what a `messaging.Publisher[T]` handle publishes through.

### Custom Integration

Implement `app.TenantStore` to integrate with AWS Secrets Manager, HashiCorp Vault, or custom backends.

See [MULTI_TENANT.md](MULTI_TENANT.md) for detailed architecture and the demo project's [AWS Secrets Manager tenant store](https://github.com/gaborage/go-bricks-demo-project/tree/main/internal/modules/shared/secrets) for an example that covers the database settings.

---

## Observability and Operations

- **OpenTelemetry first**: native traces, metrics, and dual-mode logs.
- **Structured logging** via Zerolog with OTLP export for action + trace streams.
- **Tracing** propagates W3C `traceparent` headers.
- **Metrics** capture HTTP/messaging/database timings plus custom application metrics via `deps.MeterProvider`.
- **Health endpoints**: `/health` (liveness) and `/ready` (readiness with DB/messaging/cache checks).
- **Graceful shutdown** coordinates servers, consumers, and background workers.

### Configuring OpenTelemetry (Traces + Dual-Mode Logs)

1. **Enable observability in configuration**

   ```yaml
   observability:
     enabled: true
     service:
       name: checkout-api
       version: 1.2.3
     environment: production   # top-level key — not under service.*
     trace:
       enabled: true
       endpoint: otel-collector:4317
       protocol: grpc        # http for OTLP/HTTP
       insecure: true        # disable TLS when talking to a collector inside the VPC
       export:
         timeout: 5s
     logs:
       enabled: true
       endpoint: otel-collector:4317
       protocol: grpc
       insecure: true
       slowrequestthreshold: 750ms   # requests slower than this become WARN result_code
       export:
         timeout: 5s
       batch:
         timeout: 3s
       max:
         queue:
           size: 2048
         batch:
           size: 512
   ```

   - All application logs default to `log.type="trace"` and only WARN+ severities are exported (≈95 % volume reduction).
   - Middleware writes synthesized request summaries with `log.type="action"` for every healthy request; they keep INFO-level retention.

2. **Initialize the OpenTelemetry provider and hook the logger**

   ```go
   import (
       "github.com/gaborage/go-bricks/config"
       "github.com/gaborage/go-bricks/logger"
       "github.com/gaborage/go-bricks/observability"
       "github.com/gaborage/go-bricks/server"
   )

   // The raw HTTP engine is no longer exposed; register middleware through a
   // server.RouteRegistrar (e.g. a module group from RegisterRoutes, or the
   // runner's RootGroup()). server.LoggerWithConfig now returns server.MiddlewareFunc.
   func wireLogging(cfg *config.Config, r server.RouteRegistrar) (observability.Provider, logger.Logger, error) {
       var obsCfg observability.Config
       if err := cfg.Unmarshal("observability", &obsCfg); err != nil {
           return nil, nil, err
       }
       obsProvider, err := observability.NewProvider(&obsCfg)
       if err != nil {
           return nil, nil, err
       }

       appLogger := logger.New(cfg.Log.Level, cfg.Log.Pretty).
           WithOTelProvider(obsProvider)

       r.Use(server.LoggerWithConfig(appLogger, server.LoggerConfig{
           HealthPath:           "/health",
           ReadyPath:            "/ready",
           SlowRequestThreshold: obsCfg.Logs.SlowRequestThreshold,
       }))

       return obsProvider, appLogger, nil
   }
   ```

   - The bridge automatically enriches Zerolog output with `trace_id`, `span_id`, and `log.type`.
   - `server.LoggerWithConfig` emits one action log (the access line) per non-probe request and registers the WARN/ERROR hook: a WARN or ERROR line logged through the request context raises that request's access line to its level, beside the trace-stream lines, and never replaces it. A `log.level` above `info` still drops the INFO access line of a healthy 2xx.

3. **Route the two log classes in your backend**

   - **Grafana Loki**: `logql` query `{log.type="action"}` for request summaries, `{log.type="trace", trace_id="abc"}` for correlated traces.
   - **Datadog**: create indexes `@log.type:action` (long retention) and `@log.type:trace` (short retention) to control costs.

4. **Local development tip**: set `observability.trace.endpoint=stdout` and `observability.logs.endpoint=stdout` to pretty-print spans and logs without running a collector.

---

## Examples

### Complete Working Examples

Explore the [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project) repository:

- `internal/modules/products` – typed HTTP handlers, repository, outbox and a scheduled job
- `internal/modules/legacy` – raw response mode for Strangler Fig migrations
- `internal/modules/analytics` – named databases
- `internal/modules/tokens` – JOSE-protected routes and the HTTP client
- `internal/modules/payments` – sealed AMQP events and the inbox
- `internal/modules/activity` – RabbitMQ streams
- `internal/modules/alerts` – WebSocket routes
- `internal/modules/webhooks` – RSA signing and verification with keystore keys
- `internal/modules/partnerportal` and `cmd/tenant-family-demo` – tenant-owned route families
- `internal/modules/shared/secrets` – tenant database settings from AWS Secrets Manager

Its [code tour](https://github.com/gaborage/go-bricks-demo-project/blob/main/wiki/CODE_TOUR.md) says where each capability lives.

### Quick Code Reference

See **[llms.txt](llms.txt)** for copy-paste-ready code snippets covering:

- Module system patterns
- HTTP handlers (POST, GET, PUT, DELETE) and raw response mode
- HTTP client with retries, interceptors, and W3C traces
- Database queries (SELECT, UPDATE, DELETE, JOINs, subqueries)
- Struct-based column extraction and named databases
- Messaging (AMQP declarations, publishers, consumers)
- Transactional outbox and job scheduler
- Configuration injection with struct tags
- Custom errors and middleware
- KeyStore for RSA key management
- Multi-tenant configuration
- Observability setup and custom metrics

---

## Contributing

Issues and pull requests are welcome!

**Getting Started:**

- **[CONTRIBUTING.md](CONTRIBUTING.md)** - Coding standards, tooling, and workflow
- **[CLAUDE.md](CLAUDE.md)** - Comprehensive development guide with architecture details, commands, and testing guidelines

**Quick Setup:**

```bash
go test ./...              # Run unit tests
make check                 # Pre-commit checks (fmt, lint, markdownlint, test, alloc guards, vuln scan, gosec, verify-mod)
make test-integration      # Integration tests (Docker required)
```

---

## License

MIT © [Contributors](LICENSE)

---

Built with ❤️ for the Go community.
