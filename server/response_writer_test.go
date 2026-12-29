package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/jose"
	"github.com/gaborage/go-bricks/logger"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// shapeOutcome is how a handler ends, whatever its route's wire shape.
type shapeOutcome func() (status int, apiErr IAPIError)

func succeedWith(status int) shapeOutcome {
	return func() (int, IAPIError) { return status, nil }
}

func failWith(status int) shapeOutcome {
	return func() (int, IAPIError) {
		return 0, NewBaseAPIError("CARD_BLOCKED", "Card is blocked", status)
	}
}

// wireShape serves an outcome on a real Server, whose recover and error-handler chain answers a
// panic, and reads the shape's own body: its data or its error object.
type wireShape struct {
	name        string
	contentType string
	serve       func(t *testing.T, outcome shapeOutcome) *httptest.ResponseRecorder
	read        func(t *testing.T, rec *httptest.ResponseRecorder) (data, errorObject map[string]any)
}

func wireShapes(t *testing.T) []wireShape {
	t.Helper()
	f := newJOSEFixture(t)
	servePlain := func(opts ...RouteOption) func(*testing.T, shapeOutcome) *httptest.ResponseRecorder {
		return func(_ *testing.T, outcome shapeOutcome) *httptest.ResponseRecorder {
			srv := New(newTestConfig("", "", ""), &testLogger{})
			POST(NewHandlerRegistry(srv.cfg), srv.ModuleGroup(), "/tokens", func(struct{}, HandlerContext) (Result[map[string]string], IAPIError) {
				status, apiErr := outcome()
				return Result[map[string]string]{
					Data: map[string]string{"token": "tok"}, Status: status, Headers: http.Header{"X-Handler": {"set"}},
				}, apiErr
			}, opts...)
			return postTokens(srv, echo.MIMEApplicationJSON, `{}`)
		}
	}
	decode := func(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body
	}
	object := func(body map[string]any, key string) map[string]any {
		nested, _ := body[key].(map[string]any)
		return nested
	}
	return []wireShape{
		{
			name: "enveloped", contentType: echo.MIMEApplicationJSON, serve: servePlain(),
			read: func(t *testing.T, rec *httptest.ResponseRecorder) (data, errorObject map[string]any) {
				body := decode(t, rec)
				require.Contains(t, body, "meta")
				return object(body, "data"), object(body, "error")
			},
		},
		{
			name: "raw", contentType: echo.MIMEApplicationJSON, serve: servePlain(WithRawResponse()),
			read: func(t *testing.T, rec *httptest.ResponseRecorder) (data, errorObject map[string]any) {
				body := decode(t, rec)
				require.NotContains(t, body, "meta")
				if _, failed := body["code"]; failed {
					return nil, body
				}
				return body, nil
			},
		},
		{
			name: "jose", contentType: jose.ContentType,
			serve: func(t *testing.T, outcome shapeOutcome) *httptest.ResponseRecorder {
				srv := newJOSEServer(f.resolver, &testLogger{}, func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
					status, apiErr := outcome()
					return joseStatusResp{Token: "tok", status: status}, apiErr
				})
				return postTokens(srv, jose.ContentType, f.sealedRequest(t))
			},
			read: func(t *testing.T, rec *httptest.ResponseRecorder) (data, errorObject map[string]any) {
				body := f.openResponse(t, rec)
				if _, failed := body["error"]; failed {
					require.Contains(t, body, "meta")
					return nil, object(body, "error")
				}
				return body, nil
			},
		},
	}
}

// TestEveryWireShapeAnswersTheSameOutcomes drives the rules the three shapes share: status 0 on
// a success means 200, 204 and 304 carry no body, a status no response can carry and a panic
// answer the shape's own 500, and every answer carries the trace header.
func TestEveryWireShapeAnswersTheSameOutcomes(t *testing.T) {
	const internal = http.StatusInternalServerError
	outcomes := []struct {
		name       string
		outcome    shapeOutcome
		wantStatus int
		wantCode   string // the error code; empty for a success
	}{
		{name: "success", outcome: succeedWith(http.StatusCreated), wantStatus: http.StatusCreated},
		{name: "success_status_0", outcome: succeedWith(0), wantStatus: http.StatusOK},
		{name: "success_status_204", outcome: succeedWith(http.StatusNoContent), wantStatus: http.StatusNoContent},
		{name: "success_status_304", outcome: succeedWith(http.StatusNotModified), wantStatus: http.StatusNotModified},
		{name: "success_status_99", outcome: succeedWith(99), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "success_status_101", outcome: succeedWith(http.StatusSwitchingProtocols), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "success_status_700", outcome: succeedWith(700), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "success_status_1000", outcome: succeedWith(1000), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "business_error", outcome: failWith(http.StatusUnprocessableEntity), wantStatus: http.StatusUnprocessableEntity, wantCode: "CARD_BLOCKED"},
		{name: "error_status_0", outcome: failWith(0), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "error_status_99", outcome: failWith(99), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "error_status_101", outcome: failWith(http.StatusSwitchingProtocols), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "error_status_700", outcome: failWith(700), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "error_status_1000", outcome: failWith(1000), wantStatus: internal, wantCode: errCodeInternalError},
		{name: "panic", outcome: func() (int, IAPIError) { panic("panic-value") }, wantStatus: internal, wantCode: errCodeInternalError},
	}
	for _, shape := range wireShapes(t) {
		for _, tt := range outcomes {
			t.Run(shape.name+"_"+tt.name, func(t *testing.T) {
				shape.assertAnswer(t, shape.serve(t, tt.outcome), tt.wantStatus, tt.wantCode)
			})
		}
	}
}

// assertAnswer checks rec in s's shape; an empty wantCode is a success.
func (s *wireShape) assertAnswer(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	assert.Equal(t, wantStatus, rec.Code)
	assert.NotEmpty(t, validateTraceParent(rec.Header().Get(gobrickstrace.HeaderTraceParent)))
	if wantStatus == http.StatusNoContent || wantStatus == http.StatusNotModified {
		assert.Empty(t, rec.Body.String())
		assert.Equal(t, "set", rec.Header().Get("X-Handler"))
		return
	}
	require.Equal(t, s.contentType, rec.Header().Get(echo.HeaderContentType))
	data, errorObject := s.read(t, rec)
	if wantCode == "" {
		assert.Equal(t, map[string]any{"token": "tok"}, data)
		assert.Equal(t, "set", rec.Header().Get("X-Handler"))
		return
	}
	assert.Equal(t, wantCode, errorObject["code"])
	assert.Empty(t, rec.Header().Get("X-Handler"), "an unusable status is judged before any header is written")
	if wantCode == errCodeInternalError {
		assert.Equal(t, msgInternalErrorProd, errorObject["message"])
	}
}

// TestResponseWriterNeverReplacesACommittedResponse pins the guard for a result as for an error:
// what the handler already wrote itself stands, whatever it returns.
func TestResponseWriterNeverReplacesACommittedResponse(t *testing.T) {
	for _, raw := range []bool{false, true} {
		for name, apiErr := range map[string]IAPIError{"result": nil, "error": NewBadRequestError("nope")} {
			rec := httptest.NewRecorder()
			c := newEngine().NewContext(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody), rec)
			require.NoError(t, c.String(http.StatusAccepted, "written by the handler"))

			err := newRouteResponseWriter(newTestConfig("", "", ""), nil, raw, nil).write(c, NewResult(http.StatusOK, "tok"), apiErr)

			require.NoError(t, err, name)
			assert.Equal(t, http.StatusAccepted, rec.Code, name)
			assert.Equal(t, "written by the handler", rec.Body.String(), name)
		}
	}
}

// TestResponseWriterLogsTheHandlersUnusableStatus pins that the log names what the handler
// returned, which the 500 on the wire replaces.
func TestResponseWriterLogsTheHandlersUnusableStatus(t *testing.T) {
	log := &testLogger{}
	c := newEngine().NewContext(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody), httptest.NewRecorder())

	err := newRouteResponseWriter(newTestConfig("", "", ""), log, false, nil).write(c, nil, NewBaseAPIError("CARD_BLOCKED", "Card is blocked", 1000))

	require.EqualError(t, err, "handler returned status 1000, which a response cannot carry")
	entries := log.logEntries()
	require.Len(t, entries, 1)
	assert.Equal(t, "handler returned a status no response can carry", entries[0].msg)
	assert.Equal(t, "1000", entries[0].values["handler_status"])
	assert.Equal(t, "CARD_BLOCKED", entries[0].values["code"])
}

// contextLogger records the context each line is bound to.
type contextLogger struct {
	*testLogger
	bound []any
}

func (l *contextLogger) WithContext(ctx any) logger.Logger {
	l.bound = append(l.bound, ctx)
	return l
}

// TestRawEncoderLogsDroppedMeta pins the debug line a raw route leaves when a handler's meta has
// nowhere to go: once, bound to the request, and not for a result without meta.
func TestRawEncoderLogsDroppedMeta(t *testing.T) {
	for _, tt := range []struct {
		name      string
		meta      map[string]any
		wantLines int
	}{
		{name: "with_meta", meta: map[string]any{"total": 3}, wantLines: 1},
		{name: "without_meta"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log := &contextLogger{testLogger: &testLogger{}}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
			c := newEngine().NewContext(req, httptest.NewRecorder())

			err := newRouteResponseWriter(newTestConfig("", "", ""), log, true, nil).write(c, NewResultWithMeta(http.StatusOK, "tok", tt.meta), nil)

			require.NoError(t, err)
			assert.Len(t, log.logEntries(), tt.wantLines)
			require.Len(t, log.bound, tt.wantLines)
			for _, ctx := range log.bound {
				assert.Same(t, req.Context(), ctx)
			}
		})
	}
}
