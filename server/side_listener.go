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

// sideStopTimeout is the probe listener's graceful-stop budget, detached from the caller's
// Shutdown context: a probe in flight at that deadline cannot fail a clean exit, and probes
// answer 503 throughout the drain, so none needs longer.
const sideStopTimeout = time.Second

// sideListener is an HTTP listener Start binds and serves beside the application listener: the
// probe listener (ADR-120) and the sys listener. Shutdown drains one that drains with the
// caller's ctx (drainsWithCaller) beside the application listener, and stops the others after.
type sideListener struct {
	// pathsListener names it on the [server.paths] line.
	pathsListener string
	// startMsg and overrunMsg are its two log lines: the INFO as it starts serving and the
	// WARN when its graceful stop overruns.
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
	// stopBudget bounds its graceful stop, detached from the caller's Shutdown ctx; zero drains
	// it with that ctx instead, for a listener whose requests do real work (the sys listener).
	// Only a test shortens it.
	stopBudget time.Duration
}

func newSideListener(pathsListener, startMsg, overrunMsg string, stopBudget time.Duration) *sideListener {
	l := &sideListener{
		pathsListener: pathsListener,
		startMsg:      startMsg,
		overrunMsg:    overrunMsg,
		errs:          make(chan error, 1),
		stopBudget:    stopBudget,
	}
	l.closeErrs = sync.OnceFunc(func() { close(l.errs) })
	return l
}

// drainsWithCaller reports whether l drains with the caller's Shutdown ctx, beside the
// application listener, rather than on its own detached budget after it.
func (l *sideListener) drainsWithCaller() bool {
	return l.stopBudget == 0
}

// build builds l's engine with newEngine when l has an address, and otherwise closes l.errs,
// since a disabled listener never serves.
func (l *sideListener) build(newEngine func() *echo.Echo) {
	if l.addr == "" {
		l.closeErrs()
		return
	}
	l.echo = newEngine()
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

// sideListeners returns the side listeners in bind order: the probe listener first, so it
// answers throughout every later step, then the sys listener. Shutdown drains the sys listener
// beside the application listener and stops the probe listener last.
func (s *Server) sideListeners() []*sideListener {
	return []*sideListener{s.probes, s.sys}
}

// closeSideErrs closes every side listener's errs, for a Start that returns before any binds.
func (s *Server) closeSideErrs() {
	for _, l := range s.sideListeners() {
		l.closeErrs()
	}
}

// startSideListeners binds and serves every enabled side listener in bind order and returns what
// closes every one it started. When one fails, those already serving are closed at once, their
// Serve goroutines closing their errs, and the errs of the failed one and of those never reached
// are closed here, since no Serve goroutine will. A Shutdown that latched stopping owns those
// already serving instead: each was stored before that latch, which a later store would have
// seen, so the lifecycleMu section that set it loaded them all and stops them.
func (s *Server) startSideListeners() (closeAll func(), err error) {
	sides := s.sideListeners()
	closers := make([]func(), 0, len(sides))
	closeAll = func() {
		for _, closeNow := range closers {
			closeNow()
		}
	}
	for i, l := range sides {
		if l.echo == nil {
			continue
		}
		closeNow, startErr := s.startSideListener(l)
		if startErr != nil {
			s.closeUnlessStopping(closeAll)
			for _, unserved := range sides[i:] {
				unserved.closeErrs()
			}
			return nil, startErr
		}
		closers = append(closers, closeNow)
	}
	return closeAll, nil
}

// closeUnlessStopping runs closeAll, which closes side listeners at once, unless a Shutdown has
// latched stopping and so owns them. The read and the close share lifecycleMu with that latch:
// a Shutdown that latched between an unlocked read and the close would have loaded listeners
// it means to drain and found them closed underneath it.
func (s *Server) closeUnlessStopping(closeAll func()) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if !s.stopping.Load() {
		closeAll()
	}
}

// startSideListener binds and serves l and returns what closes it at once. The caller closes
// l.errs on a refusal, since no Serve goroutine will. The store shares a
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
	if s.testHookSideServing != nil {
		s.testHookSideServing(l)
	}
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

// stopSideListener stops ss, l's stored server, within l.stopBudget detached from the caller's
// ctx, or within ctx itself when l has no budget, and closes it once that ends. The overrun is
// logged, not returned: a request still in flight must not fail a clean exit.
func (s *Server) stopSideListener(ctx context.Context, l *sideListener, ss *sideServer) error {
	if ss == nil {
		return nil
	}
	stopCtx := ctx
	if l.stopBudget > 0 {
		var cancel context.CancelFunc
		stopCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), l.stopBudget)
		defer cancel()
	}
	err := ss.srv.Shutdown(stopCtx)
	// Shutdown closes only a listener Serve has tracked; one stored before then is still bound.
	_ = ss.ln.Close()
	if !goerrors.Is(err, context.DeadlineExceeded) && !goerrors.Is(err, context.Canceled) {
		return err
	}
	warn := s.logger.Warn()
	if l.stopBudget > 0 {
		warn = warn.Dur("budget", l.stopBudget)
	}
	warn.Msg(l.overrunMsg)
	_ = ss.srv.Close()
	return nil
}
