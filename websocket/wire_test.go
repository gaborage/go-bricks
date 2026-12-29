package websocket_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
)

func TestASlowUploadDoesNotLookLikeADeadClient(t *testing.T) {
	received := make(chan string, 1)
	a := start(t, always(session{receive: func(_ context.Context, text string) ([]string, error) {
		received <- text
		return nil, nil
	}}), func(cfg *config.Config) { cfg.WebSocket.PingInterval = 100 * time.Millisecond })
	conn := a.rawConnect()
	_, err := conn.Write(frameHeader(50))
	require.NoError(t, err)
	for range 50 { // 1s in all, with no pong: a client cannot send one inside its own frame
		_, err = conn.Write([]byte("x"))
		require.NoError(t, err)
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case text := <-received:
		assert.Equal(t, strings.Repeat("x", 50), text)
	case <-time.After(patience):
		t.Fatal("the message never arrived; log:\n" + a.logs())
	}
}

func TestASlowDownloadDoesNotLookLikeADeadClient(t *testing.T) {
	const size = 32 << 20 // more than the kernel buffers
	a := start(t, always(session{
		receive: echoText,
		poll:    func(context.Context) ([]string, error) { return texts{strings.Repeat("x", size)}, nil },
	}), func(cfg *config.Config) {
		cfg.WebSocket.PingInterval = 500 * time.Millisecond
		cfg.WebSocket.Timeout.Write = config.MaxWebSocketWriteTimeout
	})
	conn, got := a.dial(tenantA)
	require.Equal(t, http.StatusSwitchingProtocols, got.status)
	defer conn.CloseNow()
	conn.SetReadLimit(-1)
	time.Sleep(1500 * time.Millisecond) // the text is stuck half sent, and every ping behind it
	_, b, err := conn.Read(t.Context())
	require.NoError(t, err, a.logs())
	assert.Len(t, b, size)
	require.NoError(t, conn.Write(t.Context(), ws.MessageText, []byte("still here")))
	_, b, err = conn.Read(t.Context())
	require.NoError(t, err, a.logs())
	assert.Equal(t, "still here", string(b))
}

// TestAStalledFrameCannotHoldTheConnection pins that the close is cut short even while the
// library is still reading the rest of a frame its client never finishes.
func TestAStalledFrameCannotHoldTheConnection(t *testing.T) {
	a := start(t, always(session{}), func(cfg *config.Config) { cfg.WebSocket.MaxMessageBytes = 64 })
	conn := a.rawConnect()
	begin := time.Now()
	_, err := conn.Write(append(frameHeader(1<<30), make([]byte, 100)...))
	require.NoError(t, err)
	a.eventuallyLogs(`"reason":"message_too_big"`)
	assert.Less(t, time.Since(begin), 3*time.Second)
}

func TestAHalfSentMessageDoesNotHoldShutdown(t *testing.T) {
	a := start(t, always(session{}))
	conn := a.rawConnect()
	_, err := conn.Write(append(frameHeader(60000), make([]byte, 100)...))
	require.NoError(t, err)
	go func() {
		for err == nil {
			_, err = conn.Write([]byte("x"))
			time.Sleep(10 * time.Millisecond)
		}
	}()
	time.Sleep(100 * time.Millisecond) // the read is inside the frame
	begin := time.Now()
	require.NoError(t, a.stop(patience))
	assert.Less(t, time.Since(begin), 3*time.Second)
}
