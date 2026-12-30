package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"runtime/debug"
	"time"

	"github.com/labstack/echo/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/jose"
	"github.com/gaborage/go-bricks/logger"
)

// maxJOSERequestBytes caps the inbound JOSE body read. It mirrors the value of
// httpclient.DefaultMaxJOSEBodyBytes (httpclient/jose_transport.go) by convention only —
// that one is per-transport overridable, this one is a hard ceiling — so if either moves,
// move both. Peak cost per in-flight request is several times this — io.ReadAll's growth
// churn plus the string copy jose.Open requires measured ~32 MiB at the cap, and more
// again once a well-formed JWE is actually opened — and nothing bounds JOSE-route
// concurrency, so size pods off that figure. Equal to config.DefaultBodyLimitBytes
// today, which is why an oversize body yields this package's 413 only when its length is
// unknown; a declared Content-Length over server.bodylimit is rejected upstream. The cap
// still holds when an operator raises server.bodylimit for an upload route.
const maxJOSERequestBytes = 10 << 20

// Pre-trust rejection codes, emitted before any crypto runs. Constants so the wire
// strings cannot drift between rejection sites; the tests assert the literals instead,
// so changing a value fails there rather than silently agreeing with itself.
const (
	errCodeJOSEPlaintextRejected = "JOSE_PLAINTEXT_REJECTED"
	errCodeJOSEBodyRequired      = "JOSE_BODY_REQUIRED"
	errCodeJOSEBodyTooLarge      = "JOSE_BODY_TOO_LARGE"
	errCodeJOSEOutboundFailed    = "JOSE_OUTBOUND_FAILED"
)

// joseObservability bundles the optional logger / tracer / meter so they thread cleanly
// through wrap() into joseDecodeRequestWithObs and joseEncoder without bloating
// those signatures or the HandlerRegistry struct.
type joseObservability struct {
	logger       logger.Logger
	panicLogger  logger.Logger // the registry's logger when no JOSE logger is wired
	tracer       trace.Tracer
	failureCount metric.Int64Counter
	durationHist metric.Float64Histogram
}

var defaultNoopTracer = tracenoop.NewTracerProvider().Tracer("jose")

func (o *joseObservability) tracerOrNoop() trace.Tracer {
	if o == nil || o.tracer == nil {
		return defaultNoopTracer
	}
	return o.tracer
}

// recordFailure emits the structured failure log AND increments the counter. Centralized so
// the two surfaces cannot drift: both carry code, direction, http.method and the matched
// route template as http.route, and the log adds the rejection message and the request's
// correlation (correlateLine).
// Divergence between log and metric surfaces is the kind of inconsistency that bites
// operators during incidents.
func (o *joseObservability) recordFailure(ctx context.Context, c *echo.Context, direction string, apiErr IAPIError) {
	if o == nil {
		return
	}
	jaerr, _ := apiErr.(*joseAPIError)
	code := apiErr.ErrorCode()
	method := semconvMethod(c.Request().Method)
	// Empty unless the engine matched a template — see matchedRouteTemplate
	// (server/handler.go) for why a caller-chosen path must never reach a route-keyed
	// surface. Omitting beats substituting here because the OTel HTTP semantic
	// conventions make the attribute name a promise: http.route is a route template, so
	// a concrete (and percent-decoded) path reported under it is wrong data, not merely
	// high-cardinality data. Same SHAPE as the URL-path fallback v0.68.0 removed from
	// requestLogger.shouldSkipPath for GHSA-h4jw-4c64-48mh, though unreachable through
	// the framework's own routes: shouldSkipPath sits in a global middleware and so runs on
	// every request, matched or not, whereas every recordFailure call site sits inside the
	// handlerWrapper closure that routeGroup.addEcho registers, so it runs only once its
	// own route matched (#1816).
	route := matchedRouteTemplate(c)

	if o.failureCount != nil {
		attrs := []attribute.KeyValue{
			attribute.String("code", code),
			attribute.String("direction", direction),
			attribute.String("http.method", method),
		}
		if route != "" {
			attrs = append(attrs, attribute.String("http.route", route))
		}
		o.failureCount.Add(ctx, 1, metric.WithAttributes(attrs...))
	}

	if o.logger == nil {
		return
	}
	// Not bound to the request context: a bound line would fire the access logger's
	// severity hook and raise a client error's access line (a 415 on a plaintext POST) to
	// ERROR, so the access line stays status-derived. The correlation joins the line to
	// its request instead, with route as its http.route, so the log omits it exactly where
	// the counter does.
	lc := correlateLine(c)
	lc.route = route
	ev := lc.stamp(o.logger.Error().
		Str("code", code).
		Str("direction", direction).
		Str("http.method", method))
	if jaerr != nil {
		ev = ev.Str("message", jaerr.message)
	}
	ev.Msg("jose: operation failed")
}

// recordDuration captures successful-operation latency histograms when a meter is wired.
// No-op (zero allocation) when observability is disabled.
func (o *joseObservability) recordDuration(ctx context.Context, operation string, elapsed time.Duration) {
	if o == nil || o.durationHist == nil {
		return
	}
	o.durationHist.Record(ctx, elapsed.Seconds(),
		metric.WithAttributes(attribute.String("operation", operation)),
	)
}

// newJOSEObservability builds the bundle from optional injected logger/tracer/meter.
// All inputs are nil-safe; the returned bundle is also nil-safe at every call site.
func newJOSEObservability(log logger.Logger, tracer trace.Tracer, mp metric.MeterProvider) *joseObservability {
	o := &joseObservability{logger: log, panicLogger: log, tracer: tracer}
	if mp == nil {
		mp = metricnoop.NewMeterProvider()
	}
	meter := mp.Meter("github.com/gaborage/go-bricks/jose")
	if c, err := meter.Int64Counter("jose.failures.total",
		metric.WithDescription("Count of JOSE crypto failures by code and direction"),
	); err == nil {
		o.failureCount = c
	}
	if h, err := meter.Float64Histogram("jose.operation.duration",
		metric.WithDescription("Latency of JOSE crypto operations in seconds"),
		metric.WithUnit("s"),
	); err == nil {
		o.durationHist = h
	}
	return o
}

// HandlerRegistryOption configures a HandlerRegistry at construction time.
// Existing call sites that don't need JOSE pass no options and behave unchanged.
type HandlerRegistryOption func(*HandlerRegistry)

// WithJOSEResolver enables JOSE protection for routes whose request/response types
// carry jose: tags. When the resolver is nil or this option is not supplied, JOSE
// scanning is skipped at registration — but if any route attempts to declare a jose
// tag, registration will panic with a clear error directing the operator to wire a
// keystore module.
func WithJOSEResolver(r jose.KeyResolver) HandlerRegistryOption {
	return func(hr *HandlerRegistry) {
		hr.joseResolver = r
	}
}

// WithJOSELogger attaches a logger used to emit structured ERROR records on JOSE
// failure paths (decrypt failed, signature invalid, etc.). Records include code,
// direction, method, and http.route when the engine reports a route template (omitted
// when it reports none) — never plaintext payloads or key material. When
// no logger is supplied, JOSE failures still flow through the IAPIError envelope to
// the wire and to the framework's request logger; this option only adds the
// dedicated audit-grade record.
func WithJOSELogger(log logger.Logger) HandlerRegistryOption {
	return func(hr *HandlerRegistry) {
		hr.joseLogger = log
	}
}

// WithJOSETracer attaches an OpenTelemetry tracer used to emit spans around JOSE
// crypto operations (jose.decode_request, jose.encode_response). When no tracer is
// supplied, a no-op tracer is used so call sites stay branch-free.
func WithJOSETracer(t trace.Tracer) HandlerRegistryOption {
	return func(hr *HandlerRegistry) {
		hr.joseTracer = t
	}
}

// WithJOSEMeterProvider attaches an OTEL meter provider used to register the JOSE
// failure counter and operation-duration histogram. A no-op provider is used by
// default so instrument creation cannot fail when observability is disabled.
func WithJOSEMeterProvider(mp metric.MeterProvider) HandlerRegistryOption {
	return func(hr *HandlerRegistry) {
		hr.joseMeterProvider = mp
	}
}

// joseAPIError adapts a jose.Error into the IAPIError contract while preserving the
// JOSE-specific error code (rather than collapsing to a generic "BAD_REQUEST"). The
// preserved code is what makes audit grep-ability work: searching for JOSE_DECRYPT_FAILED
// finds every wire-level occurrence in logs and tests.
type joseAPIError struct {
	code    string
	message string
	status  int
}

func (e *joseAPIError) ErrorCode() string       { return e.code }
func (e *joseAPIError) Message() string         { return e.message }
func (e *joseAPIError) HTTPStatus() int         { return e.status }
func (e *joseAPIError) Details() map[string]any { return nil }
func (e *joseAPIError) WithDetails(string, any) IAPIError {
	// JOSE errors intentionally surface no details to the wire — adding fields here
	// would defeat the constant-time-generic guarantee. Returns receiver unchanged.
	return e
}

// newJOSEAPIError keeps a *jose.Error's status when a response can carry it, and answers 500
// otherwise: the resolver is the consumer's, and it may set any status or none.
func newJOSEAPIError(err error) IAPIError {
	var jerr *jose.Error
	if !errors.As(err, &jerr) {
		return NewInternalServerError("JOSE processing failed")
	}
	status := jerr.Status
	if !isWireStatus(status) {
		status = http.StatusInternalServerError
	}
	return &joseAPIError{code: jerr.Code, message: jerr.Message, status: status}
}

// scanRouteJOSE runs at RegisterHandler time to extract jose: tags from reqType/respType (the
// handler's T and R, never the option-writable descriptor fields), validate bidirectional
// symmetry, resolve every kid, and write the policies onto the descriptor. A policy a RouteOption
// set first is refused and the route serves copies, so only the scan's result is enforced.
//
// The bidirectional rule (per the v1 plan): if EITHER type has a jose tag, BOTH must.
// Asymmetric declaration is a registration error — the panic surfaces immediately at
// app startup rather than producing silent plaintext leakage at runtime.
func scanRouteJOSE(d *RouteDescriptor, reqType, respType reflect.Type, resolver jose.KeyResolver) {
	if d.InboundJOSE != nil || d.OutboundJOSE != nil {
		panicJOSERegistration(d,
			"a RouteOption set InboundJOSE or OutboundJOSE; only the jose: tags on the handler's request and response types declare a JOSE policy",
			nil)
	}

	inboundPolicy, inErr := jose.ScanType(reqType, jose.DirectionInbound)
	outboundPolicy, outErr := scanResponseJOSE(respType)

	if inErr != nil {
		panicJOSERegistration(d, "inbound jose tag invalid", inErr)
	}
	if outErr != nil {
		panicJOSERegistration(d, "outbound jose tag invalid", outErr)
	}

	// Bidirectional symmetry: both or neither.
	if (inboundPolicy == nil) != (outboundPolicy == nil) {
		panicJOSERegistration(d, "asymmetric jose policy: request and response must both declare jose tags or neither", nil)
	}
	if inboundPolicy == nil {
		return
	}

	// Mutual exclusion with WithRawResponse — both compete for the response writer.
	if d.RawResponse {
		panicJOSERegistration(d, "JOSE policy cannot combine with WithRawResponse (both control response writing)", nil)
	}

	if resolver == nil {
		panicJOSERegistration(d,
			"route declares jose tags but no KeyResolver wired; register a KeyStore module so server.WithJOSEResolver can be applied",
			nil)
	}

	// Resolve every kid at startup so missing keys fail fast (per Fail Fast principle).
	if err := jose.ResolvePolicy(resolver, inboundPolicy); err != nil {
		panicJOSERegistration(d, "inbound key resolution failed", err)
	}
	if err := jose.ResolvePolicy(resolver, outboundPolicy); err != nil {
		panicJOSERegistration(d, "outbound key resolution failed", err)
	}

	d.InboundJOSE = inboundPolicy
	d.OutboundJOSE = outboundPolicy
}

// scanResponseJOSE reads the outbound policy from the handler's response type or, when that type
// declares none, from the payload type of the Result or ResultWithMeta it is or embeds: the
// payload is what the route seals. A tag on the outer type wins.
func scanResponseJOSE(respType reflect.Type) (*jose.Policy, error) {
	policy, err := jose.ScanType(respType, jose.DirectionOutbound)
	if policy != nil || err != nil {
		return policy, err
	}
	return jose.ScanType(resultPayloadType(respType), jose.DirectionOutbound)
}

func panicJOSERegistration(d *RouteDescriptor, msg string, cause error) {
	pathInfo := d.Method + " " + d.Path
	if cause != nil {
		panic("server: jose registration failed for " + pathInfo + ": " + msg + ": " + cause.Error())
	}
	panic("server: jose registration failed for " + pathInfo + ": " + msg)
}

// joseDecodeRequestWithObs validates the request Content-Type, reads the raw HTTP body
// (capped at maxJOSERequestBytes), decrypts the JWE, verifies the inner JWS, and replaces
// c.Request().Body with the verified plaintext.
// Wrapped in an OTEL span so operators can isolate JOSE inbound time from total request time.
//
// On success: marks the context inbound-verified and stashes the verified Claims.
// On failure: returns an IAPIError with the JOSE-specific code; the caller invokes
// obs.recordFailure() before forwarding to the minimal plaintext answer (writeMinimalError).
func joseDecodeRequestWithObs(c *echo.Context, p *jose.Policy, r jose.KeyResolver, obs *joseObservability) IAPIError {
	_, span := obs.tracerOrNoop().Start(c.Request().Context(), "jose.decode_request",
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("jose.direction", "inbound")),
	)
	defer span.End()
	start := time.Now()

	apiErr := joseDecodeRequestInner(c, p, r)
	if apiErr != nil {
		span.SetStatus(codes.Error, apiErr.ErrorCode())
		span.SetAttributes(attribute.String("jose.error.code", apiErr.ErrorCode()))
		return apiErr
	}
	obs.recordDuration(c.Request().Context(), "decode_request", time.Since(start))
	return nil
}

// joseDecodeRequestInner is the span-free implementation, kept separate so the
// span/timing wrapper above stays readable.
func joseDecodeRequestInner(c *echo.Context, p *jose.Policy, r jose.KeyResolver) IAPIError {
	// Header compare precedes the body read so rejecting an unauthenticated request on the
	// wrong content type costs a short string compare instead of a full body read.
	if !jose.IsContentType(c.Request().Header.Get(echo.HeaderContentType)) {
		return &joseAPIError{code: errCodeJOSEPlaintextRejected, message: "Request must be application/jose", status: http.StatusUnsupportedMediaType}
	}

	// A declared length over the cap is rejected without reading a byte, so the minimal
	// pre-trust envelope is what an oversize peer sees whenever server.bodylimit has been
	// raised above the cap. An unknown-length body has no length to check and is caught
	// mid-read below instead.
	if c.Request().ContentLength > maxJOSERequestBytes {
		return &joseAPIError{code: errCodeJOSEBodyTooLarge, message: "Request body exceeds the JOSE size limit", status: http.StatusRequestEntityTooLarge}
	}

	// The nil ResponseWriter is deliberate: MaxBytesReader's connection-close signal is
	// gated on an unexported net/http method that echo's Response wrapper cannot satisfy,
	// so passing c.Response() would buy nothing. net/http still closes the connection.
	body, err := io.ReadAll(http.MaxBytesReader(nil, c.Request().Body, maxJOSERequestBytes))
	if err != nil {
		if isRequestTooLarge(err) {
			return &joseAPIError{code: errCodeJOSEBodyTooLarge, message: "Request body exceeds the JOSE size limit", status: http.StatusRequestEntityTooLarge}
		}
		return &joseAPIError{code: errCodeJOSEBodyRequired, message: "Failed to read request body", status: http.StatusBadRequest}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return &joseAPIError{code: errCodeJOSEBodyRequired, message: "Request body required", status: http.StatusBadRequest}
	}

	plaintext, claims, _, err := jose.Open(string(body), p, r)
	if err != nil {
		return newJOSEAPIError(err)
	}

	c.Request().Body = io.NopCloser(bytes.NewReader(plaintext))
	c.Request().Header.Set(echo.HeaderContentType, "application/json")
	c.Request().ContentLength = int64(len(plaintext))

	ctx := jose.WithInboundVerified(c.Request().Context())
	ctx = jose.WithClaims(ctx, claims)
	c.SetRequest(c.Request().WithContext(ctx))
	return nil
}

// joseEncoder builds the sealed bodies of a JOSE route. It refuses to seal for a request that
// was not verified: an error then goes out in the minimal plaintext shape, to a peer whose
// identity was never confirmed.
type joseEncoder struct {
	policy   *jose.Policy
	resolver jose.KeyResolver
	obs      *joseObservability
}

// encodeResult seals the {data, meta} envelope for a ResultEnvelopeProvider and the bare data
// for every other result.
func (e *joseEncoder) encodeResult(c *echo.Context, res handlerResult, log logger.Logger) (wireBody, IAPIError) {
	if !jose.IsInboundVerified(c.Request().Context()) {
		// Defense in depth: unreachable given the bidirectional-symmetry registration check.
		return wireBody{}, &joseAPIError{code: "JOSE_INVARIANT_VIOLATION", message: "Outbound encryption refused: inbound not verified", status: http.StatusInternalServerError}
	}
	if !res.enveloped {
		return e.seal(c, res.data)
	}
	return e.seal(c, resultEnvelope(c, res, log))
}

// encodeError seals the standard error envelope once the request verified: the channel is
// trusted enough then to carry diagnostics back to the peer.
//
// SECURITY: details reach the wire only through devDetails, the same gate the enveloped
// and raw encoders use (app.debug AND a development environment, ADR-084). Encryption to
// an authenticated peer is not a license to widen the policy: the ciphertext is decrypted
// and often logged on the peer's side, so a production envelope carries code, message and
// meta only.
func (e *joseEncoder) encodeError(c *echo.Context, apiErr IAPIError, cfg *config.Config) (wireBody, IAPIError) {
	if !jose.IsInboundVerified(c.Request().Context()) {
		return wireBody{}, apiErr
	}
	return e.seal(c, errorEnvelope(c, apiErr, cfg))
}

// seal marshals and seals body under an OTEL span. Only a body that cannot be marshaled or
// sealed is recorded as a failure; a handler's own error, sealed like any body, is not. The
// failure counter isn't a pure crypto-failure signal, though: pre-trust inbound rejections
// (wrong content-type, oversized/missing body) also increment it, in runJOSEInbound.
func (e *joseEncoder) seal(c *echo.Context, body any) (wireBody, IAPIError) {
	ctx := c.Request().Context()
	_, span := e.obs.tracerOrNoop().Start(ctx, "jose.encode_response",
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("jose.direction", "outbound")),
	)
	defer span.End()
	start := time.Now()

	compact, failure := e.marshalAndSeal(c, body)
	if failure != nil {
		span.SetStatus(codes.Error, failure.ErrorCode())
		span.SetAttributes(attribute.String("jose.error.code", failure.ErrorCode()))
		e.obs.recordFailure(ctx, c, "outbound", failure)
		return wireBody{}, failure
	}
	e.obs.recordDuration(ctx, "encode_response", time.Since(start))
	return wireBody{sealed: compact}, nil
}

func (e *joseEncoder) marshalAndSeal(c *echo.Context, body any) (string, IAPIError) {
	payload, err := json.Marshal(body)
	if err != nil {
		return "", &joseAPIError{code: errCodeJOSEOutboundFailed, message: "Failed to marshal response", status: http.StatusInternalServerError}
	}
	return e.sealPayload(c, payload)
}

// sealPayload seals payload, turning a panic into a seal failure: the resolver is the
// consumer's, and the global error handler seals outside every recover middleware.
func (e *joseEncoder) sealPayload(c *echo.Context, payload []byte) (compact string, apiErr IAPIError) {
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		if isAbortSentinel(rec) {
			panic(rec)
		}
		if e.obs != nil && e.obs.panicLogger != nil {
			reportPanic(e.obs.panicLogger, c, rec, debug.Stack())
		}
		apiErr = &joseAPIError{code: errCodeJOSEOutboundFailed, message: "Failed to seal response", status: http.StatusInternalServerError}
	}()

	compact, err := jose.Seal(payload, e.policy, e.resolver)
	if err != nil {
		return "", newJOSEAPIError(err)
	}
	return compact, nil
}
