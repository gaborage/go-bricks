package fixtures

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/gaborage/go-bricks/testing/mocks"
)

// MockDatabaseType is the database type NewHealthyDatabase reports.
const MockDatabaseType = "mock"

// Database stats field constants
const (
	OpenConnectionsField = "open_connections"
	InUseField           = "in_use"
	IdleField            = "idle"
)

// Default database stats values
const (
	DefaultOpenConnections = 1
	DefaultInUse           = 0
	DefaultIdle            = 1
)

// getDefaultStats returns a map containing the default database statistics for
// open connections, in-use connections, and idle connections under the keys
// OpenConnectionsField, InUseField, and IdleField respectively.
func getDefaultStats() map[string]any {
	return map[string]any{
		OpenConnectionsField: DefaultOpenConnections,
		InUseField:           DefaultInUse,
		IdleField:            DefaultIdle,
	}
}

// NewHealthyDatabase creates a mock database that responds positively to health checks
// and basic operations. This is useful for testing happy path scenarios.
func NewHealthyDatabase() *mocks.MockDatabase {
	mockDB := &mocks.MockDatabase{}

	mockDB.ExpectHealthCheck(true)
	mockDB.ExpectDatabaseType(MockDatabaseType)
	mockDB.ExpectStats(getDefaultStats(), nil)

	return mockDB
}

// SQL Result Builders

// NewMockRows creates sql.Rows for testing with the provided columns and data.
// This is useful when you need to return specific data from Query operations.
//
// Example:
//
//	rows := fixtures.NewMockRows(
//	  []string{"id", "name", "email"},
//	  [][]any{
//	    {1, "John", "john@example.com"},
//	    {2, "Jane", "jane@example.com"},
//	  },
//	)
func NewMockRows(columns []string, rows [][]any) *sql.Rows {
	db, sqlMock, err := sqlmock.New()
	if err != nil {
		panic(err) // NOSONAR: Test fixture - panic on setup failure is intentional
	}
	defer db.Close()

	// Create the expected rows
	sqlRows := sqlmock.NewRows(columns)
	for _, row := range rows {
		// Convert to driver.Value slice
		driverValues := make([]driver.Value, len(row))
		for i, val := range row {
			driverValues[i] = val
		}
		sqlRows.AddRow(driverValues...)
	}

	sqlMock.ExpectQuery(".*").WillReturnRows(sqlRows)

	// Execute the query to get the actual rows. The *sql.Rows is intentionally
	// returned (not closed here) so the caller/mock can consume it as a fixture;
	// closing it in this factory would yield an unusable, drained result set. The
	// sqlmock-backed connection is released when the returned rows are eventually
	// drained or the mock is torn down — sqlclosecheck cannot model this transfer.
	//nolint:sqlclosecheck // fixture rows are returned for the caller to own; see comment above
	result, err := db.QueryContext(context.Background(), "SELECT")
	if err != nil {
		panic(err) // NOSONAR: Test fixture - panic on setup failure is intentional
	}
	return result
}

// NewMockResult creates sql.Result for testing Exec operations.
// This is useful when you need to simulate INSERT, UPDATE, or DELETE operations.
//
// Example:
//
//	result := fixtures.NewMockResult(1, 5) // lastInsertId=1, rowsAffected=5
func NewMockResult(lastInsertID, rowsAffected int64) sql.Result {
	return &mockResult{
		lastInsertID: lastInsertID,
		rowsAffected: rowsAffected,
	}
}

// NewErrorResult creates sql.Result that returns errors for testing error scenarios.
func NewErrorResult(err error) sql.Result {
	return &mockResult{
		err: err,
	}
}

// mockResult implements sql.Result for testing
type mockResult struct {
	lastInsertID int64
	rowsAffected int64
	err          error
}

func (r *mockResult) LastInsertId() (int64, error) {
	return r.lastInsertID, r.err
}

func (r *mockResult) RowsAffected() (int64, error) {
	return r.rowsAffected, r.err
}

// Transaction Helpers

// NewSuccessfulTransaction creates a mock transaction that commits successfully.
func NewSuccessfulTransaction() *mocks.MockTx {
	mockTx := &mocks.MockTx{}
	mockTx.ExpectSuccessfulTransaction()

	return mockTx
}

// NewFailedTransaction creates a mock transaction that fails on commit.
func NewFailedTransaction(commitErr error) *mocks.MockTx {
	if commitErr == nil {
		commitErr = errors.New("transaction commit failed")
	}

	mockTx := &mocks.MockTx{}
	mockTx.ExpectFailedTransaction(commitErr)

	return mockTx
}
