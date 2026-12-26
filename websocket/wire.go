package websocket

import (
	"bufio"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
)

// maxWrite is the most handed to the kernel at once. Windows takes a single write of any size
// without waiting for the client, so one large text would hide that the client reads nothing.
const maxWrite = 64 << 10

// wire is the connection under a WebSocket. The library hides its own, but only closing it cuts
// a close handshake short, and only it sees a message that is still arriving.
type wire struct {
	net.Conn
	// progress advances whenever the client shows that it is alive: bytes from it, or room
	// made for a text that was blocked.
	progress atomic.Int64
}

func (w *wire) Read(p []byte) (int, error) {
	n, err := w.Conn.Read(p)
	w.progress.Add(1) // a failed read ends the connection, so counting it changes nothing
	return n, err
}

func (w *wire) Write(p []byte) (int, error) {
	written := 0
	for part := range slices.Chunk(p, maxWrite) {
		n, err := w.Conn.Write(part)
		written += n
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

// tap is a ResponseWriter that keeps the connection the library hijacks through it.
type tap struct {
	http.ResponseWriter
	wire *wire
}

func (t *tap) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(t.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	t.wire = &wire{Conn: conn}
	rw.Writer.Reset(t.wire) // the library writes through it, and it was made for conn
	return t.wire, rw, nil
}
