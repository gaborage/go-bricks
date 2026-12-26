package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/internal/upgrade"
)

// AddUpgrade registers a GET route whose handler takes the request's connection over: serve
// returns nil once it has, or refuses while the request is still an ordinary HTTP exchange, and
// the refusal is answered in the standard error envelope. It is for package websocket; consumers
// call websocket.Handle. The Server holds one hub across these routes, made by build on the
// first call, and Shutdown drains it. owner is the module function the route is attributed to:
// admission decides by its package who may register under a framework route root (ADR-168), and
// the handler here is always the framework's.
//
// It panics when tok was not minted, and when r is not a registrar a Server handed out.
func AddUpgrade[H upgrade.Drainer](tok upgrade.Token, hr *HandlerRegistry, r RouteRegistrar, path string, owner any,
	build func(upgrade.Env) H, serve func(H, HandlerContext) IAPIError,
) {
	if !tok.Minted() {
		panic("server: AddUpgrade is framework-internal; register with websocket.Handle")
	}
	rg, ok := r.(*routeGroup)
	if !ok || rg.admission == nil {
		panic("server: an upgrade route needs the RouteRegistrar the framework passes to RegisterRoutes, not a wrapper around it")
	}
	hub := hubOf(rg.admission, func() H {
		return build(upgrade.Env{Config: hr.cfg, Logger: hr.log})
	})
	handler := func(ctx HandlerContext) error {
		if refusal := serve(hub, ctx); refusal != nil {
			return formatErrorResponse(ctx.ectx, refusal, hr.cfg)
		}
		return nil
	}
	reg := RouteRegistrant{HandlerName: extractHandlerName(owner), Package: handlerPackage(owner)}
	rg.addEcho(http.MethodGet, path, adaptHandler(handler, rg.cfg, rg.admission.logger()),
		modellessDescriptor(http.MethodGet, rg.FullPath(path), reg))
}

// hubOf returns a's hub, making it when there is none. It panics when the hub is not an H: only
// one hub is drained, so a second kind would leave its connections behind.
func hubOf[H upgrade.Drainer](a *routeAdmission, build func() H) H {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hub == nil {
		a.hub = build()
	}
	hub, ok := a.hub.(H)
	if !ok {
		panic(fmt.Sprintf("server: this Server already has an upgrade hub of another type (%T)", a.hub))
	}
	return hub
}

// drainHub drains the hub, when there is one, within ctx.
func (a *routeAdmission) drainHub(ctx context.Context) error {
	a.mu.Lock()
	hub := a.hub
	a.mu.Unlock()
	if hub == nil {
		return nil
	}
	return hub.Drain(ctx)
}

// isWebSocketUpgrade reports whether the request asks for a WebSocket, in any Upgrade header.
// Gzip skips it: its writer holds an early status back until the body starts, so the 101 would
// never be sent.
func isWebSocketUpgrade(c *echo.Context) bool {
	for _, header := range c.Request().Header[echo.HeaderUpgrade] {
		for protocol := range strings.SplitSeq(header, ",") {
			if strings.EqualFold(strings.TrimSpace(protocol), "websocket") {
				return true
			}
		}
	}
	return false
}
