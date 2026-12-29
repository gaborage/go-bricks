package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// Test constants for common values
const (
	testReadyRoute    = "/ready"
	testAPIV1Path     = "/api/v1"
	apiTestURL        = "/api/v1/test"
	healthRoute       = "/health"
	customHealthRoute = "/custom-health"
	apiRoute          = "/api/v1/status"
	statusRoute       = "/status"
)

// testLogEntry captures a single log emission with its level, message, structured field
// keys, and (for Str, Err and Bytes fields) the values actually recorded — Str
// post-filtering when the owning testLogger carries a SensitiveDataFilter, so tests can
// assert on masking.
type testLogEntry struct {
	level  string
	msg    string
	fields []string
	values map[string]string
}

// testLogger is a fake logger.Logger. When filter is non-nil, Str() applies the real
// logger.SensitiveDataFilter (mirroring logger.LogEventAdapter.Str) so tests can verify
// that values routed through the framework logger are actually masked.
type testLogger struct {
	mu      sync.Mutex
	entries []string
	logs    []testLogEntry
	filter  *logger.SensitiveDataFilter
}

type testLogEvent struct {
	logger *testLogger
	level  string
	fields []string
	values map[string]string
}

func (l *testLogger) Info() logger.LogEvent  { return &testLogEvent{logger: l, level: "info"} }
func (l *testLogger) Error() logger.LogEvent { return &testLogEvent{logger: l, level: "error"} }
func (l *testLogger) Debug() logger.LogEvent { return &testLogEvent{logger: l, level: "debug"} }
func (l *testLogger) Warn() logger.LogEvent  { return &testLogEvent{logger: l, level: "warn"} }
func (l *testLogger) Fatal() logger.LogEvent { return &testLogEvent{logger: l, level: "fatal"} }
func (l *testLogger) WithContext(any) logger.Logger {
	return l
}

func (l *testLogger) WithFields(map[string]any) logger.Logger {
	return l
}

// logEntries returns a copy of all captured log entries.
func (l *testLogger) logEntries() []testLogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := make([]testLogEntry, len(l.logs))
	copy(cp, l.logs)
	return cp
}

func (e *testLogEvent) Msg(msg string) {
	e.logger.mu.Lock()
	defer e.logger.mu.Unlock()
	e.logger.entries = append(e.logger.entries, fmt.Sprintf("%s:%s", e.level, msg))
	e.logger.logs = append(e.logger.logs, testLogEntry{level: e.level, msg: msg, fields: e.fields, values: e.values})
}

func (e *testLogEvent) Msgf(format string, args ...any) { e.Msg(fmt.Sprintf(format, args...)) }

// Err records the VALUE, not just the field name: appendErrorDetail's debug
// branch writes through Err (#1182), so a double that dropped it would make
// every debug-detail assertion in this file vacuous. The raw message is what a
// logger with no ErrorRedactor writes, which is the case these tests exercise —
// redaction is deliberately NOT reimplemented here. It belongs to the real
// LogEventAdapter, and TestErrorDetailGoesThroughTheErrorRedactor drives a real
// filtered logger to prove it.
func (e *testLogEvent) Err(err error) logger.LogEvent {
	if err == nil {
		// zerolog emits nothing for a nil error and LogEventAdapter.Err returns
		// before touching the event, so recording the field name here would let a
		// test assert a field the real sink never writes.
		return e
	}
	e.fields = append(e.fields, "error")
	if e.values == nil {
		e.values = make(map[string]string)
	}
	e.values["error"] = err.Error()
	return e
}

func (e *testLogEvent) Str(key, value string) logger.LogEvent {
	e.fields = append(e.fields, key)
	if e.logger.filter != nil {
		value = e.logger.filter.FilterString(key, value)
	}
	if e.values == nil {
		e.values = make(map[string]string)
	}
	e.values[key] = value
	return e
}

func (e *testLogEvent) Int(key string, val int) logger.LogEvent {
	return e.Str(key, strconv.Itoa(val))
}

func (e *testLogEvent) Int64(key string, _ int64) logger.LogEvent {
	e.fields = append(e.fields, key)
	return e
}

func (e *testLogEvent) Uint64(key string, _ uint64) logger.LogEvent {
	e.fields = append(e.fields, key)
	return e
}

func (e *testLogEvent) Dur(key string, _ time.Duration) logger.LogEvent {
	e.fields = append(e.fields, key)
	return e
}

// Interface records the value as a structured logger renders it, so a needle scan reads it.
func (e *testLogEvent) Interface(key string, val any) logger.LogEvent {
	return e.Str(key, testutil.LogValueText(val))
}

func (e *testLogEvent) Bytes(key string, val []byte) logger.LogEvent {
	e.fields = append(e.fields, key)
	if e.values == nil {
		e.values = make(map[string]string)
	}
	e.values[key] = string(val)
	return e
}

func (e *testLogEvent) Bool(key string, _ bool) logger.LogEvent {
	e.fields = append(e.fields, key)
	return e
}
func (e *testLogEvent) Enabled() bool { return true }

// Test helpers for common setup patterns
func newTestConfig(basePath, healthRoute, readyRoute string) *config.Config {
	return &config.Config{
		App: config.AppConfig{
			Name:    "test-service",
			Version: "1.0.0",
			Env:     "development",
		},
		Server: config.ServerConfig{
			Host: "127.0.0.1",
			Port: 0,
			Timeout: config.TimeoutConfig{
				Read:  50 * time.Millisecond,
				Write: 50 * time.Millisecond,
			},
			Path: config.PathConfig{
				Base:   basePath,
				Health: healthRoute,
				Ready:  readyRoute,
			},
		},
	}
}

func newTestServer(basePath, healthRoute, readyRoute string) *Server {
	cfg := newTestConfig(basePath, healthRoute, readyRoute)
	log := &testLogger{}
	return New(cfg, log)
}

func assertHTTPGetResponse(t *testing.T, server *Server, path string, expectedStatus int, expectedBody ...string) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
	rec := httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)

	assert.Equal(t, expectedStatus, rec.Code)
	if len(expectedBody) > 0 {
		assert.Contains(t, rec.Body.String(), expectedBody[0])
	}
}

func assertHealthEndpoints(t *testing.T, server *Server, healthPath, readyPath string) {
	// Test health endpoint
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, healthPath, http.NoBody)
	rec := httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Test ready endpoint with JSON validation
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, readyPath, http.NoBody)
	rec = httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// The fallback answers the same verdict-only body the App's override does (ADR-120).
	assert.JSONEq(t, probeTestReadyBody, rec.Body.String())
}

func TestServerNewInitializesEchoAndRoutes(t *testing.T) {
	srv := newTestServer("", "", "")
	require.NotNil(t, srv)

	e := srv.echo
	require.NotNil(t, e)
	// HideBanner/HidePort moved to StartConfig in Echo v5
	require.NotNil(t, e.Validator)

	// Test default health endpoints
	assertHealthEndpoints(t, srv, healthRoute, testReadyRoute)
}

// TestServerEnginesUseMaskingRouter pins that both engines newServer builds, the application
// engine and the probe listener's, carry the maskingRouter, so an echo.New() there (whose
// foreign router renders every path as the bare maskToken) fails here.
func TestServerEnginesUseMaskingRouter(t *testing.T) {
	srv := newProbeTestServer(newProbeTestConfig(""), &testLogger{})

	require.NotNil(t, srv.probes.echo)
	assert.IsType(t, &maskingRouter{}, srv.echo.Router(), "application engine")
	assert.IsType(t, &maskingRouter{}, srv.probes.echo.Router(), "probe engine")
}

// A module route under the base path renders masked on the application engine, and an
// unmatched request renders value-free.
func TestServerModuleRoutesRenderMaskedPaths(t *testing.T) {
	srv := newTestServer("/svc", "", "")
	masked := recordMaskedPaths(srv.echo)
	srv.ModuleGroup().Add(http.MethodGet, "/cards/:pan", func(c HandlerContext) error {
		return c.String(http.StatusOK, "")
	})

	assert.Equal(t, http.StatusOK, serveEngine(srv.echo, http.MethodGet, "/svc/cards/"+parityPAN).Code)
	assert.Equal(t, http.StatusNotFound, serveEngine(srv.echo, http.MethodGet, "/nope/"+parityPAN).Code)
	assert.Equal(t, []string{"/svc/cards/REDACTED", maskToken}, *masked)
}

func TestServerNewRegistersProbeDescriptors(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)

	newTestServer(testAPIV1Path, customHealthRoute, statusRoute)

	const pkg = "github.com/gaborage/go-bricks/server"
	assert.ElementsMatch(t, []RouteDescriptor{
		{Method: http.MethodGet, Path: "/api/v1/custom-health", HandlerID: "GET:/api/v1/custom-health", HandlerName: "healthCheck", Package: pkg},
		{Method: http.MethodHead, Path: "/api/v1/custom-health", HandlerID: "HEAD:/api/v1/custom-health", HandlerName: "healthCheck", Package: pkg},
		{Method: http.MethodGet, Path: "/api/v1/status", HandlerID: "GET:/api/v1/status", HandlerName: "dispatchReady", Package: pkg},
		{Method: http.MethodHead, Path: "/api/v1/status", HandlerID: "HEAD:/api/v1/status", HandlerName: "dispatchReady", Package: pkg},
	}, DefaultRouteRegistry.Routes())
}

// TestServerNewRegistersProbeListenerDescriptors pins the route table with the probe
// listener enabled: the four probe descriptors name the probe listener and the unprefixed
// path, the application engine's 404 reservations carry no descriptor, and admission does
// not also claim the unprefixed path (TestServerReservedProbePathStillConflicts pins the
// prefixed reservation).
func TestServerNewRegistersProbeListenerDescriptors(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)
	cfg := newTestConfig(testAPIV1Path, customHealthRoute, statusRoute)
	cfg.Server.Probes.Port = 9091

	srv := New(cfg, &testLogger{})

	const pkg = "github.com/gaborage/go-bricks/server"
	assert.ElementsMatch(t, []RouteDescriptor{
		{Method: http.MethodGet, Path: "/custom-health", Listener: ListenerProbes, HandlerID: "probes:GET:/custom-health", HandlerName: "healthCheck", Package: pkg},
		{Method: http.MethodHead, Path: "/custom-health", Listener: ListenerProbes, HandlerID: "probes:HEAD:/custom-health", HandlerName: "healthCheck", Package: pkg},
		{Method: http.MethodGet, Path: "/status", Listener: ListenerProbes, HandlerID: "probes:GET:/status", HandlerName: "dispatchReady", Package: pkg},
		{Method: http.MethodHead, Path: "/status", Listener: ListenerProbes, HandlerID: "probes:HEAD:/status", HandlerName: "dispatchReady", Package: pkg},
	}, DefaultRouteRegistry.Routes())

	srv.RootGroup().Add(http.MethodGet, statusRoute, func(c HandlerContext) error { return c.String(http.StatusOK, "") })
	assert.Empty(t, srv.RouteConflicts(), "the probe listener's unprefixed path is free on the application listener")
}

// TestServerProbeListenerHandlerIDsStayUniqueAcrossListeners pins that a RootGroup route at
// the probe's unprefixed path and the probe-listener probe at that path carry distinct
// HandlerIDs, so a consumer keying its route inventory by HandlerID keeps every descriptor.
func TestServerProbeListenerHandlerIDsStayUniqueAcrossListeners(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)
	cfg := newTestConfig(testAPIV1Path, customHealthRoute, statusRoute)
	cfg.Server.Probes.Port = 9091
	srv := New(cfg, &testLogger{})

	srv.RootGroup().Add(http.MethodGet, statusRoute, func(c HandlerContext) error { return c.String(http.StatusOK, "") })
	require.Empty(t, srv.RouteConflicts())

	routes := DefaultRouteRegistry.Routes()
	atStatus := map[string]string{} // Listener -> HandlerID
	byID := map[string]RouteDescriptor{}
	for _, d := range routes {
		byID[d.HandlerID] = d
		if d.Method == http.MethodGet && d.Path == statusRoute {
			atStatus[d.Listener] = d.HandlerID
		}
	}
	assert.Equal(t, map[string]string{"": "GET:/status", ListenerProbes: "probes:GET:/status"}, atStatus)
	assert.Len(t, byID, len(routes), "an inventory keyed by HandlerID keeps every descriptor")
}

// waitForServerReady blocks until srv's ReadyCh closes, failing the test after
// two seconds.
func waitForServerReady(t *testing.T, srv *Server) {
	t.Helper()
	select {
	case <-srv.ReadyCh():
	case <-time.After(2 * time.Second):
		t.Fatal("server did not become ready within timeout")
	}
}

func shutdownAndDrain(t *testing.T, srv *Server, errCh <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	t.Cleanup(cancel)
	require.NoError(t, srv.Shutdown(ctx))

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("unexpected error from server: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not shut down in time")
	}
}

func TestServerStartAndShutdown(t *testing.T) {
	srv := newTestServer("", "", "")
	require.NotNil(t, srv)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Start()
	}()

	waitForServerReady(t, srv)
	addr, ok := srv.BoundAddr().(*net.TCPAddr)
	require.True(t, ok, "BoundAddr must be the listener's TCP address")
	assert.NotZero(t, addr.Port)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fmt.Sprintf("http://%s/health", addr.String()), http.NoBody)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	shutdownAndDrain(t, srv, errCh)
}

// requireStartRefused fails unless srv.Start returns ErrServerAlreadyStarted
// promptly; a Start that binds and serves instead would block.
func requireStartRefused(t *testing.T, srv *Server) {
	t.Helper()
	got := make(chan error, 1)
	go func() {
		got <- srv.Start()
	}()
	select {
	case err := <-got:
		require.ErrorIs(t, err, ErrServerAlreadyStarted)
	case <-time.After(2 * time.Second):
		t.Fatal("a repeated Start bound and served instead of being refused")
	}
}

// TestServerStartRejectsSecondCall pins single-use: a repeated Start is refused
// without touching the running server, while serving and after Shutdown alike.
func TestServerStartRejectsSecondCall(t *testing.T) {
	srv := newTestServer("", "", "")
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Start()
	}()
	waitForServerReady(t, srv)
	firstAddr := srv.BoundAddr()
	firstHTTP := srv.httpServer.Load()

	requireStartRefused(t, srv)
	assert.Equal(t, firstAddr, srv.BoundAddr())
	assert.Same(t, firstHTTP, srv.httpServer.Load())

	shutdownAndDrain(t, srv, errCh)
	requireStartRefused(t, srv)
	assert.Same(t, firstHTTP, srv.httpServer.Load())
}

// TestServerStartConcurrentCallsHaveOneWinner pins the latch under contention:
// of two simultaneous Starts exactly one serves and the other is refused.
func TestServerStartConcurrentCallsHaveOneWinner(t *testing.T) {
	srv := newTestServer("", "", "")
	results := make(chan error, 2)
	begin := make(chan struct{})
	for range 2 {
		go func() {
			<-begin
			results <- srv.Start()
		}()
	}
	close(begin)

	select {
	case err := <-results:
		require.ErrorIs(t, err, ErrServerAlreadyStarted, "the first Start to return must be the refused one")
	case <-time.After(2 * time.Second):
		t.Fatal("neither concurrent Start was refused")
	}
	waitForServerReady(t, srv)
	shutdownAndDrain(t, srv, results)
}

// TestServerReadyChClosesOnlyAfterHTTPServerStored pins ReadyCh to the stored
// *http.Server rather than the bound address.
func TestServerReadyChClosesOnlyAfterHTTPServerStored(t *testing.T) {
	srv := newTestServer("", "", "")
	assert.Nil(t, srv.BoundAddr())
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 43210}

	srv.onListenerBound(addr)
	assert.Equal(t, addr, srv.BoundAddr())
	select {
	case <-srv.ReadyCh():
		t.Fatal("ReadyCh closed when the listener bound, before the http.Server was stored")
	default:
	}

	httpSrv := &http.Server{}
	require.NoError(t, srv.onBeforeServe(httpSrv))
	assert.Same(t, httpSrv, srv.httpServer.Load())
	select {
	case <-srv.ReadyCh():
	default:
		t.Fatal("ReadyCh still open after the http.Server was stored")
	}

	require.NoError(t, srv.Shutdown(context.Background()))
	assert.NotPanics(t, func() { _ = srv.onBeforeServe(&http.Server{}) }, "a serve after Shutdown must not close ReadyCh again")
}

// TestServerShutdownBetweenBindAndServeVetoesStart pins the stopping latch:
// Shutdown after the listener binds and before the serve callback must make
// onBeforeServe return http.ErrServerClosed and leave ReadyCh open.
func TestServerShutdownBetweenBindAndServeVetoesStart(t *testing.T) {
	srv := newTestServer("", "", "")
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 43211}
	srv.onListenerBound(addr)
	require.NoError(t, srv.Shutdown(context.Background()))

	err := srv.onBeforeServe(&http.Server{})
	require.ErrorIs(t, err, http.ErrServerClosed)
	select {
	case <-srv.ReadyCh():
		t.Fatal("ReadyCh closed after a vetoed start")
	default:
	}
}

// TestServerShutdownAfterBeforeServeStopsStoredServer pins Shutdown after
// the serve callback has stored the *http.Server: the latch is set and the
// stored server is shut down, and ReadyCh stays closed from the successful store.
func TestServerShutdownAfterBeforeServeStopsStoredServer(t *testing.T) {
	srv := newTestServer("", "", "")
	httpSrv := &http.Server{}
	require.NoError(t, srv.onBeforeServe(httpSrv))
	select {
	case <-srv.ReadyCh():
	default:
		t.Fatal("ReadyCh still open after a successful store")
	}

	require.NoError(t, srv.Shutdown(context.Background()))
	assert.Same(t, httpSrv, srv.httpServer.Load())
	assert.True(t, srv.stopping.Load())
}

// shutdownLockFrame and shutdownLockWaitReason are the two halves awaitShutdownParked
// looks for in one goroutine's dump entry: the Shutdown frame, and the wait reason the
// runtime prints for a goroutine blocked acquiring a sync.Mutex.
const (
	shutdownLockFrame      = "go-bricks/server.(*Server).Shutdown"
	shutdownLockWaitReason = "[sync.Mutex.Lock]"
)

// shutdownProbeDeadline bounds awaitShutdownParked. It is a failure bound, not an
// ordering one: both real outcomes settle in microseconds, so only a stale probe —
// a renamed symbol, or a runtime that spells the wait reason differently — can reach
// it, and reaching it must fail the test rather than hang until go test's timeout.
const shutdownProbeDeadline = 10 * time.Second

// isClosed reports whether ch is already closed, without blocking.
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// awaitShutdownParked reports whether the Shutdown goroutine parked waiting for the
// lifecycle lock (true) or ran to completion (false). It alternates a non-blocking
// check of done with a goroutine dump, so it settles as soon as either outcome is
// decided and never sleeps for an ordering. Neither outcome arriving means the stack
// fragments no longer match what the runtime prints, so shutdownProbeDeadline fails
// the test with the last dump instead of letting the loop spin until go test's timeout.
func awaitShutdownParked(t *testing.T, done <-chan struct{}) bool {
	t.Helper()
	timer := time.NewTimer(shutdownProbeDeadline)
	defer timer.Stop()
	for {
		if isClosed(done) {
			return false
		}
		dump := testutil.GoroutineDump()
		for _, entry := range strings.Split(dump, "\n\n") {
			if strings.Contains(entry, shutdownLockFrame) && strings.Contains(entry, shutdownLockWaitReason) {
				return true
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("no goroutine matched %q and %q within %s, so the stack probe is stale; last goroutine dump:\n%s",
				shutdownLockFrame, shutdownLockWaitReason, shutdownProbeDeadline, dump)
		default:
		}
	}
}

// runShutdownProbe shuts srv down and records whether ReadyCh was already closed when
// Shutdown returned to its caller.
func runShutdownProbe(srv *Server, readyAtReturn chan<- bool, done chan<- struct{}) {
	_ = srv.Shutdown(context.Background())
	readyAtReturn <- isClosed(srv.ReadyCh())
	close(done)
}

// TestServerShutdownCannotReturnDuringTheReadinessCommit pins the serialization the
// readiness commit needs. With the commit parked between its stopping check and
// close(ready), a concurrent Shutdown must wait for the lifecycle lock instead of
// running to completion: a Shutdown that returned first would already have stopped
// the server the commit is about to report ready, so ReadyCh would close after the
// caller had been told the server was down.
func TestServerShutdownCannotReturnDuringTheReadinessCommit(t *testing.T) {
	srv := newTestServer("", "", "")

	commitParked := make(chan struct{})
	releaseCommit := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseCommit) })
	t.Cleanup(release)
	srv.testHookReadyCommit = func() {
		close(commitParked)
		<-releaseCommit
	}

	httpSrv := &http.Server{ReadHeaderTimeout: time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.onBeforeServe(httpSrv) }()
	<-commitParked

	readyAtShutdownReturn := make(chan bool, 1)
	shutdownReturned := make(chan struct{})
	go runShutdownProbe(srv, readyAtShutdownReturn, shutdownReturned)

	require.True(t, awaitShutdownParked(t, shutdownReturned),
		"Shutdown ran to completion while the readiness commit was still in flight")

	release()
	require.NoError(t, <-serveErr)
	<-shutdownReturned
	assert.True(t, <-readyAtShutdownReturn, "Shutdown returned before ReadyCh closed")

	// The commit won the lock, so Shutdown stopped the server it had stored. Echo
	// calls Serve next, and it refuses: the residual window is an ordinary graceful
	// stop, not a false readiness.
	lc := net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	assert.ErrorIs(t, httpSrv.Serve(ln), http.ErrServerClosed)
}

// TestServerShutdownBeforeStartRefusesStart pins Shutdown-before-Start: Start
// returns http.ErrServerClosed without binding or closing ReadyCh.
func TestServerShutdownBeforeStartRefusesStart(t *testing.T) {
	srv := newTestServer("", "", "")
	require.NoError(t, srv.Shutdown(context.Background()))

	err := srv.Start()
	require.ErrorIs(t, err, http.ErrServerClosed)
	assert.Nil(t, srv.BoundAddr())
	select {
	case <-srv.ReadyCh():
		t.Fatal("ReadyCh closed after a vetoed start")
	default:
	}
}

// TestServerStartRefusedEarlySealsRegistration pins that a Start refused before its route
// checks still seals registration: a later TenantOwnedGroup panics as after any Start.
func TestServerStartRefusedEarlySealsRegistration(t *testing.T) {
	errSetup := errors.New("setup failed")
	tests := []struct {
		name    string
		refuse  func(t *testing.T, srv *Server)
		wantErr error
	}{
		{
			name:    "shutdown_before_start",
			refuse:  func(t *testing.T, srv *Server) { require.NoError(t, srv.Shutdown(context.Background())) },
			wantErr: http.ErrServerClosed,
		},
		{
			name:    "setup_error",
			refuse:  func(_ *testing.T, srv *Server) { srv.setupErr = errSetup },
			wantErr: errSetup,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTenantFamilyServer(t, "")
			tt.refuse(t, srv)

			require.ErrorIs(t, srv.Start(), tt.wantErr)
			assertRegistrationPanics(t, "before Start", func() {
				TenantOwnedGroup(srv.ModuleGroup(), "/fam", fixedTenantPolicy(familyTenant))
			})
			assert.Empty(t, srv.admission.familyPrefixes())
		})
	}
}

// TestServerOnBeforeServeAppliesConfiguredTimeouts pins the timeouts Start
// applies to the http.Server, which StartConfig does not expose.
func TestServerOnBeforeServeAppliesConfiguredTimeouts(t *testing.T) {
	srv := newTestServer("", "", "")
	srv.cfg.Server.Timeout.Read = 3 * time.Second
	srv.cfg.Server.Timeout.Write = 5 * time.Second
	srv.cfg.Server.Timeout.Idle = 7 * time.Second

	httpSrv := &http.Server{}
	require.NoError(t, srv.onBeforeServe(httpSrv))

	assert.Equal(t, 3*time.Second, httpSrv.ReadTimeout)
	assert.Equal(t, 5*time.Second, httpSrv.WriteTimeout)
	assert.Equal(t, 7*time.Second, httpSrv.IdleTimeout)
	assert.Equal(t, 3*time.Second, httpSrv.ReadHeaderTimeout)
}

// TestRootGroupRegistersAtURLRoot verifies RootGroup() returns a working registrar
// rooted at the engine with NO base path applied, even when a base path is configured.
// This replaces the former Echo() accessor for framework-internal root endpoints.
func TestRootGroupRegistersAtURLRoot(t *testing.T) {
	srv := newTestServer("/api", "", "") // base path set — RootGroup must ignore it
	root := srv.RootGroup()
	require.NotNil(t, root)
	_, isRouteGroup := any(root).(*routeGroup)
	assert.True(t, isRouteGroup, "RootGroup should return the internal routeGroup wrapper")

	root.Add(http.MethodGet, "/_sys/ping", func(c HandlerContext) error {
		return c.String(http.StatusOK, "pong")
	})

	// Endpoint must sit at the URL root, NOT under the /api base path.
	assertHTTPGetResponse(t, srv, "/_sys/ping", http.StatusOK, "pong")
	assertHTTPGetResponse(t, srv, "/api/_sys/ping", http.StatusNotFound)
}

// TestRegisterReadyHandlerOverrideAndRestore verifies a custom go-bricks Handler
// overrides the readiness endpoint, and passing nil restores the framework default.
func TestRegisterReadyHandlerOverrideAndRestore(t *testing.T) {
	srv := newTestServer("", "", "")

	// Override with a custom handler.
	srv.RegisterReadyHandler(func(c HandlerContext) error {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"status": "draining"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, testReadyRoute, http.NoBody)
	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var payload map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.Equal(t, "draining", payload["status"])

	// nil restores the default ready handler (200 + status:ready).
	srv.RegisterReadyHandler(nil)
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, testReadyRoute, http.NoBody)
	rec = httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var restored map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &restored))
	assert.Equal(t, "ready", restored["status"])
}

func serveReady(srv *Server, method string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, testReadyRoute, http.NoBody)
	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)
	return rec
}

// TestServerDispatchReadyStopping pins that once Shutdown sets the stopping latch, /ready
// answers 503 on GET and HEAD ahead of a RegisterReadyHandler override, which answers as
// registered before Shutdown and never runs after it, while /health still answers 200.
func TestServerDispatchReadyStopping(t *testing.T) {
	srv := newTestServer("", "", "")
	calls := 0
	srv.RegisterReadyHandler(func(c HandlerContext) error {
		calls++
		return c.JSON(http.StatusOK, map[string]string{"status": "custom"})
	})

	before := serveReady(srv, http.MethodGet)
	assert.Equal(t, http.StatusOK, before.Code)
	assert.JSONEq(t, `{"status":"custom"}`, before.Body.String())
	require.Equal(t, 1, calls)

	require.NoError(t, srv.Shutdown(context.Background()))

	get := serveReady(srv, http.MethodGet)
	assert.Equal(t, http.StatusServiceUnavailable, get.Code)
	assert.JSONEq(t, `{"status":"not ready"}`, get.Body.String())
	// Only HEAD's status is dispatchReady's; net/http drops its body on the wire.
	assert.Equal(t, http.StatusServiceUnavailable, serveReady(srv, http.MethodHead).Code)
	assert.Equal(t, 1, calls, "the override must not run while stopping")

	assertHTTPGetResponse(t, srv, healthRoute, http.StatusOK, `"status":"ok"`)
}

// TestServerDispatchReadyStoppingDuringDrain pins the serving half: a /ready request the
// listener accepted before Shutdown, dispatched once the latch is set, answers 503 while the
// drain waits on it, and the override never runs. It fails if the latch follows the drain.
func TestServerDispatchReadyStoppingDuringDrain(t *testing.T) {
	cfg := newTestConfig("", "", "")
	// The held request outlives newTestConfig's 50ms read/write timeouts.
	cfg.Server.Timeout.Read = 5 * time.Second
	cfg.Server.Timeout.Write = 5 * time.Second
	srv := New(cfg, &testLogger{})

	var calls atomic.Int32
	srv.RegisterReadyHandler(func(c HandlerContext) error {
		calls.Add(1)
		return c.JSON(http.StatusOK, map[string]string{"status": "custom"})
	})
	arrived := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv.echo.Pre(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if c.Request().URL.Path == testReadyRoute {
				once.Do(func() { close(arrived) })
				<-release
			}
			return next(c)
		}
	})

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	waitForServerReady(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+srv.BoundAddr().String()+testReadyRoute, http.NoBody)
	require.NoError(t, err)
	type result struct {
		code int
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			got <- result{err: doErr}
			return
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		got <- result{code: resp.StatusCode, body: string(body), err: readErr}
	}()
	select {
	case <-arrived:
	case res := <-got:
		t.Fatalf("/ready answered before the middleware held it: %v", res.err)
	}

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- srv.Shutdown(ctx) }()
	latched := assert.Eventually(t, srv.stopping.Load, 2*time.Second, 5*time.Millisecond,
		"Shutdown must set the latch before it drains in-flight requests")
	close(release)

	res := <-got
	require.NoError(t, res.err)
	require.NoError(t, <-shutdownDone)
	<-errCh
	if !latched {
		return
	}
	assert.Equal(t, http.StatusServiceUnavailable, res.code)
	assert.JSONEq(t, `{"status":"not ready"}`, res.body)
	assert.Zero(t, calls.Load(), "the override must not run while stopping")
}

func TestPathNormalization(t *testing.T) {
	t.Run("normalizeBasePath", func(t *testing.T) {
		tests := []struct {
			name     string
			input    string
			expected string
		}{
			{"empty string returns empty", "", ""},
			{"root path returns root", "/", "/"},
			{"adds leading slash", "api", "/api"},
			{"removes trailing slash", "/api/", "/api"},
			{"handles multiple trailing slashes", "/api///", "/api"},
			{"handles path with subdirectories", "api/v1/test", apiTestURL},
			{"handles path with subdirectories and trailing slash", "/api/v1/test/", apiTestURL},
			{"handles already normalized path", testAPIV1Path, testAPIV1Path},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := normalizeBasePath(tt.input)
				assert.Equal(t, tt.expected, result)
			})
		}
	})

	t.Run("normalizeRoutePath", func(t *testing.T) {
		tests := []struct {
			name         string
			route        string
			defaultRoute string
			expected     string
		}{
			{"empty route uses default", "", healthRoute, healthRoute},
			{"adds leading slash to route", "custom-health", healthRoute, customHealthRoute},
			{"preserves route with leading slash", customHealthRoute, healthRoute, customHealthRoute},
			{"handles root route", "/", healthRoute, "/"},
			{"handles complex route path", apiRoute, healthRoute, apiRoute},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := normalizeRoutePath(tt.route, tt.defaultRoute)
				assert.Equal(t, tt.expected, result)
			})
		}
	})

	t.Run("buildFullPath", func(t *testing.T) {
		tests := []struct {
			name     string
			basePath string
			route    string
			expected string
		}{
			{"empty base path returns route as-is", "", healthRoute, healthRoute},
			{"combines base path with route", "/api", healthRoute, "/api/health"},
			{"handles root route with base path", "/api", "/", "/api"},
			{"handles complex paths", testAPIV1Path, "/users/:id", "/api/v1/users/:id"},
			{"handles root base path", "/", healthRoute, healthRoute},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				server := &Server{basePath: tt.basePath}
				result := server.buildFullPath(tt.route)
				assert.Equal(t, tt.expected, result)
			})
		}
	})
}

func TestStatusToErrorCodeMappings(t *testing.T) {
	tests := []struct {
		status int
		code   string
	}{
		{status: http.StatusBadRequest, code: "BAD_REQUEST"},
		{status: http.StatusUnauthorized, code: "UNAUTHORIZED"},
		{status: http.StatusForbidden, code: "FORBIDDEN"},
		{status: http.StatusNotFound, code: "NOT_FOUND"},
		{status: http.StatusMethodNotAllowed, code: "METHOD_NOT_ALLOWED"},
		{status: http.StatusConflict, code: "CONFLICT"},
		{status: http.StatusRequestEntityTooLarge, code: "BODY_TOO_LARGE"},
		{status: http.StatusTooManyRequests, code: "TOO_MANY_REQUESTS"},
		{status: http.StatusServiceUnavailable, code: "SERVICE_UNAVAILABLE"},
		{status: http.StatusTeapot, code: "INTERNAL_ERROR"},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.code, statusToErrorCode(tt.status))
	}
}

// TestServerBodyLimitOverflowAnswersBodyTooLarge drives the real middleware chain and error
// handler: an over-limit body answers 413 BODY_TOO_LARGE whether or not its length is known,
// on a typed route and on a raw Handler route alike, and under a +json media type too.
func TestServerBodyLimitOverflowAnswersBodyTooLarge(t *testing.T) {
	type bodyLimitReq struct {
		Data string `json:"data"`
	}

	cfg := newTestConfig("", "", "")
	cfg.Server.BodyLimit = 1024
	srv := New(cfg, &testLogger{})
	hr := NewHandlerRegistry(srv.cfg)
	POST(hr, srv.ModuleGroup(), "/typed", func(req bodyLimitReq, _ HandlerContext) (helloResp, IAPIError) {
		return helloResp{Message: req.Data}, nil
	})
	srv.ModuleGroup().Add(http.MethodPost, "/raw", func(c HandlerContext) error {
		var v map[string]any
		if err := json.NewDecoder(c.Request().Body).Decode(&v); err != nil {
			return err
		}
		return c.JSON(http.StatusOK, v)
	})

	post := func(path, contentType string, body io.Reader) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, body)
		req.Header.Set(echo.HeaderContentType, cmp.Or(contentType, echo.MIMEApplicationJSON))
		rec := httptest.NewRecorder()
		srv.echo.ServeHTTP(rec, req)
		return rec
	}
	unknown := func(s string) io.Reader { return io.NopCloser(strings.NewReader(s)) } // NopCloser ⇒ ContentLength -1

	type answer struct {
		status  int
		code    string
		message string
	}
	tooLarge := answer{status: http.StatusRequestEntityTooLarge, code: "BODY_TOO_LARGE", message: "Request Entity Too Large"}
	oversize := `{"data":"` + strings.Repeat("x", 4096) + `"}`

	tests := []struct {
		name        string
		path        string
		contentType string // empty sends application/json
		body        io.Reader
		want        answer
	}{
		{name: "typed_known_length", path: "/typed", body: strings.NewReader(oversize), want: tooLarge},
		{name: "typed_unknown_length", path: "/typed", body: unknown(oversize), want: tooLarge},
		{name: "typed_merge_patch_unknown_length", path: "/typed", contentType: mergePatchJSON, body: unknown(oversize), want: tooLarge},
		{name: "raw_known_length", path: "/raw", body: strings.NewReader(oversize), want: tooLarge},
		{name: "raw_unknown_length", path: "/raw", body: unknown(oversize), want: tooLarge},
		{name: "typed_malformed_under_limit", path: "/typed", body: unknown(`{"data":`), want: answer{status: http.StatusBadRequest, code: "BAD_REQUEST", message: "Invalid request data"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := post(tt.path, tt.contentType, tt.body)

			assert.Equal(t, tt.want.status, rec.Code)
			var resp APIResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.NotNil(t, resp.Error)
			assert.Equal(t, tt.want.code, resp.Error.Code)
			assert.Equal(t, tt.want.message, resp.Error.Message)
		})
	}

	t.Run("typed_under_limit_unknown_length", func(t *testing.T) {
		assert.Equal(t, http.StatusOK, post("/typed", "", unknown(`{"data":"ok"}`)).Code)
	})
}

// TestServerPatchBindsMergePatchBody drives a registered PATCH route over loopback TCP: an
// application/merge-patch+json body reaches the handler through the full middleware chain.
func TestServerPatchBindsMergePatchBody(t *testing.T) {
	type patchReq struct {
		Name string `json:"name"`
	}
	type patchResp struct {
		Name string `json:"name"`
	}

	srv := newTestServer("", "", "")
	hr := NewHandlerRegistry(srv.cfg)
	PATCH(hr, srv.ModuleGroup(), "/users/:id", func(req patchReq, _ HandlerContext) (patchResp, IAPIError) {
		return patchResp(req), nil
	})
	ts := httptest.NewServer(srv.echo)
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, ts.URL+"/users/7", strings.NewReader(`{"name":"ada"}`))
	require.NoError(t, err)
	req.Header.Set(echo.HeaderContentType, mergePatchJSON)
	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		Data patchResp `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "ada", body.Data.Name)
}

// TestServer405ProducesMethodNotAllowedEnvelope proves the wiring end-to-end: a real 405
// flowing through the framework error handler carries error code METHOD_NOT_ALLOWED in the
// response envelope (before this mapping existed it fell through to INTERNAL_ERROR). The
// route is top-level (no group middleware), so a wrong method yields a genuine 405 rather
// than a group catch-all 404.
func TestServer405ProducesMethodNotAllowedEnvelope(t *testing.T) {
	srv := newTestServer("", "", "")
	srv.echo.GET("/widget/:id", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/widget/5", http.NoBody)
	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)

	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	var resp APIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
	assert.Equal(t, "METHOD_NOT_ALLOWED", resp.Error.Code,
		"a real 405 must carry the METHOD_NOT_ALLOWED envelope code, not INTERNAL_ERROR")
}

func TestServerConfiguration(t *testing.T) {
	tests := []struct {
		name               string
		basePath           string
		healthRoute        string
		readyRoute         string
		expectedBasePath   string
		expectedHealthPath string
		expectedReadyPath  string
		finalHealthPath    string
		finalReadyPath     string
	}{
		{
			name:               "defaults",
			basePath:           "",
			healthRoute:        "",
			readyRoute:         "",
			expectedBasePath:   "",
			expectedHealthPath: healthRoute,
			expectedReadyPath:  testReadyRoute,
			finalHealthPath:    healthRoute,
			finalReadyPath:     testReadyRoute,
		},
		{
			name:               "base_path_normalization",
			basePath:           "api/v1/",
			healthRoute:        "",
			readyRoute:         "",
			expectedBasePath:   testAPIV1Path,
			expectedHealthPath: healthRoute,
			expectedReadyPath:  testReadyRoute,
			finalHealthPath:    "/api/v1/health",
			finalReadyPath:     "/api/v1/ready",
		},
		{
			name:               "custom_routes_without_base_path",
			basePath:           "",
			healthRoute:        "status",
			readyRoute:         "ping",
			expectedBasePath:   "",
			expectedHealthPath: statusRoute,
			expectedReadyPath:  "/ping",
			finalHealthPath:    statusRoute,
			finalReadyPath:     "/ping",
		},
		{
			name:               "custom_routes_with_base_path",
			basePath:           testAPIV1Path,
			healthRoute:        statusRoute,
			readyRoute:         "/ping",
			expectedBasePath:   testAPIV1Path,
			expectedHealthPath: statusRoute,
			expectedReadyPath:  "/ping",
			finalHealthPath:    "/api/v1/status",
			finalReadyPath:     "/api/v1/ping",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newTestServer(tt.basePath, tt.healthRoute, tt.readyRoute)

			// Test configuration values
			assert.Equal(t, tt.expectedBasePath, server.basePath)
			assert.Equal(t, tt.expectedHealthPath, server.healthRoute)
			assert.Equal(t, tt.expectedReadyPath, server.readyRoute)

			// Test actual endpoint behavior
			assertHealthEndpoints(t, server, tt.finalHealthPath, tt.finalReadyPath)

			// Test wrong paths return 404
			if tt.finalHealthPath != healthRoute {
				assertHTTPGetResponse(t, server, healthRoute, http.StatusNotFound)
			}
			if tt.finalReadyPath != testReadyRoute {
				assertHTTPGetResponse(t, server, testReadyRoute, http.StatusNotFound)
			}
		})
	}
}

func TestModuleGroupBehavior(t *testing.T) {
	t.Run("wrapper implementation", func(t *testing.T) {
		server := newTestServer("/api", "", "")
		group := server.ModuleGroup()
		require.NotNil(t, group)

		// Verify wrapper type, not raw Echo group
		raw := any(group)
		_, isEchoGroup := raw.(*echo.Group)
		assert.False(t, isEchoGroup, "ModuleGroup should not expose raw echo.Group")
		_, isRouteGroup := raw.(*routeGroup)
		assert.True(t, isRouteGroup, "ModuleGroup should return internal routeGroup wrapper")
	})

	t.Run("base path application", func(t *testing.T) {
		tests := []struct {
			name         string
			basePath     string
			registerPath string
			expectedURL  string
		}{
			{"no base path", "", "/ping", "/ping"},
			{"with base path", "/api", "/ping", "/api/ping"},
			{"root base path", "/", "/ping", "/ping"},
			{"versioned api", testAPIV1Path, "/test", apiTestURL},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				server := newTestServer(tt.basePath, "", "")
				group := server.ModuleGroup()

				group.Add(http.MethodGet, tt.registerPath, func(c HandlerContext) error {
					return c.String(http.StatusNoContent, "")
				})

				assertHTTPGetResponse(t, server, tt.expectedURL, http.StatusNoContent)
			})
		}
	})

	t.Run("nested groups and deduplication", func(t *testing.T) {
		server := newTestServer("/api", "", "")
		group := server.ModuleGroup()

		// Test nested group behavior
		nested := group.Group("/v1")
		require.NotNil(t, nested)
		_, isRouteGroup := nested.(*routeGroup)
		assert.True(t, isRouteGroup, "nested group should use wrapper")

		// Add route to nested group
		nested.Add(http.MethodGet, "/resource", func(c HandlerContext) error {
			return c.String(http.StatusOK, "nested")
		})
		assertHTTPGetResponse(t, server, testAPIV1Path+"/resource", http.StatusOK, "nested")

		// Test deduplication - path with base prefix shouldn't duplicate
		nested.Add(http.MethodGet, testAPIV1Path+"/dedup", func(c HandlerContext) error {
			return c.String(http.StatusOK, "dedup")
		})
		assertHTTPGetResponse(t, server, testAPIV1Path+"/dedup", http.StatusOK, "dedup")

		// Test FullPath method
		assert.Equal(t, apiTestURL, nested.FullPath("/test"))
		assert.Equal(t, "/api", group.FullPath("/"))
	})
}

// ==================== Raw Mode Custom Error Handler Tests ====================

func TestCustomErrorHandlerRawMode(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Env: "development", Debug: true}}
	e := newEngine()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	// Set raw response mode (as handlerWrapper.wrap does)
	c.Set(routeWriterContextKey, newRouteResponseWriter(cfg, nil, true, nil))

	// Simulate an IAPIError
	apiErr := NewNotFoundError("Resource")
	customErrorHandler(c, apiErr, cfg, &testLogger{})

	assert.Equal(t, http.StatusNotFound, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "NOT_FOUND", raw["code"])
	assert.Equal(t, "Resource not found", raw["message"])

	// No envelope keys
	_, hasMeta := raw["meta"]
	_, hasError := raw["error"]
	assert.False(t, hasMeta, "raw error handler should not produce meta key")
	assert.False(t, hasError, "raw error handler should not produce error envelope key")
}

func TestCustomErrorHandlerRawModeTimeout(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Env: "development"}}
	e := newEngine()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	c.Set(routeWriterContextKey, newRouteResponseWriter(cfg, nil, true, nil))

	customErrorHandler(c, context.DeadlineExceeded, cfg, &testLogger{})

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "SERVICE_UNAVAILABLE", raw["code"])
	assert.Equal(t, "Request processing timed out", raw["message"])

	_, hasMeta := raw["meta"]
	assert.False(t, hasMeta, "raw timeout error should not produce meta key")
}

func TestCustomErrorHandlerRawModeEchoHTTPError(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Env: "development"}}
	e := newEngine()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	c.Set(routeWriterContextKey, newRouteResponseWriter(cfg, nil, true, nil))

	echoErr := echo.NewHTTPError(http.StatusForbidden, "access denied")
	customErrorHandler(c, echoErr, cfg, &testLogger{})

	assert.Equal(t, http.StatusForbidden, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "FORBIDDEN", raw["code"])
	assert.Equal(t, "access denied", raw["message"])

	_, hasMeta := raw["meta"]
	assert.False(t, hasMeta, "raw echo error should not produce meta key")
}

// ==================== 5xx Error Logging Security Tests ====================

// findLogEntry returns the first captured entry with the given message, or nil.
func findLogEntry(entries []testLogEntry, msg string) *testLogEntry {
	for i := range entries {
		if entries[i].msg == msg {
			return &entries[i]
		}
	}
	return nil
}

// TestClassifyError5xxUsesFilteredLogger proves the unhandled-5xx log line goes through
// the injected framework logger (instead of Echo's stock logger, which had no filter
// attached and wrote raw to stdout unconditionally) AND that, under the framework's real
// default filter config in non-debug mode (the realistic default for most deployments),
// a driver error embedding PII/PCI never reaches THAT line verbatim. The SensitiveDataFilter
// only masks by field name — it cannot scan message content — so the guarantee here comes
// from omitting the raw error text in non-debug mode, not from field-name matching alone.
// The guarantee is this line's only: the access line keeps the message by design (ADR-083),
// with FilterConfig.ErrorRedactor as its content seam (TestAccessLineKeepsTheErrorMessage).
func TestClassifyError5xxUsesFilteredLogger(t *testing.T) {
	const sensitiveValue = "topsecret-driver-value-1234"

	testLog := &testLogger{filter: logger.NewSensitiveDataFilter(logger.DefaultFilterConfig())}

	cfg := newTestConfig("", "", "") // Debug defaults to false — the realistic production case
	server := New(cfg, testLog)
	server.ModuleGroup().Add(http.MethodGet, "/boom", func(HandlerContext) error {
		return fmt.Errorf("duplicate key value violates unique constraint: %s", sensitiveValue)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/boom", http.NoBody)
	rec := httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	found := findLogEntry(testLog.logEntries(), "unhandled error")
	require.NotNil(t, found, "expected the framework logger to receive the unhandled-error log line")
	assert.Equal(t, "error", found.level)
	assert.NotContains(t, found.values["error"], sensitiveValue, "raw sensitive value must not appear verbatim in the log")
	for _, v := range found.values {
		assert.NotContains(t, v, sensitiveValue, "raw sensitive value must not appear in any field of the unhandled-error line")
	}
}

// TestClassifyError5xxDebugModeLogsFullError documents the accepted trade-off: debug mode
// (opt-in, mirrors the response-body redaction toggle above it) restores full error detail
// for troubleshooting, subject only to the field-name filter as defense-in-depth.
func TestClassifyError5xxDebugModeLogsFullError(t *testing.T) {
	testLog := &testLogger{filter: logger.NewSensitiveDataFilter(logger.DefaultFilterConfig())}

	cfg := newTestConfig("", "", "")
	cfg.App.Debug = true
	server := New(cfg, testLog)
	server.ModuleGroup().Add(http.MethodGet, "/boom", func(HandlerContext) error {
		return errors.New("boom detail")
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/boom", http.NoBody)
	rec := httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)

	found := findLogEntry(testLog.logEntries(), "unhandled error")
	require.NotNil(t, found, "expected the framework logger to receive the unhandled-error log line")
	assert.Equal(t, "boom detail", found.values["error"])
}

// TestClassifyError4xxDoesNotLogAsServerError ensures 4xx responses never emit the
// server-error log line (only >=500 status codes should).
func TestClassifyError4xxDoesNotLogAsServerError(t *testing.T) {
	testLog := &testLogger{}
	cfg := newTestConfig("", "", "")
	server := New(cfg, testLog)
	server.ModuleGroup().Add(http.MethodGet, "/missing", func(HandlerContext) error {
		return echo.NewHTTPError(http.StatusNotFound, "not found")
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/missing", http.NoBody)
	rec := httptest.NewRecorder()
	server.echo.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)

	for _, entry := range testLog.logEntries() {
		assert.NotEqual(t, "unhandled error", entry.msg, "4xx responses must not emit the server-error log line")
	}
}

// TestAppendErrorDetailRedactsByDebugMode verifies the shared error-detail helper
// used by BOTH the panic-recovery and unhandled-5xx log paths: production logs the
// error type only (never the raw message, which can embed driver PII/PCI), debug
// restores the raw message, and a nil error adds no field.
func TestAppendErrorDetailRedactsByDebugMode(t *testing.T) {
	pan := "4111" + strings.Repeat("1", 12) // built at runtime so no PAN-like literal sits in test source
	sensitive := fmt.Errorf("duplicate key value: Key (pan)=(%s)", pan)

	t.Run("prod_logs_type_not_message", func(t *testing.T) {
		tl := &testLogger{}
		appendErrorDetail(tl.Error().Str("request_id", "r1"), sensitive, false).Msg("unhandled error")
		e := findLogEntry(tl.logEntries(), "unhandled error")
		require.NotNil(t, e)
		assert.Contains(t, e.fields, "error_type")
		assert.NotContains(t, e.fields, "error")
		assert.NotContains(t, e.values["error_type"], pan)
	})

	t.Run("debug_logs_raw_message", func(t *testing.T) {
		tl := &testLogger{}
		appendErrorDetail(tl.Error().Str("request_id", "r1"), sensitive, true).Msg("unhandled error")
		e := findLogEntry(tl.logEntries(), "unhandled error")
		require.NotNil(t, e)
		assert.Equal(t, sensitive.Error(), e.values["error"])
	})

	t.Run("nil_error_adds_no_field", func(t *testing.T) {
		tl := &testLogger{}
		appendErrorDetail(tl.Error().Str("request_id", "r1"), nil, false).Msg("done")
		e := findLogEntry(tl.logEntries(), "done")
		require.NotNil(t, e)
		assert.NotContains(t, e.fields, "error")
		assert.NotContains(t, e.fields, "error_type")
	})
}

// ==================== Client IP Extraction Tests ====================

// newIPExtractorServer builds a server carrying the production IP extractor,
// so these tests exercise what New() actually installs rather than a
// hand-assembled echo engine.
func newIPExtractorServer(trustedProxies ...string) *Server {
	cfg := newTestConfig("", "", "")
	cfg.Server.TrustedProxies = trustedProxies
	return New(cfg, &testLogger{})
}

// extractClientIP runs the installed extractor against a synthetic request.
// remoteAddr is always set explicitly — httptest defaults it to 192.0.2.1:1234,
// which is a public address and would silently change what "the peer" means.
func extractClientIP(srv *Server, remoteAddr, headerName, headerValue string) string {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = remoteAddr
	req.Header.Set(headerName, headerValue)
	return srv.echo.IPExtractor(req)
}

// extractScheme runs the installed scheme extractor against a synthetic request carrying
// X-Forwarded-Proto: https from remoteAddr (set explicitly, as in extractClientIP).
func extractScheme(srv *Server, remoteAddr string) string {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = remoteAddr
	req.Header.Set(echo.HeaderXForwardedProto, schemeHTTPS)
	return srv.echo.SchemeExtractor(req)
}

// TestServerIPExtractorIgnoresForgedXFFFromUntrustedPeer pins the finding this
// change exists to close: a caller talking straight to the service cannot move
// its rate-limit bucket by writing X-Forwarded-For.
func TestServerIPExtractorIgnoresForgedXFFFromUntrustedPeer(t *testing.T) {
	srv := newIPExtractorServer()

	got := extractClientIP(srv, "203.0.113.5:41234", HeaderXForwardedFor, "1.2.3.4")

	assert.Equal(t, "203.0.113.5", got, "a forged XFF entry from an untrusted peer must not become the key")
}

// TestServerIPExtractorHonorsXFFFromPrivatePeer is the zero-config load-balancer
// case: an in-VPC proxy is trusted by default, so the real client address behind
// it still wins. Without this the fix could degrade to "ignore XFF entirely",
// which would collapse a whole fleet into one bucket.
func TestServerIPExtractorHonorsXFFFromPrivatePeer(t *testing.T) {
	srv := newIPExtractorServer()

	got := extractClientIP(srv, "10.0.0.5:41234", HeaderXForwardedFor, "203.0.113.7")

	assert.Equal(t, "203.0.113.7", got, "an XFF entry relayed by a private-range proxy must be honored")
}

// TestServerIPExtractorWalksPastTrustedHops proves server.trustedproxies is
// actually threaded into the extractor: the extra public range is skipped and
// the walk continues to the first hop nobody vouched for.
func TestServerIPExtractorWalksPastTrustedHops(t *testing.T) {
	srv := newIPExtractorServer("203.0.113.0/24")

	got := extractClientIP(srv, "10.0.0.5:41234", HeaderXForwardedFor, "198.51.100.9, 203.0.113.7")

	assert.Equal(t, "198.51.100.9", got, "a configured trusted range must be walked past")
}

// TestServerIPExtractorIgnoresXRealIP pins the deliberate omission: X-Real-IP is
// caller-authored whenever the proxy does not overwrite it, so honoring it would
// reopen the hole for deployments whose load balancer strips X-Forwarded-For.
func TestServerIPExtractorIgnoresXRealIP(t *testing.T) {
	srv := newIPExtractorServer()

	got := extractClientIP(srv, "203.0.113.5:41234", HeaderXRealIP, "1.2.3.4")

	assert.Equal(t, "203.0.113.5", got, "X-Real-IP must not move the key off the peer")
}

// TestServerIPExtractorFailsClosedOnUnparseableXFFEntry is a contract test
// against echo, not against this repo. Echo abandons the whole chain and returns
// the direct peer when any XFF entry fails to parse — the shape AWS ALB produces
// under routing.http.xff_client_port.enabled (client_ip:port). ADR-057 documents
// that behavior as a consequence operators must preflight, so an echo upgrade
// that swapped the `return directIP` for a `continue` would silently falsify the
// ADR and widen the attack surface. This test fails first instead.
func TestServerIPExtractorFailsClosedOnUnparseableXFFEntry(t *testing.T) {
	srv := newIPExtractorServer()

	got := extractClientIP(srv, "10.0.0.5:41234", HeaderXForwardedFor, "203.0.113.7:41234")

	assert.Equal(t, "10.0.0.5", got, "an unparseable XFF entry must fail closed to the direct peer")
}

// TestServerIPExtractorRejectsTrustWideningFromUnvalidatedConfig covers the
// app.NewWithConfig path, which reaches server.New with a hand-assembled
// *config.Config that never ran config.Validate (Validate is called only inside
// config.Load). Both entries below parse cleanly, so a parse-only check would let
// them through, and each trusts strictly more than the operator wrote: the default
// route trusts every hop, and the host-bits entry masks to 203.0.113.0/24, which
// covers the peer. Either one makes echo's walk find nothing untrusted and return
// the caller-authored left-most X-Forwarded-For value — the spoofing ADR-057 closes.
func TestServerIPExtractorRejectsTrustWideningFromUnvalidatedConfig(t *testing.T) {
	tests := []struct {
		name         string
		trustedProxy string
	}{
		{name: "default_route_trusts_every_hop", trustedProxy: "0.0.0.0/0"},
		{name: "host_bits_set_widens_to_cover_peer", trustedProxy: "203.0.113.7/24"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newIPExtractorServer(tt.trustedProxy)

			got := extractClientIP(srv, "203.0.113.5:41234", HeaderXForwardedFor, "1.2.3.4")

			assert.NotEqual(t, "1.2.3.4", got, "a trust-widening entry must not let a forged XFF value through")
			assert.Equal(t, "203.0.113.5", got, "the entry must be dropped, leaving the peer as the client IP")
		})
	}
}

// TestServerSchemeExtractorTrustsForwardedProtoLikeTheIPWalk pins that server.trustedproxies
// governs X-Forwarded-Proto exactly as it governs X-Forwarded-For: a public peer's header is
// ignored unless that peer is listed, a private peer is trusted by default, and an entry the
// re-vet drops widens nothing.
func TestServerSchemeExtractorTrustsForwardedProtoLikeTheIPWalk(t *testing.T) {
	tests := []struct {
		name           string
		trustedProxies []string
		remoteAddr     string
		want           string
	}{
		{name: "public_peer_unlisted_is_ignored", remoteAddr: "203.0.113.5:41234", want: schemeHTTP},
		{name: "private_peer_trusted_by_default", remoteAddr: "10.0.0.5:41234", want: schemeHTTPS},
		{name: "public_peer_listed_is_trusted", trustedProxies: []string{"203.0.113.0/24"}, remoteAddr: "203.0.113.5:41234", want: schemeHTTPS},
		{name: "dropped_default_route_widens_nothing", trustedProxies: []string{"0.0.0.0/0"}, remoteAddr: "203.0.113.5:41234", want: schemeHTTP},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newIPExtractorServer(tt.trustedProxies...)

			assert.Equal(t, tt.want, extractScheme(srv, tt.remoteAddr))
		})
	}
}

// TestServerHSTSFollowsTrustedProxies pins the consumer-visible effect end to end: behind a
// proxy on a public address the Secure middleware sends Strict-Transport-Security only when
// that proxy is in server.trustedproxies (echo v5.4.0 stopped believing X-Forwarded-Proto from
// any peer).
func TestServerHSTSFollowsTrustedProxies(t *testing.T) {
	tests := []struct {
		name           string
		trustedProxies []string
		wantHSTS       bool
	}{
		{name: "public_proxy_unlisted_drops_hsts"},
		{name: "public_proxy_listed_keeps_hsts", trustedProxies: []string{"203.0.113.0/24"}, wantHSTS: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newIPExtractorServer(tt.trustedProxies...)
			srv.echo.GET("/hsts", okEchoHandler)
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/hsts", http.NoBody)
			req.RemoteAddr = "203.0.113.5:41234"
			req.Header.Set(echo.HeaderXForwardedProto, schemeHTTPS)
			rec := httptest.NewRecorder()

			srv.echo.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantHSTS, rec.Header().Get(echo.HeaderStrictTransportSecurity) != "")
		})
	}
}

// TestTrustedProxyOptionsDropsSetsThatTrustEveryone pins the THIRD enforcement point.
// config.Validate rejects a total-coverage list at startup and ParseCIDRs rejects one
// handed to it directly, but trustedProxyOptions is what actually builds the extractor
// echo installs, and its per-entry loop cannot see that a SET trusts everyone. Asserted
// through that extractor rather than the return value: when the list is dropped a
// spoofed X-Forwarded-For loses to the observed peer, and the third case proves the
// mechanism can still hand back an XFF value, so the first two are not vacuous.
func TestTrustedProxyOptionsDropsSetsThatTrustEveryone(t *testing.T) {
	log := logger.New("disabled", false)
	for _, tc := range []struct {
		name       string
		cidrs      []string
		remoteAddr string
		spoof      string
		wantIP     string
	}{
		{
			name:       "ipv4_covered_by_two_halves",
			cidrs:      []string{"0.0.0.0/1", "128.0.0.0/1"},
			remoteAddr: "203.0.113.9:41234",
			spoof:      "198.51.100.7",
			wantIP:     "203.0.113.9",
		},
		{
			name:       "ipv6_covered_by_two_halves",
			cidrs:      []string{"::/1", "8000::/1"},
			remoteAddr: "[2001:db8::1]:41234",
			spoof:      "2001:db8::bad",
			wantIP:     "2001:db8::1",
		},
		{
			name:       "specific_range_is_still_honored",
			cidrs:      []string{"203.0.113.0/24"},
			remoteAddr: "203.0.113.9:41234",
			spoof:      "198.51.100.7",
			wantIP:     "198.51.100.7",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extract := echo.ExtractIPFromXFFHeader(trustedProxyOptions(tc.cidrs, log)...)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
			require.NoError(t, err)
			req.RemoteAddr = tc.remoteAddr
			req.Header.Set(HeaderXForwardedFor, tc.spoof)
			assert.Equal(t, tc.wantIP, extract(req))
		})
	}
}

// --- response-body error-detail gate (issue #1140) ---

const (
	detailGatePanicRoute = "/detail-gate/panic"
	detailGateErrorRoute = "/detail-gate/error"
	detailGateErrorText  = "unhandled-detail-gate-boom"
	detailGatePanicType  = "panic (type: string)"
)

// newDetailGateServer builds a server for one cell of the env × debug matrix and
// registers a panicking route and a route returning an unhandled 500. The logger is
// the caller's: most tests want the recording double, while the redactor tests need a
// REAL filtered logger, and the routes and config they exercise are the same either
// way — parameterizing is what keeps the panic value, the error text and the two
// route paths defined once.
func newDetailGateServer(env string, debug bool, log logger.Logger) *Server {
	cfg := newTestConfig("", "", "")
	cfg.App.Env = env
	cfg.App.Debug = debug
	srv := New(cfg, log)
	srv.echo.GET(detailGatePanicRoute, func(*echo.Context) error {
		panic("detail-gate-panic-value")
	})
	srv.echo.GET(detailGateErrorRoute, func(*echo.Context) error {
		return errors.New(detailGateErrorText)
	})
	return srv
}

// serveDetailGateRoute drives one detail-gate route and asserts the 500 every caller
// depends on before reading the response body or the log line it produced.
func serveDetailGateRoute(t *testing.T, srv *Server, route string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, route, http.NoBody)
	srv.echo.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	return rec
}

// detailGateResponseDetail serves route and returns the decoded details["error"] entry
// (empty string plus false when absent).
func detailGateResponseDetail(t *testing.T, srv *Server, route string) (string, bool) {
	t.Helper()
	rec := serveDetailGateRoute(t, srv, route)

	var resp APIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), "body: %s", rec.Body.String())
	require.NotNil(t, resp.Error)
	raw, ok := resp.Error.Details["error"]
	if !ok {
		return "", false
	}
	detail, isString := raw.(string)
	require.True(t, isString, "details.error should be a string, got %T", raw)
	return detail, true
}

// TestErrorDetailGateRequiresDebugAndDevelopment pins the response-body sink to the
// SAME key the log sinks use: raw error detail ships only when app.debug is on AND
// app.env is a development alias. Turning app.debug off in a dev environment used to
// silence the log while the body kept shipping the detail to the caller (#1140).
func TestErrorDetailGateRequiresDebugAndDevelopment(t *testing.T) {
	tests := []struct {
		name         string
		env          string
		debug        bool
		expectDetail bool
	}{
		{name: "development_debug_on", env: config.EnvDevelopment, debug: true, expectDetail: true},
		{name: "development_debug_off", env: config.EnvDevelopment, debug: false, expectDetail: false},
		{name: "production_debug_on", env: config.EnvProduction, debug: true, expectDetail: false},
		{name: "production_debug_off", env: config.EnvProduction, debug: false, expectDetail: false},
	}

	routes := []struct {
		name     string
		route    string
		expected string
	}{
		{name: "panic", route: detailGatePanicRoute, expected: detailGatePanicType},
		{name: "unhandled_error", route: detailGateErrorRoute, expected: detailGateErrorText},
	}

	for _, tt := range tests {
		for _, rt := range routes {
			t.Run(tt.name+"_"+rt.name, func(t *testing.T) {
				srv := newDetailGateServer(tt.env, tt.debug, &testLogger{})
				detail, present := detailGateResponseDetail(t, srv, rt.route)
				if !tt.expectDetail {
					assert.False(t, present, "details.error must be absent unless app.debug AND a development env")
					return
				}
				require.True(t, present, "details.error must be present in development with app.debug on")
				assert.Contains(t, detail, rt.expected)
			})
		}
	}
}

// TestErrorDetailGateLogsTypeOnlyWithDebugOff proves the log sink is unchanged by the
// body-gate fix: with app.debug off in development both 5xx paths still record
// error_type and never the raw error field.
func TestErrorDetailGateLogsTypeOnlyWithDebugOff(t *testing.T) {
	tests := []struct {
		name  string
		route string
		msg   string
	}{
		{name: "panic", route: detailGatePanicRoute, msg: "Panic recovered"},
		{name: "unhandled_error", route: detailGateErrorRoute, msg: "unhandled error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := &testLogger{}
			srv := newDetailGateServer(config.EnvDevelopment, false, log)
			_, _ = detailGateResponseDetail(t, srv, tt.route)

			entry := findLogEntry(log.logEntries(), tt.msg)
			require.NotNil(t, entry, "expected a %q log entry", tt.msg)
			assert.Contains(t, entry.fields, "error_type")
			assert.NotContains(t, entry.fields, "error")
		})
	}
}

// TestClassifyErrorWithholdsDetailOutsideDevelopment pins the PRODUCER half of the
// #1140 gate independently of the renderer. formatErrorResponse gates devDetails on
// the environment too, so the HTTP matrix above cannot observe classifyError's own
// IsDevelopment conjunct — dropping it changes no response body. This asserts the
// site is safe standalone, which is what its SECURITY comment claims.
func TestClassifyErrorWithholdsDetailOutsideDevelopment(t *testing.T) {
	tests := []struct {
		name         string
		env          string
		debug        bool
		expectDetail bool
	}{
		{name: "development_debug_on", env: config.EnvDevelopment, debug: true, expectDetail: true},
		{name: "development_debug_off", env: config.EnvDevelopment, debug: false, expectDetail: false},
		{name: "production_debug_on", env: config.EnvProduction, debug: true, expectDetail: false},
		{name: "production_debug_off", env: config.EnvProduction, debug: false, expectDetail: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newTestConfig("", "", "")
			cfg.App.Env = tt.env
			cfg.App.Debug = tt.debug

			e := newEngine()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
			c := e.NewContext(req, httptest.NewRecorder())

			apiErr := classifyError(errors.New(detailGateErrorText), c, cfg, &testLogger{})
			detail, present := apiErr.Details()["error"]

			if !tt.expectDetail {
				assert.False(t, present, "classifyError must not attach details.error unless app.debug AND a development env")
				return
			}
			require.True(t, present, "classifyError must attach details.error in development with app.debug on")
			assert.Contains(t, detail, detailGateErrorText)
		})
	}
}

// captureStdout swaps os.Stdout for a pipe, runs fn, and returns everything
// written. The real ZeroLogger binds os.Stdout at CONSTRUCTION, so fn must build
// its logger inside — a logger made before the swap keeps writing to the terminal
// and the assertions below would read an empty buffer and pass vacuously. Same
// shape as app/app_builder_test.go's helper, with the drain moved into a
// goroutine so a log line larger than the pipe buffer cannot block the writer.
//
// os.Stdout is process-global, so no test using this may call t.Parallel().
//
// Teardown is deferred as one unit because a require failure inside fn calls
// Goexit: restoring, closing and draining anywhere else would leave the copier
// blocked on a pipe nobody closes and the next test writing into a dangling one.
func captureStdout(t *testing.T, fn func()) (out string) {
	t.Helper()

	r, w, err := os.Pipe()
	require.NoError(t, err)

	orig := os.Stdout
	os.Stdout = w

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&buf, r)
	}()

	defer func() {
		os.Stdout = orig
		_ = w.Close()
		<-done
		_ = r.Close()
		out = buf.String()
	}()

	fn()
	return out
}

// TestErrorDetailGoesThroughTheErrorRedactor pins #1182: under app.debug the log
// line's error detail is written through LogEvent.Err, so a FilterConfig.ErrorRedactor
// an operator wires up actually reaches it. It used to go through Str, which the
// redactor cannot see — the seam only runs at Err — so a redactor configured to scrub
// driver-supplied PII was silently bypassed at these two sites.
//
// The logger is REAL rather than the package's double: the behavior under test lives
// in LogEventAdapter.Err, so a double that reimplemented the redaction would prove
// only that the test agrees with itself.
func TestErrorDetailGoesThroughTheErrorRedactor(t *testing.T) {
	const redacted = "REDACTED-BY-OPERATOR-HOOK"

	tests := []struct {
		name  string
		route string
		msg   string
		// raw is the text this route's own failure carries. Asserting the SHARED
		// error-route text at both cases would have let the panic case pass while
		// leaking its own value, which is the thing ADR-081 exists to prevent.
		raw string
	}{
		{name: "panic", route: detailGatePanicRoute, msg: "Panic recovered", raw: "detail-gate-panic-value"},
		{name: "unhandled_error", route: detailGateErrorRoute, msg: "unhandled error", raw: detailGateErrorText},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				filterCfg := logger.DefaultFilterConfig()
				filterCfg.ErrorRedactor = func(error) string { return redacted }

				srv := newDetailGateServer(config.EnvDevelopment, true,
					logger.NewWithFilter("error", false, filterCfg))
				serveDetailGateRoute(t, srv, tt.route)
			})

			line := findLoggedLine(t, out, tt.msg)
			assert.Equal(t, redacted, line["error"],
				"the redactor's output must be what lands under the error key")
			assert.NotContainsf(t, out, tt.raw,
				"%s: the raw failure text must not reach the sink when a redactor is configured", tt.name)
		})
	}
}

// findLoggedLine returns the decoded log line whose message is msg. The captured
// stream carries every line the server emitted, so the assertions must name the one
// under test rather than parse the first.
func findLoggedLine(t *testing.T, out, msg string) map[string]any {
	t.Helper()

	for _, raw := range strings.Split(strings.TrimSpace(out), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &line), "log line is not JSON: %s", raw)
		if line["message"] == msg {
			return line
		}
	}

	t.Fatalf("no log line with message %q in captured output:\n%s", msg, out)
	return nil
}

// TestErrorDetailAtTheRealSinkWithoutARedactor pins the two halves #1182 must NOT
// change, at the real sink rather than through the double: with no redactor
// configured the debug line still carries the raw message under `error` (zerolog's
// own Err rendering, which is what "the redactor is nil by default" means), and the
// non-debug line is untouched — `error_type` only, no `error` key at all.
func TestErrorDetailAtTheRealSinkWithoutARedactor(t *testing.T) {
	tests := []struct {
		name  string
		debug bool
		check func(t *testing.T, line map[string]any)
	}{
		{
			name:  "debug_without_redactor_keeps_the_raw_message",
			debug: true,
			check: func(t *testing.T, line map[string]any) {
				assert.Equal(t, detailGateErrorText, line["error"],
					"a nil redactor must leave Err byte-identical to zerolog's own rendering")
				assert.NotContains(t, line, "error_type")
			},
		},
		{
			name:  "without_debug_the_line_is_type_only",
			debug: false,
			check: func(t *testing.T, line map[string]any) {
				assert.Equal(t, "*errors.errorString", line["error_type"])
				assert.NotContains(t, line, "error",
					"the non-debug branch must not gain an error field — it never rendered the message")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				srv := newDetailGateServer(config.EnvDevelopment, tt.debug,
					logger.NewWithFilter("error", false, logger.DefaultFilterConfig()))
				serveDetailGateRoute(t, srv, detailGateErrorRoute)
			})

			tt.check(t, findLoggedLine(t, out, "unhandled error"))
		})
	}
}

// TestErrorDetailMasksASensitiveErrorField is the regression the mirror review asked
// for: moving this site from Str to Err must not cost an operator the field-name
// masking Str gave them. With app.debug on, `error` marked sensitive and NO redactor
// configured, the 5xx line must carry the mask value rather than the driver text.
func TestErrorDetailMasksASensitiveErrorField(t *testing.T) {
	out := captureStdout(t, func() {
		filterCfg := logger.DefaultFilterConfig()
		filterCfg.SensitiveFields = append(filterCfg.SensitiveFields, "error")

		srv := newDetailGateServer(config.EnvDevelopment, true,
			logger.NewWithFilter("error", false, filterCfg))
		serveDetailGateRoute(t, srv, detailGateErrorRoute)
	})

	line := findLoggedLine(t, out, "unhandled error")
	assert.Equal(t, logger.DefaultFilterConfig().MaskValue, line["error"],
		"a field the operator marked sensitive must be masked at this door too")
	assert.NotContains(t, out, detailGateErrorText,
		"the raw error message must not reach the sink when the error field is sensitive")
}

func TestClassifyErrorUnknownTenantIsClientFault(t *testing.T) {
	storeErr := unknownTenantStoreErr(t)
	tests := []struct {
		name       string
		err        error
		middleware bool
		want       int
	}{
		{name: "bare_sentinel", err: multitenant.ErrUnknownTenant, want: http.StatusBadRequest},
		{name: "wrapped_in_plain_error", err: fmt.Errorf("load orders: %w", storeErr), want: http.StatusBadRequest},
		{name: "door_error_from_raw_handler", err: NewUnknownTenantError(storeErr), want: http.StatusBadRequest},
		{name: "group_middleware_error", err: storeErr, middleware: true, want: http.StatusBadRequest},
		{name: "dynamic_store_wrapped_sentinel_is_400", err: fmt.Errorf("%w: no secret for this tenant", multitenant.ErrUnknownTenant), want: http.StatusBadRequest},
		{name: "dynamic_store_untyped_error_stays_500", err: errors.New("secrets manager: request timed out"), want: http.StatusInternalServerError},
		{name: "deadline_still_503", err: fmt.Errorf("%w: %w", multitenant.ErrUnknownTenant, context.DeadlineExceeded), want: http.StatusServiceUnavailable},
		{name: "other_api_error_keeps_its_answer", err: fmt.Errorf("%w: %w", NewNotFoundError("Order"), multitenant.ErrUnknownTenant), want: http.StatusNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testLog := &testLogger{}
			srv := newTenantServer(config.ResolverTypeHeader, testLog)
			r, path, handler := srv.ModuleGroup(), "/orders", func(HandlerContext) error { return tc.err }
			if tc.middleware {
				r, path = r.Group("/mw", func(HandlerContext, func() error) error { return tc.err }), "/mw/orders"
				handler = func(c HandlerContext) error { return c.JSON(http.StatusOK, nil) }
			}
			r.Add(http.MethodGet, "/orders", handler)

			status, resp := serveTenant(t, srv, path, unknownTenantID)

			assert.Equal(t, tc.want, status)
			require.NotNil(t, resp.Error)
			assert.Equal(t, statusToErrorCode(tc.want), resp.Error.Code)
			wantWarns, wantUnhandled := 0, 0
			switch tc.want {
			case http.StatusBadRequest:
				wantWarns = 1
				assert.Equal(t, msgInvalidTenant, resp.Error.Message)
			case http.StatusInternalServerError:
				wantUnhandled = 1
			}
			warns, unhandled := splitTenantRefusalLogs(testLog.logEntries())
			assert.Len(t, warns, wantWarns, "one refusal WARN per 400, never on a 500")
			assert.Len(t, unhandled, wantUnhandled, "one unhandled-error line per 500, never on a 400")
			for _, e := range unhandled {
				assert.Equal(t, "error", e.level)
			}
		})
	}
}

// TestStatusForErrorAgreesWithClassifyError pins that the access line's status and the
// wire's come from one classification: statusForError and the response classifyError
// builds agree for every arm, for errors that match more than one, and for a status the
// wire cannot carry.
func TestStatusForErrorAgreesWithClassifyError(t *testing.T) {
	var forbidden error = echo.ErrForbidden
	tests := []struct {
		name    string
		err     error
		want    int
		hwFault bool
	}{
		{name: "deadline", err: context.DeadlineExceeded, want: http.StatusServiceUnavailable},
		{name: "deadline_wrapping_iapierror", err: errors.Join(context.DeadlineExceeded, NewNotFoundError("x")), want: http.StatusServiceUnavailable},
		{name: "iapierror", err: NewNotFoundError("x"), want: http.StatusNotFound},
		{name: "iapierror_beside_http_error", err: errors.Join(NewConflictError("x"), echo.NewHTTPError(http.StatusTeapot, "t")), want: http.StatusConflict},
		{name: "unknown_tenant", err: fmt.Errorf("w: %w", multitenant.ErrUnknownTenant), want: http.StatusBadRequest},
		{name: "wrapped_http_error", err: fmt.Errorf("w: %w", echo.NewHTTPError(http.StatusTeapot, "t")), want: http.StatusTeapot},
		{name: "wrapped_sentinel", err: fmt.Errorf("w: %w", forbidden), want: http.StatusForbidden},
		{name: "canceled", err: context.Canceled, want: http.StatusInternalServerError},
		{name: "canceled_with_iapierror", err: errors.Join(context.Canceled, NewNotFoundError("x")), want: http.StatusNotFound},
		{name: "unknown_tenant_with_http_error", err: errors.Join(multitenant.ErrUnknownTenant, echo.NewHTTPError(http.StatusTeapot, "t")), want: http.StatusBadRequest},
		{name: "plain", err: errors.New("boom"), want: http.StatusInternalServerError},
		{name: "unknown_tenant_with_iapierror", err: errors.Join(multitenant.ErrUnknownTenant, NewNotFoundError("x")), want: http.StatusNotFound},
		{name: "method_not_allowed_sentinel", err: echo.ErrMethodNotAllowed, want: http.StatusMethodNotAllowed},
		{name: "panic_stack_wrapping_iapierror", err: &middleware.PanicStackError{Err: NewConflictError("x")}, want: http.StatusConflict},
		{name: "http_error_code_0", err: &echo.HTTPError{Code: 0}, want: http.StatusInternalServerError},
		{name: "iapierror_status_0", err: NewBaseAPIError("Z", "z", 0), want: http.StatusInternalServerError},
		{name: "iapierror_status_600", err: NewBaseAPIError("Z", "z", 600), want: http.StatusInternalServerError},
		{name: "iapierror_status_599", err: NewBaseAPIError("Z", "z", 599), want: 599},
		{name: "iapierror_status_199", err: NewBaseAPIError("Z", "z", 199), want: http.StatusInternalServerError},
		{name: "iapierror_status_200", err: NewBaseAPIError("Z", "z", 200), want: http.StatusOK},
		{name: "typed_nil_iapierror", err: (*BaseAPIError)(nil), want: http.StatusInternalServerError, hwFault: true},
	}
	cfg := newTestConfig("", "", "")
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	c := newEngine().NewContext(req, httptest.NewRecorder())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.hwFault {
				testutil.SkipOnWindowsHardwareFault(t)
			}
			assert.Equal(t, tt.want, statusForError(tt.err))
			assert.Equal(t, tt.want, classifyError(tt.err, c, cfg, &testLogger{}).HTTPStatus())
		})
	}
}

// funcTenantChecker calls its func in HasTenant, so a nil one panics there without being a pointer.
type funcTenantChecker func(tenantID string) bool

func (f funcTenantChecker) HasTenant(tenantID string) bool { return f(tenantID) }

// nilSafeTenantChecker answers false without dereferencing its receiver, so a typed nil answers.
type nilSafeTenantChecker struct{}

func (*nilSafeTenantChecker) HasTenant(string) bool { return false }

// everyTenantChecker answers true for every id, the empty one included.
type everyTenantChecker struct{}

func (everyTenantChecker) HasTenant(string) bool { return true }

const (
	vetPanicText = `tenant existence check server.funcTenantChecker panicked on HasTenant("") ` +
		`(panic type: runtime.errorString) (ADR-171)`
	vetTrueText     = "tenant existence check server.everyTenantChecker answers true for the empty tenant id (ADR-171)"
	vetNilStoreText = "tenant existence check *config.TenantStore is a nil pointer (ADR-171)"
	vetNilSafeText  = "tenant existence check *server.nilSafeTenantChecker is a nil pointer (ADR-171)"
)

// TestVetExistence pins the construction-time probe: a typed-nil pointer check (the built-in
// store's included, whose HasTenant answers false), a check whose HasTenant("") panics, and one
// that answers true are refused with the check's type in the text, never a panic value; the
// built-in store, empty or not, and a consumer check answering false pass.
func TestVetExistence(t *testing.T) {
	tests := []struct {
		name    string
		checker multitenant.TenantChecker
		wantErr string
		hwFault bool
	}{
		{name: "nil_built_in_store", checker: (*config.TenantStore)(nil), wantErr: vetNilStoreText},
		{name: "nil_pointer_that_answers", checker: (*nilSafeTenantChecker)(nil), wantErr: vetNilSafeText},
		{name: "panics_on_empty_id", checker: funcTenantChecker(nil), wantErr: vetPanicText, hwFault: true},
		{name: "answers_true_for_empty_id", checker: everyTenantChecker{}, wantErr: vetTrueText},
		{name: "empty_built_in_store", checker: config.NewTenantStore(&config.Config{})},
		{name: "consumer_check_answering_false", checker: &nilSafeTenantChecker{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.hwFault {
				testutil.SkipOnWindowsHardwareFault(t)
			}
			err := vetExistence(tt.checker)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// TestStartRefusesTenantCheckerFailingTheProbe pins the wiring refusal for a check that cannot
// answer: under a resolver that may read the path, a check vetExistence refuses makes Start
// refuse before binding with its text; a header resolver asks no check, so the same checks start.
func TestStartRefusesTenantCheckerFailingTheProbe(t *testing.T) {
	tests := []struct {
		name     string
		resolver string
		checker  multitenant.TenantChecker
		wantErr  string
		hwFault  bool
	}{
		{name: "path_nil_built_in_store", resolver: config.ResolverTypePath, checker: (*config.TenantStore)(nil), wantErr: vetNilStoreText},
		{name: "path_panics", resolver: config.ResolverTypePath, checker: funcTenantChecker(nil), wantErr: vetPanicText, hwFault: true},
		{name: "path_answers_true", resolver: config.ResolverTypePath, checker: everyTenantChecker{}, wantErr: vetTrueText},
		{name: "composite_answers_true", resolver: config.ResolverTypeComposite, checker: everyTenantChecker{}, wantErr: vetTrueText},
		{name: "header_nil_built_in_store", resolver: config.ResolverTypeHeader, checker: (*config.TenantStore)(nil)},
		{name: "header_panics", resolver: config.ResolverTypeHeader, checker: funcTenantChecker(nil)},
		{name: "header_answers_true", resolver: config.ResolverTypeHeader, checker: everyTenantChecker{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.hwFault {
				testutil.SkipOnWindowsHardwareFault(t)
			}
			srv := NewWithOptions(pathTenantCheckConfig(tt.resolver), &testLogger{}, Options{TenantChecker: tt.checker})
			if tt.wantErr == "" {
				require.NoError(t, srv.setupErr)
				return
			}
			require.EqualError(t, srv.Start(), tt.wantErr)
			assert.Nil(t, srv.boundAddr.Load(), "refused before binding")
		})
	}
}

// panicsWith runs fn and reports whether it panicked with an error matching target.
func panicsWith(t *testing.T, target error, fn func()) (panicked bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			err, _ := r.(error)
			require.ErrorIs(t, err, target)
			panicked = true
		}
	}()
	fn()
	return false
}

// raceStart runs Start in the background, then yields round%8 times so the caller's next
// registration lands before, during or after Start's seal across rounds.
func raceStart(srv *Server, round int) <-chan error {
	ch := startServer(srv)
	for range round % 8 {
		runtime.Gosched()
	}
	return ch
}

// TestServerStartRacingRouteRegistration pins that a route registration racing Start lands whole
// before Start's checks (a duplicate refuses Start, a fresh route serves) or panics and is never
// recorded.
func TestServerStartRacingRouteRegistration(t *testing.T) {
	for round := range 64 {
		srv := newTrespassTestServer(t)
		mg := srv.ModuleGroup()
		mg.Add(http.MethodGet, "/dup", answerWith("first"))
		errCh := raceStart(srv, round)
		freshPanicked := panicsWith(t, ErrRegistrationAfterStart, func() { mg.Add(http.MethodGet, "/fresh", answerWith("fresh")) })
		dupPanicked := panicsWith(t, ErrRegistrationAfterStart, func() { mg.Add(http.MethodGet, "/dup", answerWith("second")) })

		select {
		case err := <-errCh:
			require.ErrorIs(t, err, ErrDuplicateRoute)
			assert.False(t, dupPanicked, "Start refused a duplicate whose registration panicked")
		case <-srv.ReadyCh():
			assert.True(t, dupPanicked, "Start served past a duplicate it never saw")
			assert.Empty(t, srv.RouteConflicts())
			want := http.StatusOK
			if freshPanicked {
				want = http.StatusNotFound
			}
			assert.Equal(t, want, serveFamilyRequest(srv, "/fresh").Code)
			shutdownAndDrain(t, srv, errCh)
		}
	}
}

// TestStartRefusesAnUnbuildableTenantResolver pins that a multitenant server whose resolver
// config cannot be built refuses Start before binding, naming the failing field, on a config
// that never passed config.Validate.
func TestStartRefusesAnUnbuildableTenantResolver(t *testing.T) {
	for _, tt := range unbuildableResolvers {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newProbeTestConfig("")
			cfg.Multitenant.Enabled = true
			cfg.Multitenant.Resolver = tt.resolver

			err := requireStartRefusedBeforeBind(t, New(cfg, &testLogger{}), "Start bound despite an unbuildable tenant resolver")
			assert.Contains(t, err.Error(), tt.field)
		})
	}
}

// TestStartReportsAppNameAndTenantResolverErrors pins that neither construction-time refusal
// hides the other.
func TestStartReportsAppNameAndTenantResolverErrors(t *testing.T) {
	cfg, err := config.LoadFromMap(map[string]any{"observability.enabled": true})
	require.NoError(t, err)
	base := newProbeTestConfig("")
	cfg.App = base.App
	cfg.App.Name = ":8080"
	cfg.Server = base.Server
	cfg.Multitenant.Enabled = true
	cfg.Multitenant.Resolver = config.ResolverConfig{Type: config.ResolverTypePath}

	err = requireStartRefusedBeforeBind(t, New(cfg, &testLogger{}), "Start bound despite an unbuildable tenant resolver")
	assert.Contains(t, err.Error(), `app.name ":8080"`)
	assert.Contains(t, err.Error(), "multitenant.resolver.path.segment")
}
