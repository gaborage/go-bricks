package logger

import (
	"context"

	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/action"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// lineIDs are the ids WithContext found in its context. The three OTel-shaped
// ids stay raw and are hex-encoded straight into the line, so binding a logger
// allocates no id strings.
type lineIDs struct {
	correlation string
	action      trace.SpanID
	trace       trace.TraceID
	span        trace.SpanID
}

// supplies reports whether fillIDs has a value to write for the id key k.
func (ids *lineIDs) supplies(k idKeys) bool {
	switch k {
	case idCorrelation:
		return ids.correlation != ""
	case idAction:
		return ids.action.IsValid()
	case idTrace:
		return ids.trace.IsValid()
	case idSpan:
		return ids.span.IsValid()
	}
	return false
}

func idsFromContext(ctx context.Context) lineIDs {
	ids := lineIDs{action: action.From(ctx).ID()}
	ids.correlation, _ = gobrickstrace.IDFromContext(ctx)
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		ids.trace, ids.span = sc.TraceID(), sc.SpanID()
	}
	return ids
}

// idKeys is a set of the id keys a line already carries.
type idKeys uint8

const (
	idCorrelation idKeys = 1 << iota
	idAction
	idTrace
	idSpan
)

// idKeyOf names key's id bit, or 0 when key is no id key.
func idKeyOf(key string) idKeys {
	switch key {
	case FieldCorrelationID:
		return idCorrelation
	case FieldActionID:
		return idAction
	case FieldTraceID:
		return idTrace
	case FieldSpanID:
		return idSpan
	}
	return 0
}

// idKeysOf is the id keys among fields.
func idKeysOf(fields map[string]any) idKeys {
	var set idKeys
	for key := range fields {
		set |= idKeyOf(key)
	}
	return set
}

// fillIDs writes each id the bound context supplied and the line does not carry
// yet, once, just before the line is sent: a value the line set itself wins.
// correlation_id and action_id pass the same name masking as any other field;
// trace_id and span_id never do, as when they were bound with zerolog's With(), so
// no needle can cut a line off from its trace in the OTel log bridge.
func (lea *LogEventAdapter) fillIDs() {
	if !lea.event.Enabled() {
		return
	}
	if lea.ids.correlation != "" && lea.set&idCorrelation == 0 {
		lea.Str(FieldCorrelationID, lea.ids.correlation)
	}
	if lea.ids.action.IsValid() && lea.set&idAction == 0 {
		if _, masked := lea.maskIfSensitive(FieldActionID); !masked {
			lea.event = lea.event.Hex(FieldActionID, lea.ids.action[:])
		}
	}
	if lea.ids.trace.IsValid() && lea.set&idTrace == 0 {
		lea.event = lea.event.Hex(FieldTraceID, lea.ids.trace[:])
	}
	if lea.ids.span.IsValid() && lea.set&idSpan == 0 {
		lea.event = lea.event.Hex(FieldSpanID, lea.ids.span[:])
	}
}
