# WebSocket Routes

`websocket.Handle` serves long-lived connections to native clients such as phones. The framework
owns the connection; a module says what to send ([ADR-203](adr_203_websocket_routes.md)).

## Writing a session

```go
func (m *Module) RegisterRoutes(hr *server.HandlerRegistry, r server.RouteRegistrar) {
	websocket.Handle(hr, r, "/live/:deviceID", websocket.Options{PollInterval: 5 * time.Second}, m.open)
}

// open runs before the upgrade, so a refusal is an ordinary HTTP answer.
func (m *Module) open(ctx server.HandlerContext) (websocket.Session, server.IAPIError) {
	device := ctx.Param("deviceID") // copy what you need: ctx is reused once open returns
	if !m.known(ctx.RequestContext(), device) {
		return nil, server.NewForbiddenError("unknown device")
	}
	return &session{m: m, device: device}, nil
}

type session struct {
	m      *Module
	device string
}

// Receive handles one message from the client.
func (s *session) Receive(ctx context.Context, text string) ([]string, error) {
	return nil, s.m.acknowledge(ctx, s.device, text)
}

// Poll returns what the client has not been sent yet.
func (s *session) Poll(ctx context.Context) ([]string, error) {
	return s.m.pending(ctx, s.device) // calls s.m.deps.DB(ctx)
}
```

- The framework runs **one call at a time** per connection, so a session's fields need no lock.
- Each call has its own deadline (`server.timeout.middleware`), its own trace, and its own database,
  cache and messaging handles. They are released **before** the returned texts are sent, so a slow
  client never holds a database connection.
- `Poll` runs as soon as the client connects, then about every `PollInterval`, counted from the end
  of the last poll. The second poll comes at a random moment within the interval, so clients that
  reconnect together do not poll together. Every connection polls: 5,000 clients at 5s are 1,000
  calls a second.
- `Open` authenticates once, and a connection can outlive the credential it was opened with. Copy
  the expiry (`auth.Principal.ExpiresAt`) into the session, and return `websocket.ErrClose` once it
  has passed.
- Sending is not delivery. A client can vanish after a text is written, so have it acknowledge.
- A device that connects twice has two connections and two sessions.

Test a session by calling `Receive` and `Poll`; no socket is needed.

A test that registers routes needs a real server's registrar: `Handle` panics when it is given a
fake `RouteRegistrar` or a wrapper around one. The server is never started, so nothing listens.

```go
start := server.DefaultRouteRegistry.Count()
m.RegisterRoutes(server.NewHandlerRegistry(cfg), server.New(cfg, log).ModuleGroup())
routes := server.DefaultRouteRegistry.Routes()[start:]
```

## Errors

| What the session does | What happens |
| --- | --- |
| returns an error | Logged and counted. The connection stays open and the next poll is the retry. The texts beside it are not sent, and a failed `Receive` is not repeated. |
| returns `websocket.ErrClose`, wrapped or not | The texts beside it are sent, then the client sees `1000`. |
| returns a text that is not UTF-8 | That text is skipped and logged as an error, without its content. |
| panics | That connection closes with `1011`. The log names the panic's type, never its value. |

## Limits and timeouts

| Key | Default | Meaning |
| --- | --- | --- |
| `websocket.maxconnections` | `5000` | Connections per replica, across every route. One more gets `503`. |
| `websocket.maxconnectionspertenant` | `0` (off) | Connections per tenant and replica. One more gets `429`. |
| `websocket.maxmessagebytes` | `65536` | Largest message from a client. A larger one closes with `1009`. |
| `websocket.pinginterval` | `30s` | Server ping interval. Keep it under every proxy's idle timeout. |
| `websocket.timeout.write` | `5s` | Longest a client may take to accept one message. `5s` is also the maximum. |

A client is dropped when nothing at all is heard from it for a whole interval after a ping, so
within two intervals of going silent. One that is still sending or taking a long message is not
silent. HTTP timeouts do not apply once connected, and the route takes the group's middleware and
rate limits at the handshake only. An idle connection holds about 32 KiB.

## Shutdown

`Server.Shutdown` refuses new connections and closes the open ones with `1001`, evenly over the
first half of `server.timeout.shutdown`: clients that lose their connection together come back
together. Each is served until its turn and finishes the call it is running. What that call
returned has one `websocket.timeout.write` in all to be sent, and a client that does not answer the
close is dropped after 1s. A call that starts just before its connection's turn can therefore take the rest of the
default 10s budget: raise `server.timeout.shutdown` when calls are slow.

## Browsers

A page served from another origin is refused with `403`, and no setting allows it. A native client
sends no `Origin` header and is accepted. Only text messages are supported: a binary one closes
with `1003`.

## Telemetry

| Metric | Type | Attributes besides `http.route` |
| --- | --- | --- |
| `websocket.server.active_connections` | up-down counter | |
| `websocket.server.connection.duration` | histogram, s | `websocket.close.reason` |
| `websocket.server.messages` | counter | `network.io.direction` (`receive`, `transmit`) |
| `websocket.server.call.duration` | histogram, s | `websocket.operation` (`receive`, `poll`), `error.type` |

Close reasons: `client_closed`, `connection_lost`, `ping_timeout`, `write_failed`,
`message_too_big`, `binary_message`, `invalid_text`, `session_closed`, `panic`, `shutdown`. Tenants
are not an attribute, because each would multiply every route's series.

Each call is a trace of its own, `receive <route>` or `poll <route>`, linked to the request that
opened the connection. One log line is written when a connection closes and one for each failed
call; message contents are never logged by the framework, but an error's text is, so keep payloads
out of it.
