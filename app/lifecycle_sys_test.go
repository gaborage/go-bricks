package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/server"
)

const (
	sysSeamPort       = 9191
	sysUnsupportedFmt = "server.sys.port is set (%d) but the configured server does not support the sys listener"
	sysNotEnabledFmt  = "server.sys.port is set (%d) but the configured server has no sys listener enabled"
	sysDebugInfoPath  = "/_sys/info"
	sysRunBasePath    = "/api"
	loopbackIPv6Addr  = "::1"
)

func sysTestConfig(sysPort int) *config.Config {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	cfg.Server.Sys.Port = sysPort
	return cfg
}

// TestRequireSysSeam pins that server.sys.port is never silently ignored: with the port set, a
// server without the sys seam, or with the seam but a nil sys registrar, fails startup naming
// the key, and with it unset (or no config at all) neither is required.
func TestRequireSysSeam(t *testing.T) {
	withRegistrars := func(root, module bool) ServerRunner {
		f := newSeamFake()
		if root {
			f.sysRoot = newRecordingRegistrar()
		}
		if module {
			f.sysModule = newRecordingRegistrar()
		}
		return f.as(sysOnly)
	}
	tests := []struct {
		name    string
		cfg     *config.Config
		srv     ServerRunner
		wantErr string // a format taking the port
	}{
		{name: "nil_config_needs_no_seam", cfg: nil, srv: newMockServer()},
		{name: "unset_port_needs_no_seam", cfg: sysTestConfig(0), srv: newMockServer()},
		{name: "unset_port_ignores_nil_registrars", cfg: sysTestConfig(0), srv: withRegistrars(false, false)},
		{name: "set_port_without_seam_fails", cfg: sysTestConfig(sysSeamPort), srv: newMockServer(), wantErr: sysUnsupportedFmt},
		{name: "set_port_with_nil_registrars_fails", cfg: sysTestConfig(sysSeamPort), srv: withRegistrars(false, false), wantErr: sysNotEnabledFmt},
		{name: "set_port_with_nil_root_registrar_fails", cfg: sysTestConfig(sysSeamPort), srv: withRegistrars(false, true), wantErr: sysNotEnabledFmt},
		{name: "set_port_with_nil_module_registrar_fails", cfg: sysTestConfig(sysSeamPort), srv: withRegistrars(true, false), wantErr: sysNotEnabledFmt},
		{
			// A real server built from a config without the key has the seam but no listener.
			name: "set_port_with_real_server_built_without_it_fails", cfg: sysTestConfig(sysSeamPort),
			srv: server.New(sysTestConfig(0), &recLogger{}), wantErr: sysNotEnabledFmt,
		},
		{name: "set_port_with_registrars_passes", cfg: sysTestConfig(sysSeamPort), srv: withRegistrars(true, true)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{cfg: tc.cfg, server: tc.srv}
			err := a.requireSysSeam()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, fmt.Sprintf(tc.wantErr, sysSeamPort))
		})
	}
}

// TestPrepareRuntimeFailsClosedWithoutSysSeam pins where the seam check runs: an injected server
// without the seam aborts startup before any kind starts.
func TestPrepareRuntimeFailsClosedWithoutSysSeam(t *testing.T) {
	a := newLifecycleCheckAppWithLogger(t, sysTestConfig(sysSeamPort), &recLogger{})

	require.EqualError(t, a.prepareRuntime(context.Background()), fmt.Sprintf(sysUnsupportedFmt, sysSeamPort))
	assert.False(t, a.judge.started, "no kind may start once the sys seam check failed")
}

// enableSysDebug sets server.sys.port and a base path on cfg, and enables the debug info
// endpoint behind the loopback pair the koanf default gives debug.allowedips.
func enableSysDebug(cfg *config.Config, sysPort int) {
	cfg.Server.Path.Base = sysRunBasePath
	cfg.Server.Sys.Port = sysPort
	cfg.Server.LogRoutes = new(true)
	cfg.Debug = config.DebugConfig{
		Enabled:    true,
		PathPrefix: "/_sys",
		AllowedIPs: []string{localhostIPV4, loopbackIPv6Addr},
		Endpoints:  config.DebugEndpointsConfig{Info: true},
	}
}

// sysRunConfig is a real-listener config with enableSysDebug applied on a reserved sys port.
func sysRunConfig(t *testing.T) *config.Config {
	cfg := probeRunConfig(0)
	enableSysDebug(cfg, testutil.ReserveFreePort(t))
	return cfg
}

// requireNotFoundEnvelope pins the application listener's answer at a reserved sys path: the
// error handler's 404 envelope, with no Allow header.
func requireNotFoundEnvelope(t *testing.T, got httpAnswer, method string) {
	t.Helper()
	assert.Equal(t, http.StatusNotFound, got.code, method)
	assert.Empty(t, got.header.Get("Allow"), method)
	var env server.APIResponse
	require.NoError(t, json.Unmarshal([]byte(got.body), &env), method)
	require.NotNil(t, env.Error, method)
	assert.Equal(t, "NOT_FOUND", env.Error.Code, method)
	assert.Equal(t, "Not Found", env.Error.Message, method)
	assert.ElementsMatch(t, []string{"timestamp", "traceId"}, slices.Collect(maps.Keys(env.Meta)), method)
}

// TestPrepareRuntimeHandsDebugDescriptorsToTheSysListener pins the App-built server: through
// NewWithConfig, with server.sys.port set, PostRegisterRoutes sees the debug descriptor on
// ListenerSys at its unprefixed path. No listener binds.
func TestPrepareRuntimeHandsDebugDescriptorsToTheSysListener(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	cfg := minimalAppConfig("")
	enableSysDebug(cfg, sysSeamPort)
	var got []server.RouteDescriptor
	a := newConfiguredApp(t, cfg, &Options{PostRegisterRoutes: func(routes []server.RouteDescriptor) error {
		got = routes
		return nil
	}})

	require.NoError(t, a.prepareRuntime(context.Background()))

	seen := seenRoutes(got)
	assert.Contains(t, seen, routeSeen{path: sysDebugInfoPath, listener: server.ListenerSys})
	assert.NotContains(t, seen, routeSeen{path: sysRunBasePath + sysDebugInfoPath})
}

// TestRunServesDebugOnRealSysListener runs the sys listener end to end through Run with the real
// server: with server.sys.port set and a base path, the debug endpoints answer on the sys port
// at their unprefixed paths, while the application port answers 404 there for every method,
// with no Allow header, and the route log prints listener=sys. A shutdown signal ends Run
// cleanly with SysErrors closed.
func TestRunServesDebugOnRealSysListener(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	cfg := sysRunConfig(t)
	srv := server.New(cfg, &recLogger{})
	a, sig := newProbeRunApp(t, cfg, srv)

	done := runInBackground(a)
	awaitReadyCommit(t, srv)
	require.NotNil(t, srv.SysBoundAddr())
	assert.Equal(t, "127.0.0.1:"+strconv.Itoa(cfg.Server.Sys.Port), srv.SysBoundAddr().String())

	client := probeRunClient()
	sys := sendOverHTTP(t, client, http.MethodGet, "http://"+srv.SysBoundAddr().String()+sysDebugInfoPath)
	assert.Equal(t, http.StatusOK, sys.code)
	assert.Contains(t, sys.body, `"path_prefix":"/_sys"`)
	appBase := "http://" + srv.BoundAddr().String()
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		requireNotFoundEnvelope(t, sendOverHTTP(t, client, method, appBase+sysDebugInfoPath), method)
	}
	assert.Equal(t, http.StatusNotFound, sendOverHTTP(t, client, http.MethodGet, appBase+sysRunBasePath+sysDebugInfoPath).code,
		"the debug endpoints never take the base path")

	rec, ok := a.logger.(*recLogger)
	require.True(t, ok)
	assert.Contains(t, routeLines(rec), [3]string{frameworkRouteAttribution, sysDebugInfoPath, server.ListenerSys})

	sig.requestShutdown(t)
	require.NoError(t, awaitRun(t, done))
	_, open := <-srv.SysErrors()
	assert.False(t, open, "SysErrors must be closed once Run returns")
}

// TestRunRefusesRealServerBuiltWithoutSysPort pins the injected-server case end to end: an
// Options.Server built from a config without server.sys.port, under an App config that sets
// it, fails Run before the server starts instead of serving /_sys on the application listener.
func TestRunRefusesRealServerBuiltWithoutSysPort(t *testing.T) {
	cfg := sysRunConfig(t)
	serverCfg := *cfg
	serverCfg.Server.Sys = config.SysConfig{}
	srv := server.New(&serverCfg, &recLogger{})
	a, _ := newProbeRunApp(t, cfg, srv)

	err := awaitRun(t, runInBackground(a))

	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf(sysNotEnabledFmt, cfg.Server.Sys.Port))
	assert.Nil(t, srv.BoundAddr(), "the server never started")
}
