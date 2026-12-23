package messaging

import (
	"context"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// starterValueKey is a context key only this file knows. A value under it is
// what tells "the consumer starts from a root of its own" apart from "the
// consumer strips the keys the framework happens to know about".
type starterValueKey struct{}

const (
	starterValue     = "starter-value"
	starterRequestID = "starter-request-id"
	starterTenant    = "starter"
)

var starterSpan = oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
	TraceID:    oteltrace.TraceID{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
	SpanID:     oteltrace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
	TraceFlags: oteltrace.FlagsSampled,
	Remote:     true,
})

// starterContext is shaped like the HTTP request that lazily starts a tenant's
// consumers: a tenant, a request id, a span, and a value of the request's own.
func starterContext(tenant string) context.Context {
	ctx := context.WithValue(context.Background(), starterValueKey{}, starterValue)
	ctx = gobrickstrace.WithTraceID(ctx, starterRequestID)
	ctx = oteltrace.ContextWithSpanContext(ctx, starterSpan)
	return multitenant.SetTenant(ctx, tenant)
}

type contextCapturingHandler struct {
	got chan context.Context
}

func newContextCapturingHandler() *contextCapturingHandler {
	return &contextCapturingHandler{got: make(chan context.Context, 1)}
}

func (h *contextCapturingHandler) Handle(ctx context.Context, _ *amqp.Delivery) error {
	h.got <- ctx
	return nil
}

func (h *contextCapturingHandler) EventType() string { return testEventType }

func (h *contextCapturingHandler) await(t *testing.T) context.Context {
	t.Helper()
	select {
	case ctx := <-h.got:
		return ctx
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never ran")
		return nil
	}
}

// oneHeaderlessDelivery is a client that hands the consumer one delivery with
// no headers at all: no trace context, no request id, no tenant stamp.
func oneHeaderlessDelivery() *resubscribingMockClient {
	return &resubscribingMockClient{
		simpleMockAMQPClient: &simpleMockAMQPClient{isReady: true},
		results:              []consumeResult{{ch: deliveriesFor(1)}},
	}
}

// assertNothingOfTheStarter pins what a delivery's context must not hold: the
// starter's private value, its request id and its span.
func assertNothingOfTheStarter(handlerCtx context.Context, t *testing.T) {
	t.Helper()
	assert.Nil(t, handlerCtx.Value(starterValueKey{}), "a value of the starter's own reached the handler")

	requestID, ok := gobrickstrace.IDFromContext(handlerCtx)
	require.True(t, ok, "a delivery with no id of its own still gets one")
	assert.NotEmpty(t, requestID)
	assert.NotEqual(t, starterRequestID, requestID, "the delivery logs under the starter's request id")

	assert.NotEqual(t, starterSpan.TraceID(), oteltrace.SpanContextFromContext(handlerCtx).TraceID(),
		"the delivery's span belongs to the starter's trace")
}

// assertTenant fails unless ctx carries exactly the tenant want.
func assertTenant(ctx context.Context, t *testing.T, want string) {
	t.Helper()
	tenant, ok := multitenant.GetTenant(ctx)
	require.True(t, ok, "the consumer's tenant is missing")
	assert.Equal(t, want, tenant)
}

// handlerContextFromRegistry starts one consumer through the registry's own
// door, under starter, and returns the context its handler received.
func handlerContextFromRegistry(starter context.Context, t *testing.T) context.Context {
	t.Helper()
	registry := NewRegistry(oneHeaderlessDelivery(), &stubLogger{})
	handler := newContextCapturingHandler()
	registry.RegisterConsumer(&ConsumerDeclaration{Queue: testQueueName, EventType: testEventType, Workers: 1, Handler: handler})
	t.Cleanup(func() { registry.StopConsumers(context.Background()) })
	require.NoError(t, registry.StartConsumers(starter))

	return handler.await(t)
}

// handlerContextFromManager starts one consumer through the manager, under
// starter and on key, and returns the context its handler received.
func handlerContextFromManager(starter context.Context, t *testing.T, key string) context.Context {
	t.Helper()
	client := oneHeaderlessDelivery()
	factory := func(string, logger.Logger) AMQPClient { return client }
	manager := NewMessagingManager(&stubMessagingSource{urls: map[string]string{key: amqpHost}},
		logger.New("error", false), ManagerOptions{MaxPublishers: 5, IdleTTL: time.Minute}, factory)
	t.Cleanup(func() { _ = manager.Close() })

	handler := newContextCapturingHandler()
	decls := NewDeclarations()
	decls.RegisterQueue(&QueueDeclaration{Name: testQueue})
	decls.RegisterConsumer(&ConsumerDeclaration{Queue: testQueue, Consumer: testConsumer, Workers: 1, Handler: handler})
	require.NoError(t, manager.EnsureConsumers(starter, key, decls))

	return handler.await(t)
}

// TestManagerConsumersCarryNothingOfTheirStarter pins the lazy start: the context
// that starts a key's consumers contributes nothing to the deliveries that
// follow. The consumer's tenant is its key, whatever the starter carried.
func TestManagerConsumersCarryNothingOfTheirStarter(t *testing.T) {
	t.Run("tenant_key", func(t *testing.T) {
		handlerCtx := handlerContextFromManager(starterContext(testTenantID), t, testTenantID)

		assertNothingOfTheStarter(handlerCtx, t)
		assertTenant(handlerCtx, t, testTenantID)
	})

	t.Run("tenant_key_under_another_tenants_starter", func(t *testing.T) {
		handlerCtx := handlerContextFromManager(starterContext(starterTenant), t, testTenantID)

		assertNothingOfTheStarter(handlerCtx, t)
		assertTenant(handlerCtx, t, testTenantID)
	})

	t.Run("control_plane_key", func(t *testing.T) {
		handlerCtx := handlerContextFromManager(starterContext(starterTenant), t, "")

		assertNothingOfTheStarter(handlerCtx, t)
		tenant, ok := multitenant.GetTenant(handlerCtx)
		assert.False(t, ok, "the control-plane consumer runs under the starter's tenant %q", tenant)
	})
}

// TestRegistryStartConsumersKeepsOnlyTheTenant pins the registry's own door,
// which has no key to go by: the tenant on the starting context is the caller's
// statement of whose consumers these are, and it is all that is kept.
func TestRegistryStartConsumersKeepsOnlyTheTenant(t *testing.T) {
	handlerCtx := handlerContextFromRegistry(starterContext(testTenantID), t)

	assertNothingOfTheStarter(handlerCtx, t)
	assertTenant(handlerCtx, t, testTenantID)
}

// TestRegistryStartConsumersStopsOnItsStartersCancellation pins the half of the
// starting context the registry's door keeps beside the tenant: a caller that
// cancels the context it started the consumers under still stops them.
func TestRegistryStartConsumersStopsOnItsStartersCancellation(t *testing.T) {
	starter, cancelStarter := context.WithCancel(starterContext(testTenantID))
	defer cancelStarter()

	handlerCtx := handlerContextFromRegistry(starter, t)
	require.NoError(t, handlerCtx.Err(), "the premise: the consumers run until their starter cancels")

	cancelStarter()

	select {
	case <-handlerCtx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("canceling the starting context no longer stops the consumers")
	}
}

// declareContextRecorder records the context of every exchange declare.
// ctxs is guarded by the embedded client's callMu.
type declareContextRecorder struct {
	*reconnectingMockClient
	ctxs []context.Context
}

func (c *declareContextRecorder) DeclareExchange(ctx context.Context, exchange *ExchangeDeclaration) error {
	c.callMu.Lock()
	c.ctxs = append(c.ctxs, ctx)
	c.callMu.Unlock()
	return c.reconnectingMockClient.DeclareExchange(ctx, exchange)
}

func (c *declareContextRecorder) declareContexts() []context.Context {
	c.callMu.Lock()
	defer c.callMu.Unlock()
	return append([]context.Context(nil), c.ctxs...)
}

// TestRegistryRedeclareKeepsNothingOfItsSetup pins topology repair, which lives
// as long as the registry and serves no caller: a redeclare pass that runs after
// the setup call returned carries nothing of it, its tenant included.
func TestRegistryRedeclareKeepsNothingOfItsSetup(t *testing.T) {
	client := &declareContextRecorder{reconnectingMockClient: newReconnectingMockClient()}
	registry := NewRegistry(client, &stubLogger{})
	registry.RegisterExchange(&ExchangeDeclaration{Name: testExchangeName, Type: ExchangeTypeTopic, Durable: true})
	registry.RegisterPublisher(&PublisherDeclaration{Exchange: testExchangeName, RoutingKey: testKeyValue, EventType: testEventType})
	require.NoError(t, registry.DeclareInfrastructure(starterContext(testTenantID)))
	defer registry.StopConsumers(context.Background())

	client.newChannel()
	require.Eventually(t, func() bool { return len(client.declareContexts()) >= 2 },
		5*time.Second, time.Millisecond, "the new channel was never redeclared on")

	contexts := client.declareContexts()
	setupTenant, _ := multitenant.GetTenant(contexts[0])
	require.Equal(t, testTenantID, setupTenant, "the premise: the setup pass declares under its caller's context")

	repairCtx := contexts[1]
	assert.Nil(t, repairCtx.Value(starterValueKey{}), "a value of the setup call reached a later repair pass")
	_, carried := gobrickstrace.IDFromContext(repairCtx)
	assert.False(t, carried, "a later repair pass logs under the setup call's request id")
	assert.False(t, oteltrace.SpanContextFromContext(repairCtx).IsValid(), "a later repair pass belongs to the setup call's trace")
	tenant, ok := multitenant.GetTenant(repairCtx)
	assert.False(t, ok, "a later repair pass runs under the setup call's tenant %q", tenant)
}
