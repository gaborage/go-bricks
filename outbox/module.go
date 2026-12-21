package outbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/internal/tenantstore"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/messaging/streams"
	"github.com/gaborage/go-bricks/scheduler"
)

// Module implements the GoBricks Module interface for transactional outbox.
// It provides reliable event publishing by writing events to a database table
// within the caller's transaction, then publishing them to the message broker
// via a background relay job.
//
// The module is registered like any other GoBricks module:
//
//	for _, m := range []app.Module{
//	    scheduler.NewModule(), // Required: relay runs as a scheduled job
//	    outbox.NewModule(),    // Outbox module
//	    &myapp.OrderModule{},
//	} {
//	    if err := fw.RegisterModule(m); err != nil {
//	        log.Fatal(err)
//	    }
//	}
type Module struct {
	logger logger.Logger
	config *config.Config
	getDB  func(context.Context) (dbtypes.Interface, error)
	getMsg func(context.Context) (messaging.AMQPClient, error)

	// messagingConfigured is ModuleDeps.MessagingConfigured, the Resource plan's answer for
	// deps.Messaging: false means every call would fail. Read only by the per-tenant ledger.
	messagingConfigured bool

	// controlPlaneMessagingAbsent is ModuleDeps.ControlPlaneMessagingAbsent: "" is known to hold
	// no broker. Read only by the shared ledger, whose relay publishes on "".
	controlPlaneMessagingAbsent bool

	// sharedDB/sharedMsg are the control-plane ("" key) resolvers injected by
	// app.RegisterModule. Used only when outbox.tenancy=shared.
	sharedDB  func(context.Context) (dbtypes.Interface, error)
	sharedMsg func(context.Context) (messaging.AMQPClient, error)

	publisher app.OutboxPublisher
	cfg       config.OutboxConfig

	// streamPublishers holds one handle per configured super stream, written once in
	// DeclareStreams (which the registry calls during prepareRuntime, before any job
	// registers or runs) and read-only thereafter — so the relay needs no lock.
	streamPublishers map[string]streamPublisher

	stores tenantstore.Cache[Store] // one store per tenant ("" = single-tenant)

	relay *Relay // the relay RegisterJobs wraps in its Windowed job
}

// NewModule creates a new Module instance.
func NewModule() *Module {
	return &Module{}
}

// Name implements app.Module.
func (m *Module) Name() string {
	return "outbox"
}

// SetSharedResolvers injects the control-plane ("" key) resolvers. Called by
// app.RegisterModule; used only when outbox.tenancy=shared.
func (m *Module) SetSharedResolvers(
	db func(context.Context) (dbtypes.Interface, error),
	msg func(context.Context) (messaging.AMQPClient, error),
) {
	m.sharedDB = db
	m.sharedMsg = msg
}

// sharedLedger reports whether the outbox is configured for shared
// (control-plane) tenancy rather than the default per-tenant fan-out.
func (m *Module) sharedLedger() bool { return m.cfg.Tenancy == config.TenancyShared }

// Init implements app.Module.
// Stores dependencies and initializes the publisher; the vendor-specific store is
// created lazily on first use (see ensureStoreInitialized).
func (m *Module) Init(deps *app.ModuleDeps) error {
	m.logger = deps.Logger
	m.config = deps.Config
	m.getDB = deps.DB
	m.getMsg = deps.Messaging
	m.messagingConfigured = deps.MessagingConfigured
	m.controlPlaneMessagingAbsent = deps.ControlPlaneMessagingAbsent

	if m.config != nil {
		m.cfg = m.config.Outbox
	}
	applyDefaults(&m.cfg)

	if err := validateConfig(&m.cfg); err != nil {
		return err
	}

	if !m.cfg.Enabled {
		m.logger.Info().Msg("Outbox module disabled (outbox.enabled=false)")
		return nil
	}

	// After the Enabled check on purpose: disabling the outbox is what an operator reaches
	// for while mitigating an incident, and failing startup then — over a superstreams list
	// the disabled relay will never read — would break the mitigation itself.
	if len(m.cfg.SuperStreams) > 0 && m.config.Messaging.Streams.URI == "" {
		return errors.New("outbox: superstreams is set but messaging.streams.uri is not; " +
			"the relay cannot reach a super stream without the stream protocol")
	}

	// Guards direct construction only: app.RegisterModule always wires non-nil
	// resolvers, so these never fire through the normal registration path.
	// verifyStartupDatabase (below) is the real fail-fast for an enabled outbox.
	if m.getDB == nil {
		return errors.New("outbox: database resolver (deps.DB) is required when outbox is enabled")
	}
	if m.getMsg == nil {
		return errors.New("outbox: messaging resolver (deps.Messaging) is required when outbox is enabled")
	}

	// Tenancy guard-order: resolver-presence/swap → shared+static-tenants conflict →
	// per-tenant fan-out guard → broker check. Split into two helpers (mirroring
	// validatePublishTimeout below) to keep Init's cyclomatic complexity within budget.
	if err := m.applySharedTenancy(); err != nil {
		return err
	}
	if err := m.checkTenancyFanOutGuards(); err != nil {
		return err
	}

	// Timeout-tuning validation runs AFTER the root-cause checks above: when messaging
	// isn't configured at all (or the relay can't fan out), that actionable error must
	// surface first — not a derived publishtimeout complaint against defaulted values
	// (config.Validate now defaults connectiontimeout/readytimeout in every mode).
	if err := m.validatePublishTimeout(); err != nil {
		return err
	}

	if err := m.validateDefaultExchange(); err != nil {
		return err
	}

	if m.startupDatabaseCheckApplies() {
		if err := m.verifyStartupDatabase(); err != nil {
			return err
		}
	}

	// The "" store is already warm when verifyStartupDatabase ran; every other key
	// (per-tenant fan-out, dynamic sources) is still created lazily on first use.
	m.publisher = &lazyPublisher{module: m}

	m.logger.Info().
		Str("table", m.cfg.TableName).
		Dur("pollInterval", m.cfg.PollInterval).
		Int("batchSize", m.cfg.BatchSize).
		Str("tenancy", m.cfg.Tenancy).
		Msg("Outbox module initialized")

	return nil
}

// applySharedTenancy requires the framework-injected shared resolvers (set by
// app.RegisterModule via the sharedResolverSetter duck-type) and swaps them in when
// outbox.tenancy=shared, then rejects combining shared tenancy with static
// multitenant.tenants. Runs unconditionally for tenancy=shared (even with multitenant
// disabled) — shared+MT-disabled resolves the same "" key single-tenant mode already
// uses, so this is a no-op in effect, but the resolvers must still have been injected.
// Split out of Init to keep its cyclomatic complexity within budget (gocyclo).
func (m *Module) applySharedTenancy() error {
	if !m.sharedLedger() {
		return nil
	}
	if m.sharedDB == nil || m.sharedMsg == nil {
		return tenantstore.SharedResolversRequired("outbox")
	}
	m.getDB = m.sharedDB
	m.getMsg = m.sharedMsg
	return tenantstore.RejectSharedWithStaticTenants("outbox", m.config)
}

// checkTenancyFanOutGuards fails fast on configurations the relay cannot deliver
// against: the per-tenant fan-out enumerability check, then the broker check (issue
// #366). Fan-out runs first so a multi-tenant deployment with nothing to fan out to gets
// that actionable error even when messaging is unavailable too. Split out of Init to keep
// its cyclomatic complexity within budget (gocyclo).
func (m *Module) checkTenancyFanOutGuards() error {
	// Fail fast on multi-tenant configurations the relay cannot fan out across, rather
	// than silently never relaying events (the prior behavior: the relay's tenant-less
	// context could not resolve any tenant's database). Shared tenancy takes the single
	// control-plane pass instead, so it is exempt from this per-tenant fan-out guard:
	//   - dynamic sources: the tenant set is not enumerable at job-registration time;
	//   - static sources with no tenants: there is nothing to fan out to.
	if m.config != nil && m.config.Multitenant.Enabled && !m.sharedLedger() {
		switch {
		case m.config.Source.Type == config.SourceTypeDynamic:
			return errors.New("outbox: relay is not supported with dynamic multi-tenant sources " +
				"(source.type=dynamic); use static multitenant.tenants config, set outbox.tenancy=shared " +
				"to relay a single control-plane ledger, or set outbox.enabled=false")
		case len(m.config.Multitenant.Tenants) == 0:
			return errors.New("outbox: multi-tenant is enabled but no static multitenant.tenants are configured; " +
				"the relay would never deliver any events. Configure multitenant.tenants, set outbox.tenancy=shared, " +
				"or set outbox.enabled=false")
		}
	}

	if m.sharedLedger() {
		return m.checkSharedLedgerBroker()
	}
	return m.checkPerTenantLedgerBroker()
}

// checkPerTenantLedgerBroker refuses a per-tenant ledger whose messaging the Resource plan
// found unavailable (ModuleDeps.MessagingConfigured false): every resolve the relay makes
// would fail, advancing each pending event's retry_count on every poll without ever
// delivering (issue #366). The flag carries the answer of the store serving the keys
// (Options.ResourceSource, or the built-in one over the root blocks), not root config
// (ADR-128). The text follows where messaging resolves: per tenant under multi-tenant
// messaging.tenancy: per-tenant, otherwise on the control-plane key "".
func (m *Module) checkPerTenantLedgerBroker() error {
	if m.messagingConfigured {
		return nil
	}
	if m.config != nil && m.config.Multitenant.Enabled && m.config.Messaging.Tenancy != config.TenancyShared {
		return errors.New("outbox: messaging is not configured but outbox.enabled=true: under messaging.tenancy: per-tenant " +
			"no tenant resolves a broker (ModuleDeps.MessagingConfigured is false; a hand-built ModuleDeps must set it); " +
			"set multitenant.tenants.<id>.messaging.url for each tenant or set outbox.enabled=false")
	}
	return errors.New("outbox: messaging is not configured but outbox.enabled=true: the control-plane key \"\" holds no broker " +
		"(ModuleDeps.MessagingConfigured is false; a hand-built ModuleDeps must set it); set messaging.broker.url " +
		"(or env MESSAGING_BROKER_URL), have the custom resource source answer \"\" with a broker, or set outbox.enabled=false")
}

// checkSharedLedgerBroker refuses a shared ledger when the Resource plan found the
// control-plane key "" holding no broker (ModuleDeps.ControlPlaneMessagingAbsent): the shared
// relay publishes on "" whatever messaging.tenancy says, so every publish would fail. The
// store serving "" decides, not root config or source.type (ADR-128). Never reads
// MessagingConfigured, which speaks for deps.Messaging, not the shared resolver.
func (m *Module) checkSharedLedgerBroker() error {
	if m.controlPlaneMessagingAbsent {
		return errors.New("outbox: tenancy=shared publishes on the control-plane key \"\", which holds no broker " +
			"(ModuleDeps.ControlPlaneMessagingAbsent is true); set the root messaging.broker.url (or env MESSAGING_BROKER_URL), " +
			"have the custom resource source answer \"\" with a broker, or set outbox.enabled=false")
	}
	return nil
}

// startupDatabaseCheckApplies reports whether Init can statically resolve the
// "" key; see tenantstore.StartupCheckApplies for the predicate and its
// exemptions (shared with inbox so it cannot drift between the two).
func (m *Module) startupDatabaseCheckApplies() bool {
	return tenantstore.StartupCheckApplies(m.config, m.sharedLedger())
}

// verifyStartupDatabase fails Init when the enabled outbox cannot possibly
// relay: no database configured, database unreachable, or outbox table
// missing/unusable. FetchPending(…, 1) is the probe: the exact read the relay
// performs every poll, side-effect free.
func (m *Module) verifyStartupDatabase() error {
	ctx, cancel, db, err := tenantstore.StartupDatabase(context.Background(), m.config, "outbox", m.getDB)
	defer cancel()
	if err != nil {
		return err
	}

	store, err := m.ensureStoreInitialized(ctx)
	if err != nil {
		return err // already "outbox: …"-prefixed by the tenantstore cache
	}
	if _, err := store.FetchPending(ctx, db, 1); err != nil {
		return tenantstore.ProbeFailureError("outbox", m.cfg.TableName, "outbox.autocreatetable", err)
	}
	return nil
}

// validatePublishTimeout fails fast when outbox.publishtimeout is shorter than the broker
// confirmation wait (messaging.reconnect.connectiontimeout). A shorter timeout would truncate
// EVERY legitimate confirmation into a connectivity failure: the broker actually receives and
// routes the message, but the relay never marks it published and re-publishes it on every
// cycle — an unbounded duplicate-delivery loop. That is severe enough to reject at startup
// (Fail Fast) rather than emit a warning an operator might miss.
//
// It also requires publishtimeout >= messaging.reconnect.readytimeout: a shorter value makes
// the per-record deadline expire INSIDE the client's readiness pre-flight, so a not-ready
// broker surfaces as context.DeadlineExceeded instead of ErrNotConnected — which silently
// defeats the relay's mid-batch broker-drop detection (shipBrokerDown never fires) and
// reintroduces the serial per-record stall it exists to cap.
//
// It also requires publishtimeout >= messaging.reconnect.resenddelay unless
// maxpublishattempts is 1 (no retry wait to expire inside).
func (m *Module) validatePublishTimeout() error {
	if m.config == nil {
		return nil
	}
	ct := m.config.Messaging.Reconnect.ConnectionTimeout
	if ct > 0 && m.cfg.PublishTimeout < ct {
		return fmt.Errorf("outbox: publishtimeout (%s) must be >= messaging.reconnect.connectiontimeout (%s); "+
			"a shorter value truncates every publish confirmation into a false failure (duplicate-delivery loop)",
			m.cfg.PublishTimeout, ct)
	}
	rt := m.config.Messaging.Reconnect.ReadyTimeout
	if rt > 0 && m.cfg.PublishTimeout < rt {
		return fmt.Errorf("outbox: publishtimeout (%s) must be >= messaging.reconnect.readytimeout (%s); "+
			"a shorter value expires inside the readiness pre-flight and defeats the relay's mid-batch broker-drop detection",
			m.cfg.PublishTimeout, rt)
	}
	// resenddelay only matters when the publish loop can retry: with
	// maxpublishattempts == 1 the attempt ceiling fires before any wait
	// (messaging/amqp_client.go: publishRetryEpilogue), so a no-retry setup is exempt.
	rd := m.config.Messaging.Reconnect.ResendDelay
	if rd > 0 && m.config.Messaging.Reconnect.MaxPublishAttempts != 1 && m.cfg.PublishTimeout < rd {
		return fmt.Errorf("outbox: publishtimeout (%s) must be >= messaging.reconnect.resenddelay (%s); "+
			"a shorter value expires inside a single publish-retry wait, so each retryable event burns its whole timeout delivering nothing",
			m.cfg.PublishTimeout, rd)
	}
	return nil
}

// validateDefaultExchange fails fast when outbox.defaultexchange cannot fit the AMQP
// shortstr the basic.publish frame carries it in: every event that falls back to it
// would be persisted and then refused by the relay on every cycle until MaxRetries
// parks it, so the misconfiguration is rejected at startup instead. It runs the
// messaging publish rule rather than restating the ceiling, and the error names the
// config KEY and the byte length — never the value, which reaches logs and spans.
func (m *Module) validateDefaultExchange() error {
	if err := messaging.ValidatePublishDestination(m.cfg.DefaultExchange, "", nil); err != nil {
		return fmt.Errorf("outbox: outbox.defaultexchange is invalid: %w", err)
	}
	return nil
}

// ensureStoreInitialized returns the store for the tenant in ctx, creating it
// (and, if configured, its table) on first use for that tenant. Lazy because
// the vendor is only known once a connection exists; per-tenant because each
// tenant has its own DB (and possibly its own vendor).
func (m *Module) ensureStoreInitialized(ctx context.Context) (Store, error) {
	return m.stores.Get(ctx, &tenantstore.Deps[Store]{
		Name:            "outbox",
		TableName:       m.cfg.TableName,
		AutoCreateTable: m.cfg.AutoCreateTable,
		Logger:          m.logger,
		GetDB:           m.getDB,
		NewPostgres:     NewPostgresStore,
		NewOracle:       NewOracleStore,
		WarnMsg:         "Outbox table creation failed (may already exist)",
		SingleKey:       m.sharedLedger(),
	})
}

// OutboxPublisher implements app.OutboxProvider — returns the Publisher for ModuleDeps wiring.
func (m *Module) OutboxPublisher() app.OutboxPublisher {
	return m.publisher
}

// RegisterJobs implements app.JobProvider.
// Registers the relay and cleanup jobs with the scheduler.
func (m *Module) RegisterJobs(registrar app.JobRegistrar) error {
	if !m.cfg.Enabled {
		return nil
	}

	tenants := m.config.PerTenantJobKeys()
	if m.sharedLedger() {
		tenants = []string{""} // single control-plane pass; no fan-out
	}

	relay := newRelay(&lazyStore{module: m}, &m.cfg, m.getDB, m.config.Messaging.Reconnect.ReadyTimeout, tenants, map[string]shipper{
		LaneAMQP: newAMQPShipper(m.getMsg),
		LaneStream: newStreamShipper(func(name string) (streamPublisher, bool) {
			p, ok := m.streamPublishers[name]
			return p, ok
		}),
	})

	counters, tenantAttr, dropReason := relayCounters(tenants, relay.laneOrder)
	relay.tenantAttr = tenantAttr
	if dropReason != "" {
		m.logger.Warn().Str("reason", dropReason).Msg("Outbox relay counts outbox.relay.cycles without a tenant attribute")
	}
	m.relay = relay

	if err := registrar.FixedRate("outbox-relay", scheduler.Windowed(relay.Run, counters...), m.cfg.PollInterval); err != nil {
		return fmt.Errorf("outbox: failed to register relay job: %w", err)
	}

	// Register cleanup job. RetentionPeriod is always positive after applyDefaults,
	// so this always registers when the module is enabled.
	cleanup := &Cleanup{
		store:           &lazyStore{module: m},
		retentionPeriod: m.cfg.RetentionPeriod,
		getDB:           m.getDB,
		tenants:         tenants,
	}

	cleanupTime := time.Date(0, 1, 1, 4, 0, 0, 0, time.Local)
	if err := registrar.DailyAt("outbox-cleanup", cleanup, cleanupTime); err != nil {
		return fmt.Errorf("outbox: failed to register cleanup job: %w", err)
	}

	m.logger.Info().
		Dur("pollInterval", m.cfg.PollInterval).
		Dur("retentionPeriod", m.cfg.RetentionPeriod).
		Msg("Outbox relay and cleanup jobs registered")

	return nil
}

// Shutdown implements app.Module.
func (m *Module) Shutdown() error {
	m.logger.Info().Msg("Outbox module shut down")
	return nil
}

// lazyPublisher wraps app.OutboxPublisher to resolve the tenant's store on
// every call. No caching: a cached publisher would pin the first caller's
// tenant store (and dialect) for the life of the process.
type lazyPublisher struct {
	module *Module
}

// sharedTx marks a transaction as originated by RunInSharedTx, i.e. begun on
// the same control-plane DB the relay polls. Publish requires it in shared
// tenancy so ledger rows can never land in a database the relay does not read.
type sharedTx struct {
	dbtypes.Tx
}

// RunInSharedTx begins a transaction on the shared (control-plane) database,
// runs fn with it, and commits/rolls back (database.WithTx semantics). In
// shared tenancy ALL business+outbox writes must go through it; it errors in
// per-tenant tenancy. Exposed to applications via the app.SharedTxRunner
// assertion on deps.Outbox.
func (p *lazyPublisher) RunInSharedTx(ctx context.Context, fn func(ctx context.Context, tx dbtypes.Tx) error) error {
	if !p.module.sharedLedger() {
		return errors.New("outbox: RunInSharedTx requires outbox.tenancy=shared")
	}
	db, err := p.module.getDB(ctx)
	if err != nil {
		return fmt.Errorf("outbox: shared database unavailable: %w", err)
	}
	return database.WithTx(ctx, db, func(ctx context.Context, tx dbtypes.Tx) error {
		return fn(ctx, &sharedTx{Tx: tx})
	})
}

func (p *lazyPublisher) Publish(ctx context.Context, tx dbtypes.Tx, event *app.OutboxEvent) (string, error) {
	if p.module.sharedLedger() {
		if _, ok := tx.(*sharedTx); !ok {
			return "", errors.New("outbox: tenancy=shared requires the transaction to originate from " +
				"RunInSharedTx (deps.Outbox); a foreign transaction may target a database the relay never polls, " +
				"and its events would be silently lost")
		}
	}
	store, err := p.module.ensureStoreInitialized(ctx)
	if err != nil {
		return "", err
	}
	return newPublisher(store, p.module.cfg.DefaultExchange, p.module.cfg.SuperStreams).Publish(ctx, tx, event)
}

// streamPublisher is the slice of *streams.Publisher the relay needs, kept unexported so
// the outbox's stream leg can be faked without a broker.
type streamPublisher interface {
	Publish(ctx context.Context, msg *streams.PublishMessage) error
	// Ready reports whether the producer is carrying messages, so the stream lane's
	// adapter can hold back an unusable target without paying the publish bound.
	Ready() bool
	// Closed reports whether the producer was closed. The shutdown window makes this
	// distinct from an unready one: stopSlots closes the stream publishers BEFORE the
	// scheduler cancels the relay's job context, so a row that meets a closed producer
	// met a shutdown, not a failure, and nothing about it may be written.
	Closed() bool
}

// DeclareStreams registers one publisher per configured super stream, satisfying
// streams.StreamDeclarer. It is a no-op for a disabled outbox or one with no targets, so a
// deployment that never mentions superstreams declares nothing.
func (m *Module) DeclareStreams(decls *streams.Declarations) {
	if !m.cfg.Enabled || len(m.cfg.SuperStreams) == 0 {
		return
	}
	m.streamPublishers = make(map[string]streamPublisher, len(m.cfg.SuperStreams))
	for _, name := range m.cfg.SuperStreams {
		m.streamPublishers[name] = decls.DeclareSuperStreamPublisher(&streams.SuperStreamPublisherOptions{
			SuperStream: name,
		})
	}
}

// lazyStore wraps Store to lazily initialize via the module.
// Used by relay and cleanup jobs that start after Init().
type lazyStore struct {
	module *Module
}

func (s *lazyStore) Insert(ctx context.Context, tx dbtypes.Tx, record *Record) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return store.Insert(ctx, tx, record)
}

// insertIfAbsent forwards a keyed insert to the tenant's store, which the publisher
// reaches only through this wrapper.
func (s *lazyStore) insertIfAbsent(ctx context.Context, tx dbtypes.Tx, record *Record) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return insertKeyed(ctx, store, tx, record)
}

func (s *lazyStore) FetchPending(ctx context.Context, db dbtypes.Interface, batchSize int) ([]Record, error) {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return nil, err
	}
	return store.FetchPending(ctx, db, batchSize)
}

func (s *lazyStore) MarkPublished(ctx context.Context, db dbtypes.Interface, eventID string) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return store.MarkPublished(ctx, db, eventID)
}

func (s *lazyStore) MarkFailed(ctx context.Context, db dbtypes.Interface, eventID, errMsg string) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return store.MarkFailed(ctx, db, eventID, errMsg)
}

func (s *lazyStore) MarkDeadLettered(ctx context.Context, db dbtypes.Interface, eventID, errMsg string) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return store.MarkDeadLettered(ctx, db, eventID, errMsg)
}

func (s *lazyStore) DeletePublished(ctx context.Context, db dbtypes.Interface, before time.Time) (int64, error) {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return 0, err
	}
	return store.DeletePublished(ctx, db, before)
}

func (s *lazyStore) Lead(ctx context.Context, db dbtypes.Interface) (Leadership, error) {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return nil, err
	}
	return store.Lead(ctx, db)
}

func (s *lazyStore) CreateTable(ctx context.Context, db dbtypes.Interface) error {
	store, err := s.module.ensureStoreInitialized(ctx)
	if err != nil {
		return err
	}
	return store.CreateTable(ctx, db)
}

// Compile-time guards.
//
// The SetSharedResolvers guard pins its exact signature: the app-side duck-type
// (app.sharedResolverSetter) matches structurally, so an accidental local signature
// edit would otherwise silently stop injection instead of failing to compile.
// dbtypes.Interface and database.Interface are the same type via the
// database/interface.go alias, so this guard matches app's assertion exactly.
var (
	_ interface {
		SetSharedResolvers(
			func(context.Context) (dbtypes.Interface, error),
			func(context.Context) (messaging.AMQPClient, error),
		)
	} = (*Module)(nil)
	_ app.SharedTxRunner = (*lazyPublisher)(nil)
	// The registry detects StreamDeclarer by duck-typing, so a signature drift here would
	// silently stop the outbox declaring its publishers rather than fail the build.
	_ streams.StreamDeclarer = (*Module)(nil)
)
