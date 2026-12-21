package delivery

import (
	"context"
	"fmt"

	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// refuse settles a refusal raised before the handler ran. Without a refusal
// handler it is the plain handler error. With one, the consumer's code runs in
// the handler's place and under the same guard: nil disposes of the delivery,
// and an error or a panic joins the cause.
func refuse(ctx context.Context, log logger.Logger, traceID string, req *Request, cause error) *Result {
	res := handlerErrorResult(cause)
	if req.Refused == nil {
		return res
	}

	// SECURITY: a stamp refusal has no tenant. The stamp established none, and one
	// the consumer's base context inherited from whoever started it is not this
	// delivery's, so it is shed here, where no existing handler is affected.
	out := invoke(multitenant.WithoutTenant(ctx), log, traceID, func(ctx context.Context, _ logger.Logger, _ string) error {
		return req.Refused(ctx, cause)
	})
	switch out.Outcome {
	case Succeeded:
		res.Disposed = true
	case HandlerError:
		res.Err = fmt.Errorf("%w (refusal handler: %w)", cause, out.Err)
	case Panicked:
		// SECURITY: the panic's TYPE only (ADR-081); PanicType is already rendered.
		out.Err = fmt.Errorf("%w (refusal handler panicked, type: %s)", cause, out.PanicType)
		return out
	}
	return res
}
