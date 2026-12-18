//go:build integration

package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/testing/containers"
)

// pkgBroker holds the single RabbitMQ testcontainer this package's test binary shares
// (ADR-020). Starting lazily keeps a run that selects no broker test from booting RabbitMQ.
var pkgBroker = containers.NewShared("RabbitMQ", 3*time.Minute,
	func(ctx context.Context) (*containers.RabbitMQContainer, bool, error) {
		return containers.StartRabbitMQContainerForTestMain(ctx, nil)
	})

// TestMain unsets the PGSSL* variables config judges, then terminates the shared container
// after the whole binary has run. It never exits early: without Docker the individual tests
// still skip themselves.
func TestMain(m *testing.M) {
	testutil.UnsetPostgresSSLEnv()
	code := m.Run()
	pkgBroker.Close()
	os.Exit(code)
}
