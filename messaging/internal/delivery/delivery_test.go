package delivery

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/action"
	"github.com/gaborage/go-bricks/internal/actionline"
	"github.com/gaborage/go-bricks/internal/leasescope"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging/internal/tenantstamp"
	"github.com/gaborage/go-bricks/messaging/internal/tracking"
	"github.com/gaborage/go-bricks/multitenant"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	testQueue       = "orders"
	testTraceID     = "req-2026"
	testTraceParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
)

// mapCarrier is a Carrier over a plain map: the pipeline only ever reads through
// trace.HeaderAccessor, so a test does not need either lane's header type.
type mapCarrier map[string]any

func (c mapCarrier) Get(key string) any { return c[key] }

func (c mapCarrier) Lookup(key string) (value any, present bool) {
	v, ok := c[key]
	return v, ok
}
func (c mapCarrier) Set(key string, value any) { c[key] = value }

// bindingLogger records the logger a binding produced and the context it was bound
// to, so a test can assert WHICH logger the lane gets back. Everything but
// WithContext comes from the embedded real logger.
type bindingLogger struct {
	logger.Logger
	boundTo context.Context
	bound   *bindingLogger
}

func (l *bindingLogger) WithContext(ctx any) logger.Logger {
	msgCtx, _ := ctx.(context.Context)
	l.bound = &bindingLogger{Logger: l.Logger, boundTo: msgCtx}
	return l.bound
}

var _ logger.Logger = (*bindingLogger)(nil)

// setupTelemetry installs a test tracer provider and a test meter provider, both
// restored on cleanup, plus any span processor the test needs on that same
// provider. The tracking meter and the pipeline's tracer are package singletons,
// so both resets bracket the test on both sides.
//
// Neither provider is shut down (#1093), and by extension neither are the
// processors passed here — so pass only inert ones. A BatchSpanProcessor would
// leak its goroutine for the life of the test binary; today's callers pass
// recorders whose Shutdown is a no-op.
func setupTelemetry(t *testing.T, processors ...sdktrace.SpanProcessor) (*tracetest.InMemoryExporter, *obtest.TestMeterProvider) {
	t.Helper()

	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	prevMP := otel.GetMeterProvider()

	ttp := obtest.NewTestTraceProvider()
	for _, processor := range processors {
		ttp.RegisterSpanProcessor(processor)
	}
	otel.SetTracerProvider(ttp)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	mp := obtest.NewTestMeterProvider()
	otel.SetMeterProvider(mp)
	tracking.ResetMeterForTesting()
	ResetTracerForTesting()

	t.Cleanup(func() {
		// no Shutdown: the first-installed provider is otel's permanent delegate (internal/global/state.go sync.Once, #1093)
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		otel.SetMeterProvider(prevMP)
		tracking.ResetMeterForTesting()
		ResetTracerForTesting()
	})

	return ttp.Exporter, mp
}

// outcomes records every Result the lane's LogOutcome was handed.
type outcomes struct {
	seen []*Result
}

func (o *outcomes) log(res *Result) { o.seen = append(o.seen, res) }

// harness owns one test's telemetry, outcome recorder and logger, so each test
// states only what it is pinning.
type harness struct {
	exporter *tracetest.InMemoryExporter
	mp       *obtest.TestMeterProvider
	rec      *outcomes
	log      *bindingLogger
}

func newHarness(t *testing.T, processors ...sdktrace.SpanProcessor) *harness {
	t.Helper()
	exporter, mp := setupTelemetry(t, processors...)
	return &harness{
		exporter: exporter,
		mp:       mp,
		rec:      &outcomes{},
		log:      &bindingLogger{Logger: logger.New("error", false)},
	}
}

// request builds a Request with the classic lane's shape; a test overwrites the
// fields it cares about before handing it to runRequest.
func (h *harness) request(handle Handler) *Request {
	return &Request{
		Carrier:     mapCarrier{},
		Destination: testQueue,
		BodySize:    12,
		Metrics:     tracking.AMQPConsumeAttributes("events", "orders.created", testQueue),
		Log:         h.log,
		Handle:      handle,
		LogOutcome:  h.rec.log,
	}
}

func (h *harness) run(handle Handler) *Result { return h.runRequest(h.request(handle)) }

func (h *harness) runRequest(req *Request) *Result { return Run(context.Background(), req) }

func succeedingHandler(context.Context, logger.Logger, string) error { return nil }

func assertAttribute(t *testing.T, attrs []attribute.KeyValue, key string, want any) {
	t.Helper()
	for _, attr := range attrs {
		if string(attr.Key) == key {
			assert.Equal(t, want, attr.Value.AsInterface(), "attribute %s", key)
			return
		}
	}
	t.Errorf("attribute %s not found", key)
}

func assertNoAttribute(t *testing.T, attrs []attribute.KeyValue, key string) {
	t.Helper()
	for _, attr := range attrs {
		if string(attr.Key) == key {
			t.Errorf("attribute %s should be absent, got %v", key, attr.Value.AsInterface())
		}
	}
}

func TestRunReportsSucceededForAHandlerThatReturnsNil(t *testing.T) {
	h := newHarness(t)

	res := h.run(func(context.Context, logger.Logger, string) error {
		time.Sleep(time.Millisecond)
		return nil
	})

	require.NotNil(t, res)
	require.NoError(t, res.Err)
	assert.Equal(t, Succeeded, res.Outcome)
	assert.Empty(t, res.PanicType)
	assert.Nil(t, res.Stack)
	assert.GreaterOrEqual(t, res.Duration, time.Millisecond)
}

func TestRunReportsHandlerErrorAndCarriesTheError(t *testing.T) {
	h := newHarness(t)
	handlerErr := errors.New("boom")

	res := h.run(func(context.Context, logger.Logger, string) error {
		return handlerErr
	})

	assert.Equal(t, HandlerError, res.Outcome)
	assert.Same(t, handlerErr, res.Err)
	assert.Empty(t, res.PanicType)
}

// TestRunSeedsTheTenantStampBeforeTheHandler pins the read side both lanes share.
// The stamp is read here, not in either lane, so the classic and streams lanes
// cannot drift on which deliveries they refuse or on what the refusal says.
func TestRunSeedsTheTenantStampBeforeTheHandler(t *testing.T) {
	const acme = "acme"

	t.Run("stamped_delivery_seeds_the_tenant", func(t *testing.T) {
		h := newHarness(t)
		var seen string
		req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
			seen, _ = multitenant.GetTenant(ctx)
			return nil
		})
		req.TenantStamps = true
		req.Carrier = mapCarrier{tenantstamp.Header: acme}

		res := h.runRequest(req)

		assert.Equal(t, Succeeded, res.Outcome)
		assert.Equal(t, acme, seen)
	})

	t.Run("stamps_off_ignores_the_carrier", func(t *testing.T) {
		h := newHarness(t)
		var seen string
		req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
			seen, _ = multitenant.GetTenant(ctx)
			return nil
		})
		req.Carrier = mapCarrier{tenantstamp.Header: acme}

		assert.Equal(t, Succeeded, h.runRequest(req).Outcome)
		assert.Empty(t, seen, "under per-tenant tenancy the replay key is authoritative")
	})
}

// TestRunFillsTheActionRecordFromTheMessageContext pins where the record's
// shared fields come from: the message's own unit of work, read after the
// handler finished, and the tenant the stamp seeded, never one it refused.
func TestRunFillsTheActionRecordFromTheMessageContext(t *testing.T) {
	countingHandler := func(ctx context.Context, _ logger.Logger, _ string) error {
		logger.IncrementDBCounter(ctx)
		logger.IncrementDBCounter(ctx)
		logger.AddDBElapsed(ctx, 40)
		logger.IncrementAMQPCounter(ctx)
		logger.AddAMQPElapsed(ctx, 7)
		return nil
	}

	t.Run("stamped_delivery_records_its_counters_and_tenant", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(countingHandler)
		req.TenantStamps = true
		req.Carrier = mapCarrier{tenantstamp.Header: "acme"}

		res := h.runRequest(req)

		require.Equal(t, Succeeded, res.Outcome)
		assert.Equal(t, testQueue, res.Destination)
		assert.Equal(t, 12, res.BodySize)
		assert.Equal(t, actionline.Summary{
			Tenant: "acme", AMQPPublished: 1, AMQPElapsed: 7, DBQueries: 2, DBElapsed: 40,
		}, res.Summary)
	})

	t.Run("refused_stamp_is_never_the_records_tenant", func(t *testing.T) {
		h := newHarness(t)
		req := h.request(countingHandler)
		req.TenantStamps = true
		req.Carrier = mapCarrier{tenantstamp.Header: "not a tenant!"}

		res := h.runRequest(req)

		require.Equal(t, HandlerError, res.Outcome)
		assert.Empty(t, res.Summary.Tenant, "a stamp the pipeline refused must not name the record's tenant")
		assert.Zero(t, res.Summary.DBQueries, "the handler never ran, so nothing was counted")
	})
}

// TestRunRefusesAnUnusableStampWithoutCallingTheHandler is the fail-closed half,
// and the reason the read sits ABOVE the handler invocation: a delivery whose
// tenant cannot be established is never made valid by being tried again, so it
// must be refused before anything that could retry the handler. The call count is
// the assertion that keeps it there.
func TestRunRefusesAnUnusableStampWithoutCallingTheHandler(t *testing.T) {
	tests := []struct {
		name     string
		stamp    any
		stampNil bool // the header IS present, with a nil value
		optional bool
		wantText string
		notText  string
	}{
		{name: "missing", stamp: nil, wantText: "tenant stamp missing (0 bytes)"},
		{
			// A stamp WRITTEN as nil is a malformed stamp, not an absent one. Only
			// absence is optional, so this must be refused even for a consumer that
			// opted out of needing a tenant — see the optional row below.
			name:     "present_but_nil",
			stampNil: true,
			wantText: "tenant stamp not a string (<nil>)",
		},
		{
			name:     "optional_still_refuses_present_nil",
			stampNil: true,
			optional: true,
			wantText: "tenant stamp not a string (<nil>)",
		},
		{name: "not_a_string", stamp: 42, wantText: "tenant stamp not a string (int)"},
		{name: "invalid", stamp: "Acme", wantText: "tenant stamp invalid (4 bytes)", notText: "Acme"},
		{
			name:     "optional_still_refuses_a_non_string",
			stamp:    42,
			optional: true,
			wantText: "tenant stamp not a string (int)",
		},
		{
			name:     "optional_still_refuses_invalid",
			stamp:    strings.Repeat("a", 300),
			optional: true,
			wantText: "tenant stamp invalid (300 bytes)",
			notText:  strings.Repeat("a", 300),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			calls := 0
			req := h.request(func(context.Context, logger.Logger, string) error {
				calls++
				return nil
			})
			req.TenantStamps = true
			req.TenantOptional = tt.optional
			req.Carrier = mapCarrier{}
			switch {
			case tt.stampNil:
				req.Carrier = mapCarrier{tenantstamp.Header: nil}
			case tt.stamp != nil:
				req.Carrier = mapCarrier{tenantstamp.Header: tt.stamp}
			}

			res := h.runRequest(req)

			assert.Zero(t, calls, "the handler must never see a delivery with no usable tenant")
			assert.Equal(t, HandlerError, res.Outcome)
			require.Error(t, res.Err)
			assert.Equal(t, tt.wantText, res.Err.Error())
			if tt.notText != "" {
				assert.NotContains(t, res.Err.Error(), tt.notText)
			}
		})
	}
}

// TestRunSeedsAnOptionalConsumerThatDoesGetAStamp: TenantOptional relaxes what a
// MISSING stamp means, nothing else — a control-plane consumer that does receive a
// valid stamp must still run under that tenant, not tenant-less.
func TestRunSeedsAnOptionalConsumerThatDoesGetAStamp(t *testing.T) {
	h := newHarness(t)
	var seen string
	req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
		seen, _ = multitenant.GetTenant(ctx)
		return nil
	})
	req.TenantStamps = true
	req.TenantOptional = true
	req.Carrier = mapCarrier{tenantstamp.Header: "acme"}

	assert.Equal(t, Succeeded, h.runRequest(req).Outcome)
	assert.Equal(t, "acme", seen)
}

// TestRunLetsAnOptionalConsumerRunWithoutAStamp is the one case TenantOptional
// admits: absent, not malformed.
func TestRunLetsAnOptionalConsumerRunWithoutAStamp(t *testing.T) {
	h := newHarness(t)
	calls := 0
	var seen string
	req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
		calls++
		seen, _ = multitenant.GetTenant(ctx)
		return nil
	})
	req.TenantStamps = true
	req.TenantOptional = true
	req.Carrier = mapCarrier{}

	res := h.runRequest(req)

	assert.Equal(t, Succeeded, res.Outcome)
	assert.Equal(t, 1, calls)
	assert.Empty(t, seen)
}

func TestRunConvertsAPanicIntoAnError(t *testing.T) {
	h := newHarness(t)

	var res *Result
	require.NotPanics(t, func() {
		res = h.run(func(context.Context, logger.Logger, string) error {
			panic("handler exploded")
		})
	})

	assert.Equal(t, Panicked, res.Outcome)
	require.Error(t, res.Err)
	// The classic lane's wording, now both lanes'.
	assert.Equal(t, "panic in message handler (type: string)", res.Err.Error())
	assert.Equal(t, "string", res.PanicType)
	assert.NotEmpty(t, res.Stack)
}

func TestRunBindsTheLoggerToThePerMessageContext(t *testing.T) {
	h := newHarness(t)

	var handleLog logger.Logger
	var handleCtx context.Context
	res := h.run(func(ctx context.Context, log logger.Logger, _ string) error {
		handleCtx, handleLog = ctx, log
		return nil
	})

	require.NotNil(t, h.log.bound)
	assert.Same(t, h.log.bound, res.Log, "the lane settles through the context-bound logger")
	assert.Same(t, h.log.bound, handleLog, "the handler adapter gets the same one")
	assert.Same(t, h.log.bound.boundTo, handleCtx, "and it is bound to the context the handler ran under")
}

func TestRunCarriesTheCarrierTraceIDIntoTheContextAndTheResult(t *testing.T) {
	h := newHarness(t)

	req := h.request(func(ctx context.Context, _ logger.Logger, traceID string) error {
		assert.Equal(t, testTraceID, traceID)
		got, ok := gobrickstrace.IDFromContext(ctx)
		assert.True(t, ok)
		assert.Equal(t, testTraceID, got)
		return nil
	})
	req.Carrier = mapCarrier{gobrickstrace.HeaderXRequestID: testTraceID}

	res := h.runRequest(req)

	assert.Equal(t, testTraceID, res.TraceID)
}

func TestRunGeneratesATraceIDWhenNoneTraveled(t *testing.T) {
	h := newHarness(t)

	first := h.run(succeedingHandler)
	second := h.run(succeedingHandler)

	assert.NotEmpty(t, first.TraceID)
	assert.NotEqual(t, first.TraceID, second.TraceID)
}

// The generated-trace-ID path is the one the write-back exists for: without it
// EnsureTraceID mints a fresh id on every call, so the id the pipeline reports is
// neither readable from the handler's context nor stable within one delivery.
func TestRunRebindsAGeneratedTraceIDIntoTheContext(t *testing.T) {
	h := newHarness(t)

	var fromContext, reEnsured string
	var found bool
	req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
		fromContext, found = gobrickstrace.IDFromContext(ctx)
		reEnsured = gobrickstrace.EnsureTraceID(ctx)
		return nil
	})

	res := h.runRequest(req)

	require.True(t, found, "a generated trace ID must be readable from the per-message context")
	assert.Equal(t, res.TraceID, fromContext)
	assert.Equal(t, res.TraceID, reEnsured, "EnsureTraceID re-mints when the id was never written back")
}

func TestRunAcceptsANilCarrier(t *testing.T) {
	h := newHarness(t)

	req := h.request(succeedingHandler)
	req.Carrier = nil

	var res *Result
	require.NotPanics(t, func() { res = h.runRequest(req) })
	assert.Equal(t, Succeeded, res.Outcome)
	assert.NotEmpty(t, res.TraceID)
}

func TestRunStartsARootSpanWhenOnlyAW3CHeaderTraveled(t *testing.T) {
	h := newHarness(t)

	req := h.request(succeedingHandler)
	req.Carrier = mapCarrier{gobrickstrace.HeaderTraceParent: testTraceParent}

	h.runRequest(req)

	spans := h.exporter.GetSpans()
	require.Len(t, spans, 1)
	// go-bricks extraction populates context VALUES, not the OTel span context,
	// so a consume span has always been a root span. Changing that would
	// re-parent every existing consumer span; ADR-068 keeps it out of scope.
	assert.False(t, spans[0].Parent.IsValid())
	tp, ok := gobrickstrace.ParentFromContext(h.rec.seen[0].Log.(*bindingLogger).boundTo)
	require.True(t, ok)
	assert.Equal(t, testTraceParent, tp)
}

// TestRunNestsTheConsumeSpanUnderTheCallerByDefault pins the default path the
// replay flag must not touch: a caller's span stays the parent, and nothing is
// linked.
func TestRunNestsTheConsumeSpanUnderTheCallerByDefault(t *testing.T) {
	h := newHarness(t)
	callerCtx, caller := otel.Tracer("test-caller").Start(context.Background(), "caller")

	Run(callerCtx, h.request(succeedingHandler))
	caller.End()

	consume := obtest.NewSpanCollector(t, h.exporter).WithName(testQueue + " receive").AssertCount(1).First()
	assert.True(t, caller.SpanContext().Equal(consume.Parent), "the caller's span is the parent")
	assert.Empty(t, consume.Links, "the default path links nothing")
}

// TestRunNewRootStartsARootLinkedToTheCaller pins the replay door: the consume
// span is a root, and the caller's span is reachable through its one link.
func TestRunNewRootStartsARootLinkedToTheCaller(t *testing.T) {
	h := newHarness(t)
	callerCtx, caller := otel.Tracer("test-caller").Start(context.Background(), "caller")

	req := h.request(succeedingHandler)
	req.NewRoot = true
	Run(callerCtx, req)
	caller.End()

	consume := obtest.NewSpanCollector(t, h.exporter).WithName(testQueue + " receive").AssertCount(1).First()
	assert.False(t, consume.Parent.IsValid(), "NewRoot starts a root")
	assert.Equal(t, trace.SpanKindConsumer, consume.SpanKind)
	require.Len(t, consume.Links, 1, "NewRoot links the caller's span")
	assert.True(t, caller.SpanContext().Equal(consume.Links[0].SpanContext), "the link names the caller's span")
}

func TestRunStartsOneConsumerSpanPerMessage(t *testing.T) {
	h := newHarness(t)

	req := h.request(succeedingHandler)
	req.SpanExtras = []attribute.KeyValue{attribute.String("messaging.rabbitmq.exchange", "events")}

	h.runRequest(req)

	spans := h.exporter.GetSpans()
	require.Len(t, spans, 1)
	span := spans[0]
	assert.Equal(t, testQueue+" receive", span.Name)
	assert.Equal(t, trace.SpanKindConsumer, span.SpanKind)
	assertAttribute(t, span.Attributes, "messaging.system", "rabbitmq")
	assertAttribute(t, span.Attributes, string(semconv.MessagingOperationNameKey), "receive")
	assertAttribute(t, span.Attributes, string(semconv.MessagingDestinationNameKey), testQueue)
	assertAttribute(t, span.Attributes, string(semconv.MessagingMessageBodySizeKey), int64(12))
	assertAttribute(t, span.Attributes, "messaging.rabbitmq.exchange", "events")
	assert.Equal(t, codes.Unset, span.Status.Code)
}

func TestRunMarksTheSpanFailedForEveryFailingOutcome(t *testing.T) {
	tests := []struct {
		name     string
		handle   Handler
		wantType string
	}{
		{
			name:     "handler_error",
			handle:   func(context.Context, logger.Logger, string) error { return errors.New("nope") },
			wantType: "*errors.errorString",
		},
		{
			name:     "panicked",
			handle:   func(context.Context, logger.Logger, string) error { panic("nope") },
			wantType: "*errors.errorString",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)

			h.run(tt.handle)

			spans := h.exporter.GetSpans()
			require.Len(t, spans, 1)
			assert.Equal(t, codes.Error, spans[0].Status.Code)
			// ADR-083: the type, never the handler's message.
			assert.Equal(t, tt.wantType, spans[0].Status.Description)
			obtest.AssertExceptionTypeOnly(t, &spans[0], tt.wantType)
		})
	}
}

// TestRunKeepsAHandlerErrorMessageOffTheSpan pins ADR-083 for the delivery lane:
// a handler error whose message embeds a secret reaches no span sink, while the
// outcome the lane logs still carries the message.
func TestRunKeepsAHandlerErrorMessageOffTheSpan(t *testing.T) {
	const marker = obtest.LeakCanary
	h := newHarness(t)

	res := h.run(func(context.Context, logger.Logger, string) error {
		return fmt.Errorf("handler rejected: %s", marker)
	})

	spans := h.exporter.GetSpans()
	require.Len(t, spans, 1)
	obtest.AssertNoSpanMarkers(t, &spans[0], marker)
	assert.Equal(t, "*errors.errorString", spans[0].Status.Description)

	// The on-platform sink keeps the message: the lane hands the error itself to
	// LogOutcome, which is where the log line is built.
	require.Error(t, res.Err)
	require.Error(t, h.rec.seen[0].Err)
	assert.Contains(t, res.Err.Error(), marker)
	require.Len(t, h.rec.seen, 1)
	assert.Contains(t, h.rec.seen[0].Err.Error(), marker)
}

func TestRunRecordsOneConsumeAtCompletion(t *testing.T) {
	h := newHarness(t)

	h.run(func(context.Context, logger.Logger, string) error {
		time.Sleep(time.Millisecond)
		return nil
	})

	rm := h.mp.Collect(t)
	obtest.AssertMetricValue(t, rm, "messaging.client.consumed.messages", int64(1))

	durationMetric := obtest.FindMetric(rm, "messaging.client.operation.duration")
	require.NotNil(t, durationMetric)
	histData, ok := durationMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histData.DataPoints, 1)

	attrs := histData.DataPoints[0].Attributes.ToSlice()
	assertAttribute(t, attrs, "messaging.destination.name", "events:orders.created:orders")
	assertNoAttribute(t, attrs, "error.type")
}

func TestRunRecordsAFailedDeliveryWithItsErrorType(t *testing.T) {
	h := newHarness(t)

	h.run(func(context.Context, logger.Logger, string) error {
		time.Sleep(time.Millisecond)
		return errors.New("nope")
	})

	rm := h.mp.Collect(t)

	consumed := obtest.FindMetric(rm, "messaging.client.consumed.messages")
	require.NotNil(t, consumed)
	sumData, ok := consumed.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	require.Len(t, sumData.DataPoints, 1)
	assert.Equal(t, int64(1), sumData.DataPoints[0].Value)
	assertAttribute(t, sumData.DataPoints[0].Attributes.ToSlice(), "error.type", "*errors.errorString")
}

// The message is its own unit of work: a database or publish call inside the
// handler counts against it, and never against a unit the caller's context carried.
func TestRunCountsTheHandlersWorkAgainstItsOwnUnit(t *testing.T) {
	h := newHarness(t)
	parent := action.Start(context.Background())

	var unit *action.Action
	var dbCount, amqpCount int64
	req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
		logger.IncrementDBCounter(ctx)
		logger.IncrementAMQPCounter(ctx)
		unit, dbCount, amqpCount = action.From(ctx), logger.GetDBCounter(ctx), logger.GetAMQPCounter(ctx)
		return nil
	})
	Run(parent, req)

	assert.Equal(t, int64(1), dbCount, "the handler's database call was not counted")
	assert.Equal(t, int64(1), amqpCount, "the handler's publish was not counted")
	assert.NotSame(t, action.From(parent), unit, "the delivery must start its own unit")
	assert.Zero(t, logger.GetDBCounter(parent), "the delivery's work leaked into the caller's unit")
}

func TestRunTakesTheActionIDFromTheConsumeSpan(t *testing.T) {
	h := newHarness(t)

	var id trace.SpanID
	h.run(func(ctx context.Context, _ logger.Logger, _ string) error {
		id = action.From(ctx).ID()
		return nil
	})

	spans := h.exporter.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, spans[0].SpanContext.SpanID(), id)
}

func TestRunInstallsALeaseScopeAndDrainsItAfterTheHandler(t *testing.T) {
	tests := []struct {
		name   string
		handle func(released *bool) Handler
	}{
		{
			name: "succeeded",
			handle: func(released *bool) Handler {
				return func(ctx context.Context, _ logger.Logger, _ string) error {
					leasescope.Register(ctx, func() { *released = true })
					time.Sleep(2 * time.Millisecond) // outlast Windows' coarse clock so Duration reads > 0
					return nil
				}
			},
		},
		{
			name: "panicked",
			handle: func(released *bool) Handler {
				return func(ctx context.Context, _ logger.Logger, _ string) error {
					leasescope.Register(ctx, func() { *released = true })
					time.Sleep(2 * time.Millisecond)
					panic("after borrowing")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			released := false

			req := h.request(tt.handle(&released))
			req.LogOutcome = func(res *Result) {
				// The lane logs and settles while the lease is still held: a
				// handle borrowed by the handler must outlive the outcome line.
				assert.False(t, released, "the scope drained before the lane saw the outcome")
				// The lane's line reads these, so they must already be filled in
				// by the time it runs — not after the outcome line.
				assert.NotEmpty(t, res.TraceID)
				assert.Positive(t, res.Duration)
				assert.NotNil(t, res.Log)
				h.rec.log(res)
			}

			h.runRequest(req)

			assert.True(t, released, "the scope must drain once the message is done")
		})
	}
}

func TestRunEndsTheSpanBeforeItDrainsTheLeaseScope(t *testing.T) {
	var order []string
	h := newHarness(t, onEndRecorder{onEnd: func() { order = append(order, "span-end") }})

	h.run(func(ctx context.Context, _ logger.Logger, _ string) error {
		leasescope.Register(ctx, func() { order = append(order, "release") })
		return nil
	})

	assert.Equal(t, []string{"span-end", "release"}, order)
}

// onEndRecorder is a span processor that only reports that a span ended, so the
// pipeline's defer order can be asserted.
type onEndRecorder struct {
	onEnd func()
}

func (onEndRecorder) OnStart(context.Context, sdktrace.ReadWriteSpan) {}
func (p onEndRecorder) OnEnd(sdktrace.ReadOnlySpan)                   { p.onEnd() }
func (onEndRecorder) Shutdown(context.Context) error                  { return nil }
func (onEndRecorder) ForceFlush(context.Context) error                { return nil }

func TestRunHandsTheLaneOneOutcomePerMessage(t *testing.T) {
	tests := []struct {
		name   string
		handle Handler
		want   Outcome
	}{
		{name: "succeeded", handle: succeedingHandler, want: Succeeded},
		{
			name:   "handler_error",
			handle: func(context.Context, logger.Logger, string) error { return errors.New("nope") },
			want:   HandlerError,
		},
		{
			name:   "panicked",
			handle: func(context.Context, logger.Logger, string) error { panic("nope") },
			want:   Panicked,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)

			res := h.run(tt.handle)

			require.Len(t, h.rec.seen, 1)
			assert.Same(t, res, h.rec.seen[0], "the lane logs and settles the same Result")
			assert.Equal(t, tt.want, res.Outcome)
			assert.NotEmpty(t, res.TraceID)
			assert.NotNil(t, res.Log)
		})
	}
}

// TestTracerCacheSurvivesAConcurrentReset pins the reset hook's contract: a
// delivery that already resolved the tracer keeps it, one resolving alongside a
// reset never sees nil, and -race stays quiet across the atomic pointer.
func TestTracerCacheSurvivesAConcurrentReset(t *testing.T) {
	setupTelemetry(t)

	// One gate releases workers and resetter together, and the resets run in a
	// joined goroutine: without both, the scheduler can drain every reset before
	// the first tracer() call and the test proves nothing about the race.
	start := make(chan struct{})
	var wg sync.WaitGroup
	var nilTracers atomic.Int64
	for range 8 {
		wg.Go(func() {
			<-start
			for range 200 {
				if tracer() == nil { // no require in the worker: a Goexit there would hide the failure
					nilTracers.Add(1)
				}
			}
		})
	}
	wg.Go(func() {
		<-start
		for range 200 {
			ResetTracerForTesting()
		}
	})
	close(start)
	wg.Wait()
	assert.Zero(t, nilTracers.Load(), "a delivery racing a reset must never see a nil tracer")
}

// ===== AppendOutcome Tests =====

// outcomeEvent records every field write in order, so a test can pin the exact
// shape AppendOutcome stamps — including that it stamps nothing else.
type outcomeEvent struct {
	pairs    [][2]any
	msg      string
	disabled bool
}

func (e *outcomeEvent) add(key string, value any) logger.LogEvent {
	e.pairs = append(e.pairs, [2]any{key, value})
	return e
}

func (e *outcomeEvent) Msg(msg string)                          { e.msg = msg }
func (e *outcomeEvent) Msgf(format string, args ...any)         { e.msg = fmt.Sprintf(format, args...) }
func (e *outcomeEvent) Err(err error) logger.LogEvent           { return e.add("error", err) }
func (e *outcomeEvent) Str(k, v string) logger.LogEvent         { return e.add(k, v) }
func (e *outcomeEvent) Int(k string, v int) logger.LogEvent     { return e.add(k, v) }
func (e *outcomeEvent) Int64(k string, v int64) logger.LogEvent { return e.add(k, v) }
func (e *outcomeEvent) Uint64(k string, v uint64) logger.LogEvent {
	return e.add(k, v)
}
func (e *outcomeEvent) Dur(k string, v time.Duration) logger.LogEvent { return e.add(k, v) }
func (e *outcomeEvent) Interface(k string, v any) logger.LogEvent     { return e.add(k, v) }
func (e *outcomeEvent) Bytes(k string, v []byte) logger.LogEvent      { return e.add(k, v) }
func (e *outcomeEvent) Bool(k string, v bool) logger.LogEvent         { return e.add(k, v) }
func (e *outcomeEvent) Enabled() bool                                 { return !e.disabled }

var _ logger.LogEvent = (*outcomeEvent)(nil)

// recordSummary is a finished delivery's shared action-record fields, with
// every counter distinct so a swapped key cannot pass.
var recordSummary = actionline.Summary{
	Tenant: "acme", AMQPPublished: 1, AMQPElapsed: 2, DBQueries: 3, DBElapsed: 4,
}

// recordPairs is what recordSummary stamps for resultCode, followed by the
// delivery's action and body size, in the order the line writes them.
func recordPairs(resultCode string) [][2]any {
	return [][2]any{
		{"tenant", "acme"},
		{"log.type", "action"},
		{"result_code", resultCode},
		{"amqp_published", int64(1)},
		{"amqp_elapsed", int64(2)},
		{"db_queries", int64(3)},
		{"db_elapsed", int64(4)},
		{"action", "consume:" + testQueue},
		{"messaging.message.body.size", 12},
	}
}

func TestAppendOutcomeStampsTheSpine(t *testing.T) {
	tests := []struct {
		name     string
		outcome  Outcome
		wantCode string
	}{
		{name: "succeeded", outcome: Succeeded, wantCode: "INFO"},
		{name: "handler_error", outcome: HandlerError, wantCode: "ERROR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := &outcomeEvent{}
			res := &Result{
				Outcome: tt.outcome, TraceID: testTraceID, Duration: 7 * time.Millisecond,
				Destination: testQueue, BodySize: 12, Summary: recordSummary,
			}

			got := AppendOutcome(event, res)

			assert.Same(t, event, got, "the lane keeps appending to the same event")
			assert.Equal(t, append([][2]any{
				{"correlation_id", testTraceID},
				{"processing_time", 7 * time.Millisecond},
			}, recordPairs(tt.wantCode)...), event.pairs, "panic and stack belong to the Panicked outcome only")
			assert.Empty(t, event.msg, "the message text is the lane's")
		})
	}
}

// TestAppendOutcomeOmitsAnAbsentTenant pins that a delivery with no tenant
// writes no tenant key, rather than an empty one.
func TestAppendOutcomeOmitsAnAbsentTenant(t *testing.T) {
	event := &outcomeEvent{}
	AppendOutcome(event, &Result{Destination: testQueue})

	for _, pair := range event.pairs {
		assert.NotEqual(t, "tenant", pair[0], "a delivery without a tenant writes no tenant key")
	}
	assert.Contains(t, event.pairs, [2]any{"result_code", "INFO"})
}

// TestAppendOutcomeSkipsADisabledEvent pins the guard that keeps a disabled
// success line (log.level: warn) from building its action name per message.
func TestAppendOutcomeSkipsADisabledEvent(t *testing.T) {
	event := &outcomeEvent{disabled: true}

	got := AppendOutcome(event, &Result{Destination: testQueue, Summary: recordSummary})

	assert.Same(t, event, got)
	assert.Empty(t, event.pairs, "a disabled event is handed back untouched")
}

func TestAppendOutcomeAddsThePanicTypeAndItsStack(t *testing.T) {
	event := &outcomeEvent{}
	stack := []byte("goroutine 1 [running]:")
	res := &Result{
		Outcome:     Panicked,
		TraceID:     testTraceID,
		Duration:    3 * time.Millisecond,
		PanicType:   "string",
		Stack:       stack,
		Destination: testQueue,
		BodySize:    12,
		Summary:     recordSummary,
	}

	AppendOutcome(event, res)

	want := append([][2]any{
		{"correlation_id", testTraceID},
		{"processing_time", 3 * time.Millisecond},
	}, recordPairs("ERROR")...)
	want = append(want, [2]any{"panic_type", "string"}, [2]any{"stack", stack})
	assert.Equal(t, want, event.pairs)
}

// ===== Settle Tests (ADR-069) =====

var errBoom = errors.New("boom")

// settleRecord captures every Settle call. Counting rather than flagging is what
// makes "exactly once" provable: a boolean cannot tell one call from two, and
// double-settling is the defect this guarantee exists to prevent.
type settleRecord struct{ outcomes []Outcome }

func (s *settleRecord) settle(res *Result) { s.outcomes = append(s.outcomes, res.Outcome) }

func TestRunSettlesEveryOutcomeExactlyOnce(t *testing.T) {
	tests := []struct {
		name    string
		handle  Handler
		outcome Outcome
	}{
		{name: "succeeded", handle: succeedingHandler, outcome: Succeeded},
		{
			name:    "handler_error",
			handle:  func(context.Context, logger.Logger, string) error { return errBoom },
			outcome: HandlerError,
		},
		{
			name:    "handler_panic",
			handle:  func(context.Context, logger.Logger, string) error { panic("boom") },
			outcome: Panicked,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			settles := &settleRecord{}

			req := h.request(tt.handle)
			req.Settle = settles.settle
			h.runRequest(req)

			assert.Equal(t, []Outcome{tt.outcome}, settles.outcomes,
				"the delivery settles exactly once, on its own outcome")
		})
	}
}

// A panic in the lane's own outcome line must not leave the delivery unsettled:
// the broker would hold it until the consumer's channel closed, and the message
// would be redelivered with no record of the first attempt.
func TestRunSettlesEvenWhenTheDeliveryTailPanics(t *testing.T) {
	h := newHarness(t)
	settles := &settleRecord{}

	req := h.request(succeedingHandler)
	req.LogOutcome = func(*Result) { panic("the lane's own line blew up") }
	req.Settle = settles.settle

	var settleLog logger.Logger
	req.Settle = func(res *Result) {
		settles.settle(res)
		settleLog = res.Log
	}

	require.NotPanics(t, func() { h.runRequest(req) }, "a tail panic never escapes into the consume loop")

	// The discriminator: a mutant that drops the recover makes the test panic and
	// records NOTHING, so asserting the recorded outcome — not merely that the
	// run returned — is what separates "recovered and settled" from "crashed".
	assert.Equal(t, []Outcome{Panicked}, settles.outcomes,
		"a delivery whose tail panicked settles as Panicked, so the lane nacks rather than acks it")

	// The fallback in panickedResult is a fallback, not a replacement: a delivery
	// that DID get a bound logger keeps it, so the lane's ack/nack failure line
	// still carries trace_id and span_id. Only a delivery that never got one is
	// handed the unbound logger instead of nil.
	require.NotNil(t, h.log.bound)
	assert.Same(t, h.log.bound, settleLog,
		"a tail panic settles through the context-bound logger, not the unbound one")
}

// A panic inside Settle is the lane's own bug on its own broker call. Retrying
// would panic again, so the pipeline logs it and stops — and above all does not
// let it escape into the consume loop.
func TestRunDoesNotRetryASettleThatPanics(t *testing.T) {
	h := newHarness(t)
	calls := 0

	req := h.request(succeedingHandler)
	req.Settle = func(*Result) {
		calls++
		panic("settle blew up")
	}

	require.NotPanics(t, func() { h.runRequest(req) })

	assert.Equal(t, 1, calls, "a panicking Settle is called once and not retried")
}

// Settle is optional: a lane that has not adopted it yet must still deliver.
func TestRunAcceptsALaneWithNoSettle(t *testing.T) {
	h := newHarness(t)

	req := h.request(succeedingHandler)
	req.Settle = nil

	var res *Result
	require.NotPanics(t, func() { res = h.runRequest(req) })
	assert.Equal(t, Succeeded, res.Outcome)
}

// Ordering is the whole point of deferring the guard first: the lane must not
// settle a message while a handle its handler borrowed is still open.
func TestRunSettlesAfterTheSpanClosedAndTheLeaseDrained(t *testing.T) {
	var order []string
	h := newHarness(t, onEndRecorder{onEnd: func() { order = append(order, "span-end") }})

	req := h.request(func(ctx context.Context, _ logger.Logger, _ string) error {
		leasescope.Register(ctx, func() { order = append(order, "lease-drain") })
		return nil
	})
	req.Settle = func(*Result) { order = append(order, "settle") }

	h.runRequest(req)

	assert.Equal(t, []string{"span-end", "lease-drain", "settle"}, order,
		"span end -> lease drain -> settle, so a borrowed handle outlives the acknowledgement")
}

// panicOnBindLogger panics from WithContext, which Run calls BEFORE invoke. It
// is the only way to reach the tail guard with no Result yet built, which is the
// path that decides whether a delivery can be settled at all when the pipeline
// itself fails early.
type panicOnBindLogger struct{ logger.Logger }

func (l *panicOnBindLogger) WithContext(any) logger.Logger {
	// Outlast Windows' coarse clock before panicking, matching the idiom at the
	// lease test above: this path finishes inside a single ~15.6ms timer tick
	// there, so time.Since reads exactly 0 and the duration assertion below
	// would be unsound rather than wrong. Sleeping keeps the claim true on every
	// platform instead of weakening it to >= 0, which would assert nothing — and
	// would let the `res.Duration == 0` guard's mutant survive.
	time.Sleep(2 * time.Millisecond)
	panic("binding blew up")
}

func TestRunSettlesAPanicRaisedBeforeTheHandlerRan(t *testing.T) {
	h := newHarness(t)
	settles := &settleRecord{}
	var settled *Result

	req := h.request(succeedingHandler)
	req.Log = &panicOnBindLogger{Logger: logger.New("error", false)}
	req.Settle = func(res *Result) {
		settles.settle(res)
		settled = res
	}

	require.NotPanics(t, func() { h.runRequest(req) })

	assert.Equal(t, []Outcome{Panicked}, settles.outcomes,
		"a panic before the handler ran still settles, so the message is not left in flight")
	require.NotNil(t, settled, "the lane is handed a result even when none had been built yet")
	assert.Positive(t, settled.Duration,
		"a result synthesized by the guard still carries how long the delivery took")
	assert.NotEmpty(t, settled.PanicType)
	assert.NotEmpty(t, settled.Stack)
}

// lineRecorder captures whether the pipeline logged anything, so the settle-panic
// report is observable. delivery cannot import the lane-contract recorder: that
// package imports this one.
type lineRecorder struct {
	logger.Logger
	msgs *[]string
}

func (l *lineRecorder) WithContext(ctx any) logger.Logger {
	// Delegate, so a wrapped logger whose binding panics still panics through here.
	l.Logger.WithContext(ctx)
	return l
}
func (l *lineRecorder) Error() logger.LogEvent { return &recordingLine{msgs: l.msgs} }

type recordingLine struct {
	logger.LogEvent
	msgs *[]string
}

func (e *recordingLine) Interface(string, any) logger.LogEvent { return e }
func (e *recordingLine) Str(string, string) logger.LogEvent    { return e }
func (e *recordingLine) Msg(msg string)                        { *e.msgs = append(*e.msgs, msg) }

// A panic inside Settle must be REPORTED, not swallowed: it is the lane's own
// broker call failing, and an operator with no log line sees a message that
// simply never settled.
func TestRunLogsAPanicRaisedInsideSettle(t *testing.T) {
	h := newHarness(t)
	var msgs []string

	req := h.request(succeedingHandler)
	req.Log = &lineRecorder{Logger: logger.New("error", false), msgs: &msgs}
	req.Settle = func(*Result) { panic("settle blew up") }

	require.NotPanics(t, func() { h.runRequest(req) })

	assert.Equal(t, []string{settlePanicMessage}, msgs,
		"the settle panic is reported exactly once, under its own message")
}

// A Settle that returns normally must log nothing: a report on the happy path
// would make the settle-panic line meaningless as an alert.
func TestRunLogsNothingWhenSettleSucceeds(t *testing.T) {
	h := newHarness(t)
	var msgs []string

	req := h.request(succeedingHandler)
	req.Log = &lineRecorder{Logger: logger.New("error", false), msgs: &msgs}
	req.Settle = func(*Result) {}

	h.runRequest(req)

	assert.Empty(t, msgs, "a settlement that worked reports nothing")
}

// The compound failure the logger fallback exists for: the binding panics, so no
// bound logger was ever assigned, AND the lane's settle path then fails and tries
// to report it. Without the fallback the settle path nil-derefs, the recovery
// report is skipped, and the delivery is left unsettled and silent — the exact
// outcome the recovered tail exists to prevent.
func TestRunStillSettlesWhenTheBindingPanickedAndSettleAlsoFails(t *testing.T) {
	h := newHarness(t)
	var msgs []string
	settles := 0

	req := h.request(succeedingHandler)
	req.Log = &lineRecorder{Logger: &panicOnBindLogger{Logger: logger.New("error", false)}, msgs: &msgs}
	req.Settle = func(res *Result) {
		settles++
		// What the classic lane does when its broker call fails: log through the
		// result's logger. A nil one panics here.
		res.Log.Error().Interface("panic", "ack failed").Msg("Failed to ack message")
	}

	require.NotPanics(t, func() { h.runRequest(req) })

	// The discriminators: the settle RAN, and it logged. A mutant that drops the
	// fallback makes both of those false while still "panicking somewhere".
	assert.Equal(t, 1, settles, "the delivery is settled exactly once despite the binding panic")
	assert.Equal(t, []string{"Failed to ack message"}, msgs,
		"the lane's settle path can log, so a broker failure is reported rather than swallowed")
}

// capturingLogger hands out one recording event so a test can read what a
// reporting call actually stamped. Embeds logger.Logger so only the methods the
// path under test uses need defining.
type capturingLogger struct {
	logger.Logger
	event *outcomeEvent
}

func (l *capturingLogger) Error() logger.LogEvent        { return l.event }
func (l *capturingLogger) WithContext(any) logger.Logger { return l }

const deliveryPanicSecret = "not-a-real-secret-0002"

// TestAppendOutcomeNeverDisclosesThePanicValue pins that the lane's outcome line
// carries the panic's TYPE, not the value. The field is `panic`, which is not a
// needle, so the sensitive-data filter cannot mask it — a handler panicking with a
// bare string put that string in the log verbatim. The STACK stays: measured,
// debug.Stack() renders the panic frame as `panic({0x...})` and does not contain
// the value.
func TestAppendOutcomeNeverDisclosesThePanicValue(t *testing.T) {
	// Drive the REAL conversion rather than hand-building a Result: since Result
	// carries only PanicType, a hand-built fixture cannot hold the value and the
	// test would pass by construction.
	res := invoke(context.Background(), logger.New("disabled", true), testTraceID,
		func(context.Context, logger.Logger, string) error { panic(deliveryPanicSecret) })
	require.Equal(t, Panicked, res.Outcome)

	event := &outcomeEvent{}
	AppendOutcome(event, res)

	for _, pair := range event.pairs {
		assert.NotEqual(t, any(deliveryPanicSecret), pair[1],
			"the panic value must not be stamped onto the outcome line")
	}
	assert.Contains(t, event.pairs, [2]any{"panic_type", "string"},
		"the panic's type must be reported instead")

	// Structural, not incidental: no field of the Result a real panic produces may
	// contain the value. This fails if anyone re-adds a field that retains it.
	//
	// Rendering is deliberately shape-independent. A guard that only checked
	// `%v` would be conditional on the value's shape — the same weakness this
	// ADR condemns in the sensitive-data filter: `Stack []byte` renders as
	// `[110 111 …]` and a `*string` renders as an address, so both would hide a
	// secret in plain sight. renderDeep DEREFERENCES rather than formatting:
	// `%#v` on a *string prints the address, not the pointee, so it would hide
	// exactly what it is meant to find — established by probe, not assumed.
	// CanInterface keeps an unexported field from panicking the loop with a
	// message naming neither the field nor the leak.
	rv := reflect.ValueOf(*res)
	for i := range rv.NumField() {
		name := rv.Type().Field(i).Name
		f := rv.Field(i)
		require.True(t, f.CanInterface(),
			"Result field %q is unexported, so this guard cannot inspect it — "+
				"make it exported or assert it here explicitly", name)
		assert.NotContains(t, renderDeep(f), deliveryPanicSecret,
			"Result field %q retains the panic value", name)
	}
}

// TestSettlePanicNeverDisclosesThePanicValue pins the same rule on the settle
// recovery path, which reports through a different call.
func TestSettlePanicNeverDisclosesThePanicValue(t *testing.T) {
	h := newHarness(t)
	rec := &outcomeEvent{}

	req := h.request(succeedingHandler)
	req.Log = &capturingLogger{event: rec}
	req.Settle = func(*Result) { panic(deliveryPanicSecret) }

	require.NotPanics(t, func() { h.runRequest(req) })

	for _, pair := range rec.pairs {
		assert.NotEqual(t, any(deliveryPanicSecret), pair[1],
			"the settle panic value must not reach the log")
	}
}

// panickingReportLogger's event panics when the settle-panic report is written,
// keyed on `panic_type` — the field only that report uses. Aimed at that call
// specifically: a double that panicked on every call would take out the lane's
// ordinary logging instead, a surface this guard has nothing to do with.
type panickingReportLogger struct{ logger.Logger }

func (l *panickingReportLogger) Error() logger.LogEvent        { return &panickingReportEvent{} }
func (l *panickingReportLogger) WithContext(any) logger.Logger { return l }

type panickingReportEvent struct {
	logger.LogEvent
	reporting bool
}

func (e *panickingReportEvent) Str(key, _ string) logger.LogEvent {
	if key == "panic_type" {
		e.reporting = true
	}
	return e
}
func (e *panickingReportEvent) Interface(string, any) logger.LogEvent { return e }

func (e *panickingReportEvent) Msg(string) {
	if e.reporting {
		panic("logger write failed")
	}
}

// TestSettlePanicReportSurvivesAPanickingLogger pins settleOnce's terminal
// swallow. The report runs inside a defer that has already spent its recover(),
// so a panic in the logger — which is the lane's, i.e. consumer-supplied —
// escapes Run entirely unless the swallow catches it. Deleting that one line left
// this package green before this test existed; no mutation operator removes a
// defer, so neither the suite nor `make mutate` covered it.
func TestSettlePanicReportSurvivesAPanickingLogger(t *testing.T) {
	h := newHarness(t)

	req := h.request(succeedingHandler)
	req.Log = &panickingReportLogger{}
	req.Settle = func(*Result) { panic("settle blew up") }

	require.NotPanics(t, func() { h.runRequest(req) },
		"a panic while reporting a settle panic must not escape Run")
}

// TestRunKeepsAPanicValueOutOfTheSpan pins the property ADR-081 states: a value
// a consumer's handler chose to panic with must not reach the tracing backend.
// The span is the sink that leaves the platform, and both lanes deliberately
// withhold res.Err from the log on the panicked branch, so this is the only
// sink left to guard — and the one no log-field assertion covers.
func TestRunKeepsAPanicValueOutOfTheSpan(t *testing.T) {
	h := newHarness(t)
	h.run(func(context.Context, logger.Logger, string) error {
		panic(deliveryPanicSecret)
	})

	spans := h.exporter.GetSpans()
	require.Len(t, spans, 1)

	assert.NotContains(t, spans[0].Status.Description, deliveryPanicSecret,
		"span status description discloses the panic value")
	// ADR-083 narrows what the span says: the error's Go type, not the panic
	// value's type. The panic value's type stays on the on-platform log sink.
	assert.Equal(t, "*errors.errorString", spans[0].Status.Description)

	require.Len(t, spans[0].Events, 1)
	for _, attr := range spans[0].Events[0].Attributes {
		assert.NotContains(t, attr.Value.String(), deliveryPanicSecret,
			"span exception attribute %q discloses the panic value", attr.Key)
	}
}

// nilProbeError is a typed nil carrier: `(*nilProbeError)(nil)` asserted to `error`
// compares NON-nil, because the interface header holds a type.
type nilProbeError struct{ text string }

func (e *nilProbeError) Error() string { return e.text }

type nilStringerProbe struct{ text string }

func (s *nilStringerProbe) String() string { return s.text }

// TestRenderDeepSurvivesATypedNil pins the case the interface `!= nil` guard could
// not see. Before the reflect-level nil test, renderSelfDescribing called Error()
// on a nil pointer here and the guard panicked instead of rendering — the guard
// exists to render arbitrary panic values, and a nil is among the likeliest to
// reach it. Reverting renderSelfDescribing to `if x != nil` turns this test RED
// with a nil pointer dereference.
func TestRenderDeepSurvivesATypedNil(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  any
	}{
		{name: "typed_nil_error", val: (*nilProbeError)(nil)},
		{name: "typed_nil_stringer", val: (*nilStringerProbe)(nil)},
		{name: "untyped_nil", val: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				_ = renderDeep(reflect.ValueOf(tc.val))
			}, "the guard must render a typed nil, not panic on it")
		})
	}
}

// renderDeep renders v so a secret cannot hide behind a shape. A guard
// conditional on the value's shape is the weakness ADR-081 condemns in the
// field-name filter, so this one must not be. Each helper below closes one
// blind spot that a probe caught in an earlier version of this guard — the
// names are the documentation of what was missed and why.
func renderDeep(v reflect.Value) string {
	// An untyped nil reaches here as the ZERO reflect.Value, whose Kind is Invalid
	// and on which CanInterface panics. Guard once at the entry rather than in each
	// helper below.
	if !v.IsValid() {
		return "<nil>"
	}
	if text, ok := renderSelfDescribing(v); ok {
		return text
	}
	v, addressable := derefToValue(v)
	if !addressable {
		return "<nil>"
	}
	if !v.CanInterface() {
		return ""
	}
	if text, ok := renderByteSequence(v); ok {
		return text
	}
	return renderComposite(v)
}

// renderSelfDescribing asks the value to render ITSELF, before any structural
// walk. An error or Stringer carries its text in unexported fields —
// `*errors.errorString` and `*fmt.wrapError` both do — so a struct walk sees
// nothing it can read and returns empty. Result.Err is the field actually
// derived from the panic value, so that blind spot sat over the one field that
// matters most. Runs before dereferencing, because the method set belongs to
// the pointer.
func renderSelfDescribing(v reflect.Value) (string, bool) {
	if !v.CanInterface() {
		return "", false
	}
	// A TYPED NIL passes `x != nil`: the interface header holds a type, so the
	// comparison is false only for a nil interface, and `(*E)(nil)` asserted to
	// `error` compares non-nil while `x.Error()` dereferences and panics. Test it
	// at the reflect level instead, the way derefToValue below already does — a
	// guard whose whole job is rendering arbitrary panic values must not panic on
	// the nil case, which is among the likeliest values to reach it.
	for v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "", false
		}
		v = v.Elem()
	}
	if !v.CanInterface() {
		return "", false
	}
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Map ||
		v.Kind() == reflect.Slice || v.Kind() == reflect.Func ||
		v.Kind() == reflect.Chan) && v.IsNil() {
		return "", false
	}
	switch x := v.Interface().(type) {
	case error:
		return x.Error(), true
	case fmt.Stringer:
		return x.String(), true
	}
	return "", false
}

// derefToValue follows pointers and interfaces to the value they hold. Without
// it `%v`/`%#v` on a *string prints an address, which hides exactly what this
// guard exists to find.
func derefToValue(v reflect.Value) (out reflect.Value, ok bool) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return v, false
		}
		v = v.Elem()
	}
	return v, true
}

// renderByteSequence reads any byte sequence as TEXT, array included.
// reflect.Value.Bytes cannot serve the array case — it panics with
// "unaddressable byte array" on a [N]byte reached through reflect.ValueOf(*res)
// — but letting arrays fall through to the element walk renders `0x6e 0x6f …`
// and finds nothing, which is a blind guard rather than a panicking one.
// Neither is acceptable, so the array is copied into a slice and read as text.
func renderByteSequence(v reflect.Value) (string, bool) {
	kind := v.Kind()
	if kind != reflect.Slice && kind != reflect.Array {
		return "", false
	}
	if v.Type().Elem().Kind() != reflect.Uint8 {
		return "", false
	}
	if kind == reflect.Slice {
		return string(v.Bytes()), true
	}
	b := make([]byte, v.Len())
	for i := range b {
		b[i] = byte(v.Index(i).Uint())
	}
	return string(b), true
}

// renderComposite walks the members of a non-byte composite, and falls back to
// %#v for a scalar.
func renderComposite(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		return renderMembers(v.Len(), v.Index)
	case reflect.Struct:
		return renderMembers(v.NumField(), v.Field)
	default:
		return fmt.Sprintf("%#v", v.Interface())
	}
}

// renderMembers renders n members obtained by at, skipping any the reflect
// package will not let us read rather than panicking on them.
func renderMembers(n int, at func(int) reflect.Value) string {
	var sb strings.Builder
	for i := range n {
		member := at(i)
		if !member.CanInterface() {
			continue
		}
		sb.WriteString(renderDeep(member))
		sb.WriteByte(' ')
	}
	return sb.String()
}

// sequenceHandler returns a Handler that answers each call with the next error in
// errs, counting the calls; once the sequence is exhausted it repeats the last one.
func sequenceHandler(calls *int, errs ...error) Handler {
	return func(context.Context, logger.Logger, string) error {
		*calls++
		if *calls <= len(errs) {
			return errs[*calls-1]
		}
		return errs[len(errs)-1]
	}
}

// TestRunRetriesAHandlerErrorUpToTheBound pins the retry policy: a nil Retry is one
// attempt as today, a bounded one re-invokes the handler until it succeeds or the
// bound is spent, and neither a permanent error nor a panic is retried.
func TestRunRetriesAHandlerErrorUpToTheBound(t *testing.T) {
	first := errors.New("first")
	second := errors.New("second")
	third := errors.New("third")

	tests := []struct {
		name          string
		retry         *Retry
		handlerErrs   []error
		panics        bool
		wantOutcome   Outcome
		wantAttempts  int
		wantCalls     int
		wantErr       error
		wantPermanent bool
	}{
		{
			name:         "nil_retry_is_one_attempt",
			retry:        nil,
			handlerErrs:  []error{first},
			wantOutcome:  HandlerError,
			wantAttempts: 1,
			wantErr:      first,
		},
		{
			name:         "fails_twice_then_succeeds",
			retry:        &Retry{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: 4 * time.Millisecond},
			handlerErrs:  []error{first, second, nil},
			wantOutcome:  Succeeded,
			wantAttempts: 3,
		},
		{
			name:         "exhausts_the_bound",
			retry:        &Retry{MaxAttempts: 3},
			handlerErrs:  []error{first, second, third},
			wantOutcome:  HandlerError,
			wantAttempts: 3,
			wantErr:      third,
		},
		{
			name:          "permanent_short_circuits",
			retry:         &Retry{MaxAttempts: 3},
			handlerErrs:   []error{Permanent(errors.New("bad"))},
			wantOutcome:   HandlerError,
			wantAttempts:  1,
			wantPermanent: true,
		},
		{
			name:         "panic_is_not_retried",
			retry:        &Retry{MaxAttempts: 3},
			panics:       true,
			wantOutcome:  Panicked,
			wantAttempts: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			calls := 0

			handle := sequenceHandler(&calls, tc.handlerErrs...)
			if tc.panics {
				handle = func(context.Context, logger.Logger, string) error {
					calls++
					panic("handler exploded")
				}
			}

			req := h.request(handle)
			req.Retry = tc.retry
			start := time.Now()
			res := h.runRequest(req)
			elapsed := time.Since(start)

			assert.Equal(t, tc.wantOutcome, res.Outcome)
			assert.Equal(t, tc.wantAttempts, res.Attempts, "attempts")
			assert.Equal(t, tc.wantAttempts, calls, "the handler ran once per attempt")
			require.Len(t, h.rec.seen, 1, "the lane logs the final result once")
			assert.Same(t, res, h.rec.seen[0])

			if tc.wantErr != nil {
				assert.Same(t, tc.wantErr, res.Err, "the lane settles on the last error")
			}
			if tc.wantPermanent {
				assert.True(t, IsPermanent(res.Err))
				assert.Equal(t, "bad", res.Err.Error())
			}
			if tc.name == "fails_twice_then_succeeds" {
				assert.GreaterOrEqual(t, res.Duration, 3*time.Millisecond, "Duration covers every attempt and its waits")
				assert.GreaterOrEqual(t, elapsed, 3*time.Millisecond)
			}
		})
	}
}

// TestRunStopsRetryingOnACanceledContext pins that a consumer shutting down does not
// sleep out its backoff: the wait selects on ctx.Done and the loop ends there.
func TestRunStopsRetryingOnACanceledContext(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	calls := 0
	req := h.request(func(context.Context, logger.Logger, string) error {
		calls++
		cancel()
		return errors.New("boom")
	})
	req.Retry = &Retry{MaxAttempts: 5, InitialBackoff: 50 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}

	start := time.Now()
	res := Run(ctx, req)

	assert.Equal(t, HandlerError, res.Outcome)
	assert.LessOrEqual(t, res.Attempts, 2, "a canceled context ends the loop")
	assert.Less(t, time.Since(start), 100*time.Millisecond, "the backoff must not be slept out")
}

// TestRunReportsAttemptsOnTheSpan pins the two attributes an operator reads to tell a
// retried delivery from a first-try one.
func TestRunReportsAttemptsOnTheSpan(t *testing.T) {
	t.Run("attempts_on_the_span", func(t *testing.T) {
		h := newHarness(t)
		calls := 0

		req := h.request(sequenceHandler(&calls, errors.New("once"), nil))
		req.Retry = &Retry{MaxAttempts: 2}
		h.runRequest(req)

		spans := h.exporter.GetSpans()
		require.Len(t, spans, 1)
		assertAttribute(t, spans[0].Attributes, "messaging.delivery.attempts", int64(2))
		assertNoAttribute(t, spans[0].Attributes, "messaging.delivery.permanent")
	})

	t.Run("permanent_on_the_span", func(t *testing.T) {
		h := newHarness(t)
		calls := 0

		req := h.request(sequenceHandler(&calls, Permanent(errors.New("bad"))))
		req.Retry = &Retry{MaxAttempts: 2}
		h.runRequest(req)

		spans := h.exporter.GetSpans()
		require.Len(t, spans, 1)
		assertAttribute(t, spans[0].Attributes, "messaging.delivery.attempts", int64(1))
		assertAttribute(t, spans[0].Attributes, "messaging.delivery.permanent", true)
	})
}

// TestPermanentWrapsWithoutHidingTheCause pins the wrapper's three properties: it
// renders as its cause, it unwraps to it, and nil stays nil.
func TestPermanentWrapsWithoutHidingTheCause(t *testing.T) {
	require.NoError(t, Permanent(nil))
	assert.False(t, IsPermanent(nil))

	wrapped := Permanent(errSentinel)
	assert.Equal(t, errSentinel.Error(), wrapped.Error())
	assert.True(t, IsPermanent(wrapped))
	assert.True(t, IsPermanent(fmt.Errorf("wrapped again: %w", wrapped)))
	assert.False(t, IsPermanent(errSentinel))
	// Last, so the permanence checks above still report if unwrapping regresses.
	assert.ErrorIs(t, wrapped, errSentinel)
}

var errSentinel = errors.New("sentinel")

// TestBackoffForSaturatesInsteadOfWrapping pins the arithmetic directly, because
// the case that matters is unreachable through Run in test time: an UNCAPPED
// policy doubles until int64 overflows, and a wrapped negative duration reads as
// "no wait" at the retry loop's own door — turning the tail of a long policy into
// a tight loop against a failing dependency.
func TestBackoffForSaturatesInsteadOfWrapping(t *testing.T) {
	tests := []struct {
		name    string
		retry   *Retry
		attempt int
		want    time.Duration
	}{
		{name: "nil_policy_never_waits", retry: nil, attempt: 5, want: 0},
		{name: "first_attempt_never_waits", retry: &Retry{MaxAttempts: 3, InitialBackoff: time.Second}, attempt: 1, want: 0},
		{name: "zero_initial_never_waits", retry: &Retry{MaxAttempts: 3}, attempt: 4, want: 0},
		{
			name:    "second_attempt_waits_the_initial",
			retry:   &Retry{MaxAttempts: 5, InitialBackoff: 200 * time.Millisecond, MaxBackoff: 2 * time.Second},
			attempt: 2,
			want:    200 * time.Millisecond,
		},
		{
			name:    "doubles_per_attempt",
			retry:   &Retry{MaxAttempts: 5, InitialBackoff: 200 * time.Millisecond, MaxBackoff: 2 * time.Second},
			attempt: 4,
			want:    800 * time.Millisecond,
		},
		{
			name:    "clamps_at_the_cap",
			retry:   &Retry{MaxAttempts: 9, InitialBackoff: 200 * time.Millisecond, MaxBackoff: 2 * time.Second},
			attempt: 9,
			want:    2 * time.Second,
		},
		{
			name:    "uncapped_saturates_rather_than_wrapping",
			retry:   &Retry{MaxAttempts: 200, InitialBackoff: time.Second},
			attempt: 100,
			want:    maxDuration,
		},
		{
			name:    "uncapped_saturates_at_the_shift_boundary",
			retry:   &Retry{MaxAttempts: 70, InitialBackoff: time.Second},
			attempt: 65,
			want:    maxDuration,
		},
		{
			// A base that fits the shift EXACTLY must still be shifted, not saturated:
			// the boundary the overflow check turns on.
			name:    "a_base_that_exactly_fits_the_shift_is_shifted",
			retry:   &Retry{MaxAttempts: 3, InitialBackoff: maxDuration >> 1},
			attempt: 3,
			want:    (maxDuration >> 1) << 1,
		},
		{
			// A zero base stays zero however far the shift would reach — the guard
			// must not fall through to the saturating branch.
			name:    "a_zero_base_never_saturates",
			retry:   &Retry{MaxAttempts: 70},
			attempt: 65,
			want:    0,
		},
		{
			// A negative base is read as none rather than shifted into a negative wait.
			name:    "a_negative_base_waits_nothing",
			retry:   &Retry{MaxAttempts: 3, InitialBackoff: -time.Second, MaxBackoff: time.Minute},
			attempt: 3,
			want:    0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := backoffFor(tc.retry, tc.attempt)

			assert.Equal(t, tc.want, got)
			assert.GreaterOrEqual(t, got, time.Duration(0), "a wait is never negative")
		})
	}
}

// TestBackoffBudgetStopsAtTheCrossingWait pins what the streams lane bounds a
// declared policy by, including the two boundaries a `<` and a `<=` differ on: a
// total that lands EXACTLY on the budget fits, and the LAST attempt's wait counts.
func TestBackoffBudgetStopsAtTheCrossingWait(t *testing.T) {
	tests := []struct {
		name         string
		retry        *Retry
		budget       time.Duration
		wantTotal    time.Duration
		wantExceeded bool
	}{
		{name: "nil_policy_waits_nothing", retry: nil, budget: time.Minute},
		{name: "zero_backoff_waits_nothing", retry: &Retry{MaxAttempts: 5}, budget: time.Minute},
		{name: "one_attempt_waits_nothing", retry: &Retry{MaxAttempts: 1, InitialBackoff: time.Second}, budget: time.Minute},
		{
			name:      "sums_every_wait_the_bound_allows",
			retry:     &Retry{MaxAttempts: 4, InitialBackoff: time.Second, MaxBackoff: 4 * time.Second},
			budget:    time.Minute,
			wantTotal: 7 * time.Second, // 1s + 2s + 4s
		},
		{
			name:      "counts_the_cap_once_it_is_reached",
			retry:     &Retry{MaxAttempts: 5, InitialBackoff: time.Second, MaxBackoff: 2 * time.Second},
			budget:    time.Minute,
			wantTotal: 7 * time.Second, // 1s + 2s + 2s + 2s
		},
		{
			// The budget is inclusive: a policy landing exactly on it fits, which is
			// the case a `>=` in the crossing check would wrongly refuse.
			name:      "a_total_exactly_on_the_budget_fits",
			retry:     &Retry{MaxAttempts: 3, InitialBackoff: 20 * time.Second, MaxBackoff: 40 * time.Second},
			budget:    time.Minute,
			wantTotal: time.Minute, // 20s + 40s
		},
		{
			// The LAST attempt's wait counts: dropping it would accept this policy.
			name:         "the_last_attempts_wait_still_counts",
			retry:        &Retry{MaxAttempts: 3, InitialBackoff: 30 * time.Second, MaxBackoff: 31 * time.Second},
			budget:       time.Minute,
			wantTotal:    61 * time.Second,
			wantExceeded: true,
		},
		{
			// The reported sum saturates too: a policy whose crossing wait would push
			// the total past int64 reports the ceiling, not a wrapped negative.
			name:         "the_reported_total_saturates",
			retry:        &Retry{MaxAttempts: 4, InitialBackoff: maxDuration >> 1},
			budget:       maxDuration - 1,
			wantTotal:    maxDuration,
			wantExceeded: true,
		},
		{
			// 1s+2s+4s+8s+16s fits in the minute; the 32s that follows crosses it, and
			// the reported total is the sum through that wait.
			name:         "an_uncapped_policy_passes_over_and_reports_the_crossing",
			retry:        &Retry{MaxAttempts: 200, InitialBackoff: time.Second},
			budget:       time.Minute,
			wantTotal:    63 * time.Second,
			wantExceeded: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			total, exceeded := BackoffBudget(tc.retry, tc.budget)

			assert.Equal(t, tc.wantTotal, total)
			assert.Equal(t, tc.wantExceeded, exceeded)
		})
	}
}
