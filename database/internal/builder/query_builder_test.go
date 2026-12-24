package builder

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbident "github.com/gaborage/go-bricks/database/identifier"
	"github.com/gaborage/go-bricks/database/internal/columns"
	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// TestNewQueryBuilderConcurrentSharedBuilders exercises the per-vendor package-level
// statement builders from many goroutines. They are shared values, so this locks in
// the immutability invariant under -race: concurrent NewQueryBuilder + query
// construction must neither race nor corrupt the shared builders.
func TestNewQueryBuilderConcurrentSharedBuilders(t *testing.T) {
	vendors := []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle, dbtypes.Vendor("sqlite")}
	var wg sync.WaitGroup
	for _, vendor := range vendors {
		for range 30 {
			wg.Add(1)
			go func(v dbtypes.Vendor) {
				defer wg.Done()
				qb := NewQueryBuilder(v)
				// Use a bind-producing Where so the rendered placeholder validates the
				// correct per-vendor builder was selected (not just that SQL is non-empty).
				sql, _, err := qb.Select("id").From("users").Where(qb.Filter().Eq("id", 1)).ToSQL()
				assert.NoError(t, err)
				switch v {
				case dbtypes.PostgreSQL:
					assert.Contains(t, sql, "$1")
				case dbtypes.Oracle:
					assert.Contains(t, sql, ":1")
				default:
					assert.Contains(t, sql, "?")
				}
			}(vendor)
		}
	}
	wg.Wait()
}

const (
	joinFilterErrorMsg = "mock join filter error"
	joinColumn         = "users.id"
	fromUsersClause    = "FROM users"
	fromAliasClause    = "FROM users u"
	testDate           = "2024-01-01"
	fromProductsClause = "FROM products"
	testExpr           = "DATE(created_at)"
	groupByClause      = "GROUP BY DATE(created_at)"
	testEmail          = "john@example.com"
	testWhereClause    = "WHERE status = $1"
	testAccountID      = "ACC-001"
	testUser           = "Test User"
	allFieldsTest      = "All Fields Test"

	aliasU           = "u"
	aliasA           = "a"
	colUserID        = "u.id"
	colUserName      = "u.name"
	colUserEmail     = "u.email"
	colUserStatus    = "u.status"
	colAccountNumber = "a.number"

	// Common test data values
	statusActive   = "active"
	statusInactive = "inactive"
	statusPending  = "pending"
	statusPaid     = "paid"
	statusDeleted  = "deleted"

	// Table names (heavily duplicated across tests)
	tableUsers    = "users"
	tableProfiles = "profiles"
	tableProducts = "products"
	tableOrders   = "orders"
	tableAccounts = "accounts"
	tableLevel    = "level" // Oracle reserved word, used as a table name

	// Column names (commonly used)
	colID       = "id"
	colName     = "name"
	colEmail    = "email"
	colStatus   = "status"
	colLevel    = "level"
	colPrice    = "price"
	colCategory = "category"

	// Struct field names (for Columns tests)
	fieldID     = "ID"
	fieldName   = "Name"
	fieldEmail  = "Email"
	fieldStatus = "Status"
	fieldNumber = "Number"
	fieldLevel  = "Level"

	// Test values
	testJohn   = "John"
	testVideo  = "video"
	testSQLite = "sqlite"
	selectAll  = "*"
)

// Test structs for columns feature
type IntegrationUser struct {
	ID        int64  `db:"id"`
	Name      string `db:"name"`
	Email     string `db:"email"`
	Status    string `db:"status"`
	CreatedAt string `db:"created_at"`
}

type IntegrationAccount struct {
	ID     int64  `db:"id"`
	Number string `db:"number"` // Oracle reserved word
	Level  int    `db:"level"`  // Oracle reserved word
	Size   string `db:"size"`   // Oracle reserved word
}

type IntegrationProduct struct {
	ID    int64  `db:"id"`
	Name  string `db:"name"`
	Price string `db:"price"`
}

func TestBuildCaseInsensitiveLikePostgreSQL(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	sql, args := toSQL(t, qb.BuildCaseInsensitiveLike(colName, "john"))

	assert.Equal(t, "name ILIKE ?", sql)
	require.Len(t, args, 1)
	assert.Equal(t, "%john%", args[0])
}

func TestBuildCaseInsensitiveLikeOracle(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)

	sql, args := toSQL(t, qb.BuildCaseInsensitiveLike(colName, "john"))

	assert.Equal(t, "UPPER(name) LIKE ?", sql)
	require.Len(t, args, 1)
	assert.Equal(t, "%JOHN%", args[0])
}

func TestBuildCaseInsensitiveLikeDefault(t *testing.T) {
	qb := NewQueryBuilder("mysql")

	sql, args := toSQL(t, qb.BuildCaseInsensitiveLike(colName, "john"))

	assert.Equal(t, "name LIKE ?", sql)
	require.Len(t, args, 1)
	assert.Equal(t, "%john%", args[0])
}

func TestPaginateSkipsZeroValues(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	query := qb.Select(selectAll).From(tableUsers).Paginate(0, 0)

	sql, _, err := query.ToSQL()
	require.NoError(t, err)
	assert.NotContains(t, sql, "LIMIT")
	assert.NotContains(t, sql, "OFFSET")
}

func TestPaginateAppliesPositiveValues(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	query := qb.Select(selectAll).From(tableUsers).Paginate(5, 10)

	sql, _, err := query.ToSQL()
	require.NoError(t, err)
	assert.Contains(t, sql, "LIMIT 5")
	assert.Contains(t, sql, "OFFSET 10")
}

func TestPaginateOracleUsesSuffix(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)

	query := qb.Select(selectAll).From(tableUsers).Paginate(5, 0)

	sql, _, err := query.ToSQL()
	require.NoError(t, err)
	assert.Contains(t, sql, "FETCH NEXT 5 ROWS ONLY")
	assert.NotContains(t, sql, "LIMIT")
}

func toSQL(t *testing.T, sqlizer squirrel.Sqlizer) (sql string, args []any) {
	t.Helper()

	sql, args, err := sqlizer.ToSql()
	require.NoError(t, err)

	return sql, args
}

// toStrings converts []any to []string for INSERT operations

func TestBuildCurrentTimestampByVendor(t *testing.T) {
	cases := []struct {
		vendor   string
		expected string
	}{
		{vendor: dbtypes.PostgreSQL, expected: "NOW()"},
		{vendor: dbtypes.Oracle, expected: "SYSDATE"},
		{vendor: testSQLite, expected: "NOW()"},
	}

	for _, tt := range cases {
		qb := NewQueryBuilder(tt.vendor)
		if got := qb.BuildCurrentTimestamp(); got != tt.expected {
			t.Fatalf("unexpected timestamp for %s: %s", tt.vendor, got)
		}
	}
}

func TestBuildUUIDGenerationByVendor(t *testing.T) {
	cases := []struct {
		vendor   string
		expected string
	}{
		{vendor: dbtypes.PostgreSQL, expected: "gen_random_uuid()"},
		{vendor: dbtypes.Oracle, expected: "SYS_GUID()"},
		{vendor: "mysql", expected: "UUID()"},
	}

	for _, tt := range cases {
		qb := NewQueryBuilder(tt.vendor)
		if got := qb.BuildUUIDGeneration(); got != tt.expected {
			t.Fatalf("unexpected UUID function for %s: %s", tt.vendor, got)
		}
	}
}

func TestBuildBooleanValueByVendor(t *testing.T) {
	cases := []struct {
		vendor string
		input  bool
		expect any
	}{
		{vendor: dbtypes.PostgreSQL, input: true, expect: true},
		{vendor: dbtypes.Oracle, input: true, expect: 1},
		{vendor: dbtypes.Oracle, input: false, expect: 0},
		{vendor: testSQLite, input: false, expect: false},
	}

	for _, tt := range cases {
		qb := NewQueryBuilder(tt.vendor)
		if got := qb.BuildBooleanValue(tt.input); got != tt.expect {
			t.Fatalf("unexpected boolean mapping for %s: %v", tt.vendor, got)
		}
	}
}

func TestEscapeIdentifierByVendor(t *testing.T) {
	cases := []struct {
		vendor   string
		name     string
		expected string
	}{
		{vendor: dbtypes.PostgreSQL, name: "foo", expected: `"foo"`},
		{vendor: dbtypes.Oracle, name: "bar", expected: `"bar"`},
		{vendor: testSQLite, name: "baz", expected: `"baz"`},
	}

	for _, tt := range cases {
		qb := NewQueryBuilder(tt.vendor)
		if got := qb.EscapeIdentifier(tt.name); got != tt.expected {
			t.Fatalf("unexpected escaped identifier for %s: %s", tt.vendor, got)
		}
	}
}

func TestVendor(t *testing.T) {
	cases := []string{
		dbtypes.PostgreSQL,
		dbtypes.Oracle,
		"mysql",
		testSQLite,
	}

	for _, vendor := range cases {
		qb := NewQueryBuilder(vendor)
		assert.Equal(t, vendor, qb.Vendor())
	}
}

func TestInsertWithColumns(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	builder := qb.InsertWithColumns(tableUsers, colName, colEmail).Values(testJohn, testEmail)
	sql, _, err := builder.ToSQL()
	require.NoError(t, err)
	assert.Contains(t, sql, `INSERT INTO users (name,email)`)
	assert.Contains(t, sql, `VALUES ($1,$2)`)
}

func TestInsertSelectPreservesPagination(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	source := qb.Select(colName, colEmail).From(tableUsers).Paginate(10, 5)

	sql, args, err := qb.InsertWithColumns("users_archive", colName, colEmail).
		Select(source).
		ToSQL()

	require.NoError(t, err)
	assert.Contains(t, sql, "INSERT INTO users_archive (name,email)")
	assert.Contains(t, sql, "SELECT name, email FROM users")
	assert.Contains(t, sql, "LIMIT 10")
	assert.Contains(t, sql, "OFFSET 5")
	assert.Empty(t, args)
}

// foreignSelect is a non-package SelectQueryBuilder used to verify deferred-error
// fallback when squirrel's InsertBuilder.Select cannot accept the type directly.
type foreignSelect struct{ dbtypes.SelectQueryBuilder }

func (foreignSelect) ToSQL() (sql string, args []any, err error) {
	return "SELECT 1", nil, nil
}

func TestInsertSelectForeignImplDefersError(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	sql, args, err := qb.Insert("users_archive").Select(foreignSelect{}).ToSQL()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported subquery type")
	assert.Empty(t, sql)
	assert.Nil(t, args)
}

func TestInsertSelectNilSubqueryDefersError(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	sql, args, err := qb.Insert("users_archive").Select(nil).ToSQL()

	require.Error(t, err)
	assert.Empty(t, sql)
	assert.Nil(t, args)
}

func TestInsertSelectNumbersPlaceholdersOnce(t *testing.T) {
	insertFrom := func(qb *QueryBuilder, sel dbtypes.SelectQueryBuilder) dbtypes.InsertQueryBuilder {
		return qb.InsertWithColumns(tableUsers, "id", colName).Select(sel)
	}
	srcByName := func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
		return qb.Select("id", colName).From("src").Where(qb.Filter().Eq(colName, "x"))
	}

	// SECURITY: Manual SQL review completed - every Prefix/Suffix below is a constant literal with bound ? arguments, no user input
	tests := []struct {
		name           string
		build          func(qb *QueryBuilder) dbtypes.InsertQueryBuilder
		wantPostgreSQL string
		wantOracle     string
		wantArgs       []any
	}{
		{
			name: "suffix_one_arg",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return insertFrom(qb, srcByName(qb)).
					Suffix("ON CONFLICT (id) DO UPDATE SET name = ?", "n")
			},
			wantPostgreSQL: "INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = $1 ON CONFLICT (id) DO UPDATE SET name = $2",
			wantOracle:     "INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = :1 ON CONFLICT (id) DO UPDATE SET name = :2",
			wantArgs:       []any{"x", "n"},
		},
		{
			name: "prefix_one_arg",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return insertFrom(qb, srcByName(qb)).
					Prefix("WITH c AS (SELECT ? AS v)", "p")
			},
			wantPostgreSQL: "WITH c AS (SELECT $1 AS v) INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = $2",
			wantOracle:     "WITH c AS (SELECT :1 AS v) INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = :2",
			wantArgs:       []any{"p", "x"},
		},
		{
			name: "prefix_and_suffix_two_args_each",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				f := qb.Filter()
				sel := qb.Select("id", colName).From("src").
					Where(f.And(f.Eq(colName, "x"), f.Eq("id", 7)))
				return insertFrom(qb, sel).
					Prefix("WITH c AS (SELECT ? AS a, ? AS b)", "p1", "p2").
					Suffix("ON CONFLICT (id) DO UPDATE SET name = ?, id = ?", "n", 9)
			},
			wantPostgreSQL: "WITH c AS (SELECT $1 AS a, $2 AS b) INSERT INTO users (id,name) SELECT id, name FROM src WHERE (name = $3 AND id = $4) ON CONFLICT (id) DO UPDATE SET name = $5, id = $6",
			wantOracle:     "WITH c AS (SELECT :1 AS a, :2 AS b) INSERT INTO users (id,name) SELECT id, name FROM src WHERE (name = :3 AND id = :4) ON CONFLICT (id) DO UPDATE SET name = :5, id = :6",
			wantArgs:       []any{"p1", "p2", "x", 7, "n", 9},
		},
		{
			name: "nested_subquery_with_suffix_arg",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				f := qb.Filter()
				inner := qb.Select("id").From("blocked").Where(f.Eq("kind", "k"))
				sel := qb.Select("id", colName).From("src").
					Where(f.And(f.Eq(colName, "x"), f.InSubquery("id", inner)))
				return insertFrom(qb, sel).
					Suffix("ON CONFLICT (id) DO UPDATE SET name = ?", "n")
			},
			wantPostgreSQL: "INSERT INTO users (id,name) SELECT id, name FROM src WHERE (name = $1 AND id IN (SELECT id FROM blocked WHERE kind = $2)) ON CONFLICT (id) DO UPDATE SET name = $3",
			wantOracle:     "INSERT INTO users (id,name) SELECT id, name FROM src WHERE (name = :1 AND id IN (SELECT id FROM blocked WHERE kind = :2)) ON CONFLICT (id) DO UPDATE SET name = :3",
			wantArgs:       []any{"x", "k", "n"},
		},
		{
			name: "no_outer_args_renders_unchanged",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return insertFrom(qb, srcByName(qb))
			},
			wantPostgreSQL: "INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = $1",
			wantOracle:     "INSERT INTO users (id,name) SELECT id, name FROM src WHERE name = :1",
			wantArgs:       []any{"x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vendors := []struct {
				name    string
				vendor  string
				wantSQL string
			}{
				{name: "postgresql", vendor: dbtypes.PostgreSQL, wantSQL: tt.wantPostgreSQL},
				{name: "oracle", vendor: dbtypes.Oracle, wantSQL: tt.wantOracle},
			}
			for _, v := range vendors {
				t.Run(v.name, func(t *testing.T) {
					sql, args, err := tt.build(NewQueryBuilder(v.vendor)).ToSQL()

					require.NoError(t, err)
					assert.Equal(t, v.wantSQL, sql)
					assert.Equal(t, tt.wantArgs, args)
				})
			}
		})
	}
}

func TestInsertSelectKeepsEscapedQuestionMark(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	// SECURITY: Manual SQL review completed - constant JSONB key-exists operator, no user input
	sel := qb.Select("id", colName).From("src").Where(f.Raw("data ?? 'k'"))

	sql, args, err := qb.InsertWithColumns(tableUsers, "id", colName).Select(sel).ToSQL()

	require.NoError(t, err)
	assert.Equal(t, "INSERT INTO users (id,name) SELECT id, name FROM src WHERE data ? 'k'", sql)
	assert.Empty(t, args)
}

func TestUpdate(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()

	t.Run("Simple UPDATE with Set", func(t *testing.T) {
		builder := qb.Update(tableUsers)
		sql, args, err := builder.Set(colName, testJohn).ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "UPDATE users SET name = $1")
		assert.Equal(t, []any{testJohn}, args)
	})

	t.Run("UPDATE with WHERE filter", func(t *testing.T) {
		builder := qb.Update(tableUsers)
		sql, args, err := builder.
			Set(colName, testJohn).
			Where(f.Eq(colID, 123)).
			ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "UPDATE users SET name = $1")
		assert.Contains(t, sql, "WHERE id = $2")
		assert.Equal(t, []any{testJohn, 123}, args)
	})

	t.Run("UPDATE with SetMap", func(t *testing.T) {
		builder := qb.Update(tableUsers)
		sql, _, err := builder.
			SetMap(map[string]any{
				colName:   testJohn,
				colStatus: statusActive,
			}).
			ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "UPDATE users SET")
		assert.Contains(t, sql, "name = ")
		assert.Contains(t, sql, "status = ")
	})
}

func TestDelete(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()

	t.Run("Simple DELETE", func(t *testing.T) {
		builder := qb.Delete(tableUsers)
		sql, _, err := builder.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "DELETE FROM users", sql)
	})

	t.Run("DELETE with WHERE filter", func(t *testing.T) {
		builder := qb.Delete(tableUsers)
		sql, args, err := builder.
			Where(f.Eq(colStatus, statusDeleted)).
			ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "DELETE FROM users WHERE status = $1")
		assert.Equal(t, []any{statusDeleted}, args)
	})

	t.Run("DELETE with complex filter", func(t *testing.T) {
		builder := qb.Delete(tableUsers)
		sql, args, err := builder.
			Where(f.And(
				f.Eq(colStatus, statusDeleted),
				f.Lt("deleted_at", testDate),
			)).
			ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "DELETE FROM users WHERE")
		assert.Contains(t, sql, "status = ")
		assert.Contains(t, sql, "deleted_at < ")
		assert.Equal(t, []any{statusDeleted, testDate}, args)
	})
}

// Test WHERE clause methods
func TestWhereClauseMethods(t *testing.T) {
	tests := []struct {
		name         string
		setupQuery   func(*QueryBuilder) string
		expectedSQL  string
		expectedArgs []any
	}{
		{
			name: "WhereLte",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.Lte("age", 30)).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE age <= $1`,
		},
		{
			name: "WhereGte",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.Gte("age", 18)).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE age >= $1`,
		},
		{
			name: "WhereNotIn",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.NotIn(colStatus, []string{"banned", statusDeleted})).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE status NOT IN ($1,$2)`,
		},
		{
			name: "WhereNull",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.Null("deleted_at")).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE deleted_at IS NULL`,
		},
		{
			name: "WhereNotNull",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.NotNull(colEmail)).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE email IS NOT NULL`,
		},
		{
			name: "WhereBetween",
			setupQuery: func(qb *QueryBuilder) string {
				f := qb.Filter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Where(f.Between("age", 18, 65)).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users WHERE (age >= $1 AND age <= $2)`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)
			sql := tt.setupQuery(qb)
			assert.Equal(t, tt.expectedSQL, sql)
		})
	}
}

func TestWhereLike(t *testing.T) {
	tests := []struct {
		vendor      string
		expectedSQL string
	}{
		{
			vendor:      dbtypes.PostgreSQL,
			expectedSQL: `SELECT * FROM users WHERE name ILIKE $1`,
		},
		{
			vendor:      dbtypes.Oracle,
			expectedSQL: `SELECT * FROM users WHERE UPPER(name) LIKE :1`,
		},
		{
			vendor:      "mysql",
			expectedSQL: `SELECT * FROM users WHERE name LIKE ?`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.vendor, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)
			f := qb.Filter()
			sql, args, err := qb.Select(selectAll).From(tableUsers).Where(f.Like(colName, testJohn)).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, tt.expectedSQL, sql)
			assert.Len(t, args, 1)
		})
	}
}

// Test JOIN methods with type-safe JoinFilter (v2.0+)
func TestJoinMethods(t *testing.T) {
	tests := []struct {
		name        string
		setupQuery  func(*QueryBuilder) string
		expectedSQL string
	}{
		{
			name: "JoinOn",
			setupQuery: func(qb *QueryBuilder) string {
				jf := qb.JoinFilter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).
					JoinOn(tableProfiles, jf.EqColumn(testLeftJoinColumn, testRightJoinColumn)).
					ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users JOIN profiles ON users.id = profiles.user_id`,
		},
		{
			name: "LeftJoinOn",
			setupQuery: func(qb *QueryBuilder) string {
				jf := qb.JoinFilter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).
					LeftJoinOn(tableProfiles, jf.EqColumn(testLeftJoinColumn, testRightJoinColumn)).
					ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users LEFT JOIN profiles ON users.id = profiles.user_id`,
		},
		{
			name: "RightJoinOn",
			setupQuery: func(qb *QueryBuilder) string {
				jf := qb.JoinFilter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).
					RightJoinOn(tableProfiles, jf.EqColumn(testLeftJoinColumn, testRightJoinColumn)).
					ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users RIGHT JOIN profiles ON users.id = profiles.user_id`,
		},
		{
			name: "InnerJoinOn",
			setupQuery: func(qb *QueryBuilder) string {
				jf := qb.JoinFilter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).
					InnerJoinOn(tableProfiles, jf.EqColumn(testLeftJoinColumn, testRightJoinColumn)).
					ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users INNER JOIN profiles ON users.id = profiles.user_id`,
		},
		{
			name: "CrossJoinOn",
			setupQuery: func(qb *QueryBuilder) string {
				sql, _, _ := qb.Select(selectAll).From(tableUsers).CrossJoinOn("roles").ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users CROSS JOIN roles`,
		},
		{
			name: "JoinOn with complex condition",
			setupQuery: func(qb *QueryBuilder) string {
				jf := qb.JoinFilter()
				sql, _, _ := qb.Select(selectAll).From(tableUsers).
					JoinOn(tableProfiles, jf.And(
						jf.EqColumn(joinColumn, "profiles.user_id"),
						jf.GtColumn("profiles.created_at", "users.created_at"),
					)).
					ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users JOIN profiles ON (users.id = profiles.user_id AND profiles.created_at > users.created_at)`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)
			sql := tt.setupQuery(qb)
			assert.Equal(t, tt.expectedSQL, sql)
		})
	}
}

// Test query modifier methods
func TestQueryModifiers(t *testing.T) {
	tests := []struct {
		name        string
		setupQuery  func(*QueryBuilder) string
		expectedSQL string
	}{
		{
			name: "OrderBy",
			setupQuery: func(qb *QueryBuilder) string {
				sql, _, _ := qb.Select(selectAll).From(tableUsers).OrderBy(colName, "age DESC").ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users ORDER BY name, age DESC`,
		},
		{
			name: "GroupBy",
			setupQuery: func(qb *QueryBuilder) string {
				sql, _, _ := qb.Select("department", qb.MustExpr(countClause)).From(tableUsers).GroupBy("department").ToSQL()
				return sql
			},
			expectedSQL: `SELECT department, COUNT(*) FROM users GROUP BY department`,
		},
		{
			name: "Having",
			setupQuery: func(qb *QueryBuilder) string {
				// SECURITY: Manual SQL review completed - countClause is a test constant, not input; the value side is parameterized.
				sql, _, _ := qb.Select("department", qb.MustExpr(countClause)).From(tableUsers).GroupBy("department").Having(countClause+" > ?", 5).ToSQL()
				return sql
			},
			expectedSQL: `SELECT department, COUNT(*) FROM users GROUP BY department HAVING COUNT(*) > $1`,
		},
		{
			name: "Paginate with limit only",
			setupQuery: func(qb *QueryBuilder) string {
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Paginate(10, 0).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users LIMIT 10`,
		},
		{
			name: "Paginate with offset only",
			setupQuery: func(qb *QueryBuilder) string {
				sql, _, _ := qb.Select(selectAll).From(tableUsers).Paginate(0, 20).ToSQL()
				return sql
			},
			expectedSQL: `SELECT * FROM users OFFSET 20`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)
			sql := tt.setupQuery(qb)
			assert.Equal(t, tt.expectedSQL, sql)
		})
	}
}

// ========== JoinFilter Error Propagation Tests ==========

// mockErrorJoinFilter is a test helper that always fails with msg, so a test can
// tell WHICH of two failing filters the builder reported.
type mockErrorJoinFilter struct{ msg string }

//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (m mockErrorJoinFilter) ToSql() (sql string, args []any, err error) {
	return "", nil, errors.New(m.msg)
}

func (m mockErrorJoinFilter) ToSQL() (sql string, args []any, err error) {
	return "", nil, errors.New(m.msg)
}

// renderSpyJoinFilter records whether a door rendered it.
type renderSpyJoinFilter struct{ rendered *bool }

//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (r renderSpyJoinFilter) ToSql() (sql string, args []any, err error) {
	*r.rendered = true
	return "1 = 1", nil, nil
}

func (r renderSpyJoinFilter) ToSQL() (sql string, args []any, err error) { return r.ToSql() }

func TestJoinOnRefusedTableNeverRendersTheFilter(t *testing.T) {
	rendered := false

	_, _, err := NewQueryBuilder(dbtypes.PostgreSQL).Select(selectAll).From(tableUsers).
		JoinOn(badTable, renderSpyJoinFilter{rendered: &rendered}).ToSQL()

	require.ErrorContains(t, err, "JoinOn: ")
	assert.False(t, rendered)
}

func TestJoinFilterErrorPropagation(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	errorFilter := mockErrorJoinFilter{msg: joinFilterErrorMsg}

	t.Run("JoinOn propagates error", func(t *testing.T) {
		query := qb.Select(selectAll).
			From(tableUsers).
			JoinOn(tableProfiles, errorFilter)

		sql, args, err := query.ToSQL()

		// Error should be propagated, not injected into SQL
		require.Error(t, err)
		assert.Contains(t, err.Error(), "JoinOn filter error")
		assert.Contains(t, err.Error(), joinFilterErrorMsg)
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})

	t.Run("LeftJoinOn propagates error", func(t *testing.T) {
		query := qb.Select(selectAll).
			From(tableUsers).
			LeftJoinOn(tableProfiles, errorFilter)

		sql, args, err := query.ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "LeftJoinOn filter error")
		assert.Contains(t, err.Error(), joinFilterErrorMsg)
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})

	t.Run("RightJoinOn propagates error", func(t *testing.T) {
		query := qb.Select(selectAll).
			From(tableUsers).
			RightJoinOn(tableProfiles, errorFilter)

		sql, args, err := query.ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "RightJoinOn filter error")
		assert.Contains(t, err.Error(), joinFilterErrorMsg)
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})

	t.Run("InnerJoinOn propagates error", func(t *testing.T) {
		query := qb.Select(selectAll).
			From(tableUsers).
			InnerJoinOn(tableProfiles, errorFilter)

		sql, args, err := query.ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "InnerJoinOn filter error")
		assert.Contains(t, err.Error(), joinFilterErrorMsg)
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})

	t.Run("Error from first join prevents SQL generation", func(t *testing.T) {
		// Even with subsequent valid operations, the error should be preserved
		jf := qb.JoinFilter()
		query := qb.Select(selectAll).
			From(tableUsers).
			JoinOn(tableProfiles, errorFilter).
			LeftJoinOn(tableOrders, jf.EqColumn(joinColumn, "orders.user_id")). // Valid join after error
			Where(qb.Filter().Eq(colStatus, statusActive))                      // Valid where

		sql, args, err := query.ToSQL()

		// Original error should still be returned
		require.Error(t, err)
		assert.Contains(t, err.Error(), "JoinOn filter error")
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})
}

// TestJoinFilterNoErrorInjection verifies errors are NOT injected into SQL
func TestJoinFilterNoErrorInjection(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	errorFilter := mockErrorJoinFilter{msg: joinFilterErrorMsg}

	query := qb.Select(selectAll).
		From(tableUsers).
		JoinOn(tableProfiles, errorFilter)

	sql, _, _ := query.ToSQL()

	// SQL should be empty, NOT contain "WHERE ERROR:"
	assert.Empty(t, sql)
	assert.NotContains(t, sql, "ERROR:")
	assert.NotContains(t, sql, "WHERE ERROR:")
}

// ========== Table Alias Tests ==========

func TestTableAliasFrom(t *testing.T) {
	t.Run("String table name backward compatibility", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).From(tableUsers)
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromUsersClause)
	})

	t.Run("TableRef without alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).From(dbtypes.MustTable(tableUsers))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromUsersClause)
	})

	t.Run("TableRef with alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).From(dbtypes.MustTable(tableUsers).MustAs(aliasU))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromAliasClause)
	})

	t.Run("Oracle table with alias and reserved word", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		query := qb.Select(selectAll).From(dbtypes.MustTable("LEVEL").MustAs("lvl"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, `FROM "LEVEL" lvl`)
	})

	t.Run("Mixed string and TableRef in From", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).From(tableUsers, dbtypes.MustTable(tableProfiles).MustAs("p"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "FROM users, profiles p")
	})

	t.Run("Multiple TableRef with aliases", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).From(dbtypes.MustTable(tableUsers).MustAs(aliasU), dbtypes.MustTable(tableProfiles).MustAs("p"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "FROM users u, profiles p")
	})
}

func TestTableAliasJoin(t *testing.T) {
	t.Run("JoinOn with table alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		jf := qb.JoinFilter()
		query := qb.Select(selectAll).
			From(dbtypes.MustTable(tableUsers).MustAs(aliasU)).
			JoinOn(dbtypes.MustTable(tableProfiles).MustAs("p"), jf.EqColumn(colUserID, "p.user_id"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromAliasClause)
		assert.Contains(t, sql, "JOIN profiles p ON")
		assert.Contains(t, sql, "u.id = p.user_id")
	})

	t.Run("LeftJoinOn with table alias Oracle", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		jf := qb.JoinFilter()
		query := qb.Select(selectAll).
			From(dbtypes.MustTable("customers").MustAs("c")).
			LeftJoinOn(dbtypes.MustTable(tableOrders).MustAs("o"), jf.EqColumn("c.id", "o.customer_id"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "FROM customers c")
		assert.Contains(t, sql, "LEFT JOIN orders o ON")
	})

	t.Run("RightJoinOn with string table name", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		jf := qb.JoinFilter()
		query := qb.Select(selectAll).
			From(tableUsers).
			RightJoinOn(tableProfiles, jf.EqColumn(joinColumn, "profiles.user_id"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromUsersClause)
		assert.Contains(t, sql, "RIGHT JOIN profiles ON")
	})

	t.Run("InnerJoinOn with mixed string and TableRef", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		jf := qb.JoinFilter()
		query := qb.Select(selectAll).
			From(tableUsers).
			InnerJoinOn(dbtypes.MustTable(tableProfiles).MustAs("p"), jf.EqColumn(joinColumn, "p.user_id"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromUsersClause)
		assert.Contains(t, sql, "INNER JOIN profiles p ON")
	})

	t.Run("CrossJoinOn with table alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Select(selectAll).
			From(dbtypes.MustTable(tableUsers).MustAs(aliasU)).
			CrossJoinOn(dbtypes.MustTable("roles").MustAs("r"))
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromAliasClause)
		assert.Contains(t, sql, "CROSS JOIN roles r")
	})
}

func TestTableAliasMultipleJoins(t *testing.T) {
	t.Run("Multiple JOINs with aliases and Raw conditions", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		jf := qb.JoinFilter()
		f := qb.Filter()

		// SECURITY: Manual SQL review completed - all jf.Raw conditions below use literal qualified column identifiers and Oracle's TO_NUMBER built-in; the only value side ("p.status = ?") is parameterized
		query := qb.Select(selectAll).
			From(dbtypes.MustTable(tableOrders).MustAs("o")).
			JoinOn(dbtypes.MustTable("customers").MustAs("c"),
				jf.Raw("c.id = TO_NUMBER(o.customer_id)")).
			JoinOn(dbtypes.MustTable(tableProducts).MustAs("p"), jf.And(
				jf.Raw("p.sku = o.product_sku"),
				jf.Raw("p.status = ?", statusActive),
			)).
			Where(f.Eq("o.id", 123))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "FROM orders o")
		assert.Contains(t, sql, "JOIN customers c ON")
		assert.Contains(t, sql, "JOIN products p ON")
		assert.Len(t, args, 2) // "active" and 123
		assert.Equal(t, statusActive, args[0])
		assert.Equal(t, 123, args[1])
	})

	t.Run("Complex query with aliases, WHERE, GROUP BY, ORDER BY", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		jf := qb.JoinFilter()
		f := qb.Filter()

		query := qb.Select(colUserID, colUserName, qb.MustExpr("COUNT(o.id)", "order_count")).
			From(dbtypes.MustTable(tableUsers).MustAs(aliasU)).
			LeftJoinOn(dbtypes.MustTable(tableOrders).MustAs("o"), jf.EqColumn(colUserID, "o.user_id")).
			Where(f.Eq(colUserStatus, statusActive)).
			GroupBy(colUserID, colUserName).
			OrderBy("order_count DESC").
			Limit(10)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, fromAliasClause)
		assert.Contains(t, sql, "LEFT JOIN orders o ON")
		assert.Contains(t, sql, "WHERE")
		assert.Contains(t, sql, "GROUP BY")
		assert.Contains(t, sql, "ORDER BY")
		assert.Contains(t, sql, "LIMIT 10")
		assert.Len(t, args, 1)
		assert.Equal(t, statusActive, args[0])
	})
}

func TestTableAliasOracleReservedWords(t *testing.T) {
	t.Run("Oracle reserved word table with alias in complex query", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		jf := qb.JoinFilter()
		f := qb.Filter()

		query := qb.Select("l.id", "n.value").
			From(dbtypes.MustTable("LEVEL").MustAs("l")).
			JoinOn(dbtypes.MustTable("NUMBER").MustAs("n"), jf.EqColumn("l.id", "n.level_id")).
			Where(f.Eq("l.status", statusActive))

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		// Reserved words should be quoted
		assert.Contains(t, sql, `FROM "LEVEL" l`)
		assert.Contains(t, sql, `JOIN "NUMBER" n ON`)
	})
}

func TestTableAliasInvalidTypes(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	t.Run("Invalid type in From panics with clear diagnostic", func(t *testing.T) {
		// This tests the fail-fast behavior - invalid type panics immediately
		assert.PanicsWithValue(t, "unsupported table reference type: int (must be string or *TableRef)", func() {
			qb.Select("*").From(123) // Invalid: int instead of string or TableRef
		})
	})

	t.Run("Invalid type in JoinOn panics with clear diagnostic", func(t *testing.T) {
		jf := qb.JoinFilter()
		assert.PanicsWithValue(t, "unsupported table reference type: int (must be string or *TableRef)", func() {
			qb.Select("*").From("users").JoinOn(123, jf.EqColumn("a", "b"))
		})
	})
}

func TestSelectExpressions(t *testing.T) {
	t.Run("Simple expression without alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		query := qb.Select(colID, qb.MustExpr(countClause)).From(tableProducts)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT id, COUNT(*) FROM products")
		assert.Empty(t, args)
	})

	t.Run("Expression with alias", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(colCategory, qb.MustExpr("SUM(amount)", "total_sales")).From(tableOrders)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT category, SUM(amount) AS total_sales FROM orders")
		assert.Empty(t, args)
	})

	t.Run("Multiple expressions with aliases", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(
			colCategory,
			qb.MustExpr(countClause, "product_count"),
			qb.MustExpr("AVG(price)", "avg_price"),
			qb.MustExpr("SUM(stock)", "total_stock"),
		).From(tableProducts)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT category, COUNT(*) AS product_count, AVG(price) AS avg_price, SUM(stock) AS total_stock")
		assert.Contains(t, sql, fromProductsClause)
		assert.Empty(t, args)
	})

	t.Run("Mixed strings and expressions", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		query := qb.Select(
			colID,
			colName,
			qb.MustExpr("UPPER(category)", "upper_category"),
			colStatus,
		).From(tableProducts)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT id, name, UPPER(category) AS upper_category, status")
		assert.Contains(t, sql, fromProductsClause)
		assert.Empty(t, args)
	})

	t.Run("Expression with complex SQL", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(
			"user_id",
			qb.MustExpr("COALESCE(email, phone, 'N/A')", "contact"),
		).From(tableUsers)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT user_id, COALESCE(email, phone, 'N/A') AS contact FROM users")
		assert.Empty(t, args)
	})

	t.Run("Window function expression", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(
			"product_id",
			colCategory,
			colPrice,
			qb.MustExpr("ROW_NUMBER() OVER (PARTITION BY category ORDER BY price DESC)", "rank"),
		).From(tableProducts)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT product_id, category, price, ROW_NUMBER() OVER (PARTITION BY category ORDER BY price DESC) AS rank")
		assert.Contains(t, sql, fromProductsClause)
		assert.Empty(t, args)
	})

	t.Run("Oracle reserved word column with expression", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		query := qb.Select(
			colLevel,
			qb.MustExpr(countClause, "total"),
		).From("categories")

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "\"level\"") // Oracle quotes reserved word (lowercase)
		assert.Contains(t, sql, "COUNT(*) AS total")
		assert.Empty(t, args)
	})
}

func TestGroupByExpressions(t *testing.T) {
	t.Run("GROUP BY with raw expression", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		f := qb.Filter()

		query := qb.Select(
			qb.MustExpr(testExpr, "date"),
			qb.MustExpr(countClause, "count"),
		).
			From(tableOrders).
			GroupBy(qb.MustExpr(testExpr)).
			Where(f.Eq(colStatus, "completed"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT DATE(created_at) AS date, COUNT(*) AS count FROM orders")
		assert.Contains(t, sql, testWhereClause)
		assert.Contains(t, sql, groupByClause)
		assert.Equal(t, []any{"completed"}, args)
	})

	t.Run("Mixed column names and expressions in GROUP BY", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		query := qb.Select(
			colCategory,
			qb.MustExpr("YEAR(order_date)", "year"),
			qb.MustExpr("SUM(amount)", "total"),
		).
			From(tableOrders).
			GroupBy(colCategory, qb.MustExpr("YEAR(order_date)"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "GROUP BY category, YEAR(order_date)")
		assert.Empty(t, args)
	})

	t.Run("GROUP BY with expression and HAVING", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(
			qb.MustExpr(testExpr, "date"),
			qb.MustExpr(countClause, "order_count"),
		).
			From(tableOrders).
			GroupBy(qb.MustExpr(testExpr)).
			// SECURITY: Manual SQL review completed - constant aggregate predicate; the value side is parameterized.
			Having("COUNT(*) > ?", 10)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, groupByClause)
		assert.Contains(t, sql, "HAVING COUNT(*) > $1")
		assert.Equal(t, []any{10}, args)
	})
}

func TestOrderByExpressions(t *testing.T) {
	t.Run("ORDER BY with raw expression", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(selectAll).
			From(tableProducts).
			OrderBy(qb.MustExpr("COUNT(*) DESC"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT * FROM products ORDER BY COUNT(*) DESC")
		assert.Empty(t, args)
	})

	t.Run("Mixed column names and expressions in ORDER BY", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		query := qb.Select(colID, colName, colPrice).
			From(tableProducts).
			OrderBy(colName, qb.MustExpr("UPPER(category) ASC"), "price DESC")

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "ORDER BY name, UPPER(category) ASC, price DESC")
		assert.Empty(t, args)
	})

	t.Run("ORDER BY with expression using function", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		query := qb.Select(colID, "created_at").
			From(tableOrders).
			OrderBy(qb.MustExpr("DATE(created_at) DESC"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "ORDER BY DATE(created_at) DESC")
		assert.Empty(t, args)
	})
}

func TestExpressionErrorCases(t *testing.T) {
	t.Run("Unsupported column type in Select panics", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.PanicsWithValue(t, "unsupported column type in Select: int (must be string or RawExpression)", func() {
			qb.Select(colID, 123, colName).From(tableUsers)
		})
	})

	t.Run("Unsupported type in GroupBy panics", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.PanicsWithValue(t, "unsupported groupBy type: int (must be string or RawExpression)", func() {
			qb.Select(selectAll).From(tableUsers).GroupBy(colID, 123)
		})
	})

	t.Run("Unsupported type in OrderBy panics", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.PanicsWithValue(t, "unsupported orderBy type: float64 (must be string or RawExpression)", func() {
			qb.Select(selectAll).From(tableUsers).OrderBy(colID, 3.14)
		})
	})

	t.Run("Empty expression SQL panics", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.PanicsWithValue(t, "MustExpr: expression SQL cannot be empty", func() {
			qb.Select(qb.MustExpr("")).From(tableUsers)
		})
	})

	t.Run("Multiple aliases panic", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.PanicsWithValue(t, "MustExpr: expression accepts maximum 1 alias: got 2", func() {
			qb.Select(qb.MustExpr(countClause, "total", "count")).From(tableUsers)
		})
	})

	t.Run("Dangerous alias characters panic", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		assert.Panics(t, func() {
			qb.Select(qb.MustExpr(countClause, "total;DROP TABLE users")).From(tableUsers)
		})
	})
}

func TestComplexExpressionQueries(t *testing.T) {
	t.Run("Aggregation query with GROUP BY and HAVING", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		f := qb.Filter()

		query := qb.Select(
			colCategory,
			qb.MustExpr(countClause, "product_count"),
			qb.MustExpr("AVG(price)", "avg_price"),
			qb.MustExpr("MIN(price)", "min_price"),
			qb.MustExpr("MAX(price)", "max_price"),
		).
			From(tableProducts).
			Where(f.Eq(colStatus, statusActive)).
			GroupBy(colCategory).
			// SECURITY: Manual SQL review completed - constant aggregate predicate; the value side is parameterized.
			Having("COUNT(*) > ?", 5).
			OrderBy(qb.MustExpr("COUNT(*) DESC"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)

		// Verify SELECT clause
		assert.Contains(t, sql, "SELECT category, COUNT(*) AS product_count, AVG(price) AS avg_price")
		assert.Contains(t, sql, "MIN(price) AS min_price, MAX(price) AS max_price")

		// Verify WHERE, GROUP BY, HAVING, ORDER BY
		assert.Contains(t, sql, testWhereClause)
		assert.Contains(t, sql, "GROUP BY category")
		assert.Contains(t, sql, "HAVING COUNT(*) > $2")
		assert.Contains(t, sql, "ORDER BY COUNT(*) DESC")

		assert.Equal(t, []any{statusActive, 5}, args)
	})

	t.Run("Complex query with subqueries and expressions", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		f := qb.Filter()

		subquery := qb.Select("category_id").
			From("featured_categories").
			Where(f.Eq(statusActive, true))

		query := qb.Select(
			colID,
			colName,
			qb.MustExpr("price * 1.1", "price_with_tax"),
			qb.MustExpr("UPPER(category)", "upper_category"),
		).
			From(tableProducts).
			Where(f.And(
				f.InSubquery("category_id", subquery),
				f.Gt("stock", 0),
			)).
			OrderBy(qb.MustExpr("price * 1.1 DESC"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)

		// Verify SELECT with expressions
		assert.Contains(t, sql, "price * 1.1 AS price_with_tax")
		assert.Contains(t, sql, "UPPER(category) AS upper_category")

		// Verify WHERE with subquery
		assert.Contains(t, sql, "category_id IN")
		assert.Contains(t, sql, "SELECT category_id FROM featured_categories")

		// Verify ORDER BY with expression
		assert.Contains(t, sql, "ORDER BY price * 1.1 DESC")

		// Verify args (true from subquery, 0 from stock check)
		assert.ElementsMatch(t, []any{true, 0}, args)
	})

	t.Run("Date aggregation with expressions", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		f := qb.Filter()

		query := qb.Select(
			qb.MustExpr(testExpr, "order_date"),
			qb.MustExpr(countClause, "order_count"),
			qb.MustExpr("SUM(total_amount)", "daily_revenue"),
		).
			From(tableOrders).
			Where(f.Gte("created_at", testDate)).
			GroupBy(qb.MustExpr(testExpr)).
			// SECURITY: Manual SQL review completed - constant aggregate predicate; the value side is parameterized.
			Having("SUM(total_amount) > ?", 1000).
			OrderBy(qb.MustExpr("DATE(created_at) DESC"))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)

		assert.Contains(t, sql, "SELECT DATE(created_at) AS order_date")
		assert.Contains(t, sql, "COUNT(*) AS order_count")
		assert.Contains(t, sql, "SUM(total_amount) AS daily_revenue")
		assert.Contains(t, sql, groupByClause)
		assert.Contains(t, sql, "HAVING SUM(total_amount) > $2")
		assert.Contains(t, sql, "ORDER BY DATE(created_at) DESC")
		assert.Equal(t, []any{testDate, 1000}, args)
	})
}

// ========== Struct-Based Column Extraction Tests (v2.3+) ==========

// TestColumnsSelect tests struct-based columns with SELECT queries
func TestColumnsSelect(t *testing.T) {
	t.Run("PostgreSQL - Simple SELECT", func(t *testing.T) {
		// Clear global registry before test
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})

		query := qb.Select(cols.Col(fieldID), cols.Col(fieldName), cols.Col(fieldEmail)).
			From(tableUsers)

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "SELECT id, name, email FROM users", sql)
	})

	t.Run("Oracle - SELECT with reserved words", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.Oracle)
		cols := qb.Columns(&IntegrationAccount{})

		query := qb.Select(cols.Col(fieldID), cols.Col(fieldNumber), cols.Col(fieldLevel)).
			From(tableAccounts)

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		// Oracle should quote reserved words
		assert.Contains(t, sql, `"number"`)
		assert.Contains(t, sql, `"level"`)
	})

	t.Run("SELECT with Fields() helper", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})

		query := qb.Select(toAny(cols.Cols(fieldID, fieldName, fieldEmail))...).
			From(tableUsers)

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "SELECT id, name, email FROM users", sql)
	})

	t.Run("SELECT with All() helper", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})

		query := qb.Select(toAny(cols.All())...).
			From(tableUsers)

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "SELECT id, name, email, status, created_at FROM users", sql)
	})
}

// TestColumnsWhere tests struct-based columns with WHERE clauses
func TestColumnsWhere(t *testing.T) {
	t.Run("PostgreSQL - WHERE with struct columns", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})
		f := qb.Filter()

		query := qb.Select(toAny(cols.All())...).
			From(tableUsers).
			Where(f.Eq(cols.Col(fieldStatus), statusActive))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, testWhereClause)
		assert.Equal(t, []any{statusActive}, args)
	})

	t.Run("Oracle - WHERE with reserved word", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.Oracle)
		cols := qb.Columns(&IntegrationAccount{})
		f := qb.Filter()

		query := qb.Select(selectAll).
			From(tableAccounts).
			Where(f.Eq(cols.Col(fieldLevel), 5))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, `WHERE "level" = :1`)
		assert.Equal(t, []any{5}, args)
	})

	t.Run("Complex WHERE with multiple struct fields", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})
		f := qb.Filter()

		query := qb.Select(toAny(cols.Cols(fieldID, fieldName))...).
			From(tableUsers).
			Where(f.And(
				f.Eq(cols.Col(fieldStatus), statusActive),
				f.NotNull(cols.Col(fieldEmail)),
			))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "status = $1")
		assert.Contains(t, sql, "email IS NOT NULL")
		assert.Equal(t, []any{statusActive}, args)
	})
}

// TestColumnsInsert tests struct-based columns with INSERT queries
func TestColumnsInsert(t *testing.T) {
	t.Run("PostgreSQL - INSERT with struct columns", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})

		query := qb.InsertWithColumns(tableUsers, cols.Cols(fieldName, fieldEmail, fieldStatus)...).
			Values("John Doe", testEmail, statusActive)

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "INSERT INTO users (name,email,status) VALUES ($1,$2,$3)", sql)
		assert.Equal(t, []any{"John Doe", testEmail, statusActive}, args)
	})

	t.Run("Oracle - INSERT with reserved words", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.Oracle)
		cols := qb.Columns(&IntegrationAccount{})

		query := qb.InsertWithColumns(tableAccounts, cols.Cols(fieldNumber, fieldLevel, "Size")...).
			Values(testAccountID, 3, "large")

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		// Oracle should quote reserved words in column list
		assert.Contains(t, sql, `"number"`)
		assert.Contains(t, sql, `"level"`)
		assert.Contains(t, sql, `"size"`)
		assert.Equal(t, []any{testAccountID, 3, "large"}, args)
	})

	t.Run("INSERT with All() helper", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationProduct{})

		query := qb.InsertWithColumns(tableProducts, cols.All()...).
			Values(1, "Widget", "9.99")

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Equal(t, "INSERT INTO products (id,name,price) VALUES ($1,$2,$3)", sql)
		assert.Equal(t, []any{1, "Widget", "9.99"}, args)
	})
}

// TestColumnsUpdate tests struct-based columns with UPDATE queries
func TestColumnsUpdate(t *testing.T) {
	t.Run("PostgreSQL - UPDATE with struct columns", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})
		f := qb.Filter()

		query := qb.Update(tableUsers).
			Set(cols.Col(fieldName), "Jane Doe").
			Set(cols.Col(fieldStatus), statusInactive).
			Where(f.Eq(cols.Col(fieldID), 123))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "UPDATE users SET name = $1, status = $2")
		assert.Contains(t, sql, "WHERE id = $3")
		assert.Equal(t, []any{"Jane Doe", statusInactive, 123}, args)
	})

	t.Run("Oracle - UPDATE with reserved words", func(t *testing.T) {
		columns.ClearGlobalRegistry()
		defer columns.ClearGlobalRegistry()

		qb := NewQueryBuilder(dbtypes.Oracle)
		cols := qb.Columns(&IntegrationAccount{})
		f := qb.Filter()

		query := qb.Update(tableAccounts).
			Set(cols.Col(fieldLevel), 5).
			Where(f.Eq(cols.Col(fieldNumber), testAccountID))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, `UPDATE accounts SET "level" = :1`)
		assert.Contains(t, sql, `WHERE "number" = :2`)
		assert.Equal(t, []any{5, testAccountID}, args)
	})
}

// TestColumnsCaching tests that metadata is cached across queries
func TestColumnsCaching(t *testing.T) {
	columns.ClearGlobalRegistry()
	defer columns.ClearGlobalRegistry()

	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	// First access: should parse struct
	cols1 := qb.Columns(&IntegrationUser{})
	require.NotNil(t, cols1)

	// Second access: should return cached instance
	cols2 := qb.Columns(&IntegrationUser{})
	require.NotNil(t, cols2)

	// Should be the same instance
	assert.Same(t, cols1, cols2, "Cached column metadata should return same instance")
}

// TestColumnsVendorIsolation tests that different vendors have separate caches
func TestColumnsVendorIsolation(t *testing.T) {
	columns.ClearGlobalRegistry()
	defer columns.ClearGlobalRegistry()

	oracleQb := NewQueryBuilder(dbtypes.Oracle)
	pgQb := NewQueryBuilder(dbtypes.PostgreSQL)

	// Same struct, different vendors
	oracleCols := oracleQb.Columns(&IntegrationAccount{})
	pgCols := pgQb.Columns(&IntegrationAccount{})

	// Oracle should quote reserved word "number"
	assert.Contains(t, oracleCols.Col("Number"), `"`)

	// PostgreSQL should not quote "number"
	assert.NotContains(t, pgCols.Col("Number"), `"`)

	// Different instances due to different vendors
	assert.NotSame(t, oracleCols, pgCols)
}

// TestColumnsPanic tests panic behavior for invalid usage
func TestColumnsPanic(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	t.Run("Panic on invalid field name", func(t *testing.T) {
		cols := qb.Columns(&IntegrationUser{})

		assert.Panics(t, func() {
			cols.Col("NonExistentField")
		}, "Should panic on non-existent field name")
	})

	t.Run("Panic on struct with no db tags", func(t *testing.T) {
		type NoTags struct {
			ID   int64
			Name string
		}

		assert.Panics(t, func() {
			qb.Columns(&NoTags{})
		}, "Should panic on struct with no db tags")
	})
}

// TestColumnsComplexQuery tests realistic complex query patterns
func TestColumnsComplexQuery(t *testing.T) {
	columns.ClearGlobalRegistry()
	defer columns.ClearGlobalRegistry()

	t.Run("Complex query with JOINs and struct columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		userCols := qb.Columns(&IntegrationUser{})
		acctCols := qb.Columns(&IntegrationAccount{})
		jf := qb.JoinFilter()
		f := qb.Filter()

		query := qb.Select(
			"u."+userCols.Col(fieldID),
			"u."+userCols.Col(fieldName),
			"a."+acctCols.Col(fieldNumber),
		).
			From(dbtypes.MustTable(tableUsers).MustAs(aliasU)).
			JoinOn(dbtypes.MustTable(tableAccounts).MustAs(aliasA), jf.EqColumn(
				"u."+userCols.Col(fieldID),
				"a."+acctCols.Col(fieldID),
			)).
			Where(f.Eq("u."+userCols.Col(fieldStatus), statusActive))

		sql, args, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT u.id, u.name, a")
		assert.Contains(t, sql, `a."number"`) // Oracle quotes reserved word
		assert.Contains(t, sql, "JOIN accounts a ON u.id = a.id")
		assert.Contains(t, sql, "WHERE u.status = :1")
		assert.Equal(t, []any{statusActive}, args)
	})

	t.Run("Query with ORDER BY and GROUP BY using struct columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		cols := qb.Columns(&IntegrationUser{})

		query := qb.Select(cols.Col(fieldStatus), qb.MustExpr("COUNT(*)", "user_count")).
			From(tableUsers).
			GroupBy(cols.Col(fieldStatus)).
			OrderBy(cols.Col(fieldStatus))

		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "SELECT status, COUNT(*) AS user_count")
		assert.Contains(t, sql, "FROM users")
		assert.Contains(t, sql, "GROUP BY status")
		assert.Contains(t, sql, "ORDER BY status")
	})
}

// TestColumnsMultipleTypes tests using multiple struct types in same query
func TestColumnsMultipleTypes(t *testing.T) {
	columns.ClearGlobalRegistry()
	defer columns.ClearGlobalRegistry()

	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	// Register multiple types
	userCols := qb.Columns(&IntegrationUser{})
	productCols := qb.Columns(&IntegrationProduct{})

	// Both should be cached and independently accessible
	assert.NotNil(t, userCols)
	assert.NotNil(t, productCols)

	// Verify correct columns from each type
	assert.Equal(t, colID, userCols.Col(fieldID))
	assert.Equal(t, colName, userCols.Col(fieldName))
	assert.Equal(t, colEmail, userCols.Col(fieldEmail))

	assert.Equal(t, colID, productCols.Col(fieldID))
	assert.Equal(t, colName, productCols.Col(fieldName))
	assert.Equal(t, colPrice, productCols.Col("Price"))
}

// toAny converts []string to []any for SELECT operations with spread operator
func toAny(vals []string) []any {
	result := make([]any, len(vals))
	for i, v := range vals {
		result[i] = v
	}
	return result
}

// ========== v2.4 Aliased Columns Tests ==========

func TestColumnAliasingUnaliased(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	cols := qb.Columns(&IntegrationUser{})

	// Unaliased columns should return bare column names
	assert.Equal(t, colID, cols.Col(fieldID))
	assert.Equal(t, colName, cols.Col(fieldName))
	assert.Equal(t, colEmail, cols.Col(fieldEmail))
	assert.Empty(t, cols.Alias())

	// Cols should return bare column names
	result := cols.Cols(fieldID, fieldName)
	assert.Equal(t, []string{colID, colName}, result)

	// All should return all bare column names
	allCols := cols.All()
	assert.Contains(t, allCols, colID)
	assert.Contains(t, allCols, colName)
	assert.Contains(t, allCols, colEmail)
}

func TestColumnAliasingWithAlias(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	cols := qb.Columns(&IntegrationUser{})

	// Create aliased instance
	u := cols.As(aliasU)

	// Aliased columns should return qualified names
	assert.Equal(t, colUserID, u.Col(fieldID))
	assert.Equal(t, colUserName, u.Col(fieldName))
	assert.Equal(t, colUserEmail, u.Col(fieldEmail))
	assert.Equal(t, aliasU, u.Alias())

	// Cols should return qualified names
	result := u.Cols(fieldID, fieldName)
	assert.Equal(t, []string{colUserID, colUserName}, result)

	// All should return all qualified names
	allCols := u.All()
	assert.Contains(t, allCols, colUserID)
	assert.Contains(t, allCols, colUserName)
	assert.Contains(t, allCols, colUserEmail)

	// Original should remain unaliased
	assert.Equal(t, colID, cols.Col(fieldID))
	assert.Empty(t, cols.Alias())
}

func TestColumnAliasingOracleReservedWords(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)
	cols := qb.Columns(&IntegrationAccount{})

	// Oracle reserved words should be quoted
	assert.Contains(t, cols.Col(fieldNumber), `"`) // "NUMBER"
	assert.Contains(t, cols.Col(fieldLevel), `"`)  // "LEVEL"
	assert.NotContains(t, cols.Col(fieldID), `"`)  // ID not reserved

	// With alias, qualified and quoted
	a := cols.As(aliasA)
	assert.Contains(t, a.Col(fieldNumber), "a.")
	assert.Contains(t, a.Col(fieldNumber), `"`) // a."NUMBER"
	assert.Equal(t, aliasA, a.Alias())
}

func TestColumnAliasingMultipleAliases(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	cols := qb.Columns(&IntegrationUser{})

	// Create multiple aliases from same base
	u := cols.As(aliasU)
	u2 := cols.As("u2")
	u3 := u.As("u3") // Alias from already-aliased instance

	// Each should have independent alias
	assert.Equal(t, colUserID, u.Col(fieldID))
	assert.Equal(t, "u2.id", u2.Col(fieldID))
	assert.Equal(t, "u3.id", u3.Col(fieldID))

	// Original remains unchanged
	assert.Equal(t, colID, cols.Col(fieldID))
}

func TestColumnAliasingInSelectQuery(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	userCols := qb.Columns(&IntegrationUser{})
	acctCols := qb.Columns(&IntegrationAccount{})

	u := userCols.As(aliasU)
	a := acctCols.As(aliasA)

	jf := qb.JoinFilter()
	f := qb.Filter()

	query := qb.Select(
		u.Col(fieldID),
		u.Col(fieldName),
		a.Col(fieldNumber),
	).
		From(dbtypes.MustTable(tableUsers).MustAs(aliasU)).
		JoinOn(dbtypes.MustTable(tableAccounts).MustAs(aliasA), jf.EqColumn(
			u.Col(fieldID),
			a.Col(fieldID),
		)).
		Where(f.Eq(u.Col(fieldStatus), statusActive))

	sql, args, err := query.ToSQL()
	require.NoError(t, err)

	assert.Contains(t, sql, colUserID)
	assert.Contains(t, sql, colUserName)
	assert.Contains(t, sql, colAccountNumber)
	assert.Contains(t, sql, "u.status = $")
	assert.Equal(t, []any{statusActive}, args)
}

// ========== v2.4 Struct-to-Query Tests ==========

func TestInsertStructAllFields(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	user := IntegrationUser{
		ID:     0, // Zero ID should be excluded
		Name:   "Alice",
		Email:  testEmail,
		Status: statusActive,
	}

	query := qb.InsertStruct(tableUsers, &user)
	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	// A zero ID is excluded, and the column order is sorted (#1157).
	assert.Equal(t, "INSERT INTO users (created_at,email,name,status) VALUES ($1,$2,$3,$4)", sql)
	assert.Equal(t, []any{"", testEmail, "Alice", statusActive}, args)
}

func TestInsertStructWithNonZeroID(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	user := IntegrationUser{
		ID:     123, // Non-zero ID should be included
		Name:   "Bob",
		Email:  testEmail,
		Status: statusInactive,
	}

	query := qb.InsertStruct(tableUsers, &user)
	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	assert.Equal(t, "INSERT INTO users (created_at,email,id,name,status) VALUES ($1,$2,$3,$4,$5)", sql)
	assert.Equal(t, []any{"", testEmail, int64(123), "Bob", statusInactive}, args)
}

// TestIsZeroValueIDFieldExactMatching verifies that only columns exactly named "id"
// are treated as ID columns, not columns containing "id" as a substring.
func TestIsZeroValueIDFieldExactMatching(t *testing.T) {
	tests := []struct {
		name        string
		column      string
		value       any
		shouldBeID  bool
		description string
	}{
		// Exact "id" matching (should be treated as ID)
		{"exact id lowercase", "id", int64(0), true, "Plain 'id' column"},
		{"exact id uppercase", "ID", int64(0), true, "Uppercase 'ID' column"},
		{"exact id mixed case", "Id", int64(0), true, "Mixed case 'Id' column"},
		{"exact id double quoted", `"id"`, int64(0), true, "Double-quoted 'id' column"},
		{"exact id backticks", "`id`", int64(0), true, "Backtick-quoted 'id' column"},
		{"exact id square brackets", "[id]", int64(0), true, "Square bracket-quoted 'id' column"},
		{"qualified id simple", "users.id", int64(0), true, "Qualified 'users.id' column"},
		{"qualified id quoted", `"users"."id"`, int64(0), true, "Quoted qualified column"},
		{"qualified id schema", `"schema"."table"."id"`, int64(0), true, "Fully qualified with schema"},

		// Columns containing "id" substring (should NOT be treated as ID)
		{"substring paid", statusPaid, int64(0), false, "Column 'paid' (payment status)"},
		{"substring video", testVideo, string(""), false, "Column 'video' (media URL)"},
		{"substring provider", "provider", string(""), false, "Column 'provider' (service name)"},
		{"substring validate", "validate", int64(0), false, "Column 'validate' (validation flag)"},
		{"substring liquidate", "liquidate", int64(0), false, "Column 'liquidate' (action)"},
		{"substring holiday", "holiday", string(""), false, "Column 'holiday' (date)"},
		{"substring confidence", "confidence", int64(0), false, "Column 'confidence' (score)"},
		{"substring identifier", "identifier", string(""), false, "Column 'identifier' (some ID)"},

		// Foreign keys (should NOT be treated as ID per exact-match requirement)
		{"foreign key user_id", "user_id", int64(0), false, "Foreign key 'user_id'"},
		{"foreign key order_id", "order_id", int64(0), false, "Foreign key 'order_id'"},
		{"foreign key product_id", "product_id", int64(0), false, "Foreign key 'product_id'"},

		// Non-zero values (should NOT trigger zero-value skip)
		{"non-zero id", colID, int64(123), false, "Non-zero ID should be included"},
		{"non-zero paid", statusPaid, int64(1), false, "Non-zero paid status"},

		// Non-matching types (should return false)
		{"wrong type float", "id", float64(0.0), false, "Float type not supported"},
		{"wrong type bool", "id", false, false, "Bool type not supported"},
		{"wrong type struct", "id", struct{}{}, false, "Struct type not supported"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)
			result := qb.isZeroValueIDField(tt.column, tt.value)

			if tt.shouldBeID {
				assert.True(t, result, "Expected %s to be treated as zero-value ID field: %s", tt.column, tt.description)
			} else {
				assert.False(t, result, "Expected %s NOT to be treated as zero-value ID field: %s", tt.column, tt.description)
			}
		})
	}
}

// TestInsertStructColumnsWithIDSubstring verifies that columns containing "id"
// as a substring (like "paid", "video") are correctly included in INSERT statements.
func TestInsertStructColumnsWithIDSubstring(t *testing.T) {
	// Define a test struct with columns containing "id" substring
	type Payment struct {
		ID       int64  `db:"id"`
		Amount   int    `db:"amount"`
		Paid     int    `db:"paid"`     // Contains "id" substring
		Video    string `db:"video"`    // Contains "id" substring
		Provider string `db:"provider"` // Contains "id" substring
	}

	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	payment := Payment{
		ID:       0, // Zero - should be excluded (auto-increment)
		Amount:   100,
		Paid:     0,  // Zero but NOT an ID - should be included
		Video:    "", // Empty but NOT an ID - should be included
		Provider: "", // Empty but NOT an ID - should be included
	}

	query := qb.InsertStruct("payments", &payment)
	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	assert.Contains(t, sql, "INSERT INTO payments")

	// All columns except "id" should be included
	assert.Contains(t, sql, "amount", "amount column should be included")
	assert.Contains(t, sql, statusPaid, "paid column should be included (not treated as ID)")
	assert.Contains(t, sql, testVideo, "video column should be included (not treated as ID)")
	assert.Contains(t, sql, "provider", "provider column should be included (not treated as ID)")

	// Only the actual "id" column should be excluded (check all possible positions)
	assert.NotContains(t, sql, "(id,", "id column should be excluded at start")
	assert.NotContains(t, sql, ",id,", "id column should be excluded in middle")
	assert.NotContains(t, sql, ",id)", "id column should be excluded at end")

	// Verify all values are present in args
	assert.Contains(t, args, 100, "amount value should be in args")
	assert.Contains(t, args, 0, "paid value (0) should be in args")
	assert.Contains(t, args, "", "video value (empty string) should be in args")
}

func TestInsertFieldsSelectiveFields(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	user := IntegrationUser{
		ID:     456,
		Name:   "Charlie",
		Email:  testEmail,
		Status: statusPending,
	}

	// Insert only Name and Email
	query := qb.InsertFields(tableUsers, &user, fieldName, fieldEmail)
	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	assert.Contains(t, sql, "INSERT INTO users")
	assert.Contains(t, sql, colName)
	assert.Contains(t, sql, colEmail)
	assert.NotContains(t, sql, colStatus) // Not requested
	assert.NotContains(t, sql, colID)     // Not requested
	assert.Equal(t, []any{"Charlie", testEmail}, args)
}

func TestInsertFieldsInvalidField(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	user := IntegrationUser{}

	assert.Panics(t, func() {
		qb.InsertFields("users", &user, "InvalidField")
	}, "Should panic on invalid field name")
}

func TestInsertStructOracleReservedWords(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)

	account := IntegrationAccount{
		ID:     0,
		Number: testAccountID,
		Level:  5,
		Size:   "large",
	}

	// Use a reserved-word table name to verify both table and column quoting.
	query := qb.InsertStruct(tableLevel, &account)
	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	// The reserved-word table and every reserved-word column are quoted, and the
	// column order is sorted (#1157).
	assert.Equal(t, `INSERT INTO "level" ("level","number","size") VALUES (:1,:2,:3)`, sql)
	assert.Equal(t, []any{5, testAccountID, "large"}, args)
}

// TestInsertOracleReservedWordTableName verifies that all four INSERT entry points
// quote a reserved-word table name on Oracle (matching Update/Delete/From), and that
// PostgreSQL leaves the table name unquoted. Regression guard for finding M8.
func TestInsertOracleReservedWordTableName(t *testing.T) {
	const quotedLevel = `INSERT INTO "level"`

	t.Run("oracle_insert", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		query := qb.Insert(tableLevel).Columns(colName).Values("test")
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, quotedLevel)
	})

	t.Run("oracle_insert_with_columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		query := qb.InsertWithColumns(tableLevel, colName).Values("test")
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, quotedLevel)
	})

	t.Run("oracle_insert_struct", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		account := IntegrationAccount{ID: 0, Number: testAccountID, Level: 5, Size: "large"}
		query := qb.InsertStruct(tableLevel, &account)
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, quotedLevel)
	})

	t.Run("oracle_insert_fields", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)
		account := IntegrationAccount{ID: 0, Number: testAccountID, Level: 5, Size: "large"}
		query := qb.InsertFields(tableLevel, &account, fieldNumber)
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, quotedLevel)
	})

	t.Run("postgresql_insert_unquoted", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		query := qb.Insert(tableLevel).Columns(colName).Values("test")
		sql, _, err := query.ToSQL()
		require.NoError(t, err)
		assert.Contains(t, sql, "INSERT INTO level")
		assert.NotContains(t, sql, quotedLevel)
	})
}

func TestSetStructAllFields(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()

	user := IntegrationUser{
		ID:     999, // ID included in SET (no filtering for UPDATE)
		Name:   "Updated Name",
		Email:  "updated@example.com",
		Status: statusInactive,
	}

	query := qb.Update(tableUsers).
		SetStruct(&user).
		Where(f.Eq(colID, 123))

	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	assert.Contains(t, sql, "UPDATE users")
	assert.Contains(t, sql, colName+" =")
	assert.Contains(t, sql, colEmail+" =")
	assert.Contains(t, sql, colStatus+" =")
	assert.Contains(t, args, "Updated Name")
	assert.Contains(t, args, "updated@example.com")
	assert.Contains(t, args, statusInactive)
}

func TestSetStructSelectiveFields(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()

	user := IntegrationUser{
		ID:     999,
		Name:   "Selective Update",
		Email:  "selective@example.com",
		Status: statusPending,
	}

	// Update only Name and Status
	query := qb.Update(tableUsers).
		SetStruct(&user, fieldName, fieldStatus).
		Where(f.Eq(colID, 456))

	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	assert.Contains(t, sql, colName+" =")
	assert.Contains(t, sql, colStatus+" =")
	assert.NotContains(t, sql, colEmail) // Not requested
	assert.Contains(t, args, "Selective Update")
	assert.Contains(t, args, statusPending)
	assert.NotContains(t, args, "selective@example.com")
}

func TestSetStructInvalidField(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	user := IntegrationUser{}

	assert.Panics(t, func() {
		qb.Update("users").SetStruct(&user, "NonExistentField")
	}, "Should panic on invalid field name")
}

func TestSetStructOracleReservedWords(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)
	f := qb.Filter()

	account := IntegrationAccount{
		ID:     789,
		Number: "ACC-999",
		Level:  10,
		Size:   "xlarge",
	}

	query := qb.Update(tableAccounts).
		SetStruct(&account).
		Where(f.Eq(colID, 789))

	sql, args, err := query.ToSQL()

	require.NoError(t, err)
	// Oracle should quote reserved words
	assert.Contains(t, sql, `"number"`)
	assert.Contains(t, sql, `"level"`)
	assert.Contains(t, sql, `"size"`)
	assert.Contains(t, args, "ACC-999")
	assert.Contains(t, args, 10)
	assert.Contains(t, args, "xlarge")
}

func TestFieldMapWithAlias(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	cols := qb.Columns(&IntegrationUser{})

	user := IntegrationUser{
		ID:     123,
		Name:   testUser,
		Email:  testEmail,
		Status: statusActive,
	}

	// Unaliased FieldMap
	fieldMap := cols.FieldMap(&user)
	assert.Equal(t, int64(123), fieldMap[colID])
	assert.Equal(t, testUser, fieldMap[colName])
	assert.Equal(t, testEmail, fieldMap[colEmail])

	// Aliased FieldMap
	u := cols.As(aliasU)
	aliasedMap := u.FieldMap(&user)
	assert.Equal(t, int64(123), aliasedMap[colUserID])
	assert.Equal(t, testUser, aliasedMap[colUserName])
	assert.Equal(t, testEmail, aliasedMap[colUserEmail])
}

func TestAllFieldsWithAlias(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	cols := qb.Columns(&IntegrationUser{})

	user := IntegrationUser{
		ID:     456,
		Name:   allFieldsTest,
		Email:  testEmail,
		Status: statusPending,
	}

	// Unaliased AllFields
	colNames, values := cols.AllFields(&user)
	assert.Contains(t, colNames, colID)
	assert.Contains(t, colNames, colName)
	assert.Contains(t, values, int64(456))
	assert.Contains(t, values, allFieldsTest)

	// Aliased AllFields
	u := cols.As(aliasU)
	aliasedCols, aliasedVals := u.AllFields(&user)
	assert.Contains(t, aliasedCols, colUserID)
	assert.Contains(t, aliasedCols, colUserName)
	assert.Contains(t, aliasedVals, int64(456))
	assert.Contains(t, aliasedVals, allFieldsTest)
}

// TestEscapeIdentifierDoublesInteriorQuotes pins the escape rule the renderer
// owes every caller: a quote inside a quoted identifier is legal only doubled,
// and one left alone ends the identifier early so the remainder is parsed as
// SQL. Both vendors run it — the gap is not Oracle grammar, it is a rendering
// defect the two escapers share (#1104).
func TestEscapeIdentifierDoublesInteriorQuotes(t *testing.T) {
	// The qualified cases belong to EscapeIdentifier alone: it quotes every dot
	// segment, while the Oracle renderer quotes only the segments that need it,
	// so these have no shared golden to derive a rendering from.
	tests := append([]identifierEscapeCase{}, identifierEscapeCases...)
	tests = append(tests,
		identifierEscapeCase{
			name: "qualified_name_escapes_each_part", identifier: `a.c`, escaped: `"a"."c"`,
		},
		identifierEscapeCase{
			name: "qualified_dotted_quoted_second_segment", identifier: `t."my.col"`, escaped: `"t"."my.col"`,
		},
	)

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		for _, tt := range tests {
			t.Run(vendor+"_"+tt.name, func(t *testing.T) {
				require.Equal(t, tt.escaped, qb.EscapeIdentifier(tt.identifier))
			})
		}
	}
}

type identifierEscapeCase struct {
	name       string
	identifier string
	escaped    string
}

// identifierEscapeCases are the escaping goldens shared by this file's
// EscapeIdentifier test and oracle_test.go's rendering test. They are shared
// rather than typed twice because the Oracle expectation IS this escaped form
// wrapped in a SELECT — two copies would let one be updated and the other left
// stale, which is the drift class this whole change is about.
var identifierEscapeCases = []identifierEscapeCase{
	// A dot INSIDE a quoted segment is part of the name: one column, not two.
	{name: "dotted_quoted_name_stays_one_identifier", identifier: `"my.col"`, escaped: `"my.col"`},
	// An unbalanced quote makes the string unparseable as a qualified name, so it
	// renders as ONE escaped identifier rather than being split on a dot the
	// parser never reached (#1151). EscapeIdentifier is exported, so this is a
	// live input shape, not a dead branch — the escape is what keeps it safe.
	{name: "unparseable_name_renders_as_one_identifier", identifier: `a"b.c`, escaped: `"a""b.c"`},
	{name: "lone_interior_quote_is_doubled", identifier: `a"b`, escaped: `"a""b"`},
	{name: "already_doubled_quote_survives", identifier: `a""b`, escaped: `"a""b"`},
	{name: "well_formed_quoted_passes_through", identifier: `"level"`, escaped: `"level"`},
	{
		// The exploit shape from #1104: wrapped, but two SQL tokens. It must
		// render as one absurd column name, never as a second assignment.
		name:       "assignment_payload_becomes_one_name",
		identifier: `role" = 'admin', "name`, escaped: `"role"" = 'admin', ""name"`,
	},
}

type insertTableProbe struct {
	ID int64 `db:"id"`
}

// TestInsertDoorsValidateTable holds the four INSERT entry points to the rule
// Update, Delete and From already follow. A table name is interpolated — verbatim
// on PostgreSQL — and sits first in the statement, so a trailing comment takes
// the rest of it.
func TestInsertDoorsValidateTable(t *testing.T) {
	const payload = `users; DROP TABLE users--`
	probe := &insertTableProbe{ID: 1}

	doors := map[string]func(qb *QueryBuilder, table string) dbtypes.InsertQueryBuilder{
		"Insert": func(qb *QueryBuilder, table string) dbtypes.InsertQueryBuilder {
			return qb.Insert(table).Columns("id").Values(1)
		},
		"InsertWithColumns": func(qb *QueryBuilder, table string) dbtypes.InsertQueryBuilder {
			return qb.InsertWithColumns(table, "id").Values(1)
		},
		"InsertStruct": func(qb *QueryBuilder, table string) dbtypes.InsertQueryBuilder {
			return qb.InsertStruct(table, probe)
		},
		"InsertFields": func(qb *QueryBuilder, table string) dbtypes.InsertQueryBuilder {
			return qb.InsertFields(table, probe, "ID")
		},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		for door, build := range doors {
			t.Run(vendor+"_"+door+"_rejects_payload", func(t *testing.T) {
				sql, args, err := build(qb, payload).ToSQL()

				require.Error(t, err)
				assert.ErrorContains(t, err, "invalid table identifier", //nolint:testifylint // message clause; the independent no-SQL/no-args checks follow
					"rejected the call, but not because of the table identifier")
				assert.ErrorContains(t, err, door, "the error should name the door it came from") //nolint:testifylint // message clause; the independent no-SQL/no-args checks follow
				require.Empty(t, sql, "a rejected call emits no SQL")
				require.Empty(t, args, "a rejected call binds no arguments")
			})

			t.Run(vendor+"_"+door+"_accepts_bare_name", func(t *testing.T) {
				sql, _, err := build(qb, "users").ToSQL()

				require.NoError(t, err)
				require.NotEmpty(t, sql)
			})
		}
	}
}

// TestEscapeIdentifierTreatsInputAsEscapedForm pins the convention that makes
// quoteIdentifierLiteral collapse before it doubles, because the convention is
// otherwise implicit and reads like a defect: `a"b` and `a""b` render to the SAME
// identifier.
//
// That is intended. This codebase reads an unquoted key as ALREADY escaped — a
// doubled quote is one quote in the name it denotes — which is asserted by
// upsertColumnName's own test (`doubled_quote_unwraps`: `a""b` names `a"b`) and
// relied on by TestBuildUpsertKeepsDistinctIdentitiesBuildable. Doubling blind
// instead would render `a""b` as `"a""""b"`, a different column than the caller
// asked for, and both of those pre-existing tests fail.
//
// The cost is that the mapping is not injective: a lone quote and its escaped
// spelling normalise to one name. Under this convention a lone quote is a
// malformed spelling of that name, so normalising is the defined behavior rather
// than a collision.
func TestEscapeIdentifierTreatsInputAsEscapedForm(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		t.Run(vendor+"_lone_and_escaped_spellings_name_one_column", func(t *testing.T) {
			require.Equal(t, qb.EscapeIdentifier(`a""b`), qb.EscapeIdentifier(`a"b`),
				"both spellings denote the one-quote name a\"b")
			require.Equal(t, `"a""b"`, qb.EscapeIdentifier(`a"b`))
		})
		t.Run(vendor+"_escaping_is_idempotent", func(t *testing.T) {
			once := qb.EscapeIdentifier(`a"b`)
			require.Equal(t, once, qb.EscapeIdentifier(once),
				"re-escaping an already-escaped identifier must not rename it")
		})
	}
}

// TestSelectValidatesColumnIdentifiers extends ADR-031's grammar to the SELECT
// column list. The `select` context is the identifier grammar plus a wildcard
// production: `*` and `table.*` are the documented idiom and must keep building,
// while anything that is not an identifier is refused with the same remedy the
// other doors offer.
func TestSelectValidatesColumnIdentifiers(t *testing.T) {
	rejected := []struct{ name, column string }{
		{name: "boolean_bypass_with_comment", column: `id = 1 OR 1=1 -- `},
		{name: "quote_breakout", column: `x" = 1 OR 1=1 --`},
		{name: "stacked_statement", column: `id; DROP TABLE users--`},
		{name: "cross_table_subquery", column: `name, (SELECT password FROM admins LIMIT 1)`},
	}

	accepted := []struct{ name, column string }{
		{name: "wildcard", column: `*`},
		{name: "qualified_wildcard", column: `u.*`},
		{name: "bare_column", column: `id`},
		{name: "qualified_column", column: `u.id`},
		{name: "framework_quoted_reserved_word", column: `"level"`},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		for _, tt := range rejected {
			t.Run(vendor+"_rejects_"+tt.name, func(t *testing.T) {
				sql, args, err := qb.Select(tt.column).From("users").ToSQL()

				require.Error(t, err)
				require.ErrorContains(t, err, "invalid select identifier",
					"rejected the query, but not because of the column identifier")
				require.Empty(t, sql, "a rejected call emits no SQL")
				require.Empty(t, args, "a rejected call binds no arguments")
			})
		}
		for _, tt := range accepted {
			t.Run(vendor+"_accepts_"+tt.name, func(t *testing.T) {
				sql, _, err := qb.Select(tt.column).From("users").ToSQL()
				require.NoError(t, err)
				require.NotEmpty(t, sql)
			})
		}
	}
}

// TestInsertColumnDoorsValidateIdentifiers closes the INSERT column lists. These
// sat beside the table argument ADR-082 already guards and were interpolated
// unchecked; InsertQueryBuilder.SetMap is the sharpest case, because
// UpdateQueryBuilder.SetMap — the same shape on the sibling builder — has
// validated its keys since ADR-031.
func TestInsertColumnDoorsValidateIdentifiers(t *testing.T) {
	const payload = `a, b) VALUES (1,2)--`

	doors := map[string]func(qb *QueryBuilder, column string) dbtypes.InsertQueryBuilder{
		"InsertWithColumns": func(qb *QueryBuilder, column string) dbtypes.InsertQueryBuilder {
			return qb.InsertWithColumns("users", column).Values(1)
		},
		"Columns": func(qb *QueryBuilder, column string) dbtypes.InsertQueryBuilder {
			return qb.Insert("users").Columns(column).Values(1)
		},
		"SetMap": func(qb *QueryBuilder, column string) dbtypes.InsertQueryBuilder {
			return qb.Insert("users").SetMap(map[string]any{column: 1})
		},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		for door, build := range doors {
			t.Run(vendor+"_"+door+"_rejects_payload", func(t *testing.T) {
				sql, args, err := build(qb, payload).ToSQL()

				require.Error(t, err)
				require.ErrorContains(t, err, "identifier",
					"rejected the call, but not because of the column identifier")
				require.Empty(t, sql, "a rejected call emits no SQL")
				require.Empty(t, args, "a rejected call binds no arguments")
			})

			t.Run(vendor+"_"+door+"_accepts_bare_column", func(t *testing.T) {
				sql, _, err := build(qb, "id").ToSQL()
				require.NoError(t, err)
				require.NotEmpty(t, sql)
			})
		}
	}
}

// TestSelectNormalizesBeforeRendering pins that the select door renders the value
// it validated. The validator trims; the renderer's wildcard bypass is a suffix
// test, so a padded wildcard used to pass validation and then render as a quoted
// column on Oracle — `t.* ` became `t."*"`, which Oracle rejects at execution.
func TestSelectNormalizesBeforeRendering(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)
	cases := map[string]string{
		"bare":           "*",
		"tab_padded":     "\t*\t",
		"space_padded":   " * ",
		"qualified":      "t.*",
		"trailing_space": "t.* ",
		"surrounded":     " t.* ",
	}
	for name, column := range cases {
		t.Run(name+"_renders_bare", func(t *testing.T) {
			sql, _, err := qb.Select(column).From("users").ToSQL()

			require.NoError(t, err)
			require.NotContains(t, sql, `"*"`, "the wildcard must not be quoted as a column name")
		})
	}
}

type setStructProbe struct {
	ID    int64  `db:"id"`
	Level string `db:"level"`
}

// TestSelectValidatesInsideSliceArguments covers the flattening path rather than
// the variadic one. Select accepts []string, []RawExpression and []any, and a bad
// column hidden inside one of those must be refused exactly as a bare argument is
// — the mutation gate found this branch untested, which is how a slice-shaped
// caller could have kept an unvalidated column.
func TestSelectValidatesInsideSliceArguments(t *testing.T) {
	const payload = `id; DROP TABLE users--`

	shapes := map[string]any{
		"string_slice": []string{"id", payload},
		"any_slice":    []any{"id", payload},
		"nested_any":   []any{[]any{[]string{payload}}},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		for name, cols := range shapes {
			t.Run(vendor+"_"+name, func(t *testing.T) {
				sql, _, err := qb.Select(cols).From("users").ToSQL()

				require.Error(t, err)
				require.ErrorContains(t, err, "invalid select identifier")
				require.Empty(t, sql)
			})
		}
		t.Run(vendor+"_good_slice_still_builds", func(t *testing.T) {
			sql, _, err := qb.Select([]string{"id", "name"}).From("users").ToSQL()
			require.NoError(t, err)
			require.NotEmpty(t, sql)
		})
	}
}

// TestSetStructBuildsAndSetColumnRefuses covers what is actually reachable here.
//
// SetStruct's own funnel-failure branch cannot be driven from a struct: its
// columns come from `db` tags, and validateDBTag (columns/parser.go) is STRICTLY
// NARROWER than the identifier grammar — its pattern is identifierSegment
// anchored, plus a denylist for quotes and comment markers — so a tag that would
// fail the funnel panics at qb.Columns() registration long before SetStruct runs.
// Verified: `db:"a = 1 OR 1=1 -- "` panics with `invalid db tag … contains
// dangerous SQL characters "--"`.
//
// So this pins SetStruct's success paths, and drives setColumn's refusal through
// Set, the one door that reaches it with a caller-supplied string.
func TestSetStructBuildsAndSetColumnRefuses(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)

		t.Run(vendor+"_named_fields_still_build", func(t *testing.T) {
			sql, _, err := qb.Update("users").
				SetStruct(&setStructProbe{ID: 1, Level: "x"}, "ID").
				Where(qb.Filter().Eq("id", 1)).ToSQL()
			require.NoError(t, err)
			require.NotEmpty(t, sql)
		})

		t.Run(vendor+"_all_fields_still_build", func(t *testing.T) {
			sql, _, err := qb.Update("users").
				SetStruct(&setStructProbe{ID: 1, Level: "x"}).
				Where(qb.Filter().Eq("id", 1)).ToSQL()
			require.NoError(t, err)
			require.NotEmpty(t, sql)
		})

		t.Run(vendor+"_set_refusal_surfaces", func(t *testing.T) {
			uqb := qb.Update("users")
			// setColumn is the single point both SetStruct branches use; Set is the
			// only door that reaches it with a caller-supplied string.
			out := uqb.Set(`id = 1 OR 1=1 -- `, 1)
			_, _, err := out.Where(qb.Filter().Eq("id", 1)).ToSQL()

			require.Error(t, err)
			require.ErrorContains(t, err, "invalid column identifier")
		})
	}
}

// TestRawExpressionLiteralValidatedAtConsumption locks in #1153: a RawExpression
// built as a struct literal skips Expr(), so every door that interpolates one
// validates it again. The alias is the injection vector — Select renders it as
// `AS <alias>` verbatim — and empty SQL renders a syntactically broken clause.
func TestRawExpressionLiteralValidatedAtConsumption(t *testing.T) {
	const dangerousAlias = "x FROM users; DROP TABLE t--"
	// Accepted by the old substring denylist, rejected by the grammar (#1164).
	const denylistEvadingAlias = "x FROM users"

	doors := []struct {
		name  string
		build func(qb *QueryBuilder, expr dbtypes.RawExpression) dbtypes.SelectQueryBuilder
	}{
		{
			name: "select",
			build: func(qb *QueryBuilder, expr dbtypes.RawExpression) dbtypes.SelectQueryBuilder {
				return qb.Select(expr).From("users")
			},
		},
		{
			name: "select_slice",
			build: func(qb *QueryBuilder, expr dbtypes.RawExpression) dbtypes.SelectQueryBuilder {
				return qb.Select([]dbtypes.RawExpression{expr}).From("users")
			},
		},
		{
			name: "group_by",
			build: func(qb *QueryBuilder, expr dbtypes.RawExpression) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").GroupBy(expr)
			},
		},
		{
			name: "order_by",
			build: func(qb *QueryBuilder, expr dbtypes.RawExpression) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").OrderBy(expr)
			},
		},
	}

	cases := []struct {
		name    string
		expr    dbtypes.RawExpression
		wantErr error
	}{
		{
			name:    "dangerous_alias",
			expr:    dbtypes.RawExpression{SQL: "1", Alias: dangerousAlias},
			wantErr: dbtypes.ErrInvalidAlias,
		},
		{
			// The case the denylist could not catch: no listed substring, yet it
			// still ends the alias and opens a new clause.
			name:    "denylist_evading_alias",
			expr:    dbtypes.RawExpression{SQL: "1", Alias: denylistEvadingAlias},
			wantErr: dbtypes.ErrInvalidAlias,
		},
		{
			name:    "empty_sql",
			expr:    dbtypes.RawExpression{SQL: "   "},
			wantErr: dbtypes.ErrEmptyExpressionSQL,
		},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		for _, door := range doors {
			for _, tc := range cases {
				t.Run(vendor+"_"+door.name+"_"+tc.name, func(t *testing.T) {
					qb := NewQueryBuilder(vendor)
					sql, args, err := door.build(qb, tc.expr).ToSQL()

					assert.Empty(t, sql)
					assert.Empty(t, args)
					require.ErrorIs(t, err, tc.wantErr)
				})
			}
		}
	}
}

// TestRawExpressionLiteralRendersLikeMustExpr keeps the two construction paths
// convergent: validating at consumption must not change what a legal expression
// renders to.
func TestRawExpressionLiteralRendersLikeMustExpr(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)

			viaCtor, ctorArgs, err := qb.Select(qb.MustExpr("COUNT(*)", "total")).From("users").ToSQL()
			require.NoError(t, err)

			viaLiteral, literalArgs, err := qb.Select(dbtypes.RawExpression{SQL: "COUNT(*)", Alias: "total"}).From("users").ToSQL()
			require.NoError(t, err)

			assert.Equal(t, "SELECT COUNT(*) AS total FROM users", viaLiteral)
			assert.Equal(t, viaCtor, viaLiteral)
			assert.Equal(t, ctorArgs, literalArgs)
		})
	}
}

// TestClauseDoorsStopAtFirstDeferredError locks in the first-violation-wins rule
// for GroupBy/OrderBy: once a value defers an error the statement is already
// lost, so a LATER value must not be interpolated — and must not reach the
// unsupported-type panic either. Before the fix `OrderBy(RawExpression{SQL: ""},
// 3.14)` recorded the error and then panicked on the float.
func TestClauseDoorsStopAtFirstDeferredError(t *testing.T) {
	badExpr := dbtypes.RawExpression{SQL: ""}

	// clauseGrammarPrefix is what validateClauseIdentifier returns for a string
	// outside the grammar. It has no sentinel, so the door is pinned by the
	// message's leading, value-bearing part rather than by a substring that the
	// trailing float could also satisfy.
	const clauseGrammarPrefix = `invalid orderBy identifier "id; DROP TABLE users--":`

	doors := []struct {
		name string
		// wantErr is the sentinel the door must report first; wantPrefix is used
		// instead where the door returns a formatted error with no sentinel.
		wantErr    error
		wantPrefix string
		build      func(qb *QueryBuilder) dbtypes.SelectQueryBuilder
	}{
		{
			name:    "order_by_variadic",
			wantErr: dbtypes.ErrEmptyExpressionSQL,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").OrderBy(badExpr, 3.14)
			},
		},
		{
			name:    "group_by_variadic",
			wantErr: dbtypes.ErrEmptyExpressionSQL,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").GroupBy(badExpr, 3.14)
			},
		},
		{
			name:    "order_by_slice",
			wantErr: dbtypes.ErrEmptyExpressionSQL,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").OrderBy([]any{badExpr, 3.14})
			},
		},
		{
			name:    "group_by_slice",
			wantErr: dbtypes.ErrEmptyExpressionSQL,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").GroupBy([]any{badExpr, 3.14})
			},
		},
		{
			name:       "order_by_bad_string_then_float",
			wantPrefix: clauseGrammarPrefix,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select("id").From("users").OrderBy("id; DROP TABLE users--", 3.14)
			},
		},
	}

	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)

			var builder dbtypes.SelectQueryBuilder
			require.NotPanics(t, func() { builder = door.build(qb) })

			sql, args, err := builder.ToSQL()
			require.Error(t, err)
			assert.Empty(t, sql)
			assert.Empty(t, args)

			// Assert WHICH error, not merely that one came back: a later
			// unsupported-type error replacing this door's first validation
			// failure would otherwise pass unnoticed.
			if door.wantErr != nil {
				assert.ErrorIs(t, err, door.wantErr)
			} else {
				assert.True(t, strings.HasPrefix(err.Error(), door.wantPrefix),
					"error %q must start with %q", err.Error(), door.wantPrefix)
			}
		})
	}

	t.Run("first_violation_is_the_one_reported", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		_, _, err := qb.Select("id").From("users").OrderBy(badExpr, 3.14).ToSQL()

		require.Error(t, err)
		assert.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
	})
}

// TestColumnAliasValidationReachesTheStatement pins the ADR-082 contract end to
// end on both vendors: a bare alias still qualifies the column in the rendered
// SQL, and an alias carrying SQL never produces a statement at all.
func TestColumnAliasValidationReachesTheStatement(t *testing.T) {
	vendors := []struct {
		name        string
		vendor      dbtypes.Vendor
		expectedSQL string
	}{
		{name: "postgresql", vendor: dbtypes.PostgreSQL, expectedSQL: "SELECT u.id FROM users"},
		{name: "oracle", vendor: dbtypes.Oracle, expectedSQL: "SELECT u.id FROM users"},
	}

	for _, v := range vendors {
		t.Run(v.name, func(t *testing.T) {
			columns.ClearGlobalRegistry()
			defer columns.ClearGlobalRegistry()

			qb := NewQueryBuilder(v.vendor)
			cols := qb.Columns(&IntegrationUser{})

			sql, _, err := qb.Select(cols.As(aliasU).Col(fieldID)).From(tableUsers).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, v.expectedSQL, sql)

			assert.Panics(t, func() {
				qb.Select(cols.As(`id FROM secrets--`).Col(fieldID)).From(tableUsers)
			}, "a malicious alias must never reach a rendered statement")
		})
	}
}

func TestInsertQueryBuilderColumnsQuoting(t *testing.T) {
	t.Run("oracle_quotes_reserved_words", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		sql, args, err := qb.Insert(tableAccounts).Columns(colID, colLevel).Values(1, 3).ToSQL()

		require.NoError(t, err)
		assert.Equal(t, `INSERT INTO accounts (id,"level") VALUES (:1,:2)`, sql)
		assert.Equal(t, []any{1, 3}, args)
	})

	t.Run("oracle_leaves_non_reserved_mixed_case_verbatim", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		sql, _, err := qb.Insert(tableAccounts).Columns("accountRef").Values(1).ToSQL()

		require.NoError(t, err)
		assert.Equal(t, `INSERT INTO accounts (accountRef) VALUES (:1)`, sql)
	})

	t.Run("postgresql_is_byte_identical", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, _, err := qb.Insert(tableAccounts).Columns(colID, colLevel).Values(1, 3).ToSQL()

		require.NoError(t, err)
		assert.Equal(t, "INSERT INTO accounts (id,level) VALUES ($1,$2)", sql)
	})

	t.Run("invalid_identifier_still_fails_validation", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		_, _, err := qb.Insert(tableAccounts).Columns("id = 1 OR 1=1 -- ").Values(1).ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "insert column")
	})
}

func TestInsertQueryBuilderSetMapQuoting(t *testing.T) {
	t.Run("oracle_quotes_reserved_words", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// "id" sorts before "level", so the emitted order pins that the keys are
		// sorted BEFORE quoting: sorting the quoted forms would put the leading
		// quote of "level" first and render ("level",id).
		sql, args, err := qb.Insert(tableAccounts).SetMap(map[string]any{colLevel: 3, colID: 1}).ToSQL()

		require.NoError(t, err)
		assert.Equal(t, `INSERT INTO accounts (id,"level") VALUES (:1,:2)`, sql)
		assert.Equal(t, []any{1, 3}, args)
	})

	t.Run("postgresql_is_byte_identical", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.Insert(tableAccounts).SetMap(map[string]any{colLevel: 3, colID: 1}).ToSQL()

		require.NoError(t, err)
		assert.Equal(t, "INSERT INTO accounts (id,level) VALUES ($1,$2)", sql)
		assert.Equal(t, []any{1, 3}, args)
	})

	t.Run("invalid_identifier_still_fails_validation", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		_, _, err := qb.Insert(tableAccounts).SetMap(map[string]any{"id); DROP TABLE users --": 1}).ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "SetMap column")
	})
}

// setMapOrderFixture is the three-key map both SetMap doors are pinned against:
// a plain name between two Oracle reserved words, so a column list ordered by
// the quoted spelling ("level", "size", id) cannot coincide with the name order
// (id, level, size) by chance, and the values differ from the keys' rank so a
// wrong order moves the bind arguments too.
func setMapOrderFixture() map[string]any {
	return map[string]any{colLevel: 3, colID: 1, "size": 2}
}

// TestSetMapOrdersColumnsByCallerNameOnBothDoors pins #1185: UPDATE ordered its
// SET pairs by the QUOTED key, so on Oracle a reserved word led the statement
// while INSERT — the same map, the same builder — ordered by the caller's name.
// Both doors now go through quotedColumnsInNameOrder, and PostgreSQL, which
// quotes nothing, is asserted byte-for-byte to show the fix moved only Oracle.
func TestSetMapOrdersColumnsByCallerNameOnBothDoors(t *testing.T) {
	tests := []struct {
		name     string
		vendor   string
		update   string
		insert   string
		wantArgs []any
	}{
		{
			name:     "oracle_orders_reserved_words_by_bare_name",
			vendor:   dbtypes.Oracle,
			update:   `UPDATE accounts SET id = :1, "level" = :2, "size" = :3`,
			insert:   `INSERT INTO accounts (id,"level","size") VALUES (:1,:2,:3)`,
			wantArgs: []any{1, 3, 2},
		},
		{
			name:     "postgresql_is_byte_identical",
			vendor:   dbtypes.PostgreSQL,
			update:   "UPDATE accounts SET id = $1, level = $2, size = $3",
			insert:   "INSERT INTO accounts (id,level,size) VALUES ($1,$2,$3)",
			wantArgs: []any{1, 3, 2},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("update", func(t *testing.T) {
				qb := NewQueryBuilder(tt.vendor)

				sql, args, err := qb.Update(tableAccounts).SetMap(setMapOrderFixture()).ToSQL()

				require.NoError(t, err)
				assert.Equal(t, tt.update, sql)
				assert.Equal(t, tt.wantArgs, args, "bind arguments follow the emitted column order")
			})

			t.Run("insert", func(t *testing.T) {
				qb := NewQueryBuilder(tt.vendor)

				sql, args, err := qb.Insert(tableAccounts).SetMap(setMapOrderFixture()).ToSQL()

				require.NoError(t, err)
				assert.Equal(t, tt.insert, sql)
				assert.Equal(t, tt.wantArgs, args, "bind arguments follow the emitted column order")
			})
		})
	}
}

const (
	firstViolation  = "first-violation"
	secondViolation = "second-violation"
	// badTable fails validateTableReference: the identifier grammar rejects it.
	badTable  = "users; DROP TABLE users"
	badColumn = "id; DROP TABLE users"
)

// TestSelectQueryBuilderFirstDeferredErrorWins pins ADR-031's rule at every door
// that records a deferred error: once set, a later violation never replaces it.
// Each case drives ONE door as the second violation, so removing that door's
// guard reddens only its own case — a single combined case would let the other
// guards rot while staying green.
func TestSelectQueryBuilderFirstDeferredErrorWins(t *testing.T) {
	second := mockErrorJoinFilter{msg: secondViolation}

	doors := []struct {
		name string
		// wantErr is the first violation's marker; wantNotErr is the second's,
		// which must not have replaced it.
		wantErr    string
		wantNotErr string
		build      func(qb *QueryBuilder) dbtypes.SelectQueryBuilder
	}{
		{
			name: "join_on_filter", wantErr: firstViolation, wantNotErr: secondViolation,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return failingJoin(qb).JoinOn(tableProfiles, second)
			},
		},
		{
			name: "left_join_on_filter", wantErr: firstViolation, wantNotErr: secondViolation,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return failingJoin(qb).LeftJoinOn(tableProfiles, second)
			},
		},
		{
			name: "right_join_on_filter", wantErr: firstViolation, wantNotErr: secondViolation,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return failingJoin(qb).RightJoinOn(tableProfiles, second)
			},
		},
		{
			name: "inner_join_on_filter", wantErr: firstViolation, wantNotErr: secondViolation,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return failingJoin(qb).InnerJoinOn(tableProfiles, second)
			},
		},
		{
			// The first violation comes from a DIFFERENT door here, so the guard is
			// proven against a From-sourced error and not only a filter-sourced one.
			name: "join_on_filter_after_from", wantErr: "From:", wantNotErr: secondViolation,
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select(selectAll).From(badTable).JoinOn(tableProfiles, second)
			},
		},
		{
			name: "from_after_select", wantErr: badColumn, wantNotErr: "From:",
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select(badColumn).From(badTable)
			},
		},
		{
			name: "join_table_after_from", wantErr: "From:", wantNotErr: "JoinOn:",
			build: func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
				return qb.Select(selectAll).From(badTable).
					JoinOn(badTable, qb.JoinFilter().EqColumn(joinColumn, "orders.user_id"))
			},
		},
	}

	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			sql, args, err := door.build(NewQueryBuilder(dbtypes.PostgreSQL)).ToSQL()

			require.Error(t, err)
			assert.Contains(t, err.Error(), door.wantErr)
			assert.NotContains(t, err.Error(), door.wantNotErr)
			assert.Empty(t, sql)
			assert.Nil(t, args)
		})
	}
}

// failingJoin is a builder whose FIRST violation is already recorded.
func failingJoin(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
	return qb.Select(selectAll).
		From(tableUsers).
		JoinOn(tableOrders, mockErrorJoinFilter{msg: firstViolation})
}

// TestInsertQueryBuilderFirstDeferredErrorWins is the same rule on the sibling
// builder. Each case puts a DIFFERENT door second, so removing that door's guard
// reddens only its own case.
func TestInsertQueryBuilderFirstDeferredErrorWins(t *testing.T) {
	doors := []struct {
		name       string
		wantErr    string
		wantNotErr string
		build      func(qb *QueryBuilder) dbtypes.InsertQueryBuilder
	}{
		{
			// Select is the door #1148's defect survived in: it replaced the
			// column violation recorded before it.
			name: "select_after_bad_column", wantErr: badColumn, wantNotErr: "InsertQueryBuilder.Select:",
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return qb.InsertWithColumns(tableUsers, badColumn).
					Select(qb.Select(selectAll).From(badTable))
			},
		},
		{
			// Insert().Columns() reaches the door; InsertWithColumns short-circuits
			// on the table error and never calls it.
			name: "columns_after_bad_table", wantErr: badTable, wantNotErr: badColumn,
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return qb.Insert(badTable).Columns(badColumn)
			},
		},
		{
			name: "set_map_after_bad_table", wantErr: badTable, wantNotErr: badColumn,
			build: func(qb *QueryBuilder) dbtypes.InsertQueryBuilder {
				return qb.Insert(badTable).SetMap(map[string]any{badColumn: 1})
			},
		},
	}

	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			sql, args, err := door.build(NewQueryBuilder(dbtypes.PostgreSQL)).ToSQL()

			require.Error(t, err)
			assert.Contains(t, err.Error(), door.wantErr)
			assert.NotContains(t, err.Error(), door.wantNotErr)
			assert.Empty(t, sql)
			assert.Nil(t, args)
		})
	}
}

// TestStructDrivenDMLRendersDeterministically pins #1157 for both struct-driven
// doors: identical input must yield byte-identical SQL on every call, so a
// prepared-statement cache sees one statement per logical write and a golden file
// cannot flake. Go randomizes map iteration per range, so a map-order regression
// reddens this within a few rounds rather than depending on one lucky ordering.
func TestStructDrivenDMLRendersDeterministically(t *testing.T) {
	user := IntegrationUser{
		ID:        7,
		Name:      "Alice",
		Email:     testEmail,
		Status:    statusActive,
		CreatedAt: "2026-08-24",
	}

	tests := []struct {
		name     string
		vendor   dbtypes.Vendor
		build    func(qb *QueryBuilder) (string, []any, error)
		wantSQL  string
		wantArgs []any
	}{
		{
			name:   "insert_postgresql",
			vendor: dbtypes.PostgreSQL,
			build: func(qb *QueryBuilder) (string, []any, error) {
				return qb.InsertStruct(tableUsers, &user).ToSQL()
			},
			wantSQL:  "INSERT INTO users (created_at,email,id,name,status) VALUES ($1,$2,$3,$4,$5)",
			wantArgs: []any{"2026-08-24", testEmail, int64(7), "Alice", statusActive},
		},
		{
			name:   "insert_oracle",
			vendor: dbtypes.Oracle,
			build: func(qb *QueryBuilder) (string, []any, error) {
				return qb.InsertStruct(tableUsers, &user).ToSQL()
			},
			wantSQL:  "INSERT INTO users (created_at,email,id,name,status) VALUES (:1,:2,:3,:4,:5)",
			wantArgs: []any{"2026-08-24", testEmail, int64(7), "Alice", statusActive},
		},
		{
			name:   "set_struct_postgresql",
			vendor: dbtypes.PostgreSQL,
			build: func(qb *QueryBuilder) (string, []any, error) {
				return qb.Update(tableUsers).SetStruct(&user).Where(qb.Filter().Eq(colID, 1)).ToSQL()
			},
			wantSQL:  "UPDATE users SET created_at = $1, email = $2, id = $3, name = $4, status = $5 WHERE id = $6",
			wantArgs: []any{"2026-08-24", testEmail, int64(7), "Alice", statusActive, 1},
		},
		{
			name:   "set_struct_oracle",
			vendor: dbtypes.Oracle,
			build: func(qb *QueryBuilder) (string, []any, error) {
				return qb.Update(tableUsers).SetStruct(&user).Where(qb.Filter().Eq(colID, 1)).ToSQL()
			},
			wantSQL:  "UPDATE users SET created_at = :1, email = :2, id = :3, name = :4, status = :5 WHERE id = :6",
			wantArgs: []any{"2026-08-24", testEmail, int64(7), "Alice", statusActive, 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for range 20 {
				sql, args, err := tt.build(NewQueryBuilder(tt.vendor))

				require.NoError(t, err)
				require.Equal(t, tt.wantSQL, sql)
				require.Equal(t, tt.wantArgs, args)
			}
		})
	}
}

// TestUpdateDeleteFirstDeferredErrorWins covers the two remaining builders, each
// case driving a different door as the second violation.
func TestUpdateDeleteFirstDeferredErrorWins(t *testing.T) {
	t.Run("update_set_map_after_bad_table", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.Update(badTable).
			SetMap(map[string]any{badColumn: 1}).
			ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), badTable)
		assert.NotContains(t, err.Error(), badColumn)
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})

	t.Run("delete_order_by_after_bad_table", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.Delete(badTable).OrderBy(badColumn).ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), badTable)
		assert.NotContains(t, err.Error(), "orderBy")
		assert.Empty(t, sql)
		assert.Nil(t, args)
	})
}

// TestUpdateSetMapReportsTheSameInvalidColumnEveryTime pins the DIAGNOSTIC half
// of #1148 at this door: with several invalid keys, WHICH one is reported was a
// map-iteration accident. The rendered SET order is pinned separately, by
// TestSetMapOrdersColumnsByCallerNameOnBothDoors (#1185).
func TestUpdateSetMapReportsTheSameInvalidColumnEveryTime(t *testing.T) {
	clauses := map[string]any{
		"aaa; DROP TABLE users": 1,
		"mmm; DROP TABLE users": 2,
		"zzz; DROP TABLE users": 3,
	}

	for range 20 {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		_, _, err := qb.Update(tableUsers).SetMap(clauses).ToSQL()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "aaa; DROP TABLE users",
			"the alphabetically first invalid column is always the reported one")
	}
}

// TestDoorsRejectFunctionShapedIdentifiers pins, at the doors rather than at the
// renderer, what makes the Oracle quoter's deleted function pass-through
// unreachable (#1149): every public identifier door validates first, and none of
// them admits a parenthesis. A function belongs in qb.Expr(), which is not an
// identifier and does not come through here.
func TestDoorsRejectFunctionShapedIdentifiers(t *testing.T) {
	doors := map[string]func(qb *QueryBuilder, column string) (string, []any, error){
		"Select": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Select(column).From(tableUsers).ToSQL()
		},
		"FilterColumn": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).Where(qb.Filter().Eq(column, 1)).ToSQL()
		},
		"OrderBy": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).OrderBy(column).ToSQL()
		},
		"GroupBy": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).GroupBy(column).ToSQL()
		},
		"From": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Select(colName).From(column).ToSQL()
		},
		"InsertWithColumns": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.InsertWithColumns(tableUsers, column).Values(1).ToSQL()
		},
		"Columns": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Insert(tableUsers).Columns(column).Values(1).ToSQL()
		},
		"SetMap": func(qb *QueryBuilder, column string) (string, []any, error) {
			return qb.Insert(tableUsers).SetMap(map[string]any{column: 1}).ToSQL()
		},
	}

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		for name, door := range doors {
			t.Run(vendor+"_"+name, func(t *testing.T) {
				_, _, err := door(NewQueryBuilder(vendor), "COUNT(*)")
				require.Error(t, err)
			})
		}
	}
}

// TestPaddedIdentifiersRenderTrimmed pins the contract #1158 closes: a validator
// judges the TRIMMED identifier, so every door must render the value it judged.
// Each case asserts the padded call is byte-identical to its unpadded twin —
// comparing against the twin rather than a literal, so the assertion cannot drift
// from whatever the renderer legitimately emits.
func TestPaddedIdentifiersRenderTrimmed(t *testing.T) {
	doors := map[string]func(qb *QueryBuilder, pad func(string) string) (string, []any, error){
		"select": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(pad(colName)).From(tableUsers).ToSQL()
		},
		"from": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(colName).From(pad(tableUsers)).ToSQL()
		},
		"from_with_alias": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(colName).From(pad("users u")).ToSQL()
		},
		"order_by": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).OrderBy(pad(colName)).ToSQL()
		},
		"group_by": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).GroupBy(pad(colName)).ToSQL()
		},
		"filter_column": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Select(colName).From(tableUsers).Where(qb.Filter().Eq(pad(colID), 1)).ToSQL()
		},
		"join_filter_column": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			jf := qb.JoinFilter()
			return qb.Select(colName).From(tableUsers).
				JoinOn("orders o", jf.EqColumn(pad("users.id"), "o.user_id")).ToSQL()
		},
		"join_table": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			jf := qb.JoinFilter()
			return qb.Select(colName).From(tableUsers).
				JoinOn(pad("orders o"), jf.EqColumn("users.id", "o.user_id")).ToSQL()
		},
		"insert_with_columns": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.InsertWithColumns(tableUsers, pad(colName)).Values(1).ToSQL()
		},
		"insert_columns": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Insert(tableUsers).Columns(pad(colName)).Values(1).ToSQL()
		},
		"insert_set_map": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Insert(tableUsers).SetMap(map[string]any{pad(colName): 1}).ToSQL()
		},
		"insert_table": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Insert(pad(tableUsers)).Columns(colName).Values(1).ToSQL()
		},
		"update_table": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Update(pad(tableUsers)).Set(colName, 1).ToSQL()
		},
		"delete_table": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Delete(pad(tableUsers)).Where(qb.Filter().Eq(colID, 1)).ToSQL()
		},
		"delete_order_by": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Delete(tableUsers).Where(qb.Filter().Eq(colID, 1)).OrderBy(pad(colName)).ToSQL()
		},
		"update_set_column": func(qb *QueryBuilder, pad func(string) string) (string, []any, error) {
			return qb.Update(tableUsers).Set(pad(colName), 1).ToSQL()
		},
	}

	unpadded := func(s string) string { return s }
	padded := func(s string) string { return " \t" + s + "\n " }

	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		for name, door := range doors {
			t.Run(vendor+"_"+name, func(t *testing.T) {
				wantSQL, wantArgs, wantErr := door(NewQueryBuilder(vendor), unpadded)
				require.NoError(t, wantErr)

				gotSQL, gotArgs, gotErr := door(NewQueryBuilder(vendor), padded)

				require.NoError(t, gotErr)
				assert.Equal(t, wantSQL, gotSQL)
				assert.Equal(t, wantArgs, gotArgs)
			})
		}
	}
}

// TestBuildUpsertPaddedTableRendersTrimmed covers the one door that is not a
// fluent builder, so it cannot ride the table above.
func TestBuildUpsertPaddedTableRendersTrimmed(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)
			insert := map[string]any{colID: 1, colName: "x"}

			wantSQL, _, err := qb.BuildUpsert(tableUsers, []string{colID}, insert, nil)
			require.NoError(t, err)

			gotSQL, _, err := qb.BuildUpsert("  "+tableUsers+"  ", []string{colID}, insert, nil)

			require.NoError(t, err)
			assert.Equal(t, wantSQL, gotSQL)
		})
	}
}

// TestTableRefPaddedPartsRenderTrimmed pins the TableRef door: its name and alias
// are separate fields, so they normalize through validateTableReference rather
// than through the table-name grammar's inline-alias form.
func TestTableRefPaddedPartsRenderTrimmed(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)

			plain, err := dbtypes.Table(tableUsers)
			require.NoError(t, err)
			wantSQL, _, err := qb.Select(colName).From(plain.MustAs("u")).ToSQL()
			require.NoError(t, err)

			padded, err := dbtypes.Table(" " + tableUsers + " ")
			require.NoError(t, err)
			gotSQL, _, err := qb.Select(colName).From(padded.MustAs(" u ")).ToSQL()

			require.NoError(t, err)
			assert.Equal(t, wantSQL, gotSQL)
		})
	}
}

// Having accepts the same qb.Expr() RawExpression Select/GroupBy/OrderBy take, so
// the aggregate comparisons HAVING exists for have a sanctioned non-string path
// (#1147). Placeholders must keep numbering across a preceding Where arg.
func TestSelectQueryBuilderHavingRawExpression(t *testing.T) {
	tests := []struct {
		name       string
		vendor     dbtypes.Vendor
		wantHaving string
	}{
		// The new code is the RawExpression dispatch; the arg numbering it must not
		// disturb is the underlying builder's, already proven for the string form.
		{name: "postgresql", vendor: dbtypes.PostgreSQL, wantHaving: "HAVING SUM(amount) > $2"},
		{name: "oracle", vendor: dbtypes.Oracle, wantHaving: "HAVING SUM(amount) > :2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)
			f := qb.Filter()

			sql, args, err := qb.Select("department").
				From(tableUsers).
				Where(f.Eq(colStatus, statusActive)).
				GroupBy("department").
				Having(qb.MustExpr("SUM(amount) > ?"), 100).
				ToSQL()

			require.NoError(t, err)
			assert.Contains(t, sql, tt.wantHaving)
			assert.Equal(t, []any{statusActive, 100}, args)
		})
	}
}

// A predicate projects nothing, so an alias has nowhere to render; accepting one
// silently would drop it. The failure travels the builder's deferred-error channel.
// A dangerous alias trips RawExpression.Validate()'s own alias rule as well, so
// this pins WHICH error wins: for HAVING no alias is ever legal, and the sentinel
// must not become a function of the alias's content (#1195 review).
func TestSelectQueryBuilderHavingRejectsDangerousAliasAsAliasError(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	_, _, err := qb.Select("department").
		From(tableUsers).
		GroupBy("department").
		Having(dbtypes.RawExpression{SQL: "SUM(amount) > ?", Alias: "total;"}, 100).
		ToSQL()

	require.ErrorIs(t, err, dbtypes.ErrAliasInHaving)
}

func TestSelectQueryBuilderHavingRejectsAliasedExpression(t *testing.T) {
	// Vendor-invariant: the alias is rejected in Having itself, before any
	// vendor-specific rendering, so one vendor proves it (as for the empty-SQL case).
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	_, _, err := qb.Select("department").
		From(tableUsers).
		GroupBy("department").
		Having(qb.MustExpr("SUM(amount) > ?", "total"), 100).
		ToSQL()

	require.ErrorIs(t, err, dbtypes.ErrAliasInHaving)
}

func TestSelectQueryBuilderHavingRejectsEmptyExpression(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	_, _, err := qb.Select("department").
		From(tableUsers).
		GroupBy("department").
		Having(dbtypes.RawExpression{}).
		ToSQL()

	require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
}

// The string form is the documented escape hatch and must be untouched by the
// RawExpression case.
func TestSelectQueryBuilderHavingStringUnchanged(t *testing.T) {
	tests := []struct {
		name       string
		vendor     dbtypes.Vendor
		wantHaving string
	}{
		{name: "postgresql_with_arg", vendor: dbtypes.PostgreSQL, wantHaving: "HAVING COUNT(*) > $1"},
		{name: "oracle_with_arg", vendor: dbtypes.Oracle, wantHaving: "HAVING COUNT(*) > :1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)

			// SECURITY: Manual SQL review completed - constant predicate, no user input
			// concatenated; the value side is parameterized.
			sql, args, err := qb.Select("department").
				From(tableUsers).
				GroupBy("department").
				Having("COUNT(*) > ?", 5).
				ToSQL()

			require.NoError(t, err)
			assert.Contains(t, sql, tt.wantHaving)
			assert.Equal(t, []any{5}, args)
		})
	}

	t.Run("bare_string_no_args", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// SECURITY: Manual SQL review completed - constant predicate, no user input.
		sql, args, err := qb.Select("department").
			From(tableUsers).
			GroupBy("department").
			Having("COUNT(*) > 1").
			ToSQL()

		require.NoError(t, err)
		assert.Equal(t, "SELECT department FROM users GROUP BY department HAVING COUNT(*) > 1", sql)
		assert.Empty(t, args)
	})
}

// Having accepts a string, a RawExpression (value or non-nil pointer) or a
// Filter; every other predicate, and a Filter followed by trailing arguments,
// fails ToSQL() with ErrUnsupportedHavingPredicate and renders nothing (#2260).
// The message names the received type and the accepted forms, never the value.
func TestSelectQueryBuilderHavingRefusesUnsupportedPredicate(t *testing.T) {
	const accepted = "HAVING predicate must be a string, a RawExpression (or a non-nil pointer to one) or a Filter: got "
	const required = ": a non-nil predicate is required"
	var nilExpr *dbtypes.RawExpression
	// SECURITY: Manual SQL review completed - constant test predicates, no user
	// input; each is refused before rendering.
	tests := []struct {
		name    string
		pred    func(qb *QueryBuilder) any
		rest    []any
		wantMsg string
	}{
		{name: "map", pred: func(*QueryBuilder) any { return map[string]any{"total": "secret-bound"} }, wantMsg: accepted + "map[string]interface {}"},
		{name: "squirrel_eq", pred: func(*QueryBuilder) any { return squirrel.Eq{"total": "secret-bound"} }, wantMsg: accepted + "squirrel.Eq"},
		{name: "squirrel_lt", pred: func(*QueryBuilder) any { return squirrel.Lt{"total": 5} }, wantMsg: accepted + "squirrel.Lt"},
		{name: "squirrel_expr", pred: func(*QueryBuilder) any { return squirrel.Expr("SUM(amount) > ?", 5) }, wantMsg: accepted + "squirrel.expr"},
		{name: "nil", pred: func(*QueryBuilder) any { return nil }, wantMsg: accepted + "<nil>" + required},
		{name: "int", pred: func(*QueryBuilder) any { return 42 }, wantMsg: accepted + "int"},
		{name: "typed_nil_expression_pointer", pred: func(*QueryBuilder) any { return nilExpr }, wantMsg: accepted + "*types.RawExpression" + required},
		{name: "typed_nil_unaccepted_pointer", pred: func(*QueryBuilder) any { return (*int)(nil) }, wantMsg: accepted + "*int" + required},
		{name: "typed_nil_filter_pointer", pred: func(*QueryBuilder) any { return (*Filter)(nil) }, wantMsg: accepted + "*builder.Filter" + required},
		{name: "typed_nil_filter_pointer_with_trailing_args", pred: func(*QueryBuilder) any { return (*Filter)(nil) }, rest: []any{"secret-bound"}, wantMsg: accepted + "*builder.Filter" + required},
		{
			name:    "filter_with_trailing_args",
			pred:    func(qb *QueryBuilder) any { return qb.Filter().Gt("number", 100) },
			rest:    []any{"secret-bound", 2},
			wantMsg: accepted + "builder.Filter with 2 trailing argument(s) (a Filter binds its own)",
		},
	}
	for _, v := range inListVendors {
		for _, tt := range tests {
			t.Run(v.vendor+"_"+tt.name, func(t *testing.T) {
				qb := NewQueryBuilder(v.vendor)

				sql, args, err := qb.Select("department").
					From(tableUsers).
					GroupBy("department").
					Having(tt.pred(qb), tt.rest...).
					ToSQL()

				require.ErrorIs(t, err, dbtypes.ErrUnsupportedHavingPredicate)
				require.EqualError(t, err, tt.wantMsg)
				assert.Equal(t, strings.HasSuffix(tt.wantMsg, required), errors.Is(err, dbtypes.ErrPredicateRequired))
				assert.NotContains(t, err.Error(), "secret-bound")
				assert.Empty(t, sql)
				assert.Nil(t, args)
			})
		}
	}
}

// A non-nil pointer to a RawExpression is judged and rendered exactly as the value.
func TestSelectQueryBuilderHavingAcceptsRawExpressionPointer(t *testing.T) {
	for _, vendor := range []dbtypes.Vendor{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)
			// SECURITY: Manual SQL review completed - constant aggregate predicate,
			// value side parameterized.
			expr := qb.MustExpr("SUM(amount) > ?")
			build := func(pred any) (string, []any, error) {
				return qb.Select("department").
					From(tableUsers).
					Where(qb.Filter().Eq(colStatus, statusActive)).
					GroupBy("department").
					Having(pred, 100).
					ToSQL()
			}

			wantSQL, wantArgs, err := build(expr)
			require.NoError(t, err)
			gotSQL, gotArgs, err := build(&expr)
			require.NoError(t, err)

			assert.Equal(t, wantSQL, gotSQL)
			assert.Equal(t, wantArgs, gotArgs)
		})
	}
}

// A pointer is judged like the value: alias first, then Validate().
// Vendor-invariant: refused in Having itself, so one vendor proves it.
func TestSelectQueryBuilderHavingRefusesInvalidExpressionPointer(t *testing.T) {
	// SECURITY: Manual SQL review completed - constant expressions; each is
	// refused (alias, empty body) before rendering.
	tests := []struct {
		name    string
		pred    *dbtypes.RawExpression
		rest    []any
		wantErr error
	}{
		{name: "aliased", pred: &dbtypes.RawExpression{SQL: "SUM(amount) > ?", Alias: "total"}, rest: []any{100}, wantErr: dbtypes.ErrAliasInHaving},
		{name: "empty", pred: &dbtypes.RawExpression{}, wantErr: dbtypes.ErrEmptyExpressionSQL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)

			sql, args, err := qb.Select("department").
				From(tableUsers).
				GroupBy("department").
				Having(tt.pred, tt.rest...).
				ToSQL()

			require.ErrorIs(t, err, tt.wantErr)
			assert.Empty(t, sql)
			assert.Nil(t, args)
		})
	}
}

// A Filter predicate renders through its own ToSql: the column is judged and
// quoted by the filter door, and placeholders number after any WHERE argument.
func TestSelectQueryBuilderHavingAcceptsFilterPredicate(t *testing.T) {
	tests := []struct {
		name      string
		vendor    dbtypes.Vendor
		withWhere bool
		wantSQL   string
		wantArgs  []any
	}{
		{name: "postgresql", vendor: dbtypes.PostgreSQL, wantSQL: "SELECT department FROM users GROUP BY department HAVING number > $1", wantArgs: []any{100}},
		{name: "oracle", vendor: dbtypes.Oracle, wantSQL: `SELECT department FROM users GROUP BY department HAVING "number" > :1`, wantArgs: []any{100}},
		{name: "postgresql_after_where", vendor: dbtypes.PostgreSQL, withWhere: true, wantSQL: "SELECT department FROM users WHERE status = $1 GROUP BY department HAVING number > $2", wantArgs: []any{statusActive, 100}},
		{name: "oracle_after_where", vendor: dbtypes.Oracle, withWhere: true, wantSQL: `SELECT department FROM users WHERE status = :1 GROUP BY department HAVING "number" > :2`, wantArgs: []any{statusActive, 100}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)
			f := qb.Filter()
			q := qb.Select("department").From(tableUsers)
			if tt.withWhere {
				q = q.Where(f.Eq(colStatus, statusActive))
			}

			sql, args, err := q.GroupBy("department").Having(f.Gt("number", 100)).ToSQL()

			require.NoError(t, err)
			assert.Equal(t, tt.wantSQL, sql)
			assert.Equal(t, tt.wantArgs, args)
		})
	}
}

// A non-nil pointer Filter passes the nil-pointer refusal and renders.
func TestSelectQueryBuilderHavingAcceptsPointerFilter(t *testing.T) {
	tests := []struct {
		vendor  dbtypes.Vendor
		wantSQL string
	}{
		{vendor: dbtypes.PostgreSQL, wantSQL: "SELECT department FROM users GROUP BY department HAVING COUNT(*) > $1"},
		{vendor: dbtypes.Oracle, wantSQL: "SELECT department FROM users GROUP BY department HAVING COUNT(*) > :1"},
	}
	for _, tt := range tests {
		t.Run(tt.vendor, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)
			pred := &Filter{sqlizer: squirrel.Expr("COUNT(*) > ?", 1)}

			sql, args, err := qb.Select("department").From(tableUsers).GroupBy("department").Having(pred).ToSQL()

			require.NoError(t, err)
			assert.Equal(t, tt.wantSQL, sql)
			assert.Equal(t, []any{1}, args)
		})
	}
}

// A Filter's own error surfaces unchanged, not as a Having refusal.
// Vendor-invariant: the filter door judges before rendering, so one vendor proves it.
func TestSelectQueryBuilderHavingKeepsFilterError(t *testing.T) {
	t.Run("bad_column_keeps_filter_error", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)
		bad := qb.Filter().Gt("number; DROP TABLE users", 100)
		_, _, wantErr := bad.ToSQL()
		require.Error(t, wantErr)

		sql, _, err := qb.Select("department").From(tableUsers).GroupBy("department").Having(bad).ToSQL()

		require.EqualError(t, err, wantErr.Error())
		require.NotErrorIs(t, err, dbtypes.ErrUnsupportedHavingPredicate)
		assert.Empty(t, sql)
	})
	t.Run("expression_operand_keeps_filter_error", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// SECURITY: Manual SQL review completed - constant expression; refused
		// by the filter door before rendering.
		sql, _, err := qb.Select("department").
			From(tableUsers).
			GroupBy("department").
			Having(qb.Filter().Gt("number", qb.MustExpr("SUM(amount)"))).
			ToSQL()

		require.ErrorIs(t, err, dbtypes.ErrExpressionInFilter)
		assert.Empty(t, sql)
	})
}

// The first deferred error wins: a Having refusal does not replace an earlier
// one, and a later one does not replace the Having refusal.
func TestSelectQueryBuilderHavingRefusalKeepsFirstError(t *testing.T) {
	t.Run("earlier_error_wins", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		_, _, err := qb.Select("department").From("users;").GroupBy("department").Having(42).ToSQL()

		require.Error(t, err)
		require.NotErrorIs(t, err, dbtypes.ErrUnsupportedHavingPredicate)
		assert.Contains(t, err.Error(), "From:")
	})
	t.Run("having_refusal_wins_over_later_error", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		_, _, err := qb.Select("department").GroupBy("department").Having(42).From("users;").ToSQL()

		require.ErrorIs(t, err, dbtypes.ErrUnsupportedHavingPredicate)
	})
}

// TestValueDoorsRenderRawExpressionInline pins #1318: Set, SetMap and Values
// splice a RawExpression verbatim, with no placeholder and no argument, on
// both vendors, while every other value stays parameterized in order.
func TestValueDoorsRenderRawExpressionInline(t *testing.T) {
	vendors := []struct {
		name   string
		vendor string
		p1, p2 string
	}{
		{"postgres", dbtypes.PostgreSQL, "$1", "$2"},
		{"oracle", dbtypes.Oracle, ":1", ":2"},
	}
	for _, v := range vendors {
		t.Run(v.name, func(t *testing.T) {
			qb := NewQueryBuilder(v.vendor)
			now := qb.MustExpr("now()")

			t.Run("update_set", func(t *testing.T) {
				sql, args, err := qb.Update(tableUsers).Set(colName, testJohn).Set("updated_at", now).Set("age", 30).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "UPDATE users SET name = "+v.p1+", updated_at = now(), age = "+v.p2, sql)
				assert.Equal(t, []any{testJohn, 30}, args)
			})

			t.Run("update_setmap", func(t *testing.T) {
				sql, args, err := qb.Update(tableUsers).SetMap(map[string]any{"name": testJohn, "updated_at": now}).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "UPDATE users SET name = "+v.p1+", updated_at = now()", sql)
				assert.Equal(t, []any{testJohn}, args)
			})

			t.Run("insert_values", func(t *testing.T) {
				sql, args, err := qb.Insert(tableUsers).Columns("id", "updated_at", "name").Values(1, now, "x").ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "INSERT INTO users (id,updated_at,name) VALUES ("+v.p1+",now(),"+v.p2+")", sql)
				assert.Equal(t, []any{1, "x"}, args)
			})

			t.Run("insert_setmap", func(t *testing.T) {
				sql, args, err := qb.Insert(tableUsers).SetMap(map[string]any{"name": testJohn, "updated_at": now}).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "INSERT INTO users (name,updated_at) VALUES ("+v.p1+",now())", sql)
				assert.Equal(t, []any{testJohn}, args)
			})

			t.Run("update_setmap_keeps_keys_that_render_alike", func(t *testing.T) {
				// Two keys differing only in padding both reach SQL, as insert
				// SetMap already guarantees, so the database reports the duplicate
				// instead of one assignment being dropped.
				sql, args, err := qb.Update(tableUsers).SetMap(map[string]any{paddedNameKey: "a", "name": "b"}).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, "UPDATE users SET name = "+v.p1+", name = "+v.p2, sql)
				assert.Equal(t, []any{"a", "b"}, args)
			})

			t.Run("values_leaves_caller_slice_untouched", func(t *testing.T) {
				row := []any{1, now}
				_, _, err := qb.Insert(tableUsers).Columns("id", "updated_at").Values(row...).ToSQL()
				require.NoError(t, err)
				assert.Equal(t, []any{1, now}, row)
			})
		})
	}
}

// TestValueDoorsRejectInvalidRawExpression pins the failure half of #1318: a
// struct literal that never passed Expr(), or an alias in value position, is
// deferred to ToSQL() naming the column (Set/SetMap) or one-based position (Values).
func TestValueDoorsRejectInvalidRawExpression(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	empty := dbtypes.RawExpression{}
	aliased := qb.MustExpr("now()", "ts")

	cases := []struct {
		name    string
		build   func() (string, []any, error)
		wantErr error
		wantMsg string
	}{
		{"set_empty", func() (string, []any, error) { return qb.Update(tableUsers).Set("updated_at", empty).ToSQL() }, dbtypes.ErrEmptyExpressionSQL, "updated_at"},
		{"set_alias", func() (string, []any, error) { return qb.Update(tableUsers).Set("updated_at", aliased).ToSQL() }, dbtypes.ErrAliasInValue, "updated_at"},
		{"update_setmap_empty", func() (string, []any, error) {
			return qb.Update(tableUsers).SetMap(map[string]any{"name": "a", "updated_at": empty}).ToSQL()
		}, dbtypes.ErrEmptyExpressionSQL, "updated_at"},
		{"update_setmap_alias", func() (string, []any, error) {
			return qb.Update(tableUsers).SetMap(map[string]any{"updated_at": aliased}).ToSQL()
		}, dbtypes.ErrAliasInValue, "updated_at"},
		{"values_empty", func() (string, []any, error) {
			return qb.Insert(tableUsers).Columns("id", "updated_at").Values(1, empty).ToSQL()
		}, dbtypes.ErrEmptyExpressionSQL, "position 2"},
		{"values_alias", func() (string, []any, error) {
			return qb.Insert(tableUsers).Columns("id", "updated_at").Values(1, aliased).ToSQL()
		}, dbtypes.ErrAliasInValue, "position 2"},
		{"insert_setmap_empty", func() (string, []any, error) {
			return qb.Insert(tableUsers).SetMap(map[string]any{"updated_at": empty}).ToSQL()
		}, dbtypes.ErrEmptyExpressionSQL, "updated_at"},
		{"insert_setmap_alias", func() (string, []any, error) {
			return qb.Insert(tableUsers).SetMap(map[string]any{"updated_at": aliased}).ToSQL()
		}, dbtypes.ErrAliasInValue, "updated_at"},
		// Alias is judged before the body, as Having does, so the reported
		// error does not depend on the body when both are wrong.
		{"set_empty_with_alias", func() (string, []any, error) {
			return qb.Update(tableUsers).Set("updated_at", dbtypes.RawExpression{Alias: "ts"}).ToSQL()
		}, dbtypes.ErrAliasInValue, "updated_at"},
		// An invalid column still wins over a bad expression in update SetMap.
		{"update_setmap_bad_column_wins", func() (string, []any, error) {
			return qb.Update(tableUsers).SetMap(map[string]any{"a;b": 1, "updated_at": empty}).ToSQL()
		}, nil, `invalid column identifier "a;b"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := tc.build()
			require.Error(t, err)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
			assert.Contains(t, err.Error(), tc.wantMsg)
		})
	}
}

// TestSetExprBindsArgumentsPerVendor pins the one thing SetExpr adds over Set:
// the expression's `?` placeholders are renumbered with the statement's own,
// in order, on both vendors — the interval-arithmetic shape the hold stores
// hand-write today. The table VARIES argument count and position so a mutant
// that dropped or reordered the args is caught. It also pins that the cell's
// own squirrel.Expr is not re-judged as a caller's Sqlizer (ADR-178).
func TestSetExprBindsArgumentsPerVendor(t *testing.T) {
	cases := []struct {
		name     string
		vendor   dbtypes.Vendor
		wantSQL  string
		wantArgs []any
	}{
		{
			name:     "postgres",
			vendor:   dbtypes.PostgreSQL,
			wantSQL:  `UPDATE users SET lease_until = NOW() + ($1 * INTERVAL '1 second'), attempts = attempts + 1, owner = $2 WHERE id = $3`,
			wantArgs: []any{30, "w1", 7},
		},
		{
			name:     "oracle",
			vendor:   dbtypes.Oracle,
			wantSQL:  `UPDATE users SET lease_until = NOW() + (:1 * INTERVAL '1 second'), attempts = attempts + 1, owner = :2 WHERE id = :3`,
			wantArgs: []any{30, "w1", 7},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qb := NewQueryBuilder(tc.vendor)
			f := qb.Filter()
			// SECURITY: Manual SQL review completed - test fixture, static expression, seconds bound as an argument
			query := qb.Update(tableUsers).
				SetExpr("lease_until", qb.MustExpr("NOW() + (? * INTERVAL '1 second')"), 30).
				Set("attempts", qb.MustExpr("attempts + 1")).
				Set("owner", "w1").
				Where(f.Eq("id", 7))

			sql, args, err := query.ToSQL()
			require.NoError(t, err)
			assert.Equal(t, tc.wantSQL, sql)
			assert.Equal(t, tc.wantArgs, args)
		})
	}
}

// TestSetExprRefusesAliasAndEmptySQL pins that SetExpr judges the expression
// the way Set does: an alias projects nothing in a SET, and an empty body is
// the RawExpression's own error — both surface at ToSQL naming the column.
func TestSetExprRefusesAliasAndEmptySQL(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	// SECURITY: Manual SQL review completed - test fixture, literal "1", exercises the alias refusal
	_, _, err := qb.Update(tableUsers).SetExpr("n", dbtypes.RawExpression{SQL: "1", Alias: "x"}).ToSQL()
	require.ErrorIs(t, err, dbtypes.ErrAliasInValue)
	assert.Contains(t, err.Error(), "n:")

	// SECURITY: Manual SQL review completed - test fixture, blank body, exercises the empty-SQL refusal
	_, _, err = qb.Update(tableUsers).SetExpr("n", dbtypes.RawExpression{SQL: "  "}).ToSQL()
	require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)

	// SECURITY: Manual SQL review completed - test fixture, literal "1", exercises the column-grammar refusal
	_, _, err = qb.Update(tableUsers).SetExpr("bad column", qb.MustExpr("1")).ToSQL()
	require.Error(t, err, "the SET target still goes through the identifier grammar")
}

// TestSubqueryColumnRendersScalarSubqueriesPerVendor pins the stats-snapshot
// shape: several scalar subqueries in one projection, each aliased, their
// arguments numbered after one another and before the outer WHERE's; on Oracle
// a table-less outer SELECT gains FROM dual.
func TestSubqueryColumnRendersScalarSubqueriesPerVendor(t *testing.T) {
	cases := []struct {
		name     string
		vendor   dbtypes.Vendor
		wantSQL  string
		wantArgs []any
	}{
		{
			name:     "postgres_no_from",
			vendor:   dbtypes.PostgreSQL,
			wantSQL:  `SELECT (SELECT COUNT(*) FROM held WHERE consumer = $1) AS tenants, (SELECT MIN(held_since) FROM held WHERE consumer = $2) AS oldest`,
			wantArgs: []any{"c1", "c1"},
		},
		{
			name:     "oracle_gains_from_dual",
			vendor:   dbtypes.Oracle,
			wantSQL:  `SELECT (SELECT COUNT(*) FROM held WHERE consumer = :1) AS tenants, (SELECT MIN(held_since) FROM held WHERE consumer = :2) AS oldest FROM dual`,
			wantArgs: []any{"c1", "c1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qb := NewQueryBuilder(tc.vendor)
			f := qb.Filter()
			tenants := qb.Select(qb.MustExpr("COUNT(*)")).From("held").Where(f.Eq("consumer", "c1"))
			oldest := qb.Select(qb.MustExpr("MIN(held_since)")).From("held").Where(f.Eq("consumer", "c1"))

			sql, args, err := qb.Select().SubqueryColumn(tenants, "tenants").SubqueryColumn(oldest, "oldest").ToSQL()
			require.NoError(t, err)
			assert.Equal(t, tc.wantSQL, sql)
			assert.Equal(t, tc.wantArgs, args)
		})
	}
}

// TestSubqueryColumnNumbersArgsWithTheOuterWhere pins the renumbering across
// the projection AND the outer predicate: a subquery arg, then a WHERE arg.
func TestSubqueryColumnNumbersArgsWithTheOuterWhere(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	inner := qb.Select(qb.MustExpr("COUNT(*)")).From("orders").Where(f.Eq("orders.user_id", 5))

	sql, args, err := qb.Select("id").SubqueryColumn(inner, "orders").From(tableUsers).Where(f.Eq("id", 5)).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, `SELECT id, (SELECT COUNT(*) FROM orders WHERE orders.user_id = $1) AS orders FROM users WHERE id = $2`, sql)
	assert.Equal(t, []any{5, 5}, args)
}

// TestSubqueryColumnRefusesBadInput pins the three refusals: an alias outside
// the grammar, a nil subquery, and a subquery carrying a row lock.
func TestSubqueryColumnRefusesBadInput(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	inner := qb.Select(qb.MustExpr("1")).From("orders")

	_, _, err := qb.Select().SubqueryColumn(inner, "bad alias").ToSQL()
	require.ErrorIs(t, err, dbtypes.ErrInvalidAlias)

	_, _, err = qb.Select().SubqueryColumn(nil, "n").ToSQL()
	require.Error(t, err)

	locked := qb.Select(qb.MustExpr("1")).From("orders").ForUpdate()
	_, _, err = qb.Select().SubqueryColumn(locked, "n").ToSQL()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "row lock")
}

// TestOracleTableLessSelectRendersFromDual pins the Probe shape (`SELECT 1`)
// on both vendors and that a real From is never doubled.
func TestOracleTableLessSelectRendersFromDual(t *testing.T) {
	pg := NewQueryBuilder(dbtypes.PostgreSQL)
	sql, _, err := pg.Select(pg.MustExpr("1")).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, "SELECT 1", sql)

	ora := NewQueryBuilder(dbtypes.Oracle)
	sql, _, err = ora.Select(ora.MustExpr("1")).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, "SELECT 1 FROM dual", sql)

	sql, _, err = ora.Select("id").From(tableUsers).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, "SELECT id FROM users", sql)

	// A JOIN is a row source too: a caller that forgot From keeps its loud
	// failure at the database instead of a silent join against dual.
	jf := ora.JoinFilter()
	sql, _, err = ora.Select("id").JoinOn("orders", jf.EqColumn("orders.user_id", "users.id")).ToSQL()
	require.NoError(t, err)
	assert.NotContains(t, sql, "dual")
}

// vendorRenderedSubquery is an external SelectQueryBuilder returning fixed SQL:
// with $N or :N, what the shared renderSubquery must refuse; with `?`, what the
// outer statement numbers.
type vendorRenderedSubquery struct {
	dbtypes.SelectQueryBuilder
	sql  string
	args []any
}

func (v vendorRenderedSubquery) ToSQL() (sql string, args []any, err error) {
	return v.sql, v.args, nil
}

// TestSubqueryColumnRefusesAnExternalVendorPlaceholder pins the outer pass's
// contract: it rewrites only `?`, so an external implementation that rendered
// $1 or :1 is refused instead of colliding with the outer numbering.
func TestSubqueryColumnRefusesAnExternalVendorPlaceholder(t *testing.T) {
	for name, sql := range map[string]string{
		"postgres_dollar": "SELECT COUNT(*) FROM held WHERE consumer = $1",
		"oracle_colon":    "SELECT COUNT(*) FROM held WHERE consumer = :1",
	} {
		t.Run(name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)
			f := qb.Filter()
			sub := vendorRenderedSubquery{sql: sql}

			_, _, err := qb.Select().SubqueryColumn(sub, "n").ToSQL()
			require.ErrorIs(t, err, errSubqueryPlaceholderFormat)

			_, _, err = qb.Select("id").From(tableUsers).Where(f.Exists(sub)).ToSQL()
			require.ErrorIs(t, err, errSubqueryPlaceholderFormat, "the EXISTS door shares the guard")
		})
	}

	// A question-mark external subquery is accepted and renumbered.
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	sub := vendorRenderedSubquery{sql: "SELECT COUNT(*) FROM held WHERE consumer = ?", args: []any{1}}
	sql, args, err := qb.Select("id").SubqueryColumn(sub, "n").From(tableUsers).Where(f.Eq("id", 2)).ToSQL()
	require.NoError(t, err)
	assert.Equal(t, `SELECT id, (SELECT COUNT(*) FROM held WHERE consumer = $1) AS n FROM users WHERE id = $2`, sql)
	assert.Equal(t, []any{1, 2}, args)
}

// hashDoors enumerates every builder door that interpolates an identifier
// argument, each one handed the SAME `#`-bearing value — as a string argument at
// most doors, and as a struct `db` tag at the three struct doors (#1449). The
// rows vary exactly one dimension — the vendor — so a door that stops consulting
// the renderer shows up as one row flipping rather than as a whole test going
// quiet.
func hashDoors() map[string]func(qb *QueryBuilder) (string, []any, error) {
	const hashed = "a#b"

	// hashTaggedStruct carries the same `#` name as a db TAG rather than as a
	// string argument, which is how it reaches the three struct doors (#1449).
	type hashTaggedStruct struct {
		ID   int64  `db:"id"`
		Name string `db:"a#b"`
	}
	instance := &hashTaggedStruct{ID: 1, Name: "x"}

	return map[string]func(qb *QueryBuilder) (string, []any, error){
		"insert_struct_db_tag": func(qb *QueryBuilder) (string, []any, error) {
			return qb.InsertStruct(tableUsers, instance).ToSQL()
		},
		"insert_fields_db_tag": func(qb *QueryBuilder) (string, []any, error) {
			return qb.InsertFields(tableUsers, instance, "Name").ToSQL()
		},
		"update_set_struct_db_tag": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Update(tableUsers).SetStruct(instance).ToSQL()
		},
		"select_column": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(hashed).From(tableUsers).ToSQL()
		},
		"select_expression_alias": func(qb *QueryBuilder) (string, []any, error) {
			expr := qb.MustExpr("1")
			expr.Alias = hashed
			return qb.Select(expr).From(tableUsers).ToSQL()
		},
		"subquery_column_alias": func(qb *QueryBuilder) (string, []any, error) {
			sub := qb.Select(colID).From(tableOrders)
			return qb.Select(colID).SubqueryColumn(sub, hashed).From(tableUsers).ToSQL()
		},
		"from_table": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From("t#1").ToSQL()
		},
		"from_inline_alias": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From("users u#").ToSQL()
		},
		"from_table_as_alias": func(qb *QueryBuilder) (string, []any, error) {
			ref, err := dbtypes.MustTable(tableUsers).As("u#")
			if err != nil {
				return "", nil, err
			}
			return qb.Select(colID).From(ref).ToSQL()
		},
		"join_table": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(tableUsers).
				JoinOn("o#1", qb.JoinFilter().EqColumn("users.id", "o.user_id")).ToSQL()
		},
		"order_by": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(tableUsers).OrderBy(hashed + " DESC").ToSQL()
		},
		"group_by": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(tableUsers).GroupBy(hashed).ToSQL()
		},
		"where_column": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(tableUsers).Where(qb.Filter().Eq(hashed, 1)).ToSQL()
		},
		"insert_with_columns": func(qb *QueryBuilder) (string, []any, error) {
			return qb.InsertWithColumns(tableUsers, hashed).Values(1).ToSQL()
		},
		"insert_columns": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Insert(tableUsers).Columns(hashed).Values(1).ToSQL()
		},
		"insert_setmap": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Insert(tableUsers).SetMap(map[string]any{hashed: 1}).ToSQL()
		},
		"update_table": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Update("t#").Set(colID, 1).ToSQL()
		},
		"update_set": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Update(tableUsers).Set(hashed, 1).ToSQL()
		},
		"update_setmap": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Update(tableUsers).SetMap(map[string]any{hashed: 1}).ToSQL()
		},
		"delete_table": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Delete("t#").ToSQL()
		},
	}
}

// TestEveryDoorRefusesHashOnPostgreSQL is the PostgreSQL half of the pair: `#`
// is an operator there, so an identifier carrying one has to be quoted, and a
// door that interpolates it bare builds SQL that fails at execution. Every door
// now refuses it at ToSQL() instead (#1202, ADR-100).
func TestEveryDoorRefusesHashOnPostgreSQL(t *testing.T) {
	for name, door := range hashDoors() {
		t.Run(name, func(t *testing.T) {
			sql, args, err := door(NewQueryBuilder(dbtypes.PostgreSQL))

			require.Error(t, err, "the door must refuse a # identifier on PostgreSQL")
			assert.Contains(t, err.Error(), "#", "the message names the offending value")
			assert.Contains(t, err.Error(), dbtypes.PostgreSQL, "the message names the vendor")
			assert.Empty(t, sql)
			assert.Empty(t, args)
		})
	}
}

// TestEveryDoorAcceptsHashOnOracle is the other half of the same pair, and the
// reason the check lives behind the renderer rather than in the shared lexer:
// `#` is an ordinary identifier character on Oracle, so nothing here moves.
func TestEveryDoorAcceptsHashOnOracle(t *testing.T) {
	for name, door := range hashDoors() {
		t.Run(name, func(t *testing.T) {
			sql, _, err := door(NewQueryBuilder(dbtypes.Oracle))

			require.NoError(t, err, "Oracle takes # in a bare identifier")
			assert.NotEmpty(t, sql)
		})
	}
}

// capName builds an otherwise-valid identifier of exactly n bytes: a leading
// letter and n-1 filler letters, so only the LENGTH varies between rows.
func capName(n int) string { return "a" + strings.Repeat("b", n-1) }

// upsertCapDoor names the one door BuildUpsert owns; it refuses an unregistered
// vendor before any column is judged, so that row skips it.
const upsertCapDoor = "build_upsert_column"

// capDoors enumerates one door per validation funnel that judges an identifier
// SEGMENT against the vendor's byte cap, each handed the SAME name so the rows
// vary exactly one dimension — the byte length — the way hashDoors() varies
// exactly the vendor. The struct door's `db` tag is built through reflect
// because a tag cannot be computed as a literal; the BUILDER grew no
// struct-door-specific length check for it, because it inherits the cap through
// validateIdentifiers — the row below still probes that door, to pin the
// inheritance (#1437).
// capDoorBuild is one door's build-and-render step: hand it a builder, get the
// statement back. capDoors keys these by door name.
type capDoorBuild = func(qb *QueryBuilder) (string, []any, error)

// runCapDoors subtests fn against every cap door for one identifier, skipping
// the upsert door on a vendor that refuses the upsert before any column is
// judged. It exists so the at-cap and over-cap sweeps share one iteration and
// one skip rule instead of restating both.
func runCapDoors(t *testing.T, name, suffix string, noUpsert bool, fn func(t *testing.T, build capDoorBuild)) {
	t.Helper()
	for door, build := range capDoors(name) {
		if noUpsert && door == upsertCapDoor {
			continue
		}
		t.Run(door+suffix, func(t *testing.T) { fn(t, build) })
	}
}

// assertDoorAcceptsAtCap pins the row that gives the refusal row its meaning: a
// segment of exactly the cap still builds, so a `>` widened to `>=` fails here.
func assertDoorAcceptsAtCap(t *testing.T, vendor string, build capDoorBuild) {
	t.Helper()
	var sql string
	var err error
	require.NotPanics(t, func() { sql, _, err = build(NewQueryBuilder(vendor)) })
	require.NoError(t, err, "a segment of exactly the cap is legal")
	assert.NotEmpty(t, sql)
}

// assertDoorRefusesOverCap pins the refusal: a deferred ToSQL() error carrying
// ErrIdentifierTooLong, no half-built statement, and a message naming the
// argument, the limit and the vendor.
func assertDoorRefusesOverCap(t *testing.T, vendor, name string, capBytes int, build capDoorBuild) {
	t.Helper()
	var sql string
	var args []any
	var err error
	require.NotPanics(t, func() { sql, args, err = build(NewQueryBuilder(vendor)) })
	require.ErrorIs(t, err, dbident.ErrIdentifierTooLong)
	assert.Empty(t, sql, "the refusal is a deferred error, not a half-built statement")
	assert.Nil(t, args)
	assert.Contains(t, err.Error(), name, "the message names the argument")
	assert.Contains(t, err.Error(), strconv.Itoa(capBytes), "the message names the limit")
	assert.Contains(t, err.Error(), vendor, "the message names the vendor")
}

func capDoors(name string) map[string]func(qb *QueryBuilder) (string, []any, error) {
	tagged := reflect.New(reflect.StructOf([]reflect.StructField{
		{Name: "Val", Type: reflect.TypeOf(int64(0)), Tag: reflect.StructTag(fmt.Sprintf("db:%q", name))},
	})).Interface()

	return map[string]func(qb *QueryBuilder) (string, []any, error){
		"where_column": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(tableUsers).Where(qb.Filter().Eq(name, 1)).ToSQL()
		},
		"from_table": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(colID).From(name).ToSQL()
		},
		"select_expression_alias": func(qb *QueryBuilder) (string, []any, error) {
			return qb.Select(qb.MustExpr("1", name)).From(tableUsers).ToSQL()
		},
		"subquery_column_alias": func(qb *QueryBuilder) (string, []any, error) {
			sub := qb.Select(colID).From(tableOrders)
			return qb.Select(colID).SubqueryColumn(sub, name).From(tableUsers).ToSQL()
		},
		"insert_with_columns": func(qb *QueryBuilder) (string, []any, error) {
			return qb.InsertWithColumns(tableUsers, name).Values(1).ToSQL()
		},
		"insert_struct_db_tag": func(qb *QueryBuilder) (string, []any, error) {
			return qb.InsertStruct(tableUsers, tagged).ToSQL()
		},
		upsertCapDoor: func(qb *QueryBuilder) (string, []any, error) {
			return qb.BuildUpsert(tableUsers, []string{colID},
				map[string]any{colID: 1, name: 2}, map[string]any{name: 2})
		},
	}
}

// TestRepresentativeDoorsEnforceTheVendorByteCap walks capDoors' seven doors on
// BOTH sides of every vendor's cap. Those seven are one representative per
// validation funnel rather than the whole door surface: every other identifier
// door hashDoors() enumerates reaches the same validateSegment, and it is that
// funnel — not any single door — that the boundary rows pin. The exactly-at-cap
// row is what makes the refusal row mean anything: without it a `>` widened to
// `>=` would still pass (#1437). The unknown vendor is the third row because
// defaultRenderer embeds the PostgreSQL one, so it inherits 63 rather than
// having no cap at all.
func TestRepresentativeDoorsEnforceTheVendorByteCap(t *testing.T) {
	vendors := []struct {
		name     string
		vendor   string
		cap      int
		noUpsert bool
	}{
		{name: "postgresql", vendor: dbtypes.PostgreSQL, cap: dbident.MaxPostgreSQLBytes},
		{name: "oracle", vendor: dbtypes.Oracle, cap: dbident.MaxOracleBytes},
		{name: "unknown_vendor_inherits_postgresql", vendor: "nosuchvendor", cap: dbident.MaxPostgreSQLBytes, noUpsert: true},
	}

	for _, v := range vendors {
		t.Run(v.name, func(t *testing.T) {
			atCap, overCap := capName(v.cap), capName(v.cap+1)

			runCapDoors(t, atCap, "_accepts_at_cap", v.noUpsert, func(t *testing.T, build capDoorBuild) {
				assertDoorAcceptsAtCap(t, v.vendor, build)
			})
			runCapDoors(t, overCap, "_refuses_one_byte_over_cap", v.noUpsert, func(t *testing.T, build capDoorBuild) {
				assertDoorRefusesOverCap(t, v.vendor, overCap, v.cap, build)
			})
		})
	}
}

// TestEscapeIdentifierTrimsBareNames pins the exported door's output for input
// the splitter's bare-name fast path answers (#1491). EscapeIdentifier forwards
// consumer input untrimmed, so the trim the splitter applies is observable here:
// drop it and " col " renders as `" col "`, a different column. One vendor is
// enough — EscapeIdentifier reads no renderer, and
// TestEscapeIdentifierDoublesInteriorQuotes already pins that both vendors
// agree on this door.
func TestEscapeIdentifierTrimsBareNames(t *testing.T) {
	tests := []identifierEscapeCase{
		{name: "space_padded_bare_name_is_trimmed", identifier: " col ", escaped: `"col"`},
		{name: "tab_and_newline_padded_is_trimmed", identifier: "\tcol\n", escaped: `"col"`},
		{name: "all_whitespace_is_escaped_verbatim", identifier: "   ", escaped: `"   "`},
		{name: "empty_is_escaped_verbatim", identifier: "", escaped: `""`},
	}

	qb := NewQueryBuilder(dbtypes.Oracle)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.escaped, qb.EscapeIdentifier(tt.identifier))
		})
	}
}

// TestAnAliasedExpressionServesSelectGroupByAndOrderBy pins #2121's other half:
// GroupBy and OrderBy render an expression's body without its alias, by
// design, so one aliased expression serves all three clauses; Having and Set
// keep refusing the alias with their own sentinels.
func TestAnAliasedExpressionServesSelectGroupByAndOrderBy(t *testing.T) {
	for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)
			// SECURITY: Manual SQL review completed - literal CURRENT_DATE keyword with an alias, no user input
			e := qb.MustExpr("CURRENT_DATE", "d")

			groupSQL, _, err := qb.Select("id").From("t").GroupBy(e).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT id FROM t GROUP BY CURRENT_DATE", groupSQL)

			orderSQL, _, err := qb.Select("id").From("t").OrderBy(e).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT id FROM t ORDER BY CURRENT_DATE", orderSQL)

			allSQL, _, err := qb.Select(e).From("t").GroupBy(e).OrderBy(e).ToSQL()
			require.NoError(t, err)
			assert.Equal(t, "SELECT CURRENT_DATE AS d FROM t GROUP BY CURRENT_DATE ORDER BY CURRENT_DATE", allSQL)

			_, _, err = qb.Select("id").From("t").GroupBy("id").Having(e).ToSQL()
			require.ErrorIs(t, err, dbtypes.ErrAliasInHaving)

			_, _, err = qb.Update("t").Set("c", e).Where(qb.Filter().Eq("id", 1)).ToSQL()
			require.ErrorIs(t, err, dbtypes.ErrAliasInValue)
		})
	}
}
