package app

import (
	"errors"
	"fmt"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/sysroute"
	"github.com/gaborage/go-bricks/jose"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/server"
)

// ModuleRegistry manages the registration and lifecycle of application modules.
// It handles module initialization, route registration, messaging setup, and shutdown.
type ModuleRegistry struct {
	modules         []Module
	deps            *ModuleDeps
	logger          logger.Logger
	registeredNames map[string]Module // Tracks registered modules to prevent duplicates
	// rootDBAbsent records the Resource plan's database unavailable() answer, gating the
	// DatabaseRequirer check. Zero value (false) leaves that check inert.
	rootDBAbsent bool
	// routeSpans are the per-module registration spans of the last RegisterRoutes (no
	// framework span; a closing span ends the last module), which attribute ModuleName on
	// the route table handed to Options.PostRegisterRoutes.
	routeSpans []routeSpan
	// globalMiddlewareSources are the GlobalMiddleware implementers of the last
	// CollectGlobalMiddleware, in registration order.
	globalMiddlewareSources []globalMiddlewareSource
	// baseline is what the modules were handed, taken before the first Init and updated only
	// with the registry's own wiring. Nil until a module registers.
	baseline *depsBaseline
}

// NewModuleRegistry creates a new module registry with the given dependencies.
// It initializes an empty registry ready to accept module registrations.
func NewModuleRegistry(deps *ModuleDeps) *ModuleRegistry {
	return &ModuleRegistry{
		modules:         make([]Module, 0),
		deps:            deps,
		logger:          deps.Logger,
		registeredNames: make(map[string]Module),
	}
}

// Register adds a module to the registry and initializes it.
// It calls the module's Init method with the injected dependencies.
// Returns an error if a module with the same name is already registered, or if the
// module implements DatabaseRequirer on a deployment with no database — the one
// special case that rejects a module rather than wiring it.
// Special handling: modules implementing JobRegistrar, OutboxProvider, InboxProvider,
// or KeyStoreProvider are automatically wired into the corresponding ModuleDeps fields
// (Scheduler, Outbox, Inbox, KeyStore) so subsequent modules can use them.
//
// It also returns an error when a ModuleDeps field or the shared Config changed since the last
// registration, which names the module, and the field or config section (ADR-205). Init has
// succeeded by then, so a caller that carries on must call that module's Shutdown itself.
//
// IMPORTANT: Duplicate module errors are unrecoverable and must be handled with log.Fatal().
func (r *ModuleRegistry) Register(module Module) error {
	moduleName := module.Name()

	// Deduplication: check if module already registered
	if existing, ok := r.registeredNames[moduleName]; ok {
		return fmt.Errorf(
			"module registry: duplicate module '%s' detected (already registered %T)",
			moduleName, existing,
		)
	}

	r.logger.Info().
		Str("module", moduleName).
		Msg("Registering module")

	if err := r.checkDatabaseRequirement(module); err != nil {
		return err
	}

	if r.baseline == nil {
		baseline, err := newDepsBaseline(r.deps)
		if err != nil {
			return err
		}
		r.baseline = baseline
	}
	if err := module.Init(r.deps); err != nil {
		return err
	}
	if err := r.checkSharedDeps(afterCallback("Init", module)); err != nil {
		return err
	}

	// Special case: If this module is a JobRegistrar (scheduler module),
	// make it available to other modules via deps.Scheduler
	if jobRegistrar, ok := module.(JobRegistrar); ok {
		r.deps.Scheduler = jobRegistrar
		r.baseline.deps.Scheduler = r.deps.Scheduler
		r.logger.Info().
			Str("module", moduleName).
			Msg("Scheduler module registered - available to other modules via deps.Scheduler")
	}

	// Special case: If this module is an OutboxProvider (outbox module),
	// make it available to other modules via deps.Outbox
	if outboxProvider, ok := module.(OutboxProvider); ok {
		r.deps.Outbox = outboxProvider.OutboxPublisher()
		r.baseline.deps.Outbox = r.deps.Outbox
		r.logger.Info().
			Str("module", moduleName).
			Msg("Outbox module registered - available to other modules via deps.Outbox")
	}

	// Special case: If this module is an InboxProvider (inbox module),
	// make it available to other modules via deps.Inbox
	if inboxProvider, ok := module.(InboxProvider); ok {
		r.deps.Inbox = inboxProvider.InboxProcessor()
		r.baseline.deps.Inbox = r.deps.Inbox
		r.logger.Info().
			Str("module", moduleName).
			Msg("Inbox module registered - available to other modules via deps.Inbox")
	}

	// Special case: If this module is a KeyStoreProvider (keystore module),
	// make it available to other modules via deps.KeyStore
	if ksProvider, ok := module.(KeyStoreProvider); ok {
		if r.deps.KeyStore != nil {
			return fmt.Errorf(
				"module registry: multiple KeyStore providers detected (module %q attempted to override existing provider)",
				moduleName,
			)
		}
		r.deps.KeyStore = ksProvider.KeyStore()
		r.baseline.deps.KeyStore = r.deps.KeyStore
		r.logger.Info().
			Str("module", moduleName).
			Msg("KeyStore module registered - available to other modules via deps.KeyStore")
	}

	// Add to deduplication map BEFORE appending to modules slice
	r.registeredNames[moduleName] = module

	// Add to lifecycle registry
	r.modules = append(r.modules, module)

	// Register with metadata registry for introspection
	DefaultModuleRegistry.RegisterModule(moduleName, module, getModulePackage(module))

	r.logger.Info().
		Str("module", moduleName).
		Msg("Registered module")

	return nil
}

// checkSharedDeps refuses a change to what the modules were handed, seen `at` a checkpoint. It is
// inert until a module registers. A loop that runs a new startup callback of the modules must
// call it after each one.
func (r *ModuleRegistry) checkSharedDeps(at string) error {
	if r == nil || r.baseline == nil {
		return nil
	}
	return r.baseline.check(r.deps, at)
}

// afterCallback names the checkpoint that follows one startup callback of module.
func afterCallback(callback string, module Module) string {
	return fmt.Sprintf("after %s of module %q", callback, module.Name())
}

// checkDatabaseRequirement rejects a module that declared DatabaseRequirer on a
// deployment with no database. It runs before Init so the module never sees a
// dependency it declared as mandatory and cannot get.
//
// rootDBAbsent is supplied by the builder from the Resource plan, which only the builder
// holds. Its zero value disables the check, so a registry built directly — outside the
// builder, with no plan to consult — stays inert rather than aborting on a verdict it
// cannot reach.
func (r *ModuleRegistry) checkDatabaseRequirement(module Module) error {
	requirer, ok := module.(DatabaseRequirer)
	if !ok || !requirer.RequiresDatabase() || !r.rootDBAbsent {
		return nil
	}

	// Deliberately the "missing" category, never "not_configured": the latter marks a
	// feature as intentionally absent and is used framework-wide as a skip-and-degrade
	// predicate (config.IsNotConfigured — see app/prewarm.go, app/health.go). A caller
	// mirroring that idiom would turn this fatal into a silent module skip, dropping the
	// module's routes and global middleware while the rest of the app still served.
	err := config.NewMissingFieldError(componentDatabase, "DATABASE_TYPE", "database")
	err.Message = fmt.Sprintf("required by module %q", module.Name())
	return err
}

// RegisterRoutes calls RegisterRoutes on modules that implement RouteRegisterer.
// Modules without routes are silently skipped.
//
// If a KeyStore-providing module has registered (and r.deps.KeyStore is therefore
// populated), a jose.KeyStoreResolver is wired into the handler registry so any route
// declaring jose: tags can resolve its kids at registration time. Logger, tracer, and
// meter from deps are also threaded into the registry so JOSE failures get audit-grade
// structured logs and OTEL telemetry. Routes without jose tags are unaffected.
//
// A framework module's system routes go on registrar too, which is right only while
// server.sys.port is 0: App alone places them on the sys listener. So with server.sys.port set
// and a module with system routes registered, it panics before registering anything rather
// than serve them on registrar with the key silently ignored. It also panics when a module
// changes the shared ModuleDeps or its Config (ADR-205); App returns that as an error.
func (r *ModuleRegistry) RegisterRoutes(registrar server.RouteRegistrar) {
	if cfg := r.deps.Config; cfg != nil && cfg.Server.Sys.Port > 0 && r.hasSystemRoutes() {
		panic(fmt.Sprintf("app: ModuleRegistry.RegisterRoutes cannot place system routes while "+
			"server.sys.port is set (%d); register through App", cfg.Server.Sys.Port))
	}
	if err := r.registerRoutes(registrar, nil, nil); err != nil {
		panic(err.Error())
	}
}

// hasSystemRoutes reports whether a registered module implements systemRouteRegisterer.
func (r *ModuleRegistry) hasSystemRoutes() bool {
	for _, module := range r.modules {
		if _, ok := module.(systemRouteRegisterer); ok {
			return true
		}
	}
	return false
}

// registerRoutes is RegisterRoutes with module system routes registered on sysRegistrar, or
// on registrar when sysRegistrar is nil; each span also records how many tenant-owned
// families `families` had built when it began (0 when `families` is nil). It stops at the first
// module that changed the shared deps.
func (r *ModuleRegistry) registerRoutes(registrar, sysRegistrar server.RouteRegistrar, families tenantFamilyLister) error {
	if sysRegistrar == nil {
		sysRegistrar = registrar
	}
	opts := []server.HandlerRegistryOption{}
	if r.deps.KeyStore != nil {
		opts = append(opts, server.WithJOSEResolver(jose.NewKeyStoreResolver(r.deps.KeyStore)))
	}
	if r.deps.Logger != nil {
		opts = append(opts, server.WithLogger(r.deps.Logger), server.WithJOSELogger(r.deps.Logger))
	}
	if r.deps.Tracer != nil {
		opts = append(opts, server.WithJOSETracer(r.deps.Tracer))
	}
	if r.deps.MeterProvider != nil {
		opts = append(opts, server.WithJOSEMeterProvider(r.deps.MeterProvider))
	}
	handlerRegistry := server.NewHandlerRegistry(r.deps.Config, opts...)

	logRoutes := r.deps.Config != nil && r.deps.Config.ShouldLogRoutes()

	// Attribution is by registration-order delta against DefaultRouteRegistry, NOT
	// RouteDescriptor.ModuleName. Startup registration is single-threaded and append-only, so
	// recorded start indices resolve consistently against one post-loop Routes() snapshot. The
	// leading framework span covers what registered before this loop — the health/ready
	// probes and debug/_sys routes (single-app-per-process assumed).
	spans := []routeSpan{{module: frameworkRouteAttribution, start: 0}}
	for _, module := range r.modules {
		if !registersRoutes(module) {
			continue
		}
		r.logger.Info().
			Str("module", module.Name()).
			Msg("Registering module routes")

		spans = append(spans, routeSpan{module: module.Name(), start: server.DefaultRouteRegistry.Count(), families: familyCount(families)})
		registerModuleRoutes(module, handlerRegistry, registrar, sysRegistrar)
		if err := r.checkSharedDeps(afterCallback("RegisterRoutes", module)); err != nil {
			return err
		}
	}
	// A closing span with no module ends the last module's range where this loop ended.
	spans = append(spans, routeSpan{start: server.DefaultRouteRegistry.Count(), families: familyCount(families)})
	r.routeSpans = spans[1:]

	if logRoutes {
		for _, e := range collectRouteLogEntries(spans, server.DefaultRouteRegistry.Routes()) {
			r.logger.Info().
				Str("module", e.module).
				Str("method", e.method).
				Str("path", e.path).
				Str("listener", routeListenerLabel(e.listener)).
				Msg("Route registered")
		}
	}
	return nil
}

// registersRoutes reports whether module implements RouteRegisterer or systemRouteRegisterer.
func registersRoutes(module Module) bool {
	_, routes := module.(RouteRegisterer)
	_, system := module.(systemRouteRegisterer)
	return routes || system
}

// registerModuleRoutes calls module's RegisterRoutes with registrar, then its
// RegisterSystemRoutes with sysRegistrar, each only when module implements it.
func registerModuleRoutes(module Module, hr *server.HandlerRegistry, registrar, sysRegistrar server.RouteRegistrar) {
	if rr, ok := module.(RouteRegisterer); ok {
		rr.RegisterRoutes(hr, registrar)
	}
	if sr, ok := module.(systemRouteRegisterer); ok {
		sr.RegisterSystemRoutes(sysroute.Mint(), hr, sysRegistrar)
	}
}

// frameworkRouteAttribution labels routes registered before the module loop
// (health/ready probes, debug/_sys endpoints) in the route-registered log.
const frameworkRouteAttribution = "framework"

// applicationListenerLabel is the route log's listener value for a descriptor whose
// Listener is empty; every line names its listener.
const applicationListenerLabel = "application"

func routeListenerLabel(listener string) string {
	if listener == "" {
		return applicationListenerLabel
	}
	return listener
}

// routeSpan marks the half-open registry index range [start, next.start) whose
// descriptors were appended by module. Recorded during the module loop; resolved
// against one post-loop DefaultRouteRegistry.Routes() snapshot.
type routeSpan struct {
	module string
	start  int
	// families is the server's tenant-owned family count when the span began.
	families int
}

// familyCount is how many tenant-owned route families families has built so far; 0 when nil.
func familyCount(families tenantFamilyLister) int {
	if families == nil {
		return 0
	}
	return len(families.TenantFamilyPrefixes())
}

// routeLogEntry is the flattened, logger-free result of resolving spans against
// a routes snapshot.
type routeLogEntry struct {
	module, method, path string
	listener             string // RouteDescriptor.Listener, unlabeled
}

// forEachSpanRoute calls fn with each span's module and every route in the span's
// [start, next.start) range. A start past the snapshot resolves to no routes, and a bogus
// successor start is clamped to the snapshot rather than corrupting this span.
func forEachSpanRoute(spans []routeSpan, routes []server.RouteDescriptor, fn func(module string, route *server.RouteDescriptor)) {
	for i, span := range spans {
		if span.start < 0 {
			continue // defensive: a negative start is impossible single-threaded
		}
		end := len(routes)
		if i+1 < len(spans) {
			end = spans[i+1].start
		}
		end = min(end, len(routes))
		for j := span.start; j < end; j++ {
			fn(span.module, &routes[j])
		}
	}
}

// collectRouteLogEntries resolves each span's [start, next.start) range against
// the routes snapshot. Pure (no logger, no globals) so attribution — raw routes,
// zero-route modules, and the pre-loop framework span — is unit-testable.
// Attribution is positional and ignores RouteDescriptor.ModuleName.
func collectRouteLogEntries(spans []routeSpan, routes []server.RouteDescriptor) []routeLogEntry {
	var out []routeLogEntry
	forEachSpanRoute(spans, routes, func(module string, route *server.RouteDescriptor) {
		out = append(out, routeLogEntry{module: module, method: route.Method, path: route.Path, listener: route.Listener})
	})
	return out
}

// attributeModuleNames sets ModuleName on every route inside a module's span that did not
// name its own module with server.WithModule. Routes outside every module span keep theirs empty.
func attributeModuleNames(spans []routeSpan, routes []server.RouteDescriptor) {
	forEachSpanRoute(spans, routes, func(module string, route *server.RouteDescriptor) {
		if route.ModuleName == "" {
			route.ModuleName = module
		}
	})
}

// routesSince returns the registry's routes from start on, with ModuleName attributed from
// the spans of the last RegisterRoutes.
func (r *ModuleRegistry) routesSince(start int) []server.RouteDescriptor {
	all := server.DefaultRouteRegistry.Routes()
	attributeModuleNames(r.routeSpans, all)
	return all[start:]
}

// CollectGlobalMiddleware gathers middleware from modules that implement
// GlobalMiddlewareRegisterer, in registration order. Modules without global middleware are
// silently skipped. Each implementer's installable (non-nil) count is recorded for the
// tenant-family check.
//
// It panics when a module changes the shared ModuleDeps or its Config (ADR-205); App returns
// that as an error.
func (r *ModuleRegistry) CollectGlobalMiddleware() []server.MiddlewareFunc {
	mws, err := r.collectGlobalMiddleware()
	if err != nil {
		panic(err.Error())
	}
	return mws
}

func (r *ModuleRegistry) collectGlobalMiddleware() ([]server.MiddlewareFunc, error) {
	var mws []server.MiddlewareFunc
	var sources []globalMiddlewareSource
	for _, module := range r.modules {
		gm, ok := module.(GlobalMiddlewareRegisterer)
		if !ok {
			continue
		}
		r.logger.Info().
			Str("module", module.Name()).
			Msg("Collecting module global middleware")
		got := gm.GlobalMiddleware()
		if err := r.checkSharedDeps(afterCallback("GlobalMiddleware", module)); err != nil {
			return nil, err
		}
		sources = append(sources, globalMiddlewareSource{module: module.Name(), installed: installableCount(got)})
		mws = append(mws, got...)
	}
	r.globalMiddlewareSources = sources
	return mws, nil
}

// globalMiddlewareSource is one GlobalMiddleware implementer and how many of its entries the
// server installs.
type globalMiddlewareSource struct {
	module    string
	installed int
}

// installableCount counts the entries the server installs; it skips nil ones.
func installableCount(mws []server.MiddlewareFunc) int {
	n := 0
	for _, m := range mws {
		if m != nil {
			n++
		}
	}
	return n
}

// DeclareMessaging calls DeclareMessaging on modules that implement MessagingDeclarer.
// Modules without messaging declarations are silently skipped.
func (r *ModuleRegistry) DeclareMessaging(decls *messaging.Declarations) error {
	if decls == nil {
		return errors.New("declarations store is nil")
	}

	for _, module := range r.modules {
		md, ok := module.(MessagingDeclarer)
		if !ok {
			continue
		}
		// Per-module attribution, not the running total, so a topology conflict
		// names its owner. Zeros mean the module added nothing new:
		// RegisterExchange and RegisterQueue both merge a compatible
		// re-declaration, so re-declaring a neighbor's topology contributes none.
		before := decls.Stats()
		md.DeclareMessaging(decls)
		if err := r.checkSharedDeps(afterCallback("DeclareMessaging", module)); err != nil {
			return err
		}
		after := decls.Stats()
		logDeclStats(r.logger.Info().Str("module", module.Name()), before, after).
			Msg("Collecting module messaging declarations")
	}

	// Validate all declarations after collection
	r.logger.Info().Msg("Validating messaging declarations")
	if err := decls.Validate(); err != nil {
		r.logger.Error().Err(err).Msg("Declaration validation failed")
		return fmt.Errorf("declaration validation failed: %w", err)
	}

	stats := decls.Stats()
	logDeclStats(r.logger.Info(), messaging.DeclarationStats{}, stats).
		Msg("Messaging declarations collected and validated successfully")

	return nil
}

// logDeclStats is the single enumeration of the DeclarationStats field set for the
// declarer log lines; the field names and their order are an operator-facing contract.
func logDeclStats(e logger.LogEvent, before, after messaging.DeclarationStats) logger.LogEvent {
	return e.
		Int("exchanges", after.Exchanges-before.Exchanges).
		Int("queues", after.Queues-before.Queues).
		Int("bindings", after.Bindings-before.Bindings).
		Int("publishers", after.Publishers-before.Publishers).
		Int("consumers", after.Consumers-before.Consumers)
}

// RegisterJobs calls RegisterJobs on modules that implement JobProvider interface.
// This method is called after all modules have been initialized, making module registration
// order irrelevant for job scheduling. If no scheduler is registered, this method skips silently.
func (r *ModuleRegistry) RegisterJobs() error {
	if r.deps.Scheduler == nil {
		r.logger.Debug().Msg("No scheduler registered, skipping job registration")
		return nil
	}

	jobProviderCount := 0
	for _, module := range r.modules {
		if jobProvider, ok := module.(JobProvider); ok {
			jobProviderCount++
			r.logger.Info().
				Str("module", module.Name()).
				Msg("Registering module jobs")

			if err := jobProvider.RegisterJobs(r.deps.Scheduler); err != nil {
				return fmt.Errorf("module '%s' job registration failed: %w", module.Name(), err)
			}
			if err := r.checkSharedDeps(afterCallback("RegisterJobs", module)); err != nil {
				return err
			}
		}
	}

	if jobProviderCount > 0 {
		r.logger.Info().
			Int("modules", jobProviderCount).
			Msg("Job registration completed successfully")
	}

	return nil
}

// Shutdown gracefully shuts down all registered modules.
// It calls each module's Shutdown method (continuing past failures), logs each
// error, and returns them joined via errors.Join (nil if all shut down cleanly).
// Messaging shutdown is handled by the messaging manager.
func (r *ModuleRegistry) Shutdown() error {
	var errs []error
	for _, module := range r.modules {
		r.logger.Info().
			Str("module", module.Name()).
			Msg("Shutting down module")

		if err := module.Shutdown(); err != nil {
			r.logger.Error().
				Err(err).
				Str("module", module.Name()).
				Msg("Failed to shutdown module")
			errs = append(errs, fmt.Errorf("shutdown module %s: %w", module.Name(), err))
		}
	}
	return errors.Join(errs...)
}
