package messaging

import (
	"context"
	"errors"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
