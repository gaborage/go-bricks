package app_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	dbtesting "github.com/gaborage/go-bricks/database/testing"
	"github.com/gaborage/go-bricks/inbox"
	"github.com/gaborage/go-bricks/keystore"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/outbox"
	"github.com/gaborage/go-bricks/scheduler"
)

// TestRegisterAcceptsTheFrameworkModules registers the four framework modules, enabled, before a
// consumer module: none of them writes to the deps or the config they share.
func TestRegisterAcceptsTheFrameworkModules(t *testing.T) {
	cfg := &config.Config{
		Scheduler: config.SchedulerConfig{
			Timezone: config.DefaultTimezone,
			Timeout:  config.SchedulerTimeoutConfig{Shutdown: time.Second, SlowJob: time.Minute},
			Summary:  config.SchedulerSummaryConfig{Window: time.Hour},
		},
		Outbox: config.OutboxConfig{Enabled: true},
		Inbox:  config.InboxConfig{Enabled: true},
		KeyStore: config.KeyStoreConfig{Keys: map[string]config.KeyPairConfig{
			"hmac": {Secret: config.KeySourceConfig{Value: base64.StdEncoding.EncodeToString(make([]byte, 32))}},
		}},
	}
	db := dbtesting.NewTestDB(database.PostgreSQL)
	db.ExpectQuery("SELECT").WillReturnRows(dbtesting.NewRowSet("id"))
	db.ExpectExec("DELETE").WillReturnRowsAffected(0)
	deps := &app.ModuleDeps{
		Logger: logger.New("disabled", true), Config: cfg, DBConfigured: true, MessagingConfigured: true,
		DB:        func(context.Context) (database.Interface, error) { return db, nil },
		Messaging: func(context.Context) (messaging.AMQPClient, error) { return nil, errors.New("unused") },
	}
	registry := app.NewModuleRegistry(deps)
	t.Cleanup(func() { _ = registry.Shutdown() })
	for _, module := range []app.Module{
		scheduler.NewModule(), outbox.NewModule(), inbox.NewModule(), keystore.NewModule(), frameworkRootModule{},
	} {
		require.NoError(t, registry.Register(module), module.Name())
	}
	require.NotNil(t, deps.Outbox)
	require.NotNil(t, deps.Inbox)
	require.NotNil(t, deps.KeyStore)
}
