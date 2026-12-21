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

// TestRunTreatsAMarkedHandleErrorAsARefusal covers the refusals a lane's own
// doors raise inside Handle. The mark is what makes one a refusal, never the
// error's type, and it is gone from the result either way.
func TestRunTreatsAMarkedHandleErrorAsARefusal(t *testing.T) {
	doorErr := errors.New("payload could not be decoded")
	refusing := func(context.Context, logger.Logger, string) error { return Refusal(doorErr) }

	t.Run("marked_error_reaches_the_refusal_handler_unwrapped", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(refusing)
		var cause error
		req.Refused = func(_ context.Context, err error) error {
			cause = err
			return nil
		}

		res := h.runRequest(req)

		assert.Same(t, doorErr, cause)
		assert.Equal(t, HandlerError, res.Outcome)
		assert.Same(t, doorErr, res.Err)
		assert.True(t, res.Disposed)
		assert.Equal(t, 1, res.Attempts)
	})

	t.Run("marked_error_without_a_refusal_handler_is_the_error_itself", func(t *testing.T) {
		h := newHarness(t)

		res := h.run(refusing)

		assert.Equal(t, HandlerError, res.Outcome)
		assert.Same(t, doorErr, res.Err)
		assert.False(t, res.Disposed)
	})

	t.Run("unmarked_error_never_reaches_the_refusal_handler", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(func(context.Context, logger.Logger, string) error { return doorErr })
		refused := 0
		req.Refused = func(context.Context, error) error {
			refused++
			return nil
		}

		res := h.runRequest(req)

		assert.Zero(t, refused)
		assert.Same(t, doorErr, res.Err)
		assert.False(t, res.Disposed)
	})

	t.Run("refusal_handler_error_joins_the_cause", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(refusing)
		parkErr := errors.New("parking exchange unreachable")
		req.Refused = func(context.Context, error) error { return parkErr }

		res := h.runRequest(req)

		assert.Equal(t, HandlerError, res.Outcome)
		assert.False(t, res.Disposed)
		require.ErrorIs(t, res.Err, doorErr)
		require.ErrorIs(t, res.Err, parkErr)
		assert.Equal(t, 1, res.Attempts)
	})

	t.Run("refusal_handler_returning_the_cause_reports_the_cause_itself", func(t *testing.T) {
		// "One more lap" returns the cause. Joining it to itself would print it
		// twice and hide its type from the metric and the span.
		h := newHarness(t)
		req := h.request(refusing)
		req.Refused = func(_ context.Context, cause error) error { return cause }

		res := h.runRequest(req)

		assert.Equal(t, HandlerError, res.Outcome)
		assert.False(t, res.Disposed)
		assert.Equal(t, doorErr, res.Err)
		assert.Equal(t, doorErr.Error(), res.Err.Error())
	})

	t.Run("refusal_handler_panic_keeps_the_cause_and_the_attempt", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(refusing)
		req.Refused = func(context.Context, error) error { panic("refusal handler exploded") }

		var res *Result
		require.NotPanics(t, func() { res = h.runRequest(req) })

		assert.Equal(t, Panicked, res.Outcome)
		assert.False(t, res.Disposed)
		assert.Equal(t, "string", res.PanicType)
		require.ErrorIs(t, res.Err, doorErr)
		assert.Equal(t,
			"payload could not be decoded (refusal handler panicked, type: string)", res.Err.Error())
		assert.Equal(t, 1, res.Attempts)
	})

	t.Run("refusal_handler_never_runs_under_the_stamped_tenant", func(t *testing.T) {
		// The stamp is producer-written. The door ran under it and turned the
		// delivery away, so nothing has vouched for that tenant.
		h := newHarness(t)
		var doorTenant, refusalTenant bool
		req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
			_, doorTenant = multitenant.GetTenant(ctx)
			return Refusal(doorErr)
		})
		req.TenantStamps = true
		req.Carrier = mapCarrier{tenantstamp.Header: "acme"}
		req.Refused = func(ctx context.Context, _ error) error {
			_, refusalTenant = multitenant.GetTenant(ctx)
			return nil
		}

		res := Run(multitenant.SetTenant(context.Background(), "starter"), req)

		assert.True(t, res.Disposed)
		assert.True(t, doorTenant)
		assert.False(t, refusalTenant)
	})

	t.Run("refusal_handler_keeps_the_consumers_own_tenant_with_stamps_off", func(t *testing.T) {
		// A per-tenant consumer reads no stamp: its tenant is its key's, and the
		// refusal handler may park in that tenant's store.
		h := newHarness(t)
		req := h.request(func(context.Context, logger.Logger, string) error { return Refusal(doorErr) })
		var refusalTenant string
		req.Refused = func(ctx context.Context, _ error) error {
			refusalTenant, _ = multitenant.GetTenant(ctx)
			return nil
		}

		res := Run(multitenant.SetTenant(context.Background(), "globex"), req)

		assert.True(t, res.Disposed)
		assert.Equal(t, "globex", refusalTenant)
	})

	t.Run("nil_is_never_a_refusal", func(t *testing.T) {
		assert.NoError(t, Refusal(nil))
	})
}
