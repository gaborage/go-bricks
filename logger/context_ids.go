package logger

import (
	"context"

	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/action"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// lineIDs are the ids WithContext found in its context, resolved once per bind,
// so a line pays no masking decision for them. trace and span stay raw and are
// hex-encoded straight into the line. unit is asked for its id only when an
// enabled line writes action_id, so a unit with no span draws its random id on
// first use, not at bind.
type lineIDs struct {
	unit *action.Action
	// correlation is what the line writes for correlation_id: the context's
	// value, or the mask when a needle matches the key. A non-nil
	// correlationPayload replaces it: the opaque-payload door took the value
	// (ADR-086), and that door never hands back nil.
	correlation        string
	correlationPayload any
	trace              trace.TraceID
	span               trace.SpanID
}

// supplies reports whether fillIDs has a value to write for the id key k. Asking
// about action_id draws the unit's id when it has none yet.
func (ids *lineIDs) supplies(k idKeys) bool {
	switch k {
	case idCorrelation:
		return ids.correlation != ""
	case idAction:
		return ids.unit.ID().IsValid()
	case idTrace:
		return ids.trace.IsValid()
	case idSpan:
		return ids.span.IsValid()
	}
	return false
}

func idsFromContext(ctx context.Context, f *SensitiveDataFilter) lineIDs {
	ids := lineIDs{unit: action.From(ctx)}
	ids.correlation, _ = gobrickstrace.IDFromContext(ctx)
	if ids.correlation != "" {
		// The name decides first, and alone, as in LogEventAdapter.Str.
		if f.masksID(idCorrelation) {
			ids.correlation = f.maskString(ids.correlation)
		} else {
			ids.correlationPayload, _ = opaquePayloadValue(f, ids.correlation)
		}
	}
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
// correlation_id and action_id are masked when a needle matches the key;
// trace_id and span_id never are (ADR-190).
func (lea *LogEventAdapter) fillIDs() {
	if !lea.event.Enabled() {
		return
	}
	ids := &lea.log.ids
	if ids.correlation != "" && lea.set&idCorrelation == 0 {
		lea.fillCorrelationID(ids)
	}
	if lea.set&idAction == 0 {
		lea.fillActionID(ids)
	}
	if ids.trace.IsValid() && lea.set&idTrace == 0 {
		lea.event = lea.event.Hex(FieldTraceID, ids.trace[:])
	}
	if ids.span.IsValid() && lea.set&idSpan == 0 {
		lea.event = lea.event.Hex(FieldSpanID, ids.span[:])
	}
}

func (lea *LogEventAdapter) fillCorrelationID(ids *lineIDs) {
	if ids.correlationPayload != nil {
		lea.event = lea.event.Interface(FieldCorrelationID, ids.correlationPayload)
		return
	}
	lea.event = lea.event.Str(FieldCorrelationID, ids.correlation)
}

func (lea *LogEventAdapter) fillActionID(ids *lineIDs) {
	id := ids.unit.ID()
	if !id.IsValid() {
		return
	}
	if lea.log.filter.masksID(idAction) {
		lea.event = lea.event.Interface(FieldActionID, lea.log.filter.config.MaskValue)
		return
	}
	lea.event = lea.event.Hex(FieldActionID, id[:])
}
