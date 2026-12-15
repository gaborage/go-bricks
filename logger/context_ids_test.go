package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/action"
	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

const (
	idsCorrelation = "req-ctx-1"
	idsTrace       = "0af7651916cd43dd8448eb211c80319c"
	idsUnitSpan    = "b7ad6b7169203331" // the unit's span: its id is the action id
	idsChildSpan   = "00f067aa0ba902b7" // a child span the handler started
	idsAppValue    = "app-own"
)

var idKeyNames = []string{FieldCorrelationID, FieldActionID, FieldTraceID, FieldSpanID}

// idsContext is a unit of work as the server leaves it, with the handler inside a
// child span: action_id names the unit's span, span_id the child's.
func idsContext(t *testing.T, correlation, unitSpan, childSpan string) context.Context {
	t.Helper()
	traceID, err := trace.TraceIDFromHex(idsTrace)
	require.NoError(t, err)
	spanContext := func(hex string) trace.SpanContext {
		spanID, err := trace.SpanIDFromHex(hex)
		require.NoError(t, err)
		return trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled})
	}
	ctx := gobrickstrace.WithTraceID(context.Background(), correlation)
	ctx = action.Start(trace.ContextWithSpanContext(ctx, spanContext(unitSpan)))
	return trace.ContextWithSpanContext(ctx, spanContext(childSpan))
}

// idsLogger is a real logger at info level writing JSON to the returned buffer,
// masking the default needles plus sensitive.
func idsLogger(sensitive ...string) (*ZeroLogger, *bytes.Buffer) {
	var buf bytes.Buffer
	zl := zerolog.New(&buf).Level(zerolog.InfoLevel)
	cfg := DefaultFilterConfig()
	cfg.SensitiveFields = append(cfg.SensitiveFields, sensitive...)
	return &ZeroLogger{zlog: &zl, filter: NewSensitiveDataFilter(cfg)}, &buf
}

// lineIDValues maps each id key to its expected value; "" means the key is absent.
func lineIDValues(correlation, actionID, traceID, spanID string) map[string]string {
	return map[string]string{FieldCorrelationID: correlation, FieldActionID: actionID, FieldTraceID: traceID, FieldSpanID: spanID}
}

// assertLineIDs counts keys in the raw bytes, where a decoded map would fold a
// duplicate, then checks each present key's value; a masked id must not appear in
// clear anywhere on the line.
func assertLineIDs(t *testing.T, out string, want map[string]string) {
	t.Helper()
	var line map[string]any
	if out != "" {
		require.NoError(t, json.Unmarshal([]byte(out), &line), "not one JSON line: %s", out)
	}
	fromContext := lineIDValues(idsCorrelation, idsUnitSpan, idsTrace, idsChildSpan)
	for _, key := range idKeyNames {
		if want[key] == "" {
			assert.Zero(t, strings.Count(out, `"`+key+`":`), "%s must be absent: %s", key, out)
			continue
		}
		assert.Equal(t, 1, strings.Count(out, `"`+key+`":`), "%s must appear exactly once: %s", key, out)
		assert.Equal(t, want[key], line[key], key)
		if want[key] == DefaultMaskValue {
			assert.NotContains(t, out, fromContext[key], "%s reached the sink in clear", key)
		}
	}
}

func TestContextIDsOnTheLine(t *testing.T) {
	ownIDs := map[string]any{FieldCorrelationID: idsAppValue, FieldActionID: idsAppValue}
	fromContext := lineIDValues(idsCorrelation, idsUnitSpan, idsTrace, idsChildSpan)
	ownWins := lineIDValues(idsAppValue, idsAppValue, idsTrace, idsChildSpan)
	masked := lineIDValues(DefaultMaskValue, DefaultMaskValue, idsTrace, idsChildSpan)
	tests := []struct {
		name      string
		sensitive []string
		send      func(l Logger, ctx context.Context, sink io.Writer)
		want      map[string]string
	}{
		{name: "msg", want: fromContext, send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithContext(ctx).WithFields(map[string]any{"order": "o-1"}).Info().Str("step", "s").Msg("m")
		}},
		{name: "msgf", want: fromContext, send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithContext(ctx).Warn().Msgf("m %d", 1)
		}},
		{name: "fields_after_context", want: ownWins, send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithContext(ctx).WithFields(ownIDs).Info().Msg("m")
		}},
		{name: "fields_before_context", want: ownWins, send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithFields(ownIDs).WithContext(ctx).Info().Msg("m")
		}},
		{name: "rebind_to_another_unit", want: lineIDValues("req-ctx-2", "1111111111111111", idsTrace, "2222222222222222"),
			send: func(l Logger, ctx context.Context, _ io.Writer) {
				l.WithContext(ctx).WithContext(idsContext(t, "req-ctx-2", "1111111111111111", "2222222222222222")).Info().Msg("m")
			}},
		{name: "rebind_to_no_ids", want: lineIDValues("", "", "", ""), send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithContext(ctx).WithContext(context.Background()).Info().Msg("m")
		}},
		{name: "counters_only_unit_and_no_span", want: lineIDValues(idsCorrelation, "", "", ""),
			send: func(l Logger, _ context.Context, _ io.Writer) {
				l.WithContext(WithRequestCounters(gobrickstrace.WithTraceID(context.Background(), idsCorrelation))).Info().Msg("m")
			}},
		{name: "disabled_level", want: lineIDValues("", "", "", ""), send: func(l Logger, ctx context.Context, _ io.Writer) {
			l.WithContext(ctx).Debug().Msg("m")
		}},
		// An explicit zerolog logger in the context wins and gets no ids (an accepted limit).
		{name: "explicit_context_logger", want: lineIDValues("", "", "", ""), send: func(l Logger, ctx context.Context, sink io.Writer) {
			l.WithContext(zerolog.New(sink).WithContext(ctx)).Info().Msg("m")
		}},
		// A needle such as _id masks correlation_id and action_id; trace_id and span_id stay
		// clear so the OTel log bridge can still correlate the line with its trace.
		{name: "masked_from_context", sensitive: []string{"_id", "span"}, want: masked,
			send: func(l Logger, ctx context.Context, _ io.Writer) { l.WithContext(ctx).Info().Msg("m") }},
		{name: "masked_set_by_line", sensitive: []string{FieldCorrelationID, FieldActionID}, want: masked,
			send: func(l Logger, ctx context.Context, _ io.Writer) {
				l.WithContext(ctx).Info().Str(FieldCorrelationID, idsCorrelation).Str(FieldActionID, idsUnitSpan).Msg("m")
			}},
		{name: "masked_bound_as_fields", sensitive: []string{FieldCorrelationID, FieldActionID}, want: masked,
			send: func(l Logger, ctx context.Context, _ io.Writer) {
				l.WithFields(map[string]any{FieldCorrelationID: idsCorrelation, FieldActionID: idsUnitSpan}).WithContext(ctx).Info().Msg("m")
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, buf := idsLogger(tt.sensitive...)
			tt.send(l, idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan), buf)
			assertLineIDs(t, buf.String(), tt.want)
		})
	}
}

// sampleArg is a non-zero value of each setter's value type, so the line's own
// value is told apart from an absent one.
func sampleArg(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	switch typ.Kind() {
	case reflect.String, reflect.Interface:
		return reflect.ValueOf(idsAppValue).Convert(typ)
	case reflect.Slice:
		return reflect.ValueOf([]byte(idsAppValue))
	case reflect.Bool:
		return reflect.ValueOf(true)
	case reflect.Int, reflect.Int64, reflect.Uint64:
		return reflect.ValueOf(7).Convert(typ)
	default:
		t.Fatalf("no sample for %s: a new LogEvent setter needs one here", typ)
		return reflect.Value{}
	}
}

// Every LogEvent setter, found by reflection so a setter added later is covered
// without editing this test: a line that sets an id key itself keeps its own value,
// and the context's value is not written beside it.
func TestContextIDsYieldToTheLinesOwnValueForEverySetter(t *testing.T) {
	eventType := reflect.TypeFor[LogEvent]()
	fromContext := lineIDValues(idsCorrelation, idsUnitSpan, idsTrace, idsChildSpan)
	setters := 0
	for i := range eventType.NumMethod() {
		method := eventType.Method(i)
		if method.Type.NumIn() != 2 || method.Type.In(0).Kind() != reflect.String ||
			method.Type.NumOut() != 1 || method.Type.Out(0) != eventType {
			continue
		}
		setters++
		for _, key := range idKeyNames {
			t.Run(strings.ToLower(method.Name)+"_"+key, func(t *testing.T) {
				l, buf := idsLogger()
				event := l.WithContext(idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)).Info()
				reflect.ValueOf(event).MethodByName(method.Name).Call([]reflect.Value{reflect.ValueOf(key), sampleArg(t, method.Type.In(1))})
				event.Msg("m")

				out := buf.String()
				for _, k := range idKeyNames {
					assert.Equal(t, 1, strings.Count(out, `"`+k+`":`), "%s must appear exactly once: %s", k, out)
				}
				assert.NotContains(t, out, `"`+key+`":"`+fromContext[key]+`"`, "the context's value was written over the line's own")
				if method.Name == "Str" {
					assert.Contains(t, out, `"`+key+`":"`+idsAppValue+`"`)
				}
			})
		}
	}
	assert.Equal(t, 8, setters, "Str, Int, Int64, Uint64, Dur, Interface, Bytes, Bool")
}

func TestWithOTelProviderKeepsTheBoundIDsAndOwnedKeys(t *testing.T) {
	l, _ := idsLogger()
	ctx := idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)
	bound := l.WithFields(map[string]any{FieldCorrelationID: idsAppValue}).WithContext(ctx).(*ZeroLogger)

	exported := bound.WithOTelProvider(&mockOTelProvider{loggerProvider: sdklog.NewLoggerProvider(), disableStdout: true})

	assert.Equal(t, bound.ids, exported.ids)
	assert.Equal(t, idCorrelation, exported.owns)
	assert.NotSame(t, bound.zlog, exported.zlog)
}
