package tracking

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gaborage/go-bricks/internal/otelbind/bindtest"
	obtest "github.com/gaborage/go-bricks/observability/testing"
)

const (
	testExchange   = "test.exchange"
	testRoutingKey = "test.key"
	testQueueName  = "test-queue"
	testStreamName = "test-stream"
)

func TestNewAMQPInstrumentsCreatesEveryInstrument(t *testing.T) {
	inst := newAMQPInstruments(obtest.NewTestMeterProvider().Meter(amqpMeterName))

	assert.NotNil(t, inst.operationDuration, "Operation duration histogram should be initialized")
	assert.NotNil(t, inst.messagesSent, "Messages sent counter should be initialized")
	assert.NotNil(t, inst.messagesConsumed, "Messages consumed counter should be initialized")
	assert.NotNil(t, inst.publishRetries, "Publish retries counter should be initialized")
	assert.NotNil(t, inst.connectionCreate, "Connection create counter should be initialized")
	assert.NotNil(t, inst.connectionClose, "Connection close counter should be initialized")
	assert.NotNil(t, inst.dialFailures, "Dial failures counter should be initialized")
	assert.NotNil(t, inst.channelCreate, "Channel create counter should be initialized")
	assert.NotNil(t, inst.channelClose, "Channel close counter should be initialized")
	assert.NotNil(t, inst.settlementTotal, "Settlement total counter should be initialized")
}

func TestRecordAMQPPublishMetricsSuccess(t *testing.T) {
	mp := setupMeter(t)

	ctx := context.Background()
	duration := 150 * time.Millisecond

	// Record successful publish metrics
	RecordAMQPPublishMetrics(ctx, testExchange, testRoutingKey, duration, nil)

	// Collect metrics
	rm := mp.Collect(t)

	// Assert operation duration histogram
	obtest.AssertMetricExists(t, rm, metricOperationDuration)
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)

	// Verify histogram has data
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok, "Duration metric should be a histogram")
	require.NotEmpty(t, histData.DataPoints, "Duration histogram should have data points")

	// Verify duration value is in seconds
	dp := histData.DataPoints[0]
	assert.InDelta(t, 0.15, dp.Sum, 0.01, "Duration should be ~0.15 seconds")
	assert.Equal(t, uint64(1), dp.Count, "Should have 1 recorded duration")

	// Verify attributes
	attrs := dp.Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrMessagingSystem, messagingSystemRabbitMQ)
	assertHasAttribute(t, attrs, attrMessagingOperation, operationPublish)
	assertHasAttribute(t, attrs, attrMessagingDestination, "test.exchange:test.key")
	assertHasAttribute(t, attrs, attrMessagingRabbitMQExchange, "test.exchange")
	assertHasAttribute(t, attrs, attrMessagingRabbitMQRoutingKey, "test.key")

	// Assert messages sent counter
	obtest.AssertMetricExists(t, rm, metricMessagesSent)
	obtest.AssertMetricValue(t, rm, metricMessagesSent, int64(1))
}

func TestRecordAMQPPublishMetricsFailure(t *testing.T) {
	mp := setupMeter(t)

	ctx := context.Background()
	duration := 50 * time.Millisecond
	testErr := context.Canceled

	// Record failed publish metrics
	RecordAMQPPublishMetrics(ctx, testExchange, testRoutingKey, duration, testErr)

	// Collect metrics
	rm := mp.Collect(t)

	// Assert operation duration histogram (recorded even on failure)
	obtest.AssertMetricExists(t, rm, metricOperationDuration)
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)

	// Verify error.type attribute is present
	histData := durationMetric.Data.(metricdata.Histogram[float64])
	require.NotEmpty(t, histData.DataPoints)
	attrs := histData.DataPoints[0].Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrErrorType, "context.Canceled")

	// Assert messages sent counter is NOT incremented (failure case)
	sentMetric := obtest.FindMetric(rm, metricMessagesSent)
	if sentMetric != nil {
		// If the metric exists, verify it's 0
		sumData := sentMetric.Data.(metricdata.Sum[int64])
		if len(sumData.DataPoints) > 0 {
			assert.Equal(t, int64(0), sumData.DataPoints[0].Value, "Messages sent should be 0 on failure")
		}
	}
}

func TestRecordAMQPPublishMetricsDefaultExchange(t *testing.T) {
	mp := setupMeter(t)

	ctx := context.Background()
	exchange := "" // Default exchange
	routingKey := "my-queue"
	duration := 10 * time.Millisecond

	// Record publish metrics
	RecordAMQPPublishMetrics(ctx, exchange, routingKey, duration, nil)

	// Collect metrics
	rm := mp.Collect(t)

	// Assert destination name format for default exchange
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)

	histData := durationMetric.Data.(metricdata.Histogram[float64])
	require.NotEmpty(t, histData.DataPoints)
	attrs := histData.DataPoints[0].Attributes.ToSlice()

	assertHasAttribute(t, attrs, attrMessagingDestination, ":my-queue")
}

func TestRecordPublishRetry(t *testing.T) {
	mp := setupMeter(t)

	ctx := context.Background()

	// Record different retry reasons
	RecordPublishRetry(ctx, testExchange, testRoutingKey, "nack")
	RecordPublishRetry(ctx, testExchange, testRoutingKey, "timeout")
	RecordPublishRetry(ctx, testExchange, testRoutingKey, "publish_error")

	// Collect metrics
	rm := mp.Collect(t)

	// Assert retry counter exists
	obtest.AssertMetricExists(t, rm, metricPublishRetries)
	retryMetric := obtest.FindMetric(rm, metricPublishRetries)
	require.NotNil(t, retryMetric)

	// Verify total retry count
	sumData := retryMetric.Data.(metricdata.Sum[int64])
	totalRetries := int64(0)
	for _, dp := range sumData.DataPoints {
		totalRetries += dp.Value
	}
	assert.Equal(t, int64(3), totalRetries, "Should have 3 total retries")

	// Verify retry reasons are recorded as attributes
	reasonsFound := make(map[string]bool)
	for _, dp := range sumData.DataPoints {
		attrs := dp.Attributes.ToSlice()
		for _, attr := range attrs {
			if attr.Key == attrRetryReason {
				reasonsFound[attr.Value.AsString()] = true
			}
		}
	}
	assert.True(t, reasonsFound["nack"], "Should have nack retry reason")
	assert.True(t, reasonsFound["timeout"], "Should have timeout retry reason")
	assert.True(t, reasonsFound["publish_error"], "Should have publish_error retry reason")
}

func TestRecordConnectionEvent(t *testing.T) {
	mp := setupMeter(t)

	// Record connection create
	RecordConnectionEvent("create", nil)

	// Record connection close (with error)
	RecordConnectionEvent("close", context.Canceled)

	// Collect metrics
	rm := mp.Collect(t)

	// Assert connection create counter
	obtest.AssertMetricExists(t, rm, metricConnectionCreate)
	obtest.AssertMetricValue(t, rm, metricConnectionCreate, int64(1))

	// Assert connection close counter
	obtest.AssertMetricExists(t, rm, metricConnectionClose)
	obtest.AssertMetricValue(t, rm, metricConnectionClose, int64(1))

	// Verify error.type attribute on close event
	closeMetric := obtest.FindMetric(rm, metricConnectionClose)
	require.NotNil(t, closeMetric)
	sumData := closeMetric.Data.(metricdata.Sum[int64])
	require.NotEmpty(t, sumData.DataPoints)
	attrs := sumData.DataPoints[0].Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrErrorType, "context.Canceled")
}

func TestRecordDialFailure(t *testing.T) {
	mp := setupMeter(t)

	RecordDialFailure("530")
	RecordDialFailure("530")
	RecordDialFailure("unknown")

	rm := mp.Collect(t)
	m := obtest.FindMetric(rm, metricConnectionDialFailures)
	require.NotNil(t, m)
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	byReason := map[string]int64{}
	for _, dp := range sum.DataPoints {
		attrs := dp.Attributes.ToSlice()
		assertHasAttribute(t, attrs, attrMessagingSystem, messagingSystemRabbitMQ)
		require.Len(t, attrs, 2, "a dial failure carries the system and the reason only: no tenant, no URL")
		reason, present := dp.Attributes.Value("failure.reason")
		require.True(t, present)
		byReason[reason.AsString()] = dp.Value
	}
	assert.Equal(t, map[string]int64{"530": 2, "unknown": 1}, byReason)
	assert.Zero(t, counterValue(t, rm, metricConnectionCreate), "a dial failure is not a connection create")
	assert.Zero(t, counterValue(t, rm, metricConnectionClose), "a dial failure is not a connection close")
}

// The recorder runs on a goroutine that can outlive its starter, so it never
// binds the meter itself: WarmMeter, called by the client constructor, does, and
// re-binds it to a provider installed since.
func TestRecordDialFailureCountsOnceTheMeterIsWarm(t *testing.T) {
	mp := coldMeter(t)

	RecordDialFailure("unknown")
	assert.Zero(t, counterValue(t, mp.Collect(t), metricConnectionDialFailures), "a meter bound elsewhere records nothing here")

	WarmMeter()
	RecordDialFailure("unknown")

	assert.Equal(t, int64(1), counterValue(t, mp.Collect(t), metricConnectionDialFailures))
}

func TestRecordChannelEvent(t *testing.T) {
	mp := setupMeter(t)

	// Record channel create
	RecordChannelEvent("create", nil)

	// Record channel close (no error)
	RecordChannelEvent("close", nil)

	// Collect metrics
	rm := mp.Collect(t)

	// Assert channel create counter
	obtest.AssertMetricExists(t, rm, metricChannelCreate)
	obtest.AssertMetricValue(t, rm, metricChannelCreate, int64(1))

	// Assert channel close counter
	obtest.AssertMetricExists(t, rm, metricChannelClose)
	obtest.AssertMetricValue(t, rm, metricChannelClose, int64(1))
}

// coldMeter binds the meter to a throwaway provider and then installs a test
// provider, so the first recorder call that binds must re-bind before it records.
func coldMeter(t *testing.T) *obtest.TestMeterProvider {
	t.Helper()
	obtest.InstallTestMeterProvider(t)
	WarmMeter()
	return obtest.InstallTestMeterProvider(t)
}

// counterValue sums an int64 counter's data points, 0 when it never recorded.
func counterValue(t *testing.T, rm metricdata.ResourceMetrics, name string) int64 {
	t.Helper()
	m := obtest.FindMetric(rm, name)
	if m == nil {
		return 0
	}
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok, "%s is not an int64 sum", name)
	var total int64
	for _, dp := range sum.DataPoints {
		total += dp.Value
	}
	return total
}

func TestRecordConnectionEventCountsFirstEventOnColdMeter(t *testing.T) {
	mp := coldMeter(t)

	RecordConnectionEvent("create", nil)

	assert.Equal(t, int64(1), counterValue(t, mp.Collect(t), metricConnectionCreate))
}

func TestRecordChannelEventCountsFirstEventOnColdMeter(t *testing.T) {
	mp := coldMeter(t)

	RecordChannelEvent("create", nil)

	assert.Equal(t, int64(1), counterValue(t, mp.Collect(t), metricChannelCreate))
}

func TestRecordConnectionEventDoesNotRaceForeignMeterInit(t *testing.T) {
	mp := coldMeter(t)

	// The delay is the only ordering between the workers: any sync edge from
	// the re-binding goroutine to the reader would hide the race from -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		time.Sleep(100 * time.Millisecond)
		RecordConnectionEvent("create", nil)
	}()
	go func() {
		defer wg.Done()
		RecordAMQPPublishMetrics(context.Background(), testExchange, testRoutingKey, time.Millisecond, nil)
	}()
	wg.Wait()

	assert.Equal(t, int64(1), counterValue(t, mp.Collect(t), metricConnectionCreate))
}

func TestRecordConnectionEventConcurrentColdCreatesAllCounted(t *testing.T) {
	const n = 32
	mp := coldMeter(t)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			<-start
			RecordConnectionEvent("create", nil)
		}()
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int64(n), counterValue(t, mp.Collect(t), metricConnectionCreate))
}

func TestHistogramBucketBoundaries(t *testing.T) {
	mp := setupMeter(t)

	ctx := context.Background()
	exchange := "test"
	routingKey := "key"

	// Record various durations to test bucket boundaries
	testDurations := []time.Duration{
		1 * time.Millisecond,   // 0.001s - should fall in first bucket
		50 * time.Millisecond,  // 0.05s
		500 * time.Millisecond, // 0.5s
		2 * time.Second,        // 2s
		5 * time.Second,        // 5s
	}

	for _, d := range testDurations {
		RecordAMQPPublishMetrics(ctx, exchange, routingKey, d, nil)
	}

	// Collect metrics
	rm := mp.Collect(t)

	// Verify histogram exists and has correct number of recordings
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)

	histData := durationMetric.Data.(metricdata.Histogram[float64])
	require.NotEmpty(t, histData.DataPoints)

	// Verify bucket boundaries match OTel semconv
	expectedBounds := []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10}
	assert.Equal(t, expectedBounds, histData.DataPoints[0].Bounds, "Histogram bucket boundaries should match OTel semconv")

	// Verify count of recorded durations
	assert.Equal(t, uint64(len(testDurations)), histData.DataPoints[0].Count, "Should have recorded all durations")
}

// Helper function to assert attribute value in attribute slice
func assertHasAttribute(t *testing.T, attrs []attribute.KeyValue, key, expectedValue string) {
	t.Helper()
	for _, attr := range attrs {
		if string(attr.Key) == key {
			assert.Equal(t, expectedValue, attr.Value.AsString(), "Attribute %s should have value %s", key, expectedValue)
			return
		}
	}
	t.Errorf("Attribute %s not found", key)
}

// setupMeter installs a fresh meter provider and binds the instruments to it.
func setupMeter(t *testing.T) *obtest.TestMeterProvider {
	t.Helper()
	prev := otel.GetMeterProvider()
	mp := obtest.NewTestMeterProvider()
	otel.SetMeterProvider(mp)
	WarmMeter()
	t.Cleanup(func() {
		// no Shutdown: the first-installed provider is otel's permanent delegate (internal/global/state.go sync.Once, #1093)
		otel.SetMeterProvider(prev)
	})
	return mp
}

func TestRecordConsumeCarriesAMQPAttributes(t *testing.T) {
	mp := setupMeter(t)

	RecordConsume(context.Background(), AMQPConsumeAttributes(testExchange, testRoutingKey, testQueueName), 25*time.Millisecond, nil)

	rm := mp.Collect(t)

	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histData.DataPoints, 1)

	attrs := histData.DataPoints[0].Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrMessagingSystem, messagingSystemRabbitMQ)
	assertHasAttribute(t, attrs, attrMessagingOperation, operationReceive)
	assertHasAttribute(t, attrs, attrMessagingDestination, "test.exchange:test.key:test-queue")
	assertHasAttribute(t, attrs, attrMessagingRabbitMQExchange, testExchange)
	assertHasAttribute(t, attrs, attrMessagingRabbitMQRoutingKey, testRoutingKey)
	assertHasAttribute(t, attrs, attrMessagingRabbitMQQueue, testQueueName)
	assertAttributeAbsent(t, attrs, attrErrorType)

	obtest.AssertMetricValue(t, rm, metricMessagesConsumed, int64(1))
}

func TestRecordConsumeOmitsTheGranularAttributesTheDeliveryDidNotCarry(t *testing.T) {
	mp := setupMeter(t)

	// The default exchange with no routing key: only the queue identifies it.
	RecordConsume(context.Background(), AMQPConsumeAttributes("", "", testQueueName), time.Millisecond, nil)

	rm := mp.Collect(t)
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histData.DataPoints, 1)

	attrs := histData.DataPoints[0].Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrMessagingDestination, "::test-queue")
	assertHasAttribute(t, attrs, attrMessagingRabbitMQQueue, testQueueName)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQExchange)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQRoutingKey)
}

func TestRecordConsumeUsesTheStreamAsItsOwnDestination(t *testing.T) {
	mp := setupMeter(t)

	RecordConsume(context.Background(), StreamConsumeAttributes(testStreamName), 15*time.Millisecond, nil)

	rm := mp.Collect(t)
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histData.DataPoints, 1)

	// The stream protocol routes to a stream directly: no exchange, no routing
	// key, no queue to attribute.
	attrs := histData.DataPoints[0].Attributes.ToSlice()
	assertHasAttribute(t, attrs, attrMessagingSystem, messagingSystemRabbitMQ)
	assertHasAttribute(t, attrs, attrMessagingOperation, operationReceive)
	assertHasAttribute(t, attrs, attrMessagingDestination, testStreamName)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQExchange)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQRoutingKey)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQQueue)

	obtest.AssertMetricValue(t, rm, metricMessagesConsumed, int64(1))
}

func TestRecordConsumeCountsAFailedDeliveryWithItsErrorType(t *testing.T) {
	mp := setupMeter(t)

	RecordConsume(context.Background(), StreamConsumeAttributes(testStreamName), 5*time.Millisecond, errors.New("handler failed"))

	rm := mp.Collect(t)

	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histData.DataPoints, 1)
	assertHasAttribute(t, histData.DataPoints[0].Attributes.ToSlice(), attrErrorType, "*errors.errorString")

	// The message WAS consumed regardless of how its handler ended; error.type
	// is what separates the failures on the counter.
	consumed := obtest.FindMetric(rm, metricMessagesConsumed)
	require.NotNil(t, consumed)
	sumData, ok := consumed.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	require.Len(t, sumData.DataPoints, 1)
	assert.Equal(t, int64(1), sumData.DataPoints[0].Value)
	assertHasAttribute(t, sumData.DataPoints[0].Attributes.ToSlice(), attrErrorType, "*errors.errorString")
}

func TestRecordConsumeZeroDurationSkipsHistogram(t *testing.T) {
	mp := setupMeter(t)

	RecordConsume(context.Background(), StreamConsumeAttributes(testStreamName), 0, nil)

	rm := mp.Collect(t)

	assert.Nil(t, obtest.FindMetric(rm, metricOperationDuration), "zero duration records no histogram sample")
	obtest.AssertMetricValue(t, rm, metricMessagesConsumed, int64(1))
}

// assertAttributeAbsent asserts that no attribute with the given key was recorded.
func assertAttributeAbsent(t *testing.T, attrs []attribute.KeyValue, key string) {
	t.Helper()
	for _, attr := range attrs {
		if string(attr.Key) == key {
			t.Errorf("Attribute %s should be absent, got %q", key, attr.Value.AsString())
		}
	}
}

func TestRecordStreamPublishSuccess(t *testing.T) {
	mp := setupMeter(t)

	RecordStreamPublish(context.Background(), testStreamName, 12*time.Millisecond, nil)

	rm := mp.Collect(t)

	obtest.AssertMetricExists(t, rm, metricOperationDuration)
	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)

	histData := durationMetric.Data.(metricdata.Histogram[float64])
	require.NotEmpty(t, histData.DataPoints)
	attrs := histData.DataPoints[0].Attributes.ToSlice()

	assertHasAttribute(t, attrs, attrMessagingSystem, messagingSystemRabbitMQ)
	assertHasAttribute(t, attrs, attrMessagingOperation, operationPublish)
	assertHasAttribute(t, attrs, attrMessagingDestination, testStreamName)
	assertAttributeAbsent(t, attrs, attrErrorType)
	// The stream protocol has no exchange and no routing key to attribute.
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQExchange)
	assertAttributeAbsent(t, attrs, attrMessagingRabbitMQRoutingKey)

	obtest.AssertMetricValue(t, rm, metricMessagesSent, int64(1))
}

// TestRecordStreamPublishFailureIsNotCounted mirrors the AMQP lane: a publish that
// failed is timed but never counted as sent.
func TestRecordStreamPublishFailureIsNotCounted(t *testing.T) {
	mp := setupMeter(t)

	RecordStreamPublish(context.Background(), testStreamName, 7*time.Millisecond, errors.New("not confirmed"))

	rm := mp.Collect(t)

	durationMetric := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, durationMetric)
	histData := durationMetric.Data.(metricdata.Histogram[float64])
	require.NotEmpty(t, histData.DataPoints)
	assertHasAttribute(t, histData.DataPoints[0].Attributes.ToSlice(), attrErrorType, "*errors.errorString")

	assert.Nil(t, obtest.FindMetric(rm, metricMessagesSent), "an unconfirmed publish is never counted as sent")
}

func TestRecordStreamPublishZeroDurationSkipsHistogram(t *testing.T) {
	mp := setupMeter(t)

	RecordStreamPublish(context.Background(), testStreamName, 0, nil)

	rm := mp.Collect(t)

	assert.Nil(t, obtest.FindMetric(rm, metricOperationDuration), "zero duration records no histogram sample")
	obtest.AssertMetricValue(t, rm, metricMessagesSent, int64(1))
}

func TestRecordSettlementPinsLaneAndOutcome(t *testing.T) {
	tests := []struct {
		name           string
		lane           string
		successOutcome string
		err            error
		wantOutcome    string
	}{
		{name: "classic_acked", lane: LaneClassic, successOutcome: OutcomeAcked, wantOutcome: OutcomeAcked},
		{name: "classic_nacked", lane: LaneClassic, successOutcome: OutcomeNacked, wantOutcome: OutcomeNacked},
		{name: "classic_failed", lane: LaneClassic, successOutcome: OutcomeAcked, err: errors.New("ack failed"), wantOutcome: OutcomeFailed},
		{name: "streams_committed", lane: LaneStreams, successOutcome: OutcomeCommitted, wantOutcome: OutcomeCommitted},
		{name: "streams_failed", lane: LaneStreams, successOutcome: OutcomeCommitted, err: errors.New("store failed"), wantOutcome: OutcomeFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mp := setupMeter(t)
			RecordSettlement(tt.lane, tt.successOutcome, tt.err)

			rm := mp.Collect(t)
			obtest.AssertMetricExists(t, rm, metricSettlementTotal)
			assertExactlyLaneAndOutcome(t, settlementAttrs(t, rm), tt.lane, tt.wantOutcome)
		})
	}
}

func TestRecordSettlementAttributeSetIsExactlyLaneAndOutcome(t *testing.T) {
	mp := setupMeter(t)
	RecordSettlement(LaneClassic, OutcomeNacked, nil)

	attrs := settlementAttrs(t, mp.Collect(t))
	require.Len(t, attrs, 2, "settlement carries only lane and outcome")
	assertExactlyLaneAndOutcome(t, attrs, LaneClassic, OutcomeNacked)
}

func settlementAttrs(t *testing.T, rm metricdata.ResourceMetrics) []attribute.KeyValue {
	t.Helper()
	m := obtest.FindMetric(rm, metricSettlementTotal)
	require.NotNil(t, m)
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	require.Len(t, sum.DataPoints, 1)
	assert.Equal(t, int64(1), sum.DataPoints[0].Value)
	return sum.DataPoints[0].Attributes.ToSlice()
}

func assertExactlyLaneAndOutcome(t *testing.T, attrs []attribute.KeyValue, lane, outcome string) {
	t.Helper()
	got := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		got[string(attr.Key)] = attr.Value.AsString()
	}
	assert.Equal(t, map[string]string{attrLane: lane, attrOutcome: outcome}, got)
}

func TestRecordersFollowProviderSwap(t *testing.T) {
	sw := bindtest.NewMeterSwap(t)
	record := func() {
		RecordAMQPPublishMetrics(context.Background(), testExchange, testRoutingKey, time.Millisecond, nil)
		RecordConsume(context.Background(), AMQPConsumeAttributes(testExchange, testRoutingKey, testQueueName), time.Millisecond, nil)
		RecordStreamPublish(context.Background(), testStreamName, time.Millisecond, nil)
		RecordPublishRetry(context.Background(), testExchange, testRoutingKey, "nack")
		RecordConnectionEvent("create", nil)
		RecordChannelEvent("create", nil)
		RecordSettlement(LaneClassic, OutcomeAcked, nil)
		RecordDialFailure(DialFailureUnknown)
	}

	record()
	assertRecorded(t, sw.First.Collect(t))

	sw.Swap(t)
	record()
	assertRecorded(t, sw.Second.Collect(t))
}

func assertRecorded(t *testing.T, rm metricdata.ResourceMetrics) {
	t.Helper()
	duration := obtest.FindMetric(rm, metricOperationDuration)
	require.NotNil(t, duration)
	hist, ok := duration.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, hist.DataPoints, 3, "no attribute set beyond the three expected")
	counts := make(map[string]uint64, len(hist.DataPoints))
	for _, dp := range hist.DataPoints {
		op, _ := dp.Attributes.Value(attrMessagingOperation)
		dest, _ := dp.Attributes.Value(attrMessagingDestination)
		counts[op.AsString()+" "+dest.AsString()] += dp.Count
	}
	assert.Equal(t, map[string]uint64{
		operationPublish + " " + formatDestinationName(testExchange, testRoutingKey, ""):            1,
		operationReceive + " " + formatDestinationName(testExchange, testRoutingKey, testQueueName): 1,
		operationPublish + " " + testStreamName:                                                     1,
	}, counts, "AMQP publish, consume and stream publish each record once")
	for name, want := range map[string]int64{
		metricMessagesSent:           2,
		metricMessagesConsumed:       1,
		metricPublishRetries:         1,
		metricConnectionCreate:       1,
		metricChannelCreate:          1,
		metricSettlementTotal:        1,
		metricConnectionDialFailures: 1,
	} {
		assert.Equal(t, want, counterValue(t, rm, name), name)
	}
}
