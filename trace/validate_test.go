package trace

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const validParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// derivedFromValidParent is the trace-id field of validParent, which is what a
// rejected X-Request-ID must fall through to.
const derivedFromValidParent = "4bf92f3577b34da6a3ce929d0e0e4736"

func TestValidateRequestIDRejectsWhatCannotBeCorrelated(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want string
	}{
		{name: "plain", id: "rid-123", want: "rid-123"},
		{name: "uuid", id: "0b3e1d2c-4f5a-6789-abcd-ef0123456789", want: "0b3e1d2c-4f5a-6789-abcd-ef0123456789"},
		{name: "underscores", id: "svc_1", want: "svc_1"},
		{name: "at_the_limit", id: strings.Repeat("a", 128), want: strings.Repeat("a", 128)},
		{name: "one_over_the_limit", id: strings.Repeat("a", 129)},
		// 256 bytes is the size that tears down the shared AMQP connection.
		{name: "over_the_amqp_shortstr_limit", id: strings.Repeat("a", 256)},
		{name: "empty", id: ""},
		{name: "newline", id: "rid\n123"},
		{name: "quote", id: `rid"123`},
		{name: "space", id: "rid 123"},
		{name: "colon_and_brackets_from_a_coerced_table", id: "map[k:v]"},
		{name: "non_ascii", id: "rid-ünïcode"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidateRequestID(tt.id))
		})
	}
}

// Each accepted range is pinned at both ends, and each byte just outside it is
// refused. Table cases, not the fuzz target, are what the mutation gate runs.
func TestValidateRequestIDCharsetAndLengthBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		accept bool
	}{
		{name: "length_0", id: ""},
		{name: "length_1", id: "a", accept: true},
		{name: "length_128", id: strings.Repeat("Z", 128), accept: true},
		{name: "length_129", id: strings.Repeat("Z", 129)},
		{name: "digit_0", id: "0", accept: true},
		{name: "digit_9", id: "9", accept: true},
		{name: "upper_a", id: "A", accept: true},
		{name: "upper_z", id: "Z", accept: true},
		{name: "lower_a", id: "a", accept: true},
		{name: "lower_z", id: "z", accept: true},
		{name: "underscore", id: "_", accept: true},
		{name: "hyphen", id: "-", accept: true},
		{name: "slash_below_0", id: "/"},
		{name: "colon_above_9", id: ":"},
		{name: "at_below_upper_a", id: "@"},
		{name: "bracket_above_upper_z", id: "["},
		{name: "backtick_below_lower_a", id: "`"},
		{name: "brace_above_lower_z", id: "{"},
		{name: "comma_below_hyphen", id: ","},
		{name: "dot_above_hyphen", id: "."},
		{name: "caret_below_underscore", id: "^"},
		{name: "refused_byte_after_valid_ones", id: "abc/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := ""
			if tt.accept {
				want = tt.id
			}
			assert.Equal(t, want, ValidateRequestID(tt.id))
		})
	}
}

// requestIDOracle is the regexp ValidateRequestID used to be, kept as the
// reference its byte loop must agree with on every input.
var requestIDOracle = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func FuzzValidateRequestID(f *testing.F) {
	for _, seed := range []string{
		"",
		strings.Repeat("a", 128),
		strings.Repeat("a", 129),
		"rid-123\n",
		"\n",
		"rid-ünïcode",
		"rid-\xff\xfe",
		"\x80",
		"0b3e1d2c-4f5a-6789-abcd-ef0123456789",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, id string) {
		want := ""
		if requestIDOracle.MatchString(id) {
			want = id
		}
		if got := ValidateRequestID(id); got != want {
			t.Fatalf("ValidateRequestID(%q) = %q, oracle wants %q", id, got, want)
		}
	})
}

func TestValidateTraceParentIsSpecExact(t *testing.T) {
	tests := []struct {
		name string
		tp   string
		want string
	}{
		{name: "valid", tp: validParent, want: validParent},
		{name: "uppercase_hex", tp: "00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01"},
		// 32 non-hex characters passed the old length-only check, which left an
		// attacker 32 arbitrary bytes inside a "valid" traceparent.
		{name: "non_hex_trace_id", tp: "00-zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-00f067aa0ba902b7-01"},
		{name: "all_zero_trace_id", tp: "00-" + zeroTraceID + "-00f067aa0ba902b7-01"},
		{name: "all_zero_parent_id", tp: "00-4bf92f3577b34da6a3ce929d0e0e4736-" + zeroParentID + "-01"},
		// The spec forbids version ff outright rather than reserving it.
		{name: "forbidden_version_ff", tp: "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		{
			name: "future_version_is_accepted", tp: "fe-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			want: "fe-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		},
		// The spec defines later versions as ADDITIVE: parse the first four
		// fields from the version-00 positions and ignore what follows. A reader
		// that demanded exactly 55 would drop real upstream traces the day a
		// version 01 reaches the wire.
		{
			name: "future_version_with_additive_fields_is_accepted",
			tp:   "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-vendorfield",
			want: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-vendorfield",
		},
		// ...but the extra fields must actually be dash-delimited. A 56th byte
		// that is not a dash means the flags field itself is the wrong width.
		{name: "future_version_with_undelimited_extra", tp: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-012"},
		// Forward compatibility is not a license to store whatever follows: this
		// seam re-emits the raw value on every outbound hop, so a suffix carrying
		// CR/LF would ride into an outbound header, and an unbounded one would be
		// stored per delivery.
		{name: "future_version_suffix_with_crlf", tp: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-a\r\nX-Evil: 1"},
		{name: "future_version_suffix_with_space", tp: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-a b"},
		{name: "future_version_suffix_empty_field", tp: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-"},
		{
			name: "future_version_suffix_over_the_cap",
			tp:   "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-" + strings.Repeat("a", MaxTraceParentBytes),
		},
		{
			name: "future_version_suffix_at_the_cap",
			tp:   "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-" + strings.Repeat("a", MaxTraceParentBytes-56),
			want: "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-" + strings.Repeat("a", MaxTraceParentBytes-56),
		},
		{name: "too_short", tp: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7"},
		// Version 00 has no future fields to be forward-compatible with, so the
		// same trailing bytes that a future version carries are junk here.
		{name: "trailing_junk_on_version_00", tp: validParent + "-extra"},
		{name: "empty", tp: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidateTraceParent(tt.tp))
		})
	}
}

// A rejected X-Request-ID must not merely be absent — the framework has to
// substitute something correlatable. Asserting "no id" would pass for a rejected
// id AND for one that was never planted, so these assert what won instead.
func TestExtractFromHeadersSubstitutesWhenTheRequestIDIsRejected(t *testing.T) {
	oversized := strings.Repeat("a", 256)

	t.Run("falls_through_to_the_traceparent_derived_id", func(t *testing.T) {
		acc := &mapAccessor{m: map[string]any{
			HeaderXRequestID:  oversized,
			HeaderTraceParent: validParent,
		}}

		id, ok := IDFromContext(ExtractFromHeaders(context.Background(), acc))

		require.True(t, ok, "a rejected id must not leave the delivery uncorrelated")
		assert.Equal(t, derivedFromValidParent, id, "the traceparent-derived id wins")
	})

	t.Run("falls_through_to_a_fresh_uuid", func(t *testing.T) {
		acc := &mapAccessor{m: map[string]any{HeaderXRequestID: oversized}}

		ctx := ExtractFromHeaders(context.Background(), acc)
		_, planted := IDFromContext(ctx)
		minted := EnsureTraceID(ctx)

		assert.False(t, planted, "the rejected value is not stored")
		assert.NotEqual(t, oversized, minted)
		assert.Equal(t, minted, ValidateRequestID(minted), "the substitute is itself valid")
	})
}

// safeToString renders any AMQP field type, so validation has to run after
// coercion — the charset then rejects the renderings naturally.
func TestExtractFromHeadersRejectsCoercedNonStringValues(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{name: "oversized_bytes", value: []byte(strings.Repeat("a", 256))},
		{name: "nested_table_renders_with_brackets", value: map[string]any{"k": "v"}},
		{name: "bytes_with_a_newline", value: []byte("rid\n123")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acc := &mapAccessor{m: map[string]any{HeaderXRequestID: tt.value}}

			_, planted := IDFromContext(ExtractFromHeaders(context.Background(), acc))

			assert.False(t, planted, "a coerced value that fails the charset is discarded")
		})
	}

	// An int coerces to digits, which the charset ACCEPTS — recorded so the
	// behavior is deliberate rather than assumed.
	acc := &mapAccessor{m: map[string]any{HeaderXRequestID: 42}}
	id, planted := IDFromContext(ExtractFromHeaders(context.Background(), acc))
	assert.True(t, planted)
	assert.Equal(t, "42", id)
}

func TestExtractFromHeadersDropsAMalformedTraceParentEntirely(t *testing.T) {
	acc := &mapAccessor{m: map[string]any{
		HeaderTraceParent: "00-zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-00f067aa0ba902b7-01",
	}}

	ctx := ExtractFromHeaders(context.Background(), acc)

	_, storedParent := ParentFromContext(ctx)
	_, derivedID := IDFromContext(ctx)
	assert.False(t, storedParent, "a malformed traceparent is not stored, so it is not re-emitted")
	assert.False(t, derivedID, "and nothing is derived from it")
}

func TestExtractFromHeadersCapsTraceState(t *testing.T) {
	tests := []struct {
		name       string
		state      string
		parent     string
		wantStored bool
	}{
		{name: "at_the_cap", state: strings.Repeat("a", MaxTraceStateBytes), parent: validParent, wantStored: true},
		{name: "one_over_the_cap", state: strings.Repeat("a", MaxTraceStateBytes+1), parent: validParent},
		// tracestate is meaningless without the traceparent it accompanies:
		// storing it would re-emit it attached to a trace it never belonged to.
		{name: "no_traceparent_at_all", state: "vendor=a:b"},
		{name: "malformed_traceparent", state: "vendor=a:b", parent: "00-zzzz-00f067aa0ba902b7-01"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			headers := map[string]any{HeaderTraceState: tt.state}
			if tt.parent != "" {
				headers[HeaderTraceParent] = tt.parent
			}
			acc := &mapAccessor{m: headers}

			_, stored := StateFromContext(ExtractFromHeaders(context.Background(), acc))

			assert.Equal(t, tt.wantStored, stored)
		})
	}
}

// The whole point of the bound: an oversized id must never reach a value
// amqp091 would refuse to write, because it answers a frame-write error by
// tearing down the shared Connection.
func TestAnOversizedIDNeverSurvivesIntoAnOutboundHeader(t *testing.T) {
	oversized := strings.Repeat("a", 256)
	in := &mapAccessor{m: map[string]any{HeaderXRequestID: oversized}}

	ctx := ExtractFromHeaders(context.Background(), in)
	out := &mapAccessor{m: map[string]any{}}
	InjectIntoHeaders(ctx, out)

	emitted := safeToString(out.Get(HeaderXRequestID))
	assert.NotEqual(t, oversized, emitted)
	assert.LessOrEqual(t, len(emitted), 255, "amqp091 refuses a shortstr over 255 bytes")
	assert.Equal(t, emitted, ValidateRequestID(emitted), "what is re-emitted is itself valid")
}

// The gate on tracestate is "did THIS carrier bring a traceparent", not "is
// there a traceparent in context". Reading the context would fail open on every
// hop that inherits one from its caller: the carrier's tracestate would be
// adopted by a traceparent it has no relationship to, and re-emitted under it.
func TestExtractFromHeadersDiscardsTraceStateWhenTheParentCameFromContext(t *testing.T) {
	inherited := "00-11111111111111111111111111111111-2222222222222222-01"

	tests := []struct {
		name    string
		headers map[string]any
	}{
		{name: "carrier_has_no_traceparent", headers: map[string]any{HeaderTraceState: "vendor=a:b"}},
		{
			name: "carrier_traceparent_is_malformed",
			headers: map[string]any{
				HeaderTraceState:  "vendor=a:b",
				HeaderTraceParent: "00-zzzz-00f067aa0ba902b7-01",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A caller-supplied context that already holds a valid traceparent.
			parentCtx := WithTraceParent(context.Background(), inherited)

			ctx := ExtractFromHeaders(parentCtx, &mapAccessor{m: tt.headers})

			_, stored := StateFromContext(ctx)
			assert.False(t, stored, "the carrier's tracestate is not adopted by an inherited traceparent")
			// The inherited parent itself is untouched — this discards the
			// tracestate, it does not clear the context.
			tp, _ := ParentFromContext(ctx)
			assert.Equal(t, inherited, tp)
		})
	}
}

func TestValidateTraceState(t *testing.T) {
	tests := []struct {
		name  string
		state string
		want  string
	}{
		{name: "vendor_list", state: "congo=t61rcWkgMzE,rojo=00f067aa0ba902b7", want: "congo=t61rcWkgMzE,rojo=00f067aa0ba902b7"},
		{name: "empty", state: ""},
		{name: "at_the_cap", state: strings.Repeat("a", MaxTraceStateBytes), want: strings.Repeat("a", MaxTraceStateBytes)},
		{name: "one_over_the_cap", state: strings.Repeat("a", MaxTraceStateBytes+1)},
		// The grammar is deliberately not checked — see MaxTraceStateBytes.
		{name: "ungrammatical_but_short_is_kept", state: "not a tracestate at all", want: "not a tracestate at all"},
		// Control bytes ARE checked: an AMQP longstr carries any byte, and this value
		// is stored, re-emitted on every outbound hop and persisted by the outbox.
		{name: "carriage_return", state: "vendor=a\rinjected=1"},
		{name: "line_feed", state: "vendor=a\ninjected=1"},
		{name: "nul", state: "vendor=a\x00b"},
		{name: "ansi_escape", state: "vendor=\x1b[31m"},
		{name: "del", state: "vendor=a\x7f"},
		{name: "obs_text_high_byte", state: "vendor=a\x80b"},
		{name: "non_ascii", state: "vendor=café"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidateTraceState(tt.state))
		})
	}
}

func BenchmarkValidateRequestID(b *testing.B) {
	for _, bc := range []struct {
		name string
		id   string
	}{
		{name: "uuid", id: "0b3e1d2c-4f5a-6789-abcd-ef0123456789"},
		{name: "at_the_limit", id: strings.Repeat("a", 128)},
		{name: "oversized_refused", id: strings.Repeat("a", 5000)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ValidateRequestID(bc.id)
			}
		})
	}
}
