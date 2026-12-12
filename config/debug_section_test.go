package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateDebugTrustedProxiesRejectsAllInvalid(t *testing.T) {
	cfg := &DebugConfig{TrustedProxies: []string{"garbage", "also-bad"}}
	assertValidationError(t, checkDebug(cfg), "debug.trustedproxies")
}

// TestValidateDebugTrustedProxiesWiredIntoValidate guards that the top-level Validate()
// actually invokes checkDebug — not just that checkDebug works in isolation — so a
// future refactor cannot silently drop the debug-config validation hook.
func TestValidateDebugTrustedProxiesWiredIntoValidate(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Debug.TrustedProxies = []string{"bad-cidr"}
	err := Validate(cfg)
	require.Error(t, err)
	assert.ErrorContains(t, err, "debug config:") //nolint:testifylint // wrapper prefix; the independent inner-cause clause follows
	require.ErrorContains(t, err, "debug.trustedproxies")
}

func TestValidateDebugTrustedProxiesAcceptsValidCases(t *testing.T) {
	tests := []struct {
		name string
		cfg  *DebugConfig
	}{
		{name: "empty_is_valid", cfg: &DebugConfig{}},
		{name: "single_valid", cfg: &DebugConfig{TrustedProxies: []string{"10.0.0.0/8"}}},
		{name: "partial_invalid_keeps_valid", cfg: &DebugConfig{TrustedProxies: []string{"10.0.0.0/8", "bad"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, checkDebug(tt.cfg))
		})
	}
}

func TestValidateDebugTrustedProxiesRejectsHostBits(t *testing.T) {
	err := checkDebug(&DebugConfig{TrustedProxies: []string{"10.0.0.0/8", "127.0.0.1/8"}})
	assertValidationError(t, err, "debug.trustedproxies")
	require.ErrorContains(t, err, "host bits set")
	assert.ErrorContains(t, err, "127.0.0.0/8")
}
