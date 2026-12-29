package app

import (
	"context"
	"crypto/rsa"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/cache"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/internal/sysroute"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/server"
)

// Module defines the core interface that all application modules must implement.
// It provides hooks for initialization and cleanup. Route registration and messaging
// declaration are optional — implement RouteRegisterer and/or MessagingDeclarer
// only if your module needs them.
type Module interface {
	Name() string
	Init(deps *ModuleDeps) error
	Shutdown() error
}

// RouteRegisterer is an optional interface that modules can implement to register HTTP routes.
// Modules that implement this interface will have RegisterRoutes called automatically
// during application startup.
type RouteRegisterer interface {
	RegisterRoutes(hr *server.HandlerRegistry, r server.RouteRegistrar)
}

// systemRouteRegisterer is the framework seam through which a framework module registers its
// system routes. RegisterSystemRoutes receives the sys listener's module registrar when the
// server has that listener enabled, else the registrar RegisterRoutes receives. It runs right
// after the module's RegisterRoutes, inside the same route-attribution span. Its sysroute.Token
// parameter keeps the seam inside this module: a consumer module cannot import internal/, so no
// method of its own is taken for the seam by accident, and only this module mints the token the
// call carries.
type systemRouteRegisterer interface {
	RegisterSystemRoutes(_ sysroute.Token, hr *server.HandlerRegistry, r server.RouteRegistrar)
}

// MessagingDeclarer is an optional interface that modules can implement to declare
// AMQP exchanges, queues, bindings, publishers, and consumers.
// Modules that implement this interface will have DeclareMessaging called automatically
// during application startup.
//
// Detection is a runtime type assertion, so a drifted method name or signature is a
// silent no-op: the module is skipped, contributes no collection log line, and startup
// still succeeds. Pin the implementation at compile time with
//
//	var _ app.MessagingDeclarer = (*Module)(nil)
//
// which turns that drift into a build failure.
//
// The startup line naming the module and what it declared is emitted after
// DeclareMessaging returns, so a declarer that panics or blocks leaves no line of
// its own — the last module named in the log is the one before it.
type MessagingDeclarer interface {
	DeclareMessaging(decls *messaging.Declarations)
}

// Stream declarations live on messaging/streams.StreamDeclarer — app no longer
// names that type so a core-only consumer does not pull the stream client (ADR-091).

// GlobalMiddlewareRegisterer is an optional interface that modules can implement to
// contribute middleware to the root request chain. It runs once per request after tenant
// resolution, before handlers, and cannot be skipped per-route. Startup refuses a binary
// that installs one beside a tenant-owned route family (ADR-164,
// server.ErrTenantFamilyWithGlobalMiddleware).
type GlobalMiddlewareRegisterer interface {
	GlobalMiddleware() []server.MiddlewareFunc
}

// DatabaseRequirer is an optional interface that modules can implement to declare
// that they cannot function without a database. Registration fails — and startup
// therefore aborts — when a module requires a database and none is configured.
//
// This exists because an empty database: block carries no intent: it is byte-identical
// whether the service is deliberately database-free or its configuration failed to
// reach the process (a dropped secret mount). No amount of config inspection separates
// those, so the module supplies the missing fact. "None is configured" is the Resource
// plan's verdict (ADR-127): the database resolves on the control-plane key "" and the
// store serving "" answered not_configured for it at build. Multi-tenancy, where the
// database resolves per tenant, and a dynamic store, whose "" is knowable only at
// runtime, never abort.
//
// Implementing the interface is not itself the declaration: RequiresDatabase may
// return false, so a module can gate the requirement on its own construction-time
// config (e.g. a module that only touches the database when a feature is enabled).
type DatabaseRequirer interface {
	RequiresDatabase() bool
}

// JobRegistrar defines the interface for scheduling jobs.
// This interface is defined here to avoid circular imports between app and scheduler packages.
// The scheduler package implements this interface via its Module type.
type JobRegistrar interface {
	// FixedRate schedules a job to run every interval duration
	FixedRate(jobID string, job any, interval time.Duration) error

	// DailyAt schedules a job to run daily at the given wall-clock time,
	// interpreted in the scheduler's configured timezone (scheduler.timezone, default UTC).
	DailyAt(jobID string, job any, localTime time.Time) error

	// WeeklyAt schedules a job to run weekly on the given day and wall-clock
	// time, interpreted in the scheduler's configured timezone.
	WeeklyAt(jobID string, job any, dayOfWeek time.Weekday, localTime time.Time) error

	// HourlyAt schedules a job to run hourly at the specified minute, within the
	// scheduler's configured timezone (matters only for sub-hour-offset zones).
	HourlyAt(jobID string, job any, minute int) error

	// MonthlyAt schedules a job to run monthly on the given day and wall-clock
	// time, interpreted in the scheduler's configured timezone.
	MonthlyAt(jobID string, job any, dayOfMonth int, localTime time.Time) error
}

// OutboxPublisher defines the interface for writing events to the transactional outbox.
// This interface is defined here to avoid circular imports between app and outbox packages.
// The outbox package implements this interface via an internal publisher
// returned from Module.OutboxPublisher (see OutboxProvider).
//
// Events are written to the outbox table within the caller's database transaction,
// ensuring atomic consistency with business data. A background relay publishes
// them to the message broker after the transaction commits.
type OutboxPublisher interface {
	// Publish writes an event to the outbox table within the given transaction.
	// Returns the event ID (UUID) for correlation and idempotency: a random one, or,
	// when the event carries a DedupKey, the one derived from it. Publishing a keyed
	// event whose row already exists writes nothing, returns the same ID with a nil
	// error, and leaves tx usable, whatever the existing row's status. Two exceptions:
	// under SERIALIZABLE a concurrent duplicate returns an error (retry in a new
	// transaction), and once cleanup has removed the row the event is written again.
	Publish(ctx context.Context, tx dbtypes.Tx, event *OutboxEvent) (string, error)
}

// SharedTxRunner is implemented by the outbox publisher when the deployment
// can use shared-ledger tenancy. In outbox.tenancy=shared, obtain the
// business+ledger transaction from it:
//
//	if r, ok := deps.Outbox.(app.SharedTxRunner); ok {
//	    err = r.RunInSharedTx(ctx, func(ctx context.Context, tx dbtypes.Tx) error { ... })
//	}
type SharedTxRunner interface {
	RunInSharedTx(ctx context.Context, fn func(ctx context.Context, tx dbtypes.Tx) error) error
}

// OutboxEvent represents a domain event to be reliably published via the outbox pattern.
// This type is defined here to avoid circular imports. The outbox package provides
// additional utilities for working with events.
type OutboxEvent struct {
	// EventType identifies the kind of event (e.g., "order.created").
	EventType string

	// AggregateID identifies the entity this event relates to (e.g., "order-123").
	AggregateID string

	// Payload is the event data. If []byte, stored as-is. Otherwise, JSON-marshaled.
	Payload any

	// Headers are optional AMQP headers propagated to the published message.
	Headers map[string]any

	// Exchange is the target AMQP exchange. If empty, uses the default from outbox config.
	Exchange string

	// RoutingKey overrides the default routing key. If empty, uses EventType.
	RoutingKey string

	// Stream targets a super stream on the native streams lane instead of an exchange;
	// the partition key is the tenant stamp from ctx (a tenant is required), and
	// Exchange and RoutingKey must be empty. The name must be listed in
	// outbox.superstreams.
	Stream string

	// DedupKey, when set, makes publishing idempotent. The event ID becomes a UUID
	// derived from the tenant, EventType, the destination the event is sent to (the
	// exchange and routing key after defaults, or the stream) and this key, so two
	// events are the same when all four match. Publishing the same event again writes
	// nothing and returns the first ID: the first payload and headers win, and a
	// dead-lettered row stays dead-lettered. AggregateID and the producing service are
	// not part of the identity: a key must name one event, so one input that yields
	// several events of a type to one destination needs a key per event, and services
	// sharing an event type and destination must not reuse each other's keys (prefix
	// the key with the service name). Any string is accepted. It is never stored,
	// sent or logged as written, but every consumer receives the ID, and a guessable
	// key can be recovered from it by trying candidates, so it must not hold a secret,
	// a card number or other personal data. Empty keeps the random ID.
	DedupKey string
}

// OutboxProvider is an optional interface that modules can implement to provide
// an OutboxPublisher for dependency injection into other modules.
// When a module implements this interface, the ModuleRegistry automatically
// wires its OutboxPublisher into ModuleDeps.Outbox.
//
// This follows the same pattern as JobRegistrar for the scheduler module.
type OutboxProvider interface {
	OutboxPublisher() OutboxPublisher
}

// InboxProcessor runs a handler exactly once per event id, recording the id in a
// durable, tenant-aware ledger atomically with the handler's writes. It is the
// consumer-side complement to the transactional outbox. Defined here to avoid an
// app<->inbox import cycle; the inbox package implements it, and the key's type
// makes app import messaging.
type InboxProcessor interface {
	// ProcessOnce runs fn inside a transaction exactly once per key. A
	// redelivery of an already-processed key short-circuits (fn is not run) and
	// returns nil. The tenant is resolved from ctx. Take key from
	// messaging.Metadata.DedupKey, or build one with messaging.WireDedupKey.
	//
	// Deduplication is per service, not per consumer: two consumers in one
	// service that receive the same event id (fan-out to two queues) collide on
	// the (tenant, key) row, so only the first runs fn and the other is skipped
	// and acknowledged (#1362). For a wire key, compose a per-consumer id with
	// messaging.WireDedupKey("<consumer>_" + id), still within [A-Za-z0-9_-] and
	// at most 128 bytes. A sealed key has no safe workaround: rebuilding it as a
	// wire key (for example from its jti) reopens the shared-ledger suppression
	// that ADR-097 section 4 closes.
	ProcessOnce(ctx context.Context, key messaging.DedupKey, fn func(ctx context.Context, tx dbtypes.Tx) error) error
}

// InboxProvider is an optional interface that modules can implement to provide an
// InboxProcessor for dependency injection into other modules.
// When a module implements this interface, the ModuleRegistry automatically wires
// its InboxProcessor into ModuleDeps.Inbox.
type InboxProvider interface {
	InboxProcessor() InboxProcessor
}

// KeyStore provides access to named RSA key pairs loaded at startup.
// Keys are loaded from DER files or base64-encoded values during module initialization.
// All methods are safe for concurrent use (the store is read-only after init).
// An implementation must not return key material alongside an error: on the error path the
// returned key or secret is nil.
// This interface is defined here to avoid circular imports between app and keystore packages.
type KeyStore interface {
	// PublicKey returns the parsed RSA public key for the given certificate name.
	// Returns an error if the name is not configured.
	PublicKey(name string) (*rsa.PublicKey, error)

	// PrivateKey returns the parsed RSA private key for the given certificate name.
	// Returns an error if the name is not configured or no private key was provided.
	PrivateKey(name string) (*rsa.PrivateKey, error)

	// Secret returns a defensive copy of the raw symmetric key material for the
	// given name (HMAC/CMAC key, HKDF input). The caller owns the returned slice
	// and may zeroize it after use. Returns an error if the name is not
	// configured or the entry holds an RSA pair rather than a secret.
	Secret(name string) ([]byte, error)
}

// KeyStoreProvider is an optional interface that modules can implement to provide
// a KeyStore for dependency injection into other modules.
// When a module implements this interface, the ModuleRegistry automatically
// wires its KeyStore into ModuleDeps.KeyStore.
type KeyStoreProvider interface {
	KeyStore() KeyStore
}

// JobProvider is an optional interface that modules can implement to register scheduled jobs.
// Modules implementing this interface will have RegisterJobs() called automatically after
// all module Init() methods have completed, making module registration order irrelevant.
//
// Example:
//
//	type JobsModule struct{}
//
//	func (m *JobsModule) RegisterJobs(reg JobRegistrar) error {
//	    reg.FixedRate("cleanup", &CleanupJob{}, 30*time.Minute)
//	    reg.DailyAt("report", &ReportJob{}, scheduler.ParseTime("03:00"))
//	    return nil
//	}
//
// The scheduler parameter is guaranteed to be non-nil when this method is called.
// If no scheduler module is registered, this method will not be called.
type JobProvider interface {
	RegisterJobs(JobRegistrar) error
}

// ModuleDeps contains the dependencies that are injected into each module.
// It provides access to core services like database, logging, messaging, caching, observability, and job scheduling.
//
// Every module receives the same ModuleDeps and the same Config, and must only read them: a
// module that changes a field, or anything reachable from Config, in Init or in a later startup
// callback fails startup (ADR-205). The func fields are not checked, but the same rule holds for
// them.
type ModuleDeps struct {
	Logger logger.Logger
	Config *config.Config

	// Tracer provides distributed tracing capabilities.
	// Creates spans for tracking operations across services.
	// This is a no-op tracer if observability is disabled.
	Tracer trace.Tracer

	// MeterProvider provides metrics collection capabilities.
	// Use this to create custom meters for application-specific metrics.
	// This is a no-op provider if observability is disabled.
	MeterProvider metric.MeterProvider

	// Scheduler provides job scheduling capabilities.
	// Modules can register jobs using methods like FixedRate, DailyAt, WeeklyAt, etc.
	// This field is nil if no scheduler module is registered.
	// Example: deps.Scheduler.DailyAt("cleanup-job", &CleanupJob{}, time.Date(0, 0, 0, 3, 0, 0, 0, time.Local))
	Scheduler JobRegistrar

	// Outbox provides transactional event publishing.
	// Events are written to the outbox table atomically with business data,
	// then reliably delivered to the message broker by a background relay.
	// This field is nil if no outbox module is registered or outbox.enabled is false.
	// Example: deps.Outbox.Publish(ctx, tx, &app.OutboxEvent{EventType: "order.created", ...})
	Outbox OutboxPublisher

	// Inbox provides durable consumer-side idempotency (exactly-once processing).
	// ProcessOnce records the event id in a ledger atomically with the handler's writes.
	// This field is nil if no inbox module is registered or inbox.enabled is false.
	// Example: key, err := meta.DedupKey(); deps.Inbox.ProcessOnce(ctx, key, func(ctx, tx) error { ... })
	Inbox InboxProcessor

	// KeyStore provides access to named RSA key pairs for encryption/signing.
	// Keys are loaded at startup from DER files or base64-encoded values.
	// This field is nil if no KeyStoreModule is registered or no keys are configured.
	// Example: key, err := deps.KeyStore.PrivateKey("signing")
	KeyStore KeyStore

	// DB returns a database interface for the current context.
	// In single-tenant mode, returns the global database instance.
	// In multi-tenant mode, resolves tenant from context and returns tenant-specific database.
	// Never nil; absence comes back as a config.IsNotConfigured error — see DBConfigured.
	DB func(_ context.Context) (database.Interface, error)

	// DBByName returns a named database interface for explicit database selection.
	// Use this when working with multiple databases in single-tenant mode.
	// The name must match a key in the 'databases:' config section.
	// Example: db, err := deps.DBByName(ctx, "legacy") for databases.legacy config.
	// Named databases are shared across all tenants in multi-tenant mode.
	// Never nil; a named database's presence is per name and is reported by this
	// accessor's error. DBConfigured speaks for DB only — a deployment with no root
	// database: block and a databases: section reads false there while this resolves.
	DBByName func(ctx context.Context, name string) (database.Interface, error)

	// Messaging returns a messaging client for the current context.
	// In single-tenant mode, returns the global messaging client.
	// In multi-tenant mode, resolves tenant from context and returns tenant-specific client.
	// Never nil; absence comes back as a config.IsNotConfigured error — see MessagingConfigured.
	Messaging func(_ context.Context) (messaging.AMQPClient, error)

	// Cache returns a cache instance for the current context.
	// In single-tenant mode, returns the global cache instance.
	// In multi-tenant mode, resolves tenant from context and returns tenant-specific cache.
	// Never nil; `if deps.Cache == nil` is dead code. Detect absence on the error,
	// or read CacheConfigured when you only need to know:
	//
	//	c, err := deps.Cache(ctx)
	//	if config.IsNotConfigured(err) { /* run without a cache */ }
	Cache func(_ context.Context) (cache.Cache, error)

	// DBConfigured, MessagingConfigured and CacheConfigured answer "is this kind
	// configured?" for DB, Messaging and Cache without a resolve (DBByName is per name,
	// see above). The three accessors are never nil — with nothing configured each is a
	// function whose every call returns an error satisfying config.IsNotConfigured
	// (Scheduler, Outbox, Inbox and KeyStore differ: they are nil when absent).
	//
	// A flag is false when the kind resolves on the control-plane key "" and "" is known
	// absent: the store serving "" (Options.ResourceSource, or the built-in one over the
	// root blocks) answered not_configured for it at build (ADR-127). MessagingConfigured
	// is also false under messaging.tenancy: per-tenant on the built-in store when static
	// tenants exist and none sets messaging.url (ADR-128). False is definitive: every call
	// would fail — with IsNotConfigured on "", and per tenant with the store's config_missing
	// or ErrNoTenantInContext, which fail IsNotConfigured. True means "" was served at build,
	// or a CacheConnector dials the cache, or the answer is per key at runtime — the kind
	// resolves per tenant (the database and cache under multi-tenancy, messaging under
	// messaging.tenancy: per-tenant) or the store is dynamic. A true flag can still hide a
	// kind no tenant holds: a caller store's tenants, which the plan cannot enumerate; no
	// static tenants under messaging.tenancy: per-tenant; tenant messaging.url values that
	// are all whitespace; and the cache under multi-tenancy. So a true flag never replaces
	// the accessor's error path; it only spares a throwaway resolve when the answer is
	// already no.
	// Framework readers: a per-tenant-ledger outbox refuses Init when MessagingConfigured
	// is false (ADR-128), so a hand-built ModuleDeps handed to it must set the flag.
	DBConfigured        bool
	MessagingConfigured bool
	CacheConfigured     bool

	// ControlPlaneMessagingAbsent reports that the control-plane key "" is known to hold no
	// messaging: the store serving "" (Options.ResourceSource, or the built-in one over the
	// root blocks) answered not_configured for its broker at build. It speaks for "" only,
	// whatever messaging.tenancy says, so under messaging.tenancy: per-tenant it can read true
	// while MessagingConfigured also reads true. The zero value is lenient: false means "not
	// known absent" — "" was served, the store is dynamic, or the ModuleDeps was hand-built.
	// Framework readers: a shared-ledger outbox (outbox.tenancy: shared) refuses Init when it
	// is true, because its relay publishes on "" (ADR-128).
	ControlPlaneMessagingAbsent bool
}
