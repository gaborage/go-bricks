// Package websocket serves WebSocket routes to native clients such as phones.
//
// A module implements Session and registers it with Handle. The framework owns the connection:
// it reads, writes, pings and closes it, and calls the Session one call at a time, each call
// with its own deadline and its own database, cache and messaging handles, released before
// anything is sent. A slow client therefore never holds a database connection.
package websocket

import (
	"context"
	"errors"
	"time"

	"github.com/gaborage/go-bricks/internal/upgrade"
	"github.com/gaborage/go-bricks/server"
)

// ErrClose ends the connection when a Session method returns it, wrapped or not: the texts
// returned beside it are sent, then the client sees a normal closure (1000).
var ErrClose = errors.New("websocket: close the connection")

// Session is one client's connection as the module sees it. The framework never runs two calls
// on one Session at a time, so its fields need no lock.
//
// Both methods return the texts to send, in order. ctx carries the tenant and values of the
// request that opened the connection, and expires after server.timeout.middleware. An error is
// logged and counted and the connection stays open: the next Poll is the retry, while the
// message a failed Receive was given is not delivered again. Return ErrClose when the session
// cannot go on without it. A panic closes the connection.
type Session interface {
	// Receive handles one message from the client.
	Receive(ctx context.Context, text string) ([]string, error)
	// Poll looks for messages the client has not been sent. It runs as soon as the client
	// connects, then about every Options.PollInterval, counted from the end of the last Poll.
	Poll(ctx context.Context) ([]string, error)
}

// Open authenticates the request and builds the client's Session, before the upgrade: a refusal
// is an ordinary HTTP answer. The HandlerContext is reused once Open returns, so copy what the
// Session needs out of it, and never keep it. The credential is not checked again: a Session that
// must end with it compares its expiry and returns ErrClose.
type Open func(ctx server.HandlerContext) (Session, server.IAPIError)

// Options configures one route.
type Options struct {
	// PollInterval is how often each connected client's Session is polled. Every connection
	// polls, so 5000 clients at 5s are 1000 calls a second. Required.
	PollInterval time.Duration
}

// Handle registers a GET route at path that upgrades to a WebSocket. Call it from
// RegisterRoutes. websocket.* bounds every such route together; past a limit a client is
// refused with 503 (the replica is full) or 429 (its tenant is).
//
// It panics when open is nil or opts.PollInterval is not positive, as any misregistered route does,
// and when r is a fake or a wrapper: a test passes server.New(cfg, log).ModuleGroup().
func Handle(hr *server.HandlerRegistry, r server.RouteRegistrar, path string, opts Options, open Open) {
	if open == nil {
		panic("websocket: Handle " + path + " needs an Open function")
	}
	if opts.PollInterval <= 0 {
		panic("websocket: Handle " + path + " needs a positive Options.PollInterval")
	}
	route := r.FullPath(path)
	server.AddUpgrade(upgrade.Mint(), hr, r, path, open, newHub, func(h *hub, ctx server.HandlerContext) server.IAPIError {
		return h.accept(ctx, route, opts, open)
	})
}
