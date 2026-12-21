package testing

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/multitenant"
)

func TestMockOutboxPublishRecordsEvent(t *testing.T) {
	mock := NewMockOutbox()

	event := &app.OutboxEvent{
		EventType:   "order.created",
		AggregateID: "order-123",
		Exchange:    "order.events",
	}

	eventID, err := mock.Publish(context.Background(), nil, event)

	require.NoError(t, err)
	assert.Equal(t, "mock-event-1", eventID)
	assert.Len(t, mock.Events(), 1)
	assert.Equal(t, "order.created", mock.Events()[0].Event.EventType)
}

func TestMockOutboxPublishMultipleEvents(t *testing.T) {
	mock := NewMockOutbox()

	for i := range 3 {
		event := &app.OutboxEvent{
			EventType:   fmt.Sprintf("event.%d", i),
			AggregateID: fmt.Sprintf("agg-%d", i),
		}
		_, err := mock.Publish(context.Background(), nil, event)
		require.NoError(t, err)
	}

	assert.Len(t, mock.Events(), 3)
}

func TestMockOutboxPublishWithError(t *testing.T) {
	mock := NewMockOutbox().WithError(errors.New("outbox unavailable"))

	event := &app.OutboxEvent{
		EventType:   "order.created",
		AggregateID: "order-123",
	}

	_, err := mock.Publish(context.Background(), nil, event)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "outbox unavailable")
	assert.Empty(t, mock.Events())
}

func TestMockOutboxEventsByType(t *testing.T) {
	mock := NewMockOutbox()

	events := []app.OutboxEvent{
		{EventType: "order.created", AggregateID: "1"},
		{EventType: "order.cancelled", AggregateID: "2"},
		{EventType: "order.created", AggregateID: "3"},
	}

	for i := range events {
		_, err := mock.Publish(context.Background(), nil, &events[i])
		require.NoError(t, err)
	}

	created := mock.EventsByType("order.created")
	assert.Len(t, created, 2)

	canceled := mock.EventsByType("order.cancelled")
	assert.Len(t, canceled, 1)

	unknown := mock.EventsByType("unknown")
	assert.Empty(t, unknown)
}

func TestMockOutboxReset(t *testing.T) {
	mock := NewMockOutbox()

	event := &app.OutboxEvent{EventType: "test", AggregateID: "1"}
	_, err := mock.Publish(context.Background(), nil, event)
	require.NoError(t, err)

	mock.Reset()

	assert.Empty(t, mock.Events())

	// ID counter should also reset
	eventID, err := mock.Publish(context.Background(), nil, event)
	require.NoError(t, err)
	assert.Equal(t, "mock-event-1", eventID)
}

func TestAssertEventPublishedSuccess(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{EventType: "order.created", AggregateID: "1"}
	_, _ = mock.Publish(context.Background(), nil, event)

	// Should not fail
	AssertEventPublished(t, mock, "order.created")
}

func TestAssertEventNotPublishedSuccess(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{EventType: "order.created", AggregateID: "1"}
	_, _ = mock.Publish(context.Background(), nil, event)

	// Should not fail — "order.cancelled" was never published
	AssertEventNotPublished(t, mock, "order.cancelled")
}

func TestAssertEventCountSuccess(t *testing.T) {
	mock := NewMockOutbox()
	for i := range 3 {
		e := &app.OutboxEvent{EventType: "test", AggregateID: strconv.Itoa(i)}
		_, _ = mock.Publish(context.Background(), nil, e)
	}

	AssertEventCount(t, mock, 3)
}

func TestAssertEventWithAggregateSuccess(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{EventType: "order.created", AggregateID: "order-42"}
	_, _ = mock.Publish(context.Background(), nil, event)

	AssertEventWithAggregate(t, mock, "order.created", "order-42")
}

func TestAssertNoEventsSuccess(t *testing.T) {
	mock := NewMockOutbox()
	AssertNoEvents(t, mock)
}

func TestAssertEventWithExchangeSuccess(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{
		EventType:   "order.created",
		AggregateID: "1",
		Exchange:    "order.events",
	}
	_, _ = mock.Publish(context.Background(), nil, event)

	AssertEventWithExchange(t, mock, "order.created", "order.events")
}

func TestMockOutboxPublishKeyedDuplicateIsRecordedOnce(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{EventType: "order.created", AggregateID: "1", Exchange: "orders", DedupKey: "k1"}

	first, err := mock.Publish(context.Background(), nil, event)
	require.NoError(t, err)
	again, err := mock.Publish(context.Background(), nil, &app.OutboxEvent{
		EventType: "order.created", AggregateID: "2", Exchange: "orders", DedupKey: "k1",
	})
	require.NoError(t, err)

	assert.Equal(t, first, again)
	require.Len(t, mock.Events(), 1)
	assert.Equal(t, "1", mock.Events()[0].Event.AggregateID, "the first event wins")

	next, err := mock.Publish(context.Background(), nil, &app.OutboxEvent{EventType: "order.created", AggregateID: "3"})
	require.NoError(t, err)
	assert.Equal(t, "mock-event-2", next, "a duplicate does not advance the id counter")
}

func TestMockOutboxPublishKeyedEventsDifferingInIdentity(t *testing.T) {
	base := app.OutboxEvent{EventType: "order.created", AggregateID: "1", Exchange: "orders", RoutingKey: "rk", DedupKey: "k1"}
	tests := []struct {
		name   string
		tenant string
		mutate func(e *app.OutboxEvent)
	}{
		{name: "tenant", tenant: "acme"},
		{name: "event_type", mutate: func(e *app.OutboxEvent) { e.EventType = "order.updated" }},
		{name: "exchange", mutate: func(e *app.OutboxEvent) { e.Exchange = "billing" }},
		{name: "routing_key", mutate: func(e *app.OutboxEvent) { e.RoutingKey = "other" }},
		{name: "stream", mutate: func(e *app.OutboxEvent) { e.Exchange, e.RoutingKey, e.Stream = "", "", "orders" }},
		{name: "key", mutate: func(e *app.OutboxEvent) { e.DedupKey = "k2" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := NewMockOutbox()
			first := base
			_, err := mock.Publish(context.Background(), nil, &first)
			require.NoError(t, err)

			second := base
			if tt.mutate != nil {
				tt.mutate(&second)
			}
			ctx := context.Background()
			if tt.tenant != "" {
				ctx = multitenant.SetTenant(ctx, tt.tenant)
			}
			_, err = mock.Publish(ctx, nil, &second)
			require.NoError(t, err)

			assert.Len(t, mock.Events(), 2)
		})
	}
}

func TestMockOutboxResetForgetsKeyedEvents(t *testing.T) {
	mock := NewMockOutbox()
	event := &app.OutboxEvent{EventType: "order.created", AggregateID: "1", DedupKey: "k1"}
	_, err := mock.Publish(context.Background(), nil, event)
	require.NoError(t, err)

	mock.Reset()
	_, err = mock.Publish(context.Background(), nil, event)
	require.NoError(t, err)

	assert.Len(t, mock.Events(), 1)
}

func TestMockOutboxPublishKeyedEventsOnTwoStreams(t *testing.T) {
	mock := NewMockOutbox()
	for _, stream := range []string{"orders", "invoices"} {
		_, err := mock.Publish(context.Background(), nil, &app.OutboxEvent{
			EventType: "order.created", AggregateID: "1", Stream: stream, DedupKey: "k1",
		})
		require.NoError(t, err)
	}

	assert.Len(t, mock.Events(), 2)
}
