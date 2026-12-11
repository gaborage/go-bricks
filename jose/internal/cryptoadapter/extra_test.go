package cryptoadapter

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"testing"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sharedKey is generated once: these tests exercise header handling, not key material.
var sharedKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, 2048)
})

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := sharedKey()
	require.NoError(t, err)
	return k
}

// signWithExtra and encryptWithExtra produce the two layers' headers for the same Extra map
// so every accessor case runs against BOTH JWS and JWE.
func signWithExtra(t *testing.T, extra map[string]any) Header {
	t.Helper()
	key := testKey(t)
	compact, err := Sign([]byte(`{}`), key, &SignOptions{Kid: "k", SigAlg: jose.RS256, Extra: extra})
	require.NoError(t, err)
	_, hdr, err := Verify(compact, &key.PublicKey, &VerifyOptions{AllowedSigAlgs: []jose.SignatureAlgorithm{jose.RS256}})
	require.NoError(t, err)
	return hdr
}

func encryptWithExtra(t *testing.T, extra map[string]any) Header {
	t.Helper()
	key := testKey(t)
	compact, err := Encrypt([]byte(`{}`), &key.PublicKey, &EncryptOptions{
		Kid: "k", KeyAlg: jose.RSA_OAEP_256, Enc: jose.A256GCM, Extra: extra,
	})
	require.NoError(t, err)
	_, hdr, err := Decrypt(compact, key, &DecryptOptions{
		AllowedKeyAlgs:    []jose.KeyAlgorithm{jose.RSA_OAEP_256},
		AllowedContentEnc: []jose.ContentEncryption{jose.A256GCM},
	})
	require.NoError(t, err)
	return hdr
}

var layers = []struct {
	name  string
	build func(*testing.T, map[string]any) Header
}{
	{"jws", signWithExtra},
	{"jwe", encryptWithExtra},
}

func TestExtraRoundTripString(t *testing.T) {
	for _, l := range layers {
		t.Run(l.name, func(t *testing.T) {
			hdr := l.build(t, map[string]any{"etyp": "order.created"})
			s, ok := hdr.ExtraString("etyp")
			assert.True(t, ok)
			assert.Equal(t, "order.created", s)
			_, ok = hdr.ExtraString("missing")
			assert.False(t, ok)
			_, err := hdr.ExtraInt64("etyp")
			assert.ErrorIs(t, err, ErrExtraMalformed)
		})
	}
}

func TestExtraRoundTripInt64(t *testing.T) {
	const large = int64(1700000000)
	for _, l := range layers {
		t.Run(l.name, func(t *testing.T) {
			hdr := l.build(t, map[string]any{"iat": large, "frac": 1.5, "str": "7", "huge": 1e19, "edge": float64(maxExactInt)})
			// go-jose hands numbers back as float64; integrality must survive.
			_, isFloat := hdr.Extra["iat"].(float64)
			assert.True(t, isFloat, "fixture must exercise the float64 path")

			got, err := hdr.ExtraInt64("iat")
			require.NoError(t, err)
			assert.Equal(t, large, got)

			_, err = hdr.ExtraInt64("frac")
			assert.ErrorIs(t, err, ErrExtraMalformed) //nolint:testifylint // independent branch probe; require would abort the peers
			_, err = hdr.ExtraInt64("str")
			assert.ErrorIs(t, err, ErrExtraMalformed) //nolint:testifylint // independent branch probe
			_, err = hdr.ExtraInt64("huge")
			assert.ErrorIs(t, err, ErrExtraMalformed) //nolint:testifylint // independent branch probe
			// 2^53 itself is still exact and must pass; only beyond it is rejected.
			edge, err := hdr.ExtraInt64("edge")
			require.NoError(t, err)
			assert.Equal(t, int64(maxExactInt), edge)
			_, err = hdr.ExtraInt64("absent")
			assert.ErrorIs(t, err, ErrExtraAbsent) //nolint:testifylint // independent branch probe
			assert.NotErrorIs(t, err, ErrExtraMalformed)
		})
	}
}

func TestExtraRoundTripStringSlice(t *testing.T) {
	for _, l := range layers {
		t.Run(l.name, func(t *testing.T) {
			hdr := l.build(t, map[string]any{"sp": []string{"subject", "card"}, "mixed": []any{"a", 1}, "scalar": "x"})
			_, isAny := hdr.Extra["sp"].([]any)
			assert.True(t, isAny, "fixture must exercise the []any path")

			got, err := hdr.ExtraStringSlice("sp")
			require.NoError(t, err)
			assert.Equal(t, []string{"subject", "card"}, got)

			_, err = hdr.ExtraStringSlice("mixed")
			assert.ErrorIs(t, err, ErrExtraMalformed) //nolint:testifylint // independent branch probe
			_, err = hdr.ExtraStringSlice("scalar")
			assert.ErrorIs(t, err, ErrExtraMalformed) //nolint:testifylint // independent branch probe
			_, err = hdr.ExtraStringSlice("absent")
			assert.ErrorIs(t, err, ErrExtraAbsent)
		})
	}
}

func TestExtraAbsentLeavesHeaderExtraNil(t *testing.T) {
	for _, l := range layers {
		t.Run(l.name, func(t *testing.T) {
			hdr := l.build(t, nil)
			assert.Nil(t, hdr.Extra)
			assert.Equal(t, "k", hdr.Kid)
		})
	}
}

func TestExtraOwnedParamsNeverLeakIntoExtra(t *testing.T) {
	key := testKey(t)
	compact, err := Sign([]byte(`{}`), key, &SignOptions{Kid: "k", SigAlg: jose.RS256, Cty: "application/json", Typ: "vnd.test.v1+json", Extra: map[string]any{"x": "y"}})
	require.NoError(t, err)
	_, hdr, err := Verify(compact, &key.PublicKey, &VerifyOptions{AllowedSigAlgs: []jose.SignatureAlgorithm{jose.RS256}})
	require.NoError(t, err)
	assert.Equal(t, "application/json", hdr.Cty)
	assert.Equal(t, "vnd.test.v1+json", hdr.Typ)
	assert.Equal(t, map[string]any{"x": "y"}, hdr.Extra)
}

func TestExtraCollisionRejected(t *testing.T) {
	key := testKey(t)
	names := make([]string, 0, len(ownedParams)+len(reservedParams))
	for owned := range ownedParams {
		names = append(names, owned)
	}
	for reserved := range reservedParams {
		names = append(names, reserved)
	}
	for _, owned := range names {
		t.Run(owned, func(t *testing.T) {
			extra := map[string]any{owned: "evil"}
			_, err := Sign([]byte(`{}`), key, &SignOptions{Kid: "k", SigAlg: jose.RS256, Extra: extra})
			assert.ErrorIs(t, err, ErrExtraCollision) //nolint:testifylint // Encrypt's own collision check follows
			_, err = Encrypt([]byte(`{}`), &key.PublicKey, &EncryptOptions{Kid: "k", KeyAlg: jose.RSA_OAEP_256, Enc: jose.A256GCM, Extra: extra})
			assert.ErrorIs(t, err, ErrExtraCollision)
		})
	}
}

func TestPeekProtectedHeaderReturnsHeaderWithoutKey(t *testing.T) {
	key := testKey(t)
	compact, err := Sign([]byte(`{"a":1}`), key, &SignOptions{
		Kid: "sign-1", SigAlg: jose.PS256, Cty: "application/json", Typ: "vnd.test.v1+json",
		Extra: map[string]any{"jti": "abc", "iat": int64(1700000000), "sp": []string{"subject"}},
	})
	require.NoError(t, err)

	hdr, err := PeekProtectedHeader(compact)
	require.NoError(t, err)
	assert.Equal(t, "sign-1", hdr.Kid)
	assert.Equal(t, "PS256", hdr.Alg)
	assert.Equal(t, "application/json", hdr.Cty)
	assert.Equal(t, "vnd.test.v1+json", hdr.Typ)
	assert.Empty(t, hdr.Enc)
	jti, ok := hdr.ExtraString("jti")
	assert.True(t, ok)
	assert.Equal(t, "abc", jti)
	iat, err := hdr.ExtraInt64("iat")
	require.NoError(t, err)
	assert.Equal(t, int64(1700000000), iat)
	sp, err := hdr.ExtraStringSlice("sp")
	require.NoError(t, err)
	assert.Equal(t, []string{"subject"}, sp)
	for _, owned := range []string{"alg", "kid", "cty", "typ"} {
		assert.NotContains(t, hdr.Extra, owned)
	}

	// Peek must agree with what Verify later reads back from the same bytes.
	_, verified, err := Verify(compact, &key.PublicKey, &VerifyOptions{AllowedSigAlgs: []jose.SignatureAlgorithm{jose.PS256}})
	require.NoError(t, err)
	assert.Equal(t, verified, hdr)
}

func TestVerifyExtraKeepsParamsGoJosePromotes(t *testing.T) {
	// go-jose lifts jwk, nonce and x5c out of ExtraHeaders into struct fields. Extra must
	// still carry them so the verified header equals the peeked one for the same bytes.
	key := testKey(t)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{EmbedJWK: true}).WithHeader("kid", "k").WithHeader("nonce", "n-1"))
	require.NoError(t, err)
	obj, err := signer.Sign([]byte(`{}`))
	require.NoError(t, err)
	compact, err := obj.CompactSerialize()
	require.NoError(t, err)

	_, verified, err := Verify(compact, &key.PublicKey, &VerifyOptions{AllowedSigAlgs: []jose.SignatureAlgorithm{jose.RS256}})
	require.NoError(t, err)
	nonce, ok := verified.ExtraString("nonce")
	assert.True(t, ok)
	assert.Equal(t, "n-1", nonce)
	jwk, isObj := verified.Extra["jwk"].(map[string]any)
	assert.True(t, isObj, "jwk must survive as the decoded JSON object")
	assert.Equal(t, "RSA", jwk["kty"])

	peeked, err := PeekProtectedHeader(compact)
	require.NoError(t, err)
	assert.Equal(t, peeked, verified)
}

func TestPeekProtectedHeaderOnJWEReadsEnc(t *testing.T) {
	key := testKey(t)
	compact, err := Encrypt([]byte(`{}`), &key.PublicKey, &EncryptOptions{Kid: "enc-1", KeyAlg: jose.RSA_OAEP_256, Enc: jose.A256GCM})
	require.NoError(t, err)
	hdr, err := PeekProtectedHeader(compact)
	require.NoError(t, err)
	assert.Equal(t, "enc-1", hdr.Kid)
	assert.Equal(t, "RSA-OAEP-256", hdr.Alg)
	assert.Equal(t, "A256GCM", hdr.Enc)
	assert.Nil(t, hdr.Extra)
}

func TestPeekProtectedHeaderRejectsNonCompact(t *testing.T) {
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	cases := map[string]string{
		"json_body":            `{"json":true}`,
		"two_segments":         b64(`{"alg":"PS256"}`) + ".payload",
		"four_segments":        strings.Repeat(b64(`{}`)+".", 3) + b64(`{}`),
		"segment0_not_b64url":  "!!!.cGF5.c2ln",
		"segment0_std_b64":     "e+/9.cGF5.c2ln",
		"segment0_not_json":    b64(`not json`) + ".cGF5.c2ln",
		"segment0_json_array":  b64(`["alg"]`) + ".cGF5.c2ln",
		"segment0_json_null":   b64(`null`) + ".cGF5.c2ln",
		"segment0_json_string": b64(`"alg"`) + ".cGF5.c2ln",
		"empty":                "",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			hdr, err := PeekProtectedHeader(in)
			require.ErrorIs(t, err, ErrPeekMalformed)
			assert.Equal(t, Header{}, hdr)
		})
	}
}

func TestPeekProtectedHeaderRejectsOversizedSegment0(t *testing.T) {
	// Exactly at the cap decodes; one byte over is rejected before any decode.
	// base64url grows 3 raw bytes to 4; size the raw JSON so the encoded segment lands
	// exactly on the cap.
	rawLen := maxPeekHeaderBytes / 4 * 3
	pad := strings.Repeat("a", rawLen-len(`{"x":""}`))
	inLimit := base64.RawURLEncoding.EncodeToString([]byte(`{"x":"` + pad + `"}`))
	require.Len(t, inLimit, maxPeekHeaderBytes)
	_, err := PeekProtectedHeader(inLimit + ".pA.sA")
	require.NoError(t, err)

	over := strings.Repeat("A", maxPeekHeaderBytes+1)
	_, err = PeekProtectedHeader(over + ".pA.sA")
	assert.ErrorIs(t, err, ErrPeekMalformed) //nolint:testifylint // separate segment-count branch follows
	// Many dots never allocate more than six segments before rejection.
	_, err = PeekProtectedHeader(strings.Repeat(".", 1<<16))
	assert.ErrorIs(t, err, ErrPeekMalformed)
}

func TestPeekProtectedHeaderSurfacesReservedParamsInExtra(t *testing.T) {
	// Reserved names cannot be WRITTEN through Extra, but an opener must still see them.
	seg := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"PS256","kid":"k","crit":["b64"],"b64":false}`))
	hdr, err := PeekProtectedHeader(seg + ".pA.sA")
	require.NoError(t, err)
	crit, err := hdr.ExtraStringSlice("crit")
	require.NoError(t, err)
	assert.Equal(t, []string{"b64"}, crit)
	assert.Equal(t, false, hdr.Extra["b64"])
}

func TestNilHeaderAccessorsReportAbsent(t *testing.T) {
	var hdr *Header
	_, ok := hdr.ExtraString("x")
	assert.False(t, ok)
	_, err := hdr.ExtraInt64("x")
	assert.ErrorIs(t, err, ErrExtraAbsent) //nolint:testifylint // a different accessor's nil-guard follows
	_, err = hdr.ExtraStringSlice("x")
	assert.ErrorIs(t, err, ErrExtraAbsent)
}

func TestPeekProtectedHeaderIgnoresNonStringOwnedParams(t *testing.T) {
	// A forged header with the wrong JSON type for an owned param yields the zero string,
	// not a panic; the value is still not copied into Extra.
	seg := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":1,"kid":["k"],"typ":null,"x":2}`))
	hdr, err := PeekProtectedHeader(seg + ".pA.sA")
	require.NoError(t, err)
	assert.Equal(t, Header{Extra: map[string]any{"x": float64(2)}}, hdr)
}

func TestNilExtraLeavesProtectedHeaderKeysUnchanged(t *testing.T) {
	// HTTP jose never sets Extra/Typ; the protected header must carry exactly the pre-seam
	// param set on both layers.
	key := testKey(t)
	jws, err := Sign([]byte(`{}`), key, &SignOptions{Kid: "k", SigAlg: jose.RS256, Cty: "application/json"})
	require.NoError(t, err)
	jwe, err := Encrypt([]byte(`{}`), &key.PublicKey, &EncryptOptions{Kid: "k", KeyAlg: jose.RSA_OAEP_256, Enc: jose.A256GCM, Cty: "application/json"})
	require.NoError(t, err)

	keysOf := func(compact string) []string {
		raw, err := base64.RawURLEncoding.DecodeString(strings.SplitN(compact, ".", 2)[0])
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	assert.Equal(t, []string{"alg", "cty", "kid"}, keysOf(jws))
	assert.Equal(t, []string{"alg", "cty", "enc", "kid"}, keysOf(jwe))
}

// The boundary itself, pinned at the gate all three doors share: a segment 0 exactly at the
// cap passes, one byte over is refused. Sign cannot land a header on the cap (base64 grows in
// 4-character steps), so the at-limit case is built by hand, as the peek test does.
func TestBoundedSegmentsBoundaryAtTheCap(t *testing.T) {
	rawLen := maxPeekHeaderBytes / 4 * 3
	pad := strings.Repeat("a", rawLen-len(`{"x":""}`))
	atLimit := base64.RawURLEncoding.EncodeToString([]byte(`{"x":"` + pad + `"}`))
	require.Len(t, atLimit, maxPeekHeaderBytes)

	body := atLimit + ".cGF5.c2ln"
	trimmed, segments, err := boundedSegments(" " + body + "\n")
	require.NoError(t, err, "a segment 0 exactly at the cap must pass")
	assert.Equal(t, body, trimmed, "the doors must parse the body this measured, not the caller's")
	assert.Len(t, segments, 3)

	_, _, err = boundedSegments(atLimit + "A.cGF5.c2ln")
	assert.ErrorIs(t, err, ErrHeaderTooLarge, "one byte over must be refused")
}

// The charset gate must accept every base64url character and refuse padding: dropping - and _
// from the allowlist would refuse real tokens, and admitting = would reopen the JSON bypass.
func TestBoundedSegmentsCharset(t *testing.T) {
	_, _, err := boundedSegments("ab-_09azZA.cGF5.c2ln")
	require.NoError(t, err, "- and _ are base64url characters")

	_, _, err = boundedSegments("YWJj=.cGF5.c2ln")
	require.ErrorIs(t, err, ErrNotCompact, "base64 padding is not part of a compact serialization")

	// len%4 == 1 leaves 6 bits, which no unpadded encoding produces. Without this rule the
	// segment reaches go-jose, whose own decode failure arrives as the door's generic error
	// with the ErrNotCompact class lost.
	_, _, err = boundedSegments("YWJjZ.cGF5.c2ln")
	assert.ErrorIs(t, err, ErrNotCompact, "len%4==1 is not a producible unpadded base64url length")
}

// Every printable last character, at both spare-bit widths and at none, must be judged exactly
// as the strict decoder judges it: a wrong mask at either width disagrees on some character.
// The input is all printable ASCII, not the production alphabet, so a typo there cannot shrink
// it; \r and \n stay out because the decoder skips them.
func TestSegmentChecksMatchStrictDecode(t *testing.T) {
	for _, prefix := range []string{"Q", "QU", "QUJ"} {
		for c := byte('!'); c <= '~'; c++ {
			s := prefix + string(c)
			_, strictErr := base64.RawURLEncoding.Strict().DecodeString(s)
			assert.Equal(t, strictErr == nil, isBase64URL(s) && hasZeroSpareBits(s), "segment %q", s)
		}
	}
	assert.True(t, isBase64URL("") && hasZeroSpareBits(""), "an empty segment carries no spare bits")
}

func TestSegmentChecksDoNotAllocate(t *testing.T) {
	segment := strings.Repeat("QUJD", 256) + "QUE"
	allocs := testing.AllocsPerRun(100, func() {
		_ = isBase64URL(segment) && hasZeroSpareBits(segment)
	})
	assert.Zero(t, allocs)
}

// A segment re-spelled in its spare bits decodes to the same bytes, so it is refused at the
// shared gate, at either width and in any position, under ErrNotCompact and its own sentinel.
func TestCompactPreCheckRefusesNonCanonicalSpareBits(t *testing.T) {
	// "QQ" and "QUE" are canonical; R, Y, F and G set the lowest and the highest spare bit.
	tests := []struct {
		name    string
		compact string
	}{
		{"header_low_four_bits", "QR.cGF5.c2ln"},
		{"header_low_two_bits", "QUF.cGF5.c2ln"},
		{"middle_low_four_bits", "aGRy.QR.c2ln"},
		{"last_low_two_bits", "aGRy.a2V5.aXY.Y3Q.QUF"},
		{"highest_spare_bit_at_width_two", "aGRy.cGF5.QY"},
		{"highest_spare_bit_at_width_three", "aGRy.cGF5.QUG"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := boundedSegments(tt.compact)
			require.ErrorIs(t, err, ErrNotCompact)
			require.ErrorIs(t, err, ErrNonCanonicalEncoding)

			segments, err := CompactSegments(tt.compact)
			assert.Nil(t, segments)
			require.ErrorIs(t, err, ErrNonCanonicalEncoding)

			_, err = PeekProtectedHeader(tt.compact)
			require.ErrorIs(t, err, ErrPeekMalformed)
			require.ErrorIs(t, err, ErrNonCanonicalEncoding)
		})
	}

	for _, canonical := range []string{"aGRy.QQ.c2ln", "aGRy.QUE.c2ln", "aGRy..c2ln"} {
		_, _, err := boundedSegments(canonical)
		require.NoError(t, err, "canonical segments pass: %q", canonical)
	}

	_, _, err := boundedSegments("aGRy.cGF+.c2ln")
	require.ErrorIs(t, err, ErrNotCompact)
	assert.NotErrorIs(t, err, ErrNonCanonicalEncoding, "an alphabet refusal must not carry the spare-bit class")
}

func TestNewHeaderReportsCtyPresence(t *testing.T) {
	tests := []struct {
		name    string
		params  map[string]any
		cty     string
		present bool
	}{
		{"absent", map[string]any{"alg": "RS512"}, "", false},
		{"present_jwe", map[string]any{"cty": "JWE"}, "JWE", true},
		{"present_empty", map[string]any{"cty": ""}, "", true},
		{"present_null", map[string]any{"cty": nil}, "", true},
		{"present_non_string", map[string]any{"cty": float64(42)}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hdr := newHeader(tt.params)
			assert.Equal(t, tt.cty, hdr.Cty)
			assert.Equal(t, tt.present, hdr.CtyPresent)
		})
	}
}

// A detached JWS keeps an empty middle segment, which the shared checks accept; they still trim.
func TestCompactSegmentsReturnsTrimmedSegments(t *testing.T) {
	segments, err := CompactSegments(" aGRy..c2ln\n")
	require.NoError(t, err)
	assert.Equal(t, []string{"aGRy", "", "c2ln"}, segments)
}

func TestCompactSegmentsRefusals(t *testing.T) {
	tests := []struct {
		name    string
		compact string
		want    error
	}{
		{"two_segments", "aGRy.c2ln", ErrNotCompact},
		{"oversize_header", strings.Repeat("A", maxPeekHeaderBytes+4) + "..c2ln", ErrHeaderTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			segments, err := CompactSegments(tt.compact)
			assert.Nil(t, segments)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
