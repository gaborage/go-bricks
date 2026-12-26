package upgrade

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOnlyMintMakesAMintedToken(t *testing.T) {
	assert.True(t, Mint().Minted())
	assert.False(t, Token{}.Minted())
}
