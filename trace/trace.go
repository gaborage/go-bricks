package trace

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// contextKey is the type for context keys to avoid collisions
type contextKey string

const (
	// traceIDKey is the context key for trace ID values
	traceIDKey contextKey = "trace_id"
	// traceParentKey is the context key for W3C Trace Context header value
	traceParentKey contextKey = "traceparent"
	// traceStateKey is the context key for W3C tracestate header value
	traceStateKey contextKey = "tracestate"
	// HeaderXRequestID is the standard header name for request tracing
	HeaderXRequestID = "X-Request-ID"
	// HeaderTraceParent is the W3C trace context header name
	HeaderTraceParent = "traceparent"
	// HeaderTraceState is the W3C trace context "tracestate" header name
	HeaderTraceState = "tracestate"
)

// WithTraceID adds a trace ID to the context
func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceIDKey, traceID)
}

// IDFromContext returns a trace ID from context if present
func IDFromContext(ctx context.Context) (string, bool) {
	if traceID, ok := ctx.Value(traceIDKey).(string); ok && traceID != "" {
		return traceID, true
	}
	return "", false
}

// EnsureTraceID returns an existing trace ID from context or generates a new one
func EnsureTraceID(ctx context.Context) string {
	if traceID, ok := IDFromContext(ctx); ok {
		return traceID
	}
	return uuid.New().String()
}

// WithTraceParent adds a W3C traceparent value to the context
func WithTraceParent(ctx context.Context, traceParent string) context.Context {
	return context.WithValue(ctx, traceParentKey, traceParent)
}

// ParentFromContext returns a traceparent from context if present
func ParentFromContext(ctx context.Context) (string, bool) {
	if tp, ok := ctx.Value(traceParentKey).(string); ok && tp != "" {
		return tp, true
	}
	return "", false
}

// WithTraceState adds a W3C tracestate value to the context
func WithTraceState(ctx context.Context, traceState string) context.Context {
	return context.WithValue(ctx, traceStateKey, traceState)
}

// StateFromContext returns a tracestate from context if present
func StateFromContext(ctx context.Context) (string, bool) {
	if ts, ok := ctx.Value(traceStateKey).(string); ok && ts != "" {
		return ts, true
	}
	return "", false
}

// GenerateTraceParent creates a minimal W3C traceparent header value.
// Format: version(2)-trace-id(32)-span-id(16)-flags(2), e.g., "00-<32>-<16>-01"
func GenerateTraceParent() string {
	traceID := make([]byte, 16)
	spanID := make([]byte, 8)
	if _, err := crand.Read(traceID); err != nil {
		traceID = []byte(strings.Repeat("\x00", 16))
	}
	if _, err := crand.Read(spanID); err != nil {
		spanID = []byte(strings.Repeat("\x00", 8))
	}
	if allZero(traceID) {
		traceID[len(traceID)-1] = 0x01
	}
	if allZero(spanID) {
		spanID[len(spanID)-1] = 0x01
	}
	return "00-" + strings.ToLower(hex.EncodeToString(traceID)) + "-" + strings.ToLower(hex.EncodeToString(spanID)) + "-01"
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// HeaderAccessor provides a simple interface for reading and writing headers
type HeaderAccessor interface {
	Get(key string) any
	Set(key string, value any)
}

// ExtractFromHeaders extracts trace context from transport headers
func ExtractFromHeaders(ctx context.Context, headers HeaderAccessor) context.Context {
	if headers == nil {
		return ctx
	}

	// Each step reports whether THIS carrier supplied the value, never whether one
	// is present in ctx. A ctx arriving with a caller's identifiers is normal, and
	// mixing those with a carrier's produces a delivery that straddles two traces:
	// the handler logging under one while the span parent is another, and the
	// first trace's tracestate re-emitted under the second.
	traceCtx, carriedID := extractRequestID(ctx, headers)
	traceCtx, carriedParent := extractTraceParent(traceCtx, headers, carriedID)
	return extractTraceState(traceCtx, headers, carriedParent)
}

// extractRequestID extracts the X-Request-ID header. Validation runs AFTER
// coercion, because safeToString renders any AMQP field type — []byte, ints, a
// nested Table as map[k:v] — and the charset rejects those renderings naturally.
//
// A rejected value plants nothing and returns ctx unchanged, which is what opens
// extractTraceParent's derivation guard so the traceparent-derived id wins
// instead. Discarding rather than truncating is deliberate: see ValidateRequestID.
func extractRequestID(ctx context.Context, headers HeaderAccessor) (traceCtx context.Context, carried bool) {
	if v := headers.Get(HeaderXRequestID); v != nil {
		if traceID := ValidateRequestID(safeToString(v)); traceID != "" {
			return WithTraceID(ctx, traceID), true
		}
	}
	return ctx, false
}

// extractTraceParent extracts traceparent header and derives trace ID if needed.
// It reports whether THIS carrier supplied a valid traceparent, which is what
// gates the tracestate that accompanies it.
func extractTraceParent(ctx context.Context, headers HeaderAccessor, carriedID bool) (traceCtx context.Context, carried bool) {
	v := headers.Get(HeaderTraceParent)
	if v == nil {
		return ctx, false
	}

	// Validate before storing anything: the raw traceparent was previously kept
	// verbatim and re-emitted on every outbound hop, and the outbound alignment
	// re-emits the raw request id whenever the traceparent is malformed — the one
	// condition under which a poisoned value escapes onto the next hop.
	tp := ValidateTraceParent(safeToString(v))
	if tp == "" {
		return ctx, false
	}

	ctx = WithTraceParent(ctx, tp)

	// Derive the trace ID from THIS carrier's traceparent unless this same carrier
	// also supplied a valid request id. Testing IDFromContext instead would let an
	// id inherited from the caller outrank the carrier's own parent, so the handler
	// would log under the caller's trace while its span hung under the carrier's.
	if !carriedID {
		// tp came back from ValidateTraceParent above, so the fields are exact
		// and the parser can be read directly rather than validating twice.
		ctx = WithTraceID(ctx, splitTraceParent(tp).traceID)
	}

	return ctx, true
}

// extractTraceState extracts tracestate header. carriedParent says whether the
// SAME carrier supplied a valid traceparent.
func extractTraceState(ctx context.Context, headers HeaderAccessor, carriedParent bool) context.Context {
	// tracestate only means something alongside the traceparent it accompanies.
	// Storing it without one leaves orphan state that InjectIntoHeaders would
	// re-emit attached to a trace it never belonged to. Reading the context here
	// instead would fail open twice over: a carrier with no traceparent, or with
	// a malformed one, would have its tracestate adopted by whatever traceparent
	// the caller's context already held.
	if !carriedParent {
		return ctx
	}
	if v := headers.Get(HeaderTraceState); v != nil {
		if ts := ValidateTraceState(safeToString(v)); ts != "" {
			return WithTraceState(ctx, ts)
		}
	}
	// This carrier brought a traceparent but no usable tracestate. Any tracestate
	// already in ctx annotates the CALLER's parent, so leaving it would re-emit one
	// trace's vendor state under another's traceparent. Shadow it with empty:
	// StateFromContext reports absent for "", so nothing downstream carries it.
	return WithTraceState(ctx, "")
}

// InjectIntoHeaders writes the trace context (X-Request-ID, traceparent, and
// optionally tracestate) into the given transport headers. Always overwrites
// any existing values. X-Request-ID comes from the same carrier as the emitted
// traceparent: a pre-set traceparent ships with its pre-set id, or its own
// trace-id when that id is not a valid string; otherwise the context's own id
// when valid, so the two ends of a hop log one id, else the trace-id of the
// traceparent being emitted, else a fresh id. The id written is always one
// ValidateRequestID accepts.
//
// HeaderXRequestID is always written, always as a Go string: a caller needing
// the outbound trace identity — the AMQP publish path does, for the message's
// CorrelationId — reads it back from that header rather than deriving its own,
// which would skip the rule above.
//
// Historically this routed through an InjectIntoHeadersWithOptions variant
// that supported a Preserve mode (set-if-missing). Preserve mode had zero
// callers across the framework, tools, and tests, so the mode-selector API
// was removed in W4-H. Add it back with a fresh design if a real consumer
// need surfaces.
func InjectIntoHeaders(ctx context.Context, headers HeaderAccessor) {
	if headers == nil {
		return
	}

	parent := computeTraceParent(ctx, headers)

	headers.Set(HeaderXRequestID, outboundRequestID(ctx, headers, parent))
	headers.Set(HeaderTraceParent, parent.value)
	injectTraceState(ctx, headers, parent)
}

// outboundRequestID takes the id from the carrier that supplied the emitted
// traceparent, so a forwarded message never straddles two traces (ADR-070).
func outboundRequestID(ctx context.Context, headers HeaderAccessor, parent outboundParent) string {
	if parent.fromHeader {
		if id, _ := headers.Get(HeaderXRequestID).(string); ValidateRequestID(id) != "" {
			return id
		}
		return parent.traceID
	}
	if id, _ := IDFromContext(ctx); ValidateRequestID(id) != "" {
		return id
	}
	if parent.traceID != "" {
		return parent.traceID
	}
	return uuid.New().String()
}

// outboundParent is the traceparent this hop will emit, with what the decision
// already established about it: the trace-id field, whether the value came from
// the header map the caller pre-populated, and whether a pre-set value was
// present and refused. The tracestate rule reads all three, so they travel
// together rather than as three positional returns.
type outboundParent struct {
	value   string
	traceID string
	// fromHeader says the emitted value IS the caller's pre-set one, accepted.
	fromHeader bool
	// rejected says a pre-set value was present and refused.
	rejected bool
}

// injectTraceState writes the tracestate that belongs to the traceparent just
// emitted. It mirrors extractTraceState on the ingress side: the pairing rule
// lives in one function rather than inline at the door.
//
// A tracestate annotates ONE traceparent, so it is written by the same carrier
// that supplied the parent being emitted — the carrier scoping ADR-070 applies
// on ingress, read on the outbound carrier:
//
//   - the caller's pre-set traceparent was ACCEPTED, so the pre-set tracestate
//     beside it still annotates the value going out and is left untouched. The
//     context's state belongs to a different parent and must not overwrite it.
//   - otherwise the emitted parent is the context's or a generated one, so the
//     context's state is the only one that can annotate it.
//   - with no context state, a pre-set tracestate is left annotating a parent
//     that is not going out, so it must not ride along with the value that
//     replaced it. That covers the REFUSED pre-set parent and the parent that
//     was never supplied at all — a header map carrying `tracestate` and no
//     `traceparent` is state from a trace this hop is not continuing either way.
//     The accessor has no delete, so an empty value is the removal every reader
//     already treats as absent (ValidateTraceState); it is written only where a
//     value is actually being displaced, so the common publish stamps no header
//     at all.
func injectTraceState(ctx context.Context, headers HeaderAccessor, parent outboundParent) {
	if parent.fromHeader {
		// The carried state OUTRANKS the context's here — it was written beside
		// the parent that is shipping — but outranking is not exemption. This
		// path used to return before any validation, so a well-formed
		// `traceparent` beside a malformed `tracestate` forwarded the malformed
		// value verbatim, which is the same defect on the state that this hop
		// closes on the parent. The carrier reaches here from a caller's header
		// map AND from a persisted outbox row the relay replays, so neither
		// source is trusted.
		if ts, carried := headerString(headers, HeaderTraceState); carried {
			headers.Set(HeaderTraceState, ValidateTraceState(ts))
		}
		return
	}
	if ts, ok := StateFromContext(ctx); ok {
		headers.Set(HeaderTraceState, ts)
		return
	}
	if _, carried := headerString(headers, HeaderTraceState); carried {
		headers.Set(HeaderTraceState, "")
	}
}

// computeTraceParent determines the traceparent value to use (existing header > context > generated).
//
// The header value is caller-supplied — first-party code hand-setting
// PublishOptions.Headers, or an outbox row persisted before the ingress seam
// existed — so it is validated like every other door rather than taken verbatim
// (ADR-070, #1121). An unusable one falls through to the context value and then
// to a generated one; a well-formed one still wins.
// It returns the trace-id field alongside the value rather than making the
// caller re-derive it: two of the three branches produce a traceparent this
// function has just validated or just generated, and re-extracting the field
// from those would run the whole grammar a second time on the publish path.
// Only the context branch is unvalidated, and only it pays for a check.
//
// It also reports which carrier won and whether a pre-set value was refused,
// which is what decides the tracestate beside it (see injectTraceState).
func computeTraceParent(ctx context.Context, headers HeaderAccessor) outboundParent {
	preset, carried := headerString(headers, HeaderTraceParent)
	if v := ValidateTraceParent(preset); v != "" {
		return outboundParent{value: v, traceID: splitTraceParent(v).traceID, fromHeader: true}
	}
	// PRESENCE, not emptiness, is what makes the tracestate beside it stale: a
	// carrier that wrote `traceparent: ""` still wrote one, and the value that
	// replaces it belongs to a different trace either way.
	rejected := carried
	if tp, ok := ParentFromContext(ctx); ok && tp != "" {
		// WithTraceParent is exported, so this one has never been through the
		// seam — it is the single branch whose trace-id must be judged here.
		return outboundParent{value: tp, traceID: extractTraceIDFromParent(tp), rejected: rejected}
	}
	generated := GenerateTraceParent()
	return outboundParent{value: generated, traceID: splitTraceParent(generated).traceID, rejected: rejected}
}

// headerString gets a header as string using safe conversion. carried reports
// that the key was PRESENT, which is a different question from the value being
// usable: an empty value the carrier actually wrote still scopes the tracestate
// beside it (see computeTraceParent).
func headerString(headers HeaderAccessor, key string) (value string, carried bool) {
	v := headers.Get(key)
	if v == nil {
		return "", false
	}
	return safeToString(v), true
}

// safeToString safely converts any to string, handling []byte
func safeToString(value any) string {
	if value == nil {
		return ""
	}

	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		if str := fmt.Sprintf("%v", v); str != "<nil>" {
			return str
		}
		return ""
	}
}

// extractTraceIDFromParent extracts the trace ID from a W3C traceparent header.
//
// The field must be 32 LOWERCASE HEX digits — ValidateTraceParent's charset, not
// its length alone. WithTraceParent is exported, so a value the ingress seam
// never saw still reaches this alignment, and a length-only check let 32
// arbitrary bytes become the outbound X-Request-ID that the publish side then
// refuses, shipping an empty CorrelationId (ADR-070, #1121).
func extractTraceIDFromParent(traceparent string) string {
	if ValidateTraceParent(traceparent) == "" {
		return ""
	}
	return splitTraceParent(traceparent).traceID
}
