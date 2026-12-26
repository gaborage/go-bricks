package websocket_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	ws "github.com/coder/websocket"
)

type traced struct {
	net.Conn
	log func(string, ...any)
}

func (c *traced) Write(p []byte) (int, error) {
	begin := time.Now()
	n, err := c.Conn.Write(p)
	if d := time.Since(begin); d > 5*time.Millisecond || err != nil || len(p) > 1<<16 || len(p) < 200 {
		c.log("write %d: n=%d err=%v took %v", len(p), n, err, d)
	}
	return n, err
}

func (c *traced) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.log("read n=%d err=%v", n, err)
	return n, err
}

func (c *traced) Close() error {
	c.log("close by %s", debug.Stack())
	return c.Conn.Close()
}

type tracedListener struct {
	net.Listener
	log func(string, ...any)
}

func (l tracedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &traced{c, l.log}, nil
}

// TestProbeWindows is temporary: it reports how Windows takes writes nobody reads.
func TestProbeWindows(t *testing.T) {
	var mu sync.Mutex
	var out strings.Builder
	begin := time.Now()
	log := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(&out, "%v "+f+"\n", append([]any{time.Since(begin)}, a...)...)
	}
	for _, chunk := range []int{1 << 12, 1 << 16, 1 << 20, 32 << 20} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		client, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		start, total := time.Now(), 0
		for err == nil && total < 256<<20 {
			var n int
			n, err = conn.Write(make([]byte, chunk))
			total += n
		}
		log("chunk %d: accepted %d in %v, err %v", chunk, total, time.Since(start), err)
		_ = client.Close()
		_ = conn.Close()
		_ = ln.Close()
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := ws.Accept(w, r, nil)
		if err != nil {
			log("accept: %v", err)
			return
		}
		ctx := context.WithoutCancel(r.Context())
		go func() { _, _, err := c.Read(ctx); log("ws read: %v", err) }()
		go func() {
			for range 3 {
				time.Sleep(500 * time.Millisecond)
				pctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				log("ping: %v", c.Ping(pctx))
				cancel()
			}
		}()
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		log("ws write: %v", c.Write(wctx, ws.MessageText, []byte(strings.Repeat("x", 32<<20))))
		time.Sleep(3 * time.Second)
	}))
	srv.Listener = tracedListener{srv.Listener, log}
	srv.Start()
	defer srv.Close()
	c, _, err := ws.Dial(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(-1)
	time.Sleep(1500 * time.Millisecond)
	_, b, err := c.Read(t.Context())
	log("client read %d err %v", len(b), err)
	time.Sleep(time.Second)
	mu.Lock()
	defer mu.Unlock()
	t.Fatal(out.String())
}
