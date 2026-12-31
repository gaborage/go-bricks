package config

import (
	"slices"
	"time"
)

// Config represents the overall application configuration structure.
// It includes sections for application settings, server parameters,
// database connection details, logging preferences, and messaging options.
// The underlying source (the unexported src field) allows for flexible access
// to additional custom configurations not explicitly defined in the struct, and
// carries the presence record the delivered-empty doors read (ADR-104).
type Config struct {
	App         AppConfig                 `koanf:"app" json:"app" yaml:"app" toml:"app" mapstructure:"app"`
	Server      ServerConfig              `koanf:"server" json:"server" yaml:"server" toml:"server" mapstructure:"server"`
	Database    DatabaseConfig            `koanf:"database" json:"database" yaml:"database" toml:"database" mapstructure:"database"`
	Databases   map[string]DatabaseConfig `koanf:"databases" json:"databases" yaml:"databases" toml:"databases" mapstructure:"databases"`
	Cache       CacheConfig               `koanf:"cache" json:"cache" yaml:"cache" toml:"cache" mapstructure:"cache"`
	Log         LogConfig                 `koanf:"log" json:"log" yaml:"log" toml:"log" mapstructure:"log"`
	Messaging   MessagingConfig           `koanf:"messaging" json:"messaging" yaml:"messaging" toml:"messaging" mapstructure:"messaging"`
	Multitenant MultitenantConfig         `koanf:"multitenant" json:"multitenant" yaml:"multitenant" toml:"multitenant" mapstructure:"multitenant"`
	Debug       DebugConfig               `koanf:"debug" json:"debug" yaml:"debug" toml:"debug" mapstructure:"debug"`
	Source      SourceConfig              `koanf:"source" json:"source" yaml:"source" toml:"source" mapstructure:"source"`
	Scheduler   SchedulerConfig           `koanf:"scheduler" json:"scheduler" yaml:"scheduler" toml:"scheduler" mapstructure:"scheduler"`
	Outbox      OutboxConfig              `koanf:"outbox" json:"outbox" yaml:"outbox" toml:"outbox" mapstructure:"outbox"`
	Inbox       InboxConfig               `koanf:"inbox" json:"inbox" yaml:"inbox" toml:"inbox" mapstructure:"inbox"`
	KeyStore    KeyStoreConfig            `koanf:"keystore" json:"keystore" yaml:"keystore" toml:"keystore" mapstructure:"keystore"`
	Auth        AuthConfig                `koanf:"auth" json:"auth" yaml:"auth" toml:"auth" mapstructure:"auth"`
	WebSocket   WebSocketConfig           `koanf:"websocket" json:"websocket" yaml:"websocket" toml:"websocket" mapstructure:"websocket"`

	// src holds the loaded koanf tree and the presence set recorded alongside it
	src *configSource `json:"-" yaml:"-" toml:"-" mapstructure:"-"`
}

// AppConfig holds general application settings.
type AppConfig struct {
	Name    string        `koanf:"name" json:"name" yaml:"name" toml:"name" mapstructure:"name"`
	Version string        `koanf:"version" json:"version" yaml:"version" toml:"version" mapstructure:"version"`
	Env     string        `koanf:"env" json:"env" yaml:"env" toml:"env" mapstructure:"env"`
	Debug   bool          `koanf:"debug" json:"debug" yaml:"debug" toml:"debug" mapstructure:"debug"`
	Rate    RateConfig    `koanf:"rate" json:"rate" yaml:"rate" toml:"rate" mapstructure:"rate"`
	Startup StartupConfig `koanf:"startup" json:"startup" yaml:"startup" toml:"startup" mapstructure:"startup"`
}

// StartupConfig holds application startup settings.
// Production-safe defaults are applied automatically:
//   - Timeout: 10s (overall startup timeout, fallback for unset components)
//   - Database: 10s (database health check timeout)
//   - Messaging: 10s (broker connection timeout)
//   - Cache: 5s (cache initialization timeout)
//   - Observability: 15s (OTLP provider initialization timeout)
type StartupConfig struct {
	// Timeout is the overall startup timeout (fallback when component-specific not set).
	// Default: 10s.
	Timeout time.Duration `koanf:"timeout" json:"timeout" yaml:"timeout" toml:"timeout" mapstructure:"timeout"`

	// Database is the timeout for database health check during startup.
	// Default: 10s. Set higher for slow network connections.
	Database time.Duration `koanf:"database" json:"database" yaml:"database" toml:"database" mapstructure:"database"`

	// Messaging is the timeout for broker connection during startup.
	// Default: 10s. Set higher for cluster failover scenarios.
	Messaging time.Duration `koanf:"messaging" json:"messaging" yaml:"messaging" toml:"messaging" mapstructure:"messaging"`

	// Cache is the timeout for cache initialization during startup.
	// Default: 5s. Cache is fast to connect; lower timeout prevents blocking.
	Cache time.Duration `koanf:"cache" json:"cache" yaml:"cache" toml:"cache" mapstructure:"cache"`

	// Observability is the timeout for OTLP provider initialization.
	// Default: 15s. Remote OTLP endpoints may need extra time for TLS handshake.
	Observability time.Duration `koanf:"observability" json:"observability" yaml:"observability" toml:"observability" mapstructure:"observability"`
}

// RateConfig holds rate limiting settings.
type RateConfig struct {
	Limit      int              `koanf:"limit" json:"limit" yaml:"limit" toml:"limit" mapstructure:"limit"`
	Burst      int              `koanf:"burst" json:"burst" yaml:"burst" toml:"burst" mapstructure:"burst"`
	IPPreGuard IPPreGuardConfig `koanf:"ippreguard" json:"ippreguard" yaml:"ippreguard" toml:"ippreguard" mapstructure:"ippreguard"`
}

// IPPreGuardConfig holds IP pre-guard rate limiting settings.
type IPPreGuardConfig struct {
	Enabled   bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`           // enable IP pre-guard rate limiting
	Threshold int  `koanf:"threshold" json:"threshold" yaml:"threshold" toml:"threshold" mapstructure:"threshold"` // requests per second limit per IP
}

// ServerConfig holds HTTP server settings.
type ServerConfig struct {
	Host    string        `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`
	Port    int           `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
	Timeout TimeoutConfig `koanf:"timeout" json:"timeout" yaml:"timeout" toml:"timeout" mapstructure:"timeout"`
	Path    PathConfig    `koanf:"path" json:"path" yaml:"path" toml:"path" mapstructure:"path"`
	Gzip    GzipConfig    `koanf:"gzip" json:"gzip" yaml:"gzip" toml:"gzip" mapstructure:"gzip"`

	TLS ServerTLSConfig `koanf:"tls" json:"tls" yaml:"tls" toml:"tls" mapstructure:"tls"`

	Probes ProbesConfig `koanf:"probes" json:"probes" yaml:"probes" toml:"probes" mapstructure:"probes"`

	Sys SysConfig `koanf:"sys" json:"sys" yaml:"sys" toml:"sys" mapstructure:"sys"`

	ForwardedClientCert ForwardedClientCertConfig `koanf:"forwardedclientcert" json:"forwardedclientcert" yaml:"forwardedclientcert" toml:"forwardedclientcert" mapstructure:"forwardedclientcert"`

	// TrustedProxies holds CIDR ranges of reverse proxies whose
	// X-Forwarded-For entries are believed when deriving the client IP for
	// rate limiting and request logging, whose X-Forwarded-Proto decides
	// the request scheme (and so whether the HSTS header is sent), and whose
	// X-Forwarded-Host the subdomain tenant resolver believes when
	// multitenant.resolver.proxies is true (ADR-140). Loopback,
	// link-local and RFC1918 ranges are trusted by default, so a service
	// behind an in-VPC load balancer needs no entry here; add one only when a
	// proxy sits on a public address. An invalid entry fails startup rather
	// than silently changing who is trusted.
	TrustedProxies []string `koanf:"trustedproxies" json:"trustedproxies" yaml:"trustedproxies" toml:"trustedproxies" mapstructure:"trustedproxies"`

	// BodyLimit is the maximum request body size in bytes. A value of 0 is filled
	// with the framework default (10 MB) by config normalization; a negative value
	// is rejected by config validation.
	BodyLimit int64 `koanf:"bodylimit" json:"bodylimit" yaml:"bodylimit" toml:"bodylimit" mapstructure:"bodylimit"`

	ResponseTime ResponseTimeConfig `koanf:"responsetime" json:"responsetime" yaml:"responsetime" toml:"responsetime" mapstructure:"responsetime"`

	// LogRoutes toggles the per-route "Route registered" startup log lines
	// (one Info line per registered HTTP route). Pointer tri-state: an explicit
	// server.logroutes value always wins; an absent key (nil) defaults to
	// app-env development via Config.ShouldLogRoutes (on in dev/local, off in
	// prod/staging), so a large service pays zero extra boot lines in production
	// unless an operator opts in. Env override: SERVER_LOGROUTES.
	LogRoutes *bool `koanf:"logroutes" json:"logroutes" yaml:"logroutes" toml:"logroutes" mapstructure:"logroutes"`
}

// TimeoutConfig holds various timeout durations for the server.
type TimeoutConfig struct {
	Read  time.Duration `koanf:"read" json:"read" yaml:"read" toml:"read" mapstructure:"read"`
	Write time.Duration `koanf:"write" json:"write" yaml:"write" toml:"write" mapstructure:"write"`
	// Idle is how long a keep-alive connection waits for its next request, on both
	// listeners. Keep it ABOVE the upstream idle timeout of any L7 proxy in front (AWS
	// ALB and ingress-nginx default to 60s), so the proxy closes an idle connection
	// first, and BELOW the flow idle timeout of an L4 load balancer (350s on an AWS
	// NLB). See wiki/troubleshooting.md for other proxies. Validation turns a zero,
	// whether unset or explicit and however the config was built, into
	// DefaultServerIdleTimeout, and rejects a negative (ADR-154).
	Idle       time.Duration `koanf:"idle" json:"idle" yaml:"idle" toml:"idle" mapstructure:"idle"`
	Middleware time.Duration `koanf:"middleware" json:"middleware" yaml:"middleware" toml:"middleware" mapstructure:"middleware"`
	Shutdown   time.Duration `koanf:"shutdown" json:"shutdown" yaml:"shutdown" toml:"shutdown" mapstructure:"shutdown"`
}

// PathConfig holds URL path settings for the server.
type PathConfig struct {
	Base   string `koanf:"base" json:"base" yaml:"base" toml:"base" mapstructure:"base"`
	Health string `koanf:"health" json:"health" yaml:"health" toml:"health" mapstructure:"health"`
	Ready  string `koanf:"ready" json:"ready" yaml:"ready" toml:"ready" mapstructure:"ready"`
}

// ProbesConfig opts /health and /ready onto an internal probe listener (ADR-120), served
// without server.path.base; the application listener then answers 404 at those paths.
type ProbesConfig struct {
	// Port is the probe listener's port. 0, the default, disables the listener and keeps
	// the probes on the application listener. Env: SERVER_PROBES_PORT.
	Port int `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
	// Host is the probe listener's bind host; unset takes server.host (see
	// ServerConfig.EffectiveProbeHost). A delivered-empty value fails configuration
	// resolution rather than widening a loopback bind. Env: SERVER_PROBES_HOST.
	Host string `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`
}

// SysConfig opts the /_sys endpoints (the debug endpoints and the scheduler job API) onto an
// internal plain-HTTP listener bound to loopback, on the probe listener's pattern (ADR-120).
// They are served there without server.path.base, and the application listener answers 404
// at the paths they would have had.
type SysConfig struct {
	// Port is the sys listener's port. 0, the default, disables the listener and keeps the
	// /_sys endpoints on the application listener. It may equal neither server.port nor
	// server.probes.port. A harness that calls app.ModuleRegistry.RegisterRoutes itself keeps
	// it 0: with the port set that call panics, because only App has the listener to place
	// the system routes on. Env: SERVER_SYS_PORT.
	Port int `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
	// Host is the sys listener's bind host: a loopback IP literal (127.0.0.0/8 or ::1).
	// Unset or empty takes 127.0.0.1 (see ServerConfig.EffectiveSysHost), never server.host.
	// Env: SERVER_SYS_HOST.
	Host string `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`
}

// GzipConfig holds HTTP response compression settings.
type GzipConfig struct {
	// MinLength is the minimum response size in bytes before gzip compression is
	// applied. Responses smaller than this are sent uncompressed, since the gzip
	// header/overhead can exceed the savings for small payloads. Default: 1024.
	MinLength int `koanf:"minlength" json:"minlength" yaml:"minlength" toml:"minlength" mapstructure:"minlength"`
}

// ResponseTimeConfig controls the optional X-Response-Time diagnostic header.
type ResponseTimeConfig struct {
	// Enabled adds an X-Response-Time response header (per-request processing
	// time) when true. Default false: the header costs a per-response header
	// allocation and OTel provides richer latency telemetry. Opt in for local
	// debugging or when a consumer depends on the header.
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`
}

// DatabaseConfig holds database connection settings.
type DatabaseConfig struct {
	Type     string `koanf:"type" json:"type" yaml:"type" toml:"type" mapstructure:"type"`
	Host     string `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`
	Port     int    `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
	Database string `koanf:"database" json:"database" yaml:"database" toml:"database" mapstructure:"database"`
	Username string `koanf:"username" json:"username" yaml:"username" toml:"username" mapstructure:"username"`
	Password string `koanf:"password" json:"password" yaml:"password" toml:"password" mapstructure:"password"`

	ConnectionString string `koanf:"connectionstring" json:"connectionstring" yaml:"connectionstring" toml:"connectionstring" mapstructure:"connectionstring"`

	// Timezone is the IANA timezone name applied to every new database session.
	// Validated via time.LoadLocation at startup (fail-fast on invalid names).
	// Default: "UTC". Set to "-" to disable session-level timezone enforcement
	// (sessions then inherit the database server's default timezone).
	// The literal "Local" is rejected; "-" is the only host-local spelling (ADR-093).
	// Applies to both PostgreSQL (via pgx RuntimeParams) and Oracle (via
	// ALTER SESSION SET TIME_ZONE on every new physical connection).
	Timezone string `koanf:"timezone" json:"timezone" yaml:"timezone" toml:"timezone" mapstructure:"timezone"`

	Pool  PoolConfig  `koanf:"pool" json:"pool" yaml:"pool" toml:"pool" mapstructure:"pool"`
	Query QueryConfig `koanf:"query" json:"query" yaml:"query" toml:"query" mapstructure:"query"`
	TLS   TLSConfig   `koanf:"tls" json:"tls" yaml:"tls" toml:"tls" mapstructure:"tls"`

	PostgreSQL PostgreSQLConfig `koanf:"postgresql" json:"postgresql" yaml:"postgresql" toml:"postgresql" mapstructure:"postgresql"`
	Oracle     OracleConfig     `koanf:"oracle" json:"oracle" yaml:"oracle" toml:"oracle" mapstructure:"oracle"`

	// Manager applies only to the primary Config.Database, whose single
	// database.DbManager also caches named databases.<name> and per-tenant handles.
	Manager DatabaseManagerConfig `koanf:"manager" json:"manager" yaml:"manager" toml:"manager" mapstructure:"manager"`
}

// DatabaseManagerConfig holds database manager (key-cached connection pool)
// lifecycle settings. Per-mode defaults are documented on each field.
type DatabaseManagerConfig struct {
	// MaxSize is the maximum number of active database handles. 0 = use default
	// (10 single-tenant / tenant limit multi-tenant); negative values are invalid.
	MaxSize int `koanf:"maxsize" json:"maxsize" yaml:"maxsize" toml:"maxsize" mapstructure:"maxsize"`

	// IdleTTL is the idle timeout before a database handle is closed.
	// Default: 1h single-tenant / 30m multi-tenant.
	IdleTTL time.Duration `koanf:"idlettl" json:"idlettl" yaml:"idlettl" toml:"idlettl" mapstructure:"idlettl"`

	// CleanupInterval is how often the cleanup goroutine runs. Default: 5m.
	CleanupInterval time.Duration `koanf:"cleanupinterval" json:"cleanupinterval" yaml:"cleanupinterval" toml:"cleanupinterval" mapstructure:"cleanupinterval"`
}

func (c DatabaseManagerConfig) isSet() bool {
	return c != (DatabaseManagerConfig{})
}

// PoolConfig holds connection pool settings.
// Production-safe defaults are applied automatically when database is configured:
//   - Max.Connections: 25 (maximum open connections)
//   - Idle.Connections: tracks Max.Connections (idle cap, avoids connection churn)
//   - Idle.Time: 5m (close idle connections before NAT/firewall timeout)
//   - Lifetime.Max: 30m (periodic connection recycling)
//   - KeepAlive.Enabled: true (TCP keep-alive probes)
//   - KeepAlive.Interval: 60s (probe interval, below typical NAT timeouts)
type PoolConfig struct {
	Max       PoolMaxConfig       `koanf:"max" json:"max" yaml:"max" toml:"max" mapstructure:"max"`
	Idle      PoolIdleConfig      `koanf:"idle" json:"idle" yaml:"idle" toml:"idle" mapstructure:"idle"`
	Lifetime  LifetimeConfig      `koanf:"lifetime" json:"lifetime" yaml:"lifetime" toml:"lifetime" mapstructure:"lifetime"`
	KeepAlive PoolKeepAliveConfig `koanf:"keepalive" json:"keepalive" yaml:"keepalive" toml:"keepalive" mapstructure:"keepalive"`
}

// PoolMaxConfig holds maximum connections settings.
type PoolMaxConfig struct {
	// Connections is the maximum number of open connections to the database.
	// Default: 25. Set based on your workload and database server capacity.
	Connections int32 `koanf:"connections" json:"connections" yaml:"connections" toml:"connections" mapstructure:"connections"`
}

// PoolIdleConfig holds idle connections settings.
type PoolIdleConfig struct {
	// Connections is the maximum number of idle connections kept open in the pool.
	// This is a cap (database/sql clamps it to Max.Connections), not a floor — the
	// pool does not pre-warm connections.
	// Default: tracks Max.Connections. Keeping idle below max causes the pool to
	// churn physical connections under sustained load; set a lower value only when
	// you deliberately want to release idle connections back to the database.
	Connections int32 `koanf:"connections" json:"connections" yaml:"connections" toml:"connections" mapstructure:"connections"`

	// Time is the maximum duration an idle connection may remain unused before closing.
	// This prevents stale connections from accumulating when traffic decreases.
	// Default: 5m. Should be shorter than NAT/firewall idle timeouts (AWS: 350s, GCP: 30s).
	// Combined with KeepAlive, connections are recycled before becoming stale.
	Time time.Duration `koanf:"time" json:"time" yaml:"time" toml:"time" mapstructure:"time"`
}

// LifetimeConfig holds maximum lifetime settings for connections.
type LifetimeConfig struct {
	// Max is the maximum duration a connection may be reused before closing.
	// This forces periodic connection recycling for memory hygiene, DNS re-resolution,
	// and server-side resource cleanup.
	// Default: 30m. Set to 0 for no lifetime limit (not recommended for cloud deployments).
	Max time.Duration `koanf:"max" json:"max" yaml:"max" toml:"max" mapstructure:"max"`
}

// PoolKeepAliveConfig holds TCP keep-alive settings for database connections.
// TCP Keep-Alive sends periodic probes to prevent NAT gateways, load balancers,
// and firewalls from dropping idle connections. This is essential for cloud
// deployments (AWS, GCP, Azure) where infrastructure typically has idle
// connection timeouts (e.g., AWS NAT Gateway: 350 seconds).
type PoolKeepAliveConfig struct {
	// Enabled enables TCP keep-alive probes on database connections.
	// Default: true. Recommended for all cloud deployments.
	//
	// A pointer is used so an absent key (nil) is distinguishable from an
	// explicit false: validation defaults nil to true, but an explicit
	// enabled=false is always honored — even when Interval is left at its
	// zero default. Use IsEnabled for nil-safe reads.
	Enabled *bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	// Interval is the time between keep-alive probes (TCP_KEEPINTVL).
	// The kernel sends a probe every Interval to keep the connection alive.
	// Default: 60s. Should be less than NAT/LB idle timeout (AWS: 350s, GCP: 600s).
	Interval time.Duration `koanf:"interval" json:"interval" yaml:"interval" toml:"interval" mapstructure:"interval"`
}

// IsEnabled reports whether TCP keep-alive is enabled, treating an absent
// (nil) Enabled as disabled. After config validation Enabled is always
// non-nil; the nil guard protects direct struct construction (e.g. tests)
// that bypasses validation.
func (c PoolKeepAliveConfig) IsEnabled() bool {
	return c.Enabled != nil && *c.Enabled
}

// QueryConfig holds settings related to query logging and slow query detection.
type QueryConfig struct {
	Slow SlowQueryConfig `koanf:"slow" json:"slow" yaml:"slow" toml:"slow" mapstructure:"slow"`
	Log  QueryLogConfig  `koanf:"log" json:"log" yaml:"log" toml:"log" mapstructure:"log"`
}

// SlowQueryConfig holds settings for slow query detection.
type SlowQueryConfig struct {
	// Threshold is the elapsed time above which a successful operation logs at WARN.
	// Default: 200ms.
	Threshold time.Duration `koanf:"threshold" json:"threshold" yaml:"threshold" toml:"threshold" mapstructure:"threshold"`

	// Enabled turns the slow query WARN on. Default: true. A pointer, so a section that
	// omits the key, or a DatabaseConfig built by hand, keeps the WARN: only an explicit
	// false turns it off (ADR-208). Use IsEnabled for nil-safe reads.
	Enabled *bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`
}

// IsEnabled reports whether slow operations log at WARN, treating an absent (nil) Enabled
// as enabled. Validation leaves nil in place, unlike PoolKeepAliveConfig.Enabled.
func (c SlowQueryConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

// QueryLogConfig holds settings for query logging.
type QueryLogConfig struct {
	Parameters bool `koanf:"parameters" json:"parameters" yaml:"parameters" toml:"parameters" mapstructure:"parameters"`
	MaxLength  int  `koanf:"max" json:"max" yaml:"max" toml:"max" mapstructure:"max"`
}

// TLSConfig holds TLS/SSL settings for database connections.
type TLSConfig struct {
	Mode     string `koanf:"mode" json:"mode" yaml:"mode" toml:"mode" mapstructure:"mode"`
	CertFile string `koanf:"cert" json:"cert" yaml:"cert" toml:"cert" mapstructure:"cert"`
	KeyFile  string `koanf:"key" json:"key" yaml:"key" toml:"key" mapstructure:"key"`
	CAFile   string `koanf:"ca" json:"ca" yaml:"ca" toml:"ca" mapstructure:"ca"`
}

// ServerTLSConfig enables HTTPS on the HTTP server listener. Each PEM piece
// comes from a file path (*File) or a base64-encoded PEM string (*Value) —
// exactly one source per piece. Zero value = TLS disabled (plaintext
// listener, today's behavior). ClientAuth turns on client-certificate
// verification against the ClientCA* bundle (ADR-130).
type ServerTLSConfig struct {
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	CertFile  string `koanf:"certfile" json:"certfile" yaml:"certfile" toml:"certfile" mapstructure:"certfile"`
	CertValue string `koanf:"certvalue" json:"certvalue" yaml:"certvalue" toml:"certvalue" mapstructure:"certvalue"`
	KeyFile   string `koanf:"keyfile" json:"keyfile" yaml:"keyfile" toml:"keyfile" mapstructure:"keyfile"`
	KeyValue  string `koanf:"keyvalue" json:"keyvalue" yaml:"keyvalue" toml:"keyvalue" mapstructure:"keyvalue"`

	// MinVersion: "" or "1.2" (default floor) | "1.3".
	MinVersion string `koanf:"minversion" json:"minversion" yaml:"minversion" toml:"minversion" mapstructure:"minversion"`

	// ClientAuth: "" (no client certs) | "verify" (verify a cert if the
	// client sends one; certless clients still accepted) | "require-verify"
	// (full mTLS: certificate required AND verified against ClientCA*). The
	// stdlib's unverified modes (request/require) are deliberately not
	// exposed.
	ClientAuth    string `koanf:"clientauth" json:"clientauth" yaml:"clientauth" toml:"clientauth" mapstructure:"clientauth"`
	ClientCAFile  string `koanf:"clientcafile" json:"clientcafile" yaml:"clientcafile" toml:"clientcafile" mapstructure:"clientcafile"`
	ClientCAValue string `koanf:"clientcavalue" json:"clientcavalue" yaml:"clientcavalue" toml:"clientcavalue" mapstructure:"clientcavalue"`
}

// ForwardedClientCertConfig consumes the client-certificate identity an AWS
// ALB forwards after terminating mutual TLS (X-Amzn-Mtls-Clientcert-*
// headers, verify mode). Enabling it is an explicit operator assertion that
// an mTLS-verify ALB listener fronts this service, direct target access is
// closed (security groups), and the target group is reachable only through
// that listener — the headers are trusted on that deployment posture alone.
// AWS does not document sanitization of client-supplied copies of these
// headers; see wiki/forwarded_client_cert.md for the trust model.
type ForwardedClientCertConfig struct {
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Require rejects (401) any non-probe request whose identity headers are
	// absent (neither -Subject nor -Serial-Number present); a malformed -Leaf
	// alone never rejects. False = parse-and-expose only.
	Require bool `koanf:"require" json:"require" yaml:"require" toml:"require" mapstructure:"require"`
}

// PostgreSQLConfig holds PostgreSQL-specific database settings.
type PostgreSQLConfig struct {
	Schema string `koanf:"schema" json:"schema" yaml:"schema" toml:"schema" mapstructure:"schema"`
}

// OracleConfig holds Oracle-specific database settings.
type OracleConfig struct {
	Service ServiceConfig `koanf:"service" json:"service" yaml:"service" toml:"service" mapstructure:"service"`
}

// ServiceConfig holds Oracle service connection settings.
type ServiceConfig struct {
	Name string `koanf:"name" json:"name" yaml:"name" toml:"name" mapstructure:"name"`
	SID  string `koanf:"sid" json:"sid" yaml:"sid" toml:"sid" mapstructure:"sid"`
}

// CacheConfig holds cache backend settings.
// Production-safe defaults are applied automatically when cache is enabled.
type CacheConfig struct {
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Critical fails /ready with 503 when the cache probe errors. Absent means
	// non-critical (ADR-094), so a plain bool: no koanf default is registered
	// (#1316). Read through Config.IsCacheCritical. See wiki/cache.md#readiness.
	Critical bool               `koanf:"critical" json:"critical" yaml:"critical" toml:"critical" mapstructure:"critical"`
	Type     string             `koanf:"type" json:"type" yaml:"type" toml:"type" mapstructure:"type"` // redis
	Redis    RedisConfig        `koanf:"redis" json:"redis" yaml:"redis" toml:"redis" mapstructure:"redis"`
	Manager  CacheManagerConfig `koanf:"manager" json:"manager" yaml:"manager" toml:"manager" mapstructure:"manager"`

	// LoadTimeout bounds each cache leg of cache.LoadThrough — the lookup and the
	// detached write-back — so a slow-but-reachable cache cannot spend the caller's
	// whole request budget before the origin loader runs. Default 500ms; 0 means
	// "unset, use the default" and a negative value is rejected, so there is no way
	// to express an unbounded leg. Per-tenant values are honored: the bound travels
	// on the resolved cache instance, not on a process-wide global.
	// See wiki/cache.md#load-through-reads.
	LoadTimeout time.Duration `koanf:"loadtimeout" json:"loadtimeout" yaml:"loadtimeout" toml:"loadtimeout" mapstructure:"loadtimeout"`
}

// DeclareConfig holds settings for the declare pass. Today that is the STARTUP
// pass only; ADR-113's per-channel-generation redeclare pass has no settings here.
type DeclareConfig struct {
	// ExternalWait bounds an in-process wait for an EXTERNAL exchange that does
	// not exist yet, so a consumer can deploy before the service that owns it.
	// Zero — the default — aborts at once. It engages on the control-plane
	// startup pass (single-tenant, or multi-tenant under messaging.tenancy:
	// shared) and only for a service that declared consumers; a per-tenant lazy
	// pass never waits. Deliberately has no ceiling. See ADR-119 for the rules.
	ExternalWait time.Duration `koanf:"externalwait" json:"externalwait" yaml:"externalwait" toml:"externalwait" mapstructure:"externalwait"`
}

// CacheManagerConfig holds cache manager lifecycle settings.
// Production-safe defaults are applied automatically:
//   - MaxSize: 100 (maximum tenant cache instances, single-tenant; multi-tenant
//     scales to multitenant.limits.tenants when unset)
//   - IdleTTL: 15m (idle timeout per cache)
//   - CleanupInterval: 5m (cleanup goroutine frequency)
type CacheManagerConfig struct {
	// MaxSize is the maximum number of active cache instances. 0 = use default
	// (100 single-tenant; in multi-tenant mode zero is preserved so
	// app.ManagerConfigBuilder scales the pool to multitenant.limits.tenants);
	// negative values are invalid.
	MaxSize int `koanf:"maxsize" json:"maxsize" yaml:"maxsize" toml:"maxsize" mapstructure:"maxsize"`

	// IdleTTL is the idle timeout before cache instances are closed.
	// Default: 15m. Set lower for memory-constrained environments.
	IdleTTL time.Duration `koanf:"idlettl" json:"idlettl" yaml:"idlettl" toml:"idlettl" mapstructure:"idlettl"`

	// CleanupInterval is how often the cleanup goroutine runs.
	// Default: 5m. Should be less than IdleTTL for effective cleanup.
	CleanupInterval time.Duration `koanf:"cleanupinterval" json:"cleanupinterval" yaml:"cleanupinterval" toml:"cleanupinterval" mapstructure:"cleanupinterval"`
}

// RedisConfig holds Redis-specific cache settings.
type RedisConfig struct {
	Host string `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`
	Port int    `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
	// Username is the Redis ACL user to authenticate as (AUTH <username> <password>);
	// empty authenticates as the implicit "default" user, today's behavior. Requires
	// Password: the driver sends no AUTH at all when the password is empty, so a name
	// on its own is refused at startup rather than dialed as the default user.
	Username string `koanf:"username" json:"username" yaml:"username" toml:"username" mapstructure:"username"`
	// Mode selects the protocol the client speaks: "standalone" (the default) or
	// "cluster". Cluster is required by an endpoint that answers MOVED to a
	// single-node client — Amazon ElastiCache Serverless exposes one such address
	// — and the one address is then a configuration endpoint the client follows
	// the slot map from. Under cluster, Database must be 0: the cluster client
	// has no database selection, so a non-zero value is refused at startup rather
	// than silently dropped.
	Mode     string `koanf:"mode" json:"mode" yaml:"mode" toml:"mode" mapstructure:"mode"`
	Password string `koanf:"password" json:"password" yaml:"password" toml:"password" mapstructure:"password"`
	Database int    `koanf:"database" json:"database" yaml:"database" toml:"database" mapstructure:"database"`
	// KeyPrefix namespaces every key this cache writes as <prefix>:<key>, so two
	// services on one endpoint cannot overwrite each other. It is ONE segment and may
	// not contain ':', which is what keeps that promise for every caller key.
	// Tri-state: absent (nil) takes app.name, and an explicit value — including the
	// empty string, which opts out of prefixing entirely — is honored as given. Under
	// multi-tenancy the tenant id folds in after the prefix (<prefix>:<tenantID>:<key>),
	// and a tenant's explicit empty string still leaves the tenant id: cross-tenant
	// isolation is not optional.
	// Deliberately has no koanf default — one would fill the absent arm and make the
	// app.name default unreachable.
	KeyPrefix       *string       `koanf:"keyprefix" json:"keyprefix" yaml:"keyprefix" toml:"keyprefix" mapstructure:"keyprefix"`
	PoolSize        int           `koanf:"poolsize" json:"poolsize" yaml:"poolsize" toml:"poolsize" mapstructure:"poolsize"`
	DialTimeout     time.Duration `koanf:"dialtimeout" json:"dialtimeout" yaml:"dialtimeout" toml:"dialtimeout" mapstructure:"dialtimeout"`
	ReadTimeout     time.Duration `koanf:"readtimeout" json:"readtimeout" yaml:"readtimeout" toml:"readtimeout" mapstructure:"readtimeout"`
	WriteTimeout    time.Duration `koanf:"writetimeout" json:"writetimeout" yaml:"writetimeout" toml:"writetimeout" mapstructure:"writetimeout"`
	MaxRetries      int           `koanf:"maxretries" json:"maxretries" yaml:"maxretries" toml:"maxretries" mapstructure:"maxretries"`
	MinRetryBackoff time.Duration `koanf:"minretrybackoff" json:"minretrybackoff" yaml:"minretrybackoff" toml:"minretrybackoff" mapstructure:"minretrybackoff"`
	MaxRetryBackoff time.Duration `koanf:"maxretrybackoff" json:"maxretrybackoff" yaml:"maxretrybackoff" toml:"maxretrybackoff" mapstructure:"maxretrybackoff"`

	TLS RedisTLSConfig `koanf:"tls" json:"tls" yaml:"tls" toml:"tls" mapstructure:"tls"`
}

// RedisTLSConfig enables TLS on the Redis client connection. Each PEM piece
// comes from a file path (*File) or a base64-encoded PEM string (*Value) — at
// most one source per piece. Zero value = plaintext, today's behavior; an
// enabled block with no material at all verifies against the system roots.
// Unlike the server listener, staged material under enabled:false is an error,
// not a warning: a silently plaintext cache connection is the failure mode this
// config exists to prevent.
type RedisTLSConfig struct {
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	CAFile    string `koanf:"cafile" json:"cafile" yaml:"cafile" toml:"cafile" mapstructure:"cafile"`
	CAValue   string `koanf:"cavalue" json:"cavalue" yaml:"cavalue" toml:"cavalue" mapstructure:"cavalue"`
	CertFile  string `koanf:"certfile" json:"certfile" yaml:"certfile" toml:"certfile" mapstructure:"certfile"`
	CertValue string `koanf:"certvalue" json:"certvalue" yaml:"certvalue" toml:"certvalue" mapstructure:"certvalue"`
	KeyFile   string `koanf:"keyfile" json:"keyfile" yaml:"keyfile" toml:"keyfile" mapstructure:"keyfile"`
	KeyValue  string `koanf:"keyvalue" json:"keyvalue" yaml:"keyvalue" toml:"keyvalue" mapstructure:"keyvalue"`

	// ServerName overrides the SNI/verification hostname; empty defaults to the
	// Redis host.
	ServerName string `koanf:"servername" json:"servername" yaml:"servername" toml:"servername" mapstructure:"servername"`

	// MinVersion: "" or "1.2" (default floor) | "1.3".
	MinVersion string `koanf:"minversion" json:"minversion" yaml:"minversion" toml:"minversion" mapstructure:"minversion"`
}

// LogConfig holds logging settings. See OutputConfig.Format for the
// rendering-mode selector (auto/console/json) and the legacy Pretty override.
type LogConfig struct {
	Level  string       `koanf:"level" json:"level" yaml:"level" toml:"level" mapstructure:"level"`
	Pretty bool         `koanf:"pretty" json:"pretty" yaml:"pretty" toml:"pretty" mapstructure:"pretty"`
	Output OutputConfig `koanf:"output" json:"output" yaml:"output" toml:"output" mapstructure:"output"`

	// SensitiveFields extends logger.DefaultFilterConfig with extra field
	// names whose values must be masked in log output. Matching is
	// case-insensitive substring on the field name, so "pan" masks "pan",
	// "card_pan", and "panHash" — not the reverse; "primary_account_number"
	// is its own default needle.
	// Use this for PAN variants and service-specific PII (SSN, tax ID, etc.) without writing
	// Go code. For full control over the FilterConfig (e.g., custom MaskValue
	// or opting out of defaults), set app.Options.LoggerFilterConfig instead;
	// that field takes precedence over this one.
	SensitiveFields []string `koanf:"sensitivefields" json:"sensitivefields" yaml:"sensitivefields" toml:"sensitivefields" mapstructure:"sensitivefields"`
}

// OutputConfig holds log output settings.
//
// Format selects the rendering mode for stdout, evaluated case-insensitively:
//   - "auto" (default): console output only when stdout is a terminal AND OTLP
//     log export is not active; otherwise JSON.
//   - "console" / "pretty": always console (colored).
//   - "json" / "structured": always JSON.
//
// LogConfig.Pretty=true is a legacy override that always forces console output.
// Console output is incompatible with OTLP log export — that combination
// panics at startup via logger.WithOTelProvider.
type OutputConfig struct {
	Format string `koanf:"format" json:"format" yaml:"format" toml:"format" mapstructure:"format"`
}

// MessagingConfig holds messaging/broker settings.
// Production-safe defaults are applied unconditionally at startup — even when
// messaging.broker.url is unset (see config/messaging_section.go: normalizeMessaging).
type MessagingConfig struct {
	Broker    BrokerConfig             `koanf:"broker" json:"broker" yaml:"broker" toml:"broker" mapstructure:"broker"`
	Reconnect ReconnectConfig          `koanf:"reconnect" json:"reconnect" yaml:"reconnect" toml:"reconnect" mapstructure:"reconnect"`
	Publisher PublisherPoolConfig      `koanf:"publisher" json:"publisher" yaml:"publisher" toml:"publisher" mapstructure:"publisher"`
	Streams   StreamsConfig            `koanf:"streams" json:"streams" yaml:"streams" toml:"streams" mapstructure:"streams"`
	Consumers MessagingConsumersConfig `koanf:"consumers" json:"consumers" yaml:"consumers" toml:"consumers" mapstructure:"consumers"`
	Declare   DeclareConfig            `koanf:"declare" json:"declare" yaml:"declare" toml:"declare" mapstructure:"declare"`

	// Tenancy selects which key the messaging kind's consumers and publishers are
	// resolved and replayed under when multitenant.enabled is true:
	//   - "per-tenant" (default): one client per tenant, replayed lazily from
	//     multitenant.tenants.<id>.messaging or the resource source.
	//   - "shared": one control-plane client resolved via the empty ("") key —
	//     the root messaging: block, or whatever a custom resource source returns
	//     for "". Consumers replay once at boot and the tenant travels as the
	//     x-tenant-id stamp. That is the contract this key names; it is served
	//     from the classic-lane slice onward, and the config layer accepts it
	//     first so the two land as reviewable steps. See wiki/messaging.md and
	//     ADR-087.
	// In single-tenant mode both values behave identically.
	Tenancy string `koanf:"tenancy" json:"tenancy" yaml:"tenancy" toml:"tenancy" mapstructure:"tenancy"`

	// Seal holds the producer-side AMQP payload-sealing settings.
	Seal SealConfig `koanf:"seal" json:"seal" yaml:"seal" toml:"seal" mapstructure:"seal"`

	// PublishTimeout is the aggregate per-publish bound: when set (> 0), the whole
	// publish — readiness pre-flight plus the entire retry loop — runs under a
	// context deadline of this duration, layered under any tighter caller deadline.
	// Unset or zero is unbounded (the pre-key behavior). Startup rejects a negative
	// value, and any value below messaging.reconnect.readytimeout +
	// messaging.reconnect.connectiontimeout, which could truncate a healthy
	// cold-path first attempt into a false failure. A value below
	// reconnect.maxpublishattempts × reconnect.connectiontimeout deliberately
	// lowers the effective retry count, and is accepted without a warning.
	// The bound governs waiting, not an in-flight socket write: waiting for the
	// publish slot is bounded by the deadline, the socket write is not.
	// amqp091-go's PublishWithContext checks the context only before it starts,
	// so a broker that stops reading can hold that one publish past the deadline
	// until the write returns; the publishers queued behind it acquire the slot
	// under their own context and are released at their own deadlines with
	// context.DeadlineExceeded.
	// See wiki/messaging.md#aggregate-publish-bound-publishtimeout.
	PublishTimeout time.Duration `koanf:"publishtimeout" json:"publishtimeout" yaml:"publishtimeout" toml:"publishtimeout" mapstructure:"publishtimeout"`
}

// MessagingConsumersConfig holds the consume side's deployment choices.
type MessagingConsumersConfig struct {
	// Critical fails /ready with 503 once a declared consumer's supervisor has been
	// unable to re-subscribe for a full failure streak. Absent means non-critical
	// (ADR-094), so a plain bool: no koanf default is registered. Read through
	// Config.IsMessagingConsumersCritical. See wiki/messaging.md.
	Critical bool `koanf:"critical" json:"critical" yaml:"critical" toml:"critical" mapstructure:"critical"`
}

// SealConfig holds the producer's payload-sealing choices. Key material itself
// lives in keystore.keys; this block only selects among provisioned generations.
type SealConfig struct {
	// Active is the Activation selector: Logical kid -> generation ("v2") that
	// seals new traffic. Its domain is every Logical kid the producer resolves,
	// sign and encrypt alike. Absent for a family with exactly one provisioned
	// generation, that one is active; with several, startup refuses to guess.
	// The value grammar is ^v[1-9][0-9]*$ (checked here); resolution against
	// the keystore is keystore.ActiveGeneration. A dotted family is written
	// nested (active: {payments: {sign: v2}}) and set from any shell as
	// MESSAGING_SEAL_ACTIVE_PAYMENTS_SIGN=v2 (ADR-144); a hyphenated family
	// is settable by variable only where the runtime permits '-' in a
	// variable name (ADR-090).
	Active map[string]string `koanf:"active" json:"active" yaml:"active" toml:"active" mapstructure:"active"`
}

// StreamsConfig holds native RabbitMQ stream-protocol settings (consumption).
// Requires single-tenant mode or messaging.tenancy: shared, which consumes once
// on the control-plane key: multitenant.enabled together with a stream URI under
// per-tenant tenancy is a startup validation error (see config/messaging_section.go:
// checkMessagingStreams).
type StreamsConfig struct {
	// URI is the stream-protocol endpoint, scheme rabbitmq-stream:// (or
	// rabbitmq-stream+tls://), default port 5552. Required when any module
	// declares stream consumers. Deliberately NOT derived from
	// messaging.broker.url — the stream protocol is a separate listener that a
	// deployment may not expose at all (explicit > implicit).
	URI string `koanf:"uri" json:"uri" yaml:"uri" toml:"uri" mapstructure:"uri"`

	// AddressResolver pins the client to a single entry point (load balancer,
	// NAT, or Docker port mapping), which the broker's own metadata cannot
	// describe. Set both fields or neither.
	AddressResolver StreamsAddressResolverConfig `koanf:"addressresolver" json:"addressresolver" yaml:"addressresolver" toml:"addressresolver" mapstructure:"addressresolver"`

	// OffsetStore tunes how often successfully handled offsets are committed
	// server-side.
	OffsetStore StreamsOffsetStoreConfig `koanf:"offsetstore" json:"offsetstore" yaml:"offsetstore" toml:"offsetstore" mapstructure:"offsetstore"`
}

// StreamsAddressResolverConfig pins stream connections to one advertised endpoint.
type StreamsAddressResolverConfig struct {
	// Host is the entry-point hostname clients dial instead of the address the
	// broker advertises in its metadata response.
	Host string `koanf:"host" json:"host" yaml:"host" toml:"host" mapstructure:"host"`

	// Port is the entry-point port. Must be 1-65535 when Host is set.
	Port int `koanf:"port" json:"port" yaml:"port" toml:"port" mapstructure:"port"`
}

// StreamsOffsetStoreConfig tunes the server-side offset commit cadence.
// Offsets are only ever committed AFTER a handler returned successfully, so
// these keys trade commit traffic against how much already-handled work a
// crash replays.
type StreamsOffsetStoreConfig struct {
	// CountBeforeStorage is how many successfully handled messages accumulate
	// before the offset is committed. Default: 500. Must be >= 0 (0 applies the default).
	CountBeforeStorage int `koanf:"countbeforestorage" json:"countbeforestorage" yaml:"countbeforestorage" toml:"countbeforestorage" mapstructure:"countbeforestorage"`

	// FlushInterval is how long after the last commit a pending offset is
	// committed even if CountBeforeStorage was not reached. Default: 5s.
	// Must be >= 0 (0 applies the default).
	FlushInterval time.Duration `koanf:"flushinterval" json:"flushinterval" yaml:"flushinterval" toml:"flushinterval" mapstructure:"flushinterval"`
}

// ReconnectConfig holds AMQP reconnection settings.
// Production-safe defaults are applied automatically:
//   - Delay: 5s (reconnect backoff base and stability window of connections and of the registry client's channel)
//   - ReinitDelay: 2s (delay after a channel that failed to open)
//   - ResendDelay: 5s (delay before retrying failed publishes)
//   - ConnectionTimeout: 30s (per-publish broker ACK/NACK confirmation wait)
//   - ReadyTimeout: 5s (each wait a publish makes for a not-ready client)
//   - MaxPublishAttempts: 5 (bounded publish retry attempts before giving up)
//   - MaxDelay: 60s (cap of every reconnect backoff ladder)
type ReconnectConfig struct {
	// Delay is the base of the full-jitter reconnect backoff, an upper bound
	// rather than a minimum spacing. A redial after a connection that stayed up
	// at least Delay waits U[0, Delay); after a dial failure or a connection that
	// closed sooner, the wait climbs from up to 2*Delay toward MaxDelay. On the
	// registry's client a channel that closed sooner climbs the same way before it
	// is re-opened; one that stayed open at least Delay, and any channel of a
	// publisher client, is re-opened at once.
	// Default: 5s. Set higher for unstable networks.
	Delay time.Duration `koanf:"delay" json:"delay" yaml:"delay" toml:"delay" mapstructure:"delay"`

	// ReinitDelay is the delay after a channel that failed to open.
	// Default: 2s.
	ReinitDelay time.Duration `koanf:"reinitdelay" json:"reinitdelay" yaml:"reinitdelay" toml:"reinitdelay" mapstructure:"reinitdelay"`

	// ResendDelay is the delay before retrying a failed publish operation.
	// Default: 5s.
	ResendDelay time.Duration `koanf:"resenddelay" json:"resenddelay" yaml:"resenddelay" toml:"resenddelay" mapstructure:"resenddelay"`

	// ConnectionTimeout is the per-publish broker confirmation timeout — how long a
	// confirmed publish waits for the broker's ACK/NACK before the attempt is retried.
	// The TCP/AMQP connection dial itself is bounded by amqp091-go's amqp.Dial default,
	// not by this value. Default: 30s. Set higher for high-latency networks.
	ConnectionTimeout time.Duration `koanf:"connectiontimeout" json:"connectiontimeout" yaml:"connectiontimeout" toml:"connectiontimeout" mapstructure:"connectiontimeout"`

	// ReadyTimeout bounds each wait a publish makes for a not-ready client: before
	// the bounded retry loop (cold start or mid-reconnect), and inside any attempt
	// that finds the client between channels. The wait does not consume a
	// MaxPublishAttempts slot. Default: 5s. Must be >= 0.
	ReadyTimeout time.Duration `koanf:"readytimeout" json:"readytimeout" yaml:"readytimeout" toml:"readytimeout" mapstructure:"readytimeout"`

	// MaxPublishAttempts bounds the per-publish retry loop: after this many failed
	// attempts a publish returns an error instead of retrying forever. This is what
	// lets the outbox relay regain control and advance an event's retry_count.
	// Default: 5. Must be >= 1 (0 applies the default).
	MaxPublishAttempts int `koanf:"maxpublishattempts" json:"maxpublishattempts" yaml:"maxpublishattempts" toml:"maxpublishattempts" mapstructure:"maxpublishattempts"`

	// MaxDelay caps the reconnect backoff: the dial-failure ladder and the
	// ladders of connections, and of the registry client's channel, that close within
	// Delay of opening.
	// Default: 60s. Prevents unbounded delays during prolonged outages.
	MaxDelay time.Duration `koanf:"maxdelay" json:"maxdelay" yaml:"maxdelay" toml:"maxdelay" mapstructure:"maxdelay"`
}

// PublisherPoolConfig holds publisher cache/pool settings.
// Production-safe defaults are applied automatically:
//   - MaxCached: 50, or 0 kept for tenant-limit scaling under multi-tenant per-tenant tenancy
//   - IdleTTL: 1h, or 10m under multi-tenant per-tenant tenancy (time before idle publishers are evicted)
//   - CleanupInterval: 2m (cleanup goroutine frequency)
type PublisherPoolConfig struct {
	// MaxCached is the maximum number of publisher clients to keep in the cache, one
	// cap across all keys. Default: 50, except under multitenant.enabled with
	// messaging.tenancy per-tenant, where zero is kept so the pool scales to
	// multitenant.limits.tenants. Set higher for applications with many tenants.
	MaxCached int `koanf:"maxcached" json:"maxcached" yaml:"maxcached" toml:"maxcached" mapstructure:"maxcached"`

	// IdleTTL is the time after which idle publisher clients are evicted.
	// Default: 10m under multitenant.enabled with messaging.tenancy per-tenant, 1h
	// otherwise, including tenancy shared (see config/messaging_section.go:
	// applyMessagingDefaults). Set lower for memory-constrained environments.
	IdleTTL time.Duration `koanf:"idlettl" json:"idlettl" yaml:"idlettl" toml:"idlettl" mapstructure:"idlettl"`

	// CleanupInterval is how often the publisher-pool cleanup goroutine runs.
	// Default: 2m. Should be less than IdleTTL for effective cleanup.
	CleanupInterval time.Duration `koanf:"cleanupinterval" json:"cleanupinterval" yaml:"cleanupinterval" toml:"cleanupinterval" mapstructure:"cleanupinterval"`
}

// BrokerConfig holds message broker connection settings.
type BrokerConfig struct {
	URL string `koanf:"url" json:"url" yaml:"url" toml:"url" mapstructure:"url"`
}

// MultitenantConfig holds multi-tenant specific settings.
type MultitenantConfig struct {
	Enabled  bool                   `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`
	Resolver ResolverConfig         `koanf:"resolver" json:"resolver" yaml:"resolver" toml:"resolver" mapstructure:"resolver"`
	Limits   LimitsConfig           `koanf:"limits" json:"limits" yaml:"limits" toml:"limits" mapstructure:"limits"`
	Tenants  map[string]TenantEntry `koanf:"tenants" json:"tenants" yaml:"tenants" toml:"tenants" mapstructure:"tenants"`
}

// TenantEntry represents a single tenant's resource configuration
type TenantEntry struct {
	Database  DatabaseConfig        `koanf:"database" json:"database" yaml:"database" toml:"database" mapstructure:"database"`
	Messaging TenantMessagingConfig `koanf:"messaging" json:"messaging" yaml:"messaging" toml:"messaging" mapstructure:"messaging"`
	Cache     CacheConfig           `koanf:"cache" json:"cache" yaml:"cache" toml:"cache" mapstructure:"cache"`
}

// TenantMessagingConfig holds messaging configuration for a tenant
type TenantMessagingConfig struct {
	URL string `koanf:"url" json:"url" yaml:"url" toml:"url" mapstructure:"url"`
}

// ResolverConfig holds tenant resolution strategy settings.
type ResolverConfig struct {
	Type   string `koanf:"type" json:"type" yaml:"type" toml:"type" mapstructure:"type"`           // header, subdomain, path, composite
	Header string `koanf:"header" json:"header" yaml:"header" toml:"header" mapstructure:"header"` // default: X-Tenant-ID
	Domain string `koanf:"domain" json:"domain" yaml:"domain" toml:"domain" mapstructure:"domain"` // e.g., api.example.com or .api.example.com (leading dot optional; hosts match it ASCII case-insensitively)
	// Proxies lets the subdomain resolver read X-Forwarded-Host, only from a trusted
	// immediate peer (loopback, link-local, private, unix socket, or server.trustedproxies),
	// taking the header's last entry. An untrusted peer that sends it gets 400 (ADR-140).
	Proxies bool               `koanf:"proxies" json:"proxies" yaml:"proxies" toml:"proxies" mapstructure:"proxies"`
	Path    PathResolverConfig `koanf:"path" json:"path" yaml:"path" toml:"path" mapstructure:"path"` // path-segment resolver settings
	// Order controls composite sub-resolver precedence (type: composite only) and
	// is REQUIRED when type is composite — there is no implicit default; a
	// composite config with an empty Order fails validation. Valid entries:
	// header, subdomain, path. A sub-resolver named in Order must also be
	// configured: Validate REJECTS a composite naming path without
	// path.segment > 0, or subdomain without a domain. A config that bypasses
	// Validate is held to the same rules by the server (ValidateResolver), so
	// it refuses to start instead. See DefaultResolverOrder for the
	// recommended value and the rationale for not defaulting it.
	Order []string `koanf:"order" json:"order" yaml:"order" toml:"order" mapstructure:"order"`
}

// PathResolverConfig holds settings for the path-segment tenant resolver.
//
// Segment is 1-indexed: 1 = first non-empty path part after the leading slash.
// Prefix is an optional gate — when set, only requests whose path equals
// Prefix exactly or starts with "Prefix/" are eligible for extraction (useful
// when a service hosts both tenant-scoped and non-tenant-scoped routes).
type PathResolverConfig struct {
	Segment int    `koanf:"segment" json:"segment" yaml:"segment" toml:"segment" mapstructure:"segment"`
	Prefix  string `koanf:"prefix" json:"prefix" yaml:"prefix" toml:"prefix" mapstructure:"prefix"`
}

// LimitsConfig holds resource limits for multi-tenant operation.
type LimitsConfig struct {
	Tenants int `koanf:"tenants" json:"tenants" yaml:"tenants" toml:"tenants" mapstructure:"tenants"`
}

// DebugConfig holds debug endpoint settings.
type DebugConfig struct {
	Enabled    bool     `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`                // Enable debug endpoints
	PathPrefix string   `koanf:"pathprefix" json:"pathprefix" yaml:"pathprefix" toml:"pathprefix" mapstructure:"pathprefix"` // URL path prefix for debug endpoints
	AllowedIPs []string `koanf:"allowedips" json:"allowedips" yaml:"allowedips" toml:"allowedips" mapstructure:"allowedips"` // List of allowed IP addresses/CIDRs
	// TrustedProxies holds CIDR ranges of reverse proxies trusted to set X-Forwarded-For.
	// X-Real-IP is never honored (ADR-057, completed by ADR-080), and a default route or
	// an entry with host bits (ADR-187) is rejected at startup.
	// When empty (the default), proxy headers are IGNORED and the immediate peer
	// IP is used for the AllowedIPs check — so the allowlist cannot be bypassed by spoofing
	// X-Forwarded-For. Only set this to the CIDRs of proxies actually in front of the service.
	// Ignored is not the same as harmless to carry: an AllowedIPs grant to a loopback
	// address is refused when the request carries a relay marker (ADR-187).
	TrustedProxies []string             `koanf:"trustedproxies" json:"trustedproxies" yaml:"trustedproxies" toml:"trustedproxies" mapstructure:"trustedproxies"`
	BearerToken    string               `koanf:"bearertoken" json:"bearertoken" yaml:"bearertoken" toml:"bearertoken" mapstructure:"bearertoken"`
	Endpoints      DebugEndpointsConfig `koanf:"endpoints" json:"endpoints" yaml:"endpoints" toml:"endpoints" mapstructure:"endpoints"` // Individual endpoint settings
}

// DebugEndpointsConfig holds settings for individual debug endpoints.
type DebugEndpointsConfig struct {
	Goroutines bool `koanf:"goroutines" json:"goroutines" yaml:"goroutines" toml:"goroutines" mapstructure:"goroutines"` // Enable goroutine analysis endpoint
	GC         bool `koanf:"gc" json:"gc" yaml:"gc" toml:"gc" mapstructure:"gc"`                                         // Enable garbage collection endpoints
	Health     bool `koanf:"health" json:"health" yaml:"health" toml:"health" mapstructure:"health"`                     // Enable enhanced health endpoint
	Info       bool `koanf:"info" json:"info" yaml:"info" toml:"info" mapstructure:"info"`                               // Enable system info endpoint
}

// Source type constants
const (
	SourceTypeStatic  = "static"
	SourceTypeDynamic = "dynamic"
)

// Ledger tenancy constants (outbox.tenancy / inbox.tenancy)
const (
	TenancyPerTenant = "per-tenant"
	TenancyShared    = "shared"
)

// Tenant resolver type constants
const (
	ResolverTypeHeader    = "header"
	ResolverTypeSubdomain = "subdomain"
	ResolverTypePath      = "path"
	ResolverTypeComposite = "composite"
)

// resolverOrderEntries is the single source of truth for the valid composite
// sub-resolver names, listed in the recommended precedence order: the header
// is the only sub-resolver that participates with zero configuration (it
// always defaults to X-Tenant-ID), so listing it last means a caller-supplied
// header cannot preempt whatever the operator explicitly configured. Tenant
// resolution here is identification, not authorization.
var resolverOrderEntries = []string{ResolverTypeSubdomain, ResolverTypePath, ResolverTypeHeader}

// DefaultResolverOrder returns the recommended composite sub-resolver order as
// a fresh slice — callers may freely mutate the result. It is NOT an implicit
// default: config.Validate requires multitenant.resolver.order to be set
// explicitly for type: composite, because only the operator can know which
// sub-resolvers are attacker-reachable versus gateway-asserted in their
// deployment. It is the value to point operators at from validation error
// messages; nothing applies it as a fallback, so a composite config without
// an order fails to start even when it never passed config.Validate (ADR-185).
func DefaultResolverOrder() []string {
	return slices.Clone(resolverOrderEntries)
}

// SourceConfig controls how tenant configuration is loaded.
type SourceConfig struct {
	Type string `koanf:"type" json:"type" yaml:"type" toml:"type" mapstructure:"type"` // SourceTypeStatic for YAML config, SourceTypeDynamic for external stores
}

// OutboxConfig holds transactional outbox settings.
// Default values when outbox is enabled (AutoCreateTable is opt-in: its default
// false is the zero value, not actively applied):
//   - TableName: "gobricks_outbox"
//   - AutoCreateTable: false (opt-in; set true to create the table on first use)
//   - PollInterval: 5s (relay poll frequency)
//   - BatchSize: 100 (events per relay cycle)
//   - MaxRetries: 5 (poison-event dead-letter ceiling; connectivity failures advance
//     retry_count but are never dead-lettered by this count — see the MaxRetries field doc)
//   - RetentionPeriod: 72h (cleanup published events older than this)
//   - PublishTimeout: 60s (per-record relay publish bound)
type OutboxConfig struct {
	// Enabled activates the transactional outbox pattern.
	// When false, the outbox module is a no-op and deps.Outbox is nil.
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	// TableName is the outbox table name in the database.
	// The table segment is bounded at 49 bytes so every identifier derived from it — the
	// "idx_<name>_published" index and the "<name>_leader" companion table — stays distinct
	// under PostgreSQL's 63-byte truncation.
	// Default: "gobricks_outbox".
	TableName string `koanf:"tablename" json:"tablename" yaml:"tablename" toml:"tablename" mapstructure:"tablename"`

	// AutoCreateTable creates the outbox table on first use if it doesn't exist.
	// Default: false (opt-in). Set true to auto-create (e.g. in development); leave
	// false in production with managed migrations.
	AutoCreateTable bool `koanf:"autocreatetable" json:"autocreatetable" yaml:"autocreatetable" toml:"autocreatetable" mapstructure:"autocreatetable"`

	// DefaultExchange is the fallback AMQP exchange when Event.Exchange is empty.
	// Default: "" (empty, which publishes to the default exchange). It must fit the AMQP
	// shortstr limit (255 bytes) — a longer value makes every event that falls back to it
	// unpublishable, so the outbox module fails to start.
	DefaultExchange string `koanf:"defaultexchange" json:"defaultexchange" yaml:"defaultexchange" toml:"defaultexchange" mapstructure:"defaultexchange"`

	// PollInterval is how often the relay checks for pending events.
	// Default: 5s. Lower values reduce latency but increase database load.
	PollInterval time.Duration `koanf:"pollinterval" json:"pollinterval" yaml:"pollinterval" toml:"pollinterval" mapstructure:"pollinterval"`

	// BatchSize is the maximum number of events processed per relay cycle.
	// Default: 100. Higher values improve throughput but increase memory usage.
	BatchSize int `koanf:"batchsize" json:"batchsize" yaml:"batchsize" toml:"batchsize" mapstructure:"batchsize"`

	// MaxRetries is the retry ceiling after which a *poison* event — one of the
	// deterministic, broker-independent classes enumerated in wiki/outbox.md under
	// Retry & Dead-Lettering — is dead-lettered to status "failed" and stops being
	// retried. Connectivity failures (broker down, NACK, confirmation timeout) advance
	// retry_count but are NEVER dead-lettered by this count, so neither a prolonged outage
	// nor a transient broker fault can park healthy events. Default: 5.
	MaxRetries int `koanf:"maxretries" json:"maxretries" yaml:"maxretries" toml:"maxretries" mapstructure:"maxretries"`

	// RetentionPeriod is how long published events are kept before cleanup.
	// Set to 0 to disable automatic cleanup.
	// Default: 72h.
	RetentionPeriod time.Duration `koanf:"retentionperiod" json:"retentionperiod" yaml:"retentionperiod" toml:"retentionperiod" mapstructure:"retentionperiod"`

	// PublishTimeout bounds a single relay publish attempt so one stuck record cannot
	// block the whole relay cycle (and starve the rest of the batch). It MUST be >=
	// messaging.reconnect.connectiontimeout — the outbox module fails to start otherwise,
	// because a shorter value truncates every legitimate confirmation into a false failure
	// and re-publishes the (already-delivered) event every cycle. Default: 60s.
	PublishTimeout time.Duration `koanf:"publishtimeout" json:"publishtimeout" yaml:"publishtimeout" toml:"publishtimeout" mapstructure:"publishtimeout"`

	// Tenancy selects where the ledger lives when multitenant.enabled is true:
	//   - "per-tenant" (default): one ledger per tenant DB; relay/cleanup fan out
	//     across static multitenant.tenants.
	//   - "shared": one control-plane ledger resolved via the empty ("") key —
	//     the root database:/messaging: blocks for the built-in store, or
	//     whatever a custom resource source returns for "". Relay/cleanup run a
	//     single pass. See wiki/outbox.md and ADR-041.
	// In single-tenant mode both values behave identically.
	Tenancy string `koanf:"tenancy" json:"tenancy" yaml:"tenancy" toml:"tenancy" mapstructure:"tenancy"`

	// SuperStreams lists the super streams the relay may publish to over the native streams
	// lane. Each name must be declared as a super stream by a module's DeclareStreams; the
	// outbox declares its own publisher for each. Requires messaging.streams.uri.
	// Default: none — every event stays on the AMQP lane.
	// Listing a name here declares one publisher for it, so a super stream the outbox
	// targets cannot also be published to directly by another module in the process.
	SuperStreams []string `koanf:"superstreams" json:"superstreams" yaml:"superstreams" toml:"superstreams" mapstructure:"superstreams"`
}

// InboxConfig holds consumer-side idempotency (inbox) settings.
// The inbox is the durable complement to the outbox: it records processed event
// ids in a ledger so redeliveries are skipped. Default values when inbox is
// enabled (AutoCreateTable is opt-in: its default false is the zero value, not
// actively applied):
//   - TableName: "gobricks_inbox"
//   - AutoCreateTable: false (opt-in; set true to create the table on first use)
//   - RetentionPeriod: 168h / 7d (must exceed the broker's max redelivery window)
type InboxConfig struct {
	// Enabled activates the consumer-side inbox.
	// When false, the inbox module is a no-op and deps.Inbox is nil.
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	// TableName is the inbox ledger table name in the database.
	// Default: "gobricks_inbox". Must be unqualified (no schema prefix) because the
	// Oracle store derives a primary-key constraint name from it.
	TableName string `koanf:"tablename" json:"tablename" yaml:"tablename" toml:"tablename" mapstructure:"tablename"`

	// AutoCreateTable creates the inbox table on first use if it doesn't exist.
	// Default: false (opt-in). Set true to auto-create (e.g. in development); leave
	// false in production with managed migrations.
	AutoCreateTable bool `koanf:"autocreatetable" json:"autocreatetable" yaml:"autocreatetable" toml:"autocreatetable" mapstructure:"autocreatetable"`

	// RetentionPeriod is how long processed-event records are kept before cleanup.
	// It MUST exceed the broker's maximum redelivery window, or a late redelivery
	// could be reprocessed. The same window bounds every DLQ drain and every outbox
	// re-drive: a message replayed after its ledger row was swept is processed
	// again, so the retention period IS the replay window a deployment accepts.
	// A zero value is treated as unset and replaced by the default; increase it to
	// retain longer. Default: 168h (7 days).
	RetentionPeriod time.Duration `koanf:"retentionperiod" json:"retentionperiod" yaml:"retentionperiod" toml:"retentionperiod" mapstructure:"retentionperiod"`

	// Tenancy selects where the ledger lives when multitenant.enabled is true:
	//   - "per-tenant" (default): one dedup ledger per tenant DB; the retention
	//     cleanup job fans out across static multitenant.tenants.
	//   - "shared": one control-plane ledger resolved via the empty ("") key —
	//     the root database: block for the built-in store, or whatever a custom
	//     resource source returns for "". The cleanup job runs a single pass and
	//     ProcessOnce records/dedups against the shared ledger. See
	//     wiki/outbox.md and ADR-041.
	// In single-tenant mode both values behave identically.
	Tenancy string `koanf:"tenancy" json:"tenancy" yaml:"tenancy" toml:"tenancy" mapstructure:"tenancy"`

	// Hold configures per-tenant parking of failed stream deliveries.
	Hold InboxHoldConfig `koanf:"hold" json:"hold" yaml:"hold" toml:"hold" mapstructure:"hold"`
}

// InboxHoldConfig holds the per-tenant hold ledger's settings. A hold keeps a
// tenant's later messages behind a failed one while the rest of the partition
// keeps flowing, and a scheduled drain replays them in order.
//
// It requires inbox.tenancy: shared — a tenant whose own database is down
// cannot hold its own messages. Held rows are never dropped automatically: only
// a successful replay removes one, and an operator deletes the rest by hand.
// The DDL for managed migrations is in wiki/outbox.md.
type InboxHoldConfig struct {
	// Enabled activates the hold ledger and its drain job.
	// Default: false (opt-in).
	Enabled bool `koanf:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" mapstructure:"enabled"`

	// TableName is the hold row table; the tenant table is "<tablename>_tenant".
	// Must be unqualified. Default: "gobricks_inbox_hold".
	TableName string `koanf:"tablename" json:"tablename" yaml:"tablename" toml:"tablename" mapstructure:"tablename"`

	// DrainInterval is how often the drain job looks for due tenants.
	// Default: 5s.
	DrainInterval time.Duration `koanf:"draininterval" json:"draininterval" yaml:"draininterval" toml:"draininterval" mapstructure:"draininterval"`

	// MaxBackoff caps the drain's per-tenant retry backoff. Default: 5m.
	MaxBackoff time.Duration `koanf:"maxbackoff" json:"maxbackoff" yaml:"maxbackoff" toml:"maxbackoff" mapstructure:"maxbackoff"`

	// MaxAge is how long a tenant may stay held before the drain counts it in
	// inbox.hold.drain.over_max_age and, at most once per summary window, logs a
	// WARN naming the oldest such tenant. Default: 1h.
	MaxAge time.Duration `koanf:"maxage" json:"maxage" yaml:"maxage" toml:"maxage" mapstructure:"maxage"`

	// LeaseDuration is how long one drainer holds a tenant, and therefore the
	// time bound on a replayed handler. Default: 60s.
	LeaseDuration time.Duration `koanf:"leaseduration" json:"leaseduration" yaml:"leaseduration" toml:"leaseduration" mapstructure:"leaseduration"`
}

// SchedulerConfig holds job scheduler settings.
type SchedulerConfig struct {
	Security SchedulerSecurityConfig `koanf:"security" json:"security" yaml:"security" toml:"security" mapstructure:"security"`
	Timeout  SchedulerTimeoutConfig  `koanf:"timeout" json:"timeout" yaml:"timeout" toml:"timeout" mapstructure:"timeout"`
	Summary  SchedulerSummaryConfig  `koanf:"summary" json:"summary" yaml:"summary" toml:"summary" mapstructure:"summary"`

	// Timezone is the IANA timezone name the scheduler uses to interpret
	// wall-clock schedules (DailyAt/WeeklyAt/MonthlyAt/HourlyAt). Validated via
	// time.LoadLocation at startup (fail-fast on invalid names).
	// Default: "UTC". Set to "-" to use the host's local time (legacy behavior).
	// The literal "Local" is rejected; "-" is the only host-local spelling (ADR-093).
	Timezone string `koanf:"timezone" json:"timezone" yaml:"timezone" toml:"timezone" mapstructure:"timezone"`
}

// SchedulerSecurityConfig holds security settings for scheduler system APIs.
type SchedulerSecurityConfig struct {
	// CIDRAllowlist holds CIDR ranges allowed to access /_sys/job* endpoints.
	// Empty list = localhost-only access: exactly 127.0.0.1 and ::1, not the rest of
	// 127.0.0.0/8 (ADR-187).
	// Non-empty list = restrict to matching IP ranges only. Entries are CIDRs; a bare
	// IP is invalid here, and an entry with host bits (127.0.0.1/8) fails startup
	// instead of widening to its network.
	// Either way, a grant to a loopback address is refused when the request carries a
	// relay marker (Forwarded, X-Forwarded-For, X-Real-IP, X-Forwarded-Host,
	// X-Forwarded-Proto, Via).
	CIDRAllowlist []string `koanf:"cidrallowlist" json:"cidrallowlist" yaml:"cidrallowlist" toml:"cidrallowlist" mapstructure:"cidrallowlist"`

	// TrustedProxies holds CIDR ranges of trusted reverse proxies.
	// X-Forwarded-For is ONLY honored if the immediate peer matches one of these CIDR
	// ranges. Empty list = do not trust any proxy headers. X-Real-IP is never honored
	// (ADR-057, completed by ADR-080). A default route is rejected at startup, and so
	// is an entry with host bits (ADR-187).
	TrustedProxies []string `koanf:"trustedproxies" json:"trustedproxies" yaml:"trustedproxies" toml:"trustedproxies" mapstructure:"trustedproxies"`
}

// SchedulerTimeoutConfig holds timeout and threshold settings for scheduler operations.
type SchedulerTimeoutConfig struct {
	// Shutdown is the graceful shutdown timeout for in-flight jobs.
	// Zero applies the default; negative is rejected. Default: 30s.
	Shutdown time.Duration `koanf:"shutdown" json:"shutdown" yaml:"shutdown" toml:"shutdown" mapstructure:"shutdown"`

	// SlowJob is the execution duration threshold for marking jobs as slow.
	// Jobs exceeding this duration are logged with result_code="WARN" even if successful.
	// Zero applies the default; negative is rejected. Default: 25s.
	SlowJob time.Duration `koanf:"slowjob" json:"slowjob" yaml:"slowjob" toml:"slowjob" mapstructure:"slowjob"`
}

// SchedulerSummaryConfig holds the summary settings of scheduler.Windowed jobs.
type SchedulerSummaryConfig struct {
	// Window is the width of the UTC-aligned window one summary line covers.
	// Zero applies the default; it must be at least 1m and divide 24h. Default: 5m.
	Window time.Duration `koanf:"window" json:"window" yaml:"window" toml:"window" mapstructure:"window"`
}

// WebSocketConfig bounds the routes registered with websocket.Handle. The limits are per
// replica and span every such route.
type WebSocketConfig struct {
	// MaxConnections is how many connections one replica holds; one more is refused with a 503
	// before the upgrade. Default: 5000.
	MaxConnections int `koanf:"maxconnections" json:"maxconnections" yaml:"maxconnections" toml:"maxconnections" mapstructure:"maxconnections"`

	// MaxConnectionsPerTenant is how many of them one tenant holds; one more is refused with a
	// 429. Zero, the default, sets no per-tenant limit.
	MaxConnectionsPerTenant int `koanf:"maxconnectionspertenant" json:"maxconnectionspertenant" yaml:"maxconnectionspertenant" toml:"maxconnectionspertenant" mapstructure:"maxconnectionspertenant"`

	// MaxMessageBytes is the largest message a client may send; a larger one closes its
	// connection. Default: 64 KiB.
	MaxMessageBytes int64 `koanf:"maxmessagebytes" json:"maxmessagebytes" yaml:"maxmessagebytes" toml:"maxmessagebytes" mapstructure:"maxmessagebytes"`

	// PingInterval is how often the server pings each client. Keep it under the idle timeout of
	// every load balancer and proxy in front. A client that shows no sign of life for a
	// whole PingInterval after a ping is dropped. Default: 30s.
	PingInterval time.Duration `koanf:"pinginterval" json:"pinginterval" yaml:"pinginterval" toml:"pinginterval" mapstructure:"pinginterval"`

	Timeout WebSocketTimeoutConfig `koanf:"timeout" json:"timeout" yaml:"timeout" toml:"timeout" mapstructure:"timeout"`
}

// WebSocketTimeoutConfig holds the WebSocket timeouts. A call into a session is bounded by
// server.timeout.middleware, as a request is.
type WebSocketTimeoutConfig struct {
	// Write bounds sending one message; a client that has not taken it by then is dropped.
	// Default, and the most it may be: 5s.
	Write time.Duration `koanf:"write" json:"write" yaml:"write" toml:"write" mapstructure:"write"`
}

// KeyStoreConfig holds named key material configuration.
// Keys can be loaded from files (local dev) or base64-encoded values (EKS deployment).
type KeyStoreConfig struct {
	// Keys maps entry names to key material configurations; see
	// KeyPairConfig for the accepted shapes. A name is a dotted path of
	// [a-z0-9-] segments (ADR-144), written nested in YAML
	// (keys: {tokens: {our: {public: …}}}) and reached by the environment
	// through the same path (KEYSTORE_KEYS_TOKENS_OUR_PUBLIC_VALUE), so the
	// map key is "tokens.our": the app.KeyStore argument, the jose: tag value
	// and the wire kid, verbatim. A name with '-' is settable by variable only
	// where the runtime permits '-' in a variable name (ADR-090); a field name
	// (public, private, secret, pkcs12) may not follow a '.'.
	// Example names: "signing", "my-mac-key", "tokens.our", "payments.sign.v1".
	Keys map[string]KeyPairConfig `koanf:"keys" json:"keys" yaml:"keys" toml:"keys" mapstructure:"keys"`

	// SecretMinLength is the minimum byte length enforced for symmetric secret
	// entries at startup. nil means the default applies
	// (DefaultKeyStoreSecretMinLength, 32), filled by normalize; a set value
	// can only raise the floor — anything below 32, the former 0 opt-out
	// included, is rejected by check (ADR-095). A pointer so the koanf and
	// literal doors both tell absent from explicit, see CONTEXT.md.
	SecretMinLength *int `koanf:"secretminlength" json:"secretminlength" yaml:"secretminlength" toml:"secretminlength" mapstructure:"secretminlength"`
}

// KeyPairConfig holds key material for one logical name. An entry is exactly
// one of: an RSA key pair (Public required, Private optional), a symmetric
// Secret, or a PKCS12 bundle. A mixed entry is rejected at startup (structural
// detection; no explicit discriminator needed).
type KeyPairConfig struct {
	Public  KeySourceConfig `koanf:"public" json:"public" yaml:"public" toml:"public" mapstructure:"public"`
	Private KeySourceConfig `koanf:"private" json:"private" yaml:"private" toml:"private" mapstructure:"private"`
	// Secret holds raw symmetric key material (HMAC/CMAC key, HKDF input).
	// Mutually exclusive with Public/Private.
	Secret KeySourceConfig `koanf:"secret" json:"secret" yaml:"secret" toml:"secret" mapstructure:"secret"`
	// PKCS12 loads the RSA pair from a password-protected PKCS#12 bundle.
	// Mutually exclusive with Public/Private and Secret.
	PKCS12 PKCS12SourceConfig `koanf:"pkcs12" json:"pkcs12" yaml:"pkcs12" toml:"pkcs12" mapstructure:"pkcs12"`
}

// PKCS12SourceConfig names a password-protected PKCS#12 (.p12/.pfx) bundle:
// exactly one of File (path) or Value (base64 DER), plus the Password source.
type PKCS12SourceConfig struct {
	File     string               `koanf:"file" json:"file" yaml:"file" toml:"file" mapstructure:"file"`
	Value    string               `koanf:"value" json:"value" yaml:"value" toml:"value" mapstructure:"value"`
	Password PasswordSourceConfig `koanf:"password" json:"password" yaml:"password" toml:"password" mapstructure:"password"`
}

// IsSet reports whether any part of the PKCS#12 stanza is configured.
func (p *PKCS12SourceConfig) IsSet() bool {
	bundle := p.Bundle()
	return bundle.IsSet() || p.Password.IsSet()
}

// Bundle is the bundle's file-or-value source, for the shared loader path.
func (p *PKCS12SourceConfig) Bundle() KeySourceConfig {
	return KeySourceConfig{File: p.File, Value: p.Value}
}

// PasswordSourceConfig names where a password is read from at startup — the
// environment variable Env or the file File — never the password itself.
type PasswordSourceConfig struct {
	Env  string `koanf:"env" json:"env" yaml:"env" toml:"env" mapstructure:"env"`
	File string `koanf:"file" json:"file" yaml:"file" toml:"file" mapstructure:"file"`
}

// IsSet reports whether a password source is configured.
func (p *PasswordSourceConfig) IsSet() bool {
	return p.Env != "" || p.File != ""
}

// KeySourceConfig specifies where to load a key from.
// For required keys (e.g., public), exactly one of File or Value must be set.
// For optional keys (e.g., private in verification-only services), both may be empty.
//   - File: path to a key file — DER bytes for RSA, raw key bytes for a secret
//     (local development)
//   - Value: base64-encoded bytes — DER for RSA, raw key material for a secret
//     (EKS deployment via env vars)
type KeySourceConfig struct {
	File  string `koanf:"file" json:"file" yaml:"file" toml:"file" mapstructure:"file"`
	Value string `koanf:"value" json:"value" yaml:"value" toml:"value" mapstructure:"value"`
}

// IsSet reports whether this source has any material configured (file or
// value). It is the single source of truth for "is a key source populated",
// shared by config validation and the keystore loader.
func (s *KeySourceConfig) IsSet() bool {
	return s.File != "" || s.Value != ""
}

// AuthConfig holds bearer-credential verification configuration. Only the JWT
// scheme is supported today; the extra level keeps a future scheme from
// renaming today's keys.
type AuthConfig struct {
	// JWT holds the JWT bearer-credential verification settings.
	JWT AuthJWTConfig `koanf:"jwt" json:"jwt" yaml:"jwt" toml:"jwt" mapstructure:"jwt"`
}

// AuthJWTConfig holds the JWT bearer-credential verification settings. The
// auth package consumes this section as auth.Config and owns the checks that
// are conditional on a verifier actually being built; config.Validate enforces
// only what holds for every deployment (see checkAuth).
type AuthJWTConfig struct {
	// Issuer is matched exactly against the credential's "iss" claim.
	// Required by auth.Config.Validate, not at config load: a service that
	// builds no verifier configures no issuer.
	Issuer string `koanf:"issuer" json:"issuer" yaml:"issuer" toml:"issuer" mapstructure:"issuer"`

	// Audience lists the accepted "aud" values; a credential must carry one of them.
	Audience []string `koanf:"audience" json:"audience" yaml:"audience" toml:"audience" mapstructure:"audience"`

	// JWKSURI is the issuer's key set endpoint. HTTPS only. Empty is valid:
	// a verifier built over a pinned key source never fetches a key set.
	JWKSURI string `koanf:"jwksuri" json:"jwksuri" yaml:"jwksuri" toml:"jwksuri" mapstructure:"jwksuri"`

	// Algorithms is the accepted "alg" allowlist, a subset of {RS256, PS256}.
	// Default: RS256,PS256.
	Algorithms []string `koanf:"algorithms" json:"algorithms" yaml:"algorithms" toml:"algorithms" mapstructure:"algorithms"`

	// Leeway absorbs clock skew on the exp/nbf/iat comparisons, and nothing
	// else: it is capped at MaxAuthLeeway, because an unbounded leeway accepts
	// expired credentials indefinitely. Default: 30s.
	Leeway time.Duration `koanf:"leeway" json:"leeway" yaml:"leeway" toml:"leeway" mapstructure:"leeway"`

	// Typ, when set, constrains the JOSE header "typ": it must match one entry,
	// compared case-insensitively per RFC 7515. Empty means no typ check.
	Typ []string `koanf:"typ" json:"typ" yaml:"typ" toml:"typ" mapstructure:"typ"`

	// JWKS holds the key-set fetching settings, read only by the JWKS-backed
	// key source.
	JWKS AuthJWKSConfig `koanf:"jwks" json:"jwks" yaml:"jwks" toml:"jwks" mapstructure:"jwks"`

	// Telemetry holds the verifier's observability opt-ins.
	Telemetry AuthTelemetryConfig `koanf:"telemetry" json:"telemetry" yaml:"telemetry" toml:"telemetry" mapstructure:"telemetry"`
}

// AuthJWKSConfig holds the issuer key-set fetching settings. These keys are
// inert for a verifier built over a statically pinned key source.
type AuthJWKSConfig struct {
	// TTL is how long a fetched key set is served without refreshing. Default: 15m.
	TTL time.Duration `koanf:"ttl" json:"ttl" yaml:"ttl" toml:"ttl" mapstructure:"ttl"`

	// StaleCeiling is how long a stale key set may still be served when the
	// issuer is unreachable. Must be >= TTL. Default: 1h.
	StaleCeiling time.Duration `koanf:"staleceiling" json:"staleceiling" yaml:"staleceiling" toml:"staleceiling" mapstructure:"staleceiling"`

	// MinRefreshInterval floors the spacing between key set fetches, so an
	// unknown kid cannot be used to hammer the issuer. Default: 30s.
	MinRefreshInterval time.Duration `koanf:"minrefreshinterval" json:"minrefreshinterval" yaml:"minrefreshinterval" toml:"minrefreshinterval" mapstructure:"minrefreshinterval"`

	// MaxBodyBytes caps the key set response body read from the issuer.
	// Default: 1048576 (1 MiB).
	MaxBodyBytes int64 `koanf:"maxbodybytes" json:"maxbodybytes" yaml:"maxbodybytes" toml:"maxbodybytes" mapstructure:"maxbodybytes"`
}

// AuthTelemetryConfig holds the verifier's observability opt-ins.
type AuthTelemetryConfig struct {
	// EndUserID enables the enduser.id span attribute. Off by default because
	// it records the subject of every verified credential.
	EndUserID bool `koanf:"enduserid" json:"enduserid" yaml:"enduserid" toml:"enduserid" mapstructure:"enduserid"`
}
