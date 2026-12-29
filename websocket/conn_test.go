package websocket_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/leasescope"
	"github.com/gaborage/go-bricks/websocket"
)

func TestOneCallAtATimeInOrder(t *testing.T) {
	var busy sync.Mutex
	a := startPolling(t, time.Millisecond, always(session{
		receive: func(_ context.Context, text string) ([]string, error) {
			if !busy.TryLock() {
				return texts{"overlap"}, nil
			}
			defer busy.Unlock()
			time.Sleep(2 * time.Millisecond)
			return texts{text}, nil
		},
		poll: func(context.Context) ([]string, error) {
			if !busy.TryLock() {
				return texts{"overlap"}, nil
			}
			busy.Unlock()
			return nil, nil
		},
	}))
	c := a.connect(tenantA)
	for i := range 50 {
		c.send(strconv.Itoa(i))
	}
	for i := range 50 {
		assert.Equal(t, strconv.Itoa(i), c.next())
	}
}

func TestPollRunsOnConnectAndThenAtTheInterval(t *testing.T) {
	var n int
	a := startPolling(t, 20*time.Millisecond, always(session{poll: func(context.Context) ([]string, error) {
		n++
		return texts{strconv.Itoa(n)}, nil
	}}))
	c := a.connect(tenantA)
	for _, want := range []string{"1", "2", "3"} {
		assert.Equal(t, want, c.next())
	}
}

// TestLeasesAreReleasedBeforeSending pins that a client that stops reading holds no handle.
func TestLeasesAreReleasedBeforeSending(t *testing.T) {
	released := make(chan struct{})
	a := start(t, always(session{poll: func(ctx context.Context) ([]string, error) {
		leasescope.Register(ctx, func() { close(released) })
		select {
		case <-released:
			t.Error("the lease was released during the call")
		default:
		}
		return texts{strings.Repeat("x", 32<<20)}, nil
	}}), func(cfg *config.Config) { cfg.WebSocket.Timeout.Write = config.MaxWebSocketWriteTimeout })
	stalled := a.rawConnect()
	select {
	case <-released:
	case <-time.After(patience):
		t.Fatal("the lease is still held by a stalled send")
	}
	require.NoError(t, stalled.Close())
}

func TestACallThatRunsOutOfTimeKeepsTheConnection(t *testing.T) {
	a := start(t, always(session{receive: func(ctx context.Context, text string) ([]string, error) {
		if text == "slow" {
			<-ctx.Done()
			return texts{"dropped"}, ctx.Err()
		}
		return texts{text}, nil
	}}))
	c := a.connect(tenantA)
	c.send("slow")
	c.send("next")
	assert.Equal(t, "next", c.next(), "a failed call sends nothing")
	assert.Contains(t, a.logs(), "context deadline exceeded")
}

func TestAnErrorIsLoggedAndPolledAgain(t *testing.T) {
	failed := false
	a := startPolling(t, 20*time.Millisecond, always(session{poll: func(context.Context) ([]string, error) {
		if !failed {
			failed = true
			return nil, errors.New("database is down")
		}
		return texts{"recovered"}, nil
	}}))
	assert.Equal(t, "recovered", a.connect(tenantA).next())
	assert.Contains(t, a.logs(), "database is down")
}

func TestErrCloseSendsThenCloses(t *testing.T) {
	a := start(t, always(session{receive: func(context.Context, string) ([]string, error) {
		return texts{"bye"}, fmt.Errorf("signed out: %w", websocket.ErrClose)
	}}))
	c := a.connect(tenantA)
	c.send("sign out")
	assert.Equal(t, "bye", c.next())
	assert.Equal(t, "closed 1000", c.next())
	a.eventuallyLogs(`"reason":"session_closed"`)
}

func TestAPanicClosesOnlyThatConnection(t *testing.T) {
	a := start(t, always(session{receive: func(_ context.Context, text string) ([]string, error) {
		if text == "panic" {
			panic(errors.New("card 4111111111111111"))
		}
		return texts{text}, nil
	}}))
	bad, good := a.connect(tenantA), a.connect(tenantA)
	bad.send("panic")
	assert.Equal(t, "closed 1011", bad.next())
	good.send("fine")
	assert.Equal(t, "fine", good.next())
	a.eventuallyLogs(`"reason":"panic"`)
	assert.Contains(t, a.logs(), `"panic_type":"*errors.errorString"`)
	assert.NotContains(t, a.logs(), "4111111111111111")
}

func TestMessagesTheSessionCannotReadCloseTheConnection(t *testing.T) {
	tests := []struct {
		name   string
		kind   ws.MessageType
		data   []byte
		closed string
		reason string
	}{
		{name: "too_big", kind: ws.MessageText, data: make([]byte, 65), closed: "closed 1009", reason: "message_too_big"},
		{name: "binary", kind: ws.MessageBinary, data: []byte("x"), closed: "closed 1003", reason: "binary_message"},
		{name: "not_utf8", kind: ws.MessageText, data: []byte{0xff}, closed: "closed 1007", reason: "invalid_text"},
	}
	a := start(t, always(session{receive: echoText}), func(cfg *config.Config) { cfg.WebSocket.MaxMessageBytes = 64 })
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := a.connect(tenantA)
			require.NoError(t, c.conn.Write(t.Context(), tt.kind, tt.data))
			assert.Equal(t, tt.closed, c.next())
			a.eventuallyLogs(`"reason":"` + tt.reason + `"`)
		})
	}
	c := a.connect(tenantA)
	largest := strings.Repeat("x", 64)
	c.send(largest)
	assert.Equal(t, largest, c.next())
}

// TestAMessageSentBeforeClosingIsHandled pins that a client may send and leave: its last
// message still runs to the end.
func TestAMessageSentBeforeClosingIsHandled(t *testing.T) {
	handled := make(chan error, 1)
	entered := make(chan struct{})
	a := start(t, always(session{receive: func(ctx context.Context, _ string) ([]string, error) {
		close(entered)
		time.Sleep(httpTimeout / 3)
		handled <- ctx.Err()
		return nil, nil
	}}))
	c := a.connect(tenantA)
	c.send("last words")
	<-entered
	require.NoError(t, c.conn.CloseNow())
	select {
	case err := <-handled:
		require.NoError(t, err)
	case <-time.After(patience):
		t.Fatal("the message was never handled")
	}
	a.eventuallyLogs(`"reason":"connection_lost"`)
}

func TestClientClosing(t *testing.T) {
	a := start(t, always(session{}))
	c := a.connect(tenantA)
	require.NoError(t, c.conn.Close(ws.StatusNormalClosure, ""))
	a.eventuallyLogs(`"reason":"client_closed"`)
	assert.Contains(t, a.logs(), `"route":"/live/:device"`)
	assert.NotContains(t, a.logs(), liveURL)
}

func TestAClientThatStopsAnsweringPingsIsDropped(t *testing.T) {
	a := start(t, always(session{}), pingEvery(50*time.Millisecond))
	conn := a.rawConnect()
	_, err := conn.Write(append(frameHeader(2), "hi"...)) // having spoken once is no excuse later
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(patience)))
	_, err = io.Copy(io.Discard, conn)
	require.NoError(t, err, "the server closes the connection")
	a.eventuallyLogs(`"reason":"ping_timeout"`)
}

// TestAVanishedClientIsDroppedWhileItsSessionTalks pins that texts the kernel takes for a dead
// peer are not a sign of life.
func TestAVanishedClientIsDroppedWhileItsSessionTalks(t *testing.T) {
	a := startPolling(t, 10*time.Millisecond, always(session{poll: func(context.Context) ([]string, error) {
		return texts{"news"}, nil
	}}), func(cfg *config.Config) { cfg.WebSocket.PingInterval = 50 * time.Millisecond })
	a.rawConnect()
	a.eventuallyLogs(`"reason":"ping_timeout"`)
}

func TestAnIdleClientThatAnswersPingsStays(t *testing.T) {
	a := start(t, always(session{receive: echoText}), pingEvery(20*time.Millisecond))
	c := a.connect(tenantA)
	time.Sleep(200 * time.Millisecond)
	c.send("here")
	assert.Equal(t, "here", c.next())
}

// TestABusySessionDoesNotLookLikeADeadClient: while the Session works, the next message waits
// unread and the pong behind it with it.
func TestABusySessionDoesNotLookLikeADeadClient(t *testing.T) {
	a := start(t, always(session{receive: func(_ context.Context, text string) ([]string, error) {
		time.Sleep(httpTimeout / 2)
		return texts{text}, nil
	}}), pingEvery(20*time.Millisecond))
	c := a.connect(tenantA)
	for _, text := range []string{"1", "2", "3"} {
		c.send(text)
	}
	for _, text := range []string{"1", "2", "3"} {
		assert.Equal(t, text, c.next())
	}
}

func TestATextThatIsNotUTF8IsSkipped(t *testing.T) {
	a := start(t, always(session{poll: func(context.Context) ([]string, error) {
		return texts{"zurich\xfc", "fine"}, nil
	}}))
	assert.Equal(t, "fine", a.connect(tenantA).next())
	assert.Contains(t, a.logs(), "not valid UTF-8")
	assert.NotContains(t, a.logs(), "zurich") // not hex, so no logged ID can contain it
}

func TestAClientThatStopsReadingIsDropped(t *testing.T) {
	a := start(t, always(session{poll: func(context.Context) ([]string, error) {
		return texts{strings.Repeat("x", 32<<20)}, nil
	}}), func(cfg *config.Config) { cfg.WebSocket.Timeout.Write = 50 * time.Millisecond })
	conn := a.rawConnect()
	a.eventuallyLogs(`"reason":"write_failed"`)
	require.NoError(t, conn.Close())
}
