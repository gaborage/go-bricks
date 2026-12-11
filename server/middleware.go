package server

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// setupMiddlewares configures and registers all framework HTTP middlewares on e, an engine
// newEngine built: CORS, logging, recovery, security headers, rate limiting and the rest.
// Outside tests only newServer, which server.New and server.NewWithOptions both reach,
// calls it (ADR-166). observabilityEnabled gates the OTel HTTP instrumentation
// middleware; healthPath and readyPath let the probe skipper bypass the probe endpoints.
// inputs is what only the tenant seat reads (seatInputs). It reports the tenant seat it
// installed (tenantSeat).
func setupMiddlewares(e *echo.Echo, log logger.Logger, cfg *config.Config, observabilityEnabled bool, healthPath, readyPath string, inputs seatInputs) (seat tenantSeat) {
	// MUST stay first — outermostRecoverEcho covers every middleware registered
	// below it (ADR-081 amendment 2026-08-28). Echo's Recover, further down,
	// only covers what is downstream of ITSELF, and the eight middlewares
	// between here and there used to unwind past Echo into net/http, which
	// printed the panic VALUE to stderr and dropped the connection (#1144).
	e.Use(outermostRecoverEcho(log, cfg))

	// Request ID — validates the inbound X-Request-ID and sets the response
	// header to either the validated value or a fresh UUID. Replaces Echo's
	// stock middleware.RequestID() which echoes the inbound header verbatim
	// without validation, exposing the framework to log poisoning and
	// CRLF-injection via attacker-controlled request IDs.
	e.Use(requestIDMiddlewareEcho())

	// OpenTelemetry instrumentation - creates spans AND metrics for HTTP requests
	// Skip health/ready probes to avoid noisy traces/metrics
	// IMPORTANT: We explicitly pass TracerProvider(otel.GetTracerProvider()) to capture
	// the global provider at middleware setup time. The middleware caches the tracer
	// provider when called, NOT at request time.
	//
	// MetricAttributes seeds from the library's default semconv attribute set and
	// then appends custom attributes (proxy-aware url.scheme, error.type). This
	// extends — rather than replaces — the standard HTTP server metric attributes.
	// Honor "zero overhead when disabled": when observability is off the global
	// tracer/meter providers are non-nil no-ops, so registering this middleware
	// would still build and discard span/metric attributes on every request.
	// Gate it on observabilityEnabled (RequestID/RequestEnrich below stay
	// unconditional so W3C trace propagation works regardless).
	// Shared probe skipper: health/ready requests bypass the observability and
	// identity-establishing middlewares below. Keyed on the matched route template, so the
	// exemption covers exactly the probe routes this server registered (see isProbeRequest).
	skipProbe := newProbeSkipper(healthPath, readyPath)

	if observabilityEnabled {
		useOTelMiddleware(e, cfg, skipProbe)
	}

	// Enrich the request context in a single Request.WithContext clone: trace ID +
	// W3C headers for outbound propagation, plus the per-request AMQP/DB operation
	// counters. Combines the standalone TraceContext + PerformanceStats middlewares
	// (which remain exported for callers that register them individually).
	e.Use(requestEnrichEcho())

	// CORS — pass cfg.App.Env so the policy honors the Koanf default of
	// EnvDevelopment (instead of falling back to os.Getenv which is empty
	// when the operator relies on config.yaml / framework defaults).
	e.Use(corsEchoWithLogger(cfg.Server.ResponseTime.Enabled, log, cfg.App.Env))

	// IP pre-guard rate limiting (runs before tenant resolution for attack prevention)
	if cfg.App.Rate.IPPreGuard.Enabled {
		e.Use(ipPreGuardEcho(cfg.App.Rate.IPPreGuard.Threshold, log))
	}

	seat = setupIdentityMiddlewares(e, log, cfg, skipProbe, inputs)

	// Logger middleware with zerolog
	e.Use(requestLoggerEcho(log, healthPath, readyPath))

	usePanicRecovery(e)

	e.Use(secureHeadersEcho())

	// Timeout - add a request-scoped deadline without swapping the response writer.
	// This prevents goroutine panics when the context is canceled mid-flight.
	e.Use(timeoutEcho(cfg.Server.Timeout.Middleware))

	// Body limit — configurable via server.bodylimit (bytes). config.normalizeServer
	// owns the default; this <=0 guard is a backstop for the callers that never run
	// config.Validate (see vetTrustedProxies for the same rationale). Note which way
	// it fails: echo compares `req.ContentLength > LimitBytes`, so BodyLimit(0) rejects
	// every request carrying a body and a negative rejects even empty ones. An
	// unvalidated 0 would take the service down, not uncap it — the guard converts that
	// outage into the documented default.
	bodyLimit := cfg.Server.BodyLimit
	if bodyLimit <= 0 {
		bodyLimit = config.DefaultBodyLimitBytes
	}
	e.Use(middleware.BodyLimit(bodyLimit))

	// Gzip — skip compressing tiny responses (the gzip header/overhead can exceed
	// the savings for small JSON); threshold is configurable via server.gzip.minlength.
	e.Use(middleware.GzipWithConfig(middleware.GzipConfig{
		Level:     5,
		MinLength: cfg.Server.Gzip.MinLength,
	}))

	// Rate limit
	e.Use(rateLimitEcho(cfg.App.Rate.Limit))

	// Timing — opt-in. The X-Response-Time header costs a per-response header
	// allocation (net/textproto.MIMEHeader.Set allocates a []string per Set) and
	// OTel provides richer latency telemetry, so it defaults off. Enable via
	// server.responsetime.enabled for local debugging or consumer compatibility.
	if cfg.Server.ResponseTime.Enabled {
		e.Use(timingEcho())
	}
	return seat
}

// otelServerNameError reports why name cannot be the instrumentation's ServerName.
// echo-otel/v5 parses it as host[:port] and panics in NewMiddlewareWithConfig when the
// parse fails or leaves no host, so newServer checks it first and Start returns this error
// instead (ADR-132). An empty name is skipped by the library and passes.
func otelServerNameError(name string) error {
	if name == "" {
		return nil
	}
	host, _, err := echootel.SplitAddress(name)
	if err != nil {
		return fmt.Errorf("app.name %q is not a valid host[:port] for the OpenTelemetry server.address: %w", name, err)
	}
	if host == "" {
		return fmt.Errorf("app.name %q is not a valid host[:port] for the OpenTelemetry server.address: it has no host", name)
	}
	return nil
}

// useOTelMiddleware registers the HTTP server instrumentation and, immediately inside it, a
// panic-value sanitizer. echo-otel/v5 recovers a panic from the chain below it, records
// "panic: <value>" as the span status description, and re-panics. Recover and its own
// sanitizer sit further in, so a panic in a middleware between the two (request enrich,
// CORS, IP pre-guard, tenant resolution, forwarded client cert, access log) would reach
// the span by value. The sanitizer here re-panics such a panic as its type alone first
// (ADR-081, ADR-132); a handler panic is already turned into an error by Recover. A returned
// error reaches the instrumentation by type alone (recordErrorsByType).
func useOTelMiddleware(e *echo.Echo, cfg *config.Config, skipProbe probeSkipper) {
	e.Use(recordErrorsByType(echootel.NewMiddlewareWithConfig(echootel.Config{
		ServerName:     cfg.App.Name,
		TracerProvider: otel.GetTracerProvider(),
		Skipper:        middleware.Skipper(skipProbe),
		MetricAttributes: func(c *echo.Context, v *echootel.Values) []attribute.KeyValue {
			// echo-otel treats a non-empty MetricAttributes return as a
			// REPLACEMENT for its default attribute set: Metrics.Record falls back to
			// v.MetricAttributes() only when the returned slice is empty. Seeding from
			// the defaults preserves the standard semconv metric attributes
			// (http.request.method, http.response.status_code, http.route, url.scheme,
			// network.protocol.*, error.type) that would otherwise be dropped, while
			// still letting us append custom attributes. server.address/server.port are
			// not among them: echo-otel/v5 leaves those Opt-In attributes off metrics,
			// and service.name already carries cfg.App.Name on every series (ADR-132).
			attrs := v.MetricAttributes()

			// Override url.scheme with a proxy-aware value. The library derives
			// url.scheme from r.TLS alone; c.Scheme() also honors X-Forwarded-Proto,
			// but only from a peer server.trustedproxies (or echo's private-range
			// default) trusts. Appended after the defaults so our value wins
			// attribute.Set's last-value-wins de-duplication (a duplicate url.scheme
			// key is harmless).
			attrs = append(attrs, attribute.String("url.scheme", c.Scheme()))

			// Add error.type for 4xx/5xx responses (status code as string per HTTP semconv).
			// echo-otel/v5 sets error.type itself only for a 5xx (a plain error's Go type
			// name otherwise); appended after the defaults, the status code wins on every
			// 4xx/5xx series, as before.
			if v.HTTPResponseStatusCode >= 400 {
				attrs = append(attrs, attribute.String("error.type", strconv.Itoa(v.HTTPResponseStatusCode)))
			}

			return attrs
		},
		SpanStartAttributes: spanStartAttributes,
	})))
	e.Use(sanitizePanicValue())
}

// recordErrorsByType wraps the HTTP server instrumentation so the error it records is
// framework-authored (ADR-083). echo-otel writes err.Error() into the span status description
// on a 5xx, and a handler's error text is consumer-authored: the instrumentation is handed the
// error as spanTypeError instead, and the chain outside it gets the original back, so the error
// handler, the logs and the response see what they saw before.
func recordErrorsByType(instrumentation echo.MiddlewareFunc) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		instrumented := instrumentation(func(c *echo.Context) error {
			if err := next(c); err != nil {
				return &spanTypeError{err: err}
			}
			return nil
		})
		return func(c *echo.Context) error {
			err := instrumented(c)
			if typed, ok := errors.AsType[*spanTypeError](err); ok {
				return typed.err
			}
			return err
		}
	}
}

// spanTypeError is a handler error as the instrumentation sees it. Its text is the error's Go
// type, the outer %T as observability.RecordErrorByType spells it (reflect's cached name, no
// allocation). Unwrap keeps the original
// classifiable, so echo-otel still resolves the response status from it and still finds a
// Recover PanicStackError (a panic keeps its span shape). ErrorType keeps error.type what
// echo-otel reports for the original rather than naming this wrapper.
type spanTypeError struct{ err error }

func (e *spanTypeError) Error() string { return reflect.TypeOf(e.err).String() }

func (e *spanTypeError) Unwrap() error { return e.err }

// ErrorType is echo-otel's own error.type for the original error: with no status in play,
// echootel.ErrorType reports the error's type exactly as it would for the unwrapped error.
func (e *spanTypeError) ErrorType() string { return echootel.ErrorType(0, e.err) }

// spanStartAttributes adjusts the incoming-request span's start attributes: url.path through
// overrideSpanURLPath, and http.request.method_original dropped when echo-otel rendered
// http.request.method as otherMethod, so the span's cardinality never follows a caller-chosen
// method token. A case variant of a known method keeps its original, a bounded set. Omitted
// rather than rewritten: an attribute named "original" holding `_OTHER` would be wrong data.
func spanStartAttributes(c *echo.Context, v *echootel.Values, attrs []attribute.KeyValue) []attribute.KeyValue {
	attrs = overrideSpanURLPath(c, v, attrs)
	if v.HTTPMethod == otherMethod {
		attrs = slices.DeleteFunc(attrs, func(a attribute.KeyValue) bool {
			return a.Key == semconv.HTTPRequestMethodOriginalKey
		})
	}
	return attrs
}

// overrideSpanURLPath rewrites the incoming-request span's url.path to the matched template
// with each parameter value and the wildcard tail masked (maskedPath) — the same value the
// access log records. The library fills url.path from r.URL.Path (echo-otel extractor.go),
// caller-written bytes, so a PAN in a path segment would otherwise reach the span (#2212). The
// CORS preflight span is this span, so it renders the same way.
//
// Replaced in place rather than appended. The duplicate url.scheme in MetricAttributes above is
// safe because the metric path resolves its attributes through attribute.NewSet; a duplicate
// span-start attribute would instead rest on the trace SDK de-duplicating what it was handed,
// which is an implementation detail and not a documented guarantee. The library emits the
// attribute only for a non-empty path, so finding no url.path here means there is nothing to
// override.
//
// A named function, not a closure in setupMiddlewares: the loop pushes that function past the
// gocognit ceiling (make lint).
func overrideSpanURLPath(c *echo.Context, _ *echootel.Values, attrs []attribute.KeyValue) []attribute.KeyValue {
	for i := range attrs {
		if attrs[i].Key == semconv.URLPathKey {
			attrs[i].Value = attribute.StringValue(maskedPath(c))
			break
		}
	}
	return attrs
}

// setupProbeMiddlewares registers the probe listener's chain (ADR-120): the application
// chain's outermost recover, request ID, request logger, Recover + sanitizePanicValue,
// Secure headers and middleware timeout, in the same order. Nothing that limits,
// identifies or reshapes a request joins it — no rate limiter or IP pre-guard, and no
// requestEnrich, OTel, CORS, tenant, forwarded client cert, body limit, gzip or timing.
// No limiter may be added here: sharing the application's budget is what let a noisy
// client push /ready to 429. Probes carry no trace context, and without requestEnrich's
// lease scope a handle a probe borrows is released at once.
func setupProbeMiddlewares(e *echo.Echo, log logger.Logger, cfg *config.Config, healthPath, readyPath string) {
	e.Use(outermostRecoverEcho(log, cfg))
	e.Use(requestIDMiddlewareEcho())
	e.Use(requestLoggerEcho(log, healthPath, readyPath))
	usePanicRecovery(e)
	e.Use(secureHeadersEcho())
	e.Use(timeoutEcho(cfg.Server.Timeout.Middleware))
}

// requestLoggerEcho is the zerolog access logger, with its probe-path handling keyed on
// the paths this engine serves the probes at.
func requestLoggerEcho(log logger.Logger, healthPath, readyPath string) echo.MiddlewareFunc {
	return loggerWithConfigEcho(log, LoggerConfig{
		HealthPath:           healthPath,
		ReadyPath:            readyPath,
		SlowRequestThreshold: slowRequestThreshold,
	})
}

// usePanicRecovery registers Echo's Recover, then sanitizePanicValue. Registered AFTER
// Recover, sanitizePanicValue sits INSIDE it and sees the raw recovered value. Order
// matters and is the whole point — see sanitizePanicValue.
//
// DisableStackAll keeps the capture to the panicking goroutine: PanicStackError.Error()
// concatenates the stack, and that string becomes the OTel span's status description on
// every 500, so the default all-goroutine dump puts up to 4 KB of unrelated stacks on a
// hot-path attribute. The panicking goroutine is the one that identifies the site.
func usePanicRecovery(e *echo.Echo) {
	e.Use(middleware.RecoverWithConfig(middleware.RecoverConfig{DisableStackAll: true}))
	e.Use(sanitizePanicValue())
}

// secureHeadersEcho sets the security response headers.
func secureHeadersEcho() echo.MiddlewareFunc {
	return middleware.SecureWithConfig(middleware.SecureConfig{
		XSSProtection:         "1; mode=block",
		ContentTypeNosniff:    "nosniff",
		XFrameOptions:         "SAMEORIGIN",
		HSTSMaxAge:            3600,
		ContentSecurityPolicy: "default-src 'self'",
	})
}

// setupIdentityMiddlewares registers the identity-establishing middlewares
// (tenant resolution, ALB forwarded-client-cert). Both run before the access
// logger so their rejection paths can leave their own WARN trail, and both
// honor the shared probe skipper. Only the tenant seat reads inputs. It reports the tenant seat
// it installed.
func setupIdentityMiddlewares(e *echo.Echo, log logger.Logger, cfg *config.Config, skipProbe probeSkipper, inputs seatInputs) (seat tenantSeat) {
	// Multi-tenant tenant resolver middleware (if enabled)
	if cfg.Multitenant.Enabled {
		resolver := buildTenantResolver(cfg)
		if resolver != nil {
			// The seat skips the probes and, under a resolver that may read the path, the
			// framework route roots (ADR-169); the forwarded-client-cert seat skips probes only.
			seat.frameworkRoots, seat.rootsErr = frameworkRoots(cfg, resolver)
			seat.checksPath = multitenant.MayReadPath(resolver)
			e.Use(tenantMiddlewareEcho(resolver, skipFrameworkRoots(skipProbe, seat.frameworkRoots), inputs, log))
			seat.seated = true
		} else {
			log.Warn().Msg("Tenant resolver could not be constructed; skipping tenant middleware")
		}
	}

	// ALB forwarded-client-cert identity middleware (if enabled) — registered
	// before the access logger for the same reason as tenant resolution (a
	// rejected request must leave a WARN trail; see
	// logForwardedClientCertRejection). Skips health/ready probes: ALB health
	// checks present no client certificate.
	//
	// Require implies registration: honoring Enabled alone would turn
	// require=true into a silent no-op on config paths that skip
	// config.Validate (a Builder assembled without WithConfig, or any Config
	// built by hand), serving every request unauthenticated while the config
	// asserts the opposite.
	fcc := cfg.Server.ForwardedClientCert
	if fcc.Enabled || fcc.Require {
		if fcc.Require && !fcc.Enabled {
			log.Warn().Msg("server: forwardedclientcert.require=true with enabled=false — " +
				"require implies the middleware; enabling it (config.Validate rejects this combination, " +
				"but this config path bypassed validation). Set enabled=true explicitly.")
		}
		e.Use(forwardedClientCertMiddlewareEcho(fcc, skipProbe, log))
	}
	return seat
}

// seatInputs is what the tenant seat reads besides its resolver: owned, the Server's tenant-owned
// family record (nil means none, see tenantMiddlewareEcho); and checker, which vouches for a
// path-read tenant (Options.TenantChecker on the Server's seat, the exists argument on the public
// TenantMiddleware; nil vouches for none, ADR-170).
type seatInputs struct {
	owned   func(template string) bool
	checker multitenant.TenantChecker
}

// tenantSeat is what setupMiddlewares installed for tenant resolution: whether the seat is
// installed, the framework route roots its skip covers (frameworkRoots), which route
// admission reserves, why those roots are unusable, which Start returns, and whether the seat
// asks inputs.checker about a path-read tenant (ADR-170): whenever its resolver may read the
// path (multitenant.MayReadPath).
type tenantSeat struct {
	seated         bool
	frameworkRoots []string
	rootsErr       error
	checksPath     bool
}

func newHeaderResolver(cfg *config.ResolverConfig) multitenant.TenantResolver {
	name := cfg.Header
	if name == "" {
		name = HeaderXTenantID
	}
	return &multitenant.HeaderResolver{HeaderName: name}
}

func newSubdomainResolver(cfg *config.ResolverConfig, trustedProxies []*net.IPNet) multitenant.TenantResolver {
	// Normalize Domain: strip leading dot to accept both ".example.com" and "example.com"
	rootDomain := strings.TrimPrefix(cfg.Domain, ".")
	if rootDomain == "" {
		return nil
	}
	return &multitenant.SubdomainResolver{RootDomain: rootDomain, TrustProxies: cfg.Proxies, TrustedProxies: trustedProxies}
}

func newPathResolver(cfg *config.ResolverConfig) multitenant.TenantResolver {
	if cfg.Path.Segment <= 0 {
		return nil
	}
	return &multitenant.PathResolver{Segment: cfg.Path.Segment, Prefix: cfg.Path.Prefix}
}

// newSubResolver builds the sub-resolver named by a composite order entry, or
// nil when the name is unknown or that sub-resolver isn't configured.
func newSubResolver(cfg *config.ResolverConfig, name string, trustedProxies []*net.IPNet) multitenant.TenantResolver {
	switch name {
	case config.ResolverTypeSubdomain:
		return newSubdomainResolver(cfg, trustedProxies)
	case config.ResolverTypePath:
		return newPathResolver(cfg)
	case config.ResolverTypeHeader:
		return newHeaderResolver(cfg)
	default:
		return nil
	}
}

// compositeSubResolvers builds the sub-resolvers named by cfg.Order, skipping
// names that are unknown or whose sub-resolver isn't configured. config.Validate
// now requires an explicit, non-empty Order for type: composite, so this
// fallback path only matters for a ResolverConfig that bypassed Validate
// entirely (e.g. built directly in tests, or by an embedding app). For such a
// config, an empty/unusable Order falls back to config.DefaultResolverOrder():
// it must not end up with zero sub-resolvers, because buildTenantResolver then
// returns nil and setupMiddlewares skips tenant resolution entirely.
func compositeSubResolvers(cfg *config.ResolverConfig, trustedProxies []*net.IPNet) []multitenant.TenantResolver {
	build := func(order []string) []multitenant.TenantResolver {
		subs := make([]multitenant.TenantResolver, 0, len(order))
		for _, name := range order {
			if sub := newSubResolver(cfg, name, trustedProxies); sub != nil {
				subs = append(subs, sub)
			}
		}
		return subs
	}

	subs := build(cfg.Order)
	if len(subs) == 0 {
		subs = build(config.DefaultResolverOrder())
	}
	return subs
}

func buildTenantResolver(cfg *config.Config) multitenant.TenantResolver {
	resolverCfg := &cfg.Multitenant.Resolver
	tenantRegex := multitenant.DefaultTenantIDPattern()
	// Silent: the server's trustedProxyOptions already logged each rejected entry once.
	trustedProxies := vetTrustedProxies(cfg.Server.TrustedProxies, nil)

	wrap := func(res multitenant.TenantResolver) multitenant.TenantResolver {
		if res == nil {
			return nil
		}
		return &multitenant.ValidatingResolver{Resolver: res, TenantRegex: tenantRegex}
	}

	switch resolverCfg.Type {
	case config.ResolverTypeHeader:
		return wrap(newHeaderResolver(resolverCfg))
	case config.ResolverTypeSubdomain:
		return wrap(newSubdomainResolver(resolverCfg, trustedProxies))
	case config.ResolverTypePath:
		return wrap(newPathResolver(resolverCfg))
	case config.ResolverTypeComposite:
		return buildCompositeTenantResolver(tenantRegex, compositeSubResolvers(resolverCfg, trustedProxies)...)
	default:
		return nil
	}
}

// buildCompositeTenantResolver collects the non-nil sub-resolvers (header,
// subdomain, path) into a single CompositeResolver wrapped with the tenant-ID
// validation regex. Returns nil when no sub-resolver is configured so the
// caller can fall through to the default no-resolution path.
func buildCompositeTenantResolver(tenantRegex *regexp.Regexp, subs ...multitenant.TenantResolver) multitenant.TenantResolver {
	resolvers := make([]multitenant.TenantResolver, 0, len(subs))
	for _, r := range subs {
		if r != nil {
			resolvers = append(resolvers, r)
		}
	}
	if len(resolvers) == 0 {
		return nil
	}
	return &multitenant.CompositeResolver{Resolvers: resolvers, TenantRegex: tenantRegex}
}

// isAbortSentinel reports that a recovered value IS net/http's abort sentinel,
// which every panic gate in this package must re-panic unchanged so the
// connection is dropped without a response.
//
// SECURITY: identity, not errors.Is, and the difference matters. This is a
// BYPASS gate — whatever matches skips the gate's own handling — so breadth here
// is a defect. errors.Is also matches a WRAPPED sentinel, and
// `panic(fmt.Errorf("%s: %w", secret, http.ErrAbortHandler))` would then bypass
// it carrying a payload: Echo adopts an error verbatim, so the value would reach
// the span status and the action log, and net/http's own renderer would print it
// on the outermost path. Only the exact sentinel carries no data, and net/http
// honors only the exact sentinel too, so identity is both the safe comparison
// and the faithful one.
//
// It is a function rather than a comparison repeated at each gate so the two —
// this package's outermost guard and sanitizePanicValue — cannot drift: a
// maintainer relaxing one to errors.Is would have to relax the rule itself.
//
//nolint:errorlint // sentinel bypass: see above, breadth is the bug
func isAbortSentinel(r any) bool { return r == http.ErrAbortHandler }

// panicTypeError names a recovered panic's TYPE and carries nothing else.
// It deliberately implements `error` so Echo's Recover adopts it verbatim
// (`recover.go` does `tmpErr, ok := r.(error)`) instead of rendering it.
type panicTypeError struct{ typ string }

func (e *panicTypeError) Error() string { return "panic (type: " + e.typ + ")" }

// sanitizePanicValue replaces a panic's VALUE with its TYPE before anything can
// render it (ADR-081).
//
// SECURITY: the OTel middleware is OUTER to Recover, so it reads whatever error
// Recover produces and puts it in the span's status description — off-platform,
// on every panicking request, regardless of App.Debug. Echo builds that error
// with its own `fmt.Errorf("%v", r)`, so a handler's `panic("secret")` shipped
// the secret to the tracing backend verbatim.
//
// It must run INSIDE Recover rather than outside it, because Echo destroys the
// information this needs: by the time Recover hands anyone a PanicStackError it
// has already wrapped a non-error panic in `fmt.Errorf`, so the value's own type
// is gone and every panic would report `*errors.errorString`. Recovering here
// and re-panicking with a type-only error is what preserves the true type while
// leaving Recover's stack capture, its PanicStackError shape, and the
// `errors.As` in the HTTP error handler all working unchanged.
//
// A value that is ALREADY an error gets the same treatment: Echo would adopt it
// verbatim with no rendering at all, so `panic(fmt.Errorf("secret=%s", s))`
// would otherwise walk straight through untouched.
func sanitizePanicValue() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			defer func() {
				r := recover()
				if r == nil {
					return
				}
				// net/http's abort contract: this sentinel must reach the server
				// unchanged, exactly as Echo's own Recover re-panics it.
				if isAbortSentinel(r) {
					panic(r)
				}
				panic(&panicTypeError{typ: fmt.Sprintf("%T", r)})
			}()
			return next(c)
		}
	}
}
