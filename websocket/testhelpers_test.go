package websocket_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/server"
	"github.com/gaborage/go-bricks/websocket"
)

const (
	livePath    = "/live/:device"
	liveURL     = "/live/d1"
	tenantA     = "tenant-a"
	tenantB     = "tenant-b"
	patience    = 5 * time.Second        // longest a test waits for something that must happen
	httpTimeout = 300 * time.Millisecond // every HTTP deadline a connection has to outlive
)

type texts = []string

// session is a Session made of functions; a nil one returns nothing.
type session struct {
	receive func(context.Context, string) ([]string, error)
	poll    func(context.Context) ([]string, error)
}

func (s session) Receive(ctx context.Context, text string) ([]string, error) {
	if s.receive == nil {
		return nil, nil
	}
	return s.receive(ctx, text)
}

func (s session) Poll(ctx context.Context) ([]string, error) {
	if s.poll == nil {
		return nil, nil
	}
	return s.poll(ctx)
}

func always(s session) websocket.Open {
	return func(server.HandlerContext) (websocket.Session, server.IAPIError) { return s, nil }
}

func echoText(_ context.Context, text string) ([]string, error) { return texts{text}, nil }

// newLogger returns a real logger and a reader of what it wrote; the logger keeps the os.Stdout
// it was built with.
func newLogger(t *testing.T) (log logger.Logger, written func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log")
	file, err := os.Create(path)
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = stdout }()
	t.Cleanup(func() { _ = file.Close() })
	return logger.New("info", false), func() string {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(b)
	}
}

// app is a running server with one WebSocket route.
type app struct {
	t    *testing.T
	srv  *server.Server
	addr string
	logs func() string
}

// start serves open at livePath on a multi-tenant server whose HTTP timeouts are all short.
func start(t *testing.T, open websocket.Open, tune ...func(*config.Config)) *app {
	t.Helper()
	return startPolling(t, time.Hour, open, tune...)
}

func startPolling(t *testing.T, every time.Duration, open websocket.Open, tune ...func(*config.Config)) *app {
	t.Helper()
	cfg := &config.Config{
		App: config.AppConfig{Name: "live", Version: "1", Env: config.EnvProduction},
		Log: config.LogConfig{Level: "info"},
		Multitenant: config.MultitenantConfig{
			Enabled:  true,
			Resolver: config.ResolverConfig{Type: config.ResolverTypeHeader},
		},
	}
	cfg.Source.Type = config.SourceTypeDynamic
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", 8080
	cfg.Server.Timeout = config.TimeoutConfig{
		Read: httpTimeout, Write: 2 * httpTimeout, Middleware: httpTimeout, Idle: httpTimeout, Shutdown: patience,
	}
	for _, fn := range tune {
		fn(cfg)
	}
	require.NoError(t, config.Validate(cfg))
	cfg.Server.Port = 0

	log, written := newLogger(t)
	a := &app{t: t, logs: written}
	a.srv = server.New(cfg, log)
	websocket.Handle(server.NewHandlerRegistry(cfg, server.WithLogger(log)), a.srv.ModuleGroup(), livePath,
		websocket.Options{PollInterval: every}, open)
	a.addr = strings.TrimPrefix(testutil.StartListener(t, a.srv), "http://")
	return a
}

func (a *app) stop(within time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.t.Context()), within)
	defer cancel()
	return a.srv.Shutdown(ctx)
}

// client is a WebSocket client and everything it has read so far.
type client struct {
	t    *testing.T
	conn *ws.Conn
	got  chan string
}

// answer is how the server answered a handshake: 101, or a refusal and its body.
type answer struct {
	status int
	body   string
}

func (a *app) dial(tenant string, headers ...string) (*ws.Conn, answer) {
	a.t.Helper()
	h := http.Header{"X-Tenant-Id": {tenant}, "Accept-Encoding": {"gzip"}}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	ctx, cancel := context.WithTimeout(a.t.Context(), patience)
	defer cancel()
	conn, resp, err := ws.Dial(ctx, "ws://"+a.addr+liveURL, &ws.DialOptions{HTTPHeader: h})
	if err == nil {
		return conn, answer{status: resp.StatusCode}
	}
	require.NotNil(a.t, resp, "no answer: %v", err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(a.t, err)
	return nil, answer{status: resp.StatusCode, body: string(body)}
}

func (a *app) connect(tenant string) *client {
	a.t.Helper()
	conn, got := a.dial(tenant)
	require.Equal(a.t, http.StatusSwitchingProtocols, got.status, got.body)
	conn.SetReadLimit(-1)
	c := &client{t: a.t, conn: conn, got: make(chan string, 1000)}
	go func() {
		for {
			_, b, err := conn.Read(context.WithoutCancel(a.t.Context()))
			if err != nil {
				c.got <- fmt.Sprintf("closed %d", ws.CloseStatus(err))
				return
			}
			c.got <- string(b)
		}
	}()
	a.t.Cleanup(func() { _ = conn.CloseNow() })
	return c
}

func (c *client) send(text string) {
	c.t.Helper()
	require.NoError(c.t, c.conn.Write(c.t.Context(), ws.MessageText, []byte(text)))
}

// next returns the next text the client read, or "closed <status>".
func (c *client) next() string {
	c.t.Helper()
	select {
	case got := <-c.got:
		return got
	case <-time.After(patience):
		c.t.Fatalf("nothing received; goroutines:\n%s", testutil.GoroutineDump())
		return ""
	}
}

func maxConnections(n int) func(*config.Config) {
	return func(cfg *config.Config) { cfg.WebSocket.MaxConnections = n }
}

// eventuallyConnects dials until tenant is accepted, and keeps that connection open.
func (a *app) eventuallyConnects(tenant string) {
	a.t.Helper()
	assert.Eventually(a.t, func() bool {
		conn, _ := a.dial(tenant)
		if conn != nil {
			a.t.Cleanup(func() { _ = conn.CloseNow() })
		}
		return conn != nil
	}, patience, 10*time.Millisecond)
}

// rawConnect upgrades a connection that then neither reads nor answers a ping.
func (a *app) rawConnect() net.Conn {
	a.t.Helper()
	conn, err := (&net.Dialer{}).DialContext(a.t.Context(), "tcp", a.addr)
	require.NoError(a.t, err)
	a.t.Cleanup(func() { _ = conn.Close() })
	_, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\nX-Tenant-ID: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", liveURL, tenantA)
	require.NoError(a.t, err)
	return conn
}

func (a *app) eventuallyLogs(want string) {
	a.t.Helper()
	assert.EventuallyWithT(a.t, func(ct *assert.CollectT) { assert.Contains(ct, a.logs(), want) }, patience, 5*time.Millisecond)
}

func pingEvery(d time.Duration) func(*config.Config) {
	return func(cfg *config.Config) { cfg.WebSocket.PingInterval = d }
}

// frameHeader starts a masked text frame of size bytes; the all-zero mask leaves the payload as is.
func frameHeader(size uint64) []byte {
	return append(binary.BigEndian.AppendUint64([]byte{0x81, 0x80 | 127}, size), 0, 0, 0, 0)
}
