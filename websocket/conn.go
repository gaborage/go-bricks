package websocket

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ws "github.com/coder/websocket"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/action"
	"github.com/gaborage/go-bricks/internal/leasescope"
	"github.com/gaborage/go-bricks/logger"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	// closeWait is the longest a client may take to answer the close frame.
	closeWait = time.Second
	// blockedWrite tells a write that waited for the client to make room, a sign of life, from
	// one the kernel's buffer took at once, as it also does for a client that is gone.
	blockedWrite = 10 * time.Millisecond
)

// closeError is why a connection ended, carried as the cause of its context: name for the log line and the metric, code for the client.
type closeError struct {
	name string
	code ws.StatusCode
}

func (r *closeError) Error() string { return "websocket: " + r.name }

var (
	errClientClosed   = &closeError{"client_closed", ws.StatusNormalClosure}
	errConnectionLost = &closeError{"connection_lost", ws.StatusGoingAway}
	errPingTimeout    = &closeError{"ping_timeout", ws.StatusGoingAway}
	errWriteFailed    = &closeError{"write_failed", ws.StatusGoingAway}
	errMessageTooBig  = &closeError{"message_too_big", ws.StatusMessageTooBig}
	errBinaryMessage  = &closeError{"binary_message", ws.StatusUnsupportedData}
	errInvalidText    = &closeError{"invalid_text", ws.StatusInvalidFramePayloadData}
	errSessionClosed  = &closeError{"session_closed", ws.StatusNormalClosure}
	errSessionPanic   = &closeError{"panic", ws.StatusInternalError}
	errShutdown       = &closeError{"shutdown", ws.StatusGoingAway}
)

// conn is one client's connection. serve is its loop: the only caller of the Session and the
// only sender of texts. read and ping run beside it and report through end.
type conn struct {
	hub     *hub
	raw     *ws.Conn
	wire    *wire
	session Session
	route   string
	log     logger.Logger
	in      chan string // unbuffered: a client that outruns its Session is slowed, not dropped

	// ctx ends when the connection should; its cause is the *closeError. A running call is not
	// under it, so a client may send and leave.
	ctx context.Context //nolint:containedctx // a connection outlives the request that opened it
	end context.CancelCauseFunc

	// callCtx carries the opening request's values. Only a drain that ran out of time cancels it.
	callCtx context.Context //nolint:containedctx // as ctx
	abort   context.CancelFunc

	// busy counts the reasons a pong cannot arrive although the client is alive: a message
	// waiting for the Session holds up reading, and a text being sent holds up the ping.
	busy atomic.Int32
}

func newConn(reqCtx context.Context, h *hub, raw *ws.Conn, w *wire, s Session, route string) *conn {
	c := &conn{hub: h, raw: raw, wire: w, session: s, route: route, in: make(chan string)}
	base := context.WithoutCancel(reqCtx)
	c.ctx, c.end = context.WithCancelCause(base)
	c.callCtx, c.abort = context.WithCancel(base)
	if h.log != nil {
		c.log = h.log.WithContext(base)
	}
	return c
}

// serve runs the connection until it ends, and returns once nothing of it is left running.
func (c *conn) serve(every time.Duration) {
	opened := time.Now()
	c.recordOpened()
	defer c.abort()

	var wg sync.WaitGroup
	wg.Go(c.read)
	wg.Go(c.ping)
	reason := c.loop(every)
	c.end(reason)
	c.close(reason)
	wg.Wait()

	open := time.Since(opened)
	c.recordClosed(reason, open)
	if c.log != nil {
		c.log.Info().Str("route", c.route).Str("reason", reason.name).Dur("duration", open).
			Msg("WebSocket connection closed")
	}
}

// loop calls the Session until the connection should end, and returns why. The first wait is
// random, because clients that reconnected together would otherwise poll together from then on.
// Each later one starts when the last Poll ended, so a slow database is not polled harder.
func (c *conn) loop(every time.Duration) *closeError {
	reason := c.poll()
	next := time.NewTimer(rand.N(every)) //#nosec G404 -- spreads load, not cryptographic
	defer next.Stop()
	for reason == nil {
		select {
		case <-c.ctx.Done():
			reason = c.cause()
		case text := <-c.in:
			reason = c.call(opReceive, func(ctx context.Context) ([]string, error) { return c.session.Receive(ctx, text) })
		case <-next.C:
			reason = c.poll()
			next.Reset(every)
		}
	}
	return reason
}

// poll calls Poll, unless the connection has ended: a shutdown would wait for that call. Receive
// has no such check, because a client may send its last message and leave at once.
func (c *conn) poll() *closeError {
	if c.ctx.Err() != nil {
		return c.cause()
	}
	return c.call(opPoll, c.session.Poll)
}

// read hands the client's messages to loop one by one. After the connection has ended it keeps
// reading, discarding, so the client's half of the close handshake arrives.
func (c *conn) read() {
	ctx := context.WithoutCancel(c.callCtx) // only close ends a read
	for {
		kind, b, err := c.raw.Read(ctx)
		if err != nil {
			c.end(readFailure(err))
			return
		}
		if kind != ws.MessageText {
			c.end(errBinaryMessage)
			continue
		}
		if !utf8.Valid(b) {
			c.end(errInvalidText)
			continue
		}
		c.recordMessage(semconv.NetworkIODirectionReceive)
		c.busy.Add(1)
		select {
		case c.in <- string(b):
		case <-c.ctx.Done():
		}
		c.wire.progress.Add(1) // the client gets a whole interval to answer from here on
		c.busy.Add(-1)
	}
}

func readFailure(err error) *closeError {
	switch {
	case errors.Is(err, ws.ErrMessageTooBig):
		return errMessageTooBig
	case ws.CloseStatus(err) != -1:
		return errClientClosed
	default:
		return errConnectionLost
	}
}

// ping keeps proxies from closing an idle connection, and ends one whose client showed no sign
// of life for a whole interval after a ping.
func (c *conn) ping() {
	tick := time.NewTicker(c.hub.cfg.PingInterval)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
		}
		before := c.wire.progress.Load()
		ctx, cancel := context.WithTimeout(c.ctx, c.hub.cfg.PingInterval)
		err := c.raw.Ping(ctx)
		cancel()
		if err != nil && c.busy.Load() == 0 && c.wire.progress.Load() == before {
			c.end(errPingTimeout)
			return
		}
	}
}

// call runs one Session method and sends what it returned. It returns why the connection must
// end, nil when it goes on.
func (c *conn) call(op string, fn func(context.Context) ([]string, error)) *closeError {
	texts, err := c.invoke(op, fn)
	var panicked *panicError
	switch {
	case err == nil:
		return c.send(texts)
	case errors.Is(err, ErrClose):
		if reason := c.send(texts); reason != nil {
			return reason
		}
		return errSessionClosed
	case errors.As(err, &panicked):
		if c.log != nil {
			c.log.Error().Str("route", c.route).Str("panic_type", panicked.panicType).Msg("WebSocket session panicked")
		}
		return errSessionPanic
	default:
		if c.log != nil {
			c.log.Error().Err(err).Str("route", c.route).Msg("WebSocket session failed")
		}
		return nil
	}
}

// panicError is a Session panic, by type only (ADR-081).
type panicError struct{ panicType string }

func (e *panicError) Error() string { return "panic in WebSocket session (type: " + e.panicType + ")" }

// ErrorType is what semconv.ErrorType reports: one value, whatever was panicked with.
func (e *panicError) ErrorType() string { return errSessionPanic.name }

// invoke is one unit of work: its own deadline, span, counters and leases, all over when it returns.
func (c *conn) invoke(op string, fn func(context.Context) ([]string, error)) (texts []string, err error) {
	ctx, cancel := context.WithTimeout(c.callCtx, c.hub.callTimeout)
	defer cancel()
	begin := time.Now()
	// Each call is its own trace, linked to the request that opened the connection: one trace
	// per connection would grow for hours. What the call publishes carries this trace and an id
	// of its own, not the opening request's.
	ctx, span := tracer.Get().Start(ctx, op+" "+c.route, trace.WithNewRoot(), trace.WithLinks(trace.LinkFromContext(ctx)),
		trace.WithAttributes(semconv.HTTPRoute(c.route)))
	defer span.End()
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	ctx = gobrickstrace.WithTraceState(gobrickstrace.WithTraceParent(ctx, carrier[gobrickstrace.HeaderTraceParent]), "")
	ctx = gobrickstrace.WithTraceID(ctx, uuid.NewString())
	ctx, scope := leasescope.Install(action.Start(ctx)) // after the span: its id is the unit's
	defer scope.ReleaseAll()
	defer func() { c.recordCall(ctx, span, op, time.Since(begin), err) }()
	defer func() {
		if r := recover(); r != nil {
			texts, err = nil, &panicError{panicType: fmt.Sprintf("%T", r)}
		}
	}()
	return fn(ctx)
}

// send writes texts in order. A connection that should end gets one more write timeout for all
// that is left, so that a backlog does not hold up a shutdown.
func (c *conn) send(texts []string) *closeError {
	var last time.Time // set once the connection should end
	for _, text := range texts {
		by := time.Now().Add(c.hub.cfg.Timeout.Write)
		if c.ctx.Err() != nil {
			if last.IsZero() {
				last = by
			}
			by = last
		}
		if err := c.write(text, by); err != nil {
			if last.IsZero() { // a failed write ends ctx too, so its cause would say less
				return errWriteFailed
			}
			return c.cause()
		}
	}
	return nil
}

// write sends one text, or skips one that is not UTF-8: the protocol forbids it, and a client
// that got it would have to close the connection.
func (c *conn) write(text string, by time.Time) error {
	if !utf8.ValidString(text) {
		if c.log != nil {
			c.log.Error().Str("route", c.route).Msg("WebSocket text skipped: not valid UTF-8")
		}
		return nil
	}
	ctx, cancel := context.WithDeadline(c.callCtx, by)
	defer cancel()
	err := ctx.Err()
	if err != nil {
		return err // before the library sees it: it would cut the connection with no close frame
	}
	c.busy.Add(1)
	begin := time.Now()
	err = c.raw.Write(ctx, ws.MessageText, []byte(text))
	if err == nil {
		c.recordMessage(semconv.NetworkIODirectionTransmit)
		c.wire.progress.Add(int64(time.Since(begin) / blockedWrite)) // none for an unblocked one
	}
	c.busy.Add(-1)
	return err
}

// cause is why the connection should end, nil when it should not.
func (c *conn) cause() *closeError {
	var reason *closeError
	errors.As(context.Cause(c.ctx), &reason)
	return reason
}

// close tells the client why and waits up to closeWait for its answer, then cuts the connection:
// the library alone would wait 5s, or forever on a frame the client never finishes.
func (c *conn) close(reason *closeError) {
	timer := time.AfterFunc(closeWait, func() { _ = c.wire.Close() })
	defer timer.Stop()
	_ = c.raw.Close(reason.code, "")
}
