package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/amqpurl"
	"github.com/gaborage/go-bricks/internal/credurl"
	"github.com/gaborage/go-bricks/internal/resourcepool"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// BrokerURLProvider provides per-key AMQP configurations.
// This interface abstracts where tenant-specific messaging configs come from.
// The manager calls it concurrently for different keys, so it must be safe for concurrent use.
type BrokerURLProvider interface {
	// BrokerURL returns the AMQP broker URL for the given key.
	// For single-tenant apps, key will be "". For multi-tenant, key will be the tenant ID.
	BrokerURL(ctx context.Context, key string) (string, error)
}

// ClientFactory creates AMQP clients from URLs. The manager calls it concurrently for
// different keys, so it must be safe for concurrent use.
type ClientFactory func(string, logger.Logger) AMQPClient

// ReleaseFunc releases a lease obtained from Publisher. Callers must invoke it (typically
// deferred) when finished with the publisher for the current unit of work. It is idempotent.
// Release does NOT close the shared publisher; it signals this borrower is done, so a
// publisher evicted while leased is closed only once its last lease is released. See ADR-032.
type ReleaseFunc func()

// ErrManagerClosed is returned by Manager's EnsureConsumers and Publisher methods once
// Close has been called, rather than resurrecting a consumer or publisher on a shut-down
// manager (backlog F22). Publisher additionally returns it from a zero-value Manager that
// was never built via NewMessagingManager. Callers can use errors.Is(err, ErrManagerClosed)
// to distinguish "manager is gone" from a per-key failure and decide whether to abort or
// fall back to a non-messaging path.
var ErrManagerClosed = errors.New("messaging: manager closed")

// Manager manages AMQP clients by string keys with different lifecycle strategies.
// Publishers are cached with idle eviction (can be recreated easily).
// Consumers are long-lived (must stay alive to receive messages).
// The manager is key-agnostic - it doesn't know about tenants, just manages named clients.
//
// The publisher side is a thin adapter over internal/resourcepool.Pool, which owns the
// ADR-032 lease/evict/close protocol (seed leases, LRU eviction, idle cleanup, and the
// closed-pool guard). The manager keeps only the AMQP-specific client creation. The consumer
// side is long-lived and managed directly (not pool-shaped).
type Manager struct {
	logger         logger.Logger
	resourceSource BrokerURLProvider
	clientFactory  ClientFactory // Injected for testability

	// Publishers (evictable) — the resourcepool owns lease/LRU/idle-cleanup bookkeeping.
	pubPool *resourcepool.Pool[AMQPClient]

	// Consumers (long-lived). consMu guards the three maps and is never held across
	// broker I/O: a setup pass takes it to begin and to install, and runs in between
	// under its key's singleflight slot alone. Lock order is consMu before Registry.mu;
	// a pass's own registry holds its mu across declares, which no consMu holder can
	// wait on because the registry is unreachable from the map until it is installed.
	consMu        sync.RWMutex
	consumers     map[string]*consumerEntry
	replayedHashs map[string]uint64 // Tracks declaration hashes to prevent duplicate replay
	setups        map[string]*consumerSetup

	// closed flips to true the moment Close begins, mirroring resourcepool.Pool's flag
	// (the publisher side gets its closed state from the pool; the consumer side has no
	// pool to ask). It is atomic rather than consMu-guarded because Close sets it before
	// the publisher teardown, ahead of the point where it takes consMu.
	closed atomic.Bool

	// Singleflight for concurrent consumer initialization
	sfg singleflight.Group
	// tenantStamps is ManagerOptions.TenantStamps, handed to every registry this
	// manager builds so the consume side knows whether a delivery's tenant stamp
	// is the authority for the handler's tenant.
	tenantStamps bool
	// consumerResubscribeDelay is ManagerOptions.ConsumerResubscribeDelay; zero leaves
	// each registry on its own default.
	consumerResubscribeDelay time.Duration
}

// consumerEntry represents a long-lived consumer
type consumerEntry struct {
	client   AMQPClient
	registry *Registry
	started  bool
	key      string
}

// consumerSetup is one key's setup pass in flight. The pass is registered so a
// StopConsumers or Close that lands during it can reach consumers no map holds yet.
type consumerSetup struct {
	stop context.CancelFunc
	done chan struct{} // closed once the pass has installed its consumers or rolled back
}

// ManagerOptions configures the Manager
type ManagerOptions struct {
	MaxPublishers int           // Maximum number of publisher clients to keep cached
	IdleTTL       time.Duration // Time after which idle publishers are evicted
	// CleanupInterval is how often the idle-publisher sweep runs; <=0 uses the documented
	// 2-minute default. The manager starts that sweep itself at construction (ADR-067).
	CleanupInterval time.Duration
	// ConnectionTimeout is the per-publish broker confirmation timeout applied to
	// clients created by the default factory. Zero leaves the client default (30s).
	ConnectionTimeout time.Duration
	// MaxPublishAttempts bounds the per-publish retry loop for clients created by the
	// default factory. Zero (or negative) leaves the client default (5).
	MaxPublishAttempts int
	// ReadyTimeout bounds the pre-flight readiness wait for clients created by the
	// default factory. Zero (or negative) leaves the client default (5s).
	ReadyTimeout time.Duration
	// PublishTimeout is the aggregate per-publish bound (messaging.publishtimeout)
	// applied to clients created by the default factory: the readiness pre-flight
	// plus the whole retry loop run under it, layered under any tighter caller
	// deadline. Zero (or negative) leaves the publish unbounded.
	PublishTimeout time.Duration
	// Reconnect delays for clients created by the default factory. Zero (or negative)
	// leaves the client defaults (5s/60s/2s/5s). See the WithReconnect*/WithResendDelay
	// option docs for each knob's exact scope (jitter semantics, publish-error-only).
	ReconnectDelay    time.Duration
	ReconnectMaxDelay time.Duration
	ReinitDelay       time.Duration
	ResendDelay       time.Duration
	// AppName is the app.name config value stamped as the AMQP app_id property on every
	// publish by clients created by the default factory (ADR-105). Empty stamps no app_id.
	AppName string
	// ConsumerResubscribeDelay is the backoff floor between a consumer's re-subscribe
	// attempts, applied to every registry this manager builds. Zero (or negative) leaves
	// the registry default (5s), which is what a broker flap should be paced at.
	// Deliberately a Go-only seam with NO config mapping: BuildMessagingOptions never sets
	// it, so no YAML key reaches it. It exists for an embedder — or a test — that drives a
	// re-subscribe streak directly and cannot wait out the default's jittered ladder.
	ConsumerResubscribeDelay time.Duration
	// TenantStamps makes consumers read the tenant stamp off each delivery and seed
	// the handler context with it. True only under multitenant.enabled together with
	// messaging.tenancy: shared — under per-tenant tenancy the replay key is already
	// the tenant, and in single-tenant mode there is none to read.
	TenantStamps bool
}

// NewMessagingManager creates a new messaging manager. The idle-publisher sweep starts here and
// stops in Close, so callers need not drive it (ADR-067); StartCleanup remains available and
// idempotent.
//
//nolint:gocritic // hugeParam: every manager constructor takes its options by value (shipped signature); it runs once at startup
func NewMessagingManager(resourceSource BrokerURLProvider, log logger.Logger, opts ManagerOptions, clientFactory ClientFactory) *Manager {
	if opts.MaxPublishers <= 0 {
		opts.MaxPublishers = 50 // sensible default
	}
	if opts.IdleTTL <= 0 {
		// Interface default for bare callers constructing a manager without the app
		// builder; single-tenant value — a bare caller supplies no deployment-mode
		// signal. The app path always arrives with IdleTTL already stamped by
		// config.Validate (ADR-064).
		opts.IdleTTL = 1 * time.Hour
	}
	if opts.CleanupInterval <= 0 {
		opts.CleanupInterval = config.DefaultPublisherCleanupInterval
	}

	// Default to real client factory if none provided
	if clientFactory == nil {
		clientFactory = func(url string, log logger.Logger) AMQPClient {
			return NewAMQPClient(url, log,
				WithConnectionTimeout(opts.ConnectionTimeout),
				WithMaxPublishAttempts(opts.MaxPublishAttempts),
				WithReadyTimeout(opts.ReadyTimeout),
				WithPublishTimeout(opts.PublishTimeout),
				WithReconnectDelay(opts.ReconnectDelay),
				WithReconnectMaxDelay(opts.ReconnectMaxDelay),
				WithReinitDelay(opts.ReinitDelay),
				WithResendDelay(opts.ResendDelay),
				WithAppName(opts.AppName),
			)
		}
	}

	m := &Manager{
		logger:         log,
		resourceSource: resourceSource,
		clientFactory:  clientFactory,
		// The pool closer surfaces each publisher's raw Close() error; pool.Close() joins them.
		// Unlike the consumer loop below, these are not wrapped with the per-key label — the
		// closer receives only the AMQPClient value, matching the database rewire's deliberate
		// tradeoff: error coverage and the aggregate prefix are preserved, only the
		// per-publisher-key context is dropped. It is also the single retirement hook every
		// path funnels through — LRU eviction, the idle sweep, Manager.Close — which is where
		// the client's redeclare observer is told to stop, before the close rather than after.
		pubPool: resourcepool.New[AMQPClient](opts.MaxPublishers, opts.IdleTTL, func(client AMQPClient) error {
			if publisher, ok := client.(*stampingPublisher); ok && publisher.stopObserver != nil {
				publisher.stopObserver()
			}
			return client.Close()
		}),
		consumers:                make(map[string]*consumerEntry),
		replayedHashs:            make(map[string]uint64),
		setups:                   make(map[string]*consumerSetup),
		tenantStamps:             opts.TenantStamps,
		consumerResubscribeDelay: opts.ConsumerResubscribeDelay,
	}

	resourcepool.WarnIfCleanupIntervalTooLate(log, "messaging.publisher", opts.CleanupInterval, opts.IdleTTL)
	m.pubPool.StartCleanup(opts.CleanupInterval)

	return m
}

// EnsureConsumers creates and starts consumers for the given key using the provided declarations.
// This should be called once per key to set up long-lived consumers.
// Subsequent calls for the same key are idempotent.
//
// Concurrent calls for the same key collapse onto one setup pass, but each caller waits on ITS OWN
// context. DoChan (not Do) is what makes that possible: Do blocks uncancelably, so a caller whose
// budget was already spent still sat through the full setup — bounded by infraSetupTimeout (45s)
// while the realistic caller is a lazy first-touch request carrying a ~5s deadline. Giving up does
// NOT cancel the setup: ensureConsumersInternal runs on a WithoutCancel budget, so it completes and
// installs the consumers for whoever asks next.
//
// One testing caveat: singleflight neither recovers nor forwards a runtime.Goexit from the
// shared call, so a test double that calls t.Fatal or require.* inside the setup path hangs
// every waiter. Use t.Errorf and return, as the repo's httptest handlers do.
func (m *Manager) EnsureConsumers(ctx context.Context, key string, decls *Declarations) error {
	// Nil declarations would nil-deref in Hash() below — on the caller's goroutine, outside the
	// closure's recover. Every current caller already guards decls == nil before calling, but
	// EnsureConsumers is exported, so reject it here too rather than trust every caller to.
	if decls == nil {
		return fmt.Errorf("messaging: nil declarations for key %q", key)
	}
	if m.closed.Load() {
		return ErrManagerClosed
	}
	declHash := decls.Hash()

	// Fast path: an already-replayed key needs no setup pass, so it must not depend on the
	// caller's context at all. Mirrors resourcepool.GetOrCreate's getExisting-before-DoChan.
	// Without it every warm messaging resolution allocates a channel and spawns a goroutine,
	// and a caller whose budget is already spent fails on work that would have been a no-op.
	if m.consumersReplayed(key, declHash) {
		return nil
	}

	// Singleflight prevents concurrent consumer setup for the same key.
	ch := m.sfg.DoChan("consumer:"+key, func() (v any, err error) {
		// A panic must not escape through DoChan: x/sync re-panics on a NEW goroutine once any
		// caller used DoChan (`go panic(e)` in doCall), which no recover — including Echo's
		// middleware.Recover — can catch, so one tenant's bad broker config would kill the
		// process instead of failing one request. Converting it here restores the pre-DoChan
		// blast radius and improves on it: collapsed callers get an error, not a re-raised panic.
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("messaging: panic during consumer setup for key %q (type: %T)", key, r)
			}
		}()
		return nil, m.ensureConsumersInternal(ctx, key, decls, declHash)
	})

	select {
	case res := <-ch:
		return res.Err
	case <-ctx.Done():
		// Nothing to settle on the way out: unlike resourcepool.GetOrCreate a collapsed caller here
		// holds no lease and receives no handle, so there is no seed reservation to withdraw, and
		// singleflight's result channel is buffered (capacity 1) so the abandoned send never blocks.
		return fmt.Errorf("messaging: caller context ended while consumer setup for key %q was in flight (setup is not canceled): %w", key, ctx.Err())
	}
}

// beginSetup registers a setup pass for key, or returns a nil setup when there is nothing to
// run: the key is already set up, its declarations differ from the replayed ones, or the
// manager is closed. EnsureConsumers' singleflight admits one pass per key at a time.
func (m *Manager) beginSetup(key string, declHash uint64, stop context.CancelFunc) (*consumerSetup, error) {
	m.consMu.Lock()
	defer m.consMu.Unlock()

	// EnsureConsumers' guard is a pre-lock read, so a Close can land after it.
	if m.closed.Load() {
		return nil, ErrManagerClosed
	}

	// Check if we've already replayed these exact declarations
	if existingHash, exists := m.replayedHashs[key]; exists {
		if existingHash == declHash {
			// Idempotency: same declarations already replayed, skip
			m.logger.Debug().
				Str("key", key).
				Uint64("hash", declHash).
				Msg("Declarations already replayed for key - skipping (idempotent)")
			return nil, nil
		}
		// Different declarations for same key - this is an error
		return nil, fmt.Errorf(
			"messaging: attempt to replay different declarations for key %s (existing hash=%d, new hash=%d)",
			key, existingHash, declHash,
		)
	}

	// Check if consumers already exist and are started
	if entry, exists := m.consumers[key]; exists {
		if entry.started {
			m.replayedHashs[key] = declHash
			return nil, nil // Already set up
		}
	}

	setup := &consumerSetup{stop: stop, done: make(chan struct{})}
	m.setups[key] = setup
	return setup, nil
}

// endSetup retires a pass and releases everything waiting for it.
func (m *Manager) endSetup(key string, setup *consumerSetup) {
	m.consMu.Lock()
	defer m.consMu.Unlock()
	delete(m.setups, key)
	close(setup.done)
}

// awaitSetup waits until key has no setup pass in flight, or ctx ends.
func (m *Manager) awaitSetup(ctx context.Context, key string) {
	m.consMu.RLock()
	setup := m.setups[key]
	m.consMu.RUnlock()
	if setup == nil {
		return
	}
	select {
	case <-setup.done:
	case <-ctx.Done():
	}
}

// installConsumers hands a finished pass's client and registry to the consumers map, setting
// *owned as it does. A manager that closed during the pass gets nothing installed: the pass
// stops its own consumers, closes its client and returns ErrManagerClosed. A StopConsumers that
// landed during the pass (stopCtx ended) leaves the key installed but stopped, as it leaves
// every key that was already installed.
func (m *Manager) installConsumers(stopCtx context.Context, entry *consumerEntry, declHash uint64, owned *bool) error {
	*owned = m.recordConsumers(entry, declHash)
	if !*owned || stopCtx.Err() != nil {
		// Background: the stop belongs to no caller, and the registry's own budget bounds the join.
		entry.registry.StopConsumers(context.Background()) // NOSONAR S8239: deliberate, see the comment above
	}
	if !*owned {
		m.closeClientOnRollback(entry.client, entry.key, "manager_closed")
		return ErrManagerClosed
	}
	return nil
}

// recordConsumers writes entry and its declaration hash together, unless the manager closed.
// closed is read under consMu because Close sets it before it drains the maps under the same
// lock: a pass either sees the flag here or installs early enough to be drained.
func (m *Manager) recordConsumers(entry *consumerEntry, declHash uint64) bool {
	m.consMu.Lock()
	defer m.consMu.Unlock()
	if m.closed.Load() {
		return false
	}
	m.consumers[entry.key] = entry
	m.replayedHashs[entry.key] = declHash
	return true
}

// passContexts returns the two contexts of one setup pass for key, and what ends each.
//
// The consumers' context is the key and nothing else. In multi-tenant mode they
// start lazily from an HTTP request context, and neither half of it may reach
// them: its cancellation would stop every consumer when that first request ends,
// and its values would be handed to every later delivery (see lifetimeContext).
// The key is set on a new root, so an empty key leaves no tenant at all rather
// than the starter's. Consumer lifetime is governed solely by StopConsumers/Close.
//
// stopped ends when a StopConsumers or Close lands during the pass, or when the pass
// releases it on return. It is a child of consumers and stop cancels the parent, so a
// stop has ended both by the time it returns: a subscription the pass has yet to open
// finds consumers ended. release ends stopped alone and leaves the consumers running.
func passContexts(key string) (consumers, stopped context.Context, stop, release context.CancelFunc) {
	root := multitenant.SetTenant(context.Background(), key) // NOSONAR S8239: deliberate, see the comment above
	consumers, stop = context.WithCancel(root)
	stopped, release = context.WithCancel(consumers)
	return consumers, stopped, stop, release
}

// ensureConsumersInternal performs the actual consumer setup. declHash is computed once by
// EnsureConsumers and threaded through, so the fast path and this path provably compare the
// same value and the declarations are walked once per setup rather than twice.
func (m *Manager) ensureConsumersInternal(ctx context.Context, key string, decls *Declarations, declHash uint64) error {
	consumerCtx, stopCtx, stop, release := passContexts(key)
	defer release()

	setup, err := m.beginSetup(key, declHash, stop)
	if setup == nil {
		return err
	}
	defer m.endSetup(key, setup)

	// Setup runs on its own best-effort budget, detached from the caller's
	// deadline: a lazy-start request's ~5s deadline expiring mid-declare
	// would abort and roll back an otherwise-successful setup. Its values are kept
	// for the setup pass's own log lines and spans; nothing that outlives this call
	// runs under them (see lifetimeContext). The budget is soft —
	// see infraSetupTimeout: amqp091 declares aren't ctx-cancelable on the wire.
	setupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), infraSetupTimeout)
	defer cancel()

	// Create AMQP client for consumers (error is already well-formatted from createAMQPClient)
	client, err := m.createAMQPClient(setupCtx, key)
	if err != nil {
		return err
	}

	// A panic from here on skips every rollback below — the nearest recover is in
	// EnsureConsumers' singleflight closure, one frame up and past them — leaving
	// the client unclosed with its reconnect supervisor still dialing, and
	// recording nothing, so every later request for the key builds another one.
	// The flag flips at the map write (installConsumers), past which the entry owns
	// the client.
	owned := false
	defer func() { m.closeOnPanicUnlessOwned(recover(), client, key, &owned) }()

	// Create registry and replay declarations
	registry := NewRegistry(client, m.logger)
	registry.setTenantStamps(m.tenantStamps)
	registry.setResubscribeDelay(m.consumerResubscribeDelay)
	if err := decls.ReplayToRegistry(registry); err != nil {
		m.closeClientOnRollback(client, key, "replay_declarations")
		return fmt.Errorf("failed to replay messaging declarations: %w", err)
	}

	if err := registry.DeclareInfrastructure(setupCtx); err != nil {
		m.closeClientOnRollback(client, key, "declare_infrastructure")
		return fmt.Errorf("failed to declare messaging infrastructure: %w", err)
	}

	entry := &consumerEntry{
		client:   client,
		registry: registry,
		started:  true,
		key:      key,
	}
	if stopCtx.Err() != nil {
		// Never started: the modules behind these handlers may already be shutting down.
		return m.installConsumers(stopCtx, entry, declHash, &owned)
	}

	// Until the registry is installed, only consumerCtx lets a stop reach its handlers.
	if err := registry.StartConsumers(consumerCtx); err != nil {
		if stopCtx.Err() != nil {
			// The stop ended the start: the key is stopped, not failed.
			return m.installConsumers(stopCtx, entry, declHash, &owned)
		}
		// The registry is dropped here, so no later stop could join a handler it started. Background:
		// the join belongs to no caller, and the registry's own budget bounds it.
		registry.StopConsumers(context.Background()) // NOSONAR S8239: deliberate, see the comment above
		m.closeClientOnRollback(client, key, "start_consumers")
		return fmt.Errorf("failed to start messaging consumers: %w", err)
	}

	if err := m.installConsumers(stopCtx, entry, declHash, &owned); err != nil {
		return err
	}

	m.logger.Info().
		Str("key", key).
		Int("consumers", len(decls.Consumers())).
		Uint64("declaration_hash", declHash).
		Msg("Consumers started for key")

	return nil
}

// consumersReplayed reports whether key's consumers were already set up from exactly these
// declarations — i.e. whether ensureConsumersInternal would return nil without doing any work.
//
// It takes no context, which is safe because no consMu holder waits on a broker.
func (m *Manager) consumersReplayed(key string, declHash uint64) bool {
	m.consMu.RLock()
	defer m.consMu.RUnlock()
	existing, ok := m.replayedHashs[key]
	return ok && existing == declHash
}

// Publisher returns a publisher client for the given key plus a ReleaseFunc the caller must
// invoke when finished with it for the current unit of work (typically deferred). Publishers
// are cached with LRU eviction and lazy initialization; the lease prevents a publisher that
// is evicted while in use from being closed under an active caller (the #606 race). Once Close
// begins, Publisher fails closed rather than resurrecting a publisher (F22) — except a
// caller already mid-Publisher on a fresh client another borrower holds, who may still
// receive that live handle after Close returns; it closes exactly once, at its final
// release. On error the returned ReleaseFunc is nil — check err first.
func (m *Manager) Publisher(ctx context.Context, key string) (AMQPClient, ReleaseFunc, error) {
	if m.pubPool == nil {
		// Zero-value manager (never built via NewMessagingManager): unusable, fail closed
		// rather than panic — consistent with the Stats()/Close()/StartCleanup zero-value guards.
		return nil, nil, ErrManagerClosed
	}
	if m.closed.Load() {
		// Close flips this flag before closing the pool (see Close), so without this check a
		// caller landing in that window would reach a still-open pool and could get back a live
		// publisher — new or cached — on a manager that has begun shutting down. The
		// ErrPoolClosed translation below only catches callers arriving once the pool itself
		// has finished closing.
		return nil, nil, ErrManagerClosed
	}
	client, release, err := m.pubPool.GetOrCreate(ctx, key, func(ctx context.Context) (AMQPClient, error) {
		return m.createPublisher(ctx, key)
	})
	if err != nil {
		if errors.Is(err, resourcepool.ErrPoolClosed) {
			return nil, nil, ErrManagerClosed
		}
		return nil, nil, err
	}
	return client, ReleaseFunc(release), nil
}

// createPublisher creates a new AMQP client for the given key and tells it which key it
// was pooled under, so its publish doors can resolve the tenant stamp. It performs only
// client creation — the pool owns all lease/LRU/eviction bookkeeping. Invoked inside the
// pool's create callback, so singleflight guarantees one call per key per creation.
//
// Every client is wrapped, whatever produced it: the factory is replaceable
// (app.Options.MessagingClientFactory), so a stamp that depended on the concrete
// type would be silently absent for a deployment with its own factory — and under
// messaging.tenancy: shared that deployment's consumers would nack every delivery.
func (m *Manager) createPublisher(ctx context.Context, key string) (AMQPClient, error) {
	// Create the AMQP client (error is already well-formatted from createAMQPClient)
	client, err := m.createAMQPClient(ctx, key)
	if err != nil {
		return nil, err
	}
	// Observed BEFORE the wrapper, and on the raw client: the redeclare seam is
	// unexported, and embedding an AMQPClient interface promotes none of the
	// concrete client's unexported methods, so the pooled value can never be
	// asserted back to it.
	pooled := newStampingPublisher(client, key)
	m.observePublisherChannels(key, client, pooled)
	return pooled, nil
}

// observePublisherChannels makes this publisher client a redeclare driver for
// key's registry: every new channel it becomes ready on runs one topology pass,
// which the registry executes over its OWN connection. Without it the only driver
// is a consumer re-subscribe, and the client that takes the broker's 404 when an
// operator deletes an exchange under a live connection is precisely this one — a
// publisher-only service would then publish into a missing exchange for the rest
// of the process (#1761).
//
// The registry is resolved on every wake rather than captured here: a pooled
// publisher is created on demand and can predate the key's registry entirely
// (multi-tenant consumers start lazily), and a wake with no registry installed
// has no recorded topology to replay, which is the right answer, not a miss.
func (m *Manager) observePublisherChannels(key string, client AMQPClient, pooled *stampingPublisher) {
	source, ok := client.(redeclareSource)
	if !ok {
		return
	}
	// One token per pooled source. The ledger is keyed by token POINTER, so a
	// client value the wiki's blessed wrapper shape makes uncomparable still gets
	// an entry, and two pooled clients never share one.
	token := &redeclareToken{source: source}
	// Background, NOT the pool's create context, as the registry's OWN observer
	// is rooted too (ADR-198). A pooled publisher belongs to no one request — it
	// is created by whichever caller happened to miss the pool and then serves
	// every later borrower. Inheriting that caller's context would pin one arbitrary request's
	// values for the client's whole pooled life (under messaging.tenancy: shared,
	// one tenant's, on a client every tenant publishes through), which
	// resourcepool's create contract forbids and which would file every later
	// repair under that first request's trace. No trace beats the wrong trace.
	// Nothing on the pass reads a value from it: the declare doors read only
	// ctx.Err(), and the pass logs off the registry's own logger.
	//
	// Canceling it is also the observer's stop signal, which is why it is a real
	// context and not a nil channel: a client's own end is not a signal to rely on
	// — channelReadyNotify answering (nil, false) is AMQPClientImpl's behavior, and
	// a custom ClientFactory's client that never closes its broadcast would
	// otherwise leak one goroutine per pooled client.
	observerCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	pooled.stopObserver, pooled.observerDone = cancel, done

	go func() {
		defer close(done)
		defer m.forgetPublisher(key, token)
		observeChannelReady(source, observerCtx.Done(), func() {
			// A wake during the key's own setup waits for the registry that setup
			// installs: skipping it would lose this rotation's repair.
			m.awaitSetup(observerCtx, key)
			if registry := m.registryFor(key); registry != nil {
				registry.redeclareTopologyFrom(observerCtx, token)
			}
		})
	}()
}

// forgetPublisher drops a retired publisher's entry from the registry's
// generation ledger as its observer exits. A registry outlives every publisher
// the pool evicts, so an entry that is never dropped accumulates one dead source
// per eviction for the process lifetime.
func (m *Manager) forgetPublisher(key string, token *redeclareToken) {
	if registry := m.registryFor(key); registry != nil {
		registry.forgetRedeclareSource(token)
	}
}

// registryFor returns the consumer registry installed for key, or nil when the
// key has none — before its first EnsureConsumers installs one, and after Close
// drained the map.
func (m *Manager) registryFor(key string) *Registry {
	m.consMu.RLock()
	defer m.consMu.RUnlock()
	entry, ok := m.consumers[key]
	if !ok {
		return nil
	}
	return entry.registry
}

// createAMQPClient creates a new AMQP client for the given key, refusing a resolved
// URL the client could never dial (amqpurl.Check) before the factory runs: a dynamic
// source's URL never passed config validation.
func (m *Manager) createAMQPClient(ctx context.Context, key string) (AMQPClient, error) {
	// Get AMQP URL for this key (error is already well-formatted from tenant store)
	amqpURL, err := m.resourceSource.BrokerURL(ctx, key)
	if err != nil {
		return nil, err
	}

	// SECURITY: fixed text only (amqpurl): never add the URL or the vendor's error here.
	if err := amqpurl.Check(amqpURL); err != nil {
		return nil, fmt.Errorf("messaging: broker URL for key %q %w: %s", key, err, amqpurl.HintFor(err))
	}

	// Create AMQP client using injected factory
	client := m.clientFactory(amqpURL, m.logger)

	// m.logger is consumer code and the client is still only a local here, one
	// statement above where a caller can arm its own guard: a panic in the line
	// below would leak it with its reconnect supervisor already dialing.
	// nil: ownership passes only when the caller receives the client, which no
	// statement here can interrupt, so nothing in this function ever owns it.
	defer func() { m.closeOnPanicUnlessOwned(recover(), client, key, nil) }()

	m.logger.Info().
		Str("key", key).
		Str("broker_url", credurl.RedactForLog(amqpURL)).
		Msg("Created AMQP client for key")

	return client, nil
}

// closeOnPanicUnlessOwned takes the value a deferred literal recovered and closes
// client when that frame unwound through a panic while the client was still held
// in a local, leaving it alone once *owned says something else is responsible —
// the caller that received it, or the consumers map that holds it. A nil owned
// means nothing in the calling frame ever owns the client. It re-panics, so the
// caller's frame still unwinds; call it as
// defer func() { m.closeOnPanicUnlessOwned(recover(), ...) }(), since recover
// only reports a panic to the deferred function itself. Closing an owned
// client is worse than the leak this guards: the owner closes it a second time,
// and the entry it belongs to still reads as started.
//
// The close is itself guarded because both the client and the logger it uses are
// consumer-supplied: a second panic would replace the first, costing the %T the
// caller's error carries (ADR-081) and leaving the client open anyway. The
// original is re-panicked, leaving EnsureConsumers' singleflight recover as the
// only thing that converts it.
func (m *Manager) closeOnPanicUnlessOwned(p any, client AMQPClient, key string, owned *bool) {
	if p == nil {
		return
	}
	if owned == nil || !*owned {
		// Never let a panicking close mask the original: both the client and the
		// logger it uses are consumer code.
		func() {
			defer func() { _ = recover() }()
			m.closeClientOnRollback(client, key, "panic")
		}()
	}
	panic(p)
}

// closeClientOnRollback closes an AMQP client during an error-rollback path
// and logs (but does not propagate) any close failure. The primary error is
// what the caller cares about; we keep the close failure observable for
// forensics. The `phase` argument identifies which rollback site triggered
// the close (e.g. "replay_declarations", "declare_infrastructure"), and
// "panic" for the unwind path closeOnPanicUnlessOwned guards.
func (m *Manager) closeClientOnRollback(client AMQPClient, key, phase string) {
	if err := client.Close(); err != nil {
		m.logger.Error().
			Err(err).
			Str("key", key).
			Str("phase", phase).
			Msg("Error closing AMQP client during rollback")
	}
}

// StartCleanup starts the background cleanup routine for idle publishers. A non-positive
// interval substitutes the documented 2-minute default. The constructor already started a
// sweep, so this is a no-op unless StopCleanup ran first (the pool's loop is single-instance).
func (m *Manager) StartCleanup(interval time.Duration) {
	if m.pubPool == nil {
		return // zero-value manager: nothing to run, consistent with the other nil-pool guards
	}
	if interval <= 0 {
		interval = config.DefaultPublisherCleanupInterval
	}
	m.pubPool.StartCleanup(interval)
}

// StopCleanup stops the background cleanup routine
func (m *Manager) StopCleanup() {
	if m.pubPool == nil {
		return // zero-value manager: nothing to stop
	}
	m.pubPool.StopCleanup()
}

// StopConsumers stops every consumer registry from accepting new messages (canceling their
// consume contexts) WITHOUT closing the underlying AMQP connections — Close does that. The
// framework calls this during shutdown before tearing down modules so it stops delivering
// fresh messages to modules that are about to shut down. Cancellation propagates to in-flight
// handlers via their context, and the call then joins every registry's supervisors under one
// shared window — ctx's deadline, capped at consumerStopBudget — so it returns once no handler
// is running or the window closed.
// The join happens after consMu is released, so a handler reading ConsumerStates cannot
// deadlock it. A setup pass in flight is stopped too and joined under the same window: it
// leaves its key installed but stopped. Idempotent:
// Registry.StopConsumers guards on its active flag, so a subsequent Close (which also stops
// consumers) is safe. Registry.StopConsumers also halts topology repair, outside its active-flag
// guard so a publisher-only registry stops too. Unlike Close it does not mark the manager closed
// and leaves the replay state intact, so a Stop is recoverable while a Close is terminal.
//
// One thing a Stop does not restore: Registry.StartConsumers re-arms repair, but no path through
// the Manager reaches it again for a stopped key. This clears neither started nor replayedHashs,
// so EnsureConsumers short-circuits on the unchanged hash, and a CHANGED hash is a hard error
// rather than a fresh setup. The ADR-113 pass therefore stays dead for that key until the process
// restarts; only a direct Registry.StartConsumers caller gets the re-arm.
func (m *Manager) StopConsumers(ctx context.Context) {
	m.consMu.Lock()
	pending := cancelRegistries(m.consumers)
	setups := stopSetups(m.setups)
	m.consMu.Unlock()
	m.joinStopped(ctx, pending, setups)
}

// stopSetups tells every setup pass in flight to leave no consumer running, without waiting.
// Callers hold consMu.
func stopSetups(inFlight map[string]*consumerSetup) []*consumerSetup {
	stopped := make([]*consumerSetup, 0, len(inFlight))
	for _, setup := range inFlight {
		setup.stop()
		stopped = append(stopped, setup)
	}
	return stopped
}

// registryJoin is a canceled registry and the supervisors it still has to join.
type registryJoin struct {
	registry    *Registry
	supervisors *supervisorGroup
}

// cancelRegistries cancels every entry's consumers and topology repair without waiting.
// Callers hold consMu.
func cancelRegistries(consumers map[string]*consumerEntry) []registryJoin {
	pending := make([]registryJoin, 0, len(consumers))
	for _, entry := range consumers {
		if entry.registry != nil {
			pending = append(pending, registryJoin{
				registry:    entry.registry,
				supervisors: entry.registry.cancelConsumersAndRepair(),
			})
		}
	}
	return pending
}

// joinStopped waits for every canceled registry's supervisors and every stopped setup pass
// under ONE shared window, ctx's deadline capped at consumerStopBudget, so N of them cost at
// most one window rather than N. Callers must not hold consMu.
func (m *Manager) joinStopped(ctx context.Context, pending []registryJoin, setups []*consumerSetup) {
	ctx, cancel, budget := stopWindow(ctx, consumerStopBudget)
	defer cancel()
	for _, p := range pending {
		p.registry.waitSupervisors(ctx, p.supervisors, budget)
	}
	for _, setup := range setups {
		select {
		case <-setup.done:
		case <-ctx.Done():
			// The supervisors may have used up the window: a pass that has finished ties
			// with ctx in the select above and must not be reported as still in flight.
			select {
			case <-setup.done:
				continue
			default:
			}
			m.logger.Warn().
				Dur("stop_budget", budget).
				Msg("Consumer setup still in flight after the stop budget; it will stop its own consumers")
			return
		}
	}
}

// Close closes all clients and stops the idle-publisher sweep the constructor started. Publisher
// closes go through the pool (which stops its own cleanup loop and joins every per-publisher
// close failure); consumer closes are handled directly. A publisher client still borrowed by
// in-flight work is closed at its final release instead of by this call, and that deferred close
// failure (if any) is excluded from this return value — it is counted in Stats()["errors"]
// instead (wiki/migrations.md C581.3). Every failure returned here, from BOTH sides, is surfaced
// under the historical "errors closing messaging clients" prefix.
func (m *Manager) Close() error {
	// Flip closed BEFORE any teardown, matching resourcepool.Close: it establishes the
	// happens-before that lets recordConsumers see the flag once it acquires consMu
	// after this drain releases it.
	m.closed.Store(true)

	var allErrs []error

	// Close all publishers via the pool. pool.Close stops the publisher cleanup loop (exactly
	// once, via its closeOnce) and returns errors.Join of every per-publisher close failure.
	if m.pubPool != nil {
		if err := m.pubPool.Close(); err != nil {
			allErrs = append(allErrs, err)
		}
	}

	// Close all consumers (and their registries). The clients close only after the
	// supervisors are joined, so no handler is still running on one; the join runs outside
	// consMu, which the swap below makes safe: a setup pass re-checks closed under
	// consMu before it installs, and rolls itself back.
	m.consMu.Lock()
	consumers := m.consumers
	pending := cancelRegistries(consumers)
	setups := stopSetups(m.setups)
	m.consumers = make(map[string]*consumerEntry)
	m.replayedHashs = make(map[string]uint64)
	m.consMu.Unlock()

	// Close takes no context: its join is bounded by consumerStopBudget alone.
	m.joinStopped(context.Background(), pending, setups)
	for key, entry := range consumers {
		if err := entry.client.Close(); err != nil {
			allErrs = append(allErrs, fmt.Errorf("error closing consumer for key %s: %w", key, err))
		}
	}

	if len(allErrs) > 0 {
		return fmt.Errorf("errors closing messaging clients: %w", errors.Join(allErrs...))
	}

	return nil
}

// ConsumerStates returns the subscription state of every consumer declared on every
// tenant key that holds a consumer registry. Order is declaration order within a key;
// across keys it is map order.
func (m *Manager) ConsumerStates() []ConsumerState {
	_, states := m.consumerSnapshot()
	return states
}

// AnyConsumerGivenUp reports whether any consumer on any tenant key has stopped being able to
// re-subscribe. It answers the readiness probe's question directly rather than through
// ConsumerStates: /ready asks on every poll, and a snapshot would copy every declared
// consumer's row — four identifier strings apiece — to compute one bool, carrying coordinates
// that must never reach the unauthenticated body into the package that renders it.
func (m *Manager) AnyConsumerGivenUp() bool {
	m.consMu.RLock()
	defer m.consMu.RUnlock()

	for _, entry := range m.consumers {
		if entry.registry != nil && entry.registry.anyGivenUp() {
			return true
		}
	}
	return false
}

// consumerSnapshot reads the consumer map once and returns both the number of tenant
// keys holding a registry and the state of every consumer they declare, so the two
// never come from different instants.
func (m *Manager) consumerSnapshot() (registries int, states []ConsumerState) {
	m.consMu.RLock()
	defer m.consMu.RUnlock()

	states = make([]ConsumerState, 0, len(m.consumers))
	for _, entry := range m.consumers {
		if entry.registry == nil {
			continue
		}
		registries++
		// The registry knows the consumers; only the manager knows the key they were
		// leased under, and without it per-tenant replay makes every tenant's rows
		// identical.
		for _, state := range entry.registry.ConsumerStates() {
			state.Key = entry.key
			states = append(states, state)
		}
	}
	return registries, states
}

// Stats returns statistics about the messaging manager. Publisher counters come from the
// pool; the consumer counters come from the consumer map and the per-consumer subscription
// state its registries keep. consumer_registries counts tenant keys, not consumers, and
// consumer_max_fail_streak is the largest current-outage re-subscribe streak across them.
func (m *Manager) Stats() map[string]any {
	registryCount, states := m.consumerSnapshot()
	subscribed, maxFailStreak := 0, 0
	var resubscribes uint64
	for _, state := range states {
		if state.Subscribed {
			subscribed++
		}
		resubscribes += state.Resubscribes
		maxFailStreak = max(maxFailStreak, state.FailStreak)
	}

	// A zero-value Manager (not built via NewMessagingManager, e.g. the lightweight stand-in
	// the debug/health endpoint uses) reports zero publisher stats rather than panicking.
	stats := map[string]any{
		"active_publishers":     0,
		"max_publishers":        0,
		"consumer_registries":   registryCount,
		"declared_consumers":    len(states),
		"subscribed_consumers":  subscribed,
		"consumer_resubscribes": resubscribes,
		// The worst current outage as a bare number: how far the unluckiest consumer's
		// supervisor has got through its re-subscribe streak, with no way back to WHICH
		// consumer that is. Reads 0 while nothing is failing, and a stopped registry
		// reports 0 because ConsumerStates masks a shutdown.
		"consumer_max_fail_streak": maxFailStreak,
		"idle_ttl_seconds":         0,
		"evictions":                0,
		"idle_cleanups":            0,
		"errors":                   0,
	}

	if m.pubPool != nil {
		ps := m.pubPool.Stats()
		stats["active_publishers"] = ps.Size
		stats["max_publishers"] = ps.MaxSize
		stats["idle_ttl_seconds"] = int(ps.IdleTTL.Seconds())
		stats["evictions"] = ps.Evictions
		stats["idle_cleanups"] = ps.IdleCleanups
		// Publisher create/close failures (including a deferred close on a client still
		// borrowed when Close ran, C581.3) — excluded from Close()'s returned error, so
		// this is the only way a caller observes them.
		stats["errors"] = ps.Errors
	}

	return stats
}
