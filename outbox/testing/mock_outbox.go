// Package testing provides test utilities for the transactional outbox pattern.
//
// MockOutbox implements app.OutboxPublisher for unit testing, allowing
// application developers to verify event publishing without a real database.
//
// Usage:
//
//	mockOutbox := outboxtest.NewMockOutbox()
//	svc := NewOrderService(db, mockOutbox)
//	svc.CreateOrder(ctx, order)
//	outboxtest.AssertEventPublished(t, mockOutbox, "order.created")
package testing

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/gaborage/go-bricks/app"
	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/multitenant"
)

// PublishedEvent records a single Publish() call for later assertion.
type PublishedEvent struct {
	EventID string
	Event   *app.OutboxEvent
}

// MockOutbox implements app.OutboxPublisher for unit testing.
// It records all published events and supports configurable failures.
//
// A keyed event (DedupKey set) is recorded once and a duplicate returns the first
// id. The mock applies no default exchange and no EventType routing-key fallback:
// it compares the fields as written, so an event relying on a default and one
// stating the same value are two events here. Their equivalence holds only on the
// real publisher, which derives the id after applying both defaults.
//
// Thread-safe: all operations use sync.Mutex for concurrent test scenarios.
type MockOutbox struct {
	mu     sync.Mutex
	events []PublishedEvent
	keyed  map[dedupIdentity]string

	// Configurable behavior
	publishErr error
	idCounter  atomic.Int64
}

// NewMockOutbox creates a new MockOutbox instance with no configured failures.
func NewMockOutbox() *MockOutbox {
	return &MockOutbox{}
}

// WithError configures the mock to return an error on every Publish() call.
// This is useful for testing error handling when the outbox is unavailable.
func (m *MockOutbox) WithError(err error) *MockOutbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishErr = err
	return m
}

// dedupIdentity is what makes two keyed events the same to the mock: the context
// tenant and the event's destination fields as written, with no default applied.
type dedupIdentity struct {
	tenant, eventType, exchange, routingKey, stream, key string
}

// Publish implements app.OutboxPublisher.
// Records the event and returns a deterministic event ID ("mock-event-1", "mock-event-2", etc.).
// An event with a DedupKey already published under the same tenant, event type,
// exchange, routing key and stream is not recorded again; its first ID is returned.
func (m *MockOutbox) Publish(ctx context.Context, _ dbtypes.Tx, event *app.OutboxEvent) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.publishErr != nil {
		return "", m.publishErr
	}

	keyed := event != nil && event.DedupKey != ""
	var identity dedupIdentity
	if keyed {
		tenant, _ := multitenant.GetTenant(ctx)
		identity = dedupIdentity{tenant, event.EventType, event.Exchange, event.RoutingKey, event.Stream, event.DedupKey}
		if id, ok := m.keyed[identity]; ok {
			return id, nil
		}
	}

	id := fmt.Sprintf("mock-event-%d", m.idCounter.Add(1))
	m.events = append(m.events, PublishedEvent{
		EventID: id,
		Event:   event,
	})
	if keyed {
		if m.keyed == nil {
			m.keyed = make(map[dedupIdentity]string)
		}
		m.keyed[identity] = id
	}

	return id, nil
}

// Events returns a copy of all published events.
func (m *MockOutbox) Events() []PublishedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	result := make([]PublishedEvent, len(m.events))
	copy(result, m.events)
	return result
}

// EventsByType returns all published events matching the given event type.
func (m *MockOutbox) EventsByType(eventType string) []PublishedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	var result []PublishedEvent
	for _, e := range m.events {
		if e.Event != nil && e.Event.EventType == eventType {
			result = append(result, e)
		}
	}
	return result
}

// Reset clears all recorded events and resets the ID counter.
func (m *MockOutbox) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = nil
	m.keyed = nil
	m.idCounter.Store(0)
}
