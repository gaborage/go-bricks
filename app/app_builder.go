package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	"github.com/gaborage/go-bricks/observability"
	"github.com/gaborage/go-bricks/server"
)

// Builder orchestrates the step-by-step construction of an App instance
// using a fluent interface pattern. Each step is responsible for a single
// aspect of initialization, making the process clear and testable.
type Builder struct {
	// Configuration
	cfg  *config.Config
	opts *Options

	// Core components
	logger    logger.Logger
	bootstrap *appBootstrap
	bundle    *dependencyBundle
	app       *App

	// rawLogger is the stdout-only logger CreateLogger built. Build returns it after a failure
	// that shut the provider down, because in OTLP-only mode the enhanced logger would then
	// print nowhere.
	rawLogger logger.Logger
	// provider is the observability provider ResolveDependencies started. The Builder holds
	// it until Build returns an App or closeStartupResources releases it (ADR-194); nil
	// before it starts and after either.
	provider observability.Provider

	// State tracking
	err error
}

// NewAppBuilder creates a new app builder instance.
func NewAppBuilder() *Builder {
	return &Builder{}
}

// WithConfig sets the configuration and options for the app.
func (b *Builder) WithConfig(cfg *config.Config, opts *Options) *Builder {
	if b.err != nil {
		return b
	}
	if cfg == nil {
		b.err = errors.New("configuration required")
		return b
	}
	// Every construction path validates — config.Load output included (Validate
	// is idempotent, so its second run is a no-op). This is what lets the
	// managers drop their mirrored defaults: no config reaches them unstamped.
	if err := config.Validate(cfg); err != nil {
		b.err = fmt.Errorf("invalid configuration: %w", err)
		return b
	}
	if err := checkSourceAgreement(cfg, opts); err != nil {
		b.err = fmt.Errorf("invalid configuration: %w", err)
		return b
	}
	if err := checkPathTenantExistence(cfg, opts); err != nil {
		b.err = fmt.Errorf("invalid configuration: %w", err)
		return b
	}

	b.cfg = cfg
	b.opts = opts
	return b
}

// checkSourceAgreement refuses a build whose source.type disagrees with the store that
// serves the resource keys (ADR-125). The ledger modules can read only source.type, while
// app reads Options.ResourceSource.IsDynamic(); requiring them to agree keeps both
// truthful. It runs on a validated cfg, so an absent source.type already reads static,
// and before any resource is dialed.
func checkSourceAgreement(cfg *config.Config, opts *Options) error {
	var source TenantStore
	if opts != nil {
		source = opts.ResourceSource
	}
	storeDynamic := source != nil && source.IsDynamic()
	if (cfg.Source.Type == config.SourceTypeDynamic) == storeDynamic {
		return nil
	}

	store := "Options.ResourceSource reports IsDynamic() false"
	switch {
	case storeDynamic:
		store = "Options.ResourceSource reports IsDynamic() true"
	case source == nil:
		store = "Options.ResourceSource is nil, so the built-in static store serves every key"
	}
	err := config.NewValidationError("source.type", fmt.Sprintf("is %q but %s", cfg.Source.Type, store))
	err.Action = "use source.type: dynamic with an Options.ResourceSource whose IsDynamic() is true, and source.type: static otherwise; " +
		"under multitenant.enabled with a per-tenant outbox or inbox, which rejects dynamic, keep static and have the store report false"
	return err
}

// checkPathTenantExistence refuses wiring in which the tenant resource source cannot be the one
// existence check the server asks about a tenant read from the request path (ADR-171). It runs
// on a validated cfg, after checkSourceAgreement and before any resource is dialed.
// ServerOptions.TenantChecker is refused under every resolver, because app replaces it with the
// resource source's check. Under multitenant.enabled with a resolver that reads the path it also
// refuses a supplied Options.Server, which app cannot wire to the store, a resource source
// without HasTenant, and the built-in store holding no tenant, which would refuse every one.
func checkPathTenantExistence(cfg *config.Config, opts *Options) error {
	var serverOpts *server.Options
	var supplied ServerRunner
	var source TenantStore
	if opts != nil {
		serverOpts, supplied, source = opts.ServerOptions, opts.Server, opts.ResourceSource
	}
	if serverOpts != nil && serverOpts.TenantChecker != nil {
		return errServerOptionsTenantChecker
	}
	if !cfg.Multitenant.Enabled || !cfg.Multitenant.Resolver.ReadsPath() {
		return nil
	}
	if supplied != nil {
		return errPathTenancySuppliedServer
	}
	if source != nil {
		if _, ok := source.(multitenant.TenantChecker); !ok {
			return errPathTenancyNoTenantChecker
		}
		return nil
	}
	// Validate admits no "" or config.NamedDatabasePrefix key, so every configured tenant is
	// one the built-in store's HasTenant holds.
	if len(cfg.Multitenant.Tenants) == 0 {
		return errPathTenancyNoTenant
	}
	return nil
}

var (
	errServerOptionsTenantChecker = errors.New("ServerOptions.TenantChecker is set, but app asks the " +
		"tenant resource source which tenants exist (ADR-171): drop it")
	errPathTenancySuppliedServer = errors.New("multitenant.resolver reads the request path, so " +
		"Options.Server replaces the server app wires to the tenant store (ADR-171); drop it or use ServerOptions")
	errPathTenancyNoTenantChecker = errors.New("multitenant.resolver reads the request path, so " +
		"Options.ResourceSource must implement multitenant.TenantChecker (ADR-171)")
	errPathTenancyNoTenant = errors.New("multitenant.resolver reads the request path, but " +
		"multitenant.tenants holds no tenant, so every path tenant would answer 400 (ADR-171)")
)

// CreateLogger creates and configures the application logger.
func (b *Builder) CreateLogger() *Builder {
	if b.err != nil {
		return b
	}

	if b.cfg == nil {
		b.err = errors.New("configuration required before creating logger")
		return b
	}

	pretty := logger.ResolvePretty(
		b.cfg.Log.Output.Format,
		b.cfg.Log.Pretty,
		otlpLogsActive(b.cfg),
		logger.StdoutIsTerminal(),
	)
	b.logger = logger.NewWithFilter(b.cfg.Log.Level, pretty, resolveLoggerFilterConfig(b.opts, &b.cfg.Log))
	b.logger.Info().
		Str("app", b.cfg.App.Name).
		Str("env", b.cfg.App.Env).
		Str("version", b.cfg.App.Version).
		Msg("Starting application")

	return b
}

// resolveLoggerFilterConfig picks the sensitive-data filter applied to the
// framework logger. Precedence:
//
//  1. opts.LoggerFilterConfig — full replacement; consumer is in control.
//  2. cfg.SensitiveFields — extends logger.DefaultFilterConfig with custom
//     field names (substring-matched, case-insensitive). Trimming,
//     de-duplication and the dropping of empty entries happen in
//     logger.NewSensitiveDataFilter, where a list becomes a filter, so they
//     apply to route 1 as well — this function only merges.
//  3. nil — logger.NewWithFilter falls back to logger.DefaultFilterConfig
//     (identical to the legacy logger.New path; preserved for back-compat).
func resolveLoggerFilterConfig(opts *Options, cfg *config.LogConfig) *logger.FilterConfig {
	if opts != nil && opts.LoggerFilterConfig != nil {
		return opts.LoggerFilterConfig
	}
	if cfg != nil && len(cfg.SensitiveFields) > 0 {
		base := logger.DefaultFilterConfig()
		base.SensitiveFields = append(base.SensitiveFields, cfg.SensitiveFields...)
		return base
	}
	return nil
}

// otlpLogsActive reports whether OTLP log export will run after bootstrap.
// Reads raw koanf keys because observability.Config is unmarshaled later in
// initializeObservability, and the logger is created first. Mirrors the
// defaulting rule in observability.Config.applyLogsDefaults: when
// observability is enabled, logs default to enabled unless explicitly off.
func otlpLogsActive(cfg *config.Config) bool {
	return cfg != nil &&
		cfg.Bool("observability.enabled", false) &&
		cfg.Bool("observability.logs.enabled", true)
}

// CreateBootstrap creates the bootstrap helper for dependency resolution.
func (b *Builder) CreateBootstrap() *Builder {
	if b.err != nil {
		return b
	}

	if b.logger == nil {
		b.err = errors.New("logger required before creating bootstrap")
		return b
	}

	b.bootstrap = newAppBootstrap(b.cfg, b.opts)
	return b
}

// errBuilderSpent refuses every step on a Builder whose Build has returned an App.
var errBuilderSpent = errors.New("app already built")

// ResolveDependencies creates and configures all application dependencies.
func (b *Builder) ResolveDependencies() *Builder {
	if b.err != nil {
		return b
	}

	if b.bootstrap == nil {
		b.err = errors.New("bootstrap required before resolving dependencies")
		return b
	}

	// Refused, not closed: Build's error path releases the first call's resources.
	if b.provider != nil {
		b.err = errors.New("dependencies already resolved")
		return b
	}

	// Telemetry starts first, inside this step, so no resource manager can be built with the
	// stdout-only logger: dependencies takes the enhanced logger as an argument (ADR-194).
	// A panic in either step (the pretty-mode fail-fast, a consumer's ResourceSource, a connector)
	// sets b.err, so a recovering caller cannot drive the chain on, and releases a started
	// provider no global references yet (startTelemetry releases its own on a panic).
	returned := false
	defer func() {
		if !returned {
			b.err = errors.New("dependency resolution panicked")
			b.closeStartupResources()
		}
	}()
	ctx := context.Background()
	tel, err := b.bootstrap.startTelemetry(ctx, b.logger)
	if err != nil {
		returned = true
		b.err = fmt.Errorf("dependency resolution failed: %w", err)
		return b
	}
	b.rawLogger = b.logger
	b.provider = tel.provider

	bundle, err := b.bootstrap.dependencies(ctx, tel)
	returned = true
	if err != nil {
		b.err = fmt.Errorf("dependency resolution failed: %w", err)
		// Now, not only in Build: a hand-driven chain may never call Build.
		b.closeStartupResources()
		return b
	}

	b.bundle = bundle
	b.logger = tel.log
	// Published once the managers exist, where it always was: the server CreateApp builds next
	// captures the globals, while an abort before this point leaves a host's globals untouched
	// (ADR-194).
	observability.RegisterGlobals(tel.provider)
	return b
}

// CreateApp creates the core App instance with basic configuration.
func (b *Builder) CreateApp() *Builder {
	if b.err != nil {
		return b
	}

	if b.bundle == nil {
		b.err = errors.New("dependencies required before creating app")
		return b
	}

	probesStart := server.DefaultRouteRegistry.Count()
	signalHandler, srv := b.bootstrap.coreComponents(b.bundle.tenantChecker, b.logger)

	b.app = &App{
		cfg:              b.cfg,
		server:           srv,
		logger:           b.logger,
		registry:         nil, // Will be set in next step
		signalHandler:    signalHandler,
		observability:    b.provider,
		dbManager:        b.bundle.dbManager,
		messagingManager: b.bundle.messagingManager,
		cacheManager:     b.bundle.cacheManager,
		resourceProvider: b.bundle.provider,
	}
	if b.opts != nil && b.opts.PostRegisterRoutes != nil {
		b.app.postRegisterRoutes = b.opts.PostRegisterRoutes
		b.app.probeRoutes = slices.Clone(server.DefaultRouteRegistry.Routes()[probesStart:])
	}

	// Slots are installed here, before ConfigureRuntimeHelpers runs pre-initialization over
	// them, each with its own kind's row of the Resource plan.
	b.app.installSlots(b.bundle.plan)

	return b
}

// InitializeRegistry creates and configures the module registry.
func (b *Builder) InitializeRegistry() *Builder {
	if b.err != nil {
		return b
	}

	if b.app == nil {
		b.err = errors.New("app instance required before initializing registry")
		return b
	}

	registry := NewModuleRegistry(b.bundle.deps)
	// Set post-construction: NewModuleRegistry is shipped API and must keep its
	// signature byte-identical (apidiff gate).
	registry.rootDBAbsent = b.bundle.plan.database.unavailable()
	b.app.registry = registry
	return b
}

// ConfigureRuntimeHelpers prepares helper components used during runtime.
func (b *Builder) ConfigureRuntimeHelpers() *Builder {
	if b.err != nil {
		return b
	}

	if b.app == nil {
		b.err = errors.New("app instance required before configuring runtime helpers")
		return b
	}

	// ADR-050: with the built-in connector, an untyped connection string can
	// never dispatch (database.NewConnection switches on Type). A custom
	// Options.DatabaseConnector owns DSN parsing and is exempt.
	if b.opts == nil || b.opts.DatabaseConnector == nil {
		if paths := config.UntypedDatabaseSections(b.cfg); len(paths) > 0 {
			b.err = fmt.Errorf(
				"database configuration at %v: connectionstring has no resolved database type; "+
					"set <path>.type to postgresql or oracle, or run config.Validate before configuring runtime helpers",
				paths)
			return b
		}
	}

	// Each slot's preInit asks its own row whether to lease "". Behind a dynamic store no
	// row can, so every kind is skipped; source.type: dynamic always comes with one (ADR-125).
	if b.app.plan.keyedAtRuntime() {
		b.logger.Info().Msg("Dynamic source type detected - skipping pre-initialization")
	}
	b.performPreInitialization()

	return b
}

// requireSlots is the Builder-side half of App.requireSlots: it records the failure on
// b.err (the Builder's error-accumulation convention) instead of returning it.
func (b *Builder) requireSlots(step string) bool {
	if err := b.app.requireSlots(step); err != nil {
		b.err = err
		return false
	}
	return true
}

// performPreInitialization attempts to establish connections during app startup.
// This reduces cold-start latency for single-tenant applications.
//
// Every kind is pre-initialized by its own slot, in registration order, under its OWN
// context budget sourced from app.startup.{database,messaging,cache} — the documented
// three-level fallback (component value > app.startup.timeout > built-in default) is
// resolved earlier, in config.applyStartupDefaults. Whether a failure is fatal is the
// slot's own verdict: database and messaging abort startup (a misconfigured backing store
// should fail fast), while the cache stays best-effort, because an unreachable cache is a
// runtime condition — cache *misconfiguration* already aborted earlier, at manager
// construction (CreateCacheManager).
func (b *Builder) performPreInitialization() {
	if b.err != nil {
		return
	}
	if !b.requireSlots("pre-initialization") {
		return
	}
	// The slots read cfg for their configured/budget answers, so an App assembled without a
	// config (WithConfig never ran) has nothing to pre-initialize — skip the walk rather than
	// let a slot dereference nil.
	if b.app.cfg == nil {
		b.logger.Debug().Msg("Skipping pre-initialization: no config")
		return
	}

	// Single parent context for the whole pre-init phase; each slot derives its own budget
	// from it via startupContext so all of them share one cancellation lineage. The context
	// is threaded as a parameter (never stored on the builder), matching the framework's
	// startup-at-Background precedent.
	parent := context.Background()
	b.logger.Debug().Msg("Performing pre-initialization")

	for _, slot := range b.app.slots {
		err := slot.preInit(parent)
		if err == nil {
			continue
		}
		if slot.preInitFatal() {
			b.err = fmt.Errorf("%s connection failed during startup: %w", slot.name(), err)
			return
		}
		b.logger.Warn().Err(err).Msgf("Failed to pre-initialize %s connection (non-fatal)", slot.name())
	}
}

// CreateHealthProbes installs the readiness judge over the slot list (ADR-067 decision 5
// keeps the step's name). It collects nothing: each slot seals its own description inside
// the startSlots walk (ADR-066 as amended).
func (b *Builder) CreateHealthProbes() *Builder {
	if b.err != nil {
		return b
	}

	if b.app == nil {
		b.err = errors.New("app instance required before creating health probes")
		return b
	}

	if !b.requireSlots("creating health probes") {
		return b
	}

	b.warnIfQueryParameterLogging()
	// The store lives on App and nowhere else: the judge stays a pure slots → report walk, and
	// each judgment entry point records the report it got (readinessReport.record). b.app.logger
	// is b.logger, which CreateApp already required to exist.
	b.app.verdicts = newVerdictStore(b.app.logger, time.Now)
	b.app.judge = readinessJudge{slots: b.app.slots}

	return b
}

// warnIfQueryParameterLogging WARNs (never fails) when database.query.log.parameters is
// enabled outside development, for the root database, any named database
// (cfg.Databases — multi-DB single-tenant, see wiki/database.md) or any static tenant
// database (see warnIfTenantQueryParameterLogging). Bound parameter
// VALUES — on cardholder tables, the PAN — are then logged verbatim, and they bypass
// SensitiveDataFilter: it masks by field name, but parameters arrive as a positional
// []any under one "args" key, so no field-name needle can match. See config.example.yaml.
func (b *Builder) warnIfQueryParameterLogging() {
	cfg := b.app.cfg
	if cfg == nil || config.IsDevelopment(cfg.App.Env) {
		return
	}

	if cfg.Database.Query.Log.Parameters {
		b.logger.Warn().Msg("database.query.log.parameters is enabled: bound parameter values (possible PII/PAN) will be logged verbatim, " +
			"and exported with the logs when OTLP log export is on")
	}

	names := make([]string, 0, len(cfg.Databases))
	for name := range cfg.Databases {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if cfg.Databases[name].Query.Log.Parameters {
			b.logger.Warn().Msgf("database.query.log.parameters is enabled for named database %q: "+
				"bound parameter values (possible PII/PAN) will be logged verbatim, "+
				"and exported with the logs when OTLP log export is on", name)
		}
	}

	b.warnIfTenantQueryParameterLogging(cfg)
}

// warnIfTenantQueryParameterLogging writes ONE WARN naming every multitenant.tenants entry
// whose database enables query parameter logging, sorted (a deployment can hold up to 1000
// tenants). It speaks only when those static entries are the ones served: multitenant on, a
// static source, and the built-in store. A custom Options.ResourceSource cannot be enumerated
// at startup, so its tenants are not covered.
func (b *Builder) warnIfTenantQueryParameterLogging(cfg *config.Config) {
	if !cfg.Multitenant.Enabled || cfg.Source.Type != config.SourceTypeStatic ||
		(b.opts != nil && b.opts.ResourceSource != nil) {
		return
	}

	var ids []string
	for id := range cfg.Multitenant.Tenants {
		if cfg.Multitenant.Tenants[id].Database.Query.Log.Parameters {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	b.logger.Warn().Msgf("database.query.log.parameters is enabled for %d tenant database(s) %q: "+
		"bound parameter values (possible PII/PAN) will be logged verbatim, "+
		"and exported with the logs when OTLP log export is on", len(ids), ids)
}

// RegisterClosers registers all components that need cleanup on shutdown.
func (b *Builder) RegisterClosers() *Builder {
	if b.err != nil {
		return b
	}

	if b.app == nil {
		b.err = errors.New("app instance required before registering closers")
		return b
	}

	if !b.requireSlots("registering closers") {
		return b
	}

	// Each slot decides whether it has anything to close; the nil checks that avoided typed
	// nil interfaces now live in the slots' closer methods.
	b.app.registerSlotClosers()
	return b
}

// RegisterReadyHandler registers the health check handler with the server.
func (b *Builder) RegisterReadyHandler() *Builder {
	if b.err != nil {
		return b
	}

	if b.app == nil {
		b.err = errors.New("app instance required before registering ready handler")
		return b
	}

	b.app.server.RegisterReadyHandler(b.app.readyCheck)
	return b
}

// Build returns the completed App instance, logger, or any error encountered during building.
// The logger is always returned, even on error, to enable proper error logging.
func (b *Builder) Build() (*App, logger.Logger, error) {
	if b.err != nil {
		b.closeStartupResources()
		return nil, b.buildLogger(), b.err
	}

	if b.app == nil {
		// A hand-driven chain that resolved dependencies but never built the app
		// strands the same managers and provider as an error does. The error sticks, so a
		// later CreateApp().Build() cannot assemble an App over the closed managers.
		b.err = errors.New("app building incomplete")
		b.closeStartupResources()
		return nil, b.buildLogger(), b.err
	}

	// The App owns the managers and provider now; the sticky error refuses every later step.
	app, log := b.app, b.buildLogger()
	b.bundle, b.provider, b.err = nil, nil, errBuilderSpent
	return app, log, nil
}

// buildLogger is the logger Build returns: b.logger, which closeStartupResources resets to the
// raw logger once the provider is shut down, or a bootstrap logger if none was created.
func (b *Builder) buildLogger() logger.Logger {
	if b.logger == nil {
		return createBootstrapLogger()
	}
	return b.logger
}

// closeStartupResources releases what startup built before an App owned it, when a step
// aborts: the ADR-050 untyped-connectionstring abort in ConfigureRuntimeHelpers, a fatal slot
// pre-initialization, a failed dependencies call, or an incomplete hand-driven chain. Build
// returns (nil, log, err) there, so no App is ever assembled and its close phase never runs:
// a host that retries app.New after a broker outage would otherwise leak one idle-cleanup sweep
// per manager per attempt.
//
// The managers close first, while the enhanced logger still exports, the reverse of
// App.Shutdown (ADR-029), which has no failure to report. A bundle exists only once
// ResolveDependencies has published the provider, and a published provider is left running, as
// it always was: the globals and the meters bound through them reference it, so shutting it down
// would silence them for the rest of the process (ADR-194). An abort before or inside
// dependencies (which closes its own partial set, closeManagersOnDependencyError) has no bundle
// and an unpublished provider, which is shut down; before telemetry starts there is neither.
func (b *Builder) closeStartupResources() {
	if b.bundle == nil {
		b.shutdownStartupProvider()
		return
	}
	closeManagersOnDependencyError(b.bundle.dbManager, b.bundle.messagingManager)
	// The cache manager is the third: unlike the ADR-067 pair it has self-started its sweep
	// all along, so it strands the same way and dependencies() never has one to close.
	if b.bundle.cacheManager != nil {
		_ = b.bundle.cacheManager.Close()
	}
	b.provider = nil
}

// shutdownStartupProvider shuts down the provider startTelemetry started and switches b.logger
// back to the raw logger, the only one still able to print. The provider bounds its own Shutdown
// by observability.shutdown.timeout (as in App.shutdownObservability), so a Background context
// cannot hang startup. The provider is cleared first, so a second call is a no-op.
func (b *Builder) shutdownStartupProvider() {
	if b.provider == nil {
		return
	}
	provider := b.provider
	b.provider = nil
	b.logger = b.rawLogger
	if err := provider.Shutdown(context.Background()); err != nil {
		b.logger.Warn().Err(err).Msg(observabilityShutdownWarnMsg)
	}
}

// Error returns any error encountered during the building process; nil after a successful
// Build, whose spent marker is not a failure.
func (b *Builder) Error() error {
	if errors.Is(b.err, errBuilderSpent) {
		return nil
	}
	return b.err
}
