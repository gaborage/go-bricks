package server

import (
	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/internal/action"
	"github.com/gaborage/go-bricks/internal/leasescope"
)

// RequestEnrich combines the two adjacent pure-value request enrichers —
// trace-context injection (TraceContext) and per-request operation counters
// (PerformanceStats) — into a single middleware that performs ONE
// Request.WithContext clone instead of two. The standalone TraceContext() and
// PerformanceStats() middlewares remain exported for callers that register them
// individually; setupMiddlewares wires this combined form on the hot path.
//
// Behavior is the union of both originals: the resolved trace ID and any inbound
// W3C trace headers are attached for outbound propagation, and the request's unit
// of work (internal/action: its id and the AMQP/DB counters) is started.
// TraceContext's canceled-context early-return is adopted so an already-canceled
// inbound request short-circuits before any enrichment.
//
// It also installs the per-request lease scope (ADR-032): per-tenant resource handles
// borrowed via deps.DB/Cache/Messaging during the request register their release here and
// are released when the handler chain unwinds, so a handle evicted mid-request is not closed
// under the active request. The scope is folded into the existing Request.WithContext clone
// so it adds no extra per-request allocation, and its release slice stays nil until the first
// borrow (a request touching no managed resource pays nothing). Registered early in
// setupMiddlewares so ReleaseAll runs after the handler and every inner middleware.
//
// The returned MiddlewareFunc is the framework-neutral (echo-free) form; the
// echo-native logic lives in requestEnrichEcho, which setupMiddlewares wires directly
// on the default request path (ADR-026, no per-request baton).
func RequestEnrich() MiddlewareFunc {
	return fromEchoMiddleware(requestEnrichEcho())
}

// requestEnrichEcho is the echo-native request-enrichment middleware constructor.
// Public callers use RequestEnrich (echo-free); setupMiddlewares uses this form to
// keep the default chain baton-free.
func requestEnrichEcho() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			req := c.Request()

			// SAFETY: if the request context is already canceled (e.g. by timeout),
			// return early to avoid touching potentially invalidated Echo state.
			select {
			case <-req.Context().Done():
				return req.Context().Err()
			default:
			}

			// Trace ID + W3C header propagation (shared with TraceContext), plus the
			// request's unit of work: its id and the AMQP/DB counters PerformanceStats
			// seeds alone. The OTel middleware runs before this one, so the request's
			// span has started and its id becomes the unit's id.
			ctx := enrichTraceContext(c)
			ctx = action.Start(ctx)
			ctx, scope := leasescope.Install(ctx)
			defer scope.ReleaseAll()

			c.SetRequest(req.WithContext(ctx))
			return next(c)
		}
	}
}
