package server

import (
	"context"
	goerrors "errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v5"
)

// sideStopTimeout is a side listener's graceful-stop budget, detached from the caller's
// Shutdown context so a request in flight at that deadline cannot fail a clean exit.
const sideStopTimeout = time.Second

// sideListener is an HTTP listener Start binds and serves beside the application listener,
// such as the probe listener (ADR-120). Shutdown stops it after the application drain.
type sideListener struct {
	// pathsListener names it on the [server.paths] line.
	pathsListener string
	// startMsg and overrunMsg are its two log lines: the INFO as it starts serving and the
	// WARN when a stop overruns stopBudget.
	startMsg, overrunMsg string
	// echo is its engine; nil when the listener is disabled.
	echo    *echo.Echo
	addr    string
	serving atomic.Pointer[sideServer]
	bound   atomic.Pointer[net.Addr]
	// errs carries its serve error: at most one, never http.ErrServerClosed. closeErrs
	// closes it exactly once.
	errs      chan error
	closeErrs func()
	// stopBudget bounds its graceful stop; only a test shortens it.
	stopBudget time.Duration
}

func newSideListener(pathsListener, startMsg, overrunMsg string) *sideListener {
	l := &sideListener{
		pathsListener: pathsListener,
		startMsg:      startMsg,
		overrunMsg:    overrunMsg,
		errs:          make(chan error, 1),
		stopBudget:    sideStopTimeout,
	}
	l.closeErrs = sync.OnceFunc(func() { close(l.errs) })
	return l
}

// sideServer is a side listener's server and the socket it serves, stored together so a
// stop releases the socket even before Serve has tracked it.
type sideServer struct {
	srv *http.Server
	ln  net.Listener
}

// close stops the side listener at once. Closing ln as well releases the port even when
// Serve has not yet tracked the listener, which srv.Close alone would miss.
func (ss *sideServer) close() {
	_ = ss.srv.Close()
	_ = ss.ln.Close()
}

// boundAddr returns the address the listener bound, or nil before it binds or when it is
// disabled.
func (l *sideListener) boundAddr() net.Addr {
	if addr := l.bound.Load(); addr != nil {
		return *addr
	}
	return nil
}

// startSideListener binds and serves l and returns what closes it at once. The caller
// closes l.errs on a refusal, since no Serve goroutine will. The store shares a
// lifecycleMu critical section with the stopping read, as onBeforeServe's commit does, so
// a Shutdown that already latched vetoes it and one that latches later finds the listener
// to stop.
func (s *Server) startSideListener(l *sideListener) (closeNow func(), err error) {
	lc := net.ListenConfig{}
	ln, err := lc.Listen(context.Background(), "tcp", l.addr)
	if err != nil {
		return nil, err
	}
	ss := &sideServer{
		srv: &http.Server{
			Handler:           l.echo,
			ErrorLog:          slog.NewLogLogger(l.echo.Logger.Handler(), slog.LevelError),
			ReadHeaderTimeout: s.cfg.Server.Timeout.Read, // in the literal for gosec G112
		},
		ln: ln,
	}
	applyServerTimeouts(ss.srv, s.cfg.Server.Timeout)

	s.lifecycleMu.Lock()
	vetoed := s.stopping.Load()
	if !vetoed {
		l.serving.Store(ss)
	}
	s.lifecycleMu.Unlock()
	if vetoed {
		_ = ln.Close()
		return nil, http.ErrServerClosed
	}

	boundAddr := ln.Addr()
	l.bound.Store(&boundAddr)
	logPathRendering(s.logger, l.pathsListener)
	s.logger.Info().
		Str("address", boundAddr.String()).
		Msg(l.startMsg)
	go l.serve(ss.srv, ln)
	return ss.close, nil
}

// serve runs the listener until it stops, sends any serve error other than
// http.ErrServerClosed on errs, and then closes it.
func (l *sideListener) serve(srv *http.Server, ln net.Listener) {
	defer l.closeErrs()
	if err := srv.Serve(ln); err != nil && !goerrors.Is(err, http.ErrServerClosed) {
		l.errs <- err
	}
}

// stopSideListener stops ss, l's stored server, within l.stopBudget, detached from the
// caller's ctx, and closes it on expiry. The deadline is logged, not returned.
func (s *Server) stopSideListener(ctx context.Context, l *sideListener, ss *sideServer) error {
	if ss == nil {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.stopBudget)
	defer cancel()
	err := ss.srv.Shutdown(stopCtx)
	// Shutdown closes only a listener Serve has tracked; one stored before then is still bound.
	_ = ss.ln.Close()
	if !goerrors.Is(err, context.DeadlineExceeded) {
		return err
	}
	s.logger.Warn().
		Dur("budget", l.stopBudget).
		Msg(l.overrunMsg)
	_ = ss.srv.Close()
	return nil
}
