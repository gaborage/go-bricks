package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/maps"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	envprovider "github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/gaborage/go-bricks/internal/configdecode"
	"github.com/gaborage/go-bricks/internal/pathutil"
	"github.com/gaborage/go-bricks/logger"
)

// configSections is the set of top-level keys that hold a config sub-tree (a map), not a
// scalar. It mirrors the koanf-tagged fields of the Config struct, plus "observability"
// (unmarshaled separately by the observability package from the same koanf instance). A bare
// environment variable named after one of these (DEBUG, CACHE, SERVER, …) — common in
// container runtimes that inject Docker-link vars like SERVER_PORT=tcp://IP:PORT — is never a
// valid config value and is dropped in the env TransformFunc BEFORE koanf unflattens, so it
// cannot collide with a legitimate sub-key (e.g. DEBUG vs DEBUG_ENABLED) during unflatten. The
// set deliberately omits "custom" and any service-specific prefix: those reach config only via
// sub-keys (custom.* / the InjectInto escape hatch) and a bare CUSTOM env var is meaningless.
var configSections = map[string]bool{
	"app":           true,
	"server":        true,
	fieldDatabase:   true,
	fieldDatabases:  true,
	fieldCache:      true,
	"log":           true,
	fieldMessaging:  true,
	"multitenant":   true,
	fieldDebug:      true,
	"source":        true,
	"scheduler":     true,
	"websocket":     true,
	"outbox":        true,
	"inbox":         true,
	"keystore":      true,
	fieldAuth:       true,
	"observability": true,
}

// Load loads configuration from multiple sources with priority:
// 1. Environment variables (highest priority)
// 2. YAML configuration files
// 3. Default values (lowest priority)
//
// The three operator layers (both YAML files and the environment) load through the
// source's recording merge, so presence — which keys the operator actually delivered —
// is recorded at the merge seam itself; the defaults load silently (ADR-104).
func Load() (*Config, error) {
	src, err := newDefaultedSource()
	if err != nil {
		return nil, err
	}

	// Load from YAML file (if exists) - try both .yaml and .yml extensions
	if err := tryLoadYAMLFile(src, "config"); err != nil {
		return nil, err
	}

	// Load environment-specific YAML (if exists). The suffix must honor APP_ENV from the
	// environment so a 12-factor deployment (APP_ENV=production + config.production.yaml)
	// selects the right overlay — the env provider is loaded only below (after this
	// selection), so reading koanf alone would always see the default/config.yaml value.
	env := resolveEnvOverlaySuffix(src.k)
	if env != "" {
		envFile := fmt.Sprintf("config.%s", env)
		if err := tryLoadYAMLFile(src, envFile); err != nil {
			return nil, err
		}
	}

	// Load environment variables (highest priority).
	//
	// SECURITY (M4): the env provider has no Prefix filter, so it ingests EVERY process
	// environment variable. A bare env var whose name maps onto an existing config section
	// (CACHE, DEBUG, DATABASE, …) unflattens to a scalar at that key; the default koanf merge
	// would then replace the nested config map (from defaults/YAML) with the scalar, and
	// UnmarshalWithConf would abort with "expected a map or struct, got string". This is readily
	// triggered in container runtimes (e.g. Kubernetes auto-injects Docker-link vars like
	// SERVER_PORT=tcp://IP:PORT). Two complementary guards neutralize this:
	//
	//  1. TransformFunc drops a bare section-name var (k == a configSections entry, no sub-key)
	//     BEFORE koanf unflattens, so it can never win the intra-source unflatten race against a
	//     legitimate sub-key — i.e. a stray DEBUG=1 cannot silently discard a real DEBUG_ENABLED.
	//  2. skipScalarOverMapMerge guards the merge so any remaining incoming scalar can never
	//     overwrite an existing map node, dropping unrelated collisions instead of corrupting
	//     the tree.
	//
	// Both preserve the InjectInto escape hatch: service-specific config:"..." keys arrive with
	// a sub-path at fresh leaves, so they bypass guard 1 and merge normally under guard 2.
	if err := src.loadRecording(envprovider.Provider(koanfDelim, envprovider.Opt{
		TransformFunc: func(k, v string) (string, any) {
			k = envVarToKey(k)
			// Drop a bare top-level section name (no sub-key); see SECURITY (M4) above.
			if configSections[k] {
				return "", nil
			}
			// Before the provider unflattens: two variables on one selector path collide
			// there, and only one would reach the merge (checkSelectorLayers).
			src.recordSelectorKey(k)
			return k, v
		},
	}), nil, skipScalarOverMapMerge); err != nil {
		return nil, fmt.Errorf("failed to load environment variables: %w", err)
	}

	cfg, decodeErr := src.decode()
	if decodeErr != nil {
		return nil, decodeErr
	}

	if err := Validate(cfg); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// LoadFromMap builds a Config from data alone — framework defaults plus data's dotted keys,
// reading no file and no environment variable — for unit tests of code that reads through
// the getters or InjectInto. data merges as a YAML layer does, so ADR-104 presence and the
// delivered-empty checks see its keys. The tools/migration CLI (go-bricks-migrate) also
// decodes its --source-config file through it, so the file decodes as a service's Load
// decodes it, with no copy of the decoder to keep in sync.
//
// It does NOT run Validate: a module test supplies only the keys it reads, and the section
// checks would refuse that partial tree. Load is the door that validates.
func LoadFromMap(data map[string]any) (*Config, error) {
	src, err := newDefaultedSource()
	if err != nil {
		return nil, err
	}
	if err := src.loadRecording(confmap.Provider(data, koanfDelim), nil, nil); err != nil {
		return nil, fmt.Errorf("failed to load map: %w", err)
	}
	return src.decode()
}

// newDefaultedSource returns a source holding only the framework defaults.
func newDefaultedSource() (*configSource, error) {
	src := newConfigSource()
	if err := loadDefaults(src); err != nil {
		return nil, fmt.Errorf("failed to load defaults: %w", err)
	}
	return src, nil
}

// decode refuses a tree whose key spellings decode would read ambiguously, then unmarshals
// it with Load's decoder and attaches the tree and its presence record to the result — one
// value, one point.
func (s *configSource) decode() (*Config, error) {
	if err := s.checkKeySpelling(); err != nil {
		return nil, err
	}
	var cfg Config
	if err := s.k.UnmarshalWithConf("", &cfg, koanf.UnmarshalConf{
		DecoderConfig: buildDecoderConfig(),
	}); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}
	cfg.src = s
	return &cfg, nil
}

// resolveEnvOverlaySuffix determines the config.<env>.yaml overlay suffix. The APP_ENV
// environment variable takes precedence, because the env provider is loaded only after
// overlay selection — so without this a deployment that sets APP_ENV but ships only
// config.<env>.yaml would silently load the default/config.yaml suffix instead. Falls back
// to the koanf value (defaults / config.yaml) when APP_ENV is unset.
//
// The resolved suffix is interpolated into a filename, so it is validated against the same
// envFormat as cfg.App.Env: a malformed value (path separators, etc.) returns "" so no
// config.<garbage>.yaml read is attempted, leaving checkApp to reject it with a clear
// error rather than an opaque YAML-parse failure.
func resolveEnvOverlaySuffix(k *koanf.Koanf) string {
	env := strings.TrimSpace(os.Getenv(keyToEnvVar(fieldAppEnv)))
	if env == "" {
		env = k.String(fieldAppEnv)
	}
	if !envFormat.MatchString(env) {
		return ""
	}
	return env
}

// keyToEnvVar converts a koanf key (lower.dotted) to its environment-variable name
// (UPPER_SNAKE), the inverse of the env provider's TransformFunc in Load.
func keyToEnvVar(key string) string {
	return strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// envVarToKey is the transform Load applies to every environment variable name. It is the
// half of the pair that actually decides which key a variable reaches, so keyToEnvVar is
// only the inverse where the two round-trip; see envVarForKey.
func envVarToKey(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), "_", ".")
}

// envVarForKey returns the environment variable that reaches key, or "" when none does.
// The blanket underscore-to-dot transform is not injective: a section or tenant name
// carrying "_" makes keyToEnvVar emit a variable that lands on a DIFFERENT key —
// DATABASES_REPORT_DB_PORT reaches databases.report.db.port, not databases.report_db.port —
// so a hint naming it would send an operator to manufacture a second failure.
//
// Such a name no longer survives startup: config.Validate rejects a key under databases,
// multitenant.tenants or keystore.keys that is not ^[a-z0-9-]+$ (ADR-090). This round-trip
// guard is the backstop, not the rule — it also covers keys those three checks do not reach,
// and it keeps the hint honest for a config assembled outside Validate.
func envVarForKey(key string) string {
	envVar := keyToEnvVar(key)
	if envVarToKey(envVar) != key {
		return ""
	}
	return envVar
}

// skipScalarOverMapMerge is a koanf.WithMergeFunc used for the environment-variable load.
// It merges src into dest with the same left-to-right semantics as the default koanf merge
// (github.com/knadh/koanf/maps.Merge), with one guard: an incoming scalar from src never
// overwrites an existing map node in dest. See the SECURITY (M4) note in Load — a stray
// process env var whose name collides with a config section (CACHE, DEBUG, a Kubernetes
// Docker-link var, …) would otherwise replace the section's nested map with a string and
// abort UnmarshalWithConf. Such collisions are dropped (the structured config wins); every
// other key — including service-specific InjectInto keys at fresh leaves — merges normally.
func skipScalarOverMapMerge(src, dest map[string]any) error {
	mergeSkippingScalarOverMap(src, dest)
	return nil
}

// mergeSkippingScalarOverMap recursively merges src into dest, mutating dest. It mirrors
// koanf's default maps.Merge except that a scalar in src is dropped (not written) when dest
// already holds a map at the same key, so an env scalar can never clobber a config subtree.
func mergeSkippingScalarOverMap(src, dest map[string]any) {
	for key, srcVal := range src {
		// A non-nil map[string]any here means dest already holds a map node at key;
		// a missing key or scalar leaf gives the nil/false zero values.
		destMap, destIsMap := dest[key].(map[string]any)

		srcMap, srcIsMap := srcVal.(map[string]any)
		if !srcIsMap {
			// Incoming scalar: take it unless it would clobber an existing map node.
			if destIsMap {
				continue // keep the structured config; drop the colliding scalar.
			}
			dest[key] = srcVal
			continue
		}

		// Incoming map: recurse into an existing map, else set it wholesale.
		if destIsMap {
			mergeSkippingScalarOverMap(srcMap, destMap)
			continue
		}
		dest[key] = srcVal
	}
}

// PerTenantJobKeys returns the tenant keys a per-tenant background job (e.g. the outbox
// relay or the outbox/inbox cleanup jobs) should iterate each cycle:
//
//   - single-tenant mode → a single "" key (one pass with no tenant in context;
//     multitenant.SetTenant with "" is a no-op);
//   - static multi-tenant mode → the configured tenant IDs, sorted for deterministic
//     iteration.
//
// The result is empty ONLY for a degenerate static multi-tenant config with no tenants
// (multitenant.enabled=true but multitenant.tenants omitted) — callers must reject that,
// because a per-tenant job would otherwise silently iterate nothing. Dynamic multi-tenant
// sources are not enumerable here; callers reject them (or run in shared tenancy, which
// does not fan out) before relying on this.
func (c *Config) PerTenantJobKeys() []string {
	if c == nil || !c.Multitenant.Enabled {
		return []string{""}
	}
	ids := make([]string, 0, len(c.Multitenant.Tenants))
	for id := range c.Multitenant.Tenants {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ShouldLogRoutes reports whether the per-route "Route registered" startup lines
// should be emitted. An explicit server.logroutes value always wins; an absent
// key (nil) defaults to development mode (see AppConfig.IsDevelopment) so routes
// are visible at first `go run` while production stays silent. Nil-safe so it is
// correct whether or not Validate has run (app.NewModuleRegistry over a hand-built
// ModuleDeps, or any Config built by hand outside app.NewWithConfig, reaches this
// unvalidated).
func (c *Config) ShouldLogRoutes() bool {
	if c == nil {
		return false
	}
	if c.Server.LogRoutes != nil {
		return *c.Server.LogRoutes
	}
	return c.App.IsDevelopment()
}

// SecretFloor is the effective keystore.secretminlength: the documented default
// when the pointer is nil, otherwise the configured value, which check has
// bounded at that default or above (ADR-095). Validate's normalize fills the
// pointer with this same answer, so after Validate the two never disagree; the
// accessor exists for the reader, as IsCacheCritical does for cache.critical.
func (c *KeyStoreConfig) SecretFloor() int {
	if c == nil || c.SecretMinLength == nil {
		return DefaultKeyStoreSecretMinLength
	}
	return *c.SecretMinLength
}

// IsCacheCritical reports whether a failing cache probe should fail /ready with 503.
// Non-critical by default (ADR-094): only an explicit cache.critical=true opts into
// readiness gating, so an absent key — and a nil receiver — leaves the probe informational.
func (c *Config) IsCacheCritical() bool {
	if c == nil {
		return false
	}
	return c.Cache.Critical
}

// IsMessagingConsumersCritical reports whether a consumer that has given up re-subscribing
// should fail /ready with 503. Opt-in and absent-means-false, as cache.critical is after
// ADR-094, but it decides more than criticality: an absent key — and a nil receiver — leaves
// the consumer arm out of the probe entirely, so a consumer that gave up reads healthy rather
// than unhealthy-but-advisory. See wiki/adr_114_critical_consumer_readiness.md.
func (c *Config) IsMessagingConsumersCritical() bool {
	if c == nil {
		return false
	}
	return c.Messaging.Consumers.Critical
}

// tryLoadYAMLFile attempts to load a YAML configuration file with both .yaml and .yml extensions.
// It tries .yaml first, then falls back to .yml if .yaml is not found.
// Both extensions are optional - no error is returned if neither file exists.
// However, syntax errors, permission errors, and other I/O errors are propagated.
// Whichever extension wins loads through the recording merge, so a key an operator wrote
// in either file counts as delivered.
func tryLoadYAMLFile(s *configSource, baseName string) error {
	yamlFile := baseName + ".yaml"
	if err := s.loadRecording(file.Provider(yamlFile), yaml.Parser(), nil); err != nil {
		// If file doesn't exist, try .yml fallback
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to load %s: %w", yamlFile, err)
		}

		// Try .yml extension as fallback
		ymlFile := baseName + ".yml"
		if err := s.loadRecording(file.Provider(ymlFile), yaml.Parser(), nil); err != nil {
			// File not found is OK - config files are optional
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("failed to load %s: %w", ymlFile, err)
			}
		}
	}
	return nil
}

// buildDecoderConfig is the decoder for Load: it replicates koanf's default Unmarshal
// decoder (knadh/koanf/v2 koanf.go:265-272) plus the keystore tree reader (dotted
// keystore.keys names and messaging.seal.active selectors, ADR-144), the delivered-empty
// scalar guard, the numeric-duration guard and the comma-split slice hook (so a single env
// var can express a []string). koanf fills in Result and TagName at unmarshal time.
func buildDecoderConfig() *mapstructure.DecoderConfig {
	return &mapstructure.DecoderConfig{
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			keystoreTreeHook(),
			configdecode.EmptyStringToScalarGuardHookFunc(),
			configdecode.NumericToDurationGuardHookFunc(),
			stringToTrimmedSliceHookFunc(listSeparator),
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
		),
		WeaklyTypedInput: true,
	}
}

// unmarshalDecoderConfig is the decoder for the public Config.Unmarshal. It mirrors koanf's
// default Unmarshal decoder (StringToTimeDurationHookFunc + text-unmarshaler + WeaklyTypedInput)
// plus the keystore tree reader (so Unmarshal of the keystore section, its keys map or one
// entry reads dotted names as Load does), the delivered-empty scalar guard and the
// numeric-duration guard — deliberately WITHOUT the comma-split slice hook, so
// string -> []string keeps koanf's default single-element wrap on this public seam instead of
// silently comma-splitting. (koanf's default uses its own unexported textUnmarshalerHookFunc;
// the exported mapstructure.TextUnmarshallerHookFunc is the closest public equivalent and
// differs only for custom string types no framework config field uses.)
func unmarshalDecoderConfig() *mapstructure.DecoderConfig {
	return &mapstructure.DecoderConfig{
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			keystoreTreeHook(),
			configdecode.EmptyStringToScalarGuardHookFunc(),
			configdecode.NumericToDurationGuardHookFunc(),
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
		),
		WeaklyTypedInput: true,
	}
}

// listSeparator is the one separator a scalar string uses to express a multi-element list.
// The decode hook and the delivered-empty check below both read it, so "what counts as no
// entries" cannot be answered differently by the two.
const listSeparator = ","

// stringToTrimmedSliceHookFunc splits a scalar string into []string on sep,
// trimming each element and dropping empties. Scoped to string -> []string only
// (Type-level), so []byte, other slices, and YAML sequences are untouched. This
// lets a single env var express a multi-element list, e.g.
// SCHEDULER_SECURITY_CIDRALLOWLIST=10.0.0.0/8,192.168.0.0/16.
func stringToTrimmedSliceHookFunc(sep string) mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if f.Kind() != reflect.String || t != reflect.TypeOf([]string(nil)) {
			return data, nil
		}
		// reflect.Value.String() (not data.(string)) so named string types don't panic.
		return splitAndTrimList(reflect.ValueOf(data).String(), sep), nil
	}
}

// derivedDefaultKeys is the allowlist of koanf keys whose default VALUE is rendered by the
// normalize phase instead of being written again below. One mechanism per key, deliberately
// not one mechanism for all of them (design doc decision 17): keys that must FAIL on zero —
// app.name, server.port, server.timeout.{read,write,middleware,shutdown}, log.level — stay
// hand-written in koanfOnlyDefaults, because deriving them would silently turn a required key
// into a defaulted one.
//
// Full derivation is barred beyond that: see derivationDeniedPrefixes for the key spaces
// that must never be derived and why.
//
// A key joins this list only when normalize owns its fill AND its value is mode-invariant —
// a default that differs between single- and multi-tenant (the manager pool sizes, where zero
// means unlimited) cannot be preloaded without overriding that meaning. Both properties are
// enforced by test, not by review.
var derivedDefaultKeys = []string{
	"app.startup.timeout",
	"cache.loadtimeout",
	"cache.redis.mode",
	"cache.redis.port",
	"cache.redis.poolsize",
	"cache.redis.dialtimeout",
	"cache.redis.readtimeout",
	"cache.redis.writetimeout",
	"cache.redis.maxretries",
	"cache.redis.minretrybackoff",
	"cache.redis.maxretrybackoff",
	"keystore.secretminlength",
	"scheduler.summary.window",
	"scheduler.timeout.shutdown",
	"scheduler.timeout.slowjob",
	"server.bodylimit",
	"server.timeout.idle",
	"source.type",
	"websocket.maxconnections",
	"websocket.maxmessagebytes",
	"websocket.pinginterval",
	"websocket.timeout.write",
}

// derivationDeniedPrefixes are key spaces that must never be DERIVED, whatever the allowlist
// says, because their meaning is built on what the explicit map states rather than on what
// normalize fills:
//
//   - database identity keys (database., databases, multitenant.tenants) — a derived value
//     would decide, in normalize, whether a section exists at all, and ADR-047 reads the
//     decoded absence of one as the supported database-free posture. It no longer fakes
//     ADR-051 delivery — ADR-104 records presence at the merge seam, so preloading cannot —
//     but it would still answer a question the operator never answered.
//   - posture tri-states (server.logroutes and the keepalive flag under database.) — nil
//     means "the shipped default", and a derived value writes a concrete value that erases
//     that state, and a false also silently flips the posture (ADR-048). cache.critical is
//     a plain bool whose meaning is "only an explicit true gates" (ADR-094), so a derived
//     value would hand that opt-in to normalize instead of to the operator.
//   - debug. — its fail-closed check reads the DECODED struct rather than koanf, so deriving
//     these would hand that posture to whatever normalize fills instead of to the explicit
//     literals that state it today (which are legitimate and stay). debug.allowedips is the
//     key that makes it matter: ADR-049's fail-closed posture would be decided by normalize
//     rather than by the explicit map that states it.
//
// The entries blanket whole sections — database. also covers the pool sizes, debug. the
// non-posture keys — because an identity or posture key is not separable from its section by
// prefix; the cost is that a few derivable keys are denied along with them.
var derivationDeniedPrefixes = []string{
	"database.",
	"databases",
	"debug.",
	"multitenant.tenants",
	"cache.critical",
	"server.logroutes",
}

// derivedDefaults renders the allowlisted keys by normalizing a zero Config and picking them
// out of the result, so the Go-side constants normalize applies are the single truth for
// those keys (ADR-064: normalize has to handle a hand-built config anyway).
//
// Durations are rendered as strings and pointers are dereferenced, so a koanf getter sees
// the same type it saw when these values were literals.

func derivedDefaults() (map[string]any, error) {
	// Normalizing the whole zero Config, rather than calling the three functions that own
	// these keys, is deliberate: the allowlist is meant to grow as sections adopt normalize
	// (design doc decision 17), and a per-key call list would have to grow with it. The cost
	// is that every Load now depends on normalize succeeding on a zero Config for EVERY
	// section, which the tests below pin in both deployment modes.
	var zero Config
	if err := normalize(&zero); err != nil {
		// Passing the section error through raw would send an operator editing config that
		// has not been loaded yet: reaching here means a normalize rule started rejecting an
		// empty Config, which is a framework defect, not a deployment one.
		return nil, fmt.Errorf("deriving koanf defaults: framework defect, normalize rejected an empty Config: %w", err)
	}

	flat, err := flattenConfig(&zero)
	if err != nil {
		return nil, err
	}

	// A key whose normalized value equals its Go zero carries no default at all: preloading
	// it would write "0s" or 0 where the hand-written literal carried a real value. That is
	// the shape a key takes when it joins the allowlist BEFORE its fill moves into normalize.
	bare, err := flattenConfig(&Config{})
	if err != nil {
		return nil, err
	}

	derived := make(map[string]any, len(derivedDefaultKeys))
	for _, key := range derivedDefaultKeys {
		if prefix, denied := deniedDerivation(key); denied {
			return nil, fmt.Errorf("deriving koanf defaults: %q is under %q, which must stay absent unless configured", key, prefix)
		}

		value, ok := flat[key]
		if !ok {
			return nil, fmt.Errorf("deriving koanf defaults: normalize does not fill %q", key)
		}
		if reflect.DeepEqual(value, bare[key]) {
			return nil, fmt.Errorf("deriving koanf defaults: normalize leaves %q at its zero value, so it has no default to derive", key)
		}
		rendered, err := renderDefault(key, value)
		if err != nil {
			return nil, err
		}
		derived[key] = rendered
	}
	return derived, nil
}

// deniedDerivation reports whether key names a value that must not be derived.
func deniedDerivation(key string) (prefix string, denied bool) {
	return matchesPrefix(key, derivationDeniedPrefixes)
}

// matchesPrefix reports the first prefix key falls under, case-insensitively — koanf keys are
// lowercase, so a mixed-case entry in either list is a mistake that should still be caught.
func matchesPrefix(key string, prefixes []string) (prefix string, matched bool) {
	lower := strings.ToLower(key)
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			return p, true
		}
	}
	return "", false
}

// flattenConfig turns a Config into the dotted key space koanf stores, using the same koanf
// tags the loader unmarshals through.
func flattenConfig(cfg *Config) (map[string]any, error) {
	var nested map[string]any
	dec, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{Result: &nested, TagName: "koanf"})
	if err != nil {
		return nil, fmt.Errorf("deriving koanf defaults: %w", err)
	}
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("deriving koanf defaults: %w", err)
	}

	flat, _ := maps.Flatten(nested, nil, koanfDelim) // second return is the key-path index, unused here
	return flat, nil
}

// renderDefault matches the type a hand-written literal would have carried.
//
// A nil pointer is an error rather than a nil default: normalize is supposed to have filled
// every allowlisted key, and writing nil here would quietly remove a default — for
// keystore.secretminlength that is the secret-length floor — instead of saying so.
func renderDefault(key string, value any) (any, error) {
	switch v := value.(type) {
	case time.Duration:
		return v.String(), nil
	default:
		rv := reflect.ValueOf(value)
		if rv.Kind() != reflect.Pointer {
			return value, nil
		}
		// Every pointer type, not just *int — though note which direction actually bites: a
		// nil written into the defaults map still decodes to nil, so a tri-state survives it;
		// it is a DEREFERENCED false that erases the absent-vs-explicit-false distinction
		// ADR-046 and ADR-048 read. Those keys are denied outright above; this branch only
		// catches a normalize regression on a key that is legitimately derivable.
		if rv.IsNil() {
			return nil, fmt.Errorf("deriving koanf defaults: normalize left %q nil", key)
		}
		// Re-enter rather than returning the element directly: a *time.Duration still has to
		// render as a unit string, and a **T has to reach its value.
		return renderDefault(key, rv.Elem().Interface())
	}
}

// loadDefaults seeds the framework's own answers. It loads SILENTLY — presence is recorded
// only for the operator's layers (ADR-104), so no default can read as delivered whatever it
// writes into the tree.
func loadDefaults(s *configSource) error {
	defaults := koanfOnlyDefaults()

	derived, err := derivedDefaults()
	if err != nil {
		return err
	}
	merged, err := mergeDefaults(defaults, derived)
	if err != nil {
		return err
	}

	return s.k.Load(confmap.Provider(merged, koanfDelim), nil)
}

// mergeDefaults joins the hand-written and derived maps under the one rule that holds at
// load time rather than in review: a key may not be written by both, because merge order
// would silently pick the winner.
func mergeDefaults(handWritten, derived map[string]any) (map[string]any, error) {
	for key, value := range derived {
		if _, collides := handWritten[key]; collides {
			return nil, fmt.Errorf("loading defaults: %q is both derived and hand-written", key)
		}
		handWritten[key] = value
	}
	return handWritten, nil
}

// koanfOnlyDefaults are the keys koanf alone declares: the ones that must fail validation
// when unset, and the ones nothing reads through a normalize-filled struct field.
func koanfOnlyDefaults() map[string]any {
	return map[string]any{
		"app.name":                      "gobricks-service",
		"app.version":                   "v1.0.0",
		fieldAppEnv:                     EnvDevelopment,
		"app.debug":                     false,
		"app.namespace":                 "default",
		fieldAppRateLimit:               100,
		"app.rate.burst":                200,
		"app.rate.ippreguard.enabled":   true,
		"app.rate.ippreguard.threshold": 2000,

		// Server defaults. The bodylimit and timeout.idle keys are DERIVED — see
		// derivedDefaultKeys — so only the keys normalize does not own are written here.
		"server.host":               "0.0.0.0",
		fieldServerPort:             8080,
		"server.timeout.read":       DefaultServerReadTimeout.String(),
		"server.timeout.write":      DefaultServerWriteTimeout.String(),
		"server.timeout.middleware": "5s",
		"server.timeout.shutdown":   DefaultServerShutdownTimeout.String(),
		"server.path.base":          "",
		"server.path.health":        "/health",
		"server.path.ready":         "/ready",
		"server.gzip.minlength":     1024,
		fieldServerTrustedProxies:   []string{},

		// Database defaults not provided for deterministic behavior
		// Database will only be enabled when explicitly configured

		// Cache defaults. The redis port/pool/timeout/retry keys are DERIVED — see
		// derivedDefaultKeys — so only the keys normalize does not own are written here.
		"cache.enabled":        false,
		"cache.type":           CacheTypeRedis,
		"cache.redis.host":     defaultHost,
		"cache.redis.password": "",
		fieldCacheRedisDB:      0,

		fieldLogLevel:       logger.LevelInfo,
		"log.pretty":        false,
		"log.output.format": "auto",
		"log.output.file":   "",

		// Debug endpoints defaults (disabled by default for security)
		"debug.enabled":              false,
		"debug.pathprefix":           pathutil.SystemPrefix,
		"debug.allowedips":           []string{"127.0.0.1", "::1"},
		"debug.trustedproxies":       []string{},
		"debug.bearertoken":          "",
		"debug.endpoints.goroutines": true,
		"debug.endpoints.gc":         true,
		"debug.endpoints.health":     true,
		"debug.endpoints.info":       true,

		// Scheduler defaults. The timeout keys are DERIVED — see derivedDefaultKeys — so only
		// the keys normalize does not own are written here.
		"scheduler.security.cidrallowlist":  []string{},
		"scheduler.security.trustedproxies": []string{},

		// Auth defaults. Hand-written rather than derived: the auth section has no
		// normalize step, because the keys an unset deployment leaves empty
		// (auth.jwt.issuer, auth.jwt.audience) are required by the verifier, not by
		// config load — filling them in normalize would invent an identity.
		fieldAuthAlgorithms:            []string{AlgorithmRS256, AlgorithmPS256},
		fieldAuthLeeway:                "30s",
		fieldAuthJWKSTTL:               "15m",
		fieldAuthJWKSStaleCeiling:      "1h",
		fieldAuthJWKSMinRefresh:        "30s",
		fieldAuthJWKSMaxBodyBytes:      defaultAuthJWKSMaxBodyBytes,
		"auth.jwt.telemetry.enduserid": false,
	}
}
