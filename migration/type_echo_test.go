package migration

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	testconsts "github.com/gaborage/go-bricks/testing"
)

// A connection string put under database.type carries the password, so no refusal,
// result field or log line may echo that value.
var (
	typeEchoSecret = testconsts.FakePassword("type-echo")
	dsnShapedType  = "postgresql://user:" + typeEchoSecret + "@db.internal:5432/app"
)

func TestMigratorIdentityRefusalWithholdsATypeThatIsNotAPlainIdentifier(t *testing.T) {
	cfgs := map[string]*config.DatabaseConfig{"t1": withType(pgTenant("h", 5432, "d", "s", "u"), dsnShapedType)}

	res, runs := runFleetWith(t, newFlywayMigratorForTest(t), []string{"t1"}, cfgs, sharedMigrator, ActionMigrate, 1)

	require.Len(t, res.Results, 1)
	require.ErrorIs(t, res.Results[0].Err, ErrMigratorIdentityUndeliverable)
	assert.Zero(t, runs)
	assert.Contains(t, res.Results[0].Vendor, "withheld")
	assert.NotContains(t, fmt.Sprintf("%+v", res), typeEchoSecret)
}

func TestTypeRefusalStillNamesAPlainUnsupportedType(t *testing.T) {
	cfgs := map[string]*config.DatabaseConfig{"t1": withType(pgTenant("h", 5432, "d", "s", "u"), "postgres")}

	res, _ := runFleetWith(t, newFlywayMigratorForTest(t), []string{"t1"}, cfgs, nil, ActionMigrate, 1)

	require.Len(t, res.Results, 1)
	assert.EqualError(t, res.Results[0].Err, `migration: database.type must be exactly a supported type: `+
		`unsupported database type: "postgres" (supported: [postgresql oracle])`)
}

// A type-less tenant inherits the runner's type and still runs when that type is
// unsupported, so the runner's value reaches the start-of-run log line and the audit event.
func TestTypeLessTenantRunKeepsANonIdentifierRunnerTypeOutOfLogs(t *testing.T) {
	requireShellStubs(t)
	stub, _ := createCommandCapturingStub(t, minimalMigrateSuccessJSON)
	cfg := &config.Config{Database: config.DatabaseConfig{Type: dsnShapedType}, App: config.AppConfig{Env: "test"}}
	var res *MigrateAllResult
	var err error
	output := captureMigrationStdout(t, func() {
		log := logger.New("debug", false)
		res, err = MigrateAll(context.Background(), NewFlywayMigrator(cfg, log), &fakeLister{ids: []string{"t1"}},
			newFakeConfigProvider(map[string]*config.DatabaseConfig{"t1": withType(pgTenant("h", 5432, "d", "s", "u"), "")}),
			ActionMigrate, MigrateAllOptions{BaseConfig: makeBaseConfig(t, stub), Logger: log})
	})

	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	require.NoError(t, res.Results[0].Err)
	assert.Contains(t, output, "Starting Flyway command", "the run's log must be captured for the check to mean anything")
	assert.NotContains(t, output, typeEchoSecret)
	assert.NotContains(t, fmt.Sprintf("%+v", res), typeEchoSecret)
}
