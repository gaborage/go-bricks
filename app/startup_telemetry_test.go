package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/observability"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	testmocks "github.com/gaborage/go-bricks/testing/mocks"
)

// startupTelemetryYAML enables observability, so initializeObservability reaches the newProvider
// seam instead of returning the no-op provider for an absent section.
const startupTelemetryYAML = `
app:
  name: telemetry-test
  version: 1.0.0
  env: development
server:
  host: localhost
  port: 8080
database:
  type: postgresql
  host: localhost
  port: 5432
  database: testdb
  username: testuser
  password: testpass
messaging:
  broker:
    url: amqp://guest:guest@localhost:5672/
log:
  level: info
observability:
  enabled: true
  service:
    name: telemetry-test
`

// stubConnectorOptions stubs every connector so no test here dials anything.
func stubConnectorOptions() *Options {
	return &Options{
		DatabaseConnector: func(*config.DatabaseConfig, logger.Logger) (database.Interface, error) {
			db := &testmocks.MockDatabase{}
			db.On("Close").Return(nil).Maybe() // the tests that build an App shut it down
			return db, nil
		},
		MessagingClientFactory: func(string, logger.Logger) messaging.AMQPClient {
			client := testmocks.NewMockAMQPClient()
			client.On("Close").Return(nil).Maybe()
			return client
		},
	}
}

// bootstrappedBuilder runs the chain up to CreateBootstrap and installs provider behind the
// newProvider seam, so ResolveDependencies starts telemetry with it.
func bootstrappedBuilder(t *testing.T, cfg *config.Config, opts *Options, provider observability.Provider) *Builder {
	t.Helper()
	builder := NewAppBuilder().WithConfig(cfg, opts).CreateLogger().CreateBootstrap()
	require.NoError(t, builder.err)
	builder.bootstrap.newProvider = func(context.Context, *observability.Config) (observability.Provider, error) {
		return provider, nil
	}
	return builder
}

// TestStartTelemetryReturnsEnhancedLogger pins startTelemetry's contract: the seam's provider
// comes back verbatim with the enhanced copy of the raw logger, not the raw logger itself.
func TestStartTelemetryReturnsEnhancedLogger(t *testing.T) {
	cfg := loadConfigFromYAML(t, startupTelemetryYAML)
	provider, _ := newRecordingProvider(t)
	b := newAppBootstrap(cfg, &Options{})
	b.newProvider = func(context.Context, *observability.Config) (observability.Provider, error) {
		return provider, nil
	}
	raw := logger.New("info", false)

	tel, err := b.startTelemetry(context.Background(), raw)

	require.NoError(t, err)
	assert.Same(t, provider, tel.provider)
	// enhanceLoggerWithOTel's export behavior is pinned by
	// TestEnhanceLoggerWithOTelReturnsAnExportingCopy; here only that its copy comes back.
	assert.NotSame(t, raw, tel.log)
}

// TestStartTelemetryFailsOnInvalidObservabilityConfig pins that a rejected observability
// section fails startTelemetry with no provider, so the Builder has nothing to shut down.
func TestStartTelemetryFailsOnInvalidObservabilityConfig(t *testing.T) {
	cfg := loadConfigFromYAML(t, observabilityYAML(true, "  shutdown:\n    timeout: -1s\n"))
	b := newAppBootstrap(cfg, &Options{})

	tel, err := b.startTelemetry(context.Background(), logger.New("info", false))

	require.ErrorIs(t, err, observability.ErrInvalidShutdownTimeout)
	assert.Nil(t, tel.provider)
	assert.Nil(t, tel.log)
}

// TestResolveDependenciesHandsManagersTheExportingLogger is the ADR-194 regression: the
// resource managers are built after telemetry starts, so their own lines, and the logger they
// hand a consumer's connector, reach OTLP. On the old wiring the managers kept the stdout-only
// logger and neither line was exported.
func TestResolveDependenciesHandsManagersTheExportingLogger(t *testing.T) {
	cfg := loadConfigFromYAML(t, startupTelemetryYAML)
	provider, exporter := newRecordingProvider(t)
	opts := stubConnectorOptions()
	var factoryLog logger.Logger
	opts.MessagingClientFactory = func(_ string, log logger.Logger) messaging.AMQPClient {
		factoryLog = log
		client := testmocks.NewMockAMQPClient()
		client.On("Close").Return(nil).Maybe()
		return client
	}

	builder := bootstrappedBuilder(t, cfg, opts, provider).ResolveDependencies()
	require.NoError(t, builder.err)
	t.Cleanup(builder.closeStartupResources)

	// The messaging manager creates its client, and logs it, on first use.
	_, release, err := builder.bundle.messagingManager.Publisher(context.Background(), "")
	require.NoError(t, err)
	defer release()

	assert.True(t, exporter.exported("Created AMQP client for key"), "the messaging manager's own line must reach OTLP")
	require.NotNil(t, factoryLog, "the client factory must have been called")
	factoryLog.Info().Msg("line from the client factory's logger")
	assert.True(t, exporter.exported("line from the client factory's logger"),
		"the logger a manager hands a consumer's factory must export")
	assert.Same(t, builder.bundle.deps.Logger, builder.logger, "ModuleDeps and the Builder must share the enhanced logger")
}

// TestCreateAppHandsTheServerTheExportingLogger pins that the HTTP server is built with the
// enhanced logger. The server logs at construction only for an invalid server.trustedproxies
// entry, which config.Validate refuses, so the entry is set after validation.
func TestCreateAppHandsTheServerTheExportingLogger(t *testing.T) {
	cfg := loadConfigFromYAML(t, startupTelemetryYAML)
	provider, exporter := newRecordingProvider(t)

	builder := bootstrappedBuilder(t, cfg, stubConnectorOptions(), provider).ResolveDependencies()
	require.NoError(t, builder.err)
	t.Cleanup(builder.closeStartupResources)
	cfg.Server.TrustedProxies = []string{"not-a-cidr"}

	builder.CreateApp()

	require.NoError(t, builder.err)
	assert.True(t, exporter.exported("Ignoring invalid server.trustedproxies entry; its proxy will be treated as an untrusted client"),
		"the server's construction-time ERROR must reach OTLP")
}

// TestStartupFailureReleasesTheProvider pins what each startup abort after telemetry started does
// with the provider. A dependency failure, before the provider is published, shuts it down
// exactly once inside ResolveDependencies (a hand-driven chain may never call Build), and Build
// then returns the raw logger: the enhanced one exports through the provider just shut down. A
// later abort finds it published and leaves it running, with the enhanced logger, because the
// globals and the meters bound through them still reference it.
func TestStartupFailureReleasesTheProvider(t *testing.T) {
	lookupFailure := errors.New("secrets backend unreachable")
	tests := []struct {
		name string
		// configure adjusts cfg and opts before WithConfig validates them.
		configure func(cfg *config.Config, opts *Options)
		// afterResolve drives the chain on after a successful ResolveDependencies; nil means
		// ResolveDependencies itself must fail.
		afterResolve func(b *Builder)
		wantErr      string
	}{
		{
			name: "plan_resources_error",
			configure: func(_ *config.Config, opts *Options) {
				opts.ResourceSource = &answeringStore{answers: map[string]error{componentDatabase: lookupFailure}}
			},
			wantErr: "resource plan: database lookup",
		},
		{
			name:      "cache_manager_error",
			configure: func(cfg *config.Config, _ *Options) { cfg.Cache.Manager.MaxSize = -1 },
			wantErr:   "maxsize cannot be negative",
		},
		{
			name: "untyped_database",
			configure: func(_ *config.Config, opts *Options) {
				opts.DatabaseConnector = nil
			},
			afterResolve: func(b *Builder) {
				// Validate refuses an untyped connection string, so it is set after validation.
				b.cfg.Database = config.DatabaseConfig{ConnectionString: unrecognizedSchemeDSN}
				b.CreateApp().InitializeRegistry().ConfigureRuntimeHelpers()
			},
			wantErr: "connectionstring has no resolved database type",
		},
		{
			name: "fatal_pre_initialization",
			configure: func(_ *config.Config, opts *Options) {
				opts.DatabaseConnector = func(*config.DatabaseConfig, logger.Logger) (database.Interface, error) {
					return nil, errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
				}
			},
			afterResolve: func(b *Builder) { b.CreateApp().InitializeRegistry().ConfigureRuntimeHelpers() },
			wantErr:      "connection failed during startup",
		},
		{
			name:         "incomplete_build",
			afterResolve: func(*Builder) {},
			wantErr:      "app building incomplete",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := loadConfigFromYAML(t, startupTelemetryYAML)
			opts := stubConnectorOptions()
			if tt.configure != nil {
				tt.configure(cfg, opts)
			}
			provider, _ := newRecordingProvider(t)

			builder := bootstrappedBuilder(t, cfg, opts, provider)
			raw := builder.logger
			builder.ResolveDependencies()
			if tt.afterResolve == nil {
				require.Error(t, builder.err)
				assert.Equal(t, 1, provider.shutdownCalls, "a failed ResolveDependencies must shut the provider down itself")
				assert.Same(t, raw, builder.logger, "the Builder must fall back to the raw logger")
			} else {
				require.NoError(t, builder.err)
				require.NotSame(t, raw, builder.logger, "telemetry must have enhanced the logger, or this pins nothing")
				tt.afterResolve(builder)
			}
			wantLog, wantShutdowns := raw, 1
			if tt.afterResolve != nil {
				wantLog, wantShutdowns = builder.logger, 0
			}

			app, log, err := builder.Build()

			require.ErrorContains(t, err, tt.wantErr)
			assert.Nil(t, app)
			assert.Equal(t, wantShutdowns, provider.shutdownCalls, "only an unpublished provider is shut down, and once")
			assert.Same(t, wantLog, log)

			// The failure sticks: driving the chain on cannot assemble an App over the
			// resources just released.
			again, _, againErr := builder.CreateApp().Build()
			require.ErrorContains(t, againErr, tt.wantErr)
			assert.Nil(t, again)
		})
	}
}

// TestShutdownStartupProviderWarnsOnFailure pins that a provider whose Shutdown fails is
// reported on the raw logger and does not fail the abort it is part of.
func TestShutdownStartupProviderWarnsOnFailure(t *testing.T) {
	raw := &recLogger{}
	provider := &testObservabilityProvider{shutdownErr: errors.New("collector unreachable")}
	builder := &Builder{logger: logger.New("info", false), rawLogger: raw, provider: provider}

	builder.closeStartupResources()
	builder.closeStartupResources()

	assert.Equal(t, 1, provider.shutdownCalls, "a second close must not shut the provider down again")
	assert.Same(t, raw, builder.logger)
	assert.Equal(t, 1, loggedCount(raw, observabilityShutdownWarnMsg))
}

// installHostGlobals stands in for an embedding host that published its own tracer and meter
// provider before building the App. Not parallel: the globals are process-wide.
func installHostGlobals(t *testing.T) (*obtest.TestTraceProvider, *obtest.TestMeterProvider) {
	t.Helper()
	return obtest.InstallTestTraceProvider(t), obtest.InstallTestMeterProvider(t)
}

// TestStartupPublishesTheGlobalsOnceTheManagersExist pins, with the real provider constructor,
// that the App's provider becomes the process-wide tracer and meter provider only once
// ResolveDependencies has built the managers: an abort before that leaves the host's globals in
// place instead of pointing them at the provider it just shut down.
func TestStartupPublishesTheGlobalsOnceTheManagersExist(t *testing.T) {
	t.Run("abort_keeps_host_globals", func(t *testing.T) {
		hostTP, hostMP := installHostGlobals(t)
		cfg := loadConfigFromYAML(t, startupTelemetryYAML)
		cfg.Cache.Manager.MaxSize = -1

		app, _, err := NewWithConfig(cfg, stubConnectorOptions())

		require.ErrorContains(t, err, "maxsize cannot be negative")
		assert.Nil(t, app)
		assert.Same(t, hostTP, otel.GetTracerProvider(), "an abort must not replace the host's tracer provider")
		assert.Same(t, hostMP, otel.GetMeterProvider(), "an abort must not replace the host's meter provider")
	})

	t.Run("published_before_the_server_is_built", func(t *testing.T) {
		installHostGlobals(t)
		builder := NewAppBuilder().WithConfig(loadConfigFromYAML(t, startupTelemetryYAML), stubConnectorOptions()).
			CreateLogger().CreateBootstrap().ResolveDependencies()
		require.NoError(t, builder.err)
		provider := builder.provider
		t.Cleanup(func() {
			builder.closeStartupResources() // closes the managers; a published provider stays running
			_ = provider.Shutdown(context.Background())
		})

		// CreateApp builds the server next, and its HTTP instrumentation captures the globals.
		assert.Same(t, provider.TracerProvider(), otel.GetTracerProvider())
		assert.Same(t, provider.MeterProvider(), otel.GetMeterProvider())
	})

	t.Run("commit_publishes_app_provider", func(t *testing.T) {
		installHostGlobals(t)
		cfg := loadConfigFromYAML(t, startupTelemetryYAML)

		app, _, err := NewWithConfig(cfg, stubConnectorOptions())

		require.NoError(t, err)
		t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
		assert.Same(t, app.observability.TracerProvider(), otel.GetTracerProvider())
		assert.Same(t, app.observability.MeterProvider(), otel.GetMeterProvider())
	})
}

// TestResolveDependenciesRefusesASecondCall pins that a second ResolveDependencies starts
// nothing and closes nothing: before Build the first call's resources are left to Build's error
// path, and after Build every step is refused without touching the App's.
func TestResolveDependenciesRefusesASecondCall(t *testing.T) {
	t.Run("before_build", func(t *testing.T) {
		provider, _ := newRecordingProvider(t)
		builder := bootstrappedBuilder(t, loadConfigFromYAML(t, startupTelemetryYAML), stubConnectorOptions(), provider)
		builder.ResolveDependencies()
		require.NoError(t, builder.err)

		builder.ResolveDependencies()

		require.ErrorContains(t, builder.err, "dependencies already resolved")
		assert.Zero(t, provider.shutdownCalls, "the refusal itself must not release anything")
		_, _, err := builder.Build()
		require.ErrorContains(t, err, "dependencies already resolved")
		assert.Zero(t, provider.shutdownCalls, "the first call published its provider, so Build leaves it running")
	})

	t.Run("after_build", func(t *testing.T) {
		provider, _ := newRecordingProvider(t)
		builder := bootstrappedBuilder(t, loadConfigFromYAML(t, startupTelemetryYAML), stubConnectorOptions(), provider)
		app, _, err := builder.ResolveDependencies().CreateApp().InitializeRegistry().ConfigureRuntimeHelpers().
			CreateHealthProbes().RegisterClosers().RegisterReadyHandler().Build()
		require.NoError(t, err)

		builder.ResolveDependencies().CreateApp().InitializeRegistry()
		assert.Zero(t, provider.shutdownCalls, "the App's provider is not the builder's to shut down")
		t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
		_, _, err = builder.Build()

		require.ErrorIs(t, err, errBuilderSpent)
	})
}

// TestResolveDependenciesReleasesTheProviderOnAPanic pins that a panic inside dependencies (here a
// consumer's ResourceSource) still shuts down the provider ResolveDependencies started, which no
// global references yet, and propagates unchanged.
func TestResolveDependenciesReleasesTheProviderOnAPanic(t *testing.T) {
	opts := stubConnectorOptions()
	opts.ResourceSource = &answeringStore{panics: true}
	provider, _ := newRecordingProvider(t)
	builder := bootstrappedBuilder(t, loadConfigFromYAML(t, startupTelemetryYAML), opts, provider)

	assert.PanicsWithValue(t, "secrets client is nil", func() { builder.ResolveDependencies() })
	assert.Equal(t, 1, provider.shutdownCalls)
	require.EqualError(t, builder.Error(), "dependency resolution panicked")

	builder.ResolveDependencies()
	assert.Equal(t, 1, provider.shutdownCalls, "a recovered panic must not start telemetry again")
}

// TestBuilderErrorIsNilAfterASuccessfulBuild pins that the spent marker Build leaves behind is
// not reported as a failure.
func TestBuilderErrorIsNilAfterASuccessfulBuild(t *testing.T) {
	provider, _ := newRecordingProvider(t)
	builder := bootstrappedBuilder(t, loadConfigFromYAML(t, startupTelemetryYAML), stubConnectorOptions(), provider)
	app, _, err := builder.ResolveDependencies().CreateApp().InitializeRegistry().ConfigureRuntimeHelpers().
		CreateHealthProbes().RegisterClosers().RegisterReadyHandler().Build()
	require.NoError(t, err)
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	assert.NoError(t, builder.Error())
}

// TestStartTelemetryShutsTheProviderDownWhenEnhancementPanics pins that the pretty-mode fail-fast,
// which panics inside the logger enhancement, does not strand the provider startTelemetry just
// started: no caller holds it yet.
func TestStartTelemetryShutsTheProviderDownWhenEnhancementPanics(t *testing.T) {
	provider, _ := newRecordingProvider(t)
	b := newAppBootstrap(loadConfigFromYAML(t, startupTelemetryYAML), &Options{})
	b.newProvider = func(context.Context, *observability.Config) (observability.Provider, error) {
		return provider, nil
	}

	assert.Panics(t, func() { _, _ = b.startTelemetry(context.Background(), logger.New("info", true)) })
	assert.Equal(t, 1, provider.shutdownCalls)
}

// TestResolveDependenciesSpendsTheBuilderWhenTelemetryPanics pins that a panic inside
// startTelemetry (the pretty-mode fail-fast) also leaves the sticky error, so a recovering caller
// cannot resolve again.
func TestResolveDependenciesSpendsTheBuilderWhenTelemetryPanics(t *testing.T) {
	provider, _ := newRecordingProvider(t)
	builder := bootstrappedBuilder(t, loadConfigFromYAML(t, startupTelemetryYAML), stubConnectorOptions(), provider)
	builder.logger = logger.New("info", true)

	assert.Panics(t, func() { builder.ResolveDependencies() })
	require.EqualError(t, builder.Error(), "dependency resolution panicked")
	assert.Equal(t, 1, provider.shutdownCalls, "startTelemetry releases its own provider")

	builder.ResolveDependencies()
	assert.Equal(t, 1, provider.shutdownCalls, "a recovered panic must not start telemetry again")
}
