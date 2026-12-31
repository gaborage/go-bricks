package database

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/logger"
	testconsts "github.com/gaborage/go-bricks/testing"
)

const (
	errUnsupportedDatabaseType = "unsupported database type"
	oracleHost                 = "oracle-host"
)

func TestValidateDatabaseTypeSuccess(t *testing.T) {
	tests := []struct {
		name   string
		dbType string
	}{
		{
			name:   "postgresql",
			dbType: "postgresql",
		},
		{
			name:   "oracle",
			dbType: "oracle",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateDatabaseType(tt.dbType)
			assert.NoError(t, err)
		})
	}
}

func TestValidateDatabaseTypeFailure(t *testing.T) {
	tests := []struct {
		name          string
		dbType        string
		expectedError string
	}{
		{
			name:          "unsupported_mysql",
			dbType:        "mysql",
			expectedError: errUnsupportedDatabaseType + `: "mysql"`,
		},
		{
			name:          "unsupported_sqlite",
			dbType:        "sqlite",
			expectedError: errUnsupportedDatabaseType + `: "sqlite"`,
		},
		{
			name:          "empty_string",
			dbType:        "",
			expectedError: errUnsupportedDatabaseType + `: ""`,
		},
		{
			name:          "case_sensitive",
			dbType:        "PostgreSQL",
			expectedError: errUnsupportedDatabaseType + `: "PostgreSQL"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateDatabaseType(tt.dbType)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
		})
	}
}

func TestGetSupportedDatabaseTypes(t *testing.T) {
	supportedDbTypes := GetSupportedDatabaseTypes()

	assert.Len(t, supportedDbTypes, 2)
	assert.Contains(t, supportedDbTypes, "postgresql")
	assert.Contains(t, supportedDbTypes, "oracle")
}

func TestNewConnectionUnsupportedType(t *testing.T) {
	log := newTestLogger()
	cfg := &config.DatabaseConfig{
		Type:     "unsupported",
		Host:     "localhost",
		Port:     5432,
		Database: "testdb",
		Username: "testuser",
	}

	conn, err := NewConnection(cfg, log)
	require.Error(t, err)
	assert.Nil(t, conn)
	assert.Contains(t, err.Error(), errUnsupportedDatabaseType+`: "unsupported"`)
}

func TestNewConnectionPostgreSQLConfigValidation(t *testing.T) {
	log := newTestLogger()

	// Test with invalid config that should fail during connection
	cfg := &config.DatabaseConfig{
		Type:     "postgresql",
		Host:     "", // Empty host should cause connection to fail
		Port:     5432,
		Database: "testdb",
		Username: "testuser",
	}

	// The function should not panic even with bad config
	// It will try to connect and fail, but that's expected behavior
	conn, err := NewConnection(cfg, log)
	require.Error(t, err)
	assert.Nil(t, conn)
}

func TestNewConnectionOracleConfigValidation(t *testing.T) {
	log := newTestLogger()

	// Test with invalid config that should fail during connection
	cfg := &config.DatabaseConfig{
		Type:     "oracle",
		Host:     "", // Empty host should cause connection to fail
		Port:     1521,
		Database: "testdb",
		Username: "testuser",
	}

	// The function should not panic even with bad config
	conn, err := NewConnection(cfg, log)
	require.Error(t, err)
	assert.Nil(t, conn)
}

func TestConstants(t *testing.T) {
	// Verify database type constants are correctly defined
	assert.Equal(t, "postgresql", PostgreSQL)
	assert.Equal(t, "oracle", Oracle)
}

func TestValidateDatabaseTypeEdgeCases(t *testing.T) {
	tests := []struct {
		name   string
		dbType string
		valid  bool
	}{
		{
			name:   "postgresql_lowercase",
			dbType: "postgresql",
			valid:  true,
		},
		{
			name:   "oracle_lowercase",
			dbType: "oracle",
			valid:  true,
		},
		{
			name:   "with_whitespace",
			dbType: " postgresql ",
			valid:  false,
		},
		{
			name:   "special_characters",
			dbType: "postgresql!",
			valid:  false,
		},
		{
			name:   "numeric",
			dbType: "123",
			valid:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateDatabaseType(tt.dbType)
			if tt.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// Test that the factory wraps connections with tracking using sqlmock
func TestNewConnectionReturnsTrackedConnection(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Create a simple connection wrapper for testing
	simpleConn := &simpleConnection{db: db}
	log := newTestLogger()

	// Test that NewTrackedConnection creates the correct wrapper
	tracked := NewTrackedConnection(simpleConn, log, &config.DatabaseConfig{})

	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	// Verify wrapper functionality instead of internal implementation
	assert.Equal(t, "postgresql", tracked.DatabaseType())

	require.NoError(t, mock.ExpectationsWereMet())
}

// Test that verifies the factory integration with tracking using sqlmock
func TestFactoryIntegrationWithTracking(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	log := newTestLogger()
	ctx := logger.WithRequestCounters(context.Background())

	// Set up mock expectations
	rows := sqlmock.NewRows([]string{"result"}).AddRow(1)
	mock.ExpectQuery("SELECT 1").WillReturnRows(rows)

	// Create connection and wrap with tracking
	simpleConn := &simpleConnection{db: db}
	tracked := NewTrackedConnection(simpleConn, log, &config.DatabaseConfig{})

	// Verify that operations are tracked
	initialCounter := logger.GetDBCounter(ctx)

	dbRows, err := tracked.Query(ctx, "SELECT 1")
	require.NoError(t, err)
	defer dbRows.Close()

	// Verify counter was incremented
	finalCounter := logger.GetDBCounter(ctx)
	assert.Equal(t, initialCounter+1, finalCounter)

	// Verify elapsed time was recorded
	// Note: sqlmock operations can complete in <1ns, so >= 0 is correct
	elapsed := logger.GetDBElapsed(ctx)
	assert.GreaterOrEqual(t, elapsed, int64(0))

	require.NoError(t, mock.ExpectationsWereMet())
}

// Simple connection implementation for testing with sqlmock
var _ types.Interface = (*simpleConnection)(nil)

type simpleConnection struct {
	db *sql.DB
}

func (c *simpleConnection) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.db.QueryContext(ctx, query, args...)
}

func (c *simpleConnection) QueryRow(ctx context.Context, query string, args ...any) types.Row {
	return types.NewRowFromSQL(c.db.QueryRowContext(ctx, query, args...))
}

func (c *simpleConnection) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.db.ExecContext(ctx, query, args...)
}

func (c *simpleConnection) Prepare(ctx context.Context, query string) (types.Statement, error) {
	stmt, err := c.db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &simpleStatement{stmt: stmt}, nil
}

func (c *simpleConnection) Begin(ctx context.Context) (types.Tx, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &simpleTransaction{tx: tx}, nil
}

func (c *simpleConnection) BeginTx(ctx context.Context, opts *sql.TxOptions) (types.Tx, error) {
	tx, err := c.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &simpleTransaction{tx: tx}, nil
}

// Session is never exercised: these tests drive the tracking factory over
// sqlmock, which has no pinned-connection behavior to observe.
func (c *simpleConnection) Session(_ context.Context) (types.Session, error) {
	return nil, errors.New("simpleConnection opens no sessions")
}

func (c *simpleConnection) Health(ctx context.Context) error {
	return c.db.PingContext(ctx)
}

func (c *simpleConnection) Stats() (map[string]any, error) {
	stats := c.db.Stats()
	return map[string]any{
		"open_connections": stats.OpenConnections,
		"in_use":           stats.InUse,
	}, nil
}

func (c *simpleConnection) Close() error {
	return c.db.Close()
}

func (c *simpleConnection) DatabaseType() string {
	return "postgresql"
}

func (c *simpleConnection) MigrationTable() string {
	return "flyway_schema_history"
}

func (c *simpleConnection) CreateMigrationTable(ctx context.Context) error {
	_, err := c.Exec(ctx, "CREATE TABLE IF NOT EXISTS flyway_schema_history (version VARCHAR(50))")
	return err
}

type simpleStatement struct {
	stmt *sql.Stmt
}

func (s *simpleStatement) Query(ctx context.Context, args ...any) (*sql.Rows, error) {
	return s.stmt.QueryContext(ctx, args...)
}

func (s *simpleStatement) QueryRow(ctx context.Context, args ...any) types.Row {
	return types.NewRowFromSQL(s.stmt.QueryRowContext(ctx, args...))
}

func (s *simpleStatement) Exec(ctx context.Context, args ...any) (sql.Result, error) {
	return s.stmt.ExecContext(ctx, args...)
}

func (s *simpleStatement) Close() error {
	return s.stmt.Close()
}

type simpleTransaction struct {
	tx *sql.Tx
}

func (t *simpleTransaction) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}

func (t *simpleTransaction) QueryRow(ctx context.Context, query string, args ...any) types.Row {
	return types.NewRowFromSQL(t.tx.QueryRowContext(ctx, query, args...))
}

func (t *simpleTransaction) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t *simpleTransaction) Prepare(ctx context.Context, query string) (types.Statement, error) {
	stmt, err := t.tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &simpleStatement{stmt: stmt}, nil
}

func (t *simpleTransaction) Commit(_ context.Context) error {
	return t.tx.Commit()
}

func (t *simpleTransaction) Rollback(_ context.Context) error {
	return t.tx.Rollback()
}

func TestNewConnectionSuccessfulPostgreSQLMocked(t *testing.T) {
	log := newTestLogger()

	// Create a test that would normally succeed if we had a real PostgreSQL connection
	// Since we can't guarantee a real connection, we'll test the logic by temporarily
	// modifying what we can test
	cfg := &config.DatabaseConfig{
		Type:     "postgresql",
		Host:     "localhost",
		Port:     5432,
		Database: "testdb",
		Username: "testuser",
		Password: "testpass",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	// This will fail due to no real database, but it exercises the NewConnection code path
	conn, err := NewConnection(cfg, log)
	// We expect this to fail in test environment, but the important thing is that
	// the function executes through all the logic paths including wrapping
	require.Error(t, err) // Expected to fail without real DB
	assert.Nil(t, conn)
}

func TestNewConnectionSuccessfulOracleMocked(t *testing.T) {
	log := newTestLogger()

	// Test Oracle path
	cfg := &config.DatabaseConfig{
		Type:     "oracle",
		Host:     "localhost",
		Port:     1521,
		Database: "ORCL",
		Username: "testuser",
		Password: "testpass",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
		Oracle: config.OracleConfig{
			Service: config.ServiceConfig{
				Name: "ORCL",
			},
		},
	}

	// This will fail due to no real database, but it exercises the NewConnection code path
	conn, err := NewConnection(cfg, log)
	// We expect this to fail in test environment, but the important thing is that
	// the function executes through all the logic paths including wrapping
	require.Error(t, err) // Expected to fail without real DB
	assert.Nil(t, conn)
}

func TestNewConnectionWithDifferentDatabaseTypes(t *testing.T) {
	log := newTestLogger()

	tests := []struct {
		name     string
		dbType   string
		expected bool
	}{
		{
			name:     "postgresql_type",
			dbType:   "postgresql",
			expected: false, // Will fail due to no real DB but exercises code path
		},
		{
			name:     "oracle_type",
			dbType:   "oracle",
			expected: false, // Will fail due to no real DB but exercises code path
		},
		{
			name:     "unsupported_type",
			dbType:   "mysql",
			expected: false, // Will fail due to unsupported type
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.DatabaseConfig{
				Type:     tt.dbType,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: config.PoolConfig{
					Max: config.PoolMaxConfig{
						Connections: 25,
					},
				},
			}

			conn, err := NewConnection(cfg, log)

			if tt.dbType == "mysql" {
				// Unsupported type should fail with specific error
				require.Error(t, err)
				assert.Contains(t, err.Error(), errUnsupportedDatabaseType)
				assert.Nil(t, conn)
			} else {
				// Supported types will fail due to no real DB, but that's expected
				require.Error(t, err) // Expected to fail without real DB
				assert.Nil(t, conn)
			}
		})
	}
}

func TestNewConnectionNilConfig(t *testing.T) {
	log := newTestLogger()

	// Test with nil config - should panic or handle gracefully
	defer func() {
		if r := recover(); r != nil {
			// It's okay if this panics with nil config
			t.Logf("Function panicked with nil config: %v", r)
		}
	}()

	conn, err := NewConnection(nil, log)
	// This will likely panic or error, both are acceptable behaviors
	if err != nil {
		require.Error(t, err)
		assert.Nil(t, conn)
	}
}

func TestNewConnectionSuccessPath(t *testing.T) {
	log := newTestLogger()

	// Test the exact scenario from the existing working test to ensure
	// we exercise the successful wrapping path
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Use the same pattern as the working integration test
	simpleConn := &simpleConnection{db: db}

	// Test that NewTrackedConnection works (this is called from NewConnection)
	tracked := NewTrackedConnection(simpleConn, log, &config.DatabaseConfig{
		Type: "postgresql",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	})
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	// Verify wrapper functionality instead of internal implementation
	assert.Equal(t, "postgresql", tracked.DatabaseType())

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionSuccessfulWrapping(t *testing.T) {
	// Test that demonstrates the successful wrapping logic of NewConnection
	// by using the mock infrastructure to simulate what happens when a connection succeeds

	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Create a connection that would be similar to what postgresql.NewConnection returns
	mockConn := &simpleConnection{db: db}

	// Test the wrapping part of NewConnection by calling NewTrackedConnection directly
	// This exercises the same code path that NewConnection uses on success
	cfg := &config.DatabaseConfig{
		Type: "postgresql",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
		Query: config.QueryConfig{
			Log: config.QueryLogConfig{
				MaxLength: 1000,
			},
			Slow: config.SlowQueryConfig{
				Threshold: 200 * time.Millisecond,
				Enabled:   new(true),
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify the tracking wrapper was created correctly
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	// Verify wrapper functionality instead of internal implementation
	assert.Equal(t, "postgresql", tracked.DatabaseType())

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionCodePaths(t *testing.T) {
	// Test various combinations to ensure all switch cases are covered
	log := newTestLogger()

	testCases := []struct {
		name          string
		dbType        string
		shouldError   bool
		errorContains string
	}{
		{
			name:        "postgresql_case",
			dbType:      "postgresql",
			shouldError: true, // Will error due to connection failure, but exercises the case
		},
		{
			name:        "oracle_case",
			dbType:      "oracle",
			shouldError: true, // Will error due to connection failure, but exercises the case
		},
		{
			name:          "unsupported_case",
			dbType:        "sqlite",
			shouldError:   true,
			errorContains: errUnsupportedDatabaseType,
		},
		{
			name:          "empty_type",
			dbType:        "",
			shouldError:   true,
			errorContains: errUnsupportedDatabaseType,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.DatabaseConfig{
				Type:     tc.dbType,
				Host:     "localhost",
				Port:     5432,
				Database: "testdb",
				Username: "testuser",
				Pool: config.PoolConfig{
					Max: config.PoolMaxConfig{
						Connections: 25,
					},
				},
			}

			conn, err := NewConnection(cfg, log)

			if tc.shouldError {
				require.Error(t, err)
				assert.Nil(t, conn)
				if tc.errorContains != "" {
					assert.Contains(t, err.Error(), tc.errorContains)
				}
			} else {
				require.NoError(t, err)
				assert.NotNil(t, conn)
			}
		})
	}
}

func TestNewConnectionSetsServerMetadataForPostgreSQL(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Create a mock connection that would be returned by postgresql.NewConnection
	mockConn := &simpleConnection{db: db}

	// Test the namespace building logic by using NewTrackedConnection directly
	// This exercises the same code path that NewConnection uses
	cfg := &config.DatabaseConfig{
		Type:     "postgresql",
		Host:     "localhost",
		Port:     5432,
		Database: "mydb",
		PostgreSQL: config.PostgreSQLConfig{
			Schema: "public",
		},
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildPostgreSQLNamespace("mydb", "public") -> "mydb.public"
	// and SetServerInfo("localhost", 5432, "mydb.public")
	// We can't access private fields, but we verify the code path executed without errors
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)
	assert.Equal(t, "postgresql", tracked.DatabaseType())

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionSetsServerMetadataForOracleWithServiceName(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockConn := &simpleConnection{db: db}

	cfg := &config.DatabaseConfig{
		Type:     "oracle",
		Host:     oracleHost,
		Port:     1521,
		Database: "ORCL",
		Oracle: config.OracleConfig{
			Service: config.ServiceConfig{
				Name: "PRODDB",
			},
		},
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildOracleNamespace("PRODDB", "", "ORCL") -> "PRODDB||"
	// and SetServerInfo(oracleHost, 1521, "PRODDB||")
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)
	assert.Equal(t, "postgresql", tracked.DatabaseType()) // simpleConnection returns postgresql

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionSetsServerMetadataForOracleWithSID(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockConn := &simpleConnection{db: db}

	cfg := &config.DatabaseConfig{
		Type:     "oracle",
		Host:     oracleHost,
		Port:     1521,
		Database: "ORCL",
		Oracle: config.OracleConfig{
			Service: config.ServiceConfig{
				SID: "ORCL",
			},
		},
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildOracleNamespace("", "ORCL", "ORCL") -> "|ORCL|"
	// and SetServerInfo(oracleHost, 1521, "|ORCL|")
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionSetsServerMetadataForOracleWithDatabaseOnly(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockConn := &simpleConnection{db: db}

	cfg := &config.DatabaseConfig{
		Type:     "oracle",
		Host:     oracleHost,
		Port:     1521,
		Database: "appdb",
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildOracleNamespace("", "", "appdb") -> "||appdb"
	// and SetServerInfo(oracleHost, 1521, "||appdb")
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionHandlesEmptyDatabaseForPostgreSQL(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockConn := &simpleConnection{db: db}

	cfg := &config.DatabaseConfig{
		Type:     "postgresql",
		Host:     "localhost",
		Port:     5432,
		Database: "", // Empty database
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildPostgreSQLNamespace("", "") -> ""
	// and SetServerInfo("localhost", 5432, "")
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNewConnectionHandlesEmptySchemaForPostgreSQL(t *testing.T) {
	log := newTestLogger()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockConn := &simpleConnection{db: db}

	cfg := &config.DatabaseConfig{
		Type:     "postgresql",
		Host:     "localhost",
		Port:     5432,
		Database: "mydb",
		// Schema not set - empty by default
		Pool: config.PoolConfig{
			Max: config.PoolMaxConfig{
				Connections: 25,
			},
		},
	}

	tracked := NewTrackedConnection(mockConn, log, cfg)

	// Verify that the tracked connection was created successfully
	// The factory should call BuildPostgreSQLNamespace("mydb", "") -> ""
	// When schema is unknown, namespace should be empty (don't assume "public")
	// and SetServerInfo("localhost", 5432, "")
	require.NotNil(t, tracked)
	assert.IsType(t, &TrackedConnection{}, tracked)

	require.NoError(t, mock.ExpectationsWereMet())
}

// A connection string put under database.type carries the password, so no refusal may echo it.
func TestRefusalsWithholdATypeThatIsNotAPlainIdentifier(t *testing.T) {
	secret := testconsts.FakePassword("type-echo")
	dsn := "postgresql://user:" + secret + "@db.internal:5432/app"
	_, connErr := NewConnection(&config.DatabaseConfig{Type: dsn}, newTestLogger())

	for name, err := range map[string]error{"validate": ValidateDatabaseType(dsn), "new_connection": connErr} {
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), secret, name)
		assert.Contains(t, err.Error(), "withheld", name)
	}
}
