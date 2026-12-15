package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// TestRequestEnrichInjectsTraceAndCounters verifies the combined middleware seeds
// both the trace context and the per-request counters in a single pass.
func TestRequestEnrichInjectsTraceAndCounters(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	var captured context.Context
	handler := requestEnrichEcho()(func(c *echo.Context) error {
		captured = c.Request().Context()
		logger.IncrementAMQPCounter(captured)
		logger.IncrementDBCounter(captured)
		return nil
	})

	require.NoError(t, handler(c))

	// Trace ID injected for outbound propagation.
	traceID, ok := gobrickstrace.IDFromContext(captured)
	assert.True(t, ok, "trace ID should be present after RequestEnrich")
	assert.NotEmpty(t, traceID)

	// Counters seeded and usable.
	assert.Equal(t, int64(1), logger.GetAMQPCounter(captured))
	assert.Equal(t, int64(1), logger.GetDBCounter(captured))
}

// TestRequestEnrichPropagatesW3CHeaders verifies inbound traceparent/tracestate
// headers are carried into the request context.
func TestRequestEnrichPropagatesW3CHeaders(t *testing.T) {
	const (
		traceparent = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
		tracestate  = "rojo=00f067aa0ba902b7"
	)
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
	req.Header.Set(gobrickstrace.HeaderTraceParent, traceparent)
	req.Header.Set(gobrickstrace.HeaderTraceState, tracestate)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	var captured context.Context
	handler := requestEnrichEcho()(func(c *echo.Context) error {
		captured = c.Request().Context()
		return nil
	})
	require.NoError(t, handler(c))

	gotTP, okTP := gobrickstrace.ParentFromContext(captured)
	assert.True(t, okTP)
	assert.Equal(t, traceparent, gotTP)

	gotTS, okTS := gobrickstrace.StateFromContext(captured)
	assert.True(t, okTS)
	assert.Equal(t, tracestate, gotTS)
}

// TestRequestEnrichShortCircuitsOnCancelledContext verifies the canceled-context
// guard: an already-canceled inbound request returns the context error without
// invoking the next handler. (This guard path was previously untested.)
func TestRequestEnrichShortCircuitsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before the request runs

	e := newEngine()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/test", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	nextCalled := false
	handler := requestEnrichEcho()(func(_ *echo.Context) error {
		nextCalled = true
		return nil
	})

	err := handler(c)
	// Whether the next handler ran is an independent property of this case, so it
	// is asserted before the error: require aborts, and the "did the middleware
	// short-circuit" signal is the one a reader needs when the error regresses.
	// There is no separate require.Error above it — ErrorIs already fails on a nil
	// error, so a bare existence guard would only reintroduce the abort this
	// ordering exists to remove.
	assert.False(t, nextCalled, "next handler must not run for an already-canceled context")
	require.ErrorIs(t, err, context.Canceled)
}

// A handler's context-bound line and the request's access line carry the same
// correlation_id and action_id, so the two join, with tracing off (a random action
// id, drawn when the first line binds it) and on (the server span's id).
func TestHandlerLineJoinsTheAccessLine(t *testing.T) {
	for _, tt := range []struct {
		name    string
		tracing bool
	}{{name: "tracing_off"}, {name: "tracing_on", tracing: true}} {
		t.Run(tt.name, func(t *testing.T) {
			tracing := tt.tracing
			var exporter *tracetest.InMemoryExporter
			if tracing {
				exporter = installTestTracerProvider(t)
			}
			out := captureStdout(t, func() {
				cfg, err := config.LoadFromMap(map[string]any{
					"observability.enabled": tracing,
					"app.name":              testServiceName,
					"app.env":               "development",
				})
				require.NoError(t, err)
				log := logger.New("info", false)
				srv := New(cfg, log)
				srv.echo.GET("/ids", func(c *echo.Context) error {
					log.WithContext(c.Request().Context()).Info().Msg("handler line")
					return c.NoContent(http.StatusNoContent)
				})
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ids", http.NoBody)
				req.Header.Set(echo.HeaderXRequestID, "req-join-1")
				srv.echo.ServeHTTP(httptest.NewRecorder(), req)
			})

			handler := findLoggedLine(t, out, "handler line")
			var access map[string]any
			for raw := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
				var line map[string]any
				if json.Unmarshal([]byte(raw), &line) == nil && line["log.type"] == "action" {
					access = line
				}
			}
			require.NotNil(t, access, "no access line in:\n%s", out)

			assert.Equal(t, "req-join-1", handler[logger.FieldCorrelationID])
			assert.Equal(t, access[logger.FieldCorrelationID], handler[logger.FieldCorrelationID])
			require.NotEmpty(t, handler[logger.FieldActionID])
			assert.Equal(t, access[logger.FieldActionID], handler[logger.FieldActionID])
			if tracing {
				spans := exporter.GetSpans()
				require.Len(t, spans, 1)
				assert.Equal(t, spans[0].SpanContext.SpanID().String(), handler[logger.FieldActionID])
			}
		})
	}
}
