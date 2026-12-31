# Testing (Deep Dive)

This document covers the GoBricks testing conventions and the dedicated testing packages shipped with the framework. It walks through unit-test patterns for databases, caches, and the outbox, plus the testcontainers-based integration testing workflow. The naming conventions section comes first because it is mandatory and applies to every test file in the repository.

## Test Naming Conventions

<!-- markdownlint-disable-next-line MD036 -->
**MANDATORY: Use camelCase for ALL test function names**

```go
// ✅ CORRECT - camelCase naming
func TestUserServiceCreateUser(t *testing.T) { }
func TestCacheManagerGetOrCreateCache(t *testing.T) { }
func TestQueryBuilderWithComplexJoins(t *testing.T) { }

// ❌ WRONG - snake_case (NEVER use this)
func TestUserService_CreateUser(t *testing.T) { }
func Test_CacheManager_GetOrCreateCache(t *testing.T) { }
func TestQueryBuilder_with_complex_joins(t *testing.T) { }
```

**Table-Driven Test Naming:**

```go
// ✅ CORRECT
func TestFilterEq(t *testing.T) {
    tests := []struct {
        name     string  // Use snake_case for test case descriptions
        column   string
        value    any
        expected string
    }{
        {name: "simple_equality", column: "id", value: 1, expected: "id = :1"},
        {name: "string_value", column: "name", value: "Alice", expected: "name = :1"},
    }
}

// ❌ WRONG - function name uses underscores
func Test_Filter_Eq(t *testing.T) { }
```

**Rationale:**

- **Consistency:** GoBricks enforces camelCase across the entire codebase
- **Go Idioms:** Test function names are regular Go identifiers (prefer camelCase)
- **Tooling:** Some tools parse test names assuming camelCase convention
- **Legacy Code:** All existing tests use camelCase (>800 test functions)

**Exception:** Test case descriptions in table-driven tests use snake_case for readability (e.g., `name: "with_invalid_credentials"`)

## Secret-Shaped Fixtures

A test fixture that *looks* like a credential is flagged by org secret scanners, which costs a manual triage pass on every scan and raises the noise floor real findings have to clear. Never write a contiguous `-----BEGIN <type>-----` block, or a password-shaped literal beside a `password` key, as a source literal. Compose the value at runtime instead — `testconsts.PEMFixture(blockType)` and `testconsts.FakePassword(label)` in [testing/secretfixtures.go](../testing/secretfixtures.go) cover both cases, and `PEMFixture` is byte-identical to the literal it replaces, so parsing tests keep exercising real PEM structure.

`tools/migration` is a separate Go module pinned to a released `go-bricks`, so it keeps its own local copies rather than importing these — new helpers there must not reach across the module boundary until the version it pins ships them.

## Testing Strategy

- **Unit tests:** testify, `database/testing` (DB mocking), `cache/testing` (cache mocking), `outbox/testing` (outbox mocking), httptest (server), fake adapters (messaging)
- **Integration tests:** testcontainers, `-tags=integration` flag
- **Race detection:** All tests run with `-race` in CI
- **Coverage target:** 80% (SonarCloud)

## Config Testing

`config.LoadFromMap(map[string]any)` builds a `*config.Config` from the map alone — the framework defaults plus your dotted keys, no YAML file and no environment variable — so code that reads through the getters (`String`, `Strings`, `RequiredStrings`, …) or `InjectInto` can be unit-tested against a loaded tree:

```go
cfg, err := config.LoadFromMap(map[string]any{
    "custom.allowlist": "org/a, org/b", // the env-var spelling; []any{"org/a", "org/b"} is the YAML one
})
require.NoError(t, err)
assert.Equal(t, []string{"org/a", "org/b"}, cfg.Strings("custom.allowlist"))
```

The keys load through the same presence-recording merge as a YAML layer, so the delivered-empty rules see them. `LoadFromMap` does not run `config.Validate`: a module test supplies only its own keys, and the section checks would refuse that partial tree. Call `config.Validate(cfg)` to exercise them; `config.Load` is the door that validates.

## OTel Providers in Tests

A test that installs a provider globally (`otel.SetTracerProvider` / `otel.SetMeterProvider`)
must **restore the previous provider and never `Shutdown` the one it installed**. Each
`Set*Provider` call stores its argument as the current global, so while your provider is
installed it receives signals directly. What binds only once is OpenTelemetry's *default
delegating* provider: it latches onto the first provider installed in the binary and never
rebinds (`internal/global/state.go`, a `sync.Once`). So once a cleanup restores that default,
instruments obtained through it route into the first-installed provider — and if that one was
shut down, `otel.Meter(...)` / `otel.Tracer(...)` calls made afterwards silently record
nothing. The failure is invisible: no error, no panic, just empty assertions in whichever
test happens to run later (#1093).

```go
// restores the previous provider in t.Cleanup; no Shutdown, because the
// first-installed provider is otel's permanent delegate
mp := obtest.InstallTestMeterProvider(t)
```

`obtest.InstallTestTraceProvider(t)` is the tracer-side helper. It additionally installs a
`propagation.TraceContext{}` text-map propagator and restores the previous one in the same
cleanup, because a test that installs a tracer provider almost always wants the W3C propagator
too; the meter helper leaves the propagator alone.

No goroutine, socket, or file handle leaks: `obtest.NewTestMeterProvider` is a `ManualReader`
with no exporter, and `NewTestTraceProvider` exports in-memory through a synchronous processor.
What an un-shut-down in-memory span exporter *does* keep is its spans — bounded by the run and
reachable by nothing outside it. If that ever matters, call
`exporter.Reset()` in the cleanup; do not bring the `Shutdown` back.

**Install only inert providers globally.** The rule above is what makes a globally-installed
provider un-shut-down-able, so a batching or exporting provider — `sdktrace.WithBatcher`, a
`PeriodicReader`, anything with an OTLP exporter — must not be installed globally in a test at
all: pass it to the code under test directly instead, and shut it down normally. A provider you
never install globally is yours alone.

`observability/testing`'s `TestRestoredGlobalStillDeliversAfterCleanup` pins the delegation
property; `cache/internal/tracking/metrics_test.go` carries the same rule from #1091.

## Database Testing

GoBricks provides `database/testing` package for easy database mocking without sqlmock complexity (**73% less boilerplate**).

**Simple Query Test:**

```go
import dbtesting "github.com/gaborage/go-bricks/database/testing"

func TestProductServiceFindActive(t *testing.T) {
    // Setup (8 lines vs 30+ with sqlmock)
    db := dbtesting.NewTestDB(dbtypes.PostgreSQL)
    db.ExpectQuery("SELECT").
        WillReturnRows(
            dbtesting.NewRowSet("id", "name").
                AddRow(int64(1), "Widget").
                AddRow(int64(2), "Gadget"),
        )

    deps := &app.ModuleDeps{
        DB: func(ctx context.Context) (database.Interface, error) {
            return db, nil
        },
    }

    svc := NewProductService(deps)
    products, err := svc.FindActive(ctx)

    assert.NoError(t, err)
    assert.Len(t, products, 2)
    dbtesting.AssertQueryExecuted(t, db, "SELECT")
}
```

**Transaction Testing:**

```go
db := dbtesting.NewTestDB(dbtypes.PostgreSQL)
tx := db.ExpectTransaction().
    ExpectExec("INSERT INTO orders").WillReturnRowsAffected(1).
    ExpectExec("INSERT INTO items").WillReturnRowsAffected(3)

// Test code that uses transactions
svc.CreateWithItems(ctx, order, items)

dbtesting.AssertCommitted(t, tx)
```

`BeginTx` records the options it receives on the popped `*TestTx` (`tx.Options()`; nil for `Begin` and `BeginTx(nil)`), so `dbtesting.AssertTxOptions(t, tx, &sql.TxOptions{ReadOnly: true})` catches a read-write transaction begun where read-only was intended. `db.ExpectTransaction().WillFailBegin(err)` makes the `Begin`/`BeginTx` that pops it return `err`; the entry is consumed and never counts as started, so `AssertNoTransaction` stays green on code that handles the error.

**Multi-Tenant Testing:**

```go
tenants := dbtesting.NewTenantDBMap()
tenants.ForTenant("acme").ExpectQuery("SELECT").WillReturnRows(...)
tenants.ForTenant("globex").ExpectQuery("SELECT").WillReturnRows(...)

deps := &app.ModuleDeps{
    DB: tenants.AsGetDBFunc(),  // Resolves tenant from context
}

ctx := multitenant.SetTenant(context.Background(), "acme")
result, err := svc.Process(ctx)  // Uses acme's TestDB
```

**Dedicated Session Testing:**

```go
// Pinned by TestExpectSessionDocExample in database/testing/doc_example_test.go.
db := dbtesting.NewTestDB(dbtypes.PostgreSQL)
sess := db.ExpectSession()
sess.ExpectExec("pg_advisory_lock").WillReturnRowsAffected(1)
sess.ExpectExec("pg_advisory_unlock").WillReturnRowsAffected(1)
sess.ExpectTransaction().ExpectExec("UPDATE ledger").WillReturnRowsAffected(3)

// RelayLedger pins a session with db.Session(ctx), locks, runs the UPDATE in a
// transaction begun on that session, commits, unlocks, and closes the session.
svc.RelayLedger(ctx)

dbtesting.AssertSessionClosed(t, sess)
dbtesting.AssertAllExpectationsMet(t, db) // AssertSessionClosed alone misses an unused lock or transaction
```

**Key Features:**

- Fluent expectation API (ExpectQuery/ExpectExec)
- Multi-tenant support via TenantDBMap
- Transaction tracking (commit/rollback assertions)
- Vendor-agnostic RowSet builder
- Partial SQL matching by default (or strict with StrictSQLMatching())
- Dedicated-session fakes: `db.ExpectSession()` returns a `TestSession` carrying its OWN expectations (never the pool's), and `dbtesting.AssertSessionClosed(t, sess)` pins that the session was released
- Leftover check: `dbtesting.AssertAllExpectationsMet(t, db)` reports, in one failure, every query/exec expectation never matched (pool, begun transactions, opened sessions; a pattern shadowed by an earlier, broader one counts as unmet), every transaction still queued, and every session never opened

See [database/testing](../database/testing/) package and llms.txt's "Database Testing" section for full examples.

## Cache Testing

GoBricks provides `cache/testing` package for easy cache mocking without Redis dependencies (**similar to database/testing pattern**).

**Simple Cache Test:**

```go
import cachetest "github.com/gaborage/go-bricks/cache/testing"

func TestUserServiceCaching(t *testing.T) {
    mockCache := cachetest.NewMockCache()

    deps := &app.ModuleDeps{
        Cache: func(ctx context.Context) (cache.Cache, error) {
            return mockCache, nil
        },
    }

    svc := NewUserService(deps)
    user, err := svc.GetUser(ctx, 123)

    assert.NoError(t, err)
    cachetest.AssertCacheHit(t, mockCache, "user:123")
}
```

**Configurable Failures:**

```go
mockCache := cachetest.NewMockCache().
    WithGetFailure(cache.ErrClosed)

// Service should gracefully degrade
user, err := svc.GetUser(ctx, 123)  // Falls back to database
assert.NoError(t, err)

// Verify cache operation was attempted — operation names are the cachetest.Op* constants;
// an unknown name fails the test instead of reading as zero calls
cachetest.AssertOperationCount(t, mockCache, cachetest.OpGet, 1)
```

**Multi-Tenant Testing:**

```go
tenantCaches := map[string]*cachetest.MockCache{
    "acme":   cachetest.NewMockCache(),
    "globex": cachetest.NewMockCache(),
}

deps := &app.ModuleDeps{
    Cache: func(ctx context.Context) (cache.Cache, error) {
        tenantID, _ := multitenant.GetTenant(ctx)
        return tenantCaches[tenantID], nil
    },
}

acmeCtx := multitenant.SetTenant(context.Background(), "acme")
result, err := svc.Process(acmeCtx)  // Uses acme's MockCache
```

**Key Features:**

- Fluent configuration API (`WithGetFailure`, `WithDelay`, `WithCloseCallback`)
- Operation tracking (Get/Set/Delete/GetOrSet/CompareAndSet/CompareAndDelete counts)
- 16 assertion helpers (`AssertCacheHit`, `AssertOperationCount`, `AssertValue`)
- TTL expiration testing (real time-based expiration)
- Multi-tenant isolation support

See [cache/testing](../cache/testing/) package for full API documentation and the Cache Testing Utilities section in [llms.txt](../llms.txt) for comprehensive examples.

## Outbox Testing

GoBricks provides `outbox/testing` package for mocking outbox operations in unit tests.

**Simple Test:**

```go
import (
    dbtesting "github.com/gaborage/go-bricks/database/testing"
    dbtypes "github.com/gaborage/go-bricks/database/types"
    outboxtest "github.com/gaborage/go-bricks/outbox/testing"
)

func TestOrderServiceCreateOrder(t *testing.T) {
    db := dbtesting.NewTestDB(dbtypes.PostgreSQL)
    tx := db.ExpectTransaction().
        ExpectExec("INSERT INTO orders").WillReturnRowsAffected(1)

    mockOutbox := outboxtest.NewMockOutbox()

    getDB := func(ctx context.Context) (database.Interface, error) { return db, nil }
    svc := NewOrderService(getDB, mockOutbox)
    err := svc.CreateOrder(ctx, order)

    assert.NoError(t, err)
    dbtesting.AssertCommitted(t, tx)
    outboxtest.AssertEventPublished(t, mockOutbox, "order.created")
}
```

**Configurable Failures:**

```go
mockOutbox := outboxtest.NewMockOutbox().
    WithError(fmt.Errorf("outbox unavailable"))

// Service should handle outbox failure (transaction rolls back)
err := svc.CreateOrder(ctx, order)
assert.Error(t, err)
```

**Key Features:**

- Fluent configuration API (`WithError`)
- Event tracking (type, aggregate ID, payload, exchange)
- Assertion helpers (`AssertEventPublished`, `AssertEventCount`, `AssertEventWithAggregate`, `AssertNoEvents`)
- Thread-safe for concurrent test scenarios

See [outbox/testing](../outbox/testing/) package for full API documentation.

## Messaging Publish Testing

Since ADR-096 no exported client carries a byte publish method, so a module's publishes are
observed at the typed handle, not at the client. Store the handle behind
`messaging.EventPublisher[T]` and inject `messaging/testing.CapturePublisher[T]`:

```go
type OrderService struct {
    orders messaging.EventPublisher[OrderCreated] // *messaging.Publisher[OrderCreated] in production
}

capture := messagingtesting.NewCapturePublisher[OrderCreated]()
svc := &OrderService{orders: capture}

require.NoError(t, svc.Create(ctx, order))

evt, ok := capture.Last()
require.True(t, ok)
assert.Equal(t, order.ID, evt.OrderID) // the typed value, never a byte frame to re-decode
```

`Fail(err)` makes later publishes return `err` while still recording the attempt; `Events()`
returns every recorded value oldest-first. A `testing/mocks.MockAMQPClient` handed to a real
`Publisher[T]` fails with `messaging.ErrPublishDoorUnavailable` — it is a client double for
declarations and consumption, not a publish sink.

A module that persists sealed bytes stores the handle behind `messaging.SealedEventPublisher[T]`
and injects `messaging/testing.CaptureSealedPublisher[T]`, which never seals: `Seal` records the
event and returns placeholder `sealed-<n>`/`jti-<n>`, `Sealed()` returns the recorded events and
`Published()` the sealed bytes handed to `PublishSealed`; `FailSeal(err)`/`FailPublish(err)` make
the later calls fail.

## Fake Time with testing/synctest

`messaging`'s reconnect tests (#2139) are the repo's first adopter of `testing/synctest`
(`synctest.Test`, `synctest.Wait`). Inside a bubble, `time.Now`, `time.Sleep`, `time.After` and
timers read a fake clock that advances only when every goroutine in the bubble is durably blocked,
so a 60s backoff costs no wall time and the code under test needs no clock seam.

- **What blocks durably:** channel operations and selects on channels made inside the bubble,
  `time.Sleep`, and `synctest.Wait`. A mutex, real I/O, or a channel made outside the bubble does
  not, so fake time never advances past it: build the client and every channel it selects on
  inside the bubble. A `net.Pipe` created inside the bubble does block durably.
- **Every goroutine exits before the bubble ends**, or `synctest.Test` fails with "blocked
  goroutines remain": stop the component and wait for its goroutines inside the bubble, and give a
  delayed sender a non-blocking send. A goroutine still asleep is fine, since fake time advances to
  wake it.
- A loop that never blocks never advances fake time either, so a test of an unpaced loop must
  bound itself (count calls in the stub and stop the component) to fail instead of hanging.

## SQL Goldens

A store port is judged by the SQL it emits, not by the unit tests that pin substrings of it: `database/testing.SQLGolden` renders everything a `TestDB` and its transactions recorded — each statement verbatim, then every bound argument with its type — and `dbtesting.AssertGolden(t, path, got, *update)` pins that text under `testdata/sql/`. Capture the goldens BEFORE the port in the port PR's first commit, diff them after, and name every deliberate text change in the commit body. `SQLGolden{FixedClock: fixedAt}` prints the fixture time verbatim and any other clock value (a store's own `time.Now()`) as `<time>`, so a wrong binding fails while a wall clock does not. See `outbox/store_sql_test.go` and `inbox/store_test.go`.

## Server / HandlerContext Testing

Unit-test a `Handler` or `MiddlewareFunc` without standing up a router by building a
`HandlerContext` directly with `server.NewHandlerContextForTest`, passing `TestContextSeeder`
values (e.g. `server.WithRouteTemplate`) only when routing state is needed. `TestContextSeeder` is
sealed ([ADR-165](adr_165_test_context_seeder_opaque.md)): only package `server` builds one, so
pass configuration through the `cfg` argument rather than writing your own seeder. The synthetic context is
never routed, so routing-derived state is empty by default — seed only what the code under
test reads:

| State | How to seed | Read back via |
| --- | --- | --- |
| Route template (`RouteTemplate()`) | `server.WithRouteTemplate("/api/orders/:id")` construction option | `ctx.RouteTemplate()` |
| Path params (`Param`, `param:"…"` binding) | `ctx.SetPathParams([]server.PathParam{…})` | `ctx.Param("id")` / `PathParams()` |
| Query params | already read from the request URL | `ctx.Query("limit")` |
| Request headers | already read from the request | `ctx.RequestHeader("X-…")` |

The two routing seams are deliberately different shapes: `RouteTemplate` is set once by the
router and has no runtime mutation path, so it is seeded by a **test-only construction
option** (it cannot corrupt a live routed context); path params have a legitimate runtime
setter (`SetPathParams`), reused as-is in tests.

Seed the context, then **drive the middleware/handler under test** and assert on its
observable effect — don't just assert on the seeded context:

```go
// Production middleware under test: record the matched route template.
func RouteTemplateRecorder(sink *string) server.MiddlewareFunc {
    return func(c server.HandlerContext, next func() error) error {
        *sink = c.RouteTemplate()
        return next()
    }
}

func TestRouteTemplateRecorder(t *testing.T) {
    req := httptest.NewRequest(http.MethodGet, "/api/orders/42", http.NoBody)
    c := server.NewHandlerContextForTest(httptest.NewRecorder(), req, cfg,
        server.WithRouteTemplate("/api/orders/:id"),
    )

    var recorded string
    err := RouteTemplateRecorder(&recorded)(c, func() error { return nil }) // exercise the middleware

    require.NoError(t, err)
    assert.Equal(t, "/api/orders/:id", recorded) // asserts the middleware's behavior, not the seed
}
```

For end-to-end fidelity (real router populating template *and* params), register the route on
a `server.Server` and drive it with `httptest` / `ServeHTTP` instead.

### Booting a real server on port 0

To exercise a real listener (TLS, server timeouts, a plain `net/http` client), hand
`server.New` a config whose `Server.Port` is 0, wait on `ReadyCh()`, then dial `BoundAddr()`.
The OS picks the port, so there is no bind-then-release race. Build that config by hand or with
`config.LoadFromMap`: `config.Load` and the app constructors validate it and refuse port 0.

```go
cfg.Server.Port = 0
srv := server.New(cfg, log)
errCh := make(chan error, 1)
go func() { errCh <- srv.Start() }()

select {
case <-srv.ReadyCh():
case err := <-errCh:
    t.Fatalf("server failed to start: %v", err)
case <-time.After(2 * time.Second):
    t.Fatal("server not ready")
}
base := "http://" + srv.BoundAddr().String()
// ... drive requests against base ...
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
require.NoError(t, srv.Shutdown(ctx))
```

Both methods live on `*server.Server`, not on `app.ServerRunner`; code holding a `ServerRunner`
type-asserts to `interface{ ReadyCh() <-chan struct{}; BoundAddr() net.Addr }`.

`server.probes.port: 0` means the probe listener is disabled, so it has no OS-picked port. A
test that wants one sets `cfg.Server.Probes.Port` to a real free port — listen on
`127.0.0.1:0`, read the port, close the listener, and accept that another process may take it
first (framework tests use `internal/testutil.ReserveFreePort`, which consumers cannot import)
— and `cfg.Server.Probes.Host` to `127.0.0.1`, since unset it takes `Server.Host`. After
`ReadyCh()` closes, dial `ProbeBoundAddr()`, which also lives only on `*server.Server`, with a
client whose Transport sets `DisableKeepAlives: true`, as the framework's own probe tests do: a
keep-alive client can leave a never-used connection that holds the probe listener's 1s stop
budget open and logs its overrun WARN. The port collision rule stays quiet because
`Server.Port` 0 never equals the probe port.

## Integration Testing with Testcontainers

**Prerequisites:** Docker Desktop or Docker Engine running

**Run Integration Tests:**

```bash
make test-integration           # All integration tests
make test-coverage-integration  # With coverage
```

**Build Tag Isolation:** Integration tests use `//go:build integration` - testcontainers dependencies only compiled with `-tags=integration`

**Writing Integration Tests:**

```go
//go:build integration

func TestFeature(t *testing.T) {
    conn, ctx := setupTestSchema(t)   // Per-test schema on shared container (Oracle, ADR-020)

    _, err := conn.Exec(ctx, "CREATE TABLE widgets (id NUMBER PRIMARY KEY, name VARCHAR2(100))")
    require.NoError(t, err)
    // ... test against the real database
}
```

### Reaper lifetime across packages

Every integration binary in one `go test` invocation shares a single Ryuk reaper: CI pins `TESTCONTAINERS_SESSION_ID` to the run id (PR #943) in each leg of `framework-integration-test`, and locally testcontainers derives the same id from the parent `go test` process.

Ryuk exits 10s after its last client disconnects; `go test` starts packages in command-line order (CI's `rest` leg lists them in import-path order, a named leg in its `INTEGRATION_LEG_<name>` order; the `integration-leg` Makefile target owns the split), up to `-p` at a time, and the `internal/*`, `jose`, `keystore` and `logger` packages queued between the `database` group and `messaging` fill the slots for about that long — so `messaging` can look up a reaper that is already exiting.

testcontainers-go v0.44.0 then hangs until the 60s deadline (`wait for reaper <id>: context deadline exceeded`), or gets a handshake EOF and loses its freshly created container to Ryuk's exit prune (`Reaper handshake failed: read ack: EOF`, then `RWLayer of container <id> is unexpectedly nil`).

`RYUK_RECONNECTION_TIMEOUT=2m` (the `framework-integration-test` env in `.github/workflows/ci-v2.yml`, and an exported variable in the `Makefile`) keeps the reaper alive across inter-package gaps of up to two minutes (the observed gap is ~10s); it only takes effect in the process that *creates* the reaper, so it must be set before the first integration binary starts, never from inside a package.

Separately from the reaper, each helper's configured `StartupTimeout` now binds the wait itself at every level — both the composite's deadline and each leaf strategy's own timeout (Oracle 120s; PostgreSQL, Redis and RabbitMQ 60s). Previously the composites were bounded with `MultiStrategy.WithStartupTimeout`, which sets the composite deadline but leaves every leaf unbound, so each leaf fell back to testcontainers' 60s default — and for the three module-based helpers that composite was itself wrapped by `WithWaitStrategy`'s hardcoded 60s deadline. `testing/containers/wait.go` holds the mechanism and the vendor behaviour it works around.

### Redis over TLS

TLS is a property of the Redis container, not a second starter: set `RedisContainerConfig.TLS` to a `containers.RedisTLSMaterial{CA, Cert, Key}` and every existing starter (`StartRedisContainer`, `StartRedisContainerForTestMain`, `MustStartRedisContainer`) boots the same image with the plaintext listener disabled and TLS bound to 6379, so `Host()`/`Port()` address the TLS listener unchanged and only the client config differs. A nil `TLS` (the default) stays plaintext. Client certificates are not required, which keeps a negative test failing on server verification rather than on a missing client cert. Mint the material with `gbtesting.CAAndServerCertPEM(t, hosts...)` (`testing/certfixtures.go`), or `NewCAAndServerCertPEM(hosts...)` where there is no `testing.TB` — a `TestMain` starter, say; either returns a throwaway CA plus a leaf signed by it, SANs split into DNS names and IP addresses, defaulting to `gbtesting.DefaultCertHosts()` (`localhost`, `127.0.0.1`, `::1`). The container's `Host()` is only known after start, so a test mints for those up front and skips if Docker hands back something else. `cache/redis/client_tls_integration_test.go` is the worked example.

### Redis behind ACLs

Credentials are a property of the Redis container too: set `RedisContainerConfig.ACL` to a `containers.RedisACL{Admin, App, AdditionalUsers}` — `containers.RedisACLUser{Username, Password, Rules}` values — and every starter boots the same image with the implicit `default` user **disabled** and those identities installed as `--user` boot arguments. `AdditionalUsers` installs further named identities alongside `App`, each with its own `Rules`, which is how one container serves a second credential whose grants differ. Every username must be non-empty, distinct from the others, and not `default`; the starter refuses the set otherwise, because a directive Redis rejects at boot is echoed verbatim into a container log testcontainers dumps to the test output. The password in that directive is installed as a SHA-256 rule (`#<digest>`), never the clear text — the server hashes what a client AUTHs with and compares, so `Config.Password` stays the clear-text value, which is also what the fixture's own `redis-cli` execs pass as `--pass`. Only throwaway passwords belong in these fields for that reason. A nil `ACL` (the default) leaves the stock open server, so no existing caller changes. It composes with `Cluster` and `TLS` the same way those two compose with each other — each arm contributes its own flags to one accumulated command line — and the fixture's own cluster bootstrap and `CLUSTER INFO` readiness execs then run as `Admin` (unauthenticated they would be refused, and the only symptom would be a readiness timeout). One builder renders those execs, so a container that is cluster AND TLS AND ACL gets the CA-pinned transport flags and the admin credential on the same `redis-cli` invocation.

Disabling `default` is the point rather than a detail: left enabled it is `nopass ~* +@all`, so an unauthenticated client works and an authentication test passes whether or not the credential ever reached the wire. `Admin` exists for the fixture's chores (`+@all`); `App` is the credential under test, and the rules it names are whatever the test's own subject needs. Those rules are emitted *before* the generated `resetpass on #<digest>`: Redis applies rules left to right, so a flag-like rule that would disable authentication — `nopass`, `off`, `reset` — is overridden by the `on` that follows it (`reset` also drops the grants before it, which nothing restores, so that identity authenticates and then fails loudly with `NOPERM`), while a caller's own password rule (`>pw`, `#hash`) is not overridden at all but *appended* to the identity's password list, which is what the `resetpass` clears. Either way an identity this fixture installs accepts exactly the password it was declared with, and nothing else. A user naming no `Rules` gets the fixture's narrow default — `+ping +info +get +set +del +eval +cluster|shards +cluster|slots` over `~*` — so the lazy path is a narrow user rather than an invented one; it holds neither `CONFIG` nor `FLUSHDB`, so an ACL-gated test isolates by deleting the keys it uses instead of flushing. `cache/redis/client_acl_integration_test.go` is the worked example. Why each grant is there is measured in [cache.md](cache.md)'s "Narrowing the command set" bullet and enforced by the `cache/redis` ACL integration tests.

Recognising a recurrence: grep the job log for `wait for reaper` or `Reaper handshake failed: read ack: EOF`. Either string points at the reaper rather than at the container image; confirm the race by checking that the failing package started roughly `RYUK_RECONNECTION_TIMEOUT` after the previous container-using package exited, and that the reaper container's env carries the 2m value. `RWLayer of container <id> is unexpectedly nil` on its own is the daemon reporting a container removed mid-create by anything; it is this race only when the same package's log shows the handshake EOF just before it.

### Redis cluster mode, and cluster over TLS

`RedisContainerConfig.Cluster` starts the node with `--cluster-enabled yes` and gives it all 16384 slots, so one server answers for the whole keyspace and a cluster-protocol client has a single endpoint to talk to — the client-side shape an ElastiCache Serverless deployment requires. It is NOT that service's topology: a real Serverless endpoint is sharded across multiple nodes and issues `MOVED` redirects to route a client between them ([ADR-117](adr_117_cache_key_namespace_and_cluster_mode.md)), and this fixture reproduces neither. The fixture then announces the mapped host address, because the slot map carries each node's OWN address and a container-side one is unreachable from the test.

`Cluster` and `TLS` compose: each contributes flags to one accumulated command line rather than owning the command. The cluster arm always adds `--tls-cluster yes`, because Redis 8.12 refuses to boot a cluster node whose bus is unauthenticated unless `cluster-bus-port-protected-mode no` is set, and every image older than 8.2 refuses that directive at boot (unknown on 7.x, an unresolved module configuration on 8.0); with `TLS` nil the fixture mints a throwaway certificate for the bus alone, and the client listener stays plaintext. Under TLS the bootstrap dials the node's own TLS listener with `--tls --cacert <ca> --sni <name>`: the CA pins the chain, and `--sni` carries a name from the leaf, which `redis-cli` 8.12 verifies the leaf against instead of the dialed `127.0.0.1`, so the leaf need not cover `127.0.0.1`. The name is the leaf's first DNS SAN without a wildcard that is not an IP literal (8.12 checks an IP-shaped name against IP SANs only, so `DNS:127.0.0.1` does not match), else its first IP SAN (8.12 verifies an IPv4 or IPv6 literal given that way), else `node.<rest>` for its first `*.<rest>` SAN whose `<rest>` holds a dot, a host name that wildcard covers (8.12 does not let `*.test` cover `node.test`). A leaf offering none of those (CN-only, or only `*.test`) gets `--tls --cacert <ca>` with no `--sni`: `redis-cli` builds before 8.12 verify the chain only, so it bootstraps there, while 8.12 checks the leaf against `127.0.0.1` and the bootstrap fails with its identity-mismatch error, which the fixture follows with a note naming `TLS.Cert`'s SANs. Only a `TLS.Cert` with no parseable certificate is refused before any container starts. The fixture runs `redis-cli` only on a cluster node; the builder would still give a standalone `TLS` node the same CA-pinned transport flags, and an exec added there later would need a name the leaf covers on 8.12. No verification-skipping flag is used or needed.

Two behaviors to know before extending this fixture:

- **Both announce keys carry the mapped port.** A node holds its plaintext port and its TLS port as two separate settings (`cluster-announce-port` and `cluster-announce-tls-port`), and the command decides which one a client dials. `CLUSTER SHARDS`, which go-redis v9.24.0 asks first, returns both (`port` and `tls-port`) and the client picks: `tls-port` when it has a TLS config, else `port`. `CLUSTER SLOTS`, its fallback, carries one port, the one for the listener the caller came in on (both measured on Redis 7.0, 7.2 and 8.12 with the bus over TLS, as the fixture runs it). So the bootstrap sets both `cluster-announce-port` and `cluster-announce-tls-port` to the mapped port, in the one `CONFIG SET` that also carries `cluster-announce-ip`. Measured here through `CLUSTER SLOTS` (go-redis v9.23.0): with `cluster-announce-port` alone, a TLS caller was still handed the container-side `6379` and its redirect was unreachable, and on Redis 7.0 so was a plaintext caller once the bus ran over TLS.
- **`redis-cli` exits 0 on an error REPLY** by default in this image — a rejected `CONFIG SET` and an unknown command alike — which is why every in-container invocation is built with `-e`, the flag that turns an error reply into a non-zero exit. It is replies from a connected server that `-e` is about; a connection that never lands already exits non-zero without it. Without `-e` a refused bootstrap command passes silently and resurfaces much later as an opaque cluster-readiness timeout naming nothing; with it the exit status is the whole verdict, for the readiness `wait.ForExec` as much as for the bootstrap, since that strategy already requires exit 0.

`cache/redis/client_cluster_integration_test.go` is the plaintext worked example and `client_cluster_tls_integration_test.go` the TLS one. The latter's certificate covers `localhost` and nothing else ON PURPOSE: the slot map advertises the announced IPv4, and a certificate covering both names would be accepted whether or not go-redis reuses the seed's pinned SNI for every node it discovers, which is the property the test exists to prove. Two guards hold the halves of that premise — `requireLeafCoversOnlyPinnedName` that the certificate excludes the advertised address (exact `DNSNames`, no IP SANs), and `requireDialedNodesAvoidPinnedName` that every node address the client dials is one the certificate excludes. A third, `requireDialedNodesAvoidSeedAddress`, holds a premise those two do not touch: that those dialed addresses also differ from the SEED address the client was handed. go-redis keys node clients by address string, so where the two collapse onto one string it reuses the seed connection and there is no discovered-node dial to verify — the SNI question above stays answerable, but nothing exercises it on a second node.

One node owning every slot is not a sharded topology: MOVED redirects, per-shard version skew and partial-shard outages stay uncovered. MOVED is the one worth naming, because it is not merely absent from the fixture — the real target actively produces it. [ADR-117](adr_117_cache_key_namespace_and_cluster_mode.md) records both halves: ElastiCache Serverless shards (a hash tag would pin every key of a deployment to one slot and defeat that sharding), and a standalone client dialling its configuration endpoint fails on the first `MOVED`. A one-container fixture can stage neither. The TLS bus is in the same bucket — a single node never dials a peer over it, so it is what lets the node boot and is otherwise unexercised by this suite; `redisOptions` records what it changes.

### PostgreSQL server settings and a tmpfs data directory

Two typed fields on `containers.PostgreSQLContainerConfig` tune the server without reaching for testcontainers types:

- `Settings map[string]string` passes each entry as a `-c key=value` server argument, in sorted key order, after the module's own `-c fsync=off`. A key that is empty or holds whitespace or `=` fails the start with an error naming the key, before any container is created. Values go through unchanged. The fixture waits for the server's ready line on the container log and connects on the default port, so a setting that moves or silences the server log (`logging_collector`, `log_destination`, `log_min_messages`) or changes the listen address or port makes the start time out.
- `DataTmpfs string` takes a size such as `512m`, mounts a tmpfs of that size at `/var/lib/postgresql`, and moves the data directory (`PGDATA`) to `/var/lib/postgresql/tmpfs` on it. The move is what makes it work on every tag: before PostgreSQL 18 the image declares `/var/lib/postgresql/data` as its own volume, which would mask a tmpfs at the parent and leave the data on disk.

Zero values (a nil map, an empty string) leave the container, `PGDATA` included, exactly as before. The config type stays in the default build; only the integration-tagged fixture turns these fields into container options.

```go
cfg := containers.DefaultPostgreSQLConfig()
cfg.Settings = map[string]string{"max_connections": "300", "log_statement": "all"}
cfg.DataTmpfs = "512m"
pg := containers.MustStartPostgreSQLContainer(ctx, t, cfg).WithCleanup(t)
```

**Post-start setup** (roles, schemas, migrations) is not a config field. Wrap the start function you hand `containers.NewShared`: start the container, run the setup over its connection string, and terminate it if the setup fails. The framework's own suites compose the shared container the same way. The reasons a hook field was turned down are in `.out-of-scope/postgres-container-hook-and-external-dsn.md`.

```go
var pkgPG = containers.NewShared("PostgreSQL", 3*time.Minute,
    func(ctx context.Context) (*containers.PostgreSQLContainer, bool, error) {
        pg, dockerAvailable, err := containers.StartPostgreSQLContainerForTestMain(ctx, nil)
        if err != nil || !dockerAvailable {
            return pg, dockerAvailable, err
        }
        if err := setUpRolesAndSchema(ctx, pg.ConnectionString()); err != nil {
            cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
            defer cancel()
            _ = pg.Terminate(cleanupCtx)
            return nil, true, err
        }
        return pg, true, nil
    })
```

### Oracle: shared container + per-test schema (ADR-020)

The `database/oracle` integration suite provisions exactly one Oracle container per test-binary execution (via package-level `TestMain`) and isolates each test in its own randomly-named schema. This avoids the ~18.5s per-test cold-start that previously pushed the package against the 10-minute Go test timeout.

**Test-isolation contract** — every Oracle integration test:

- **MUST** acquire its schema via `setupTestSchema(t)` (which delegates to `(*containers.OracleContainer).NewSchema(t)`).
- **MUST NOT** create globally-named objects. No `CREATE PUBLIC SYNONYM`, no `CREATE TYPE` outside the test's own schema — fully qualify with the per-test schema name (`CREATE TYPE <schema>.PRODUCT_TYPE`) so `DROP USER ... CASCADE` reclaims them on cleanup.
- **MUST NOT** rely on dropping its own tables/sequences/UDTs by name. `DROP USER ... CASCADE` is the cleanup primitive; tests that try to `DROP TABLE` explicitly will see no-op or already-dropped errors.
- **MAY** opt into `t.Parallel()` as a separate follow-up (not yet done).

Tests that need a *different* `DatabaseConfig` (pool sizing, keep-alive, timezone, connection-string format variants) call `packageOracleContainer().NewSchema(t)` directly and build their own `cfg` from the returned `*containers.OracleSchema` credentials — still on the shared container, just with custom wiring.

**CI/CD:** Integration tests run only on Ubuntu (Docker requirement), unit tests on all platforms

## Mutation Gate

`make mutate` runs mutation testing on the diff only: it computes changed line
ranges vs `git merge-base HEAD origin/main`, runs gremlins per changed package,
and applies this policy to mutants that land on changed lines:

| Status | Verdict | Rationale |
| --- | --- | --- |
| `LIVED` | **fail** (exit 1) | A mutant on a line you wrote survived your tests |
| `ERRORED` | **fail** (exit 1) | The engine could not run the mutant's tests to a verdict; its stderr names the cause |
| `NOT COVERED` | warn | Coverage is SonarCloud's gate; no double-gating |
| `TIMED OUT`, `RUN TIMED OUT` | warn | Indeterminate — see the timeout ceiling below |
| `KILLED` | pass | |
| `SKIPPED` | **fail** (exit 2) | A `//nomutant` directive suppresses it, the engine was interrupted, or its diff disagrees with the gate's (a `diff.external` in git config does this) |

Additionally, a package for which the engine returns **errored mutants and not
one `KILLED` or `LIVED`** fails the gate outright: nothing was tested. A package
in which **no mutant on the changed lines was decided and one timed out** only
warns — under the narrowed run that is often a single indeterminate mutant — and
so does one in
which **no mutant on the changed lines compiled** (every one `NOT VIABLE`). In
both, nothing was decided, so the package is never cached and the run never
ends on the clean-sweep line. That line, `all mutants on changed lines killed`,
claims kills only when this run saw at least one (cached and skipped packages
were clean when stored), and gains `, <N> not covered` when `NOT COVERED`
mutants were found. A run whose judged mutants were all
`NOT COVERED` closes on `no mutant on a changed line was run, <N> not covered`,
and one that judged no mutant at all (cache hits, skipped packages, or parents
whose runs only executed their subpackages' mutants) on
`no mutant on a changed line was judged in this run`.

From gremlins v0.8.0 the engine exits non-zero when no mutant reached a verdict.
The gate recognizes that case from the report itself, not the exit status
(which `go run` would flatten), and judges the report rather than aborting.

Each package gets one engine run with `--diff <merge-base>`: gremlins tests only
the mutants on lines its own `git diff --merge-base` reports changed and writes
every other one as `SKIPPED`, so a one-line edit in `./database` runs a handful
of mutants instead of 616. The gate still judges only the lines of its own
`merge-base..HEAD` diff (`changedMutants`) and ignores anything else the engine
decided, including when it classes a package as all-timed-out or no-viable.
gremlins prints `Warning: --diff without --fail-on …` on every narrowed run;
the wrapper judges timeouts and `ERRORED` itself, so the warning does not
apply. The engine also mutates a package's subpackages, but the gate judges a
changed file only in its own directory's package run, so no mutant is judged
twice. When no mutant lands on a package's own changed lines it **passes** —
an intended pass-without-judging, not a vacuous one — and is cached as a clean
pass. If no mutant ran for its subpackages (under `--diff` the engine already
marks the package's own mutants off its changed lines `SKIPPED`), it is
skipped at the cost of one coverage pass, with no cooldown; if mutants ran for
its subpackages, it logs
`<pkg> has no mutants on its own changed lines (<N> ran for its subpackages)`
and costs the cooldown like any other run.

Both diffs must read the same hunks, so `mutatediff` runs its own git calls and
the engine with `GIT_EXTERNAL_DIFF`, `GIT_DIFF_OPTS`, `GIT_CONFIG_PARAMETERS`
and the pathspec modes `GIT_LITERAL_PATHSPECS`, `GIT_NOGLOB_PATHSPECS`,
`GIT_GLOB_PATHSPECS` and `GIT_ICASE_PATHSPECS` (under which the gate's `*.go`
pathspec would match nothing, only root-level files — in glob mode `*` does
not cross `/` — or more than Go files) removed, and with `color.diff`, `color.ui`, `diff.noprefix`,
`diff.mnemonicPrefix`, `diff.renames` and `core.quotePath` forced off,
`diff.interHunkContext` forced to 0 and `diff.srcPrefix`/`diff.dstPrefix`
forced to `a/`/`b/` through `GIT_CONFIG_COUNT` overrides numbered after any the
caller set. Removing `GIT_CONFIG_PARAMETERS` also means settings given as
`git -c … <command>` around `make mutate` (`safe.directory`, say) reach neither
the gate's git calls nor the engine and its test children. A `GIT_CONFIG_COUNT` that is set but not
plain digits stops the run, since git and the wrapper could number it
differently. Its own diff also passes `--no-ext-diff`, `--no-renames`,
`--inter-hunk-context=0` and the two prefixes, and reads each hunk's body by
the counts in its header; a header with any other prefix, or a file name git
still quotes (one holding a tab, quote, backslash or newline), stops the run. With renames
off, a moved file counts as wholly changed on both sides. A `diff.external` in
git config cannot be overridden this way (git runs an empty value as a
command), so the `SKIPPED` rule is the backstop. `make mutate-baseline` never
passes `--diff`: the nightly baseline mutates whole packages.

Knobs (all `?=`, so the environment overrides):

| Variable | Default | Effect |
| --- | --- | --- |
| `MUTATE_CPU` | 6 | Core budget for `make mutate`: it bounds test execution exactly, while build phases can overshoot it because compile processes nest one level. A per-worker share and an effective worker count are derived from it together, so `workers x share` never exceeds it — a budget below `MUTATE_WORKERS` shrinks the worker count rather than handing each worker a core. The share is pinned as `GOMAXPROCS`/`GOFLAGS -p` on every child. Negative values are rejected; `0` opts out. |
| `MUTATE_WORKERS` | 2 | Concurrent gremlins workers for `make mutate`. **Not** a core count — each worker is a full `go test`, whose own parallelism `MUTATE_CPU` is what bounds. From v0.8.0 the engine drops to one worker for a package whose unmutated test runs write into the module tree (it logs `the tests wrote into the module (…): running one mutant at a time`), so such a package runs slower than the banner's worker count suggests. |
| `MUTATE_COOLDOWN` | 30s | Pause after each mutated package so the machine sheds heat. Any `time.ParseDuration` string; `0` disables. Skipped after a skipped package and after the last one. |
| `MUTATE_BASELINE_WORKERS` | 2 | Same as `MUTATE_WORKERS`, for the nightly baseline; also bounds peak memory. Unbudgeted — CI runs at full speed. |
| `MUTATE_BASELINE_PRUNE` | `$(GITHUB_ACTIONS)` | After each package's gremlins run in the nightly baseline, deletes the `GOCACHE` files that run added. A one-time warm-up before the loop builds the engine and the repo's test dependency closure (`go test -count=1 -run '^$' ./...`), so those objects predate every snapshot and survive the prune; only what each engine run adds is removed. A failed warm-up only WARNs, and each package then rebuilds its dependencies cold. On in GitHub Actions, off elsewhere: a shared `GOCACHE` also receives concurrent builds' files, which the prune would delete. Only `1`, `true`, `yes` or `on` enable it; any other value, including `false` and `0`, disables it. A failed or empty snapshot skips that package's prune with a WARN. |
| `MUTATE_BASELINE_ONLY`, `MUTATE_BASELINE_SKIP` | *(empty)* | Limit `make mutate-baseline` to, or leave out, the packages whose directory matches the extended regular expression in full, such as `app\|config`. A package under a named one is not matched unless the pattern covers it. |
| `MUTATE_CEILING_FLOOR` | 30s | Raises the per-mutant ceiling floor, passed to the engine as `--timeout-min` by both make targets (a `time.ParseDuration` string with a unit). It cannot lower it: a value below 30s, or one without a unit, stops the run. |
| `MUTATE_NO_CACHE` | *(empty)* | Any non-empty value bypasses the result cache below and re-mutates every package in the diff. |
| `MUTATE_GOCACHE_CAP` | 4096 | Cap, in MiB, on the gate's dedicated build cache (below). Env-only — read by `mutatediff`, not declared in the Makefile. `0` removes the cap; unset or unparsable falls back to the default. |

The budget is applied once, on `mutatediff`'s own environment, so every
descendant — gremlins, its coverage pass, and every mutant's `go test` —
inherits the same share.

Both make targets unset `GREMLINS_*` variables before the first engine call
and pass `--config` with the repository's `.gremlins.yaml`. The engine reads
typed settings from those variables, and one named for a parent key, such as
`GREMLINS_UNLEASH`, zeroes every setting under it. Without `--config`, a config
file in `/etc/gremlins` or the home directory would win over the repository's.
`make mutate` names the variables it ignored, once per run, and leaves the
Makefile's own `GREMLINS_VERSION`, `GREMLINS_CMD`, `GREMLINS_DIR` and
`GREMLINS_BIN` set. `make mutate-baseline` unsets them in its recipe, after make
has already expanded its own.

### Disk sandbox

The same set-once-on-own-environment seam isolates the gate's disk footprint
(`scripts/mutatediff/sandbox.go`). Mutant builds otherwise flow through the
machine-shared `GOCACHE` — thousands of objects no other build will ever read —
and the only shared-cache remedy, `go clean -cache`, destroys every other
session's warm state. Instead the gate pins `GOCACHE` to a dedicated persistent
cache under the user cache dir (`~/Library/Caches/mutatediff/gocache` on macOS)
and the temp variables (`TMPDIR`/`TMP`/`TEMP`) to a per-run root, so the
engine's temp dir (its coverage profile and per-worker overlay dirs), the report
dir, and go build scratch all land inside one tree. The cap is enforced at run
**start**: setup measures the dedicated cache and, when it exceeds
`MUTATE_GOCACHE_CAP`, wipes it there — so the engine's coverage pass rewarms
dependencies and stdlib before any mutant builds, instead of the next run's
first mutants paying the cold rebuild and timing out. The start banner reports the size, the cap, and `pruned` or
`kept`, and a prune that cannot remove the cache aborts the run before any
mutant builds. The wipe assumes gate runs on one machine do not overlap — they
are serialized locally by convention, and a shared cache is not safe to wipe
under a concurrent run. Cleanup is deferred in `run`, so it fires on failures
the same as on passes: it removes the per-run root and leaves the persistent
cache alone. A run killed with `SIGKILL` skips its defers;
the next run's startup sweep removes orphaned `mutatediff-run-*` roots older
than 24h. The dedicated cache stays **outside the repo**: gremlins v0.5.x copied
the whole module root per worker, so an in-repo cache was hauled into every
copy. That location and the cap's sizing figures in `sandbox.go` were observed
on v0.5.x, not re-validated on v0.8.0, which builds mutants in the live module.
The `-timeout-args` and `-merge` paths are unsandboxed — they serve
`make mutate-baseline` in ephemeral CI runners.

The cooldown gives no relief inside a single package — `mutatediff` drives
gremlins once per package and cannot interrupt its internal mutant loop. For a
package that dominates a run, speeding up its slowest tests remains the lever.

### Result cache

The gate used to have no memory: every invocation re-ran every package in the
branch diff, so amending a one-line fix on a wide branch re-mutated everything
at a full gremlins run plus that package's whole test suite each.
`scripts/mutatediff/cache.go` remembers packages that came back clean, in
`.mutatediff-cache/` at the repo root (git-ignored by the allowlist
`.gitignore`, and removed by `make clean`). Every skip prints
`mutatediff: <pkg> cached PASS (skipped)`, so a cached run is never mistakable
for one that did the work. `MUTATE_NO_CACHE=1` bypasses it entirely.

Because this is a gate, the cache is built to be wrong only in the direction of
doing work twice:

- **PASS only, and only a *fully* clean pass.** A surviving mutant is never
  stored, nor is an `ERRORED` one — and neither is a `NOT COVERED` or
  timed-out one, a vacuous package, or a package in which no mutant on the
  changed lines was decided and at least one timed out, or none compiled. A package with no mutant on a changed line is stored:
  that is read from the report's full enumeration, so it is a clean pass.
  A timeout is indeterminate and load-dependent, so freezing one into
  the cache would let a machine under thermal load mint a permanent pass for a
  mutant that was never evaluated. Refusing every non-clean verdict also keeps
  the report honest: a hit contributes nothing to it, so the verdict lines read
  as they would have without the cache, except that the closing line claims
  kills only when this run saw at least one.
- **The key covers everything that can change a verdict.** The package; the
  content of every `.go` file — test files included, since the package's own
  tests are what kill its mutants; a dangling symlink, which cannot be opened,
  is recorded by its target — and everything under `testdata/` (a dangling
  symlink likewise, a named pipe, socket or device by its type; a `testdata`
  that is itself a symlink leaves the package unfingerprinted), both in
  the subtree the engine mutates *and* in its transitive first-party dependency
  closure (a mutant in X is killed by X's tests, but X's *behavior* changes when
  a package it imports changes); the engine command, whose
  `.tools/gremlins-<version>/` path carries the version (an overridden
  `GREMLINS_CMD` path may carry none); `.gremlins.yaml`, which selects the mutator set; `go.mod`
  / `go.sum` / `go.work`; the Go toolchain, `GOOS`/`GOARCH`, and
  the caller's `GOFLAGS`, which can carry `-tags` and decide which files compile
  at all. The closure comes from one `go list -e -deps -test ./...` per run.
  `go.work.sum` is left out: it holds checksums only, and the engine's own
  toolchain resolution rewrites it during a run, so keying on it would miss
  every package on the next run.
- **The judged line set is compared, not hashed.** A cached pass proves only
  that mutants on the lines judged *at cache time* died. An exact match or a
  narrower set hits; one extra line — a widened hunk, a file the cached run
  never saw — misses. This is the subtlest way to mint a false pass, so it is
  checked line by line rather than by interval arithmetic.
- **Every doubt is a miss.** A read error, a parse error, a schema mismatch, a
  clock that moved, a dependency missing from the package listing, a module
  `go list` cannot resolve: all of them run the package. Nothing in the cache
  can turn a package that should run into one that does not.
- **Entries carry a schema version** and are ignored when it differs.

Deliberately *not* in the key: `MUTATE_WORKERS`, `MUTATE_CPU`, and
`MUTATE_CEILING_FLOOR`. Those move timings only, and any run with a
timing-sensitive verdict is refused by the first rule before it can be stored.

A hub package is not a leaf. Touching `logger/` on a 12-package diff correctly
re-ran the nine packages that import it and kept the three that do not — the
dependency-closure rule doing its job, not a cache miss to debug.

### Timeout ceiling

gremlins derives a timeout for each mutant's tests from the time its package's
suite took in the coverage pass. Too tight a timeout ends mutants without
evaluating them. A mutant whose tests started and outran it is `RUN TIMED OUT`.
Building the mutated test binary is not charged to it: the engine allows the
build 2 minutes on top (`--compile-allowance`, left at its default), and a mutant
still running when both are spent is `TIMED OUT`.

Both statuses are excluded from both of gremlins' published metrics
(`efficacy = KILLED/(KILLED+LIVED)`, `coverage = (KILLED+LIVED)/(KILLED+LIVED+NOT COVERED)`),
so the failure is invisible in the score. The first nightly baseline
(run `30423362023`) published a clean 86.2% efficacy over a run in which 38% of
mutants never produced a verdict — `observability` alone produced 241 timeouts
and zero verdicts, on an engine that still charged the build to the ceiling. That is why the ceiling has a floor, and why a package with no
`KILLED` or `LIVED` mutant never passes silently: it fails when one `ERRORED`,
and when at least one timed out, or none compiled, it warns, is never cached,
and the run does not end on the clean-sweep line.

The rule: the engine computes `max(suite, 1s) × coefficient`, raises it to
`--timeout-min` (which also replaces the engine's own 60s per-package floor), and
caps it at `--timeout-max` when set. The coverage pass runs with `-count=1`, so
it times the real suite. Both make targets pass coefficient 3 and a 30s floor, so
a mutant's ceiling is `max(3 × max(suite, 1s), 30s)`. The floor covers mutants of
a fast suite that wait on a fixed delay before a test fails them.
`MUTATE_CEILING_FLOOR` raises it (a `time.ParseDuration` string with a unit, such
as `45s`); it cannot lower it, so a value below 30s or without a unit stops the run.
The flags live in `scripts/mutatediff/timeout.go`;
`mutatediff -timeout-args` prints them so the baseline loop shares one
implementation; `.gremlins.yaml` carries no timeout keys, so a bare
`gremlins unleash` runs with the engine's own defaults. From v0.8.0 the engine
runs each mutant through `go test -overlay` in the live module rather than a
copy, so the working tree must not be edited while a run is in flight. The
gate enforces this for the package being mutated: it fingerprints each package
(its `.go` files and `testdata/` across its dependency closure, plus `go.mod`,
`go.sum`, `go.work` and `.gremlins.yaml`) just before its engine work starts
and again after it finishes. A change
in the content of any of them, or in the size or modification time of the `.go`
and root files — so an edit put back before the engine exits still counts —
stops the run with exit 2, after printing what the packages before it showed;
the moved package is not cached. `testdata/` is compared by content only, since a test may
rewrite a fixture with identical bytes; a test killed mid-run that leaves a
file behind there still stops the run, and `git status` shows what moved.
Other files, `go.work.sum` included, are not compared, and a package that does
not load (a test file that does not parse, an unresolvable import, in it or its
dependencies) is not fingerprinted: it runs uncached and unchecked, with a WARN.
The cache key stays content-only, so a fresh clone still hits.

The gate judges HEAD's changed lines, so the tree it tests must be HEAD. At
startup, before every package and once after the last, `git status` must list
no modified, staged, deleted, renamed or untracked (non-ignored) `.go` file the
Go tool builds (none with a path element starting with `.` or `_`, such as an
editor's lock file), `go.mod`, `go.sum`, `go.work` or `.gremlins.yaml` anywhere
in the repository, nor any file under a `testdata/` directory, and HEAD must
not move; otherwise the run stops with exit 2, naming the paths — commit,
`git stash -u` or remove them, then re-run. Other dirty files, `go.work.sum`
included, do not count. Differences `git status` does not report —
skip-worktree or assume-unchanged files, and untracked files excluded by
`.git/info/exclude` or a global excludes file — are not seen at startup. The
per-package snapshot above still catches what `git status` cannot: an edit put
back before the engine exits, and changes to files git ignores.

**Mutation costs real time.** A package's mutation cost is roughly
`mutants × (build + suite)`, so a slow suite dominates — `observability`'s
single 20s `TestNewProviderEnvironmentAwareBatchTimeout` sets the price for all
268 of its mutants. Speeding up the slowest tests is the lever, not raising the
ceiling.

A `TIMED OUT` or `RUN TIMED OUT` mutant warns rather than passing silently: a
mutant that hangs the code really is caught by the suite, so it should not block a push, but it carries
no verdict and must stay visible. A run with outstanding timeouts does not report
"all mutants killed".

Excluded from the gate's scope: `_test.go` files, `testdata/`, `tools/`
(separate Go module), and `testing/containers/` (every file there but
`postgresql_config.go` and its test carries `//go:build integration`, so the
package is nearly empty under the default build; gremlins v0.5.x failed to
gather its coverage rather than reporting zero mutants, not re-validated on
v0.8.0).
From v0.8.0 the engine also skips every file the default build does not compile
(another platform's `_windows.go`, a `//go:build` tag the gate does not set): a
change confined to such a file yields no mutants and reads as "no mutants on
changed lines", so the file's own platform tests are its only net.
From v0.9.0 the engine tests mutants outside function bodies in any package with
tests: an arithmetic constant such as `const grace = 500 * time.Millisecond` is
`LIVED`, which fails the gate, when no test depends on its value, where it used to
be `NOT COVERED`. Assert the value in a test; no setting turns this off.
Engine version is pinned via `GREMLINS_VERSION` in the Makefile;
runtime knobs live in `.gremlins.yaml`, which turns off two engine defaults.
Test selection (on since v0.10.0) would judge a mutant by the mapped tests alone,
not the whole suite. `invert-logical`, `invert-assignments`, `invert-bwassign`
and `remove-self-assignments` (on since v0.9.0) would widen the gate, so no `&&`
or `||` is mutated. The nightly `Mutation Baseline`
workflow runs every package except `scripts/`, for which the job has no time
budget left (the gate still judges it), in advisory mode (one engine process
per package, so a crashed engine process only loses that package's shard; the raw per-package
shards are uploaded as `gremlins-shards-heavy` and `gremlins-shards-rest`, apart from
the merged `gremlins-report`, so even a failed merge keeps the run's data) and publishes overall efficacy
plus a table of files with LIVED / NOT COVERED findings (first 50 rows) to the
job summary; the JSON artifact is the complete record. The merge tallies undecided mutants
from the per-mutant statuses, with the gate's own classes: the merged report adds `mutants_timed_out`,
`mutants_errored` and `shards_without_verdict` (packages with no KILLED or
LIVED mutant but at least one timed-out, ERRORED or NOT VIABLE one). `mutants_timed_out`
sums `TIMED OUT` and `RUN TIMED OUT`. It also
carries `mutants_not_viable`, summed from the engine's own counter, which
explains a package without a verdict whose mutants all failed to compile, and
`shards_skipped`, the per-package reports the merge skipped. The
summary prints these on one line, and the recipe's last line reads
`baseline: killed=… lived=… not_covered=… not_viable=… timed_out=… errored=…
efficacy=…% (from N shards, N skipped, N without a verdict)`. Without them, a package
whose every mutant timed out looks like one with no mutants. An engine that
exits 130 or 143 was interrupted: the recipe stops instead of moving on to the
next package, and make fails, reporting that status in its error line
(`Error 130`); any other non-zero exit stays advisory. The stop keys on the
engine's exit status, so a `GREMLINS_CMD` overridden with `go run …`, which
flattens the status to 1, is not detected. An interrupted baseline does not
merge the shards already written; they stay in `.gremlins-reports/`.

The nightly workflow splits the baseline into two jobs, because one job took up to
the 350-minute limit on a slow runner. Its `HEAVY_PACKAGES` pattern goes to
`MUTATE_BASELINE_ONLY` in one job and to `MUTATE_BASELINE_SKIP` in the other, so
every package, new ones included, runs in exactly one. A third job merges both
jobs' shards into the report and publishes it, marked as partial when a job did
not finish. When one part grows much longer
than the other, move a package across by editing that pattern.

The nightly workflow runs the baseline under `ulimit -v 6291456` (6 GiB of
address space per process). A mutant can turn a loop into one that allocates
without end, such as `i++` into `i--` on a loop that starts a goroutine per
pass, and a hosted runner that runs out of memory dies with the whole report.
Under the limit only that mutant's test binary fails: the mutant is `KILLED`, or
`RUN TIMED OUT` when it reaches its time limit first.

Operational notes: a real `make mutate` run may leave `go.work.sum` modified
(gremlins' own module graph); if the file was clean before the run, restore it
(`git checkout -- go.work.sum`) rather than committing the churn — if it already
carried changes you made, unpick only the run's additions. A change to the gate
(`scripts/mutatediff`) must kill its own mutants like any other package.

The engine is installed under `.tools/gremlins-<version>/`, not run with
`go run`. Cancelling the gate (SIGINT, SIGTERM, or SIGHUP unless it was ignored
at start) sends the engine SIGINT, waits up to 10s, then kills it; on Windows
the engine is killed outright. macOS's `make` 3.81 resets an ignored SIGHUP for
its recipes, so `nohup make mutate` still stops when its terminal closes —
detach into a new session instead. Overriding `GREMLINS_CMD` with a `go run …`
command puts `go run` between the wrapper and the engine again, and a cancel
then cannot reach the engine.

When the gate fails, strengthen the test so the listed mutant dies (assert the
boundary, the sign, the branch the operator flipped) — never respond by
excluding the file.

## Property-Based Tests

Invariant-heavy packages carry a `<pkg>_properties_test.go` suite built on
[`pgregory.net/rapid`](https://pkg.go.dev/pgregory.net/rapid) — an intentional
exception to the one-`_test.go`-per-source-file convention, alongside
`testhelpers_test.go`.
Current exemplars: `database` (placeholder arity, Oracle reserved-word quoting,
determinism), `config` (InjectInto round-trips, never-panic, env-beats-yaml
precedence), `jose` (seal/open integrity), `multitenant` (resolver contracts,
composite first-match, constructive success paths).

Pattern rules:

- One `rapid.Check` per invariant; name it `Test<Subject><Invariant>Property`.
- Expensive setup (key generation) lives OUTSIDE `rapid.Check`; iterations reuse it.
- State the invariant precisely. Example: tamper-resistance is not "any tamper
  errors" (base64 trailing bits can decode identically) but "Open never succeeds
  with altered plaintext".
- A failing property prints a reproducing seed (`-rapid.seed`); a genuine
  violation is a bug in the code under test — fix that code, never the
  generator or the property.
- Random generators alone can leave success paths vacuously untested (a random
  host virtually never ends in `.example.com`) — pair them with constructive
  draws that build guaranteed-success inputs.

Property suites are ordinary `go test` tests: they run in `make test`, under
`-race`, and count toward coverage.
