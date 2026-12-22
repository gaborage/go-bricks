package messaging

import (
	"context"
	"errors"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/sealruntime"
	"github.com/gaborage/go-bricks/multitenant"
)

const (
	refusalDisposedMsg = "Message refused before its handler - settled by the refusal handler"
	refusalFailedMsg   = "Message processing failed - discarding without requeue"
)

// refusalRecorder is a RefusalHandler that records what it was handed.
type refusalRecorder struct {
	calls     int
	cause     error
	hasTenant bool
	ret       error
	panicWith any
}

func (r *refusalRecorder) handle(ctx context.Context, _ *amqp.Delivery, cause error) error {
	r.calls++
	r.cause = cause
	_, r.hasTenant = multitenant.GetTenant(ctx)
	if r.panicWith != nil {
		panic(r.panicWith)
	}
	return r.ret
}

// declaredConsumer takes opts through the declaration door and the registry
// replay, so a field the door fails to carry is a field the worker never sees.
func declaredConsumer(t *testing.T, declare func(*Declarations)) (*Registry, *ConsumerDeclaration) {
	t.Helper()
	decls := NewDeclarations()
	declare(decls)

	registry := NewRegistry(&simpleMockAMQPClient{}, &stubLogger{})
	require.NoError(t, decls.ReplayToRegistry(registry))

	consumers := registry.Consumers()
	require.Len(t, consumers, 1)
	return registry, consumers[0]
}

// refuseStamp declares a consumer from opts through DeclareConsumer, hands it one
// delivery carrying headers under shared tenancy, and returns what settled and
// what was logged.
func refuseStamp(t *testing.T, opts *ConsumerOptions, headers amqp.Table) (*mockAcknowledger, *recordingLogger) {
	t.Helper()
	opts.Queue, opts.Consumer, opts.EventType = testQueueName, "refusals", testEventType
	if opts.Handler == nil {
		opts.Handler = &tenantRecordingHandler{}
	}
	registry, consumer := declaredConsumer(t, func(decls *Declarations) { decls.DeclareConsumer(opts, nil) })
	registry.tenantStamps = true
	acker := &mockAcknowledger{}
	rec := newRecordingLogger()

	// The consumer's base context carries a tenant, as one started by a caller
	// that had one does. No refusal handler may see it.
	base := multitenant.SetTenant(context.Background(), "starter")
	require.NotPanics(t, func() {
		registry.processMessage(base, consumer, &amqp.Delivery{
			MessageId: testMessageID, Body: []byte(testMessageBody), Headers: headers, Acknowledger: acker,
		}, rec)
	})
	return acker, rec
}

// TestRefusalHandlerSettlesAStampRefusal is #2582: a delivery the pipeline
// refuses for its tenant stamp never reaches the handler, so a cap the handler
// keeps cannot bound it. The refusal handler is the consumer code that can.
func TestRefusalHandlerSettlesAStampRefusal(t *testing.T) {
	badStamp := amqp.Table{TenantStampHeader: "not a tenant!"}

	t.Run("disposed_refusal_is_acked_and_still_reported_as_a_failure", func(t *testing.T) {
		handler := &tenantRecordingHandler{}
		refusals := &refusalRecorder{}

		acker, rec := refuseStamp(t, &ConsumerOptions{Handler: handler, OnRefused: refusals.handle}, badStamp)

		calls, _ := handler.seen()
		assert.Zero(t, calls, "a refused delivery never reaches the handler")
		assert.Equal(t, 1, refusals.calls)
		require.ErrorIs(t, refusals.cause, ErrTenantStampUnusable)
		assert.False(t, refusals.hasTenant, "a refused stamp must not seed the refusal handler's tenant")

		assert.True(t, acker.AckCalled(), "the consumer disposed of it, so it must not be dead-lettered again")
		assert.False(t, acker.nackCalled)

		line := rec.Line(t, refusalDisposedMsg)
		assert.Equal(t, "error", line.Level)
		assert.Equal(t, []string{"tenant stamp invalid (13 bytes)"}, line.Values("error"))
		assert.Empty(t, rec.Matching("Message processed successfully"))
	})

	t.Run("refusal_handler_error_nacks_and_reports_both_errors", func(t *testing.T) {
		refusals := &refusalRecorder{ret: errors.New("parking exchange unreachable")}

		acker, rec := refuseStamp(t, &ConsumerOptions{OnRefused: refusals.handle}, badStamp)

		assert.False(t, acker.AckCalled())
		assert.True(t, acker.nackCalled)
		assert.False(t, acker.nackRequeue)
		assert.Equal(t,
			[]string{"tenant stamp invalid (13 bytes) (refusal handler: parking exchange unreachable)"},
			rec.Line(t, refusalFailedMsg).Values("error"))
	})

	t.Run("refusal_handler_panic_nacks_once_and_reports_the_type_only", func(t *testing.T) {
		refusals := &refusalRecorder{panicWith: "secret-in-a-panic"}

		acker, rec := refuseStamp(t, &ConsumerOptions{OnRefused: refusals.handle}, badStamp)

		assert.Zero(t, acker.ackCount)
		assert.Equal(t, 1, acker.nackCount)
		assert.False(t, acker.nackRequeue)
		line := rec.Line(t, "Panic recovered in message handler - discarding without requeue")
		assert.Equal(t, []string{"string"}, line.Values("panic_type"))
		for _, pair := range line.Pairs {
			assert.NotContains(t, pair[1], "secret-in-a-panic")
		}
	})

	// Under AutoAck the broker settled the delivery before the worker saw it: the
	// refusal handler still runs, and its answer only decides what is reported.
	t.Run("auto_ack_runs_the_refusal_handler_and_settles_nothing", func(t *testing.T) {
		refusals := &refusalRecorder{}

		acker, rec := refuseStamp(t, &ConsumerOptions{OnRefused: refusals.handle, AutoAck: true}, badStamp)

		assert.Equal(t, 1, refusals.calls)
		assert.False(t, acker.AckCalled())
		assert.False(t, acker.nackCalled)
		rec.Line(t, refusalDisposedMsg)
	})

	t.Run("no_refusal_handler_keeps_todays_settlement_and_line", func(t *testing.T) {
		acker, rec := refuseStamp(t, &ConsumerOptions{}, badStamp)

		assert.False(t, acker.AckCalled())
		assert.True(t, acker.nackCalled)
		assert.False(t, acker.nackRequeue)
		assert.Equal(t, []string{"tenant stamp invalid (13 bytes)"}, rec.Line(t, refusalFailedMsg).Values("error"))
	})

	t.Run("absent_stamp_on_a_tenant_optional_consumer_is_not_a_refusal", func(t *testing.T) {
		handler := &tenantRecordingHandler{}
		refusals := &refusalRecorder{}

		acker, _ := refuseStamp(t,
			&ConsumerOptions{Handler: handler, OnRefused: refusals.handle, TenantOptional: true}, amqp.Table{})

		calls, _ := handler.seen()
		assert.Equal(t, 1, calls)
		assert.Zero(t, refusals.calls)
		assert.True(t, acker.AckCalled())
	})
}

// TestRefusalHandlerSettlesADoorRefusal covers the refusals the typed and sealed
// doors raise before the consumer's function: they reach the refusal handler as
// the *PayloadError the door built, and nothing the function itself returns does.
func TestRefusalHandlerSettlesADoorRefusal(t *testing.T) {
	errBusiness := errors.New("ledger unavailable")

	typed := func(fnErr error) func(*Declarations, *ConsumerOptions, *int) {
		return func(decls *Declarations, opts *ConsumerOptions, fnCalls *int) {
			DeclareTypedConsumer(decls, opts, func(context.Context, orderPayload) error {
				*fnCalls++
				return fnErr
			})
		}
	}
	typedWithMeta := func(decls *Declarations, opts *ConsumerOptions, fnCalls *int) {
		DeclareTypedConsumerWithMeta(decls, opts, func(context.Context, orderPayload, Metadata) error {
			*fnCalls++
			return nil
		})
	}
	sealed := func(decls *Declarations, opts *ConsumerOptions, fnCalls *int) {
		installConsumerCodec(t, &fakeOpener{err: &sealruntime.OpenRefusedError{Code: "SEAL_SIGNATURE_INVALID"}})
		sealruntime.Bind(decls, &sealruntime.Runtime{KeyStore: stubKeyStore{}, Tenancy: sealruntime.TenancyDisabled})
		DeclareTypedConsumerWithMeta(decls, opts, func(context.Context, sealedEvt, Metadata) error {
			*fnCalls++
			return nil
		})
	}

	tests := []struct {
		name      string
		declare   func(*Declarations, *ConsumerOptions, *int)
		body      string
		wantStage PayloadStage
		wantIs    error // non-nil: the door refuses, and the function never runs
		wantAck   bool
	}{
		{
			name: "typed_decode_failure", declare: typed(nil), body: `not json`,
			wantStage: PayloadStageDecode, wantIs: ErrPayloadUndecodable, wantAck: true,
		},
		{
			name: "typed_validation_failure", declare: typed(nil), body: `{"amount":0}`,
			wantStage: PayloadStageValidate, wantIs: ErrPayloadInvalid, wantAck: true,
		},
		{
			name: "typed_with_meta_decode_failure", declare: typedWithMeta, body: `not json`,
			wantStage: PayloadStageDecode, wantIs: ErrPayloadUndecodable, wantAck: true,
		},
		{
			name: "sealed_open_refusal", declare: sealed, body: `eyJ.eyJ.sig`,
			wantStage: PayloadStageOpen, wantIs: ErrPayloadOpenRefused, wantAck: true,
		},
		{
			name: "accepted_payload_runs_the_function", declare: typed(nil), body: `{"amount":3}`, wantAck: true,
		},
		{
			name: "function_error_is_not_a_refusal", declare: typed(errBusiness), body: `{"amount":3}`,
		},
		{
			// The error's type does not make a refusal; the door does.
			name:    "hand_built_payload_error_from_the_function_is_not_a_refusal",
			declare: typed(&PayloadError{EventType: testEventType, Stage: PayloadStageDecode}),
			body:    `{"amount":3}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refusals := &refusalRecorder{}
			fnCalls := 0
			registry, consumer := declaredConsumer(t, func(decls *Declarations) {
				decls.DeclareQueue(testQueueName)
				opts := &ConsumerOptions{
					Queue: testQueueName, Consumer: "refusals", EventType: testEventType,
					OnRefused: refusals.handle,
				}
				tt.declare(decls, opts, &fnCalls)
				require.NoError(t, decls.Validate())
			})
			// Shared tenancy, with a stamp the pipeline accepts.
			registry.tenantStamps = true
			acker := &mockAcknowledger{}

			registry.processMessage(multitenant.SetTenant(context.Background(), "starter"), consumer, &amqp.Delivery{
				MessageId: testMessageID, Body: []byte(tt.body), Acknowledger: acker,
				Headers: amqp.Table{TenantStampHeader: "acme"},
			}, &stubLogger{})

			assert.Equal(t, tt.wantAck, acker.AckCalled())
			assert.Equal(t, !tt.wantAck, acker.nackCalled)
			if tt.wantIs == nil {
				assert.Equal(t, 1, fnCalls)
				assert.Zero(t, refusals.calls)
				return
			}
			assert.Zero(t, fnCalls)
			require.Equal(t, 1, refusals.calls)
			var payloadErr *PayloadError
			require.ErrorAs(t, refusals.cause, &payloadErr)
			assert.Equal(t, tt.wantStage, payloadErr.Stage)
			require.ErrorIs(t, refusals.cause, tt.wantIs)
			require.NotErrorIs(t, refusals.cause, ErrTenantStampUnusable)
			assert.False(t, refusals.hasTenant, "a refusal never runs under the delivery's own stamp")
		})
	}
}

// TestTypedHandleStillReturnsThePayloadErrorItself: the refusal mark lives
// between the door and the pipeline, so a caller of the exported Handle sees the
// same *PayloadError value it always has.
func TestTypedHandleStillReturnsThePayloadErrorItself(t *testing.T) {
	h := NewTypedHandler(testEventType, func(context.Context, orderPayload) error { return nil })

	err := h.Handle(t.Context(), &amqp.Delivery{Body: []byte(`not json`)})

	_, isPayloadError := err.(*PayloadError) //nolint:errorlint // the claim is the concrete, unwrapped type
	assert.True(t, isPayloadError)
}
