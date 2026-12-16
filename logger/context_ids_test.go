package logger

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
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

// contextIDValues is what a line bound to idsContext carries.
var contextIDValues = lineIDValues(idsCorrelation, idsUnitSpan, idsTrace, idsChildSpan)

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
	for _, key := range idKeyNames {
		if want[key] == "" {
			assert.Zero(t, strings.Count(out, `"`+key+`":`), "%s must be absent: %s", key, out)
			continue
		}
		assert.Equal(t, 1, strings.Count(out, `"`+key+`":`), "%s must appear exactly once: %s", key, out)
		assert.Equal(t, want[key], line[key], key)
		if want[key] == DefaultMaskValue {
			assert.NotContains(t, out, contextIDValues[key], "%s reached the sink in clear", key)
		}
	}
}

func TestContextIDsOnTheLine(t *testing.T) {
	ownIDs := map[string]any{FieldCorrelationID: idsAppValue, FieldActionID: idsAppValue}
	ownWins := lineIDValues(idsAppValue, idsAppValue, idsTrace, idsChildSpan)
	masked := lineIDValues(DefaultMaskValue, DefaultMaskValue, idsTrace, idsChildSpan)
	tests := []struct {
		name      string
		sensitive []string
		send      func(l Logger, ctx context.Context)
		want      map[string]string
	}{
		{name: "msg", want: contextIDValues, send: func(l Logger, ctx context.Context) {
			l.WithContext(ctx).WithFields(map[string]any{"order": "o-1"}).Info().Str("step", "s").Msg("m")
		}},
		{name: "msgf", want: contextIDValues, send: func(l Logger, ctx context.Context) {
			l.WithContext(ctx).Warn().Msgf("m %d", 1)
		}},
		{name: "fields_after_context", want: ownWins, send: func(l Logger, ctx context.Context) {
			l.WithContext(ctx).WithFields(ownIDs).Info().Msg("m")
		}},
		{name: "fields_before_context", want: ownWins, send: func(l Logger, ctx context.Context) {
			l.WithFields(ownIDs).WithContext(ctx).Info().Msg("m")
		}},
		{
			name: "rebind_to_another_unit", want: lineIDValues("req-ctx-2", "1111111111111111", idsTrace, "2222222222222222"),
			send: func(l Logger, ctx context.Context) {
				l.WithContext(ctx).WithContext(idsContext(t, "req-ctx-2", "1111111111111111", "2222222222222222")).Info().Msg("m")
			},
		},
		{name: "rebind_to_no_ids", want: lineIDValues("", "", "", ""), send: func(l Logger, ctx context.Context) {
			l.WithContext(ctx).WithContext(context.Background()).Info().Msg("m")
		}},
		{
			name: "counters_only_unit_and_no_span", want: lineIDValues(idsCorrelation, "", "", ""),
			send: func(l Logger, _ context.Context) {
				l.WithContext(WithRequestCounters(gobrickstrace.WithTraceID(context.Background(), idsCorrelation))).Info().Msg("m")
			},
		},
		// A needle such as _id masks correlation_id and action_id; trace_id and span_id stay
		// clear so the OTel log bridge can still correlate the line with its trace.
		{
			name: "masked_from_context", sensitive: []string{"_id", "span"}, want: masked,
			send: func(l Logger, ctx context.Context) { l.WithContext(ctx).Info().Msg("m") },
		},
		// A masked value the line sets itself, through either door, still keeps the
		// context's value off the line.
		{
			name: "masked_own_values", sensitive: []string{FieldCorrelationID, FieldActionID}, want: masked,
			send: func(l Logger, ctx context.Context) {
				l.WithFields(map[string]any{FieldCorrelationID: idsCorrelation}).WithContext(ctx).Info().Str(FieldActionID, idsUnitSpan).Msg("m")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultFilterConfig()
			cfg.SensitiveFields = append(cfg.SensitiveFields, tt.sensitive...)
			l, buf := newFilteredEventLogger(t, cfg)
			tt.send(l, idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan))
			assertLineIDs(t, buf.String(), tt.want)
		})
	}
}

// An explicit zerolog logger in the context wins and gets no ids (an accepted limit).
func TestContextIDsSkipAnExplicitContextLogger(t *testing.T) {
	l, buf := newFilteredEventLogger(t, DefaultFilterConfig())
	ctx := idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)

	l.WithContext(zerolog.New(buf).WithContext(ctx)).Info().Msg("m")

	assertLineIDs(t, buf.String(), lineIDValues("", "", "", ""))
}

// A correlation id from the context passes the opaque-payload door like any
// string value: it can come from a header (ADR-086).
func TestContextCorrelationIDPassesThePayloadDoor(t *testing.T) {
	l, buf := newFilteredEventLogger(t, DefaultFilterConfig())
	ctx := gobrickstrace.WithTraceID(context.Background(), `{"a":1,"password":"pw"}`)

	l.WithContext(ctx).Info().Msg("m")

	assert.Contains(t, buf.String(), `"correlation_id":{"a":1,"password":"***"}`)
	assert.NotContains(t, buf.String(), `"pw"`)
}

// A line that is not written leaves a fresh unit's id undrawn: only a line that
// writes action_id pays for the draw.
func TestDisabledLineLeavesTheActionIDUndrawn(t *testing.T) {
	zl := zerolog.New(io.Discard).Level(zerolog.InfoLevel)
	l := &ZeroLogger{zlog: &zl}
	ctx := action.Start(context.Background())

	l.WithContext(ctx).Debug().Msg("m")

	assert.False(t, action.From(ctx).HasID(), "the disabled line drew the unit's id")
	l.WithContext(ctx).Info().Msg("m")
	assert.True(t, action.From(ctx).HasID(), "the enabled line did not draw the unit's id")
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
				l, buf := newFilteredEventLogger(t, DefaultFilterConfig())
				event := l.WithContext(idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)).Info()
				reflect.ValueOf(event).MethodByName(method.Name).Call([]reflect.Value{reflect.ValueOf(key), sampleArg(t, method.Type.In(1))})
				event.Msg("m")

				out := buf.String()
				for _, k := range idKeyNames {
					assert.Equal(t, 1, strings.Count(out, `"`+k+`":`), "%s must appear exactly once: %s", k, out)
				}
				assert.NotContains(t, out, `"`+key+`":"`+contextIDValues[key]+`"`, "the context's value was written over the line's own")
				if method.Name == "Str" {
					assert.Contains(t, out, `"`+key+`":"`+idsAppValue+`"`)
				}
			})
		}
	}
	assert.GreaterOrEqual(t, setters, 8, "Str, Int, Int64, Uint64, Dur, Interface, Bytes, Bool")
}

// An application may set zerolog.ErrorFieldName to an id key. Whatever Err writes
// under it, on the plain, masked or redacted path, is then the line's own value and
// the context's is not written beside it; an Err that writes no field leaves the
// context's value in place.
func TestContextIDsYieldToAnErrorFieldNamedAfterAnIDKey(t *testing.T) {
	mask := func(cfg *FilterConfig, key string) { cfg.SensitiveFields = append(cfg.SensitiveFields, key) }
	redact := func(cfg *FilterConfig, _ string) { cfg.ErrorRedactor = func(error) string { return idsAppValue } }
	tests := []struct {
		name      string
		err       error
		configure func(cfg *FilterConfig, key string)
		marshal   func(error) any // a custom zerolog.ErrorMarshalFunc
		own       string          // the value Err leaves under the key; "" keeps the context's
	}{
		{name: "plain", err: errors.New(idsAppValue), own: idsAppValue},
		{name: "masked", err: errors.New(idsAppValue), configure: mask, own: DefaultMaskValue},
		{name: "redacted", err: errors.New(idsAppValue), configure: redact, own: idsAppValue},
		{name: "nil_error", err: nil},
		{name: "typed_nil_error", err: errTypedNil},
		// A custom marshaler decides on zerolog's plain path: it can write a field for a
		// nil or typed-nil error, or none for a real one.
		{name: "marshaled_nil_error", err: nil, marshal: func(error) any { return idsAppValue }, own: idsAppValue},
		{name: "marshaled_typed_nil_error", err: errTypedNil, marshal: func(error) any { return idsAppValue }, own: idsAppValue},
		{name: "marshaler_drops_the_error", err: errors.New(idsAppValue), marshal: func(error) any { return nil }},
	}
	for _, key := range idKeyNames {
		for _, tt := range tests {
			t.Run(key+"_"+tt.name, func(t *testing.T) {
				calls := 0
				marshal := tt.marshal
				if marshal == nil {
					marshal = zerolog.ErrorMarshalFunc
				}
				setZerologErrorField(t, key, func(err error) any { calls++; return marshal(err) })
				cfg := DefaultFilterConfig()
				if tt.configure != nil {
					tt.configure(cfg, key)
				}
				l, buf := newFilteredEventLogger(t, cfg)

				l.WithContext(idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)).Info().Err(tt.err).Msg("m")

				want := maps.Clone(contextIDValues)
				if tt.own != "" {
					want[key] = tt.own
				}
				assertLineIDs(t, buf.String(), want)
				assert.LessOrEqual(t, calls, 1, "ErrorMarshalFunc should run at most once per Err")
			})
		}
	}
}

// A marshaler may turn even a typed-nil error into an object; Err writes it under
// the id-named field once, and the context's value is not written beside it.
func TestContextIDsYieldToAnObjectErrorFieldNamedAfterAnIDKey(t *testing.T) {
	for _, key := range idKeyNames {
		t.Run(key, func(t *testing.T) {
			setZerologErrorField(t, key, func(error) any { return objectError{} })
			l, buf := newFilteredEventLogger(t, DefaultFilterConfig())

			l.WithContext(idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)).Info().Err(errTypedNil).Msg("m")

			out := buf.String()
			assert.Equal(t, 1, strings.Count(out, `"`+key+`":`), "%s must appear exactly once: %s", key, out)
			assert.Contains(t, out, `"`+key+`":{"code":"x"}`)
		})
	}
}

// A line with no ids bound leaves Err to zerolog, which writes the field as before.
func TestUnboundLineLeavesAnIDNamedErrorFieldToZerolog(t *testing.T) {
	for _, key := range idKeyNames {
		t.Run(key, func(t *testing.T) {
			setZerologErrorField(t, key, zerolog.ErrorMarshalFunc)
			l, buf := newFilteredEventLogger(t, DefaultFilterConfig())

			l.Info().Err(errors.New(idsAppValue)).Msg("m")

			assert.Equal(t, 1, strings.Count(buf.String(), `"`+key+`":"`+idsAppValue+`"`), buf.String())
		})
	}
}

// setZerologErrorField names zerolog's error field and installs marshal as its
// ErrorMarshalFunc for the rest of the test.
func setZerologErrorField(t *testing.T, name string, marshal func(error) any) {
	t.Helper()
	previous := zerolog.ErrorFieldName
	t.Cleanup(func() { zerolog.ErrorFieldName = previous })
	zerolog.ErrorFieldName = name
	swapErrorMarshalFunc(t, marshal)
}

func TestWithOTelProviderKeepsTheBoundIDsAndOwnedKeys(t *testing.T) {
	l, _ := newFilteredEventLogger(t, DefaultFilterConfig())
	ctx := idsContext(t, idsCorrelation, idsUnitSpan, idsChildSpan)
	bound := l.WithFields(map[string]any{FieldCorrelationID: idsAppValue}).WithContext(ctx).(*ZeroLogger)

	exported := bound.WithOTelProvider(&mockOTelProvider{loggerProvider: sdklog.NewLoggerProvider(), disableStdout: true})

	assert.Equal(t, bound.ids, exported.ids)
	assert.Equal(t, idCorrelation, exported.owns)
	assert.NotSame(t, bound.zlog, exported.zlog)
}
