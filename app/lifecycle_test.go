package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	dbtesting "github.com/gaborage/go-bricks/database/testing"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/server"
)

const (
	testApp = "test-app"
)

func TestShutdownTimeouts(t *testing.T) {
	tests := []struct {
		name      string
		cfg       *config.Config
		wantInner time.Duration
		wantOuter time.Duration
	}{
		{
			name:      "nil_cfg_uses_documented_defaults",
			cfg:       nil,
			wantInner: 10 * time.Second,
			wantOuter: 15 * time.Second,
		},
		{
			name:      "positive_config_overrides_default",
			cfg:       &config.Config{Server: config.ServerConfig{Timeout: config.TimeoutConfig{Shutdown: 30 * time.Second}}},
			wantInner: 30 * time.Second,
			wantOuter: 35 * time.Second,
		},
		{
			name:      "small_positive_config_keeps_5s_headroom",
			cfg:       &config.Config{Server: config.ServerConfig{Timeout: config.TimeoutConfig{Shutdown: 1 * time.Second}}},
			wantInner: 1 * time.Second,
			wantOuter: 6 * time.Second,
		},
		{
			name:      "zero_config_falls_back_to_default",
			cfg:       &config.Config{Server: config.ServerConfig{Timeout: config.TimeoutConfig{Shutdown: 0}}},
			wantInner: 10 * time.Second,
			wantOuter: 15 * time.Second,
		},
		{
			name:      "negative_config_falls_back_to_default",
			cfg:       &config.Config{Server: config.ServerConfig{Timeout: config.TimeoutConfig{Shutdown: -5 * time.Second}}},
			wantInner: 10 * time.Second,
			wantOuter: 15 * time.Second,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := &App{cfg: tc.cfg}
			gotInner, gotOuter := app.shutdownTimeouts()
			assert.Equal(t, tc.wantInner, gotInner, "inner timeout")
			assert.Equal(t, tc.wantOuter, gotOuter, "outer timeout")
			assert.Equal(t, gotInner+5*time.Second, gotOuter, "outer must equal inner + 5s headroom")
		})
	}
}

// recordingModule runs a hook when its Shutdown is invoked, letting tests observe what
// other shutdown phases have already run at module-teardown time.
type recordingModule struct {
	onShutdown func()
}

func (recordingModule) Name() string           { return "recording" }
func (recordingModule) Init(*ModuleDeps) error { return nil }
func (m recordingModule) Shutdown() error {
	if m.onShutdown != nil {
		m.onShutdown()
	}
	return nil
}

func TestShutdownStopsServerBeforeModules(t *testing.T) {
	fixture := newTestAppFixture(t)
	fixture.messaging.ExpectClose(nil)
	fixture.db.On(methodClose).Return(nil)

	serverShutdownsAtModuleTeardown := -1
	require.NoError(t, fixture.app.registry.Register(&recordingModule{onShutdown: func() {
		serverShutdownsAtModuleTeardown = fixture.server.shutdownCount()
	}}))

	require.NoError(t, fixture.app.Shutdown(context.Background()))

	// The HTTP server must be shut down before modules are torn down: http.Server.Shutdown
	// synchronously drains in-flight HTTP handlers, so they finish against live modules
	// rather than racing module teardown.
	assert.Equal(t, 1, serverShutdownsAtModuleTeardown,
		"server must shut down before modules")
}

// TestShutdownStopsSlotsBeforeModules pins that the stop walk is wired into Shutdown at
// all, and that ADR-029's order survives: every kind's inbound work is halted before any
// module is torn down, so no module receives fresh work while it is shutting down. The
// server, whose Shutdown stops the probe listener last (ADR-120), stops before either. The
// recording slots stand in for the real kinds because the property under test is the ORDER
// of the phases, not what any one does.
func TestShutdownStopsSlotsBeforeModules(t *testing.T) {
	order := []string{}
	log := logger.New("error", false)
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	a := &App{
		cfg:      cfg,
		logger:   log,
		registry: NewModuleRegistry(&ModuleDeps{Logger: log, Config: cfg}),
		closers:  []namedCloser{},
	}
	srv := newMockServer()
	srv.onShutdown = func() { order = append(order, "shutdown:server") }
	a.server = srv
	a.slots = []resourceSlot{
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentMessaging}, order: &order},
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentStreams}, order: &order},
	}
	require.NoError(t, a.registry.Register(&recordingModule{onShutdown: func() {
		order = append(order, "modules")
	}}))

	require.NoError(t, a.Shutdown(context.Background()))

	assert.Equal(t, []string{"shutdown:server", "stop:messaging", "stop:streams", "modules"}, order)
}

func TestShutdownTiming(t *testing.T) {
	// Test that the shutdown process completes within reasonable time
	cfg := &config.Config{
		App: config.AppConfig{
			Name:    testApp,
			Env:     "test",
			Version: "1.0.0",
		},
	}

	testLogger := logger.New("info", false)

	deps := &ModuleDeps{
		Logger: testLogger,
		Config: cfg,
	}

	app := &App{
		cfg:      cfg,
		logger:   testLogger,
		registry: NewModuleRegistry(deps),
		closers:  []namedCloser{},
	}

	// Test that shutdown completes in reasonable time
	start := time.Now()
	err := app.Shutdown(context.TODO())
	duration := time.Since(start)

	assert.Less(t, duration, 1*time.Second, "Shutdown should complete quickly with no components")
	require.NoError(t, err)

	t.Logf("Shutdown completed in %v", duration)
}

// TestPrepareRuntimeWithScheduler verifies that RegisterJobs is called during prepareRuntime
func TestPrepareRuntimeWithScheduler(t *testing.T) {
	cfg := &config.Config{
		App: config.AppConfig{
			Name:    testApp,
			Env:     "test",
			Version: "1.0.0",
		},
		Server: config.ServerConfig{
			Port: 8080,
		},
		Debug: config.DebugConfig{
			Enabled: false,
		},
		Multitenant: config.MultitenantConfig{
			Enabled: false,
		},
	}

	testLogger := logger.New("info", false)

	deps := &ModuleDeps{
		Logger: testLogger,
		Config: cfg,
	}

	registry := NewModuleRegistry(deps)

	// Register scheduler module
	scheduler := &MockSchedulerModule{name: "scheduler"}
	scheduler.On("Init", deps).Return(nil)
	err := registry.Register(scheduler)
	require.NoError(t, err)

	// Register JobProvider module
	jobProvider := &MockJobProviderModule{name: "job-provider"}
	jobProvider.On("Init", deps).Return(nil)
	jobProvider.On("RegisterJobs", scheduler).Return(nil)
	err = registry.Register(jobProvider)
	require.NoError(t, err)

	// Create minimal app with mocked server
	mockSrv := newMockServer()

	app := &App{
		cfg:      cfg,
		logger:   testLogger,
		registry: registry,
		server:   mockSrv,
		closers:  []namedCloser{},
	}
	app.installSlots(fixturePlan(app.cfg))
	app.judge = readinessJudge{slots: app.slots} // Builder.CreateHealthProbes' step

	// Call prepareRuntime
	err = app.prepareRuntime(context.Background())
	require.NoError(t, err)

	// Verify RegisterJobs was called on the provider
	jobProvider.AssertExpectations(t)
	scheduler.AssertExpectations(t)
}

// publisherDeclaringModule registers a single publisher during DeclareMessaging.
// Used to drive the structural fail-fast check in prepareRuntime — see issue #366.
type publisherDeclaringModule struct{}

func (publisherDeclaringModule) Name() string             { return "publisher-declaring-module" }
func (publisherDeclaringModule) Init(_ *ModuleDeps) error { return nil }
func (publisherDeclaringModule) Shutdown() error          { return nil }
func (publisherDeclaringModule) DeclareMessaging(decls *messaging.Declarations) {
	decls.RegisterExchange(&messaging.ExchangeDeclaration{
		Name:    "test.exchange",
		Type:    messaging.ExchangeTypeTopic,
		Durable: true,
	})
	decls.RegisterPublisher(&messaging.PublisherDeclaration{
		Exchange:   "test.exchange",
		RoutingKey: "test.routing",
		EventType:  "test.event",
	})
}

// newLifecycleCheckApp builds a minimal App suitable for exercising prepareRuntime's
// fail-fast check without standing up the full bootstrap pipeline.
func newLifecycleCheckApp(t *testing.T, cfg *config.Config) *App {
	t.Helper()
	return newLifecycleCheckAppWithLogger(t, cfg, logger.New("info", false))
}

// newLifecycleCheckAppWithLogger is newLifecycleCheckApp with the logger supplied,
// so tests can assert on what prepareRuntime itself emits.
func newLifecycleCheckAppWithLogger(t *testing.T, cfg *config.Config, log logger.Logger) *App {
	t.Helper()
	deps := &ModuleDeps{Logger: log, Config: cfg}
	a := &App{
		cfg:      cfg,
		logger:   log,
		registry: NewModuleRegistry(deps),
		server:   newMockServer(),
		closers:  []namedCloser{},
	}
	a.installSlots(fixturePlan(a.cfg))
	// Mirrors Builder.CreateHealthProbes, which prepareRuntime now demands ran.
	a.judge = readinessJudge{slots: a.slots}
	return a
}

// TestPrepareRuntimeFailsWhenDeclarationsExistAndMessagingUnconfigured guards
// the structural half of issue #366: declarations from MessagingDeclarer modules
// must not be silently dropped when messaging is unset.
func TestPrepareRuntimeFailsWhenDeclarationsExistAndMessagingUnconfigured(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		// Messaging.Broker.URL intentionally empty.
	}
	app := newLifecycleCheckApp(t, cfg)
	require.NoError(t, app.RegisterModule(publisherDeclaringModule{}))

	err := app.prepareRuntime(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "messaging is not configured")
	assert.Contains(t, err.Error(), "publishers=1")
}

// TestPrepareRuntimeErrorListsDeclarationCountsInStructOrder pins the order of
// the counts in the #366 startup error against the DeclarationStats struct order
// that Stats() and the declarer log lines already use. declaringDeclarerModule's
// lopsided topology makes the five counts pairwise distinct, so a swapped pair
// renders differently; the whole parenthesised group is asserted as ONE
// substring, closing paren included, because five separate assertions would pin
// presence rather than order and a prefix would not notice a sixth count.
func TestPrepareRuntimeErrorListsDeclarationCountsInStructOrder(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		// Messaging.Broker.URL intentionally empty.
	}
	app := newLifecycleCheckApp(t, cfg)
	require.NoError(t, app.RegisterModule(&declaringDeclarerModule{name: "distinct-counts"}))

	err := app.prepareRuntime(context.Background())

	require.ErrorContains(t, err, "(exchanges=1, queues=2, bindings=3, publishers=4, consumers=5)")
}

// TestPrepareRuntimeAllowsEmptyDeclarationsWithMessagingUnconfigured verifies
// that the check does not fire when no module declared messaging — startup
// without messaging configured remains valid for apps that don't use AMQP.
func TestPrepareRuntimeAllowsEmptyDeclarationsWithMessagingUnconfigured(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		// Messaging.Broker.URL intentionally empty; no MessagingDeclarer module registered.
	}
	app := newLifecycleCheckApp(t, cfg)

	require.NoError(t, app.prepareRuntime(context.Background()))
}

// TestMessagingDeclarationsGateAsksTheMessagingRow takes the plan as given: declarations are
// refused exactly when the messaging row is unavailable, whatever the database row beside it
// says. Shared messaging with no root broker resolves only on an absent "", so it refuses; a
// dynamic store answers "" only at runtime, so it boots. Per-tenant messaging whose static
// tenants set no messaging.url refuses too, advising the tenant keys, never the root broker
// config rejects beside static tenants (#1853).
func TestMessagingDeclarationsGateAsksTheMessagingRow(t *testing.T) {
	decls := messaging.NewDeclarations()
	publisherDeclaringModule{}.DeclareMessaging(decls)
	row := func(kind string, presence keyPresence) kindPlan { return kindPlan{kind: kind, presence: presence} }
	planned := func(spec string) resourcePlan {
		mode := planMode{spec: spec}
		return mode.inputs().plan(t)
	}

	tests := []struct {
		name      string
		plan      resourcePlan
		refuses   bool
		perTenant bool // the advice names the tenant keys
	}{
		{
			name: "messaging_absent_beside_a_database", refuses: true,
			plan: resourcePlan{database: row(componentDatabase, keyPresent), messaging: row(componentMessaging, keyAbsent)},
		},
		{
			name: "messaging_present_beside_no_database",
			plan: resourcePlan{database: row(componentDatabase, keyAbsent), messaging: row(componentMessaging, keyPresent)},
		},
		{name: "multitenant_without_a_root_broker", plan: planned("mt")},
		{name: "multitenant_shared_without_a_root_broker", plan: planned("mt shared"), refuses: true},
		{name: "dynamic_store_without_a_root_broker", plan: planned("dynamic")},
		{name: "dynamic_store_with_a_root_broker", plan: planned("dynamic broker")},
		{name: "static_tenants_without_a_messaging_url", plan: planned("mt tenants"), refuses: true, perTenant: true},
		{name: "static_tenants_with_a_messaging_url", plan: planned("mt tenanturl")},
		{name: "static_tenants_without_a_messaging_url_behind_a_caller_store", plan: planned("mt tenants caller")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &App{}
			a.installSlots(tt.plan)

			err := a.assertMessagingConfiguredIfDeclared(decls)

			if tt.refuses {
				require.ErrorContains(t, err, "messaging is not configured")
				if tt.perTenant {
					assert.Contains(t, err.Error(), "multitenant.tenants.")
					assert.Contains(t, err.Error(), ".messaging.url")
					assert.NotContains(t, err.Error(), "messaging.broker.url")
					return
				}
				assert.Contains(t, err.Error(), "messaging.broker.url")
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestStartSlotsStopsAlreadyStartedKindsOnFatal pins the unwind on a failed start phase.
// The kinds that came up own live inbound work — the messaging slot's consumers run under
// a context of their own, so the aborting startup context never stops them — and Run returns
// a prepareRuntime failure straight to the caller without calling Shutdown. Without this
// unwind a service that failed to start would keep consuming after startup gave up.
func TestStartSlotsStopsAlreadyStartedKindsOnFatal(t *testing.T) {
	order := []string{}
	a := &App{logger: logger.New("error", false)}
	a.slots = []resourceSlot{
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentDatabase}, order: &order},
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentMessaging}, order: &order},
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentCache}, order: &order},
		&recordingSlot{sealedReadiness: sealedReadiness{kind: componentStreams}, order: &order, startFatal: assert.AnError},
	}

	err := a.startSlots(context.Background())

	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{
		"start:database", "start:messaging", "start:cache", "start:streams",
		"stop:database", "stop:messaging", "stop:cache",
	}, order, "every kind that started is stopped in registration order; the kind that failed is not")
}

// TestPrepareRuntimeAbortsWhenDeclaredConsumersCannotStart pins the #907 grading end to
// end, through the two arms that carry it: messagingSlot.start must return the bootstrap
// failure as FATAL rather than advisory, and prepareRuntime must abort on it rather than
// continue. A service that declared consumers and cannot start them would otherwise serve
// HTTP while consuming nothing. The absent pre-warm WARN is the discriminator: graded as
// advisory, the failure would be swallowed into that one line and startup would succeed.
func TestPrepareRuntimeAbortsWhenDeclaredConsumersCannotStart(t *testing.T) {
	rec := &recLogger{}
	a := newLifecycleCheckAppWithLogger(t, defaultTestConfig(), rec)
	a.messagingManager = newFailingConsumerManager(t, rec, &scriptedBrokerURLProvider{})
	a.messagingDeclarations = declaredConsumerFixture(t)

	err := a.prepareRuntime(context.Background())

	require.Error(t, err, "a declared-but-unstartable consumer set must abort startup")
	_, emitted := loggedEvent(rec, preWarmWarnMsg)
	assert.False(t, emitted, "a fatal bootstrap aborts startup; it is never demoted to the pre-warm WARN")

	assert.Contains(t, err.Error(), "failed to start consumers on the control-plane key")
	require.ErrorIs(t, err, errBrokerLookupFailed)
}

// TestPrepareRuntimeSealsEachKindsReadinessAfterTheStartPhase pins the seal: /ready fails
// closed before prepareRuntime — an application that never started may not take traffic —
// and judges one entry per kind once every slot's start has returned.
func TestPrepareRuntimeSealsEachKindsReadinessAfterTheStartPhase(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
	}
	a := newLifecycleCheckApp(t, cfg)
	a.judge = readinessJudge{slots: a.slots}

	before, beforeCode := runReadyCheck(t, a, cfg)
	require.Equal(t, http.StatusServiceUnavailable, beforeCode, "no kind has sealed a description yet")
	assert.Equal(t, notReadyBodyMap, before)

	require.NoError(t, a.prepareRuntime(context.Background()))

	after, afterCode := runReadyCheck(t, a, cfg)
	assert.Equal(t, http.StatusOK, afterCode)
	assert.Equal(t, readyBodyMap, after)

	components := judgedComponents(t, a)
	for _, kind := range []string{componentDatabase, componentMessaging, componentCache} {
		assert.Equal(t, disabledStatus, components[kind].Status, "the start phase must be followed by a seal")
	}
}

// TestPrepareRuntimeRequiresInstalledSlots pins the fail-fast half of the walk's
// precondition, mirroring Builder.requireSlots. Without it a slot-less App would start no
// kind at all — a service booting green with no database and no consumers.
func TestPrepareRuntimeRequiresInstalledSlots(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	log := logger.New("error", false)
	a := &App{
		cfg:      cfg,
		logger:   log,
		registry: NewModuleRegistry(&ModuleDeps{Logger: log, Config: cfg}),
		server:   newMockServer(),
		closers:  []namedCloser{},
	} // deliberately no installSlots

	err := a.prepareRuntime(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "slots not installed before prepareRuntime")
}

type preWarmCtxSentinelKey struct{}

// ctxRecordingDBConfigProvider captures the sentinel carried by the context that
// reaches DBConfig — the first ctx-aware seam below databaseSlot.start.
type ctxRecordingDBConfigProvider struct {
	mu   sync.Mutex
	seen any
}

func (p *ctxRecordingDBConfigProvider) DBConfig(ctx context.Context, _ string) (*config.DatabaseConfig, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = ctx.Value(preWarmCtxSentinelKey{})
	return &config.DatabaseConfig{Type: dbTypePostgres, Host: localHost}, nil
}

// TestPrepareRuntimePropagatesContextToPreWarm pins that prepareRuntime hands its
// own ctx to the start phase instead of a fresh context.Background(): a
// sentinel value on the caller's context must survive down to the pre-warm
// database seam. The value is the right observable because resourcepool detaches
// cancellation with context.WithoutCancel, which preserves values — so a deadline
// or cancellation would not survive that hop, but a value does.
func TestPrepareRuntimePropagatesContextToPreWarm(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		Database:    config.DatabaseConfig{Type: dbTypePostgres, Host: localHost},
	}
	a := newLifecycleCheckApp(t, cfg)

	provider := &ctxRecordingDBConfigProvider{}
	connector := func(*config.DatabaseConfig, logger.Logger) (database.Interface, error) {
		return dbtesting.NewTestDB(dbTypePostgres), nil
	}
	dbManager := database.NewDbManager(provider, a.logger,
		database.DbManagerOptions{MaxSize: 1, IdleTTL: time.Minute}, connector)
	defer func() { _ = dbManager.Close() }()

	a.dbManager = dbManager

	ctx := context.WithValue(context.Background(), preWarmCtxSentinelKey{}, "from-prepare-runtime")
	require.NoError(t, a.prepareRuntime(ctx))

	provider.mu.Lock()
	defer provider.mu.Unlock()
	assert.Equal(t, "from-prepare-runtime", provider.seen,
		"prepareRuntime must pass its own context to the start phase; context.Background() drops the sentinel")
}

const (
	preWarmWarnMsg = "Pre-warming completed with warnings"
	// preWarmFailureMarker travels from the failing config resolution into the WARN's
	// attached error, so the emission is attributable to pre-warming and nothing else.
	preWarmFailureMarker = "prewarm-config-resolution-refused"
)

// staticDBConfigProvider resolves a usable single-tenant config, or fails with err
// when set — the two outcomes that make the database pre-warm succeed or return an error.
type staticDBConfigProvider struct{ err error }

func (p staticDBConfigProvider) DBConfig(context.Context, string) (*config.DatabaseConfig, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &config.DatabaseConfig{Type: dbTypePostgres, Host: localHost}, nil
}

// newFailingLifecycleDBManager builds a *database.DbManager whose DBConfig resolution
// returns err (nil for a succeeding manager), wired to close via t.Cleanup. Shared by
// the pre-warm tests that only need to control whether database resolution fails.
func newFailingLifecycleDBManager(t *testing.T, log logger.Logger, err error) *database.DbManager {
	t.Helper()
	connector := func(*config.DatabaseConfig, logger.Logger) (database.Interface, error) {
		return dbtesting.NewTestDB(dbTypePostgres), nil
	}
	dbManager := database.NewDbManager(staticDBConfigProvider{err: err}, log,
		database.DbManagerOptions{MaxSize: 1, IdleTTL: time.Minute}, connector)
	t.Cleanup(func() { _ = dbManager.Close() })
	return dbManager
}

// TestPrepareRuntimeWarnsOnlyWhenPreWarmFails pins both directions of prepareRuntime's
// pre-warm error check: a failed pre-warm must surface as a WARN carrying the cause,
// and a clean one must stay silent. Startup succeeds either way — pre-warming is
// advisory, never fatal. The messaging-only row pins that a messagingManager failure
// alone still produces the WARN, with dbManager left nil.
func TestPrepareRuntimeWarnsOnlyWhenPreWarmFails(t *testing.T) {
	tests := []struct {
		configErr     error
		name          string
		wantWarn      bool
		messagingOnly bool
	}{
		{name: "failed_prewarm_warns", configErr: errors.New(preWarmFailureMarker), wantWarn: true},
		{name: "successful_prewarm_stays_silent", configErr: nil, wantWarn: false},
		{name: "messaging_manager_alone_still_prewarms", messagingOnly: true, wantWarn: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Root blocks, so the plan pre-warms both kinds; the managers below decide the outcome.
			cfg := &config.Config{
				App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
				Multitenant: config.MultitenantConfig{Enabled: false},
				Database:    config.DatabaseConfig{Type: dbTypePostgres, Host: localHost},
				Messaging:   config.MessagingConfig{Broker: config.BrokerConfig{URL: "amqp://localhost"}},
			}
			rec := &recLogger{}
			a := newLifecycleCheckAppWithLogger(t, cfg, rec)

			wantErrSubstring := preWarmFailureMarker

			if tt.messagingOnly {
				// dbManager stays nil: this row isolates the messagingManager-only
				// pre-warm failure path (messagingSlot.start in slot.go).
				source := &scriptedBrokerURLProvider{}
				a.messagingManager = newFailingConsumerManager(t, rec, source)
				wantErrSubstring = errBrokerLookupFailed.Error()
			} else {
				a.dbManager = newFailingLifecycleDBManager(t, rec, tt.configErr)
			}

			require.NoError(t, a.prepareRuntime(context.Background()),
				"pre-warming trouble is advisory: startup completes either way")

			event, emitted := loggedEvent(rec, preWarmWarnMsg)
			require.Equal(t, tt.wantWarn, emitted,
				"the pre-warm WARN must track whether pre-warming actually failed")
			if tt.wantWarn {
				assert.Equal(t, "warn", event.level)
				assert.Contains(t, event.err, wantErrSubstring,
					"the WARN must carry the pre-warm error, not just announce one")
			}
		})
	}
}

// TestPrepareRuntimeSkipsPreWarmInMultiTenantMode pins the other half of the pre-warm
// gate. Multi-tenant resources resolve per tenant, so the fixed "" key must never be
// warmed at startup — a database whose config resolution always fails would emit the
// pre-warm WARN if it were.
func TestPrepareRuntimeSkipsPreWarmInMultiTenantMode(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: true},
		Database:    config.DatabaseConfig{Type: dbTypePostgres, Host: localHost}, // "" present: only the tenancy skips
	}
	rec := &recLogger{}
	a := newLifecycleCheckAppWithLogger(t, cfg, rec)

	a.dbManager = newFailingLifecycleDBManager(t, rec, errors.New(preWarmFailureMarker))

	require.NoError(t, a.prepareRuntime(context.Background()))

	_, emitted := loggedEvent(rec, preWarmWarnMsg)
	assert.False(t, emitted, "multi-tenant startup must not pre-warm the fixed \"\" key")
}

// TestPrepareRuntimeSkipsCheckInMultiTenantMode verifies that the static check
// is skipped when multitenant.enabled=true — each tenant supplies its own
// broker URL via the resource source, so a global check would yield false
// positives.
func TestPrepareRuntimeSkipsCheckInMultiTenantMode(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: true},
		// Messaging.Broker.URL intentionally empty.
	}
	app := newLifecycleCheckApp(t, cfg)
	require.NoError(t, app.RegisterModule(publisherDeclaringModule{}))

	require.NoError(t, app.prepareRuntime(context.Background()))
}

// TestPrepareRuntimeSucceedsWithDeclarationsAndConfiguredMessaging is the
// regression guard for the happy path: messaging configured, declarations
// present, prepareRuntime proceeds.
func TestPrepareRuntimeSucceedsWithDeclarationsAndConfiguredMessaging(t *testing.T) {
	cfg := &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		Messaging: config.MessagingConfig{
			Broker: config.BrokerConfig{URL: "amqp://localhost"},
		},
	}
	app := newLifecycleCheckApp(t, cfg)
	require.NoError(t, app.RegisterModule(publisherDeclaringModule{}))

	require.NoError(t, app.prepareRuntime(context.Background()))
}

// debugCheckConfig builds a config whose Debug block enables one endpoint, leaving the
// access-control keys to the caller. Assembled in Go, so it never receives the koanf
// loopback default for allowedips — the state ADR-049 refuses is reachable here by omission.
func debugCheckConfig(allowedIPs []string, bearerToken string) *config.Config {
	return &config.Config{
		App:         config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Multitenant: config.MultitenantConfig{Enabled: false},
		Debug: config.DebugConfig{
			Enabled:     true,
			PathPrefix:  "/_sys",
			AllowedIPs:  allowedIPs,
			BearerToken: bearerToken,
			Endpoints:   config.DebugEndpointsConfig{Health: true},
		},
	}
}

// TestPrepareRuntimeFailsWhenDebugEndpointsHaveNoAccessControl is the guard for ADR-049's
// central claim — that the refusal is *fatal at startup*, not merely an error returned from
// RegisterDebugEndpoints. Every other test calls that method directly; this one drives the
// path the framework actually takes, so a future refactor that drops the error on the floor
// in registerDebugHandlers or prepareRuntime fails here.
func TestPrepareRuntimeFailsWhenDebugEndpointsHaveNoAccessControl(t *testing.T) {
	tests := []struct {
		name        string
		bearerToken string
	}{
		{name: "no_token", bearerToken: ""},
		// A whitespace-only token is not a credential (`Bearer  ` matches it), so it must
		// reach the same abort rather than registering the group behind a guessable one.
		{name: "whitespace_only_token", bearerToken: "   "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newLifecycleCheckApp(t, debugCheckConfig(nil, tt.bearerToken))

			err := app.prepareRuntime(context.Background())

			require.Error(t, err)
			// prepareRuntime passes its callees' errors through untouched, so the error
			// reaching startup must be self-describing on its own: what would have been
			// exposed, at which prefix, and both keys that resolve it.
			assert.Contains(t, err.Error(), "would expose enhanced health at /_sys")
			assert.Contains(t, err.Error(), "debug.allowedips")
			assert.Contains(t, err.Error(), "debug.bearertoken")
		})
	}
}

// TestPrepareRuntimeAllowsDebugEndpointsWithAccessControl is the negative half: startup must
// still proceed once either access-control key is set, so the abort cannot be over-eager.
func TestPrepareRuntimeAllowsDebugEndpointsWithAccessControl(t *testing.T) {
	tests := []struct {
		name        string
		allowedIPs  []string
		bearerToken string
	}{
		{name: "allowlist_set", allowedIPs: []string{localhostIPV4}},
		{name: "token_set", bearerToken: "s3cret-token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newLifecycleCheckApp(t, debugCheckConfig(tt.allowedIPs, tt.bearerToken))

			require.NoError(t, app.prepareRuntime(context.Background()))
		})
	}
}

// TestPrepareRuntimeSucceedsWithNoMessagingConfigured is the regression guard for
// the population that has nothing to do with messaging at all. Consumer bootstrap
// is attempted unconditionally — the messaging manager is built whether or not a
// broker is configured, and the declaration set is non-nil even when empty — so
// `EnsureConsumers` fails here with a not-configured error on every messaging-free
// service. Grading that failure as fatal would stop all of them from booting.
// Built through the public constructor because the failure only appears once the
// real manager and declaration wiring are in place.
func TestPrepareRuntimeSucceedsWithNoMessagingConfigured(t *testing.T) {
	cfg := &config.Config{
		App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"},
		Server: config.ServerConfig{
			Port: 8080,
			// The validated timeout floor lives in one fixture; reuse it.
			Timeout: defaultTestConfig().Server.Timeout,
		},
		Multitenant: config.MultitenantConfig{Enabled: false},
		Log:         config.LogConfig{Level: "info"},
		// No Messaging and no Database block at all.
	}

	a, _, err := NewWithConfig(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if a.messagingManager != nil {
			a.messagingManager.StopCleanup()
		}
		if a.dbManager != nil {
			a.dbManager.StopCleanup()
		}
	})

	require.NotNil(t, a.messagingManager,
		"a messaging manager is built even with no broker configured — the premise of this guard")

	require.NoError(t, a.prepareRuntime(context.Background()))
}

func TestRunPostRegisterRoutesErrorAbortsStartup(t *testing.T) {
	srv := newMockServer()
	veto := errors.New("route table vetoed")
	calls := 0
	a := newConfiguredApp(t, minimalAppConfig(""), &Options{
		Server: srv,
		PostRegisterRoutes: func([]server.RouteDescriptor) error {
			calls++
			return veto
		},
	})

	err := a.Run()

	require.ErrorIs(t, err, veto)
	require.ErrorContains(t, err, "PostRegisterRoutes")
	assert.Equal(t, 1, calls)
	assert.Zero(t, srv.startCount(), "a vetoed route table must never open the listener")
}

func TestPrepareRuntimePostRegisterRoutesSeesEveryRouteWithItsModule(t *testing.T) {
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	cfg := minimalAppConfig("/api")
	cfg.Debug = debugCheckConfig([]string{localhostIPV4}, "").Debug
	var calls [][]server.RouteDescriptor
	a := newConfiguredApp(t, cfg, &Options{PostRegisterRoutes: func(routes []server.RouteDescriptor) error {
		calls = append(calls, routes)
		return nil
	}})
	require.NoError(t, a.RegisterModule(&routeTableModule{name: "orders"}))
	require.NoError(t, a.RegisterModule(&routeTableModule{name: "users"}))

	require.NoError(t, a.prepareRuntime(context.Background()))

	require.Len(t, calls, 1)
	require.Len(t, calls[0], 9)
	modules := map[string]string{}
	for _, d := range calls[0] {
		modules[d.HandlerID] = d.ModuleName
	}
	assert.Equal(t, map[string]string{
		"GET:/api/health": "", "HEAD:/api/health": "", "GET:/api/ready": "", "HEAD:/api/ready": "",
		"GET:/_sys/health-debug": "",
		"GET:/api/orders":        "orders", "POST:/api/orders": "billing",
		"GET:/api/users": "users", "POST:/api/users": "billing",
	}, modules)
}

// reservedMethodModule registers a 404 handler with echo's sentinel method under a
// middleware-bearing group.
type reservedMethodModule struct{}

func (reservedMethodModule) Name() string             { return "partner" }
func (reservedMethodModule) Init(_ *ModuleDeps) error { return nil }
func (reservedMethodModule) Shutdown() error          { return nil }
func (reservedMethodModule) RegisterRoutes(_ *server.HandlerRegistry, r server.RouteRegistrar) {
	g := r.Group("/partner/v2", func(_ server.HandlerContext, next func() error) error { return next() })
	g.Add("echo_route_not_found", "/*", func(c server.HandlerContext) error { return c.String(http.StatusTeapot, "") })
}

func TestPrepareRuntimeRefusesReservedEngineMethodBeforePostRegisterRoutes(t *testing.T) {
	calls := 0
	a := newConfiguredApp(t, minimalAppConfig(""), &Options{PostRegisterRoutes: func([]server.RouteDescriptor) error {
		calls++
		return nil
	}})
	require.NoError(t, a.RegisterModule(reservedMethodModule{}))

	err := a.prepareRuntime(context.Background())

	require.ErrorIs(t, err, server.ErrDuplicateRoute)
	assert.Contains(t, err.Error(), "echo_route_not_found /partner/v2/* — reserved engine method")
	assert.Zero(t, calls, "the hook never sees a refused route")
}

// globalMWCapturingServer implements ServerRunner (via embedded mockServer) plus the
// optional RegisterGlobalMiddleware capability, capturing what it receives.
type globalMWCapturingServer struct {
	*mockServer
	received []server.MiddlewareFunc
}

func (s *globalMWCapturingServer) RegisterGlobalMiddleware(mw ...server.MiddlewareFunc) {
	s.received = append(s.received, mw...)
}

// TestApplyGlobalMiddlewareRegistersOnSupportingServer verifies collected middleware is
// handed to a server that supports registration.
func TestApplyGlobalMiddlewareRegistersOnSupportingServer(t *testing.T) {
	log := logger.New("debug", true)
	registry := NewModuleRegistry(&ModuleDeps{Logger: log, Config: &config.Config{}})
	require.NoError(t, registry.Register(&globalMWModule{name: "auth", mws: []server.MiddlewareFunc{
		func(_ server.HandlerContext, next func() error) error { return next() },
	}}))

	srv := &globalMWCapturingServer{mockServer: &mockServer{}}
	app := &App{server: srv, registry: registry, logger: log}

	require.NoError(t, app.applyGlobalMiddleware())
	assert.Len(t, srv.received, 1, "supporting server must receive the collected middleware")
}

// TestApplyGlobalMiddlewareFailsClosedOnUnsupportingServer verifies startup aborts (rather
// than silently dropping a security gate) when the server cannot install global middleware.
func TestApplyGlobalMiddlewareFailsClosedOnUnsupportingServer(t *testing.T) {
	log := logger.New("debug", true)
	registry := NewModuleRegistry(&ModuleDeps{Logger: log, Config: &config.Config{}})
	require.NoError(t, registry.Register(&globalMWModule{name: "auth", mws: []server.MiddlewareFunc{
		func(_ server.HandlerContext, next func() error) error { return next() },
	}}))

	app := &App{server: &mockServer{}, registry: registry, logger: log}

	err := app.applyGlobalMiddleware()
	require.Error(t, err, "startup must fail closed when the server cannot install global middleware")
	assert.Contains(t, err.Error(), "global middleware")
}

// TestApplyGlobalMiddlewareNoopWhenNoModulesContribute verifies an unsupporting server is
// fine as long as no module actually contributes middleware.
func TestApplyGlobalMiddlewareNoopWhenNoModulesContribute(t *testing.T) {
	log := logger.New("debug", true)
	registry := NewModuleRegistry(&ModuleDeps{Logger: log, Config: &config.Config{}})
	require.NoError(t, registry.Register(&minimalModule{name: "minimal"}))

	app := &App{server: &mockServer{}, registry: registry, logger: log}
	require.NoError(t, app.applyGlobalMiddleware(), "no contributing modules → no error even on an unsupporting server")
}

// TestCheckRouteConflictsAggregatesAndSkips drives checkRouteConflicts directly against a
// real server.Server (white-box field access — the mock server used elsewhere in this file
// has no-op registrars and never implements RouteConflicts(), so positive cases can only be
// exercised against a real server), covering report, aggregate, and skip-path behaviors.
func TestCheckRouteConflictsAggregatesAndSkips(t *testing.T) {
	log := logger.New("error", false)
	noop := func(c server.HandlerContext) error { return c.String(http.StatusOK, "") }

	tests := []struct {
		name         string
		buildApp     func() *App
		wantErr      bool
		wantContains []string
	}{
		{
			name: "one_conflict",
			buildApp: func() *App {
				srv := server.New(&config.Config{}, log)
				mg := srv.ModuleGroup()
				mg.Add(http.MethodGet, "/dup", noop)
				mg.Add(http.MethodGet, "/dup", noop)
				return &App{server: srv}
			},
			wantErr:      true,
			wantContains: []string{"duplicate route registration (1 conflict(s))", "GET /dup"},
		},
		{
			name: "two_conflicts",
			buildApp: func() *App {
				srv := server.New(&config.Config{}, log)
				mg := srv.ModuleGroup()
				mg.Add(http.MethodGet, "/one", noop)
				mg.Add(http.MethodGet, "/one", noop)
				mg.Add(http.MethodPost, "/two", noop)
				mg.Add(http.MethodPost, "/two", noop)
				return &App{server: srv}
			},
			wantErr:      true,
			wantContains: []string{"(2 conflict(s))", "GET /one", "POST /two"},
		},
		{
			name: "no_conflicts",
			buildApp: func() *App {
				srv := server.New(&config.Config{}, log)
				mg := srv.ModuleGroup()
				mg.Add(http.MethodGet, "/one", noop)
				mg.Add(http.MethodPost, "/two", noop)
				return &App{server: srv}
			},
			wantErr: false,
		},
		{
			name: "fake_server_skipped",
			buildApp: func() *App {
				return &App{server: newMockServer()}
			},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.buildApp()
			err := a.checkRouteConflicts()
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.ErrorIs(t, err, server.ErrDuplicateRoute)
			for _, want := range tc.wantContains {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// TestReadyCheckDowngradesCallerCancellationLog pins that a probe failure caused by the
// caller abandoning its own request cannot mint ERROR lines: /ready is unauthenticated
// (inside the rate limiters only on the application listener; the probe listener has none,
// ADR-120), and wiki/cache.md tells operators to alert on that line. The discriminator is
// the caller's own request context, not the probe error: a context.Canceled raised while
// the caller is still waiting is an internal fault and must stay ERROR.
func TestReadyCheckDowngradesCallerCancellationLog(t *testing.T) {
	tests := []struct {
		name         string
		probeErr     error
		cancelCaller bool
		wantLevel    string
	}{
		// The caller aborted its own GET, so its context is done before the probe reports.
		{name: "caller_cancellation_is_warn", probeErr: context.Canceled, cancelCaller: true, wantLevel: "warn"},
		// Same wrapped error, but the caller is still waiting: nobody walked away, so the
		// cancellation came from inside the service and is a real incident.
		{name: "internal_cancellation_stays_error", probeErr: fmt.Errorf("dial: %w", context.Canceled), wantLevel: "error"},
		{name: "real_outage_stays_error", probeErr: errors.New(errorRedisDown), wantLevel: "error"},
		// A probe timeout is the service's own budget expiring, not the caller walking away.
		{name: "probe_timeout_stays_error", probeErr: fmt.Errorf("ping: %w", context.DeadlineExceeded), wantLevel: "error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Only a critical failure reaches the 503 and the log line under test (ADR-094).
			cfg := &config.Config{App: config.AppConfig{Name: testApp}, Cache: config.CacheConfig{Critical: true}}
			rec := &recLogger{}
			app := &App{cfg: cfg, logger: rec, cacheManager: createTestCacheManagerWithGetError(t, tc.probeErr)}
			app.installSlots(fixturePlan(app.cfg))
			sealAndJudge(app)

			reqCtx := context.Background()
			if tc.cancelCaller {
				canceled, cancel := context.WithCancel(reqCtx)
				cancel()
				reqCtx = canceled
			}
			req := httptest.NewRequestWithContext(reqCtx, http.MethodGet, readyEndpoint, http.NoBody)
			w := httptest.NewRecorder()
			require.NoError(t, app.readyCheck(server.NewHandlerContextForTest(w, req, cfg)))

			assert.Equal(t, http.StatusServiceUnavailable, w.Code, "the log level must not change the response")
			event, ok := loggedEvent(rec, "Readiness check failed")
			require.True(t, ok)
			assert.Equal(t, tc.wantLevel, event.level)
			assert.Contains(t, event.err, tc.probeErr.Error(), "the full error must reach the log at either level")
		})
	}
}

// TestReadyCheckWithholdsDatabaseIdentityFromBody is the end-to-end assertion for #879:
// /ready is unauthenticated and carries no CIDR gate, so a database outage must not turn
// its 503 body into a connection-identity oracle. The detail keeps living in the app log
// and, through HealthStatus.Err, in the IP-allowlisted /_sys/health-debug.
func TestReadyCheckWithholdsDatabaseIdentityFromBody(t *testing.T) {
	t.Run("driver_identity_never_reaches_the_body", func(t *testing.T) {
		cfg := &config.Config{App: config.AppConfig{Name: testApp}}
		rec := &recLogger{}
		app := &App{cfg: cfg, logger: rec}
		installSealedSlots(app, probeDescription{
			name:     componentDatabase,
			critical: true,
			live:     func(context.Context) error { return errors.New(pgconnIdentityError) },
		})

		body, code := runReadyCheck(t, app, cfg)

		assert.Equal(t, http.StatusServiceUnavailable, code)
		assert.Equal(t, notReadyBodyMap, body)

		// The premise this test rests on: the raw error really does carry the identity,
		// so the assertion above is withholding something rather than passing vacuously —
		// and the log is where it still has to land.
		event, ok := loggedEvent(rec, "Readiness check failed")
		require.True(t, ok)
		assert.Equal(t, componentDatabase, event.str["component"])
		assert.Contains(t, event.err, "user=app database=payments")
		assert.Contains(t, event.err, "10.0.0.5:5432")
	})

	t.Run("real_constructor_identity_never_reaches_the_body_either", func(t *testing.T) {
		// Same path, but the description comes from the database slot's own describe()
		// rather than a hand-built one, so it covers that wiring reaching readyCheck.
		cfg := &config.Config{App: config.AppConfig{Name: testApp}}
		cfg.Database.Type = "mysql" // resolves as intended, then fails to connect
		cfg.Database.Host = "control-plane.internal"
		rec := &recLogger{}
		app := &App{cfg: cfg, logger: rec, dbManager: newRealConnectorDBManager(cfg)}
		app.installSlots(fixturePlan(app.cfg))
		sealAndJudge(app)

		body, code := runReadyCheck(t, app, cfg)

		assert.Equal(t, http.StatusServiceUnavailable, code)
		assert.Equal(t, notReadyBodyMap, body)
		event, ok := loggedEvent(rec, "Readiness check failed")
		require.True(t, ok)
		assert.Equal(t, componentDatabase, event.str["component"])
		assert.NotEmpty(t, event.err, "the driver error must reach the log, since it no longer reaches the body")
	})
}

// TestReadyCheckWithholdsAForeignProbesIdentityToo is the same withholding one step out from
// the framework's own kinds. SECURITY: the probe is deliberately not one of GoBricks' —
// it stands in for the kind someone adds next, and it declares nothing about disclosure at
// all. Its raw error still cannot reach the unauthenticated body, because no probe's output
// reaches that body any more (ADR-120).
func TestReadyCheckWithholdsAForeignProbesIdentityToo(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: testApp}}
	rec := &recLogger{}
	app := &App{cfg: cfg, logger: rec}
	installSealedSlots(app, probeDescription{
		name:     "vault",
		critical: true,
		live:     func(context.Context) error { return errors.New(pgconnIdentityError) },
	})

	body, code := runReadyCheck(t, app, cfg)

	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, notReadyBodyMap, body)

	// The premise the assertion above rests on: the raw error really does carry the
	// identity, so it is withholding something rather than passing vacuously.
	event, ok := loggedEvent(rec, "Readiness check failed")
	require.True(t, ok)
	assert.Equal(t, "vault", event.str["component"])
	assert.Contains(t, event.err, "user=app database=payments")
	assert.Contains(t, event.err, "10.0.0.5:5432")
}

// runReadyCheck drives readyCheck over httptest and decodes the JSON body.
func runReadyCheck(t *testing.T, app *App, cfg *config.Config) (body map[string]any, code int) {
	t.Helper()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, readyEndpoint, http.NoBody)
	w := httptest.NewRecorder()
	require.NoError(t, app.readyCheck(server.NewHandlerContextForTest(w, req, cfg)))
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body, w.Code
}

// TestReadyCheckOmitsStreamsWhenNoneDeclared pins that a streams-free deployment judges no
// streams kind: the streams slot seals no description while its manager does not exist. The
// slots are the real ones, so the classic kinds are judged and the assertion below is not
// passing on an empty report.
func TestReadyCheckOmitsStreamsWhenNoneDeclared(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	app := &App{cfg: cfg, logger: logger.New("error", false)}
	app.installSlots(fixturePlan(app.cfg))
	sealAndJudge(app)

	body, code := runReadyCheck(t, app, cfg)

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, readyBodyMap, body)

	components := judgedComponents(t, app)
	assert.Equal(t, disabledStatus, components[componentDatabase].Status)
	assert.NotContains(t, components, componentStreams)
}

// TestReadyCheckWithoutConfigAnswersReady pins the nil-config guard: an App assembled
// without a config (as some fixtures are) still answers 200 instead of dereferencing nil.
// The App's identity used to ride along on the body and no longer does (ADR-120), so this is
// the guard that is left — readinessFlightContext still reads cfg on the way through.
func TestReadyCheckWithoutConfigAnswersReady(t *testing.T) {
	app := &App{logger: logger.New("error", false)}
	app.installSlots(resourcePlan{})
	sealAndJudge(app)

	body, code := runReadyCheck(t, app, &config.Config{})

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, readyBodyMap, body)
}

// TestReadyReportsStreamsOnceItsManagerExists is the other half: once the streams slot has
// sealed a description, the kind is judged — and its offsets reach the access-controlled
// debug view alone.
func TestReadyReportsStreamsOnceItsManagerExists(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	app := &App{cfg: cfg, logger: logger.New("error", false)}
	installSealedSlots(app, probeDescription{
		name: componentStreams,
		live: func(context.Context) error { return nil },
		stats: func() map[string]any {
			return map[string]any{
				"consumers":      2,
				"stored_offsets": map[string]any{"orders/consumer-a": int64(42)},
			}
		},
	})

	body, code := runReadyCheck(t, app, cfg)

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, readyBodyMap, body, "a declared stream reaches no unauthenticated body")

	streams := judgedComponents(t, app)[componentStreams]
	assert.Equal(t, healthyStatus, streams.Status)
	assert.Contains(t, streams.Details, "stored_offsets",
		"the access-controlled view keeps the offsets /ready never published")
}

// recordingCloser records that its Close ran, so a test can prove the closer phase still
// executes after an observability teardown failure.
type recordingCloser struct {
	closed bool
}

func (c *recordingCloser) Close() error {
	c.closed = true
	return nil
}

// TestShutdownObservabilityFailureIsBestEffort pins the posture shutdownObservability
// documents: the phase reports its failure and shutdown carries on (#1225).
func TestShutdownObservabilityFailureIsBestEffort(t *testing.T) {
	tests := []struct {
		name        string
		shutdownErr error
	}{
		{
			name:        "plain_error_is_warned_not_returned",
			shutdownErr: errors.New("collector unreachable"),
		},
		{
			name:        "deadline_exceeded_is_warned_not_returned",
			shutdownErr: fmt.Errorf("observability shutdown: %w", context.DeadlineExceeded),
		},
		{
			name:        "success_logs_no_warning",
			shutdownErr: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recLogger{}
			closer := &recordingCloser{}
			cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
			obs := &testObservabilityProvider{shutdownErr: tc.shutdownErr}
			a := &App{
				cfg:           cfg,
				logger:        rec,
				registry:      NewModuleRegistry(&ModuleDeps{Logger: rec, Config: cfg}),
				observability: obs,
				closers:       []namedCloser{{name: "recording-resource", closer: closer}},
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			defer cancel()
			wantDeadline, _ := ctx.Deadline()

			err := a.Shutdown(ctx)

			assert.NoError(t, err, "observability teardown must never fail the shutdown") //nolint:testifylint // branch-dependent log assertions follow
			assert.True(t, closer.closed, "closers must still run after an observability failure")
			assert.Equal(t, 1, obs.shutdownCalls, "the phase makes exactly one provider Shutdown call")
			gotDeadline, ok := obs.shutdownCtx.Deadline()
			assert.True(t, ok && gotDeadline.Equal(wantDeadline), "the provider gets the shutdown context's deadline")
			assert.Zero(t, obs.flushCalls, "Shutdown exports pending telemetry; the phase does not flush first")

			if tc.shutdownErr == nil {
				assert.Zero(t, loggedCount(rec, observabilityShutdownWarnMsg),
					"a successful observability shutdown must not warn")
				assert.True(t, loggedMsgContains(rec, "Observability shutdown completed"))
				return
			}
			require.Equal(t, 1, loggedCount(rec, observabilityShutdownWarnMsg),
				"exactly one line must carry the failure")
			event, ok := loggedEvent(rec, observabilityShutdownWarnMsg)
			require.True(t, ok)
			assert.Equal(t, "warn", event.level)
			assert.Equal(t, tc.shutdownErr.Error(), event.err)
			assert.Contains(t, event.dur, "duration", "the line carries the phase duration")
		})
	}
}

// TestShutdownObservabilityFailureDoesNotMaskCloserFailure pins that a real application
// failure alongside a telemetry sink failure is still returned, and that the returned error
// names only the application failure.
func TestShutdownObservabilityFailureDoesNotMaskCloserFailure(t *testing.T) {
	rec := &recLogger{}
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	a := &App{
		cfg:           cfg,
		logger:        rec,
		registry:      NewModuleRegistry(&ModuleDeps{Logger: rec, Config: cfg}),
		observability: &testObservabilityProvider{shutdownErr: errors.New("collector unreachable")},
		closers:       []namedCloser{{name: failingResource, closer: &failingCloser{}}},
	}

	err := a.Shutdown(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), failingResource)
	assert.Contains(t, err.Error(), errorCloseFailed)
	assert.NotContains(t, err.Error(), "collector unreachable")
	assert.NotContains(t, err.Error(), "observability")
}

// dualRoleStore is a KeyStore that also reports dual-role entries, standing in for
// the keystore module's store (which this package cannot import).
type dualRoleStore struct {
	KeyStore
	dual map[string][]string
}

func (s dualRoleStore) DualRoleEntries() map[string][]string { return s.dual }

// TestWarnDualRoleKeysLogsOncePerEntry pins the startup hygiene WARN: one line per
// entry resolved by both HTTP jose and sealing, naming the entry and the roles and
// nothing else; a store without the door, or with no overlap, logs nothing.
func TestWarnDualRoleKeysLogsOncePerEntry(t *testing.T) {
	cases := []struct {
		name  string
		store KeyStore
		lines int
	}{
		{"plain_store_without_the_door", nil, 0},
		{"no_overlap", dualRoleStore{dual: map[string][]string{}}, 0},
		{"one_entry", dualRoleStore{dual: map[string][]string{"shared": {"jose-route", "seal"}}}, 1},
		{"two_entries", dualRoleStore{dual: map[string][]string{"b-key": {"jose-route", "seal"}, "a-key": {"jose-route", "seal"}}}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				warnDualRoleKeys(logger.New("warn", false), tc.store)
			})
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if tc.lines == 0 {
				assert.Empty(t, strings.TrimSpace(out))
				return
			}
			require.Len(t, lines, tc.lines)
			for _, line := range lines {
				assert.Contains(t, line, `"level":"warn"`)
				assert.Contains(t, line, `"roles":"jose-route,seal"`)
				assert.Contains(t, line, "keystore entry resolved by both HTTP jose and sealing")
			}
			if tc.lines == 2 {
				assert.Contains(t, lines[0], `"entry":"a-key"`, "entries are reported in sorted order")
				assert.Contains(t, lines[1], `"entry":"b-key"`)
			}
		})
	}
}

// captureStdout returns everything written to os.Stdout while fn ran; the framework
// logger binds stdout at construction, so the logger is built inside fn.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { os.Stdout = original }()
	defer r.Close()
	os.Stdout = w
	fn()
	require.NoError(t, w.Close())
	var buf bytes.Buffer
	_, err = io.Copy(&buf, r)
	require.NoError(t, err)
	return buf.String()
}

// startGatedSlot describes its kind only once its own start has run — the shape the streams
// slot really has, whose manager does not exist until start builds it. A seal performed
// above start would store nothing at all for such a kind.
type startGatedSlot struct {
	sealedReadiness
	started bool
}

func (s *startGatedSlot) describe() (probeDescription, bool) {
	if !s.started {
		return probeDescription{}, false
	}
	return probeDescription{live: func(context.Context) error { return nil }}, true
}

func (s *startGatedSlot) preInit(context.Context) error { return nil }
func (s *startGatedSlot) preInitFatal() bool            { return false }

func (s *startGatedSlot) start(context.Context) (advisory, fatal error) {
	s.started = true
	return nil, nil
}

func (s *startGatedSlot) stop(context.Context)        {}
func (s *startGatedSlot) closer() (namedCloser, bool) { return namedCloser{}, false }

var _ resourceSlot = (*startGatedSlot)(nil)

// TestStartSlotsSealsBelowEachKindsStart pins the ORDER of the two lines inside the
// startSlots walk, which nothing else asserts: the seal must run after the kind's own
// start, never before it. A kind that can only describe itself once started — the streams
// slot, whose manager start builds — would otherwise seal nothing and vanish from /ready
// forever, and every other kind's description would still look correct.
func TestStartSlotsSealsBelowEachKindsStart(t *testing.T) {
	slot := &startGatedSlot{sealedReadiness: sealedReadiness{kind: componentStreams}}
	a := &App{logger: logger.New("error", false), slots: []resourceSlot{slot}}

	require.NoError(t, a.startSlots(context.Background()))

	sealed := slot.readiness()
	require.NotNil(t, sealed, "the seal must run below the kind's start, or a kind described only once started seals nothing")
	assert.Equal(t, componentStreams, sealed.name, "the seal stamps the slot's own kind onto what it sealed")
}

// TestPrepareRuntimeRequiresTheReadinessJudge pins the second half of the walk's
// precondition, beside TestPrepareRuntimeRequiresInstalledSlots: the readiness judge was
// installed. startSlots ends by marking the judge started, so a builder chain that ran
// CreateApp but skipped CreateHealthProbes would leave a judge over an EMPTY slot list
// marked started — /ready would answer 200 with nothing gated on at all, and the service
// would boot green with no database and no consumers behind it.
func TestPrepareRuntimeRequiresTheReadinessJudge(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}}
	a := newLifecycleCheckApp(t, cfg)
	a.judge = readinessJudge{} // CreateHealthProbes deliberately skipped

	err := a.prepareRuntime(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CreateHealthProbes")
}
