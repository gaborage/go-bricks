package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/sysroute"
	"github.com/gaborage/go-bricks/server"
)

const (
	sysModuleName      = "scheduler"
	sysModuleRoutePath = "/jobs"
	appModuleRoutePath = "/orders"
	debugHealthPath    = "/_sys/health-debug"
	callRoutes         = "RegisterRoutes"
	callSystemRoutes   = "RegisterSystemRoutes"

	stoppedUnexpectedlyMsg = "Server stopped unexpectedly"
)

// seamFake is a mockServer whose application registrars record what they receive and whose
// side listeners' error channels and sys registrars the test owns. Which seams it exposes is
// chosen by as. The sys registrars are interface-typed, so a disabled listener's is an untyped
// nil, never a nil pointer behind a non-nil interface.
type seamFake struct {
	*mockServer
	root, module          *recordingRegistrar
	probeErrs, sysErrs    chan error
	sysRoot, sysModule    server.RouteRegistrar
	closeProbes, closeSys func()
}

func newSeamFake() *seamFake {
	f := &seamFake{
		mockServer: newMockServer(),
		root:       newRecordingRegistrar(),
		module:     newRecordingRegistrar(),
		probeErrs:  make(chan error, 1),
		sysErrs:    make(chan error, 1),
	}
	f.closeProbes = sync.OnceFunc(func() { close(f.probeErrs) })
	f.closeSys = sync.OnceFunc(func() { close(f.sysErrs) })
	return f
}

func (f *seamFake) RootGroup() server.RouteRegistrar   { return f.root }
func (f *seamFake) ModuleGroup() server.RouteRegistrar { return f.module }

// stopProbes ends the probe listener as its Serve goroutine does: err when non-nil, then close.
func (f *seamFake) stopProbes(err error) { stopListener(f.probeErrs, f.closeProbes, err) }

// stopSys ends the sys listener as its Serve goroutine does: err when non-nil, then close.
func (f *seamFake) stopSys(err error) { stopListener(f.sysErrs, f.closeSys, err) }

func stopListener(errs chan<- error, closeErrs func(), err error) {
	if err != nil {
		errs <- err
	}
	closeErrs()
}

// seamShape is which side-listener seams a seamFake exposes.
type seamShape struct{ probe, sys bool }

var (
	probeOnly = seamShape{probe: true}
	sysOnly   = seamShape{sys: true}
	bothSeams = seamShape{probe: true, sys: true}
	noSeams   = seamShape{}
)

// stop ends every listener s exposes, each with its error; nil is a clean stop.
func (f *seamFake) stop(s seamShape, probeErr, sysErr error) {
	if s.probe {
		f.stopProbes(probeErr)
	}
	if s.sys {
		f.stopSys(sysErr)
	}
}

type probeSeam struct{ f *seamFake }

func (s probeSeam) ProbeErrors() <-chan error { return s.f.probeErrs }
func (s probeSeam) ProbeBoundAddr() net.Addr  { return nil }

type sysSeam struct{ f *seamFake }

func (s sysSeam) SysErrors() <-chan error               { return s.f.sysErrs }
func (s sysSeam) SysRootGroup() server.RouteRegistrar   { return s.f.sysRoot }
func (s sysSeam) SysModuleGroup() server.RouteRegistrar { return s.f.sysModule }

type probeSeamServer struct {
	*seamFake
	probeSeam
}

type sysSeamServer struct {
	*seamFake
	sysSeam
}

type sideSeamServer struct {
	*seamFake
	probeSeam
	sysSeam
}

func newProbeSeamServer() *probeSeamServer {
	f := newSeamFake()
	return &probeSeamServer{seamFake: f, probeSeam: probeSeam{f}}
}

// as returns f exposing the seams s names.
func (f *seamFake) as(s seamShape) ServerRunner {
	switch s {
	case bothSeams:
		return &sideSeamServer{seamFake: f, probeSeam: probeSeam{f}, sysSeam: sysSeam{f}}
	case probeOnly:
		return &probeSeamServer{seamFake: f, probeSeam: probeSeam{f}}
	case sysOnly:
		return &sysSeamServer{seamFake: f, sysSeam: sysSeam{f}}
	default:
		return f
	}
}

// TestRunOutcomeWhenSideListenersStop pins the fan-in across the side listeners: any serve
// failure ends Run, which shuts the server down once and reports every failure joined; clean
// stops send nothing, so Run serves until a shutdown signal and then returns cleanly.
func TestRunOutcomeWhenSideListenersStop(t *testing.T) {
	probeErr := errors.New("probe listener serve failed")
	sysErr := errors.New("sys listener serve failed")
	tests := []struct {
		name             string
		shape            seamShape
		probeErr, sysErr error
	}{
		{name: "probe_listener_fails", shape: probeOnly, probeErr: probeErr},
		{name: "sys_listener_fails", shape: sysOnly, sysErr: sysErr},
		{name: "probe_fails_beside_clean_sys", shape: bothSeams, probeErr: probeErr},
		{name: "sys_fails_beside_clean_probe", shape: bothSeams, sysErr: sysErr},
		{name: "both_side_listeners_fail", shape: bothSeams, probeErr: probeErr, sysErr: sysErr},
		{name: "probe_listener_stops_cleanly", shape: probeOnly},
		{name: "sys_listener_stops_cleanly", shape: sysOnly},
		{name: "both_side_listeners_stop_cleanly", shape: bothSeams},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSeamFake()
			a, sig := newProbeRunApp(t, probeTestConfig(0), f.as(tc.shape))
			want := slices.DeleteFunc([]error{tc.probeErr, tc.sysErr}, func(err error) bool { return err == nil })

			done := runInBackground(a)
			f.stop(tc.shape, tc.probeErr, tc.sysErr)
			if len(want) == 0 {
				select {
				case err := <-done:
					t.Fatalf("Run returned %v after the side listeners stopped cleanly", err)
				case <-time.After(100 * time.Millisecond):
				}
				sig.requestShutdown(t)
			}

			err := awaitRun(t, done)
			for _, w := range want {
				require.ErrorIs(t, err, w)
			}
			if len(want) == 0 {
				require.NoError(t, err)
			}
			assert.Equal(t, 1, f.shutdownCount())
			assert.Equal(t, len(want) == 0, loggedMsg(t, a, drainedCleanMsg), "only a clean run logs a clean completion")
			assert.Equal(t, len(want) > 0, loggedMsg(t, a, stoppedUnexpectedlyMsg), "only a failure is logged as one")
		})
	}
}

// TestServeClosesErrorChannelOnlyAfterEverySender pins the WaitGroup gate: whichever sender
// finishes, its value arrives and the channel stays open for the rest, closing exactly once
// after the last — never a send on a closed channel.
func TestServeClosesErrorChannelOnlyAfterEverySender(t *testing.T) {
	probeErr := errors.New("probe listener serve failed")
	sysErr := errors.New("sys listener serve failed")
	tests := []struct {
		name  string
		shape seamShape
		steps func(*seamFake) []func()
		want  []error
	}{
		{
			name: "probe_listener_finishes_first", shape: probeOnly, want: []error{probeErr, nil},
			steps: func(f *seamFake) []func() { return []func(){func() { f.stopProbes(probeErr) }, f.releaseStart} },
		},
		{
			name: "start_finishes_first", shape: probeOnly, want: []error{nil, probeErr},
			steps: func(f *seamFake) []func() { return []func(){f.releaseStart, func() { f.stopProbes(probeErr) }} },
		},
		{
			name: "sys_listener_finishes_after_start", shape: sysOnly, want: []error{nil, sysErr},
			steps: func(f *seamFake) []func() { return []func(){f.releaseStart, func() { f.stopSys(sysErr) }} },
		},
		{
			name: "sys_listener_finishes_last", shape: bothSeams, want: []error{probeErr, nil, sysErr},
			steps: func(f *seamFake) []func() {
				return []func(){func() { f.stopProbes(probeErr) }, f.releaseStart, func() { f.stopSys(sysErr) }}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSeamFake()
			f.startErr = nil
			a := &App{server: f.as(tc.shape), logger: &recLogger{}}

			errCh := a.serve()
			got := make([]error, 0, len(tc.want))
			for i, step := range tc.steps(f) {
				if i > 0 {
					select {
					case err, open := <-errCh:
						t.Fatalf("channel yielded (%v, open=%t) before the next sender finished", err, open)
					case <-time.After(50 * time.Millisecond):
					}
				}
				step()
				got = append(got, receiveOpen(t, errCh))
			}

			assert.Equal(t, tc.want, got)
			requireClosed(t, errCh)
		})
	}
}

// TestServeBuffersEverySenderWithoutAReader pins one buffer slot per sender: Start and every
// forwarder finish with nobody reading, as on Run's shutdown-timeout exit, so none leaks.
func TestServeBuffersEverySenderWithoutAReader(t *testing.T) {
	probeErr := errors.New("probe listener serve failed")
	sysErr := errors.New("sys listener serve failed")
	tests := []struct {
		name  string
		shape seamShape
		want  []error
	}{
		{name: "probe_seam_only", shape: probeOnly, want: []error{probeErr, nil}},
		{name: "sys_seam_only", shape: sysOnly, want: []error{sysErr, nil}},
		{name: "both_seams", shape: bothSeams, want: []error{probeErr, sysErr, nil}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSeamFake()
			f.startErr = nil
			a := &App{server: f.as(tc.shape), logger: &recLogger{}}

			errCh := a.serve()
			f.stop(tc.shape, probeErr, sysErr)
			f.releaseStart()

			require.Eventually(t, func() bool { return len(errCh) == len(tc.want) }, probeRunDeadline, time.Millisecond,
				"every sender must complete with nobody reading")
			got := make([]error, 0, len(tc.want))
			for range tc.want {
				got = append(got, <-errCh)
			}
			assert.ElementsMatch(t, tc.want, got)
			requireClosed(t, errCh)
		})
	}
}

// TestServeSkipsForwarderForAbsentOrNilListenerErrors pins that only Start sends when the
// server has no side seam or a seam returns a nil error channel: ranging over nil would block
// forever and hold the channel open.
func TestServeSkipsForwarderForAbsentOrNilListenerErrors(t *testing.T) {
	tests := []struct {
		name  string
		shape seamShape
		prep  func(*seamFake)
	}{
		{name: "no_side_seams", shape: noSeams, prep: func(*seamFake) {}},
		{name: "nil_probe_errors", shape: probeOnly, prep: func(f *seamFake) { f.probeErrs = nil }},
		{name: "nil_sys_errors", shape: sysOnly, prep: func(f *seamFake) { f.sysErrs = nil }},
		{name: "nil_sys_errors_beside_a_probe_seam", shape: bothSeams, prep: func(f *seamFake) {
			f.sysErrs = nil
			f.closeProbes()
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSeamFake()
			tc.prep(f)
			f.releaseStart()
			a := &App{server: f.as(tc.shape), logger: &recLogger{}}

			errCh := a.serve()

			require.ErrorIs(t, receiveOpen(t, errCh), http.ErrServerClosed)
			requireClosed(t, errCh)
		})
	}
}

// TestRegisterDebugHandlersChoosesTheListenerRegistrar pins where the debug group lands: on
// the sys root registrar when the server has the sys listener enabled, else on RootGroup, with
// the same prefix, allowlist middleware and routes either way.
func TestRegisterDebugHandlersChoosesTheListenerRegistrar(t *testing.T) {
	tests := []struct {
		name    string
		shape   seamShape
		enabled bool
	}{
		{name: "sys_listener_enabled", shape: sysOnly, enabled: true},
		{name: "sys_listener_disabled", shape: sysOnly},
		{name: "server_without_sys_seam", shape: noSeams},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSeamFake()
			sysRoot := newRecordingRegistrar()
			if tc.enabled {
				f.sysRoot = sysRoot
			}
			a := &App{cfg: debugCheckConfig([]string{localhostIPV4}, ""), server: f.as(tc.shape), logger: &recLogger{}}

			require.NoError(t, a.registerDebugHandlers())

			got, idle := f.root, sysRoot
			if tc.enabled {
				got, idle = sysRoot, f.root
			}
			require.Len(t, got.children, 1, "one debug group")
			group := got.children[0]
			assert.Equal(t, "/_sys", group.prefix)
			assert.Len(t, group.middleware, 1, "the allowlist guards the group")
			require.Len(t, group.routes, 1)
			assert.Equal(t, "/health-debug", group.routes[0].path)
			assert.Empty(t, idle.children, "the other registrar receives nothing")
			assert.Empty(t, idle.routes)
		})
	}
}

// stampingRegistrar stands in for a framework registrar: every route it, or a group below it,
// adds is recorded in DefaultRouteRegistry with its listener, as the server's registrars stamp
// RouteDescriptor.Listener.
type stampingRegistrar struct {
	prefix, listener string
}

func (r *stampingRegistrar) Add(method, path string, _ server.Handler, _ ...server.MiddlewareFunc) {
	full := r.prefix + path
	server.DefaultRouteRegistry.Register(&server.RouteDescriptor{
		Method: method, Path: full, HandlerID: method + ":" + full, Listener: r.listener,
	})
}

func (r *stampingRegistrar) Group(prefix string, _ ...server.MiddlewareFunc) server.RouteRegistrar {
	return &stampingRegistrar{prefix: r.prefix + prefix, listener: r.listener}
}

func (r *stampingRegistrar) Use(...server.MiddlewareFunc) {}

func (r *stampingRegistrar) FullPath(path string) string { return r.prefix + path }

// routeCall is one route-registration call a fake module received, and on which registrar.
type routeCall struct {
	method    string
	registrar server.RouteRegistrar
}

func emptyOK(c server.HandlerContext) error { return c.String(http.StatusOK, "") }

// systemRouteModule implements only systemRouteRegisterer and adds one route per call.
type systemRouteModule struct {
	name     string
	calls    []routeCall
	unminted int // system-route calls that carried a token sysroute.Mint did not make
}

func (m *systemRouteModule) Name() string             { return m.name }
func (m *systemRouteModule) Init(_ *ModuleDeps) error { return nil }
func (m *systemRouteModule) Shutdown() error          { return nil }
func (m *systemRouteModule) RegisterSystemRoutes(tok sysroute.Token, _ *server.HandlerRegistry, r server.RouteRegistrar) {
	if !tok.Minted() {
		m.unminted++
	}
	m.calls = append(m.calls, routeCall{method: callSystemRoutes, registrar: r})
	r.Add(http.MethodGet, sysModuleRoutePath, emptyOK)
}

// dualRouteModule implements both route interfaces.
type dualRouteModule struct{ systemRouteModule }

func (m *dualRouteModule) RegisterRoutes(_ *server.HandlerRegistry, r server.RouteRegistrar) {
	m.calls = append(m.calls, routeCall{method: callRoutes, registrar: r})
	r.Add(http.MethodGet, appModuleRoutePath, emptyOK)
}

// routeSeen is the part of a RouteDescriptor the sys listener tests compare.
type routeSeen struct{ path, listener, module string }

// seenRoutes flattens descriptors to routeSeen values, in order.
func seenRoutes(routes []server.RouteDescriptor) []routeSeen {
	out := make([]routeSeen, 0, len(routes))
	for i := range routes {
		out = append(out, routeSeen{path: routes[i].Path, listener: routes[i].Listener, module: routes[i].ModuleName})
	}
	return out
}

// routeLines flattens the route log to module/path/listener triples.
func routeLines(rec *recLogger) [][3]string {
	lines := rec.routeRegisteredLines()
	out := make([][3]string, 0, len(lines))
	for _, e := range lines {
		out = append(out, [3]string{e.str["module"], e.str["path"], e.str["listener"]})
	}
	return out
}

// TestRegisterRoutesHandsSystemRoutesTheirRegistrar pins the registrar each call receives: a
// module implementing both interfaces gets RegisterRoutes then RegisterSystemRoutes, under one
// span, with the system routes on the sys registrar when one is given and on the module
// registrar otherwise, including through the exported RegisterRoutes.
func TestRegisterRoutesHandsSystemRoutesTheirRegistrar(t *testing.T) {
	appReg := &stampingRegistrar{}
	sysReg := &stampingRegistrar{listener: server.ListenerSys}
	tests := []struct {
		name          string
		register      func(*ModuleRegistry)
		wantSys       server.RouteRegistrar
		wantSysListen string
	}{
		{
			name:     "sys_listener_enabled",
			register: func(r *ModuleRegistry) { require.NoError(t, r.registerRoutes(appReg, sysReg, nil)) },
			wantSys:  sysReg, wantSysListen: server.ListenerSys,
		},
		{
			name:     "sys_listener_disabled",
			register: func(r *ModuleRegistry) { require.NoError(t, r.registerRoutes(appReg, nil, nil)) },
			wantSys:  appReg, wantSysListen: applicationListenerLabel,
		},
		{
			name:     "exported_register_routes",
			register: func(r *ModuleRegistry) { r.RegisterRoutes(appReg) },
			wantSys:  appReg, wantSysListen: applicationListenerLabel,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &dualRouteModule{systemRouteModule{name: sysModuleName}}
			reg, rec := newRouteLogRegistry(t, "development", nil, m)

			tc.register(reg)

			assert.Equal(t, []routeCall{
				{method: callRoutes, registrar: appReg},
				{method: callSystemRoutes, registrar: tc.wantSys},
			}, m.calls)
			assert.Zero(t, m.unminted, "the registry mints the token the seam carries")
			assert.Equal(t, []routeSpan{{module: sysModuleName, start: 0}, {start: 2}}, reg.routeSpans,
				"both calls fall in the module's one span")
			assert.Equal(t, [][3]string{
				{sysModuleName, appModuleRoutePath, applicationListenerLabel},
				{sysModuleName, sysModuleRoutePath, tc.wantSysListen},
			}, routeLines(rec))
		})
	}
}

// TestRegisterRoutesAttributesSystemOnlyModule pins that a module implementing only
// systemRouteRegisterer still gets its span and its "Registering module routes" line.
func TestRegisterRoutesAttributesSystemOnlyModule(t *testing.T) {
	sys := &systemRouteModule{name: sysModuleName}
	reg, rec := newRouteLogRegistry(t, "development", nil,
		&fakeRouteModule{name: "users", routes: []server.RouteDescriptor{{Method: http.MethodGet, Path: "/v1/users"}}},
		sys)
	sysReg := &stampingRegistrar{listener: server.ListenerSys}

	require.NoError(t, reg.registerRoutes(&stampingRegistrar{}, sysReg, nil))

	assert.Equal(t, []routeCall{{method: callSystemRoutes, registrar: sysReg}}, sys.calls)
	lines := rec.linesWith("Registering module routes")
	registering := make([]string, 0, len(lines))
	for _, e := range lines {
		registering = append(registering, e.str["module"])
	}
	assert.Equal(t, []string{"users", sysModuleName}, registering)
	assert.Equal(t, [][3]string{
		{"users", "/v1/users", applicationListenerLabel},
		{sysModuleName, sysModuleRoutePath, server.ListenerSys},
	}, routeLines(rec))
}

// untokenedSystemRouteModule has the two-parameter RegisterSystemRoutes a consumer module can
// declare, beside RegisterRoutes; both add the same route, so a call to the first would refuse
// the second as a duplicate.
type untokenedSystemRouteModule struct{ systemRouteModule }

func (m *untokenedSystemRouteModule) RegisterRoutes(_ *server.HandlerRegistry, r server.RouteRegistrar) {
	m.calls = append(m.calls, routeCall{method: callRoutes, registrar: r})
	r.Add(http.MethodGet, appModuleRoutePath, emptyOK)
}

// RegisterSystemRoutes shadows the promoted token-taking method with the untokened shape.
func (m *untokenedSystemRouteModule) RegisterSystemRoutes(_ *server.HandlerRegistry, r server.RouteRegistrar) {
	m.calls = append(m.calls, routeCall{method: callSystemRoutes, registrar: r})
	r.Add(http.MethodGet, appModuleRoutePath, emptyOK)
}

// TestRegisterRoutesIgnoresUntokenedSystemRoutes pins that the system-route seam is closed to
// modules outside this module: a RegisterSystemRoutes without the sysroute.Token is an ordinary
// method, never called, so its module gets RegisterRoutes once and nothing on the sys registrar.
func TestRegisterRoutesIgnoresUntokenedSystemRoutes(t *testing.T) {
	m := &untokenedSystemRouteModule{systemRouteModule{name: "orders"}}
	reg, rec := newRouteLogRegistry(t, "development", nil, m)
	appReg := &stampingRegistrar{}

	require.NoError(t, reg.registerRoutes(appReg, &stampingRegistrar{listener: server.ListenerSys}, nil))

	assert.Equal(t, []routeCall{{method: callRoutes, registrar: appReg}}, m.calls)
	assert.Equal(t, [][3]string{{"orders", appModuleRoutePath, applicationListenerLabel}}, routeLines(rec))
}

// TestExportedRegisterRoutesRefusesSystemRoutesWithSysPort pins that ModuleRegistry.RegisterRoutes,
// which has no sys registrar, panics before registering anything when server.sys.port is set and
// a module has system routes, and registers as before otherwise.
func TestExportedRegisterRoutesRefusesSystemRoutesWithSysPort(t *testing.T) {
	tests := []struct {
		name      string
		sysPort   int
		module    Module
		wantPanic bool
	}{
		{name: "sys_port_with_system_routes_panics", sysPort: 9191, module: &systemRouteModule{name: sysModuleName}, wantPanic: true},
		{name: "sys_port_without_system_routes_registers", sysPort: 9191, module: &routeTableModule{name: "orders"}},
		{name: "unset_port_with_system_routes_registers", module: &systemRouteModule{name: sysModuleName}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg, _ := newRouteLogRegistry(t, "development", nil)
			reg.deps.Config.Server.Sys.Port = tc.sysPort
			require.NoError(t, reg.Register(tc.module))

			register := func() { reg.RegisterRoutes(&stampingRegistrar{}) }

			if !tc.wantPanic {
				require.NotPanics(t, register)
				assert.NotZero(t, server.DefaultRouteRegistry.Count())
				return
			}
			require.PanicsWithValue(t, "app: ModuleRegistry.RegisterRoutes cannot place system routes while "+
				"server.sys.port is set (9191); register through App", register)
			assert.Zero(t, server.DefaultRouteRegistry.Count(), "nothing registers before the refusal")
		})
	}
}

// TestPrepareRuntimeHandsSysDescriptorsToHookAndRouteLog pins that, with the sys listener
// enabled, the debug routes and a module's system routes reach PostRegisterRoutes with
// Listener sys and print listener=sys in the route log. The sys registrars are stamping fakes;
// TestRunServesDebugOnRealSysListener drives the real server.
func TestPrepareRuntimeHandsSysDescriptorsToHookAndRouteLog(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	cfg := debugCheckConfig([]string{localhostIPV4}, "")
	cfg.Server.LogRoutes = new(true)
	rec := &recLogger{}
	a := newLifecycleCheckAppWithLogger(t, cfg, rec)
	f := newSeamFake()
	f.sysRoot = &stampingRegistrar{listener: server.ListenerSys}
	f.sysModule = &stampingRegistrar{listener: server.ListenerSys}
	a.server = f.as(sysOnly)
	var got []server.RouteDescriptor
	a.postRegisterRoutes = func(routes []server.RouteDescriptor) error {
		got = routes
		return nil
	}
	require.NoError(t, a.registry.Register(&systemRouteModule{name: sysModuleName}))

	require.NoError(t, a.prepareRuntime(context.Background()))

	assert.Equal(t, []routeSeen{
		{path: debugHealthPath, listener: server.ListenerSys},
		{path: sysModuleRoutePath, listener: server.ListenerSys, module: sysModuleName},
	}, seenRoutes(got))
	assert.Equal(t, [][3]string{
		{frameworkRouteAttribution, debugHealthPath, server.ListenerSys},
		{sysModuleName, sysModuleRoutePath, server.ListenerSys},
	}, routeLines(rec))
	assert.Empty(t, f.root.children, "the application root registrar receives no debug group")
	assert.Empty(t, f.module.routes, "the module registrar receives no system route")
}
