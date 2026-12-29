# ADR-203: WebSocket Routes Run by the Framework

**Status:** Accepted
**Date:** 2026-12-26
**Breaking:** only for a service that already keeps settings of its own under a top-level `websocket` key, which now belongs to the framework
**Related:** [ADR-032](adr_032_lease_refcount_tenant_handles.md) (lease scopes) · [ADR-034](adr_034_echo_boundary_types.md) (no engine type on the surface) · [ADR-081](adr_081_recovered_panic_values_reported_by_type.md) (panics by type) · [ADR-168](adr_168_framework_route_roots_reserved.md) (route attribution)

## Context

Services that replace an older backend inherit its clients, and some of those are installed native
apps that speak WebSocket and cannot be changed with the server. A module that adds a WebSocket by
hand meets problems it cannot fix from its side:

- The gzip middleware holds the `101` back from a client that sends `Accept-Encoding: gzip`.
- `server.timeout.middleware` cancels the request context, and every socket under it, within seconds.
- `http.Server.Shutdown` does not track a hijacked connection: it returns with sockets still served.
- The request's lease scope ends with the request, so a tenant database borrowed on the socket can
  be evicted and closed while in use (ADR-032).

## Decision

1. **The framework runs the loop.** A module supplies a `Session` with `Receive` and `Poll`, both
   returning the texts to send. The framework makes one call at a time per connection. Each call is
   a unit of work: a deadline of `server.timeout.middleware`, its own trace linked to the opening
   request, and a lease scope released before anything is sent.
2. **`Open` runs before the upgrade.** A refusal is the standard error envelope. Route-group
   middleware and tenant resolution have already run.
3. **An error keeps the connection.** It is logged and counted; the next poll is the retry. Closing
   on an error would turn a database outage into a reconnect storm. `ErrClose` ends the connection
   normally; a panic ends it with `1011`.
4. **A call that started finishes.** A client that sends and leaves does not cancel it. Only a
   shutdown whose budget is spent does.
5. **Limits refuse before the upgrade:** `503` for the replica, `429` for a tenant. The tenant limit
   is off by default, because a guessed number would lock out the largest tenant.
6. **The server pings**, every 30s by default, since a client's own pings may be too rare for a
   proxy's idle timeout. A client is dropped when nothing is heard from it for a whole interval
   after a ping. A missing pong alone proves little: a client cannot send one inside a message it
   is still uploading, nor see a ping queued behind a message it is still downloading.
7. **Backpressure, not queues.** At most one message waits while the Session works. A client that
   does not take a message within `websocket.timeout.write` is dropped.
8. **Shutdown drains.** `Server.Shutdown` drains upgraded connections beside its HTTP requests,
   through `internal/upgrade`. Closes are spread evenly over the first half of the budget, because
   clients that lose their connection together return together.
9. **Browsers from another origin are refused**, with no setting to allow them.
10. **Tenants are not a metric attribute.** Each would multiply every route's series.

The library is `github.com/coder/websocket`: context-first and without dependencies of its own. No
type of it is on the public surface.

## Alternatives considered

- **The module runs the loop** on a `Conn` with `Send` and `Messages`. It allows sending at any
  moment, but every module must then get pings, leases, shutdown and slow clients right, and its
  tests need a socket.
- **Fix gzip and shutdown, document a recipe.** The smallest change, and the same burden on modules.
- **Server-Sent Events.** Simpler, but a client that already speaks WebSocket cannot use it.

## Consequences

- A module can send only when it is polled or has received a message. Delivery is as late as
  `Options.PollInterval`, and each connection costs one call per interval.
- `Server.Shutdown` returns an error when connections outlive its context.
- Each connection holds three goroutines, about 32 KiB when idle.
- Left out: binary messages, compression, subprotocols, topics, delivery between replicas, and
  recognizing that two connections are the same device.
