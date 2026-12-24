package config

import (
	"fmt"
	"time"

	"github.com/gaborage/go-bricks/internal/saferender"
)

// Resource-manager cleanup-interval defaults. Each is the single declaration of
// its key's default: normalization fills the key with it, and the manager that
// owns the pool cites the same constant where a hand-built options struct leaves
// the interval non-positive. Two independent literals per key is what let the
// ADR-075 scheduler timeouts drift apart, so a manager must reference these
// rather than repeat the value.
const (
	// DefaultDatabaseManagerCleanupInterval is the default for database.manager.cleanupinterval.
	DefaultDatabaseManagerCleanupInterval = 5 * time.Minute
	// DefaultCacheManagerCleanupInterval is the default for cache.manager.cleanupinterval.
	DefaultCacheManagerCleanupInterval = 5 * time.Minute
	// DefaultPublisherCleanupInterval is the default for messaging.publisher.cleanupinterval.
	DefaultPublisherCleanupInterval = 2 * time.Minute
)

// Server timeout defaults, each declared once: koanfOnlyDefaults,
// server.Default*Timeout and app's shutdown fallback derive from these.
const (
	// DefaultServerReadTimeout is the default for server.timeout.read.
	DefaultServerReadTimeout = 15 * time.Second
	// DefaultServerWriteTimeout is the default for server.timeout.write.
	DefaultServerWriteTimeout = 30 * time.Second
	// DefaultServerIdleTimeout is the default for server.timeout.idle, above the 60s
	// upstream idle of an AWS ALB (see TimeoutConfig.Idle).
	DefaultServerIdleTimeout = 75 * time.Second
	// DefaultServerShutdownTimeout is the default for server.timeout.shutdown.
	DefaultServerShutdownTimeout = 10 * time.Second
)

// Database pool defaults
const (
	defaultSlowQueryThreshold = 200 * time.Millisecond
	defaultMaxQueryLength     = 1000
	defaultKeepAliveEnabled   = true
	defaultKeepAliveInterval  = 60 * time.Second
	defaultPoolIdleTime       = 5 * time.Minute  // Close idle connections before NAT/firewall timeout
	defaultPoolLifetimeMax    = 30 * time.Minute // Force periodic connection recycling
	defaultPoolMaxConnections = int32(25)        // Maximum open connections (tune to workload/server capacity)
)

// Database session defaults
const (
	// DefaultTimezone is the IANA timezone applied when a timezone config field
	// (database.timezone, scheduler.timezone) is unset. UTC is opinionated to keep
	// behavior identical across environments regardless of host or server defaults.
	DefaultTimezone = "UTC"
	// DefaultDatabaseTimezone is the default IANA timezone for database sessions.
	// Retained as a domain-named alias of DefaultTimezone for readability at
	// database call sites.
	DefaultDatabaseTimezone = DefaultTimezone
	// TimezoneDisabledSentinel opts out of session-level timezone enforcement,
	// preserving the database server's default timezone (legacy behavior).
	// Connection layers compare against this constant to decide whether to
	// apply per-connection timezone setup.
	TimezoneDisabledSentinel = "-"
	// localTimezoneLiteral is the one spelling time.LoadLocation resolves to the
	// host zone without consulting the IANA database. It is refused so that "-"
	// stays the only host-local opt-in (ADR-093).
	localTimezoneLiteral = "Local"

	// DefaultBodyLimitBytes is the maximum request body size (10 MB) applied when
	// server.bodylimit is unset. Single source of truth: the normalize fill applies
	// it (normalizeServer) and the koanf default derives from that fill rather than
	// rendering it a second time (derivedDefaultKeys). The <=0 guard in
	// server.setupMiddlewares is a backstop for callers that never run Validate.
	DefaultBodyLimitBytes int64 = 10 * 1024 * 1024

	// DefaultKeyStoreSecretMinLength is the byte floor for symmetric keystore
	// secrets when keystore.secretminlength is absent. Single source of truth: the
	// normalize fill applies it (normalizeKeyStore) and the koanf default derives
	// from that fill rather than rendering it a second time (derivedDefaultKeys).
	DefaultKeyStoreSecretMinLength = 32
)

// Messaging reconnection defaults
const (
	defaultReconnectDelay    = 5 * time.Second  // Reconnect backoff base and stability window
	defaultReinitDelay       = 2 * time.Second  // Delay after a channel that failed to open
	defaultResendDelay       = 5 * time.Second  // Delay before retrying failed publishes
	defaultConnectionTimeout = 30 * time.Second // Per-publish broker confirmation (ACK/NACK) wait
	defaultReadyTimeout      = 5 * time.Second  // Pre-flight wait for a not-yet-ready client before a publish begins
	defaultMaxReconnectDelay = 60 * time.Second // Maximum delay for exponential backoff cap
	defaultMaxPublishers     = 50               // Maximum publisher clients in cache
	defaultPublisherIdleTTL  = 1 * time.Hour    // Time before idle publishers are evicted (single-tenant)
	// defaultPublisherIdleTTLMultiTenant is the idle-eviction default for a publisher pool
	// keyed per tenant (multi-tenant with messaging.tenancy per-tenant). It is deliberately
	// shorter than the single-tenant default to bound per-tenant publisher churn; a shared
	// messaging kind pools only "" and keeps the single-tenant default. The value matches
	// what multi-tenant deployments actually received before applyMessagingDefaults became
	// mode-aware (app/managers.go's BuildMessagingOptions multi-tenant fallback — previously
	// unreachable on the production path once this function unconditionally applied the
	// single-tenant default here first).
	defaultPublisherIdleTTLMultiTenant = 10 * time.Minute
	defaultMaxPublishAttempts          = 5 // Bounded publish retry attempts before giving up
)

// Native stream-protocol (messaging.streams.*) defaults
const (
	defaultStreamsOffsetCount    = 500             // Handled messages before a server-side offset commit
	defaultStreamsOffsetInterval = 5 * time.Second // Elapsed time before a pending offset is committed

	streamsURIScheme    = "rabbitmq-stream"
	streamsURITLSScheme = "rabbitmq-stream+tls"
)

// Bearer-credential verification (auth.jwt.*) defaults and the closed set of
// signature algorithms the verifier accepts. The algorithm spellings are
// exported because the auth package derives its own AlgRS256/AlgPS256 from
// them, so the allowlist config load enforces and the one the verifier enforces
// cannot drift apart.
const (
	// AlgorithmRS256 is RSASSA-PKCS1-v1_5 with SHA-256.
	AlgorithmRS256 = "RS256"
	// AlgorithmPS256 is RSASSA-PSS with SHA-256.
	AlgorithmPS256 = "PS256"

	defaultAuthJWKSMaxBodyBytes = int64(1 << 20) // 1 MiB cap on a fetched key set body

	// MaxAuthJWKSBodyBytes caps auth.jwt.jwks.maxbodybytes. A key set document is
	// a few kilobytes; 16 MiB is already four orders of magnitude past any real
	// issuer. The bound exists so the cap stays arithmetic-safe downstream — a
	// value near math.MaxInt64 makes every "is this body over the cap?" check
	// meaningless or overflowing — and so an operator's stray digit cannot turn
	// the body cap into no cap at all.
	MaxAuthJWKSBodyBytes = int64(16 << 20)

	// MaxAuthLeeway caps auth.jwt.leeway. Leeway exists to absorb clock skew
	// between the issuer and this service, so the conventional OIDC allowance of
	// five minutes is its ceiling: a larger value widens the exp/nbf/iat windows
	// into an indefinite acceptance of expired credentials.
	MaxAuthLeeway = 5 * time.Minute
)

// Cache manager defaults
const (
	defaultCacheMaxSize     = 100                    // Maximum tenant cache instances
	defaultCacheIdleTTL     = 15 * time.Minute       // Idle timeout per cache
	defaultCacheLoadTimeout = 500 * time.Millisecond // cache.LoadThrough cache-leg bound
)

// Database manager defaults
const (
	defaultDatabaseManagerMaxSize            = 10
	defaultDatabaseManagerIdleTTL            = 1 * time.Hour
	defaultDatabaseManagerIdleTTLMultiTenant = 30 * time.Minute
)

// Redis cache defaults. The top-level cache.* keys receive these via koanf
// (see config.go), but per-tenant multitenant.tenants.<id>.cache.* keys have no
// koanf defaults, so validation must apply them itself (see applyRedisDefaults).
const (
	defaultRedisPort            = 6379
	defaultRedisPoolSize        = 10
	defaultRedisDialTimeout     = 5 * time.Second
	defaultRedisReadTimeout     = 3 * time.Second
	defaultRedisWriteTimeout    = 3 * time.Second
	defaultRedisMaxRetries      = 3
	defaultRedisMinRetryBackoff = 8 * time.Millisecond
	defaultRedisMaxRetryBackoff = 512 * time.Millisecond
)

// Startup timeout defaults
const (
	defaultStartupTimeout              = 10 * time.Second // Overall startup timeout
	defaultStartupDatabaseTimeout      = 10 * time.Second // Database health check timeout
	defaultStartupMessagingTimeout     = 10 * time.Second // Broker connection timeout
	defaultStartupCacheTimeout         = 5 * time.Second  // Cache initialization timeout
	defaultStartupObservabilityTimeout = 15 * time.Second // OTLP provider initialization timeout
)

// Scheduler timeout and summary-window defaults. Single source in the strict sense now: normalize applies
// these, the koanf loader DERIVES its values from that (derivedDefaultKeys in config.go)
// rather than rendering them a second time, and the scheduler module reads the normalized
// config rather than mirroring them (#1029, #1023).
const (
	defaultSchedulerShutdownTimeout  = 30 * time.Second // Budget for in-flight jobs during graceful shutdown
	defaultSchedulerSlowJobThreshold = 25 * time.Second // Successful jobs slower than this log at WARN
	defaultSchedulerSummaryWindow    = 5 * time.Minute  // Width of a scheduler.Windowed job's summary window
)

// Database type constants
const (
	PostgreSQL = "postgresql"
	Oracle     = "oracle"
)

// MinDatabasePasswordLength is the minimum length for a non-empty database
// password. Below this, the migration engine cannot safely substring-redact the
// password from Flyway output and suppresses the whole output instead, which
// hides a migration's outcome (see migration.redactPassword). Empty passwords
// (trust/IAM auth) are exempt.
const MinDatabasePasswordLength = 8

// Environment constants
const (
	EnvDevelopment = "development"
	EnvStaging     = "staging"
	EnvProduction  = "production"
)

// Cache type constants
const (
	CacheTypeRedis = "redis"
)

// Validation error message constants
const (
	errMustBeNonNegative     = "must be non-negative"
	errMustBePositive        = "must be positive"
	errNotSupportedFmt       = "'%s' is not supported"
	errDatabaseIncomplete    = "database configuration incomplete"
	portRange                = "1-65535"
	fieldDatabase            = "database"
	fieldDatabases           = "databases"
	fieldMultitenantTenants  = "multitenant.tenants"
	fieldKeystoreKeys        = "keystore.keys"
	fieldKeystoreMinLength   = "keystore.secretminlength"
	fieldDatabaseHost        = "database.host"
	fieldDatabasePort        = "database.port"
	fieldDatabasePassword    = "database.password"
	fieldMessaging           = "messaging"
	fieldCache               = "cache"
	fieldDebug               = "debug"
	fieldServerPort          = "server.port"
	fieldLogLevel            = "log.level"
	fieldAppName             = "app.name"
	fieldAppEnv              = "app.env"
	fieldAppRateLimit        = "app.rate.limit"
	fieldCacheRedisDB        = "cache.redis.database"
	fieldCacheRedisKeyPrefix = "cache.redis.keyprefix"
	fieldResolverOrder       = "multitenant.resolver.order"
	errInvalidField          = "invalid value: %v"
	databasesFieldPrefix     = "databases.%s"
	keystoreKeysFieldPrefix  = "keystore.keys.%s"
	tenantsFieldPrefix       = "multitenant.tenants.%s"
	defaultHost              = "localhost"

	fieldServerTLSCertFile       = "server.tls.certfile"
	fieldServerTLSCertValue      = "server.tls.certvalue"
	fieldServerTLSKeyFile        = "server.tls.keyfile"
	fieldServerTLSKeyValue       = "server.tls.keyvalue"
	fieldServerTLSMinVersion     = "server.tls.minversion"
	fieldServerTLSClientAuth     = "server.tls.clientauth"
	fieldServerTLSClientCAFile   = "server.tls.clientcafile"
	fieldServerTLSClientCAValue  = "server.tls.clientcavalue"
	serverTLSEnabledCondition    = "server.tls.enabled is true"
	serverTLSClientAuthCondition = "server.tls.clientauth is set"
	tlsVersion12                 = "1.2"
	tlsVersion13                 = "1.3"
	tlsClientAuthVerify          = "verify"
	tlsClientAuthRequireVerify   = "require-verify"

	fieldServerForwardedClientCertRequire = "server.forwardedclientcert.require"

	fieldServerTrustedProxies = "server.trustedproxies"

	fieldServerProbesPort = "server.probes.port"
	fieldServerProbesHost = "server.probes.host"

	fieldServerSysPort = "server.sys.port"
	fieldServerSysHost = "server.sys.host"
	// defaultSysHost is the sys listener's bind host when server.sys.host is unset.
	defaultSysHost = "127.0.0.1"
	// actionSysPort is the remedy for a sys port that another listener of this server uses.
	actionSysPort = "give server.sys.port a port of its own, distinct from server.port and server.probes.port"

	// The probe listener's application-listener check presents no client
	// certificate, so under require-verify it could never pass (ADR-130).
	errProbesRequireVerify    = "cannot be set while server.tls.clientauth is require-verify: the probe listener's application-listener check presents no client certificate, so /ready would never pass"
	actionProbesRequireVerify = "set server.probes.port to 0, or set server.tls.clientauth to verify"

	// actionListSpecificProxyRanges is the remedy for a default route on ANY of the three
	// trusted-proxy keys. Shared so the three refusals cannot drift apart in wording.
	actionListSpecificProxyRanges = "list the specific proxy ranges to trust instead of a default route"
	// The other two TRUST keys. All three answer to the same default-route rule and
	// differ only in which parser handles their remaining syntax.
	fieldDebugTrustedProxies     = "debug.trustedproxies"
	fieldSchedulerTrustedProxies = "scheduler.security.trustedproxies"

	// An ALLOWLIST key, deliberately not subject to that rule: admitting every address
	// is a legitimate posture here (ADR-049 recommends it), where trusting every
	// address is not.
	fieldDebugAllowedIPs = "debug.allowedips"
)

const (
	fieldAuth                 = "auth"
	fieldAuthAudience         = "auth.jwt.audience"
	fieldAuthJWKSURI          = "auth.jwt.jwksuri"
	fieldAuthAlgorithms       = "auth.jwt.algorithms"
	fieldAuthLeeway           = "auth.jwt.leeway"
	fieldAuthTyp              = "auth.jwt.typ"
	fieldAuthJWKSTTL          = "auth.jwt.jwks.ttl"
	fieldAuthJWKSStaleCeiling = "auth.jwt.jwks.staleceiling"
	fieldAuthJWKSMinRefresh   = "auth.jwt.jwks.minrefreshinterval"
	fieldAuthJWKSMaxBodyBytes = "auth.jwt.jwks.maxbodybytes"

	fieldMessagingBrokerURL      = "messaging.broker.url"
	fieldMessagingStreamsURI     = "messaging.streams.uri"
	fieldMessagingSealActive     = "messaging.seal.active"
	fieldMessagingPublishTimeout = "messaging.publishtimeout"

	fieldMessagingDeclareExternalWait = "messaging.declare.externalwait"

	fieldDatabaseTLS              = "database.tls"
	fieldDatabaseConnectionString = "database.connectionstring"

	sslModeDisable    = "disable"
	sslModeAllow      = "allow"
	sslModePrefer     = "prefer"
	sslModeRequire    = "require"
	sslModeVerifyCA   = "verify-ca"
	sslModeVerifyFull = "verify-full"
)

const (
	identityKeyHost = "host"
	identityKeyPort = "port"
)

// timezoneValidOptions is the Action every timezone rejection renders.
var timezoneValidOptions = []string{`a valid IANA timezone (e.g. "UTC", "America/New_York") or "-" to disable`}

// normalizeIANATimezone defaults an empty timezone to UTC and validates it as a
// loadable IANA name. The "-" sentinel passes through unchanged so callers can
// treat it as "disabled"; the literal "Local" is refused because the loader
// would resolve it to the host zone, making it a second, undocumented opt-in.
// field labels the validation error. Shared by config sections that carry
// IANA timezone fields (currently database and scheduler) so the contracts
// cannot drift.
func normalizeIANATimezone(field, value string) (string, error) {
	if value == "" {
		value = DefaultTimezone
	}
	if value == TimezoneDisabledSentinel {
		return value, nil
	}
	if value == localTimezoneLiteral {
		return value, NewInvalidFieldError(
			field,
			`timezone "Local" is not accepted; use "-" for the documented opt-out or an explicit IANA zone`,
			timezoneValidOptions,
		)
	}
	if _, err := time.LoadLocation(value); err != nil {
		return value, NewInvalidFieldError(
			field,
			fmt.Sprintf("invalid IANA timezone %q: %v", value, err),
			timezoneValidOptions,
		)
	}
	return value, nil
}

// applyModeAwarePoolDefault handles pool-size keys whose default is dynamic when the
// pool is keyed per tenant (the builder scales it to the tenant limit when the key is
// unset): zero is preserved for a per-tenant pool so that scaling can happen, negative
// is always rejected, and any other pool's zero gets the flat default. Stamping the flat
// default on a per-tenant pool would silently cap it below the tenant limit (#661).
// perTenantPools is the deployment mode for the cache and database appliers, and
// multi-tenant with per-tenant messaging tenancy for the messaging applier.
func applyModeAwarePoolDefault(field *int, def int, name string, perTenantPools bool) error {
	if perTenantPools {
		if *field < 0 {
			return NewValidationError(name, errMustBeNonNegative)
		}
		return nil
	}
	return applyNonNegativeDefault(field, def, name)
}

// applyNonNegativeDefault sets *field to def when it is zero, or returns a validation
// error for the named config key when it is negative. Shared across default-appliers
// to keep the "zero applies the default, negative is invalid" rule in one place.
func applyNonNegativeDefault[T ~int64 | ~int](field *T, def T, name string) error {
	switch {
	case *field == 0:
		*field = def
	case *field < 0:
		return NewValidationError(name, errMustBeNonNegative)
	}
	return nil
}

// applyCacheManagerDefaults sets production-safe defaults for cache manager configuration.
//
// It modifies cfg in-place:
//   - Manager.IdleTTL: if 0, sets to 15m; if negative, returns an error.
//   - Manager.CleanupInterval: if 0, sets to 5m; if negative, returns an error.
//   - Manager.MaxSize: if 0, sets to 100 when multitenant is false; in multi-tenant
//     mode zero is preserved so app.ManagerConfigBuilder.BuildCacheOptions scales the
//     cache pool to the tenant limit; if negative, returns an error.
//
// IdleTTL/CleanupInterval have no mode-specific defaults (cache carries no such constants).
//
// Returns an error when any value is invalid; otherwise returns nil.
func applyCacheManagerDefaults(cfg *CacheConfig, multitenant bool) error {
	if err := applyNonNegativeDefault(&cfg.Manager.IdleTTL, defaultCacheIdleTTL, "cache.manager.idlettl"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.Manager.CleanupInterval, DefaultCacheManagerCleanupInterval, "cache.manager.cleanupinterval"); err != nil {
		return err
	}

	return applyModeAwarePoolDefault(&cfg.Manager.MaxSize, defaultCacheMaxSize, "cache.manager.maxsize", multitenant)
}

// applyDatabaseManagerDefaults sets production-safe defaults for the database
// connection-manager pool.
//
// It modifies cfg in-place:
//   - IdleTTL: if 0, sets to 1h single-tenant / 30m multi-tenant; if negative, errors.
//   - CleanupInterval: if 0, sets to 5m; if negative, errors.
//   - MaxSize: if 0, sets to 10 when multitenant is false; in multi-tenant mode
//     zero is preserved so app.ManagerConfigBuilder.BuildDatabaseOptions scales
//     the handle pool to the tenant limit; if negative, errors.
//
// Returns an error when any value is invalid; otherwise returns nil.
func applyDatabaseManagerDefaults(cfg *DatabaseManagerConfig, multitenant bool) error {
	idleTTLDefault := defaultDatabaseManagerIdleTTL
	if multitenant {
		idleTTLDefault = defaultDatabaseManagerIdleTTLMultiTenant
	}
	if err := applyNonNegativeDefault(&cfg.IdleTTL, idleTTLDefault, "database.manager.idlettl"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.CleanupInterval, DefaultDatabaseManagerCleanupInterval, "database.manager.cleanupinterval"); err != nil {
		return err
	}

	return applyModeAwarePoolDefault(&cfg.MaxSize, defaultDatabaseManagerMaxSize, "database.manager.maxsize", multitenant)
}

// applyTimeoutDefault validates and applies default to a component timeout.
// Fallback hierarchy: explicit value > global fallback > per-component default.
// Returns an error if the value is negative.
func applyTimeoutDefault(
	value *time.Duration,
	fieldName string,
	globalWasSet bool,
	globalTimeout time.Duration,
	componentDefault time.Duration,
) error {
	if *value < 0 {
		return NewValidationError(fieldName, errMustBeNonNegative)
	}
	if *value == 0 {
		if globalWasSet {
			*value = globalTimeout
		} else {
			*value = componentDefault
		}
	}
	return nil
}

// notSupported renders the refusal of a value outside its key's enum. The value is
// echoed only when it is a plain identifier: it may be a connection string put under
// the wrong key, password included.
func notSupported(value string) string {
	return fmt.Sprintf(errNotSupportedFmt, saferender.PlainToken(value))
}
