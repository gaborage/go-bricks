# Cache Architecture (Deep Dive)

This document covers the GoBricks Redis-based cache subsystem in depth: lifecycle, performance characteristics, configuration, and the production-safe defaults applied by the framework.

GoBricks provides Redis-based caching with type-safe serialization, multi-tenant isolation, and automatic lifecycle management.

**Requires Redis 7.0+** because `GetOrSet` uses `SET … NX GET`, which Redis rejected as a syntax error before 7.0.0. The client fails construction when the server advertises an older version; because `CacheManager` builds clients lazily per tenant, a too-old server surfaces on the first request that touches the cache rather than at startup. The check is best-effort — it fails open when `INFO` is unavailable (ACL-restricted or redacted by a managed provider).

**Core Components:**

- **Redis Client**: Atomic operations (Get/Set/GetOrSet/CompareAndSet/CompareAndDelete), connection pooling, health monitoring
- **CacheManager**: Per-tenant cache lifecycle with lazy initialization, LRU eviction, idle cleanup, singleflight
- **CBOR Serialization**: Type-safe encoding with security limits (max 10k array/map elements, max nesting depth 16)
- **Multi-tenant integration**: Automatic tenant resolution from context via `deps.Cache(ctx)`

**Lifecycle Management (CacheManager):**

- **Lazy Initialization**: Cache created on first access per tenant (no upfront connections)
- **LRU Eviction**: Oldest cache evicted when MaxSize exceeded (default: 100 tenants)
- **Idle Cleanup**: Unused caches closed after IdleTTL (default: 15m, checked every 5m)
- **Singleflight**: Prevents duplicate cache creation during concurrent access
- **Lock-Free Close**: Cache close operations don't block Get/Set/Delete operations

**Performance Characteristics:**

- **Latency**: <1ms for Get/Set (localhost), ~2ms for atomic operations (Lua scripts)
- **Throughput**: 100k reads/sec, 80k writes/sec (single Redis instance)
- **CBOR Serialization**: ~83ns/op marshal, ~167ns/op unmarshal (simple structs)
- **Connection Pool**: Default 10, configurable via `cache.redis.poolsize`
- **Network Impact**: +0.5-1ms (same datacenter), +50-200ms (cross-region, not recommended)

**Benchmark Results** (Apple M4 Pro, localhost Redis):

| Operation | Performance | Allocations | Notes |
| ----------- | ------------- | ------------- | ------- |
| CBOR Marshal (simple) | ~83 ns/op | 96 B/op, 2 allocs | 12M ops/sec |
| CBOR Unmarshal (simple) | ~167 ns/op | 88 B/op, 3 allocs | 6M ops/sec |
| CBOR Marshal (complex) | ~800 ns/op | 400 B/op, 8 allocs | Nested structs, maps, slices |
| CBOR Unmarshal (complex) | ~1200 ns/op | 600 B/op, 15 allocs | Full deserialization |

*Run benchmarks:* `go test -bench=BenchmarkCBOR -benchmem ./cache/`
*Redis benchmarks require:* `docker run -d -p 6379:6379 redis:7.4.9-alpine` then `go test -bench=BenchmarkRealRedis -benchmem -tags=integration ./cache/redis/`

**Configuration Example:**

```yaml
cache:
  enabled: true
  type: redis
  # critical: true        # opt-in; unset (the default) = the cache probe never changes
                          # the /ready status code (ADR-094)
  manager:
    maxsize: 100          # Max tenant cache instances
    idlettl: 15m          # Idle timeout per cache
    cleanupinterval: 5m   # Cleanup goroutine frequency
  redis:
    host: localhost
    port: 6379
    mode: standalone                   # "standalone" (default) or "cluster"
    username: ""                       # Redis ACL user; requires a password when set
    password: ""                       # Set CACHE_REDIS_PASSWORD (GoBricks does not expand ${VAR} in YAML)
    database: 0
    poolsize: 10
    # keyprefix: orders                # key namespace, <prefix>:<key>; a tenant cache's keys are
                                       # <prefix>:<tenantID>:<key>. ONE segment — no ":" in the
                                       # prefix. OMIT the key to take app.name (the default);
                                       # "" opts THAT section out; a tenant's own "" still
                                       # yields <tenantID>:<key>
```

**Module Setup Pattern:**

```go
type Module struct {
    svc *Service
}

// The service holds the accessor function, never a resolved cache instance.
type Service struct {
    getCache func(context.Context) (cache.Cache, error)
    logger   logger.Logger
}

func (m *Module) Init(deps *app.ModuleDeps) error {
    // Hand both dependencies over here; a Service built any other way has a nil
    // getCache and panics on first use.
    m.svc = &Service{getCache: deps.Cache, logger: deps.Logger}
    return nil
}

func (s *Service) GetUser(ctx context.Context, id int64) (*User, error) {
    c, err := s.getCache(ctx)  // Resolves tenant from context
    if err != nil {
        return nil, err
    }

    // Try cache first
    data, err := c.Get(ctx, fmt.Sprintf("user:%d", id))
    if err == nil {
        return cache.Unmarshal[*User](data)
    }

    // Cache miss - query database. Check this error: without it a DB failure
    // returns (nil, nil) and then caches a CBOR null, so every later Get is a
    // hit that decodes to nil for the whole TTL.
    user, err := s.queryDatabase(ctx, id)
    if err != nil {
        return nil, err
    }

    // Store in cache with TTL. Write-back failures are logged, not returned —
    // the caller already has the value.
    serialized, err := cache.Marshal(user)
    if err != nil {
        s.logger.Warn().Err(err).Int64("id", id).Msg("Cache marshal failed, value not cached")
        return user, nil
    }
    if err := c.Set(ctx, fmt.Sprintf("user:%d", id), serialized, 5*time.Minute); err != nil {
        s.logger.Warn().Err(err).Int64("id", id).Msg("Cache write-back failed")
    }

    return user, nil
}
```

**Is a cache configured?** `deps.Cache` is never nil — with no cache configured it is a
function whose every call returns a `*config.ConfigError` satisfying
`config.IsNotConfigured`, so `if deps.Cache == nil` is dead code. Test the error when you
have already resolved, or read `deps.CacheConfigured` when you only need the answer (the
`DB` and `Messaging` accessors share the contract and the flag shape: `DBConfigured`,
`MessagingConfigured`). A flag is false exactly when the kind resolves on the control-plane key
`""` and the store serving `""` — a static `Options.ResourceSource`, or the built-in one over the
root blocks — answered not_configured for it at build ([ADR-127](adr_127_resource_plan_rule.md)).
`MessagingConfigured` is also false under `messaging.tenancy: per-tenant` on the built-in store
when static tenants exist and none sets `messaging.url`
([ADR-128](adr_128_outbox_broker_check_reads_the_resource_plan.md)). False is definitive: every
call would fail. True means `""` was served at build, a custom `CacheConnector` dials the cache,
or the answer is per key at runtime — the kind resolves per tenant under multi-tenancy, or the
store is dynamic. A per-tenant resolve fails with the store's `config_missing` or
`ErrNoTenantInContext`, which do not satisfy `IsNotConfigured`, and a true flag can still hide a
kind no tenant holds — the cache under multi-tenancy with no tenant cache included — so the flag
never replaces the accessor's error path; it only spares you a throwaway resolve when the answer
is already no.

## Key Operations

| Operation | Method | Use Case | Atomicity |
| ----------- | -------- | ---------- | ----------- |
| Basic read | `Get(ctx, key)` | Query result caching | Single-key |
| Basic write | `Set(ctx, key, value, ttl)` | Store computed result | Single-key |
| Deduplication | `GetOrSet(ctx, key, value, ttl)` | Idempotency keys | Atomic SET NX |
| Distributed lock | `CompareAndSet(ctx, key, expectedValue, newValue, ttl)` | Job coordination | Lua script CAS |
| Lock release | `CompareAndDelete(ctx, key, expectedValue)` | Token-verified release, conditional eviction | Lua script CAD |
| Type-safe store | `Marshal(v)` + `Set()` | Struct serialization | CBOR encoding |
| Load-through read | `LoadThrough[T](ctx, c, key, ttl, loader)` | Read-through with origin fallback | `cache.loadtimeout`-bounded cache leg + per-instance single-flight |

**Releasing a distributed lock:** acquire with `CompareAndSet` and a **positive** TTL, then
release with `CompareAndDelete` carrying the same token — never a bare `Delete`, which
removes whoever holds the key at that moment rather than verifying it is still you:

```go
// A fresh token per acquisition: a worker identity would let a stale release
// delete a later acquisition's lock.
token := []byte(uuid.New().String())
acquired, err := c.CompareAndSet(ctx, lockKey, nil, token, 30*time.Second)
if err != nil {
    return err
}
if !acquired {
    return ErrLockHeld
}
defer func() {
    // A canceled ctx cannot reach Redis, so release on a detached, bounded context.
    releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
    defer cancel()
    _, _ = c.CompareAndDelete(releaseCtx, lockKey, token)
}()
```

The token must be unique to a single **acquisition** — mint a fresh one where the lock is
taken, never a reusable worker identity. A stable identity makes a release that lands after
the TTL lapsed match whatever the next acquisition stored under that same identity, so it
deletes the next holder's lock: the unconditional-`Delete` hazard this pair exists to remove.

Two hazards this pair introduces, both of which turn the safe release back into an unsafe
one if ignored:

- **A positive TTL is mandatory.** `CompareAndSet` accepts `ttl == 0` (stored without
  expiration). A token-verified release that declines to remove the key then leaves it
  held forever, with no expiry to recover it — `Delete` used to paper over that.
- **`false` and any error are both terminal.** Never fall back to `Delete`, and never
  retry the release with it; that reinstates the unconditional-release hazard behind an
  API that reads as safe. A `false` result authorizes stopping, not compensating: a
  client-side timeout on a delete that actually landed is indistinguishable from another
  holder owning the key. `false` also does not prove another holder's value is present —
  it covers "already gone" too.

See [ADR-060](adr_060_cache_compare_and_delete.md).

### Load-through reads

`cache.LoadThrough[T]` is the recommended read path when the cache fronts an origin (a
database, an upstream API). It owns the four steps a hand-rolled read-through gets wrong
somewhere: a **bounded** cache lookup, an origin call on the caller's **untouched** context,
a **detached** write-back, and **single-flight** collapsing of concurrent misses.

```go
func (s *UserService) User(ctx context.Context, id int64) (User, error) {
    c, err := s.getCache(ctx) // stored accessor, resolved per call
    if err != nil {
        return s.repo.User(ctx, id) // no cache at all: straight to the origin
    }
    return cache.LoadThrough(ctx, c, fmt.Sprintf("user:%d", id), 5*time.Minute,
        func(ctx context.Context) (User, error) { return s.repo.User(ctx, id) })
}
```

What it guarantees:

- **The cache leg is bounded; the origin is not.** Each cache step runs under a timeout
  derived from `ctx` — the deployment's `cache.loadtimeout` (500 ms by default) or a
  per-call `cache.WithCacheTimeout(d)` — so a slow-but-reachable Redis costs at most that slice of
  the request budget before the loader runs. The loader receives `ctx` itself, deadline
  and values intact, and keeps whatever budget remains after the cache leg: under the
  default `server.timeout.middleware` of 5 s that is the request's remaining time less
  at most 500 ms, never a fixed figure, because the middleware deadline is already
  running when the handler starts.
- **Every cache-side failure degrades to the origin, never to the caller.** A timeout, a
  connection error, `ErrNotFound`, or an entry that no longer decodes as `T` (a schema
  change) all fall through to the loader, and a successful fill overwrites the bad entry.
- **The write-back is detached.** The value is CBOR-encoded before `LoadThrough` returns
  (the caller owns it from then on), and the `Set` runs on its own goroutine under
  `context.WithoutCancel(ctx)`, bounded by the same timeout, so a caller that gives up right
  after the origin answered still fills the cache. A value that cannot be encoded fails the
  call with the `Marshal` error rather than silently never caching; a failed `Set` is
  dropped — the cache client's `db.client.operation.duration{error.type}` carries it. A
  `nil` pointer, map, slice, interface, channel or func result is returned but never
  stored, so a CBOR null cannot pin the key for the whole TTL.
- **Concurrent misses collapse.** Callers missing on the same cache instance, key and `T`
  share one loader call: one leader loads, the rest wait on their own contexts. The scope
  is the cache instance, so the same key on two tenants' caches never shares a load. A
  follower whose own context is still live when the leader's cancellation fails the shared
  load starts a fresh fill instead of inheriting that error — collapsing never becomes an
  availability loss. A loader panic becomes an error naming only the panic value's type
  (ADR-081), delivered to every waiter.
- **Bad arguments fail before any I/O.** A nil `Cache` (including a typed nil) returns
  `ErrNilCache`; `ttl < 0` returns `ErrInvalidTTL`; a non-positive `WithCacheTimeout`
  returns `ErrInvalidCacheTimeout`.

**Configuring the bound.** `cache.loadtimeout` sets it per deployment:

```yaml
cache:
  loadtimeout: 250ms   # default 500ms; absent or 0 takes the default
```

Absent or `0` takes the 500 ms default and a negative value fails startup naming
`cache.loadtimeout`, so a deployment cannot express an unbounded leg. The value travels on
the **resolved cache instance**, so a per-tenant `cache.loadtimeout` is honoured without any
process-wide state, and `cache.WithCacheTimeout(d)` overrides it for one call. Keep it well
under `server.timeout.middleware` (5 s): it is the slice of the request budget a slow cache
may spend before the origin is consulted.

One trap if you wrap a `Cache` (metrics, tracing, a test spy): the bound reaches
`LoadThrough` through an optional `cache.LoadTimeoutProvider` interface, and embedding
`cache.Cache` in your wrapper promotes only that interface's methods. A wrapper that does not
forward `LoadTimeout()` silently falls back to 500 ms rather than the configured value:

```go
func (w *myCache) LoadTimeout() time.Duration {
    if p, ok := w.Cache.(cache.LoadTimeoutProvider); ok {
        return p.LoadTimeout()
    }
    return 0
}
```

Each fill records `cache.fill.duration` (seconds) with `cache.fill.role=leader|follower`,
`db.namespace` when a tenant is on the context, and `error.type` on failure; hits show up
as `cache.hit` on the underlying `Get`. Not covered: negative caching (a loader error is
never stored) and cross-process fill locking — two processes missing at once both load,
and the later write-back wins.

**Multi-Tenant Isolation:**

- Isolation is by **key prefix**: every key a cache writes travels as `<prefix>:<key>`, and a
  tenant's cache folds the tenant id in, so its stored keys are `<prefix>:<tenantID>:<key>`
  (ADR-117). The prefix comes from `cache.redis.keyprefix`, defaulting to `app.name`, so two
  services on one endpoint cannot overwrite each other and two tenants cannot read each other's
  entries. A configured prefix is ONE segment — a `:` in it fails startup — which is what makes
  that hold for every caller key: the prefix owns the first segment, so no key can reach across
  into another prefix's namespace. Two services that share an `app.name` are the exception —
  the default separates services by name, so they resolve to one prefix and still collide; give
  them distinct explicit values
- Plus a **separate Redis database** per tenant where the deployment supports one
  (`cache.redis.database`, configurable per-tenant). A cluster endpoint has only database 0,
  so this layers on top of the prefix rather than replacing it
- Each section resolves its own namespace: a tenant may set `keyprefix` in its own mirror, and
  a tenant that sets none takes `app.name` — not the root's explicit prefix, which is the root
  instance's setting rather than a deployment-wide one. An explicit `keyprefix: ""` at the root
  opts out of prefixing entirely; under a tenant it still yields `<tenantID>:<key>`, because
  cross-tenant isolation on a shared endpoint is not optional
- Cache instances managed by CacheManager with automatic lifecycle
- Context propagation ensures tenant resolution via `deps.Cache(ctx)`

**Observability Integration:**
When `observability.enabled: true`, cache operations automatically emit:

- **Metrics**: `db.client.operation.duration` (histogram, tagged with `error.type` on failure), `cache.hit`/`cache.miss` (counters), `cache.fill.duration` (histogram per `LoadThrough` fill, `cache.fill.role=leader|follower`), `cache.manager.active_caches`, `cache.manager.evictions`, `cache.manager.idle_cleanups`, `cache.manager.total_created`, `cache.manager.errors` — no distributed-tracing spans are emitted today
- **Health**: A probe registered in the `/ready` probe set whenever the cache manager exists. It leases an instance from the manager (`cacheManager.Get(ctx, "")`) and then calls `Cache.Health(ctx)` on it — under the default connector that is one Redis `PING` on a warm poll and three round trips on a cold one (the construction-time `PING`, the `INFO` version check, then the probe's own `PING`); `Health` is connector-defined, so a custom `Options.CacheConnector` costs whatever its own implementation does, which need not touch the network. Its verdict reaches an operator as the `app.readiness.status` gauge under `readiness.kind=cache`, as `data.components.cache` on `/_sys/health-debug`, and — while the probe is non-critical — as the WARN `Readiness component unhealthy`; `/ready`'s own body names no kind (ADR-120). It fails `/ready` with `503` only under `cache.critical: true` — the default is informational (ADR-094). See [Readiness](#readiness) below

## Readiness

`GET /ready` answers `{"status":"ready"}` or `{"status":"not ready"}` and nothing else since
[ADR-120](adr_120_internal_probe_listener_and_minimal_ready_body.md) — no kind is named on
either body, so the cache probe changes the **status code** and never the payload, and only
under `cache.critical: true`. Where its verdict does reach an operator:

- `app.readiness.status{readiness.kind="cache", readiness.critical=<bool>}` — `1` healthy,
  `0` unhealthy, and **no series at all** while the last verdict is `not_configured` or
  `disabled`, or before any judgment has run.
- `data.components.cache` on `/_sys/health-debug` — the status, the full probe error, and the
  manager counters under `details` (the object the `cache_stats` key used to carry, plus a
  `status` mirror). It needs `debug.enabled: true` plus at least one of `debug.allowedips` or
  `debug.bearertoken` — ADR-049 refuses to serve with neither. Each configured control is
  enforced and they compose, so with both set a request must come from an allowlisted IP
  AND carry the token.
- The `Readiness component unhealthy` WARN (non-critical only, rate-floored to once a minute
  per kind, with an INFO `Readiness component recovered` on the way out) and the `Readiness
  check failed` line on every `503` — at ERROR, or at WARN when the caller abandoned the
  request. All of them carry `component=cache` and the full error.
- `cache.manager.*`, which already instruments the same manager counters —
  `cache.manager.errors` is the direct replacement for `cache_stats.errors`. It counts creation
  and close failures only, so a warm-pool `PING` failure leaves it flat (see below).

The gate still short-circuits at the first failing critical kind, so a critical database
failure means the cache probe does not run that round at all: its gauge series then holds the
last verdict it did produce until `/ready` recovers or `/_sys/health-debug` judges every kind.

| Probe status | When | Probe error | 503? |
| --------------- | ------ | ------------- | ------ |
| `healthy` | An instance was leased and its `Health(ctx)` `PING` succeeded; gauge `1` | none | no |
| `not_configured` | With the default connector and `cache.enabled: false`, nothing can resolve under the probe's fixed `""` key, so the probe reports `not_configured` without attempting a lease. A custom `Options.CacheConnector` never reads `cache.enabled` and is probed regardless. No gauge series, no WARN | none | no |
| `unhealthy` | The lease failed — the manager is closed, or a cold pool tried to build the instance and the construction-time `PING` failed; gauge `0` | yes | only under `critical: true` |
| `unhealthy` | The lease succeeded but the per-probe `Health(ctx)` `PING` failed or timed out — a live Redis outage against a warm pool; gauge `0` | yes | only under `critical: true` |
| `disabled` | **The manager is nil**, so readiness registers a `disabled` description for the kind (nothing is leased). Since [`[C58.3]`](migrations.md) the framework can no longer reach that state on its own: a cache manager that fails to construct aborts startup instead of leaving a nil behind, so this row now describes only an `App` value assembled directly, without a manager. `cache.enabled: false` does **not** land here — that is `not_configured` above. No gauge series, no WARN | n/a | no — there is no probe to error, so not even under `critical: true` |

**`cache.critical` (non-critical by default)**

- **absent (the default)** — a failing cache probe never changes the status code: `/ready`
  stays `200` while the cache is dead. The signal is the `app.readiness.status` gauge falling
  to `0` for `readiness.kind=cache` and the WARN `Readiness component unhealthy`
  (`component=cache`, `critical=false`, full error), emitted on the transition into unhealthy
  and then at most once a minute while it lasts, with one INFO `Readiness component recovered`
  on the way out (ADR-094, ADR-120). The key is deliberately **not**
  registered as a koanf default, and the field is a plain `bool` (`config.CacheConfig{Critical:
  true}`): absent and an explicit `false` mean the same thing, so there is no third state to
  encode (ADR-094 as amended, #1316).
- `true` — a failing cache probe short-circuits `/ready` with `503 {"status":"not ready"}`;
  the body names nothing, and the `Readiness check failed` ERROR line carries
  `component=cache` and the probe's full error. There is no WARN on this path — the ERROR
  already reports it. This is the only way into readiness
  gating; nothing is derived from the rest of the config.
- `false` — identical to leaving it unset: `Critical` is a plain `bool`, so both spellings
  reach `IsCacheCritical` as `false` with no branch between them, and a failing probe still
  drops the gauge to `0` and still emits the `Readiness component unhealthy` WARN described
  above. Set it explicitly only to state the intent in config review.

**What the `503` discloses.** Nothing but `{"status":"not ready"}` — no probe error, no
component name, no counters (ADR-120). That matters here because the connector error names the
Redis host, port and resolved dial IP, and `/ready` carries no IP allowlist and no
authentication. (No tenant identity would have been exposed either way: the probe leases
the empty top-level key, so `CacheManager.Get`'s `failed to create cache for key %q` wrap on a
cold-pool poll renders `key ""`.) The full error reaches
the application log (`readyCheck` logs it at ERROR with a `component` field on every `503`) and
the access-controlled debug health endpoint at `<debug.pathprefix>/health-debug` (default
`/_sys/health-debug`, gated on `debug.enabled` and `debug.endpoints.health`), where it renders
verbatim in `data.components.cache.error`. This is not specific to the cache probe: no kind
reaches either body, so the `database` and `messaging` `503`s are byte-identical to this one
and are told apart only by the log line's `component` field or the gauge. A custom
`Options.CacheConnector`'s `Health` error is withheld from `/ready` the same way, and reaches
the same two channels.

A hung Redis (packets dropped rather than refused) is reported the same way —
`redis.Client.Health` wraps every ping failure, `context deadline exceeded` included, in a
`cache.ConnectionError`.
The per-probe `PING` is capped at **500ms** independent of both `server.timeout.middleware`
and `cache.redis.readtimeout` (a shorter caller deadline still wins; neither budget can
extend it). That cap covers the warm poll only: a cold poll first builds the instance, whose
own construction-time `PING` carries a 5s budget racing the 5s default
`server.timeout.middleware`, and only then spends the 500ms — so a cold probe can run well
past 500ms and issue two `PING`s plus the `INFO` version-floor check, not one round trip.

**Choosing a value.** The default is non-critical, so the decision to make is whether to *opt
in*. Leave it alone when the cache is an optimisation in front of a database that can absorb
the miss — the common shape — because a Redis blip under `true` drains every replica from
rotation at the same moment, converting a latency regression into an outage, and a local or
CI boot without a Redis would never report Ready. Set `true` for a service that cannot serve
correct results without the cache — a rate limiter that must fail closed, a session store, an
idempotency ledger — because pulling the pod from the load-balancer rotation is then
preferable to serving wrong answers. The correlated-eviction risk that comes with `true` is
real and accepted rather than engineered around — the mitigation is
`readinessProbe.failureThreshold` (see [Wiring Kubernetes
probes](#wiring-kubernetes-probes)), which makes a transient blip cost three consecutive
failed polls instead of one; GoBricks does not add its own consecutive-failure counter on top
of the orchestrator's. Neither value is derived from anything else in the config — a declared
fallback does not make the cache non-critical, and a missing one does not make it critical
(ADR-094).

**Probe cost is conditional, not flat.** A `disabled` or `not_configured` deployment issues no
Redis traffic at all — the first registers no probe, and the second (under the default connector
with `cache.enabled: false`) makes no lease attempt at all, so the pool's `errors` counter stays
flat. Under the **default Redis connector**, a warm poll costs one `PING` — `Cache.Health` is
contracted fast (<100ms) and safe to call frequently — and emits one
`db.client.operation.duration` sample from inside the Redis client,
tagged `error.type` during a live outage, so a warm-pool outage does reach cache dashboards; the
HTTP-layer probe skipper that keeps `/ready` out of traces and HTTP metrics does not reach one
layer down. A cold poll costs three round trips instead: the construction `PING` and the `INFO`
Redis-7.0 version-floor check inside `redis.NewClient`, then the probe's own `PING` — see the
cold-poll caveat on the 500ms cap above. A custom `Options.CacheConnector` runs its own `Health`
implementation, so it need not issue a Redis `PING` at all and need not emit that sample —
budget its cost from that implementation, not from this paragraph.

When the lease itself fails, none of that happens: on boot with Redis unreachable — or on any
poll after a failed create, since failed builds are not pooled — `Cache.Health` is never
reached and **no `db.client.operation.duration` sample is recorded at all**, because the
construction-time `PING` in `redis.NewClient` is untracked. Do not build the boot-time alert on
`db.client.operation.duration`; on that path the signals are the probe verdict itself and the
manager's own `cache.manager.errors`, which the failed create does increment. Under
`cache.critical: true` what reports the outage is the external prober, the `Readiness check
failed` ERROR line `readyCheck` logs with `component=cache` and the full error, the
`app.readiness.status` gauge at `0`, and the cache pre-init WARN
(`Builder.performPreInitialization`, over the cache slot) — see [Wiring
Kubernetes probes](#wiring-kubernetes-probes). Under the non-critical default there is no
readiness ERROR, and since ADR-120 no in-body signal either: **alert on the gauge
(`app.readiness.status{readiness.kind="cache"} == 0`) or on the WARN `Readiness component
unhealthy`.** An alert keyed on the old `cache: "unhealthy"` body value would now never fire.
`cache.manager.errors` is the right companion for the boot/failed-create path only — a
warm-pool `PING` failure leaves it flat, because the lease succeeded, so on its own it is
blind to exactly the outage the non-critical default is there to report.

The probe's lease also resets `manager.idlettl` and LRU position for the default (`""`) entry,
so a continuously polled pod stays on the warm-pool path.

`cache.critical` is process-global, and so is what the probe observes: it leases key `""`,
which resolves to the top-level `cache.*` connection. A deployment whose caches live only
under `multitenant.tenants.<id>.cache` gets nothing from the flag — with top-level
`cache.enabled: false` the probe reports `not_configured` and no error, so `/ready` stays
`200` however many tenant Redis instances are down. A value under
`multitenant.tenants.<id>.cache.critical` parses (the per-tenant schema reuses `CacheConfig`)
but is ignored for the same reason. Neither setting replaces a Redis-side alert.

### Wiring Kubernetes probes

Point the **readiness** probe at `/ready` and the **liveness** probe at `/health`. `/health`
checks no dependency at all — it returns `200 {"status":"ok"}` for as long as the process is
serving HTTP (`server.healthCheck`), and unlike `/ready` it has no override seam. Both paths
are configurable (`server.path.health`, `server.path.ready`) and are prefixed by
`server.path.base`, so a service on `base: /api/v1` must be probed at `/api/v1/ready`.
With `server.probes.port` set, use the variant after the manifest
([startup_defaults.md](startup_defaults.md#internal-probe-listener) for cutover and network
posture).

Under `cache.critical: true` a pod that boots while Redis is unreachable never becomes Ready: it
is kept out of the Service endpoints, and a Deployment rollout stalls after taking down at most
`maxUnavailable` old replicas (25% under the default RollingUpdate strategy). Set
`maxUnavailable: 0` if you want a rollout during a Redis outage to cost no serving capacity at
all. That holds from the very first poll — `cache.NewCacheManager` validates options without
dialing, so the first lease is what connects, and it fails. An already-Ready pod whose Redis
dies leaves the endpoints only after `failureThreshold` consecutive failed polls (three at the
setting below), which is the correlated-eviction mitigation described under *Choosing a value*.

What it does **not** do: a failing readiness probe never restarts or kills a container — only a
liveness probe does. Do not point liveness at `/ready` to get that. It would turn one shared
Redis blip into a simultaneous restart of every replica, which is strictly worse than the
rotation drain described under *Choosing a value* above: restarts also drop in-flight requests
and can settle into `CrashLoopBackOff`. Nor is this a "refuse to start" switch — the process
boots either way and simply never reports Ready; the cache pre-init (`Builder.performPreInitialization`, over the cache slot) logs a WARN and
continues. That covers *reaching* the cache: an unreachable Redis at boot is a runtime
condition and stays non-fatal. A cache the framework cannot **construct** — a negative
`cache.manager.maxsize` or `idlettl` — is the other case, and it does abort startup
([ADR-054](adr_054_cache_construction_fails_startup.md), [`[C58.3]`](migrations.md)).

```yaml
readinessProbe:
  httpGet:
    # Default path. Both probe paths come from server.path.ready / server.path.health
    # prefixed by server.path.base — a service on base: /api/v1 is probed at
    # /api/v1/ready, and this manifest has to match whatever those keys resolve to.
    path: /ready
    port: 8080
  initialDelaySeconds: 5
  periodSeconds: 10
  # Kubernetes defaults this to 1s, which a cold poll loses: building the instance
  # costs a 5s-budget construction PING plus the INFO version check before the
  # probe spends its own 500ms cap. 6s covers that and still fits inside the period
  # (7s on the probe listener — see the variant below).
  timeoutSeconds: 6
  # 3 consecutive failures (~30s here) rides out a Redis blip, so a transient
  # outage does not evict every replica from rotation at the same moment.
  failureThreshold: 3
livenessProbe:
  httpGet:
    path: /health  # Default path; server.path.health + server.path.base, as above.
    port: 8080
  initialDelaySeconds: 15
  periodSeconds: 20
  # /health touches no dependency, so it needs no cold-poll headroom — this is
  # slack for a busy event loop, not for Redis.
  timeoutSeconds: 2
  failureThreshold: 3
```

With `server.probes.port: 9090`, both probes target the probe listener; fields not shown stay
as above:

```yaml
readinessProbe:
  httpGet:
    path: /ready  # server.path.ready, never prefixed by server.path.base here
    port: 9090    # server.probes.port
    scheme: HTTP  # the probe listener is plain HTTP, even under server.tls
  # The application-listener check spends up to 500ms of the request's
  # server.timeout.middleware budget before the judgment starts, while a cold
  # poll's 5s construction budget is its own, so 6s leaves no headroom here.
  timeoutSeconds: 7
livenessProbe:
  httpGet:
    path: /health
    port: 9090
    scheme: HTTP
```

Probe traffic is excluded from request logging and from HTTP spans and metrics, so the `503`
gets no access-log line and no HTTP telemetry. It is not silent, though: whenever a critical
probe fails, `readyCheck` logs its own `Readiness check failed` line at ERROR carrying the
**full** probe error and a `component` field — that is where the Redis host, port and dial
error go now that the response body carries nothing but the verdict (ADR-120). (A failure that
is only the caller
abandoning its own request is logged at WARN instead, so an aborted probe request cannot mint
ERROR lines on an unauthenticated endpoint. A custom `Options.CacheConnector`'s error text is
written to this log verbatim on every failing poll — do not embed a DSN or a password in it.)
Under `cache.critical: true` a cache outage therefore produces one ERROR line per poll per
replica, which is a real volume at `periodSeconds: 10` — alert on it, don't tail it. The
non-critical default has neither that line nor the `503`; it has the `Readiness component
unhealthy` WARN instead, which is rate-floored to once a minute per kind however fast the
orchestrator polls, plus the `app.readiness.status` gauge at `0`. Beyond those, which in-process
signal you get depends on where the probe fails:

- **No pooled instance yet** (boot, or after the instance was evicted or idle-cleaned): the
  probe's lease triggers a fresh connect, and the default connector logs `Creating Redis cache
  instance` (INFO) then `Failed to create Redis cache client` (ERROR). Failed builds are not
  cached, so this repeats on every poll, alongside go-redis's own dial-failure lines.
  `Failed to create Redis cache client` is the most reliable boot-time alert signal, at the
  same per-poll volume as the readiness line above. (A custom `Options.CacheConnector`
  replaces this logging.)
- **Instance already pooled and its `PING` fails** (Redis died after a healthy start): the
  connector logs nothing, and the lease succeeded so `cache.manager.errors` stays flat. Under
  the non-critical default the in-process signals are therefore the
  `db.client.operation.duration` sample described above, the `Readiness component unhealthy`
  WARN, and `app.readiness.status{readiness.kind="cache"}` falling to `0` — this is the outage
  the old `cache: "unhealthy"` body value used to report. Under
  `cache.critical: true` the `Readiness check failed` ERROR line covers it.

Readiness itself stays observable through the external prober either way — the Pod's `READY`
column, the `Unhealthy` kubelet event, `kube_pod_status_ready`. Size
`initialDelaySeconds`/`failureThreshold` against the pre-listen boot window too — see
[startup_defaults.md](startup_defaults.md#messaging-pre-warm-readiness-wait).

## TLS (`cache.redis.tls`)

The Redis client dials plaintext unless `cache.redis.tls.enabled` is true
([ADR-108](adr_108_cache_redis_tls.md)). For a managed endpoint serving a publicly-rooted
certificate the whole configuration is one line — the system trust store verifies the server
and `servername` defaults to `cache.redis.host`:

```yaml
cache:
  redis:
    host: my-cache.example.com
    port: 6379
    tls:
      enabled: true
```

Every other field is optional material, each piece supplied as a PEM file path (`*file`) or a
base64-encoded PEM string (`*value`), never both:

- **Private CA** — `cafile` / `cavalue`. When set it REPLACES the system roots for server
  verification, so a client pinning a private CA can no longer verify public-CA endpoints.
- **Mutual TLS** — `certfile`/`certvalue` plus `keyfile`/`keyvalue`, set together. A log field
  named `keyvalue` is masked by the default log filter, since it carries the private key;
  `certvalue` and `cavalue` are not, being public material
  ([observability.md](observability.md#sensitive-data-filtering)).
- **`servername`** overrides SNI and hostname verification; unset it defaults to
  `cache.redis.host`, which is what a managed endpoint needs.
- **`minversion`** is `"1.2"` (the floor when empty) or `"1.3"`.

Four rules fail closed at startup, in `config.Validate` (the root `cache:` block and every
per-tenant cache alike) and again in `(*redis.Config).Validate()`:

- **Any `tls.*` field while disabled is an ERROR.** Any of the other eight fields set while
  `enabled` is false is a startup error naming `cache.redis.tls.enabled`. This diverges
  deliberately from the server listener, which WARNs on the same shape
  ([ADR-042](adr_042_server_tls.md)): a cache client has no provision-then-flip rollout, and a
  mis-flagged `enabled` otherwise dials plaintext at a TLS-only endpoint and reports a network
  fault.
- **One source per piece.** Setting both `certfile` and `certvalue` (or both `keyfile` and
  `keyvalue`, or both `cafile` and `cavalue`) is an error naming that piece.
- **Cert and key travel together.** A certificate without its key, or a key without its
  certificate, is an error.
- **`minversion` is an allowlist.** Anything outside `""`, `"1.2"` and `"1.3"` is an error
  naming `cache.redis.tls.minversion`.

`enabled: true` with no material at all is valid: system roots, server authentication only.

Beyond those four shape rules, `config.Validate` also LOADS the material it was given: a
`cafile` naming a file that is not there, or a `cavalue` that is not a decodable PEM bundle,
fails at startup with an error naming `cache.redis.tls`. This is worth the filesystem read at
validation time because a per-tenant Redis client is built lazily on first use — without it a
broken bundle boots green and surfaces hours later as a failed request. The dial loads the
material again; the two loads are a startup gate and a use-time one.

**There is no `insecureskipverify` key and no raw `*tls.Config` escape hatch**, by design.
Verification-disabling knobs survive from a staging config into production because nothing
fails when they do, and a cache connection carries session and token material that a
man-in-the-middle would read in clear. Pinning a private CA through `cafile`/`cavalue` is the
supported path for a self-signed or internally-issued endpoint; a local Redis that cannot
serve a certificate should run with `tls.enabled` false rather than with verification off.

## Amazon ElastiCache

ElastiCache gates access with RBAC, not a shared password: the deployment creates a user with
an access string and the client authenticates as that user. `cache.redis.username` carries the
name, `cache.redis.password` the secret, and the two travel as `AUTH <username> <password>`.
IAM authentication (a SigV4 token as the password) is not supported and will not be added: it is
AWS-only and would link the AWS SDK into the framework. Use an RBAC user; ElastiCache lets one
user carry two passwords, so rotation needs no downtime. See `.out-of-scope/elasticache-iam-auth.md`.

```yaml
cache:
  enabled: true
  type: redis
  redis:
    host: my-cache.serverless.use1.cache.amazonaws.com
    port: 6379
    mode: cluster
    username: ""                      # set CACHE_REDIS_USERNAME
    password: ""                      # set CACHE_REDIS_PASSWORD
    keyprefix: orders                 # must match the ACL access string's key pattern
    tls:
      enabled: true
```

- **`mode: cluster` is required for serverless.** The endpoint speaks the cluster protocol only,
  and a single-node client fails on the first `MOVED`. The one address in `cache.redis.host`/
  `port` is the configuration endpoint: the client follows the slot map from it rather than
  needing a node list, so there is no `addrs` key. Everything else about the cache is unchanged —
  the same six `cache.Cache` methods, the same Lua scripts, the same `GetOrSet` semantics.
- **`database` must stay 0 under `mode: cluster`.** A non-zero value is a startup error naming
  both keys. The go-redis cluster client has no database selection, so accepting the pair would
  move the whole keyspace to database 0 silently on the mode flip; the engine may advertise more
  databases, but the client cannot reach them. **Multi-tenant deployments lose the database lever
  with it**: every tenant on one cluster endpoint writes database 0, which is where two standalone
  tenants that never set distinct numbers already are. `cache.redis.keyprefix` is what separates
  them now: a tenant's keys travel as `<prefix>:<tenantID>:<key>`
  ([ADR-117](adr_117_cache_key_namespace_and_cluster_mode.md)), so one cluster endpoint serves many
  tenants without collision. An RBAC access string narrows that namespace rather than standing in
  for it — it scopes by key pattern, and the pattern needs a namespace to select.
- **`poolsize` is per node under cluster, not per deployment.** go-redis applies `PoolSize` to
  each cluster node's own pool, so a value sized against a single server multiplies by the number
  of nodes the slot map discovers. Re-size it when flipping the mode against a sharded endpoint,
  or a provisioned connection limit will be hit at a fraction of the expected load.
- **Keyless commands reach one node, so two startup and probe checks sample rather than verify.**
  `INFO` (the Redis 7.0 version floor, which `GetOrSet`'s `SET NX GET` needs) and `PING`
  (`Health`, and therefore the `/ready` cache probe) carry no key, so the cluster client routes
  each to whichever node it picks. On a serverless endpoint there is one virtual node and the
  distinction is empty. On a sharded cluster, a master still below 7.0 mid-rolling-upgrade can go
  unnoticed at startup and then fail `GetOrSet` for the keys routed to it, and `Health` can report
  green while an entire shard is unreachable.
- **TLS verifies every node against the configuration endpoint's name.** `tls.servername` defaults
  to `cache.redis.host`, and that one name is what every per-node connection the slot map redirects
  to is verified against. A serverless endpoint presents one certificate for that name, so this is
  invisible there; on a self-managed cluster whose node certificates do not also cover the
  configuration endpoint's hostname, those redirected dials fail closed — set `tls.servername`
  accordingly. What an integration test covers is the pinned-name path, against a
  cluster-protocol, TLS-only server: the certificate covers only the pinned `tls.servername`,
  the slot map advertises an address it does not cover, and the redirected dials succeed. The
  fail-closed half is pinned on the standalone fixture instead.
- **`Stats()` reports which mode produced it.** The `mode` key reads `standalone` or `cluster`,
  and it says how to read the rest: under cluster, `redis_info` comes from whichever single node
  answered `INFO` and the `pool_*` counters are the aggregate across every node's pool, replicas
  included (`ClusterClient.PoolStats` accumulates over masters and then over replicas). Under
  standalone both describe the one server.

- **`username` requires `password`; `password` alone selects the default user.** A
  `username` with an empty `password` is refused at startup, naming both keys: go-redis builds
  the AUTH clause only when the password is non-empty, so the name would never reach the wire
  and the connection would run as whatever identity the endpoint gives an unauthenticated
  client — on a stock Redis the `default` user, typically `nopass ~* +@all`. An ACL user
  cannot be reached by name alone, so an ACL deployment gives its user a password. The reverse
  is unchanged: an empty `username` with a password is the legacy `AUTH <password>` form
  against the implicit `default` user. A whitespace-only `username` is refused separately, as
  a typo that no ACL rule could match. `cache/redis/client_acl_integration_test.go`
  proves the pair end to end against a real ACL-gated Redis, standalone and cluster: the
  container disables `default`, so a client with no credentials is refused with `NOAUTH` and a
  wrong one with `WRONGPASS`.
- **`tls.enabled: true` is required, not optional.** ElastiCache serverless serves encrypted
  in transit always, so a plaintext dial is dropped by the endpoint. Mutual TLS is not
  supported there, so leave `certfile`/`keyfile` unset and let the connection verify against
  the system roots.
- **Security groups must allow 6379 and 6380.** The serverless endpoint serves writes and
  strongly consistent reads on 6379, and exposes 6380 as a separate read-optimized endpoint.
  GoBricks dials only the address in `cache.redis.host`/`port`, so all of its own traffic —
  reads included — goes to that one port; the read-from-replica knobs are deliberately not
  exposed, because eventual consistency would break `GetOrSet`. Open both regardless: anything
  else in the deployment that reaches for the reader endpoint fails in ways that look like an
  intermittent cache.

- **The key prefix and the RBAC access string are one decision.** An access string scopes a user
  to key patterns, so a user created with `~orders:* +@all` can touch nothing outside the
  `orders:` namespace — which only works if the client actually writes there. `cache.redis.keyprefix`
  is what puts it there, and the two must match: a prefix of `orders` against `~billing:*` fails
  every command with `NOPERM`, and an access string of `~*` grants the whole shared keyspace back.
  The prefix defaults to `app.name`, so write the access string against that name unless the key
  is set explicitly. Under multi-tenancy the keys are `<prefix>:<tenantID>:…`, which `~<prefix>:*`
  already covers.
- **Narrowing the command set needs grants the method list does not suggest.** Scoping keys
  with `~orders:*` is the easy half; replacing `+@all` is where a working deployment breaks in
  ways that do not look like ACL problems. The `cache.Cache` surface **requires**
  `+ping +get +set +del +eval`, plus, under `mode: cluster`, `+cluster|shards` or `+cluster|slots`;
  deny any of the five and the client fails; deny both cluster subcommands and construction
  fails, because the cluster client reads the slot map before its first `PING`. Grant **both**
  cluster subcommands: go-redis reads the slot map with `CLUSTER SHARDS` and falls back to
  `CLUSTER SLOTS` only when that is refused or its reply is unusable, so a user holding just
  `+cluster|slots` still works but pays the denial cost below, while one holding just
  `+cluster|shards` loses the fallback.
  Both are accepted from the 7.0 floor up and both sit in `@slow`, so `+@slow` or `+@all` already
  covers them. Two further grants are **optional** — `+info` and, on Redis 7.2 and
  later only, `+client|setinfo` — and what each one costs when denied is below. Grant
  `+client|setinfo` only on 7.2+: it names a command that did not exist before, so on the 7.0 and
  7.1 servers this framework still supports, Redis rejects the whole rule with
  `ERR ... Unknown command or category name in ACL` and the ACL never applies. `+command` is not
  needed: go-redis resolves key positions from its built-in command table, which
  `cache/redis` never replaces, and sends no `COMMAND` for any cache operation in either mode.
  A refused `CLUSTER SHARDS` and a refused `CLIENT SETINFO` are the dangerous kind, because
  denying them breaks nothing visible: go-redis sends `CLIENT SETINFO` on every new connection
  (the cache client never sets `DisableIdentity`), and the cluster client asks for
  `CLUSTER SHARDS` on every slot-map load, falling back without remembering the refusal. Loads
  happen, for example, at construction, on the reload a command triggers once the map is 60s old,
  and after a `MOVED` or `ASK`; failure paths such as a node that cannot be dialed or a failover
  schedule one too, so the denials arrive in bursts exactly then.
  What the denial costs is an audit trail, not a log. The server does **not** log it — Redis routes
  every denial to `ACL LOG`, a ring of 128 entries by default,
  so a steady stream of benign denials evicts genuine ACL violations from the only record the
  server keeps of them. `+info` degrades quietly in the other direction: the Redis 7.0 floor
  check fails open when `INFO` is denied, so leaving it out costs the version check rather than the
  cache operations — a deployment that narrows it away stops being told its server is too old for
  `GetOrSet`'s `SET NX GET`, and `Client.Stats` returns the `NOPERM`.
  `cache/redis/client_acl_integration_test.go` drives the set against a real ACL-gated server with
  `+client|setinfo` deliberately withheld — that suite passing is the evidence that the denial costs
  only the `ACL LOG` entry, which never reaches a cache operation — and fails when the server logs
  any other denial for the app user, so a go-redis bump that starts asking for a new command
  surfaces there, rather than in production's `ACL LOG`, whenever one of the operations the suite
  exercises sends it. Two limits follow from the fixture. Redis rejects a command it does not
  implement before the ACL check, so one the open-source server lacks never reaches `ACL LOG`:
  go-redis's `CLIENT MAINT_NOTIFICATIONS` handshake is the standing case, refused and logged only
  on a server that implements it. And the fixture is one node owning every slot, so it never
  redirects: on a cluster that reshards, go-redis sends `ASKING` ahead of the command it retries
  after an `ASK`, which needs `+asking` (read from go-redis, not measured here).
- **A custom `Options.CacheConnector` gets the prefix, and nothing else.** The namespace decorator
  sits above whichever connector is in play, so a consumer-supplied connector's cache is namespaced
  exactly like the framework's own. It owns its own dial, so no field of the resolved cache config
  reaches it: `username`, `password`, `mode`, `database`, `poolsize`, the timeouts and the whole
  `tls` block are the connector's own business. A connector dialing a serverless endpoint must
  therefore speak cluster protocol and authenticate itself.

## Cache Manager Defaults

GoBricks applies production-safe cache manager defaults when cache is configured:

| Setting | Default (single-tenant) | Default (multi-tenant) | Purpose |
| --------- | ------------------------- | ------------------------ | --------- |
| `manager.maxsize` | 100 | `multitenant.limits.tenants` | Maximum tenant cache instances (LRU cap) |
| `manager.idlettl` | 15m | 15m | Close idle cache connections |
| `manager.cleanupinterval` | 5m | 5m | Frequency of idle cache cleanup |

**A negative `maxsize` or `idlettl` is fatal even when the cache is disabled.** `config.Validate`
fills and checks `cache.manager.*` only under `cache.enabled: true`, but the manager is still
constructed for a disabled cache (that is how the readiness probe reaches `not_configured`
rather than `disabled`), and
`cache.NewCacheManager` rejects a negative `maxsize` or `idlettl` — so a disabled cache carrying
one aborts startup ([ADR-054](adr_054_cache_construction_fails_startup.md),
[`[C58.3]`](migrations.md)). Absent and `0` are safe in both states. `cleanupinterval` is the
exception: an enabled cache rejects a negative one at validation, while a disabled cache has the
manager fall back to its 5m default instead of failing. When configured with a logger
(`ManagerConfig.Logger`, which the application wires automatically), the manager WARNs after that
fallback (`cache.manager.cleanupinterval is >= cache.manager.idlettl`) when the effective cleanup
interval is not strictly below `idlettl`, since idle eviction then lags by up to one extra sweep —
the same advisory the database and messaging managers emit.

**Override defaults** in `config.yaml`:

```yaml
cache:
  manager:
    maxsize: 200         # Support more tenants
    idlettl: 30m         # Keep caches longer
    cleanupinterval: 10m # Less frequent cleanup
```

**Evicting one instance.** `application.CacheManager().Remove(key)` closes the instance cached
under `key` (`""` single-tenant, the tenant ID in multi-tenant mode), so the next
`deps.Cache(ctx)` rebuilds it through the connector — after rotating Redis credentials, say. An
idle instance closes before `Remove` returns, and a `Close` failure comes back wrapped (`errors.Is`
still matches the cause); a leased instance closes at its final release instead, an unknown key
is a nil no-op, and after
shutdown `Remove` returns `cache.ErrManagerClosed`. A `deps.Cache(ctx)` still creating its instance
when `Remove` runs is delivered that instance but the pool never caches it — it closes at the
final lease release — so the next `Get` dials again with the connector's current config.
`CacheManager.Stats().Removals` counts every `Remove` that detached a cached instance or
invalidated an in-flight create. It has no instrument of its own and, since ADR-120, no place
on `/ready` either — read it as `removals` under `data.components.cache.details` on
`/_sys/health-debug`.

### Sizing `maxsize` for multi-tenant deployments

`maxsize` is an LRU cap, not a per-tenant guarantee. When more tenants are active than `maxsize`, every request that targets a not-currently-cached tenant evicts the least-recently-used instance and recreates a fresh one — **eviction thrash** that silently degrades latency (each miss pays the full connect cost) without any error.

Size the pool to hold every concurrently-active tenant: set `cache.manager.maxsize` (and `multitenant.limits.tenants`) to at least the number of tenants you expect to serve simultaneously. An **unset** `cache.manager.maxsize` in multi-tenant mode auto-scales the pool to `multitenant.limits.tenants` — which itself defaults to 100, so fleets above that must raise `limits.tenants` too; an explicit value pins a fixed size in both modes. For **statically-configured** tenants (`multitenant.tenants`), the framework counts them at startup and emits a **WARN** when the pool's `maxsize` is below the configured tenant count, so under-provisioning is visible in logs. For **dynamic** tenant sources the count is unknown at startup, so no warning can be emitted — size `maxsize` against your expected fleet manually.

> Eviction closes the evicted instance **outside** the manager lock, so a slow `Close()` on an evicted tenant never blocks concurrent `Get()` calls for other tenants. It does, however, still incur a recreate on the next request for the evicted tenant.
>
> An instance that is **still in use** when evicted (held by an in-flight request, message, or job) is detached immediately but its `Close()` is **deferred until the last borrower releases its lease** — so an in-use cache is never closed under an active caller ([ADR-032](adr_032_lease_refcount_tenant_handles.md), the M3 fix). The lease is reference-counted by `CacheManager` and released by the framework at each request/message/job boundary; **application code is unchanged** (`deps.Cache(ctx)` keeps its `(Cache, error)` signature). Direct callers of `CacheManager.Get` see a new `ReleaseFunc` third return — see [migrations.md](migrations.md).
>
> A per-tenant cache that fails to resolve reports which tenant failed: `ConfigError.Field` reads `multitenant.tenants.<id>.cache.<leaf>` at the runtime door as it already did at startup — or the bare `multitenant.tenants.<id>.cache` where the failure names no leaf, as a nil config and a disabled cache do, and the remediation hint names that tenant's own key rather than the root `CACHE_*` variable ([C61.24](migrations.md), ADR-076). Match the family, not `cache.redis.host` by equality.

---

For comprehensive code-snippet examples (cache operations, multi-tenant patterns, testing), see [llms.txt](../llms.txt).
