package websocket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/otelbind"
	"github.com/gaborage/go-bricks/observability"
)

const (
	scopeName = "go-bricks/websocket"

	metricActiveConnections  = "websocket.server.active_connections"
	metricConnectionDuration = "websocket.server.connection.duration"
	metricMessages           = "websocket.server.messages"
	metricCallDuration       = "websocket.server.call.duration"

	attrCloseReason = "websocket.close.reason"
	attrOperation   = "websocket.operation"

	opReceive = "receive"
	opPoll    = "poll"
)

// No series carries a tenant: each one would multiply every route's.
type instruments struct {
	active       metric.Int64UpDownCounter
	connDuration metric.Float64Histogram
	messages     metric.Int64Counter
	callDuration metric.Float64Histogram
}

var (
	meters = otelbind.NewMeter(scopeName, newInstruments)
	tracer = otelbind.NewTracer(scopeName)
)

func newInstruments(meter metric.Meter) *instruments {
	inst := &instruments{}
	var errs [4]error
	inst.active, errs[0] = meter.Int64UpDownCounter(metricActiveConnections,
		metric.WithDescription("Number of open WebSocket connections"), metric.WithUnit("{connection}"))
	inst.connDuration, errs[1] = meter.Float64Histogram(metricConnectionDuration,
		metric.WithDescription("How long a WebSocket connection was open, by why it closed"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 10, 60, 300, 900, 3600, 14400, 43200, 86400))
	inst.messages, errs[2] = meter.Int64Counter(metricMessages,
		metric.WithDescription("Number of WebSocket messages received from and sent to clients"), metric.WithUnit("{message}"))
	inst.callDuration, errs[3] = meter.Float64Histogram(metricCallDuration,
		metric.WithDescription("Duration of a call into a WebSocket session"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10))
	if err := errors.Join(errs[:]...); err != nil {
		fmt.Fprintf(os.Stderr, "WARNING: Failed to initialize WebSocket metrics: %v\n", err)
	}
	return inst
}

func (c *conn) recordOpened() {
	meters.Get().active.Add(c.callCtx, 1, metric.WithAttributes(semconv.HTTPRoute(c.route)))
}

func (c *conn) recordClosed(reason *closeError, open time.Duration) {
	inst, route := meters.Get(), semconv.HTTPRoute(c.route)
	inst.active.Add(c.callCtx, -1, metric.WithAttributes(route))
	inst.connDuration.Record(c.callCtx, open.Seconds(),
		metric.WithAttributes(route, attribute.String(attrCloseReason, reason.name)))
}

func (c *conn) recordMessage(direction attribute.KeyValue) {
	meters.Get().messages.Add(c.callCtx, 1, metric.WithAttributes(semconv.HTTPRoute(c.route), direction))
}

// recordCall records one Session call; ErrClose is an outcome, not a failure.
func (c *conn) recordCall(ctx context.Context, span trace.Span, op string, took time.Duration, err error) {
	attrs := append(make([]attribute.KeyValue, 0, 3), semconv.HTTPRoute(c.route), attribute.String(attrOperation, op))
	if err != nil && !errors.Is(err, ErrClose) {
		observability.RecordErrorByType(span, err)
		attrs = append(attrs, semconv.ErrorType(err))
	}
	meters.Get().callDuration.Record(ctx, took.Seconds(), metric.WithAttributes(attrs...))
}
