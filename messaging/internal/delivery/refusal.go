package delivery

import (
	"context"
	"errors"
	"fmt"

	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// refusalError marks an error as a refusal: the framework turned the delivery
// away before any consumer code ran. It renders and unwraps as its cause.
type refusalError struct {
	err error
}

func (e refusalError) Error() string { return e.err.Error() }
func (e refusalError) Unwrap() error { return e.err }

// Refusal marks err, returned from Handle, as a refusal raised by the lane's own
// door rather than by the consumer's code. The mark is what makes it one, never
// the error's type, and the pipeline removes it from the Result. Refusal(nil) is
// nil.
func Refusal(err error) error {
	if err == nil {
		return nil
	}
	return refusalError{err: err}
}

// refusalCause returns the cause of a marked refusal, or nil when err is not
// one. A nil err, the success path, returns before anything is allocated.
func refusalCause(err error) error {
	if err == nil {
		return nil
	}
	var marked refusalError
	if !errors.As(err, &marked) {
		return nil
	}
	return marked.err
}

// refuse unmarks a refusal and, when the consumer declared a refusal handler,
// runs it in the handler's place and under the same guard: nil disposes of the
// delivery, and an error or a panic joins the cause. A result that is no refusal
// passes through.
func refuse(ctx context.Context, log logger.Logger, traceID string, req *Request, res *Result) *Result {
	cause := refusalCause(res.Err)
	if cause == nil {
		return res
	}
	res.Err = cause
	if req.Refused == nil {
		return res
	}

	// SECURITY: with tenant stamps on, no refusal handler runs under a tenant. A
	// door that ran under an accepted stamp and turned the delivery away vouched
	// for nothing, so that tenant is shed here, as Run sheds a refused stamp's.
	// With stamps off the delivery supplied none, and the consumer keeps its own.
	if req.TenantStamps {
		ctx = multitenant.WithoutTenant(ctx)
	}
	out := invoke(ctx, log, traceID, func(ctx context.Context, _ logger.Logger, _ string) error {
		return req.Refused(ctx, cause)
	})
	switch out.Outcome {
	case Succeeded:
		res.Disposed = true
	case HandlerError:
		// An error that already carries the cause is reported as it is, never
		// joined to it again. "One more lap" returns the cause itself, and the
		// metric and the span then name its type; a wrapper is named by its own.
		if errors.Is(out.Err, cause) {
			res.Err = out.Err
		} else {
			res.Err = fmt.Errorf("%w (refusal handler: %w)", cause, out.Err)
		}
	case Panicked:
		res.Outcome = Panicked
		res.PanicType = out.PanicType
		res.Stack = out.Stack
		// SECURITY: the panic's TYPE only (ADR-081); PanicType is already rendered.
		res.Err = fmt.Errorf("%w (refusal handler panicked, type: %s)", cause, out.PanicType)
	}
	return res
}
