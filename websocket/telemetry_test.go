package websocket_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"

	obtest "github.com/gaborage/go-bricks/observability/testing"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// carried is the outbound headers of one call.
type carried map[string]any

func (h carried) Get(key string) any        { return h[key] }
func (h carried) Set(key string, value any) { h[key] = value }

func TestACallPublishesUnderItsOwnTrace(t *testing.T) {
	const opening, openingID = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "opening-request"
	exporter := obtest.InstallTestTraceProvider(t).Exporter
	calls := make(chan carried, 2)
	publish := func(ctx context.Context) {
		h := carried{}
		gobrickstrace.InjectIntoHeaders(ctx, h)
		calls <- h
	}
	a := start(t, always(session{
		poll:    func(ctx context.Context) ([]string, error) { publish(ctx); return nil, nil },
		receive: func(ctx context.Context, _ string) ([]string, error) { publish(ctx); return nil, nil },
	}))
	conn, got := a.dial(tenantA, "Traceparent", opening, "Tracestate", "vendor=1", "X-Request-Id", openingID)
	require.Equal(t, http.StatusSwitchingProtocols, got.status)
	defer conn.CloseNow()
	poll := <-calls
	require.NoError(t, conn.Write(t.Context(), ws.MessageText, []byte("x")))
	receive := <-calls
	require.NoError(t, a.stop(patience))

	assert.NotEqual(t, poll[gobrickstrace.HeaderXRequestID], receive[gobrickstrace.HeaderXRequestID])
	for op, h := range map[string]carried{"poll": poll, "receive": receive} {
		span := obtest.NewSpanCollector(t, exporter).WithName(op + " /live/:device").AssertCount(1).First()
		assert.Contains(t, h[gobrickstrace.HeaderTraceParent], span.SpanContext.TraceID().String()+"-"+span.SpanContext.SpanID().String())
		assert.Empty(t, h[gobrickstrace.HeaderTraceState])
		assert.NotEqual(t, openingID, h[gobrickstrace.HeaderXRequestID])
	}
}

func attrs(set attribute.Set) string { return set.Encoded(attribute.DefaultEncoder()) }

// recorded renders each series of the named metric as "attributes=count or sum".
func recorded(t *testing.T, meter *obtest.TestMeterProvider, name string) []string {
	t.Helper()
	m := obtest.FindMetric(meter.Collect(t), name)
	require.NotNil(t, m, name)
	var got []string
	switch data := m.Data.(type) {
	case metricdata.Sum[int64]:
		for _, p := range data.DataPoints {
			got = append(got, fmt.Sprintf("%s=%d", attrs(p.Attributes), p.Value))
		}
	case metricdata.Histogram[float64]:
		for _, p := range data.DataPoints {
			got = append(got, fmt.Sprintf("%s=%d", attrs(p.Attributes), p.Count))
		}
	default:
		t.Fatalf("%s: unexpected %T", name, m.Data)
	}
	return got
}

func TestMetrics(t *testing.T) {
	meter := obtest.InstallTestMeterProvider(t)
	warnings, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	stderr := os.Stderr
	os.Stderr = warnings
	t.Cleanup(func() {
		os.Stderr = stderr
		written, err := os.ReadFile(warnings.Name())
		require.NoError(t, err)
		assert.Empty(t, string(written), "creating the instruments must not fail")
		require.NoError(t, warnings.Close())
	})
	a := start(t, always(session{receive: func(_ context.Context, text string) ([]string, error) {
		switch text {
		case "fail":
			return nil, fmt.Errorf("wrapped: %w", errors.New("boom"))
		case "panic":
			panic("secret")
		}
		return texts{text, text}, nil
	}}))
	c := a.connect(tenantA)
	c.send("fail")
	c.send("twice")
	c.next()
	c.next()
	const route = "http.route=/live/:device"
	assert.Equal(t, []string{route + "=1"}, recorded(t, meter, "websocket.server.active_connections"))
	c.send("panic")
	assert.Equal(t, "closed 1011", c.next())
	require.NoError(t, a.stop(patience))

	assert.Equal(t, []string{route + "=0"}, recorded(t, meter, "websocket.server.active_connections"))
	assert.Equal(t, []string{route + ",websocket.close.reason=panic=1"}, recorded(t, meter, "websocket.server.connection.duration"))
	assert.ElementsMatch(t, []string{
		route + ",network.io.direction=receive=3",
		route + ",network.io.direction=transmit=2",
	}, recorded(t, meter, "websocket.server.messages"))
	assert.ElementsMatch(t, []string{
		route + ",websocket.operation=poll=1",
		route + ",websocket.operation=receive=1",
		"error.type=*errors.errorString," + route + ",websocket.operation=receive=1",
		"error.type=panic," + route + ",websocket.operation=receive=1",
	}, recorded(t, meter, "websocket.server.call.duration"))
}

// TestEachCallIsItsOwnTrace pins that a connection open for hours does not grow one trace.
func TestEachCallIsItsOwnTrace(t *testing.T) {
	tracer := obtest.InstallTestTraceProvider(t)
	inCall := make(chan trace.SpanContext, 1)
	a := start(t, always(session{
		poll: func(ctx context.Context) ([]string, error) {
			inCall <- trace.SpanContextFromContext(ctx)
			return nil, nil
		},
		receive: func(context.Context, string) ([]string, error) { return nil, errors.New("card 4111111111111111") },
	}))
	a.connect(tenantA).send("x")
	a.eventuallyLogs("WebSocket session failed")
	require.NoError(t, a.stop(patience))

	poll := obtest.NewSpanCollector(t, tracer.Exporter).WithName("poll /live/:device").AssertCount(1).First()
	assert.Equal(t, poll.SpanContext.SpanID(), (<-inCall).SpanID())
	assert.False(t, poll.Parent.IsValid())
	receive := obtest.NewSpanCollector(t, tracer.Exporter).WithName("receive /live/:device").AssertCount(1).First()
	assert.NotEqual(t, poll.SpanContext.TraceID(), receive.SpanContext.TraceID())
	obtest.AssertExceptionTypeOnly(t, &receive, "*errors.errorString")
}
