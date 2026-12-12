package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/leasescope"
	"github.com/gaborage/go-bricks/internal/pathutil"
	"github.com/gaborage/go-bricks/internal/testutil"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	sysGroupHeader  = "X-Sys-Group"
	globalMWHeader  = "X-Global-Middleware"
	sysStartMsg     = "Starting sys listener..."
	sysOverrunMsg   = "Sys listener did not drain before the shutdown context ended; closing it"
	sysTestJobRoute = "/job/:jobId"
)

type sysJobRequest struct {
	JobID string `param:"jobId" validate:"required,min=2"`
}

type sysJobResponse struct {
	JobID     string `json:"jobId"`
	Triggered bool   `json:"triggered"`
}

// setHeader returns middleware that sets name on the response before the rest of the chain.
func setHeader(name string) MiddlewareFunc {
	return func(c HandlerContext, next func() error) error {
		c.ResponseWriter().Header().Set(name, "ran")
		return next()
	}
}

// TestServerSysListenerServesSysRoutes pins the sys listener on real ports: routes registered
// through SysRootGroup and SysModuleGroup answer on the sys port at their unprefixed paths and
// 404 on the application port at the path each reserves, beside a module param and wildcard
// route; module routes and global middleware stay off the sys port; the sys chain stamps the
// secure headers and a request ID and installs requestEnrich's context. A graceful Shutdown
// closes SysErrors and frees the port, and registration after Start panics.
func TestServerSysListenerServesSysRoutes(t *testing.T) {
	log := &testLogger{}
	srv := newServer(newProbeTestConfig(probeTestBase), log, withEphemeralSysListener())
	srv.RegisterGlobalMiddleware(setHeader(globalMWHeader))
	for _, route := range []string{"/*", "/:id"} {
		srv.ModuleGroup().Add(http.MethodPost, route, answerWith("module"))
		srv.RootGroup().Add(http.MethodGet, pathutil.SystemPrefix+route, answerWith("root"))
	}
	srv.ModuleGroup().Add(http.MethodGet, "/orders", answerWith("orders"))

	debug := srv.SysRootGroup().Group(pathutil.SystemPrefix)
	debug.Use(setHeader(sysGroupHeader))
	debug.Add(http.MethodGet, "/info", answerWith("info"))
	debug.Add(http.MethodGet, "/scope", func(c HandlerContext) error {
		_, scoped := leasescope.FromContext(c.RequestContext())
		_, traced := gobrickstrace.IDFromContext(c.RequestContext())
		return c.String(http.StatusOK, fmt.Sprintf("scoped=%t traced=%t", scoped, traced))
	})
	var typedRan atomic.Bool
	POST(NewHandlerRegistry(srv.cfg), srv.SysModuleGroup().Group(pathutil.SystemPrefix), sysTestJobRoute,
		func(req sysJobRequest, _ HandlerContext) (sysJobResponse, IAPIError) {
			typedRan.Store(true)
			return sysJobResponse{JobID: req.JobID, Triggered: true}, nil
		})
	require.Empty(t, srv.RouteConflicts())

	errCh := startServer(srv)
	waitForServerReady(t, srv)
	require.NotNil(t, srv.SysBoundAddr())
	assert.NotEqual(t, srv.BoundAddr().String(), srv.SysBoundAddr().String())

	sys := func(path string) string { return listenerURL(srv.SysBoundAddr(), path) }
	app := func(path string) string { return listenerURL(srv.BoundAddr(), path) }
	client := noKeepAliveClient()
	tests := []struct {
		name          string
		method        string
		url           string
		wantCode      int
		wantBody      string
		wantHeaders   map[string]string // "" asserts the header is absent
		wantRequestID bool
	}{
		{
			name: "sys_raw_root_route", method: http.MethodGet, url: sys("/_sys/info"), wantCode: http.StatusOK, wantBody: "info",
			wantHeaders: map[string]string{sysGroupHeader: "ran"},
		},
		{
			name: "app_reserves_raw_root_route", method: http.MethodGet, url: app("/_sys/info"), wantCode: http.StatusNotFound,
			wantBody: `"NOT_FOUND"`, wantHeaders: map[string]string{sysGroupHeader: ""},
		},
		{name: "sys_typed_module_route", method: http.MethodPost, url: sys("/_sys/job/abc"), wantCode: http.StatusOK, wantBody: `"jobId":"abc"`},
		{
			name: "app_reserves_typed_module_route", method: http.MethodPost, url: app(probeTestBase + "/_sys/job/abc"),
			wantCode: http.StatusNotFound, wantBody: `"NOT_FOUND"`,
		},
		{name: "sys_does_not_serve_prefixed_path", method: http.MethodPost, url: sys(probeTestBase + "/_sys/job/abc"), wantCode: http.StatusNotFound},
		{name: "app_module_wildcard_control", method: http.MethodPost, url: app(probeTestBase + "/a/b"), wantCode: http.StatusOK, wantBody: "module"},
		{name: "app_root_wildcard_control", method: http.MethodGet, url: app("/_sys/a/b"), wantCode: http.StatusOK, wantBody: "root"},
		{name: "app_root_param_control", method: http.MethodGet, url: app("/_sys/other"), wantCode: http.StatusOK, wantBody: "root"},
		{name: "app_module_param_control", method: http.MethodPost, url: app(probeTestBase + "/42"), wantCode: http.StatusOK, wantBody: "module"},
		{name: "sys_module_route_absent", method: http.MethodGet, url: sys(probeTestBase + "/orders"), wantCode: http.StatusNotFound},
		{name: "sys_unprefixed_module_route_absent", method: http.MethodGet, url: sys("/orders"), wantCode: http.StatusNotFound},
		{
			name: "sys_chain", method: http.MethodGet, url: sys("/_sys/scope"), wantCode: http.StatusOK, wantBody: "scoped=true traced=true",
			wantHeaders: map[string]string{echo.HeaderXContentTypeOptions: "nosniff", globalMWHeader: ""}, wantRequestID: true,
		},
		{
			name: "app_global_middleware_control", method: http.MethodGet, url: app(probeTestBase + "/orders"), wantCode: http.StatusOK,
			wantBody: "orders", wantHeaders: map[string]string{globalMWHeader: "ran"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := doRequest(t.Context(), client, tt.method, tt.url)
			require.NoError(t, err)
			assert.Equal(t, tt.wantCode, res.code)
			assert.Contains(t, res.body, tt.wantBody)
			for name, want := range tt.wantHeaders {
				assert.Equal(t, want, res.header.Get(name), name)
			}
			if tt.wantRequestID {
				assert.NotEmpty(t, res.header.Get(echo.HeaderXRequestID))
			}
		})
	}
	assert.True(t, typedRan.Load(), "the typed handler ran, so the sys engine validated its request")

	assert.True(t, panicsWith(t, ErrRegistrationAfterStart, func() { srv.SysRootGroup().Add(http.MethodGet, "/late", answerWith("late")) }))
	assert.True(t, panicsWith(t, ErrRegistrationAfterStart, func() { srv.SysModuleGroup().Group("/late", setHeader(sysGroupHeader)) }))

	sysAddr := srv.SysBoundAddr()
	shutdownAndDrain(t, srv, errCh)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
	requireFreePort(t, sysAddr.String())
}

// TestServerSysRegistrarsDescribeSysRoutes pins the route table: a route registered through a
// sys registrar is described at its sys path on ListenerSys with a "sys:"-prefixed HandlerID,
// typed or raw, while its application-listener reservation has no descriptor yet stays claimed.
// Two sys routes at one sys path conflict even when their application paths differ.
func TestServerSysRegistrarsDescribeSysRoutes(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)
	srv := newServer(newProbeTestConfig(probeTestBase), &testLogger{}, withEphemeralSysListener())

	jobs := srv.SysModuleGroup().Group(pathutil.SystemPrefix)
	assert.Equal(t, "/_sys/job", jobs.FullPath("/job"), "FullPath names the sys listener's path")
	GET(NewHandlerRegistry(srv.cfg), jobs, "/job", func(sysJobRequest, HandlerContext) (sysJobResponse, IAPIError) {
		return sysJobResponse{}, nil
	}, WithModule("scheduler"), WithHandlerName("listJobs"))
	srv.SysRootGroup().Group(pathutil.SystemPrefix).Add(http.MethodGet, "/info", answerWith("info"))

	byID := map[string]RouteDescriptor{}
	for _, d := range DefaultRouteRegistry.Routes() {
		byID[d.HandlerID] = d
		assert.NotEqual(t, probeTestBase+"/_sys/job", d.Path, "the reservation carries no descriptor")
	}
	job, ok := byID["sys:GET:/_sys/job"]
	require.True(t, ok)
	assert.Equal(t, "/_sys/job", job.Path)
	assert.Equal(t, ListenerSys, job.Listener)
	assert.Equal(t, "scheduler", job.ModuleName)
	assert.NotNil(t, job.RequestType)
	info, ok := byID["sys:GET:/_sys/info"]
	require.True(t, ok)
	assert.Equal(t, "/_sys/info", info.Path)
	assert.Equal(t, ListenerSys, info.Listener)

	srv.ModuleGroup().Group(pathutil.SystemPrefix).Add(http.MethodGet, "/job", answerWith("dup"))
	srv.RootGroup().Add(http.MethodGet, "/_sys/info", answerWith("dup"))
	srv.SysRootGroup().Add(http.MethodGet, "/_sys/job", answerWith("dup"))

	// A RouteOption on an application route cannot claim the sys listener.
	GET(NewHandlerRegistry(srv.cfg), srv.ModuleGroup(), "/orders", func(sysJobRequest, HandlerContext) (sysJobResponse, IAPIError) {
		return sysJobResponse{}, nil
	}, func(d *RouteDescriptor) { d.Listener = ListenerSys })
	for _, d := range DefaultRouteRegistry.Routes() {
		if d.Path == probeTestBase+"/orders" {
			assert.Empty(t, d.Listener, "an application route is described on the application listener")
		}
	}

	conflicts := srv.RouteConflicts()
	require.Len(t, conflicts, 3)
	for _, c := range conflicts {
		assert.Equal(t, RouteConflictReasonDuplicate, c.Reason)
	}
	assert.Equal(t, probeTestBase+"/_sys/job", conflicts[0].Path)
	assert.Equal(t, "listJobs", conflicts[0].First.HandlerName)
	assert.Equal(t, "/_sys/info", conflicts[1].Path)
	assert.Equal(t, "/_sys/job", conflicts[2].Path, "a sys root route at a sys module route's sys path")
	assert.Equal(t, probeTestBase+"/_sys/job", conflicts[2].FirstPath)
}

// TestServerSysRegistrarsAdmitAsRootAndModuleGroups pins admission parity: under each
// tenant-resolver kind, the registrations a sys registrar refuses are exactly those
// RootGroup and ModuleGroup refuse, framework route roots (ADR-168) included.
func TestServerSysRegistrarsAdmitAsRootAndModuleGroups(t *testing.T) {
	register := func(root, module RouteRegistrar) {
		module.Group(pathutil.SystemPrefix).Add(http.MethodGet, "/mine", answerWith("x"))
		module.Group(pathutil.SystemPrefix+"/grouped", setHeader(sysGroupHeader)).Add(http.MethodGet, "/x", answerWith("x"))
		module.Add(http.MethodGet, "/_system", answerWith("x"))
		debug := root.Group("/_debug")
		debug.Use(setHeader(sysGroupHeader))
		debug.Add(http.MethodGet, "/gc", answerWith("x"))
	}
	tests := []struct {
		name          string
		multitenant   bool
		resolver      string
		wantConflicts bool
	}{
		{name: "multitenant_off"},
		{name: "header_resolver", multitenant: true, resolver: config.ResolverTypeHeader},
		{name: "path_resolver", multitenant: true, resolver: config.ResolverTypePath, wantConflicts: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := frameworkRootsConfig(tt.resolver)
			cfg.Multitenant.Enabled = tt.multitenant
			cfg.Server.Path.Base = probeTestBase
			cfg.Debug.Enabled = true
			cfg.Debug.PathPrefix = "/_debug"

			plain := newServer(cfg, &testLogger{})
			register(plain.RootGroup(), plain.ModuleGroup())
			sys := newServer(cfg, &testLogger{}, withEphemeralSysListener())
			register(sys.SysRootGroup(), sys.SysModuleGroup())

			assert.Equal(t, tt.wantConflicts, len(plain.RouteConflicts()) > 0)
			assert.Equal(t, plain.RouteConflicts(), sys.RouteConflicts())
		})
	}
}

// TestTenantOwnedGroupRefusesSysRegistrar pins that a tenant-owned family cannot be built on a
// sys registrar or a Group below one: the sys listener has no tenant seat.
func TestTenantOwnedGroupRefusesSysRegistrar(t *testing.T) {
	srv := newServer(newProbeTestConfig(probeTestBase), &testLogger{}, withEphemeralSysListener())
	tests := []struct {
		name       string
		registrar  RouteRegistrar
		wantPrefix string
	}{
		{name: "sys_root_group", registrar: srv.SysRootGroup(), wantPrefix: "/fam"},
		{name: "sys_module_group", registrar: srv.SysModuleGroup(), wantPrefix: probeTestBase + "/fam"},
		{name: "group_below_sys_registrar", registrar: srv.SysRootGroup().Group(pathutil.SystemPrefix), wantPrefix: "/_sys/fam"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.PanicsWithValue(t, tenantFamilyRefusal(tt.wantPrefix, "the registrar serves the sys listener, which has no tenant seat"),
				func() { TenantOwnedGroup(tt.registrar, "/fam", TenantPolicy{}) })
		})
	}
}

// TestServerSysListenerDisabledByDefault pins the default: no sys engine, nil registrars,
// SysErrors closed from New, and no sys address or start line after Start.
func TestServerSysListenerDisabledByDefault(t *testing.T) {
	log := &testLogger{}
	srv := New(newProbeTestConfig(probeTestBase), log)
	assert.Nil(t, srv.sys.echo)
	var untypedNil RouteRegistrar // a typed nil *routeGroup would not equal it
	assert.Equal(t, untypedNil, srv.SysRootGroup())
	assert.Equal(t, untypedNil, srv.SysModuleGroup())
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")

	errCh := startServer(srv)
	waitForServerReady(t, srv)
	assert.Nil(t, srv.SysBoundAddr())
	shutdownAndDrain(t, srv, errCh)
	for _, e := range log.logEntries() {
		assert.NotEqual(t, sysStartMsg, e.msg)
	}
}

// TestServerSysListenerStartFailuresCloseBothListeners pins Start's failure paths with both
// side listeners enabled: a refusal before any bind binds neither, a probe bind failure binds
// no sys listener, a sys bind failure closes the probe listener it follows, and an
// application bind failure closes both. Every path closes both error channels, frees every
// port bound, and leaves ReadyCh open.
func TestServerSysListenerStartFailuresCloseBothListeners(t *testing.T) {
	occupied := func(t *testing.T) string { return "127.0.0.1:" + strconv.Itoa(occupyPort(t)) }
	tests := []struct {
		name                    string
		edit                    func(t *testing.T, srv *Server)
		wantProbeBound, wantSys bool
	}{
		{name: "shutdown_before_start", edit: func(t *testing.T, srv *Server) { require.NoError(t, srv.Shutdown(t.Context())) }},
		{name: "refused_registration", edit: func(_ *testing.T, srv *Server) {
			srv.ModuleGroup().Add(http.MethodGet, healthRoute, answerWith("dup"))
		}},
		{name: "probe_bind_failure", edit: func(t *testing.T, srv *Server) { srv.probes.addr = occupied(t) }},
		{name: "sys_bind_failure", edit: func(t *testing.T, srv *Server) { srv.sys.addr = occupied(t) }, wantProbeBound: true},
		{
			name: "application_bind_failure", edit: func(t *testing.T, srv *Server) { srv.cfg.Server.Port = occupyPort(t) },
			wantProbeBound: true, wantSys: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newServer(newProbeTestConfig(""), &testLogger{}, withEphemeralProbeListener(), withEphemeralSysListener())
			tt.edit(t, srv)

			requireStartFails(t, srv, "Start served despite the failure")
			assert.Nil(t, srv.BoundAddr())
			assert.False(t, isClosed(srv.ReadyCh()))
			requireErrorsClosed(t, srv.ProbeErrors(), "ProbeErrors")
			requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
			for _, side := range []struct {
				addr net.Addr
				want bool
			}{{srv.ProbeBoundAddr(), tt.wantProbeBound}, {srv.SysBoundAddr(), tt.wantSys}} {
				require.Equal(t, side.want, side.addr != nil)
				if side.addr != nil {
					requireFreePort(t, side.addr.String())
				}
			}
		})
	}
}

// TestServerSysStopOverrunClosesAndWarns pins the sys listener's stop on the caller's ctx: a
// request still in flight when that ctx expires is cut off with a WARN, and Shutdown succeeds.
func TestServerSysStopOverrunClosesAndWarns(t *testing.T) {
	log := &testLogger{}
	srv := newServer(newProbeTestConfig(""), log, withEphemeralSysListener())
	handler, arrived, release := heldHandler(t)
	srv.SysRootGroup().Add(http.MethodGet, "/held", handler)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	t.Cleanup(cancel)
	began := time.Now()
	entry := requireSideStopOverrunWarns(ctx, t, sideStopOverrun{srv, log, srv.sys, "/held", arrived, release, sysOverrunMsg})
	assert.NotContains(t, entry.fields, "budget", "the caller's ctx bounds the stop: there is no budget to name")
	assert.Less(t, time.Since(began), sideStopTimeout, "the caller's ctx, not a detached budget, ends the sys stop")
}

// TestServerSysStopDrainsWithinTheCallerContext pins that the sys stop is not bound by the
// probe listener's detached budget: a sys request in flight past that budget completes within
// the caller's ctx, with no overrun.
func TestServerSysStopDrainsWithinTheCallerContext(t *testing.T) {
	log := &testLogger{}
	srv := newServer(newProbeTestConfig(""), log, withEphemeralProbeListener(), withEphemeralSysListener())
	srv.probes.stopBudget = 20 * time.Millisecond
	arrived := make(chan struct{})
	srv.SysRootGroup().Add(http.MethodGet, "/slow", func(c HandlerContext) error {
		close(arrived)
		time.Sleep(150 * time.Millisecond)
		return c.String(http.StatusOK, "done")
	})
	errCh := startServer(srv)
	waitForServerReady(t, srv)
	held := sendAsync(listenerURL(srv.SysBoundAddr(), "/slow"))
	awaitArrival(t, arrived, held)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, srv.Shutdown(ctx))
	require.NoError(t, <-held, "the sys request in flight completes within the caller's ctx")
	assert.Nil(t, findLogEntry(log.logEntries(), sysOverrunMsg))
	require.NoError(t, <-errCh)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
}

// errorMember returns the "error" member of a framework error envelope, or "" for an empty body.
func errorMember(t *testing.T, body string) string {
	t.Helper()
	if body == "" {
		return ""
	}
	var envelope map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(body), &envelope), body)
	return string(envelope["error"])
}

// TestServerApplicationEngineReservesSysPathsForEveryMethod pins the application listener's
// side of a sys route: at a reserved static or param path every method no route claims there
// answers the 404 an unknown path answers, with no Allow header naming the sys methods, even
// beside root and module param and wildcard routes for every method. A module route for
// another method at a reserved path is still admitted and served.
func TestServerApplicationEngineReservesSysPathsForEveryMethod(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions}
	srv := newServer(newProbeTestConfig(probeTestBase), &testLogger{}, withEphemeralSysListener())
	for _, method := range methods {
		for _, route := range []string{"/*", "/:id"} {
			srv.RootGroup().Add(method, pathutil.SystemPrefix+route, answerWith("root"))
			srv.ModuleGroup().Add(method, route, answerWith("module"))
		}
	}
	debug := srv.SysRootGroup().Group(pathutil.SystemPrefix)
	debug.Add(http.MethodGet, "/gc", answerWith("gc"))
	debug.Add(http.MethodPost, "/gc", answerWith("gc"))
	jobs := srv.SysModuleGroup().Group(pathutil.SystemPrefix)
	jobs.Add(http.MethodPost, sysTestJobRoute, answerWith("job"))
	jobs.Add(http.MethodGet, "/status", answerWith("status"))
	srv.ModuleGroup().Group(pathutil.SystemPrefix).Add(http.MethodPut, "/status", answerWith("module-put"))
	require.Empty(t, srv.RouteConflicts())

	errCh := startServer(srv)
	waitForServerReady(t, srv)
	client := noKeepAliveClient()
	app := func(path string) string { return listenerURL(srv.BoundAddr(), path) }
	for _, method := range methods {
		unknown, err := doRequest(t.Context(), client, method, app("/no/such/path"))
		require.NoError(t, err)
		require.Equal(t, http.StatusNotFound, unknown.code, "control: %s on an unknown path", method)
		for _, path := range []string{"/_sys/gc", probeTestBase + "/_sys/job/abc", probeTestBase + "/_sys/status"} {
			if method == http.MethodPut && path == probeTestBase+"/_sys/status" {
				continue
			}
			res, err := doRequest(t.Context(), client, method, app(path))
			require.NoError(t, err)
			assert.Equal(t, http.StatusNotFound, res.code, "%s %s", method, path)
			assert.Empty(t, res.header.Get("Allow"), "%s %s", method, path)
			assert.Equal(t, errorMember(t, unknown.body), errorMember(t, res.body), "%s %s", method, path)
		}
	}
	moduleRoute, err := doRequest(t.Context(), client, http.MethodPut, app(probeTestBase+"/_sys/status"))
	require.NoError(t, err)
	assert.Equal(t, "module-put", moduleRoute.body, "a module route for another method at a reserved path is served")
	sysRoute, err := doRequest(t.Context(), client, http.MethodPost, listenerURL(srv.SysBoundAddr(), "/_sys/gc"))
	require.NoError(t, err)
	assert.Equal(t, "gc", sysRoute.body, "two sys routes share a path with different methods")
	shutdownAndDrain(t, srv, errCh)
}

// TestServerSysGroupsAtOnePrefixShareTheCatchAll pins how two middleware-bearing groups at one
// sys prefix compose: each matched route runs its own group's middleware only, and an
// unmatched path under the prefix runs the later group's middleware and reaches no handler.
func TestServerSysGroupsAtOnePrefixShareTheCatchAll(t *testing.T) {
	srv := newServer(newProbeTestConfig(probeTestBase), &testLogger{}, withEphemeralSysListener())
	var ran []string
	record := func(name string) MiddlewareFunc {
		return func(_ HandlerContext, next func() error) error {
			ran = append(ran, name)
			return next()
		}
	}
	handled := 0
	handler := func(c HandlerContext) error {
		handled++
		return c.String(http.StatusOK, "ok")
	}
	debug := srv.SysRootGroup().Group(pathutil.SystemPrefix)
	debug.Use(record("debug"))
	debug.Add(http.MethodGet, "/info", handler)
	jobs := srv.SysModuleGroup().Group(pathutil.SystemPrefix)
	jobs.Use(record("jobs"))
	jobs.Add(http.MethodGet, "/job", handler)
	require.Empty(t, srv.RouteConflicts())

	tests := []struct {
		name        string
		path        string
		wantCode    int
		wantRan     []string
		wantHandled int
	}{
		{name: "debug_route", path: "/_sys/info", wantCode: http.StatusOK, wantRan: []string{"debug"}, wantHandled: 1},
		{name: "jobs_route", path: "/_sys/job", wantCode: http.StatusOK, wantRan: []string{"jobs"}, wantHandled: 1},
		{name: "unmatched_under_prefix", path: "/_sys/unknown", wantCode: http.StatusNotFound, wantRan: []string{"jobs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ran, handled = nil, 0
			assert.Equal(t, tt.wantCode, serveEngine(srv.sys.echo, http.MethodGet, tt.path).Code)
			assert.Equal(t, tt.wantRan, ran)
			assert.Equal(t, tt.wantHandled, handled)
		})
	}
}

// newBothSidesServer builds a server with both side listeners on ephemeral ports, a held
// application route at /slow and a held sys route at /held, and starts it.
func newBothSidesServer(t *testing.T, log *testLogger) (srv *Server, errCh <-chan error, app, sys heldRoute) {
	t.Helper()
	srv = newServer(newProbeTestConfig(""), log, withEphemeralProbeListener(), withEphemeralSysListener())
	appHandler, appArrived, appRelease := heldHandler(t)
	srv.ModuleGroup().Add(http.MethodGet, "/slow", appHandler)
	sysHandler, sysArrived, sysRelease := heldHandler(t)
	srv.SysRootGroup().Add(http.MethodGet, "/held", sysHandler)
	errCh = startServer(srv)
	waitForServerReady(t, srv)
	app = heldRoute{done: sendAsync(listenerURL(srv.BoundAddr(), "/slow")), release: appRelease}
	awaitArrival(t, appArrived, app.done)
	sys = heldRoute{done: sendAsync(listenerURL(srv.SysBoundAddr(), "/held")), release: sysRelease}
	awaitArrival(t, sysArrived, sys.done)
	return srv, errCh, app, sys
}

// heldRoute is a request in flight to a held handler: done reports its outcome, release lets
// the handler answer.
type heldRoute struct {
	done    <-chan error
	release func()
}

// requireProbeAnswers fails unless the probe listener answers /health with 200.
func requireProbeAnswers(t *testing.T, srv *Server, msg string) {
	t.Helper()
	res, err := doRequest(t.Context(), noKeepAliveClient(), http.MethodGet, probeURL(srv, healthRoute))
	require.NoError(t, err, msg)
	assert.Equal(t, http.StatusOK, res.code, msg)
}

// TestServerShutdownDrainsSysBesideApplicationThenStopsProbes pins the stop order: the sys
// listener refuses new connections while the application drain is still running, the probe
// listener answers while both drain, and it stops only after both have.
func TestServerShutdownDrainsSysBesideApplicationThenStopsProbes(t *testing.T) {
	srv, errCh, app, sys := newBothSidesServer(t, &testLogger{})
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- srv.Shutdown(context.Background()) }()

	awaitSocketClosed(t, srv.SysBoundAddr().String())
	requireProbeAnswers(t, srv, "the probe listener serves while both listeners drain")
	sys.release()
	require.NoError(t, <-sys.done, "the sys request in flight completes")
	requireProbeAnswers(t, srv, "the probe listener serves while the application listener drains")
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown returned while the application listener was still draining: %v", err)
	default:
	}

	app.release()
	require.NoError(t, <-app.done)
	require.NoError(t, <-shutdownDone)
	require.NoError(t, <-errCh)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
	requireProbeErrorsClosed(t, srv)
	requireFreePort(t, srv.ProbeBoundAddr().String())
}

// TestServerShutdownReturnsApplicationDrainErrorAndStopsSideListeners pins cleanup on a
// failed application drain: its error is returned, and the sys and probe listeners still stop.
func TestServerShutdownReturnsApplicationDrainErrorAndStopsSideListeners(t *testing.T) {
	srv, errCh, app, sys := newBothSidesServer(t, &testLogger{})
	sys.release()
	require.NoError(t, <-sys.done)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	t.Cleanup(cancel)
	require.ErrorIs(t, srv.Shutdown(ctx), context.DeadlineExceeded, "the application drain's error is returned")
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
	requireProbeErrorsClosed(t, srv)
	requireFreePort(t, srv.SysBoundAddr().String())
	requireFreePort(t, srv.ProbeBoundAddr().String())

	app.release()
	<-app.done
	select {
	case <-errCh:
	case <-time.After(15 * time.Second):
		t.Fatal("Start did not return")
	}
}

// TestServerShutdownDrainsSlowSysAndApplicationRequestsTogether pins that a slow application
// request and a slow sys request in flight together both complete within the caller's ctx, with
// no sys overrun. The ctx is generous: the test pins completion, not timing.
func TestServerShutdownDrainsSlowSysAndApplicationRequestsTogether(t *testing.T) {
	const work = 150 * time.Millisecond
	log := &testLogger{}
	srv := newServer(newProbeTestConfig(""), log, withEphemeralSysListener())
	appArrived, sysArrived := make(chan struct{}), make(chan struct{})
	slow := func(arrived chan struct{}) Handler {
		return func(c HandlerContext) error {
			close(arrived)
			time.Sleep(work)
			return c.String(http.StatusOK, "done")
		}
	}
	srv.ModuleGroup().Add(http.MethodGet, "/slow", slow(appArrived))
	srv.SysRootGroup().Add(http.MethodGet, "/work", slow(sysArrived))
	errCh := startServer(srv)
	waitForServerReady(t, srv)
	appDone := sendAsync(listenerURL(srv.BoundAddr(), "/slow"))
	awaitArrival(t, appArrived, appDone)
	sysDone := sendAsync(listenerURL(srv.SysBoundAddr(), "/work"))
	awaitArrival(t, sysArrived, sysDone)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, srv.Shutdown(ctx))
	require.NoError(t, <-appDone)
	require.NoError(t, <-sysDone)
	assert.Nil(t, findLogEntry(log.logEntries(), sysOverrunMsg))
	require.NoError(t, <-errCh)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
}

// TestServerShutdownVetoingStartLeavesSideListenersToShutdown pins a Shutdown that lands
// between the application bind and its readiness commit: Start returns http.ErrServerClosed
// without closing the side listeners, so a sys request Shutdown is draining completes, and
// Shutdown still stops both side listeners and frees their ports.
func TestServerShutdownVetoingStartLeavesSideListenersToShutdown(t *testing.T) {
	srv := newServer(newProbeTestConfig(""), &testLogger{}, withEphemeralProbeListener(), withEphemeralSysListener())
	handler, arrived, release := heldHandler(t)
	srv.SysRootGroup().Add(http.MethodGet, "/held", handler)
	bound, proceed := make(chan struct{}), make(chan struct{})
	srv.testHookListenerBound = func() {
		close(bound)
		<-proceed
	}

	errCh := startServer(srv)
	<-bound
	held := sendAsync(listenerURL(srv.SysBoundAddr(), "/held"))
	awaitArrival(t, arrived, held)
	sysAddr, probeAddr := srv.SysBoundAddr().String(), srv.ProbeBoundAddr().String()
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- srv.Shutdown(context.Background()) }()
	require.Eventually(t, srv.stopping.Load, 2*time.Second, time.Millisecond)
	close(proceed)

	require.ErrorIs(t, <-errCh, http.ErrServerClosed)
	select {
	case err := <-held:
		t.Fatalf("the vetoed Start severed the sys request Shutdown was draining: %v", err)
	default:
	}
	release()
	require.NoError(t, <-held, "the sys request in flight completes")
	require.NoError(t, <-shutdownDone)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
	requireProbeErrorsClosed(t, srv)
	requireFreePort(t, sysAddr)
	requireFreePort(t, probeAddr)
}

// TestServerShutdownVetoingSysStoreLeavesProbeListenerToShutdown pins a Shutdown that latches
// between the probe listener's store and the sys listener's: the sys store is vetoed and Start
// returns http.ErrServerClosed without hard-closing the probe listener, so a probe request in
// flight completes under Shutdown's graceful stop.
func TestServerShutdownVetoingSysStoreLeavesProbeListenerToShutdown(t *testing.T) {
	srv := newServer(newProbeTestConfig(""), &testLogger{}, withEphemeralProbeListener(), withEphemeralSysListener())
	handler, arrived, release := heldHandler(t)
	srv.probes.echo.Add(http.MethodGet, "/held", adaptHandler(handler, srv.cfg, srv.logger))
	stored, proceed := make(chan struct{}), make(chan struct{})
	srv.testHookSideServing = func(l *sideListener) {
		if l == srv.probes {
			close(stored)
			<-proceed
		}
	}

	errCh := startServer(srv)
	<-stored
	held := sendAsync(probeURL(srv, "/held"))
	awaitArrival(t, arrived, held)
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- srv.Shutdown(context.Background()) }()
	require.Eventually(t, srv.stopping.Load, 2*time.Second, time.Millisecond)
	close(proceed)

	require.ErrorIs(t, <-errCh, http.ErrServerClosed)
	assert.Nil(t, srv.SysBoundAddr(), "the sys store is vetoed")
	select {
	case err := <-held:
		t.Fatalf("the vetoed Start severed the probe request Shutdown was draining: %v", err)
	default:
	}
	release()
	require.NoError(t, <-held, "the probe request in flight completes with a status")
	require.NoError(t, <-shutdownDone)
	requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
	requireProbeErrorsClosed(t, srv)
	requireFreePort(t, srv.ProbeBoundAddr().String())
}

// TestServerStartRefusesSysListenerConfig pins the Start-time refusals for a Go-assembled config
// that skipped validation: New judges the whole server.sys rule at every port, so a port outside
// 0..65535, a set non-loopback host even at port 0, a non-loopback bind host or a port another
// listener uses refuses Start before any bind with the error config validation gives, and a
// server.port or server.probes.port changed onto the sys port after New is refused too. Every
// side listener's error channel closes. The sys rule runs before the probe checks, so it wins
// when both would refuse.
func TestServerStartRefusesSysListenerConfig(t *testing.T) {
	tests := []struct {
		name      string
		configure func(cfg *config.Config, port int)
		afterNew  func(cfg *config.Config, port int)
		field     string
		message   string // {port} stands for the reserved port
	}{
		{
			name: "unspecified_host", field: "server.sys.host", message: `"0.0.0.0" is not a loopback IP address`,
			configure: func(cfg *config.Config, port int) { cfg.Server.Sys = config.SysConfig{Host: "0.0.0.0", Port: port} },
		},
		{
			name: "host_name", field: "server.sys.host", message: "localhost is not a loopback IP address",
			configure: func(cfg *config.Config, port int) { cfg.Server.Sys = config.SysConfig{Host: "localhost", Port: port} },
		},
		{
			name: "unspecified_host_at_port_zero", field: "server.sys.host", message: `"0.0.0.0" is not a loopback IP address`,
			configure: func(cfg *config.Config, _ int) { cfg.Server.Sys = config.SysConfig{Host: "0.0.0.0"} },
		},
		{
			name: "negative_port", field: "server.sys.port", message: "invalid value: -1",
			configure: func(cfg *config.Config, _ int) { cfg.Server.Sys.Port = -1 },
		},
		{
			name: "port_above_range", field: "server.sys.port", message: "invalid value: 65536",
			configure: func(cfg *config.Config, _ int) { cfg.Server.Sys.Port = 65536 },
		},
		{
			name: "server_port", field: "server.sys.port", message: "{port} is also server.port",
			configure: func(cfg *config.Config, port int) {
				cfg.Server.Port = port
				cfg.Server.Sys.Port = port
			},
		},
		{
			name: "probes_port", field: "server.sys.port", message: "{port} is also server.probes.port",
			configure: func(cfg *config.Config, port int) {
				cfg.Server.Probes = config.ProbesConfig{Host: "127.0.0.1", Port: port}
				cfg.Server.Sys.Port = port
			},
		},
		{
			name: "server_port_moved_onto_it_after_new", field: "server.sys.port", message: "{port} is also server.port",
			configure: func(cfg *config.Config, port int) { cfg.Server.Sys.Port = port },
			afterNew:  func(cfg *config.Config, port int) { cfg.Server.Port = port },
		},
		{
			name: "probes_port_moved_onto_it_after_new", field: "server.sys.port", message: "{port} is also server.probes.port",
			configure: func(cfg *config.Config, port int) { cfg.Server.Sys.Port = port },
			afterNew:  func(cfg *config.Config, port int) { cfg.Server.Probes.Port = port },
		},
		{
			name: "sys_refusal_precedes_probe_collision", field: "server.sys.host", message: `"10.0.0.5" is not a loopback IP address`,
			configure: func(cfg *config.Config, port int) {
				cfg.Server.Port = port
				cfg.Server.Probes.Port = port
				cfg.Server.Sys = config.SysConfig{Host: "10.0.0.5", Port: port + 1}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newProbeTestConfig("")
			port := testutil.ReserveFreePort(t)
			tt.configure(cfg, port)
			srv := New(cfg, &testLogger{})
			if tt.afterNew != nil {
				tt.afterNew(cfg, port)
			}

			err := requireStartRefusedBeforeBind(t, srv, "Start bound and served despite a refused sys listener config")
			var cfgErr *config.ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.field, cfgErr.Field)
			assert.Equal(t, strings.ReplaceAll(tt.message, "{port}", strconv.Itoa(port)), cfgErr.Message)
			assert.Nil(t, srv.SysBoundAddr())
			requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
		})
	}
}

// TestServerNewDerivesSysAddressFromEffectiveHost pins the sys bind address: unset
// server.sys.host takes 127.0.0.1, never server.host, and a set one is bound with its brackets
// trimmed.
func TestServerNewDerivesSysAddressFromEffectiveHost(t *testing.T) {
	cfg := newProbeTestConfig("")
	cfg.Server.Host = "0.0.0.0"
	cfg.Server.Sys.Port = 9191
	assert.Equal(t, "127.0.0.1:9191", New(cfg, &testLogger{}).sys.addr)

	cfg.Server.Sys.Host = "[::1]"
	assert.Equal(t, "[::1]:9191", New(cfg, &testLogger{}).sys.addr)
}

// TestServerSysListenerBindsConfiguredAddress pins that server.sys.port enables the sys listener
// from config alone: it binds 127.0.0.1 at that port, a sys route answers there, and the start
// line names the address.
func TestServerSysListenerBindsConfiguredAddress(t *testing.T) {
	cfg := newProbeTestConfig(probeTestBase)
	cfg.Server.Sys.Port = testutil.ReserveFreePort(t)
	log := &testLogger{}
	srv := New(cfg, log)
	sys := srv.SysRootGroup()
	require.NotNil(t, sys, "server.sys.port enables the sys listener")
	sys.Add(http.MethodGet, "/_sys/ping", func(c HandlerContext) error { return c.String(http.StatusOK, "pong") })

	errCh := startServer(srv)
	waitForServerReady(t, srv)
	want := "127.0.0.1:" + strconv.Itoa(cfg.Server.Sys.Port)
	require.NotNil(t, srv.SysBoundAddr())
	assert.Equal(t, want, srv.SysBoundAddr().String())

	resp, err := doRequest(t.Context(), noKeepAliveClient(), http.MethodGet, listenerURL(srv.SysBoundAddr(), "/_sys/ping"))
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.code)
	assert.Equal(t, "pong", resp.body)

	shutdownAndDrain(t, srv, errCh)
	var started []string
	for _, e := range log.logEntries() {
		if e.msg == sysStartMsg {
			started = append(started, e.values["address"])
		}
	}
	assert.Equal(t, []string{want}, started)
}

// TestServerStartRefusesTheSysAddressNewJudged pins that Start judges the sys address it binds,
// which New built: a config changed between New and Start moves neither the refusal nor the
// bind.
func TestServerStartRefusesTheSysAddressNewJudged(t *testing.T) {
	for name, mutate := range map[string]func(*config.Config){
		"host_fixed_after_new":    func(cfg *config.Config) { cfg.Server.Sys.Host = "127.0.0.1" },
		"listener_disabled_after": func(cfg *config.Config) { cfg.Server.Sys.Port = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := newProbeTestConfig("")
			cfg.Server.Sys = config.SysConfig{Host: "0.0.0.0", Port: testutil.ReserveFreePort(t)}
			srv := New(cfg, &testLogger{})
			mutate(cfg)

			err := requireStartRefusedBeforeBind(t, srv, "Start bound the sys address New refused")
			var cfgErr *config.ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, "server.sys.host", cfgErr.Field)
			assert.Nil(t, srv.SysBoundAddr())
			requireErrorsClosed(t, srv.SysErrors(), "SysErrors")
		})
	}
}

// TestServerStartBindsTheSysAddressNewJudged is the counterpart: a config valid at New binds its
// loopback address even when its host is changed to an unspecified one before Start.
func TestServerStartBindsTheSysAddressNewJudged(t *testing.T) {
	cfg := newProbeTestConfig("")
	cfg.Server.Sys = config.SysConfig{Host: "127.0.0.1", Port: testutil.ReserveFreePort(t)}
	srv := New(cfg, &testLogger{})
	cfg.Server.Sys.Host = "0.0.0.0"

	errCh := startServer(srv)
	waitForServerReady(t, srv)
	require.NotNil(t, srv.SysBoundAddr())
	assert.Equal(t, "127.0.0.1:"+strconv.Itoa(cfg.Server.Sys.Port), srv.SysBoundAddr().String())
	shutdownAndDrain(t, srv, errCh)
}

// TestServerSysEngineIgnoresForwardingHeaders pins that the sys engine reads the client address
// and the scheme from the connection, never from X-Forwarded-For or X-Forwarded-Proto: every sys
// peer is loopback, which the application engine's extractors trust. The access log records the
// socket peer, and a plain-HTTP answer carries no Strict-Transport-Security.
func TestServerSysEngineIgnoresForwardingHeaders(t *testing.T) {
	log := &testLogger{}
	srv := newServer(newProbeTestConfig(""), log, withEphemeralSysListener())
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_sys/missing", http.NoBody)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.9")
	req.Header.Set(echo.HeaderXForwardedProto, "https")
	rec := httptest.NewRecorder()

	srv.sys.echo.ServeHTTP(rec, req)

	assert.Equal(t, []string{"127.0.0.1"}, actionLogValues(log, "client.address"))
	assert.Empty(t, rec.Header().Get(echo.HeaderStrictTransportSecurity))
}
