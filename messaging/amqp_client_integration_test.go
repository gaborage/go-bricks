//go:build integration

package messaging

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/logger"
)

const (
	clientReadyMsg = "Client should connect and become ready within 10s"
)

// uniqueName generates a unique resource name for tests to prevent cross-test pollution
func uniqueName(t *testing.T, prefix string) string {
	t.Helper()
	// A unix nano timestamp is the whole uniqueness source: the tests run
	// sequentially, so no two calls can land on the same nanosecond.
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

// setupTestBroker returns the URL of the package-wide RabbitMQ container,
// starting it on first use (see integration_main_test.go)
func setupTestBroker(t *testing.T) string {
	t.Helper()
	return pkgBroker.Get(t).BrokerURL()
}

// =============================================================================
// Connection Tests
// =============================================================================

func TestAMQPClientConnection(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)
}

func TestAMQPClientPublishConsumeSimple(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	queueName := uniqueName(t, "test-simple-queue")

	// Declare queue
	err := client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	// Start consumer
	deliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{Queue: queueName})
	require.NoError(t, err)

	// Publish message
	testMsg := []byte("hello world")
	err = client.publishBytes(ctx, publishOptions{RoutingKey: queueName}, testMsg)
	require.NoError(t, err)

	// Consume message
	select {
	case delivery := <-deliveries:
		assert.Equal(t, testMsg, delivery.Body)
		_ = delivery.Ack(false)
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for message")
	}
}

// =============================================================================
// Queue and Exchange Declaration Tests
// =============================================================================

func TestAMQPClientDeclareQueueVariants(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	tests := []struct {
		name       string
		queueName  string
		durable    bool
		autoDelete bool
		exclusive  bool
		noWait     bool
	}{
		{"simple", uniqueName(t, "q-simple"), false, true, false, false},
		{"durable", uniqueName(t, "q-durable"), true, false, false, false},
		{"exclusive", uniqueName(t, "q-exclusive"), false, true, true, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := client.DeclareQueue(t.Context(), &QueueDeclaration{Name: tt.queueName, Durable: tt.durable, AutoDelete: tt.autoDelete, Exclusive: tt.exclusive, NoWait: tt.noWait})
			assert.NoError(t, err)
		})
	}
}

func TestAMQPClientDeclareExchange(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	tests := []struct {
		name         string
		exchangeName string
		kind         string
	}{
		{ExchangeTypeDirect, uniqueName(t, "ex-direct"), ExchangeTypeDirect},
		{ExchangeTypeFanout, uniqueName(t, "ex-fanout"), ExchangeTypeFanout},
		{ExchangeTypeTopic, uniqueName(t, "ex-topic"), ExchangeTypeTopic},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := client.DeclareExchange(t.Context(), &ExchangeDeclaration{Name: tt.exchangeName, Type: tt.kind, AutoDelete: true})
			assert.NoError(t, err)
		})
	}
}

func TestAMQPClientBindQueue(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	exchangeName := uniqueName(t, "bind-test-exchange")
	queueName := uniqueName(t, "bind-test-queue")

	// Declare exchange and queue
	err := client.DeclareExchange(t.Context(), &ExchangeDeclaration{Name: exchangeName, Type: ExchangeTypeDirect, AutoDelete: true})
	require.NoError(t, err)

	err = client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	// Bind queue to exchange
	err = client.BindQueue(t.Context(), &BindingDeclaration{Queue: queueName, Exchange: exchangeName, RoutingKey: "test-key"})
	assert.NoError(t, err)
}

// TestAMQPClientDeclareQueueArgsDeadLetter pins the report's exact loss
// scenario end-to-end: a queue declared with x-dead-letter-exchange parks a
// message that is nacked without requeue (the same signal the registry sends
// on handler error/panic) instead of dropping it forever.
//
// Topology is load-bearing:
//   - the DLX is a fanout exchange. Dead-lettered messages are republished to
//     the DLX with their ORIGINAL routing key — which is the work-queue name,
//     because client.Publish targets the default exchange (see
//     AMQPClientImpl.Publish). A fanout DLX ignores routing keys, so the
//     binding can't mismatch (a direct DLX bound with routing key = the
//     work-queue name would also work; fanout is the foolproof choice).
//   - the DLQ is bound to the DLX with an empty binding key (irrelevant under
//     fanout).
//   - the work queue carries x-dead-letter-exchange pointing at the DLX.
//
// If this test times out, re-check the topology against the bullets above
// (a routing-key/binding mismatch produces the identical timeout symptom)
// before concluding the broker-side dead-lettering assumption is wrong.
func TestAMQPClientDeclareQueueArgsDeadLetter(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := t.Context()
	dlxName := uniqueName(t, "dlx-fanout")
	dlqName := uniqueName(t, "dlq")
	workQueueName := uniqueName(t, "work-queue")

	// Declare the DLX as a fanout exchange.
	require.NoError(t, client.DeclareExchange(ctx, &ExchangeDeclaration{Name: dlxName, Type: ExchangeTypeFanout, Durable: true}))

	// Declare the DLQ and bind it to the DLX (binding key irrelevant under fanout).
	require.NoError(t, client.DeclareQueue(ctx, &QueueDeclaration{Name: dlqName, Durable: true}))
	require.NoError(t, client.BindQueue(ctx, &BindingDeclaration{Queue: dlqName, Exchange: dlxName, RoutingKey: ""}))

	// Declare the work queue with x-dead-letter-exchange pointing at the DLX.
	require.NoError(t, client.DeclareQueue(ctx, &QueueDeclaration{
		Name:    workQueueName,
		Durable: true,
		Args:    map[string]any{"x-dead-letter-exchange": dlxName},
	}))

	// Consume from the work queue, then nack WITHOUT requeue — the same
	// signal the framework's registry sends on handler error/panic.
	workDeliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{Queue: workQueueName})
	require.NoError(t, err)

	testMsg := []byte("dead-lettered message")
	require.NoError(t, client.publishBytes(ctx, publishOptions{RoutingKey: workQueueName}, testMsg))

	select {
	case delivery := <-workDeliveries:
		assert.Equal(t, testMsg, delivery.Body)
		require.NoError(t, delivery.Nack(false, false))
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for message on work queue")
	}

	// The nacked-without-requeue message must be PARKED in the DLQ, not dropped.
	dlqDeliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{Queue: dlqName})
	require.NoError(t, err)

	select {
	case delivery := <-dlqDeliveries:
		assert.Equal(t, testMsg, delivery.Body, "dead-lettered message must retain its original body")
		require.NoError(t, delivery.Ack(false))
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for dead-lettered message in DLQ — Args did not reach the broker or topology is wrong")
	}
}

// TestDeclarativeDLQParksFailedDelivery is the declarative-helper sibling of
// TestAMQPClientDeclareQueueArgsDeadLetter above: instead of hand-declaring
// the DLX/DLQ/binding and setting Args manually, it exercises
// DeclareQueueWithDLQ's lowered topology end-to-end through a real Registry
// (ReplayToRegistry -> DeclareInfrastructure -> StartConsumers) against a
// real broker. A consumer handler that always errors triggers the same
// nack-without-requeue path the framework's registry sends on handler
// failure; the message must be parked in the derived "<queue>.dlq" with an
// x-death header, not dropped.
func TestDeclarativeDLQParksFailedDelivery(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := t.Context()

	decls := NewDeclarations()
	exchange := decls.DeclareTopicExchange(uniqueName(t, "dlqtest-exchange"))
	workQueueName := uniqueName(t, "dlqtest-queue")
	queue := decls.DeclareQueueWithDLQ(workQueueName, nil)
	decls.DeclareBinding(queue.Name, exchange.Name, "dlqtest.route")

	failingHandler := &mockHandler{}
	failingHandler.On("Handle", mock.Anything, mock.Anything).Return(errors.New("simulated handler failure"))

	decls.DeclareConsumer(&ConsumerOptions{
		Queue:     queue.Name,
		Consumer:  uniqueName(t, "dlqtest-consumer"),
		EventType: "DLQTest",
		Handler:   failingHandler,
		Workers:   1,
	}, nil)

	require.NoError(t, decls.Validate())

	reg := NewRegistry(client, log)
	require.NoError(t, decls.ReplayToRegistry(reg))
	require.NoError(t, reg.DeclareInfrastructure(ctx))
	require.NoError(t, reg.StartConsumers(ctx))
	defer reg.StopConsumers(context.Background())

	dlqName := workQueueName + ".dlq"
	dlqDeliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{Queue: dlqName})
	require.NoError(t, err)

	testMsg := []byte("declarative dead-letter")
	require.NoError(t, client.publishBytes(ctx, publishOptions{
		Exchange:   exchange.Name,
		RoutingKey: "dlqtest.route",
	}, testMsg))

	select {
	case delivery := <-dlqDeliveries:
		assert.Equal(t, testMsg, delivery.Body, "parked message must retain its original body")
		xDeath, ok := delivery.Headers["x-death"].([]any)
		require.True(t, ok, "x-death header must be present on the parked message")
		require.NotEmpty(t, xDeath)
		firstEntry, ok := xDeath[0].(amqp.Table)
		require.True(t, ok, "x-death entry must decode to an amqp.Table")
		assert.Equal(t, workQueueName, firstEntry["queue"], "x-death must record the primary queue")
		require.NoError(t, delivery.Ack(false))
	case <-time.After(10 * time.Second):
		t.Fatal("Timeout waiting for parked message in DLQ — DeclareQueueWithDLQ topology did not park the failed delivery")
	}

	failingHandler.AssertExpectations(t)
}

// TestDeclarativeDLQDeclaresQuorumQueues pins DeadLetterSpec's default queue
// type against a real broker: both the primary and the parking queue must be
// declared as quorum queues. The proof is RabbitMQ's own declare-equivalence
// check — redeclaring each name with x-queue-type quorum succeeds only if the
// queue the helper's topology created already is one.
func TestDeclarativeDLQDeclaresQuorumQueues(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	workQueueName := uniqueName(t, "quorumdlq-queue")
	decls := NewDeclarations()
	decls.DeclareQueueWithDLQ(workQueueName, nil)
	require.NoError(t, decls.Validate())

	reg := NewRegistry(client, log)
	require.NoError(t, decls.ReplayToRegistry(reg))
	require.NoError(t, reg.DeclareInfrastructure(t.Context()))

	// Redeclare each name with the args the framework actually registered, not a
	// hand-written subset: every arg participates in RabbitMQ's declare-equivalence
	// check, so omitting the primary's x-dead-letter-exchange would 406 on the arg
	// this test is not about. Equivalence holding proves the broker really made the
	// queue quorum — a classic queue of that name would refuse the redeclare.
	for _, name := range []string{workQueueName, workQueueName + ".dlq"} {
		declared := decls.Queues[name]
		require.NotNil(t, declared, "%s must be registered", name)
		assert.Equal(t, QueueTypeQuorum, declared.Args[argQueueType])
		require.NoError(t, client.DeclareQueue(t.Context(), &QueueDeclaration{
			Name:    name,
			Durable: declared.Durable,
			Args:    declared.Args,
		}), "%s must already be a quorum queue on the broker", name)
	}
}

// TestDeclarativeDLQAtLeastOnceArgumentsReachTheBroker proves only that the opt-in's two arguments
// reached the broker on the primary, through RabbitMQ's declare-equivalence check: redeclaring with
// the registered Args succeeds, and redeclaring without x-overflow is refused as inequivalent. It
// does NOT prove dead-lettering is loss-resistant: the broker accepts the downgraded shapes too.
func TestDeclarativeDLQAtLeastOnceArgumentsReachTheBroker(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	workQueueName := uniqueName(t, "alodlq-queue")
	decls := NewDeclarations()
	decls.DeclareQueueWithDLQ(workQueueName, &DeadLetterSpec{DeadLetterStrategy: DeadLetterStrategyAtLeastOnce})
	require.NoError(t, decls.Validate())

	reg := NewRegistry(client, log)
	require.NoError(t, decls.ReplayToRegistry(reg))
	require.NoError(t, reg.DeclareInfrastructure(t.Context()))

	declared := decls.Queues[workQueueName]
	require.NotNil(t, declared)
	require.NoError(t, client.DeclareQueue(t.Context(), &QueueDeclaration{
		Name: workQueueName, Durable: declared.Durable, Args: declared.Args,
	}), "the registered arguments are already on the broker's queue")

	// A refused declare closes the channel it ran on, so each key is probed on a client of its own.
	for _, key := range []string{argOverflow, argDeadLetterStrategy} {
		probe := NewAMQPClient(brokerURL, log)
		t.Cleanup(func() { _ = probe.Close() })
		require.Eventually(t, probe.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)
		without := maps.Clone(declared.Args)
		delete(without, key)
		err := probe.DeclareQueue(t.Context(), &QueueDeclaration{Name: workQueueName, Durable: declared.Durable, Args: without})
		var amqpErr *amqp.Error
		require.ErrorAs(t, err, &amqpErr, "%s reached the broker, so a redeclare without it is refused", key)
		assert.Equal(t, amqp.PreconditionFailed, amqpErr.Code, "%s: inequivalent arg", key)
	}
}

// TestAMQPClientDeclareQueueArgsQuorum pins the "cannot attach to
// ops-provisioned queues" half of the finding: args participate in RabbitMQ's
// declare-equivalence check, so declaring a quorum queue and then redeclaring
// the SAME name with the SAME args must both succeed (equivalence holds).
func TestAMQPClientDeclareQueueArgsQuorum(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	queueName := uniqueName(t, "quorum-queue")
	args := map[string]any{"x-queue-type": "quorum"}

	// Quorum queues require durable=true, exclusive=false, autoDelete=false.
	require.NoError(t, client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, Durable: true, Args: args}))

	// Redeclaring the same name with the same args must be equivalent — no 406.
	require.NoError(t, client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, Durable: true, Args: args}))
}

// =============================================================================
// Publishing Tests
// =============================================================================

func TestAMQPClientpublishBytes(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	exchangeName := uniqueName(t, "pub-test-exchange")
	queueName := uniqueName(t, "pub-test-queue")
	routingKey := "test-route"

	// Setup exchange, queue, and binding
	err := client.DeclareExchange(t.Context(), &ExchangeDeclaration{Name: exchangeName, Type: ExchangeTypeDirect, AutoDelete: true})
	require.NoError(t, err)

	err = client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	err = client.BindQueue(t.Context(), &BindingDeclaration{Queue: queueName, Exchange: exchangeName, RoutingKey: routingKey})
	require.NoError(t, err)

	// Start consumer
	deliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{Queue: queueName})
	require.NoError(t, err)

	// Publish to exchange
	testMsg := []byte("exchange message")
	err = client.publishBytes(ctx, publishOptions{
		Exchange:   exchangeName,
		RoutingKey: routingKey,
	}, testMsg)
	require.NoError(t, err)

	// Verify message received
	select {
	case delivery := <-deliveries:
		assert.Equal(t, testMsg, delivery.Body)
		_ = delivery.Ack(false)
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for exchange message")
	}
}

func TestAMQPClientPublisherConfirms(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	queueName := uniqueName(t, "confirms-test-queue")

	err := client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	// Publish multiple messages (tests publisher confirms in init function)
	for i := 0; i < 10; i++ {
		err := client.publishBytes(ctx, publishOptions{RoutingKey: queueName}, []byte("msg"))
		require.NoError(t, err, "All publishes should succeed with confirms")
	}
}

// =============================================================================
// Consumer Tests
// =============================================================================

func TestAMQPClientConsumeWithOptions(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	queueName := uniqueName(t, "consume-opts-queue")

	err := client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	// Consume with auto-ack
	deliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{
		Queue:   queueName,
		AutoAck: true,
	})
	require.NoError(t, err)

	// Publish and consume
	err = client.publishBytes(ctx, publishOptions{RoutingKey: queueName}, []byte("autoack test"))
	require.NoError(t, err)

	select {
	case delivery := <-deliveries:
		assert.Equal(t, []byte("autoack test"), delivery.Body)
		// No manual ack needed (auto-ack enabled)
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for autoack message")
	}
}

func TestAMQPClientConsumeManualAck(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	queueName := uniqueName(t, "manual-ack-queue")

	err := client.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true})
	require.NoError(t, err)

	// Consume without auto-ack (manual ack)
	deliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{
		Queue:   queueName,
		AutoAck: false,
	})
	require.NoError(t, err)

	// Publish message
	err = client.publishBytes(ctx, publishOptions{RoutingKey: queueName}, []byte("manual ack test"))
	require.NoError(t, err)

	// Consume and manually ack
	select {
	case delivery := <-deliveries:
		assert.Equal(t, []byte("manual ack test"), delivery.Body)
		err = delivery.Ack(false)
		require.NoError(t, err, "Manual ack should succeed")
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for manual ack message")
	}
}

// =============================================================================
// Close Tests
// =============================================================================

func TestAMQPClientClose(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)

	// Wait for client to become ready with extended timeout for slow CI environments
	require.Eventually(t, func() bool {
		return client.IsReady()
	}, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	// Close client (tests Close function at 94.1% coverage)
	err := client.Close()
	require.NoError(t, err, "Close should succeed")

	// Client should no longer be ready
	assert.False(t, client.IsReady(), "Client should not be ready after close")

	// Closing again should return error
	err = client.Close()
	assert.Error(t, err, "Second close should return error")
}

// TestAMQPClientPublishImmediatelyOnColdStart is the secondary (real-broker)
// confirmation for issue #655: publish IMMEDIATELY on a freshly constructed
// client, WITHOUT the require.Eventually(IsReady) wait every other test in
// this file uses first. The default 5s messaging.reconnect.readytimeout
// pre-flight inside publishBytes must absorb the connect+channel-init
// window against a real broker — on unpatched code this regresses to an
// instant ErrNotConnected.
func TestAMQPClientPublishImmediatelyOnColdStart(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	// Topology declaration is unaffected by #655 (only publishBytes gets a
	// pre-flight wait), so set it up with a client that has already reached
	// readiness. The fix is exercised by a SEPARATE, freshly constructed client
	// below.
	setup := NewAMQPClient(brokerURL, log)
	defer setup.Close()
	require.Eventually(t, setup.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	exchangeName := uniqueName(t, "cold-start-exchange")
	queueName := uniqueName(t, "cold-start-queue")
	routingKey := "cold-start-route"

	require.NoError(t, setup.DeclareExchange(t.Context(), &ExchangeDeclaration{Name: exchangeName, Type: ExchangeTypeDirect, AutoDelete: true}))
	require.NoError(t, setup.DeclareQueue(t.Context(), &QueueDeclaration{Name: queueName, AutoDelete: true}))
	require.NoError(t, setup.BindQueue(t.Context(), &BindingDeclaration{Queue: queueName, Exchange: exchangeName, RoutingKey: routingKey}))
	deliveries, err := setup.ConsumeFromQueue(ctx, ConsumeOptions{Queue: queueName})
	require.NoError(t, err)

	cold := NewAMQPClient(brokerURL, log)
	defer cold.Close()

	testMsg := []byte("cold start message")
	err = cold.publishBytes(ctx, publishOptions{
		Exchange:   exchangeName,
		RoutingKey: routingKey,
	}, testMsg)
	require.NoError(t, err, "publish immediately after client construction must succeed via the readytimeout pre-flight wait")

	select {
	case delivery := <-deliveries:
		assert.Equal(t, testMsg, delivery.Body)
		_ = delivery.Ack(false)
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for cold-start published message")
	}
}

// =============================================================================
// Stream Queue Tests
// =============================================================================

// streamDelivery captures what a stream consumer observed for one message.
type streamDelivery struct {
	offset int64
	body   string
}

// TestStreamQueueConsumeIntegration exercises the AMQP stream-queue lane end to
// end against a real broker: DeclareStreamQueue's args are accepted, every
// delivery carries its own offset, and reads are non-destructive — a second
// consumer attaching at an absolute offset replays the tail after the first
// consumer already acked everything.
func TestStreamQueueConsumeIntegration(t *testing.T) {
	brokerURL := setupTestBroker(t)
	log := logger.New("disabled", true)

	client := NewAMQPClient(brokerURL, log)
	defer client.Close()

	require.Eventually(t, client.IsReady, 10*time.Second, 200*time.Millisecond, clientReadyMsg)

	ctx := context.Background()
	queueName := uniqueName(t, "stream-queue")

	decls := NewDeclarations()
	queue := decls.DeclareStreamQueue(queueName, &StreamQueueSpec{
		MaxAge:              time.Hour,
		MaxLengthBytes:      10 << 20,
		MaxSegmentSizeBytes: 1 << 20,
	})
	require.NoError(t, decls.Validate())
	require.NoError(t, client.DeclareQueue(t.Context(), queue))

	const messageCount = 5
	for i := range messageCount {
		require.NoError(t, client.publishBytes(ctx, publishOptions{RoutingKey: queueName},
			[]byte(fmt.Sprintf("stream-message-%d", i))))
	}

	// Streams require manual ack with a per-consumer prefetch: acks are credit.
	read := func(consumerTag string, offset any, want int) []streamDelivery {
		t.Helper()
		deliveries, err := client.ConsumeFromQueue(ctx, ConsumeOptions{
			Queue:         queueName,
			Consumer:      consumerTag,
			AutoAck:       false,
			PrefetchCount: 10,
			Args:          map[string]any{argStreamOffset: offset},
		})
		require.NoError(t, err)

		got := make([]streamDelivery, 0, want)
		for len(got) < want {
			select {
			case d := <-deliveries:
				offset, ok := streamOffsetFromHeaders(d.Headers)
				require.True(t, ok, "every stream delivery must carry an x-stream-offset header")
				got = append(got, streamDelivery{offset: offset, body: string(d.Body)})
				require.NoError(t, d.Ack(false))
			case <-time.After(15 * time.Second):
				t.Fatalf("timeout: consumer %s got %d of %d deliveries", consumerTag, len(got), want)
			}
		}
		return got
	}

	all := read("stream-consumer-first", streamOffsetFirst, messageCount)
	require.Len(t, all, messageCount)
	assert.Equal(t, int64(0), all[0].offset, "a stream's first offset is 0")
	assert.Equal(t, "stream-message-0", all[0].body)
	for i := 1; i < len(all); i++ {
		assert.Greater(t, all[i].offset, all[i-1].offset, "stream offsets must increase monotonically")
		assert.Equal(t, fmt.Sprintf("stream-message-%d", i), all[i].body)
	}

	// Non-destructive replay: acking deleted nothing, so attaching at offset 3
	// re-reads exactly the last two messages.
	replay := read("stream-consumer-replay", int64(3), 2)
	assert.Equal(t, []streamDelivery{
		{offset: 3, body: "stream-message-3"},
		{offset: 4, body: "stream-message-4"},
	}, replay)
}

// closeCountingConn wraps a real broker connection and counts Close calls.
type closeCountingConn struct {
	vendorConnection
	closeCalls atomic.Int32
}

func (c *closeCountingConn) Close() error {
	c.closeCalls.Add(1)
	return c.vendorConnection.Close()
}

// TestAMQPClientDialCompletingAfterCloseIsClosedNotInstalled pins, against a
// real broker, that a connection whose dial completes after Close is closed
// exactly once, never installed, and never logged as connected or ready.
func TestAMQPClientDialCompletingAfterCloseIsClosedNotInstalled(t *testing.T) {
	brokerURL := setupTestBroker(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var dialed *closeCountingConn
	old := getAmqpDialFunc()
	setAmqpDialFunc(func(url string) (amqpConnection, error) {
		once.Do(func() { close(entered) })
		<-release
		conn, err := amqp.Dial(url)
		if err != nil {
			return nil, err
		}
		dialed = &closeCountingConn{vendorConnection: vendorConnection{conn: conn}}
		return dialed, nil
	})
	t.Cleanup(func() { setAmqpDialFunc(old) })
	log := newRecordingLogger()

	client := NewAMQPClient(brokerURL, log)
	<-entered
	require.NoError(t, client.Close())
	close(release)
	select {
	case <-client.reconnectDone:
	case <-time.After(10 * time.Second):
		t.Fatal("reconnect goroutine did not exit after Close")
	}

	require.NotNil(t, dialed, "the gated dial must have completed")
	assert.Equal(t, int32(1), dialed.closeCalls.Load(), "a post-Close connection must be closed exactly once")
	assert.True(t, dialed.conn.IsClosed(), "a post-Close connection must not leak")
	client.m.RLock()
	assert.Nil(t, client.connection, "a post-Close connection must not be installed")
	client.m.RUnlock()
	for _, ln := range linesAfterClose(t, log) {
		assert.NotContains(t, []string{msgConnected, msgInitReady}, ln.Msg, "success line logged after Close")
	}
}

// TestAMQPClientCloseAfterAbsentExternalExchangeDeclareIsQuiet reproduces the
// startup-rollback path: a passive declare of an absent external exchange
// closes the shared channel, the rollback closes the client, and the client's
// channel re-init must not log an ERROR for that expected shutdown.
func TestAMQPClientCloseAfterAbsentExternalExchangeDeclareIsQuiet(t *testing.T) {
	const iterations = 30
	brokerURL := setupTestBroker(t)
	registryLog := logger.New("disabled", true)
	ctx := t.Context()

	var loud []string
	for i := range iterations {
		log := newRecordingLogger()
		client := NewAMQPClient(brokerURL, log)
		require.Eventually(t, client.IsReady, 10*time.Second, 10*time.Millisecond, clientReadyMsg)

		registry := NewRegistry(client, registryLog)
		registry.RegisterExchange(NewExternalExchange(uniqueName(t, "absent_external")))
		require.Error(t, registry.DeclareInfrastructure(ctx))

		require.NoError(t, client.Close())
		select {
		case <-client.reconnectDone:
		case <-time.After(10 * time.Second):
			t.Fatalf("iteration %d: reconnect goroutine did not exit after Close", i)
		}
		for _, ln := range log.Lines() {
			if ln.Level == logger.LevelError {
				loud = append(loud, fmt.Sprintf("iteration %d: %s", i, ln.Msg))
			}
		}
	}
	assert.Empty(t, loud, "the client logged ERROR lines for an expected shutdown")
}
