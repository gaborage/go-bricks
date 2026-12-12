package sysroute

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestTokenMintedOnlyByMint pins that the zero Token, the one value code outside this module
// can still produce, is not a minted one.
func TestTokenMintedOnlyByMint(t *testing.T) {
	assert.True(t, Mint().Minted())
	assert.False(t, Token{}.Minted())
}
