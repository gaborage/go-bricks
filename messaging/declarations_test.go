package messaging

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Mock message handler for testing
type mockHandler struct {
	mock.Mock
}

func (m *mockHandler) Handle(ctx context.Context, delivery *amqp.Delivery) error {
	args := m.Called(ctx, delivery)
	return args.Error(0)
}

func (m *mockHandler) EventType() string {
	args := m.Called()
	return args.String(0)
}

// Mock registry for testing ReplayToRegistry
type mockRegistry struct {
	mock.Mock
	exchanges  []*ExchangeDeclaration
	queues     []*QueueDeclaration
	bindings   []*BindingDeclaration
	publishers []*PublisherDeclaration
	consumers  []*ConsumerDeclaration
}

func (m *mockRegistry) RegisterExchange(e *ExchangeDeclaration) {
	m.Called(e)
	m.exchanges = append(m.exchanges, e)
}

func (m *mockRegistry) RegisterQueue(q *QueueDeclaration) {
	m.Called(q)
	m.queues = append(m.queues, q)
}

func (m *mockRegistry) RegisterBinding(b *BindingDeclaration) {
	m.Called(b)
	m.bindings = append(m.bindings, b)
}

func (m *mockRegistry) RegisterPublisher(p *PublisherDeclaration) {
	m.Called(p)
	m.publishers = append(m.publishers, p)
}

func (m *mockRegistry) RegisterConsumer(c *ConsumerDeclaration) {
	m.Called(c)
	m.consumers = append(m.consumers, c)
}

// Additional methods required by RegistryInterface
func (m *mockRegistry) DeclareInfrastructure(ctx context.Context) error {
	args := m.MethodCalled("DeclareInfrastructure", ctx)
	return args.Error(0)
}

func (m *mockRegistry) StartConsumers(ctx context.Context) error {
	args := m.MethodCalled("StartConsumers", ctx)
	return args.Error(0)
}

func (m *mockRegistry) StopConsumers(ctx context.Context) {
	m.Called(ctx)
}

func (m *mockRegistry) Exchanges() map[string]*ExchangeDeclaration {
	args := m.Called()
	return args.Get(0).(map[string]*ExchangeDeclaration)
}

func (m *mockRegistry) Queues() map[string]*QueueDeclaration {
	args := m.Called()
	return args.Get(0).(map[string]*QueueDeclaration)
}

func (m *mockRegistry) Bindings() []*BindingDeclaration {
	args := m.Called()
	return args.Get(0).([]*BindingDeclaration)
}

func (m *mockRegistry) Publishers() []*PublisherDeclaration {
	args := m.Called()
	return args.Get(0).([]*PublisherDeclaration)
}

func (m *mockRegistry) Consumers() []*ConsumerDeclaration {
	args := m.Called()
	return args.Get(0).([]*ConsumerDeclaration)
}

func (m *mockRegistry) ValidateConsumer(consumerTag string) bool {
	args := m.Called(consumerTag)
	return args.Bool(0)
}

func (m *mockRegistry) ValidatePublisher(exchange, routingKey string) bool {
	args := m.Called(exchange, routingKey)
	return args.Bool(0)
}

func TestNewDeclarations(t *testing.T) {
	t.Run("creates empty declarations", func(t *testing.T) {
		decls := NewDeclarations()

		assert.NotNil(t, decls)
		assert.NotNil(t, decls.Exchanges)
		assert.NotNil(t, decls.Queues)
		assert.NotNil(t, decls.Bindings)
		assert.NotNil(t, decls.Publishers)
		assert.NotNil(t, decls.Consumers())

		assert.Empty(t, decls.Exchanges)
		assert.Empty(t, decls.Queues)
		assert.Empty(t, decls.Bindings)
		assert.Empty(t, decls.Publishers)
		assert.Empty(t, decls.Consumers())
	})
}

func TestDeclarationsRegisterExchange(t *testing.T) {
	t.Run("registers exchange with deep copy", func(t *testing.T) {
		decls := NewDeclarations()
		exchange := &ExchangeDeclaration{
			Name:       testExchange,
			Type:       ExchangeTypeTopic,
			Durable:    true,
			AutoDelete: false,
			Internal:   false,
			NoWait:     false,
			Args:       map[string]any{testKey: testValue},
		}

		decls.RegisterExchange(exchange)

		assert.Len(t, decls.Exchanges, 1)
		registered := decls.Exchanges[testExchange]
		assert.NotNil(t, registered)
		assert.Equal(t, exchange.Name, registered.Name)
		assert.Equal(t, exchange.Type, registered.Type)
		assert.Equal(t, exchange.Durable, registered.Durable)
		assert.Equal(t, testValue, registered.Args[testKey])

		// Verify it's a deep copy by modifying original
		exchange.Name = modifiedValue
		exchange.Args[testKey] = modifiedValue
		assert.Equal(t, testExchange, registered.Name)
		assert.Equal(t, testValue, registered.Args[testKey])
	})

	t.Run("handles nil exchange", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterExchange(nil)

		assert.Empty(t, decls.Exchanges)
	})

	t.Run("handles nil args", func(t *testing.T) {
		decls := NewDeclarations()
		exchange := &ExchangeDeclaration{
			Name: testExchange,
			Type: ExchangeTypeDirect,
			Args: nil,
		}

		decls.RegisterExchange(exchange)

		registered := decls.Exchanges[testExchange]
		assert.NotNil(t, registered.Args)
		assert.Empty(t, registered.Args)
	})

	t.Run("keeps the first declaration and records a type conflict", func(t *testing.T) {
		decls := NewDeclarations()
		exchange1 := &ExchangeDeclaration{Name: testName, Type: ExchangeTypeDirect}
		exchange2 := &ExchangeDeclaration{Name: testName, Type: ExchangeTypeTopic}

		decls.RegisterExchange(exchange1)
		decls.RegisterExchange(exchange2)

		assert.Len(t, decls.Exchanges, 1)
		assert.Equal(t, ExchangeTypeDirect, decls.Exchanges[testName].Type, "first wins; the repeat does not mutate the store")
		require.Error(t, decls.Validate(), "the rejected repeat is recorded as a conflict, not merged")
	})
}

func TestDeclarationsRegisterQueue(t *testing.T) {
	t.Run("registers queue with deep copy", func(t *testing.T) {
		decls := NewDeclarations()
		queue := &QueueDeclaration{
			Name:       testQueue,
			Durable:    true,
			AutoDelete: false,
			Exclusive:  false,
			NoWait:     false,
			Args:       map[string]any{mapKeyTTL: ttlValue3600},
		}

		decls.RegisterQueue(queue)

		assert.Len(t, decls.Queues, 1)
		registered := decls.Queues[testQueue]
		assert.NotNil(t, registered)
		assert.Equal(t, queue.Name, registered.Name)
		assert.Equal(t, queue.Durable, registered.Durable)
		assert.Equal(t, ttlValue3600, registered.Args[mapKeyTTL])

		// Verify deep copy
		queue.Name = modifiedValue
		queue.Args[mapKeyTTL] = ttlValue7200
		assert.Equal(t, testQueue, registered.Name)
		assert.Equal(t, ttlValue3600, registered.Args[mapKeyTTL])
	})

	t.Run("handles nil queue", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterQueue(nil)

		assert.Empty(t, decls.Queues)
	})

	t.Run("handles nil args", func(t *testing.T) {
		decls := NewDeclarations()
		queue := &QueueDeclaration{Name: testQueue, Args: nil}

		decls.RegisterQueue(queue)

		registered := decls.Queues[testQueue]
		assert.NotNil(t, registered.Args)
		assert.Empty(t, registered.Args)
	})
}

func TestDeclarationsRegisterBinding(t *testing.T) {
	t.Run("registers binding with deep copy", func(t *testing.T) {
		decls := NewDeclarations()
		binding := &BindingDeclaration{
			Queue:      testQueue,
			Exchange:   testExchange,
			RoutingKey: testRoutingKey,
			NoWait:     false,
			Args:       map[string]any{mapKeyBinding: testArg},
		}

		decls.RegisterBinding(binding)

		assert.Len(t, decls.Bindings, 1)
		registered := decls.Bindings[0]
		assert.Equal(t, binding.Queue, registered.Queue)
		assert.Equal(t, binding.Exchange, registered.Exchange)
		assert.Equal(t, binding.RoutingKey, registered.RoutingKey)
		assert.Equal(t, testArg, registered.Args[mapKeyBinding])

		// Verify deep copy
		binding.Queue = modifiedValue
		binding.Args[mapKeyBinding] = modifiedValue
		assert.Equal(t, testQueue, registered.Queue)
		assert.Equal(t, testArg, registered.Args[mapKeyBinding])
	})

	t.Run("handles nil binding", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterBinding(nil)

		assert.Empty(t, decls.Bindings)
	})

	t.Run("appends multiple bindings", func(t *testing.T) {
		decls := NewDeclarations()
		binding1 := &BindingDeclaration{Queue: testQueue1, Exchange: testExchange1}
		binding2 := &BindingDeclaration{Queue: testQueue2, Exchange: testExchange2}

		decls.RegisterBinding(binding1)
		decls.RegisterBinding(binding2)

		assert.Len(t, decls.Bindings, 2)
		assert.Equal(t, testQueue1, decls.Bindings[0].Queue)
		assert.Equal(t, testQueue2, decls.Bindings[1].Queue)
	})
}

func TestDeclarationsRegisterPublisher(t *testing.T) {
	t.Run("registers publisher with deep copy", func(t *testing.T) {
		decls := NewDeclarations()
		publisher := &PublisherDeclaration{
			Exchange:    testExchange,
			RoutingKey:  testRoutingKey,
			EventType:   testEventType,
			Description: descUserCreation,
			Mandatory:   true,
			Immediate:   false,
			Headers:     map[string]any{mapKeyVersion: version10},
		}

		decls.RegisterPublisher(publisher)

		assert.Len(t, decls.Publishers, 1)
		registered := decls.Publishers[0]
		assert.Equal(t, publisher.Exchange, registered.Exchange)
		assert.Equal(t, publisher.EventType, registered.EventType)
		assert.Equal(t, version10, registered.Headers[mapKeyVersion])

		// Verify deep copy
		publisher.EventType = modifiedValue
		publisher.Headers[mapKeyVersion] = version20
		assert.Equal(t, testEventType, registered.EventType)
		assert.Equal(t, version10, registered.Headers[mapKeyVersion])
	})

	t.Run("handles nil publisher", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterPublisher(nil)

		assert.Empty(t, decls.Publishers)
	})

	t.Run("handles nil headers", func(t *testing.T) {
		decls := NewDeclarations()
		publisher := &PublisherDeclaration{Exchange: testName, Headers: nil}

		decls.RegisterPublisher(publisher)

		registered := decls.Publishers[0]
		assert.NotNil(t, registered.Headers)
		assert.Empty(t, registered.Headers)
	})
}

func TestDeclarationsRegisterConsumer(t *testing.T) {
	t.Run("registers consumer", func(t *testing.T) {
		decls := NewDeclarations()
		handler := &mockHandler{}
		consumer := &ConsumerDeclaration{
			Queue:       testQueue,
			Consumer:    testConsumer,
			AutoAck:     false,
			Exclusive:   true,
			NoLocal:     false,
			NoWait:      false,
			EventType:   testEventType,
			Description: descProcessUser,
			Handler:     handler,
		}

		decls.RegisterConsumer(consumer)

		consumers := decls.Consumers()
		assert.Len(t, consumers, 1)
		registered := consumers[0]
		assert.Equal(t, consumer.Queue, registered.Queue)
		assert.Equal(t, consumer.EventType, registered.EventType)
		assert.Equal(t, handler, registered.Handler)
	})

	t.Run("handles nil consumer", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterConsumer(nil)

		assert.Empty(t, decls.Consumers())
	})

	t.Run("panics on duplicate consumer registration", func(t *testing.T) {
		decls := NewDeclarations()
		handler := &mockHandler{}
		consumer := &ConsumerDeclaration{
			Queue:     testQueue,
			Consumer:  testConsumer,
			EventType: testEventType,
			Handler:   handler,
		}

		// First registration succeeds
		decls.RegisterConsumer(consumer)

		// Verify registered
		consumers := decls.Consumers()
		assert.Len(t, consumers, 1)
		assert.Equal(t, testQueue, consumers[0].Queue)

		// Second registration with same queue+consumer+event_type panics
		assert.Panics(t, func() {
			decls.RegisterConsumer(consumer)
		})
	})

	t.Run("allows different queue with same consumer tag", func(t *testing.T) {
		decls := NewDeclarations()

		// Different queues with same consumer tag and event type are allowed
		assert.NotPanics(t, func() {
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue1,
				Consumer:  genericConsumer,
				EventType: testEventType,
			})
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue2,
				Consumer:  genericConsumer,
				EventType: testEventType,
			})
		})

		assert.Len(t, decls.Consumers(), 2)
	})

	t.Run("allows same queue with different consumer tag", func(t *testing.T) {
		decls := NewDeclarations()

		// Same queue with different consumer tags are allowed
		assert.NotPanics(t, func() {
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue,
				Consumer:  testConsumer1,
				EventType: testEventType,
			})
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue,
				Consumer:  testConsumer2,
				EventType: testEventType,
			})
		})

		assert.Len(t, decls.Consumers(), 2)
	})

	t.Run("allows same queue+consumer with different event type", func(t *testing.T) {
		decls := NewDeclarations()

		// Same queue+consumer with different event types are allowed
		assert.NotPanics(t, func() {
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue,
				Consumer:  genericConsumer,
				EventType: testEvent1,
			})
			decls.RegisterConsumer(&ConsumerDeclaration{
				Queue:     testQueue,
				Consumer:  genericConsumer,
				EventType: testEvent2,
			})
		})

		assert.Len(t, decls.Consumers(), 2)
	})

	t.Run("Consumers returns consumers in registration order", func(t *testing.T) {
		decls := NewDeclarations()

		decls.RegisterConsumer(&ConsumerDeclaration{
			Queue:     testQueue1,
			Consumer:  testConsumer1,
			EventType: testEvent1,
		})
		decls.RegisterConsumer(&ConsumerDeclaration{
			Queue:     testQueue2,
			Consumer:  testConsumer2,
			EventType: testEvent2,
		})
		decls.RegisterConsumer(&ConsumerDeclaration{
			Queue:     testQueue3,
			Consumer:  testConsumer3,
			EventType: testEvent3,
		})

		consumers := decls.Consumers()
		assert.Len(t, consumers, 3)
		assert.Equal(t, testQueue1, consumers[0].Queue)
		assert.Equal(t, testQueue2, consumers[1].Queue)
		assert.Equal(t, testQueue3, consumers[2].Queue)
	})
}

func TestDeclarationsValidate(t *testing.T) {
	t.Run("valid declarations", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterExchange(&ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic})
		decls.RegisterQueue(&QueueDeclaration{Name: testQueue})
		decls.RegisterBinding(&BindingDeclaration{Queue: testQueue, Exchange: testExchange})
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: testExchange})
		decls.RegisterConsumer(&ConsumerDeclaration{Queue: testQueue})

		err := decls.Validate()

		assert.NoError(t, err)
	})

	t.Run("binding references a queue absent from the set", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterExchange(&ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic})
		decls.RegisterBinding(&BindingDeclaration{Queue: missingQueue, Exchange: testExchange})

		err := decls.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), `binding references queue "missing-queue", absent from this declaration set `+
			`(a local check; the broker was not contacted): declare it with DeclareQueue`)
	})

	t.Run("binding references an exchange absent from the set", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterQueue(&QueueDeclaration{Name: testQueue})
		decls.RegisterBinding(&BindingDeclaration{Queue: testQueue, Exchange: missingExchange})

		err := decls.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), `binding references exchange "missing-exchange", absent from this declaration set `+
			`(a local check; the broker was not contacted): declare it, or mark it external with `+
			`DeclareExternalExchange when another service owns it`)
	})

	t.Run("consumer references a queue absent from the set", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterConsumer(&ConsumerDeclaration{Queue: missingQueue})

		err := decls.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), `consumer references queue "missing-queue", absent from this declaration set `+
			`(a local check; the broker was not contacted): declare it with DeclareQueue`)
	})

	t.Run("publisher references an exchange absent from the set", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: missingExchange})

		err := decls.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), `publisher references exchange "missing-exchange", absent from this declaration set `+
			`(a local check; the broker was not contacted): declare it, or mark it external with `+
			`DeclareExternalExchange when another service owns it`)
	})

	t.Run("publisher on the default exchange needs no declaration", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: "", RoutingKey: "orders.processing"})

		assert.NoError(t, decls.Validate())
	})

	t.Run("default-exchange publisher without a routing key is rejected", func(t *testing.T) {
		// What an omitted Exchange looks like: nothing is bound to "", publishes are
		// not Mandatory by default, so the broker would take the message and drop it.
		decls := NewDeclarations()
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: "", RoutingKey: "", EventType: "OrderCreated"})

		err := decls.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "publisher on the default exchange has no routing key")
		assert.Contains(t, err.Error(), `(event type "OrderCreated")`)
	})

	t.Run("default-exchange publisher error omits an unset event type", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: "", RoutingKey: ""})

		err := decls.Validate()

		require.Error(t, err)
		assert.NotContains(t, err.Error(), "event type")
	})

	t.Run("empty declarations are valid", func(t *testing.T) {
		decls := NewDeclarations()

		err := decls.Validate()

		assert.NoError(t, err)
	})
}

func TestDeclarationsReplayToRegistry(t *testing.T) {
	t.Run("replays all declarations in correct order", func(t *testing.T) {
		decls := NewDeclarations()
		mockReg := &mockRegistry{}

		// Set up declarations
		exchange := &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic}
		queue := &QueueDeclaration{Name: testQueue}
		binding := &BindingDeclaration{Queue: testQueue, Exchange: testExchange}
		publisher := &PublisherDeclaration{Exchange: testExchange}
		consumer := &ConsumerDeclaration{Queue: testQueue}

		decls.RegisterExchange(exchange)
		decls.RegisterQueue(queue)
		decls.RegisterBinding(binding)
		decls.RegisterPublisher(publisher)
		decls.RegisterConsumer(consumer)

		// Set up expectations
		mockReg.On("RegisterExchange", mock.AnythingOfType("*messaging.ExchangeDeclaration"))
		mockReg.On("RegisterQueue", mock.AnythingOfType("*messaging.QueueDeclaration"))
		mockReg.On("RegisterBinding", mock.AnythingOfType("*messaging.BindingDeclaration"))
		mockReg.On("RegisterPublisher", mock.AnythingOfType("*messaging.PublisherDeclaration"))
		mockReg.On("RegisterConsumer", mock.AnythingOfType("*messaging.ConsumerDeclaration"))

		err := decls.ReplayToRegistry(mockReg)

		require.NoError(t, err)
		mockReg.AssertExpectations(t)

		// Verify order: exchanges first, then queues, then bindings, then publishers/consumers
		assert.Len(t, mockReg.exchanges, 1)
		assert.Len(t, mockReg.queues, 1)
		assert.Len(t, mockReg.bindings, 1)
		assert.Len(t, mockReg.publishers, 1)
		assert.Len(t, mockReg.consumers, 1)
	})

	t.Run("handles nil registry", func(t *testing.T) {
		decls := NewDeclarations()

		err := decls.ReplayToRegistry(nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "registry is nil")
	})

	t.Run("handles empty declarations", func(t *testing.T) {
		decls := NewDeclarations()
		mockReg := &mockRegistry{}

		err := decls.ReplayToRegistry(mockReg)

		require.NoError(t, err)
		assert.Empty(t, mockReg.exchanges)
		assert.Empty(t, mockReg.queues)
		assert.Empty(t, mockReg.bindings)
		assert.Empty(t, mockReg.publishers)
		assert.Empty(t, mockReg.consumers)
	})
}

func TestDeclarationsStats(t *testing.T) {
	t.Run("returns correct counts", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterExchange(&ExchangeDeclaration{Name: shortExchange1, Type: ExchangeTypeTopic})
		decls.RegisterExchange(&ExchangeDeclaration{Name: shortExchange2, Type: ExchangeTypeDirect})
		decls.RegisterQueue(&QueueDeclaration{Name: shortQueue1})
		decls.RegisterBinding(&BindingDeclaration{Queue: shortQueue1, Exchange: shortExchange1})
		decls.RegisterBinding(&BindingDeclaration{Queue: shortQueue1, Exchange: shortExchange2})
		decls.RegisterBinding(&BindingDeclaration{Queue: shortQueue1, Exchange: shortExchange1, RoutingKey: "different"})
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: shortExchange1})
		decls.RegisterConsumer(&ConsumerDeclaration{Queue: shortQueue1})

		stats := decls.Stats()

		assert.Equal(t, 2, stats.Exchanges)
		assert.Equal(t, 1, stats.Queues)
		assert.Equal(t, 3, stats.Bindings)
		assert.Equal(t, 1, stats.Publishers)
		assert.Equal(t, 1, stats.Consumers)
	})

	t.Run("empty declarations return zero counts", func(t *testing.T) {
		decls := NewDeclarations()

		stats := decls.Stats()

		assert.Equal(t, 0, stats.Exchanges)
		assert.Equal(t, 0, stats.Queues)
		assert.Equal(t, 0, stats.Bindings)
		assert.Equal(t, 0, stats.Publishers)
		assert.Equal(t, 0, stats.Consumers)
	})
}

func TestDeclarationsClone(t *testing.T) {
	t.Run("creates deep copy of all declarations", func(t *testing.T) {
		decls := NewDeclarations()
		handler := &mockHandler{}

		decls.RegisterExchange(&ExchangeDeclaration{
			Name: testExchange,
			Type: ExchangeTypeTopic,
			Args: map[string]any{testKey: testValue},
		})
		decls.RegisterQueue(&QueueDeclaration{
			Name: testQueue,
			Args: map[string]any{mapKeyTTL: ttlValue3600},
		})
		decls.RegisterBinding(&BindingDeclaration{
			Queue:    testQueue,
			Exchange: testExchange,
			Args:     map[string]any{mapKeyBinding: testArg},
		})
		decls.RegisterPublisher(&PublisherDeclaration{
			Exchange: testExchange,
			Headers:  map[string]any{mapKeyVersion: version10},
		})
		decls.RegisterConsumer(&ConsumerDeclaration{
			Queue:   testQueue,
			Handler: handler,
		})

		clone := decls.Clone()

		// Verify all counts match
		assert.Len(t, clone.Exchanges, len(decls.Exchanges))
		assert.Len(t, clone.Queues, len(decls.Queues))
		assert.Len(t, clone.Bindings, len(decls.Bindings))
		assert.Len(t, clone.Publishers, len(decls.Publishers))
		assert.Len(t, clone.Consumers(), len(decls.Consumers()))

		// Verify deep copy of exchanges
		originalExchange := decls.Exchanges[testExchange]
		clonedExchange := clone.Exchanges[testExchange]
		assert.Equal(t, originalExchange.Name, clonedExchange.Name)
		assert.Equal(t, originalExchange.Args[testKey], clonedExchange.Args[testKey])

		// Modify original and verify clone is unaffected
		originalExchange.Name = modifiedValue
		originalExchange.Args[testKey] = modifiedValue
		assert.Equal(t, testExchange, clonedExchange.Name)
		assert.Equal(t, testValue, clonedExchange.Args[testKey])

		// Verify handlers are shared (shallow copy)
		assert.Equal(t, handler, clone.Consumers()[0].Handler)
	})

	t.Run("handles nil args in clone", func(t *testing.T) {
		decls := NewDeclarations()
		decls.RegisterExchange(&ExchangeDeclaration{Name: testName, Args: nil})
		decls.RegisterQueue(&QueueDeclaration{Name: testName, Args: nil})
		decls.RegisterBinding(&BindingDeclaration{Queue: testName, Exchange: testName, Args: nil})
		decls.RegisterPublisher(&PublisherDeclaration{Exchange: testName, Headers: nil})

		clone := decls.Clone()

		assert.NotNil(t, clone.Exchanges[testName].Args)
		assert.NotNil(t, clone.Queues[testName].Args)
		assert.NotNil(t, clone.Bindings[0].Args)
		assert.NotNil(t, clone.Publishers[0].Headers)
	})

	t.Run("clone of empty declarations", func(t *testing.T) {
		decls := NewDeclarations()

		clone := decls.Clone()

		assert.NotNil(t, clone)
		assert.Empty(t, clone.Exchanges)
		assert.Empty(t, clone.Queues)
		assert.Empty(t, clone.Bindings)
		assert.Empty(t, clone.Publishers)
		assert.Empty(t, clone.Consumers())
	})
}

// TestRegisterConsumerPreservesWorkerPoolConfig verifies that Workers and PrefetchCount
// fields are preserved during consumer registration (regression test for v0.17.0 bug).
func TestRegisterConsumerPreservesWorkerPoolConfig(t *testing.T) {
	decls := NewDeclarations()

	consumer := &ConsumerDeclaration{
		Queue:         testQueue,
		Consumer:      testConsumer,
		EventType:     testEventType,
		Handler:       &mockHandler{},
		Workers:       48,
		PrefetchCount: 480,
	}

	decls.RegisterConsumer(consumer)

	consumers := decls.Consumers()
	assert.Len(t, consumers, 1)
	assert.Equal(t, 48, consumers[0].Workers, "Workers field should be preserved during registration")
	assert.Equal(t, 480, consumers[0].PrefetchCount, "PrefetchCount field should be preserved during registration")
}

// TestClonePreservesWorkerPoolConfig verifies that Workers and PrefetchCount
// fields are preserved during declaration cloning (regression test for v0.17.0 bug).
func TestClonePreservesWorkerPoolConfig(t *testing.T) {
	original := NewDeclarations()
	original.RegisterConsumer(&ConsumerDeclaration{
		Queue:         testQueue,
		Consumer:      testConsumer,
		EventType:     testEventType,
		Handler:       &mockHandler{},
		Workers:       48,
		PrefetchCount: 480,
	})

	clone := original.Clone()
	consumers := clone.Consumers()

	assert.Len(t, consumers, 1)
	assert.Equal(t, 48, consumers[0].Workers, "Workers field should be preserved during cloning")
	assert.Equal(t, 480, consumers[0].PrefetchCount, "PrefetchCount field should be preserved during cloning")
}

// TestReplayToRegistryPreservesWorkerPoolConfig verifies that Workers and PrefetchCount
// are propagated correctly through the entire declaration pipeline.
func TestReplayToRegistryPreservesWorkerPoolConfig(t *testing.T) {
	decls := NewDeclarations()
	decls.RegisterConsumer(&ConsumerDeclaration{
		Queue:         testQueue,
		Consumer:      testConsumer,
		EventType:     testEventType,
		Handler:       &mockHandler{},
		Workers:       48,
		PrefetchCount: 480,
	})

	registry := &mockRegistry{}
	registry.On("RegisterConsumer", mock.Anything).Return()

	err := decls.ReplayToRegistry(registry)
	require.NoError(t, err)

	assert.Len(t, registry.consumers, 1)
	assert.Equal(t, 48, registry.consumers[0].Workers, "Workers should propagate through ReplayToRegistry")
	assert.Equal(t, 480, registry.consumers[0].PrefetchCount, "PrefetchCount should propagate through ReplayToRegistry")
}

// TestDeclarationsIsEmpty covers the IsEmpty fast-path. The function delegates
// to Stats(), so we only need to verify the empty and non-empty branches.
func TestDeclarationsIsEmpty(t *testing.T) {
	t.Run("empty declarations", func(t *testing.T) {
		d := NewDeclarations()
		assert.True(t, d.IsEmpty())
	})

	t.Run("becomes non-empty after a single registration", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{Name: testQueue})
		assert.False(t, d.IsEmpty())
	})
}

// TestDeclarationsIsEmptyMatchesZeroStats pins IsEmpty to the zero-value
// comparison for every declaration kind on its own, so a kind whose count
// IsEmpty stops consulting shows up here.
func TestDeclarationsIsEmptyMatchesZeroStats(t *testing.T) {
	tests := []struct {
		name     string
		register func(*Declarations)
		want     DeclarationStats
	}{
		{"exchange_only", func(d *Declarations) {
			d.RegisterExchange(&ExchangeDeclaration{Name: shortExchange1, Type: ExchangeTypeTopic})
		}, DeclarationStats{Exchanges: 1}},
		{"queue_only", func(d *Declarations) { d.RegisterQueue(&QueueDeclaration{Name: shortQueue1}) }, DeclarationStats{Queues: 1}},
		{"binding_only", func(d *Declarations) {
			d.RegisterBinding(&BindingDeclaration{Queue: shortQueue1, Exchange: shortExchange1})
		}, DeclarationStats{Bindings: 1}},
		{"publisher_only", func(d *Declarations) { d.RegisterPublisher(&PublisherDeclaration{Exchange: shortExchange1}) }, DeclarationStats{Publishers: 1}},
		{"consumer_only", func(d *Declarations) { d.RegisterConsumer(&ConsumerDeclaration{Queue: shortQueue1}) }, DeclarationStats{Consumers: 1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			tt.register(d)
			assert.Equal(t, tt.want, d.Stats())
			assert.Equal(t, tt.want == DeclarationStats{}, d.IsEmpty(),
				"IsEmpty must track the zero-value comparison; the oracle is the table's expected Stats, not a re-call of IsEmpty's own body")
		})
	}
}

// TestRegisterConsumerCopiesEveryField is a tripwire, not a behavior test.
// RegisterConsumer deep-copies a ConsumerDeclaration field by field, so a field
// added to the struct but forgotten in that copy is silently dropped — which is
// exactly how TenantOptional was lost until the replay hash happened to notice.
// This fills every field with a non-zero value by reflection and compares the
// stored copy to the original, so the NEXT missed field fails here instead.
func TestRegisterConsumerCopiesEveryField(t *testing.T) {
	original := &ConsumerDeclaration{}
	fillNonZero(t, reflect.ValueOf(original).Elem())

	d := NewDeclarations()
	d.RegisterQueue(&QueueDeclaration{Name: original.Queue})
	d.RegisterConsumer(original)

	require.Len(t, d.consumerOrder, 1)
	stored := d.consumerIndex[d.consumerOrder[0]]

	assertConsumerCopied(t, original, stored, "RegisterConsumer's deep copy")
	assert.NotSame(t, original, stored, "the declaration must be copied, not aliased")

	// Args must be a copy of the caller's map, not a reference to it. Comparing the
	// two fields' addresses would pass no matter what — they are fields of different
	// structs — so mutate the caller's map and prove the stored one does not follow.
	original.Args["added-after-registration"] = true
	assert.NotContains(t, stored.Args, "added-after-registration",
		"Args aliases the caller's map; a later caller mutation would rewrite a registered declaration")
}

// assertConsumerCopied compares a copied ConsumerDeclaration to its source field
// by field. A non-nil func is never DeepEqual to anything, so a func field is
// checked for surviving the copy and cleared before the whole-struct comparison.
func assertConsumerCopied(t *testing.T, original, copied *ConsumerDeclaration, site string) {
	t.Helper()
	from, to := reflect.ValueOf(original).Elem(), reflect.ValueOf(copied).Elem()
	for i := range from.NumField() {
		if from.Field(i).Kind() != reflect.Func {
			continue
		}
		assert.Falsef(t, to.Field(i).IsNil(), "%s dropped func field %s; add it to the copy in declarations.go",
			site, from.Type().Field(i).Name)
		from.Field(i).SetZero()
		to.Field(i).SetZero()
	}
	assert.Equalf(t, original, copied, "%s dropped a field; add it to the copy in declarations.go", site)
}

// TestCloneCopiesEveryConsumerField is the same tripwire for Clone, the third
// place a ConsumerDeclaration is copied field by field.
func TestCloneCopiesEveryConsumerField(t *testing.T) {
	original := &ConsumerDeclaration{}
	fillNonZero(t, reflect.ValueOf(original).Elem())

	d := NewDeclarations()
	d.RegisterQueue(&QueueDeclaration{Name: original.Queue})
	d.RegisterConsumer(original)
	clone := d.Clone()

	assert.Equal(t, d.Hash(), clone.Hash(), "a clone must hash identically to its source")
	require.Len(t, clone.consumerOrder, 1)
	// Last: the comparison clears the func fields it has checked.
	assertConsumerCopied(t, d.consumerIndex[d.consumerOrder[0]], clone.consumerIndex[clone.consumerOrder[0]], "Clone")
}

// TestDeclarationStatsFieldSetIsPinned is a tripwire, not a behavior test. A
// sixth DeclarationStats field compiles and passes the suite today, so the
// struct can grow while the sites enumerating its fields fall behind. This pins
// the ordered field set so an addition fails here, naming those sites. It only
// ALERTS: it does not enforce that they were updated, and a maintainer can
// satisfy it by editing the golden list alone. A RENAME needs no coverage — it
// is already a hard compile break through Stats() and IsEmpty().
func TestDeclarationStatsFieldSetIsPinned(t *testing.T) {
	statsType := reflect.TypeOf(DeclarationStats{})
	fields := make([]string, 0, statsType.NumField())
	for i := range statsType.NumField() {
		fields = append(fields, statsType.Field(i).Name)
	}

	assert.Equal(t, []string{"Exchanges", "Queues", "Bindings", "Publishers", "Consumers"}, fields,
		"DeclarationStats changed shape; update every site that enumerates its fields: "+
			"logDeclStats, Declarations.Stats, "+
			"assertMessagingConfiguredIfDeclared, assertDeclarationCounts, TestDeclarationsStats, "+
			"TestDeclarationsIsEmptyMatchesZeroStats, "+
			"TestPrepareRuntimeErrorListsDeclarationCountsInStructOrder, "+
			"wiki/messaging.md and llms.txt")
}

// fillNonZero sets every field of a struct to a non-zero value of its type, so a
// copy that skips one is detectable. It fails the test on a kind it does not know
// how to fill rather than leaving that field zero and silently weakening the
// tripwire.
func fillNonZero(t *testing.T, v reflect.Value) {
	t.Helper()
	for i := range v.NumField() {
		field := v.Field(i)
		name := v.Type().Field(i).Name
		switch field.Kind() {
		case reflect.String:
			field.SetString("filled-" + name)
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int:
			field.SetInt(7)
		case reflect.Map:
			m := reflect.MakeMap(field.Type())
			m.SetMapIndex(reflect.ValueOf("k"), reflect.ValueOf(any("v")))
			field.Set(m)
		case reflect.Interface:
			require.Truef(t, reflect.TypeOf(&mockHandler{}).Implements(field.Type()),
				"field %s is an interface this filler cannot populate", name)
			field.Set(reflect.ValueOf(&mockHandler{}))
		case reflect.Func:
			// Never called: the tripwire only asks whether the copy kept it.
			field.Set(reflect.MakeFunc(field.Type(), func([]reflect.Value) []reflect.Value { return nil }))
		default:
			t.Fatalf("field %s has kind %s, which fillNonZero does not know how to fill; "+
				"extend it so this tripwire keeps covering every field", name, field.Kind())
		}
	}
}

// TestDeclarationsHashSeparatesTenantOptional pins that the replay hash tells two
// consumer sets apart when only TenantOptional differs. Without it a tenancy change
// would reuse a cached replay and leave the old fail-closed posture in force.
// TestDefaultExchangeTypedPublisherPublishesByQueueName pairs the Validate
// exemption with what it exists for: reaching one queue directly through the
// typed publish door.
func TestDefaultExchangeTypedPublisherPublishesByQueueName(t *testing.T) {
	const queue = "orders.processing"

	decls := NewDeclarations()
	decls.DeclareQueue(queue)
	pub := DeclareTypedPublisher[orderCreated](decls, &PublisherOptions{
		Exchange:   "",
		RoutingKey: queue,
		EventType:  "OrderCreated",
	})
	require.NoError(t, decls.Validate())

	client := &capturingPublishClient{}
	require.NoError(t, pub.Publish(t.Context(), client, orderCreated{OrderID: 9}))

	frames := client.captured()
	require.Len(t, frames, 1)
	assert.Empty(t, frames[0].options.Exchange, "publishes to the default exchange")
	assert.Equal(t, queue, frames[0].options.RoutingKey, "routed by queue name")
}

func TestDeclarationsHashSeparatesTenantOptional(t *testing.T) {
	build := func(optional bool) *Declarations {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{Name: testQueueName})
		d.RegisterConsumer(&ConsumerDeclaration{
			Queue:          testQueueName,
			Consumer:       "consumer-tag",
			EventType:      testEventType,
			TenantOptional: optional,
		})
		return d
	}

	assert.NotEqual(t, build(false).Hash(), build(true).Hash())
	// Hoisted: two independent calls, not one expression compared with itself —
	// that is the determinism this pins.
	firstHash := build(true).Hash()
	secondHash := build(true).Hash()
	assert.Equal(t, firstHash, secondHash, "the hash stays deterministic")
}

func TestDeclarationsHashSeparatesARefusalHandler(t *testing.T) {
	build := func(onRefused RefusalHandler) *Declarations {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{Name: testQueueName})
		d.RegisterConsumer(&ConsumerDeclaration{
			Queue: testQueueName, Consumer: "consumer-tag", EventType: testEventType, OnRefused: onRefused,
		})
		return d
	}
	dispose := func(context.Context, *amqp.Delivery, error) error { return nil }

	assert.NotEqual(t, build(nil).Hash(), build(dispose).Hash())
}

// TestDeclarationsHashCoversAllArgTypes exercises Hash() with a publisher whose
// Args map contains every supported value type. This drives writeMapArgs through
// each typed branch (string/int/int64/bool/float64/default) and exercises
// writeInt64 / writeFloat64.
func TestDeclarationsHashCoversAllArgTypes(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(&ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Durable: true})
	d.RegisterQueue(&QueueDeclaration{
		Name:    testQueue,
		Durable: true,
		Args: map[string]any{
			"string_arg":  "value",
			"int_arg":     int(42),
			"int64_arg":   int64(1024),
			"bool_arg":    true,
			"float64_arg": 1.5,
			"other_arg":   []string{"non-primitive falls to fmt.Fprintf branch"},
		},
	})
	d.RegisterBinding(&BindingDeclaration{Queue: testQueue, Exchange: testExchange, RoutingKey: testRoutingKey})
	d.RegisterPublisher(&PublisherDeclaration{
		Exchange:   testExchange,
		RoutingKey: testRoutingKey,
		EventType:  eventTestEvent,
	})

	first := d.Hash()
	assert.NotZero(t, first, "Hash with multi-typed args must be deterministic and non-zero")

	// Second call must return the same value — confirms map-iteration order is
	// neutralized by the sorted-keys logic inside writeMapArgs.
	second := d.Hash()
	assert.Equal(t, first, second, "Hash must be deterministic across calls regardless of map iteration order")
}

// --- Queue re-declaration merge semantics ---

const (
	mergeQueue  = "orders.events.queue"
	mergeQueueB = "payments.events.queue"
	mergeQueueC = "shipping.events.queue"

	// Chosen so sorted Args iteration order is a-key < b-key < z-key.
	argKeyA = "a-key"
	argKeyB = "b-key"
	argKeyZ = "z-key"
)

// TestRegisterQueueMergePreservesDLQArgs pins the regression: before the merge,
// whichever of the two declarations ran last replaced the other outright, so one
// ordering silently reverted dead-lettering to "drop on handler error".
func TestRegisterQueueMergePreservesDLQArgs(t *testing.T) {
	t.Run("dlq_first_then_plain", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareQueueWithDLQ(mergeQueue, nil)
		d.DeclareQueue(mergeQueue)

		require.NoError(t, d.Validate())
		assert.Len(t, d.Queues, 2, "primary queue plus its parking queue")
		assert.Equal(t, mergeQueue+".dlx", d.Queues[mergeQueue].Args[dlxArgKey])
	})

	t.Run("plain_first_then_dlq", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareQueue(mergeQueue)
		d.DeclareQueueWithDLQ(mergeQueue, nil)

		require.NoError(t, d.Validate())
		assert.Equal(t, mergeQueue+".dlx", d.Queues[mergeQueue].Args[dlxArgKey])
	})

	// The cross-module shape: one module declares the queue with its own broker
	// args, another adds dead-lettering. Neither call site can see the other, and
	// before the merge the later one wiped the earlier one's args wholesale.
	t.Run("custom_args_survive_a_later_dlq_declaration", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{
			Name:    mergeQueue,
			Durable: true,
			Args:    map[string]any{mapKeyTTL: ttlValue3600},
		})
		d.DeclareQueueWithDLQ(mergeQueue, nil)

		require.NoError(t, d.Validate())
		stored := d.Queues[mergeQueue]
		assert.Equal(t, ttlValue3600, stored.Args[mapKeyTTL], "incumbent's own args must survive")
		assert.Equal(t, mergeQueue+".dlx", stored.Args[dlxArgKey])
	})
}

func TestRegisterQueueIdenticalIsIdempotent(t *testing.T) {
	d := NewDeclarations()
	q := &QueueDeclaration{Name: testQueue, Durable: true, Args: map[string]any{mapKeyTTL: ttlValue3600}}

	d.RegisterQueue(q)
	d.RegisterQueue(q)

	require.NoError(t, d.Validate())
	assert.Len(t, d.Queues, 1)
	assert.Equal(t, ttlValue3600, d.Queues[testQueue].Args[mapKeyTTL])
}

// TestRegisterQueueDirectlyInsertedIncumbentDoesNotPanic pins the exported-map
// hazard: Declarations.Queues is exported, so a consumer can store a
// declaration RegisterQueue never built — one whose Args map was never made, or
// a bare nil — and the compatible-repeat branch then merged into it.
func TestRegisterQueueDirectlyInsertedIncumbentDoesNotPanic(t *testing.T) {
	// A nil Args map is not an empty one: maps.Copy into it panics as soon as
	// the incoming declaration carries a key.
	t.Run("nil_args_incumbent_accepts_incoming_args", func(t *testing.T) {
		d := NewDeclarations()
		d.Queues[mergeQueue] = &QueueDeclaration{Name: mergeQueue, Durable: true}

		require.NotPanics(t, func() {
			d.RegisterQueue(&QueueDeclaration{
				Name:    mergeQueue,
				Durable: true,
				Args:    map[string]any{mapKeyTTL: ttlValue3600},
			})
		})

		require.NoError(t, d.Validate())
		assert.Equal(t, ttlValue3600, d.Queues[mergeQueue].Args[mapKeyTTL])
	})

	// A nil VALUE makes the key present, so the merge path ran and dereferenced
	// it. Nil is not a declaration: it is replaced, like a missing key.
	t.Run("nil_map_entry_is_replaced", func(t *testing.T) {
		d := NewDeclarations()
		d.Queues[mergeQueue] = nil

		require.NotPanics(t, func() {
			d.RegisterQueue(&QueueDeclaration{
				Name:    mergeQueue,
				Durable: true,
				Args:    map[string]any{mapKeyTTL: ttlValue3600},
			})
		})

		require.NoError(t, d.Validate())
		stored := d.Queues[mergeQueue]
		require.NotNil(t, stored)
		assert.True(t, stored.Durable)
		assert.Equal(t, ttlValue3600, stored.Args[mapKeyTTL])
	})
}

func TestRegisterQueueConflictingArgsRecorded(t *testing.T) {
	t.Run("single_contested_key", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: true, Args: map[string]any{dlxArgKey: "orders.dlx"}})
		d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: true, Args: map[string]any{dlxArgKey: "other.dlx"}})

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), mergeQueue)
		assert.Contains(t, err.Error(), `Args["`+dlxArgKey+`"] kept "orders.dlx" vs rejected "other.dlx"`)
	})

	// Two keys disagree at once — the only shape that can distinguish sorted
	// iteration from bare map order, which would report either key at random.
	t.Run("lexicographically_first_contested_key_is_reported", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{
			argKeyA: "a-incumbent",
			argKeyZ: "z-incumbent",
		}})
		d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{
			argKeyA: "a-rejected",
			argKeyZ: "z-rejected",
		}})

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "a-incumbent" vs rejected "a-rejected"`)
		assert.NotContains(t, err.Error(), argKeyZ)
		assert.NotContains(t, err.Error(), "z-incumbent")
	})
}

func TestRegisterQueueConflictingFlagsRecorded(t *testing.T) {
	// want is asserted verbatim: the kept/rejected labels are what tell an
	// operator which of the two call sites is in effect, so their order in the
	// message is part of the contract (and is reproduced in wiki/messaging.md).
	tests := []struct {
		name  string
		first *QueueDeclaration
		next  *QueueDeclaration
		want  string
	}{
		{
			name:  "durable_mismatch",
			first: &QueueDeclaration{Name: testQueue, Durable: true},
			next:  &QueueDeclaration{Name: testQueue, Durable: false},
			want:  `Durable kept "true" vs rejected "false"`,
		},
		{
			name:  "autodelete_mismatch",
			first: &QueueDeclaration{Name: testQueue, AutoDelete: false},
			next:  &QueueDeclaration{Name: testQueue, AutoDelete: true},
			want:  `AutoDelete kept "false" vs rejected "true"`,
		},
		{
			name:  "exclusive_mismatch",
			first: &QueueDeclaration{Name: testQueue, Exclusive: false},
			next:  &QueueDeclaration{Name: testQueue, Exclusive: true},
			want:  `Exclusive kept "false" vs rejected "true"`,
		},
		{
			name:  "nowait_mismatch",
			first: &QueueDeclaration{Name: testQueue, NoWait: false},
			next:  &QueueDeclaration{Name: testQueue, NoWait: true},
			want:  `NoWait kept "false" vs rejected "true"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			d.RegisterQueue(tt.first)
			d.RegisterQueue(tt.next)

			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testQueue)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// TestRegisterQueueDeduplicatesIdenticalConflicts keeps the aggregate error an
// enumeration of distinct problems: repeating one disagreement must not inflate
// the count, which would also make the count depend on declaration order.
func TestRegisterQueueDeduplicatesIdenticalConflicts(t *testing.T) {
	d := NewDeclarations()
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: true})
	for range 3 {
		d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: false})
	}

	require.Len(t, d.queueConflicts, 1)

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("(%d conflict(s))", len(d.queueConflicts)))
	assert.Equal(t, 1, strings.Count(err.Error(), `Durable kept "true" vs rejected "false"`),
		"one detail line per distinct conflict")
}

// TestRegisterQueueConflictRendersTypeWhenValuesCollide pins the type-aware
// half of renderConflictValues. Args values are `any` compared with
// reflect.DeepEqual, so a pair differing only in dynamic type IS a conflict,
// and %v alone renders both sides identically — a message naming no change the
// operator could make.
func TestRegisterQueueConflictRendersTypeWhenValuesCollide(t *testing.T) {
	tests := []struct {
		name     string
		kept     any
		rejected any
		want     string
	}{
		{
			name:     "int_vs_string",
			kept:     1,
			rejected: "1",
			want:     `Args["` + argKeyA + `"] kept "int(1)" vs rejected "string(1)"`,
		},
		{
			name:     "int_vs_int64",
			kept:     1,
			rejected: int64(1),
			want:     `Args["` + argKeyA + `"] kept "int(1)" vs rejected "int64(1)"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{argKeyA: tt.kept}})
			d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{argKeyA: tt.rejected}})

			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), `kept "1" vs rejected "1"`,
				"two sides rendered alike tell the operator nothing")
		})
	}
}

// TestRegisterQueueTypeDistinctConflictsDoNotDeduplicate covers the second half
// of the same hazard: recordQueueConflict dedups over the all-string struct, so
// two genuinely distinct rejections that rendered alike collapsed into one and
// one vanished from the report.
func TestRegisterQueueTypeDistinctConflictsDoNotDeduplicate(t *testing.T) {
	d := NewDeclarations()
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{argKeyA: 1}})
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{argKeyA: "1"}})
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Args: map[string]any{argKeyA: int64(1)}})

	require.Len(t, d.queueConflicts, 2)

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "(2 conflict(s))")
	assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "int(1)" vs rejected "string(1)"`)
	assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "int(1)" vs rejected "int64(1)"`)
}

// TestRegisterQueueConflictKeepsIncumbent proves first-wins: a rejected
// re-declaration must not land even partially.
func TestRegisterQueueConflictKeepsIncumbent(t *testing.T) {
	t.Run("flag_conflict", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{
			Name:    mergeQueue,
			Durable: true,
			Args:    map[string]any{dlxArgKey: "orders.dlx"},
		})
		d.RegisterQueue(&QueueDeclaration{
			Name:    mergeQueue,
			Durable: false,
			Args:    map[string]any{dlxArgKey: "other.dlx", mapKeyTTL: ttlValue7200},
		})

		stored := d.Queues[mergeQueue]
		assert.True(t, stored.Durable, "incumbent flag must survive")
		assert.Equal(t, "orders.dlx", stored.Args[dlxArgKey])
		assert.NotContains(t, stored.Args, mapKeyTTL, "no partial merge from a rejected declaration")
	})

	// The flags agree here, so the rejection comes from the Args scan itself.
	// That is the only shape in which a scan that merged as it went could leak
	// the rejected declaration's other keys: argKeyA sorts before the contested
	// argKeyB, so it is visited while the scan still believes the merge is on.
	t.Run("args_conflict_leaks_no_sibling_key", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterQueue(&QueueDeclaration{
			Name: mergeQueue,
			Args: map[string]any{argKeyB: "b-incumbent"},
		})
		d.RegisterQueue(&QueueDeclaration{
			Name: mergeQueue,
			Args: map[string]any{argKeyA: "a-rejected", argKeyB: "b-rejected"},
		})

		require.Error(t, d.Validate())
		stored := d.Queues[mergeQueue]
		assert.Equal(t, "b-incumbent", stored.Args[argKeyB], "the contested key keeps the incumbent value")
		assert.NotContains(t, stored.Args, argKeyA, "a key new to the incumbent must not land from a rejected declaration")
	})
}

func TestValidateAggregatesMultipleQueueConflicts(t *testing.T) {
	d := NewDeclarations()
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: true})
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueue, Durable: false})
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueueB, Durable: true, Args: map[string]any{dlxArgKey: "payments.dlx"}})
	d.RegisterQueue(&QueueDeclaration{Name: mergeQueueB, Durable: true, Args: map[string]any{dlxArgKey: ""}})

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting queue declarations (2 conflict(s))")
	assert.Contains(t, err.Error(), mergeQueue)
	assert.Contains(t, err.Error(), mergeQueueB)
}

// TestRegisterQueueMergeHashIsOrderIndependent guards Manager.EnsureConsumers,
// which compares declHash across its singleflight boundary: an order-dependent
// merge would make two orderings of one declaration set replay as different
// topologies.
func TestRegisterQueueMergeHashIsOrderIndependent(t *testing.T) {
	dlqFirst := NewDeclarations()
	dlqFirst.DeclareQueueWithDLQ(mergeQueue, nil)
	dlqFirst.DeclareQueue(mergeQueue)

	plainFirst := NewDeclarations()
	plainFirst.DeclareQueue(mergeQueue)
	plainFirst.DeclareQueueWithDLQ(mergeQueue, nil)

	assert.Equal(t, dlqFirst.Hash(), plainFirst.Hash())
}

func TestCloneCopiesQueueConflicts(t *testing.T) {
	const cloneOnlyQueue = "clone.only.queue"
	const sourceOnlyQueue = "source.only.queue"

	conflict := func(d *Declarations, name string) {
		d.RegisterQueue(&QueueDeclaration{Name: name, Durable: true})
		d.RegisterQueue(&QueueDeclaration{Name: name, Durable: false})
	}

	d := NewDeclarations()
	for _, name := range []string{mergeQueue, mergeQueueB, mergeQueueC} {
		conflict(d, name)
	}
	require.Error(t, d.Validate())
	// Create the spare capacity deliberately rather than relying on append's
	// growth factor, which is an implementation detail: three records do not
	// guarantee cap > len. Spare capacity is what makes the rest of this test
	// discriminating — a clone that aliased the source's slice would append into
	// that same spare slot instead of reallocating away from it, so the two
	// sides would overwrite each other's record and the aliasing would show.
	d.queueConflicts = slices.Grow(d.queueConflicts, 1)
	require.Greater(t, cap(d.queueConflicts), len(d.queueConflicts))

	clone := d.Clone()
	require.Error(t, clone.Validate(), "a clone must not pass a validation its source failed")

	// Both sides now record one more conflict. A shared backing array would let
	// the source's append overwrite the clone's at the same index.
	conflict(clone, cloneOnlyQueue)
	conflict(d, sourceOnlyQueue)

	assert.Contains(t, clone.Validate().Error(), cloneOnlyQueue)
	assert.NotContains(t, clone.Validate().Error(), sourceOnlyQueue)
	assert.Contains(t, d.Validate().Error(), sourceOnlyQueue)
	assert.NotContains(t, d.Validate().Error(), cloneOnlyQueue)
}

// TestRegisterQueueUncomparableArgsValues pins reflect.DeepEqual over ==:
// broker args routinely hold slices and tables, and == on those dynamic types
// panics at runtime, turning a declaration-time diagnostic into a boot panic.
func TestRegisterQueueUncomparableArgsValues(t *testing.T) {
	t.Run("equal_uncomparable_values_merge", func(t *testing.T) {
		d := NewDeclarations()
		require.NotPanics(t, func() {
			d.RegisterQueue(&QueueDeclaration{Name: testQueue, Args: map[string]any{
				testKey: []string{"a"},
				testArg: amqp.Table{"nested": "v"},
			}})
			d.RegisterQueue(&QueueDeclaration{Name: testQueue, Args: map[string]any{
				testKey: []string{"a"},
				testArg: amqp.Table{"nested": "v"},
			}})
		})

		require.NoError(t, d.Validate())
		assert.Equal(t, []string{"a"}, d.Queues[testQueue].Args[testKey])
	})

	t.Run("differing_uncomparable_values_conflict", func(t *testing.T) {
		d := NewDeclarations()
		require.NotPanics(t, func() {
			d.RegisterQueue(&QueueDeclaration{Name: testQueue, Args: map[string]any{testKey: []string{"a"}}})
			d.RegisterQueue(&QueueDeclaration{Name: testQueue, Args: map[string]any{testKey: []string{"b"}}})
		})

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Args["`+testKey+`"]`)
		assert.Contains(t, err.Error(), "[a]")
		assert.Contains(t, err.Error(), "[b]")
	})
}

// --- Exchange re-declaration merge semantics ---

const (
	mergeExchange  = "orders.events.exchange"
	mergeExchangeB = "payments.events.exchange"
	mergeExchangeC = "shipping.events.exchange"
)

// topicExchange builds the compatible baseline every exchange-merge test starts
// from: a valid Type is mandatory, because a merge that succeeds lets Validate
// fall through to validateExchangeTypes, which refuses an empty one.
func topicExchange(name string, args map[string]any) *ExchangeDeclaration {
	return &ExchangeDeclaration{Name: name, Type: ExchangeTypeTopic, Durable: true, Args: args}
}

// fanoutExchange is topicExchange's deliberate incompatible twin: same name and
// flags, the one Type the broker routes on differently, so a pair of the two
// conflicts on Type and on nothing else.
func fanoutExchange(name string, args map[string]any) *ExchangeDeclaration {
	return &ExchangeDeclaration{Name: name, Type: ExchangeTypeFanout, Durable: true, Args: args}
}

// TestRegisterExchangeDLXTypeConflictFailsInBothOrders pins the regression
// (#1714): DeclareQueueWithDLQ registers its DLX as a FANOUT bound with an
// empty routing key, so before the conflict check registration order decided
// the broker type — the typed exchange winning dropped every dead-lettered
// message that carried a routing key, the fanout winning silently declared the
// module's exchange as fanout, and neither failed startup.
func TestRegisterExchangeDLXTypeConflictFailsInBothOrders(t *testing.T) {
	dlx := mergeQueue + ".dlx"

	t.Run("dlq_first_then_topic_exchange", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareQueueWithDLQ(mergeQueue, nil)
		d.DeclareTopicExchange(dlx)

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicting exchange declarations (1 conflict(s))")
		assert.Contains(t, err.Error(), dlx)
		assert.Contains(t, err.Error(), `Type kept "fanout" vs rejected "topic"`)
		assert.Equal(t, ExchangeTypeFanout, d.Exchanges[dlx].Type)
	})

	t.Run("topic_exchange_first_then_dlq", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareTopicExchange(dlx)
		d.DeclareQueueWithDLQ(mergeQueue, nil)

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicting exchange declarations (1 conflict(s))")
		assert.Contains(t, err.Error(), dlx)
		assert.Contains(t, err.Error(), `Type kept "topic" vs rejected "fanout"`)
		assert.Equal(t, ExchangeTypeTopic, d.Exchanges[dlx].Type)
	})

	// The same collision through DeclareDirectExchange, the other typed helper a
	// module reaches for. A direct DLX would drop the dead-lettered message too:
	// the parking binding uses an empty routing key.
	t.Run("direct_exchange_first_then_dlq", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareDirectExchange(dlx)
		d.DeclareQueueWithDLQ(mergeQueue, nil)

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Type kept "direct" vs rejected "fanout"`)
	})
}

// TestDeclarePublisherExchangeConflictsWithDLX pins the publisher door as a
// declaration site. It registers the exchange it is handed unconditionally, so
// a DLX name a publisher also declares as a topic exchange fails startup in
// either order. Skipping an already-registered name instead would leave the
// publisher believing it held a topic exchange while the broker held the
// fanout, which ignores the routing key and delivers every message to every
// bound queue.
func TestDeclarePublisherExchangeConflictsWithDLX(t *testing.T) {
	dlx := mergeQueue + ".dlx"
	opts := func() *PublisherOptions {
		return &PublisherOptions{Exchange: dlx, RoutingKey: "orders.parked", EventType: "OrderParked"}
	}

	t.Run("dlq_first_then_publisher_exchange", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareQueueWithDLQ(mergeQueue, nil)
		d.DeclarePublisher(opts(), NewTopicExchange(dlx))

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), dlx)
		assert.Contains(t, err.Error(), `Type kept "fanout" vs rejected "topic"`)
		assert.Equal(t, ExchangeTypeFanout, d.Exchanges[dlx].Type)
	})

	t.Run("publisher_exchange_first_then_dlq", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclarePublisher(opts(), NewTopicExchange(dlx))
		d.DeclareQueueWithDLQ(mergeQueue, nil)

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), dlx)
		assert.Contains(t, err.Error(), `Type kept "topic" vs rejected "fanout"`)
		assert.Equal(t, ExchangeTypeTopic, d.Exchanges[dlx].Type)
	})
}

// TestDeclareQueueWithDLQSharedDLXMerges is the other half: several primary
// queues legitimately share one DLX, and that repeat is identical, so it must
// stay silent.
func TestDeclareQueueWithDLQSharedDLXMerges(t *testing.T) {
	d := NewDeclarations()
	spec := &DeadLetterSpec{Exchange: "shared.dlx", ParkingQueue: "shared.dlq"}

	d.DeclareQueueWithDLQ(mergeQueue, spec)
	d.DeclareQueueWithDLQ(mergeQueueB, spec)

	require.NoError(t, d.Validate())
	assert.Empty(t, d.exchangeConflicts)
	assert.Equal(t, ExchangeTypeFanout, d.Exchanges["shared.dlx"].Type)
}

func TestRegisterExchangeIdenticalIsIdempotent(t *testing.T) {
	d := NewDeclarations()
	e := topicExchange(testExchange, map[string]any{mapKeyTTL: ttlValue3600})

	d.RegisterExchange(e)
	d.RegisterExchange(e)

	require.NoError(t, d.Validate())
	assert.Len(t, d.Exchanges, 1)
	assert.Equal(t, ttlValue3600, d.Exchanges[testExchange].Args[mapKeyTTL])
}

// TestRegisterExchangeDirectlyInsertedIncumbentDoesNotPanic pins the
// exported-map hazard on the exchange half: Declarations.Exchanges is exported,
// so a consumer can store a declaration RegisterExchange never built — one
// whose Args map was never made, or a bare nil — and the compatible-repeat
// branch then merged into it.
func TestRegisterExchangeDirectlyInsertedIncumbentDoesNotPanic(t *testing.T) {
	// A nil Args map is not an empty one: maps.Copy into it panics as soon as
	// the incoming declaration carries a key.
	t.Run("nil_args_incumbent_accepts_incoming_args", func(t *testing.T) {
		d := NewDeclarations()
		d.Exchanges[mergeExchange] = &ExchangeDeclaration{
			Name:    mergeExchange,
			Type:    ExchangeTypeTopic,
			Durable: true,
		}

		require.NotPanics(t, func() {
			d.RegisterExchange(topicExchange(mergeExchange, map[string]any{mapKeyTTL: ttlValue3600}))
		})

		require.NoError(t, d.Validate())
		assert.Equal(t, ttlValue3600, d.Exchanges[mergeExchange].Args[mapKeyTTL])
	})

	// A nil VALUE makes the key present, so the merge path ran and dereferenced
	// it in exchangeMergeConflict. Nil is not a declaration: it is replaced,
	// like a missing key.
	t.Run("nil_map_entry_is_replaced", func(t *testing.T) {
		d := NewDeclarations()
		d.Exchanges[mergeExchange] = nil

		require.NotPanics(t, func() {
			d.RegisterExchange(topicExchange(mergeExchange, map[string]any{mapKeyTTL: ttlValue3600}))
		})

		require.NoError(t, d.Validate())
		stored := d.Exchanges[mergeExchange]
		require.NotNil(t, stored)
		assert.Equal(t, ExchangeTypeTopic, stored.Type)
		assert.Equal(t, ttlValue3600, stored.Args[mapKeyTTL])
	})
}

func TestRegisterExchangeConflictingArgsRecorded(t *testing.T) {
	t.Run("single_contested_key", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: "a-incumbent"}))
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: "a-rejected"}))

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), mergeExchange)
		assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "a-incumbent" vs rejected "a-rejected"`)
	})

	// Two keys disagree at once — the only shape that can distinguish sorted
	// iteration from bare map order, which would report either key at random.
	t.Run("lexicographically_first_contested_key_is_reported", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{
			argKeyA: "a-incumbent",
			argKeyZ: "z-incumbent",
		}))
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{
			argKeyA: "a-rejected",
			argKeyZ: "z-rejected",
		}))

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "a-incumbent" vs rejected "a-rejected"`)
		assert.NotContains(t, err.Error(), argKeyZ)
		assert.NotContains(t, err.Error(), "z-incumbent")
	})
}

func TestRegisterExchangeConflictingFieldsRecorded(t *testing.T) {
	// want is asserted verbatim: the kept/rejected labels are what tell an
	// operator which of the two call sites is in effect, so their order in the
	// message is part of the contract (and is reproduced in wiki/messaging.md).
	// Type leads the comparison order because it is the field the broker routes
	// on; the case list is in that comparison order on purpose.
	tests := []struct {
		name  string
		first *ExchangeDeclaration
		next  *ExchangeDeclaration
		want  string
	}{
		{
			name:  "type_mismatch",
			first: &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeFanout},
			next:  &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic},
			want:  `Type kept "fanout" vs rejected "topic"`,
		},
		{
			name:  "durable_mismatch",
			first: &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Durable: true},
			next:  &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Durable: false},
			want:  `Durable kept "true" vs rejected "false"`,
		},
		{
			name:  "autodelete_mismatch",
			first: &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, AutoDelete: false},
			next:  &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, AutoDelete: true},
			want:  `AutoDelete kept "false" vs rejected "true"`,
		},
		{
			name:  "internal_mismatch",
			first: &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Internal: false},
			next:  &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Internal: true},
			want:  `Internal kept "false" vs rejected "true"`,
		},
		{
			name:  "nowait_mismatch",
			first: &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, NoWait: false},
			next:  &ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, NoWait: true},
			want:  `NoWait kept "false" vs rejected "true"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			d.RegisterExchange(tt.first)
			d.RegisterExchange(tt.next)

			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testExchange)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// TestRegisterExchangeTypeIsComparedFirst pins the documented comparison order
// where it is observable: a pair disagreeing on Type AND on a flag reports
// Type, because Type is what changes how the broker routes.
func TestRegisterExchangeTypeIsComparedFirst(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(&ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeFanout, Durable: true})
	d.RegisterExchange(&ExchangeDeclaration{Name: testExchange, Type: ExchangeTypeTopic, Durable: false})

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `Type kept "fanout" vs rejected "topic"`)
	assert.NotContains(t, err.Error(), "Durable")
}

// TestRegisterExchangeDeduplicatesIdenticalConflicts keeps the aggregate error
// an enumeration of distinct problems: repeating one disagreement must not
// inflate the count, which would also make the count depend on declaration
// order.
func TestRegisterExchangeDeduplicatesIdenticalConflicts(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(topicExchange(mergeExchange, nil))
	for range 3 {
		d.RegisterExchange(fanoutExchange(mergeExchange, nil))
	}

	require.Len(t, d.exchangeConflicts, 1)

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("(%d conflict(s))", len(d.exchangeConflicts)))
	assert.Equal(t, 1, strings.Count(err.Error(), `Type kept "topic" vs rejected "fanout"`),
		"one detail line per distinct conflict")
}

// TestRegisterExchangeConflictRendersTypeWhenValuesCollide is the exchange twin
// of TestRegisterQueueConflictRendersTypeWhenValuesCollide: this branch adds a
// second population reaching renderConflictValues, and the two paths mirror
// each other.
func TestRegisterExchangeConflictRendersTypeWhenValuesCollide(t *testing.T) {
	tests := []struct {
		name     string
		kept     any
		rejected any
		want     string
	}{
		{
			name:     "int_vs_string",
			kept:     1,
			rejected: "1",
			want:     `Args["` + argKeyA + `"] kept "int(1)" vs rejected "string(1)"`,
		},
		{
			name:     "int_vs_int64",
			kept:     1,
			rejected: int64(1),
			want:     `Args["` + argKeyA + `"] kept "int(1)" vs rejected "int64(1)"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: tt.kept}))
			d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: tt.rejected}))

			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), `kept "1" vs rejected "1"`,
				"two sides rendered alike tell the operator nothing")
		})
	}
}

// TestRegisterExchangeTypeDistinctConflictsDoNotDeduplicate covers the second
// half of the same hazard: recordExchangeConflict dedups over the all-string
// struct, so two genuinely distinct rejections that rendered alike collapsed
// into one and one vanished from the report.
func TestRegisterExchangeTypeDistinctConflictsDoNotDeduplicate(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: 1}))
	d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: "1"}))
	d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyA: int64(1)}))

	require.Len(t, d.exchangeConflicts, 2)

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "(2 conflict(s))")
	assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "int(1)" vs rejected "string(1)"`)
	assert.Contains(t, err.Error(), `Args["`+argKeyA+`"] kept "int(1)" vs rejected "int64(1)"`)
}

// TestRegisterExchangeConflictKeepsIncumbent proves first-wins: a rejected
// re-declaration must not land even partially.
func TestRegisterExchangeConflictKeepsIncumbent(t *testing.T) {
	t.Run("type_conflict", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyB: "b-incumbent"}))
		d.RegisterExchange(fanoutExchange(mergeExchange, map[string]any{argKeyB: "b-rejected", mapKeyTTL: ttlValue7200}))

		require.Error(t, d.Validate())
		stored := d.Exchanges[mergeExchange]
		assert.Equal(t, ExchangeTypeTopic, stored.Type, "incumbent type must survive")
		assert.Equal(t, "b-incumbent", stored.Args[argKeyB])
		assert.NotContains(t, stored.Args, mapKeyTTL, "no partial merge from a rejected declaration")
	})

	// Type and the flags agree here, so the rejection comes from the Args scan
	// itself. That is the only shape in which a scan that merged as it went
	// could leak the rejected declaration's other keys: argKeyA sorts before the
	// contested argKeyB, so it is visited while the scan still believes the
	// merge is on.
	t.Run("args_conflict_leaks_no_sibling_key", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{argKeyB: "b-incumbent"}))
		d.RegisterExchange(topicExchange(mergeExchange, map[string]any{
			argKeyA: "a-rejected",
			argKeyB: "b-rejected",
		}))

		require.Error(t, d.Validate())
		stored := d.Exchanges[mergeExchange]
		assert.Equal(t, "b-incumbent", stored.Args[argKeyB], "the contested key keeps the incumbent value")
		assert.NotContains(t, stored.Args, argKeyA, "a key new to the incumbent must not land from a rejected declaration")
	})
}

func TestValidateAggregatesMultipleExchangeConflicts(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(topicExchange(mergeExchange, nil))
	d.RegisterExchange(fanoutExchange(mergeExchange, nil))
	d.RegisterExchange(topicExchange(mergeExchangeB, map[string]any{argKeyA: "a-incumbent"}))
	d.RegisterExchange(topicExchange(mergeExchangeB, map[string]any{argKeyA: ""}))

	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting exchange declarations (2 conflict(s))")
	assert.Contains(t, err.Error(), mergeExchange)
	assert.Contains(t, err.Error(), mergeExchangeB)
}

// TestRegisterExchangeLocalAndExternalOneNameConflicts pins the conflict class
// ADR-119 adds: a name is either owned by this service or referenced as another
// service's, never both. It is reported in either registration order, because
// which module ran first is invisible at either call site.
func TestRegisterExchangeLocalAndExternalOneNameConflicts(t *testing.T) {
	t.Run("local declared first", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, nil))
		d.DeclareExternalExchange(mergeExchange)

		err := d.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicting exchange declarations (1 conflict(s))")
		assert.Contains(t, err.Error(), "declared locally and marked external")
		assert.Contains(t, err.Error(), mergeExchange)
		assert.False(t, d.Exchanges[mergeExchange].Passive, "the incumbent survives a refused declaration")
	})

	t.Run("external declared first", func(t *testing.T) {
		d := NewDeclarations()
		d.DeclareExternalExchange(mergeExchange)
		d.RegisterExchange(topicExchange(mergeExchange, nil))

		err := d.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "declared locally and marked external")
		assert.Contains(t, err.Error(), mergeExchange)
		assert.True(t, d.Exchanges[mergeExchange].Passive, "the incumbent survives a refused declaration")
	})
}

func TestValidateAggregatesExternalExchangeConflicts(t *testing.T) {
	t.Run("ownership conflicts alone", func(t *testing.T) {
		d := NewDeclarations()
		for _, name := range []string{mergeExchange, mergeExchangeB} {
			d.RegisterExchange(topicExchange(name, nil))
			d.DeclareExternalExchange(name)
			d.DeclareExternalExchange(name)
		}

		err := d.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicting exchange declarations (2 conflict(s))",
			"a repeated disagreement is one conflict, not one per rejected declaration")
		assert.Contains(t, err.Error(), mergeExchange)
		assert.Contains(t, err.Error(), mergeExchangeB)
	})

	// The two classes carry different remedies and so different headers, but they
	// are joined rather than reported in sequence: a set holding one of each must
	// name BOTH in one boot, or fixing the first only reveals the second on the
	// next. Reverting Validate to the sequential pair fails this.
	t.Run("a shape conflict and an ownership conflict in one boot", func(t *testing.T) {
		d := NewDeclarations()
		d.RegisterExchange(topicExchange(mergeExchange, nil))
		d.RegisterExchange(fanoutExchange(mergeExchange, nil))
		d.RegisterExchange(topicExchange(mergeExchangeB, nil))
		d.DeclareExternalExchange(mergeExchangeB)

		err := d.Validate()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "declarations merge only when compatible",
			"the shape conflict's header must survive the join")
		assert.Contains(t, err.Error(), "a name is either declared by this "+
			"service or marked external with DeclareExternalExchange",
			"the ownership conflict's header must survive the join")
		assert.Contains(t, err.Error(), `exchange "`+mergeExchange+`": Type kept`)
		assert.Contains(t, err.Error(), `exchange "`+mergeExchangeB+`": declared locally and marked external`)
	})
}

// TestCloneAndHashCarryTheExternalMarker pins what multi-tenant replay rests on:
// Clone hands each tenant's pass the same external declaration, and Hash tells a
// local declaration apart from an external one of the same name, so the
// manager's replay key cannot confuse the two.
func TestCloneAndHashCarryTheExternalMarker(t *testing.T) {
	local := NewDeclarations()
	local.RegisterExchange(topicExchange(mergeExchange, nil))
	external := NewDeclarations()
	external.DeclareExternalExchange(mergeExchange)
	require.NoError(t, local.Validate())
	require.NoError(t, external.Validate())

	assert.NotEqual(t, local.Hash(), external.Hash(),
		"one name declared locally and referenced externally are different topologies")

	// Hash is a function of the whole declaration set, independent of Validate.
	// These two differ ONLY in the marker — the mistake of forgetting
	// DeclareExternalExchange — and must not collapse onto one replay key.
	unmarked := NewDeclarations()
	unmarked.RegisterExchange(&ExchangeDeclaration{Name: mergeExchange})
	marked := NewDeclarations()
	marked.RegisterExchange(NewExternalExchange(mergeExchange))
	assert.NotEqual(t, unmarked.Hash(), marked.Hash(), "the marker alone must change the hash")

	clone := external.Clone()
	require.NoError(t, clone.Validate())
	assert.True(t, clone.Exchanges[mergeExchange].Passive, "a tenant's pass must verify, never declare")
	assert.Equal(t, external.Hash(), clone.Hash())
}

func TestCloneCopiesExternalExchangeConflicts(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(topicExchange(mergeExchange, nil))
	d.DeclareExternalExchange(mergeExchange)
	require.Error(t, d.Validate())

	// A clone that passed a validation its source failed would be a trap.
	assert.Error(t, d.Clone().Validate())
}

// TestValidateRefusesAnExternalExchangeCarryingShape pins the name-only
// contract on a hand-built declaration: a passive declare ignores every field
// but the name, so shape on one is a field the broker never reads — and two
// external declarations of one name that disagree on it would otherwise report
// a Type conflict naming neither call site's real mistake.
func TestValidateRefusesAnExternalExchangeCarryingShape(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(&ExchangeDeclaration{
		Name:    mergeExchange,
		Passive: true,
		Type:    ExchangeTypeTopic,
		Durable: true,
		Args:    map[string]any{mapKeyTTL: ttlValue3600},
	})

	err := d.Validate()

	require.Error(t, err)
	assert.Contains(t, err.Error(), `external exchange "`+mergeExchange+`" is name-only, but sets Args, Durable, Type`,
		"every field set is named, in a fixed order")
}

// TestRegisterExchangeMergeHashIsOrderIndependent pins what the merge buys: the
// stored topology is a function of the declaration set, not of the sequence
// that produced it, so the same modules registering in either order describe the
// same exchange. Before the merge, the two orderings below stored different
// Args outright.
func TestRegisterExchangeMergeHashIsOrderIndependent(t *testing.T) {
	withArgs := func() *ExchangeDeclaration {
		return topicExchange(mergeExchange, map[string]any{mapKeyTTL: ttlValue3600})
	}
	bare := func() *ExchangeDeclaration { return topicExchange(mergeExchange, nil) }

	argsFirst := NewDeclarations()
	argsFirst.RegisterExchange(withArgs())
	argsFirst.RegisterExchange(bare())

	bareFirst := NewDeclarations()
	bareFirst.RegisterExchange(bare())
	bareFirst.RegisterExchange(withArgs())

	require.NoError(t, argsFirst.Validate())
	require.NoError(t, bareFirst.Validate())
	assert.Equal(t, ttlValue3600, bareFirst.Exchanges[mergeExchange].Args[mapKeyTTL],
		"the union must reach the store whichever declaration carried the key")
	assert.Equal(t, argsFirst.Hash(), bareFirst.Hash())
}

func TestCloneCopiesExchangeConflicts(t *testing.T) {
	const cloneOnlyExchange = "clone.only.exchange"
	const sourceOnlyExchange = "source.only.exchange"

	conflict := func(d *Declarations, name string) {
		d.RegisterExchange(topicExchange(name, nil))
		d.RegisterExchange(fanoutExchange(name, nil))
	}

	d := NewDeclarations()
	for _, name := range []string{mergeExchange, mergeExchangeB, mergeExchangeC} {
		conflict(d, name)
	}
	require.Error(t, d.Validate())
	// Create the spare capacity deliberately rather than relying on append's
	// growth factor, which is an implementation detail: three records do not
	// guarantee cap > len. Spare capacity is what makes the rest of this test
	// discriminating — a clone that aliased the source's slice would append into
	// that same spare slot instead of reallocating away from it, so the two
	// sides would overwrite each other's record and the aliasing would show.
	d.exchangeConflicts = slices.Grow(d.exchangeConflicts, 1)
	require.Greater(t, cap(d.exchangeConflicts), len(d.exchangeConflicts))

	clone := d.Clone()
	require.Error(t, clone.Validate(), "a clone must not pass a validation its source failed")

	// Both sides now record one more conflict. A shared backing array would let
	// the source's append overwrite the clone's at the same index.
	conflict(clone, cloneOnlyExchange)
	conflict(d, sourceOnlyExchange)

	assert.Contains(t, clone.Validate().Error(), cloneOnlyExchange)
	assert.NotContains(t, clone.Validate().Error(), sourceOnlyExchange)
	assert.Contains(t, d.Validate().Error(), sourceOnlyExchange)
	assert.NotContains(t, d.Validate().Error(), cloneOnlyExchange)
}

// TestRegisterExchangeUncomparableArgsValues pins reflect.DeepEqual over ==:
// broker args routinely hold slices and tables, and == on those dynamic types
// panics at runtime, turning a declaration-time diagnostic into a boot panic.
func TestRegisterExchangeUncomparableArgsValues(t *testing.T) {
	t.Run("equal_uncomparable_values_merge", func(t *testing.T) {
		d := NewDeclarations()
		require.NotPanics(t, func() {
			d.RegisterExchange(topicExchange(testExchange, map[string]any{
				testKey: []string{"a"},
				testArg: amqp.Table{"nested": "v"},
			}))
			d.RegisterExchange(topicExchange(testExchange, map[string]any{
				testKey: []string{"a"},
				testArg: amqp.Table{"nested": "v"},
			}))
		})

		require.NoError(t, d.Validate())
		assert.Equal(t, []string{"a"}, d.Exchanges[testExchange].Args[testKey])
	})

	t.Run("differing_uncomparable_values_conflict", func(t *testing.T) {
		d := NewDeclarations()
		require.NotPanics(t, func() {
			d.RegisterExchange(topicExchange(testExchange, map[string]any{testKey: []string{"a"}}))
			d.RegisterExchange(topicExchange(testExchange, map[string]any{testKey: []string{"b"}}))
		})

		err := d.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Args["`+testKey+`"]`)
		assert.Contains(t, err.Error(), "[a]")
		assert.Contains(t, err.Error(), "[b]")
	})
}

func streamConsumer(queue string, autoAck bool, args map[string]any) *ConsumerDeclaration {
	return &ConsumerDeclaration{
		Queue:     queue,
		Consumer:  testConsumer,
		EventType: testEventType,
		AutoAck:   autoAck,
		Args:      args,
	}
}

func TestValidateStreamQueueShape(t *testing.T) {
	streamArgs := func() map[string]any { return map[string]any{argQueueType: queueTypeStream} }

	tests := []struct {
		name    string
		queue   *QueueDeclaration
		wantErr string
	}{
		{
			name:  "durable_non_exclusive_non_autodelete_passes",
			queue: &QueueDeclaration{Name: testStreamQueue, Durable: true, Args: streamArgs()},
		},
		{
			name:    "non_durable_rejected",
			queue:   &QueueDeclaration{Name: testStreamQueue, Args: streamArgs()},
			wantErr: `stream queue "events.stream" must be durable`,
		},
		{
			name:    "exclusive_rejected",
			queue:   &QueueDeclaration{Name: testStreamQueue, Durable: true, Exclusive: true, Args: streamArgs()},
			wantErr: `stream queue "events.stream" must not be exclusive`,
		},
		{
			name:    "auto_delete_rejected",
			queue:   &QueueDeclaration{Name: testStreamQueue, Durable: true, AutoDelete: true, Args: streamArgs()},
			wantErr: `stream queue "events.stream" must not be auto-delete`,
		},
		{
			// Stream-ness gates the whole rule set: a classic queue keeps its
			// pre-existing freedom to be non-durable, exclusive and auto-delete.
			name:  "non_stream_queue_unaffected",
			queue: &QueueDeclaration{Name: testStreamQueue, Exclusive: true, AutoDelete: true},
		},
		{
			name:  "other_queue_type_unaffected",
			queue: &QueueDeclaration{Name: testStreamQueue, Exclusive: true, Args: map[string]any{argQueueType: QueueTypeClassic}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decls := NewDeclarations()
			decls.RegisterQueue(tt.queue)

			err := decls.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestValidateStreamQueueShapeAggregatesEveryViolation(t *testing.T) {
	decls := NewDeclarations()
	decls.RegisterQueue(&QueueDeclaration{
		Name:       testStreamQueue,
		Exclusive:  true,
		AutoDelete: true,
		Args:       map[string]any{argQueueType: queueTypeStream},
	})

	err := decls.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stream queue "events.stream" must be durable`)
	assert.Contains(t, err.Error(), `stream queue "events.stream" must not be exclusive`)
	assert.Contains(t, err.Error(), `stream queue "events.stream" must not be auto-delete`)
}

func TestValidateStreamConsumerRules(t *testing.T) {
	timestamp := time.Now()

	tests := []struct {
		name      string
		nonStream bool
		autoAck   bool
		args      map[string]any
		wantErr   string
	}{
		{name: "no_args_accepted"},
		{name: "offset_first_accepted", args: map[string]any{argStreamOffset: streamOffsetFirst}},
		{name: "offset_last_accepted", args: map[string]any{argStreamOffset: streamOffsetLast}},
		{name: "offset_next_accepted", args: map[string]any{argStreamOffset: streamOffsetNext}},
		{name: "offset_int_zero_accepted", args: map[string]any{argStreamOffset: 0}},
		{name: "offset_int64_accepted", args: map[string]any{argStreamOffset: int64(42)}},
		{name: "offset_int64_zero_accepted", args: map[string]any{argStreamOffset: int64(0)}},
		{name: "offset_timestamp_accepted", args: map[string]any{argStreamOffset: timestamp}},
		{name: "offset_interval_days_accepted", args: map[string]any{argStreamOffset: "7D"}},
		{name: "offset_interval_minutes_accepted", args: map[string]any{argStreamOffset: "30m"}},
		{name: "other_consumer_arg_accepted", args: map[string]any{"x-priority": 5}},
		{
			name:    "auto_ack_rejected",
			autoAck: true,
			wantErr: `consumer "test-consumer" on stream queue "events.stream" must use manual ack (AutoAck=false)`,
		},
		{
			name:    "offset_garbage_string_rejected",
			args:    map[string]any{argStreamOffset: "banana"},
			wantErr: `has invalid x-stream-offset value banana (string)`,
		},
		{
			name:    "offset_bad_interval_unit_rejected",
			args:    map[string]any{argStreamOffset: "7X"},
			wantErr: `has invalid x-stream-offset value 7X (string)`,
		},
		{
			name:    "offset_negative_int_rejected",
			args:    map[string]any{argStreamOffset: -1},
			wantErr: `has invalid x-stream-offset value -1 (int)`,
		},
		{
			name:    "offset_negative_int64_rejected",
			args:    map[string]any{argStreamOffset: int64(-1)},
			wantErr: `has invalid x-stream-offset value -1 (int64)`,
		},
		{
			name:    "offset_float_rejected",
			args:    map[string]any{argStreamOffset: 3.14},
			wantErr: `has invalid x-stream-offset value 3.14 (float64)`,
		},
		{
			name:      "offset_on_non_stream_queue_rejected",
			nonStream: true,
			args:      map[string]any{argStreamOffset: streamOffsetFirst},
			wantErr:   `consumer "test-consumer" on queue "events.stream" sets x-stream-offset but the queue is not a stream queue`,
		},
		{
			name:      "auto_ack_on_non_stream_queue_allowed",
			nonStream: true,
			autoAck:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decls := NewDeclarations()
			if tt.nonStream {
				decls.DeclareQueue(testStreamQueue)
			} else {
				decls.DeclareStreamQueue(testStreamQueue, nil)
			}
			decls.RegisterConsumer(streamConsumer(testStreamQueue, tt.autoAck, tt.args))

			err := decls.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestConsumerArgsAffectHash(t *testing.T) {
	build := func(args map[string]any) *Declarations {
		d := NewDeclarations()
		d.DeclareStreamQueue(testStreamQueue, nil)
		d.RegisterConsumer(streamConsumer(testStreamQueue, false, args))
		return d
	}

	first := build(map[string]any{argStreamOffset: streamOffsetFirst})
	last := build(map[string]any{argStreamOffset: streamOffsetLast})

	assert.NotEqual(t, first.Hash(), last.Hash(),
		"consumer Args are broker-visible, so they must invalidate the replay hash")
	assert.Equal(t, first.Hash(), build(map[string]any{argStreamOffset: streamOffsetFirst}).Hash())
	assert.NotEqual(t, first.Hash(), build(nil).Hash())
	assert.Equal(t, first.Hash(), first.Clone().Hash(),
		"a clone must hash identically to its source")
}

func TestRegisterConsumerDeepCopiesArgs(t *testing.T) {
	callerArgs := map[string]any{argStreamOffset: streamOffsetFirst}

	decls := NewDeclarations()
	decls.DeclareStreamQueue(testStreamQueue, nil)
	decls.RegisterConsumer(streamConsumer(testStreamQueue, false, callerArgs))

	clone := decls.Clone()

	// Mutating the caller's map after registration must not reach either store.
	callerArgs[argStreamOffset] = streamOffsetLast
	callerArgs["x-priority"] = 5

	stored := decls.Consumers()[0]
	assert.Equal(t, map[string]any{argStreamOffset: streamOffsetFirst}, stored.Args)

	cloned := clone.Consumers()[0]
	assert.Equal(t, map[string]any{argStreamOffset: streamOffsetFirst}, cloned.Args)

	// The clone owns its own map too.
	stored.Args[argStreamOffset] = streamOffsetNext
	assert.Equal(t, streamOffsetFirst, cloned.Args[argStreamOffset])
}

func TestRegisterConsumerWithoutArgsGetsEmptyMap(t *testing.T) {
	decls := NewDeclarations()
	decls.DeclareQueue(testQueue)
	decls.RegisterConsumer(streamConsumer(testQueue, false, nil))

	stored := decls.Consumers()[0]
	require.NotNil(t, stored.Args)
	assert.Empty(t, stored.Args)

	cloned := decls.Clone().Consumers()[0]
	require.NotNil(t, cloned.Args)
	assert.Empty(t, cloned.Args)
}

// --- Quorum queue shape ---

const testQuorumQueue = "orders.quorum.queue"

func TestValidateQuorumQueueShape(t *testing.T) {
	// Distinctive on purpose: the key-only contract is asserted by this value's
	// ABSENCE from the error, and a short value like 10 matches unrelated digits.
	const argFixtureValue = 7333

	quorumArgs := func(extra ...string) map[string]any {
		args := map[string]any{argQueueType: QueueTypeQuorum}
		for _, key := range extra {
			args[key] = argFixtureValue
		}
		return args
	}

	tests := []struct {
		name    string
		queue   *QueueDeclaration
		wantErr string
	}{
		{
			name:  "durable_non_exclusive_non_autodelete_passes",
			queue: &QueueDeclaration{Name: testQuorumQueue, Durable: true, Args: quorumArgs()},
		},
		{
			name:    "non_durable_rejected",
			queue:   &QueueDeclaration{Name: testQuorumQueue, Args: quorumArgs()},
			wantErr: `quorum queue "orders.quorum.queue" must be durable`,
		},
		{
			name:    "exclusive_rejected",
			queue:   &QueueDeclaration{Name: testQuorumQueue, Durable: true, Exclusive: true, Args: quorumArgs()},
			wantErr: `quorum queue "orders.quorum.queue" must not be exclusive`,
		},
		{
			name:    "auto_delete_rejected",
			queue:   &QueueDeclaration{Name: testQuorumQueue, Durable: true, AutoDelete: true, Args: quorumArgs()},
			wantErr: `quorum queue "orders.quorum.queue" must not be auto-delete`,
		},
		{
			name:    "max_priority_rejected",
			queue:   &QueueDeclaration{Name: testQuorumQueue, Durable: true, Args: quorumArgs(argMaxPriority)},
			wantErr: `quorum queue "orders.quorum.queue" must not set x-max-priority`,
		},
		{
			name:    "queue_mode_rejected",
			queue:   &QueueDeclaration{Name: testQuorumQueue, Durable: true, Args: quorumArgs(argQueueMode)},
			wantErr: `quorum queue "orders.quorum.queue" must not set x-queue-mode`,
		},
		{
			// Quorum-ness gates the whole rule set: a classic queue keeps its
			// freedom to be non-durable, exclusive, auto-delete and prioritized.
			name: "classic_queue_unaffected",
			queue: &QueueDeclaration{
				Name:      testQuorumQueue,
				Exclusive: true,
				Args:      map[string]any{argQueueType: QueueTypeClassic, argMaxPriority: 10},
			},
		},
		{
			name:  "untyped_queue_unaffected",
			queue: &QueueDeclaration{Name: testQuorumQueue, Exclusive: true, AutoDelete: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decls := NewDeclarations()
			decls.RegisterQueue(tt.queue)

			err := decls.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			// The error names the offending key and stops: queue Args are broker
			// topology and reach a startup error the logger's key filter cannot mask.
			assert.NotContains(t, err.Error(), strconv.Itoa(argFixtureValue),
				"the error must name the argument key, never its value")
		})
	}
}

func TestValidateQuorumQueueShapeAggregatesEveryViolation(t *testing.T) {
	decls := NewDeclarations()
	decls.RegisterQueue(&QueueDeclaration{
		Name:       testQuorumQueue,
		Exclusive:  true,
		AutoDelete: true,
		Args: map[string]any{
			argQueueType: QueueTypeQuorum,
			// Both values are distinctive on purpose: the key-only rule is asserted by
			// their ABSENCE, and a short value like 10 would match unrelated digits in
			// any other part of the message.
			argMaxPriority: 7331,
			argQueueMode:   "lazy-7332",
		},
	})

	err := decls.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `quorum queue "orders.quorum.queue" must be durable`)
	assert.Contains(t, err.Error(), `quorum queue "orders.quorum.queue" must not be exclusive`)
	assert.Contains(t, err.Error(), `quorum queue "orders.quorum.queue" must not be auto-delete`)
	assert.Contains(t, err.Error(), `quorum queue "orders.quorum.queue" must not set x-max-priority`)
	assert.Contains(t, err.Error(), `quorum queue "orders.quorum.queue" must not set x-queue-mode`)
	// Queue Args are broker topology and reach a startup error the logger's key-based
	// filter cannot mask, so the message names the KEY and stops there.
	assert.NotContains(t, err.Error(), "7331", "the error names the offending key, never the Args value")
	assert.NotContains(t, err.Error(), "lazy-7332", "the error names the offending key, never the Args value")
	for _, key := range []string{argMaxPriority, argQueueMode} {
		assert.NotContains(t, err.Error(), key+"=", "the key must not be rendered with its value")
		assert.NotContains(t, err.Error(), key+":", "the key must not be rendered with its value")
	}
}

// TestReplayToRegistryCarriesDLQQueueType pins that the queue type is part of
// the validated declaration set rather than something applied at replay time:
// every per-tenant replay of one validated set declares both queues with it.
func TestReplayToRegistryCarriesDLQQueueType(t *testing.T) {
	decls := NewDeclarations()
	decls.DeclareQueueWithDLQ(mergeQueue, nil)
	require.NoError(t, decls.Validate())

	want := map[string]any{
		mergeQueue:          QueueTypeQuorum,
		mergeQueue + ".dlq": QueueTypeQuorum,
	}

	for _, tenant := range []string{tenant1ID, tenant2ID} {
		t.Run(tenant, func(t *testing.T) {
			registry := &mockRegistry{}
			registry.On("RegisterExchange", mock.Anything).Return()
			registry.On("RegisterQueue", mock.Anything).Return()
			registry.On("RegisterBinding", mock.Anything).Return()

			require.NoError(t, decls.Clone().ReplayToRegistry(registry))

			got := make(map[string]any, len(registry.queues))
			for _, q := range registry.queues {
				got[q.Name] = q.Args[argQueueType]
			}
			assert.Equal(t, want, got)
		})
	}
}

// TestCloneCopiesQueueTypeError guards the same trap as TestCloneCopiesQueueConflicts:
// a clone that passed a validation its source failed would hide the bad spec.
func TestCloneCopiesQueueTypeError(t *testing.T) {
	d := NewDeclarations()
	d.DeclareQueueWithDLQ(mergeQueue, &DeadLetterSpec{QueueType: "bogus"})
	require.Error(t, d.Validate())

	err := d.Clone().Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
}

func TestValidateExchangeTypes(t *testing.T) {
	tests := []struct {
		name         string
		exchangeType string
		wantErr      bool
	}{
		{name: "core_direct", exchangeType: ExchangeTypeDirect},
		{name: "core_topic", exchangeType: ExchangeTypeTopic},
		{name: "core_fanout", exchangeType: ExchangeTypeFanout},
		{name: "core_headers", exchangeType: ExchangeTypeHeaders},
		{name: "x_plugin_type", exchangeType: "x-delayed-message"},
		{name: "bare_x_prefix", exchangeType: "x-"},
		{name: "empty", exchangeType: "", wantErr: true},
		{name: "wrong_case", exchangeType: "Direct", wantErr: true},
		{name: "misspelled", exchangeType: "topc", wantErr: true},
		{name: "plugin_prefix_without_dash", exchangeType: "xdelayed", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeclarations()
			d.RegisterExchange(&ExchangeDeclaration{Name: "orders.commands", Type: tt.exchangeType, Durable: true})

			err := d.Validate()

			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), `exchange "orders.commands"`)
			assert.Contains(t, err.Error(), fmt.Sprintf("type %q", tt.exchangeType))
		})
	}
}

func TestValidateExchangeTypesAggregatesEveryViolation(t *testing.T) {
	d := NewDeclarations()
	d.RegisterExchange(&ExchangeDeclaration{Name: "b.exchange", Type: "topc"})
	d.RegisterExchange(&ExchangeDeclaration{Name: "a.exchange", Type: ""})

	err := d.Validate()

	require.Error(t, err)
	assert.Equal(t,
		`exchange "a.exchange" has unknown type "": use direct, topic, fanout, headers or an x- plugin type`+"\n"+
			`exchange "b.exchange" has unknown type "topc": use direct, topic, fanout, headers or an x- plugin type`,
		err.Error())
}

func TestValidateAcceptsDirectExchangeReferences(t *testing.T) {
	d := NewDeclarations()
	d.DeclareDirectExchange("tenancy.commands")
	d.DeclareQueue("tenancy.provision")
	d.DeclareBinding("tenancy.provision", "tenancy.commands", "tenant.provision")
	d.RegisterPublisher(&PublisherDeclaration{Exchange: "tenancy.commands", RoutingKey: "tenant.provision", EventType: "tenant.provision"})
	d.RegisterConsumer(&ConsumerDeclaration{Queue: "tenancy.provision", Consumer: "provisioner", EventType: "tenant.provision"})

	assert.NoError(t, d.Validate())
}

func TestValidateRefusesAnAtLeastOnceShapeTheBrokerWouldDowngrade(t *testing.T) {
	const secret = "drop-head"
	cases := []struct {
		name    string
		arrange func(d *Declarations)
		key     string
		value   string
	}{
		{name: "unknown_strategy", key: argDeadLetterStrategy, value: "at-least-twice", arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: "at-least-twice"})
		}},
		{name: "explicit_at_most_once", key: argDeadLetterStrategy, value: "at-most-once", arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: "at-most-once"})
		}},
		{name: "classic_queue_type", key: argQueueType, value: QueueTypeClassic, arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{QueueType: QueueTypeClassic, DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
		}},
		{name: "classic_pre_registered_through_args", key: argQueueType, value: QueueTypeClassic, arrange: func(d *Declarations) {
			primary := NewQueue(dlqPrimaryQueue)
			primary.Args[argQueueType] = QueueTypeClassic
			d.RegisterQueue(primary)
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
		}},
		{name: "overflow_changed_to_drop_head", key: argOverflow, value: secret, arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
			d.Queues[dlqPrimaryQueue].Args[argOverflow] = secret
		}},
		{name: "overflow_changed_to_reject_publish_dlx", key: argOverflow, value: "reject-publish-dlx", arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
			d.Queues[dlqPrimaryQueue].Args[argOverflow] = "reject-publish-dlx"
		}},
		{name: "strategy_replaced", key: argDeadLetterStrategy, value: "at-most-once", arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
			d.Queues[dlqPrimaryQueue].Args[argDeadLetterStrategy] = "at-most-once"
		}},
		{name: "strategy_deleted", key: argDeadLetterStrategy, arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
			delete(d.Queues[dlqPrimaryQueue].Args, argDeadLetterStrategy)
		}},
		{name: "overflow_deleted", key: argOverflow, arrange: func(d *Declarations) {
			d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
			delete(d.Queues[dlqPrimaryQueue].Args, argOverflow)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDeclarations()
			tc.arrange(d)
			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), strconv.Quote(dlqPrimaryQueue))
			assert.Contains(t, err.Error(), tc.key)
			if tc.value != "" {
				assert.NotContains(t, err.Error(), tc.value, "the argument's value is never named")
			}
		})
	}
}

// TestCloneCarriesTheAtLeastOnceOptIn pins that a clone judges the opt-in as its source does.
func TestCloneCarriesTheAtLeastOnceOptIn(t *testing.T) {
	d := NewDeclarations()
	d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
	delete(d.Queues[dlqPrimaryQueue].Args, argOverflow)
	require.Error(t, d.Validate())

	err := d.Clone().Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), argOverflow)
}

// TestValidateSkipsAnOptedInQueueRemovedFromTheSet pins that an opt-in whose queue was deleted from
// d.Queues after registration neither panics nor refuses.
func TestValidateSkipsAnOptedInQueueRemovedFromTheSet(t *testing.T) {
	d := NewDeclarations()
	d.DeclareQueueWithDLQ(dlqPrimaryQueue, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
	delete(d.Queues, dlqPrimaryQueue)

	require.NotPanics(t, func() { require.NoError(t, d.Validate()) })
}
