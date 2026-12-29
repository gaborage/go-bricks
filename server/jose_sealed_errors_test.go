package server

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gaborage/go-bricks/jose"
	jositest "github.com/gaborage/go-bricks/jose/testing"
	"github.com/gaborage/go-bricks/logger"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// joseStatusResp is a sealed response whose status the handler chooses, valid or not.
type joseStatusResp struct {
	_      struct{} `jose:"sign=our-key,encrypt=peer-key"`
	Token  string   `json:"token"`
	status int
}

func (r joseStatusResp) ResultMeta() (status int, headers http.Header, data any) {
	return r.status, http.Header{"X-Handler": {"set"}}, r
}

type joseStatusHandler = HandlerFunc[taggedReq, joseStatusResp]

// newJOSEServer registers handler on a real Server, whose recover and error-handler chain is
// what answers a panic.
func newJOSEServer(resolver jose.KeyResolver, log logger.Logger, handler joseStatusHandler, opts ...HandlerRegistryOption) *Server {
	srv := New(newTestConfig("", "", ""), log)
	hr := NewHandlerRegistry(srv.cfg, append([]HandlerRegistryOption{WithJOSEResolver(resolver)}, opts...)...)
	POST(hr, srv.ModuleGroup(), "/tokens", handler)
	return srv
}

func postTokens(srv *Server, contentType, body string) *httptest.ResponseRecorder {
	return serveAdmission(srv, http.MethodPost, "/tokens", "", contentType, body)
}

func (f *joseFixture) sealedRequest(t *testing.T) string {
	t.Helper()
	return jositest.SealForTest(t, []byte(`{"pan":"test-pan-001"}`), f.peerOutbound(), f.resolver)
}

func (f *joseFixture) openResponse(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	plain, _ := jositest.OpenForTest(t, rec.Body.String(), f.peerInbound(), f.resolver)
	var body map[string]any
	require.NoError(t, json.Unmarshal(plain, &body))
	return body
}

// TestJOSEVerifiedRequestAlwaysGetsASealedResponse pins the invariant in wiki/jose.md for every
// way a handler can end: a verified peer opens each body, which carries a status the wire can
// hold and the trace header.
func TestJOSEVerifiedRequestAlwaysGetsASealedResponse(t *testing.T) {
	f := newJOSEFixture(t)
	succeed := func(status int) joseStatusHandler {
		return func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
			return joseStatusResp{Token: "tok", status: status}, nil
		}
	}
	fail := func(status int) joseStatusHandler {
		return func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
			return joseStatusResp{}, NewBaseAPIError("CARD_BLOCKED", "Card is blocked", status)
		}
	}
	tests := []struct {
		name       string
		handler    joseStatusHandler
		wantStatus int
		wantCode   string // the sealed error code; empty for a success
	}{
		{name: "success", handler: succeed(http.StatusCreated), wantStatus: http.StatusCreated},
		{name: "success_status_0", handler: succeed(0), wantStatus: http.StatusOK},
		{name: "success_status_204", handler: succeed(http.StatusNoContent), wantStatus: http.StatusNoContent},
		{name: "success_status_304", handler: succeed(http.StatusNotModified), wantStatus: http.StatusNotModified},
		{name: "success_status_99", handler: succeed(99), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "success_status_101", handler: succeed(http.StatusSwitchingProtocols), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "success_status_700", handler: succeed(700), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "success_status_1000", handler: succeed(1000), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "business_error", handler: fail(http.StatusUnprocessableEntity), wantStatus: http.StatusUnprocessableEntity, wantCode: "CARD_BLOCKED"},
		{name: "error_status_0", handler: fail(0), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "error_status_99", handler: fail(99), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "error_status_101", handler: fail(http.StatusSwitchingProtocols), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "error_status_700", handler: fail(700), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "error_status_1000", handler: fail(1000), wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
		{name: "panic", handler: func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
			panic("panic-value")
		}, wantStatus: http.StatusInternalServerError, wantCode: errCodeInternalError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newJOSEServer(f.resolver, &testLogger{}, tt.handler)

			rec := postTokens(srv, jose.ContentType, f.sealedRequest(t))

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.NotEmpty(t, validateTraceParent(rec.Header().Get(gobrickstrace.HeaderTraceParent)))
			if tt.wantStatus == http.StatusNoContent || tt.wantStatus == http.StatusNotModified {
				assert.Empty(t, rec.Body.String())
				return
			}
			require.Equal(t, jose.ContentType, rec.Header().Get(echo.HeaderContentType))
			body := f.openResponse(t, rec)
			if tt.wantCode == "" {
				assert.Equal(t, map[string]any{"token": "tok"}, body)
				assert.Equal(t, "set", rec.Header().Get("X-Handler"))
				return
			}
			assert.Equal(t, tt.wantCode, joseErrorObject(t, body)["code"])
			assert.Contains(t, body, "meta")
			assert.Empty(t, rec.Header().Get("X-Handler"), "an unusable status is judged before any header is written")
			if tt.wantCode == errCodeInternalError {
				assert.Equal(t, msgInternalErrorProd, joseErrorObject(t, body)["message"])
			}
		})
	}
}

// failingSignResolver serves the inbound keys and breaks the outbound signing key from the
// request on, so registration succeeds and only sealing fails.
type failingSignResolver struct {
	jose.KeyResolver
	armed atomic.Bool
	fail  func() (*rsa.PrivateKey, error)
	opens atomic.Int32
}

func (r *failingSignResolver) PrivateKey(kid string) (*rsa.PrivateKey, error) {
	// The first private-key read of a request decrypts it; every later one signs.
	if r.armed.Load() && r.opens.Add(1) > 1 {
		return r.fail()
	}
	return r.KeyResolver.PrivateKey(kid)
}

func resolverError(status int) *jose.Error {
	return &jose.Error{Code: "HSM_DOWN", Message: "key store unavailable", Status: status}
}

// TestJOSEFailedSealAnswersMinimalPlaintext pins the one plaintext answer a verified peer can
// get: sealing itself failed, by an error or a panic, and nothing says the body is sealed.
func TestJOSEFailedSealAnswersMinimalPlaintext(t *testing.T) {
	outcomes := []struct {
		name    string
		handler joseStatusHandler
	}{
		{name: "success", handler: func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) { return joseStatusResp{}, nil }},
		{name: "business_error", handler: func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
			return joseStatusResp{}, NewBusinessLogicError("CARD_BLOCKED", "Card is blocked")
		}},
		{name: "panic", handler: func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) { panic("panic-value") }},
	}
	failures := []struct {
		name     string
		fail     func() (*rsa.PrivateKey, error)
		wantCode string
	}{
		{name: "seal_error", fail: func() (*rsa.PrivateKey, error) { return nil, errors.New("signing key gone") }, wantCode: errCodeInternalError},
		{name: "seal_panic", fail: func() (*rsa.PrivateKey, error) { panic("seal-panic-value") }, wantCode: errCodeJOSEOutboundFailed},
		{name: "resolver_status_net_http_refuses", fail: func() (*rsa.PrivateKey, error) { return nil, resolverError(1000) }, wantCode: "HSM_DOWN"},
		{name: "resolver_status_above_599", fail: func() (*rsa.PrivateKey, error) { return nil, resolverError(700) }, wantCode: "HSM_DOWN"},
	}
	f := newJOSEFixture(t)
	for _, o := range outcomes {
		for _, fl := range failures {
			t.Run(o.name+"_"+fl.name, func(t *testing.T) {
				resolver := &failingSignResolver{KeyResolver: f.resolver, fail: fl.fail}
				log := &testLogger{}
				mp := obtest.NewTestMeterProvider()
				srv := newJOSEServer(resolver, log, o.handler, WithJOSELogger(log), WithJOSEMeterProvider(mp))
				sealed := f.sealedRequest(t)
				resolver.armed.Store(true)

				rec := postTokens(srv, jose.ContentType, sealed)

				assert.Equal(t, http.StatusInternalServerError, rec.Code)
				assert.Equal(t, echo.MIMEApplicationJSON, rec.Header().Get(echo.HeaderContentType))
				var body map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, fl.wantCode, body["code"])
				assert.Len(t, body, 2, "only code and message leave unsealed")
				m := obtest.FindMetric(mp.Collect(t), joseFailureCounter)
				require.NotNil(t, m)
				sum, ok := m.Data.(metricdata.Sum[int64])
				require.True(t, ok)
				require.Len(t, sum.DataPoints, 1)
				assert.Equal(t, int64(1), sum.DataPoints[0].Value, "one failed seal is counted once")
				assertNoSinkCarries(t, "seal-panic-value", rec, log, nil)
			})
		}
	}
}

// TestJOSEAbortWhileSealingReachesNetHTTP pins that the abort sentinel is not a seal failure:
// it drops the connection, as everywhere else in the server.
func TestJOSEAbortWhileSealingReachesNetHTTP(t *testing.T) {
	f := newJOSEFixture(t)
	resolver := &failingSignResolver{KeyResolver: f.resolver, fail: func() (*rsa.PrivateKey, error) { panic(http.ErrAbortHandler) }}
	srv := newJOSEServer(resolver, &testLogger{}, func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
		return joseStatusResp{}, nil
	})
	sealed := f.sealedRequest(t)
	resolver.armed.Store(true)

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() { postTokens(srv, jose.ContentType, sealed) })
}

// TestJOSESealPanicIsLoggedWithoutAJOSELogger pins that a recovered seal panic always leaves its
// type and stack in the log: the registry's logger reports it when no JOSE logger is wired.
func TestJOSESealPanicIsLoggedWithoutAJOSELogger(t *testing.T) {
	f := newJOSEFixture(t)
	resolver := &failingSignResolver{KeyResolver: f.resolver, fail: func() (*rsa.PrivateKey, error) { panic("seal-panic-value") }}
	log := &testLogger{}
	srv := newJOSEServer(resolver, &testLogger{}, func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
		return joseStatusResp{}, nil
	}, WithLogger(log))
	sealed := f.sealedRequest(t)
	resolver.armed.Store(true)

	rec := postTokens(srv, jose.ContentType, sealed)

	entries := log.logEntries()
	require.Len(t, entries, 1)
	assert.Equal(t, "Panic recovered", entries[0].msg)
	assert.Equal(t, "string", entries[0].values["panic_type"])
	assert.Contains(t, entries[0].values["stack"], "failingSignResolver")
	assertNoSinkCarries(t, "seal-panic-value", rec, log, nil)
}

// TestJOSEUnusableStatusIsLoggedNotCounted pins how a handler's bad status is reported: as an
// unhandled error, not as a JOSE failure.
func TestJOSEUnusableStatusIsLoggedNotCounted(t *testing.T) {
	f := newJOSEFixture(t)
	log := &testLogger{}
	mp := obtest.NewTestMeterProvider()
	srv := newJOSEServer(f.resolver, log, func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
		return joseStatusResp{}, NewBaseAPIError("CARD_BLOCKED", "Card is blocked", 1000)
	}, WithLogger(log), WithJOSELogger(log), WithJOSEMeterProvider(mp))

	postTokens(srv, jose.ContentType, f.sealedRequest(t))

	assert.Nil(t, obtest.FindMetric(mp.Collect(t), joseFailureCounter))
	entries := log.logEntries()
	_, unhandled := splitTenantRefusalLogs(entries)
	assert.Len(t, unhandled, 1)
	named := slices.IndexFunc(entries, func(e testLogEntry) bool { return e.values["code"] == "CARD_BLOCKED" })
	require.GreaterOrEqual(t, named, 0, "the handler's own error is not in the log")
	assert.Equal(t, "1000", entries[named].values["handler_status"])
}

// TestJOSEUnverifiedRequestStaysPlaintext pins the other half of the invariant: before the peer
// is verified nothing is sealed, a refusal carries no trace header, and a panic answers the
// standard envelope.
func TestJOSEUnverifiedRequestStaysPlaintext(t *testing.T) {
	f := newJOSEFixture(t)
	var unreached joseStatusHandler = func(taggedReq, HandlerContext) (joseStatusResp, IAPIError) {
		panic("the handler ran for an unverified request")
	}
	sealed := f.sealedRequest(t)
	flipped := byte('A')
	if sealed[len(sealed)-10] == flipped {
		flipped = 'B'
	}
	tampered := sealed[:len(sealed)-10] + string(flipped) + sealed[len(sealed)-9:]
	for _, tt := range []struct {
		name, contentType, body, wantCode string
		wantStatus                        int
	}{
		{name: "tampered", contentType: jose.ContentType, body: tampered, wantStatus: http.StatusUnauthorized, wantCode: "JOSE_DECRYPT_FAILED"},
		{name: "wrong_content_type", contentType: echo.MIMEApplicationJSON, body: `{"pan":"x"}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: errCodeJOSEPlaintextRejected},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := postTokens(newJOSEServer(f.resolver, &testLogger{}, unreached), tt.contentType, tt.body)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Equal(t, echo.MIMEApplicationJSON, rec.Header().Get(echo.HeaderContentType))
			assert.Empty(t, rec.Header().Get(gobrickstrace.HeaderTraceParent))
			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tt.wantCode, body["code"])
			assert.Len(t, body, 2)
		})
	}
	t.Run("panic_before_verification", func(t *testing.T) {
		// The resolver panics on the first private-key read, which decrypts the request.
		resolver := &failingSignResolver{KeyResolver: f.resolver, fail: func() (*rsa.PrivateKey, error) { panic("panic-value") }}
		srv := newJOSEServer(resolver, &testLogger{}, unreached)
		resolver.armed.Store(true)
		resolver.opens.Store(1)

		rec := postTokens(srv, jose.ContentType, sealed)

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, echo.MIMEApplicationJSON, rec.Header().Get(echo.HeaderContentType))
		var resp APIResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.Error)
		assert.Equal(t, errCodeInternalError, resp.Error.Code)
	})
}
