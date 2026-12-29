package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

// dbStrictness is how normalization treats what a loaded configuration must
// state. Startup fails fast on identity gaps and on an explicit type that
// contradicts the connectionstring; connect infers what it can, enforces
// the vendor rules that would otherwise fail silently open, fills defaults, and
// leaves identity to the dial (ADR-050, "the seam stays asymmetric by design")
// except for the one vendor-scoped identity rule in validatePostgreSQLFields.
type dbStrictness int

const (
	dbStrictnessStartup dbStrictness = iota
	dbStrictnessConnect
)

func rootDatabaseSection() section {
	return section{rootField: fieldDatabase, path: fieldDatabase, placement: placementRoot}
}

func namedDatabaseSection(name string) section {
	return section{
		rootField:      fieldDatabase,
		path:           "databases." + name,
		placement:      placementNamed,
		envUnreachable: keyIsEnvUnreachable(name),
	}
}

func tenantDatabaseSection(id string) section {
	return section{
		rootField:      fieldDatabase,
		path:           "multitenant.tenants." + id + ".database",
		placement:      placementTenant,
		envUnreachable: keyIsEnvUnreachable(id),
	}
}

// sectionForResourceKey maps a DBConfigProvider resource key onto the database section it
// resolves, so the runtime door addresses its errors the way the startup doors do. The key
// vocabulary is the manager's, unchanged: "" is the root (single-tenant) database, a
// NamedDatabasePrefix key is databases.<name>, and anything else is a tenant id.
func sectionForResourceKey(key string) section {
	switch {
	case key == "":
		return rootDatabaseSection()
	case strings.HasPrefix(key, NamedDatabasePrefix):
		return namedDatabaseSection(strings.TrimPrefix(key, NamedDatabasePrefix))
	default:
		return tenantDatabaseSection(key)
	}
}

// normalizeDatabaseValues turns a database section into the shape a connection
// can be opened from. It works on a clone and commits only when every step
// succeeds, so a rejected section returns untouched. The per-strictness step
// order is what the two doors ran before they shared this module — kept as is,
// because it decides which error a doubly-wrong section reports first.
func normalizeDatabaseValues(db *DatabaseConfig, sec section, strictness dbStrictness) error {
	normalized := *db

	var err error
	switch {
	case strictness == dbStrictnessConnect:
		err = normalizeForConnect(&normalized)
	case normalized.ConnectionString != "":
		err = normalizeWithConnectionString(&normalized)
	default:
		err = normalizeWithFields(&normalized)
	}
	if err != nil {
		// Addressed here rather than at each door: the constructors below share the root
		// spelling with the connect door, and this is the one seam every door crosses.
		return sec.qualify(err)
	}

	*db = normalized
	return nil
}

// normalizeForConnect infers a missing Type from a recognized connectionstring without
// erroring on a contradiction, rejects vendor field shapes that would fail
// silently open, and fills pool/session defaults. Identity is the dial's job,
// except where validatePostgreSQLFields refuses it.
func normalizeForConnect(db *DatabaseConfig) error {
	if db.Type == "" {
		db.Type = inferDatabaseTypeFromConnectionString(db.ConnectionString)
	}
	if err := validateVendorSpecificFields(db); err != nil {
		return err
	}
	return applyDatabasePoolDefaults(db)
}

// normalizeWithConnectionString is the startup path for a DSN-carrying section:
// an explicit Type that contradicts the connectionstring is an error, not an override.
func normalizeWithConnectionString(db *DatabaseConfig) error {
	if inferred := inferDatabaseTypeFromConnectionString(db.ConnectionString); inferred != "" {
		if db.Type == "" {
			db.Type = inferred
		} else if db.Type != inferred {
			return NewInvalidFieldError("database.type",
				fmt.Sprintf("conflicts with the connectionstring (which implies %s)", inferred),
				[]string{inferred})
		}
	}
	if db.Type != "" {
		if err := validateDatabaseType(db.Type); err != nil {
			return err
		}
	}
	if err := validateOptionalDatabasePort(db.Port); err != nil {
		return err
	}
	if err := applyDatabasePoolDefaults(db); err != nil {
		return err
	}
	return validateVendorSpecificFields(db)
}

// normalizeWithFields is the startup path for a host/port/user section.
func normalizeWithFields(db *DatabaseConfig) error {
	if err := validateDatabaseType(db.Type); err != nil {
		return err
	}
	if err := validateDatabaseCoreFields(db); err != nil {
		return err
	}
	if err := validateVendorSpecificFields(db); err != nil {
		return err
	}
	return applyDatabasePoolDefaults(db)
}

// normalizeDatabaseSection is the startup door of the database-section
// normalization module: placement rules first, then normalizeDatabaseValues at
// startup strictness. Absence is a verdict at the root (ADR-047) and a missing
// section elsewhere; a manager block outside the root is rejected because the
// named and tenant databases share the primary DbManager and it would be
// silently ignored.
func normalizeDatabaseSection(db *DatabaseConfig, sec section) error {
	if !IsDatabaseConfigured(db) {
		if sec.placement == placementRoot {
			return nil
		}
		return &ConfigError{
			Category: errCategoryMissing,
			Field:    sec.path,
			Message:  errDatabaseIncomplete,
			Action:   "add host/type or connectionstring to " + sec.path,
		}
	}

	if err := normalizeDatabaseValues(db, sec, dbStrictnessStartup); err != nil {
		return err
	}

	if sec.placement != placementRoot && db.Manager.isSet() {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    sec.path + ".manager",
			Message:  "database.manager.* is only supported on the primary database",
			Action:   "remove the manager block from " + sec.path + "; tune the shared pool via database.manager.*",
		}
	}
	return nil
}

// forEachDatabaseSection visits every database section the deployment
// consumes: the root, each databases.* entry, and — only when multitenancy is
// enabled, since a leftover tenants block is inert otherwise — each static
// tenant's database. Map entries are copied out, visited, and written back so a
// visitor that normalizes sees its work persist. Keys are visited in sorted
// order so the first error, and any list built from the walk, is deterministic.
func forEachDatabaseSection(cfg *Config, visit func(sec section, db *DatabaseConfig) error) error {
	if err := visit(rootDatabaseSection(), &cfg.Database); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Databases)) {
		db := cfg.Databases[name]
		if err := visit(namedDatabaseSection(name), &db); err != nil {
			return err
		}
		cfg.Databases[name] = db
	}
	if !cfg.Multitenant.Enabled {
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(cfg.Multitenant.Tenants)) {
		tenant := cfg.Multitenant.Tenants[id]
		if err := visit(tenantDatabaseSection(id), &tenant.Database); err != nil {
			return err
		}
		cfg.Multitenant.Tenants[id] = tenant
	}
	return nil
}

// UntypedDatabaseSections returns the path of every database section that
// carries a connectionstring whose vendor is still unresolved after
// normalization — a shape inference does not recognize (ADR-050). Whether that
// is fatal depends on who connects, so this only reports; app.Builder decides.
// Paths come back in walk order, which is lexicographic. Nil when none.
func UntypedDatabaseSections(cfg *Config) []string {
	var paths []string
	_ = forEachDatabaseSection(cfg, func(sec section, db *DatabaseConfig) error {
		if db.ConnectionString != "" && db.Type == "" {
			paths = append(paths, sec.path)
		}
		return nil
	})
	return paths
}

// identityKeyHost and identityKeyPort name recurring identity-key suffixes as
// constants (goconst: both bare literals recur elsewhere in the package's
// test fixtures).

// databaseIdentityKeys mirrors IsDatabaseConfigured's field set — the koanf
// key suffixes whose PRESENCE marks a database section as delivered. Keep the
// two in lockstep; TestDatabaseIdentityKeysMatchPredicate pins it.
var databaseIdentityKeys = []string{
	"connectionstring", "type", identityKeyHost, identityKeyPort, fieldDatabase,
	"username", "password", "oracle.service.name", "oracle.service.sid",
}

// pgSSLModes mirrors the sslmode values pgx v5 accepts in configTLS; anything
// else fails only at connect time with a redacted parse error, so gate it here.
var pgSSLModes = []string{sslModeDisable, sslModeAllow, sslModePrefer, sslModeRequire, sslModeVerifyCA, sslModeVerifyFull}

// pgTLSMandatorySSLModes are the modes under which pgx is guaranteed to use
// configured TLS material; the opportunistic modes silently discard or
// downgrade it.
var pgTLSMandatorySSLModes = []string{sslModeRequire, sslModeVerifyCA, sslModeVerifyFull}

// validateNoDeliveredEmptyDatabase fails startup when any database section the
// deployment consumes was delivered with only empty identity fields — the shape
// ADR-047 could not see (ADR-051). Presence is the recorded delivery of the key by
// an operator layer (ADR-104) under any spelling decode accepts (ADR-156), so it is
// naturally inert for hand-built Config literals (no source) and for dynamic-source
// tenant configs (never loaded). Every offending key is reported by its canonical
// spelling, not just the first: the error promises "field(s)", and an operator who
// clears only the one named would hit the same abort again. Sorted, so the startup
// error is deterministic.
func validateNoDeliveredEmptyDatabase(cfg *Config) error {
	var offending []string
	_ = forEachDatabaseSection(cfg, func(sec section, db *DatabaseConfig) error {
		if IsDatabaseConfigured(db) {
			return nil
		}
		for _, k := range databaseIdentityKeys {
			if key := sec.path + "." + k; cfg.delivered(key) {
				offending = append(offending, key)
			}
		}
		return nil
	})
	if len(offending) == 0 {
		return nil
	}
	slices.Sort(offending)
	return &ConfigError{
		Category: errCategoryInvalid,
		Field:    offending[0],
		Message:  fmt.Sprintf("database identity field(s) delivered empty: %v", offending),
		Action: "set real values (empty secretKeyRef / unset envsubst variable?) or remove the keys entirely — " +
			"an absent database section is the supported database-free posture (ADR-047, ADR-051)",
	}
}

// IsDatabaseConfigured reports whether a database is intentionally configured
// (ADR-003, ADR-047).
//
// Any connection-identity field counts as intent. The strictness is the point: a
// partially delivered database section must fail validation loudly rather than read
// as an intentionally database-free service, because everything downstream treats
// "no database at all" as a benign posture. Only a section with literally zero
// identity fields is absence.
//
// Fields that applyDatabasePoolDefaults fills in (timezone, pool, query) are
// deliberately excluded, so the verdict is identical before and after defaulting.
//
// A field delivered as an EMPTY string (an empty secretKeyRef, envsubst over an
// unset variable) is indistinguishable from an unset one here and reads as
// absence — but that shape is now caught at Load time by
// validateNoDeliveredEmptyDatabase (ADR-051), which consults the presence
// recorded at the merge seam (ADR-104) rather than decoded values. The remaining
// blind spots are hand-built Config values (no source, so every key reads absent)
// and dynamic-source tenant configs (resolved from a remote store, never loaded). TLS material is likewise
// excluded from this predicate — it identifies no database on its own.
//
// The answer must not change across normalizeDatabaseSection: normalization
// never adds identity to a section that had none, which is what lets check
// consult this predicate after normalize (validateNoSingleTenantConflict).
func IsDatabaseConfigured(cfg *DatabaseConfig) bool {
	return cfg.ConnectionString != "" ||
		cfg.Type != "" ||
		cfg.Host != "" ||
		cfg.Port != 0 ||
		cfg.Database != "" ||
		cfg.Username != "" ||
		cfg.Password != "" ||
		// Oracle names its target with a service name or SID instead of a database
		// name, so a split config delivering only those is still intent.
		cfg.Oracle.Service.Name != "" ||
		cfg.Oracle.Service.SID != ""
}

// inferDatabaseTypeFromConnectionString maps a recognized DSN shape to its vendor.
// Surrounding whitespace is tolerated for classification only — a DSN read from a
// file, a mounted secret, or a command substitution routinely carries a trailing
// newline, and losing the match there would silently leave the config
// untyped. The caller's stored DSN is never rewritten; whether the untrimmed value
// then fails at dial is the driver's business. An unrecognized shape returns "" and
// is deliberately not an error here: whether an untyped DSN is fatal depends on who
// connects (ADR-050).
//
// The URI schemes are tested first, so an oracle:// DSN carrying a query pair stays
// Oracle. pgx's keyword/value form is the fallback: it is the only keyword-form DSN
// this repo consumes.
func inferDatabaseTypeFromConnectionString(cs string) string {
	trimmed := strings.TrimSpace(cs)
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, "postgres://"), strings.HasPrefix(lower, "postgresql://"):
		return PostgreSQL
	case strings.HasPrefix(lower, "oracle://"):
		return Oracle
	case isPostgresKeywordDSN(trimmed):
		return PostgreSQL
	}
	return ""
}

// isPostgresKeywordDSN reports whether cs is pgx's keyword/value form: it tokenizes through
// pgKeywordSettings into at least one pair AND every key it yields has libpq's keyword shape.
// The key shape is the whole test — a foreign DSN can carry an '=' but not a bare libpq
// keyword, so an Oracle TNS descriptor (one pair, key "(DESCRIPTION") and any other vendor's
// URI are rejected without this seam knowing a foreign scheme. An unknown but well-shaped key
// still counts: pgx accepts one as a runtime parameter, so this identifies the FORM.
func isPostgresKeywordDSN(cs string) bool {
	if !strings.Contains(cs, "=") {
		return false
	}
	settings, ok := pgKeywordSettings(cs)
	if !ok || len(settings) == 0 {
		return false
	}
	for key := range settings {
		if !isPostgresKeywordName(key) {
			return false
		}
	}
	return true
}

// isPostgresKeywordName reports whether key matches libpq's keyword shape,
// [A-Za-z_][A-Za-z0-9_]*.
func isPostgresKeywordName(key string) bool {
	for i := 0; i < len(key); i++ {
		c := key[i]
		alpha := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !alpha && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// validateDatabaseType validates that dbType is one of the supported database type
// constants (PostgreSQL or Oracle). It returns nil when dbType is valid and an
// error describing the invalid value and the allowed types when it is not.
func validateDatabaseType(dbType string) error {
	validTypes := []string{PostgreSQL, Oracle}
	if !slices.Contains(validTypes, dbType) {
		return NewInvalidFieldError("database.type", notSupported(dbType), validTypes)
	}
	return nil
}

// errMissingDatabaseHost is the one spelling of "this section has no host", shared by the
// startup door's identity check and the PostgreSQL vendor arm's empty-host refusal. Both
// doors promise a consumer routing on ConfigError.Field cannot tell them apart, so the
// equality is structural here rather than restated at two call sites.
func errMissingDatabaseHost() error {
	return NewMissingFieldError(fieldDatabaseHost, "DATABASE_HOST", fieldDatabaseHost)
}

func validateDatabaseCoreFields(cfg *DatabaseConfig) error {
	if cfg.Host == "" {
		return errMissingDatabaseHost()
	}

	if err := validateRequiredDatabasePort(cfg.Port); err != nil {
		return err
	}

	// For Oracle, database name is optional if Service.Name or SID is provided
	// Oracle-specific validation will provide more detailed error messages
	if cfg.Type != Oracle && cfg.Database == "" {
		return NewMissingFieldError("database.database", "DATABASE_DATABASE", "database.database")
	}

	if cfg.Username == "" {
		return NewMissingFieldError("database.username", "DATABASE_USERNAME", "database.username")
	}

	// A non-empty password below MinDatabasePasswordLength cannot be safely
	// redacted from Flyway output at migration time, so the engine would suppress
	// the whole output and hide the migration outcome. Reject it here (message
	// never echoes the value). Empty passwords (trust/IAM auth) are exempt.
	if cfg.Password != "" && len(cfg.Password) < MinDatabasePasswordLength {
		return NewInvalidFieldError(
			fieldDatabasePassword,
			fmt.Sprintf("must be at least %d characters when set", MinDatabasePasswordLength),
			[]string{fmt.Sprintf("%d+ characters", MinDatabasePasswordLength)},
		)
	}

	return nil
}

func validateOptionalDatabasePort(port int) error {
	if port < 0 || port > 65535 {
		return NewInvalidFieldError(fieldDatabasePort, fmt.Sprintf(errInvalidField, port), []string{portRange})
	}
	return nil
}

func validateRequiredDatabasePort(port int) error {
	if port <= 0 {
		return NewMissingFieldError(fieldDatabasePort, "DATABASE_PORT", fieldDatabasePort)
	}
	if port > 65535 {
		return NewInvalidFieldError(fieldDatabasePort, "invalid port; must be between 1 and 65535", []string{portRange})
	}
	return nil
}

// applyConnectionCountDefaults defaults and validates the max/idle connection
// counts. Max is defaulted first; idle then defaults to — and is capped at — max
// so the pool reuses warm connections instead of churning them (TCP+TLS+auth) on
// every burst. database/sql caps idle at max-open, so an explicit idle above max
// is clamped here to keep the reported value (startup log, Stats(), OTEL gauges)
// truthful. An explicit idle below max is honored. See ADR-025.
func applyConnectionCountDefaults(cfg *DatabaseConfig) error {
	if cfg.Pool.Max.Connections < 0 {
		return NewValidationError("database.pool.max.connections", errMustBeNonNegative)
	}
	if cfg.Pool.Max.Connections == 0 {
		cfg.Pool.Max.Connections = defaultPoolMaxConnections
	}

	if cfg.Pool.Idle.Connections < 0 {
		return NewValidationError("database.pool.idle.connections", errMustBeNonNegative)
	}
	if cfg.Pool.Idle.Connections == 0 {
		cfg.Pool.Idle.Connections = cfg.Pool.Max.Connections
	} else {
		cfg.Pool.Idle.Connections = min(cfg.Pool.Idle.Connections, cfg.Pool.Max.Connections)
	}
	return nil
}

// ApplyDatabasePoolDefaults normalizes a DatabaseConfig for connection: it infers
// a missing Type from a recognized connectionstring shape, rejects vendor field
// combinations the driver would silently drop, and fills zero-value Pool,
// Timezone, and Query (log/slow-threshold) settings with the documented defaults
// (25 max connections, idle tracks max, keepalive rules, UTC timezone).
//
// Exported so callers that bypass Validate — notably dynamic multi-tenant
// DBConfigProviders resolved in DbManager — get the same normalization as static
// config; the inference (ADR-050) is what lets a provider's DSN-only config dial
// instead of failing on the factory's empty-type dispatch. Unlike config.Validate,
// this seam never errors on an explicit Type that contradicts the connectionstring — it is on
// the per-tenant connection path, where the vendor dial error is the right failure.
// It does reject Oracle TLS material, an unpaired PostgreSQL sslcert/sslkey, and a
// PostgreSQL section with no connectionstring and an empty host, because those failure
// modes are silent and open rather than loud at dial — the empty host reaches libpq's
// default unix socket, where TLS is skipped (ADR-050 amendment). The asymmetry is
// deliberate.
//
// It is the connect-strictness door of the database-section normalization
// module (database_section.go); a rejected config returns untouched.
//
// It addresses its errors to the ROOT database section. A caller that knows which section
// the config came from should use ApplyDatabasePoolDefaultsForKey instead, so a failure
// names that section rather than the root (ADR-076 addendum, C60.19).
func ApplyDatabasePoolDefaults(cfg *DatabaseConfig) error {
	return ApplyDatabasePoolDefaultsForKey(cfg, "")
}

// ApplyDatabasePoolDefaultsForKey is ApplyDatabasePoolDefaults addressed to the section the
// config was resolved for. resourceKey is the DBConfigProvider key: "" is the root database,
// a NamedDatabasePrefix key is databases.<name>, and anything else is a tenant id.
//
// Passing it is what lets a dynamically-resolved tenant report the same
// multitenant.tenants.<id>.database.<key> field a statically-declared one does, so a consumer
// routing on ConfigError.Field cannot tell the startup and runtime doors apart. It is a
// separate function rather than a second parameter because tools/migration is a separate
// module pinned to a RELEASED go-bricks, so an arity change there cannot compile until the
// next tag — see C60.19.
func ApplyDatabasePoolDefaultsForKey(cfg *DatabaseConfig, resourceKey string) error {
	sec := kindDatabase(resourceKey)
	if cfg == nil {
		return sec.qualify(NewValidationError(fieldDatabase, "configuration is nil"))
	}
	return normalizeDatabaseValues(cfg, sec, dbStrictnessConnect)
}

// applyDatabasePoolDefaults sets production-safe defaults and validates database pool/query/session settings.
//
// It modifies cfg in-place:
//   - Timezone: if empty, sets to "UTC"; validates with time.LoadLocation unless set to "-".
//   - Pool.Max.Connections / Pool.Idle.Connections: defaulted and validated by
//     applyConnectionCountDefaults (idle defaults to and is capped at max; see ADR-025).
//   - Pool.Idle.Time: if 0, sets to 5m (closes idle connections before NAT/firewall timeout); if negative, returns an error.
//   - Pool.Lifetime.Max: if 0, sets to 30m (forces periodic connection recycling); if negative, returns an error.
//   - Pool.KeepAlive.Enabled: if absent (nil), sets to true (recommended for cloud); an
//     explicit true or false is honored regardless of Interval.
//   - Pool.KeepAlive.Interval: if 0, sets to 60s (below typical NAT timeouts); this never
//     flips Enabled.
//   - Query.Log.MaxLength: if negative, returns an error; if 0, sets to defaultMaxQueryLength.
//   - Query.Slow.Threshold: if negative, returns an error; if 0, sets to defaultSlowQueryThreshold.
//
// Returns an error when any value is invalid; otherwise returns nil.
func applyDatabasePoolDefaults(cfg *DatabaseConfig) error {
	if err := applyDatabaseTimezoneDefault(cfg); err != nil {
		return err
	}

	if err := applyConnectionCountDefaults(cfg); err != nil {
		return err
	}

	// Apply default idle time - closes connections before NAT/firewall timeout
	if cfg.Pool.Idle.Time < 0 {
		return NewValidationError("database.pool.idle.time", errMustBeNonNegative)
	}
	if cfg.Pool.Idle.Time == 0 {
		cfg.Pool.Idle.Time = defaultPoolIdleTime
	}

	// Apply default connection lifetime - forces periodic recycling
	if cfg.Pool.Lifetime.Max < 0 {
		return NewValidationError("database.pool.lifetime.max", errMustBeNonNegative)
	}
	if cfg.Pool.Lifetime.Max == 0 {
		cfg.Pool.Lifetime.Max = defaultPoolLifetimeMax
	}

	// Apply keep-alive defaults for cloud deployments. Enabled and Interval are
	// defaulted independently so an explicit enabled=false is always honored,
	// even when Interval is left at its zero default (the natural opt-out).
	//   - Enabled: default to true only when the key is absent (nil). An explicit
	//     true or false survives untouched.
	//   - Interval: default to 60s when zero; this never flips Enabled.
	if cfg.Pool.KeepAlive.Enabled == nil {
		enabled := defaultKeepAliveEnabled
		cfg.Pool.KeepAlive.Enabled = &enabled
	}
	if cfg.Pool.KeepAlive.Interval < 0 {
		return NewValidationError("database.pool.keepalive.interval", errMustBeNonNegative)
	}
	if cfg.Pool.KeepAlive.Interval == 0 {
		cfg.Pool.KeepAlive.Interval = defaultKeepAliveInterval
	}

	if cfg.Query.Log.MaxLength < 0 {
		return NewValidationError("database.query.log.maxlength", errMustBeNonNegative)
	}
	if cfg.Query.Log.MaxLength == 0 {
		cfg.Query.Log.MaxLength = defaultMaxQueryLength
	}

	if cfg.Query.Slow.Threshold < 0 {
		return NewValidationError("database.query.slow.threshold", errMustBeNonNegative)
	}
	if cfg.Query.Slow.Threshold == 0 {
		cfg.Query.Slow.Threshold = defaultSlowQueryThreshold
	}

	return nil
}

// applyDatabaseTimezoneDefault sets cfg.Timezone to the default ("UTC") when unset
// and validates the configured value as a loadable IANA timezone. The opt-out
// sentinel "-" skips validation and tells the connection layer to leave session
// timezone untouched.
func applyDatabaseTimezoneDefault(cfg *DatabaseConfig) error {
	normalized, err := normalizeIANATimezone("database.timezone", cfg.Timezone)
	cfg.Timezone = normalized
	return err
}

// normalizeNamedDatabases shapes every databases.* section (opaque; see
// normalizeDatabaseSection) and writes the result back so the defaults reach
// downstream consumers such as TenantStore. The map-key rules (empty name,
// reserved prefix, tenant-ID collision) are check's — see checkNamedDatabases.
func normalizeNamedDatabases(databases map[string]DatabaseConfig) error {
	// Sorted, like forEachDatabaseSection: with several malformed entries the
	// startup error names the same one every run.
	for _, name := range slices.Sorted(maps.Keys(databases)) {
		dbCfg := databases[name]
		if err := normalizeDatabaseSection(&dbCfg, namedDatabaseSection(name)); err != nil {
			return err
		}
		databases[name] = dbCfg
	}
	return nil
}

// checkNamedDatabases rejects a databases.* map key without touching its
// section's content (that is normalizeNamedDatabases' job).
func checkNamedDatabases(databases map[string]DatabaseConfig, mt *MultitenantConfig) error {
	for _, name := range slices.Sorted(maps.Keys(databases)) {
		if err := validateNamedDatabaseName(name, mt); err != nil {
			return err
		}
	}
	return nil
}

// validateVendorSpecificFields validates database vendor-specific configuration fields
//
// Reached from outside the module only through ApplyDatabasePoolDefaults, which the
// tools/migration CLI calls on every config it resolves — so a rule added here also
// tightens go-bricks-migrate at its next pin bump, with no separate copy to update.
func validateVendorSpecificFields(cfg *DatabaseConfig) error {
	// Trim once here so both vendors and the downstream DSN builder see canonical values.
	// Host is included because an externally-sourced identity carries whitespace until proven
	// otherwise — a mounted secret or a config server delivering " " would otherwise slip past
	// the emptiness checks at both doors and fail later at DNS resolution instead.
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.TLS.Mode = strings.TrimSpace(cfg.TLS.Mode)
	cfg.TLS.CertFile = strings.TrimSpace(cfg.TLS.CertFile)
	cfg.TLS.KeyFile = strings.TrimSpace(cfg.TLS.KeyFile)
	cfg.TLS.CAFile = strings.TrimSpace(cfg.TLS.CAFile)

	switch cfg.Type {
	case Oracle:
		return validateOracleFields(cfg)
	case PostgreSQL:
		return validatePostgreSQLFields(cfg)
	default:
		// Unknown database type should have been caught by validateDatabaseType
		return nil
	}
}

// validatePostgreSQLFields fails closed on the PostgreSQL shapes pgx would silently discard
// or downgrade: the database.tls blocks of ADR-062, and an empty host, which is where the
// ADR-050 amendment's one identity exception lives. Check order is load-bearing:
// connectionstring short-circuits (into validatePostgreSQLConnectionString), then the PGSERVICE
// refusal (#2393), since every later rule judges settings a service would outrank, then the
// empty-host refusal, then the mode allowlist, then the unix-socket-host refusal, then the
// material/mode coherence rule, then the cert/key pairing, then PGSSLCERTMODE beside the client
// certificate in effect: the config keys, else PGSSLCERT/PGSSLKEY (#2310, #2376).
func validatePostgreSQLFields(cfg *DatabaseConfig) error {
	if cfg.ConnectionString != "" {
		if cfg.TLS.Mode != "" || cfg.TLS.CertFile != "" || cfg.TLS.KeyFile != "" || cfg.TLS.CAFile != "" {
			return &ConfigError{
				Category: errCategoryInvalid,
				Field:    fieldDatabaseTLS,
				Message:  "database.tls is ignored when connectionstring is set (the DSN is used verbatim)",
				Action:   "move TLS settings into the connection string (sslmode/sslrootcert/sslcert/sslkey) and remove the database.tls block",
			}
		}
		return validatePostgreSQLConnectionString(cfg.ConnectionString)
	}
	if os.Getenv(pgEnvService) != "" {
		return errTypedFieldsUnderPGService()
	}

	// An empty host is not a dial target: libpq semantics substitute the local socket
	// directory and skip TLS there, so the refusal is version-independent even though
	// pgx v5.11.0 is what made it reachable (v5.10.0 dialed `tcp :5432`). Judged per
	// comma-separated entry, since pgx substitutes each empty entry independently.
	if slices.Contains(pgHostEntries(cfg.Host), "") {
		return errMissingDatabaseHost()
	}

	if cfg.TLS.Mode != "" && !slices.Contains(pgSSLModes, cfg.TLS.Mode) {
		return NewInvalidFieldError("database.tls.mode", fmt.Sprintf(errInvalidField, cfg.TLS.Mode), pgSSLModes)
	}
	if err := validatePostgreSQLTLSCoherence(cfg); err != nil {
		return err
	}
	return validatePostgreSQLCertMode(fieldDatabaseTLS, pgDSNSetting{}, pgTypedClientCertSource(cfg))
}

// errTypedFieldsUnderPGService refuses typed fields while PGSERVICE is set: pgx ranks a service
// section above the environment for every key the built DSN does not state, and go-bricks reads
// no service file. It never carries the variable's value.
func errTypedFieldsUnderPGService() error {
	return &ConfigError{
		Category: errCategoryInvalid,
		Field:    fieldDatabase,
		Message: "PGSERVICE is set in the environment, so pgx would take every setting these fields do " +
			"not state from a libpq service file, which go-bricks does not read",
		Action: "keep the values these fields state, which pgx already used over the service's; move only " +
			"what they leave unset into this section, or, for a setting with no field here, into its own " +
			"PG* environment variable or a connectionstring that replaces these fields, then unset PGSERVICE",
	}
}

// pgTypedClientCertSource names the source of the typed fields' client certificate, or "" when
// the rule counts none (#2376). It counts database.tls.cert/key, paired by the coherence rule and
// shadowing PGSSLCERT/PGSSLKEY, else a non-empty PGSSLCERT/PGSSLKEY where pgx builds TLS for them.
// pgx's default ~/.postgresql pair is not counted by design: nobody configured it, and disable is
// how an operator tells pgx not to send it (#2393). PGSSLMODE is not read: an unset mode counts as
// prefer.
func pgTypedClientCertSource(cfg *DatabaseConfig) string {
	if cfg.TLS.CertFile != "" || cfg.TLS.KeyFile != "" {
		return "database.tls.cert and database.tls.key"
	}
	if (os.Getenv(pgEnvSSLCert) == "" && os.Getenv(pgEnvSSLKey) == "") || !pgTypedDialsTLS(cfg) {
		return ""
	}
	return pgCertSourceEnv
}

// pgTypedDialsTLS reports whether pgx builds TLS for the typed DSN: some host entry is TCP, and
// the mode is not disable or an effective sslrootcert of system forces verify-full over it.
func pgTypedDialsTLS(cfg *DatabaseConfig) bool {
	if !slices.ContainsFunc(pgHostEntries(cfg.Host), isTCPHost) {
		return false
	}
	return cfg.TLS.Mode != sslModeDisable || pgTypedSSLRootCert(cfg) == pgSSLRootCertSystem
}

// pgTypedSSLRootCert is the sslrootcert pgx applies: database.tls.ca, written into the built DSN,
// else PGSSLROOTCERT.
func pgTypedSSLRootCert(cfg *DatabaseConfig) string {
	if cfg.TLS.CAFile != "" {
		return cfg.TLS.CAFile
	}
	return os.Getenv(pgEnvSSLRootCert)
}

func isTCPHost(host string) bool { return !isUnixSocketHost(host) }

// validatePostgreSQLConnectionString refuses a DSN that resolves through a libpq service
// ([C66.3]), then on the two axes the typed fields above are refused on ([C65.2], widened by
// [C66.1]): a resolved host that names nothing, and a unix-socket host under a TLS claim. An
// untokenizable DSN passes through — this seam must never refuse what pgx accepts. Last, the
// effective sslcertmode is judged (#2310), which is never a TLS claim. PGSERVICE, PGHOST and
// the PGSSL* variables are consulted only when the DSN names no matching key at all; an empty
// DSN key still shadows env, mirroring pgx's own precedence.
func validatePostgreSQLConnectionString(cs string) error {
	scan, ok := scanPostgresDSN(cs)
	if !ok {
		return nil
	}

	if source := pgServiceSource(&scan); source != "" {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseConnectionString,
			Message: "connection string resolves through a libpq service file, which go-bricks does " +
				"not read, so the host and TLS settings it supplies go unjudged",
			Action: "the service is named by " + source + ". Inline every key the service section sets " +
				"into the connection string, drop service= from it, even an empty one, and unset PGSERVICE: " +
				"a service is refused whichever of the two names it",
		}
	}

	effective := scan.host
	if !scan.hostSet {
		effective = os.Getenv("PGHOST")
	}
	entries := pgHostEntries(effective)

	// Rule 1 is unconditional — never gated on the TLS claim, since a claim can coexist with a
	// plaintext dial (sslnegotiation=direct with sslmode=disable) and gating would reopen
	// exactly the hole rule 2 closes.
	if slices.Contains(entries, "") {
		return &ConfigError{
			Category: errCategoryMissing,
			Field:    fieldDatabaseConnectionString,
			Message: "connection string names no host: pgx resolves an implicit unix socket " +
				"there and skips TLS",
			Action: "name a host in the URI authority, a ?host= query parameter, a keyword " +
				"host=, or the PGHOST environment variable; a libpq service (service= or PGSERVICE) " +
				"is refused",
		}
	}

	claims := effectivePostgresTLSClaims(&scan)
	if len(claims) > 0 && slices.ContainsFunc(entries, isUnixSocketHost) {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseConnectionString,
			Message:  "connection string names TLS on a unix-socket host, where pgx skips TLS",
			Action:   pgTLSOnSocketAction(claims),
		}
	}

	return validatePostgreSQLCertMode(fieldDatabaseConnectionString, scan.tls.sslcertmode, pgConnStringCertSource(&scan))
}

// Client-certificate sources a disable refusal names.
const (
	pgCertSourceDSN = "sslcert/sslkey in the connection string"
	pgCertSourceEnv = "PGSSLCERT/PGSSLKEY in the environment"
	// One of the pair from each source: each is named with its own source.
	pgCertSourceDSNCertEnvKey = "sslcert in the connection string and PGSSLKEY in the environment"
	pgCertSourceDSNKeyEnvCert = "sslkey in the connection string and PGSSLCERT in the environment"
)

// pgConnStringCertSource names what supplies the connection string's effective non-empty
// sslcert/sslkey (the DSN key, else the variable), or "" when neither is in effect.
func pgConnStringCertSource(scan *pgDSNScan) string {
	cert, certFromEnv := scan.tls.sslcert.over(os.Getenv(pgEnvSSLCert))
	key, keyFromEnv := scan.tls.sslkey.over(os.Getenv(pgEnvSSLKey))
	fromDSN := (cert != "" && !certFromEnv) || (key != "" && !keyFromEnv)
	fromEnv := (cert != "" && certFromEnv) || (key != "" && keyFromEnv)
	switch {
	case fromDSN && fromEnv && certFromEnv:
		return pgCertSourceDSNKeyEnvCert
	case fromDSN && fromEnv:
		return pgCertSourceDSNCertEnvKey
	case fromDSN:
		return pgCertSourceDSN
	case fromEnv:
		return pgCertSourceEnv
	}
	return ""
}

// Client-certificate modes pgx v5 parseSSLCertMode accepts, compared exactly: no folding, no trim.
const (
	sslCertModeDisable = "disable"
	sslCertModeAllow   = "allow"
	sslCertModeRequire = "require"
)

// pgEffectiveCertMode merges PGSSLCERTMODE under the DSN key with pgx's precedence: a present
// key wins, empty included; else the variable when SET, empty included, since pgx keeps an
// empty PGSSLCERTMODE to reject it. judged is false when neither names it (pgx defaults to allow).
func pgEffectiveCertMode(dsn pgDSNSetting) (mode string, fromEnv, judged bool) {
	if dsn.set {
		return dsn.value, false, true
	}
	mode, judged = os.LookupEnv(pgEnvSSLCertMode)
	return mode, true, judged
}

// validatePostgreSQLCertMode refuses an effective sslcertmode pgx would fail to parse, and a
// disable that makes pgx skip a client certificate or key in effect (#2310), named by certSource ("" when
// none). field picks the arm: the typed fields' DSN carries no sslcertmode, so only the
// connection string can shadow the variable. The error names the source, never a value.
func validatePostgreSQLCertMode(field string, dsn pgDSNSetting, certSource string) error {
	mode, fromEnv, judged := pgEffectiveCertMode(dsn)
	if !judged {
		return nil
	}
	if mode != sslCertModeDisable && mode != sslCertModeAllow && mode != sslCertModeRequire {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    field,
			Message: "pgx refuses to parse any other sslcertmode than disable, allow or require, an empty " +
				"value included, so the connection would fail when it opens",
			Action: pgCertModeAction(field, fromEnv, "disable, allow or require", ""),
		}
	}
	if mode == sslCertModeDisable && certSource != "" {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    field,
			Message: "sslcertmode disable makes pgx skip the client certificate and key, so the connection " +
				"would authenticate without the configured client certificate",
			Action: pgCertModeAction(field, fromEnv, "allow, or require where the TLS mode guarantees TLS",
				", or remove the client certificate and key ("+certSource+")"),
		}
	}
	return nil
}

// pgCertModeAction is the source, the remedy and any extra exit, then the allowed values.
func pgCertModeAction(field string, fromEnv bool, values, extraExit string) string {
	return pgCertModeSource(fromEnv) + pgCertModeExit(field, fromEnv, values) + extraExit +
		". Allowed values: disable, allow, require."
}

func pgCertModeSource(fromEnv bool) string {
	source := pgDSNSSLCertMode + " in the connection string. "
	if fromEnv {
		source = pgEnvSSLCertMode + " in the environment, where a set but empty value counts. "
	}
	return "this one arrived through " + source
}

// pgCertModeExit is the remedy per arm. A DSN-sourced value is changed, not dropped, since
// dropping the key would expose PGSSLCERTMODE behind it.
func pgCertModeExit(field string, fromEnv bool, values string) string {
	if !fromEnv {
		return "Set that key in the connection string to " + values
	}
	if field == fieldDatabaseConnectionString {
		return "Unset that variable, or shadow it with an explicit sslcertmode=allow in the connection string"
	}
	return "Unset that variable or set it to " + values
}

// pgServiceSource names what makes pgx resolve a libpq service, or "" when nothing does. pgx
// keys on the DSN key's presence: an empty service= still resolves, from an unnamed [] section.
func pgServiceSource(scan *pgDSNScan) string {
	switch {
	case scan.service.set:
		return "service= in the connection string"
	case os.Getenv(pgEnvService) != "":
		return "PGSERVICE in the environment"
	}
	return ""
}

// pgTLSClaim is one key that claims TLS after the merge. The arm decides the exit, so it
// travels with the source; source and dsn are key NAMES, never the values behind them.
type pgTLSClaim struct {
	source string
	dsn    string
	isEnv  bool
}

// exit is the remedy for one claim, worded for the arm it arrived on. The arms differ
// because the merge is DSN-over-env: an env-sourced claim is only reachable when the DSN
// names no such key, so there is nothing in the string to drop, and dropping a key that
// shadows the variable would expose it instead — that arm's DSN-side exit is to ADD a
// non-claiming value.
func (c pgTLSClaim) exit() string {
	if c.isEnv {
		return "Unset that variable, or shadow it with a non-claiming " + c.dsn +
			" in the connection string (a present key, empty included, wins over the environment)"
	}
	return "Drop that key from the connection string or give it a non-claiming value"
}

// pgTLSOnSocketAction names EVERY claiming source with its own exit, because each one
// refuses on its own: clearing the first would only surface the next at the following
// boot. The TCP-host exit is the one that clears them all, and both forms end with the
// judged surface.
func pgTLSOnSocketAction(claims []pgTLSClaim) string {
	dsnKeys := make([]string, 0, len(pgSSLEnvKeys))
	envKeys := make([]string, 0, len(pgSSLEnvKeys))
	for _, k := range pgSSLEnvKeys {
		dsnKeys = append(dsnKeys, k.dsn)
		envKeys = append(envKeys, k.env)
	}
	judged := " Judged: " + strings.Join(dsnKeys, "/") + " in the connection string, " +
		strings.Join(envKeys, "/") + " in the environment"

	if len(claims) == 1 {
		return "this one arrived through " + claims[0].source + ". " + claims[0].exit() +
			", or use a TCP host." + judged
	}
	per := make([]string, 0, len(claims))
	for _, c := range claims {
		per = append(per, c.source+" — "+c.exit())
	}
	return "several claims are in effect and each refuses on its own: " + strings.Join(per, "; ") +
		"; or use a TCP host, which clears them all." + judged
}

// effectivePostgresTLSClaims merges each PGSSL* variable under the DSN with pgx
// precedence (DSN key present, empty included, wins; empty env is ignored) and
// returns every claiming source in the scan's key order — the DSN keyword or the
// environment variable, per key.
func effectivePostgresTLSClaims(scan *pgDSNScan) []pgTLSClaim {
	var claims []pgTLSClaim
	for _, k := range pgSSLEnvKeys {
		value, fromEnv := scan.tls.setting(k.dsn).over(os.Getenv(k.env))
		if !pgTLSKeyClaims(k.dsn, value) {
			continue
		}
		source := k.env
		if !fromEnv {
			source = scan.claimSource(k.dsn)
		}
		claims = append(claims, pgTLSClaim{source: source, dsn: k.dsn, isEnv: fromEnv})
	}
	return claims
}

// validatePostgreSQLTLSCoherence refuses a database.tls block pgx would not honor: TLS claimed
// on a unix-socket host entry, material under a non-TLS mode, or a lone cert/key.
func validatePostgreSQLTLSCoherence(cfg *DatabaseConfig) error {
	hasMaterial := cfg.TLS.CertFile != "" || cfg.TLS.KeyFile != "" || cfg.TLS.CAFile != ""
	claimsTLS := hasMaterial || (cfg.TLS.Mode != "" && cfg.TLS.Mode != sslModeDisable)
	if claimsTLS && slices.ContainsFunc(pgHostEntries(cfg.Host), isUnixSocketHost) {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseTLS,
			Message: "database.tls cannot apply to a unix socket host: pgx dials an absolute-path host " +
				"over a unix socket and skips TLS there, silently dropping the configured mode and material",
			Action: "remove the database.tls block (or set mode: disable with no material), or use a TCP host",
		}
	}
	if hasMaterial && !slices.Contains(pgTLSMandatorySSLModes, cfg.TLS.Mode) {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseTLS,
			Message: "TLS cert/key/ca require a mode that guarantees TLS; under disable/allow/prefer " +
				"(or an unset mode, which defaults to prefer) pgx silently discards the material, downgrades " +
				"to plaintext, or (for ca: system) silently upgrades the mode — none of which is what the config says",
			Action: "set database.tls.mode to require, verify-ca, or verify-full",
		}
	}

	// Client-certificate (mTLS) auth requires BOTH sslcert and sslkey; pgx rejects a lone
	// one only at connect time, where go-bricks redacts the parse error.
	if (cfg.TLS.CertFile != "") != (cfg.TLS.KeyFile != "") {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseTLS,
			Message:  "sslcert and sslkey must be configured together for client-certificate (mTLS) auth",
			Action:   "set both database.tls.cert and database.tls.key, or neither",
		}
	}
	return nil
}

// pgHostEntries mirrors pgx v5 ParseConfig's untrimmed strings.Split of the host list.
func pgHostEntries(host string) []string {
	return strings.Split(host, ",")
}

// isUnixSocketHost mirrors pgx v5 pgconn isAbsolutePath, which routes a host to a unix
// socket with TLS skipped; any divergence from pgx reopens the TLS-drop hole.
func isUnixSocketHost(host string) bool {
	return strings.HasPrefix(host, "/") || len(host) >= 3 && host[0] >= 'A' && host[0] <= 'Z' && host[1] == ':' && host[2] == '\\'
}

// validateOracleFields validates Oracle-specific configuration fields.
// It ensures that exactly one of Service.Name, SID, or Database is configured,
// mirroring the DSN selection logic in database/oracle/connection.go — except in
// connection-string mode, where the DSN supplies the identifier and none is required.
func validateOracleFields(cfg *DatabaseConfig) error {
	// Oracle TLS (tcps/wallet) is not implemented in go-bricks, so reject the whole
	// database.tls block rather than silently ignoring it — mode included, since nothing
	// wires the TLS it implies, leaving an operator to believe the connection is encrypted.
	if cfg.TLS.Mode != "" || cfg.TLS.CertFile != "" || cfg.TLS.KeyFile != "" || cfg.TLS.CAFile != "" {
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    fieldDatabaseTLS,
			Message:  "database.tls settings are not supported for Oracle (tcps/wallet is not implemented)",
			Action:   "remove the database.tls block for Oracle connections",
		}
	}

	serviceSet := cfg.Oracle.Service.Name != ""
	sidSet := cfg.Oracle.Service.SID != ""
	databaseSet := cfg.Database != ""

	count := 0
	if serviceSet {
		count++
	}
	if sidSet {
		count++
	}
	if databaseSet {
		count++
	}

	// buildOracleDSN returns ConnectionString verbatim, so none of these fields is
	// consulted in that mode — the DSN carries the identifier. Requiring a separate
	// one that is then ignored would reject a valid connection-string-only config.
	if count == 0 && cfg.ConnectionString == "" {
		return &ConfigError{
			Category: errCategoryMissing,
			Field:    "oracle connection identifier",
			Message:  "exactly one required",
			Action:   "set database.oracle.service.name, database.oracle.service.sid, or database.database",
		}
	}

	if count > 1 {
		configured := make([]string, 0, 3)
		if serviceSet {
			configured = append(configured, "service name")
		}
		if sidSet {
			configured = append(configured, "SID")
		}
		if databaseSet {
			configured = append(configured, "database name")
		}
		return &ConfigError{
			Category: errCategoryInvalid,
			Field:    "oracle connection identifier",
			Message:  "multiple identifiers configured",
			Action:   fmt.Sprintf("remove all but one of: %s", strings.Join(configured, ", ")),
		}
	}

	return nil
}
