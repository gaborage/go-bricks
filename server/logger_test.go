package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/racedetect"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	// Test assertion messages
	logLevelMismatchMsg = "log level mismatch"
	resultCodeMismatch  = "result code mismatch"

	// OpenTelemetry semantic conventions (field names for testing)
	otelLogType        = "log.type"
	otelHTTPStatusCode = "http.response.status_code"
	otelHTTPMethod     = "http.request.method"

	// Test data constants (prevent SonarQube duplication warnings)
	testAPIUsersPath = "/api/users"
	testAPITestPath  = "/api/test"
	// Spec-exact traceparents: the access-log metadata reader validates every
	// traceparent it reads (ADR-070), so a placeholder-shaped value is discarded
	// and would pin nothing. They differ only in the parent-id so the
	// response-vs-request precedence assertions stay legible.
	testTraceSpan01        = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba90201-01"
	testTraceSpan02        = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba90202-01"
	testRequestTraceSpan01 = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba90211-01"
	testUserAgent          = "comprehensive-test/2.0"
	testReqFromRequest     = "req-from-request"
	testFallbackMessage    = "Should fallback to request header when response header empty"
)

// recLogger is a minimal fake logger capturing the last event fields
type recLogger struct{ last *recEvent }

type recEvent struct {
	fields    map[string]string
	intFields map[string]int
	message   string
}

func (r *recLogger) noop() logger.LogEvent {
	r.last = &recEvent{
		fields:    map[string]string{},
		intFields: map[string]int{},
	}
	return r.last
}

func (r *recLogger) Info() logger.LogEvent {
	return r.noop()
}

func (r *recLogger) Error() logger.LogEvent {
	return r.noop()
}

func (r *recLogger) Debug() logger.LogEvent {
	return r.noop()
}

func (r *recLogger) Warn() logger.LogEvent {
	return r.noop()
}

func (r *recLogger) Fatal() logger.LogEvent {
	return r.noop()
}
func (r *recLogger) WithContext(_ any) logger.Logger           { return r }
func (r *recLogger) WithFields(_ map[string]any) logger.Logger { return r }

func (e *recEvent) Msg(msg string) {
	e.message = msg
}

func (e *recEvent) Msgf(_ string, _ ...any) {
	// No-op (not used in tests)
}
func (e *recEvent) Err(_ error) logger.LogEvent                   { return e }
func (e *recEvent) Str(k, v string) logger.LogEvent               { e.fields[k] = v; return e }
func (e *recEvent) Int(k string, v int) logger.LogEvent           { e.intFields[k] = v; return e }
func (e *recEvent) Int64(_ string, _ int64) logger.LogEvent       { return e }
func (e *recEvent) Uint64(_ string, _ uint64) logger.LogEvent     { return e }
func (e *recEvent) Dur(_ string, _ time.Duration) logger.LogEvent { return e }
func (e *recEvent) Interface(_ string, _ any) logger.LogEvent     { return e }
func (e *recEvent) Bytes(_ string, _ []byte) logger.LogEvent      { return e }
func (e *recEvent) Bool(_ string, _ bool) logger.LogEvent         { return e }
func (e *recEvent) Enabled() bool                                 { return true }

// disabledEvent is a LogEvent reporting a disabled level; it records whether Msg ran.
type disabledEvent struct{ msgCalled bool }

func (e *disabledEvent) Msg(string)                          { e.msgCalled = true }
func (e *disabledEvent) Msgf(string, ...any)                 { e.msgCalled = true }
func (e *disabledEvent) Err(error) logger.LogEvent           { return e }
func (e *disabledEvent) Str(_, _ string) logger.LogEvent     { return e }
func (e *disabledEvent) Int(_ string, _ int) logger.LogEvent { return e }
func (e *disabledEvent) Int64(_ string, _ int64) logger.LogEvent {
	return e
}
func (e *disabledEvent) Uint64(_ string, _ uint64) logger.LogEvent { return e }
func (e *disabledEvent) Dur(_ string, _ time.Duration) logger.LogEvent {
	return e
}
func (e *disabledEvent) Interface(_ string, _ any) logger.LogEvent { return e }
func (e *disabledEvent) Bytes(_ string, _ []byte) logger.LogEvent  { return e }
func (e *disabledEvent) Bool(_ string, _ bool) logger.LogEvent     { return e }
func (e *disabledEvent) Enabled() bool                             { return false }

// disabledLogger returns disabled events for every level.
type disabledLogger struct{ ev *disabledEvent }

func (l *disabledLogger) Info() logger.LogEvent                     { return l.ev }
func (l *disabledLogger) Error() logger.LogEvent                    { return l.ev }
func (l *disabledLogger) Debug() logger.LogEvent                    { return l.ev }
func (l *disabledLogger) Warn() logger.LogEvent                     { return l.ev }
func (l *disabledLogger) Fatal() logger.LogEvent                    { return l.ev }
func (l *disabledLogger) WithContext(_ any) logger.Logger           { return l }
func (l *disabledLogger) WithFields(_ map[string]any) logger.Logger { return l }

// TestLogActionSummarySkipsWhenLevelDisabled verifies the short-circuit guard: when
// the action-log level is disabled, logActionSummary returns before emitting.
func TestLogActionSummarySkipsWhenLevelDisabled(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	dl := &disabledLogger{ev: &disabledEvent{}}
	logActionSummary(c, dl, LoggerConfig{SlowRequestThreshold: time.Second}, 10*time.Millisecond, 200, nil, zerolog.InfoLevel)

	assert.False(t, dl.ev.msgCalled, "action summary must not emit when the level is disabled")
}

// Test that the request logger logs the same correlation_id as the response meta.traceId
func TestRequestLoggerUsesSameCorrelationIDAsResponse(t *testing.T) {
	e := newEngine()
	recLog := &recLogger{}
	e.Use(loggerWithConfigEcho(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 1 * time.Second,
	}))

	// Simple handler that emits a success envelope (adds meta with traceId)
	e.GET("/t", func(c *echo.Context) error {
		return formatSuccessResponse(c, map[string]string{"ok": "yes"})
	})

	// Provide an inbound request ID so getTraceID returns this value for both logger and meta
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/t", http.NoBody)
	req.Header.Set(echo.HeaderXRequestID, "fixed-req-id")
	rec := httptest.NewRecorder()
	_ = e.NewContext(req, rec)

	// Serve the request through Echo to trigger middleware logging
	e.ServeHTTP(rec, req)

	// Parse response and read meta.traceId
	var resp APIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	traceID, _ := resp.Meta["traceId"].(string)
	require.NotEmpty(t, traceID)

	// The logger should have captured the same correlation_id
	require.NotNil(t, recLog.last)
	require.Equal(t, traceID, recLog.last.fields["correlation_id"])
}

func TestRequestLoggerLogsTraceparentWhenInboundPresent(t *testing.T) {
	e := newEngine()
	recLog := &recLogger{}
	e.Use(loggerWithConfigEcho(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 1 * time.Second,
	}))

	// Handler emits success envelope which sets/propagates traceparent on response
	e.GET("/tp", func(c *echo.Context) error {
		return formatSuccessResponse(c, map[string]string{"ok": "yes"})
	})

	inboundTP := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/tp", http.NoBody)
	req.Header.Set("traceparent", inboundTP)
	rec := httptest.NewRecorder()

	// Serve request
	e.ServeHTTP(rec, req)

	// Logger should have captured the propagated traceparent
	require.NotNil(t, recLog.last)
	require.Equal(t, inboundTP, recLog.last.fields["traceparent"])
}

func TestRequestLoggerSkipsHealthAndReady(t *testing.T) {
	e := newEngine()
	recLog := &recLogger{}
	e.Use(loggerWithConfigEcho(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 1 * time.Second,
	}))

	e.GET(testHealthPath, func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})
	e.GET(testReadyPath, func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ready"})
	})

	api := e.Group("/api")
	api.GET("/health", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})
	api.GET("/ready", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ready"})
	})

	// Test both configured probe paths and ensure suffix matching no longer applies
	for _, path := range []string{testHealthPath, testReadyPath} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
		rec := httptest.NewRecorder()

		// If the middleware logs, recLog.last will be non-nil; reset before each request
		recLog.last = nil
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Nil(t, recLog.last, "configured probe endpoints should not be logged")
	}

	// Test that paths with health/ready suffixes are now logged (no more suffix matching)
	for _, path := range []string{"/api/health", "/api/ready"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
		rec := httptest.NewRecorder()

		recLog.last = nil
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, recLog.last, "non-probe endpoints with health/ready suffix should be logged")
	}
}

// TestRequestLoggerEmitsActionLogFor4xxResponsesWithoutExplicitLogs verifies that
// 4xx/5xx responses produce an action log summary even when no explicit WARN+ logs
// were emitted during request execution.
func TestRequestLoggerEmitsActionLogFor4xxResponsesWithoutExplicitLogs(t *testing.T) {
	e := newEngine()
	recLog := &recLogger{}
	e.Use(loggerWithConfigEcho(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 1 * time.Second,
	}))

	// Handler returns 404 without emitting any explicit logs
	e.GET("/notfound", func(c *echo.Context) error {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "not found"})
	})

	// Handler returns 500 without emitting any explicit logs
	e.GET("/error", func(c *echo.Context) error {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "server error"})
	})

	tests := []struct {
		name           string
		path           string
		expectedStatus int
		expectedType   string
	}{
		{
			name:           "404_response_emits_action_log",
			path:           "/notfound",
			expectedStatus: http.StatusNotFound,
			expectedType:   "action",
		},
		{
			name:           "500_response_emits_action_log",
			path:           "/error",
			expectedStatus: http.StatusInternalServerError,
			expectedType:   "action",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.path, http.NoBody)
			rec := httptest.NewRecorder()

			recLog.last = nil
			e.ServeHTTP(rec, req)

			require.Equal(t, tt.expectedStatus, rec.Code)
			require.NotNil(t, recLog.last, "error responses should emit action log summary")
			require.Equal(t, tt.expectedType, recLog.last.fields[otelLogType], "log should be marked as action log")
		})
	}
}

// TestRequestLoggerKeepsActionLogWhenSeverityEscalates pins #2212: a WARN+ line written
// through the request context (the handler's own, enabled by log.level or not) and
// EscalateSeverity raise the access line's level; none of them replaces it. The framework's
// JOSE failure and meta-key collision lines are not bound to the request context: they leave
// the access line status-derived and join it through their correlation instead. The loggers
// are real so the severity hook under test is the production one.
func TestRequestLoggerKeepsActionLogWhenSeverityEscalates(t *testing.T) {
	const (
		handlerLine = "handler line"
		requestID   = "req-l5b-escalation"
	)
	tests := []struct {
		name      string
		escalate  func(c *echo.Context, log logger.Logger)
		status    int // the handler's answer; 0 is 200
		wantLevel string
		wantCode  string
		wantLine  string // a line the request wrote that must sit beside the access line
		// wantCorrelated: wantLine carries the access line's request_id and http.route.
		wantCorrelated bool
	}{
		{
			name: "handler_warn_line",
			escalate: func(c *echo.Context, log logger.Logger) {
				log.WithContext(c.Request().Context()).Warn().Msg(handlerLine)
			},
			wantLevel: "warn", wantCode: "WARN", wantLine: handlerLine,
		},
		{
			name: "framework_meta_key_warn_on_a_200_stays_info",
			escalate: func(c *echo.Context, log logger.Logger) {
				mergeEnvelopeMeta(c, map[string]any{fieldTimestamp: "x"}, log)
			},
			wantLevel: "info", wantCode: "INFO",
			wantLine:       "envelope meta key collides with framework-managed key; handler value dropped",
			wantCorrelated: true,
		},
		{
			// A plaintext POST to a JOSE route: the failure line is ERROR, the access line
			// stays the 415's WARN.
			name: "jose_failure_on_a_415_stays_warn",
			escalate: func(c *echo.Context, log logger.Logger) {
				newJOSEObservability(log, nil, nil).recordFailure(c.Request().Context(), c, "inbound",
					&joseAPIError{code: errCodeJOSEPlaintextRejected, message: "Request must be application/jose", status: http.StatusUnsupportedMediaType})
			},
			status:    http.StatusUnsupportedMediaType,
			wantLevel: "warn", wantCode: "WARN",
			wantLine: "jose: operation failed", wantCorrelated: true,
		},
		{
			name: "warn_disabled_by_log_level",
			escalate: func(c *echo.Context, _ logger.Logger) {
				logger.New("error", false).WithContext(c.Request().Context()).Warn().Msg(handlerLine)
			},
			wantLevel: "warn", wantCode: "WARN",
		},
		{
			name: "handler_error_line",
			escalate: func(c *echo.Context, log logger.Logger) {
				log.WithContext(c.Request().Context()).Error().Msg(handlerLine)
			},
			wantLevel: "error", wantCode: "ERROR", wantLine: handlerLine,
		},
		{
			name: "escalate_severity_warn",
			escalate: func(c *echo.Context, _ logger.Logger) {
				newHandlerContext(c, nil).EscalateSeverity(zerolog.WarnLevel)
			},
			wantLevel: "warn", wantCode: "WARN",
		},
		{
			name: "escalate_severity_error",
			escalate: func(c *echo.Context, _ logger.Logger) {
				newHandlerContext(c, nil).EscalateSeverity(zerolog.ErrorLevel)
			},
			wantLevel: "error", wantCode: "ERROR",
		},
		{
			name: "escalate_severity_below_warn",
			escalate: func(c *echo.Context, _ logger.Logger) {
				newHandlerContext(c, nil).EscalateSeverity(zerolog.DebugLevel)
			},
			wantLevel: "info", wantCode: "INFO",
		},
		{
			name: "escalate_severity_disabled_is_not_a_severity",
			escalate: func(c *echo.Context, _ logger.Logger) {
				newHandlerContext(c, nil).EscalateSeverity(zerolog.Disabled)
			},
			wantLevel: "info", wantCode: "INFO",
		},
		{
			name: "escalate_severity_panic_is_the_highest_severity",
			escalate: func(c *echo.Context, _ logger.Logger) {
				newHandlerContext(c, nil).EscalateSeverity(zerolog.PanicLevel)
			},
			wantLevel: "error", wantCode: "ERROR",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				log := logger.New("info", false)
				e := newEngine()
				e.Use(loggerWithConfigEcho(log, LoggerConfig{SlowRequestThreshold: time.Minute}))
				e.GET("/escalate", func(c *echo.Context) error {
					tt.escalate(c, log)
					return c.JSON(cmp.Or(tt.status, http.StatusOK), map[string]string{"ok": "yes"})
				})
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/escalate", http.NoBody)
				req.Header.Set(echo.HeaderXRequestID, requestID)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				require.Equal(t, cmp.Or(tt.status, http.StatusOK), rec.Code)
			})

			access := findActionLine(t, out)
			assert.Equal(t, tt.wantLevel, access["level"], logLevelMismatchMsg)
			assert.Equal(t, tt.wantCode, access["result_code"], resultCodeMismatch)
			if tt.wantLine != "" {
				line := findLoggedLine(t, out, tt.wantLine)
				if tt.wantCorrelated {
					assert.Equal(t, requestID, access[fieldRequestID])
					assert.Equal(t, access[fieldRequestID], line[fieldRequestID])
					assert.Equal(t, access[fieldRequestID], line[logger.FieldCorrelationID])
					assert.Equal(t, access[fieldHTTPRoute], line[fieldHTTPRoute])
				}
			}
		})
	}
}

// findActionLine returns the one access line (log.type=action) in out.
func findActionLine(t *testing.T, out string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(out), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &line), "log line is not JSON: %s", raw)
		if line[otelLogType] != "action" {
			continue
		}
		require.Nil(t, found, "more than one access line in:\n%s", out)
		found = line
	}
	require.NotNil(t, found, "no access line in:\n%s", out)
	return found
}

// TestRequestLoggerHandlesEchoNotFoundError verifies that the logger middleware
// correctly captures the HTTP status code from echo.HTTPError when no route is matched.
// This is a regression test for the bug where 404 errors were logged as 200 because
// Echo's error handler (which sets the response status) runs AFTER middleware completes.
func TestRequestLoggerHandlesEchoNotFoundError(t *testing.T) {
	e := newEngine()
	recLog := &recLogger{}
	e.Use(loggerWithConfigEcho(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 1 * time.Second,
	}))

	// Don't register any route - let Echo return its default 404 error
	// This simulates a request to an unmatched route like /metrics

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody)
	rec := httptest.NewRecorder()

	recLog.last = nil

	// Set a custom error handler to ensure we're testing the middleware behavior
	// before the error handler runs (this is where the bug manifested)
	e.HTTPErrorHandler = func(c *echo.Context, err error) {
		customErrorHandler(c, err, &config.Config{
			App: config.AppConfig{
				Debug: true,
				Env:   "development",
			},
		}, &testLogger{})
	}

	e.ServeHTTP(rec, req)

	// Verify the actual HTTP response is 404
	require.Equal(t, http.StatusNotFound, rec.Code, "Response should be 404")

	// Verify the action log was emitted with correct status
	require.NotNil(t, recLog.last, "Should emit action log for 404 error")
	require.Equal(t, "action", recLog.last.fields[otelLogType], "Log should be marked as action log")

	// This is the key assertion: the logged status should be 404, not 200
	require.Equal(t, 404, recLog.last.intFields[otelHTTPStatusCode],
		"Logged status should be 404, not 200 (regression test for status extraction bug)")

	// Verify the result_code is WARN for 4xx errors
	require.Equal(t, "WARN", recLog.last.fields["result_code"],
		"404 errors should have WARN result_code")

	// Verify the log message contains "4xx"
	require.Contains(t, recLog.last.message, "4xx",
		"Log message should mention 4xx status class")
}

// TestRequestLogContextConcurrency verifies that requestLogContext is thread-safe
// when accessed from multiple goroutines concurrently (e.g., severity hooks from async work).
// This test will fail with -race if proper synchronization is missing.
func TestRequestLogContextConcurrency(t *testing.T) {
	reqCtx := newRequestLogContext()

	// Simulate concurrent access from multiple goroutines
	// (e.g., severity hook callbacks from async request handlers)
	const numGoroutines = 10
	const numIterations = 100

	done := make(chan struct{})

	// Writers: Concurrent escalateSeverity calls
	for range numGoroutines {
		go func() {
			defer func() { done <- struct{}{} }()

			for j := range numIterations {
				// Alternate between different severity levels
				reqCtx.escalateSeverity([...]zerolog.Level{zerolog.WarnLevel, zerolog.ErrorLevel}[j%2])
			}
		}()
	}

	// Readers: Concurrent reads of fields
	for range numGoroutines {
		go func() {
			defer func() { done <- struct{}{} }()

			for range numIterations {
				// Read operations that would race without proper locking
				_ = reqCtx.getStartTime()
				_ = reqCtx.getPeakSeverity()
			}
		}()
	}

	// Wait for all goroutines to complete
	for range numGoroutines * 2 {
		<-done
	}

	// Verify state is consistent after all concurrent operations
	require.Equal(t, zerolog.ErrorLevel, reqCtx.getPeakSeverity(), "peak must be the highest level escalated to")
}

// TestHandlerContextEscalateSeverity verifies the public HandlerContext.EscalateSeverity
// method routes to the request-log context and is a safe no-op when none is present.
func TestHandlerContextEscalateSeverity(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/escalate", http.NoBody)
	c := NewHandlerContextForTest(rec, req, nil)

	// No request-log context present → must be a safe no-op (no panic).
	require.NotPanics(t, func() { c.EscalateSeverity(zerolog.WarnLevel) })

	// With a request-log context, the method escalates through the public boundary.
	reqCtx := newRequestLogContext()
	c.Set(RequestLogContextKey, reqCtx)
	c.EscalateSeverity(zerolog.WarnLevel)
	require.Equal(t, zerolog.WarnLevel, reqCtx.getPeakSeverity(),
		"HandlerContext.EscalateSeverity must escalate the request-log context via the public boundary")
}

// TestEscalateSeverityConcurrency verifies that the public EscalateSeverity function
// is thread-safe when called from multiple goroutines.
func TestEscalateSeverityConcurrency(t *testing.T) {
	e := newEngine()
	e.Use(loggerWithConfigEcho(logger.New("info", false), LoggerConfig{
		SlowRequestThreshold: 100 * time.Millisecond,
	}))

	// Handler that spawns multiple goroutines calling EscalateSeverity
	e.GET("/concurrent", func(c *echo.Context) error {
		const numGoroutines = 20
		done := make(chan struct{})

		for range numGoroutines {
			go func() {
				defer func() { done <- struct{}{} }()
				// Simulate concurrent severity escalations from async work
				newHandlerContext(c, nil).EscalateSeverity(zerolog.WarnLevel)
			}()
		}

		// Wait for all goroutines
		for range numGoroutines {
			<-done
		}

		return c.JSON(http.StatusOK, map[string]string{"ok": "concurrent"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/concurrent", http.NoBody)
	rec := httptest.NewRecorder()

	// This test primarily validates no race conditions with -race flag
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// TestDetermineSeveritySlowRequestDisabled verifies that zero or negative
// threshold disables slow request detection (all requests return INFO/INFO).
func TestDetermineSeveritySlowRequestDisabled(t *testing.T) {
	tests := []struct {
		name      string
		threshold time.Duration
		latency   time.Duration
		wantLevel string
		wantCode  string
	}{
		{
			name:      "zero_threshold_with_fast_request",
			threshold: 0,
			latency:   10 * time.Millisecond,
			wantLevel: "info",
			wantCode:  "INFO",
		},
		{
			name:      "zero_threshold_with_slow_request",
			threshold: 0,
			latency:   5 * time.Second, // Very slow, but threshold is disabled
			wantLevel: "info",
			wantCode:  "INFO", // Should NOT be WARN
		},
		{
			name:      "negative_threshold_with_slow_request",
			threshold: -1 * time.Second,
			latency:   10 * time.Second,
			wantLevel: "info",
			wantCode:  "INFO", // Should NOT be WARN
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, code := determineSeverity(200, tt.latency, tt.threshold, zerolog.InfoLevel)
			require.Equal(t, tt.wantLevel, level, logLevelMismatchMsg)
			require.Equal(t, tt.wantCode, code, resultCodeMismatch)
		})
	}
}

// TestDetermineSeveritySlowRequestEnabled verifies that positive threshold
// enables slow request detection and marks slow requests with WARN result_code.
func TestDetermineSeveritySlowRequestEnabled(t *testing.T) {
	threshold := 100 * time.Millisecond

	tests := []struct {
		name      string
		latency   time.Duration
		wantLevel string
		wantCode  string
	}{
		{
			name:      "fast_request_below_threshold",
			latency:   50 * time.Millisecond,
			wantLevel: "info",
			wantCode:  "INFO",
		},
		{
			name:      "request_exactly_at_threshold",
			latency:   100 * time.Millisecond,
			wantLevel: "info",
			wantCode:  "INFO", // Equal is not greater
		},
		{
			name:      "slow_request_above_threshold",
			latency:   150 * time.Millisecond,
			wantLevel: "info", // Log level stays INFO
			wantCode:  "WARN", // But result_code is WARN
		},
		{
			name:      "very_slow_request",
			latency:   1 * time.Second,
			wantLevel: "info",
			wantCode:  "WARN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, code := determineSeverity(200, tt.latency, threshold, zerolog.InfoLevel)
			require.Equal(t, tt.wantLevel, level, logLevelMismatchMsg)
			require.Equal(t, tt.wantCode, code, resultCodeMismatch)
		})
	}
}

// TestDetermineSeverityPrecedence verifies that HTTP status takes precedence
// over slow request detection.
func TestDetermineSeverityPrecedence(t *testing.T) {
	threshold := 100 * time.Millisecond
	slowLatency := 500 * time.Millisecond

	tests := []struct {
		name      string
		status    int
		wantLevel string
		wantCode  string
	}{
		{
			name:      "500_error_overrides_slow_request",
			status:    500,
			wantLevel: "error",
			wantCode:  "ERROR",
		},
		{
			name:      "400_warning_overrides_slow_request",
			status:    400,
			wantLevel: "warn",
			wantCode:  "WARN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, code := determineSeverity(tt.status, slowLatency, threshold, zerolog.InfoLevel)
			require.Equal(t, tt.wantLevel, level, logLevelMismatchMsg)
			require.Equal(t, tt.wantCode, code, resultCodeMismatch)
		})
	}
}

// TestDetermineSeverityEscalation verifies that the request's peak severity raises the
// status-derived level and result_code and never lowers them.
func TestDetermineSeverityEscalation(t *testing.T) {
	const threshold = 100 * time.Millisecond
	tests := []struct {
		name      string
		status    int
		latency   time.Duration
		peak      zerolog.Level
		wantLevel string
		wantCode  string
	}{
		{name: "warn_peak_raises_2xx", status: 200, peak: zerolog.WarnLevel, wantLevel: "warn", wantCode: "WARN"},
		{name: "error_peak_raises_2xx", status: 200, peak: zerolog.ErrorLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "fatal_peak_reads_as_error", status: 200, peak: zerolog.FatalLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "error_peak_raises_4xx", status: 404, peak: zerolog.ErrorLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "warn_peak_raises_slow_request", status: 200, latency: time.Second, peak: zerolog.WarnLevel, wantLevel: "warn", wantCode: "WARN"},
		{name: "warn_peak_keeps_5xx", status: 500, peak: zerolog.WarnLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "info_peak_keeps_2xx", status: 200, peak: zerolog.InfoLevel, wantLevel: "info", wantCode: "INFO"},
		{name: "status_0_is_error", status: 0, peak: zerolog.InfoLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "status_99_is_error", status: 99, peak: zerolog.InfoLevel, wantLevel: "error", wantCode: "ERROR"},
		{name: "status_100_is_info", status: 100, peak: zerolog.InfoLevel, wantLevel: "info", wantCode: "INFO"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, code := determineSeverity(tt.status, tt.latency, threshold, tt.peak)
			require.Equal(t, tt.wantLevel, level, logLevelMismatchMsg)
			require.Equal(t, tt.wantCode, code, resultCodeMismatch)
		})
	}
}

// TestFormatStatusForMessage verifies proper formatting of status codes for log messages.
// Standard HTTP codes (100-599) are formatted as "Nxx", while non-standard codes
// use the full status number.
func TestFormatStatusForMessage(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   string
	}{
		// Edge case: status = 0 (no response)
		{
			name:   "zero_status_code",
			status: 0,
			want:   "0",
		},
		// Edge case: status < 100 (invalid)
		{
			name:   "status_code_99",
			status: 99,
			want:   "99",
		},
		// Standard HTTP status codes (100-599)
		{
			name:   "informational_1xx",
			status: 100,
			want:   "1xx",
		},
		{
			name:   "informational_101",
			status: 101,
			want:   "1xx",
		},
		{
			name:   "success_200",
			status: 200,
			want:   "2xx",
		},
		{
			name:   "success_201",
			status: 201,
			want:   "2xx",
		},
		{
			name:   "redirect_301",
			status: 301,
			want:   "3xx",
		},
		{
			name:   "client_error_400",
			status: 400,
			want:   "4xx",
		},
		{
			name:   "client_error_404",
			status: 404,
			want:   "4xx",
		},
		{
			name:   "server_error_500",
			status: 500,
			want:   "5xx",
		},
		{
			name:   "server_error_503",
			status: 503,
			want:   "5xx",
		},
		{
			name:   "boundary_599",
			status: 599,
			want:   "5xx",
		},
		// Edge case: status >= 600 (non-standard)
		{
			name:   "non_standard_600",
			status: 600,
			want:   "600",
		},
		{
			name:   "non_standard_999",
			status: 999,
			want:   "999",
		},
		{
			name:   "very_large_status_code",
			status: 1234,
			want:   "1234",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatStatusForMessage(tt.status)
			require.Equal(t, tt.want, got, "unexpected status format")
		})
	}
}

// TestCreateActionMessage verifies the complete message formatting including
// method, path, latency, and status code handling.
func TestCreateActionMessage(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		path    string
		latency time.Duration
		status  int
		want    string
	}{
		{
			name:    "standard_success_request",
			method:  "GET",
			path:    testAPIUsersPath,
			latency: 123 * time.Millisecond,
			status:  200,
			want:    "GET " + testAPIUsersPath + " completed in 123ms with status 2xx",
		},
		{
			name:    "post_request_with_201",
			method:  "POST",
			path:    testAPIUsersPath,
			latency: 456 * time.Millisecond,
			status:  201,
			want:    "POST " + testAPIUsersPath + " completed in 456ms with status 2xx",
		},
		{
			name:    "client_error_404",
			method:  "GET",
			path:    "/api/not-found",
			latency: 50 * time.Millisecond,
			status:  404,
			want:    "GET /api/not-found completed in 50ms with status 4xx",
		},
		{
			name:    "server_error_500",
			method:  "POST",
			path:    "/api/error",
			latency: 100 * time.Millisecond,
			status:  500,
			want:    "POST /api/error completed in 100ms with status 5xx",
		},
		{
			name:    "edge_case_zero_status",
			method:  "GET",
			path:    "/api/timeout",
			latency: 5 * time.Second,
			status:  0,
			want:    "GET /api/timeout completed in 5s with status 0",
		},
		{
			name:    "edge_case_status_99",
			method:  "GET",
			path:    "/api/invalid",
			latency: 10 * time.Millisecond,
			status:  99,
			want:    "GET /api/invalid completed in 10ms with status 99",
		},
		{
			name:    "edge_case_status_600",
			method:  "GET",
			path:    "/api/custom",
			latency: 200 * time.Millisecond,
			status:  600,
			want:    "GET /api/custom completed in 200ms with status 600",
		},
		{
			name:    "edge_case_very_large_status",
			method:  "DELETE",
			path:    "/api/weird",
			latency: 1 * time.Millisecond,
			status:  999,
			want:    "DELETE /api/weird completed in 1ms with status 999",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := createActionMessage(tt.method, tt.path, tt.latency, tt.status)
			require.Equal(t, tt.want, got, "unexpected action message format")
		})
	}
}

// TestExtractRequestMetadataWithResponse verifies metadata extraction when response is available.
func TestExtractRequestMetadataWithResponse(t *testing.T) {
	e := newEngine()
	e.POST("/api/users/:id", okEchoHandler)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/users/123?q=test", http.NoBody)
	req.Header.Set("User-Agent", "test-agent/1.0")
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)
	c.SetPath("/api/users/:id")
	c.Response().Header().Set(echo.HeaderXRequestID, "req-456")
	c.Response().Header().Set(gobrickstrace.HeaderTraceParent, testTraceSpan01)

	metadata := extractRequestMetadata(c)

	assert.Equal(t, "POST", metadata.Method)
	assert.Equal(t, "/api/users/"+maskToken, metadata.URLPath, "url.path is the masked matched template")
	assert.Equal(t, "/api/users/:id", metadata.Route)
	assert.Equal(t, "req-456", metadata.RequestID)
	assert.Equal(t, testTraceSpan01, metadata.Traceparent)
	assert.Equal(t, "test-agent/1.0", metadata.UserAgent)
	assert.NotEmpty(t, metadata.ClientAddr)
	assert.NotEmpty(t, metadata.TraceID) // getTraceID should return something
}

// TestExtractRequestMetadataFallbackToRequestHeader verifies fallback to request header.
func TestExtractRequestMetadataFallbackToRequestHeader(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testHealthPath, http.NoBody)
	req.Header.Set(echo.HeaderXRequestID, "fallback-789")
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)

	// Don't set request ID in response header - it should fall back to request header
	// (In real scenarios, this happens after timeout when response might be invalid)
	metadata := extractRequestMetadata(c)

	assert.Equal(t, "GET", metadata.Method)
	assert.Equal(t, maskToken, metadata.URLPath, "no matched template renders the bare mask token")
	// Note: Echo's ResponseWriter might auto-set request ID, so we just verify
	// the extraction doesn't panic and returns valid metadata
	assert.NotNil(t, metadata)
}

// TestExtractRequestMetadataNoRequestID verifies behavior with missing request ID.
func TestExtractRequestMetadataNoRequestID(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)

	metadata := extractRequestMetadata(c)

	assert.Equal(t, "GET", metadata.Method)
	assert.Equal(t, maskToken, metadata.URLPath, "no matched template renders the bare mask token")
	// RequestID can be empty if not set
	// TraceID should still be generated by getTraceID
	assert.NotEmpty(t, metadata.TraceID)
}

// TestExtractRequestMetadataAllFields verifies all 8 fields are populated correctly.
func TestExtractRequestMetadataAllFields(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/resource", http.NoBody)
	req.Header.Set("User-Agent", testUserAgent)
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)
	c.SetPath("/api/resource")
	c.Response().Header().Set(echo.HeaderXRequestID, "all-fields-123")
	c.Response().Header().Set(gobrickstrace.HeaderTraceParent, testTraceSpan01)

	metadata := extractRequestMetadata(c)

	// Verify all 8 fields are set
	assert.NotEmpty(t, metadata.Method, "Method should not be empty")
	assert.NotEmpty(t, metadata.URLPath, "URLPath should not be empty")
	assert.NotEmpty(t, metadata.Route, "Route should not be empty")
	assert.NotEmpty(t, metadata.RequestID, "RequestID should not be empty")
	assert.NotEmpty(t, metadata.TraceID, "TraceID should not be empty")
	assert.NotEmpty(t, metadata.Traceparent, "Traceparent should not be empty")
	assert.NotEmpty(t, metadata.ClientAddr, "ClientAddr should not be empty")
	assert.NotEmpty(t, metadata.UserAgent, "UserAgent should not be empty")
}

// TestExtractOperationalMetricsWithCounters verifies extraction when counters are present.
func TestExtractOperationalMetricsWithCounters(t *testing.T) {
	ctx := context.Background()

	// Initialize counters using logger package functions
	ctx = logger.WithRequestCounters(ctx)

	// Increment counters
	logger.IncrementAMQPCounter(ctx)
	logger.IncrementAMQPCounter(ctx)
	logger.IncrementAMQPCounter(ctx)
	logger.IncrementAMQPCounter(ctx)
	logger.IncrementAMQPCounter(ctx) // 5 total

	logger.AddAMQPElapsed(ctx, 1500)

	logger.IncrementDBCounter(ctx)
	logger.IncrementDBCounter(ctx)
	logger.IncrementDBCounter(ctx) // 3 total

	logger.AddDBElapsed(ctx, 2500)

	metrics := extractOperationalMetrics(ctx)

	assert.Equal(t, int64(5), metrics.AMQPPublished)
	assert.Equal(t, int64(1500), metrics.AMQPElapsed)
	assert.Equal(t, int64(3), metrics.DBQueries)
	assert.Equal(t, int64(2500), metrics.DBElapsed)
}

// TestExtractOperationalMetricsNoCounters verifies zero values when counters absent.
func TestExtractOperationalMetricsNoCounters(t *testing.T) {
	ctx := context.Background()

	metrics := extractOperationalMetrics(ctx)

	// All values should be zero when not set
	assert.Equal(t, int64(0), metrics.AMQPPublished)
	assert.Equal(t, int64(0), metrics.AMQPElapsed)
	assert.Equal(t, int64(0), metrics.DBQueries)
	assert.Equal(t, int64(0), metrics.DBElapsed)
}

// TestExtractOperationalMetricsPartialActivity verifies AMQP-only activity leaves the DB metrics at zero.
func TestExtractOperationalMetricsPartialActivity(t *testing.T) {
	ctx := context.Background()

	// Seed the counters; record only AMQP activity
	ctx = logger.WithRequestCounters(ctx)

	// Increment AMQP counter
	for range 10 {
		logger.IncrementAMQPCounter(ctx)
	}

	metrics := extractOperationalMetrics(ctx)

	assert.Equal(t, int64(10), metrics.AMQPPublished, "AMQP count should be set")
	assert.Equal(t, int64(0), metrics.AMQPElapsed, "AMQP elapsed should be zero")
	assert.Equal(t, int64(0), metrics.DBQueries, "DB queries should be zero (no DB activity)")
	assert.Equal(t, int64(0), metrics.DBElapsed, "DB elapsed should be zero (no DB activity)")
}

// TestExtractTenantIDPresent verifies extraction when tenant exists in context.
func TestExtractTenantIDPresent(t *testing.T) {
	ctx := context.Background()

	// Set tenant ID using multitenant package
	ctx = multitenant.SetTenant(ctx, "tenant-abc-123")

	tenantID := extractTenantID(ctx)

	assert.Equal(t, "tenant-abc-123", tenantID)
}

// TestExtractTenantIDAbsent verifies empty string fallback when tenant absent.
func TestExtractTenantIDAbsent(t *testing.T) {
	ctx := context.Background()

	tenantID := extractTenantID(ctx)

	assert.Empty(t, tenantID, "Should return empty string when no tenant")
}

// TestNewRequestLogger verifies constructor creates valid instance.
func TestNewRequestLogger(t *testing.T) {
	recLog := &recLogger{}
	cfg := LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 500,
	}

	rl := newRequestLogger(recLog, cfg)

	require.NotNil(t, rl)
	assert.Equal(t, recLog, rl.logger)
	assert.Equal(t, cfg, rl.config)
}

// TestBuildLogEventInfoLevel verifies log event with INFO severity.
func TestBuildLogEventInfoLevel(t *testing.T) {
	recLog := &recLogger{}
	metadata := requestMetadata{
		Method:      "GET",
		URLPath:     testAPITestPath,
		Route:       testAPITestPath,
		RequestID:   "req-123",
		TraceID:     "trace-456",
		Traceparent: testTraceSpan01,
		ClientAddr:  "127.0.0.1",
		UserAgent:   "test/1.0",
	}
	metrics := operationalMetrics{
		AMQPPublished: 2,
		AMQPElapsed:   1000,
		DBQueries:     3,
		DBElapsed:     2000,
	}

	event := buildLogEvent(createLogEvent(recLog, "info"), &logEventParams{
		metadata:   &metadata,
		metrics:    metrics,
		tenantID:   "",
		status:     200,
		latency:    100 * time.Millisecond,
		resultCode: "INFO",
		err:        nil,
	})
	event.Msg("test message")

	require.NotNil(t, recLog.last)
	assert.Equal(t, "action", recLog.last.fields[otelLogType])
	assert.Equal(t, "req-123", recLog.last.fields["request_id"])
	assert.Equal(t, "trace-456", recLog.last.fields["correlation_id"])
	assert.Equal(t, "GET", recLog.last.fields[otelHTTPMethod])
	assert.Equal(t, 200, recLog.last.intFields[otelHTTPStatusCode])
	assert.Equal(t, "INFO", recLog.last.fields["result_code"])
}

// TestBuildLogEventWithError verifies error attachment.
func TestBuildLogEventWithError(t *testing.T) {
	recLog := &recLogger{}
	metadata := requestMetadata{Method: "POST", URLPath: "/api/fail"}
	metrics := operationalMetrics{}
	testErr := assert.AnError

	event := buildLogEvent(createLogEvent(recLog, "error"), &logEventParams{
		metadata:   &metadata,
		metrics:    metrics,
		tenantID:   "",
		status:     500,
		latency:    50 * time.Millisecond,
		resultCode: "ERROR",
		err:        testErr,
	})
	event.Msg("error occurred")

	require.NotNil(t, recLog.last)
	assert.Equal(t, 500, recLog.last.intFields[otelHTTPStatusCode])
	assert.Equal(t, "ERROR", recLog.last.fields["result_code"])
}

// TestBuildLogEventWithTenant verifies tenant ID inclusion.
func TestBuildLogEventWithTenant(t *testing.T) {
	recLog := &recLogger{}
	metadata := requestMetadata{Method: "GET", URLPath: "/api/data"}
	metrics := operationalMetrics{}

	event := buildLogEvent(createLogEvent(recLog, "info"), &logEventParams{
		metadata:   &metadata,
		metrics:    metrics,
		tenantID:   "tenant-xyz",
		status:     200,
		latency:    10 * time.Millisecond,
		resultCode: "INFO",
		err:        nil,
	})
	event.Msg("tenant request")

	require.NotNil(t, recLog.last)
	assert.Equal(t, "tenant-xyz", recLog.last.fields["tenant"])
}

// TestBuildLogEventWithoutTenant verifies no tenant field when absent.
func TestBuildLogEventWithoutTenant(t *testing.T) {
	recLog := &recLogger{}
	metadata := requestMetadata{Method: "GET", URLPath: "/public"}
	metrics := operationalMetrics{}

	event := buildLogEvent(createLogEvent(recLog, "info"), &logEventParams{
		metadata:   &metadata,
		metrics:    metrics,
		tenantID:   "",
		status:     200,
		latency:    10 * time.Millisecond,
		resultCode: "INFO",
		err:        nil,
	})
	event.Msg("public request")

	require.NotNil(t, recLog.last)
	_, hasTenant := recLog.last.fields["tenant"]
	assert.False(t, hasTenant, "Tenant field should not be present")
}

// TestBuildLogEventAllFields verifies all fields are populated correctly.
func TestBuildLogEventAllFields(t *testing.T) {
	recLog := &recLogger{}
	metadata := requestMetadata{
		Method:      "PUT",
		URLPath:     "/api/resource/123",
		Route:       "/api/resource/:id",
		RequestID:   "full-req-789",
		TraceID:     "full-trace-abc",
		Traceparent: "00-full-parent-def",
		ClientAddr:  "192.168.1.100",
		UserAgent:   testUserAgent,
	}
	metrics := operationalMetrics{
		AMQPPublished: 5,
		AMQPElapsed:   3500,
		DBQueries:     10,
		DBElapsed:     7500,
	}

	event := buildLogEvent(createLogEvent(recLog, "warn"), &logEventParams{
		metadata:   &metadata,
		metrics:    metrics,
		tenantID:   "full-tenant",
		status:     404,
		latency:    250 * time.Millisecond,
		resultCode: "WARN",
		err:        nil,
	})
	event.Msg("comprehensive test")

	require.NotNil(t, recLog.last)

	// Verify all string fields
	assert.Equal(t, "action", recLog.last.fields[otelLogType])
	assert.Equal(t, "full-req-789", recLog.last.fields["request_id"])
	assert.Equal(t, "full-trace-abc", recLog.last.fields["correlation_id"])
	assert.Equal(t, "PUT", recLog.last.fields[otelHTTPMethod])
	assert.Equal(t, "/api/resource/123", recLog.last.fields["url.path"])
	assert.Equal(t, "/api/resource/:id", recLog.last.fields["http.route"])
	assert.Equal(t, "192.168.1.100", recLog.last.fields["client.address"])
	assert.Equal(t, testUserAgent, recLog.last.fields["user_agent.original"])
	assert.Equal(t, "WARN", recLog.last.fields["result_code"])
	assert.Equal(t, "00-full-parent-def", recLog.last.fields["traceparent"])
	assert.Equal(t, "full-tenant", recLog.last.fields["tenant"])

	// Verify all int fields
	assert.Equal(t, 404, recLog.last.intFields[otelHTTPStatusCode])

	// Note: int64 fields would need to be added to recEvent if we want to test them
	// For now, we verify the function doesn't panic and basic fields are correct
}

// TestRequestLoggerShouldSkipPath verifies probe endpoint filtering.
func TestRequestLoggerShouldSkipPath(t *testing.T) {
	rl := newRequestLogger(&recLogger{}, LoggerConfig{
		HealthPath: testHealthPath,
		ReadyPath:  testReadyPath,
	})

	tests := []struct {
		name     string
		method   string // defaults to GET when empty
		path     string
		urlPath  string
		expected bool
	}{
		{
			name:     "health_endpoint",
			path:     testHealthPath,
			expected: true,
		},
		{
			name:     "ready_endpoint",
			path:     testReadyPath,
			expected: true,
		},
		{
			name:     "normal_endpoint",
			path:     "/api/users",
			expected: false,
		},
		{
			// No route matched, so the request is not a probe however its URL reads.
			// Keeping a URL fallback here dropped percent-encoded probing of the base
			// path from the access log.
			name:     "unmatched_route_with_probe_looking_url_is_logged",
			path:     "",
			urlPath:  testHealthPath,
			expected: false,
		},
		{
			name:     "unmatched_route_with_normal_url_is_logged",
			path:     "",
			urlPath:  "/api/data",
			expected: false,
		},
		{
			// The template is what the router matched; a module param route never
			// carries the probe path even when the raw request decodes to it.
			name:     "module_param_route_matched_by_encoded_probe_spelling_is_logged",
			path:     "/api/:id",
			urlPath:  "/api/%68ealth",
			expected: false,
		},
		{
			// Echo leaves the best-match template set on a top-level 405, so only the
			// method check keeps this request in the access log.
			name:     "non_probe_method_on_the_probe_route_is_logged",
			method:   http.MethodPost,
			path:     testHealthPath,
			expected: false,
		},
		{
			name:     "head_probe_is_skipped_like_get",
			method:   http.MethodHead,
			path:     testReadyPath,
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEngine()
			urlPath := tt.urlPath
			if urlPath == "" {
				urlPath = tt.path
			}
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequestWithContext(context.Background(), method, urlPath, http.NoBody)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.SetPath(tt.path)

			result := rl.shouldSkipPath(c)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestRequestLoggerExtractStatus verifies status extraction priority.
func TestRequestLoggerExtractStatus(t *testing.T) {
	rl := newRequestLogger(&recLogger{}, LoggerConfig{})

	// resetContext mirrors the context echo hands the middleware chain on a live request:
	// the pooled reset leaves the response uncommitted at 200 (e.NewContext starts at 0).
	resetContext := func() *echo.Context {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
		c := newEngine().NewContext(req, httptest.NewRecorder())
		resp, err := echo.UnwrapResponse(c.Response())
		require.NoError(t, err)
		resp.Status = http.StatusOK
		return c
	}

	t.Run("sent status wins over a later error", func(t *testing.T) {
		c := resetContext()
		c.Response().WriteHeader(http.StatusOK)

		status := rl.extractStatus(c, echo.NewHTTPError(http.StatusNotFound, "not found"))
		assert.Equal(t, http.StatusOK, status, "a committed response logs the status it sent")
	})

	t.Run("uncommitted response takes the error's status", func(t *testing.T) {
		status := rl.extractStatus(resetContext(), echo.NewHTTPError(http.StatusNotFound, "not found"))
		assert.Equal(t, http.StatusNotFound, status)
	})

	t.Run("uncommitted response with a plain error logs 500", func(t *testing.T) {
		status := rl.extractStatus(resetContext(), errors.New("boom"))
		assert.Equal(t, http.StatusInternalServerError, status, "not the reset 200")
	})

	t.Run("response status when no error", func(t *testing.T) {
		c := resetContext()
		c.Response().WriteHeader(http.StatusCreated)

		status := rl.extractStatus(c, nil)
		assert.Equal(t, http.StatusCreated, status)
	})

	t.Run("reset status when nothing was written and no error", func(t *testing.T) {
		status := rl.extractStatus(resetContext(), nil)
		assert.Equal(t, http.StatusOK, status)
	})
}

// TestRequestLoggerHandleFullFlow verifies end-to-end middleware execution.
func TestRequestLoggerHandleFullFlow(t *testing.T) {
	recLog := &recLogger{}
	rl := newRequestLogger(recLog, LoggerConfig{
		HealthPath:           testHealthPath,
		ReadyPath:            testReadyPath,
		SlowRequestThreshold: 100 * time.Millisecond,
	})

	e := newEngine()
	e.Use(rl.Handle)

	e.GET(testAPITestPath, func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testAPITestPath, http.NoBody)
	rec := httptest.NewRecorder()

	recLog.last = nil
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, recLog.last, "Should emit action log")
	assert.Equal(t, "action", recLog.last.fields[otelLogType])
	assert.Equal(t, "GET", recLog.last.fields[otelHTTPMethod])
	assert.Equal(t, 200, recLog.last.intFields[otelHTTPStatusCode])
}

// TestRequestLoggerHandleSkipsHealthProbes verifies probe endpoint skipping.
func TestRequestLoggerHandleSkipsHealthProbes(t *testing.T) {
	recLog := &recLogger{}
	rl := newRequestLogger(recLog, LoggerConfig{
		HealthPath: "/health",
		ReadyPath:  "/ready",
	})

	e := newEngine()
	e.Use(rl.Handle)

	e.GET(testHealthPath, func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "healthy"})
	})
	e.GET(testReadyPath, func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ready"})
	})

	tests := []struct {
		name string
		path string
	}{
		{"health probe", testHealthPath},
		{"ready probe", testReadyPath},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.path, http.NoBody)
			rec := httptest.NewRecorder()

			recLog.last = nil
			e.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Nil(t, recLog.last, "Probe endpoints should not be logged")
		})
	}
}

// TestExtractRequestMetadataEmptyResponseHeaders verifies fallback when response exists but headers are empty.
// This tests the fix for the scenario where middleware ordering causes response headers to be unset
// even though the response object is non-nil.
func TestExtractRequestMetadataEmptyResponseHeaders(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testAPITestPath, http.NoBody)
	req.Header.Set(echo.HeaderXRequestID, testReqFromRequest)
	req.Header.Set(gobrickstrace.HeaderTraceParent, testRequestTraceSpan01)
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)

	// Response exists but headers are NOT set (middleware ordering issue)
	// The response headers are empty, so extraction should fall back to request headers
	metadata := extractRequestMetadata(c)

	assert.Equal(t, "GET", metadata.Method)
	assert.Equal(t, maskToken, metadata.URLPath, "no matched template renders the bare mask token")
	assert.Equal(t, testReqFromRequest, metadata.RequestID, testFallbackMessage)
	assert.Equal(t, testRequestTraceSpan01, metadata.Traceparent, testFallbackMessage)
}

// TestExtractRequestMetadataPartialResponseHeaders verifies independent fallback for each header.
// This ensures that if only one header is empty in the response, only that header falls back.
func TestExtractRequestMetadataPartialResponseHeaders(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/partial", http.NoBody)
	req.Header.Set(echo.HeaderXRequestID, testReqFromRequest)
	req.Header.Set(gobrickstrace.HeaderTraceParent, testRequestTraceSpan01)
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)

	// Only set traceparent in response, leave requestID empty
	c.Response().Header().Set(gobrickstrace.HeaderTraceParent, testTraceSpan02)

	metadata := extractRequestMetadata(c)

	assert.Equal(t, testReqFromRequest, metadata.RequestID, testFallbackMessage)
	assert.Equal(t, testTraceSpan02, metadata.Traceparent, "Should use response header when present")
}

// TestExtractRequestMetadataResponseHeadersPriority verifies response headers take precedence when set.
// This ensures the existing behavior is maintained - response headers are preferred.
func TestExtractRequestMetadataResponseHeadersPriority(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/priority", http.NoBody)
	req.Header.Set(echo.HeaderXRequestID, testReqFromRequest)
	req.Header.Set(gobrickstrace.HeaderTraceParent, testRequestTraceSpan01)
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)

	// Set different values in response headers (middleware may transform them)
	c.Response().Header().Set(echo.HeaderXRequestID, "req-from-response")
	c.Response().Header().Set(gobrickstrace.HeaderTraceParent, testTraceSpan02)

	metadata := extractRequestMetadata(c)

	assert.Equal(t, "req-from-response", metadata.RequestID, "Should prefer response header when both are set")
	assert.Equal(t, testTraceSpan02, metadata.Traceparent, "Should prefer response header when both are set")
}

// TestExtractRequestMetadataMissingBothRequestAndResponseHeaders verifies behavior when headers absent everywhere.
// This ensures the function doesn't panic and returns empty strings gracefully.
func TestExtractRequestMetadataMissingBothRequestAndResponseHeaders(t *testing.T) {
	e := newEngine()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/no-headers", http.NoBody)
	// Don't set any headers in request
	rec := httptest.NewRecorder()

	c := e.NewContext(req, rec)
	// Don't set any headers in response either

	metadata := extractRequestMetadata(c)

	assert.Equal(t, "GET", metadata.Method)
	assert.Equal(t, maskToken, metadata.URLPath, "no matched template renders the bare mask token")
	assert.Empty(t, metadata.RequestID, "Should return empty string when headers missing everywhere")
	assert.Empty(t, metadata.Traceparent, "Should return empty string when headers missing everywhere")
}

// TestExtractRequestMetadataDropsAnInvalidTraceparent pins the access-log door of
// ADR-070: the traceparent lands in a log field, and both reads it can come from
// — the response header and the raw request header it falls back to — are
// caller-reachable. An unvouched value is dropped, never logged.
func TestExtractRequestMetadataDropsAnInvalidTraceparent(t *testing.T) {
	t.Run("from_the_request_header_fallback", func(t *testing.T) {
		e := newEngine()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testAPITestPath, http.NoBody)
		req.Header.Set(gobrickstrace.HeaderTraceParent, poisonedTraceParent)
		c := e.NewContext(req, httptest.NewRecorder())

		assert.Empty(t, extractRequestMetadata(c).Traceparent)
	})

	t.Run("from_the_response_header", func(t *testing.T) {
		e := newEngine()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testAPITestPath, http.NoBody)
		c := e.NewContext(req, httptest.NewRecorder())
		c.Response().Header().Set(gobrickstrace.HeaderTraceParent, poisonedTraceParent)

		assert.Empty(t, extractRequestMetadata(c).Traceparent)
	})

	t.Run("a_valid_response_header_still_wins_over_an_invalid_request_one", func(t *testing.T) {
		e := newEngine()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testAPITestPath, http.NoBody)
		req.Header.Set(gobrickstrace.HeaderTraceParent, poisonedTraceParent)
		c := e.NewContext(req, httptest.NewRecorder())
		c.Response().Header().Set(gobrickstrace.HeaderTraceParent, testTraceSpan02)

		assert.Equal(t, testTraceSpan02, extractRequestMetadata(c).Traceparent)
	})
}

// TestActionLogForgedPathStaysOnOneLine drives logActionSummary through a REAL framework
// logger for a request whose path and User-Agent carry a newline. The path
// renders from the matched template (#2212), so none of its bytes reach the line; the
// User-Agent still does, escaped. Console mode used to render the message verbatim and split
// the event across lines; JSON mode is the regression guard. The logger is built inside
// captureStdout because the console writer captures os.Stdout at construction.
func TestActionLogForgedPathStaysOnOneLine(t *testing.T) {
	cases := map[string]bool{"console": true, "json": false}
	for name, pretty := range cases {
		t.Run(name, func(t *testing.T) {
			out := captureStdout(t, func() {
				e := newEngine()
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
				req.URL.Path = "/test\n[FORGED] level=info msg=owned"
				req.Header.Set("User-Agent", "ua\nforged-agent")
				c := e.NewContext(req, httptest.NewRecorder())
				logActionSummary(c, logger.New("info", pretty), LoggerConfig{SlowRequestThreshold: time.Second}, 5*time.Millisecond, 200, nil, zerolog.InfoLevel)
			})
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			require.Len(t, lines, 1, "one request must emit one line, got: %q", out)
			assert.NotContains(t, lines[0], "[FORGED]", "no request path byte may reach the line")
			assert.Contains(t, lines[0], maskToken, "an unrouted context renders the bare mask token")
			assert.Contains(t, lines[0], `ua\nforged-agent`, "User-Agent field newline must render as an escape sequence")
		})
	}
}

// TestAccessLogRecordsMaskedPath drives real requests through a framework engine and pins
// url.path and the message to the matched template with each parameter value masked (#2212),
// whether the value arrives plain or percent-encoded; http.route stays the template.
func TestAccessLogRecordsMaskedPath(t *testing.T) {
	const maskedRoute = probeSkipBase + "/" + maskToken
	for _, tc := range maskedPathTargets {
		t.Run(tc.name, func(t *testing.T) {
			recLog := &recLogger{}
			rl := newRequestLogger(recLog, LoggerConfig{SlowRequestThreshold: time.Second})

			e := newEngine()
			e.Use(rl.Handle)
			e.GET(probeSkipHealth, okEchoHandler)
			e.GET(probeSkipModuleRoute, okEchoHandler)

			require.Equal(t, http.StatusOK, serveEngine(e, http.MethodGet, tc.target).Code)
			require.NotNil(t, recLog.last, "a non-probe route must emit an action log")
			assert.Equal(t, maskedRoute, recLog.last.fields["url.path"])
			assert.Equal(t, probeSkipModuleRoute, recLog.last.fields["http.route"], "http.route must be the matched template")
			assert.True(t, strings.HasPrefix(recLog.last.message, http.MethodGet+" "+maskedRoute+" completed in "),
				"the message carries the masked path: %q", recLog.last.message)
			assert.NotContains(t, recLog.last.message, parityPAN[8:], "no path value may reach the message")
		})
	}
}

// TestMetaKeyCollisionWarnSkipsADisabledLevel pins logMetaKeyCollision's openWarn gate: a
// disabled WARN level writes nothing, though the handler value is still dropped.
func TestMetaKeyCollisionWarnSkipsADisabledLevel(t *testing.T) {
	dl := &disabledLogger{ev: &disabledEvent{}}
	c := newEngine().NewContext(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody), httptest.NewRecorder())
	out := mergeEnvelopeMeta(c, map[string]any{fieldTimestamp: "x"}, dl)
	assert.False(t, dl.ev.msgCalled, "a disabled WARN level must write no collision line")
	assert.NotEqual(t, "x", out[fieldTimestamp], "the framework key stays authoritative")
}

const (
	panicRecoveredMsg = "Panic recovered"
	accessPanicSecret = "SECRET-VALUE-2213"
)

// newAccessLogServer builds a server through New with every handler outcome #2213 names
// registered as a module route. The middleware timeout is short so the timeout row fires fast.
func newAccessLogServer(t *testing.T, log logger.Logger, observability bool) *Server {
	t.Helper()
	cfg, err := config.LoadFromMap(map[string]any{
		"observability.enabled":     observability,
		"app.name":                  testServiceName,
		"server.timeout.middleware": "10ms",
	})
	require.NoError(t, err)
	srv := New(cfg, log)
	require.NoError(t, srv.setupErr)

	hr := NewHandlerRegistry(srv.cfg, WithLogger(log))
	r := srv.ModuleGroup()
	r.Add(http.MethodGet, "/raw/panic", func(HandlerContext) error { panic(accessPanicSecret) })
	r.Add(http.MethodGet, "/raw/plain", func(HandlerContext) error { return errors.New("plain failure") })
	r.Add(http.MethodGet, "/raw/canceled", func(HandlerContext) error { return context.Canceled })
	r.Add(http.MethodGet, "/raw/notfound", func(HandlerContext) error { return NewNotFoundError("widget") })
	r.Add(http.MethodGet, "/raw/unknowntenant", func(HandlerContext) error {
		return fmt.Errorf("resolve: %w", multitenant.ErrUnknownTenant)
	})
	r.Add(http.MethodGet, "/raw/deadline", func(HandlerContext) error { return context.DeadlineExceeded })
	r.Add(http.MethodGet, "/raw/timeout", func(c HandlerContext) error {
		<-c.RequestContext().Done()
		return nil
	})
	r.Add(http.MethodGet, "/raw/sent-then-error", func(c HandlerContext) error {
		if err := c.String(http.StatusOK, "sent"); err != nil {
			return err
		}
		return echo.NewHTTPError(http.StatusNotFound, "too late")
	})
	r.Add(http.MethodGet, "/raw/wrapped-httperror", func(HandlerContext) error {
		return fmt.Errorf("wrap: %w", echo.NewHTTPError(http.StatusConflict, "conflict"))
	})
	r.Add(http.MethodGet, "/raw/wrapped-sentinel", func(HandlerContext) error {
		var sentinel error = echo.ErrForbidden
		return fmt.Errorf("wrap: %w", sentinel)
	})
	// A flushed response is sent: net/http writes an implicit 200 on Flush.
	flushThen := func(flush func(http.ResponseWriter), err error) Handler {
		return func(c HandlerContext) error {
			flush(c.ResponseWriter())
			return err
		}
	}
	viaFlusher := func(w http.ResponseWriter) { w.(http.Flusher).Flush() }
	viaController := func(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() }
	r.Add(http.MethodGet, "/raw/flush-plain", flushThen(viaFlusher, errors.New("plain failure")))
	r.Add(http.MethodGet, "/raw/flush-canceled", flushThen(viaFlusher, context.Canceled))
	r.Add(http.MethodGet, "/raw/flush-httperror", flushThen(viaFlusher, echo.NewHTTPError(http.StatusNotFound, "late")))
	r.Add(http.MethodGet, "/raw/controller-flush-plain", flushThen(viaController, errors.New("plain failure")))
	r.Add(http.MethodGet, "/raw/controller-flush-canceled", flushThen(viaController, context.Canceled))
	r.Add(http.MethodGet, "/raw/controller-flush-httperror", flushThen(viaController, echo.NewHTTPError(http.StatusNotFound, "late")))
	// A status outside 100-599 is a consumer bug; the wire answers 500 for it.
	r.Add(http.MethodGet, "/raw/httperror-code-0", func(HandlerContext) error { return &echo.HTTPError{Code: 0, Message: "zero"} })
	r.Add(http.MethodGet, "/raw/iapierror-status-0", func(HandlerContext) error { return NewBaseAPIError("ZERO", "zero", 0) })
	r.Add(http.MethodGet, "/raw/iapierror-status-42", func(HandlerContext) error { return NewBaseAPIError("LOW", "low", 42) })
	r.Add(http.MethodGet, "/raw/iapierror-status-1000", func(HandlerContext) error { return NewBaseAPIError("HIGH", "high", 1000) })
	r.Add(http.MethodGet, "/raw/typed-nil-iapierror", func(HandlerContext) error {
		var apiErr *BaseAPIError
		return apiErr
	})
	GET(hr, r, "/typed/panic", func(EmptyRequest, HandlerContext) (helloResp, IAPIError) {
		panic(accessPanicSecret)
	})
	GET(hr, r, "/typed/notfound", func(EmptyRequest, HandlerContext) (helloResp, IAPIError) {
		return helloResp{}, NewNotFoundError("widget")
	})
	return srv
}

// TestAccessLogStatusMatchesTheWire pins #2213: for every handler outcome, the access
// line's status, level and result_code equal what the client received. It runs with
// observability off and on because the OTel middleware sits outside the request logger;
// the span sink itself is asserted by otel_middleware_test.go (assertSpanCarriesPanicTypeOnly),
// since this test runs under the global no-op tracer.
func TestAccessLogStatusMatchesTheWire(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		wantCode  int
		wantLevel string
		wantPanic bool
		gzip      bool
	}{
		{name: "raw_panic", path: "/raw/panic", wantCode: 500, wantLevel: logger.LevelError, wantPanic: true},
		{name: "typed_panic", path: "/typed/panic", wantCode: 500, wantLevel: logger.LevelError, wantPanic: true},
		{name: "raw_plain_error", path: "/raw/plain", wantCode: 500, wantLevel: logger.LevelError},
		{name: "raw_context_canceled", path: "/raw/canceled", wantCode: 500, wantLevel: logger.LevelError},
		{name: "raw_iapierror_not_found", path: "/raw/notfound", wantCode: 404, wantLevel: logger.LevelWarn},
		{name: "raw_unknown_tenant", path: "/raw/unknowntenant", wantCode: 400, wantLevel: logger.LevelWarn},
		{name: "raw_deadline_exceeded", path: "/raw/deadline", wantCode: 503, wantLevel: logger.LevelError},
		{name: "middleware_timeout", path: "/raw/timeout", wantCode: 503, wantLevel: logger.LevelError},
		{name: "raw_sent_200_then_http_error", path: "/raw/sent-then-error", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "raw_wrapped_http_error", path: "/raw/wrapped-httperror", wantCode: 409, wantLevel: logger.LevelWarn},
		{name: "raw_wrapped_echo_sentinel", path: "/raw/wrapped-sentinel", wantCode: 403, wantLevel: logger.LevelWarn},
		{name: "typed_iapierror_not_found", path: "/typed/notfound", wantCode: 404, wantLevel: logger.LevelWarn},
		{name: "unmatched_route", path: "/no/such/route", wantCode: 404, wantLevel: logger.LevelWarn},
		{name: "flush_then_plain_error", path: "/raw/flush-plain", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "flush_then_context_canceled", path: "/raw/flush-canceled", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "flush_then_http_error", path: "/raw/flush-httperror", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "controller_flush_then_plain_error", path: "/raw/controller-flush-plain", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "controller_flush_then_context_canceled", path: "/raw/controller-flush-canceled", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "controller_flush_then_http_error", path: "/raw/controller-flush-httperror", wantCode: 200, wantLevel: logger.LevelInfo},
		{name: "gzip_flush_then_plain_error", path: "/raw/flush-plain", wantCode: 200, wantLevel: logger.LevelInfo, gzip: true},
		{name: "http_error_code_0", path: "/raw/httperror-code-0", wantCode: 500, wantLevel: logger.LevelError},
		{name: "iapierror_status_0", path: "/raw/iapierror-status-0", wantCode: 500, wantLevel: logger.LevelError},
		{name: "iapierror_status_42", path: "/raw/iapierror-status-42", wantCode: 500, wantLevel: logger.LevelError},
		{name: "iapierror_status_1000", path: "/raw/iapierror-status-1000", wantCode: 500, wantLevel: logger.LevelError},
		{name: "typed_nil_iapierror", path: "/raw/typed-nil-iapierror", wantCode: 500, wantLevel: logger.LevelError},
	}

	for _, observability := range []bool{false, true} {
		t.Run("observability_"+strconv.FormatBool(observability), func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					log := &testLogger{}
					srv := newAccessLogServer(t, log, observability)

					req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.path, http.NoBody)
					if tt.gzip {
						req.Header.Set(echo.HeaderAcceptEncoding, "gzip")
					}
					rec := httptest.NewRecorder()
					srv.echo.ServeHTTP(rec, req)

					require.Equal(t, tt.wantCode, rec.Code, "wire status")
					access := findAccessLine(t, log)
					assert.Equal(t, strconv.Itoa(rec.Code), access.values[otelHTTPStatusCode],
						"access line status must equal the status the client received")
					assert.Equal(t, tt.wantLevel, access.level, "access line level")
					assert.Equal(t, strings.ToUpper(tt.wantLevel), access.values["result_code"], "result_code")

					assertPanicLines(t, log, rec, tt.wantPanic, access)
				})
			}
		})
	}
}

func findAccessLine(t *testing.T, log *testLogger) testLogEntry {
	t.Helper()
	var found []testLogEntry
	for _, entry := range log.logEntries() {
		if _, ok := entry.values[otelHTTPStatusCode]; ok {
			found = append(found, entry)
		}
	}
	require.Len(t, found, 1, "exactly one access line per request")
	return found[0]
}

// assertPanicLines checks exactly one "Panic recovered" line per panic (a fix running the
// error handler twice would double it), that the access line's error field keeps the
// C60.23 `panic (type:` shape, and that the panic value reaches no sink (ADR-081).
func assertPanicLines(t *testing.T, log *testLogger, rec *httptest.ResponseRecorder, wantPanic bool, access testLogEntry) {
	t.Helper()
	recovered := 0
	for _, entry := range log.logEntries() {
		if entry.msg == panicRecoveredMsg {
			recovered++
		}
		assert.NotContains(t, entry.msg, accessPanicSecret)
		for _, v := range entry.values {
			assert.NotContains(t, v, accessPanicSecret)
		}
	}
	assert.NotContains(t, rec.Body.String(), accessPanicSecret)
	if !wantPanic {
		assert.Zero(t, recovered, "no panic, no Panic recovered line")
		return
	}
	assert.Equal(t, 1, recovered, "exactly one Panic recovered line per panic")
	assert.Contains(t, access.values["error"], "panic (type:", "C60.23 row 6 error-field shape")
}

// TestFlushCommitWriterCommitsBeforeFlushAndPassesThrough pins that a flush commits the
// pending status, and that the writer the request logger installs still unwraps to echo's
// response and still answers a direct http.Hijacker assertion.
func TestFlushCommitWriterCommitsBeforeFlushAndPassesThrough(t *testing.T) {
	rec := httptest.NewRecorder()
	resp := echo.NewResponse(rec, nil)
	resp.Status = http.StatusOK
	var w http.ResponseWriter = &flushCommitWriter{ResponseWriter: resp}

	unwrapped, err := echo.UnwrapResponse(w)
	require.NoError(t, err)
	assert.Same(t, resp, unwrapped)

	hj, ok := w.(http.Hijacker)
	require.True(t, ok, "a direct Hijacker assertion must keep working")
	_, _, err = hj.Hijack()
	require.ErrorIs(t, err, http.ErrNotSupported, "the recorder cannot hijack; the call reached it")

	w.(http.Flusher).Flush()
	assert.True(t, resp.Committed, "a flush commits the response")
	assert.True(t, rec.Flushed)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// semconvMethodSink keeps the measured semconvMethod results live.
var semconvMethodSink string

// TestSemconvMethodMatchesEchoOTelKnownSet pins the access line's known set to the one
// echo-otel judges the span's http.request.method against: every method in knownMethods is
// known to echo-otel as itself, and a method echo-otel renders _OTHER (Echo's routable
// PROPFIND and REPORT included) renders otherMethod here.
func TestSemconvMethodMatchesEchoOTelKnownSet(t *testing.T) {
	spanMethod := func(method string) string {
		var v echootel.Values
		_ = v.ExtractRequest(httptest.NewRequestWithContext(context.Background(), method, "/", http.NoBody))
		return v.HTTPMethod
	}
	for method := range knownMethods {
		assert.Equal(t, method, semconvMethod(method))
		assert.Equal(t, method, spanMethod(method), "echo-otel must know %s", method)
	}
	for _, method := range []string{echo.PROPFIND, echo.REPORT, "FROBNICATE", "get", "Post", ""} {
		assert.Equal(t, otherMethod, semconvMethod(method), "method %q", method)
	}
	for _, method := range []string{echo.PROPFIND, echo.REPORT, "FROBNICATE"} {
		assert.Equal(t, otherMethod, spanMethod(method), "echo-otel must render %s as _OTHER", method)
	}
}

func TestSemconvMethodAllocsStable(t *testing.T) {
	if racedetect.Enabled {
		t.Skip("testing.AllocsPerRun is unreliable under -race; alloc baseline enforced by make test-alloc")
	}
	for _, method := range []string{http.MethodGet, "FROBNICATE"} {
		assert.Zero(t, testing.AllocsPerRun(100, func() { semconvMethodSink = semconvMethod(method) }), "method %q", method)
	}
}

// unknownMethodToken is a request method outside the semconv known set.
const unknownMethodToken = "FROBNICATE"

// emitOneLine serves a method request for target to route on a fresh engine whose handler calls
// emit, and returns the one line emit wrote.
func emitOneLine(t *testing.T, method, route, target string, emit func(l logger.Logger, c *echo.Context)) testLogEntry {
	t.Helper()
	l := &testLogger{}
	e := newEngine()
	e.Add(method, route, func(c *echo.Context) error {
		emit(l, c)
		return c.NoContent(http.StatusNoContent)
	})

	require.Equal(t, http.StatusNoContent, serveEngine(e, method, target).Code)
	entries := l.logEntries()
	require.Len(t, entries, 1, "the sink writes one line")
	return entries[0]
}

// assertLineValue asserts entry carries want under key, as a structured field (quoted or not:
// logSafeValue quotes, the panic guard does not) or as key="want" in its message.
func assertLineValue(t *testing.T, entry testLogEntry, key, want string) {
	t.Helper()
	if got, ok := entry.values[key]; ok {
		assert.Equal(t, want, strings.Trim(got, `"`), "the structured %s field", key)
		return
	}
	assert.Contains(t, entry.msg, key+`="`+want+`"`, "the quoted %s in the message", key)
}

// assertLineRendersMethodOther asserts the one line emit writes for an unknownMethodToken
// request renders the method as otherMethod and carries the token nowhere.
func assertLineRendersMethodOther(t *testing.T, emit func(l logger.Logger, c *echo.Context)) {
	t.Helper()
	entry := emitOneLine(t, unknownMethodToken, "/m", "/m", emit)
	assertLineValue(t, entry, "method", otherMethod)
	assert.NotContains(t, entry.msg, unknownMethodToken, "the token must not reach the message")
	for key, value := range entry.values {
		assert.NotContains(t, value, unknownMethodToken, "the token must not reach field %s", key)
	}
}

// TestRequestMethodOutsideTheKnownSetRendersOther pins the semconv known-method rule on both
// request sinks through New: an unknown method renders `_OTHER` on the access line and the span,
// with no http.request.method_original; a case variant keeps the span's bounded original.
func TestRequestMethodOutsideTheKnownSetRendersOther(t *testing.T) {
	const other = "_OTHER"
	tests := []struct {
		name         string
		method       string
		wantLine     string
		wantSpan     string
		wantOriginal string
	}{
		{name: "known_method", method: http.MethodGet, wantLine: http.MethodGet, wantSpan: http.MethodGet},
		{name: "unknown_token", method: unknownMethodToken, wantLine: other, wantSpan: other},
		{name: "case_variant_of_known_method", method: "get", wantLine: other, wantSpan: http.MethodGet, wantOriginal: "get"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exporter := installTestTracerProvider(t)
			log := &testLogger{}
			srv := newAccessLogServer(t, log, true)

			req := httptest.NewRequestWithContext(context.Background(), tt.method, "/raw/plain", http.NoBody)
			srv.echo.ServeHTTP(httptest.NewRecorder(), req)

			access := findAccessLine(t, log)
			assert.Equal(t, tt.wantLine, access.values[otelHTTPMethod], "access line http.request.method")
			assert.True(t, strings.HasPrefix(access.msg, tt.wantLine+" "),
				"access line message starts with the rendered method: %q", access.msg)

			spans := exporter.GetSpans()
			require.Len(t, spans, 1)
			attrs := map[attribute.Key]string{}
			for _, attr := range spans[0].Attributes {
				attrs[attr.Key] = attr.Value.String()
			}
			assert.Equal(t, tt.wantSpan, attrs[semconv.HTTPRequestMethodKey], "span http.request.method")
			original, hasOriginal := attrs[semconv.HTTPRequestMethodOriginalKey]
			assert.Equal(t, tt.wantOriginal != "", hasOriginal, "span http.request.method_original presence")
			assert.Equal(t, tt.wantOriginal, original, "span http.request.method_original")

			if tt.wantOriginal == "" && tt.wantLine == other {
				assert.NotContains(t, access.msg, tt.method, "the token must not reach the access message")
				assert.NotContains(t, spans[0].Name, tt.method, "the token must not reach the span name")
				for key, value := range attrs {
					assert.NotContains(t, value, tt.method, "the token must not reach span attribute %s", key)
				}
			}
		})
	}
}

// TestAccessLineKeepsTheErrorMessage pins ADR-083's split for the access line (#2218): a log
// field is an on-platform sink, so the line keeps a handler error's message even in production
// posture, where the "unhandled error" line logs only its type, and FilterConfig.ErrorRedactor
// is the seam that redacts it by content. The span drops the message instead
// (TestServerSpanStatusNeverCarriesHandlerErrorText). The logger is real: the redaction lives
// in LogEventAdapter.Err.
func TestAccessLineKeepsTheErrorMessage(t *testing.T) {
	const redacted = "REDACTED-BY-OPERATOR-HOOK"

	tests := []struct {
		name     string
		redactor func(error) string
		want     string
	}{
		{name: "without_redactor_keeps_the_message", want: detailGateErrorText},
		{name: "redactor_reaches_the_access_line", redactor: func(error) string { return redacted }, want: redacted},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				filterCfg := logger.DefaultFilterConfig()
				filterCfg.ErrorRedactor = tt.redactor
				srv := newDetailGateServer(config.EnvProduction, false,
					logger.NewWithFilter("error", false, filterCfg))
				serveDetailGateRoute(t, srv, detailGateErrorRoute)
			})

			assert.Equal(t, tt.want, findActionLine(t, out)["error"])
		})
	}
}
