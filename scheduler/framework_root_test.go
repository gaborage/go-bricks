package scheduler

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/sysroute"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	"github.com/gaborage/go-bricks/server"
)

type frameworkRootProbeReq struct{}

type frameworkRootProbeResp struct{}

// TestSystemRoutesSkipPathTenant pins ADR-169 with the real scheduler module on a real
// listener: under a path resolver that reads segment 2, GET <base>/_sys/job would resolve
// "_sys", which fails the tenant grammar (400). The seat skips the scheduler root, so the job
// list answers 200, while a route outside the root still resolves and still gets the 400.
func TestSystemRoutesSkipPathTenant(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	cfg := &config.Config{App: config.AppConfig{Name: "scheduler-root", Env: "test", Version: "1.0.0"}}
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Timeout.Read = 5 * time.Second
	cfg.Server.Timeout.Write = 5 * time.Second
	cfg.Server.Path.Base = "/api"
	cfg.Multitenant.Enabled = true
	cfg.Multitenant.Resolver.Type = config.ResolverTypePath
	cfg.Multitenant.Resolver.Path.Segment = 2
	log := logger.New("disabled", true)
	srv := server.NewWithOptions(cfg, log, server.Options{TenantChecker: testutil.TenantSet{}}) // needed to start (ADR-170)

	m := NewModule()
	m.config = cfg
	m.logger = log
	hr := server.NewHandlerRegistry(cfg)
	m.RegisterSystemRoutes(sysroute.Mint(), hr, srv.ModuleGroup())
	server.GET(hr, srv.ModuleGroup(), "/_other/job", func(frameworkRootProbeReq, server.HandlerContext) (frameworkRootProbeResp, server.IAPIError) {
		return frameworkRootProbeResp{}, nil
	})
	require.Empty(t, srv.RouteConflicts(), "the scheduler's own routes are admitted under its root")

	testutil.AssertGETStatuses(t, testutil.StartListener(t, srv), map[string]int{
		"/api/_sys/job":   http.StatusOK,
		"/api/_other/job": http.StatusBadRequest,
	})
}

const scanDebugToken = "scan-debug-token"

// scanRecordingLogger keeps what WithFields binds, which recordingLogger drops.
type scanRecordingLogger struct {
	*recordingLogger
	mu    sync.Mutex
	bound []string
}

func (l *scanRecordingLogger) WithFields(fields map[string]any) logger.Logger {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range fields {
		l.bound = append(l.bound, k+"="+testutil.LogValueText(v))
	}
	return l
}

func (l *scanRecordingLogger) WithContext(any) logger.Logger { return l }

func (l *scanRecordingLogger) boundFields() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.bound)
}

// frameworkRouteScanRequest is one request to a framework route; {v} stands for the value.
type frameworkRouteScanRequest struct {
	name, method, path string
	authorized         bool
	status             int
}

var frameworkRouteScanRequests = []frameworkRouteScanRequest{
	{name: "job_list", method: http.MethodGet, path: "/api/_sys/job", status: http.StatusOK},
	{name: "trigger_unknown_job", method: http.MethodPost, path: "/api/_sys/job/{v}", status: http.StatusNotFound},
	// The job group's CIDR middleware brings echo's catch-all pair, so a wrong method answers 404.
	{name: "job_id_wrong_method", method: http.MethodGet, path: "/api/_sys/job/{v}", status: http.StatusNotFound},
	{name: "sys_catch_all", method: http.MethodGet, path: "/api/_sys/{v}", status: http.StatusNotFound},
	{name: "debug_authorized", method: http.MethodGet, path: "/_debug/goroutines", authorized: true, status: http.StatusOK},
	{name: "debug_unauthorized", method: http.MethodGet, path: "/_debug/goroutines", status: http.StatusUnauthorized},
	{name: "debug_catch_all", method: http.MethodGet, path: "/_debug/{v}", authorized: true, status: http.StatusNotFound},
}

// TestFrameworkRoutesKeepValuesOutOfEverySink extends #2551's request-shape scan to the
// framework's own routes: under a path resolver, the scheduler's job API with the value in the
// job id and the debug routes, served on a real listener with observability on, leave no byte
// run of the path or query value in any log line, span or metric data point.
func TestFrameworkRoutesKeepValuesOutOfEverySink(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	tp := obtest.InstallTestTraceProvider(t)
	mp := obtest.InstallTestMeterProvider(t)
	cfg, err := config.LoadFromMap(map[string]any{
		"app.name":                          "framework-route-scan",
		"app.env":                           "development",
		"observability.enabled":             true,
		"server.path.base":                  "/api",
		"multitenant.enabled":               true,
		"multitenant.resolver.type":         config.ResolverTypePath,
		"multitenant.resolver.path.segment": 2,
		"debug.enabled":                     true,
		"debug.pathprefix":                  "/_debug",
		"debug.allowedips":                  []string{"127.0.0.1"},
		"debug.bearertoken":                 scanDebugToken,
		"debug.endpoints.goroutines":        true,
	})
	require.NoError(t, err)
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", 0
	log := &scanRecordingLogger{recordingLogger: newRecordingLogger()}
	srv := server.NewWithOptions(cfg, log, server.Options{TenantChecker: testutil.TenantSet{}})
	m := NewModule()
	m.config, m.logger = cfg, log
	m.RegisterSystemRoutes(sysroute.Mint(), server.NewHandlerRegistry(cfg, server.WithLogger(log)), srv.ModuleGroup())
	require.NoError(t, app.NewDebugHandlers(nil, &cfg.Debug, log).RegisterDebugEndpoints(srv.RootGroup()))
	require.Empty(t, srv.RouteConflicts())
	base := testutil.StartListener(t, srv)
	log.reset()

	sent := 0
	for _, r := range frameworkRouteScanRequests {
		for _, sp := range testutil.ScanSpellings {
			target := base + strings.ReplaceAll(r.path, "{v}", sp.Value) + "?q=" + testutil.ScanQuery
			req, reqErr := http.NewRequestWithContext(t.Context(), r.method, target, http.NoBody)
			require.NoError(t, reqErr)
			if r.authorized {
				req.Header.Set("Authorization", "Bearer "+scanDebugToken)
			}
			resp, doErr := http.DefaultClient.Do(req)
			require.NoError(t, doErr)
			_, _ = io.Copy(io.Discard, resp.Body)
			require.NoError(t, resp.Body.Close())
			sent++
			assert.Equal(t, r.status, resp.StatusCode, "%s/%s answered off its branch", r.name, sp.Name)
		}
	}
	// The access line and the span are written after the response, so wait for one per request.
	require.Eventually(t, func() bool {
		return len(log.linesWith(func(l recordedLine) bool { return strings.Contains(l.msg, " completed in ") })) == sent &&
			len(tp.Exporter.GetSpans()) >= sent
	}, 5*time.Second, 10*time.Millisecond, "not every request reached the access line and a span")

	spans := tp.Exporter.GetSpans()
	for i := range spans {
		obtest.AssertNoSpanMarkers(t, &spans[i], testutil.ScanNeedles...)
	}
	var hits []string
	for _, line := range log.lines() {
		hits = append(hits, testutil.FindNeedles("log message", []string{line.msg}, testutil.ScanNeedles)...)
		for k, v := range line.fields {
			hits = append(hits, testutil.FindNeedles("log field "+k, []string{k + "=" + testutil.LogValueText(v)}, testutil.ScanNeedles)...)
		}
	}
	hits = append(hits, testutil.FindNeedles("logger fields", log.boundFields(), testutil.ScanNeedles)...)
	rm := mp.Collect(t)
	points, err := testutil.MetricPointTexts(&rm)
	require.NoError(t, err)
	require.NotEmpty(t, points, "no metric data point was recorded")
	hits = append(hits, testutil.FindNeedles("metric", points, testutil.ScanNeedles)...)
	assert.Empty(t, hits, "a request value reached a sink")
}
