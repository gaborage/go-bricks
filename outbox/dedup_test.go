package outbox

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func amqpDedupRecord(exchange, routingKey string) *Record {
	return &Record{Lane: LaneAMQP, EventType: "order.created", Exchange: exchange, RoutingKey: routingKey}
}

// TestDedupEventIDFixedVectors pins the derivation: stored rows and consumer ledgers
// hold these IDs, so any change to the namespace, the field order or the length
// prefixes must fail here. The expected values were computed outside Go (Python's
// uuid5 over the same length-prefixed bytes).
func TestDedupEventIDFixedVectors(t *testing.T) {
	tests := []struct {
		name   string
		stamp  string
		record *Record
		key    string
		want   string
	}{
		{
			name:   "amqp_with_tenant",
			stamp:  "acme",
			record: amqpDedupRecord("orders", "order.created"),
			key:    "webhook-42",
			want:   vectorAMQPWithTenant,
		},
		{
			name:   "amqp_without_tenant",
			record: amqpDedupRecord("orders", "order.created"),
			key:    "webhook-42",
			want:   "b25e5f33-fc78-5f56-be43-d8dbf1305cc4",
		},
		{
			name:   "stream",
			stamp:  "acme",
			record: &Record{Lane: LaneStream, EventType: "order.created", Stream: "orders-stream"},
			key:    "webhook-42",
			want:   vectorStream,
		},
		{
			name:   "multibyte_key",
			stamp:  "acme",
			record: amqpDedupRecord("orders", "order.created"),
			key:    "pedido-ñ-日本",
			want:   "0268f608-fb36-5a3a-a8bc-d67058c22e18",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dedupEventID(tt.stamp, tt.record, tt.key))
		})
	}
}

// The fixed vectors the publisher tests pin too, computed outside Go from ADR-195's
// namespace, field order and length encoding.
const (
	vectorAMQPWithTenant = "5ac2b8ec-4c81-564e-8a8b-55ad3366645d"
	vectorStream         = "4fe42736-0a60-5c33-ae15-4b2ed92c2ecb"
)

// TestDedupEventIDSeparatesEveryField proves each field is part of the identity, and that
// moving bytes between adjacent fields gives a different ID.
func TestDedupEventIDSeparatesEveryField(t *testing.T) {
	base := dedupEventID("acme", amqpDedupRecord("orders", "order.created"), "k1")

	tests := []struct {
		name   string
		stamp  string
		record *Record
		key    string
	}{
		{name: "tenant", stamp: "globex", record: amqpDedupRecord("orders", "order.created"), key: "k1"},
		{name: "event_type", stamp: "acme", record: &Record{Lane: LaneAMQP, EventType: "order.updated", Exchange: "orders", RoutingKey: "order.created"}, key: "k1"},
		{name: "exchange", stamp: "acme", record: amqpDedupRecord("billing", "order.created"), key: "k1"},
		{name: "routing_key", stamp: "acme", record: amqpDedupRecord("orders", "order.updated"), key: "k1"},
		{name: "key", stamp: "acme", record: amqpDedupRecord("orders", "order.created"), key: "k2"},
		{name: "stream_lane_same_names", stamp: "acme", record: &Record{Lane: LaneStream, EventType: "order.created", Stream: "orders"}, key: "k1"},
		{name: "exchange_into_routing_key", stamp: "acme", record: amqpDedupRecord("order", "sorder.created"), key: "k1"},
		{name: "routing_key_into_exchange", stamp: "acme", record: amqpDedupRecord("orderso", "rder.created"), key: "k1"},
		{name: "tenant_into_event_type", stamp: "acm", record: &Record{Lane: LaneAMQP, EventType: "eorder.created", Exchange: "orders", RoutingKey: "order.created"}, key: "k1"},
		{name: "routing_key_into_key", stamp: "acme", record: amqpDedupRecord("orders", "order.create"), key: "dk1"},
		{name: "stream", stamp: "acme", record: &Record{Lane: LaneStream, EventType: "order.created", Stream: "invoices"}, key: "k1"},
		{name: "stream_into_key", stamp: "acme", record: &Record{Lane: LaneStream, EventType: "order.created", Stream: "order"}, key: "sk1"},
	}
	seen := map[string]string{base: "base"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := dedupEventID(tt.stamp, tt.record, tt.key)
			prior, dup := seen[id]
			assert.False(t, dup, "%s derives the same id as %s", tt.name, prior)
			seen[id] = tt.name
		})
	}
}

func TestInsertKeyedRefusesAStoreWithoutIdempotentInsert(t *testing.T) {
	store := &mockStore{}
	err := insertKeyed(context.Background(), store, &mockTx{}, &Record{ID: "id"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot skip a duplicate event id")
	assert.Empty(t, store.insertedRecords, "a keyed record never falls back to the plain insert")
}
