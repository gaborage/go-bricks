package httpclient

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	nethttp "net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/httpclient/internal/tracking"
	"github.com/gaborage/go-bricks/internal/backoff"
	"github.com/gaborage/go-bricks/jose"
	"github.com/gaborage/go-bricks/logger"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	// DefaultTimeout is the default request timeout duration
	DefaultTimeout = 30 * time.Second

	// DefaultMaxRetries is the default maximum number of retries for failed requests
	DefaultMaxRetries = 0

	// DefaultRetryDelay is the default delay between retries
	DefaultRetryDelay = 1 * time.Second

	mimeApplicationJSON = "application/json"

	// errMsgRequestExecutionFailed is the NewNetworkError message executionError gives
	// every terminal transport error that does not already carry a ClientError.
	errMsgRequestExecutionFailed = "request execution failed"

	// Reasons that stand in for a *url.Error's own when it quotes part of a URL or a response.
	invalidURLReason        = "invalid URL"
	withheldTransportReason = "transport error detail withheld"
)

// client implements the Client interface
type client struct {
	httpClient           *nethttp.Client
	logger               logger.Logger // non-nil: rejected at construction (NewBuilder/Build)
	config               *Config
	requestInterceptors  []RequestInterceptor
	responseInterceptors []ResponseInterceptor
	bearer               *bearerTokenFile // nil unless WithBearerTokenFile was used
	callCount            int64
}

// NewClient forwards log to NewBuilder unchanged (panics on a nil logger).
// Build's error is unreachable for a bare chain, so it is safe to discard.
func NewClient(log logger.Logger) Client {
	c, _ := NewBuilder(log).Build()
	return c
}

// baseSource identifies which option last filled the single base-transport slot.
type baseSource uint8

const (
	baseNone baseSource = iota
	baseTransport
	baseTLS
)

// Builder provides a fluent interface for configuring the REST client
type Builder struct {
	config     *Config
	logger     logger.Logger
	httpClient *nethttp.Client
	// transport/baseSlot are written only via fillBaseSlot; displacedBase is also
	// cleared directly by WithTLSConfig (tls.go) when it composed onto the incumbent.
	transport nethttp.RoundTripper
	chain     *transportChain
	// baseSlot records which option currently holds the base-transport slot;
	// displacedBase the option whose material a later call overwrote and never
	// restored. Build errors on the displaced one — last-call-wins is intended,
	// silently losing a client certificate or a caller's RoundTripper is not.
	baseSlot      baseSource
	displacedBase baseSource
	// joseConfig holds WithJOSE's material. The wrapper closure cannot be inspected,
	// so Build reads it from here to normalize and validate the policies before
	// resolveTransport builds the JOSETransport from it.
	joseConfig *JOSEConfig
	// bearer is WithBearerTokenFile's input; Build validates it and reads the file.
	bearer *bearerFileSpec
}

// transportLayer orders RoundTripper wrappers independently of the order the
// caller happened to invoke the builder's With* options. Lower layers sit
// closer to the network.
type transportLayer int

const (
	// layerSigner runs after body transforms, so a signature covers the bytes
	// actually placed on the wire.
	layerSigner transportLayer = iota
	// layerBodyTransform is outermost: it rewrites the body before anything signs it.
	layerBodyTransform
	// layerCount must stay last: it sizes the chain, so a layer declared above it
	// is applied in iota order without any second edit elsewhere.
	layerCount
)

// transportChain buckets wrappers by layer, making the array index the apply
// order. Builder holds it behind a pointer so Builder stays a comparable type:
// apidiff reports a comparable-to-not-comparable change on an exported type as
// INCOMPATIBLE.
type transportChain struct {
	byLayer [layerCount][]func(nethttp.RoundTripper) nethttp.RoundTripper
}

// isNilLogger reports whether log is unusable: a nil interface, or a non-nil
// interface holding a nil pointer (or other nil-able kind). Callers that store
// a *ZeroLogger in a struct field and forget to assign it produce the second
// case, which would otherwise panic on the first request instead of at
// construction.
func isNilLogger(log logger.Logger) bool {
	if log == nil {
		return true
	}
	v := reflect.ValueOf(log)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan, reflect.Func, reflect.Slice, reflect.UnsafePointer:
		return v.IsNil()
	default:
		return false
	}
}

// NewBuilder creates a new client builder.
//
// Panics if log is nil, or is a non-nil interface holding a nil pointer.
// Every built client's request/response logging path dereferences the logger
// unguarded, so a nil logger is a wiring error that would otherwise surface as
// a panic on the first request — in production, and on the AMQP consumer path
// as a nack-without-requeue — dead-lettered when the queue was declared with a
// DLQ, dropped otherwise. The remaining boundary: a non-nil logger that panics
// internally (e.g. a partially implemented double) is still the caller's
// contract to keep.
func NewBuilder(log logger.Logger) *Builder {
	if isNilLogger(log) {
		panic("httpclient: NewBuilder requires a non-nil logger (pass deps.Logger)") // NOSONAR: Fail-fast on invalid initialization (manifesto: configuration errors crash at startup)
	}
	return &Builder{
		config: &Config{
			Timeout:              DefaultTimeout,
			MaxRetries:           DefaultMaxRetries,
			RetryDelay:           DefaultRetryDelay,
			RequestInterceptors:  []RequestInterceptor{},
			ResponseInterceptors: []ResponseInterceptor{},
			DefaultHeaders:       make(map[string]string),
			LogPayloads:          false,
			MaxPayloadLogBytes:   defaultMaxPayloadLogBytes,
			TraceIDHeader:        gobrickstrace.HeaderXRequestID,
			NewTraceID:           func() string { return gobrickstrace.EnsureTraceID(context.Background()) },
			TraceIDExtractor:     gobrickstrace.IDFromContext,
			EnableW3CTrace:       true,
		},
		logger: log,
	}
}

// WithTimeout sets the request timeout
func (b *Builder) WithTimeout(timeout time.Duration) *Builder {
	b.config.Timeout = timeout
	return b
}

// WithRetries sets the retry configuration
func (b *Builder) WithRetries(maxRetries int, retryDelay time.Duration) *Builder {
	b.config.MaxRetries = maxRetries
	b.config.RetryDelay = retryDelay
	return b
}

// WithLogPayloads enables debug-level logging of request and response bodies.
// WARNING: enable only in development/staging — even with SensitiveDataFilter active,
// JSON bodies are parsed and field-masked but the full body surface is widened significantly.
// Non-JSON bodies (form-urlencoded, binary, etc.) are never emitted; only the content-type
// and byte count are logged to prevent credential pairs from reaching the log stream.
func (b *Builder) WithLogPayloads(enabled bool) *Builder {
	b.config.LogPayloads = enabled
	return b
}

// WithMaxPayloadLogBytes caps the number of body bytes inspected per direction when
// WithLogPayloads is enabled. Values <= 0 are ignored; the built-in fallback (1024) applies.
func (b *Builder) WithMaxPayloadLogBytes(n int) *Builder {
	if n > 0 {
		b.config.MaxPayloadLogBytes = n
	}
	return b
}

// WithBasicAuth sets basic authentication credentials
func (b *Builder) WithBasicAuth(username, password string) *Builder {
	b.config.BasicAuth = &BasicAuth{
		Username: username,
		Password: password,
	}
	return b
}

// WithDefaultHeader adds a default header that will be sent with all requests
func (b *Builder) WithDefaultHeader(key, value string) *Builder {
	b.config.DefaultHeaders[key] = value
	return b
}

// WithTraceIDHeader sets the header name used for the trace ID (default: X-Request-ID)
func (b *Builder) WithTraceIDHeader(name string) *Builder {
	if name != "" {
		b.config.TraceIDHeader = name
	}
	return b
}

// WithTraceIDGenerator sets the generator used when no trace ID is present
func (b *Builder) WithTraceIDGenerator(gen func() string) *Builder {
	if gen != nil {
		b.config.NewTraceID = gen
	}
	return b
}

// WithTraceIDExtractor sets a function to extract a trace ID from context
func (b *Builder) WithTraceIDExtractor(extractor func(_ context.Context) (string, bool)) *Builder {
	if extractor != nil {
		b.config.TraceIDExtractor = extractor
	}
	return b
}

// WithW3CTrace enables or disables W3C trace context propagation
func (b *Builder) WithW3CTrace(enabled bool) *Builder {
	b.config.EnableW3CTrace = enabled
	return b
}

// WithPeerName sets a low-cardinality logical service name attached to every
// metric emitted by this client. Intended for SLO attribution (e.g., "stripe",
// "visa-vts"). When unset, only the high-cardinality server.address is recorded.
func (b *Builder) WithPeerName(name string) *Builder {
	if name != "" {
		b.config.PeerName = name
	}
	return b
}

// WithHTTPClient allows providing a custom *http.Client instance.
// Build shallow-copies the provided client and never mutates it: the caller's
// client keeps its own Transport and Timeout. If the provided client's Timeout
// is zero, the copy gets the builder's configured Timeout.
// The copy's Transport is preserved unless explicitly overridden via
// WithTransport or WithTLSConfig, both of which fill the base-transport slot
// directly. A WithJOSE wrapper registered with no such base, against a client
// that already carries its own Transport, does not silently override it
// either — Build fails with an error wrapping ErrUnsafeTransportComposition
// instead (see discardsClientTransport). The copy is shallow: reference
// fields such as the cookie Jar remain shared with the caller's client. A
// CheckRedirect on the provided client replaces the default redirect policy
// that refuses a credential-carrying hop from https to http (see ErrRedirectDowngrade).
func (b *Builder) WithHTTPClient(client *nethttp.Client) *Builder {
	b.httpClient = client
	return b
}

// fillBaseSlot records that actor is taking the single base-transport slot. A
// different incumbent loses its material; a source retaking the slot clears its
// own earlier loss. A nil rt vacates the slot rather than claiming it: un-setting
// your own material is not a collision, but a nil call that evicts the other
// option's material still records the displacement — the material is gone either way.
func (b *Builder) fillBaseSlot(rt nethttp.RoundTripper, actor baseSource) {
	if b.baseSlot != baseNone && b.baseSlot != actor {
		b.displacedBase = b.baseSlot
	}
	// Only reachable when the slot was vacated: a source reloading into an empty
	// slot must clear its own earlier loss, or Build reports material that is
	// back in place.
	if b.displacedBase == actor {
		b.displacedBase = baseNone
	}
	b.transport = rt
	if rt == nil {
		b.baseSlot = baseNone
		return
	}
	b.baseSlot = actor
}

// WithTransport sets a custom RoundTripper while still letting the builder manage other client settings.
// It supplies the innermost transport: wrappers registered by other options (WithJOSE, for
// example) are layered above it at Build time regardless of call order. Passing nil vacates
// the base-transport slot; if WithTLSConfig had filled it, Build fails with an error reporting
// that the loaded TLS material would be discarded — unless the transport passed here is itself
// a *nethttp.Transport deciding its own TLS (transportCarriesTLSMaterial). The replacement
// still wins either way; the two configs are never merged, so that case is silent, not composed.
func (b *Builder) WithTransport(transport nethttp.RoundTripper) *Builder {
	b.fillBaseSlot(transport, baseTransport)
	return b
}

// JOSEConfig groups the JOSE policy and resolver passed to Builder.WithJOSE.
// A struct is used (rather than positional parameters) so future fields — clock
// override, replay-cache hook, per-call policy resolver — can be added without
// changing the WithJOSE signature.
type JOSEConfig struct {
	// Outbound is optional: when set, it is the policy used to seal every outbound
	// request body (sign+encrypt, or encrypt-only under SealModeBareJWE). Nil disables
	// outbound sealing, so request bodies go out untouched.
	Outbound *jose.Policy
	// Inbound is optional: when set, application/jose response bodies are opened
	// (decrypt+verify, or decrypt-only under SealModeBareJWE).
	// Plaintext responses (e.g., pre-trust error envelopes from the counterparty) pass
	// through unmodified on a failure status; on a 2xx they are refused as
	// ErrJOSEPlaintextResponse unless AllowPlaintextSuccess is set.
	Inbound *jose.Policy
	// Resolver supplies keys for both Outbound and Inbound directions.
	Resolver jose.KeyResolver
	// Envelope optionally shapes the sealed body on the wire in both directions -- Visa
	// MLE's {"encData":...} object, for example, from httpclient.VisaMLEEnvelope(). Nil
	// sends the compact itself as application/jose and unwraps only application/jose
	// responses. Wrap is consulted only when Outbound is set and Unwrap only when Inbound
	// is set, so an Envelope with neither policy fails Build
	// (JOSE_POLICY_ENVELOPE_UNPAIRED); either policy alone is a supported shape.
	Envelope BodyEnvelope
	// MaxResponseBytes bounds the inbound response body read, exactly as the field of the
	// same name on JOSETransport: zero means DefaultMaxJOSEBodyBytes and a negative value
	// disables the cap. Negative beside an Envelope and an Inbound policy fails Build,
	// because Unwrap replaces the Content-Type gate and every response body would then be
	// buffered without limit.
	MaxResponseBytes int64
	// AllowPlaintextSuccess is the JOSETransport field of the same name; see its doc.
	AllowPlaintextSuccess bool
}

// WithJOSE configures a JOSETransport that seals outbound request bodies and opens
// application/jose response bodies — sign+encrypt and decrypt+verify under the nested
// JWE-of-JWS default, encrypt-only and decrypt-only under a SealModeBareJWE policy.
// Both directions are optional and one-directional protection is a supported shape:
// pass cfg.Inbound = nil when the counterparty does not return JOSE-wrapped responses,
// and cfg.Outbound = nil to leave request bodies untouched. An Envelope needs at least
// one of the two, or Build fails with JOSE_POLICY_ENVELOPE_UNPAIRED.
//
// Composition: transport layers are applied at Build time in a fixed order —
// the base transport from WithTransport or WithTLSConfig is innermost, request
// signers next, and body transforms such as JOSE outermost — so the result does
// not depend on the order these options were called. A Transport configured
// directly on the *http.Client passed to WithHTTPClient is REPLACED, not
// wrapped: the chain then has no base and dials via nethttp.DefaultTransport,
// losing client certificates, pinned roots and proxy settings (Build returns
// an error). Always fill the base slot — with WithTransport, or with
// WithTLSConfig when the base is a TLS config.
//
// Body envelopes: cfg.Envelope moves the compact into and out of a
// counterparty's own body format — httpclient.VisaMLEEnvelope() returns the one for
// Visa Message Level Encryption. A hook without the policy it serves fails Build.
//
// Per-attempt freshness: because httpclient retries by re-running the request build
// loop, each retry produces a freshly-sealed payload — useful for protocols that
// require unique iat/jti claims per attempt.
//
// Validation: Build fills each non-nil policy's unset algorithms from the jose
// package defaults and runs Policy.Validate, so a disallowed algorithm, a kid
// missing for the policy's direction, or a nil Resolver fails construction rather
// than every request. Kids are NOT resolved at Build time: a resolver may be backed
// by lazily-loaded key material, so an unknown kid still surfaces per request.
//
// Calling this twice does not stack two JOSE layers: the last call wins outright,
// as it does for the base-transport slot. The body is sealed exactly once, with the
// config from the final call — including its nil fields.
func (b *Builder) WithJOSE(cfg JOSEConfig) *Builder {
	// The closure below reads b.joseConfig, so registering a second layer would seal
	// an already-sealed body — a JWE nested inside a JWE — instead of replacing the
	// first. Register once; every call still overwrites the config.
	needsLayer := b.joseConfig == nil
	b.joseConfig = &cfg
	if needsLayer {
		b.addTransportWrapper(layerBodyTransform, func(inner nethttp.RoundTripper) nethttp.RoundTripper {
			return &JOSETransport{
				Inner:    inner,
				Outbound: b.joseConfig.Outbound,
				Inbound:  b.joseConfig.Inbound,
				Resolver: b.joseConfig.Resolver,
				Envelope: b.joseConfig.Envelope,

				MaxResponseBytes:      b.joseConfig.MaxResponseBytes,
				AllowPlaintextSuccess: b.joseConfig.AllowPlaintextSuccess,

				// The wrapper runs at Build time, so a WithPeerName placed after WithJOSE is
				// read here just the same: chain order does not decide what the refusal names.
				PeerName: b.config.PeerName,
				Logger:   b.logger,
			}
		})
	}
	return b
}

// normalizeJOSE replaces the configured policies with normalized, validated copies.
// It runs on b.joseConfig, which WithJOSE already populated from its own by-value
// parameter, so the caller's JOSEConfig and jose.Policy values are never mutated.
// A nil policy stays nil: one-directional protection is legitimate.
func (b *Builder) normalizeJOSE() error {
	if b.joseConfig == nil {
		return nil
	}
	if b.joseConfig.Resolver == nil && (b.joseConfig.Outbound != nil || b.joseConfig.Inbound != nil) {
		// Mirrors Seal's nil-resolver guard so every Build JOSE failure is a
		// *jose.Error, as the package doc and wiki promise.
		return &jose.Error{
			Sentinel: jose.ErrKeyResolution,
			Code:     "JOSE_KEYSTORE_UNAVAILABLE",
			Status:   500,
			Message:  "a Resolver is required when Outbound or Inbound is set",
		}
	}
	// Wrap runs only for an Outbound policy and Unwrap only for an Inbound one, so an
	// Envelope with neither is a silent no-op at request time. Fail construction instead.
	if b.joseConfig.Envelope != nil && b.joseConfig.Outbound == nil && b.joseConfig.Inbound == nil {
		return &jose.Error{
			Sentinel: jose.ErrPolicyMismatch,
			Code:     "JOSE_POLICY_ENVELOPE_UNPAIRED",
			Status:   500,
			Message:  "Envelope requires an Outbound or Inbound policy",
		}
	}
	// Unwrap makes the transport buffer EVERY eligible response body; a negative cap means
	// "no limit", so the trio lets a counterparty exhaust memory one response at a time.
	// No half is wrong alone — refuse only the combination, with the code RoundTrip uses.
	if b.joseConfig.Envelope != nil && b.joseConfig.Inbound != nil && b.joseConfig.MaxResponseBytes < 0 {
		return errEnvelopeUnbounded("Envelope cannot be combined with an unbounded MaxResponseBytes")
	}
	outbound, err := normalizedJOSEPolicy(b.joseConfig.Outbound)
	if err != nil {
		return err
	}
	inbound, err := normalizedJOSEPolicy(b.joseConfig.Inbound)
	if err != nil {
		return err
	}
	b.joseConfig.Outbound, b.joseConfig.Inbound = outbound, inbound
	return nil
}

// normalizedJOSEPolicy returns a validated copy of p with unset algorithms filled from
// the jose package defaults. Defaults must be applied before Validate: a zero SigAlg is
// not in the allowlist, so an otherwise-valid policy that omits algorithms would fail.
func normalizedJOSEPolicy(p *jose.Policy) (*jose.Policy, error) {
	if p == nil {
		return nil, nil
	}
	cp := *p
	// Mirrors jose/policy.go's bare-mode validation, which rejects a bare policy that
	// names a SigAlg (validateBareDirection owns that rule): bare mode signs nothing, so
	// filling the default in here would turn every valid bare policy into a Build failure.
	if cp.SigAlg == "" && cp.Mode != jose.SealModeBareJWE {
		cp.SigAlg = jose.DefaultSigAlg
	}
	if cp.KeyAlg == "" {
		cp.KeyAlg = jose.DefaultKeyAlg
	}
	if cp.Enc == "" {
		cp.Enc = jose.DefaultEnc
	}
	if cp.Cty == "" {
		cp.Cty = jose.DefaultCty
	}
	if err := cp.Validate(); err != nil {
		return nil, err
	}
	return &cp, nil
}

// addTransportWrapper registers a RoundTripper layer applied at Build time.
// A wrapper that rewrites the body registers at layerBodyTransform; one that only
// reads the body to sign it registers at layerSigner, so the signature covers the
// rewritten bytes. Two obligations the type system cannot express:
//
//  1. A layer that reads the body owes the layer below a re-readable body plus a
//     matching GetBody — as JOSETransport.wrapRequest does — or redirect and
//     HTTP/2 replay paths resend an empty payload under a signature computed
//     over the real one.
//  2. RoundTrip must close req.Body before any error return that precedes
//     draining it; after a failed send, http.Client.do sets reqBodyClosed and
//     skips its own close, so the caller's body leaks.
func (b *Builder) addTransportWrapper(layer transportLayer, wrap func(nethttp.RoundTripper) nethttp.RoundTripper) {
	if b.chain == nil {
		b.chain = &transportChain{}
	}
	b.chain.byLayer[layer] = append(b.chain.byLayer[layer], wrap)
}

// defaultTransportShim stands in for a missing WithTransport base so chain wrappers
// never receive a nil inner. It resolves nethttp.DefaultTransport per request rather
// than capturing it at Build, because consumers replace that global after a client is
// built (gock, httpmock, APM agents) — the same constraint WithTLSConfig documents.
type defaultTransportShim struct{}

func (defaultTransportShim) RoundTrip(req *nethttp.Request) (*nethttp.Response, error) {
	rt := nethttp.DefaultTransport
	if rt == nil {
		return nil, errors.New("httpclient: net/http.DefaultTransport is nil, so the transport chain has no base")
	}
	return rt.RoundTrip(req)
}

// resolveTransport applies registered wrappers to the base transport innermost
// first; within a layer the first registered wrapper ends up innermost. Returns nil
// when there is neither a base transport nor a wrapper, so Build leaves the
// http.Client's own Transport untouched.
func (b *Builder) resolveTransport() nethttp.RoundTripper {
	rt := b.transport
	if b.chain == nil {
		return rt
	}
	if rt == nil {
		rt = defaultTransportShim{}
	}
	for _, wrappers := range b.chain.byLayer {
		for _, wrap := range wrappers {
			rt = wrap(rt)
		}
	}
	return rt
}

// discardsClientTransport reports one of the three compositions that silently
// drop the previous occupant of the base-transport slot: a registered wrapper
// with no WithTransport base replaces the WithHTTPClient client's own
// Transport, so requests dial via nethttp.DefaultTransport. See
// discardsTLSConfig and discardsProvidedTransport for the others. Build fails
// construction and returns an error when this reports true.
func (b *Builder) discardsClientTransport() bool {
	return b.transport == nil && b.chain != nil && b.httpClient != nil && b.httpClient.Transport != nil
}

// discardsTLSConfig reports WithTLSConfig's material displaced by a later
// WithTransport, unless the replacement decides its own TLS — the same
// predicate the compose direction uses, so neither call order can drift.
func (b *Builder) discardsTLSConfig() bool {
	if b.displacedBase != baseTLS {
		return false
	}
	replacement, ok := b.transport.(*nethttp.Transport)
	return !ok || !transportCarriesTLSMaterial(replacement)
}

// discardsProvidedTransport is the mirror of discardsTLSConfig: WithTransport's
// RoundTripper was displaced by a later WithTLSConfig. Cleared by WithTLSConfig
// when baseTransportForTLS reports the incumbent carried no TLS material to lose.
func (b *Builder) discardsProvidedTransport() bool { return b.displacedBase == baseTransport }

// WithRequestInterceptor adds a request interceptor
func (b *Builder) WithRequestInterceptor(interceptor RequestInterceptor) *Builder {
	b.config.RequestInterceptors = append(b.config.RequestInterceptors, interceptor)
	return b
}

// WithResponseInterceptor adds a response interceptor
func (b *Builder) WithResponseInterceptor(interceptor ResponseInterceptor) *Builder {
	b.config.ResponseInterceptors = append(b.config.ResponseInterceptors, interceptor)
	return b
}

// ErrUnsafeTransportComposition is returned by Build when a builder
// composition would silently discard TLS material or a caller-supplied
// transport. Match it with errors.Is, not a message-text check — see ADR-044.
var ErrUnsafeTransportComposition = errors.New("unsafe transport composition")

// Build creates the REST client. It returns an error wrapping
// ErrUnsafeTransportComposition on a base-transport-slot displacement —
// see ADR-044 for scope (what counts, what doesn't). A WithJOSE policy that
// fails jose.Policy.Validate is reported on a separate error path that carries
// the underlying *jose.Error (match it with errors.As), not that sentinel.
// WithBearerTokenFile's conflicts and its eager file read fail Build as well.
func (b *Builder) Build() (Client, error) {
	if b == nil || b.config == nil || isNilLogger(b.logger) {
		panic("httpclient: Build requires a Builder created by NewBuilder") // NOSONAR: Fail-fast on invalid initialization (manifesto: configuration errors crash at startup)
	}

	// Deep-copy the builder config to avoid sharing mutable state
	cfg := deepCopyConfig(b.config)

	var httpClient *nethttp.Client
	if b.httpClient == nil {
		httpClient = &nethttp.Client{Timeout: cfg.Timeout}
	} else {
		// Always shallow-copy the caller-provided client: Build must never mutate
		// a client the caller may reuse (e.g. across builders with different JOSE
		// policies), which would let Transport be overwritten with another
		// counterparty's JOSETransport.
		c := *b.httpClient
		if c.Timeout == 0 {
			c.Timeout = cfg.Timeout
		}
		httpClient = &c
	}

	// Before resolveTransport: the wrapper closure reads b.joseConfig, so the
	// JOSETransport must be built from the normalized policies, not the raw ones.
	if err := b.normalizeJOSE(); err != nil {
		return nil, fmt.Errorf("httpclient: invalid JOSE policy: %w", err)
	}

	rt := b.resolveTransport()

	var issues []string
	if b.discardsTLSConfig() {
		issues = append(issues, "WithTransport was called after WithTLSConfig — "+
			"both fill the same base-transport slot and the last call wins, so the *tls.Config "+
			"installed by WithTLSConfig is discarded with whatever it carried (client certificate, "+
			"pinned roots, version floor), and TLS now depends entirely on the RoundTripper passed "+
			"to WithTransport; set TLSClientConfig on that transport yourself, or drop the "+
			"WithTransport call if WithTLSConfig alone is enough")
	}
	if b.discardsProvidedTransport() {
		issues = append(issues, "WithTLSConfig was called after WithTransport — "+
			"both fill the same base-transport slot and the last call wins. If the RoundTripper "+
			"passed to WithTransport is not itself a *http.Transport, it is discarded wholesale: "+
			"proxy, dialer and any TLS settings it carried are all lost, and WithTLSConfig installs "+
			"a fresh base instead. If it IS a *http.Transport, its proxy, dialer and connection-pool "+
			"settings are preserved into the new base, but its TLS material is not: a TLSClientConfig "+
			"it carried (client certificate, pinned roots, version floor) is replaced by the "+
			"*tls.Config passed to WithTLSConfig, and a DialTLS or DialTLSContext it carried is "+
			"cleared outright — net/http skips its own handshake, and so ignores the *tls.Config, "+
			"whenever a TLS dialer is set. Fold any client certificate or pinned roots into that "+
			"*tls.Config; to keep the original TLSClientConfig or TLS dialer instead, drop "+
			"WithTLSConfig and set them directly on your own transport")
	}
	if rt != nil && b.discardsClientTransport() {
		issues = append(issues, "transport wrapper registered without WithTransport — "+
			"the *http.Client passed to WithHTTPClient has its own Transport replaced and requests "+
			"dial via net/http.DefaultTransport, losing client certificates, pinned roots and proxy "+
			"settings; pass the base RoundTripper to WithTransport instead")
	}
	if len(issues) > 0 {
		return nil, fmt.Errorf("httpclient: %w: %s", ErrUnsafeTransportComposition, strings.Join(issues, "; "))
	}

	bearer, err := b.newBearerTokenFile()
	if err != nil {
		return nil, err
	}
	guardRedirects(httpClient)

	if rt != nil {
		httpClient.Transport = rt
	}

	return &client{
		httpClient:           httpClient,
		logger:               b.logger,
		config:               cfg,
		requestInterceptors:  cfg.RequestInterceptors,
		responseInterceptors: cfg.ResponseInterceptors,
		bearer:               bearer,
	}, nil
}

// deepCopyConfig creates a deep copy of the provided Config to ensure
// clients do not share mutable state (maps, slices, pointers) with the builder.
func deepCopyConfig(src *Config) *Config {
	if src == nil {
		return nil
	}

	dst := &Config{
		Timeout:            src.Timeout,
		MaxRetries:         src.MaxRetries,
		RetryDelay:         src.RetryDelay,
		LogPayloads:        src.LogPayloads,
		MaxPayloadLogBytes: src.MaxPayloadLogBytes,
		TraceIDHeader:      src.TraceIDHeader,
		EnableW3CTrace:     src.EnableW3CTrace,
		PeerName:           src.PeerName,
	}

	if src.BasicAuth != nil {
		dst.BasicAuth = &BasicAuth{
			Username: src.BasicAuth.Username,
			Password: src.BasicAuth.Password,
		}
	}

	if src.DefaultHeaders != nil {
		dst.DefaultHeaders = make(map[string]string, len(src.DefaultHeaders))
		maps.Copy(dst.DefaultHeaders, src.DefaultHeaders)
	}

	// Copy interceptors (new slice headers)
	if src.RequestInterceptors != nil {
		dst.RequestInterceptors = make([]RequestInterceptor, len(src.RequestInterceptors))
		copy(dst.RequestInterceptors, src.RequestInterceptors)
	}
	if src.ResponseInterceptors != nil {
		dst.ResponseInterceptors = make([]ResponseInterceptor, len(src.ResponseInterceptors))
		copy(dst.ResponseInterceptors, src.ResponseInterceptors)
	}

	if src.NewTraceID != nil {
		dst.NewTraceID = src.NewTraceID
	}
	if src.TraceIDExtractor != nil {
		dst.TraceIDExtractor = src.TraceIDExtractor
	}

	return dst
}

// Get performs a GET request
func (c *client) Get(ctx context.Context, req *Request) (*Response, error) {
	return c.Do(ctx, nethttp.MethodGet, req)
}

// Post performs a POST request
func (c *client) Post(ctx context.Context, req *Request) (*Response, error) {
	return c.Do(ctx, nethttp.MethodPost, req)
}

// Put performs a PUT request
func (c *client) Put(ctx context.Context, req *Request) (*Response, error) {
	return c.Do(ctx, nethttp.MethodPut, req)
}

// Patch performs a PATCH request
func (c *client) Patch(ctx context.Context, req *Request) (*Response, error) {
	return c.Do(ctx, nethttp.MethodPatch, req)
}

// Delete performs a DELETE request
func (c *client) Delete(ctx context.Context, req *Request) (*Response, error) {
	return c.Do(ctx, nethttp.MethodDelete, req)
}

type attemptResult struct {
	response    *Response
	err         error
	retry       bool
	retryReason string
}

// responseProcessingContext groups the metadata needed when handling an HTTP response.
type responseProcessingContext struct {
	attempt      int
	maxRetries   int
	start        time.Time
	callCount    int64
	traceID      string
	attemptStart time.Time
	method       string
	requestBytes int
	httpReqURL   *url.URL
	// sent is the attempt's URL as sent, for the error a failed body read returns.
	sent *url.URL
	// attemptSpan is the OTel span opened for this attempt. processHTTPResponse
	// ends it at the same point it records the per-attempt metric, so the
	// span and metric carry symmetric status/error attribution.
	attemptSpan trace.Span
	log         logger.Logger // bound to the attempt's context
}

// Do performs an HTTP request with the specified method
func (c *client) Do(ctx context.Context, method string, req *Request) (*Response, error) {
	if err := c.validateRequest(req); err != nil {
		return nil, err
	}

	start := time.Now()
	callCount := atomic.AddInt64(&c.callCount, 1)
	maxRetries := c.config.MaxRetries

	// Pre-extract host + parsed URL once for active_requests + Do-span attributes.
	// URL parse failures surface in buildRequest, not here — leave addr empty if
	// parse fails, or the authority is not trusted, so the attribute is omitted
	// rather than crashing the gauge.
	addr := ""
	var parsedURL *url.URL
	if parsed, err := url.Parse(req.URL); err == nil {
		parsedURL = trustedAuthority(parsed)
	}
	if parsedURL != nil {
		addr = parsedURL.Hostname()
	}

	active := tracking.IncActiveRequests(ctx, c.config.PeerName, method, addr)
	defer tracking.DecActiveRequests(ctx, active, c.config.PeerName, method, addr)

	// Open the parent "Do" span — the logical request rollup. Closed in defer
	// with the final attempt's outcome. Child spans per attempt are opened in
	// executeAttempt and inherit this as their parent via the returned ctx.
	ctx, doSpan := tracking.StartHTTPClientSpan(ctx, &tracking.HTTPSpanInfo{
		PeerName: c.config.PeerName,
		Method:   method,
		URL:      parsedURL,
	})
	var (
		finalStatus    int
		finalErrType   string
		finalRespBytes int
		finalErr       error
	)
	defer func() {
		// On panic, executeAttempt's recover-and-rethrow already closed the
		// attempt span with errorTypePanic; we close the Do span with the
		// same classification so the rollup span reflects the panic instead
		// of silently ending as success (statusCode=0, err=nil → unset).
		// Re-panic so caller-installed recover/log/middleware still sees it.
		//
		// SECURITY: we deliberately do NOT format the panic value into the
		// err passed to EndHTTPClientSpan — a panic with a sensitive payload
		// (e.g. `panic(authConfig)`) would otherwise reach OTel backends via
		// the exception event. Only the panic value's TYPE is included; the
		// value itself stays in the re-panic, where the caller's recover is
		// the appropriate place to capture and (carefully) log it.
		if r := recover(); r != nil {
			panicErr := fmt.Errorf("httpclient: panic during Do (type: %T)", r)
			tracking.EndHTTPClientSpan(doSpan, 0, errorTypePanic, 0, panicErr)
			panic(r)
		}
		tracking.EndHTTPClientSpan(doSpan, finalStatus, finalErrType, finalRespBytes, finalErr)
	}()

	ctx = withCallTraceIDs(ctx, c.config.NewTraceID)
	for attempt := 0; ; attempt++ {
		result := c.executeAttempt(ctx, method, req, attempt, maxRetries, start, callCount)
		if result.retry {
			tracking.IncRetry(ctx, c.config.PeerName, method, result.retryReason)
			continue
		}
		if result.response != nil {
			finalStatus = result.response.StatusCode
			finalRespBytes = len(result.response.Body)
		}
		if result.err != nil {
			finalErr = result.err
			finalErrType = classifyError(result.err)
		}
		return result.response, result.err
	}
}

func (c *client) executeAttempt(
	ctx context.Context,
	method string,
	req *Request,
	attempt, maxRetries int,
	start time.Time,
	callCount int64,
) attemptResult {
	httpReq, err := c.buildRequest(ctx, method, req)
	if err != nil {
		// Pre-roundtrip build failure: do NOT record a metric/span observation.
		return attemptResult{err: err}
	}

	// The URL as sent, for every sink that runs after the send: a response interceptor
	// or a RoundTripper can rewrite httpReq.URL. The attempt's span and metrics read it
	// only when its authority is trusted.
	sent := sentURL(httpReq.URL)
	telemetryURL := trustedAuthority(sent)

	// Open the child attempt span as a child of the parent Do span on ctx.
	// Rebind the request to attemptCtx so the W3C trace-context injection that
	// follows reflects the attempt span's trace/span IDs.
	attemptCtx, attemptSpan := tracking.StartHTTPClientSpan(ctx, &tracking.HTTPSpanInfo{
		PeerName:    c.config.PeerName,
		Method:      method,
		URL:         telemetryURL,
		ResendCount: attempt,
	})
	// Panic safety: if anything between this point and the explicit span-end
	// in processHTTPResponse / the transport-error branch panics (a panicking
	// interceptor or RoundTripper, a body-read crash), end the attempt span
	// with an error so the exporter doesn't see a dangling span. Re-panic so
	// the caller's recovery semantics are preserved. OTel spans are
	// idempotent on End(), so this is safe even if a normal exit already
	// closed the span. Without this guard the parent Do span would still
	// close (via Do's defer) but with zero finalStatus/finalErr, silently
	// classifying a panic as success.
	defer func() {
		// SECURITY: include only the panic value's TYPE in the span error,
		// never its content (`%T` not `%v`) — a sensitive payload in
		// `panic(...)` must not reach OTel backends.
		if r := recover(); r != nil {
			panicErr := fmt.Errorf("httpclient: panic during attempt %d (type: %T)", attempt, r)
			tracking.EndHTTPClientSpan(attemptSpan, 0, errorTypePanic, 0, panicErr)
			panic(r)
		}
	}()
	httpReq = httpReq.WithContext(attemptCtx)
	if c.config.EnableW3CTrace {
		c.ensureTraceContextHeaders(httpReq)
	}

	traceHeader := c.traceHeaderName()
	traceIDForLog := httpReq.Header.Get(traceHeader)

	log := c.logger.WithContext(attemptCtx)
	c.logRequest(log, httpReq, req.Body, traceIDForLog)

	attemptStart := time.Now()
	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if httpResp != nil && httpResp.Body != nil {
			httpResp.Body.Close()
		}
		// Transport error: record metric with status 0 and classified error type.
		errType := classifyError(err)
		m := tracking.HTTPClientMeasurement{
			PeerName:     c.config.PeerName,
			Method:       method,
			URL:          telemetryURL,
			StatusCode:   0,
			ErrorType:    errType,
			ResendCount:  attempt,
			Elapsed:      time.Since(attemptStart),
			RequestBytes: len(req.Body),
		}
		tracking.RecordHTTPClientMetrics(ctx, &m)
		tracking.EndHTTPClientSpan(attemptSpan, 0, errType, 0, err)
		return c.handleExecutionError(ctx, err, sent, attempt, maxRetries)
	}

	respCtx := &responseProcessingContext{
		attempt:      attempt,
		maxRetries:   maxRetries,
		start:        start,
		callCount:    callCount,
		traceID:      traceIDForLog,
		attemptStart: attemptStart,
		method:       method,
		requestBytes: len(req.Body),
		httpReqURL:   telemetryURL,
		sent:         sent,
		attemptSpan:  attemptSpan,
		log:          log,
	}
	return c.processHTTPResponse(ctx, httpReq, httpResp, respCtx)
}

func (c *client) handleExecutionError(ctx context.Context, err error, sent *url.URL, attempt, maxRetries int) attemptResult {
	retry, handledErr := c.handleExecError(ctx, err, sent, attempt, maxRetries)
	if handledErr != nil {
		return attemptResult{err: handledErr}
	}
	if retry {
		// Derive retry.reason from classifyError so it agrees with the
		// error.type attribute recorded on the duration histogram. Using a
		// separate isTimeout call here previously caused divergence: a dial
		// timeout was labeled error.type="connection_error" but
		// retry.reason="timeout" because isTimeout matches net.Error.Timeout().
		errType := classifyError(err)
		reason := retryReasonNetwork
		if errType == errorTypeTimeout || errType == errorTypeContextCanceled {
			reason = retryReasonTimeout
		}
		return attemptResult{retry: true, retryReason: reason}
	}
	return attemptResult{err: executionError(err, sent)}
}

// executionError types a terminal transport error. One that already carries a ClientError
// — the JOSE transport's over-cap ValidationError, say — returns that ClientError itself;
// anything else is wrapped as a NetworkError whose *url.Error names sent, the URL of the
// attempt, as renderTarget renders it (see redactTransportError).
func executionError(err error, sent *url.URL) error {
	var clientErr ClientError
	if errors.As(err, &clientErr) {
		return clientErr
	}
	return NewNetworkError(errMsgRequestExecutionFailed, redactTransportError(err, sent))
}

func (c *client) processHTTPResponse(
	ctx context.Context,
	httpReq *nethttp.Request,
	httpResp *nethttp.Response,
	respCtx *responseProcessingContext,
) attemptResult {
	resp, err := c.buildResponse(ctx, respCtx, httpReq, httpResp)
	if err != nil {
		// The wire was hit and the server returned a status code, but the response
		// could not be successfully assembled (interceptor error or body-read failure).
		// Per the "exactly once per attempt that reaches the wire" rule, record the
		// histogram observation here before delegating to the error handler.
		errType := classifyError(err)
		m := tracking.HTTPClientMeasurement{
			PeerName:      c.config.PeerName,
			Method:        respCtx.method,
			URL:           respCtx.httpReqURL,
			StatusCode:    httpResp.StatusCode,
			ErrorType:     errType,
			ResendCount:   respCtx.attempt,
			Elapsed:       time.Since(respCtx.attemptStart),
			RequestBytes:  respCtx.requestBytes,
			ResponseBytes: 0,
		}
		tracking.RecordHTTPClientMetrics(ctx, &m)
		// End the attempt span using the upstream status code (the wire was hit),
		// but include errType so the OTel error.type attribute carries the build
		// failure classification — symmetric with the metric's ErrorType.
		tracking.EndHTTPClientSpan(respCtx.attemptSpan, httpResp.StatusCode, errType, 0, err)
		return c.handleResponseBuildError(ctx, err, respCtx.attempt, respCtx.maxRetries)
	}
	// Record per-attempt metric for successful roundtrip (including HTTP error status codes).
	m := tracking.HTTPClientMeasurement{
		PeerName:      c.config.PeerName,
		Method:        respCtx.method,
		URL:           respCtx.httpReqURL,
		StatusCode:    resp.StatusCode,
		ErrorType:     classifyError(nil),
		ResendCount:   respCtx.attempt,
		Elapsed:       time.Since(respCtx.attemptStart),
		RequestBytes:  respCtx.requestBytes,
		ResponseBytes: len(resp.Body),
	}
	tracking.RecordHTTPClientMetrics(ctx, &m)
	// End the attempt span with the response's status code so OTel client-span
	// status mapping (4xx unset, 5xx Error) is applied even when this attempt
	// results in a retry. This is symmetric with the metric emission cadence.
	tracking.EndHTTPClientSpan(respCtx.attemptSpan, resp.StatusCode, "", len(resp.Body), nil)
	return c.finalizeResponse(ctx, resp, respCtx)
}

func (c *client) handleResponseBuildError(ctx context.Context, err error, attempt, maxRetries int) attemptResult {
	retry, handledErr := c.handleBuildRespError(ctx, err, attempt, maxRetries)
	if handledErr != nil {
		return attemptResult{err: handledErr}
	}
	if retry {
		return attemptResult{retry: true, retryReason: retryReasonBuildResponse}
	}
	return attemptResult{err: err}
}

func (c *client) finalizeResponse(ctx context.Context, resp *Response, respCtx *responseProcessingContext) attemptResult {
	if IsSuccessStatus(resp.StatusCode) {
		c.logResponse(respCtx.log, resp, respCtx.traceID)
		return attemptResult{response: resp}
	}

	retry, err := c.shouldRetryStatus(ctx, resp.StatusCode, respCtx.attempt, respCtx.maxRetries)
	if err != nil {
		return attemptResult{response: resp, err: err}
	}
	if retry {
		return attemptResult{retry: true, retryReason: retryReason5xx}
	}

	c.logResponse(respCtx.log, resp, respCtx.traceID)
	return attemptResult{
		response: resp,
		err: NewHTTPError(
			fmt.Sprintf("HTTP request failed with status %d", resp.StatusCode),
			resp.StatusCode,
			resp.Body,
		),
	}
}

// handleExecError delegates to shouldRetryOnError and normalizes its results.
func (c *client) handleExecError(ctx context.Context, err error, sent *url.URL, attempt, maxRetries int) (bool, error) {
	cont, herr := c.shouldRetryOnError(ctx, err, sent, attempt, maxRetries)
	if herr != nil {
		return false, herr
	}
	return cont, nil
}

// handleBuildRespError delegates to shouldRetryOnBuildRespError and normalizes its results.
func (c *client) handleBuildRespError(ctx context.Context, err error, attempt, maxRetries int) (bool, error) {
	cont, herr := c.shouldRetryOnBuildRespError(ctx, err, attempt, maxRetries)
	if herr != nil {
		return false, herr
	}
	return cont, nil
}

// shouldRetryOnError determines whether to retry after a request execution error
// and waits with context if appropriate. Returns (true, nil) to retry, or (false, err)
// when no retry should occur and an error should be propagated.
func (c *client) shouldRetryOnError(ctx context.Context, err error, sent *url.URL, attempt, maxRetries int) (bool, error) {
	// Terminal: the peer answered 2xx, so it already honored the request. A retry would
	// re-send it — duplicating any non-idempotent side effect — and the verdict cannot
	// change, since the JOSE transport refused the response itself, not a transport fault.
	// A refused redirect downgrade is terminal too: every retry meets the same redirect.
	if errors.Is(err, ErrJOSEPlaintextResponse) || errors.Is(err, errJOSERejectedSuccess) ||
		errors.Is(err, ErrRedirectDowngrade) {
		return false, executionError(err, sent)
	}
	if c.isTimeout(err) {
		if attempt < maxRetries {
			if werr := c.backoffWithContext(ctx, attempt); werr != nil {
				return false, werr
			}
			return true, nil
		}
		return false, NewTimeoutError("request timeout", c.config.Timeout)
	}
	if attempt < maxRetries {
		if werr := c.backoffWithContext(ctx, attempt); werr != nil {
			return false, werr
		}
		return true, nil
	}
	return false, executionError(err, sent)
}

// shouldRetryOnBuildRespError handles errors that occur while building the response
// and decides whether to retry based on error type and attempt count.
func (c *client) shouldRetryOnBuildRespError(ctx context.Context, err error, attempt, maxRetries int) (bool, error) {
	if attempt < maxRetries && IsErrorType(err, NetworkError) {
		if werr := c.backoffWithContext(ctx, attempt); werr != nil {
			return false, werr
		}
		return true, nil
	}
	return false, err
}

// shouldRetryStatus decides whether to retry based on HTTP status code and waits
// for the backoff delay while honoring context cancellation.
func (c *client) shouldRetryStatus(ctx context.Context, statusCode, attempt, maxRetries int) (bool, error) {
	if c.isRetryableStatus(statusCode) && attempt < maxRetries {
		if werr := c.backoffWithContext(ctx, attempt); werr != nil {
			return false, werr
		}
		return true, nil
	}
	return false, nil
}

// backoffDelay returns the exponential backoff delay for the given attempt,
// using RetryDelay as the base and capping to a reasonable maximum.
func (c *client) backoffDelay(attempt int) time.Duration {
	base := c.config.RetryDelay
	if base <= 0 {
		base = defaultBackoffBase
	}
	d := c.rawBackoff(attempt)
	// Full jitter: random duration in [0, d)
	if d <= 0 {
		return base
	}
	maxN := big.NewInt(int64(d))
	n, err := crand.Int(crand.Reader, maxN)
	if err != nil {
		// On RNG failure, fall back to the full delay
		return d
	}
	return time.Duration(n.Int64())
}

// rawBackoff is the raw (pre-jitter) HTTP retry series. Zero-value handling
// and the attempt cap stay here, not in the shared helper: a tiny RetryDelay
// with a huge attempt used to stop growing at maxBackoffAttempt, and
// Saturating alone would keep doubling until maxBackoffDuration.
func (c *client) rawBackoff(attempt int) time.Duration {
	base := c.config.RetryDelay
	if base <= 0 {
		base = defaultBackoffBase
	}
	// Clamp the attempt so a tiny RetryDelay cannot grow past the pre-helper
	// exponent ceiling. Written as min so `>` vs `>=` is not an equivalent mutant.
	return backoff.Saturating(base, maxBackoffDuration, min(attempt, maxBackoffAttempt))
}

// backoffWithContext waits for the backoff delay or returns early if the context is done.
func (c *client) backoffWithContext(ctx context.Context, attempt int) error {
	d := c.backoffDelay(attempt)
	if d <= 0 {
		// Yield to scheduler but remain cancellable
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *client) validateRequest(req *Request) error {
	if req == nil {
		return NewValidationError("request cannot be nil", "request")
	}
	if req.URL == "" {
		return NewValidationError("URL cannot be empty", "url")
	}
	return nil
}

// extractTraceID returns the trace ID to send under header: the extractor's when
// outboundTraceID accepts it, else the id the call mints.
func (c *client) extractTraceID(ctx context.Context, header string) string {
	if c.config != nil && c.config.TraceIDExtractor != nil {
		if traceID, ok := c.config.TraceIDExtractor(ctx); ok {
			if id := outboundTraceID(header, traceID); id != "" {
				return id
			}
		}
	}
	return mintedTraceID(ctx, header)
}

func (c *client) traceHeaderName() string {
	if c.config != nil && c.config.TraceIDHeader != "" {
		return c.config.TraceIDHeader
	}
	return gobrickstrace.HeaderXRequestID
}

// applyHeaders applies headers to the HTTP request. W3C trace-context headers
// (`traceparent` / `tracestate`) are NOT injected here — they're injected per
// attempt in executeAttempt AFTER the attempt span starts, so the propagator
// can write a traceparent that matches the active attempt span's IDs.
func (c *client) applyHeaders(httpReq *nethttp.Request, req *Request) {
	applyHeaderMap(httpReq.Header, c.config.DefaultHeaders)
	applyHeaderMap(httpReq.Header, req.Headers)
	c.ensureContentTypeHeader(httpReq, req.Body)
	c.ensureTraceIDHeader(httpReq)
}

func applyHeaderMap(dst nethttp.Header, headers map[string]string) {
	if len(headers) == 0 {
		return
	}
	for key, value := range headers {
		dst.Set(key, value)
	}
}

func (c *client) ensureContentTypeHeader(httpReq *nethttp.Request, body []byte) {
	if body == nil {
		return
	}
	if httpReq.Header.Get(headerContentType) == "" {
		httpReq.Header.Set(headerContentType, mimeApplicationJSON)
	}
}

func (c *client) ensureTraceIDHeader(httpReq *nethttp.Request) {
	headerName := c.traceHeaderName()
	if httpReq.Header.Get(headerName) != "" {
		return
	}
	httpReq.Header.Set(headerName, c.extractTraceID(httpReq.Context(), headerName))
}

// ensureTraceContextHeaders injects W3C trace-context headers per attempt.
//
// Precedence (highest first):
//  1. An explicit `traceparent` already on the request — left untouched. This
//     covers two cases: (a) a caller pinned a specific traceparent via
//     `Request.Headers`, e.g. to thread a vendor-supplied trace through the
//     client; (b) an upstream propagator wrapper (e.g. otelhttp.NewTransport)
//     has already injected its own traceparent.
//  2. A recording span is on ctx (the per-attempt span this package opens, or
//     a surrounding span from upstream middleware) → delegate to
//     `otel.GetTextMapPropagator().Inject`, which writes a traceparent that
//     carries the active span's trace/span IDs and joins the wider trace.
//  3. No span on ctx → legacy synthetic path: use a traceparent inherited
//     from context, or generate a fresh one. Preserves backward compatibility
//     for callers wiring httpclient without OTel.
//
// `tracestate` follows the same precedence — only set when not already on
// the request.
func (c *client) ensureTraceContextHeaders(httpReq *nethttp.Request) {
	ctx := httpReq.Context()
	if httpReq.Header.Get(gobrickstrace.HeaderTraceParent) != "" {
		// Caller-supplied or already-injected traceparent wins. Don't
		// touch tracestate either — they're a pair.
		return
	}
	if span := trace.SpanFromContext(ctx); span.SpanContext().IsValid() {
		otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(httpReq.Header))
		return
	}
	if tp, ok := gobrickstrace.ParentFromContext(ctx); ok {
		httpReq.Header.Set(gobrickstrace.HeaderTraceParent, tp)
	} else {
		httpReq.Header.Set(gobrickstrace.HeaderTraceParent, gobrickstrace.GenerateTraceParent())
	}
	if httpReq.Header.Get(gobrickstrace.HeaderTraceState) == "" {
		if ts, ok := gobrickstrace.StateFromContext(ctx); ok {
			httpReq.Header.Set(gobrickstrace.HeaderTraceState, ts)
		}
	}
}

func (c *client) applyAuth(httpReq *nethttp.Request, req *Request) {
	// Request-specific auth takes precedence
	auth := req.Auth
	if auth == nil {
		auth = c.config.BasicAuth
	}

	if auth != nil {
		httpReq.SetBasicAuth(auth.Username, auth.Password)
	}
}

// buildRequest constructs an *http.Request, applies headers/auth, and runs request interceptors.
func (c *client) buildRequest(ctx context.Context, method string, req *Request) (*nethttp.Request, error) {
	var body io.Reader
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}

	httpReq, err := nethttp.NewRequestWithContext(ctx, method, req.URL, body)
	if err != nil {
		return nil, NewNetworkError("failed to create HTTP request", redactInvalidURL(err))
	}

	c.applyHeaders(httpReq, req)
	c.applyAuth(httpReq, req)
	if c.bearer != nil {
		c.bearer.apply(httpReq)
	}

	if err := c.runRequestInterceptors(ctx, httpReq); err != nil {
		return nil, NewInterceptorError("request interceptor failed", "request", err)
	}
	return httpReq, nil
}

// buildResponse runs response interceptors, reads body, and builds a Response.
func (c *client) buildResponse(
	ctx context.Context, respCtx *responseProcessingContext, httpReq *nethttp.Request, httpResp *nethttp.Response,
) (*Response, error) {
	defer httpResp.Body.Close()

	if err := c.runResponseInterceptors(ctx, httpReq, httpResp); err != nil {
		return nil, NewInterceptorError("response interceptor failed", "response", err)
	}

	respBody, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return nil, NewNetworkError("failed to read response body", safeReason(err, finalHop(httpResp), respCtx.sent))
	}

	elapsed := time.Since(respCtx.start)
	return &Response{
		StatusCode: httpResp.StatusCode,
		Body:       respBody,
		Headers:    httpResp.Header,
		Stats: Stats{
			ElapsedTime: elapsed,
			CallCount:   respCtx.callCount,
		},
	}, nil
}

func (c *client) isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (c *client) isRetryableStatus(code int) bool {
	return code >= httpStatusServerErrorMin && code < httpStatusServerErrorMax
}

// classifyError maps a typed/wrapped error to the OTel error.type enum value.
// Returns "" when err is nil (including for HTTP error status codes — those carry
// the signal via http.response.status_code, not error.type, per OTel guidance).
//
// Check ordering rationale:
//  1. nil → ""
//  2. context.Canceled → "context_canceled"
//  3. Framework TimeoutError / context.DeadlineExceeded → "timeout"
//  4. InterceptorError — checked BEFORE all errors.As chains because
//     interceptorError.Unwrap() exposes its cause; without this guard,
//     errors.As would traverse the chain and match the wrapped net type
//     (e.g. *net.DNSError inside an interceptor failure would be
//     mis-labeled "name_resolution_error" instead of "interceptor_failed").
//  5. *net.DNSError — must precede the generic net.Error.Timeout() check
//     because *net.DNSError implements net.Error and Timeout() can return
//     true for timed-out lookups; matching it here keeps the label specific.
//  6. TLS errors.
//  7. Dial OpError — must precede the generic net.Error.Timeout() check so
//     a dial that times out is labeled "connection_error", not "timeout".
//  8. Generic net.Error.Timeout() — read-deadline exceeded and similar.
//  9. Catch-all → "_OTHER".
func classifyError(err error) string {
	if err == nil {
		return ""
	}
	// Context canceled (check before deadline so Canceled isn't shadowed).
	if errors.Is(err, context.Canceled) {
		return errorTypeContextCanceled
	}
	// Framework-typed timeout or context deadline exceeded.
	if IsErrorType(err, TimeoutError) || errors.Is(err, context.DeadlineExceeded) {
		return errorTypeTimeout
	}
	// Interceptor failure — must precede all errors.As network-type checks so
	// that an interceptor wrapping a *net.DNSError/*net.OpError/tls error is
	// labeled "interceptor_failed", not the wrapped cause's type.
	if IsErrorType(err, InterceptorError) {
		return errorTypeInterceptorFailed
	}
	// DNS resolution failure — must precede the generic net.Error.Timeout() check
	// because *net.DNSError implements net.Error and Timeout() can return true for
	// timed-out lookups; matching it here keeps the label specific.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return errorTypeNameResolution
	}
	// TLS errors.
	var tlsRecordErr *tls.RecordHeaderError
	if errors.As(err, &tlsRecordErr) {
		return errorTypeTLS
	}
	var tlsCertErr *tls.CertificateVerificationError
	if errors.As(err, &tlsCertErr) {
		return errorTypeTLS
	}
	// Dial connection failure — must precede the generic net.Error.Timeout() check
	// so a dial that times out is labeled "connection_error", not "timeout".
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == netOpDial {
		return errorTypeConnection
	}
	// Generic net-layer timeout (e.g. read deadline exceeded) that did not match
	// any of the more specific types above.
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return errorTypeTimeout
	}
	// Any other wrapped network error or unknown error.
	return errorTypeOther
}

func (c *client) runRequestInterceptors(ctx context.Context, req *nethttp.Request) error {
	for _, interceptor := range c.requestInterceptors {
		if err := interceptor(ctx, req); err != nil {
			return err
		}
	}
	return nil
}

func (c *client) runResponseInterceptors(ctx context.Context, req *nethttp.Request, resp *nethttp.Response) error {
	for _, interceptor := range c.responseInterceptors {
		if err := interceptor(ctx, req, resp); err != nil {
			return err
		}
	}
	return nil
}

// isJSONContentType reports whether ct is an application/json or *+json media type.
// Parameters such as "; charset=utf-8" are stripped before the check.
func isJSONContentType(ct string) bool {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	return ct == mimeApplicationJSON || strings.HasSuffix(ct, "+json")
}

// appendBodyPreview attaches body size, a truncation flag, and a filtered
// preview to dbg. Returns dbg untouched when there is no body.
// Callers must hold the `c.config != nil && c.config.LogPayloads` guard.
func (c *client) appendBodyPreview(dbg logger.LogEvent, body []byte, ct string) logger.LogEvent {
	if len(body) == 0 {
		return dbg
	}
	limit := c.config.MaxPayloadLogBytes
	if limit <= 0 {
		limit = defaultMaxPayloadLogBytes
	}
	preview := body
	truncated := false
	if len(preview) > limit {
		preview = preview[:limit]
		truncated = true
	}
	dbg = dbg.Int("body_size", len(body)).
		Str("body_truncated", strconv.FormatBool(truncated))
	return logBodyPreview(dbg, preview, ct)
}

// logBodyPreview appends body-preview fields to dbg and returns the updated event.
// JSON object roots are parsed and filter-walked via Interface so SensitiveDataFilter
// can mask sensitive keys. Non-JSON, JSON primitive/array roots, and parse failures
// log only metadata (content-type + byte count) — primitive/array roots cannot be
// key-walked by the filter, so dropping them is the safe default.
func logBodyPreview(dbg logger.LogEvent, preview []byte, ct string) logger.LogEvent {
	if !isJSONContentType(ct) {
		return dbg.Str("body_content_type", ct).Int("body_preview_dropped", len(preview))
	}
	var parsed any
	if err := json.Unmarshal(preview, &parsed); err != nil {
		return dbg.Str("body_content_type", ct).Str("body_preview_status", "json_parse_failed").Int("body_preview_dropped", len(preview))
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		// JSON primitive/array root — SensitiveDataFilter can only walk map keys;
		// drop rather than log a value it cannot inspect.
		return dbg.Str("body_content_type", ct).Int("body_preview_dropped", len(preview))
	}
	return dbg.Interface("body_preview", m)
}

// logRequest logs the outgoing request through log, bound to the attempt's context.
func (c *client) logRequest(log logger.Logger, httpReq *nethttp.Request, body []byte, traceID string) {
	// Info-level: only metadata to avoid leaking PII/secrets
	target := renderTarget(httpReq.URL)
	infoEvent := withRequestID(log.Info().
		Str("direction", "outbound").
		Str("method", httpReq.Method).
		Str("url", target), traceID)
	if headerCount := len(httpReq.Header); headerCount > 0 {
		infoEvent.Int("header_count", headerCount)
	}
	if len(body) > 0 {
		infoEvent.Int("body_size", len(body))
	}
	infoEvent.Msg("REST client request")

	// Optional debug payload logging, gated by config
	if c.config != nil && c.config.LogPayloads {
		// Skip field building when the debug event is dropped: this block otherwise
		// pays a reflective filter walk over the header map. DEBUG is below
		// WarnLevel, so the adapter's Msg -> trackSeverity hook is a no-op and
		// skipping Msg is safe.
		if dbg := log.Debug(); dbg.Enabled() {
			dbg = withRequestID(dbg.Str("direction", "outbound").
				Str("method", httpReq.Method).
				Str("url", target), traceID)
			if len(httpReq.Header) > 0 {
				// Headers go through logger filter to mask sensitive keys/values
				dbg = dbg.Interface("headers", httpReq.Header)
			}
			dbg = c.appendBodyPreview(dbg, body, httpReq.Header.Get(headerContentType))
			dbg.Msg("REST client request")
		}
	}
}

// withRequestID adds request_id only when trace.ValidateRequestID accepts traceID, whatever
// header or source it came from: the field names only the value the request carried. The
// context's id is the line's correlation_id.
// A disabled event skips the check, keeping the request path free of it when logging is off.
func withRequestID(event logger.LogEvent, traceID string) logger.LogEvent {
	if !event.Enabled() {
		return event
	}
	if id := gobrickstrace.ValidateRequestID(traceID); id != "" {
		return event.Str("request_id", id)
	}
	return event
}

// logResponse logs the incoming response through log, bound to the attempt's context.
func (c *client) logResponse(log logger.Logger, resp *Response, traceID string) {
	// Info-level: only metadata to avoid leaking PII/secrets
	infoEvent := withRequestID(log.Info().
		Str("direction", "inbound").
		Int("status", resp.StatusCode).
		Dur("elapsed", resp.Stats.ElapsedTime).
		Int64("call_count", resp.Stats.CallCount), traceID)
	if len(resp.Body) > 0 {
		infoEvent.Int("body_size", len(resp.Body))
	}
	// Headers are not logged at info level to minimize risk
	infoEvent.Msg("REST client response")

	// Optional debug payload logging, gated by config
	if c.config != nil && c.config.LogPayloads {
		// Same guard as logRequest.
		if dbg := log.Debug(); dbg.Enabled() {
			dbg = withRequestID(dbg.Str("direction", "inbound").
				Int("status", resp.StatusCode).
				Dur("elapsed", resp.Stats.ElapsedTime).
				Int64("call_count", resp.Stats.CallCount), traceID)
			dbg = c.appendBodyPreview(dbg, resp.Body, resp.Headers.Get(headerContentType))
			if len(resp.Headers) > 0 {
				// Response headers go through logger filter to mask sensitive keys/values
				dbg = dbg.Interface("headers", resp.Headers)
			}
			dbg.Msg("REST client response")
		}
	}
}
