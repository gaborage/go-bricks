package postgresql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database/internal/dbtestlog"
	"github.com/gaborage/go-bricks/database/internal/wrapper"
	"github.com/gaborage/go-bricks/internal/testutil"
	gbtesting "github.com/gaborage/go-bricks/testing"
)

const (
	postgrePingErrorMsg = "failed to ping PostgreSQL database"
	insertPartsClause   = "INSERT INTO parts(id, name) VALUES ($1, $2)"
)

// =============================================================================
// Test Helper Functions
// =============================================================================

// setupMockConnection creates a mock database connection with logger for testing
func setupMockConnection(t *testing.T) (*sql.DB, sqlmock.Sqlmock, *Connection) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	c := &Connection{Connection: &wrapper.Connection{DB: db, Logger: dbtestlog.NewDisabledTestLogger(), Name: "PostgreSQL"}}
	return db, mock, c
}

// createStandardPoolConfig returns a standard pool configuration for testing
func createStandardPoolConfig() config.PoolConfig {
	return config.PoolConfig{
		Max: config.PoolMaxConfig{
			Connections: 25,
		},
		Idle: config.PoolIdleConfig{
			Connections: 10,
			Time:        30 * time.Minute,
		},
		Lifetime: config.LifetimeConfig{
			Max: time.Hour,
		},
	}
}

// createPostgreSQLConfig creates a test PostgreSQL database configuration
func createPostgreSQLConfig(connType, value string) *config.DatabaseConfig {
	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "testuser",
		Password: "testpass",
		Database: "testdb",
		Pool:     createStandardPoolConfig(),
	}

	switch connType {
	case "connection_string":
		cfg.ConnectionString = value
		cfg.Host = ""
		cfg.Port = 0
		cfg.Username = ""
		cfg.Password = ""
		cfg.Database = ""
	case "host_config":
		cfg.TLS = config.TLSConfig{Mode: "disable"}
	case "host_config_no_ssl":
		// Keep default TLS config (no mode specified)
	}

	return cfg
}

// testConnectionExpectedError tests that a connection attempt fails with expected error
func testConnectionExpectedError(t *testing.T, cfg *config.DatabaseConfig) {
	log := dbtestlog.NewTestLogger()
	_, err := NewConnection(cfg, log)
	require.Error(t, err)
	assert.Contains(t, err.Error(), postgrePingErrorMsg)
}

// setupMockStatementOperations sets up common mock expectations for PostgreSQL statement operations
func setupMockStatementOperations(mock sqlmock.Sqlmock) {
	// Health check
	mock.ExpectPing()

	// Basic Exec operation
	mock.ExpectExec("INSERT INTO items").WithArgs("a").WillReturnResult(sqlmock.NewResult(1, 1))

	// Query operation
	rows := sqlmock.NewRows([]string{"id", "name"}).AddRow(1, "x")
	mock.ExpectQuery("SELECT id, name FROM items").WillReturnRows(rows)

	// QueryRow operation
	rows = sqlmock.NewRows([]string{"now"}).AddRow(time.Now())
	mock.ExpectQuery(`SELECT NOW\(\)`).WillReturnRows(rows)

	// Prepare operation
	mock.ExpectPrepare("UPDATE items SET name").ExpectExec().WithArgs("b", 1).WillReturnResult(sqlmock.NewResult(0, 1))
}

// setupMockTransactionOperations sets up common mock expectations for PostgreSQL transaction operations
func setupMockTransactionOperations(mock sqlmock.Sqlmock) {
	// Begin + transaction exec + commit
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM items").WithArgs(1).WillReturnResult(driver.RowsAffected(1))
	mock.ExpectCommit()

	// BeginTx + rollback
	mock.ExpectBegin()
	mock.ExpectRollback()
}

// setupMockMetaOperations sets up common mock expectations for PostgreSQL metadata operations
func setupMockMetaOperations(mock sqlmock.Sqlmock) {
	// Close operation
	mock.ExpectClose()
}

func TestConnectionBasicMethodsWithSQLMock(t *testing.T) {
	db, mock, c := setupMockConnection(t)
	defer db.Close()

	ctx := context.Background()

	// Set up all mock expectations
	setupMockStatementOperations(mock)
	setupMockTransactionOperations(mock)
	setupMockMetaOperations(mock)

	// Execute Health check
	require.NoError(t, c.Health(ctx))

	// Execute Exec operation
	_, err := c.Exec(ctx, "INSERT INTO items(name) VALUES($1)", "a")
	require.NoError(t, err)

	// Execute Query operation
	func() {
		rs, qerr := c.Query(ctx, "SELECT id, name FROM items")
		require.NoError(t, qerr)
		defer rs.Close()
		assert.True(t, rs.Next())
	}()

	// Execute QueryRow operation
	row := c.QueryRow(ctx, "SELECT NOW()")
	require.NotNil(t, row)
	var now time.Time
	require.NoError(t, row.Scan(&now))

	// Execute Prepare + Statement operations
	st, err := c.Prepare(ctx, "UPDATE items SET name=$1 WHERE id=$2")
	require.NoError(t, err)
	_, err = st.Exec(ctx, "b", 1)
	require.NoError(t, err)
	require.NoError(t, st.Close())

	// Execute transaction operations
	tx, err := c.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) // No-op if committed
	_, err = tx.Exec(ctx, "DELETE FROM items WHERE id=$1", 1)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	// Execute BeginTx + rollback
	opts := &sql.TxOptions{Isolation: sql.LevelDefault}
	tx2, err := c.BeginTx(ctx, opts)
	require.NoError(t, err)
	require.NoError(t, tx2.Rollback(ctx))

	// Test Stats
	m, err := c.Stats()
	require.NoError(t, err)
	assert.Contains(t, m, "max_open_connections")
	assert.Contains(t, m, "open_connections")
	assert.Contains(t, m, "wait_duration")

	// Test Close
	require.NoError(t, c.Close())

	// Verify all expectations were met
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestConnectionMetadata(t *testing.T) {
	db, mock, c := setupMockConnection(t)
	defer db.Close()
	mock.ExpectClose()

	assert.Equal(t, "postgresql", c.DatabaseType())
	assert.Equal(t, "flyway_schema_history", c.MigrationTable())
	assert.NoError(t, c.Close())
}

// =============================================================================
// Connection Management Tests
// =============================================================================

func TestConnectionNewConnectionWithConnectionString(t *testing.T) {
	cfg := createPostgreSQLConfig("connection_string", "postgres://user:pass@localhost/testdb?sslmode=disable")
	testConnectionExpectedError(t, cfg)
}

func TestConnectionNewConnectionWithHostConfig(t *testing.T) {
	cfg := createPostgreSQLConfig("host_config", "")
	testConnectionExpectedError(t, cfg)
}

func TestConnectionNewConnectionWithHostConfigNoSSLMode(t *testing.T) {
	cfg := createPostgreSQLConfig("host_config_no_ssl", "")
	testConnectionExpectedError(t, cfg)
}

func TestBuildPostgresDSNWiresTLSMaterial(t *testing.T) {
	cfg := &config.DatabaseConfig{Host: "db.example.com", Port: 5432, Username: "u", Password: "p", Database: "app"}
	cfg.TLS.Mode = "verify-full"
	cfg.TLS.CAFile = "/etc/ssl/ca.pem"
	cfg.TLS.CertFile = "/etc/ssl/client.crt"
	cfg.TLS.KeyFile = "/etc/ssl/client.key"

	dsn := buildPostgresDSN(cfg)
	// CA/cert/key must be wired so pgx authenticates the server (and presents a client
	// cert for mTLS) — not just sslmode. Paths contain '/', so quoteDSN wraps them.
	assert.Contains(t, dsn, "sslmode=verify-full")
	assert.Contains(t, dsn, "sslrootcert='/etc/ssl/ca.pem'")
	assert.Contains(t, dsn, "sslcert='/etc/ssl/client.crt'")
	assert.Contains(t, dsn, "sslkey='/etc/ssl/client.key'")
}

// TestBuildPostgresDSNUnixSocketHostWithoutTLS pins the socket-host shapes the config seam
// still accepts (ADR-062 amendment 2026-09-13) to their exact rendered DSN.
func TestBuildPostgresDSNUnixSocketHostWithoutTLS(t *testing.T) {
	noTLS := &config.DatabaseConfig{Host: "/var/run/postgresql", Port: 5432, Username: "u", Password: "p", Database: "app"}
	assert.Equal(t, "host='/var/run/postgresql' port=5432 user=u password=p dbname=app", buildPostgresDSN(noTLS))

	disabled := *noTLS
	disabled.TLS.Mode = "disable"
	assert.Equal(t, "host='/var/run/postgresql' port=5432 user=u password=p dbname=app sslmode=disable", buildPostgresDSN(&disabled))
}

func TestBuildPostgresDSNOmitsUnsetTLSMaterialAndQuotesMode(t *testing.T) {
	cfg := &config.DatabaseConfig{Host: "h", Port: 5432, Username: "u", Password: "p", Database: "app"}
	cfg.TLS.Mode = "require"

	dsn := buildPostgresDSN(cfg)
	assert.Contains(t, dsn, "sslmode=require")
	assert.NotContains(t, dsn, "sslrootcert")
	assert.NotContains(t, dsn, "sslcert")
	assert.NotContains(t, dsn, "sslkey")
}

// TestBuildPostgresDSNRoundTripsThroughPgx proves the promise in buildPostgresDSN's doc
// comment: a value carrying backslashes, quotes, whitespace or keyword/value syntax cannot
// corrupt the DSN or inject extra connection parameters. The oracle is pgx's own parser,
// never a hand-written unescaper — pgx.ParseConfig must hand every value back verbatim.
func TestBuildPostgresDSNRoundTripsThroughPgx(t *testing.T) {
	// The endpoint is asserted against these literals rather than against cfg, so an
	// injection-shaped value is proven to have stayed inside its own field even if a
	// later edit derived Host/Port from value.
	const (
		roundTripHost = "db.example.com"
		roundTripPort = uint16(5432)
	)

	tests := []struct {
		name  string
		value string
	}{
		{name: "windows_backslash_path", value: `C:\certs\ca.pem`},
		{name: "space", value: "my user"},
		{name: "trailing_backslash", value: `pw\`},
		{name: "quote_in_value", value: "it's"},
		{name: "backslash_and_quote", value: `a\'b`},
		{name: "kv_injection_shaped", value: "x host=evil port=1"},
		{name: "newline", value: "a\nb"},
		{name: "plus_hash_percent", value: "a+b#c%20d"},
		{name: "lone_backslash", value: `\`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.DatabaseConfig{
				Host:     roundTripHost,
				Port:     int(roundTripPort),
				Username: tt.value,
				Password: tt.value,
				Database: tt.value,
			}

			pc, err := pgx.ParseConfig(buildPostgresDSN(cfg))
			require.NoError(t, err)
			assert.Equal(t, roundTripHost, pc.Host)
			assert.Equal(t, roundTripPort, pc.Port)
			assert.Equal(t, cfg.Username, pc.User)
			assert.Equal(t, cfg.Password, pc.Password)
			assert.Equal(t, cfg.Database, pc.Database)
		})
	}
}

// Config passes these through unjudged, which is safe only because pgx refuses every one (#1551).
func TestPgxRejectsConnectionStringsTheConfigScannerCannotTokenize(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", home+"/pg_service.conf")
	t.Setenv("PGPASSFILE", home+"/pgpass")

	for _, dsn := range testutil.UntokenizablePostgresDSNs {
		_, err := pgconn.ParseConfig(dsn)
		require.Error(t, err, "%q", dsn)
		assert.Contains(t, err.Error(), "failed to parse as ", "%q", dsn)
	}
}

// TestPgxResolvesSameHostAsConfigScanner uses pgx's own parser as the oracle for
// testutil.PostgresDSNHostCases, the fixture config's scanner unit test shares: a pgx
// bump that changes host resolution fails here before it can silently desync the mirror
// the [C65.2] connectionstring rules depend on (gaborage/go-bricks#1551).
func TestPgxResolvesSameHostAsConfigScanner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", home+"/pg_service.conf")
	t.Setenv("PGPASSFILE", home+"/pgpass")

	for _, c := range testutil.PostgresDSNHostCases {
		t.Run(c.Name, func(t *testing.T) {
			pc, err := pgconn.ParseConfig(c.DSN)
			require.NoError(t, err)
			assert.Equal(t, c.Host, pc.Host)
		})
	}
}

func hermeticPgxEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", home+"/pg_service.conf")
	t.Setenv("PGPASSFILE", home+"/pgpass")
	t.Setenv("PGHOST", "")
	for _, k := range []string{"PGSSLMODE", "PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY", "PGSSLNEGOTIATION"} {
		t.Setenv(k, "")
	}
	testutil.UnsetEnv(t, testutil.EnvPGSSLCertMode)
}

// TestPgxTLSConfigAgreesWithConfigTLSEnvFixtures uses pgx as the oracle for
// testutil.PostgresSSLEnvTLSCases: every fixture the config seam refuses is a
// unix-socket dial whose TLSConfig is nil, and every TCP-host fixture that
// carries a claim pgx honors has a non-nil TLSConfig (gaborage/go-bricks#1632).
func TestPgxTLSConfigAgreesWithConfigTLSEnvFixtures(t *testing.T) {
	hermeticPgxEnv(t)

	for _, c := range testutil.PostgresSSLEnvTLSCases {
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			pc, err := pgconn.ParseConfig(c.DSN)
			require.NoError(t, err)
			if c.Refuse {
				assert.Nil(t, pc.TLSConfig)
				return
			}
			if c.WantPgxTLS {
				assert.NotNil(t, pc.TLSConfig)
			}
		})
	}
}

// TestPgxAgreesWithConfigSSLCertModeFixtures uses pgx as the oracle for
// testutil.PostgresSSLCertModeCases: every invalid value the config seam refuses fails pgx's
// parse, every refused disable parses although its certificate files do not exist, so pgx skips
// the pair, and an accepted row fails on those files exactly where it names a certificate
// (gaborage/go-bricks#2310). pgx v5.13.0 keeps a file-backed certificate out of
// TLSConfig.Certificates, so the parse is the observation.
func TestPgxAgreesWithConfigSSLCertModeFixtures(t *testing.T) {
	hermeticPgxEnv(t)

	// Accepted rows that name a client certificate: pgx reads the pair, and the files are absent.
	loadsCert := map[string]bool{
		"dsn_allow_shadows_pgsslcertmode_disable": true,
		"dsn_require_with_cert":                   true,
		"pgsslcertmode_allow_with_cert":           true,
		"unset_with_cert":                         true,
		"keyword_repeated_last_allow_with_cert":   true,
		"uri_repeated_last_allow_with_cert":       true,
	}
	seen := 0
	for _, c := range testutil.PostgresSSLCertModeCases {
		if loadsCert[c.Name] {
			seen++
		}
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			pc, err := pgconn.ParseConfig(c.DSN)
			switch {
			case c.Invalid:
				require.ErrorContains(t, err, "invalid sslcertmode")
			case c.RefusedBy != "":
				require.NoError(t, err, "pgx must skip the absent certificate pair under disable")
				assert.Equal(t, "disable", pc.SSLCertMode)
				require.NotNil(t, pc.TLSConfig)
			case loadsCert[c.Name]:
				require.ErrorIs(t, err, fs.ErrNotExist, "pgx must read the certificate pair")
			default:
				require.NoError(t, err)
			}
		})
	}
	assert.Equal(t, len(loadsCert), seen, "every loadsCert name must be a table row")
}

// TestPgxSkipsTypedFieldClientCertUnderPGSSLCertModeDisable is the typed-field arm's oracle:
// the framework-built DSN names no sslcertmode, so PGSSLCERTMODE=disable reaches pgx, which
// then loads none of database.tls.cert/key, while allow makes it read them (#2310).
func TestPgxSkipsTypedFieldClientCertUnderPGSSLCertModeDisable(t *testing.T) {
	hermeticPgxEnv(t)
	cfg := &config.DatabaseConfig{
		Host: "db.example.com", Port: 5432, Username: "u", Database: "d",
		TLS: config.TLSConfig{Mode: "require", CertFile: "/nonexistent/client.crt", KeyFile: "/nonexistent/client.key"},
	}
	dsn := buildPostgresDSN(cfg)
	assert.NotContains(t, dsn, "sslcertmode")

	t.Setenv(testutil.EnvPGSSLCertMode, "disable")
	pc, err := pgconn.ParseConfig(dsn)
	require.NoError(t, err)
	require.NotNil(t, pc.TLSConfig)
	assert.Empty(t, pc.TLSConfig.Certificates)

	t.Setenv(testutil.EnvPGSSLCertMode, "allow")
	_, err = pgconn.ParseConfig(dsn)
	require.ErrorContains(t, err, "unable to read")
}

// TestPgxLoadsEnvClientCertForTypedFieldDSN uses pgx as the oracle for
// testutil.PostgresTypedEnvCertCases (#2376): the typed-field DSN with no database.tls.cert/key
// leaves PGSSLCERT/PGSSLKEY to pgx, which reads them exactly on the rows config refuses under
// PGSSLCERTMODE=disable (a lone one fails the parse), and skips them under disable.
func TestPgxLoadsEnvClientCertForTypedFieldDSN(t *testing.T) {
	certFile, keyFile := writeClientCertPair(t)
	for _, c := range testutil.PostgresTypedEnvCertCases {
		t.Run(c.Name, func(t *testing.T) { assertPgxTypedEnvCertCase(t, c, certFile, keyFile) })
	}
	// Config does not read PGSSLMODE, so it refuses this shape although pgx loads nothing here.
	t.Run("unset_mode_under_pgsslmode_disable_loads_nothing", func(t *testing.T) {
		hermeticPgxEnv(t)
		t.Setenv("PGSSLMODE", "disable")
		t.Setenv(testutil.EnvPGSSLCertMode, "allow")
		dsn := buildPostgresDSN(&config.DatabaseConfig{Host: "db.example.com", Port: 5432, Username: "u", Database: "d"})
		assert.False(t, pgxReadsEnvClientCert(t, dsn))
	})
}

func assertPgxTypedEnvCertCase(t *testing.T, c testutil.PostgresTypedEnvCertCase, certFile, keyFile string) {
	t.Helper()
	hermeticPgxEnv(t)
	if c.Cert {
		t.Setenv(envPGSSLCert, certFile)
	}
	if c.Key {
		t.Setenv(envPGSSLKey, keyFile)
	}
	if c.RootCert != "" {
		t.Setenv("PGSSLROOTCERT", c.RootCert)
	}
	dsn := buildPostgresDSN(&config.DatabaseConfig{
		Host: c.Host, Port: 5432, Username: "u", Database: "d", TLS: config.TLSConfig{Mode: c.Mode},
	})
	require.NotContains(t, dsn, "sslcert")
	require.NotContains(t, dsn, "sslrootcert")

	t.Setenv(testutil.EnvPGSSLCertMode, "allow")
	_, err := pgconn.ParseConfig(dsn)
	if c.Refused && c.Cert != c.Key {
		require.ErrorContains(t, err, `both "sslcert" and "sslkey" are required`)
	} else {
		require.NoError(t, err)
	}
	t.Setenv(testutil.EnvPGSSLCertMode, "disable")
	_, err = pgconn.ParseConfig(dsn)
	require.NoError(t, err)

	if c.Cert && c.Key {
		t.Setenv(testutil.EnvPGSSLCertMode, "allow")
		assert.Equal(t, c.Refused, pgxReadsEnvClientCert(t, dsn), "allow")
		t.Setenv(testutil.EnvPGSSLCertMode, "disable")
		assert.False(t, pgxReadsEnvClientCert(t, dsn), "disable")
	}
}

const (
	envPGSSLCert = "PGSSLCERT"
	envPGSSLKey  = "PGSSLKEY"
)

// pgxReadsEnvClientCert reports whether pgx reads PGSSLCERT/PGSSLKEY for dsn: it points both at
// a file that is not a certificate, which fails the parse exactly where pgx loads the pair. pgx
// v5.13.0 keeps a file-backed certificate out of TLSConfig.Certificates, so the parse is the oracle.
func pgxReadsEnvClientCert(t *testing.T, dsn string) bool {
	t.Helper()
	notACert := filepath.Join(t.TempDir(), "not-a-cert.pem")
	require.NoError(t, os.WriteFile(notACert, []byte("not a certificate"), 0o600))
	t.Setenv(envPGSSLCert, notACert)
	t.Setenv(envPGSSLKey, notACert)
	_, err := pgconn.ParseConfig(dsn)
	return err != nil
}

// writeClientCertPair writes a throwaway self-signed certificate and its key to t.TempDir().
func writeClientCertPair(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	certPEM, keyPEM := gbtesting.SelfSignedCertKeyPEM(t)
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	return certFile, keyFile
}

// TestPgxResolvesServiceHostOverPGHOST uses pgx as the oracle for
// testutil.PostgresServiceCases: a service's socket host wins over a TCP PGHOST and dials
// with TLSConfig nil, which is why the config seam refuses service indirection
// (gaborage/go-bricks#1644).
func TestPgxResolvesServiceHostOverPGHOST(t *testing.T) {
	hermeticPgxEnv(t)
	require.NoError(t, os.WriteFile(os.Getenv("PGSERVICEFILE"), []byte(testutil.PostgresServiceFileBody), 0o600))

	for _, c := range testutil.PostgresServiceCases {
		t.Run(c.Name, func(t *testing.T) {
			testutil.SetEnv(t, c.Env)
			pc, err := pgconn.ParseConfig(c.DSN)
			if c.PgxHost == "" {
				require.ErrorContains(t, err, "failed to read service")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.PgxHost, pc.Host)
			if c.RefusedBy == "" {
				assert.EqualValues(t, 5432, pc.Port, "pgx must not have read the service")
				return
			}
			assert.EqualValues(t, testutil.PostgresServicePort, pc.Port, "the service fills what the DSN leaves unset")
			if c.PgxHost == testutil.PostgresServiceHost {
				network, _ := pgconn.NetworkAddress(pc.Host, pc.Port)
				assert.Equal(t, "unix", network)
				assert.Nil(t, pc.TLSConfig)
			}
		})
	}
}

// TestPgxRanksAServiceAboveTheTypedFieldsEnvironment uses pgx as the oracle for why config
// refuses typed fields under PGSERVICE (#2393): the service section outranks what go-bricks
// judged, so the client certificate is dropped, or TLS is.
func TestPgxRanksAServiceAboveTheTypedFieldsEnvironment(t *testing.T) {
	parse := func(t *testing.T, c testutil.PostgresTypedServiceCase, service string) (*pgconn.Config, error) {
		t.Helper()
		hermeticPgxEnv(t)
		require.NoError(t, os.WriteFile(os.Getenv("PGSERVICEFILE"),
			[]byte(c.ServiceFileBody(testutil.PostgresTypedServiceName)), 0o600))
		testutil.SetEnv(t, c.Env)
		t.Setenv("PGSERVICE", service)
		cfg := &config.DatabaseConfig{Host: "db.example.com", Port: 5432, Username: "u", Database: "d", TLS: config.TLSConfig{Mode: c.Mode}}
		if c.Cert {
			cfg.TLS.CertFile, cfg.TLS.KeyFile = "/nonexistent/client.crt", "/nonexistent/client.key"
		}
		return pgconn.ParseConfig(buildPostgresDSN(cfg))
	}

	t.Run(testutil.PostgresTypedServiceDropsCert.Name, func(t *testing.T) {
		_, err := parse(t, testutil.PostgresTypedServiceDropsCert, "")
		require.ErrorIs(t, err, fs.ErrNotExist, "without the service pgx reads the configured pair")

		pc, err := parse(t, testutil.PostgresTypedServiceDropsCert, testutil.PostgresTypedServiceName)
		require.NoError(t, err, "under the service pgx skips the absent pair")
		assert.Equal(t, "disable", pc.SSLCertMode)
		assert.NotNil(t, pc.TLSConfig)
	})
	t.Run(testutil.PostgresTypedServiceDropsTLS.Name, func(t *testing.T) {
		pc, err := parse(t, testutil.PostgresTypedServiceDropsTLS, "")
		require.NoError(t, err)
		assert.NotNil(t, pc.TLSConfig, "without the service PGSSLMODE applies")

		pc, err = parse(t, testutil.PostgresTypedServiceDropsTLS, testutil.PostgresTypedServiceName)
		require.NoError(t, err)
		assert.Nil(t, pc.TLSConfig, "the service's sslmode outranks PGSSLMODE")
	})
}

// TestPgxSkipsTheDefaultCertificatePairUnderDisable uses pgx as the oracle for the shape config
// accepts (#2393): with only the default ~/.postgresql pair present, sslcertmode=disable makes
// pgx read none of it, on the typed fields' DSN and on a connection string.
func TestPgxSkipsTheDefaultCertificatePairUnderDisable(t *testing.T) {
	typed := buildPostgresDSN(&config.DatabaseConfig{
		Host: "db.example.com", Port: 5432, Username: "u", Database: "d", TLS: config.TLSConfig{Mode: "require"},
	})
	for name, dsn := range map[string]string{"typed": typed, "connectionstring": "host=db.example.com user=u sslmode=require"} {
		t.Run(name, func(t *testing.T) {
			hermeticPgxEnv(t)
			testutil.WriteDefaultPostgresCertPair(t)
			_, err := pgconn.ParseConfig(dsn)
			require.Error(t, err, "the premise: pgx reads the default pair, which is no certificate")

			t.Setenv(testutil.EnvPGSSLCertMode, "disable")
			pc, err := pgconn.ParseConfig(dsn)
			require.NoError(t, err)
			require.NotNil(t, pc.TLSConfig)
			assert.Empty(t, pc.TLSConfig.Certificates)
			assert.Nil(t, pc.TLSConfig.GetClientCertificate)
		})
	}
}

func TestConnectionNewConnectionSuccess(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(*pgx.ConnConfig) *sql.DB { return db }
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "stubuser",
		Password: "stubpass",
		Database: "stubdb",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 5,
			},
			Idle: config.PoolIdleConfig{
				Connections: 2,
				Time:        15 * time.Second,
			},
			Lifetime: config.LifetimeConfig{
				Max: 30 * time.Second,
			},
		},
	}

	log := dbtestlog.NewTestLogger()

	conn, err := NewConnection(cfg, log)
	require.NoError(t, err)
	require.NotNil(t, conn)

	mock.ExpectClose()
	require.NoError(t, conn.Close())
}

func TestConnectionInjectsTimezoneRuntimeParam(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	var captured *pgx.ConnConfig
	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(c *pgx.ConnConfig) *sql.DB {
		captured = c
		return db
	}
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "user",
		Password: "pass",
		Database: "db",
		Timezone: "Asia/Tokyo",
		Pool: config.PoolConfig{
			Max:      config.PoolMaxConfig{Connections: 5},
			Idle:     config.PoolIdleConfig{Connections: 2, Time: 15 * time.Second},
			Lifetime: config.LifetimeConfig{Max: 30 * time.Second},
		},
	}

	mock.ExpectClose()
	conn, err := NewConnection(cfg, dbtestlog.NewTestLogger())
	require.NoError(t, err)
	require.NotNil(t, conn)
	require.NotNil(t, captured)

	assert.Equal(t, "Asia/Tokyo", captured.RuntimeParams["timezone"],
		"pgx RuntimeParams must carry the configured timezone so every new connection inherits it")

	require.NoError(t, conn.Close())
}

func TestConnectionSkipsTimezoneOnDashSentinel(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	var captured *pgx.ConnConfig
	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(c *pgx.ConnConfig) *sql.DB {
		captured = c
		return db
	}
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "user",
		Password: "pass",
		Database: "db",
		Timezone: "-", // explicit opt-out
		Pool: config.PoolConfig{
			Max:      config.PoolMaxConfig{Connections: 5},
			Idle:     config.PoolIdleConfig{Connections: 2, Time: 15 * time.Second},
			Lifetime: config.LifetimeConfig{Max: 30 * time.Second},
		},
	}

	mock.ExpectClose()
	conn, err := NewConnection(cfg, dbtestlog.NewTestLogger())
	require.NoError(t, err)
	require.NotNil(t, conn)
	require.NotNil(t, captured)

	_, present := captured.RuntimeParams["timezone"]
	assert.False(t, present, "RuntimeParams must NOT carry timezone when opted out via '-'")

	require.NoError(t, conn.Close())
}

func TestConnectionTimezoneOverridesDSNValue(t *testing.T) {
	// When the user sets timezone in both the connection string AND cfg.Timezone,
	// cfg.Timezone wins (config is the declared source of truth).
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	var captured *pgx.ConnConfig
	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(c *pgx.ConnConfig) *sql.DB {
		captured = c
		return db
	}
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		ConnectionString: "host=localhost port=5432 dbname=db user=u password=p options='-c timezone=America/New_York'",
		Timezone:         "UTC",
		Pool: config.PoolConfig{
			Max:      config.PoolMaxConfig{Connections: 5},
			Idle:     config.PoolIdleConfig{Connections: 2, Time: 15 * time.Second},
			Lifetime: config.LifetimeConfig{Max: 30 * time.Second},
		},
	}

	mock.ExpectClose()
	conn, err := NewConnection(cfg, dbtestlog.NewTestLogger())
	require.NoError(t, err)
	require.NotNil(t, conn)
	require.NotNil(t, captured)

	assert.Equal(t, "UTC", captured.RuntimeParams["timezone"],
		"cfg.Timezone must override any timezone embedded in the connection string")

	require.NoError(t, conn.Close())
}

func TestConnectionNewConnectionInvalidConfig(t *testing.T) {
	// Test with invalid configuration that causes parsing to fail
	cfg := &config.DatabaseConfig{
		ConnectionString: "invalid-connection-string-format",
	}

	log := dbtestlog.NewTestLogger()

	_, err := NewConnection(cfg, log)

	// Should fail at config parsing stage
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse PostgreSQL config")
}

func TestConnectionNewConnectionParseErrorOmitsConnectionStringPassword(t *testing.T) {
	const password = `zqxvw'plinth marmalade`
	cfg := &config.DatabaseConfig{
		ConnectionString: `host=zqxvwhost port=notanumber user=zqxvwuser password='zqxvw\'plinth marmalade' dbname=zqxvwdb`,
	}

	// Premise, so the NotContains below cannot pass vacuously.
	require.Contains(t, cfg.ConnectionString, "marmalade")

	_, err := NewConnection(cfg, dbtestlog.NewTestLogger())

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "marmalade", "password fragment leaked into the startup error")
	assert.NotContains(t, err.Error(), password)
	assert.Contains(t, err.Error(), "failed to parse PostgreSQL config")
}

func TestConnectionNewConnectionParseErrorOmitsBuiltDSNPassword(t *testing.T) {
	const password = `zqxvw'plinth marmalade`
	cfg := &config.DatabaseConfig{
		Host: "zqxvwhost", Port: 5432, Username: "zqxvwuser",
		Password: password, Database: "zqxvwdb",
	}
	cfg.TLS.Mode = "zqxvwbogusmode"

	// Non-vacuity: prove the value really is in the DSN handed to pgx.
	require.Contains(t, buildPostgresDSN(cfg), "marmalade")

	_, err := NewConnection(cfg, dbtestlog.NewTestLogger())

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "marmalade", "password fragment leaked into the startup error")
	assert.NotContains(t, err.Error(), password)
}

func TestConnectionNewConnectionParseErrorPreservesChain(t *testing.T) {
	cfg := &config.DatabaseConfig{
		ConnectionString: `host=zqxvwhost port=notanumber user=zqxvwuser password='zqxvw\'plinth marmalade' dbname=zqxvwdb`,
	}

	_, err := NewConnection(cfg, dbtestlog.NewTestLogger())

	require.Error(t, err)
	var pgErr *pgconn.ParseConfigError
	require.ErrorAs(t, err, &pgErr, "pgx error must stay reachable via errors.As")
}

func TestStatementQueryAndQueryRow(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	mock.ExpectPrepare(regexp.QuoteMeta("SELECT id FROM widgets WHERE active = $1")).
		ExpectQuery().
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))

	stmt, err := db.PrepareContext(ctx, "SELECT id FROM widgets WHERE active = $1")
	require.NoError(t, err)
	ps := wrapper.NewStatement(stmt)

	func() {
		rows, qerr := ps.Query(ctx, true)
		require.NoError(t, qerr)
		defer rows.Close()
		require.True(t, rows.Next())
	}()
	require.NoError(t, ps.Close())

	mock.ExpectPrepare(regexp.QuoteMeta("SELECT name FROM widgets WHERE id = $1")).
		ExpectQuery().
		WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("gizmo"))

	stmtRow, err := db.PrepareContext(ctx, "SELECT name FROM widgets WHERE id = $1")
	require.NoError(t, err)
	psRow := wrapper.NewStatement(stmtRow)

	row := psRow.QueryRow(ctx, 7)
	var name string
	require.NoError(t, row.Scan(&name))
	assert.Equal(t, "gizmo", name)
	require.NoError(t, psRow.Close())
}

func TestTransactionQueryPrepareAndExec(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	mock.ExpectBegin()
	nativeTx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer nativeTx.Rollback() // No-op after commit
	trx := wrapper.NewTransaction(nativeTx)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM parts WHERE sku = $1")).
		WithArgs("A-1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))

	func() {
		resultRows, qerr := trx.Query(ctx, "SELECT id FROM parts WHERE sku = $1", "A-1")
		require.NoError(t, qerr)
		defer resultRows.Close()
	}()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT name FROM parts WHERE id = $1")).
		WithArgs(9).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("widget"))

	row := trx.QueryRow(ctx, "SELECT name FROM parts WHERE id = $1", 9)
	var partName string
	require.NoError(t, row.Scan(&partName))
	assert.Equal(t, "widget", partName)

	mock.ExpectExec(regexp.QuoteMeta("UPDATE parts SET name = $1 WHERE id = $2")).
		WithArgs("updated", 9).
		WillReturnResult(sqlmock.NewResult(0, 1))

	_, err = trx.Exec(ctx, "UPDATE parts SET name = $1 WHERE id = $2", "updated", 9)
	require.NoError(t, err)

	mock.ExpectPrepare(regexp.QuoteMeta(insertPartsClause))
	mock.ExpectExec(regexp.QuoteMeta(insertPartsClause)).
		WithArgs(10, "new").
		WillReturnResult(sqlmock.NewResult(1, 1))

	stmt, err := trx.Prepare(ctx, insertPartsClause)
	require.NoError(t, err)
	_, err = stmt.Exec(ctx, 10, "new")
	require.NoError(t, err)
	require.NoError(t, stmt.Close())

	mock.ExpectCommit()
	require.NoError(t, trx.Commit(context.Background()))
}

func TestTransactionPrepareError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectBegin()
	nativeTx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	defer nativeTx.Rollback() // Called after explicit rollback below (no-op)
	trx := wrapper.NewTransaction(nativeTx)

	prepareErr := errors.New("prepare failed")
	mock.ExpectPrepare(regexp.QuoteMeta("INSERT INTO fail(id) VALUES ($1)")).
		WillReturnError(prepareErr)

	stmt, err := trx.Prepare(context.Background(), "INSERT INTO fail(id) VALUES ($1)")
	assert.Nil(t, stmt)
	mock.ExpectRollback()
	require.NoError(t, trx.Rollback(context.Background()))
	require.ErrorIs(t, err, prepareErr)
}

func TestConnectionCreateMigrationTable(t *testing.T) {
	db, mock, c := setupMockConnection(t)
	defer db.Close()

	ctx := context.Background()

	// Mock the CREATE TABLE execution
	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS flyway_schema_history`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`CREATE INDEX IF NOT EXISTS flyway_schema_history_s_idx ON flyway_schema_history \(success\);`).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := c.CreateMigrationTable(ctx)
	assert.NoError(t, err)

	// Verify all expectations were met
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestConnectionQueryOperationsErrorHandling(t *testing.T) {
	db, mock, c := setupMockConnection(t)
	defer db.Close()

	ctx := context.Background()

	// Test Query error
	mock.ExpectQuery("SELECT").WillReturnError(sql.ErrConnDone)
	rows, err := c.Query(ctx, "SELECT * FROM test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sql: connection is already closed")
	assert.Nil(t, rows)

	// Test QueryRow (doesn't return error, but we can test it executes)
	countRows := sqlmock.NewRows([]string{"count"}).AddRow(42)
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows)
	row := c.QueryRow(ctx, "SELECT COUNT(*) FROM test")
	assert.NotNil(t, row)
	var total int
	require.NoError(t, row.Scan(&total))
	assert.Equal(t, 42, total)

	// Test Prepare error
	mock.ExpectPrepare("INVALID SQL").WillReturnError(sql.ErrTxDone)
	_, err = c.Prepare(ctx, "INVALID SQL")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sql: transaction has already been committed or rolled back")

	// Verify all expectations were met
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestConnectionTransactionOperationsErrorHandling(t *testing.T) {
	db, mock, c := setupMockConnection(t)
	defer db.Close()

	ctx := context.Background()

	// Test Begin error
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	tx, err := c.Begin(ctx)
	if tx != nil {
		defer tx.Rollback(ctx) // Safety: should never execute since Begin is expected to fail
	}
	assert.Error(t, err) //nolint:testifylint // independent scenario follows in same test

	// Test BeginTx error
	mock.ExpectBegin().WillReturnError(sql.ErrTxDone)
	txOpts, err := c.BeginTx(ctx, &sql.TxOptions{})
	if txOpts != nil {
		defer txOpts.Rollback(ctx) // Safety: should never execute since BeginTx is expected to fail
	}
	assert.Error(t, err) //nolint:testifylint // independent scenario follows in same test

	// Test successful Prepare error in statement
	mock.ExpectPrepare("SELECT").WillReturnError(sql.ErrConnDone)
	_, err = c.Prepare(ctx, "SELECT * FROM test")
	require.Error(t, err)

	// Verify all expectations were met
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// TCP Keep-Alive Tests
// =============================================================================

func TestMakeKeepAliveDialer(t *testing.T) {
	log := dbtestlog.NewTestLogger()

	t.Run("createDialerWithValidConfig", func(t *testing.T) {
		cfg := config.PoolKeepAliveConfig{
			Enabled:  boolPtr(true),
			Interval: 60 * time.Second,
		}

		dialer := makeKeepAliveDialer(cfg, log)
		assert.NotNil(t, dialer, "dialer function should not be nil")
	})

	t.Run("createDialerWithZeroInterval", func(t *testing.T) {
		cfg := config.PoolKeepAliveConfig{
			Enabled:  boolPtr(true),
			Interval: 0,
		}

		dialer := makeKeepAliveDialer(cfg, log)
		assert.NotNil(t, dialer, "dialer function should not be nil even with zero interval")
	})
}

func TestNewConnectionWithKeepAliveEnabled(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	// Capture the pgx.ConnConfig to verify DialFunc is wired
	var capturedCfg *pgx.ConnConfig

	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(cfg *pgx.ConnConfig) *sql.DB {
		capturedCfg = cfg
		return db
	}
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "testuser",
		Password: "testpass",
		Database: "testdb",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{Connections: 5},
			Idle: config.PoolIdleConfig{
				Connections: 2,
				Time:        4 * time.Minute,
			},
			Lifetime: config.LifetimeConfig{Max: 30 * time.Minute},
			KeepAlive: config.PoolKeepAliveConfig{
				Enabled:  boolPtr(true),
				Interval: 60 * time.Second,
			},
		},
	}

	log := dbtestlog.NewTestLogger()
	conn, err := NewConnection(cfg, log)
	require.NoError(t, err)
	require.NotNil(t, conn)

	// Verify DialFunc was wired when keep-alive is enabled
	require.NotNil(t, capturedCfg, "pgx.ConnConfig should have been captured")
	assert.NotNil(t, capturedCfg.DialFunc, "DialFunc should be set when keep-alive is enabled")

	mock.ExpectClose()
	require.NoError(t, conn.Close())
}

func TestNewConnectionWithKeepAliveDisabled(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })

	// Get the default pgx DialFunc for comparison (pgx.ParseConfig sets a default dialer)
	defaultPgxCfg, err := pgx.ParseConfig("host=localhost dbname=testdb")
	require.NoError(t, err)
	defaultDialFunc := defaultPgxCfg.DialFunc

	// Capture the pgx.ConnConfig to verify DialFunc was NOT modified
	var capturedCfg *pgx.ConnConfig

	originalOpen := openPostgresDB
	originalPing := pingPostgresDB
	openPostgresDB = func(cfg *pgx.ConnConfig) *sql.DB {
		capturedCfg = cfg
		return db
	}
	pingPostgresDB = func(context.Context, *sql.DB) error { return nil }
	t.Cleanup(func() {
		openPostgresDB = originalOpen
		pingPostgresDB = originalPing
	})

	cfg := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		Username: "testuser",
		Password: "testpass",
		Database: "testdb",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{Connections: 5},
			Idle: config.PoolIdleConfig{
				Connections: 2,
				Time:        4 * time.Minute,
			},
			Lifetime: config.LifetimeConfig{Max: 30 * time.Minute},
			KeepAlive: config.PoolKeepAliveConfig{
				Enabled:  boolPtr(false), // Explicitly disabled
				Interval: 60 * time.Second,
			},
		},
	}

	log := dbtestlog.NewTestLogger()
	conn, err := NewConnection(cfg, log)
	require.NoError(t, err)
	require.NotNil(t, conn)

	// Verify DialFunc was NOT modified when keep-alive is disabled
	// pgx.ParseConfig sets a default dialer, so we compare to pgx's default rather than nil
	require.NotNil(t, capturedCfg, "pgx.ConnConfig should have been captured")

	// When keep-alive is disabled, the DialFunc should be pgx's default (not our custom dialer)
	// We can only compare function pointers to nil in Go, so we verify the pointer value
	// matches what pgx.ParseConfig returns by default
	capturedDialFuncPtr := reflect.ValueOf(capturedCfg.DialFunc).Pointer()
	defaultDialFuncPtr := reflect.ValueOf(defaultDialFunc).Pointer()
	assert.Equal(t, defaultDialFuncPtr, capturedDialFuncPtr,
		"DialFunc should be pgx's default when keep-alive is disabled")

	mock.ExpectClose()
	require.NoError(t, conn.Close())
}

// =============================================================================
// quoteDSN Tests
// =============================================================================

func TestQuoteDSN(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		// Empty string should return ''
		{
			name:     "empty string",
			input:    "",
			expected: "''",
		},

		// Simple alphanumeric values should not be quoted
		{
			name:     "simple alphanumeric",
			input:    "user123",
			expected: "user123",
		},
		{
			name:     "alphanumeric with underscore",
			input:    "my_user",
			expected: "my_user",
		},
		{
			name:     "alphanumeric with dash",
			input:    "test-user",
			expected: "test-user",
		},
		{
			name:     "alphanumeric with dot",
			input:    "user.name",
			expected: "user.name",
		},
		{
			name:     "all allowed characters",
			input:    "abcXYZ123._-",
			expected: "abcXYZ123._-",
		},

		// Values with spaces need quoting
		{
			name:     "value with space",
			input:    "my user",
			expected: "'my user'",
		},
		{
			name:     "value with multiple spaces",
			input:    "user with spaces",
			expected: "'user with spaces'",
		},

		// Values with special characters need quoting
		{
			name:     "value with at symbol",
			input:    "user@domain.com",
			expected: "'user@domain.com'",
		},
		{
			name:     "value with colon",
			input:    "user:password",
			expected: "'user:password'",
		},
		{
			name:     "value with slash",
			input:    "path/to/database",
			expected: "'path/to/database'",
		},
		{
			name:     "value with equals",
			input:    "key=value",
			expected: "'key=value'",
		},
		{
			name:     "value with semicolon",
			input:    "param;value",
			expected: "'param;value'",
		},

		// Values with backslashes need escaping
		{
			name:     "value with single backslash",
			input:    "path\\to\\database",
			expected: "'path\\\\to\\\\database'",
		},
		{
			name:     "value with double backslash",
			input:    "path\\\\server",
			expected: "'path\\\\\\\\server'",
		},

		// Values with single quotes need escaping
		{
			name:     "value with single quote",
			input:    "user's data",
			expected: "'user\\'s data'",
		},
		{
			name:     "value with multiple single quotes",
			input:    "it's a 'test'",
			expected: "'it\\'s a \\'test\\''",
		},

		// Values with both backslashes and single quotes
		{
			name:     "value with backslash and quote",
			input:    "path\\user's folder",
			expected: "'path\\\\user\\'s folder'",
		},

		// Complex real-world examples
		{
			name:     "complex password with special chars",
			input:    "P@ssw0rd!#$",
			expected: "'P@ssw0rd!#$'",
		},
		{
			name:     "windows path with spaces",
			input:    "C:\\Program Files\\PostgreSQL",
			expected: "'C:\\\\Program Files\\\\PostgreSQL'",
		},
		{
			name:     "database name with hyphens",
			input:    "my-app-database",
			expected: "my-app-database",
		},
		{
			name:     "complex connection string part",
			input:    "host=localhost port=5432",
			expected: "'host=localhost port=5432'",
		},

		// Edge cases
		{
			name:     "only spaces",
			input:    "   ",
			expected: "'   '",
		},
		{
			name:     "only special characters",
			input:    "@#$%^&*()",
			expected: "'@#$%^&*()'",
		},
		{
			name:     "single character needing quote",
			input:    "@",
			expected: "'@'",
		},
		{
			name:     "single character not needing quote",
			input:    "a",
			expected: "a",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := quoteDSN(tt.input)
			assert.Equal(t, tt.expected, result, "quoteDSN(%q) = %q, want %q", tt.input, result, tt.expected)
		})
	}
}

// =============================================================================
// Edge Case Coverage Tests
// =============================================================================

// TestConnectionStatsWithNilConfig tests Stats() when config is nil
// This covers the else branch at connection.go line 308 where config is not available.
// Coverage target: Stats() nil config branch
func TestConnectionStatsWithNilConfig(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Create connection with nil config
	c := &Connection{
		Connection: &wrapper.Connection{
			DB:     db,
			Logger: dbtestlog.NewDisabledTestLogger(),
			Config: nil, // Explicitly nil config
			Name:   "PostgreSQL",
		},
	}

	stats, err := c.Stats()
	require.NoError(t, err, "Stats() should succeed with nil config")
	assert.NotNil(t, stats, "Stats should not be nil")

	// Verify basic stats keys are present
	assert.Contains(t, stats, "max_open_connections")
	assert.Contains(t, stats, "open_connections")
	assert.Contains(t, stats, "in_use")
	assert.Contains(t, stats, "idle")

	// max_idle_connections should NOT be present when config is nil
	assert.NotContains(t, stats, "max_idle_connections",
		"max_idle_connections should not be present when config is nil")
}

// TestConnectionCloseWithNilMetricsCleanup tests Close() when metricsCleanup is nil
// This covers the else branch at connection.go line 320 where metricsCleanup is nil.
// Coverage target: Close() nil metricsCleanup branch
func TestConnectionCloseWithNilMetricsCleanup(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	mock.ExpectClose()

	// Create connection with nil MetricsCleanup
	c := &Connection{
		Connection: &wrapper.Connection{
			DB:             db,
			Logger:         dbtestlog.NewDisabledTestLogger(),
			MetricsCleanup: nil, // Explicitly nil - no metrics registered
			Name:           "PostgreSQL",
		},
	}

	err = c.Close()
	require.NoError(t, err, "Close() should succeed with nil metricsCleanup")

	// Verify all expectations were met
	err = mock.ExpectationsWereMet()
	assert.NoError(t, err, "All mock expectations should be met")
}
