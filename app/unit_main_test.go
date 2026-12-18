//go:build !integration

package app

import (
	"os"
	"testing"

	"github.com/gaborage/go-bricks/internal/testutil"
)

// TestMain unsets the PGSSL* variables config judges, so an ambient value cannot flip a
// PostgreSQL section's validation verdict in this package's tests. It is the unit-build twin
// of integration_main_test.go's.
func TestMain(m *testing.M) {
	testutil.UnsetPostgresSSLEnv()
	os.Exit(m.Run())
}
