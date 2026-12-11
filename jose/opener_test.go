package jose

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/jose/internal/cryptoadapter"
)

// Direct unit tests for mapDecryptError / mapVerifyError. The end-to-end roundtrip
// covers ErrParseEncrypted, ErrDecryptFailed, ErrParseSigned, and ErrVerifyFailed
// indirectly; the table tests below cover the remaining sentinels (ErrKidMissing,
// ErrKidMismatch, default) plus the full mapVerifyError surface.

func TestMapDecryptErrorAllArms(t *testing.T) {
	hdr := cryptoadapter.Header{Kid: "k1", Alg: "RSA-OAEP-256", Enc: "A256GCM"}
	tests := []struct {
		name     string
		in       error
		wantCode string
		wantStat int
	}{
		{name: "parse_failed", in: cryptoadapter.ErrParseEncrypted, wantCode: "JOSE_MALFORMED", wantStat: 400},
		{name: "kid_missing", in: cryptoadapter.ErrKidMissing, wantCode: "JOSE_KID_MISSING", wantStat: 401},
		{name: "kid_mismatch", in: cryptoadapter.ErrKidMismatch, wantCode: "JOSE_KID_UNKNOWN", wantStat: 401},
		{name: "decrypt_failed", in: cryptoadapter.ErrDecryptFailed, wantCode: "JOSE_DECRYPT_FAILED", wantStat: 401},
		{name: "default_unknown", in: errors.New("something else"), wantCode: "JOSE_DECRYPT_FAILED", wantStat: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapDecryptError(tt.in, &hdr)
			assert.Equal(t, tt.wantCode, got.Code)
			assert.Equal(t, tt.wantStat, got.Status)
		})
	}
}

func TestMapVerifyErrorAllArms(t *testing.T) {
	hdr := cryptoadapter.Header{Kid: "k1", Alg: "RS256"}
	tests := []struct {
		name     string
		in       error
		wantCode string
		wantStat int
	}{
		{name: "parse_failed", in: cryptoadapter.ErrParseSigned, wantCode: "JOSE_INNER_NOT_JWS", wantStat: 400},
		{name: "kid_missing", in: cryptoadapter.ErrKidMissing, wantCode: "JOSE_KID_MISSING", wantStat: 401},
		{name: "kid_mismatch", in: cryptoadapter.ErrKidMismatch, wantCode: "JOSE_KID_UNKNOWN", wantStat: 401},
		{name: "verify_failed", in: cryptoadapter.ErrVerifyFailed, wantCode: "JOSE_SIGNATURE_INVALID", wantStat: 401},
		{name: "default_unknown", in: errors.New("something else"), wantCode: "JOSE_SIGNATURE_INVALID", wantStat: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapVerifyError(tt.in, &hdr)
			assert.Equal(t, tt.wantCode, got.Code)
			assert.Equal(t, tt.wantStat, got.Status)
		})
	}
}

func TestParseClaimsNonObjectPayload(t *testing.T) {
	c := parseClaims([]byte("not-json-at-all"))
	require.NotNil(t, c)
	assert.Empty(t, c.Raw)
	assert.Empty(t, c.Issuer)
}

func TestParseClaimsAudAsString(t *testing.T) {
	c := parseClaims([]byte(`{"aud":"single-audience"}`))
	assert.Equal(t, []string{"single-audience"}, c.Audience)
}

// oversizedHeader pads a protected header past the adapter's bound. The bound itself is
// cryptoadapter's unexported maxPeekHeaderBytes, so this uses a value far above it rather
// than re-spelling the constant across the package boundary.
func oversizedHeader() map[string]any {
	return map[string]any{"pad": strings.Repeat("a", 1<<20)}
}

// The header bound applies to every compact Open parses, at both layers and in every mode.
// go-jose enforces no bound of its own, so without it these tokens open normally.
func TestOpenRefusesAnOversizedProtectedHeader(t *testing.T) {
	f := newTestFixture(t)
	ourPub, err := f.resolver.PublicKey("our-key")
	require.NoError(t, err)
	peerPriv, err := f.resolver.PrivateKey("peer-key")
	require.NoError(t, err)

	bigJWE, err := cryptoadapter.Encrypt([]byte(`{"a":1}`), ourPub, &cryptoadapter.EncryptOptions{
		Kid: "our-key", KeyAlg: DefaultKeyAlg, Enc: DefaultEnc, Cty: ctyNestedJWS, Extra: oversizedHeader(),
	})
	require.NoError(t, err)

	bigJWS, err := cryptoadapter.Sign([]byte(`{"a":1}`), peerPriv, &cryptoadapter.SignOptions{
		Kid: "peer-key", SigAlg: DefaultSigAlg, Cty: DefaultCty, Extra: oversizedHeader(),
	})
	require.NoError(t, err)
	// A normal-sized JWE carrying the oversized inner JWS: the outer layer passes the bound,
	// the inner one must not.
	nestedOverInner, err := cryptoadapter.Encrypt([]byte(bigJWS), ourPub, &cryptoadapter.EncryptOptions{
		Kid: "our-key", KeyAlg: DefaultKeyAlg, Enc: DefaultEnc, Cty: ctyNestedJWS,
	})
	require.NoError(t, err)

	bare := bareInbound()
	bare.DecryptKid = "our-key"
	bigBareJWE, err := cryptoadapter.Encrypt([]byte(`{"a":1}`), ourPub, &cryptoadapter.EncryptOptions{
		Kid: "our-key", KeyAlg: DefaultKeyAlg, Enc: bare.Enc, Extra: oversizedHeader(),
	})
	require.NoError(t, err)

	tests := []struct {
		name     string
		compact  string
		policy   *Policy
		wantCode string
	}{
		{"nested_outer_jwe_header", bigJWE, f.inbound, codeMalformed},
		{"nested_inner_jws_header", nestedOverInner, f.inbound, "JOSE_INNER_NOT_JWS"},
		{"bare_jwe_header", bigBareJWE, bare, codeMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plaintext, _, _, openErr := Open(tt.compact, tt.policy, f.resolver)
			assert.Nil(t, plaintext)
			requireJOSEErrorCode(t, openErr, tt.wantCode)
		})
	}
}

// respellAtEachWidth seals payloads of growing length until, for each spare-bit width (len%4
// of 2 and of 3), some compact holds a segment at that width, and returns those compacts with
// the lowest spare bit of that segment's last character flipped: go-jose decodes them to the
// same bytes, only the spelling changes.
func respellAtEachWidth(t *testing.T, seal func(payload []byte) string) map[int]string {
	t.Helper()
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := map[int]string{}
	for pad := 0; pad < 6 && len(out) < 2; pad++ {
		compact := seal([]byte(`{"a":"` + strings.Repeat("x", pad) + `"}`))
		for i, segment := range strings.Split(compact, ".") {
			if width := len(segment) % 4; width != 0 && out[width] == "" {
				respelled := strings.Split(compact, ".")
				respelled[i] = segment[:len(segment)-1] + string(alphabet[strings.IndexByte(alphabet, segment[len(segment)-1])^1])
				out[width] = strings.Join(respelled, ".")
			}
		}
	}
	require.Len(t, out, 2, "no payload gave a segment at each spare-bit width")
	return out
}

// requireNonCanonicalRefusal asserts the door's code and that the spare-bit rule is the cause.
func requireNonCanonicalRefusal(t *testing.T, err error, wantCode string) {
	t.Helper()
	var jerr *Error
	require.ErrorAs(t, err, &jerr)
	assert.Equal(t, wantCode, jerr.Code)
	assert.Equal(t, 400, jerr.Status)
	require.ErrorIs(t, jerr.Cause, cryptoadapter.ErrNotCompact)
	require.ErrorIs(t, jerr.Cause, cryptoadapter.ErrNonCanonicalEncoding)
}

// A compact re-spelled only in a segment's spare trailing bits still opens under go-jose's
// lenient decode; every layer refuses it, at either width, with the code it uses for any
// malformed compact.
func TestOpenRefusesNonCanonicalSpareBits(t *testing.T) {
	f := newTestFixture(t)
	ourPub, err := f.resolver.PublicKey("our-key")
	require.NoError(t, err)
	peerPriv, err := f.resolver.PrivateKey("peer-key")
	require.NoError(t, err)
	bareOut, bareIn := bareOutbound(), bareInbound()
	bareOut.EncryptKid, bareIn.DecryptKid = "our-key", "our-key"

	sealWith := func(p *Policy) func([]byte) string {
		return func(payload []byte) string {
			out, err := Seal(payload, p, f.resolver)
			require.NoError(t, err)
			return out
		}
	}
	signInner := func(payload []byte) string {
		out, err := cryptoadapter.Sign(payload, peerPriv, &cryptoadapter.SignOptions{Kid: "peer-key", SigAlg: DefaultSigAlg, Cty: DefaultCty})
		require.NoError(t, err)
		return out
	}
	encryptOuter := func(inner string) string {
		out, err := cryptoadapter.Encrypt([]byte(inner), ourPub, &cryptoadapter.EncryptOptions{
			Kid: "our-key", KeyAlg: DefaultKeyAlg, Enc: DefaultEnc, Cty: ctyNestedJWS,
		})
		require.NoError(t, err)
		return out
	}

	tests := []struct {
		name     string
		seal     func([]byte) string
		wrap     func(string) string
		policy   *Policy
		wantCode string
	}{
		{"nested_outer_jwe", sealWith(f.outbound), nil, f.inbound, codeMalformed},
		{"nested_inner_jws", signInner, encryptOuter, f.inbound, codeInnerNotJWS},
		{"bare_jwe", sealWith(bareOut), nil, bareIn, codeMalformed},
	}
	for _, tt := range tests {
		variants := respellAtEachWidth(t, tt.seal)
		for _, width := range []int{2, 3} {
			respelled := variants[width]
			t.Run(fmt.Sprintf("%s_width_%d", tt.name, width), func(t *testing.T) {
				if tt.wrap != nil {
					respelled = tt.wrap(respelled)
				}
				plaintext, _, _, openErr := Open(respelled, tt.policy, f.resolver)
				assert.Nil(t, plaintext)
				requireNonCanonicalRefusal(t, openErr, tt.wantCode)
			})
		}
	}
}

// jsonJWS and jsonJWE re-serialize a compact token's untouched segments as the flattened JSON
// serialization, so the serialization is the token's only defect.
func jsonJWS(compact string) string {
	s := strings.Split(compact, ".")
	return fmt.Sprintf(`{"protected":%q,"payload":%q,"signature":%q}`, s[0], s[1], s[2])
}

func jsonJWE(compact string) string {
	s := strings.Split(compact, ".")
	return fmt.Sprintf(`{"protected":%q,"encrypted_key":%q,"iv":%q,"ciphertext":%q,"tag":%q}`, s[0], s[1], s[2], s[3], s[4])
}

// The documented wire format is compact: a JSON-serialized layer gets the code a malformed
// compact one does.
func TestOpenRefusesJSONSerialization(t *testing.T) {
	f := newTestFixture(t)
	nested, err := Seal([]byte(`{"a":1}`), f.outbound, f.resolver)
	require.NoError(t, err)

	ourPub, err := f.resolver.PublicKey("our-key")
	require.NoError(t, err)
	peerPriv, err := f.resolver.PrivateKey("peer-key")
	require.NoError(t, err)
	innerJWS, err := cryptoadapter.Sign([]byte(`{"a":1}`), peerPriv, &cryptoadapter.SignOptions{
		Kid: "peer-key", SigAlg: DefaultSigAlg, Cty: DefaultCty,
	})
	require.NoError(t, err)
	nestedOverJSONInner, err := cryptoadapter.Encrypt([]byte(jsonJWS(innerJWS)), ourPub, &cryptoadapter.EncryptOptions{
		Kid: "our-key", KeyAlg: DefaultKeyAlg, Enc: DefaultEnc, Cty: ctyNestedJWS,
	})
	require.NoError(t, err)

	bareOut, bareIn := bareOutbound(), bareInbound()
	bareOut.EncryptKid = "our-key"
	bare, err := Seal([]byte(`{"a":1}`), bareOut, f.resolver)
	require.NoError(t, err)

	tests := []struct {
		name     string
		compact  string
		policy   *Policy
		wantCode string
	}{
		{"nested_outer_jwe", jsonJWE(nested), f.inbound, codeMalformed},
		{"nested_inner_jws", nestedOverJSONInner, f.inbound, codeInnerNotJWS},
		{"bare_jwe", jsonJWE(bare), bareIn, codeMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plaintext, _, _, openErr := Open(tt.compact, tt.policy, f.resolver)
			assert.Nil(t, plaintext)
			requireJOSEErrorCode(t, openErr, tt.wantCode)
		})
	}
}
