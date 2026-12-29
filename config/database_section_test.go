package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/observability"
)

const (
	// The two supported non-URI Oracle DSN spellings (database/oracle/connection.go hands
	// either to godror verbatim). Both must stay unclaimed by PostgreSQL keyword inference.
	oracleTNSDescriptorDSN = "(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=host)(PORT=1521))(CONNECT_DATA=(SERVICE_NAME=XE)))"
	oracleEasyConnectDSN   = "user/pass@localhost:1521/svc"
)

// TestMain unsets the judged PGSSL* variables for the whole package: the typed-field arm reads
// PGSSLCERTMODE, PGSSLCERT and PGSSLKEY, so an ambient value would otherwise flip any PostgreSQL
// section's verdict.
func TestMain(m *testing.M) {
	testutil.UnsetPostgresSSLEnv()
	os.Exit(m.Run())
}

// hermeticPGEnv clears every libpq environment variable the DSN rules read or could be
// thought to read, so a developer machine's own PG* settings cannot flip a result.
func hermeticPGEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"PGHOST", "PGSERVICE", "PGSERVICEFILE", "PGPASSFILE"} {
		t.Setenv(k, "")
	}
	// Unset, not empty: pgx honors a set but empty PGSSLCERTMODE, to reject it.
	for _, k := range pgSSLEnvKeys {
		testutil.UnsetEnv(t, k.env)
	}
}

// requireConnStringRefusal runs the connect door on a section carrying only cs and returns the
// ConfigError it must produce. The no-echo assertion lives here so every refusal case gets it:
// a scanned DSN can carry password text.
func requireConnStringRefusal(t *testing.T, cs string) *ConfigError {
	t.Helper()
	cfg := DatabaseConfig{ConnectionString: cs}

	var cfgErr *ConfigError
	require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
	assert.Equal(t, fieldDatabaseConnectionString, cfgErr.Field)
	assert.NotContains(t, cfgErr.Error(), cs, "must never echo the connection string")
	return cfgErr
}

// assertConnStringRefusal is requireConnStringRefusal for [C65.2]'s two host rules. The Action
// assertions live here — the remedy text is the operator's whole exit, and the category
// already says which of the two rules fired.
func assertConnStringRefusal(t *testing.T, cs, wantCategory string) *ConfigError {
	t.Helper()
	cfgErr := requireConnStringRefusal(t, cs)
	assert.Equal(t, wantCategory, cfgErr.Category)

	switch wantCategory {
	case errCategoryMissing:
		for _, want := range []string{
			"URI authority", "?host= query parameter", "keyword host=",
			"PGHOST environment variable", "a libpq service (service= or PGSERVICE) is refused",
		} {
			assert.Contains(t, cfgErr.Action, want, "rule 1 must name every host source and the service refusal")
		}
	case errCategoryInvalid:
		// Which remedy is named depends on the arm; the arm tests pin that. Here only
		// that ONE of them is named, so a source-aware Action cannot lose both.
		assert.Regexp(t, `Unset that variable|Drop that key`, cfgErr.Action)
		assert.Contains(t, cfgErr.Action, "use a TCP host")
		assert.Contains(t, cfgErr.Action, "connection string")
		// One claiming source reads "this one arrived through X"; several are enumerated
		// instead. Either way the Action must attribute the refusal, never just refuse.
		assert.Regexp(t, `this one arrived through|each refuses on its own`, cfgErr.Action)
		for _, k := range pgSSLEnvKeys {
			assert.Contains(t, cfgErr.Action, k.dsn, "rule 2 must name every DSN TLS key")
			assert.Contains(t, cfgErr.Action, k.env, "rule 2 must name every PGSSL* variable")
		}
	}
	return cfgErr
}

func TestDatabaseSectionConstructorsNamePathAndPlacement(t *testing.T) {
	tests := []struct {
		name          string
		section       section
		wantPath      string
		wantPlacement placement
	}{
		{name: "root", section: rootDatabaseSection(), wantPath: "database", wantPlacement: placementRoot},
		{name: "named", section: namedDatabaseSection("reporting"), wantPath: "databases.reporting", wantPlacement: placementNamed},
		{name: "tenant", section: tenantDatabaseSection("acme"), wantPath: "multitenant.tenants.acme.database", wantPlacement: placementTenant},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantPath, tt.section.path)
			assert.Equal(t, tt.wantPlacement, tt.section.placement)
		})
	}
}

func TestNormalizeDatabaseValuesStartupRejectsTypeContradictingScheme(t *testing.T) {
	cfg := DatabaseConfig{ConnectionString: "postgres://u:p@h:5432/d", Type: Oracle}
	before := cfg

	err := normalizeDatabaseValues(&cfg, rootDatabaseSection(), dbStrictnessStartup)

	assertValidationError(t, err, "conflicts with the connectionstring")
	assert.Equal(t, before, cfg, "clone-commit: a rejected config must come back untouched")
}

func TestNormalizeDatabaseValuesConnectToleratesTypeContradictingScheme(t *testing.T) {
	cfg := DatabaseConfig{ConnectionString: "postgres://u:p@h:5432/d", Type: Oracle}

	require.NoError(t, normalizeDatabaseValues(&cfg, rootDatabaseSection(), dbStrictnessConnect))

	assert.Equal(t, Oracle, cfg.Type, "connect strictness keeps the explicit type; the dial reports the conflict")
	assert.Equal(t, defaultPoolMaxConnections, cfg.Pool.Max.Connections, "defaults are still applied")
}

func TestNormalizeDatabaseValuesConnectSkipsIdentityChecks(t *testing.T) {
	// A dynamic provider may return host/port/user only (PostgreSQL defaults the
	// database name to the user); startup would reject this, connect must not.
	cfg := DatabaseConfig{Type: PostgreSQL, Host: "h", Port: 5432, Username: "u"}

	require.NoError(t, normalizeDatabaseValues(&cfg, rootDatabaseSection(), dbStrictnessConnect))
	require.Error(t, normalizeDatabaseValues(&DatabaseConfig{Type: PostgreSQL, Host: "h", Port: 5432, Username: "u"}, rootDatabaseSection(), dbStrictnessStartup))
}

func TestNormalizeDatabaseValuesStartupPreservesPathOrder(t *testing.T) {
	// Field path: type → core fields → vendor → pool. A bad type wins over a
	// missing host; a missing host wins over bad TLS. Connection-string path:
	// inference/conflict → type → optional port → pool → vendor.
	tests := []struct {
		name string
		cfg  DatabaseConfig
		want string
	}{
		{name: "fields_type_before_host", cfg: DatabaseConfig{Type: "mysql"}, want: "database.type"},
		{name: "fields_host_before_tls", cfg: DatabaseConfig{Type: PostgreSQL, TLS: TLSConfig{CertFile: "c"}}, want: "database.host"},
		{name: "cs_pool_before_vendor", cfg: DatabaseConfig{ConnectionString: "postgres://u:p@h/d", TLS: TLSConfig{Mode: "require"}, Pool: PoolConfig{Idle: PoolIdleConfig{Time: -1}}}, want: "database.pool.idle.time"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertValidationError(t, normalizeDatabaseValues(&tt.cfg, rootDatabaseSection(), dbStrictnessStartup), tt.want)
		})
	}
}

func TestNormalizeDatabaseSectionPlacementRules(t *testing.T) {
	configured := func() DatabaseConfig {
		return DatabaseConfig{Type: PostgreSQL, Host: "h", Port: 5432, Database: "d", Username: "u"}
	}
	withManager := func() DatabaseConfig {
		c := configured()
		c.Manager.MaxSize = 3
		return c
	}
	tests := []struct {
		name         string
		section      section
		cfg          DatabaseConfig
		wantErr      string
		wantCategory string
		wantField    string
	}{
		{name: "root_absent_is_a_verdict_not_an_error", section: rootDatabaseSection(), cfg: DatabaseConfig{}},
		{name: "root_manager_block_allowed", section: rootDatabaseSection(), cfg: withManager()},
		{name: "named_absent_missing", section: namedDatabaseSection("r"), cfg: DatabaseConfig{}, wantErr: errDatabaseIncomplete, wantCategory: errCategoryMissing, wantField: "databases.r"},
		{
			name:         "tenant_absent_missing",
			section:      tenantDatabaseSection("t"),
			cfg:          DatabaseConfig{},
			wantErr:      errDatabaseIncomplete,
			wantCategory: errCategoryMissing,
			wantField:    "multitenant.tenants.t.database",
		},
		{name: "named_manager_rejected", section: namedDatabaseSection("r"), cfg: withManager(), wantErr: "only supported on the primary database", wantCategory: errCategoryInvalid, wantField: "databases.r.manager"},
		{
			name:         "tenant_manager_rejected",
			section:      tenantDatabaseSection("t"),
			cfg:          withManager(),
			wantErr:      "only supported on the primary database",
			wantCategory: errCategoryInvalid,
			wantField:    "multitenant.tenants.t.database.manager",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.cfg, tt.section)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			assertValidationError(t, err, tt.wantErr)
			if tt.wantField == "" {
				return
			}
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantCategory, cfgErr.Category)
			assert.Equal(t, tt.wantField, cfgErr.Field)
		})
	}
}

// TestNormalizeDatabaseSectionQualifiesFieldWithSectionPath pins the addressing rule
// across every placement: a consumer matching on ConfigError.Field must be told WHICH
// section failed, not the root spelling of a key that belongs to another section.
func TestNormalizeDatabaseSectionQualifiesFieldWithSectionPath(t *testing.T) {
	missingIdentity := DatabaseConfig{Type: PostgreSQL, Host: "h", Username: "u"}
	typeConflict := DatabaseConfig{Type: Oracle, ConnectionString: "postgres://x/y"}
	tlsMaterial := DatabaseConfig{
		Type: PostgreSQL, Host: "h", Port: 5432, Database: "d", Username: "u",
		TLS: TLSConfig{CertFile: "c.pem"},
	}
	// The one field the database path names that is not key-shaped.
	oracleOutlier := DatabaseConfig{Type: Oracle, Host: "h", Port: 1521, Username: "u"}

	tests := []struct {
		name      string
		section   section
		cfg       DatabaseConfig
		wantField string
	}{
		{name: "root_missing_identity", section: rootDatabaseSection(), cfg: missingIdentity, wantField: "database.port"},
		{name: "root_type_conflict", section: rootDatabaseSection(), cfg: typeConflict, wantField: "database.type"},
		{name: "root_tls_material", section: rootDatabaseSection(), cfg: tlsMaterial, wantField: "database.tls"},
		{name: "root_oracle_outlier", section: rootDatabaseSection(), cfg: oracleOutlier, wantField: "oracle connection identifier"},

		{name: "named_missing_identity", section: namedDatabaseSection("reporting"), cfg: missingIdentity, wantField: "databases.reporting.port"},
		{name: "named_type_conflict", section: namedDatabaseSection("reporting"), cfg: typeConflict, wantField: "databases.reporting.type"},
		{name: "named_tls_material", section: namedDatabaseSection("reporting"), cfg: tlsMaterial, wantField: "databases.reporting.tls"},
		{name: "named_oracle_outlier", section: namedDatabaseSection("reporting"), cfg: oracleOutlier, wantField: "databases.reporting.oracle connection identifier"},

		{name: "tenant_missing_identity", section: tenantDatabaseSection("acme"), cfg: missingIdentity, wantField: "multitenant.tenants.acme.database.port"},
		{name: "tenant_type_conflict", section: tenantDatabaseSection("acme"), cfg: typeConflict, wantField: "multitenant.tenants.acme.database.type"},
		{name: "tenant_tls_material", section: tenantDatabaseSection("acme"), cfg: tlsMaterial, wantField: "multitenant.tenants.acme.database.tls"},
		{name: "tenant_oracle_outlier", section: tenantDatabaseSection("acme"), cfg: oracleOutlier, wantField: "multitenant.tenants.acme.database.oracle connection identifier"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg

			err := normalizeDatabaseSection(&cfg, tt.section)

			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantField, cfgErr.Field)
			if tt.section.placement != placementRoot {
				assert.False(t, strings.HasPrefix(err.Error(), tt.section.path+": "),
					"the path is carried by Field; a wrapper prefix would print it twice")
				// The error proper names the path once. An Action may name it a second
				// time on purpose — a hint has to say WHICH key to set, and a hint stuck
				// on the root spelling is what C60.19 fixes — so the hint's occurrences
				// are discounted rather than counted as duplication.
				rendered := strings.Count(err.Error(), tt.section.path)
				inAction := strings.Count(cfgErr.Action, tt.section.path)
				assert.Equal(t, 1, rendered-inAction,
					"and outside its hint it appears exactly once in the rendered error")
			}
		})
	}
}

// TestQualifiedFieldMatchesDeliveredEmptySpelling cross-checks the two producers instead of
// trusting that two hand-typed tables agree: ADR-076's whole point is that a key has ONE
// spelling per section, and the delivered-empty check (ADR-051) is the other producer of it.
func TestQualifiedFieldMatchesDeliveredEmptySpelling(t *testing.T) {
	sections := []section{
		rootDatabaseSection(),
		namedDatabaseSection("reporting"),
		tenantDatabaseSection("acme"),
	}

	for _, section := range sections {
		t.Run(section.path, func(t *testing.T) {
			for _, key := range databaseIdentityKeys {
				// What validateNoDeliveredEmptyDatabase reports for this key and section.
				deliveredEmpty := section.path + "." + key

				// What a normalization error against the same key is re-addressed to.
				qualified := section.qualifyField(fieldDatabase + "." + key)

				assert.Equal(t, deliveredEmpty, qualified, "key %q must have one spelling", key)
			}
		})
	}
}

// TestRuntimeDoorSpellingMatchesStartupDoor is the C60.19 half of the check above: the two
// doors are reached by different callers and used to disagree, so comparing them against
// each other — rather than each against a literal — is what keeps them from drifting apart
// again. Every section is addressed identically whichever door raised the error.
func TestRuntimeDoorSpellingMatchesStartupDoor(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		section section
	}{
		{name: "root", key: "", section: rootDatabaseSection()},
		{name: "named", key: NamedDatabasePrefix + "reporting", section: namedDatabaseSection("reporting")},
		{name: "tenant", key: "acme", section: tenantDatabaseSection("acme")},
	}

	// TLS material on PostgreSQL without a mode is rejected by BOTH strictnesses, so one
	// config exercises both doors and the comparison is like-for-like.
	invalid := DatabaseConfig{
		Type: PostgreSQL, Host: "h", Port: 5432, Database: "d", Username: "u",
		TLS: TLSConfig{CertFile: "c.pem"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			startupCfg, runtimeCfg := invalid, invalid

			startupErr := normalizeDatabaseValues(&startupCfg, tt.section, dbStrictnessStartup)
			runtimeErr := ApplyDatabasePoolDefaultsForKey(&runtimeCfg, tt.key)

			var startupCfgErr, runtimeCfgErr *ConfigError
			require.ErrorAs(t, startupErr, &startupCfgErr)
			require.ErrorAs(t, runtimeErr, &runtimeCfgErr)
			assert.Equal(t, startupCfgErr.Field, runtimeCfgErr.Field,
				"the door a failure came through must not change how it is addressed")
		})
	}
}

// TestSectionForResourceKey pins the key vocabulary the runtime door translates. It is the
// manager's, unchanged — "" single-tenant, NamedDatabasePrefix for a named database, any
// other string a tenant id — and getting it wrong would address a real failure to a section
// that does not exist.
func TestSectionForResourceKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		want section
	}{
		{name: "empty_is_root", key: "", want: rootDatabaseSection()},
		{name: "named_prefix", key: NamedDatabasePrefix + "reporting", want: namedDatabaseSection("reporting")},
		{name: "bare_is_tenant", key: "acme", want: tenantDatabaseSection("acme")},
		// A tenant id that merely CONTAINS the prefix is not a named database.
		{name: "prefix_mid_string_is_tenant", key: "co-named:x", want: tenantDatabaseSection("co-named:x")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sectionForResourceKey(tt.key))
		})
	}
}

// TestApplyDatabasePoolDefaultsForKeyAddressesResourceKey drives the EXPORTED
// runtime door, the one DbManager and the migrate CLI call, so the key-to-section
// translation is pinned at the surface a consumer actually sees rather than only
// at the internal seam.
func TestApplyDatabasePoolDefaultsForKeyAddressesResourceKey(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		wantField string
	}{
		{name: "single_tenant", key: "", wantField: "database.tls"},
		{name: "named_database", key: NamedDatabasePrefix + "reporting", wantField: "databases.reporting.tls"},
		{name: "dynamic_tenant", key: "acme", wantField: "multitenant.tenants.acme.database.tls"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DatabaseConfig{
				Type: PostgreSQL, Host: "h", Port: 5432, Database: "d", Username: "u",
				TLS: TLSConfig{CertFile: "c.pem"},
			}

			err := ApplyDatabasePoolDefaultsForKey(&cfg, tt.key)

			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantField, cfgErr.Field)
		})
	}
}

// TestApplyDatabasePoolDefaultsForKeyNilConfigAddressesItsSection covers the door's own guard,
// which reports before any normalization runs and so has its own qualify call.
func TestApplyDatabasePoolDefaultsForKeyNilConfigAddressesItsSection(t *testing.T) {
	err := ApplyDatabasePoolDefaultsForKey(nil, "acme")

	var cfgErr *ConfigError
	require.ErrorAs(t, err, &cfgErr)
	assert.Equal(t, "multitenant.tenants.acme.database", cfgErr.Field)
}

func TestNormalizeDatabaseSectionRootAbsentLeavesConfigUntouched(t *testing.T) {
	cfg := DatabaseConfig{}
	require.NoError(t, normalizeDatabaseSection(&cfg, rootDatabaseSection()))
	assert.Equal(t, DatabaseConfig{}, cfg, "absence must not pick up pool defaults — the verdict is identical before and after")
}

func TestForEachDatabaseSectionWalksRootNamedThenGatedTenantsInSortedOrder(t *testing.T) {
	cfg := &Config{
		Databases:   map[string]DatabaseConfig{"zeta": {}, "alpha": {}},
		Multitenant: MultitenantConfig{Enabled: true, Tenants: map[string]TenantEntry{"t2": {}, "t1": {}}},
	}
	var seen []string
	require.NoError(t, forEachDatabaseSection(cfg, func(s section, _ *DatabaseConfig) error {
		seen = append(seen, s.path)
		return nil
	}))
	assert.Equal(t, []string{
		"database", "databases.alpha", "databases.zeta",
		"multitenant.tenants.t1.database", "multitenant.tenants.t2.database",
	}, seen)
}

func TestForEachDatabaseSectionSkipsTenantsWhenMultitenantDisabled(t *testing.T) {
	cfg := &Config{Multitenant: MultitenantConfig{Tenants: map[string]TenantEntry{"t1": {}}}}
	var seen []string
	require.NoError(t, forEachDatabaseSection(cfg, func(s section, _ *DatabaseConfig) error {
		seen = append(seen, s.path)
		return nil
	}))
	assert.Equal(t, []string{"database"}, seen)
}

func TestForEachDatabaseSectionWritesMapEntriesBack(t *testing.T) {
	cfg := &Config{
		Databases:   map[string]DatabaseConfig{"r": {}},
		Multitenant: MultitenantConfig{Enabled: true, Tenants: map[string]TenantEntry{"t": {}}},
	}
	require.NoError(t, forEachDatabaseSection(cfg, func(_ section, db *DatabaseConfig) error {
		db.Host = "written"
		return nil
	}))
	assert.Equal(t, "written", cfg.Database.Host)
	assert.Equal(t, "written", cfg.Databases["r"].Host)
	assert.Equal(t, "written", cfg.Multitenant.Tenants["t"].Database.Host)
}

func TestForEachDatabaseSectionStopsAtFirstError(t *testing.T) {
	cfg := &Config{Databases: map[string]DatabaseConfig{"a": {}, "b": {}}}
	calls := 0
	err := forEachDatabaseSection(cfg, func(s section, _ *DatabaseConfig) error {
		calls++
		if s.path == "databases.a" {
			return errors.New("stop")
		}
		return nil
	})
	require.EqualError(t, err, "stop")
	assert.Equal(t, 2, calls, "root then databases.a; databases.b never visited")
}

func TestUntypedDatabaseSectionsReportsEveryUntypedDSNInWalkOrder(t *testing.T) {
	cfg := &Config{}
	cfg.Database.ConnectionString = "sqlserver://h:1433/db"
	cfg.Databases = map[string]DatabaseConfig{
		"reporting": {ConnectionString: "sqlserver://h1:1433/db1"},
		"typed":     {ConnectionString: "sqlserver://h1:1433/db1", Type: PostgreSQL},
		"analytics": {ConnectionString: "sqlserver://h3:1433/db3"},
		"nodsn":     {Host: "h"},
	}
	cfg.Multitenant.Enabled = true
	cfg.Multitenant.Tenants = map[string]TenantEntry{
		"acme": {Database: DatabaseConfig{ConnectionString: "sqlserver://h2:1433/db2"}},
	}
	assert.Equal(t, []string{
		"database", "databases.analytics", "databases.reporting", "multitenant.tenants.acme.database",
	}, UntypedDatabaseSections(cfg))
}

func TestUntypedDatabaseSectionsIgnoresTenantsWhenMultitenantDisabled(t *testing.T) {
	cfg := &Config{Multitenant: MultitenantConfig{Tenants: map[string]TenantEntry{
		"acme": {Database: DatabaseConfig{ConnectionString: "sqlserver://h2:1433/db2"}},
	}}}
	assert.Empty(t, UntypedDatabaseSections(cfg))
}

func TestUntypedDatabaseSectionsIsNilWhenEveryDSNIsTyped(t *testing.T) {
	cfg := &Config{}
	cfg.Database = DatabaseConfig{ConnectionString: "postgres://u:p@h/d", Type: PostgreSQL}
	assert.Nil(t, UntypedDatabaseSections(cfg))
}

// A keyword-form DSN used to stay untyped forever and be reported here; inference now types
// it during normalization, the only writer of Type this function reads.
func TestUntypedDatabaseSectionsIsNilForNormalizedKeywordFormDSN(t *testing.T) {
	hermeticPGEnv(t)

	cfg := &Config{}
	cfg.Database = DatabaseConfig{ConnectionString: "host=db.example.com user=u dbname=d"}

	require.NoError(t, normalizeDatabaseSection(&cfg.Database, rootDatabaseSection()))

	assert.Equal(t, PostgreSQL, cfg.Database.Type)
	assert.Nil(t, UntypedDatabaseSections(cfg))
}

// A DSN that is neither URI-prefixed nor keyword-tokenizable must still come back untyped and
// be REPORTED here, so app.Builder refuses it rather than booting green into a dead database.
// app/app_builder_test.go pins the refusal itself.
func TestUntypedDatabaseSectionsReportsForeignNonURIDSN(t *testing.T) {
	hermeticPGEnv(t)

	for name, cs := range map[string]string{
		"oracle_easy_connect": oracleEasyConnectDSN,
		"oracle_tns":          oracleTNSDescriptorDSN,
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &Config{}
			cfg.Database = DatabaseConfig{ConnectionString: cs}

			require.NoError(t, normalizeDatabaseSection(&cfg.Database, rootDatabaseSection()))

			assert.Empty(t, cfg.Database.Type)
			assert.Equal(t, []string{"database"}, UntypedDatabaseSections(cfg))
		})
	}
}

// An explicit type: oracle beside either non-URI Oracle DSN must survive startup: inference
// claiming the string for PostgreSQL would turn it into a database.type conflict.
func TestNormalizeKeepsExplicitOracleTypeBesideNonURIOracleDSN(t *testing.T) {
	hermeticPGEnv(t)

	for name, cs := range map[string]string{
		"oracle_easy_connect": oracleEasyConnectDSN,
		"oracle_tns":          oracleTNSDescriptorDSN,
	} {
		t.Run(name, func(t *testing.T) {
			cfg := DatabaseConfig{Type: Oracle, ConnectionString: cs}

			require.NoError(t, normalizeDatabaseSection(&cfg, rootDatabaseSection()))
			assert.Equal(t, Oracle, cfg.Type)
		})
	}
}

// TestQualifiedActionNamesAReachableEnvVar drives the hint through a real Load, because the
// property under test is a round trip through Load's OWN transform: a hint is only useful if
// the variable it names comes back to the key that failed. Before C60.19 every section was
// told to set DATABASE_PORT, and following that on a multitenant config writes a partial
// root block, which ADR-047 then rejects — the hint manufactured a second failure.
func TestQualifiedActionNamesAReachableEnvVar(t *testing.T) {
	const header = "app:\n  name: a\n  version: v1\nserver:\n  port: 8080\n"

	tests := []struct {
		name        string
		yaml        string
		wantField   string
		wantEnvVar  string // "" = the hint must name no variable at all
		wantYAMLKey string
	}{
		{
			name:        "named_section",
			yaml:        header + "databases:\n  reporting:\n    type: postgresql\n    host: h\n    username: u\n",
			wantField:   "databases.reporting.port",
			wantEnvVar:  "DATABASES_REPORTING_PORT",
			wantYAMLKey: "databases.reporting.port",
		},
		{
			name: "tenant_section",
			yaml: header + "multitenant:\n  enabled: true\n  resolver:\n    type: header\n  tenants:\n    acme:\n" +
				"      database:\n        type: postgresql\n        host: h\n        username: u\n",
			wantField:   "multitenant.tenants.acme.database.port",
			wantEnvVar:  "MULTITENANT_TENANTS_ACME_DATABASE_PORT",
			wantYAMLKey: "multitenant.tenants.acme.database.port",
		},
		{
			// The round-trip guard. DATABASES_REPORT_DB_PORT reaches
			// databases.report.db.port, a DIFFERENT key, so naming it would send an
			// operator to configure a section that does not exist. No hint beats a
			// wrong one; the YAML path still works and is still qualified.
			name:        "underscore_in_section_name_suppresses_the_env_half",
			yaml:        header + "databases:\n  report_db:\n    type: postgresql\n    host: h\n    username: u\n",
			wantField:   "databases.report_db.port",
			wantEnvVar:  "",
			wantYAMLKey: "databases.report_db.port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadDeliveredEmptyFixture(t, tt.yaml, nil)

			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantField, cfgErr.Field)
			assert.Contains(t, cfgErr.Action, tt.wantYAMLKey, "the YAML half is always reachable")
			if tt.wantEnvVar == "" {
				assert.NotContains(t, cfgErr.Action, "env var",
					"a variable that lands on another key must not be suggested at all")
				return
			}
			assert.Contains(t, cfgErr.Action, tt.wantEnvVar)
			// Anchored on the leading "set ": the qualified variables END with
			// DATABASE_PORT, so a bare substring check passes for the wrong reason.
			assert.NotContains(t, cfgErr.Action, "set DATABASE_PORT env var",
				"the root spelling must not survive into a non-root section's hint")
		})
	}
}

// TestQualifiedActionEnvVarActuallyReachesTheKey closes the loop the test above only
// asserts about: it SETS the suggested variable and shows the failure goes away, which is
// the operator's actual experience and the only proof the hint is correct.
func TestQualifiedActionEnvVarActuallyReachesTheKey(t *testing.T) {
	yaml := "app:\n  name: a\n  version: v1\nserver:\n  port: 8080\n" +
		"databases:\n  reporting:\n    type: postgresql\n    host: h\n    username: u\n"

	_, err := loadDeliveredEmptyFixture(t, yaml, nil)
	var cfgErr *ConfigError
	require.ErrorAs(t, err, &cfgErr)
	require.Contains(t, cfgErr.Action, "DATABASES_REPORTING_PORT")

	cfg, err := loadDeliveredEmptyFixture(t, yaml, map[string]string{
		"DATABASES_REPORTING_PORT":     "5432",
		"DATABASES_REPORTING_DATABASE": "d",
	})

	require.NoError(t, err, "following the hint must resolve the failure, not move it")
	assert.Equal(t, 5432, cfg.Databases["reporting"].Port)
}

func TestValidateDatabaseSuccess(t *testing.T) {
	tests := []struct {
		name string
		cfg  DatabaseConfig
	}{
		{
			name: "postgresql_config",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
		},
		{
			name: "oracle_config",
			cfg: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 50,
					},
				},
			},
		},
		{
			name: "minimum_values",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "db",
				Port:     1,
				Database: "d",
				Username: "u",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 1,
					},
				},
			},
		},
		{
			name: "zero_max_conns_gets_default",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 0, // Should get set to default (25)
					},
				},
			},
		},
		{
			name: "maximum_port",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     65535,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 100,
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.cfg, rootDatabaseSection())
			assert.NoError(t, err)
		})
	}
}

func TestValidateDatabaseFailures(t *testing.T) {
	tests := []struct {
		name          string
		cfg           DatabaseConfig
		expectedError string
	}{
		{
			name: "invalid_type",
			cfg: DatabaseConfig{
				Type:     "mysql",
				Host:     "localhost",
				Port:     3306,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: databaseType,
		},
		{
			name: "empty_host",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: "database.host",
		},
		{
			name: "zero_port",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     0,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: databasePort,
		},
		{
			name: "negative_port",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     -1,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: databasePort,
		},
		{
			name: "port_too_high",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     65536,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: databasePort,
		},
		{
			name: "empty_database",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: "database.database",
		},
		{
			name: "empty_username",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectedError: "database.username",
		},
		{
			name: "negative_max_conns",
			cfg: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: -1,
					},
				},
			},
			expectedError: errMaxConnectionsNonNegative,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.cfg, rootDatabaseSection())
			require.ErrorContains(t, err, tt.expectedError)
		})
	}
}

func TestIsDatabaseConfigured(t *testing.T) {
	tests := []struct {
		name     string
		config   DatabaseConfig
		expected bool
	}{
		{
			name:     "empty_config_not_configured",
			config:   DatabaseConfig{},
			expected: false,
		},
		{
			name: "host_only_is_configured",
			config: DatabaseConfig{
				Host: "localhost",
			},
			expected: true,
		},
		{
			name: "type_only_is_configured",
			config: DatabaseConfig{
				Type: "postgresql",
			},
			expected: true,
		},
		{
			name: "both_host_and_type_configured",
			config: DatabaseConfig{
				Host: "localhost",
				Type: "postgresql",
			},
			expected: true,
		},
		{
			name: "connection_string_is_configured",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
			},
			expected: true,
		},
		// A sole identity field is intent, not absence. Each of these was "not
		// configured" before ADR-047, which let a half-delivered secret load silently
		// and then fail at first query instead of at startup.
		{
			name:     "port_only_is_configured",
			config:   DatabaseConfig{Port: 5432},
			expected: true,
		},
		{
			name:     "database_only_is_configured",
			config:   DatabaseConfig{Database: "appdb"},
			expected: true,
		},
		{
			name:     "username_only_is_configured",
			config:   DatabaseConfig{Username: "app"},
			expected: true,
		},
		{
			name:     "password_only_is_configured",
			config:   DatabaseConfig{Password: "s3cret"},
			expected: true,
		},
		// Oracle identifies its target by service name or SID rather than a database
		// name, so a split config delivering only those is still intent.
		{
			name:     "oracle_service_name_only_is_configured",
			config:   DatabaseConfig{Oracle: OracleConfig{Service: ServiceConfig{Name: "ORCLPDB1"}}},
			expected: true,
		},
		{
			name:     "oracle_sid_only_is_configured",
			config:   DatabaseConfig{Oracle: OracleConfig{Service: ServiceConfig{SID: "ORCL"}}},
			expected: true,
		},
		// Pool/query/timezone defaults must NOT read as intent: applyDatabasePoolDefaults
		// fills them on every config, so counting them would make every service look
		// database-configured.
		{
			name:     "defaulted_fields_alone_are_not_configured",
			config:   DatabaseConfig{Timezone: "UTC", Pool: PoolConfig{Max: PoolMaxConfig{Connections: 25}}},
			expected: false,
		},
		{
			name: "connection_string_with_empty_host_type",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Host:             "",
				Type:             "",
			},
			expected: true,
		},
		{
			name: "whitespace_host_not_configured",
			config: DatabaseConfig{
				Host: "   ",
			},
			expected: true, // Whitespace is still considered configured
		},
		{
			name: "whitespace_type_not_configured",
			config: DatabaseConfig{
				Type: "   ",
			},
			expected: true, // Whitespace is still considered configured
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsDatabaseConfigured(&tt.config)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestValidateDatabaseConditionalBehavior(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		expectError   bool
		errorContains string
	}{
		{
			name:        "empty_config_passes_validation",
			config:      DatabaseConfig{},
			expectError: false,
		},
		{
			name: "host_only_fails_validation",
			config: DatabaseConfig{
				Host: "localhost",
				// Missing required fields
			},
			expectError:   true,
			errorContains: databaseType,
		},
		{
			name: "type_only_fails_validation",
			config: DatabaseConfig{
				Type: "postgresql",
				// Missing required fields
			},
			expectError:   true,
			errorContains: "database.host",
		},
		{
			name: "partial_config_missing_database_name",
			config: DatabaseConfig{
				Type: "postgresql",
				Host: "localhost",
				Port: 5432,
				// Missing Database, Username, MaxConns
			},
			expectError:   true,
			errorContains: "database.database",
		},
		{
			name: "partial_config_missing_username",
			config: DatabaseConfig{
				Type:     "postgresql",
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				// Missing Username, MaxConns
			},
			expectError:   true,
			errorContains: "database.username",
		},
		{
			name: "partial_config_zero_max_conns_gets_default",
			config: DatabaseConfig{
				Type:     "postgresql",
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 0, // Should get set to default (25)
					},
				},
			},
			expectError: false, // Now passes with default
		},
		{
			name: "valid_postgresql_config_passes",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError: false,
		},
		{
			name: "valid_oracle_config_passes",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 50,
					},
				},
			},
			expectError: false,
		},
		{
			name: "connection_string_minimal_config_passes",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError: false,
		},
		{
			name: "connection_string_invalid_port_uses_optional_validation",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Port:             70000,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError:   true,
			errorContains: databasePort,
		},
		{
			name: "connection_string_with_invalid_type",
			config: DatabaseConfig{
				// Unrecognized scheme on purpose: a postgres:// DSN would be
				// intercepted by ADR-050's conflict branch, leaving the
				// validateDatabaseType call on this path with no failing test.
				ConnectionString: testUnknownSchemeConnString,
				Type:             "invalid",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError:   true,
			errorContains: "'invalid' is not supported",
		},
		{
			name: "connection_string_missing_max_conns_applies_default",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 0,
					},
				},
			},
			expectError: false, // Should apply default of 25
		},
		{
			name: "invalid_database_type",
			config: DatabaseConfig{
				Type:     "mysql",
				Host:     "localhost",
				Port:     3306,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError:   true,
			errorContains: databaseType,
		},
		{
			name: "invalid_port_range",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     70000, // Invalid port
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
			},
			expectError:   true,
			errorContains: databasePort,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			if tt.expectError {
				require.Error(t, err)
				if tt.errorContains != "" {
					assert.Contains(t, err.Error(), tt.errorContains)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateDatabaseDisabledConfig(t *testing.T) {
	cfg := &Config{
		App: AppConfig{
			Name:    testAppName,
			Version: testAppVersion,
			Env:     EnvDevelopment,
			Rate:    RateConfig{Limit: 100},
		},
		Server: ServerConfig{
			Port: 8080,
			Timeout: TimeoutConfig{
				Read:       15 * time.Second,
				Write:      30 * time.Second,
				Middleware: 5 * time.Second,
				Shutdown:   10 * time.Second,
			},
		},
		Database: DatabaseConfig{
			// Empty database config - should skip validation
		},
		Log: LogConfig{
			Level: "info",
		},
	}

	err := Validate(cfg)
	assert.NoError(t, err, "Validation should pass with empty database config")
}

func TestValidateDatabaseWithConnectionStringEdgeCases(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		expectError   bool
		errorContains string
	}{
		{
			name: "connection_string_with_negative_max_query_length",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Log: QueryLogConfig{
						MaxLength: -1,
					},
				},
			},
			expectError:   true,
			errorContains: "database.query.log.maxlength must be non-negative",
		},
		{
			name: "connection_string_with_zero_max_query_length_applies_default",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Log: QueryLogConfig{
						MaxLength: 0,
					},
				},
			},
			expectError: false,
		},
		{
			name: "connection_string_with_negative_slow_query_threshold",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Slow: SlowQueryConfig{
						Threshold: -1 * time.Millisecond,
					},
				},
			},
			expectError:   true,
			errorContains: "database.query.slow.threshold must be non-negative",
		},
		{
			name: "connection_string_with_zero_slow_query_threshold_applies_default",
			config: DatabaseConfig{
				ConnectionString: testConnectionString,
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Slow: SlowQueryConfig{
						Threshold: 0,
					},
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			if tt.expectError {
				require.ErrorContains(t, err, tt.errorContains)
			} else {
				assert.NoError(t, err)
				// Verify defaults were applied
				if tt.config.Query.Log.MaxLength == 0 {
					assert.Equal(t, defaultMaxQueryLength, tt.config.Query.Log.MaxLength)
				}
				if tt.config.Query.Slow.Threshold == 0 {
					assert.Equal(t, defaultSlowQueryThreshold, tt.config.Query.Slow.Threshold)
				}
			}
		})
	}
}

// dbTypeInferenceCase is one DSN-classification fixture. Both inference sites
// — config.Validate and the ApplyDatabasePoolDefaults seam — share the slice so
// they cannot drift apart on which DSNs classify; their single deliberate
// divergence (an explicit Type contradicting the connectionstring: an error in Validate,
// left alone on the seam) is pinned by each site's own test instead.
type dbTypeInferenceCase struct {
	name         string
	config       DatabaseConfig
	expectedType string
}

// databaseTypeInferenceCases returns a fresh slice per call. Both callers already
// copy twice before mutating (range copies the element, then cfg := tt.config), so
// this is belt-and-braces against a future caller that takes a pointer straight
// into the slice and leaks one site's mutations into the other's fixtures.
func databaseTypeInferenceCases() []dbTypeInferenceCase {
	return []dbTypeInferenceCase{
		{
			name:         "postgres_scheme_infers_type",
			config:       DatabaseConfig{ConnectionString: testBarePostgresConnString},
			expectedType: PostgreSQL,
		},
		{
			name:         "postgresql_scheme_infers_type",
			config:       DatabaseConfig{ConnectionString: testConnectionString},
			expectedType: PostgreSQL,
		},
		{
			name:         "oracle_scheme_infers_type",
			config:       DatabaseConfig{ConnectionString: testOracleConnectionString},
			expectedType: Oracle,
		},
		{
			name:         "scheme_case_insensitive",
			config:       DatabaseConfig{ConnectionString: "POSTGRES://user:pass@localhost:5432/db"},
			expectedType: PostgreSQL,
		},
		{
			name:         "leading_space_infers_type",
			config:       DatabaseConfig{ConnectionString: " " + testBarePostgresConnString},
			expectedType: PostgreSQL,
		},
		{
			name:         "trailing_newline_infers_type",
			config:       DatabaseConfig{ConnectionString: testOracleConnectionString + "\n"},
			expectedType: Oracle,
		},
		{
			name:         "surrounding_tab_and_crlf_infers_type",
			config:       DatabaseConfig{ConnectionString: "\t" + testConnectionString + "\r\n"},
			expectedType: PostgreSQL,
		},
		{
			name:         "unknown_scheme_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: testUnknownSchemeConnString},
			expectedType: "",
		},
		{
			name:         "keyword_form_infers_postgres",
			config:       DatabaseConfig{ConnectionString: "host=db.example.com user=u dbname=d"},
			expectedType: PostgreSQL,
		},
		{
			name:         "keyword_form_single_pair_infers_postgres",
			config:       DatabaseConfig{ConnectionString: "host=db.example.com"},
			expectedType: PostgreSQL,
		},
		{
			// pgx passes an unknown but well-shaped key through as a runtime parameter
			// (pgconn.ParseConfig("foo=1 host=h user=u") yields RuntimeParams{foo:1}), so the
			// key-shape test is about tokenization, not libpq's vocabulary.
			name:         "keyword_form_unknown_key_infers_postgres",
			config:       DatabaseConfig{ConnectionString: "foo=1 host=h user=u"},
			expectedType: PostgreSQL,
		},
		{
			// The URI prefixes are tested first, so an Oracle URI carrying a query pair
			// (which the keyword tokenizer would happily read as one key=value) stays Oracle.
			name:         "oracle_scheme_with_query_pair_stays_oracle",
			config:       DatabaseConfig{ConnectionString: "oracle://u:p@localhost:1521/XEPDB1?timezone=UTC"},
			expectedType: Oracle,
		},
		{
			// A single-line Oracle TNS descriptor (database/oracle/connection.go passes it to
			// godror verbatim) tokenizes as one pair whose key is "(DESCRIPTION".
			name:         "oracle_tns_descriptor_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: oracleTNSDescriptorDSN},
			expectedType: "",
		},
		{
			// godror easy-connect carries no '=', so the keyword tokenizer rejects it.
			name:         "oracle_easy_connect_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: oracleEasyConnectDSN},
			expectedType: "",
		},
		{
			name:         "jdbc_sqlserver_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: "jdbc:sqlserver://localhost:1433;databaseName=db;encrypt=true"},
			expectedType: "",
		},
		{
			name:         "sqlserver_uri_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: "sqlserver://user:pass@localhost:1433/db?encrypt=true"},
			expectedType: "",
		},
		{
			name:         "mysql_uri_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: "mysql://h/db?parseTime=true"},
			expectedType: "",
		},
		{
			name:         "whitespace_only_connection_string_keeps_empty_type",
			config:       DatabaseConfig{ConnectionString: " \t\n"},
			expectedType: "",
		},
		{
			name:         "no_connection_string_keeps_empty_type",
			config:       DatabaseConfig{},
			expectedType: "",
		},
		{
			name: "explicit_matching_type_untouched",
			config: DatabaseConfig{
				Type:             PostgreSQL,
				ConnectionString: testBarePostgresConnString,
			},
			expectedType: PostgreSQL,
		},
	}
}

func TestValidateInfersDatabaseTypeFromConnectionString(t *testing.T) {
	for _, tt := range databaseTypeInferenceCases() {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.config
			dsn := cfg.ConnectionString

			require.NoError(t, normalizeDatabaseSection(&cfg, rootDatabaseSection()))

			assert.Equal(t, tt.expectedType, cfg.Type)
			assert.Equal(t, dsn, cfg.ConnectionString, "classification tolerates whitespace; the stored DSN stays byte-exact")
		})
	}

	// The deliberate divergence from the ApplyDatabasePoolDefaults seam: Validate
	// rejects an explicit Type contradicting the connectionstring (ADR-050 item 1).
	t.Run("explicit_type_conflicting_with_scheme_fails", func(t *testing.T) {
		cfg := DatabaseConfig{Type: Oracle, ConnectionString: testBarePostgresConnString}

		err := normalizeDatabaseSection(&cfg, rootDatabaseSection())

		assertValidationError(t, err, "conflicts with the connectionstring")
	})

	// Keyword-form inference widens the same conflict check.
	t.Run("explicit_oracle_type_conflicting_with_keyword_form_fails", func(t *testing.T) {
		cfg := DatabaseConfig{Type: Oracle, ConnectionString: "host=db.example.com user=u"}

		err := normalizeDatabaseSection(&cfg, rootDatabaseSection())

		assertValidationError(t, err, "conflicts with the connectionstring (which implies postgresql)")
	})
}

func TestValidateNamedDatabaseInfersTypeFromConnectionString(t *testing.T) {
	databases := map[string]DatabaseConfig{
		"reporting": {ConnectionString: testConnectionString},
	}

	err := normalizeNamedDatabases(databases)

	require.NoError(t, err)
	assert.Equal(t, PostgreSQL, databases["reporting"].Type)
}

func assertValidationSuccess(t *testing.T, err error, config *DatabaseConfig) {
	require.NoError(t, err)
	// Verify defaults were applied
	if config.Pool.Max.Connections == 0 {
		assert.Equal(t, int32(25), config.Pool.Max.Connections)
	}
	if config.Query.Log.MaxLength == 0 {
		assert.Equal(t, defaultMaxQueryLength, config.Query.Log.MaxLength)
	}
	if config.Query.Slow.Threshold == 0 {
		assert.Equal(t, defaultSlowQueryThreshold, config.Query.Slow.Threshold)
	}
}

func TestApplyDatabasePoolDefaultsEdgeCases(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		expectError   bool
		errorContains string
	}{
		{
			name: "negative_max_conns_error",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: -1,
					},
				},
			},
			expectError:   true,
			errorContains: errMaxConnectionsNonNegative,
		},
		{
			name: "zero_max_conns_applies_default",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 0,
					},
				},
			},
			expectError: false,
		},
		{
			name: "negative_max_query_length_error",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Log: QueryLogConfig{
						MaxLength: -1,
					},
				},
			},
			expectError:   true,
			errorContains: "database.query.log.maxlength must be non-negative",
		},
		{
			name: "zero_max_query_length_applies_default",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Log: QueryLogConfig{
						MaxLength: 0,
					},
				},
			},
			expectError: false,
		},
		{
			name: "negative_slow_query_threshold_error",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Slow: SlowQueryConfig{
						Threshold: -1 * time.Millisecond,
					},
				},
			},
			expectError:   true,
			errorContains: "database.query.slow.threshold must be non-negative",
		},
		{
			name: "zero_slow_query_threshold_applies_default",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{
						Connections: 25,
					},
				},
				Query: QueryConfig{
					Slow: SlowQueryConfig{
						Threshold: 0,
					},
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			if tt.expectError {
				assertValidationError(t, err, tt.errorContains)
			} else {
				assertValidationSuccess(t, err, &tt.config)
			}
		})
	}
}

func TestApplyDatabasePoolDefaultsKeepAlive(t *testing.T) {
	tests := []struct {
		name             string
		config           DatabaseConfig
		expectedEnabled  bool
		expectedInterval time.Duration
	}{
		{
			name: "absent_key_applies_defaults",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:       PoolMaxConfig{Connections: 25},
					KeepAlive: PoolKeepAliveConfig{}, // Enabled nil (absent), Interval 0
				},
			},
			expectedEnabled:  defaultKeepAliveEnabled,
			expectedInterval: defaultKeepAliveInterval,
		},
		{
			name: "explicit_disabled_with_zero_interval_honors_disable",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{Connections: 25},
					KeepAlive: PoolKeepAliveConfig{
						Enabled:  observability.BoolPtr(false), // Explicitly disabled
						Interval: 0,                            // Left at default (unset in YAML)
					},
				},
			},
			// M5 fix: an explicit enabled=false is honored regardless of Interval.
			// Interval is defaulted independently and never flips Enabled.
			expectedEnabled:  false,
			expectedInterval: defaultKeepAliveInterval,
		},
		{
			name: "explicit_interval_preserves_values",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{Connections: 25},
					KeepAlive: PoolKeepAliveConfig{
						Enabled:  observability.BoolPtr(true),
						Interval: 30 * time.Second,
					},
				},
			},
			expectedEnabled:  true,
			expectedInterval: 30 * time.Second,
		},
		{
			name: "explicit_disabled_with_interval_preserved",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{Connections: 25},
					KeepAlive: PoolKeepAliveConfig{
						Enabled:  observability.BoolPtr(false),
						Interval: 120 * time.Second,
					},
				},
			},
			expectedEnabled:  false,
			expectedInterval: 120 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			require.NoError(t, err)
			require.NotNil(t, tt.config.Pool.KeepAlive.Enabled,
				"KeepAlive.Enabled must be non-nil after defaulting")
			assert.Equal(t, tt.expectedEnabled, *tt.config.Pool.KeepAlive.Enabled,
				"KeepAlive.Enabled mismatch")
			assert.Equal(t, tt.expectedInterval, tt.config.Pool.KeepAlive.Interval,
				"KeepAlive.Interval mismatch")
		})
	}
}

// TestApplyDatabasePoolDefaultsKeepAliveExplicitDisableHonored reproduces M5:
// an operator who explicitly sets database.pool.keepalive.enabled=false while
// leaving interval at its zero default must have that opt-out honored. Interval
// is still defaulted to 60s (independently), but the zero interval must not flip
// Enabled back to true.
func TestApplyDatabasePoolDefaultsKeepAliveExplicitDisableHonored(t *testing.T) {
	cfg := DatabaseConfig{
		Type:     PostgreSQL,
		Host:     "localhost",
		Port:     5432,
		Database: "testdb",
		Username: "testuser",
		Pool: PoolConfig{
			Max: PoolMaxConfig{Connections: 25},
			KeepAlive: PoolKeepAliveConfig{
				Enabled:  observability.BoolPtr(false), // Operator explicitly disables keep-alive.
				Interval: 0,                            // Left at default (unset in YAML).
			},
		},
	}

	err := normalizeDatabaseSection(&cfg, rootDatabaseSection())
	require.NoError(t, err)

	require.NotNil(t, cfg.Pool.KeepAlive.Enabled, "explicit enabled should remain set")
	assert.False(t, *cfg.Pool.KeepAlive.Enabled,
		"explicit enabled=false must survive defaulting regardless of interval")
	assert.Equal(t, defaultKeepAliveInterval, cfg.Pool.KeepAlive.Interval,
		"zero interval should be defaulted independently of enabled")
}

func TestApplyDatabasePoolDefaultsKeepAliveNegativeIntervalRejected(t *testing.T) {
	cfg := DatabaseConfig{
		Type:     PostgreSQL,
		Host:     "localhost",
		Port:     5432,
		Database: "testdb",
		Username: "testuser",
		Pool: PoolConfig{
			Max: PoolMaxConfig{Connections: 25},
			KeepAlive: PoolKeepAliveConfig{
				Enabled:  observability.BoolPtr(true),
				Interval: -5 * time.Second, // invalid: cannot be negative
			},
		},
	}

	err := normalizeDatabaseSection(&cfg, rootDatabaseSection())
	require.Error(t, err, "a negative keep-alive interval must be rejected, matching the other pool duration fields")
	assert.Contains(t, err.Error(), "database.pool.keepalive.interval",
		"error should identify the offending key")
}

func TestApplyDatabasePoolDefaultsIdleAndLifetime(t *testing.T) {
	tests := []struct {
		name                    string
		config                  DatabaseConfig
		expectedIdleTime        time.Duration
		expectedLifetimeMax     time.Duration
		expectedIdleConnections int32
	}{
		{
			name: "zero_values_apply_all_defaults",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool:     PoolConfig{}, // All zero values
			},
			expectedIdleTime:        defaultPoolIdleTime,
			expectedLifetimeMax:     defaultPoolLifetimeMax,
			expectedIdleConnections: defaultPoolMaxConnections,
		},
		{
			name: "explicit_values_preserved",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:      PoolMaxConfig{Connections: 50},
					Idle:     PoolIdleConfig{Connections: 5, Time: 10 * time.Minute},
					Lifetime: LifetimeConfig{Max: 1 * time.Hour},
				},
			},
			expectedIdleTime:        10 * time.Minute,
			expectedLifetimeMax:     1 * time.Hour,
			expectedIdleConnections: 5,
		},
		{
			name: "partial_config_applies_missing_defaults",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:  PoolMaxConfig{Connections: 25},
					Idle: PoolIdleConfig{Time: 3 * time.Minute}, // Only idle time set
				},
			},
			expectedIdleTime:        3 * time.Minute,
			expectedLifetimeMax:     defaultPoolLifetimeMax,    // Default applied
			expectedIdleConnections: defaultPoolMaxConnections, // Default applied
		},
		{
			name: "only_idle_connections_set",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Idle: PoolIdleConfig{Connections: 10},
				},
			},
			expectedIdleTime:        defaultPoolIdleTime,    // Default applied
			expectedLifetimeMax:     defaultPoolLifetimeMax, // Default applied
			expectedIdleConnections: 10,                     // Explicit value preserved
		},
		{
			name: "only_lifetime_set",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Lifetime: LifetimeConfig{Max: 15 * time.Minute},
				},
			},
			expectedIdleTime:        defaultPoolIdleTime,       // Default applied
			expectedLifetimeMax:     15 * time.Minute,          // Explicit value preserved
			expectedIdleConnections: defaultPoolMaxConnections, // Default applied
		},
		{
			name: "idle_tracks_custom_max",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max: PoolMaxConfig{Connections: 10}, // Custom max, idle left unset
				},
			},
			expectedIdleTime:        defaultPoolIdleTime,
			expectedLifetimeMax:     defaultPoolLifetimeMax,
			expectedIdleConnections: 10, // Idle defaults to track the configured max, never the old fixed 2
		},
		{
			name: "explicit_idle_above_max_clamped",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:  PoolMaxConfig{Connections: 10},
					Idle: PoolIdleConfig{Connections: 50}, // Explicit idle above max
				},
			},
			expectedIdleTime:        defaultPoolIdleTime,
			expectedLifetimeMax:     defaultPoolLifetimeMax,
			expectedIdleConnections: 10, // Clamped to max — database/sql caps idle at max-open anyway
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			require.NoError(t, err)
			assert.Equal(t, tt.expectedIdleTime, tt.config.Pool.Idle.Time,
				"Pool.Idle.Time mismatch")
			assert.Equal(t, tt.expectedLifetimeMax, tt.config.Pool.Lifetime.Max,
				"Pool.Lifetime.Max mismatch")
			assert.Equal(t, tt.expectedIdleConnections, tt.config.Pool.Idle.Connections,
				"Pool.Idle.Connections mismatch")
		})
	}
}

func TestApplyDatabasePoolDefaultsNegativeValues(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		errorContains string
	}{
		{
			name: "negative_idle_time_rejected",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:  PoolMaxConfig{Connections: 25},
					Idle: PoolIdleConfig{Time: -1 * time.Minute},
				},
			},
			errorContains: "database.pool.idle.time",
		},
		{
			name: "negative_lifetime_rejected",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:      PoolMaxConfig{Connections: 25},
					Lifetime: LifetimeConfig{Max: -1 * time.Hour},
				},
			},
			errorContains: "database.pool.lifetime.max",
		},
		{
			name: "negative_idle_connections_rejected",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: PoolConfig{
					Max:  PoolMaxConfig{Connections: 25},
					Idle: PoolIdleConfig{Connections: -1},
				},
			},
			errorContains: "database.pool.idle.connections",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			assertValidationError(t, err, tt.errorContains)
		})
	}
}

func TestApplyDatabaseTimezoneDefault(t *testing.T) {
	tests := []struct {
		name             string
		input            string
		expectedTimezone string
	}{
		{name: "empty_defaults_to_utc", input: "", expectedTimezone: "UTC"},
		{name: "explicit_utc_preserved", input: "UTC", expectedTimezone: "UTC"},
		{name: "iana_name_preserved", input: "America/New_York", expectedTimezone: "America/New_York"},
		{name: "asia_iana_preserved", input: "Asia/Tokyo", expectedTimezone: "Asia/Tokyo"},
		{name: "europe_iana_preserved", input: "Europe/London", expectedTimezone: "Europe/London"},
		{name: "dash_sentinel_preserved", input: "-", expectedTimezone: "-"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Timezone: tt.input,
			}
			err := normalizeDatabaseSection(cfg, rootDatabaseSection())
			require.NoError(t, err)
			assert.Equal(t, tt.expectedTimezone, cfg.Timezone)
		})
	}
}

func TestApplyDatabaseTimezoneRejectsInvalid(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "unknown_iana_name", input: "Not/AZone"},
		{name: "garbage_string", input: "xyz"},
		{name: "numeric_offset_not_iana", input: "+05:30"},
		{name: "literal_local_rejected", input: "Local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Timezone: tt.input,
			}
			err := normalizeDatabaseSection(cfg, rootDatabaseSection())
			assertValidationError(t, err, "database.timezone")
		})
	}
}

func TestApplyDatabaseTimezoneAppliesViaConnectionString(t *testing.T) {
	// Connection-string path goes through normalizeWithConnectionString (via
	// normalizeDatabaseSection), which must also default Timezone to UTC and
	// validate it.
	cfg := &DatabaseConfig{
		ConnectionString: "host=localhost port=5432 dbname=testdb user=testuser",
	}
	err := normalizeDatabaseSection(cfg, rootDatabaseSection())
	require.NoError(t, err)
	assert.Equal(t, "UTC", cfg.Timezone)
}

func TestApplyDatabaseTimezoneInheritsToNamedDatabases(t *testing.T) {
	// Exercises real propagation through the top-level Validate(*Config) wiring,
	// not the standalone normalizeDatabaseSection call in isolation. Split into
	// two scenarios because the framework forbids a root Database alongside
	// static tenants. Either scenario regressing (e.g. normalizeNamedDatabases or
	// normalizeMultitenantTenants dropping their normalizeDatabaseSection call)
	// would fail this test.
	t.Run("root_explicit_named_defaults", func(t *testing.T) {
		cfg := createValidFullConfig()
		cfg.Database.Timezone = "America/New_York"
		cfg.Databases = map[string]DatabaseConfig{
			"legacy": {
				Type:     Oracle,
				Host:     "legacy.db",
				Port:     1521,
				Username: "legacy",
				Oracle:   OracleConfig{Service: ServiceConfig{Name: "LEGACY"}},
				// Timezone unset — Validate must default it to UTC.
			},
		}

		require.NoError(t, Validate(cfg))

		assert.Equal(t, "America/New_York", cfg.Database.Timezone, "root timezone explicitly set must be preserved")
		assert.Equal(t, "UTC", cfg.Databases["legacy"].Timezone, "named DB without explicit timezone must default to UTC via Validate wiring")
	})

	t.Run("tenant_database_defaults", func(t *testing.T) {
		// Multitenant mode forbids a root Database, so build from the helpers
		// without one and add static tenants.
		cfg := &Config{
			App:    createValidAppConfig(),
			Server: createValidServerConfig(),
			Log:    createValidLogConfig(),
			Multitenant: MultitenantConfig{
				Enabled: true,
				Resolver: ResolverConfig{
					Type:   "header",
					Header: "X-Tenant-ID",
				},
				Tenants: map[string]TenantEntry{
					"acme": {
						Database: DatabaseConfig{
							Type:     PostgreSQL,
							Host:     "acme.db",
							Port:     5432,
							Database: "acme",
							Username: "acme_user",
							// Timezone unset — Validate must default it to UTC.
						},
					},
				},
			},
			Source: SourceConfig{Type: SourceTypeStatic},
		}

		require.NoError(t, Validate(cfg))

		assert.Equal(t, "UTC", cfg.Multitenant.Tenants["acme"].Database.Timezone,
			"tenant DB without explicit timezone must default to UTC via Validate wiring")
	})
}

func TestValidateOracleFields(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		expectError   bool
		errorContains string
	}{
		{
			name: "valid_oracle_config_with_service_name",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
					},
				},
			},
			expectError: false,
		},
		{
			name: "valid_oracle_config_with_sid",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						SID: "XE",
					},
				},
			},
			expectError: false,
		},
		{
			name: "valid_oracle_config_with_database_name",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
			},
			expectError: false,
		},
		{
			name: "oracle_config_with_no_connection_identifier",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Username: "oracleuser",
				// No Service.Name, SID, or Database — and no connection string to supply one.
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier + " exactly one required",
		},
		{
			name: "oracle_config_with_service_name_and_sid",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
						SID:  "XE",
					},
				},
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier,
		},
		{
			name: "oracle_config_with_service_name_and_database_name",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
					},
				},
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier,
		},
		{
			name: "oracle_config_with_sid_and_database_name",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						SID: "XE",
					},
				},
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier,
		},
		{
			name: "oracle_config_with_all_three_connection_identifiers",
			config: DatabaseConfig{
				Type:     Oracle,
				Host:     testOracleHost,
				Port:     1521,
				Database: "XE",
				Username: "oracleuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
						SID:  "XE",
					},
				},
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier,
		},
		{
			name: "non_oracle_type_should_not_validate_oracle_fields",
			config: DatabaseConfig{
				Type:     PostgreSQL,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1", // This should be ignored for PostgreSQL
						SID:  "XE",     // This should be ignored for PostgreSQL
					},
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			if tt.expectError {
				assertValidationError(t, err, tt.errorContains)
			} else {
				assertValidationSuccess(t, err, &tt.config)
			}
		})
	}
}

func TestValidateOracleWithConnectionString(t *testing.T) {
	tests := []struct {
		name          string
		config        DatabaseConfig
		expectError   bool
		errorContains string
	}{
		{
			name: "valid_oracle_with_connection_string_and_valid_service_name",
			config: DatabaseConfig{
				Type:             Oracle,
				ConnectionString: testOracleConnectionString,
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
					},
				},
			},
			expectError: false,
		},
		{
			name: "oracle_with_connection_string_but_multiple_identifiers",
			config: DatabaseConfig{
				Type:             Oracle,
				ConnectionString: testOracleConnectionString,
				Oracle: OracleConfig{
					Service: ServiceConfig{
						Name: "XEPDB1",
						SID:  "XE",
					},
				},
			},
			expectError:   true,
			errorContains: oracleConnectionIdentifier,
		},
		{
			name: "oracle_with_connection_string_and_no_identifiers",
			config: DatabaseConfig{
				Type:             Oracle,
				ConnectionString: testOracleConnectionString,
				// The DSN carries the identifier; buildOracleDSN ignores these fields.
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeDatabaseSection(&tt.config, rootDatabaseSection())
			if tt.expectError {
				assertValidationError(t, err, tt.errorContains)
			} else {
				assertValidationSuccess(t, err, &tt.config)
			}
		})
	}
}

func TestValidateOracleConnectionStringNeedsNoIdentifier(t *testing.T) {
	cfg := DatabaseConfig{ConnectionString: testOracleConnectionString}

	require.NoError(t, normalizeDatabaseSection(&cfg, rootDatabaseSection()))

	assert.Equal(t, Oracle, cfg.Type, "the oracle:// scheme must infer the type")
	require.Empty(t, cfg.Oracle.Service.Name)
	require.Empty(t, cfg.Oracle.Service.SID)
	require.Empty(t, cfg.Database, "buildOracleDSN returns the connection string verbatim, so no identifier field is needed")
}

func TestValidateOracleWithoutConnectionStringStillNeedsIdentifier(t *testing.T) {
	cfg := DatabaseConfig{Type: Oracle, Host: testOracleHost, Port: 1521, Username: "oracleuser"}

	err := normalizeDatabaseSection(&cfg, rootDatabaseSection())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "exactly one required",
		"without a DSN nothing else names the target, so the identifier stays mandatory")
}

func TestValidateRejectsShortDatabasePassword(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Database.Password = "short" // 5 bytes
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database.password")
	assert.NotContains(t, err.Error(), "short", "the error must never echo the password")
}

func TestValidateAllowsEmptyDatabasePassword(t *testing.T) {
	// Empty means trust/IAM auth; it never reaches the redaction-suppression path.
	cfg := createValidFullConfig()
	cfg.Database.Password = ""
	require.NoError(t, Validate(cfg))
}

func TestValidateAllowsLongEnoughDatabasePassword(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Database.Password = "longenough-pw"
	require.NoError(t, Validate(cfg))
}

// The bound is <, not <=: a password of exactly MinDatabasePasswordLength is long
// enough for migration.redactPassword to substring-redact, so it is accepted.
func TestValidateAllowsPasswordOfExactlyMinimumLength(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Database.Password = strings.Repeat("p", MinDatabasePasswordLength)
	require.NoError(t, Validate(cfg))
}

// Both ends of the optional-port range are inclusive, and 0 means "unset" rather
// than "invalid" — the field is optional precisely because a DSN can carry the port.
func TestValidateOptionalDatabasePortBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		port    int
		wantErr bool
	}{
		{name: "unset_port_accepted", port: 0},
		{name: "lowest_port_accepted", port: 1},
		{name: "highest_port_accepted", port: 65535},
		{name: "negative_port_rejected", port: -1, wantErr: true},
		{name: "port_above_range_rejected", port: 65536, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateOptionalDatabasePort(tt.port)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), fieldDatabasePort)
		})
	}
}

// normalizeAndCheckNamedDatabases runs both halves of the named-database
// split in phase order: an incomplete section is normalize's rejection, a bad
// name or tenant-ID collision is check's.
func normalizeAndCheckNamedDatabases(databases map[string]DatabaseConfig, mt *MultitenantConfig) error {
	if err := normalizeNamedDatabases(databases); err != nil {
		return err
	}
	return checkNamedDatabases(databases, mt)
}

func TestValidateNamedDatabasesSuccess(t *testing.T) {
	tests := []struct {
		name      string
		databases map[string]DatabaseConfig
		mt        MultitenantConfig
	}{
		{
			name:      "nil_databases_map",
			databases: nil,
			mt:        MultitenantConfig{Enabled: false},
		},
		{
			name:      "empty_databases_map",
			databases: map[string]DatabaseConfig{},
			mt:        MultitenantConfig{Enabled: false},
		},
		{
			name: "single_postgresql_database",
			databases: map[string]DatabaseConfig{
				"legacy": {
					Type:     PostgreSQL,
					Host:     "legacy.db.local",
					Port:     5432,
					Database: "legacy_db",
					Username: "legacy_user",
				},
			},
			mt: MultitenantConfig{Enabled: false},
		},
		{
			name: "multiple_databases_mixed_vendors",
			databases: map[string]DatabaseConfig{
				"legacy": {
					Type:     Oracle,
					Host:     testOracleHost,
					Port:     1521,
					Username: "oracle_user",
					Oracle:   OracleConfig{Service: ServiceConfig{Name: "LEGACYDB"}},
				},
				"analytics": {
					Type:     PostgreSQL,
					Host:     "analytics.db.local",
					Port:     5432,
					Database: "analytics_db",
					Username: "analytics_user",
				},
			},
			mt: MultitenantConfig{Enabled: false},
		},
		{
			name: "named_databases_with_multitenant_no_conflict",
			databases: map[string]DatabaseConfig{
				"shared-analytics": {
					Type:     PostgreSQL,
					Host:     "shared.db.local",
					Port:     5432,
					Database: "shared_db",
					Username: "shared_user",
				},
			},
			mt: MultitenantConfig{
				Enabled: true,
				Tenants: map[string]TenantEntry{
					tenantA: { // Different from named database key
						Database: DatabaseConfig{
							Type:     PostgreSQL,
							Host:     testTenantDBHost,
							Port:     5432,
							Database: "tenant_a",
							Username: "tenant_user",
						},
					},
				},
			},
		},
		{
			name: "database_with_connection_string",
			databases: map[string]DatabaseConfig{
				"external": {
					ConnectionString: testConnectionString,
				},
			},
			mt: MultitenantConfig{Enabled: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkNamedDatabases(tt.databases, &tt.mt)
			assert.NoError(t, err)
		})
	}
}

func TestValidateNamedDatabasesFailures(t *testing.T) {
	tests := []struct {
		name        string
		databases   map[string]DatabaseConfig
		mt          MultitenantConfig
		errContains string
	}{
		{
			name: "empty_database_name",
			databases: map[string]DatabaseConfig{
				"": {
					Type:     PostgreSQL,
					Host:     dbLocalField,
					Port:     5432,
					Database: "db",
					Username: "user",
				},
			},
			mt:          MultitenantConfig{Enabled: false},
			errContains: "cannot be empty",
		},
		{
			name: "reserved_prefix_in_name",
			databases: map[string]DatabaseConfig{
				"named:legacy": {
					Type:     PostgreSQL,
					Host:     dbLocalField,
					Port:     5432,
					Database: "db",
					Username: "user",
				},
			},
			mt:          MultitenantConfig{Enabled: false},
			errContains: "reserved prefix",
		},
		{
			name: "conflict_with_tenant_id",
			databases: map[string]DatabaseConfig{
				tenantA: { // Same as tenant ID
					Type:     PostgreSQL,
					Host:     dbLocalField,
					Port:     5432,
					Database: "db",
					Username: "user",
				},
			},
			mt: MultitenantConfig{
				Enabled: true,
				Tenants: map[string]TenantEntry{
					tenantA: {
						Database: DatabaseConfig{
							Type:     PostgreSQL,
							Host:     testTenantDBHost,
							Port:     5432,
							Database: "tenant_a",
							Username: "tenant_user",
						},
					},
				},
			},
			errContains: "conflicts with tenant ID",
		},
		{
			name: "incomplete_database_config",
			databases: map[string]DatabaseConfig{
				"incomplete": {
					// Missing required fields
				},
			},
			mt:          MultitenantConfig{Enabled: false},
			errContains: "incomplete",
		},
		{
			name: "invalid_database_type",
			databases: map[string]DatabaseConfig{
				"invalid": {
					Type:     "mysql", // Not supported
					Host:     dbLocalField,
					Port:     3306,
					Database: "db",
					Username: "user",
				},
			},
			mt:          MultitenantConfig{Enabled: false},
			errContains: "not supported",
		},
		{
			name: "invalid_port",
			databases: map[string]DatabaseConfig{
				"badport": {
					Type:     PostgreSQL,
					Host:     dbLocalField,
					Port:     -1,
					Database: "db",
					Username: "user",
				},
			},
			mt:          MultitenantConfig{Enabled: false},
			errContains: "port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeAndCheckNamedDatabases(tt.databases, &tt.mt)
			require.ErrorContains(t, err, tt.errContains)
		})
	}
}

// TestValidateNamedDatabasesRejectsDottedName proves a database name
// containing '.' is rejected: it collides with koanf's path delimiter, so
// constructed section paths like databases.<name> would become ambiguous.
func TestValidateNamedDatabasesRejectsDottedName(t *testing.T) {
	databases := map[string]DatabaseConfig{
		"legacy.reporting": {
			Type:     PostgreSQL,
			Host:     dbLocalField,
			Port:     5432,
			Database: "db",
			Username: "user",
		},
	}
	mt := MultitenantConfig{Enabled: false}

	err := checkNamedDatabases(databases, &mt)
	assertValidationError(t, err, "cannot contain '.'")
}

func TestValidateNamedDatabasesNoConflictWhenMultitenantDisabled(t *testing.T) {
	// When multitenant is disabled, no conflict check is needed
	databases := map[string]DatabaseConfig{
		tenantA: { // Would conflict if multitenant were enabled
			Type:     PostgreSQL,
			Host:     dbLocalField,
			Port:     5432,
			Database: "db",
			Username: "user",
		},
	}
	mt := MultitenantConfig{
		Enabled: false,
		Tenants: map[string]TenantEntry{
			tenantA: {
				Database: DatabaseConfig{},
			},
		},
	}

	err := checkNamedDatabases(databases, &mt)
	assert.NoError(t, err, "no conflict when multitenant is disabled")
}

func TestIsUnixSocketHost(t *testing.T) {
	tests := []struct {
		name string
		host string
		want bool
	}{
		{name: "posix_absolute_path", host: "/var/run/postgresql", want: true},
		{name: "windows_drive_letter", host: `C:\pg`, want: true},
		{name: "windows_drive_letter_minimal", host: `Z:\`, want: true},
		{name: "windows_drive_first_letter", host: `A:\`, want: true},
		{name: "lowercase_drive_letter", host: `c:\pg`, want: false},
		{name: "drive_below_uppercase_range", host: `@:\pg`, want: false},
		{name: "drive_without_backslash", host: "C:", want: false},
		{name: "drive_with_forward_slash", host: "C:/pg", want: false},
		{name: "drive_without_colon", host: `C;\pg`, want: false},
		{name: "relative_path", host: "./relative", want: false},
		{name: "dns_name", host: "host.example.com", want: false},
		{name: "localhost", host: "localhost", want: false},
		{name: "empty", host: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isUnixSocketHost(tt.host))
		})
	}
}

func TestValidatePostgreSQLFieldsRejectsPartialClientCert(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*DatabaseConfig)
	}{
		{"cert_without_key", func(c *DatabaseConfig) { c.TLS.CertFile = "/etc/ssl/client.crt" }},
		{"key_without_cert", func(c *DatabaseConfig) { c.TLS.KeyFile = "/etc/ssl/client.key" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
			// A mandatory mode isolates the pairing rule from the material/mode rule.
			cfg.TLS.Mode = sslModeRequire
			tc.mutate(cfg)
			err := validatePostgreSQLFields(cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "sslcert and sslkey",
				"a lone client cert/key is silently dropped under sslmode=disable, so reject the unpaired config up front")
		})
	}
}

func TestValidatePostgreSQLFieldsAllowsMaterialUnderMandatoryMode(t *testing.T) {
	// Host is set on both so the empty-host refusal cannot mask the TLS rules under test.
	both := &DatabaseConfig{Type: PostgreSQL, Host: "h"}
	both.TLS.Mode = sslModeRequire
	both.TLS.CertFile = testTLSCertFile
	both.TLS.KeyFile = testTLSKeyFile
	require.NoError(t, validatePostgreSQLFields(both))

	caOnly := &DatabaseConfig{Type: PostgreSQL, Host: "h"}
	// CA alone is valid under a mandatory mode (server auth, no client cert).
	caOnly.TLS.Mode = sslModeVerifyCA
	caOnly.TLS.CAFile = testTLSCAFile
	require.NoError(t, validatePostgreSQLFields(caOnly))
}

func TestValidatePostgreSQLFieldsRejectsUnknownTLSMode(t *testing.T) {
	cases := []struct {
		name string
		mode string
	}{
		{"typo", "requird"},
		{"wrong_case", "Require"},
		{"underscore", "verify_full"},
		{"whitespace_only", " "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
			cfg.TLS.Mode = tc.mode
			// Through the vendor seam so the trim runs first (" " must not be treated as a mode).
			err := validateVendorSpecificFields(cfg)
			if tc.mode == " " {
				require.NoError(t, err, "a whitespace-only mode trims to unset, not to an invalid value")
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "database.tls.mode")
			assert.Contains(t, err.Error(), tc.mode)
		})
	}
}

func TestValidatePostgreSQLFieldsTrimsTLSMode(t *testing.T) {
	cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
	cfg.TLS.Mode = " require "
	cfg.TLS.CertFile = " " + testTLSCertFile + " "
	cfg.TLS.KeyFile = " " + testTLSKeyFile + " "

	require.NoError(t, validateVendorSpecificFields(cfg))
	// The trim must persist: buildPostgresDSN reads these fields verbatim later.
	assert.Equal(t, sslModeRequire, cfg.TLS.Mode)
	assert.Equal(t, testTLSCertFile, cfg.TLS.CertFile)
	assert.Equal(t, testTLSKeyFile, cfg.TLS.KeyFile)
}

func TestValidatePostgreSQLFieldsTrimsTLSCAFile(t *testing.T) {
	cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
	cfg.TLS.Mode = sslModeVerifyFull
	cfg.TLS.CAFile = " " + testTLSCAFile + " "

	require.NoError(t, validateVendorSpecificFields(cfg))
	assert.Equal(t, testTLSCAFile, cfg.TLS.CAFile)
}

func TestValidatePostgreSQLFieldsRejectsMaterialWithoutMandatoryMode(t *testing.T) {
	materials := []struct {
		name   string
		mutate func(*DatabaseConfig)
	}{
		{"cert_and_key", func(c *DatabaseConfig) {
			c.TLS.CertFile = testTLSCertFile
			c.TLS.KeyFile = testTLSKeyFile
		}},
		{"ca_only", func(c *DatabaseConfig) { c.TLS.CAFile = testTLSCAFile }},
	}
	for _, mode := range []string{"", sslModeDisable, sslModeAllow, sslModePrefer} {
		for _, m := range materials {
			name := "unset"
			if mode != "" {
				name = mode
			}
			t.Run(name+"_"+m.name, func(t *testing.T) {
				cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
				cfg.TLS.Mode = mode
				m.mutate(cfg)
				err := validatePostgreSQLFields(cfg)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "require, verify-ca, or verify-full",
					"pgx discards TLS material under non-mandatory modes, so the config must not boot")
			})
		}
	}
}

func TestValidatePostgreSQLFieldsAllowsModeAloneAnyValid(t *testing.T) {
	for _, mode := range []string{"", sslModeDisable, sslModeAllow, sslModePrefer, sslModeRequire, sslModeVerifyCA, sslModeVerifyFull} {
		name := "unset"
		if mode != "" {
			name = mode
		}
		t.Run(name, func(t *testing.T) {
			cfg := &DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
			cfg.TLS.Mode = mode
			require.NoError(t, validatePostgreSQLFields(cfg),
				"a valid mode without TLS material discards nothing, so it stays allowed")
		})
	}
}

func TestValidatePostgreSQLFieldsRejectsTLSBlockWithConnectionString(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*DatabaseConfig)
	}{
		{"mode_only", func(c *DatabaseConfig) { c.TLS.Mode = sslModeRequire }},
		{"ca_only", func(c *DatabaseConfig) { c.TLS.CAFile = testTLSCAFile }},
		{"cert_and_key", func(c *DatabaseConfig) {
			c.TLS.Mode = sslModeVerifyFull
			c.TLS.CertFile = testTLSCertFile
			c.TLS.KeyFile = testTLSKeyFile
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &DatabaseConfig{Type: PostgreSQL, ConnectionString: testConnectionString}
			tc.mutate(cfg)
			err := validatePostgreSQLFields(cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "connectionstring",
				"the tls block never reaches a connection-string DSN, so accepting it advertises inert TLS")
		})
	}
}

func TestValidatePostgreSQLFieldsAllowsConnectionStringWithoutTLSBlock(t *testing.T) {
	cfg := &DatabaseConfig{Type: PostgreSQL, ConnectionString: testConnectionString}
	require.NoError(t, validatePostgreSQLFields(cfg))
}

func TestValidateOracleFieldsRejectsTLSMaterial(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*DatabaseConfig)
	}{
		{"ca", func(c *DatabaseConfig) { c.TLS.CAFile = testTLSCAFile }},
		{"cert", func(c *DatabaseConfig) { c.TLS.CertFile = testTLSCertFile }},
		{"key", func(c *DatabaseConfig) { c.TLS.KeyFile = testTLSKeyFile }},
		{"mode", func(c *DatabaseConfig) { c.TLS.Mode = sslModeRequire }},
	}
	bases := []struct {
		name string
		cfg  DatabaseConfig
	}{
		{"identifier", DatabaseConfig{Type: "oracle", Database: "PDB1"}},
		// A connection string waives the identifier requirement but never the TLS one.
		{"connection_string", DatabaseConfig{Type: "oracle", ConnectionString: testOracleConnectionString}},
	}
	for _, base := range bases {
		for _, tc := range cases {
			t.Run(base.name+"_"+tc.name, func(t *testing.T) {
				cfg := base.cfg
				tc.mutate(&cfg)
				err := validateOracleFields(&cfg)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "not supported for Oracle",
					"Oracle TLS material must be rejected, not silently dropped (which leaves the connection unauthenticated)")
			})
		}
	}
}

func TestValidateOracleFieldsAllowsAbsentTLSBlock(t *testing.T) {
	require.NoError(t, validateOracleFields(&DatabaseConfig{Type: Oracle, Database: "PDB1"}))
}

func TestValidateRejectsManagerBlockOnNamedDatabase(t *testing.T) {
	cfg := &Config{
		App: AppConfig{
			Name:    testAppName,
			Version: testAppVersion,
			Env:     EnvDevelopment,
			Rate:    RateConfig{Limit: 100},
		},
		Server: ServerConfig{
			Port: 8080,
			Timeout: TimeoutConfig{
				Read:       15 * time.Second,
				Write:      30 * time.Second,
				Middleware: 5 * time.Second,
				Shutdown:   10 * time.Second,
			},
		},
		Log: LogConfig{Level: "info"},
		Database: DatabaseConfig{
			Type: PostgreSQL, Host: "localhost", Port: 5432, Database: "app",
			Username: "user", Password: "longenough-pw",
		},
		Databases: map[string]DatabaseConfig{
			"legacy": {
				Type: PostgreSQL, Host: "localhost", Port: 5432, Database: "legacy",
				Username: "user", Password: "longenough-pw",
				Manager: DatabaseManagerConfig{MaxSize: 5},
			},
		},
	}

	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "databases.legacy.manager")
}

func TestApplyDatabasePoolDefaultsNilConfig(t *testing.T) {
	var err error
	require.NotPanics(t, func() {
		err = ApplyDatabasePoolDefaults(nil)
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "configuration is nil")
}

// TestValidateNoDeliveredEmptyDatabaseViaLoad drives validateNoDeliveredEmptyDatabase
// through the real Load() path (env + YAML), since the presence recorded at the
// merge seam cannot be produced by a hand-built Config literal (see
// TestPresenceAbsentForConfigLiteral for that guarantee, and
// TestValidateNoDeliveredEmptyDatabasePassesForLiteral for the door staying inert).
func TestValidateNoDeliveredEmptyDatabaseViaLoad(t *testing.T) {
	tests := []struct {
		name           string
		env            map[string]string
		yaml           string
		wantErr        bool
		wantContains   []string
		wantNotContain []string
		// wantOrdered pins the sorted-path contract: each entry must appear
		// strictly before the next in the rendered error.
		wantOrdered []string
	}{
		{
			name:         "env_delivered_empty_host_fails",
			env:          map[string]string{"DATABASE_HOST": ""},
			wantErr:      true,
			wantContains: []string{"delivered empty", "database.host"},
		},
		{
			name:         "yaml_bare_host_key_fails",
			yaml:         "database:\n  host:\n",
			wantErr:      true,
			wantContains: []string{"database.host"},
		},
		{
			name: "empty_database_block_is_absence",
			yaml: "database: {}\n",
		},
		{
			name: "absent_section_is_absence",
		},
		{
			name: "real_value_bypasses",
			env: map[string]string{
				"DATABASE_TYPE":      PostgreSQL,
				"DATABASE_HOST":      "db.internal",
				"DATABASE_PORT":      "5432",
				testDatabaseDatabase: "testdb",
				testDatabaseUsername: "testuser",
			},
		},
		{
			name:         "named_database_empty_host_fails",
			yaml:         "databases:\n  reporting:\n    host:\n",
			wantErr:      true,
			wantContains: []string{"databases.reporting.host"},
		},
		{
			name: "tenant_database_empty_username_fails",
			yaml: "multitenant:\n  enabled: true\n  resolver:\n    type: header\n  tenants:\n" +
				"    acme:\n      database:\n        username:\n",
			wantErr:        true,
			wantContains:   []string{"multitenant.tenants.acme.database.username"},
			wantNotContain: []string{"configuration required"},
		},
		{
			name:         "multiple_offenders_listed",
			yaml:         "databases:\n  alpha:\n    host:\n  beta:\n    host:\n",
			wantErr:      true,
			wantContains: []string{"databases.alpha.host", "databases.beta.host"},
			wantOrdered:  []string{"databases.alpha.host", "databases.beta.host"},
		},
		{
			// Every empty key in one section is named, not just the first: an
			// operator who cleared only the first would hit the same abort again.
			// The keys are chosen so databaseIdentityKeys order (type before host)
			// contradicts sorted order — wantOrdered therefore pins slices.Sort,
			// not the traversal order it happens to share elsewhere.
			name:         "all_empty_keys_in_one_section_listed",
			yaml:         "database:\n  type:\n  host:\n  username:\n",
			wantErr:      true,
			wantContains: []string{"database.type", "database.host", "database.username"},
			wantOrdered:  []string{"database.host", "database.type", "database.username"},
		},
		{
			// Koanf populates Multitenant.Tenants from YAML regardless of the enabled
			// flag, but TenantStore, ManagerConfigBuilder and normalizeMultitenant all
			// ignore the block in single-tenant mode — so a leftover tenants section is
			// inert, and aborting startup over it would be a false abort on a config
			// that runs today.
			name: "disabled_multitenancy_leftover_tenant_ignored",
			yaml: "multitenant:\n  enabled: false\n  tenants:\n" +
				"    acme:\n      database:\n        username:\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadDeliveredEmptyFixture(t, tc.yaml, tc.env)
			if tc.wantErr {
				require.Error(t, err)
				assert.Nil(t, cfg)
				assertDeliveredEmptyError(t, err.Error(), tc.wantContains, tc.wantNotContain, tc.wantOrdered)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, cfg)
		})
	}
}

// TestValidateNoDeliveredEmptyDatabasePassesForLiteral pins the literal path at the level
// that now decides it: a hand-built Config has no source, so every identity key reads
// absent (ADR-104 — pinned by TestPresenceAbsentForConfigLiteral) and the validator is
// inert regardless of how empty its Database section is. The function is called directly so
// the pin does not depend on which other step of Validate rejects the zero Config first.
func TestValidateNoDeliveredEmptyDatabasePassesForLiteral(t *testing.T) {
	assert.NoError(t, validateNoDeliveredEmptyDatabase(&Config{}))
}

// capitalizedIdentityYAML renders one identity key at indent with every segment
// capitalized, the spelling mapstructure decodes by case-insensitive fallback. An empty
// value renders a bare null.
func capitalizedIdentityYAML(key string, indent int, value string) string {
	var b strings.Builder
	for i, segment := range strings.Split(key, ".") {
		b.WriteString(strings.Repeat(" ", indent+2*i) + strings.ToUpper(segment[:1]) + segment[1:] + ":")
		if value != "" && i == strings.Count(key, ".") {
			b.WriteString(" " + value)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestValidateNoDeliveredEmptyDatabaseUnderAnySpelling pins ADR-051 under ADR-156's lookup:
// an identity key delivered empty or null in a mixed-case spelling decodes into the section,
// so it is refused with ADR-051's message and the canonical key in every section kind — a
// named section included, which used to fall through to the generic "incomplete" refusal.
func TestValidateNoDeliveredEmptyDatabaseUnderAnySpelling(t *testing.T) {
	sections := []struct {
		name   string
		sec    section
		yaml   string
		indent int
	}{
		{name: "root", sec: rootDatabaseSection(), yaml: "database:\n", indent: 2},
		{name: "named", sec: namedDatabaseSection("reporting"), yaml: "databases:\n  reporting:\n", indent: 4},
		{
			name:   "tenant",
			sec:    tenantDatabaseSection("acme"),
			yaml:   "multitenant:\n  enabled: true\n  resolver:\n    type: header\n  tenants:\n    acme:\n      database:\n",
			indent: 8,
		},
	}
	values := []struct{ name, yaml string }{{name: "empty", yaml: `""`}, {name: "null"}}

	for _, sec := range sections {
		for _, key := range databaseIdentityKeys {
			for _, value := range values {
				if key == identityKeyPort && value.yaml != "" {
					// An empty string at a numeric key is refused at decode, before ADR-051, in
					// any spelling.
					continue
				}
				t.Run(sec.name+"_"+strings.ReplaceAll(key, ".", "_")+"_"+value.name, func(t *testing.T) {
					_, err := loadDeliveredEmptyFixture(t, sec.yaml+capitalizedIdentityYAML(key, sec.indent, value.yaml), nil)

					require.Error(t, err)
					assertDeliveredEmptyError(t, err.Error(),
						[]string{"delivered empty", sec.sec.path + "." + key}, []string{errDatabaseIncomplete}, nil)
				})
			}
		}
	}
}

// TestLoadRefusesDatabaseIdentityTwins pins that two spellings of one identity key are
// ADR-157 twins, refused at decode whatever either holds and in a named section too, so the
// ADR-051 check never sees them. The layer and value shapes every key shares are pinned by
// TestLoadRefusesCaseTwinsAcrossLayersEveryRun.
func TestLoadRefusesDatabaseIdentityTwins(t *testing.T) {
	const named = "databases:\n  reporting:\n    type: postgresql\n    host: db.internal\n    port: 5432\n" +
		"    database: reports\n    username: app\n    password: s3cretpw\n"

	tests := []struct {
		name string
		yaml string
		key  string
	}{
		{name: "root_null_twin_beside_value", yaml: presenceIdentityDatabaseYAML + "  Password:\n", key: "database.password"},
		{
			name: "root_lowercase_empty_beside_twin_value",
			yaml: "database:\n  type: postgresql\n  Host: db.internal\n  host: \"\"\n" +
				"  port: 5432\n  database: appdb\n  username: app\n  password: s3cretpw\n",
			key: "database.host",
		},
		{name: "named_empty_twin_beside_value", yaml: presenceIdentityDatabaseYAML + named + "    Host: \"\"\n", key: "databases.reporting.host"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadDeliveredEmptyFixture(t, tt.yaml, nil)

			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.key, cfgErr.Field)
			assert.Contains(t, cfgErr.Message, twinMessagePrefix)
			assert.NotContains(t, err.Error(), "delivered empty")
		})
	}
}

// TestValidateNoDeliveredEmptyDatabaseLeavesAConfiguredSectionWithOneEmptyKey pins that one
// empty identity key in an otherwise configured section is not a delivered-empty refusal.
func TestValidateNoDeliveredEmptyDatabaseLeavesAConfiguredSectionWithOneEmptyKey(t *testing.T) {
	_, err := loadDeliveredEmptyFixture(t, presenceIdentityDatabaseYAML+"  oracle:\n    service:\n      name: \"\"\n", nil)

	require.NoError(t, err)
}

// TestLoadDefaultsCarryNoDatabaseIdentityKeys pins the ADR-047 invariant that outlived
// preloadDeniedPrefixes (ADR-104): the loaded defaults register nothing under any of the
// three prefixes the retired deny-list covered — database., databases, and
// multitenant.tenants. Presence can no longer be faked by a default, but
// IsDatabaseConfigured reads the DECODED section, so a default written under any of these
// would turn a database-free deployment into an attempted connection, and a defaulted
// databases/tenants entry would conjure a section for forEachDatabaseSection to walk.
func TestLoadDefaultsCarryNoDatabaseIdentityKeys(t *testing.T) {
	cfg, err := loadConfigFixture(t, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.False(t, IsDatabaseConfigured(&cfg.Database), "a bare Load must read as database absence")
	for _, k := range databaseIdentityKeys {
		assert.False(t, cfg.Exists("database."+k), "database.%s must not be a registered default", k)
	}

	assert.False(t, cfg.Exists(fieldDatabases), "databases must not be a registered default")
	assert.False(t, cfg.Exists("multitenant.tenants"), "multitenant.tenants must not be a registered default")
	assert.Empty(t, cfg.Databases, "a bare Load must decode no named databases")
	assert.Empty(t, cfg.Multitenant.Tenants, "a bare Load must decode no static tenants")
}

// TestDatabaseIdentityKeysMatchPredicate pins the one direction it can enforce
// automatically: every entry in databaseIdentityKeys corresponds to a DatabaseConfig
// field that IsDatabaseConfigured recognizes. The reverse direction — a field added to
// IsDatabaseConfigured but never to the list — is not detectable by iterating the list;
// the length assertion below is the tripwire for that direction.
func TestDatabaseIdentityKeysMatchPredicate(t *testing.T) {
	// grew IsDatabaseConfigured? grow this list first, then this number.
	require.Len(t, databaseIdentityKeys, 9)

	for _, key := range databaseIdentityKeys {
		t.Run(key, func(t *testing.T) {
			cfg := DatabaseConfig{}
			switch key {
			case "connectionstring":
				cfg.ConnectionString = testConnectionString
			case "type":
				cfg.Type = PostgreSQL
			case "host":
				cfg.Host = "db.internal"
			case "port":
				cfg.Port = 5432
			case "database":
				cfg.Database = "appdb"
			case "username":
				cfg.Username = "app"
			case "password":
				cfg.Password = "s3cretpw"
			case "oracle.service.name":
				cfg.Oracle.Service.Name = "ORCLPDB1"
			case "oracle.service.sid":
				cfg.Oracle.Service.SID = "ORCL"
			default:
				t.Fatalf("databaseIdentityKeys entry %q has no mapping in this test — add one, and check IsDatabaseConfigured too", key)
			}
			assert.True(t, IsDatabaseConfigured(&cfg))
		})
	}
}

// TestApplyDatabasePoolDefaultsInfersTypeFromScheme runs the shared inference
// fixtures against the seam. Unrecognized and absent DSNs leave Type empty and
// return no error: this seam is on the per-tenant connection path, so
// database.NewConnection's "unsupported database type" stays the failure surface
// for dynamic sources (ADR-050 keeps classification in the config/app layers).
func TestApplyDatabasePoolDefaultsInfersTypeFromScheme(t *testing.T) {
	for _, tt := range databaseTypeInferenceCases() {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.config
			dsn := cfg.ConnectionString

			require.NoError(t, ApplyDatabasePoolDefaults(&cfg))

			assert.Equal(t, tt.expectedType, cfg.Type)
			assert.Equal(t, dsn, cfg.ConnectionString, "classification tolerates whitespace; the stored DSN stays byte-exact")
		})
	}
}

// TestApplyDatabasePoolDefaultsRunsVendorValidation pins the fail-open this seam
// closes: before it ran validateVendorSpecificFields, a dynamic tenant whose Type
// resolved to oracle dialed with its TLS material silently dropped — the exact
// state validateOracleFields exists to prevent — and a PostgreSQL config with a
// lone sslcert connected with the certificate silently ignored under
// sslmode=disable.
func TestApplyDatabasePoolDefaultsRunsVendorValidation(t *testing.T) {
	const certPath = "/etc/certs/client.crt"

	t.Run("inferred_oracle_with_tls_material_rejected", func(t *testing.T) {
		cfg := DatabaseConfig{ConnectionString: testOracleConnectionString}
		cfg.TLS.CertFile = certPath
		cfg.TLS.KeyFile = "/etc/certs/client.key"
		original := cfg

		err := ApplyDatabasePoolDefaults(&cfg)

		assertValidationError(t, err, "not supported for Oracle")
		assert.Equal(t, original, cfg, "a rejected config must go back to its caller completely untouched")
	})

	// ADR-062: any database.tls field alongside a connectionstring is rejected
	// outright (R4), before the pairing rule can fire.
	t.Run("inferred_postgres_with_tls_block_rejected", func(t *testing.T) {
		cfg := DatabaseConfig{ConnectionString: testBarePostgresConnString}
		cfg.TLS.CertFile = certPath
		original := cfg

		err := ApplyDatabasePoolDefaults(&cfg)

		assertValidationError(t, err, "database.tls is ignored when connectionstring is set")
		assert.Equal(t, original, cfg, "a rejected config must go back to its caller completely untouched")
	})

	// The guard reaches typed dynamic configs too, not only the DSN-only shape
	// that motivated the seam: this pair connected before the guard landed.
	t.Run("explicit_oracle_type_with_ca_file_rejected", func(t *testing.T) {
		cfg := DatabaseConfig{Type: Oracle, Host: testOracleHost, Database: "XEPDB1"}
		cfg.TLS.CAFile = "/etc/certs/ca.pem"
		original := cfg

		err := ApplyDatabasePoolDefaults(&cfg)

		assertValidationError(t, err, "not supported for Oracle")
		assert.Equal(t, original, cfg, "a rejected config must go back to its caller completely untouched")
	})

	// ADR-062 forbids database.tls next to a connectionstring, so the accepted
	// shape is a typed config with a TLS-mandatory mode; inference-accepted paths
	// are pinned by the classification table and the rollback case below.
	t.Run("paired_postgres_certificate_under_require_accepted", func(t *testing.T) {
		cfg := DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d"}
		cfg.TLS.Mode = sslModeRequire
		cfg.TLS.CertFile = certPath
		cfg.TLS.KeyFile = "/etc/certs/client.key"

		require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
		assert.Equal(t, int32(25), cfg.Pool.Max.Connections, "defaults still applied after vendor validation")
	})

	// Every case above is rejected by validateVendorSpecificFields, which returns
	// before any defaulting runs — so none of them proves the rollback holds when
	// the LATER step fails. This one does: vendor validation passes, Type is
	// inferred, defaulting then rejects the negative idle time, and the caller must
	// still get its config back whole (no inferred Type, no half-applied defaults).
	t.Run("rollback_after_pool_defaulting_error", func(t *testing.T) {
		cfg := DatabaseConfig{ConnectionString: testBarePostgresConnString}
		cfg.Pool.Idle.Time = -1
		original := cfg

		err := ApplyDatabasePoolDefaults(&cfg)

		assertValidationError(t, err, "database.pool.idle.time must be non-negative")
		assert.Equal(t, original, cfg, "a config rejected after inference must not keep the inferred Type or partial defaults")
		assert.Empty(t, cfg.Type, "Type is committed only after every step succeeds")
	})
}

// TestApplyDatabasePoolDefaultsRefusesEmptyPostgresHost pins the one exception to
// the connect seam's "identity is the dial's job" posture (ADR-050 amendment):
// pgx v5.11.0 replaces an empty host with libpq's default, the server's
// unix-socket directory, and skips TLS for unix sockets — so a provider that
// forgot the host would connect to whatever listens locally with the configured
// database.tls material silently discarded. v5.10.0 dialed tcp :5432 instead.
func TestApplyDatabasePoolDefaultsRefusesEmptyPostgresHost(t *testing.T) {
	hermeticPGEnv(t)

	tests := []struct {
		name      string
		cfg       DatabaseConfig
		wantField string
	}{
		{
			name:      "postgres_empty_host_rejected",
			cfg:       DatabaseConfig{Type: PostgreSQL, Host: "", Database: "d", Username: "u"},
			wantField: "database.host",
		},
		{
			// Externally-sourced identity carries whitespace until proven otherwise: a
			// whitespace-only host is canonicalized to empty at the trim seam, so it is
			// refused here as a config error rather than reaching pgx and failing at DNS.
			name:      "postgres_whitespace_host_refused",
			cfg:       DatabaseConfig{Type: PostgreSQL, Host: "  ", Database: "d", Username: "u"},
			wantField: "database.host",
		},
		{
			// The refusal is not TLS-gated: a fully specified verify-full block does
			// not make an implicit host acceptable, because the unix socket is where
			// that very material gets dropped.
			name: "postgres_empty_host_with_tls_rejected",
			cfg: DatabaseConfig{
				Type: PostgreSQL, Host: "", Database: "d", Username: "u",
				TLS: TLSConfig{Mode: sslModeVerifyFull, CAFile: "/etc/certs/ca.pem"},
			},
			wantField: "database.host",
		},
		{
			// pgx splits the host on ',' and swaps each empty entry for the socket directory.
			name: "multi_host_with_trailing_empty_entry_refused",
			cfg: DatabaseConfig{
				Type: PostgreSQL, Host: "db.internal,", Database: "d", Username: "u",
				TLS: TLSConfig{Mode: sslModeVerifyFull, CAFile: "/etc/certs/ca.pem"},
			},
			wantField: "database.host",
		},
		{
			name:      "multi_host_with_leading_empty_entry_refused",
			cfg:       DatabaseConfig{Type: PostgreSQL, Host: ",db.internal", Database: "d", Username: "u"},
			wantField: "database.host",
		},
		{
			name:      "multi_host_with_trailing_empty_entry_without_tls_refused",
			cfg:       DatabaseConfig{Type: PostgreSQL, Host: "db.internal,", Database: "d", Username: "u"},
			wantField: "database.host",
		},
		{
			name:      "multi_host_with_middle_empty_entry_refused",
			cfg:       DatabaseConfig{Type: PostgreSQL, Host: "db1.internal,,db2.internal", Database: "d", Username: "u"},
			wantField: "database.host",
		},
		{
			name: "multi_host_all_named_accepted",
			cfg:  DatabaseConfig{Type: PostgreSQL, Host: "db1.internal,db2.internal", Database: "d", Username: "u"},
		},
		{
			// testBarePostgresConnString names a host; this pins only that the
			// connectionstring short-circuit runs BEFORE the host guard.
			name: "postgres_connectionstring_short_circuits_before_host_guard",
			cfg:  DatabaseConfig{ConnectionString: testBarePostgresConnString},
		},
		{
			// [C65.2] closes the gap the previous row pinned: the connectionstring door
			// now scans the DSN's own host the same way the typed door judges Host, so a
			// DSN naming none resolves to pgx's implicit unix socket and is refused here
			// instead of reaching pgx.
			name:      "postgres_connectionstring_omitting_host_refused",
			cfg:       DatabaseConfig{ConnectionString: "postgres:///db"},
			wantField: fieldDatabaseConnectionString,
		},
		{
			name: "postgres_host_set_accepted",
			cfg:  DatabaseConfig{Type: PostgreSQL, Host: "h", Database: "d", Username: "u"},
		},
		{
			// Oracle builds oracle://u:p@:1521/svc and fails loudly at dial, so this
			// seam has nothing to fail closed on.
			name: "oracle_empty_host_passes_through",
			cfg:  DatabaseConfig{Type: Oracle, Host: "", Database: "XEPDB1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg

			err := ApplyDatabasePoolDefaults(&cfg)

			if tt.wantField == "" {
				require.NoError(t, err)
				assert.Equal(t, defaultPoolMaxConnections, cfg.Pool.Max.Connections,
					"an accepted config still gets its pool defaults")
				return
			}

			original := tt.cfg
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantField, cfgErr.Field)
			assert.Equal(t, errCategoryMissing, cfgErr.Category)
			assert.Equal(t, original, cfg, "a rejected config must go back to its caller completely untouched")
		})
	}

	// The runtime door addresses the new refusal the way it addresses every other
	// one, so a consumer routing on ConfigError.Field cannot tell a dynamically
	// resolved tenant apart from a statically declared one.
	t.Run("forkey_tenant_field_is_section_qualified", func(t *testing.T) {
		cfg := DatabaseConfig{Type: PostgreSQL, Host: "", Database: "d", Username: "u"}

		err := ApplyDatabasePoolDefaultsForKey(&cfg, "acme")

		var cfgErr *ConfigError
		require.ErrorAs(t, err, &cfgErr)
		assert.Equal(t, "multitenant.tenants.acme.database.host", cfgErr.Field)
		assert.Equal(t, errCategoryMissing, cfgErr.Category)
	})
}

// TestApplyDatabasePoolDefaultsRefusesTLSOnUnixSocketHost pins the ADR-062 host-transport amendment.
func TestApplyDatabasePoolDefaultsRefusesTLSOnUnixSocketHost(t *testing.T) {
	const socketHost = "/var/run/postgresql"
	type socketHostCase struct {
		name        string
		host        string
		tls         TLSConfig
		wantField   string
		wantMessage string
	}
	socketRefusal := func(name, host string, tls TLSConfig) socketHostCase {
		return socketHostCase{name: name, host: host, tls: tls, wantField: fieldDatabaseTLS, wantMessage: "unix socket"}
	}
	tests := []socketHostCase{
		socketRefusal("unix_socket_host_verify_full_with_ca_refused", socketHost, TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}),
		socketRefusal("unix_socket_host_require_without_material_refused", socketHost, TLSConfig{Mode: sslModeRequire}),
		socketRefusal("unix_socket_host_unset_mode_with_ca_refused", socketHost, TLSConfig{CAFile: testTLSCAFile}),
		socketRefusal("unix_socket_host_disable_with_cert_refused", socketHost, TLSConfig{Mode: sslModeDisable, CertFile: testTLSCertFile}),
		socketRefusal("unix_socket_host_disable_with_key_refused", socketHost, TLSConfig{Mode: sslModeDisable, KeyFile: testTLSKeyFile}),
		socketRefusal("windows_socket_host_verify_full_refused", `C:\pg`, TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}),
		socketRefusal("multi_host_with_socket_entry_and_tls_refused", "db.internal,"+socketHost, TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}),
		socketRefusal("multi_host_with_middle_socket_entry_and_tls_refused", "db1.internal,"+socketHost+",db2.internal", TLSConfig{Mode: sslModeRequire}),
		{
			// The mode allowlist still runs first, so a typo is reported as a typo.
			name:        "unix_socket_host_invalid_mode_reports_mode_first",
			host:        socketHost,
			tls:         TLSConfig{Mode: "verify_full", CAFile: testTLSCAFile},
			wantField:   "database.tls.mode",
			wantMessage: "verify_full",
		},
		{name: "unix_socket_host_without_tls_accepted", host: socketHost},
		{name: "unix_socket_host_disable_without_material_accepted", host: socketHost, tls: TLSConfig{Mode: sslModeDisable}},
		{name: "localhost_verify_full_with_ca_accepted", host: "localhost", tls: TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}},
		{name: "dns_host_verify_full_with_ca_accepted", host: "db.internal", tls: TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}},
		{name: "multi_host_all_tcp_verify_full_with_ca_accepted", host: "db1.internal,db2.internal", tls: TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}},
		{name: "multi_host_with_socket_entry_without_tls_accepted", host: "db.internal," + socketHost},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DatabaseConfig{Type: PostgreSQL, Host: tt.host, Database: "d", Username: "u", TLS: tt.tls}
			original := cfg

			err := ApplyDatabasePoolDefaults(&cfg)

			if tt.wantField == "" {
				require.NoError(t, err)
				assert.Equal(t, tt.host, cfg.Host)
				assert.Equal(t, tt.tls, cfg.TLS)
				return
			}
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantField, cfgErr.Field)
			assert.Contains(t, cfgErr.Message, tt.wantMessage)
			assert.Equal(t, original, cfg, "a rejected config must go back to its caller untouched")
		})
	}

	t.Run("unix_socket_host_refusal_names_both_exits", func(t *testing.T) {
		cfg := DatabaseConfig{Type: PostgreSQL, Host: socketHost, TLS: TLSConfig{Mode: sslModeRequire}}

		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
		assert.Equal(t, errCategoryInvalid, cfgErr.Category)
		assert.Contains(t, cfgErr.Action, "remove the database.tls block")
		assert.Contains(t, cfgErr.Action, "TCP host")
	})

	t.Run("forkey_named_database_field_is_section_qualified", func(t *testing.T) {
		cfg := DatabaseConfig{Type: PostgreSQL, Host: socketHost, TLS: TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}}

		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaultsForKey(&cfg, NamedDatabasePrefix+"reporting"), &cfgErr)
		assert.Equal(t, "databases.reporting.tls", cfgErr.Field)
		assert.Contains(t, cfgErr.Message, "unix socket")
	})
}

// TestApplyDatabasePoolDefaultsRefusesImplicitSocketConnectionString pins [C65.2] rule 1.
func TestApplyDatabasePoolDefaultsRefusesImplicitSocketConnectionString(t *testing.T) {
	hermeticPGEnv(t)

	refused := []struct {
		name string
		cs   string
	}{
		{name: "uri_no_host_verify_full", cs: "postgres:///db?sslmode=verify-full"},
		{name: "uri_no_host", cs: "postgres:///db"},
		// Rule 1 fires with no TLS keyword anywhere in the string.
		{name: "keyword_no_host_no_tls_claim", cs: "user=u dbname=d"},
		{name: "keyword_empty_host_at_end", cs: "user=u host="},
		{name: "keyword_empty_entry", cs: "host=a,,b user=u"},
		{name: "uri_empty_entry", cs: "postgres://a,,b/db"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			assertConnStringRefusal(t, tt.cs, errCategoryMissing)
		})
	}

	accepted := []struct {
		name   string
		cs     string
		pghost string
	}{
		{name: "uri_no_host_verify_full_via_pghost", cs: "postgres:///db?sslmode=verify-full", pghost: "db.example.com"},
		{name: "uri_query_host", cs: "postgres:///db?host=db.example.com"},
		{name: "uri_authority_host", cs: "postgres://db.example.com/db"},
		{name: "keyword_host", cs: "host=db.example.com user=u"},
		// Negative pin: pgx skips whitespace after '=', so the next pair becomes the host
		// value — "user=u", a non-empty TCP host, not an implicit socket.
		{name: "keyword_empty_host_swallows_next_pair", cs: "host= user=u dbname=d"},
		// Negative pin: unescaped, pgx drops the backslash, so the host is TCP "C:pg" — not
		// an absolute path, so not a socket entry either.
		{name: "keyword_unescaped_windows_path_is_a_tcp_host", cs: `host=C:\pg sslmode=require`},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pghost != "" {
				t.Setenv("PGHOST", tt.pghost)
			}
			cfg := DatabaseConfig{ConnectionString: tt.cs}

			require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
		})
	}

	// An empty host= key shadows PGHOST in pgx (the DSN's own host, even empty, wins over the
	// environment), so the refusal fires and PGHOST is never consulted. "host=" is last so its
	// value is genuinely empty, unlike "host= user=u", which swallows the next pair.
	t.Run("empty_host_key_shadows_pghost_and_is_still_refused", func(t *testing.T) {
		t.Setenv("PGHOST", "db.example.com")

		assertConnStringRefusal(t, "user=u host=", errCategoryMissing)
	})

	t.Run("named_section_field_is_qualified", func(t *testing.T) {
		cfg := DatabaseConfig{ConnectionString: "postgres:///db"}

		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaultsForKey(&cfg, NamedDatabasePrefix+"reporting"), &cfgErr)
		assert.Equal(t, "databases.reporting.connectionstring", cfgErr.Field)
	})

	t.Run("password_in_dsn_never_reaches_the_error", func(t *testing.T) {
		cfgErr := assertConnStringRefusal(t, "user=u password=hunter2 host=", errCategoryMissing)
		assert.NotContains(t, cfgErr.Error(), "hunter2")
	})
}

// TestApplyDatabasePoolDefaultsRefusesTLSClaimOnSocketConnectionString pins [C65.2] rule 2.
func TestApplyDatabasePoolDefaultsRefusesTLSClaimOnSocketConnectionString(t *testing.T) {
	hermeticPGEnv(t)

	refused := []struct {
		name   string
		cs     string
		pghost string
	}{
		{name: "keyword_socket_verify_full", cs: "host=/var/run/postgresql sslmode=verify-full"},
		{name: "uri_query_socket_sslrootcert", cs: "postgres:///db?host=/var/run/postgresql&sslrootcert=/x"},
		{name: "uri_percent_encoded_socket", cs: "postgres://%2Fvar%2Frun%2Fpostgresql/db?sslmode=require"},
		// Go raw string: the DSN text is host=C:\\pg — pgx drops one backslash, leaving the
		// absolute Windows path C:\pg.
		{name: "keyword_raw_windows_socket", cs: `host=C:\\pg sslmode=require`},
		{name: "keyword_quoted_windows_socket", cs: `host='C:\\pg' sslmode=require`},
		{name: "multi_host_with_socket_entry", cs: "host=db.internal,/var/run/postgresql sslmode=verify-full"},
		// pgx pgconn/config.go:903-907 upgrades an unset/prefer sslmode to require under
		// direct negotiation, so the DSN claims TLS even without an explicit sslmode.
		{name: "sslnegotiation_direct_claims_tls", cs: "host=/s sslnegotiation=direct"},
		// Fail-closed: pgx would connect in plaintext under direct+disable, which libpq
		// itself refuses as a combination — a TLS claim only ever ADDS a refusal here, it
		// never suppresses one, so this still counts as claiming TLS.
		{name: "sslnegotiation_direct_with_disable", cs: "host=/s sslnegotiation=direct sslmode=disable"},
		{name: "sslnegotiation_direct_with_allow", cs: "host=/s sslnegotiation=direct sslmode=allow"},
		{name: "socket_via_pghost", cs: "user=u sslmode=require", pghost: "/var/run/postgresql"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pghost != "" {
				t.Setenv("PGHOST", tt.pghost)
			}

			cfgErr := assertConnStringRefusal(t, tt.cs, errCategoryInvalid)
			assert.Contains(t, cfgErr.Message, "names TLS")
		})
	}

	accepted := []struct {
		name string
		cs   string
	}{
		{name: "socket_no_claim", cs: "host=/var/run/postgresql"},
		{name: "socket_disable", cs: "host=/var/run/postgresql sslmode=disable"},
		{name: "socket_prefer", cs: "host=/var/run/postgresql sslmode=prefer"},
		// Empty material does not claim, following pgx's own configTLS.
		{name: "empty_material_no_claim", cs: "host=/s sslcert=''"},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DatabaseConfig{ConnectionString: tt.cs}

			require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
		})
	}
}

// TestApplyDatabasePoolDefaultsNamesSocketTLSClaimSpellingTheDSNCarries pins which of the two
// URI spellings rule 2 names. pgx rewrites `ssl=true` into sslmode=require, so the effective
// key is not always one the text contains: the alias is named only when it is what claims,
// and an sslmode claiming TLS on its own keeps its spelling even when the rewrite overwrote
// its value. Every case is a socket host, so only the named source differs.
func TestApplyDatabasePoolDefaultsNamesSocketTLSClaimSpellingTheDSNCarries(t *testing.T) {
	hermeticPGEnv(t)
	const socketURI = "postgres://%2Fvar%2Frun%2Fpostgresql/db?"
	tests := []struct {
		name    string
		query   string
		want    string
		notWant string
	}{
		{name: "sslmode_written_in_the_dsn", query: "sslmode=require", want: pgDSNSSLMode, notWant: pgDSNSSLAlias},
		{name: "ssl_alias_alone", query: "ssl=true", want: pgDSNSSLAlias, notWant: pgDSNSSLMode},
		{name: "alias_over_a_claiming_sslmode", query: "sslmode=verify-full&ssl=true", want: pgDSNSSLMode, notWant: pgDSNSSLAlias},
		{name: "alias_over_a_plaintext_sslmode", query: "sslmode=disable&ssl=true", want: pgDSNSSLAlias, notWant: pgDSNSSLMode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfgErr := assertConnStringRefusal(t, socketURI+tt.query, errCategoryInvalid)

			// The trailing period is load-bearing: "ssl" is a prefix of "sslmode".
			assert.Contains(t, cfgErr.Action, "this one arrived through "+tt.want+".")
			assert.NotContains(t, cfgErr.Action, "this one arrived through "+tt.notWant+".")
			// A claim the DSN text carries is dropped there; only the env arm shadows.
			assert.Contains(t, cfgErr.Action, "Drop that key from the connection string")
			assert.NotContains(t, cfgErr.Action, "Unset that variable")
		})
	}
}

// TestApplyDatabasePoolDefaultsNamesEveryClaimingSocketTLSSource pins that the refusal lists
// every source that claims after the merge, each with its own arm's exit. Each claim refuses
// on its own, so an operator who cleared only the first named one would be refused again at
// the next boot with a different source named.
func TestApplyDatabasePoolDefaultsNamesEveryClaimingSocketTLSSource(t *testing.T) {
	hermeticPGEnv(t)
	const socketDSN = "host=/var/run/postgresql user=u"
	tests := []struct {
		name string
		cs   string
		env  [][2]string
		want []string
	}{
		{
			name: "two_env_variables",
			cs:   socketDSN,
			env:  [][2]string{{"PGSSLMODE", sslModeRequire}, {"PGSSLROOTCERT", "/ca.pem"}},
			want: []string{
				"PGSSLMODE — Unset that variable, or shadow it with a non-claiming sslmode",
				"PGSSLROOTCERT — Unset that variable, or shadow it with a non-claiming sslrootcert",
			},
		},
		{
			name: "dsn_key_and_env_variable",
			cs:   "host=/var/run/postgresql sslcert=/c.pem user=u",
			env:  [][2]string{{"PGSSLKEY", "/k.pem"}},
			want: []string{
				"sslcert — Drop that key from the connection string",
				"PGSSLKEY — Unset that variable, or shadow it with a non-claiming sslkey",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.SetEnv(t, tt.env)

			cfgErr := assertConnStringRefusal(t, tt.cs, errCategoryInvalid)

			for _, want := range tt.want {
				assert.Contains(t, cfgErr.Action, want, "every claiming source needs its own exit")
			}
			assert.Contains(t, cfgErr.Action, "each refuses on its own")
			assert.Contains(t, cfgErr.Action, "use a TCP host, which clears them all")
		})
	}
}

// TestApplyDatabasePoolDefaultsMatchesSharedTLSEnvFixtures pins [C66.1] against
// testutil.PostgresSSLEnvTLSCases: a socket DSN whose TLS claim arrives through a PGSSL*
// variable is refused by rule 2, naming that variable; DSN keys (empty included) still
// shadow env; empty variables are ignored; a TCP host with a claiming variable is accepted.
func TestApplyDatabasePoolDefaultsMatchesSharedTLSEnvFixtures(t *testing.T) {
	hermeticPGEnv(t)
	for _, c := range testutil.PostgresSSLEnvTLSCases {
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			if !c.Refuse {
				cfg := DatabaseConfig{ConnectionString: c.DSN}
				require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
				return
			}
			cfgErr := assertConnStringRefusal(t, c.DSN, errCategoryInvalid)
			assert.Contains(t, cfgErr.Message, "names TLS")
			if src := claimingPGSSLEnv(c.Env); src != "" {
				assert.Contains(t, cfgErr.Action, "this one arrived through "+src)
				// The DSN names no such key — the merge is what reached the variable —
				// so the remedy is the variable, or a DSN value that shadows it.
				dsn := dsnKeyShadowedBy(t, src)
				assert.Contains(t, cfgErr.Action, "Unset that variable")
				assert.Contains(t, cfgErr.Action, "shadow it with a non-claiming "+dsn)
				assert.NotContains(t, cfgErr.Action, "Drop that key")
			}
		})
	}
}

// TestApplyDatabasePoolDefaultsJudgesConnectionStringSSLCertMode pins #2310 against
// testutil.PostgresSSLCertModeCases: the effective sslcertmode (a present DSN key, empty
// included, else PGSSLCERTMODE when set, empty included) is refused when pgx would fail to
// parse it, and as disable when a client certificate or key is in effect.
func TestApplyDatabasePoolDefaultsJudgesConnectionStringSSLCertMode(t *testing.T) {
	hermeticPGEnv(t)
	for _, c := range testutil.PostgresSSLCertModeCases {
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			if c.RefusedBy == "" {
				cfg := DatabaseConfig{ConnectionString: c.DSN}
				require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
				return
			}
			cfgErr := requireConnStringRefusal(t, c.DSN)
			assert.Equal(t, errCategoryInvalid, cfgErr.Category)
			assertSSLCertModeRefusal(t, cfgErr, c.RefusedBy, c.Invalid)
			if c.RefusedBy == testutil.EnvPGSSLCertMode {
				assert.Contains(t, cfgErr.Action, "Unset that variable, or shadow it with an explicit sslcertmode=allow in the connection string")
			} else {
				assert.Contains(t, cfgErr.Action, "Set that key in the connection string to")
				assert.NotContains(t, cfgErr.Action, "Unset that variable")
			}
			if !c.Invalid {
				assert.Contains(t, cfgErr.Action, "or remove the client certificate and key (")
			}
		})
	}
}

// TestValidatePostgreSQLConnectionStringCertSource pins that a connection string's disable
// refusal names only what supplies the effective sslcert/sslkey: the DSN keys, the
// PGSSLCERT/PGSSLKEY variables, or both, never a path (#2376).
func TestValidatePostgreSQLConnectionStringCertSource(t *testing.T) {
	const (
		base          = "host=db.internal user=u sslmode=require sslcertmode=disable"
		dsnSource     = "(sslcert/sslkey in the connection string)"
		envSource     = "(PGSSLCERT/PGSSLKEY in the environment)"
		dsnCertEnvKey = "(sslcert in the connection string and PGSSLKEY in the environment)"
		dsnKeyEnvCert = "(sslkey in the connection string and PGSSLCERT in the environment)"
		dsnCert       = "/dsn/client.crt"
		dsnKey        = "/dsn/client.key"
		envCert       = "/env/client.crt"
		envKey        = "/env/client.key"
	)
	tests := []struct {
		name string
		dsn  string
		env  [][2]string
		want string
	}{
		{name: "dsn_pair_only", dsn: base + " sslcert=" + dsnCert + " sslkey=" + dsnKey, want: dsnSource},
		{name: "dsn_pair_shadows_env_pair", dsn: base + " sslcert=" + dsnCert + " sslkey=" + dsnKey, env: [][2]string{{pgEnvSSLCert, envCert}, {pgEnvSSLKey, envKey}}, want: dsnSource},
		{name: "dsn_cert_empty_dsn_key_shadows_env_key", dsn: base + " sslcert=" + dsnCert + " sslkey=''", env: [][2]string{{pgEnvSSLKey, envKey}}, want: dsnSource},
		{name: "env_pair_only", dsn: base, env: [][2]string{{pgEnvSSLCert, envCert}, {pgEnvSSLKey, envKey}}, want: envSource},
		{name: "env_key_only", dsn: base, env: [][2]string{{pgEnvSSLKey, envKey}}, want: envSource},
		{name: "dsn_cert_env_key", dsn: base + " sslcert=" + dsnCert, env: [][2]string{{pgEnvSSLKey, envKey}}, want: dsnCertEnvKey},
		{name: "env_cert_dsn_key", dsn: base + " sslkey=" + dsnKey, env: [][2]string{{pgEnvSSLCert, envCert}}, want: dsnKeyEnvCert},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hermeticPGEnv(t)
			testutil.SetEnv(t, tt.env)
			cfgErr := requireConnStringRefusal(t, tt.dsn)
			assert.Contains(t, cfgErr.Action, tt.want)
			for _, other := range []string{dsnSource, envSource, dsnCertEnvKey, dsnKeyEnvCert} {
				if other != tt.want {
					assert.NotContains(t, cfgErr.Action, other)
				}
			}
			assertNoSSLCertModeEcho(t, cfgErr, dsnCert, dsnKey, envCert, envKey)
		})
	}
}

// TestApplyDatabasePoolDefaultsSSLCertModeKeepsEarlierConnectionStringRules pins that the
// sslcertmode rules run last: a libpq service is still refused first, and a DSN the scanner
// cannot tokenize still passes through unjudged (#2310).
func TestApplyDatabasePoolDefaultsSSLCertModeKeepsEarlierConnectionStringRules(t *testing.T) {
	t.Run("service_refused_ahead", func(t *testing.T) {
		hermeticPGEnv(t)
		assertServiceRefusal(t, "service=svc sslcertmode=bogus", "service=")
	})
	t.Run("untokenizable_passes_under_invalid_pgsslcertmode", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCertMode, "bogus")
		for i, dsn := range testutil.UntokenizablePostgresDSNs {
			cfg := DatabaseConfig{Type: PostgreSQL, ConnectionString: dsn}
			require.NoError(t, ApplyDatabasePoolDefaults(&cfg), "untokenizable_%02d", i)
		}
	})
}

// TestApplyDatabasePoolDefaultsJudgesTypedFieldSSLCertMode pins #2310 on the typed fields,
// whose framework-built DSN carries no sslcertmode, so only PGSSLCERTMODE applies: when set
// (empty included) it must be a value pgx parses, and not disable beside database.tls.cert/key
// (PGSSLCERT/PGSSLKEY behind them: TestValidatePostgreSQLFieldsEnvClientCert).
func TestApplyDatabasePoolDefaultsJudgesTypedFieldSSLCertMode(t *testing.T) {
	const tcpHost = "db.internal"
	mtls := TLSConfig{Mode: sslModeRequire, CertFile: testTLSCertFile, KeyFile: testTLSKeyFile}
	tests := []struct {
		name        string
		host        string
		tls         TLSConfig
		env         *string
		wantInvalid bool
		wantDisable bool
	}{
		{name: "cert_key_disable_refused", host: tcpHost, tls: mtls, env: new(sslCertModeDisable), wantDisable: true},
		{name: "cert_key_allow_accepted", host: tcpHost, tls: mtls, env: new(sslCertModeAllow)},
		{name: "cert_key_require_accepted", host: tcpHost, tls: mtls, env: new(sslCertModeRequire)},
		{name: "cert_key_unset_accepted", host: tcpHost, tls: mtls},
		{name: "cert_key_empty_refused", host: tcpHost, tls: mtls, env: new(""), wantInvalid: true},
		{name: "cert_key_bogus_refused", host: tcpHost, tls: mtls, env: new("bogus"), wantInvalid: true},
		{name: "ca_only_disable_accepted", host: tcpHost, tls: TLSConfig{Mode: sslModeVerifyFull, CAFile: testTLSCAFile}, env: new(sslCertModeDisable)},
		{name: "no_tls_disable_accepted", host: tcpHost, env: new(sslCertModeDisable)},
		{name: "no_tls_allow_accepted", host: tcpHost, env: new(sslCertModeAllow)},
		{name: "no_tls_require_accepted", host: tcpHost, env: new(sslCertModeRequire)},
		{name: "no_tls_empty_refused", host: tcpHost, env: new(""), wantInvalid: true},
		{name: "no_tls_bogus_refused", host: tcpHost, env: new("bogus"), wantInvalid: true},
		{name: "no_tls_capitalized_refused", host: tcpHost, env: new("Disable"), wantInvalid: true},
		{name: "socket_host_require_accepted", host: "/var/run/postgresql", env: new(sslCertModeRequire)},
		{name: "socket_host_bogus_refused", host: "/var/run/postgresql", env: new("bogus"), wantInvalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hermeticPGEnv(t)
			if tt.env != nil {
				t.Setenv(pgEnvSSLCertMode, *tt.env)
			}
			cfg := DatabaseConfig{Type: PostgreSQL, Host: tt.host, Database: "d", Username: "u", TLS: tt.tls}
			err := ApplyDatabasePoolDefaults(&cfg)
			if !tt.wantInvalid && !tt.wantDisable {
				require.NoError(t, err)
				return
			}
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, fieldDatabaseTLS, cfgErr.Field)
			assert.Equal(t, errCategoryInvalid, cfgErr.Category)
			assertSSLCertModeRefusal(t, cfgErr, pgEnvSSLCertMode, tt.wantInvalid)
			assert.Contains(t, cfgErr.Action, "Unset that variable or set it to")
			assert.NotContains(t, cfgErr.Action, "connection string")
			if tt.wantDisable {
				assert.Contains(t, cfgErr.Action, "set it to allow, or require where the TLS mode guarantees TLS, or remove")
				assert.Contains(t, cfgErr.Action, "remove the client certificate and key (database.tls.cert and database.tls.key)")
			} else {
				assert.NotContains(t, cfgErr.Action, "guarantees TLS")
			}
		})
	}
}

// TestValidatePostgreSQLFieldsEnvClientCert pins #2376 against testutil.PostgresTypedEnvCertCases:
// with no database.tls.cert/key, the typed fields' client certificate in effect is
// PGSSLCERT/PGSSLKEY wherever pgx would load them, so PGSSLCERTMODE=disable beside them is
// refused naming the variables, and allow, require or an unset PGSSLCERTMODE is accepted.
func TestValidatePostgreSQLFieldsEnvClientCert(t *testing.T) {
	for _, c := range testutil.PostgresTypedEnvCertCases {
		t.Run(c.Name, func(t *testing.T) { assertTypedEnvCertCase(t, c) })
	}

	t.Run("empty_env_material_accepted", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCert, "")
		t.Setenv(pgEnvSSLKey, "")
		t.Setenv(pgEnvSSLCertMode, sslCertModeDisable)
		cfg := DatabaseConfig{Type: PostgreSQL, Host: "db.internal", Database: "d", Username: "u", TLS: TLSConfig{Mode: sslModeRequire}}
		require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
	})
	t.Run("config_keys_shadow_env_material", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCert, "/env/client.crt")
		t.Setenv(pgEnvSSLKey, "/env/client.key")
		t.Setenv(pgEnvSSLCertMode, sslCertModeDisable)
		cfg := DatabaseConfig{
			Type: PostgreSQL, Host: "db.internal", Database: "d", Username: "u",
			TLS: TLSConfig{Mode: sslModeRequire, CertFile: testTLSCertFile, KeyFile: testTLSKeyFile},
		}
		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
		assert.Contains(t, cfgErr.Action, "remove the client certificate and key (database.tls.cert and database.tls.key)")
		assert.NotContains(t, cfgErr.Action, "PGSSLCERT/PGSSLKEY")
		assertNoSSLCertModeEcho(t, cfgErr, "/env/client.crt", "/env/client.key", testTLSCertFile)
	})
	// Config does not read PGSSLMODE: an unset mode counts as pgx's prefer default even where
	// PGSSLMODE=disable makes pgx load nothing, a refusal that fails closed.
	t.Run("unset_mode_refused_under_pgsslmode_disable", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCert, testTLSCertFile)
		t.Setenv(pgEnvSSLKey, testTLSKeyFile)
		t.Setenv("PGSSLMODE", sslModeDisable)
		t.Setenv(pgEnvSSLCertMode, sslCertModeDisable)
		cfg := DatabaseConfig{Type: PostgreSQL, Host: "db.internal", Database: "d", Username: "u"}
		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
		assert.Contains(t, cfgErr.Action, typedEnvCertAction)
	})
}

// TestPgTypedSSLRootCertShadowsEnv pins pgx's precedence for the typed fields' sslrootcert:
// database.tls.ca is written into the built DSN and shadows PGSSLROOTCERT (#2376).
func TestPgTypedSSLRootCertShadowsEnv(t *testing.T) {
	t.Setenv(pgEnvSSLRootCert, pgSSLRootCertSystem)
	assert.Equal(t, pgSSLRootCertSystem, pgTypedSSLRootCert(&DatabaseConfig{}))
	assert.Equal(t, testTLSCAFile, pgTypedSSLRootCert(&DatabaseConfig{TLS: TLSConfig{CAFile: testTLSCAFile}}))
}

const typedEnvCertAction = "remove the client certificate and key (PGSSLCERT/PGSSLKEY in the environment)"

func assertTypedEnvCertCase(t *testing.T, c testutil.PostgresTypedEnvCertCase) {
	t.Helper()
	hermeticPGEnv(t)
	if c.Cert {
		t.Setenv(pgEnvSSLCert, testTLSCertFile)
	}
	if c.Key {
		t.Setenv(pgEnvSSLKey, testTLSKeyFile)
	}
	if c.RootCert != "" {
		t.Setenv(pgEnvSSLRootCert, c.RootCert)
	}
	cfg := DatabaseConfig{Type: PostgreSQL, Host: c.Host, Database: "d", Username: "u", TLS: TLSConfig{Mode: c.Mode}}
	require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
	for _, mode := range []string{sslCertModeAllow, sslCertModeRequire} {
		t.Setenv(pgEnvSSLCertMode, mode)
		require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
	}

	t.Setenv(pgEnvSSLCertMode, sslCertModeDisable)
	err := ApplyDatabasePoolDefaults(&cfg)
	if !c.Refused {
		require.NoError(t, err)
		return
	}
	var cfgErr *ConfigError
	require.ErrorAs(t, err, &cfgErr)
	assert.Equal(t, fieldDatabaseTLS, cfgErr.Field)
	assertSSLCertModeRefusal(t, cfgErr, pgEnvSSLCertMode, false)
	assert.Contains(t, cfgErr.Action, typedEnvCertAction)
	assert.NotContains(t, cfgErr.Action, "database.tls.cert")
	assertNoSSLCertModeEcho(t, cfgErr, testTLSCertFile, testTLSKeyFile)
}

// TestApplyDatabasePoolDefaultsSSLCertModeRefusalRendersNoValue pins that an sslcertmode
// refusal names keys and variables only: no DSN text, path or value reaches the error.
func TestApplyDatabasePoolDefaultsSSLCertModeRefusalRendersNoValue(t *testing.T) {
	const (
		password = "hunter2pw"
		certPath = "/very/private/client.crt"
		envValue = "s3cretmode"
	)
	t.Run("connection_string_disable", func(t *testing.T) {
		hermeticPGEnv(t)
		cs := "host=db.internal user=u password=" + password + " sslmode=require sslcert=" + certPath + " sslkey=/k sslcertmode=disable"
		assertNoSSLCertModeEcho(t, requireConnStringRefusal(t, cs), password, certPath, "/k")
	})
	t.Run("connection_string_env_value", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCertMode, envValue)
		cs := "host=db.internal user=u password=" + password
		assertNoSSLCertModeEcho(t, requireConnStringRefusal(t, cs), password, envValue)
	})
	t.Run("typed_fields_env_value", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvSSLCertMode, envValue)
		cfg := DatabaseConfig{
			Type: PostgreSQL, Host: "db.internal", Database: "d", Username: "u", Password: password,
			TLS: TLSConfig{Mode: sslModeRequire, CertFile: certPath, KeyFile: "/k"},
		}
		var cfgErr *ConfigError
		require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
		assertNoSSLCertModeEcho(t, cfgErr, password, envValue, certPath)
	})
}

func assertNoSSLCertModeEcho(t *testing.T, cfgErr *ConfigError, secrets ...string) {
	t.Helper()
	assert.Contains(t, cfgErr.Error(), "sslcertmode")
	for _, s := range secrets {
		assert.NotContains(t, cfgErr.Error(), s)
	}
}

// assertSSLCertModeRefusal pins what every sslcertmode refusal carries whichever arm raised it:
// the rule it broke, the source, and the allowed values.
func assertSSLCertModeRefusal(t *testing.T, cfgErr *ConfigError, source string, invalid bool) {
	t.Helper()
	if invalid {
		assert.Contains(t, cfgErr.Message, "pgx refuses to parse any other sslcertmode")
	} else {
		assert.Contains(t, cfgErr.Message, "sslcertmode disable makes pgx skip the client certificate and key")
	}
	assert.Contains(t, cfgErr.Action, "this one arrived through "+source+" in the ")
	assert.Contains(t, cfgErr.Action, "Allowed values: disable, allow, require.")
}

// claimingPGSSLEnv is the PGSSL* variable that actually carried the claim. PGHOST is a
// host source, not a TLS claim, so a PGHOST+PGSSLMODE fixture names PGSSLMODE.
func claimingPGSSLEnv(env [][2]string) string {
	for _, e := range env {
		if e[0] != "PGHOST" && e[1] != "" {
			return e[0]
		}
	}
	return ""
}

// dsnKeyShadowedBy is the DSN keyword a PGSSL* variable loses to, read from the production
// table so a renamed pairing cannot pass by agreeing with a second copy.
func dsnKeyShadowedBy(t *testing.T, env string) string {
	t.Helper()
	for _, k := range pgSSLEnvKeys {
		if k.env == env {
			return k.dsn
		}
	}
	require.FailNow(t, "no DSN key pairs with "+env)
	return ""
}

// TestApplyDatabasePoolDefaultsRefusesLibpqServiceConnectionString pins [C66.3] against
// testutil.PostgresServiceCases: a DSN that resolves through a libpq service is refused ahead
// of [C65.2]'s rules whatever PGHOST says, naming the one source that carries the service; an
// empty DSN service= is refused too, and servicefile= or PGSERVICEFILE alone is inert.
func TestApplyDatabasePoolDefaultsRefusesLibpqServiceConnectionString(t *testing.T) {
	hermeticPGEnv(t)
	for _, c := range testutil.PostgresServiceCases {
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			if c.RefusedBy == "" {
				cfg := DatabaseConfig{ConnectionString: c.DSN}
				require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
				return
			}
			assertServiceRefusal(t, c.DSN, c.RefusedBy)
		})
	}

	// pgx skips whitespace after '=', so the password becomes the service value.
	t.Run("password_swallowed_as_service_never_reaches_the_error", func(t *testing.T) {
		cfgErr := assertServiceRefusal(t, "service= password=hunter2 host=h", "service=")
		assert.NotContains(t, cfgErr.Error(), "hunter2")
	})
}

// assertTypedServiceRefusal asserts the ConfigError PGSERVICE beside typed fields must produce
// on field, which never carries the service name.
func assertTypedServiceRefusal(t *testing.T, err error, field string) {
	t.Helper()
	var cfgErr *ConfigError
	require.ErrorAs(t, err, &cfgErr)
	assert.Equal(t, errCategoryInvalid, cfgErr.Category)
	assert.Equal(t, field, cfgErr.Field)
	assert.Contains(t, cfgErr.Message, "PGSERVICE is set in the environment")
	for _, want := range []string{"keep the values these fields state", "leave unset into this section", "its own PG* environment variable", "connectionstring", "unset PGSERVICE"} {
		assert.Contains(t, cfgErr.Action, want)
	}
	assert.NotContains(t, cfgErr.Error(), canaryPGService, "must never echo the service name")
}

const canaryPGService = "canary-service"

func typedPostgresConfig(mode string) *DatabaseConfig {
	return &DatabaseConfig{Type: PostgreSQL, Host: "db.internal", Port: 5432, Database: "d", Username: "u", TLS: TLSConfig{Mode: mode}}
}

// TestApplyDatabasePoolDefaultsRefusesTypedFieldsUnderPGService pins #2393: typed fields are
// refused while PGSERVICE is non-empty, whatever the TLS mode and whether or not a service file
// exists, ahead of every rule that judges a setting the service would outrank.
func TestApplyDatabasePoolDefaultsRefusesTypedFieldsUnderPGService(t *testing.T) {
	for _, mode := range append([]string{""}, pgSSLModes...) {
		t.Run("no_service_file_mode_"+mode, func(t *testing.T) {
			hermeticPGEnv(t)
			t.Setenv(pgEnvService, canaryPGService)
			assertTypedServiceRefusal(t, ApplyDatabasePoolDefaults(typedPostgresConfig(mode)), fieldDatabase)
		})
	}

	for _, c := range []testutil.PostgresTypedServiceCase{testutil.PostgresTypedServiceDropsCert, testutil.PostgresTypedServiceDropsTLS} {
		t.Run(c.Name, func(t *testing.T) {
			hermeticPGEnv(t)
			testutil.SetEnv(t, c.Env)
			serviceFile := filepath.Join(t.TempDir(), "pg_service.conf")
			require.NoError(t, os.WriteFile(serviceFile, []byte(c.ServiceFileBody(canaryPGService)), 0o600))
			t.Setenv("PGSERVICEFILE", serviceFile)
			cfg := typedPostgresConfig(c.Mode)
			if c.Cert {
				cfg.TLS.CertFile, cfg.TLS.KeyFile = testTLSCertFile, testTLSKeyFile
			}
			require.NoError(t, ApplyDatabasePoolDefaults(cfg), "the section must be valid without PGSERVICE")

			t.Setenv(pgEnvService, canaryPGService)
			assertTypedServiceRefusal(t, ApplyDatabasePoolDefaults(cfg), fieldDatabase)
		})
	}

	t.Run("ahead_of_the_empty_host_refusal", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvService, canaryPGService)
		cfg := typedPostgresConfig("")
		cfg.Host = ""
		assertTypedServiceRefusal(t, ApplyDatabasePoolDefaults(cfg), fieldDatabase)
	})
	t.Run("empty_pgservice_accepted", func(t *testing.T) {
		hermeticPGEnv(t) // sets PGSERVICE to ""
		require.NoError(t, ApplyDatabasePoolDefaults(typedPostgresConfig(sslModeRequire)))
	})
	t.Run("oracle_accepted", func(t *testing.T) {
		hermeticPGEnv(t)
		t.Setenv(pgEnvService, canaryPGService)
		cfg := &DatabaseConfig{Type: Oracle, Host: "db.internal", Port: 1521, Database: "d", Username: "u"}
		require.NoError(t, ApplyDatabasePoolDefaults(cfg))
	})
}

// TestValidateRefusesTypedFieldsUnderPGServiceInEverySection pins that each section kind is
// judged and that the refusal names the section.
func TestValidateRefusesTypedFieldsUnderPGServiceInEverySection(t *testing.T) {
	tests := []struct {
		name  string
		build func() *Config
		field string
	}{
		{"root", func() *Config {
			cfg := singleTenantFixture()
			cfg.Database = *typedPostgresConfig("")
			return cfg
		}, "database"},
		{"named", func() *Config {
			cfg := singleTenantFixture()
			cfg.Database = DatabaseConfig{}
			cfg.Databases = map[string]DatabaseConfig{"reporting": *typedPostgresConfig("")}
			return cfg
		}, "databases.reporting"},
		{"static_tenant", func() *Config {
			cfg := staticMultitenantFixture()
			cfg.Databases = nil
			cfg.Multitenant.Tenants = map[string]TenantEntry{"acme": {Database: *typedPostgresConfig("")}}
			return cfg
		}, "multitenant.tenants.acme.database"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hermeticPGEnv(t)
			require.NoError(t, Validate(tt.build()), "the config must be valid without PGSERVICE")

			t.Setenv(pgEnvService, canaryPGService)
			assertTypedServiceRefusal(t, Validate(tt.build()), tt.field)
		})
	}
}

// TestSSLCertModeDisableAcceptsTheDefaultCertificatePair pins #2393's second decision on both
// forms: nobody configured pgx's default ~/.postgresql pair, and disable is how an operator
// tells pgx not to send it. TestPgxSkipsTheDefaultCertificatePairUnderDisable is the oracle.
func TestSSLCertModeDisableAcceptsTheDefaultCertificatePair(t *testing.T) {
	hermeticPGEnv(t)
	testutil.WriteDefaultPostgresCertPair(t)
	t.Setenv(pgEnvSSLCertMode, sslCertModeDisable)

	require.NoError(t, ApplyDatabasePoolDefaults(typedPostgresConfig(sslModeRequire)))
	require.NoError(t, ApplyDatabasePoolDefaults(&DatabaseConfig{ConnectionString: "host=db.internal user=u sslmode=require"}))
}

// assertServiceRefusal pins [C66.3]'s refusal of cs: the Action names the carrier of the
// service, and every exit whichever source it was.
func assertServiceRefusal(t *testing.T, cs, carrier string) *ConfigError {
	t.Helper()
	cfgErr := requireConnStringRefusal(t, cs)
	assert.Equal(t, errCategoryInvalid, cfgErr.Category)
	assert.Contains(t, cfgErr.Message, "resolves through a libpq service file")
	assert.Contains(t, cfgErr.Action, "named by "+carrier)
	for _, want := range []string{
		"every key the service section sets", "drop service=", "unset PGSERVICE",
	} {
		assert.Contains(t, cfgErr.Action, want, "every exit must be named whichever source carried it")
	}
	return cfgErr
}

// TestApplyDatabasePoolDefaultsConnectionStringPassesThroughUntokenizableDSNs pins that a DSN
// the scanner cannot tokenize is never refused: this seam must not refuse what pgx accepts.
func TestApplyDatabasePoolDefaultsConnectionStringPassesThroughUntokenizableDSNs(t *testing.T) {
	hermeticPGEnv(t)
	for i, dsn := range testutil.UntokenizablePostgresDSNs {
		// Indexed, never the DSN itself: a fixture carrying a password must not reach
		// test output.
		t.Run(fmt.Sprintf("untokenizable_%02d", i), func(t *testing.T) {
			// Explicit Type is the point here: an untokenizable DSN infers no vendor, so
			// without it the PostgreSQL rules would never run and the pin would be vacuous.
			cfg := DatabaseConfig{Type: PostgreSQL, ConnectionString: dsn}
			require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
		})
	}
}

// TestApplyDatabasePoolDefaultsConnectionStringTLSBlockPrecedesHostCheck pins that a co-present
// database.tls block is still refused first (ADR-062 R4), ahead of [C65.2]'s own rules.
func TestApplyDatabasePoolDefaultsConnectionStringTLSBlockPrecedesHostCheck(t *testing.T) {
	hermeticPGEnv(t)
	cfg := DatabaseConfig{ConnectionString: "postgres:///db", TLS: TLSConfig{Mode: sslModeRequire}}

	var cfgErr *ConfigError
	require.ErrorAs(t, ApplyDatabasePoolDefaults(&cfg), &cfgErr)
	assert.Equal(t, fieldDatabaseTLS, cfgErr.Field)
	assert.Contains(t, cfgErr.Message, "ignored when connectionstring is set")
}

// TestApplyDatabasePoolDefaultsOracleConnectionStringWithoutHostAccepted pins [C65.2] as
// PostgreSQL-only.
func TestApplyDatabasePoolDefaultsOracleConnectionStringWithoutHostAccepted(t *testing.T) {
	cfg := DatabaseConfig{Type: Oracle, ConnectionString: "oracle://u:p@/xe"}
	require.NoError(t, ApplyDatabasePoolDefaults(&cfg))
}

func TestApplyDatabasePoolDefaultsKeepsExplicitType(t *testing.T) {
	// The conflicting case pins a deliberate divergence from
	// normalizeWithConnectionString (startup strictness), which rejects a Type
	// contradicting the connectionstring: this seam runs per connection (connect
	// strictness), so it leaves the explicit Type alone and lets the vendor dial
	// error be the failure (ADR-050). Do not "fix" it.
	// The matching-type case is covered by explicit_matching_type_untouched in
	// databaseTypeInferenceCases, which this seam's table test already runs.
	conflicting := DatabaseConfig{Type: Oracle, ConnectionString: testBarePostgresConnString}
	require.NoError(t, ApplyDatabasePoolDefaults(&conflicting))
	assert.Equal(t, Oracle, conflicting.Type)
}

// TestIsPostgresKeywordNameShape pins libpq's keyword shape [A-Za-z_][A-Za-z0-9_]*
// character by character: each range's own endpoints and the neighbors just
// outside it, plus the index rule that lets a digit continue a key but never
// start one.
func TestIsPostgresKeywordNameShape(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		valid bool
	}{
		{"underscore_alone", "_", true},
		{"lower_a", "a", true},
		{"lower_z", "z", true},
		{"upper_A", "A", true},
		{"upper_Z", "Z", true},
		{"backtick_below_lower_a", "`", false},
		{"brace_above_lower_z", "{", false},
		{"at_below_upper_A", "@", false},
		{"bracket_above_upper_Z", "[", false},
		{"digit_zero_at_index_zero", "0", false},
		{"digit_nine_at_index_zero", "9", false},
		{"digit_zero_after_letter", "a0", true},
		{"digit_nine_after_letter", "a9", true},
		{"slash_below_digit_zero_after_letter", "a/", false},
		{"colon_above_digit_nine_after_letter", "a:", false},
		{"backtick_after_letter", "a`", false},
		{"brace_after_letter", "a{", false},
		{"at_after_letter", "a@", false},
		{"bracket_after_letter", "a[", false},
		{"underscore_after_letter", "a_", true},
		{"digit_then_letter", "9a", false},
		// Unreachable through the caller: pgKeywordSettings rejects an empty key
		// (config/postgres_dsn.go:154) before the shape test sees it.
		{"empty_key", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.valid, isPostgresKeywordName(tt.key))
		})
	}
}

// TestInferDatabaseTypeFromConnectionStringKeywordKeyShape carries the index rule
// end to end: a digit-led key leaves the DSN untyped, the same digit inside a key
// still infers postgresql.
func TestInferDatabaseTypeFromConnectionStringKeywordKeyShape(t *testing.T) {
	assert.Empty(t, inferDatabaseTypeFromConnectionString("9host=x user=u"))
	assert.Equal(t, PostgreSQL, inferDatabaseTypeFromConnectionString("h9=1 host=h"))
}

// A connection string put under an enum-valued key carries a password, so no
// "is not supported" refusal may echo it.
func TestUnsupportedValueRefusalsWithholdAValueThatIsNotAPlainIdentifier(t *testing.T) {
	const secret = "s3cr3t-marker"
	dsn := "redis://user:" + secret + "@cache.internal:6379/0"
	messaging := &MessagingConfig{Tenancy: dsn}
	require.NoError(t, normalizeMessaging(messaging, false))

	refusals := map[string]error{
		"database_type":  validateDatabaseType(dsn),
		"cache_type":     checkCacheType(&CacheConfig{Type: dsn}),
		"log_level":      checkLog(&LogConfig{Level: dsn}),
		"source_type":    validateSourceConfig(&SourceConfig{Type: dsn}),
		"resolver_type":  checkMultitenantResolver(&ResolverConfig{Type: dsn}),
		"resolver_order": checkMultitenantResolver(&ResolverConfig{Type: ResolverTypeComposite, Order: []string{dsn}}),
		"tenancy":        checkMessaging(messaging, false),
	}

	for name, err := range refusals {
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), secret, name)
		assert.Contains(t, err.Error(), fmt.Sprintf("'<withheld: not a plain identifier, %d bytes>' is not supported", len(dsn)), name)
	}
}
