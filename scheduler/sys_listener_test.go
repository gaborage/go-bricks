package scheduler

import (
	"context"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/server"
)

const (
	sysAppJobID    = "sys-job"
	sysAppBase     = "/api"
	sysAppDeadline = 5 * time.Second
)

// sysJobsModule registers one job that cannot fire on its own during a test, so every run is a
// manual trigger.
type sysJobsModule struct{ job *counterJob }

func (m *sysJobsModule) Name() string                 { return "jobs" }
func (m *sysJobsModule) Init(_ *app.ModuleDeps) error { return nil }
func (m *sysJobsModule) Shutdown() error              { return nil }
func (m *sysJobsModule) RegisterJobs(r app.JobRegistrar) error {
	return r.FixedRate(sysAppJobID, m.job, time.Hour)
}

// quitSignal hands Run's quit channel to the test once Run registers it.
type quitSignal struct{ registered chan chan<- os.Signal }

func (q *quitSignal) Notify(c chan<- os.Signal, _ ...os.Signal) { q.registered <- c }

// sysAppConfig is a config app.NewWithConfig validates, on reserved loopback ports.
func sysAppConfig(t *testing.T, sysEnabled bool) *config.Config {
	cfg := &config.Config{App: config.AppConfig{Name: "scheduler-sys", Env: "test", Version: "1.0.0"}}
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = testutil.ReserveFreePort(t)
	cfg.Server.Timeout = config.TimeoutConfig{
		Read: sysAppDeadline, Write: sysAppDeadline, Middleware: time.Second, Shutdown: time.Second,
	}
	cfg.Server.Path.Base = sysAppBase
	if sysEnabled {
		// Two reservations can return one port; validation would refuse the pair.
		sysPort := testutil.ReserveFreePort(t)
		for sysPort == cfg.Server.Port {
			sysPort = testutil.ReserveFreePort(t)
		}
		cfg.Server.Sys.Port = sysPort
	}
	cfg.Scheduler.Timezone = config.DefaultTimezone
	cfg.Scheduler.Timeout.Shutdown = sysAppDeadline
	cfg.Scheduler.Timeout.SlowJob = sysAppDeadline
	cfg.Log.Level = "error"
	return cfg
}

// runSchedulerApp runs an App with the scheduler module and sysJobsModule on a real server built
// from cfg until the test ends, and returns the server and the job.
func runSchedulerApp(t *testing.T, cfg *config.Config) (*server.Server, *counterJob) {
	t.Helper()
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	srv := server.New(cfg, logger.New("error", false))
	sig := &quitSignal{registered: make(chan chan<- os.Signal, 1)}
	a, _, err := app.NewWithConfig(cfg, &app.Options{Server: srv, SignalHandler: sig})
	require.NoError(t, err)
	job := &counterJob{}
	require.NoError(t, a.RegisterModule(NewModule()))
	require.NoError(t, a.RegisterModule(&sysJobsModule{job: job}))

	done := make(chan error, 1)
	go func() { done <- a.Run() }()
	t.Cleanup(func() {
		select {
		case quit := <-sig.registered:
			quit <- os.Interrupt
		case <-time.After(sysAppDeadline):
			t.Error("Run never registered its signal handler")
		}
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(sysAppDeadline):
			t.Error("Run did not return")
		}
	})
	select {
	case <-srv.ReadyCh():
	case err := <-done:
		t.Fatalf("Run returned before the server was ready: %v", err)
	case <-time.After(sysAppDeadline):
		t.Fatal("the server was not ready in time")
	}
	return srv, job
}

// send issues method to url with the given headers and returns the status, body and Allow header.
func send(t *testing.T, method, url string, header http.Header) (code int, body, allow string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, http.NoBody)
	require.NoError(t, err)
	for k, v := range header {
		req.Header[k] = v
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: sysAppDeadline}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw), resp.Header.Get("Allow")
}

func requireRuns(t *testing.T, job *counterJob, want int64) {
	t.Helper()
	require.Eventually(t, func() bool { return job.Count() == want }, sysAppDeadline, 10*time.Millisecond,
		"the job must have run %d time(s)", want)
}

// TestSystemRoutesMoveToTheSysListener pins the job API end to end through app.Run with the real
// server: with server.sys.port set it answers on the sys port at /_sys/job without the base
// path, and the application port answers 404 at <base>/_sys/job for every method with no Allow
// header and never runs the handler; a request carrying a relay marker gets the 403 (ADR-187).
func TestSystemRoutesMoveToTheSysListener(t *testing.T) {
	srv, job := runSchedulerApp(t, sysAppConfig(t, true))
	require.NotNil(t, srv.SysBoundAddr())
	sysBase := "http://" + srv.SysBoundAddr().String()
	appBase := "http://" + srv.BoundAddr().String()

	for _, path := range []string{sysAppBase + "/_sys/job", sysAppBase + "/_sys/job/" + sysAppJobID} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			code, body, allow := send(t, method, appBase+path, nil)
			assert.Equal(t, http.StatusNotFound, code, "%s %s", method, path)
			assert.Contains(t, body, `"code":"NOT_FOUND"`, "%s %s", method, path)
			assert.Empty(t, allow, "%s %s", method, path)
		}
	}
	assert.Zero(t, job.Count(), "a 404 on the application port never runs the trigger handler")

	code, body, _ := send(t, http.MethodGet, sysBase+"/_sys/job", nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"jobId":"`+sysAppJobID+`"`)

	code, _, _ = send(t, http.MethodPost, sysBase+"/_sys/job/"+sysAppJobID, nil)
	assert.Equal(t, http.StatusAccepted, code)
	requireRuns(t, job, 1)

	code, _, _ = send(t, http.MethodGet, sysBase+"/_sys/job", http.Header{"X-Forwarded-For": {"203.0.113.7"}})
	assert.Equal(t, http.StatusForbidden, code, "the relay-marker guard stays on the sys listener")
	code, _, _ = send(t, http.MethodGet, sysBase+sysAppBase+"/_sys/job", nil)
	assert.Equal(t, http.StatusNotFound, code, "the sys listener serves the job API without the base path")
}

// TestSystemRoutesStayOnTheApplicationListenerByDefault pins the default: with server.sys.port
// at 0 the job API answers at <base>/_sys/job on the application listener, and no sys listener
// binds.
func TestSystemRoutesStayOnTheApplicationListenerByDefault(t *testing.T) {
	srv, job := runSchedulerApp(t, sysAppConfig(t, false))
	assert.Nil(t, srv.SysBoundAddr())
	appBase := "http://" + srv.BoundAddr().String()

	code, body, _ := send(t, http.MethodGet, appBase+sysAppBase+"/_sys/job", nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"jobId":"`+sysAppJobID+`"`)

	code, _, _ = send(t, http.MethodPost, appBase+sysAppBase+"/_sys/job/"+sysAppJobID, nil)
	assert.Equal(t, http.StatusAccepted, code)
	requireRuns(t, job, 1)
}
