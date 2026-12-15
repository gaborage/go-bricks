package messaging

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/logger"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// =============================================================================
// AMQP Trace Injection Tests
// =============================================================================

func TestAMQPTraceInjectionGeneratesDefaults(t *testing.T) {
	pub := amqp.Publishing{Headers: amqp.Table{}}

	ctx := context.Background()
	// Use centralized trace injection
	accessor := amqpHeaderAccessor{headers: pub.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	// X-Request-ID present and non-empty
	xid, ok := pub.Headers[gobrickstrace.HeaderXRequestID]
	require.True(t, ok)
	xidStr, ok := xid.(string)
	require.True(t, ok)
	assert.NotEmpty(t, xidStr)

	// traceparent present and looks valid-ish
	tp, ok := pub.Headers[gobrickstrace.HeaderTraceParent]
	require.True(t, ok)
	tpStr, ok := tp.(string)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(tpStr, "00-"))
	assert.GreaterOrEqual(t, len(tpStr), 55)

	// tracestate may be empty if not in context
	_, existsTS := pub.Headers[gobrickstrace.HeaderTraceState]
	assert.False(t, existsTS)
}

func TestAMQPTraceInjectionKeepsThePresetTraceParentsRequestID(t *testing.T) {
	pub := amqp.Publishing{Headers: amqp.Table{
		gobrickstrace.HeaderXRequestID:  "preexisting-xid",
		gobrickstrace.HeaderTraceParent: "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01",
		gobrickstrace.HeaderTraceState:  "vendor=foo",
	}}

	ctx := gobrickstrace.WithTraceID(context.Background(), "ctx-trace")
	accessor := amqpHeaderAccessor{headers: pub.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	// The preset traceparent ships with the id and tracestate carried beside it,
	// not the context's id (ADR-189).
	assert.Equal(t, "preexisting-xid", pub.Headers[gobrickstrace.HeaderXRequestID])
	assert.Equal(t, "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01", pub.Headers[gobrickstrace.HeaderTraceParent])
	assert.Equal(t, "vendor=foo", pub.Headers[gobrickstrace.HeaderTraceState])
}

func TestAMQPTraceInjectionOverwritesAPresetRequestIDWithoutItsTraceParent(t *testing.T) {
	pub := amqp.Publishing{Headers: amqp.Table{gobrickstrace.HeaderXRequestID: "preexisting-xid"}}

	gobrickstrace.InjectIntoHeaders(gobrickstrace.WithTraceID(context.Background(), "ctx-trace"), amqpHeaderAccessor{headers: pub.Headers})

	assert.Equal(t, "ctx-trace", pub.Headers[gobrickstrace.HeaderXRequestID])
}

func TestAMQPTraceInjectionPropagatesFromContext(t *testing.T) {
	pub := amqp.Publishing{Headers: amqp.Table{}}

	ctx := gobrickstrace.WithTraceParent(context.Background(), "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01")
	// Use centralized trace injection
	accessor := amqpHeaderAccessor{headers: pub.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	tp, ok := pub.Headers[gobrickstrace.HeaderTraceParent]
	require.True(t, ok)
	assert.Equal(t, "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01", tp)
}

// =============================================================================
// AMQP Trace Extraction Tests
// =============================================================================

func TestAMQPTraceExtractionDerivesFromHeaders(t *testing.T) {
	base := context.Background()
	delivery := &amqp.Delivery{Headers: amqp.Table{
		gobrickstrace.HeaderTraceParent: "00-deadbeefdeadbeefdeadbeefdeadbeef-0123456789abcdef-01",
		// No X-Request-ID to force derive from traceparent
	}}

	// Use centralized trace extraction
	accessor := amqpHeaderAccessor{headers: delivery.Headers}
	ctx := gobrickstrace.ExtractFromHeaders(base, accessor)

	// Should have traceparent in context
	tp, ok := gobrickstrace.ParentFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "00-deadbeefdeadbeefdeadbeefdeadbeef-0123456789abcdef-01", tp)

	// Should derive trace ID from traceparent's trace-id part when X-Request-ID missing
	tid, ok := gobrickstrace.IDFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "deadbeefdeadbeefdeadbeefdeadbeef", tid)
}

func TestAMQPTraceExtractionByteSliceHeaders(t *testing.T) {
	base := context.Background()

	// Test with []byte headers in AMQP delivery
	delivery := &amqp.Delivery{Headers: amqp.Table{
		gobrickstrace.HeaderXRequestID:  []byte("byte-request-id"),
		gobrickstrace.HeaderTraceParent: []byte("00-ffeeddccbbaa9988ffeeddccbbaa9988-9988776655443322-01"),
		gobrickstrace.HeaderTraceState:  []byte("vendor=test"),
	}}

	// Use centralized trace extraction
	accessor := amqpHeaderAccessor{headers: delivery.Headers}
	ctx := gobrickstrace.ExtractFromHeaders(base, accessor)

	// Should successfully extract trace information from byte slice headers
	tid, ok := gobrickstrace.IDFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "byte-request-id", tid)

	tp, ok := gobrickstrace.ParentFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "00-ffeeddccbbaa9988ffeeddccbbaa9988-9988776655443322-01", tp)

	ts, ok := gobrickstrace.StateFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "vendor=test", ts)
}

// =============================================================================
// AMQP Header Hardening Tests
// =============================================================================

func TestAMQPHeaderHardeningVariousTypes(t *testing.T) {
	// Every AMQP field type a caller can put in a header table goes through the
	// real publish preparation rather than a copy of it: the injection must
	// neither panic on them nor drop the caller's own entries.
	pub := (&AMQPClientImpl{}).preparePublishing(
		gobrickstrace.WithTraceID(context.Background(), "context-trace-id"),
		publishOptions{Headers: map[string]any{
			gobrickstrace.HeaderXRequestID:  []byte("byte-array-trace-id"),
			gobrickstrace.HeaderTraceParent: "00-abcdefabcdefabcdefabcdefabcdefab-1234567890123456-01",
			"custom-header":                 42,
			"another-header":                true,
			"nil-header":                    nil,
			"empty-byte-header":             []byte{},
		}},
		[]byte(testMessageBody),
	)

	// The preset traceparent wins, and its []byte id is not a Go string, so the
	// traceparent's own trace-id ships rather than that id or the context's (ADR-189).
	assert.Equal(t, "abcdefabcdefabcdefabcdefabcdefab", pub.Headers[gobrickstrace.HeaderXRequestID])
	assert.Equal(t, "00-abcdefabcdefabcdefabcdefabcdefab-1234567890123456-01", pub.Headers[gobrickstrace.HeaderTraceParent])

	// The caller's own entries survive the injection, whatever their type.
	assert.Equal(t, 42, pub.Headers["custom-header"])
	assert.Equal(t, true, pub.Headers["another-header"])
	assert.Nil(t, pub.Headers["nil-header"])
	assert.Equal(t, []byte{}, pub.Headers["empty-byte-header"])

	// AMQP-specific fields: CorrelationId carries the same id as the header;
	// MessageId is a separate, unique value.
	assert.Equal(t, "abcdefabcdefabcdefabcdefabcdefab", pub.CorrelationId)
	assert.NotEmpty(t, pub.MessageId)
	assert.NotEqual(t, pub.CorrelationId, pub.MessageId)
}

func TestAMQPHeaderAccessorNilSafety(t *testing.T) {
	// A nil table has nowhere to store, so injection must neither panic nor
	// pretend it wrote — the map it used to allocate was never reachable from
	// the delivery or the publishing the accessor was built over.
	nilTable := amqpHeaderAccessor{headers: nil}
	require.NotPanics(t, func() {
		gobrickstrace.InjectIntoHeaders(context.Background(), nilTable)
	})
	assert.Nil(t, nilTable.Get(gobrickstrace.HeaderXRequestID))

	// The table every production caller does build round-trips the injection.
	built := amqpHeaderAccessor{headers: amqp.Table{}}
	gobrickstrace.InjectIntoHeaders(context.Background(), built)
	assert.NotNil(t, built.Get(gobrickstrace.HeaderXRequestID))
}

func TestAmqpHeaderAccessorGet(t *testing.T) {
	tests := []struct {
		name     string
		headers  amqp.Table
		key      string
		expected any
	}{
		{name: "nil_headers", headers: nil, key: testKeyName, expected: nil},
		{name: "empty_headers", headers: amqp.Table{}, key: testKeyName, expected: nil},
		{name: "existing_key", headers: amqp.Table{testKeyName: testValueContent}, key: testKeyName, expected: testValueContent},
		{name: "non_existing_key", headers: amqp.Table{"other-key": "other-value"}, key: testKeyName, expected: nil},
		{name: "multiple_headers", headers: amqp.Table{"key1": "value1", "key2": 42, "key3": true}, key: "key2", expected: 42},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accessor := amqpHeaderAccessor{headers: tt.headers}
			assert.Equal(t, tt.expected, accessor.Get(tt.key))
		})
	}
}

func TestAMQPHeaderHardeningSafeConsumption(t *testing.T) {
	// Test consuming messages with various header value types
	delivery := &amqp.Delivery{
		Headers: amqp.Table{
			// Different types that could cause runtime panics in unsafe implementations
			gobrickstrace.HeaderXRequestID:  []byte("consumed-byte-id"), // []byte header
			gobrickstrace.HeaderTraceParent: "00-deadbeefdeadbeefdeadbeefdeadbeef-fedcba9876543210-01",
			gobrickstrace.HeaderTraceState:  []byte("vendor=test-system"), // []byte tracestate
			"int-value":                     123,                          // integer value
			"float-value":                   45.67,                        // float value
			"bool-value":                    false,                        // boolean value
		},
	}

	// Test safe extraction through centralized trace functions
	accessor := amqpHeaderAccessor{headers: delivery.Headers}
	ctx := gobrickstrace.ExtractFromHeaders(context.Background(), accessor)

	// Verify that all header types were safely processed
	traceID, ok := gobrickstrace.IDFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "consumed-byte-id", traceID)

	traceparent, ok := gobrickstrace.ParentFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "00-deadbeefdeadbeefdeadbeefdeadbeef-fedcba9876543210-01", traceparent)

	tracestate, ok := gobrickstrace.StateFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "vendor=test-system", tracestate)
}

func TestAMQPHeaderHardeningByteSliceInjection(t *testing.T) {
	// Test with []byte headers that should be safely converted
	pub := amqp.Publishing{Headers: amqp.Table{
		gobrickstrace.HeaderXRequestID:  []byte("byte-trace-id"),
		gobrickstrace.HeaderTraceParent: []byte("00-aabbccddeeffaabbccddeeffaabbccdd-1122334455667788-01"),
	}}

	ctx := context.Background()
	// Use centralized trace injection (force mode)
	accessor := amqpHeaderAccessor{headers: pub.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	// Force mode should align trace ID with traceparent
	assert.Equal(t, "aabbccddeeffaabbccddeeffaabbccdd", pub.Headers[gobrickstrace.HeaderXRequestID])
	assert.Equal(t, "00-aabbccddeeffaabbccddeeffaabbccdd-1122334455667788-01", pub.Headers[gobrickstrace.HeaderTraceParent])
}

// =============================================================================
// AMQP Preset Carrier Tests
// =============================================================================

func TestAMQPPresetCarrierRequestID(t *testing.T) {
	// A preset traceparent ships with its own carrier's id: a valid string id
	// beside it, otherwise its trace-id.
	testCases := []struct {
		name            string
		initialTraceID  any // Could be []byte or string
		traceparent     any // Could be []byte or string
		expectedTraceID string
	}{
		{
			name:            "string_headers_with_uuid_trace_id",
			initialTraceID:  "550e8400-e29b-41d4-a716-446655440000",
			traceparent:     "00-fedcbafedcbafedcbafedcbafedcbaaa-1111222233334444-01",
			expectedTraceID: "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name:            "byte_slice_headers",
			initialTraceID:  []byte("byte-trace-id"),
			traceparent:     []byte("00-1a2b3c4d5e6f7a8b1a2b3c4d5e6f7a8b-9876543210abcdef-01"),
			expectedTraceID: "1a2b3c4d5e6f7a8b1a2b3c4d5e6f7a8b",
		},
		{
			name:            "string_id_beside_byte_slice_traceparent",
			initialTraceID:  "ffffffffffffffffffffffffffffffff", // 32-char hex
			traceparent:     []byte("00-1234567890abcdef1234567890abcdef-0123456789abcdef-01"),
			expectedTraceID: "ffffffffffffffffffffffffffffffff",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			pub := amqp.Publishing{
				Headers: amqp.Table{
					gobrickstrace.HeaderXRequestID:  tc.initialTraceID,
					gobrickstrace.HeaderTraceParent: tc.traceparent,
				},
			}

			ctx := context.Background()
			accessor := amqpHeaderAccessor{headers: pub.Headers}
			gobrickstrace.InjectIntoHeaders(ctx, accessor)

			assert.Equal(t, tc.expectedTraceID, pub.Headers[gobrickstrace.HeaderXRequestID])
		})
	}
}

// =============================================================================
// AMQP Centralized Architecture Tests
// =============================================================================

func TestAMQPCentralizedArchitectureExtractAndInject(t *testing.T) {
	// Test that centralized trace functions work correctly with AMQP headers

	// Test injection
	pub := amqp.Publishing{Headers: amqp.Table{}}
	ctx := gobrickstrace.WithTraceID(context.Background(), "test-trace-id")

	accessor := amqpHeaderAccessor{headers: pub.Headers}
	gobrickstrace.InjectIntoHeaders(ctx, accessor)

	// Should have injected headers
	assert.NotEmpty(t, pub.Headers[gobrickstrace.HeaderXRequestID])
	assert.NotEmpty(t, pub.Headers[gobrickstrace.HeaderTraceParent])

	// Test extraction
	delivery := &amqp.Delivery{Headers: amqp.Table{
		gobrickstrace.HeaderXRequestID:  "extracted-id",
		gobrickstrace.HeaderTraceParent: "00-ffeeddccbbaa9988ffeeddccbbaa9988-1122334455667788-01",
	}}

	deliveryAccessor := amqpHeaderAccessor{headers: delivery.Headers}
	extractedCtx := gobrickstrace.ExtractFromHeaders(context.Background(), deliveryAccessor)

	traceID, ok := gobrickstrace.IDFromContext(extractedCtx)
	require.True(t, ok)
	assert.Equal(t, "extracted-id", traceID)

	traceparent, ok := gobrickstrace.ParentFromContext(extractedCtx)
	require.True(t, ok)
	assert.Equal(t, "00-ffeeddccbbaa9988ffeeddccbbaa9988-1122334455667788-01", traceparent)
}

func TestAMQPCentralizedArchitectureConsistentProcessing(t *testing.T) {
	// One accessor now serves both directions: the publish path injects through
	// it and the consume path reads through it as the pipeline's Carrier.
	headers := amqp.Table{
		gobrickstrace.HeaderXRequestID:  []byte("consistency-test-id"),
		gobrickstrace.HeaderTraceParent: []byte("00-abcdef1234567890abcdef1234567890-fedcba0987654321-01"),
		gobrickstrace.HeaderTraceState:  "vendor=consistency",
	}

	// Test client injection
	pubAccessor := amqpHeaderAccessor{headers: make(amqp.Table)}
	gobrickstrace.InjectIntoHeaders(context.Background(), pubAccessor)

	// Test registry extraction
	deliveryAccessor := amqpHeaderAccessor{headers: headers}
	ctx := gobrickstrace.ExtractFromHeaders(context.Background(), deliveryAccessor)

	// Both should use the same safe string conversion and logic
	traceID, ok := gobrickstrace.IDFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "consistency-test-id", traceID)

	// Verify generated headers follow the same patterns
	assert.NotEmpty(t, pubAccessor.headers[gobrickstrace.HeaderXRequestID])
	assert.NotEmpty(t, pubAccessor.headers[gobrickstrace.HeaderTraceParent])
}

// =============================================================================
// Registry AutoAck Guard Tests
// =============================================================================

// stubLogger implements logger.Logger for testing log message capture
type stubLogger struct {
	entries []string
	mu      sync.RWMutex
	// panicOn makes the line carrying exactly that message panic with panicWith,
	// standing in for the consumer logger blowing up mid-statement. Empty disables.
	panicOn   string
	panicWith any
}

// reset clears all log entries safely
func (l *stubLogger) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = nil
}

// getEntries returns a copy of the entries safely
func (l *stubLogger) getEntries() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entriesCopy := make([]string, len(l.entries))
	copy(entriesCopy, l.entries)
	return entriesCopy
}

func (l *stubLogger) Info() logger.LogEvent                     { return &stubEvent{l} }
func (l *stubLogger) Error() logger.LogEvent                    { return &stubEvent{l} }
func (l *stubLogger) Debug() logger.LogEvent                    { return &stubEvent{l} }
func (l *stubLogger) Warn() logger.LogEvent                     { return &stubEvent{l} }
func (l *stubLogger) Fatal() logger.LogEvent                    { return &stubEvent{l} }
func (l *stubLogger) WithContext(_ any) logger.Logger           { return l }
func (l *stubLogger) WithFields(_ map[string]any) logger.Logger { return l }

type stubEvent struct{ l *stubLogger }

func (e *stubEvent) Msg(msg string) {
	e.l.mu.Lock()
	e.l.entries = append(e.l.entries, msg)
	panicOn, panicWith := e.l.panicOn, e.l.panicWith
	e.l.mu.Unlock()
	if panicOn != "" && msg == panicOn {
		panic(panicWith)
	}
}

func (e *stubEvent) Msgf(format string, args ...any) {
	e.l.mu.Lock()
	defer e.l.mu.Unlock()
	e.l.entries = append(e.l.entries, fmt.Sprintf(format, args...))
}
func (e *stubEvent) Err(_ error) logger.LogEvent                   { return e }
func (e *stubEvent) Str(_, _ string) logger.LogEvent               { return e }
func (e *stubEvent) Int(_ string, _ int) logger.LogEvent           { return e }
func (e *stubEvent) Int64(_ string, _ int64) logger.LogEvent       { return e }
func (e *stubEvent) Uint64(_ string, _ uint64) logger.LogEvent     { return e }
func (e *stubEvent) Dur(_ string, _ time.Duration) logger.LogEvent { return e }
func (e *stubEvent) Interface(_ string, _ any) logger.LogEvent     { return e }
func (e *stubEvent) Bytes(_ string, _ []byte) logger.LogEvent      { return e }
func (e *stubEvent) Bool(_ string, _ bool) logger.LogEvent         { return e }
func (e *stubEvent) Enabled() bool                                 { return true }

// testHandler is a MessageHandler that returns a configured error
type testHandler struct{ retErr error }

func (h *testHandler) Handle(_ context.Context, _ *amqp.Delivery) error { return h.retErr }
func (h *testHandler) EventType() string                                { return "test" }

// Test helper functions for robust log message checking
func containsAckFailure(entries []string) bool {
	for _, entry := range entries {
		if strings.Contains(entry, "Failed to ack") {
			return true
		}
	}
	return false
}

func containsNackFailure(entries []string) bool {
	for _, entry := range entries {
		if strings.Contains(entry, "Failed to nack") {
			return true
		}
	}
	return false
}

func TestRegistryProcessMessageAutoAckGuard(t *testing.T) {
	// Set up a registry with stub logger
	l := &stubLogger{}
	reg := &Registry{logger: l}

	// Delivery without initialized channel will cause Ack/Nack to return error if called
	delivery := amqp.Delivery{}

	t.Run("AutoAck=true success does not ack", func(t *testing.T) {
		l.reset()
		cons := &ConsumerDeclaration{AutoAck: true, Handler: &testHandler{retErr: nil}}
		reg.processMessage(context.Background(), cons, &delivery, l)
		// Should not attempt ack; check absence of ack error log message
		entries := l.getEntries()
		assert.False(t, containsAckFailure(entries), "Expected no ack failure messages")
	})

	t.Run("AutoAck=true error does not nack", func(t *testing.T) {
		l.reset()
		cons := &ConsumerDeclaration{AutoAck: true, Handler: &testHandler{retErr: assert.AnError}}
		reg.processMessage(context.Background(), cons, &delivery, l)
		// Should not attempt nack; check absence of nack error log message
		entries := l.getEntries()
		assert.False(t, containsNackFailure(entries), "Expected no nack failure messages")
	})

	t.Run("AutoAck=false success acks (may error)", func(t *testing.T) {
		l.reset()
		cons := &ConsumerDeclaration{AutoAck: false, Handler: &testHandler{retErr: nil}}
		reg.processMessage(context.Background(), cons, &delivery, l)
		// With uninitialized delivery, ack will likely fail, so expect log message
		entries := l.getEntries()
		assert.True(t, containsAckFailure(entries), "Expected ack failure message")
	})

	t.Run("AutoAck=false error nacks (may error)", func(t *testing.T) {
		l.reset()
		cons := &ConsumerDeclaration{AutoAck: false, Handler: &testHandler{retErr: assert.AnError}}
		reg.processMessage(context.Background(), cons, &delivery, l)
		entries := l.getEntries()
		assert.True(t, containsNackFailure(entries), "Expected nack failure message")
	})
}
