# Context Deadlines & Timeouts

> **Mental model:** GoBricks treats `context.Context` as the primary carrier of deadlines and cancellation. The framework configures timeouts at every external boundary — HTTP server, HTTP client, database pool, AMQP, Redis, observability exporter, startup — and lets those deadlines propagate through the call stack. Inside business logic, **the default is to use the inherited deadline**: do not introduce new timeouts unless you have a specific reason to *shorten* what's already in flight (or, rarely, to *detach* from the request lifecycle for fire-and-forget work).

## Where deadlines come from

Every operation that crosses an external boundary already has a configured timeout. Module authors do not need to wrap these themselves. The table below covers timeouts that shape **runtime, request-scoped behavior** — the budgets your handler context observes:

| Boundary | Config key | Default | Notes |
| --- | --- | --- | --- |
| HTTP request handler (deadline applied to `c.Request().Context()`) | `server.timeout.middleware` | **5s** | Set by the framework's `Timeout` middleware. This is the budget every handler inherits. |
| HTTP server read | `server.timeout.read` | 15s | Time to read the request body |
| HTTP server write | `server.timeout.write` | 30s | Time to write the response (must exceed `middleware`) |
| HTTP server idle | `server.timeout.idle` | 75s | Keep-alive idle; a zero takes the default and a negative fails startup ([ADR-154](adr_154_server_idle_timeout_zero_takes_default.md)). Keep it above the upstream idle of any L7 proxy in front (AWS ALB and ingress-nginx: 60s) and below the flow idle of an L4 load balancer (AWS NLB: 350s) — see [troubleshooting.md](troubleshooting.md#alb-httpcode_elb_502_count-with-zero-target-5xx) |
| HTTP server graceful shutdown | `server.timeout.shutdown` | 10s | Drain inflight requests on SIGTERM; WebSocket connections drain in the same budget ([websocket.md](websocket.md#shutdown)) |
| WebSocket session call | `server.timeout.middleware` | **5s** | Each `Receive` or `Poll` has the whole of it; the opening request's deadline does not apply |
| WebSocket write | `websocket.timeout.write` | 5s | Sending one message; `5s` is also the maximum |
| Outbound HTTP client | `httpclient.NewBuilder(...).WithTimeout(d)` | 30s | Per-request timeout on the underlying `http.Client` |
| Cache (Redis) dial / read / write | `cache.redis.{dialtimeout,readtimeout,writetimeout}` | 5s / 3s / 3s | Per-operation socket timeouts |
| AMQP publish readiness pre-flight | `messaging.reconnect.readytimeout` | 5s | Context-aware wait for a cold/reconnecting client to become ready; runs before the first attempt (and its confirmation wait) begins, and again, under its own 5s, in any attempt that finds the client between channels — see [messaging.md](messaging.md#cold-client-readiness-pre-flight-reconnectreadytimeout) |
| Messaging publisher pre-warm (startup) | `messaging.reconnect.readytimeout` | 5s | Single-tenant startup waits for the pre-warmed publisher to report ready, reusing the same key and budget; WARN and continue on timeout — never fails startup. See [startup_defaults.md](startup_defaults.md#messaging-pre-warm-readiness-wait) |
| AMQP publish (call bound) | `readytimeout + maxpublishattempts × (readytimeout + connectiontimeout)`, unless `messaging.publishtimeout` caps it | **150s warm / 180s ceiling** | Timeout-path worst case of one `Publisher[T].Publish` at default backoffs: 5 × 30s confirmation waits (warm client; pre-flight is ~0) plus up to 5s `messaging.reconnect.readytimeout` when the client is cold or reconnecting, and up to 5s more for each attempt that finds the client not ready again. Each attempt's ACK/NACK wait is `messaging.reconnect.connectiontimeout` (30s). A raised `reconnect.resenddelay` can stretch the publish-error path. The figures leave out time queued for the client's publish slot behind another publisher, and the socket write; `messaging.publishtimeout` or the caller's deadline bounds the wait for the slot — see [messaging.md](messaging.md#bounded-publish-retries-reconnectmaxpublishattempts). Connection dial uses `amqp091-go`'s `amqp.Dial` (its own ~30s TCP+handshake timeout), not this key. |
| AMQP publish aggregate bound | `messaging.publishtimeout` | **unset (unbounded)** | Opt-in ceiling on one whole publish — readiness pre-flight plus the entire retry loop — applied as a derived context deadline, so the effective bound is the shorter of it and the caller's deadline. Unset or 0 reproduces the row above exactly. Startup refuses a value below `readytimeout + connectiontimeout` (it could truncate a healthy first attempt into a false failure) and any negative value. A value below `maxpublishattempts × connectiontimeout` deliberately lowers the effective retry count. It bounds **waiting** — the readiness pre-flight, the serialized publish slot, and the retry loop's confirmation and backoff waits, all observed under the context — never an in-flight socket write, so a broker that stops reading holds only the one publish already inside the write past the bound, not the publishers queued behind it. See [messaging.md](messaging.md#aggregate-publish-bound-publishtimeout). |
| Scheduler — slow job warning | `scheduler.timeout.slowjob` | 25s | Logs WARN if a job exceeds this; does not cancel |
| Scheduler — graceful shutdown | `scheduler.timeout.shutdown` | 30s | Wait for in-flight jobs on shutdown |
| Observability export | `observability.trace.export.timeout`, `observability.metrics.export.timeout`, `observability.logs.export.timeout` | 10s / 60s (see note) | One SDK export, and the gRPC exporters' export deadline; one key per signal, no global override ([observability.md](observability.md#export-timeouts)) |
| Observability export attempt | `observability.trace.export.attempt.timeout`, `observability.metrics.export.attempt.timeout`, `observability.logs.export.attempt.timeout` | 10s | Each OTLP/HTTP attempt; replaces `OTEL_EXPORTER_OTLP_*TIMEOUT` on HTTP; gRPC ignores it ([observability.md](observability.md#export-timeouts)) |
| Observability shutdown | `observability.shutdown.timeout` | 5s | Bounds the observability teardown in `App.Shutdown` ([observability.md](observability.md#export-timeouts)) |

> **The export-timeout default is gated on `observability.environment`, not `app.env`.** It is a separate key that defaults to `development` and is never derived from the application environment, so a deployment running `app.env: production` against a remote OTLP collector still gets the 10s default unless it sets `observability.environment` explicitly. The default is 10s when `observability.environment` is `development` **or** the signal's endpoint is `stdout`, and 60s otherwise (`observability/config.go`: `applyTraceBatchDefaults`, `applyMetricsDefaults`, `applyLogsBatchDefaults`). At shutdown the observability teardown, final exports included, is bounded by `observability.shutdown.timeout`, which `server.timeout.shutdown` caps (two metric cases can hold it longer: [observability.md](observability.md#export-timeouts)); the teardown is best-effort, so a lost export is never an error from `App.Run()`. To keep a final export that needs longer, raise `observability.shutdown.timeout`; [observability.md](observability.md#export-timeouts) says how to size it and where each lost export is reported ([ADR-029](adr_029_graceful_shutdown_order.md) amendment).

**Boundary maintenance / pool hygiene timeouts** — connection lifetime caps, idle eviction TTLs, and reconnect backoff caps don't propagate as deadlines on a request `ctx`. They live in the per-component reference docs: see [database.md](database.md) (`pool.idle.time`, `pool.lifetime.max`, `pool.keepalive.interval`), [cache.md](cache.md) (`manager.idlettl`), [messaging.md](messaging.md) (`reconnect.maxdelay`, `publisher.idlettl`), [outbox.md](outbox.md), and [startup_defaults.md](startup_defaults.md).

## The default pattern: do nothing

Inside a handler, the request context already carries a 5-second deadline (the configured `server.timeout.middleware`). The deadline propagates through every operation that takes a `context.Context`:

```go
func (h *Handler) getOrder(req GetOrderReq, ctx server.HandlerContext) (server.Result[Order], server.IAPIError) {
    reqCtx := ctx.RequestContext()  // inherits the 5s deadline

    // Each call below observes the inherited deadline — no manual wrapping needed:
    if c, cErr := h.getCache(reqCtx); cErr == nil {              // Redis dial/read/write
        _, _ = c.Get(reqCtx, fmt.Sprintf("order:%d", req.ID))
    }
    order, err := h.svc.FindByID(reqCtx, req.ID)                 // DB query
    if err != nil {
        return server.Result[Order]{}, server.NewInternalServerError(err.Error())
    }
    _, _ = h.pricingClient.Get(reqCtx, order.SKU)                // outbound HTTP

    return server.NewResult(http.StatusOK, order), nil
}
```

When the deadline fires, every in-flight operation observes `ctx.Done()` and returns `context.DeadlineExceeded` — the framework's central error handler then surfaces a `503` envelope. Wrapping any of those calls with another `context.WithTimeout` would either be redundant (same duration) or would *shorten* the already-tight 5s budget, which is rarely what you want by default.

## When to shorten the inherited deadline

The legitimate use case is when one sub-operation should fail fast so the rest of the request budget can do something else. The canonical example is a cache-then-DB lookup, where the cache check should be capped tightly so a Redis hiccup doesn't burn the whole 5s budget. `cache.LoadThrough[T]` is that pattern as a mechanism — the cache leg is bounded from `ctx`, the origin runs on `ctx` itself, the write-back is detached — so this is the call to write:

```go
func (s *UserService) Get(ctx context.Context, id int64) (*User, error) {
    c, err := s.getCache(ctx)
    if err != nil {
        return s.queryDatabase(ctx, id)
    }
    // Cache leg capped at 200ms; the DB query keeps the rest of the request budget (~4.8s).
    return cache.LoadThrough(ctx, c, fmt.Sprintf("user:%d", id), 5*time.Minute,
        func(ctx context.Context) (*User, error) { return s.queryDatabase(ctx, id) },
        cache.WithCacheTimeout(200*time.Millisecond))
}
```

Under the hood that is the shortening this section describes, and the shape to reproduce when a sub-operation has no such helper:

```go
// Cap the cache lookup at 200ms; if Redis is slow we'd rather fall through to DB.
cacheCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
defer cancel()
if data, err := c.Get(cacheCtx, key); err == nil {
    // A decode failure is a miss too — an entry written before a schema change
    // must not fail the request.
    if u, derr := cache.Unmarshal[*User](data); derr == nil {
        return u, nil
    }
}
return s.queryDatabase(ctx, id) // the ORIGINAL ctx, never cacheCtx
```

See [cache.md#load-through-reads](cache.md#load-through-reads) for the full contract.

Recommended budgets when shortening (these are *upper bounds*, not floors):

| Operation | Recommended cap | Rationale |
| --- | --- | --- |
| Hot-path cache lookup before DB fallback | **200–500 ms** | If Redis is slow, fall through fast |
| Idempotency-key check / dedup lookup | **100–300 ms** | Short by design; fall through to actual work on miss |
| Optional enrichment (recommendations, A/B flags) | **500 ms – 1 s** | Best-effort augmentation; degrade on timeout |
| Internal HTTP RPC to a known-fast service | **1–2 s** | Tighter than the default 30s on `httpclient.WithTimeout` |
| External partner API (e.g. payments, KYC) | **5–10 s** | Use the default `httpclient` timeout; tune per partner SLA |
| Background job step inside a scheduler `Executor` | **per-job** | Scheduler doesn't cancel slow jobs — it logs at `slowjob` (25s) and reports duration. Apply your own deadline if the step has a known SLO. Size a publish step against the real AMQP call bound (`readytimeout + maxpublishattempts × (readytimeout + connectiontimeout)` — 150s warm / 180s ceiling at defaults, waiting for the publish slot excluded), not the 30s per-attempt confirmation wait; see [messaging.md](messaging.md#bounded-publish-retries-reconnectmaxpublishattempts). Deadline-free scheduler jobs are exactly what `messaging.publishtimeout` exists for: setting it bounds every publish deployment-wide, without each job having to derive its own deadline. |

**Always pair `context.WithTimeout` with `defer cancel()`** — the linter (`govet`/`lostcancel`) will flag missing cancels, but the discipline matters because leaked cancel functions hold context references and can prevent goroutines from exiting.

## When to detach from the request lifecycle

For fire-and-forget background work that must outlive the request (e.g. sending a webhook from a handler that's returning 202 Accepted), use `context.WithoutCancel` (Go 1.21+) to inherit context *values* — trace IDs, tenant ID, logger — while *severing* the parent's cancellation/deadline:

```go
func (h *Handler) acceptJob(req JobReq, ctx server.HandlerContext) (server.Result[Receipt], server.IAPIError) {
    reqCtx := ctx.RequestContext()

    bgCtx := context.WithoutCancel(reqCtx)              // inherits values, sheds deadline
    bgCtx, cancel := context.WithTimeout(bgCtx, 30*time.Second)  // re-apply a budget

    go func() {
        defer cancel()
        if err := h.worker.Process(bgCtx, req); err != nil {
            h.logger.WithContext(bgCtx).Error().Err(err).Msg("background job failed")
        }
    }()

    return server.Accepted(Receipt{ID: req.ID}), nil
}
```

**Why not `context.Background()`?** It severs *everything* — trace ID, tenant ID, request ID, custom logger fields. The job's logs and spans become unattributable. `context.WithoutCancel` is almost always the right tool for "outlive the request, keep the context values."

**The exception is work that outlives the request and then serves others.** `WithoutCancel` suits a job that belongs to the request that spawned it: the webhook above is that request's work, so its logs and spans should carry the request's trace and tenant. It is the wrong root for something long-lived that later handles unrelated work, such as a message consumer, a worker pool or a cache refresher: every later unit of work would run under the first caller's trace, tenant and identity. Start those from `context.Background()`, set only the values that belong to the worker itself, and let each unit of work establish its own. The framework's consumers do exactly that ([ADR-198](adr_198_consumer_context_root.md)).

For scheduler jobs, the `JobContext` passed to `Executor.Execute` carries a context that lives for the job's run and is cancelled on scheduler graceful shutdown (`scheduler.timeout.shutdown`). Jobs SHOULD honor `ctx.Done()` so a SIGTERM doesn't get blocked by a slow job.

## Common pitfalls

| Pitfall | Symptom | Fix |
| --- | --- | --- |
| Forgetting `defer cancel()` on `context.WithTimeout` | `lostcancel` lint failure; goroutine leaks under load | Always pair `cancel` with `defer` on the next line |
| Calling `context.Background()` mid-handler | Logs and spans missing trace/tenant attribution; broken trace tree | Use the inherited `ctx` or `context.WithoutCancel(ctx)` |
| Wrapping with timeout *longer* than the inherited deadline | The longer timeout is silently ignored — the parent's earlier deadline still fires | Don't wrap; the inherited deadline is the cap. If you need longer, see "detach" above |
| Long loops without `ctx.Err()` checks | Handler keeps running after deadline fires; wasted CPU; eventual `503` from middleware | Check `ctx.Err()` (or `select { case <-ctx.Done(): return ctx.Err(); default: }`) at every iteration boundary in long loops |

## Why context-only timeouts (not `http.TimeoutHandler`)

GoBricks' [`server.Timeout`](../server/timeout.go) middleware applies a deadline by wrapping `c.Request().Context()` with `context.WithTimeout` — it does **not** swap the response writer the way Echo's stock `middleware.TimeoutWithConfig` (which wraps `net/http.TimeoutHandler`) would. The trade-off is deliberate: the response-writer swap invalidates `c.Response()` mid-handler, which in turn panics any logging/observability middleware that reads response headers or status. Context-only timeouts let the handler observe cancellation via `ctx.Done()` while keeping the response object valid; the framework's central error handler then renders a standardized 503 envelope.
