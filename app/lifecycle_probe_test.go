package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/server"
)

const (
	probeSeamPort       = 9091
	probeSeamKey        = "server.probes.port"
	probeRunDeadline    = 5 * time.Second
	drainedCleanMsg     = "Server goroutine completed successfully"
	drainedFailureMsg   = "Server error channel returned error"
	drainTimeoutWarnMsg = "Timeout waiting for server goroutine to complete - this may indicate a shutdown issue"
	drainTimeoutErrText = "failed to complete within timeout"
)

// quitSignalHandler hands Run's quit channel to the test once Run registers it, so a test
// can request shutdown without racing the registration.
type quitSignalHandler struct {
	registered chan chan<- os.Signal
}

func newQuitSignalHandler() *quitSignalHandler {
	return &quitSignalHandler{registered: make(chan chan<- os.Signal, 1)}
}

func (h *quitSignalHandler) Notify(c chan<- os.Signal, _ ...os.Signal) { h.registered <- c }

func (h *quitSignalHandler) requestShutdown(t *testing.T) {
	t.Helper()
	select {
	case quit := <-h.registered:
		quit <- os.Interrupt
	case <-time.After(probeRunDeadline):
		t.Fatal("Run never registered its signal handler")
	}
}

func probeTestConfig(probePort int) *config.Config {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	cfg.Server.Probes.Port = probePort
	return cfg
}

// probeRunConfig is probeTestConfig bound to a real loopback host, with timeouts a held
// request outlives — what the tests that drive a live listener need.
func probeRunConfig(probePort int) *config.Config {
	cfg := probeTestConfig(probePort)
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Timeout.Read = 5 * time.Second
	cfg.Server.Timeout.Write = 5 * time.Second
	return cfg
}

// awaitReadyCommit blocks until the server has committed readiness: the probe listener binds
// before that commit and gates /ready on it, so a probe sent earlier answers 503 on the gate
// rather than on the judgment.
func awaitReadyCommit(t *testing.T, srv *server.Server) {
	t.Helper()
	awaitReadyCommitOrExit(t, srv, nil, probeRunDeadline)
}

// awaitReadyCommitOrExit is awaitReadyCommit for a server Run is serving: it fails the test
// with Run's error as soon as done delivers, rather than waiting out deadline. A nil done
// never delivers.
func awaitReadyCommitOrExit(t *testing.T, srv *server.Server, done <-chan error, deadline time.Duration) {
	t.Helper()
	select {
	case <-srv.ReadyCh():
	case err := <-done:
		t.Fatalf("Run returned before the server committed readiness: %v", err)
	case <-time.After(deadline):
		t.Fatal("the server never committed readiness")
	}
}

// probeRunClient keeps each request on its own connection, so no idle connection outlives a
// test or holds a listener's drain open.
func probeRunClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: probeRunDeadline}
}

// newProbeRunApp builds a Run-able App around srv with a recording logger and a signal
// handler the test drives.
func newProbeRunApp(t *testing.T, cfg *config.Config, srv ServerRunner) (*App, *quitSignalHandler) {
	t.Helper()
	a := newLifecycleCheckAppWithLogger(t, cfg, &recLogger{})
	a.server = srv
	sig := newQuitSignalHandler()
	a.signalHandler = sig
	return a, sig
}

// runInBackground delivers Run's result once and then closes, so a later non-blocking read
// still tells that Run has returned after another reader took the result.
func runInBackground(a *App) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- a.Run()
		close(done)
	}()
	return done
}

// loggedMsg reports whether a's recording logger recorded an event with msg.
func loggedMsg(t *testing.T, a *App, msg string) bool {
	t.Helper()
	rec, ok := a.logger.(*recLogger)
	require.True(t, ok, "the App must log through a recLogger")
	return rec.firstLine(func(e *recEvent) bool { return e.msg == msg }) != nil
}

func awaitRun(t *testing.T, done <-chan error) error {
	t.Helper()
	return awaitRunWithin(t, done, probeRunDeadline)
}

// awaitRunWithin is awaitRun with the caller's deadline.
func awaitRunWithin(t *testing.T, done <-chan error, deadline time.Duration) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(deadline):
		t.Fatal("Run did not return")
		return nil
	}
}

// TestRequireProbeSeam pins that server.probes.port is never silently ignored: with the
// port set, a server without the probe seam fails startup naming the key, and with it
// unset (or no config at all) the seam is not required.
func TestRequireProbeSeam(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *config.Config
		srv     ServerRunner
		wantErr bool
	}{
		{name: "nil_config_needs_no_seam", cfg: nil, srv: newMockServer()},
		{name: "unset_port_needs_no_seam", cfg: probeTestConfig(0), srv: newMockServer()},
		{name: "set_port_without_seam_fails", cfg: probeTestConfig(probeSeamPort), srv: newMockServer(), wantErr: true},
		{name: "set_port_with_seam_passes", cfg: probeTestConfig(probeSeamPort), srv: newProbeSeamServer()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{cfg: tc.cfg, server: tc.srv}
			err := a.requireProbeSeam()
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), probeSeamKey)
		})
	}
}

// TestPrepareRuntimeFailsClosedWithoutProbeSeam pins where the seam check runs: an
// injected server without the seam aborts startup before any kind starts, and one with
// the port unset starts as before.
func TestPrepareRuntimeFailsClosedWithoutProbeSeam(t *testing.T) {
	tests := []struct {
		name      string
		probePort int
		wantErr   bool
	}{
		{name: "set_port_aborts_before_kinds_start", probePort: probeSeamPort, wantErr: true},
		{name: "unset_port_starts", probePort: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newLifecycleCheckAppWithLogger(t, probeTestConfig(tc.probePort), &recLogger{})

			err := a.prepareRuntime(context.Background())

			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), probeSeamKey)
			assert.False(t, a.judge.started, "no kind may start once the probe seam check failed")
		})
	}
}

// TestRunJoinsProbeErrorDrainedAfterApplicationError pins the drain on the server-error
// path: the application listener's error wakes Run, and a probe listener error that only
// arrives during shutdown is joined into Run's result rather than lost.
func TestRunJoinsProbeErrorDrainedAfterApplicationError(t *testing.T) {
	srv := newProbeSeamServer()
	appErr := errors.New("application listener serve failed")
	probeErr := errors.New("probe listener serve failed")
	srv.startErr = appErr
	srv.releaseStart()
	srv.onShutdown = func() { srv.stopProbes(probeErr) }
	a, _ := newProbeRunApp(t, probeTestConfig(probeSeamPort), srv)

	err := awaitRun(t, runInBackground(a))

	require.ErrorIs(t, err, appErr)
	require.ErrorIs(t, err, probeErr)
}

// TestRunReturnsServerShutdownError pins that Run's result carries a failed application
// drain alongside the serve errors it joins.
func TestRunReturnsServerShutdownError(t *testing.T) {
	srv := newMockServer()
	shutdownErr := errors.New("application drain failed")
	srv.shutdownErr = shutdownErr
	a, sig := newProbeRunApp(t, probeTestConfig(0), srv)

	done := runInBackground(a)
	sig.requestShutdown(t)

	require.ErrorIs(t, awaitRun(t, done), shutdownErr)
}

func receiveOpen(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err, open := <-ch:
		require.True(t, open, "channel closed before delivering a value")
		return err
	case <-time.After(probeRunDeadline):
		t.Fatal("no value arrived")
		return nil
	}
}

func requireClosed(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err, open := <-ch:
		require.False(t, open, "channel carried %v instead of closing", err)
	case <-time.After(probeRunDeadline):
		t.Fatal("channel did not close after its senders finished")
	}
}

// TestForwardServeFailureSendsOnlyTheFirstFailure pins the forwarder's at-most-once send of
// a real failure, which keeps serve's one-slot-per-sender buffer from blocking and a clean
// stop from ending Run even if a server broke the ProbeErrors contract; it still reads the
// channel to its close.
func TestForwardServeFailureSendsOnlyTheFirstFailure(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")
	probeErrs := make(chan error, 4)
	probeErrs <- nil
	probeErrs <- http.ErrServerClosed
	probeErrs <- first
	probeErrs <- second
	close(probeErrs)
	errCh := make(chan error, 2)

	forwardServeFailure(probeErrs, errCh)
	close(errCh)

	var got []error
	for err := range errCh {
		got = append(got, err)
	}
	assert.Equal(t, []error{first}, got)
	assert.Empty(t, probeErrs, "the forwarder reads ProbeErrors until it closes")
}

// TestDrainServerErrorJoinsEveryListenerFailure pins drain-until-closed: every failure
// any listener sent is joined, and clean stops are dropped value by value so the
// sentinel never masks a real failure in the joined result.
func TestDrainServerErrorJoinsEveryListenerFailure(t *testing.T) {
	appErr := errors.New("application listener serve failed")
	probeErr := errors.New("probe listener serve failed")
	tests := []struct {
		name   string
		values []error
		want   []error
	}{
		{name: "joins_both_listeners_failures", values: []error{appErr, probeErr}, want: []error{appErr, probeErr}},
		{name: "clean_stop_does_not_mask_a_failure", values: []error{http.ErrServerClosed, probeErr}, want: []error{probeErr}},
		{name: "clean_stops_drain_to_nil", values: []error{nil, http.ErrServerClosed}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan error, len(tc.values))
			for _, v := range tc.values {
				ch <- v
			}
			close(ch)
			rec := &recLogger{}
			a := &App{logger: rec}

			err := a.drainServerError(ch)

			logged := rec.firstLine(func(e *recEvent) bool { return e.msg == drainedFailureMsg })
			if len(tc.want) == 0 {
				require.NoError(t, err)
				assert.Nil(t, logged, "a clean drain logs no failure")
				return
			}
			for _, w := range tc.want {
				require.ErrorIs(t, err, w)
			}
			require.NotErrorIs(t, err, http.ErrServerClosed)
			require.NotNil(t, logged, "the joined failure is logged")
			assert.Equal(t, err.Error(), logged.err)
		})
	}
}

// TestDrainServerErrorWaitsForALateSender pins that the drain does not stop at the first
// value: Start may report only once its own drain ends, after the probe forwarder sent.
// The bound is the outer timeout, not the inner: with a 1ns shutdown timeout the late
// sender is still waited for.
func TestDrainServerErrorWaitsForALateSender(t *testing.T) {
	probeErr := errors.New("probe listener serve failed")
	appErr := errors.New("application listener serve failed")
	ch := make(chan error, 2)
	ch <- probeErr
	go func() {
		time.Sleep(50 * time.Millisecond)
		ch <- appErr
		close(ch)
	}()
	cfg := &config.Config{}
	cfg.Server.Timeout.Shutdown = time.Nanosecond
	a := &App{cfg: cfg, logger: &recLogger{}}

	err := a.drainServerError(ch)

	require.ErrorIs(t, err, probeErr)
	require.ErrorIs(t, err, appErr)
}

// TestReceiveServeFailuresStopsAtTimeout pins the outer bound: a sender that never
// finishes does not hold the drain past its timeout, and is itself reported as a failure.
func TestReceiveServeFailuresStopsAtTimeout(t *testing.T) {
	timeout := make(chan time.Time, 1)
	timeout <- time.Now()
	rec := &recLogger{}
	a := &App{logger: rec}

	failures := a.receiveServeFailures(make(chan error), timeout)

	require.Len(t, failures, 1)
	require.ErrorContains(t, failures[0], drainTimeoutErrText)
	assert.NotNil(t, rec.firstLine(func(e *recEvent) bool {
		return e.level == "warn" && e.msg == drainTimeoutWarnMsg
	}))
}

// TestReceiveServeFailuresKeepsFailuresCollectedBeforeTimeout pins that a timeout adds to
// the failures already received rather than replacing them. Once the send completes, ch
// has no sender left, so only timeout can be ready.
func TestReceiveServeFailuresKeepsFailuresCollectedBeforeTimeout(t *testing.T) {
	probeErr := errors.New("probe listener serve failed")
	ch := make(chan error)
	timeout := make(chan time.Time)
	go func() {
		ch <- probeErr
		timeout <- time.Now()
	}()
	a := &App{logger: &recLogger{}}

	failures := a.receiveServeFailures(ch, timeout)

	require.Len(t, failures, 2)
	require.ErrorIs(t, failures[0], probeErr)
	assert.ErrorContains(t, failures[1], drainTimeoutErrText)
}

// TestRunServesRealProbeListenerUntilShutdown runs the fan-in against a real server: the
// probe listener answers while Run serves, and a shutdown signal ends Run cleanly with
// ProbeErrors closed, so the drain saw both senders finish rather than timing out.
func TestRunServesRealProbeListenerUntilShutdown(t *testing.T) {
	cfg := probeRunConfig(testutil.ReserveFreePort(t))
	srv := server.New(cfg, &recLogger{})
	a, sig := newProbeRunApp(t, cfg, srv)

	done := runInBackground(a)
	require.Eventually(t, func() bool { return srv.ProbeBoundAddr() != nil }, probeRunDeadline, 10*time.Millisecond)

	code, _ := getOverHTTP(t, probeRunClient(), "http://"+srv.ProbeBoundAddr().String()+"/health")
	assert.Equal(t, http.StatusOK, code)

	sig.requestShutdown(t)
	require.NoError(t, awaitRun(t, done))
	_, open := <-srv.ProbeErrors()
	assert.False(t, open, "ProbeErrors must be closed once Run returns")
}

// TestPostRegisterRoutesSeesProbeDescriptorsOnTheirListener pins the route table the hook
// receives in both modes: exactly four probe descriptors, base-prefixed on the application
// listener at port 0, unprefixed on the probe listener with the port set, where the
// application listener's 404 reservations carry no descriptor.
func TestPostRegisterRoutesSeesProbeDescriptorsOnTheirListener(t *testing.T) {
	tests := []struct {
		name      string
		probePort int
		want      map[string]string // HandlerID -> Listener
	}{
		{name: "probe_listener_disabled", probePort: 0, want: map[string]string{
			"GET:/api/health": "", "HEAD:/api/health": "", "GET:/api/ready": "", "HEAD:/api/ready": "",
			"GET:/api/orders": "", "POST:/api/orders": "",
		}},
		{name: "probe_listener_enabled", probePort: probeSeamPort, want: map[string]string{
			"probes:GET:/health": server.ListenerProbes, "probes:HEAD:/health": server.ListenerProbes,
			"probes:GET:/ready": server.ListenerProbes, "probes:HEAD:/ready": server.ListenerProbes,
			"GET:/api/orders": "", "POST:/api/orders": "",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server.DefaultRouteRegistry.Clear()
			t.Cleanup(server.DefaultRouteRegistry.Clear)
			cfg := minimalAppConfig("/api")
			cfg.Server.Probes.Port = tt.probePort
			var got []server.RouteDescriptor
			a := newConfiguredApp(t, cfg, &Options{PostRegisterRoutes: func(routes []server.RouteDescriptor) error {
				got = routes
				return nil
			}})
			require.NoError(t, a.RegisterModule(&routeTableModule{name: "orders"}))

			require.NoError(t, a.prepareRuntime(context.Background()))

			require.Len(t, a.probeRoutes, 4)
			listeners := map[string]string{}
			for _, d := range got {
				listeners[d.HandlerID] = d.Listener
			}
			assert.Len(t, got, len(tt.want), "one descriptor per route, none for a reservation")
			assert.Equal(t, tt.want, listeners)
		})
	}
}

// readyOverHTTP serves one /ready against a real listener with App.readyCheck registered the
// way Builder.RegisterReadyHandler registers it, and returns the answer off the wire. probe
// selects which listener carries the probe: with server.probes.port set /ready lives on the
// probe listener alone, otherwise on the application listener. liveErr, when non-nil, fails
// the one critical kind the judge walks.
func readyOverHTTP(t *testing.T, probe bool, liveErr error) (code int, body string) {
	t.Helper()

	probePort := 0
	if probe {
		probePort = testutil.ReserveFreePort(t)
	}
	cfg := probeRunConfig(probePort)

	a := &App{cfg: cfg, logger: &recLogger{}}
	installSealedSlots(a, describe(componentDatabase, true, liveErr, map[string]any{"active_connections": 2}))

	srv := server.New(cfg, &recLogger{})
	srv.RegisterReadyHandler(a.readyCheck)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	t.Cleanup(func() {
		require.NoError(t, srv.Shutdown(context.Background()))
		require.NoError(t, awaitRun(t, errCh))
	})

	awaitReadyCommit(t, srv)

	addr := srv.BoundAddr()
	if probe {
		addr = srv.ProbeBoundAddr()
	}
	require.NotNil(t, addr)

	return getOverHTTP(t, probeRunClient(), "http://"+addr.String()+"/ready")
}

// TestReadyAnswersStatusOnlyOnEitherListener is ADR-120's body contract read off the wire
// rather than out of a renderer: a real listener, App.readyCheck behind it, and both verdicts
// asserted on both listeners. The probe listener is not a formality — with server.probes.port
// set it is the only place /ready answers, it runs no limiter and no tenant resolution, and
// the trim has to hold there too. The kind-name sweep is the disclosure half: the failing row
// really does have a database kind, and a body that named it would fail here.
func TestReadyAnswersStatusOnlyOnEitherListener(t *testing.T) {
	listeners := []struct {
		name  string
		probe bool
	}{
		{name: "application_listener"},
		{name: "probe_listener", probe: true},
	}
	verdicts := []struct {
		name     string
		liveErr  error
		wantCode int
		wantBody string
	}{
		{name: "ready", wantCode: http.StatusOK, wantBody: readyBodyJSON},
		{
			name:     "not_ready",
			liveErr:  errors.New(pgconnIdentityError),
			wantCode: http.StatusServiceUnavailable,
			wantBody: notReadyBodyJSON,
		},
	}

	for _, listener := range listeners {
		for _, verdict := range verdicts {
			t.Run(listener.name+"_"+verdict.name, func(t *testing.T) {
				code, body := readyOverHTTP(t, listener.probe, verdict.liveErr)

				assert.Equal(t, verdict.wantCode, code)
				assert.JSONEq(t, verdict.wantBody, body)
				assertReadyBodyOmits(t, body,
					componentDatabase, componentMessaging, componentCache, componentStreams, componentReadiness,
					"active_connections")
			})
		}
	}
}

// TestReadyAnswersNotReadyDuringTheApplicationDrain pins the drain on the listener a
// deployment actually polls through one: the probe listener outlives the application
// listener's drain, the stopping latch answers ahead of App.readyCheck — which does not
// judge the 503 poll — and the body is the same 503 a failing kind serves. Before ADR-120
// the two differed, so an unauthenticated caller could tell a pod draining on purpose from
// one whose database was down; now it cannot, and a draining pod still leaves the rotation.
func TestReadyAnswersNotReadyDuringTheApplicationDrain(t *testing.T) {
	cfg := probeRunConfig(testutil.ReserveFreePort(t))

	a := &App{cfg: cfg, logger: &recLogger{}}
	installSealedSlots(a, describe(componentDatabase, true, nil, nil))

	var judged atomic.Int32
	srv := server.New(cfg, &recLogger{})
	srv.RegisterReadyHandler(func(c server.HandlerContext) error {
		judged.Add(1)
		return a.readyCheck(c)
	})

	arrived := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	srv.ModuleGroup().Add(http.MethodGet, "/slow", func(c server.HandlerContext) error {
		close(arrived)
		<-release
		return c.String(http.StatusOK, "slow")
	})

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	awaitReadyCommit(t, srv)

	client := probeRunClient()
	probeURL := "http://" + srv.ProbeBoundAddr().String() + "/ready"
	code, body := getOverHTTP(t, client, probeURL)
	require.Equal(t, http.StatusOK, code)
	require.JSONEq(t, readyBodyJSON, body)
	require.Equal(t, int32(1), judged.Load(), "the App's handler is what answered before the drain")

	// Hold the application listener's drain open, so the probe listener is still serving
	// while Shutdown is in flight — the window a load balancer polls.
	type heldAnswer struct {
		code int
		err  error
	}
	held := make(chan heldAnswer, 1)
	go func() {
		slow, slowErr := fetch(client, http.MethodGet, "http://"+srv.BoundAddr().String()+"/slow")
		held <- heldAnswer{code: slow.code, err: slowErr}
	}()
	<-arrived

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- srv.Shutdown(context.Background()) }()

	// A poll that lands before Shutdown trips the latch is still judged by the App's
	// handler, so pin the poll that answered 503 rather than an absolute count.
	var draining string
	var judgedDuring int32
	require.Eventually(t, func() bool {
		before := judged.Load()
		ans, drainingErr := fetch(client, http.MethodGet, probeURL)
		if drainingErr != nil {
			return false
		}
		draining = ans.body
		judgedDuring = judged.Load() - before
		return ans.code == http.StatusServiceUnavailable
	}, probeRunDeadline, 10*time.Millisecond, "the probe listener must answer 503 while the application drains")
	assert.JSONEq(t, notReadyBodyJSON, draining)
	assert.Zero(t, judgedDuring, "the stopping latch answers ahead of the App's handler")

	releaseOnce()
	slow := <-held
	require.NoError(t, slow.err)
	assert.Equal(t, http.StatusOK, slow.code, "the held application request finished its own drain")
	require.NoError(t, <-shutdownDone)
	require.NoError(t, awaitRun(t, errCh))
}

// httpAnswer is one response off the wire.
type httpAnswer struct {
	code   int
	body   string
	header http.Header
}

// fetch issues one request and reports its failure to the caller rather than to t, so it is
// safe from an Eventually condition and from a background goroutine, where require would abort
// a goroutine that is not the test's.
func fetch(client *http.Client, method, url string) (ans httpAnswer, err error) {
	req, err := http.NewRequestWithContext(context.Background(), method, url, http.NoBody)
	if err != nil {
		return httpAnswer{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpAnswer{}, err
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	raw, readErr := io.ReadAll(resp.Body)
	return httpAnswer{code: resp.StatusCode, body: string(raw), header: resp.Header}, readErr
}

// sendOverHTTP is fetch for a call on the test goroutine: a failed request fails the test.
func sendOverHTTP(t *testing.T, client *http.Client, method, url string) httpAnswer {
	t.Helper()

	ans, err := fetch(client, method, url)
	require.NoError(t, err)
	return ans
}

// getOverHTTP is sendOverHTTP for a GET that needs only the status and body.
func getOverHTTP(t *testing.T, client *http.Client, url string) (code int, body string) {
	t.Helper()

	ans := sendOverHTTP(t, client, http.MethodGet, url)
	return ans.code, ans.body
}
