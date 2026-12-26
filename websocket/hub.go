package websocket

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	ws "github.com/coder/websocket"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/upgrade"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	"github.com/gaborage/go-bricks/server"
)

// hub admits every connection of one Server against websocket.*.
type hub struct {
	cfg         config.WebSocketConfig
	callTimeout time.Duration
	log         logger.Logger

	mu       sync.Mutex
	open     int                // connections admitted and not yet released
	tenants  map[string]int     // the same, per tenant
	conns    map[*conn]struct{} // those past their upgrade
	draining bool
	empty    chan struct{} // closed once draining and nothing is open
}

func newHub(env upgrade.Env) *hub {
	cfg := env.Config.WebSocket
	if cfg.MaxConnections <= 0 || cfg.MaxMessageBytes <= 0 || cfg.PingInterval <= 0 || cfg.Timeout.Write <= 0 ||
		env.Config.Server.Timeout.Middleware <= 0 {
		panic("websocket: the config was not validated; call config.Validate first")
	}
	return &hub{
		cfg:         cfg,
		callTimeout: env.Config.Server.Timeout.Middleware,
		log:         env.Logger,
		tenants:     make(map[string]int),
		conns:       make(map[*conn]struct{}),
		empty:       make(chan struct{}),
	}
}

// Drain implements upgrade.Drainer. It closes the connections evenly across the first half of
// ctx's budget, because clients that lose their connection together come back together. Each
// one is served until its turn, and finishes the call it is running. Once ctx ends, Drain
// cancels the calls still running and returns ctx's error.
func (h *hub) Drain(ctx context.Context) error {
	h.mu.Lock()
	if !h.draining {
		h.draining = true
		if h.open == 0 {
			close(h.empty)
		}
	}
	conns := slices.Collect(maps.Keys(h.conns))
	h.mu.Unlock()

	h.closeSpread(ctx, conns)
	select {
	case <-h.empty:
		return nil
	case <-ctx.Done():
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		c.abort()
	}
	return fmt.Errorf("websocket: %d connections did not close in time: %w", h.open, ctx.Err())
}

// closeSpread ends conns one by one across the first half of ctx's budget; it stops waiting once
// ctx has ended or none is left open. Each has its own due time, so that late wake-ups do not add
// up over thousands of them.
func (h *hub) closeSpread(ctx context.Context, conns []*conn) {
	start := time.Now()
	var window time.Duration
	if deadline, ok := ctx.Deadline(); ok {
		window = max(0, deadline.Sub(start)/2)
	}
	next := time.NewTimer(0)
	defer next.Stop()
	for i, c := range conns {
		next.Reset(time.Until(start.Add(window * time.Duration(i) / time.Duration(len(conns)))))
		select {
		case <-next.C:
		case <-ctx.Done():
		case <-h.empty:
			return
		}
		c.end(errShutdown)
	}
}

// track adds an upgraded connection, or ends it at once when the hub is already draining.
func (h *hub) track(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.conns[c] = struct{}{}
	if h.draining {
		c.end(errShutdown)
	}
}

// admit takes a slot for tenant, "" when the request has none.
func (h *hub) admit(tenant string) server.IAPIError {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining {
		return server.NewServiceUnavailableError("The server is shutting down")
	}
	if h.open >= h.cfg.MaxConnections {
		return server.NewServiceUnavailableError("Too many open connections")
	}
	if tenant != "" {
		if limit := h.cfg.MaxConnectionsPerTenant; limit > 0 && h.tenants[tenant] >= limit {
			return server.NewTooManyRequestsError("Too many open connections")
		}
		h.tenants[tenant]++
	}
	h.open++
	return nil
}

// release returns tenant's slot, and forgets c, nil when the request was refused after admit.
func (h *hub) release(tenant string, c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.conns, c)
	h.open--
	if h.draining && h.open == 0 {
		close(h.empty)
	}
	if tenant == "" {
		return
	}
	h.tenants[tenant]--
	if h.tenants[tenant] == 0 {
		delete(h.tenants, tenant)
	}
}

// accept answers one request: it refuses it, or upgrades it and serves the connection on a
// goroutine of its own.
func (h *hub) accept(ctx server.HandlerContext, route string, opts Options, open Open) server.IAPIError {
	reqCtx := ctx.RequestContext()
	tenant, _ := multitenant.GetTenant(reqCtx)
	if refusal := h.admit(tenant); refusal != nil {
		return refusal
	}
	serving := false
	defer func() { // a panicking Open unwinds through here
		if !serving {
			h.release(tenant, nil)
		}
	}()

	session, refusal := open(ctx)
	if refusal != nil {
		return refusal
	}
	if session == nil {
		return server.NewInternalServerError("The connection has no session")
	}
	// Accept answers a request it refuses: one that is not a WebSocket handshake, or a browser
	// page from another origin.
	w := &tap{ResponseWriter: ctx.ResponseWriter()}
	raw, err := ws.Accept(w, ctx.Request(), nil)
	if err != nil {
		return nil
	}
	raw.SetReadLimit(h.cfg.MaxMessageBytes)
	c := newConn(reqCtx, h, raw, w.wire, session, route)
	h.track(c)
	serving = true
	go func() {
		defer h.release(tenant, c)
		c.serve(opts.PollInterval)
	}()
	return nil
}
