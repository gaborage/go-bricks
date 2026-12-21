package trace

import "regexp"

// MaxTraceStateBytes is the W3C-recommended limit on a tracestate header. It is
// a cap and nothing more: the grammar is deliberately NOT validated here, and
// OTel's ParseTraceState is deliberately NOT used, because that would put an
// OpenTelemetry dependency underneath server, messaging and outbox for a value
// this framework only stores and forwards. A cap bounds the real harm —
// unbounded storage and unbounded re-emission on every outbound hop — at a
// fraction of the coupling. That is a deliberate trade, not an oversight
// (ADR-070).
const MaxTraceStateBytes = 512

// maxRequestIDBytes bounds a safe X-Request-ID value: 1..128 bytes, each an
// ASCII alphanumeric, underscore, or hyphen (isRequestIDByte). Caller-supplied
// values outside that grammar are discarded — they flow into log envelopes,
// AMQP CorrelationId, JOSE failure records, and rate-limit error bodies, so an
// attacker who can set the header could poison logs or, over 255 bytes, tear
// down the shared AMQP connection every publisher in the process uses.
//
// The bound is byte-for-byte the one server has always applied to inbound HTTP;
// this moves it down so every door gets it, including the ones that have no
// door of their own yet.
const maxRequestIDBytes = 128

// traceParentPattern is the W3C traceparent grammar: two hex version digits, a
// 32-hex-digit trace-id, a 16-hex-digit parent-id, two hex flag digits, and — for
// a future version — further dash-delimited fields of [[:graph:]] — printable ASCII (0x21-0x7e,
// so no space, no control byte, nothing outside ASCII).
// It stays ANCHORED at both
// ends. An unanchored pattern would accept the four fields it checks and then
// anything at all after them, which is the unbounded caller-controlled value this
// whole seam exists to refuse: CR/LF for header injection, kilobytes for storage
// and re-emission on every outbound hop.
var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}(-[[:graph:]]+)*$`)

const (
	// The all-zero ids, which the spec declares invalid outright.
	zeroTraceID  = "00000000000000000000000000000000"
	zeroParentID = "0000000000000000"

	// versionZero is the only version defined today, and the only one whose
	// length is fixed. forbiddenVersion is ff, which the spec forbids rather
	// than reserving as a future version.
	versionZero      = "00"
	forbiddenVersion = "ff"

	// traceParentV00Len is len("00-"+32+"-"+16+"-"+2) — the whole of a version-00
	// value and the prefix of every later one.
	traceParentV00Len = 55
)

// MaxTraceParentBytes bounds a future version's additive fields. Forward
// compatibility is not a reason to accept an unbounded header: the value is
// stored per delivery and re-emitted on every outbound hop, and 255 is the same
// ceiling the request id answers to, for the same reason.
const MaxTraceParentBytes = 255

// ValidateRequestID returns id when it is a safe request identifier, otherwise
// "". A caller that gets "" must fall back to a trusted source — a
// traceparent-derived id or a fresh UUID — and must never truncate: truncation
// silently forges correlation by mapping distinct upstream ids onto one, which
// is why W3C, OpenTelemetry and Heroku all independently refuse it.
func ValidateRequestID(id string) string {
	// Length first: an oversized id is refused before any byte is read. An empty
	// id needs no case of its own: it is returned as itself, which is "".
	if len(id) > maxRequestIDBytes {
		return ""
	}
	for i := range len(id) {
		if !isRequestIDByte(id[i]) {
			return ""
		}
	}
	return id
}

func isRequestIDByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-'
}

// traceStatePattern is printable ASCII, nothing more. It is NOT the tracestate
// grammar: the W3C list syntax is deliberately not validated here (see
// MaxTraceStateBytes), and this charset is a strict superset of it, so it costs
// no interoperability.
//
// What it refuses is a control byte. ADR-070 declined the GRAMMAR because that
// means OpenTelemetry's ParseTraceState and an OTel dependency underneath server,
// messaging and outbox. A control-byte check needs no dependency, and the cap
// alone let one through every door that is not HTTP: Go's own header reader
// rejects CTL bytes on an inbound HTTP request, but an AMQP longstr carries any
// byte, so a foreign publisher could plant CR/LF or NUL in a value this framework
// stores, re-emits on every outbound hop, and persists in outbox rows. Beyond the
// log-injection surface, such a value is refused by net/http's own header
// validation on the way out, which turns one cheap message into a client that
// burns its whole retry budget.
var traceStatePattern = regexp.MustCompile(`^[[:print:]]+$`)

// ValidateTraceState returns ts when it is a usable tracestate, otherwise "".
// The rule is the cap plus a control-byte refusal — no grammar; see
// MaxTraceStateBytes and traceStatePattern.
//
// It exists as a function rather than as a bare comparison against the constant
// so every door applies the SAME rule, not the same number: a door that inlines
// `len(ts) <= MaxTraceStateBytes` keeps compiling on the day this gains a second
// clause, and silently stops matching the others. That is the failure mode
// ADR-070 was written to prevent — and this function having gained exactly such a
// clause is the demonstration.
func ValidateTraceState(ts string) string {
	// Length first: cheap, and it caps the input the matcher ever walks.
	if ts == "" || len(ts) > MaxTraceStateBytes || !traceStatePattern.MatchString(ts) {
		return ""
	}
	return ts
}

// ValidateTraceParent returns tp when it is a well-formed, non-zero W3C
// traceparent, otherwise "". Rejecting the all-zero trace-id and parent-id
// mirrors OpenTelemetry's own Extract, which treats them as absent rather than
// as a trace to join.
//
// Version handling follows the spec's forward-compatibility rule rather than a
// flat 55-character match. Version 00 is exactly 55 characters and anything
// longer is malformed. Versions 01..fe are FUTURE versions, which the spec
// defines as additive: a receiver parses trace-id, parent-id and flags from the
// version-00 positions and ignores whatever dash-delimited fields follow. A
// stricter reader would discard traceparents that later versions consider valid,
// dropping real upstream traces the day a version 01 appears on the wire.
//
// Forward compatible is not the same as unbounded, though. Those extra fields
// must still be dash-delimited printable non-space ASCII — the pattern's
// [[:graph:]], not hex — and the whole value must still fit
// MaxTraceParentBytes, because everything this seam accepts is stored per
// delivery and re-emitted on every outbound hop. A future version whose fields
// fall outside that charset is discarded like any other unparseable traceparent
// — the delivery continues on a framework-minted id, which is the same outcome
// this function has always produced for input it cannot vouch for.
func ValidateTraceParent(tp string) string {
	// Length first: cheap, and it caps the input the matcher ever walks.
	if len(tp) > MaxTraceParentBytes || !traceParentPattern.MatchString(tp) {
		return ""
	}
	switch version := tp[:2]; {
	case version == forbiddenVersion:
		return ""
	case version == versionZero && len(tp) != traceParentV00Len:
		return ""
	}
	parts := splitTraceParent(tp)
	if parts.traceID == zeroTraceID || parts.parentID == zeroParentID {
		return ""
	}
	return tp
}

type traceParentFields struct{ traceID, parentID string }

// splitTraceParent reads the two id fields by offset. The pattern has already
// fixed every length, so indexing is exact and needs no bounds check.
func splitTraceParent(tp string) traceParentFields {
	return traceParentFields{traceID: tp[3:35], parentID: tp[36:52]}
}
