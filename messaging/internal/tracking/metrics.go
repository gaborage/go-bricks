package tracking

import (
	"context"
	"fmt"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/gaborage/go-bricks/internal/otelbind"
)

const (
	// Meter name for AMQP messaging metrics instrumentation
	amqpMeterName = "go-bricks/messaging"

	// Standard OTel messaging metric names (semantic conventions)
	metricOperationDuration = "messaging.client.operation.duration"
	metricMessagesSent      = "messaging.client.sent.messages"
	metricMessagesConsumed  = "messaging.client.consumed.messages"

	// Framework-specific operational metrics
	metricPublishRetries   = "messaging.client.publish.retries"
	metricConnectionCreate = "messaging.connection.create"
	metricConnectionClose  = "messaging.connection.close"
	// A failed dial is neither a create nor a close, so it has its own counter.
	metricConnectionDialFailures = "messaging.connection.dial.failures"
	metricChannelCreate          = "messaging.channel.create"
	metricChannelClose           = "messaging.channel.close"
	metricSettlementTotal        = "messaging.settlement.total"

	// Attribute keys (following OTel semconv)
	attrMessagingSystem             = "messaging.system"
	attrMessagingOperation          = "messaging.operation.name"
	attrMessagingDestination        = "messaging.destination.name"
	attrErrorType                   = "error.type"
	attrMessagingRabbitMQExchange   = "messaging.rabbitmq.exchange"
	attrMessagingRabbitMQRoutingKey = "messaging.rabbitmq.routing_key"
	attrMessagingRabbitMQQueue      = "messaging.rabbitmq.queue"
	attrRetryReason                 = "retry.reason"
	attrFailureReason               = "failure.reason"
	attrLane                        = "lane"
	attrOutcome                     = "outcome"

	// Settlement lanes and outcomes. The attribute set is exactly these two
	// keys; a settle error records OutcomeFailed instead of the success value.
	LaneClassic = "classic"
	LaneStreams = "streams"

	OutcomeAcked     = "acked"
	OutcomeNacked    = "nacked"
	OutcomeCommitted = "committed"
	OutcomeFailed    = "failed"

	// Operation types
	operationPublish = "publish"
	operationReceive = "receive"

	// Messaging system identifier
	messagingSystemRabbitMQ = "rabbitmq"
)

// amqpInstruments are the messaging instruments, bound to the installed
// MeterProvider and re-bound when another one is installed.
type amqpInstruments struct {
	// Standard OTel metrics
	operationDuration metric.Float64Histogram
	messagesSent      metric.Int64Counter
	messagesConsumed  metric.Int64Counter

	// Additional operational metrics
	publishRetries   metric.Int64Counter
	connectionCreate metric.Int64Counter
	connectionClose  metric.Int64Counter
	dialFailures     metric.Int64Counter
	channelCreate    metric.Int64Counter
	channelClose     metric.Int64Counter
	settlementTotal  metric.Int64Counter
}

var amqpMetrics = otelbind.NewMeter(amqpMeterName, newAMQPInstruments)

// logMetricError logs a metric initialization or registration error to stderr.
// This is a best-effort operation - metrics failures should not break the application.
func logMetricError(metricName string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARNING: Failed to initialize metric %s: %v\n", metricName, err)
	}
}

// newAMQPInstruments creates the messaging instruments on meter. A creation
// error is logged and leaves that instrument nil.
func newAMQPInstruments(meter metric.Meter) *amqpInstruments {
	inst := &amqpInstruments{}
	var err error

	// Initialize operation duration histogram with explicit bucket boundaries per OTel semconv
	inst.operationDuration, err = meter.Float64Histogram(
		metricOperationDuration,
		metric.WithDescription("Duration of messaging operation initiated by a producer or consumer client"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10),
	)
	logMetricError(metricOperationDuration, err)

	inst.messagesSent, err = meter.Int64Counter(
		metricMessagesSent,
		metric.WithDescription("Number of messages producer attempted to send to the broker"),
		metric.WithUnit("{message}"),
	)
	logMetricError(metricMessagesSent, err)

	inst.messagesConsumed, err = meter.Int64Counter(
		metricMessagesConsumed,
		metric.WithDescription("Number of messages that were delivered to the application"),
		metric.WithUnit("{message}"),
	)
	logMetricError(metricMessagesConsumed, err)

	inst.publishRetries, err = meter.Int64Counter(
		metricPublishRetries,
		metric.WithDescription("Number of message publish retry attempts, by reason: publish_error, nack, returned or timeout"),
		metric.WithUnit("{retry}"),
	)
	logMetricError(metricPublishRetries, err)

	inst.connectionCreate, err = meter.Int64Counter(
		metricConnectionCreate,
		metric.WithDescription("Number of AMQP connection creation events"),
		metric.WithUnit("{connection}"),
	)
	logMetricError(metricConnectionCreate, err)

	inst.connectionClose, err = meter.Int64Counter(
		metricConnectionClose,
		metric.WithDescription("Number of AMQP connection close events"),
		metric.WithUnit("{connection}"),
	)
	logMetricError(metricConnectionClose, err)

	inst.dialFailures, err = meter.Int64Counter(
		metricConnectionDialFailures,
		metric.WithDescription("Number of failed AMQP connection dials"),
		metric.WithUnit("{failure}"),
	)
	logMetricError(metricConnectionDialFailures, err)

	inst.channelCreate, err = meter.Int64Counter(
		metricChannelCreate,
		metric.WithDescription("Number of AMQP channel creation events"),
		metric.WithUnit("{channel}"),
	)
	logMetricError(metricChannelCreate, err)

	inst.channelClose, err = meter.Int64Counter(
		metricChannelClose,
		metric.WithDescription("Number of AMQP channel close events"),
		metric.WithUnit("{channel}"),
	)
	logMetricError(metricChannelClose, err)

	inst.settlementTotal, err = meter.Int64Counter(
		metricSettlementTotal,
		metric.WithDescription("Number of consume-lane settlement outcomes"),
		metric.WithUnit("{settlement}"),
	)
	logMetricError(metricSettlementTotal, err)

	return inst
}

// RecordAMQPPublishMetrics records OpenTelemetry metrics for an AMQP publish operation.
// This function is called after a publish attempt to emit metrics about the operation.
//
// Parameters:
//   - ctx: Context for metrics recording
//   - exchange: The AMQP exchange name (empty string for default exchange)
//   - routingKey: The routing key used for message delivery
//   - duration: Time taken for the publish operation
//   - err: Error if the operation failed, nil if successful
//
// Metrics recorded:
// - messaging.client.operation.duration: Histogram of operation durations in seconds
// - messaging.client.sent.messages: Counter of messages sent (incremented on success)
//
// The function is non-blocking and handles errors gracefully - metric recording failures
// will not impact messaging operation execution.
func RecordAMQPPublishMetrics(ctx context.Context, exchange, routingKey string, duration time.Duration, err error) {
	inst := amqpMetrics.Get()

	// Format destination name per OTel RabbitMQ convention (producer format)
	destination := formatDestinationName(exchange, routingKey, "")
	errorType := extractErrorType(err)

	// Common attributes for metrics
	commonAttrs := []attribute.KeyValue{
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
		attribute.String(attrMessagingOperation, operationPublish),
		attribute.String(attrMessagingDestination, destination),
	}

	// Add granular attributes for filtering
	if exchange != "" {
		commonAttrs = append(commonAttrs, attribute.String(attrMessagingRabbitMQExchange, exchange))
	}
	if routingKey != "" {
		commonAttrs = append(commonAttrs, attribute.String(attrMessagingRabbitMQRoutingKey, routingKey))
	}

	if errorType != "" {
		commonAttrs = append(commonAttrs, attribute.String(attrErrorType, errorType))
	}

	attrSet := metric.WithAttributes(commonAttrs...)

	// Record duration histogram (in seconds)
	if inst.operationDuration != nil {
		inst.operationDuration.Record(ctx, duration.Seconds(), attrSet)
	}

	// Record sent messages counter (only on success)
	if inst.messagesSent != nil && err == nil {
		inst.messagesSent.Add(ctx, 1, attrSet)
	}
}

// ConsumeAttributes identifies one consumed message on the receive instruments.
// A lane builds it once per message through AMQPConsumeAttributes or
// StreamConsumeAttributes; the lane's consume path decides when it is recorded.
type ConsumeAttributes struct {
	destination string
	exchange    string
	routingKey  string
	queue       string
}

// AMQPConsumeAttributes identifies a classic-lane delivery: the OTel RabbitMQ
// consumer destination plus the granular fields metric queries filter on.
func AMQPConsumeAttributes(exchange, routingKey, queue string) ConsumeAttributes {
	return ConsumeAttributes{
		destination: formatDestinationName(exchange, routingKey, queue),
		exchange:    exchange,
		routingKey:  routingKey,
		queue:       queue,
	}
}

// StreamConsumeAttributes identifies a streams-lane delivery. The stream itself
// is the destination: the stream protocol routes to a stream directly, so there
// is no exchange and no routing key to attribute.
func StreamConsumeAttributes(streamName string) ConsumeAttributes {
	return ConsumeAttributes{destination: streamName}
}

// slice renders the bundle plus the outcome as metric attributes. A granular
// field the message did not carry is omitted rather than reported empty.
func (a ConsumeAttributes) slice(err error) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 7)
	attrs = append(attrs,
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
		attribute.String(attrMessagingOperation, operationReceive),
		attribute.String(attrMessagingDestination, a.destination),
	)
	if a.exchange != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQExchange, a.exchange))
	}
	if a.routingKey != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQRoutingKey, a.routingKey))
	}
	if a.queue != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQQueue, a.queue))
	}
	if errorType := extractErrorType(err); errorType != "" {
		attrs = append(attrs, attribute.String(attrErrorType, errorType))
	}
	return attrs
}

// streamPublishAttributes assembles the attribute set for a stream-protocol
// publish. The stream itself is the destination, so there is no exchange and no
// routing key to attribute.
func streamPublishAttributes(streamName string, err error) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 4)
	attrs = append(attrs,
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
		attribute.String(attrMessagingOperation, operationPublish),
		attribute.String(attrMessagingDestination, streamName),
	)
	if errorType := extractErrorType(err); errorType != "" {
		attrs = append(attrs, attribute.String(attrErrorType, errorType))
	}
	return attrs
}

// RecordConsume records one finished delivery on the receive instruments both
// messaging lanes share: the duration histogram, and the consumed counter,
// which increments regardless of the outcome — the message WAS consumed —
// with error.type separating the failures.
//
// Each lane's consume path calls this exactly once per message, at completion.
func RecordConsume(ctx context.Context, attrs ConsumeAttributes, duration time.Duration, err error) {
	inst := amqpMetrics.Get()
	attrSet := metric.WithAttributes(attrs.slice(err)...)

	if inst.operationDuration != nil && duration > 0 {
		inst.operationDuration.Record(ctx, duration.Seconds(), attrSet)
	}
	if inst.messagesConsumed != nil {
		inst.messagesConsumed.Add(ctx, 1, attrSet)
	}
}

// RecordStreamPublish records the metrics for one native stream-protocol
// publish, reusing the AMQP publish instruments so both messaging lanes report
// under the same names.
//
// Like the AMQP lane, the sent counter increments only once the publish
// succeeded — here that means the broker confirmed it.
func RecordStreamPublish(ctx context.Context, streamName string, duration time.Duration, err error) {
	inst := amqpMetrics.Get()
	attrSet := metric.WithAttributes(streamPublishAttributes(streamName, err)...)

	if inst.operationDuration != nil && duration > 0 {
		inst.operationDuration.Record(ctx, duration.Seconds(), attrSet)
	}
	if inst.messagesSent != nil && err == nil {
		inst.messagesSent.Add(ctx, 1, attrSet)
	}
}

// RecordPublishRetry records a publish retry attempt in the retry counter.
// This is called each time a publish operation is retried after a publish error,
// a broker NACK, a Mandatory publish the broker returned as unroutable, or a
// confirmation timeout.
//
// Parameters:
//   - ctx: Context for metrics recording
//   - exchange: The AMQP exchange name (empty string for default exchange)
//   - routingKey: The routing key used for message delivery
//   - reason: The reason for the retry: "publish_error", "nack", "returned" or "timeout"
func RecordPublishRetry(ctx context.Context, exchange, routingKey, reason string) {
	retries := amqpMetrics.Get().publishRetries
	if retries == nil {
		return
	}

	// Format destination name per OTel RabbitMQ convention (producer format)
	destination := formatDestinationName(exchange, routingKey, "")

	// Attributes for retry metric
	attrs := []attribute.KeyValue{
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
		attribute.String(attrMessagingDestination, destination),
		attribute.String(attrRetryReason, reason),
	}

	// Add granular attributes for filtering
	if exchange != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQExchange, exchange))
	}
	if routingKey != "" {
		attrs = append(attrs, attribute.String(attrMessagingRabbitMQRoutingKey, routingKey))
	}

	retries.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// lifecycleKind selects the counter pair recordLifecycleEvent records on.
type lifecycleKind int

const (
	lifecycleConnection lifecycleKind = iota
	lifecycleChannel
)

// recordLifecycleEvent records a connection or channel lifecycle event on the
// counters bound to the installed provider.
func recordLifecycleEvent(eventType string, err error, kind lifecycleKind) {
	inst := amqpMetrics.Get()
	createCounter, closeCounter := inst.channelCreate, inst.channelClose
	if kind == lifecycleConnection {
		createCounter, closeCounter = inst.connectionCreate, inst.connectionClose
	}

	errorType := extractErrorType(err)

	// Attributes for lifecycle event
	attrs := []attribute.KeyValue{
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
	}

	// Add error type if present (for close events)
	if errorType != "" {
		attrs = append(attrs, attribute.String(attrErrorType, errorType))
	}

	// Record appropriate counter
	ctx := context.Background()
	if eventType == "create" && createCounter != nil {
		createCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
	} else if eventType == "close" && closeCounter != nil {
		closeCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
}

// RecordConnectionEvent records AMQP connection lifecycle events.
// eventType should be "create" or "close".
func RecordConnectionEvent(eventType string, err error) {
	recordLifecycleEvent(eventType, err, lifecycleConnection)
}

// WarmMeter binds the instruments to the installed MeterProvider, re-binding
// them when another provider was installed since the last bind. A recorder that
// must not bind them itself (RecordDialFailure) relies on its owner calling this
// first.
func WarmMeter() { amqpMetrics.Get() }

// DialFailureUnknown is the reason of a dial failure the broker gave no reply code for.
const DialFailureUnknown = "unknown"

// RecordDialFailure counts one failed AMQP dial. reason is the caller's bounded
// label: an AMQP reply code or DialFailureUnknown. The attribute set is exactly
// {messaging.system, failure.reason}: a tenant or a URL would be unbounded, and
// the URL carries credentials.
//
// It runs on the client's reconnect goroutine, which can outlive whatever started
// it, so like RecordSettlement it never binds the meter: the client constructor
// does that (WarmMeter) before the goroutine exists, and this records on the
// instruments bound last.
func RecordDialFailure(reason string) {
	inst, ok := amqpMetrics.Bound()
	if !ok || inst.dialFailures == nil {
		return
	}
	counter := inst.dialFailures
	counter.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String(attrMessagingSystem, messagingSystemRabbitMQ),
		attribute.String(attrFailureReason, reason),
	))
}

// RecordChannelEvent records AMQP channel lifecycle events.
// eventType should be "create" or "close".
func RecordChannelEvent(eventType string, err error) {
	recordLifecycleEvent(eventType, err, lifecycleChannel)
}

// RecordSettlement records one settle result after the lane's ack, nack, or
// offset-commit call returns. A non-nil err records outcome=failed; otherwise
// successOutcome is recorded. Attributes are exactly {lane, outcome}.
//
// It never binds the meter: the consume path binds it first (RecordConsume runs
// before the lane settles), and this records on the instruments bound last.
func RecordSettlement(lane, successOutcome string, err error) {
	inst, ok := amqpMetrics.Bound()
	if !ok || inst.settlementTotal == nil {
		return
	}
	counter := inst.settlementTotal
	outcome := successOutcome
	if err != nil {
		outcome = OutcomeFailed
	}
	counter.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String(attrLane, lane),
		attribute.String(attrOutcome, outcome),
	))
}
