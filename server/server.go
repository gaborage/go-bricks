// Package server provides HTTP server functionality using Echo framework.
// It includes middleware setup, routing, and request handling.
package server

import (
	"context"
	"crypto/tls"
	goerrors "errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"golang.org/x/sync/singleflight"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/pathutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// Server represents an HTTP server instance with Echo framework.
// It manages server lifecycle, configuration, and request handling.
type Server struct {
	echo         *echo.Echo
	httpServer   atomic.Pointer[http.Server] // Store the actual http.Server instance for proper shutdown with race-free access
	cfg          *config.Config
	logger       logger.Logger
	basePath     string
	healthRoute  string
	readyRoute   string
	readyMu      sync.RWMutex
	readyHandler echo.HandlerFunc
	admission    *routeAdmission
	setupErr     error                     // a construction-time configuration error Start returns before binding
	pathChecker  multitenant.TenantChecker // the check the tenant seat asks about a path-read tenant; nil when it asks none (ADR-170)
	boundAddr    atomic.Pointer[net.Addr]  // set via ListenerAddrFunc once Start's listener is bound; nil until then
	ready        chan struct{}
	started      atomic.Bool
	// lifecycleMu serializes the readiness commit in onBeforeServe with Shutdown.
	// stopping and httpServer stay atomic because Start and the lifecycle tests read
	// them outside this lock.
	lifecycleMu sync.Mutex
	stopping    atomic.Bool
	// testHookReadyCommit runs inside the readiness commit while lifecycleMu is held.
	// Only the lifecycle test sets it, to park a commit and prove Shutdown cannot
	// return while one is in flight.
	testHookReadyCommit func()
	// testHookListenerBound runs once the application listener binds, before the readiness
	// commit and outside lifecycleMu. Only the lifecycle test sets it, to land a Shutdown
	// between the bind and the commit.
	testHookListenerBound func()
	// testHookSideServing runs once a side listener is stored and serving, outside lifecycleMu.
	// Only the lifecycle test sets it, to land a Shutdown between two side listeners' stores.
	testHookSideServing func(l *sideListener)

	// probes is the probe listener (ADR-120). Its engine serves /health and /ready; it is
	// nil when the listener is disabled and the application engine serves the probes itself.
	probes *sideListener
	// appCheck is the probe listener's application-listener check, built in Start before
	// either bind; nil when the probe listener is disabled.
	appCheck *appListenerCheck
	// appCheckFlight shares one in-flight application-listener check across concurrent
	// probe /ready requests (ADR-120).
	appCheckFlight singleflight.Group

	// sys is the sys listener, on the probe listener's pattern (ADR-120). Its engine serves the
	// routes registered through SysRootGroup and SysModuleGroup; nil when it is disabled.
	sys *sideListener
	// sysRefusal is config.ServerConfig.CheckSysListener's verdict on the values sys.addr was
	// built from, judged once in newServer whatever the port; Start refuses with it before any
	// bind. sysPort is the sys port captured there, 0 when the config leaves the listener off.
	sysRefusal error
	sysPort    int

	// opts carries the programmatic extensions NewWithOptions received.
	opts Options
}

// probeMethods are the methods each probe answers.
var probeMethods = []string{http.MethodGet, http.MethodHead}

// serverOption adjusts a Server in newServer before its engines and routes are wired.
type serverOption func(*Server)

// withEphemeralProbeListener enables the probe listener on 127.0.0.1:0 while
// server.probes.port stays 0, so the Start-time collision rule does not judge it. Tests
// only: a consumer test that wants a probe listener binds a real free port.
func withEphemeralProbeListener() serverOption {
	return func(s *Server) { s.probes.addr = "127.0.0.1:0" }
}

// withEphemeralSysListener enables the sys listener on 127.0.0.1:0 while server.sys.port stays
// 0, so the Start-time rule does not judge it. Tests only: a consumer test that wants a sys
// listener binds a real free port.
func withEphemeralSysListener() serverOption {
	return func(s *Server) { s.sys.addr = "127.0.0.1:0" }
}

// hostPort joins a listener's bind address. It trims brackets first, so "::" and "[::]",
// both spellings the probe collision rule accepts, bind the same address.
func hostPort(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

// normalizeBasePath cannot use pathutil.NormalizePrefix because that helper
// collapses "/" to "" while buildFullPath treats "/" as a meaningful state
// distinct from the empty no-prefix case. Diverging on purpose.
func normalizeBasePath(basePath string) string {
	if basePath == "" {
		return ""
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	if len(basePath) > 1 {
		basePath = strings.TrimRight(basePath, "/")
	}
	return basePath
}

func normalizeRoutePath(route, defaultRoute string) string {
	if route == "" {
		route = defaultRoute
	}
	return pathutil.EnsureLeadingSlash(route)
}

// buildFullPath combines base path with route path
func (s *Server) buildFullPath(route string) string {
	return joinBasePath(s.basePath, route)
}

// joinBasePath combines a normalized base path with a route path; frameworkRoots uses it for
// the scheduler root, so the root and the route the scheduler registers share one rule.
func joinBasePath(basePath, route string) string {
	if basePath == "" || basePath == "/" {
		return route
	}

	// If route is just "/", don't append it to avoid double slashes
	if route == "/" {
		return basePath
	}

	return basePath + route
}

// trustedProxyOptions turns the configured server.trustedproxies CIDR ranges
// into echo TrustOptions, preserving echo's loopback/link-local/private
// defaults (dropping those would break every in-VPC deployment by keying
// every request on the load balancer's own address).
func trustedProxyOptions(trustedProxies []string, log logger.Logger) []echo.TrustOption {
	nets := vetTrustedProxies(trustedProxies, log)
	opts := make([]echo.TrustOption, 0, len(nets))
	for _, ipNet := range nets {
		opts = append(opts, echo.TrustIPRange(ipNet))
	}
	return opts
}

// vetTrustedProxies returns the server.trustedproxies ranges the server trusts. A nil
// log vets silently, so a second consumer of the same list (the subdomain tenant
// resolver) does not repeat the startup ERROR the first one logged.
//
// Every entry is re-vetted through config.ParseTrustedProxyCIDR — the same rule set
// startup validation applies — rather than parsed here, because the re-vet stays
// load-bearing for callers outside the app construction path — server.New or
// NewWithOptions called directly, or a pre-built server passed through app.Options —
// which never pass config.Validate (ADR-064 closed the NewWithConfig bypass). Without the re-vet, one
// `0.0.0.0/0` or host-bits entry would trust every hop and hand the extractor back
// the caller-authored left-most X-Forwarded-For value — the exact spoofing ADR-057
// closes. Skipping is the safe response because trust is purely additive, so
// dropping one can only narrow it, and the ERROR log makes it visible.
func vetTrustedProxies(trustedProxies []string, log logger.Logger) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(trustedProxies))
	for _, entry := range trustedProxies {
		ipNet, err := config.ParseTrustedProxyCIDR(entry)
		if err != nil {
			if log != nil {
				log.Error().Err(err).Str("cidr", entry).
					Msg("Ignoring invalid server.trustedproxies entry; its proxy will be treated as an untrusted client")
			}
			continue
		}
		nets = append(nets, ipNet)
	}

	// Per-entry vetting cannot see that a SET trusts everyone: ["0.0.0.0/1","128.0.0.0/1"]
	// is two properly-masked entries covering all of IPv4 between them. Trusting every
	// address hands the extractor back the caller-authored left-most X-Forwarded-For value,
	// which is the spoofing this re-vet exists to prevent, so the whole list is dropped
	// (ADR-080).
	for _, bits := range []int{net.IPv4len * 8, net.IPv6len * 8} {
		if config.CoversAddressFamily(nets, bits) {
			if log != nil {
				log.Error().Str("cidrs", strings.Join(trustedProxies, ",")).
					Msg("Ignoring server.trustedproxies entirely: the entries together trust every address, which would restore X-Forwarded-For spoofing")
			}
			return nil
		}
	}
	return nets
}

// New creates a new HTTP server instance with the given configuration and logger.
// It initializes Echo with middlewares, error handling, and health check endpoints.
// With server.probes.port set it also builds the probe listener's engine (ADR-120), and with
// server.sys.port set the sys listener's.
func New(cfg *config.Config, log logger.Logger) *Server {
	return newServer(cfg, log)
}

// NewWithOptions is New plus programmatic options; New(cfg, log) is
// NewWithOptions(cfg, log, Options{}).
func NewWithOptions(cfg *config.Config, log logger.Logger, opts Options) *Server {
	return newServer(cfg, log, withOptions(opts))
}

// withOptions installs the programmatic extensions NewWithOptions received.
func withOptions(opts Options) serverOption {
	return func(s *Server) { s.opts = opts }
}

func newServer(cfg *config.Config, log logger.Logger, opts ...serverOption) *Server {
	SetCaptureStackTraces(cfg.App.IsDevelopment())

	e := newEngine()
	e.HTTPErrorHandler = httpErrorHandler(cfg, log)

	// Derive RealIP() by walking X-Forwarded-For right-to-left and returning the
	// first untrusted hop, so the address that keys rate limits and appears in
	// access logs is not one the caller writes. Echo trusts loopback, link-local
	// and RFC1918 ranges by default, so a service behind an in-VPC load balancer
	// needs no configuration; server.trustedproxies adds ranges for a proxy that
	// sits on a public address. X-Real-IP is deliberately not honored — it is
	// caller-authored whenever the proxy does not overwrite it, and honoring it
	// would reopen the hole for deployments whose proxy strips XFF.
	// This discharges the trusted-proxy follow-up recorded in ADR-015 (see ADR-057).
	// The same trust decides Scheme(), which gates the Secure middleware's HSTS header:
	// X-Forwarded-Proto counts only from a peer the IP walk would also believe, so a
	// proxy on a public address needs the same server.trustedproxies entry for both.
	trust := trustedProxyOptions(cfg.Server.TrustedProxies, log)
	e.IPExtractor = echo.ExtractIPFromXFFHeader(trust...)
	e.SchemeExtractor = echo.ExtractSchemeFromHeaders(trust...)
	e.Validator = NewValidator()

	// Initialize server with path configuration
	basePath := normalizeBasePath(cfg.Server.Path.Base)
	healthRoute := normalizeRoutePath(cfg.Server.Path.Health, "/health")
	readyRoute := normalizeRoutePath(cfg.Server.Path.Ready, "/ready")

	s := &Server{
		echo:         e,
		cfg:          cfg,
		logger:       log,
		basePath:     basePath,
		healthRoute:  healthRoute,
		readyRoute:   readyRoute,
		readyHandler: nil,
		admission:    newRouteAdmission(),
		ready:        make(chan struct{}),
		probes: newSideListener(ListenerProbes, "Starting probe listener...",
			"Probe listener did not drain within its stop budget; closing it", sideStopTimeout),
		// Drained with the caller's Shutdown ctx: a sys request does real work.
		sys: newSideListener(ListenerSys, "Starting sys listener...",
			"Sys listener did not drain before the shutdown context ended; closing it", 0),
	}
	s.admission.engine = e
	s.admission.log = log
	if cfg.Server.Probes.Port > 0 {
		s.probes.addr = hostPort(cfg.Server.EffectiveProbeHost(), cfg.Server.Probes.Port)
	}
	// Judged with the address, so a later change to cfg moves neither the bind nor the verdict.
	s.sysRefusal = cfg.Server.CheckSysListener()
	if cfg.Server.Sys.Port > 0 {
		s.sysPort = cfg.Server.Sys.Port
		s.sys.addr = hostPort(cfg.Server.EffectiveSysHost(), s.sysPort)
	}
	for _, opt := range opts {
		opt(s)
	}

	// Compute full paths for probe endpoints before middleware setup
	healthPath := s.buildFullPath(healthRoute)
	readyPath := s.buildFullPath(readyRoute)

	// Setup middlewares with probe endpoint paths for tenant skipper. The OTel HTTP
	// middleware is registered only when observability is enabled (zero overhead when off).
	// An app.name the instrumentation cannot parse would panic inside it, so it is left
	// off and Start refuses with setupErr instead.
	observabilityEnabled := cfg.Bool("observability.enabled", false)
	if observabilityEnabled {
		s.setupErr = otelServerNameError(cfg.App.Name)
	}
	seat, seatErr := setupMiddlewares(e, log, cfg, observabilityEnabled && s.setupErr == nil, healthPath, readyPath,
		seatInputs{owned: s.admission.owns, checker: s.opts.TenantChecker})
	// Admission reserves the framework route roots the seat computed for its resolver (ADR-168),
	// and Start refuses a debug prefix that would cover the module routes.
	s.admission.seated, s.admission.frameworkRoots, s.admission.checker = seat.seated, seat.frameworkRoots, s.opts.TenantChecker
	s.setupErr = goerrors.Join(s.setupErr, seatErr, seat.rootsErr)
	// Under a resolver that may read the path the seat refuses every path tenant without a
	// check, so Start refuses instead of booting a server that answers 400 to all of them; one
	// served anyway (Echo() behind another listener) stays fail-closed (seatInputs.holds).
	if seat.checksPath {
		if s.opts.TenantChecker == nil {
			s.setupErr = goerrors.Join(s.setupErr, errNoTenantChecker)
		} else {
			s.setupErr = goerrors.Join(s.setupErr, vetExistence(s.opts.TenantChecker))
		}
		s.pathChecker = s.opts.TenantChecker
	}

	s.probes.build(func() *echo.Echo { return newProbeEngine(e, cfg, log, healthRoute, readyRoute) })
	s.sys.build(func() *echo.Echo { return newSysEngine(e, cfg, log) })

	s.RegisterReadyHandler(nil)
	s.registerProbeRoutes(healthPath, readyPath)

	log.Debug().
		Str("base_path", basePath).
		Str("health_path", healthPath).
		Str("ready_path", readyPath).
		Msg("Server paths configured")

	return s
}

// httpErrorHandler emits standardized APIResponse envelopes; both engines use it.
// Echo v5's Recover middleware wraps panics in middleware.PanicStackError; it logs
// them with structured zerolog fields before normal error handling.
func httpErrorHandler(cfg *config.Config, log logger.Logger) echo.HTTPErrorHandler {
	return func(c *echo.Context, err error) {
		var panicErr *middleware.PanicStackError
		if goerrors.As(err, &panicErr) {
			// SECURITY: debug-gate the panic cause the same way as the unhandled-5xx
			// path — a panicking driver/downstream error can embed PII/PCI, and the
			// SensitiveDataFilter masks by field name, not message content. The line is
			// correlated (correlateLine), so a handler panic joins its access line and span.
			lc := correlateLine(c)
			appendErrorDetail(
				lc.stamp(log.Error().Bytes("stack", panicErr.Stack)),
				panicErr.Unwrap(), cfg.App.Debug,
			).Msg("Panic recovered")
		}
		customErrorHandler(c, err, cfg, log)
	}
}

// newProbeEngine builds the probe listener's engine (ADR-120). It shares the application
// engine's error handler, its client-IP extractor so the probe access log resolves
// client.address by the same trusted-proxy walk, and its scheme extractor so the probe
// chain's HSTS header trusts the same proxies; it gets its own minimal chain.
func newProbeEngine(app *echo.Echo, cfg *config.Config, log logger.Logger, healthRoute, readyRoute string) *echo.Echo {
	pe := newSideEngine(app)
	setupProbeMiddlewares(pe, log, cfg, healthRoute, readyRoute)
	return pe
}

// newSysEngine builds the sys listener's engine: newSideEngine's sharing, plus the application
// engine's validator, which its typed handlers call, and its own chain (setupSysMiddlewares).
// Its client IP and scheme come from the connection instead of the shared extractors: every sys
// peer is loopback, which those extractors trust, so any local caller could write the access
// line's client.address with X-Forwarded-For, or have a plain-HTTP answer carry
// Strict-Transport-Security with X-Forwarded-Proto. The access decisions on its routes read
// neither; they call ClientIP with their own trusted-proxy lists.
func newSysEngine(app *echo.Echo, cfg *config.Config, log logger.Logger) *echo.Echo {
	se := newSideEngine(app)
	se.IPExtractor = echo.ExtractIPDirect()
	se.SchemeExtractor = echo.ExtractSchemeDirect()
	se.Validator = app.Validator
	setupSysMiddlewares(se, log, cfg)
	return se
}

// newSideEngine builds a side listener's engine sharing the application engine's error handler,
// client-IP extractor and scheme extractor.
func newSideEngine(app *echo.Echo) *echo.Echo {
	se := newEngine()
	se.HTTPErrorHandler = app.HTTPErrorHandler
	se.IPExtractor = app.IPExtractor
	se.SchemeExtractor = app.SchemeExtractor
	return se
}

// registerProbeRoutes wires /health and /ready. They register directly on the engine
// (not through a routeGroup), so they are admitted explicitly, and first, so a
// module claiming a probe path is the refused duplicate like any other collision. The
// route table lists them like any other route. The reservation at <base><path> holds whatever
// server.probes.port says, so flipping it never changes which module routes are legal;
// with the probe listener enabled the application engine answers 404 there, and the
// probe engine serves the probes at their unprefixed paths. Then the route table lists
// the probe listener's routes, not the reservation.
func (s *Server) registerProbeRoutes(healthPath, readyPath string) {
	s.admission.probePaths = []string{healthPath, readyPath}
	probes := []struct {
		path, route, name     string
		handler, probeHandler echo.HandlerFunc
	}{
		{healthPath, s.healthRoute, "healthCheck", s.healthCheck, s.healthCheck},
		{readyPath, s.readyRoute, "dispatchReady", s.dispatchReady, s.dispatchProbeReady},
	}
	for _, p := range probes {
		reg := RouteRegistrant{HandlerName: p.name, Package: serverPackagePath}
		for _, method := range probeMethods {
			route := admittedRoute{Method: method, Path: p.path}
			var add func()
			if s.probes.echo == nil {
				route.Descriptor = modellessDescriptor(method, p.path, reg)
				add = func() { s.echo.Add(method, p.path, p.handler) }
			} else {
				route.Descriptor = probeListenerDescriptor(method, p.route, reg)
				add = func() {
					s.echo.Add(method, p.path, reservedRoute)
					s.probes.echo.Add(method, p.route, p.probeHandler)
				}
			}
			s.admission.admit(route, add)
		}
	}
}

// reservedRoute holds, on the application engine, a path a side listener serves: a probe's
// <base><path> for each probe method, or a sys route's application-listener path for every
// method no route registers there (routeGroup.addAdmitted). It answers 404 through the error
// handler. Echo matches the more specific route node first, so a module's /:id or /* under
// the base never serves a reserved path, static or holding a parameter.
func reservedRoute(*echo.Context) error {
	return echo.ErrNotFound
}

// ModuleGroup returns a route registrar with the base path applied for module route
// registration. If no base path is configured, it returns a registrar with empty prefix.
func (s *Server) ModuleGroup() RouteRegistrar {
	if s.basePath == "" || s.basePath == "/" {
		return newAdmittingRouteGroup(s.echo.Group(""), "", s.cfg, s.admission)
	}
	return newAdmittingRouteGroup(s.echo.Group(s.basePath), s.basePath, s.cfg, s.admission)
}

// RootGroup returns a route registrar rooted at the engine with NO base path applied. It
// is the registration surface for framework-internal endpoints that must sit at the URL
// root regardless of server.path.base — e.g. the debug/system endpoints. It replaces the
// former Echo() accessor for that internal need without exposing the engine.
func (s *Server) RootGroup() RouteRegistrar {
	return newAdmittingRouteGroup(s.echo.Group(""), "", s.cfg, s.admission)
}

// SysRootGroup returns the sys listener's counterpart of RootGroup: a registrar rooted at the
// sys engine with no base path applied. A route registered at path P through it, or a Group
// below it, is served at P on the sys listener only, with the group's middleware; the
// application listener answers 404 at P for every method no route claims there, without the
// middleware of an application group covering P (routeGroup.addAdmitted), and P is admitted
// exactly as RootGroup would admit it.
// It returns nil when the sys listener is disabled.
func (s *Server) SysRootGroup() RouteRegistrar {
	return s.sysRegistrar("")
}

// SysModuleGroup returns the sys listener's counterpart of ModuleGroup: a registrar rooted at
// the sys engine with no base path applied. A route registered at path P through it, or a Group
// below it, is served at P on the sys listener only, with the group's middleware; the
// application listener answers 404 at <base>P for every method no route claims there, without
// the middleware of an application group covering it (routeGroup.addAdmitted), and <base>P is
// admitted exactly as ModuleGroup would admit it. It returns nil when the sys listener is disabled.
func (s *Server) SysModuleGroup() RouteRegistrar {
	return s.sysRegistrar(s.basePath)
}

// sysRegistrar returns a registrar on the sys engine whose routes reserve their path under base
// on the application engine (sysScope), or nil when the sys listener is disabled.
//
// Both sys registrars mount at the sys engine's root, so two middleware-bearing groups at one
// sys prefix (the debug endpoints and the scheduler API, both /_sys by default) register echo's
// group catch-alls on one node: a matched route runs its own group's middleware, while an
// unmatched path under that prefix runs the later group's and answers 404. The same holds on the
// application engine today when the base path is empty.
func (s *Server) sysRegistrar(base string) RouteRegistrar {
	if s.sys.echo == nil {
		return nil
	}
	rg := newAdmittingRouteGroup(s.sys.echo.Group(""), base, s.cfg, s.admission)
	rg.sys = &sysScope{base: rg.prefix}
	return rg
}

// RouteConflicts returns every registration this server's registrars refused (RouteConflict.Reason
// says why), in registration order. Empty when there are none. After Start every registration
// panics instead and is never recorded (ErrRegistrationAfterStart, ADR-179).
func (s *Server) RouteConflicts() []RouteConflict {
	return s.admission.snapshot()
}

// RegisterReadyHandler overrides the readiness endpoint handler with a go-bricks Handler.
// Passing nil restores the default handler. The handler is adapted to the engine once here.
func (s *Server) RegisterReadyHandler(handler Handler) {
	s.readyMu.Lock()
	defer s.readyMu.Unlock()
	if handler == nil {
		s.readyHandler = s.readyCheck
	} else {
		s.readyHandler = adaptHandler(handler, s.cfg, s.logger)
	}
}

// dispatchReady executes the currently registered ready handler. Once Shutdown sets the
// stopping latch it answers 503 instead and never calls the handler.
func (s *Server) dispatchReady(c *echo.Context) error {
	if s.stopping.Load() {
		return notReady(c)
	}
	s.readyMu.RLock()
	handler := s.readyHandler
	s.readyMu.RUnlock()
	return handler(c)
}

// dispatchProbeReady serves /ready on the probe listener, gating in order: the stopping
// latch; ReadyCh, since that listener binds before the application listener serves; then
// the application-listener check. Only then does it defer to dispatchReady. The latch
// comes first so a probe during the drain answers 503 without judging a listener that is
// closing on purpose, and a failed check re-reads it: a Shutdown that latched after the
// first read closed that listener on purpose, so no WARN. Nor does a failed check whose
// probe request's own context is done, as when the prober's timeout expires mid-check:
// that failure judges the abandoned probe, not the listener.
func (s *Server) dispatchProbeReady(c *echo.Context) error {
	if s.stopping.Load() {
		return notReady(c)
	}
	select {
	case <-s.ready:
	default:
		return notReady(c)
	}
	ctx := c.Request().Context()
	if err := s.checkApplicationListener(ctx); err != nil {
		if !s.stopping.Load() && !goerrors.Is(ctx.Err(), context.Canceled) {
			s.logger.Warn().Err(err).Msg("Application listener unresponsive")
		}
		return notReady(c)
	}
	return s.dispatchReady(c)
}

// notReady writes the /ready gates' 503 verdict.
func notReady(c *echo.Context) error {
	return c.JSON(http.StatusServiceUnavailable, map[string]string{
		fieldStatus: statusNotReady,
	})
}

// ErrServerAlreadyStarted is returned by every Start on a Server after the first,
// including after Shutdown.
var ErrServerAlreadyStarted = goerrors.New("server: Start called more than once")

// Start starts the HTTP server and begins accepting requests.
// It blocks until the server is shut down or encounters an error.
// A Server is single-use: any later Start, including after Shutdown, returns
// ErrServerAlreadyStarted without binding, and Shutdown resets neither
// BoundAddr nor ReadyCh. Shutdown called before the first Start makes that
// Start return http.ErrServerClosed without binding or serving.
//
// With the probe listener enabled it binds and serves first, then the sys listener when that
// is enabled; a side listener's bind failure returns before the application listener binds,
// closing any side listener already serving, and a failure to start the application listener
// closes both before Start returns, unless Shutdown vetoed that start: Shutdown then stops them. A TLS leaf the probe listener's
// application-listener check cannot pin (no SAN) or verify against that pin (no serverAuth
// use, outside its validity period) refuses Start before either bind.
//
// A refused route registration recorded on this server (RouteConflicts) refuses Start
// before either bind with a *DuplicateRouteError, which matches ErrDuplicateRoute. Global
// middleware installed beside a tenant-owned route family refuses Start before either bind
// with an error matching ErrTenantFamilyWithGlobalMiddleware (ADR-164).
//
// Start seals registration first, whether or not it goes on to serve: both checks read one
// state, and every later route, Group, Use or installing RegisterGlobalMiddleware panics
// with an error matching ErrRegistrationAfterStart (ADR-179).
//
// With observability enabled, an app.name the HTTP instrumentation cannot use as its
// host[:port] server name refuses Start before either bind (ADR-132).
func (s *Server) Start() error {
	if !s.started.CompareAndSwap(false, true) {
		return ErrServerAlreadyStarted
	}
	tlsCfg, err := s.sealAndCheck()
	if err == nil && s.probes.echo != nil {
		// Every probe check runs before any listener binds (ADR-120).
		err = s.vetProbeStart(tlsCfg)
	}
	if err != nil {
		// No listener bound, so no Serve goroutine will close the channels.
		s.closeSideErrs()
		return err
	}
	addr := hostPort(s.cfg.Server.Host, s.cfg.Server.Port)

	closeSides, err := s.startSideListeners()
	if err != nil {
		return err
	}

	logPathRendering(s.logger, listenerApplication)
	logPathTenantCheck(s.logger, s.pathChecker)
	s.logger.Info().
		Str("service", s.cfg.App.Name).
		Str("version", s.cfg.App.Version).
		Str("env", s.cfg.App.Env).
		Str("port", strconv.Itoa(s.cfg.Server.Port)).
		Str("address", addr).
		Bool("tls", s.cfg.Server.TLS.Enabled).
		Msg("Starting server...")

	sc := echo.StartConfig{
		Address:          addr,
		HideBanner:       true,
		HidePort:         true,
		TLSConfig:        tlsCfg,
		ListenerAddrFunc: s.onListenerBound,
		BeforeServeFunc:  s.onBeforeServe,
	}

	// Echo returns nil only after a graceful Shutdown, which owns the side listeners'
	// stop from then on.
	if err := sc.Start(context.Background(), s.echo); err != nil {
		// A latched Shutdown owns the side listeners: the lifecycleMu section that latched
		// stopping loaded every one startSideListener stored, all of them stored before this
		// start, and a store after the latch was vetoed there, so none is left serving. Closing
		// them here would sever a sys request that Shutdown is draining.
		s.closeUnlessStopping(closeSides)
		return err
	}
	return nil
}

// sealAndCheck seals registration and runs every Start refusal that precedes a bind, in
// order: a Shutdown that already latched, a construction-time error, a refused route
// registration, global middleware beside a tenant-owned family, the sys listener's rule as
// newServer judged it, the captured sys port against the live server.port and
// server.probes.port, and the TLS config, which it returns.
func (s *Server) sealAndCheck() (*tls.Config, error) {
	sealed := s.admission.seal()
	if s.stopping.Load() {
		return nil, http.ErrServerClosed
	}
	if s.setupErr != nil {
		return nil, s.setupErr
	}
	if err := duplicateRouteError(sealed.conflicts); err != nil {
		return nil, err
	}
	if err := tenantFamilyGlobalMiddlewareError(sealed); err != nil {
		return nil, err
	}
	if s.sysRefusal != nil {
		return nil, s.sysRefusal
	}
	if err := s.cfg.Server.CheckSysPortCollision(s.sysPort); err != nil {
		return nil, err
	}
	return s.serverTLSConfig()
}

// serverTLSConfig builds the application listener's TLS config, or nil when TLS is off.
func (s *Server) serverTLSConfig() (*tls.Config, error) {
	if s.cfg.Server.TLS.Enabled {
		tlsCfg, err := buildServerTLSConfig(&s.cfg.Server.TLS)
		if err != nil {
			return nil, err
		}
		if err := attachLeafHook(tlsCfg, s.cfg.Server.TLS.ClientAuth, s.opts.TLSVerifyPeerCertificate); err != nil {
			return nil, err
		}
		return tlsCfg, nil
	}
	// A hook with TLS off WARNs (a staged flip is legitimate); with TLS on and no
	// verifying policy it errors in attachLeafHook, where it would guard nothing.
	if s.opts.TLSVerifyPeerCertificate != nil {
		s.logger.Warn().
			Str("field", "server.tls.enabled").
			Msg(inertLeafHookWarnMsg)
	}
	if hasStagedServerTLSMaterial(&s.cfg.Server.TLS) {
		// Fail-open is deliberate — staging material ahead of a flip is a
		// legitimate rollout step — but a mistyped SERVER_TLS_ENABLED that
		// leaves full material configured and serves plaintext must never be
		// silent.
		s.logger.Warn().
			Str("field", "server.tls.enabled").
			Msg("server.tls material is configured but server.tls.enabled is false; serving plaintext")
	}
	return nil, nil
}

// buildAppListenerCheck builds the probe listener's application-listener check from the
// application listener's TLS config. A TLS leaf it cannot pin refuses Start before either
// bind.
func (s *Server) buildAppListenerCheck(tlsCfg *tls.Config) error {
	check, err := newAppListenerCheck(s.cfg.Server.Host, s.buildFullPath(s.readyRoute), tlsCfg)
	if err != nil {
		return err
	}
	s.appCheck = check
	return nil
}

// vetProbeStart runs the probe listener's Start checks from tlsCfg, the application listener's
// TLS config: the collision re-check, the require-verify refusal and building the
// application-listener check. Start runs it before any bind; the check is stored before the
// probe Serve goroutine starts, which publishes it to probe handlers.
func (s *Server) vetProbeStart(tlsCfg *tls.Config) error {
	if collision := s.cfg.Server.CheckProbeCollision(); collision != nil {
		return collision
	}
	// The check presents no client certificate: under require-verify it could never
	// pass, while verify lets its certless handshake complete (ADR-130).
	if tlsCfg != nil && tlsCfg.ClientAuth == tls.RequireAndVerifyClientCert {
		return config.ProbesRequireVerifyError()
	}
	return s.buildAppListenerCheck(tlsCfg)
}

// listenerApplication names the application listener on the [server.paths] line; the probe
// and sys listeners are ListenerProbes and ListenerSys, the names every other startup line uses.
const listenerApplication = "application"

// pathRenderingRule names the inbound-path rule of ADR-167 on the [server.paths] line.
const pathRenderingRule = "masked_route_template"

// logPathRendering states, once per engine as its listener starts, the rule every framework
// inbound path sink on that listener follows (ADR-167): the access line's url.path and
// message, the span's url.path and every framework WARN and ERROR path print the matched
// route template with each parameter and the wildcard tail as the token, never request bytes.
func logPathRendering(l logger.Logger, listener string) {
	l.Info().
		Str("log.type", "action"). // Mark as action log for dual-mode routing
		Msgf("[server.paths] inbound paths render from the matched route template "+
			"rule=%s listener=%s token=%s unmatched=%s",
			pathRenderingRule, listener, maskToken, maskToken)
}

// errNoTenantChecker refuses Start for a server whose tenant seat may read the tenant from the
// request path but has no server.Options.TenantChecker to ask about it (ADR-170).
var errNoTenantChecker = goerrors.New("server: multitenant.resolver may read the tenant from the request path " +
	"but server.Options.TenantChecker is nil, so every path tenant would answer 400: set it, or build the " +
	"server through the App with a resource source that implements HasTenant (ADR-170)")

// vetExistence refuses a check that cannot answer: a nil pointer (a nil *config.TenantStore
// answers false for every id, so it would refuse every path tenant), or one whose HasTenant("")
// panics or answers true. It runs once, at construction, never on the request path, and renders
// a panic by type only (ADR-081).
func vetExistence(exists multitenant.TenantChecker) (err error) {
	if v := reflect.ValueOf(exists); v.Kind() == reflect.Pointer && v.IsNil() {
		return fmt.Errorf("tenant existence check %T is a nil pointer (ADR-171)", exists)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tenant existence check %T panicked on HasTenant(\"\") (panic type: %T) (ADR-171)", exists, r)
		}
	}()
	if exists.HasTenant("") {
		return fmt.Errorf("tenant existence check %T answers true for the empty tenant id (ADR-171)", exists)
	}
	return nil
}

// logPathTenantCheck states, once as the application listener starts, that the tenant seat
// writes a path-read tenant only when checker holds it (ADR-170), naming the store's type and,
// for the built-in *config.TenantStore, how many tenants it holds. A nil checker (a seat that
// reads no path, or none at all) writes no line.
func logPathTenantCheck(l logger.Logger, checker multitenant.TenantChecker) {
	if checker == nil {
		return
	}
	msg := fmt.Sprintf("[server.tenant] a tenant read from the request path is written only when "+
		"the tenant store holds it (ADR-170) store=%T", checker)
	if store, ok := checker.(*config.TenantStore); ok && store != nil {
		msg += " tenants=" + strconv.Itoa(heldTenantCount(store))
	}
	l.Info().
		Str("log.type", "action"). // Mark as action log for dual-mode routing
		Msg(msg)
}

// heldTenantCount counts the ids store's HasTenant answers true for: every key but "" and a
// config.NamedDatabasePrefix key.
func heldTenantCount(store *config.TenantStore) int {
	n := 0
	for id := range store.Tenants() {
		if store.HasTenant(id) {
			n++
		}
	}
	return n
}

func (s *Server) onListenerBound(addr net.Addr) {
	s.boundAddr.Store(&addr)
	if s.testHookListenerBound != nil {
		s.testHookListenerBound()
	}
}

// onBeforeServe applies the timeouts StartConfig lacks and stores srv before
// closing ready. If Shutdown already set the stopping latch, it returns
// http.ErrServerClosed without closing ready so echo closes the listener and
// Start returns that sentinel. Shutdown never clears httpServer, so ready
// closes once, and only when the server is actually serving.
//
// Storing srv, reading the latch and closing ready are one critical section
// under lifecycleMu, so a Shutdown cannot land between the latch read and the
// close and shut down a server this callback is about to report ready. The
// ordering the lock still allows — Shutdown running after the commit but before
// echo calls Serve — is indistinguishable from a Shutdown issued the instant
// after readiness, and is an ordinary graceful stop rather than a false
// readiness.
func (s *Server) onBeforeServe(srv *http.Server) error {
	applyServerTimeouts(srv, s.cfg.Server.Timeout)

	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	first := s.httpServer.Swap(srv) == nil
	if s.stopping.Load() {
		return http.ErrServerClosed
	}
	if s.testHookReadyCommit != nil {
		s.testHookReadyCommit()
	}
	if first {
		close(s.ready)
	}
	return nil
}

// applyServerTimeouts applies server.timeout.* to either listener's *http.Server.
// ReadHeaderTimeout follows Read.
func applyServerTimeouts(srv *http.Server, t config.TimeoutConfig) {
	srv.ReadTimeout = t.Read
	srv.WriteTimeout = t.Write
	srv.IdleTimeout = t.Idle
	srv.ReadHeaderTimeout = t.Read
}

// Shutdown gracefully shuts down the HTTP server with the given context.
// It waits for existing connections to finish within the context timeout.
// A Shutdown issued before Start makes the later Start return
// http.ErrServerClosed without binding. A Shutdown issued after the listener
// binds but before the serve callback stores the *http.Server is observed by
// that callback, which then refuses to serve. Setting the latch and reading the
// stored server share onBeforeServe's critical section, so Shutdown never
// returns while a readiness commit is in flight and ReadyCh never closes after
// Shutdown returned.
//
// The sys listener drains within ctx concurrently with the application listener, so both stop
// accepting at once and each gets the whole deadline. The probe listener stops last, after both
// and whatever the application drain returned, so /ready answers 503 rather than refusing
// connections throughout (ADR-120); it gets its own budget, detached from ctx. A side listener
// that overruns is closed with a WARN, and that alone is not an error. Upgraded connections
// (AddUpgrade) drain within ctx beside the application listener, because net/http no longer
// tracks them; one that does not finish in time is an error. No goroutine Shutdown starts
// outlives it.
func (s *Server) Shutdown(ctx context.Context) error {
	sides := s.sideListeners()
	serving := make([]*sideServer, len(sides))
	s.lifecycleMu.Lock()
	s.stopping.Store(true)
	srv := s.httpServer.Load()
	for i, l := range sides {
		serving[i] = l.serving.Load()
	}
	s.lifecycleMu.Unlock()

	// The drains run outside lifecycleMu: they block until connections finish, and holding
	// the lock there would stall a concurrent serve callback for their duration.
	sideErrs := make([]error, len(sides))
	var wg sync.WaitGroup
	for i, l := range sides {
		if l.drainsWithCaller() {
			wg.Go(func() { sideErrs[i] = s.stopSideListener(ctx, l, serving[i]) })
		}
	}
	var hubErr error
	wg.Go(func() { hubErr = s.admission.drainHub(ctx) })
	err := drainApplication(ctx, srv)
	wg.Wait()
	if hubErr != nil {
		err = goerrors.Join(err, hubErr)
	}
	for i := len(sides) - 1; i >= 0; i-- {
		if !sides[i].drainsWithCaller() {
			sideErrs[i] = s.stopSideListener(ctx, sides[i], serving[i])
		}
		if sideErrs[i] != nil {
			err = goerrors.Join(err, sideErrs[i])
		}
	}
	return err
}

// drainApplication shuts srv, the application listener's stored server, down within ctx; nil
// when it never served. In v5 Echo has no Shutdown method, so the http.Server is shut down
// directly.
func drainApplication(ctx context.Context, srv *http.Server) error {
	if srv == nil {
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil && !goerrors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// BoundAddr returns the address Start's listener bound (the port the OS picked
// when Server.Port is 0, TLS included), or nil before it first binds. It never
// blocks.
func (s *Server) BoundAddr() net.Addr {
	if addr := s.boundAddr.Load(); addr != nil {
		return *addr
	}
	return nil
}

// ProbeBoundAddr returns the address the probe listener bound, or nil before it binds
// or when it is disabled. It never blocks.
func (s *Server) ProbeBoundAddr() net.Addr {
	return s.probes.boundAddr()
}

// ProbeErrors reports the probe listener's serve error: at most one, never
// http.ErrServerClosed. It is non-nil from New and closed exactly once — at New when the
// listener is disabled, when Start returns without binding it, or when its Serve goroutine
// exits.
func (s *Server) ProbeErrors() <-chan error {
	return s.probes.errs
}

// SysBoundAddr returns the address the sys listener bound, or nil before it binds or when it
// is disabled. It never blocks.
func (s *Server) SysBoundAddr() net.Addr {
	return s.sys.boundAddr()
}

// SysErrors reports the sys listener's serve error: at most one, never http.ErrServerClosed.
// It is non-nil from New and closed exactly once — at New when the listener is disabled, when
// Start returns without binding it, or when its Serve goroutine exits.
func (s *Server) SysErrors() <-chan error {
	return s.sys.errs
}

// ReadyCh returns a channel closed once Start first serves. It closes after the
// *http.Server is stored and the stopping latch is clear, never when the
// listener binds and never when Shutdown vetoes the start. If Start fails or is
// vetoed before serving it never closes, so select on Start's error as well.
func (s *Server) ReadyCh() <-chan struct{} {
	return s.ready
}

// healthCheck is the default health probe handler.
func (s *Server) healthCheck(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{
		fieldStatus: statusOK,
	})
}

// readyCheck is the default readiness probe handler.
func (s *Server) readyCheck(c *echo.Context) error {
	// App overrides this via RegisterReadyHandler with a probe-driven readiness check
	// (DB, messaging, etc.); see app/lifecycle.go's App.readyCheck. This handler remains
	// the fallback when no override is registered, and answers the same verdict-only body
	// as the override and as notReady (ADR-120).
	return c.JSON(http.StatusOK, map[string]string{
		fieldStatus: statusReady,
	})
}

// customErrorHandler is a centralized error handler that formats errors
// into standardized APIResponse envelopes based on error type and server configuration.
// handlerWrapper.wrap leaves on the request context what the route needs here: the raw
// response flag, under which formatRawErrorResponse writes minimal JSON without the
// envelope, or a JOSE route's formatter, which seals the envelope once the request verified.
func customErrorHandler(c *echo.Context, err error, cfg *config.Config, log logger.Logger) {
	// SAFETY: Prevent double-writes if error handler is invoked multiple times.
	// This happens when a handler writes a response and then returns an error, or when a
	// middleware calls HTTPErrorHandler itself (Echo's RequestLogger with HandleError: true).
	// Matches Echo's default error handler behavior.
	if isResponseCommitted(c) {
		return
	}

	// Select formatter based on the route's wire shape (set early in handlerWrapper.wrap).
	// Before a JOSE request is verified its peer is unknown, so the standard envelope stands.
	formatter := errorFormatter(formatErrorResponse)
	if raw, ok := c.Get(rawResponseContextKey).(bool); ok && raw {
		formatter = formatRawErrorResponse
	} else if sealed, ok := c.Get(joseErrorFormatterContextKey).(errorFormatter); ok {
		formatter = sealed
	}

	apiErr := classifyError(err, c, cfg, log)
	_ = formatter(c, apiErr, cfg)
}

// The 500 body's message text. Production hides the internal wording; debug
// keeps it. They are constants, and internalErrorMessage is the single reader,
// because the panic guard outside Echo's Recover renders its own 500 without
// passing through classifyError — and a caller must not be able to tell which
// recovery layer caught the panic from the message it gets back.
const (
	msgInternalErrorDebug = "Internal server error"
	msgInternalErrorProd  = "An error occurred while processing your request"
)

// internalErrorMessage returns the 500 message this deployment's posture allows.
func internalErrorMessage(cfg *config.Config) string {
	if cfg.App.Debug {
		return msgInternalErrorDebug
	}
	return msgInternalErrorProd
}

// errorClass is the one classification of a handler error: the status the error handler
// answers with, which the access line logs too (#2213), and what builds the response.
type errorClass struct {
	status int       // always a status the wire can carry (isWireStatus)
	apiErr IAPIError // set by the IAPIError arm: the response as-is
	msg    string    // the echo and fallback arms' message
	arm    errorArm  // the arms whose response classifyError builds itself
}

// errorArm names the deadline and unknown-tenant arms; their responses are built only by
// classifyError, so statusForError's path allocates none.
type errorArm uint8

const (
	armOther errorArm = iota
	armDeadline
	armUnknownTenant
)

// internalErrorClass is the 500 an error with no status the wire can carry gets.
var internalErrorClass = errorClass{status: http.StatusInternalServerError, msg: msgInternalErrorDebug}

// classifyErrorClass applies the arms in order: deadline 503, an IAPIError's own status, an
// unknown tenant 400, the status echo's own error types carry, else 500 (panics,
// context.Canceled and plain errors alike). A status the wire cannot carry, a typed-nil
// IAPIError included, falls back to 500, so log and wire both read 500. It reads with
// errors.AsType, whose target does not escape, so a request pays no allocation for it however
// many times it is classified (ADR-026).
func classifyErrorClass(err error) errorClass {
	if goerrors.Is(err, context.DeadlineExceeded) {
		return errorClass{status: http.StatusServiceUnavailable, arm: armDeadline}
	}
	if apiErr, ok := goerrors.AsType[apiErrorInChain](err); ok {
		if status := apiErrorStatus(apiErr); isWireStatus(status) {
			return errorClass{status: status, apiErr: apiErr}
		}
		return internalErrorClass
	}
	if goerrors.Is(err, multitenant.ErrUnknownTenant) {
		return errorClass{status: http.StatusBadRequest, arm: armUnknownTenant}
	}
	status, he := echoErrorStatus(err)
	class := errorClass{status: status, msg: msgInternalErrorDebug}
	if he != nil && he.Message != "" {
		class.msg = he.Message // in v5, HTTPError.Message is always a string
	} else if he == nil && status != 0 {
		class.msg = http.StatusText(status) // an httpError sentinel (ErrNotFound, ErrMethodNotAllowed, ...)
	}
	if !isWireStatus(status) {
		class.status = http.StatusInternalServerError
	}
	return class
}

// apiErrorInChain is an IAPIError as errors.AsType can look for one: every link of an error
// chain is an error, so it finds exactly what errors.As with an IAPIError target finds.
type apiErrorInChain interface {
	error
	IAPIError
}

// statusForError is the status the error handler answers err with on an uncommitted
// response; the request logger logs it for that case (#2213).
func statusForError(err error) int {
	return classifyErrorClass(err).status
}

// isWireStatus reports whether the error handler, or a JOSE response, can answer with status
// as written. A 1xx is informational, so net/http follows it with an implicit 200; 0 becomes
// echo's default 200; outside 100-999 net/http panics.
func isWireStatus(status int) bool {
	return status >= http.StatusOK && status <= 599
}

// apiErrorStatus reads a consumer IAPIError's status, or 0 when HTTPStatus panics: a typed-nil
// pointer returned as an error, the classic Go gotcha, must not take the access line down.
func apiErrorStatus(apiErr IAPIError) (status int) {
	defer func() {
		if recover() != nil {
			status = 0
		}
	}()
	return apiErr.HTTPStatus()
}

// echoErrorStatus reads the status echo's own error types carry: a wrapped *echo.HTTPError's
// code (returned too, for its message), else an echo status-coder sentinel's (ErrNotFound,
// ErrMethodNotAllowed, which are not *HTTPError in v5), else 0 — so a caller can tell an
// error that carries no status apart (the tenant policy's errorStatus).
func echoErrorStatus(err error) (int, *echo.HTTPError) {
	if he, ok := goerrors.AsType[*echo.HTTPError](err); ok {
		return he.Code, he
	}
	return echo.StatusCode(err), nil
}

// classifyError converts err into the IAPIError the error handler renders, from the one
// classification statusForError reads (classifyErrorClass), applying production
// sanitization and server-error logging.
func classifyError(err error, c *echo.Context, cfg *config.Config, log logger.Logger) IAPIError {
	class := classifyErrorClass(err)
	if class.arm == armDeadline {
		return NewServiceUnavailableError("Request processing timed out")
	}
	if class.apiErr != nil {
		// A type assertion, not its own errors.As, finds the unknown-tenant refusal.
		if unknownTenant, ok := class.apiErr.(*UnknownTenantError); ok {
			logUnknownTenantRefusal(unknownTenant, c, log, cfg.App.Debug)
		}
		return class.apiErr
	}
	if class.arm == armUnknownTenant {
		unknownTenant := NewUnknownTenantError(err)
		logUnknownTenantRefusal(unknownTenant, c, log, cfg.App.Debug)
		return unknownTenant
	}

	status, msg := class.status, class.msg

	// In non-debug (production) hide internal details for 500s
	if !cfg.App.Debug && status == http.StatusInternalServerError {
		msg = msgInternalErrorProd
	}

	if status >= http.StatusInternalServerError {
		// SECURITY: use the injected framework logger (not Echo's stock logger) so log
		// output is subject to the same lifecycle as the rest of the app. The
		// SensitiveDataFilter only masks by field name, not by message content, so it
		// cannot be trusted to scrub PII/PCI a driver error may embed (e.g. a
		// unique-constraint value). Mirror the response-body redaction above instead:
		// non-debug builds log the error type only, never the raw message; debug builds
		// keep full detail for troubleshooting. The debug branch writes through Err, so
		// FilterConfig.ErrorRedactor — the seam that CAN see message content — reaches
		// it (#1182), and Err applies the field-name filter as well, so marking `error`
		// sensitive still masks this line. The non-debug error_type goes through Str.
		logUnhandledError(log, c, err, cfg.App.Debug)
	}

	code := statusToErrorCode(status)
	base := NewBaseAPIError(code, msg, status)
	// SECURITY: the response body is the LESS trusted of the two error sinks, so it
	// shares the log sinks' app.debug gate and adds the development requirement on top
	// — the stricter of the two keys wins (#1140). Gating on the environment alone let
	// an operator who turned app.debug off in a dev environment silence the log while
	// the body kept shipping raw error detail to the caller. The IsDevelopment half
	// restates what devDetails' own render gate already requires, deliberately: this
	// site must be safe on its own, so neither gate is the sole one.
	if cfg.App.Debug && cfg.App.IsDevelopment() {
		_ = base.WithDetails("error", err.Error())
	}

	return base
}

// appendErrorDetail adds debug-gated error detail to a log event: the raw error
// message only in Debug builds, the error type otherwise. SECURITY: the
// SensitiveDataFilter masks by field name, not message content, so a raw error
// string (which can embed driver-supplied PII/PCI) must never be logged in
// production. Shared by the panic-recovery and unhandled-5xx log paths.
//
// The debug branch goes through Err rather than Str because FilterConfig.ErrorRedactor
// — the one seam that sees error CONTENT — runs at Err and nowhere else (#1168). Writing
// the message with Str put these two sites outside the reach of a redactor an operator
// wired up to scrub driver-supplied PII, which is the one thing field-name masking
// cannot do (#1182). The field name is unchanged: zerolog's Err writes under
// zerolog.ErrorFieldName, which is "error", and so does the redacted path.
//
// Field-name masking is not lost in the move: Err applies the `error` needle the
// same way Str did, so an operator running log.sensitivefields: [error] keeps that
// masking here — and gains it at every other Err site, which never had it. The
// review of this change is what surfaced that gap; ErrorRedactor and the needle are
// now both live at this door, the mask winning when both are configured.
func appendErrorDetail(event logger.LogEvent, err error, debug bool) logger.LogEvent {
	if err == nil {
		return event
	}
	if debug {
		return event.Err(err)
	}
	return event.Str("error_type", fmt.Sprintf("%T", err))
}

// statusToErrorCode maps HTTP status codes to standardized error codes.
func statusToErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return errCodeBadRequest
	case http.StatusUnauthorized:
		return errCodeUnauthorized
	case http.StatusForbidden:
		return errCodeForbidden
	case http.StatusNotFound:
		return errCodeNotFound
	case http.StatusMethodNotAllowed:
		return errCodeMethodNotAllowed
	case http.StatusConflict:
		return errCodeConflict
	case http.StatusRequestEntityTooLarge:
		return errCodeBodyTooLarge
	case http.StatusTooManyRequests:
		return errCodeTooManyRequests
	case http.StatusServiceUnavailable:
		return errCodeServiceUnavailable
	default:
		return errCodeInternalError
	}
}
