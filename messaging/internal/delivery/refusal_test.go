package delivery

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging/internal/tenantstamp"
	"github.com/gaborage/go-bricks/multitenant"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// refusedRequest is a delivery the pipeline refuses for its tenant stamp.
func refusedRequest(h *harness, handle Handler) *Request {
	req := h.request(handle)
	req.TenantStamps = true
	req.Carrier = mapCarrier{tenantstamp.Header: "not a tenant!"}
	return req
}

// TestRunHandsARefusedStampToTheRefusalHandler pins where the refusal handler
// runs: in the handler's place, inside the delivery, so it has the span, the
// trace id and the guard a handler has, and never a tenant: not one the stamp
// could not establish, and not one the consumer's own base context carries.
func TestRunHandsARefusedStampToTheRefusalHandler(t *testing.T) {
	h := newHarness(t)
	handled := 0
	req := refusedRequest(h, func(context.Context, logger.Logger, string) error {
		handled++
		return nil
	})
	req.Carrier.Set(gobrickstrace.HeaderXRequestID, testTraceID)

	var (
		cause     error
		traceID   string
		recording bool
		hasTenant bool
	)
	req.Refused = func(ctx context.Context, err error) error {
		cause = err
		traceID, _ = gobrickstrace.IDFromContext(ctx)
		recording = trace.SpanFromContext(ctx).IsRecording()
		_, hasTenant = multitenant.GetTenant(ctx)
		return nil
	}

	res := Run(multitenant.SetTenant(context.Background(), "starter"), req)

	assert.Zero(t, handled)
	require.ErrorIs(t, cause, tenantstamp.ErrUnusable)
	assert.Equal(t, testTraceID, traceID)
	assert.True(t, recording, "the consume span must still be open")
	assert.False(t, hasTenant)

	assert.Equal(t, HandlerError, res.Outcome, "a disposed refusal is still a failure to report")
	assert.Same(t, cause, res.Err)
	assert.True(t, res.Disposed)
}

// TestRunSettlesARefusedStampByWhatTheRefusalHandlerReturns: nil disposes, an
// error joins the cause and a panic becomes the result. Without a refusal handler
// the refusal is the plain handler error it always was.
func TestRunSettlesARefusedStampByWhatTheRefusalHandlerReturns(t *testing.T) {
	t.Run("error_joins_the_cause", func(t *testing.T) {
		h := newHarness(t)
		req := refusedRequest(h, succeedingHandler)
		parkErr := errors.New("parking exchange unreachable")
		req.Refused = func(context.Context, error) error { return parkErr }

		res := h.runRequest(req)

		assert.Equal(t, HandlerError, res.Outcome)
		assert.False(t, res.Disposed)
		require.ErrorIs(t, res.Err, tenantstamp.ErrUnusable)
		require.ErrorIs(t, res.Err, parkErr)
		assert.Equal(t,
			"tenant stamp invalid (13 bytes) (refusal handler: parking exchange unreachable)", res.Err.Error())
	})

	t.Run("panic_is_the_result", func(t *testing.T) {
		h := newHarness(t)
		req := refusedRequest(h, succeedingHandler)
		req.Refused = func(context.Context, error) error { panic("refusal handler exploded") }

		var res *Result
		require.NotPanics(t, func() { res = h.runRequest(req) })

		assert.Equal(t, Panicked, res.Outcome)
		assert.False(t, res.Disposed)
		assert.Equal(t, "string", res.PanicType)
		assert.NotEmpty(t, res.Stack)
		require.ErrorIs(t, res.Err, tenantstamp.ErrUnusable)
		assert.Equal(t,
			"tenant stamp invalid (13 bytes) (refusal handler panicked, type: string)", res.Err.Error())
	})

	t.Run("no_refusal_handler_is_the_plain_handler_error", func(t *testing.T) {
		h := newHarness(t)

		res := h.runRequest(refusedRequest(h, succeedingHandler))

		assert.Equal(t, HandlerError, res.Outcome)
		assert.False(t, res.Disposed)
		assert.Equal(t, "tenant stamp invalid (13 bytes)", res.Err.Error())
		_, isStampError := res.Err.(*tenantstamp.ReadError) //nolint:errorlint // the claim is the unwrapped value
		assert.True(t, isStampError, "the lane must see the stamp error itself, not a wrapper")
	})
}

// TestRunDoesNotAckADisposedRefusalItCouldNotReport: a panic in the delivery tail
// makes the result Panicked, and the lane settles a Panicked result as a failure.
// A disposal that survived it would ack a delivery the lane never finished
// reporting.
func TestRunDoesNotAckADisposedRefusalItCouldNotReport(t *testing.T) {
	h := newHarness(t)
	req := refusedRequest(h, succeedingHandler)
	req.Refused = func(context.Context, error) error { return nil }
	req.LogOutcome = func(*Result) { panic("outcome line exploded") }
	var settled *Result
	req.Settle = func(res *Result) { settled = res }

	require.NotPanics(t, func() { h.runRequest(req) })

	require.NotNil(t, settled)
	assert.Equal(t, Panicked, settled.Outcome)
	assert.False(t, settled.Disposed)
}
