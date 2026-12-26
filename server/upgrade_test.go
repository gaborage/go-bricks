package server

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/upgrade"
)

// fakeHub is a hub whose Drain the test controls.
type fakeHub struct {
	env   upgrade.Env
	drain func(context.Context) error
}

func (l *fakeHub) Drain(ctx context.Context) error {
	if l.drain == nil {
		return nil
	}
	return l.drain(ctx)
}

func ownedOpen() { /* names the route's owner */ }

func addFakeUpgrade(srv *Server, path string, hub *fakeHub) upgrade.Drainer {
	AddUpgrade(upgrade.Mint(), NewHandlerRegistry(srv.cfg), srv.ModuleGroup(), path, ownedOpen,
		func(env upgrade.Env) *fakeHub { hub.env = env; return hub },
		func(*fakeHub, HandlerContext) IAPIError { return NewConflictError("hub") })
	return srv.admission.hub
}

func TestAddUpgradeSharesOneHubAcrossRoutes(t *testing.T) {
	srv := newTestServer("/api", "", "")
	first := &fakeHub{}
	assert.Same(t, first, addFakeUpgrade(srv, "/upgrade-a", first))
	assert.Same(t, first, addFakeUpgrade(srv, "/upgrade-b", &fakeHub{}))
	assert.Same(t, srv.cfg, first.env.Config)

	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/upgrade-b", http.NoBody))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), `"message":"hub"`)
}

// TestAddUpgradeAttributesRouteToOwner pins that admission judges the module's function, not the
// framework closure serving the route: a framework package could claim a framework route root.
func TestAddUpgradeAttributesRouteToOwner(t *testing.T) {
	srv := newTestServer("", "", "")
	addFakeUpgrade(srv, "/upgrade-owner", &fakeHub{})
	routes := DefaultRouteRegistry.ByPath("/upgrade-owner")
	require.NotEmpty(t, routes)
	assert.Equal(t, "ownedOpen", routes[0].HandlerName)
	assert.Equal(t, serverPackagePath, routes[0].Package)
}

func TestAddUpgradeRefusesCallersOutsideTheFramework(t *testing.T) {
	srv := newTestServer("", "", "")
	add := func(tok upgrade.Token, r RouteRegistrar) func() {
		return func() {
			AddUpgrade(tok, NewHandlerRegistry(srv.cfg), r, "/x", ownedOpen,
				func(upgrade.Env) *fakeHub { return &fakeHub{} }, func(*fakeHub, HandlerContext) IAPIError { return nil })
		}
	}
	assert.Panics(t, add(upgrade.Token{}, srv.ModuleGroup()))
	wrapped := struct{ RouteRegistrar }{srv.ModuleGroup()}
	assert.Panics(t, add(upgrade.Mint(), wrapped))
}

// otherHub is a hub of a second type.
type otherHub struct{ fakeHub }

func TestAddUpgradeRefusesASecondKindOfHub(t *testing.T) {
	srv := newTestServer("", "", "")
	first := &fakeHub{}
	addFakeUpgrade(srv, "/upgrade-first", first)
	assert.Panics(t, func() {
		AddUpgrade(upgrade.Mint(), NewHandlerRegistry(srv.cfg), srv.ModuleGroup(), "/upgrade-second", ownedOpen,
			func(upgrade.Env) *otherHub { return &otherHub{} }, func(*otherHub, HandlerContext) IAPIError { return nil })
	})
	assert.Same(t, first, srv.admission.hub, "the first hub is still the one Shutdown drains")
}

func TestShutdownWaitsForTheHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newTestServer("", "", "")
		addFakeUpgrade(srv, "/upgrade-drain", &fakeHub{drain: func(context.Context) error {
			time.Sleep(3 * time.Second)
			return nil
		}})
		start := time.Now()
		require.NoError(t, srv.Shutdown(t.Context()))
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

func TestShutdownReportsAHubThatDidNotDrain(t *testing.T) {
	srv := newTestServer("", "", "")
	errStuck := errors.New("stuck")
	addFakeUpgrade(srv, "/upgrade-stuck", &fakeHub{drain: func(context.Context) error { return errStuck }})
	assert.ErrorIs(t, srv.Shutdown(t.Context()), errStuck)
}

// TestGzipLeavesAnUpgradeAlone pins that the 101 reaches a client that also accepts gzip: the
// gzip writer holds an early status back until the body starts, and an upgrade has none.
func TestGzipLeavesAnUpgradeAlone(t *testing.T) {
	srv := newTestServer("", "", "")
	srv.ModuleGroup().Add(http.MethodGet, "/upgrade-gzip", func(ctx HandlerContext) error {
		w := ctx.ResponseWriter()
		w.WriteHeader(http.StatusSwitchingProtocols)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return err
		}
		return conn.Close()
	})
	ts := httptest.NewServer(srv.echo)
	defer ts.Close()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", ts.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Write([]byte("GET /upgrade-gzip HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: h2c\r\nUpgrade: foo, WebSocket\r\nAccept-Encoding: gzip\r\n\r\n"))
	require.NoError(t, err)
	status, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, status, "101")
}
