package websocket_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/server"
	"github.com/gaborage/go-bricks/websocket"
)

func TestBrowserPageFromAnotherSiteIsRefused(t *testing.T) {
	a := start(t, always(session{}))
	_, got := a.dial(tenantA, "Origin", "https://evil.example")
	assert.Equal(t, http.StatusForbidden, got.status)
}

func TestReplicaLimitRefusesUntilAConnectionEnds(t *testing.T) {
	a := start(t, always(session{receive: echoText}), maxConnections(1))
	first := a.connect(tenantA)
	_, got := a.dial(tenantB)
	assert.Equal(t, http.StatusServiceUnavailable, got.status)

	first.send("unaffected")
	assert.Equal(t, "unaffected", first.next())

	require.NoError(t, first.conn.Close(ws.StatusNormalClosure, ""))
	a.eventuallyConnects(tenantB)
}

func TestTenantLimitRefusesOnlyThatTenant(t *testing.T) {
	a := start(t, always(session{}), func(cfg *config.Config) { cfg.WebSocket.MaxConnectionsPerTenant = 1 })
	first := a.connect(tenantA)
	_, got := a.dial(tenantA)
	assert.Equal(t, http.StatusTooManyRequests, got.status)
	a.connect(tenantB)

	require.NoError(t, first.conn.Close(ws.StatusNormalClosure, ""))
	a.eventuallyConnects(tenantA)
}

func TestATenantKeepsItsCountWhenOneOfItsConnectionsEnds(t *testing.T) {
	a := start(t, always(session{}), func(cfg *config.Config) { cfg.WebSocket.MaxConnectionsPerTenant = 2 })
	a.connect(tenantA)
	require.NoError(t, a.connect(tenantA).conn.Close(ws.StatusNormalClosure, ""))
	a.eventuallyConnects(tenantA)
	_, got := a.dial(tenantA)
	assert.Equal(t, http.StatusTooManyRequests, got.status)
}

func TestTenantLimitIgnoresRequestsWithoutATenant(t *testing.T) {
	a := start(t, always(session{}), func(cfg *config.Config) {
		cfg.Multitenant = config.MultitenantConfig{}
		cfg.WebSocket.MaxConnectionsPerTenant = 1
	})
	a.connect("")
	a.connect("")
}

// TestRefusedOpenGivesItsSlotBack covers every way a request ends before the upgrade.
func TestRefusedOpenGivesItsSlotBack(t *testing.T) {
	a := start(t, func(ctx server.HandlerContext) (websocket.Session, server.IAPIError) {
		switch ctx.Request().Header.Get("X-Try") {
		case "refuse":
			return nil, server.NewForbiddenError("no")
		case "panic":
			panic("secret")
		}
		return session{}, nil
	}, maxConnections(1))
	for _, headers := range [][]string{{"X-Try", "refuse"}, {"X-Try", "panic"}, {"Origin", "https://evil.example"}} {
		_, got := a.dial(tenantA, headers...)
		require.NotEqual(t, http.StatusSwitchingProtocols, got.status)
	}
	a.connect(tenantA)
}

func TestShutdownFinishesTheRunningCallThenCloses(t *testing.T) {
	entered := make(chan struct{})
	a := start(t, always(session{receive: func(ctx context.Context, text string) ([]string, error) {
		close(entered)
		time.Sleep(httpTimeout / 2)
		return texts{text}, ctx.Err()
	}}))
	c := a.connect(tenantA)
	c.send("in flight")
	<-entered
	require.NoError(t, a.stop(patience))
	assert.Equal(t, "in flight", c.next())
	assert.Equal(t, "closed 1001", c.next())
	assert.Contains(t, a.logs(), `"reason":"shutdown"`, "Shutdown returns after the last connection is done")
}

// TestShutdownSpreadsTheCloses pins that clients leave across the first half of the budget:
// closed together they would all come back together.
func TestShutdownSpreadsTheCloses(t *testing.T) {
	const budget = 2 * time.Second
	a := start(t, always(session{receive: echoText}))
	closed := make(chan time.Time, 4)
	clients := make([]*client, 4)
	for i := range clients {
		clients[i] = a.connect(tenantA)
		clients[i].send("served") // one still upgrading when the drain starts is closed at once
		clients[i].next()
	}
	for _, c := range clients {
		go func() {
			if <-c.got == "closed 1001" {
				closed <- time.Now()
			}
		}()
	}
	begin := time.Now()
	require.NoError(t, a.stop(budget))
	for i := range clients {
		at := (<-closed).Sub(begin)
		due := time.Duration(i) * budget / 2 / time.Duration(len(clients))
		assert.InDelta(t, due.Seconds(), at.Seconds(), 0.2, "close %d", i)
	}
}

func TestShutdownDoesNotWaitForClientsAlreadyGone(t *testing.T) {
	a := start(t, always(session{}))
	for range 3 {
		c := a.connect(tenantA)
		require.NoError(t, c.conn.Close(ws.StatusNormalClosure, ""))
	}
	begin := time.Now()
	require.NoError(t, a.stop(patience))
	assert.Less(t, time.Since(begin), time.Second)
}

func TestShutdownCancelsACallThatOutlivesTheBudget(t *testing.T) {
	entered, canceled := make(chan struct{}), make(chan error, 1)
	a := start(t, always(session{poll: func(ctx context.Context) ([]string, error) {
		close(entered)
		<-ctx.Done()
		canceled <- ctx.Err()
		return nil, nil
	}}), func(cfg *config.Config) {
		cfg.Server.Timeout.Middleware, cfg.Server.Timeout.Write = time.Hour, 2*time.Hour
	})
	a.connect(tenantA)
	<-entered
	require.ErrorIs(t, a.stop(100*time.Millisecond), context.DeadlineExceeded)
	select {
	case err := <-canceled:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(patience):
		t.Fatal("the call was not canceled")
	}
}

// TestAConnectionOpenedDuringShutdownIsNotPolled pins that no Poll starts once a connection's
// turn to close has come: Shutdown would wait for it.
func TestAConnectionOpenedDuringShutdownIsNotPolled(t *testing.T) {
	opening, proceed := make(chan struct{}), make(chan struct{})
	var opened, latePolls atomic.Int32
	a := start(t, func(server.HandlerContext) (websocket.Session, server.IAPIError) {
		if opened.Add(1) == 1 {
			return session{}, nil
		}
		close(opening)
		<-proceed
		return session{poll: func(context.Context) ([]string, error) { latePolls.Add(1); return nil, nil }}, nil
	})
	first := a.connect(tenantA)
	a.rawConnect()
	<-opening
	stopped := make(chan error, 1)
	go func() { stopped <- a.stop(patience) }()
	assert.Equal(t, "closed 1001", first.next(), "the drain has started")
	close(proceed)
	require.NoError(t, <-stopped)
	assert.Zero(t, latePolls.Load())
}

func TestASilentPeerDelaysShutdownByAtMostTheCloseWait(t *testing.T) {
	connected := make(chan struct{})
	a := start(t, always(session{poll: func(context.Context) ([]string, error) { close(connected); return nil, nil }}))
	conn := a.rawConnect()
	<-connected
	begin := time.Now()
	require.NoError(t, a.stop(patience))
	assert.Less(t, time.Since(begin), 2*time.Second)
	require.NoError(t, conn.Close())
}

func TestABacklogDoesNotHoldShutdown(t *testing.T) {
	a := start(t, always(session{poll: func(context.Context) ([]string, error) {
		return slices.Repeat(texts{strings.Repeat("x", 64<<10)}, 2000), nil
	}}), func(cfg *config.Config) { cfg.WebSocket.Timeout.Write = 500 * time.Millisecond })
	conn, got := a.dial(tenantA)
	require.Equal(t, http.StatusSwitchingProtocols, got.status)
	conn.SetReadLimit(-1)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer conn.CloseNow()
	first := make(chan struct{}, 2000)
	wg.Go(func() { // 20s for the whole backlog, and never slow enough for the write timeout
		for {
			if _, _, err := conn.Read(context.WithoutCancel(t.Context())); err != nil {
				return
			}
			first <- struct{}{}
			time.Sleep(10 * time.Millisecond)
		}
	})
	<-first
	begin := time.Now()
	require.NoError(t, a.stop(2*patience))
	assert.Less(t, time.Since(begin), 4*time.Second)
	assert.Contains(t, a.logs(), `"reason":"shutdown"`)
}
