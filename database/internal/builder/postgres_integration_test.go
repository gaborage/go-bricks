//go:build integration

package builder

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/testing/containers"
)

var planCacheModes = []string{"force_custom_plan", "force_generic_plan"}

func connectPartialIndexPostgres(ctx context.Context, t *testing.T) *pgx.Conn {
	t.Helper()
	pg := containers.MustStartPostgreSQLContainer(ctx, t, nil).WithCleanup(t)
	conn, err := pgx.Connect(ctx, pg.ConnectionString())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	_, err = conn.Exec(ctx, `CREATE TABLE upsert_partial (
		id INT PRIMARY KEY, k TEXT, note TEXT, status TEXT, v INT)`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `CREATE UNIQUE INDEX uq_upsert_partial_k ON upsert_partial (k) WHERE k IS NOT NULL`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `CREATE UNIQUE INDEX uq_upsert_partial_active ON upsert_partial (note) WHERE status = 'active'`)
	require.NoError(t, err)
	return conn
}

// TestBuildUpsertConflictPredicateSelectsAPartialIndexPostgresIntegration runs
// every accepted predicate shape through a named prepared statement under both
// plan cache modes, on both arms: a duplicate non-null key updates (or is
// skipped) and two null keys both insert.
func TestBuildUpsertConflictPredicateSelectsAPartialIndexPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	conn := connectPartialIndexPostgres(ctx, t)

	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	shapes := []struct {
		name      string
		predicate dbtypes.Filter
	}{
		{name: "not_null", predicate: f.NotNull("k")},
		{name: "not_of_null", predicate: f.Not(f.Null("k"))},
		{name: "and_with_null", predicate: f.And(f.NotNull("k"), f.Null("note"))},
		{name: "or_of_ands", predicate: f.Or(f.And(f.NotNull("k"), f.Null("note")), f.And(f.NotNull("k"), f.NotNull("note")))},
		// SECURITY: Manual SQL review completed - constant identifier, no value, no caller input
		{name: "raw_without_arguments", predicate: f.Raw(`"k" IS NOT NULL`)},
	}
	statement := 0
	for _, shape := range shapes {
		for _, mode := range planCacheModes {
			for _, update := range []bool{true, false} {
				statement++
				name := fmt.Sprintf("upsert_partial_%d", statement)
				t.Run(fmt.Sprintf("%s_%s_update_%t", shape.name, mode, update), func(t *testing.T) {
					upsertThroughPreparedStatement(ctx, t, conn, qb,
						preparedUpsert{predicate: shape.predicate, mode: mode, name: name, update: update})
					assertPartialIndexRows(ctx, t, conn, update)
				})
			}
		}
	}
}

// preparedUpsert is one run of upsertThroughPreparedStatement: the predicate
// under test, the plan_cache_mode, the prepared statement's name and the arm.
type preparedUpsert struct {
	predicate dbtypes.Filter
	mode      string
	name      string
	update    bool
}

// upsertThroughPreparedStatement empties the table, sets run.mode, prepares the
// first row's statement as run.name and executes it for every row.
func upsertThroughPreparedStatement(ctx context.Context, t *testing.T, conn *pgx.Conn, qb *QueryBuilder, run preparedUpsert) {
	t.Helper()
	_, err := conn.Exec(ctx, "TRUNCATE upsert_partial")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "SET plan_cache_mode = "+run.mode)
	require.NoError(t, err)

	rows := []map[string]any{
		{"id": 1, "k": "a", "v": 1},
		{"id": 2, "k": "a", "v": 2},
		{"id": 3, "k": nil, "v": 3},
		{"id": 4, "k": nil, "v": 4},
	}
	prepared := ""
	for _, row := range rows {
		var updateColumns map[string]any
		if run.update {
			updateColumns = map[string]any{"v": row["v"]}
		}
		sql, args, err := qb.BuildUpsert("upsert_partial", []string{"k"}, row, updateColumns,
			dbtypes.WithConflictPredicate(run.predicate))
		require.NoError(t, err)
		if prepared == "" {
			_, err = conn.Prepare(ctx, run.name, sql)
			require.NoError(t, err)
			prepared = sql
		}
		require.Equal(t, prepared, sql)
		_, err = conn.Exec(ctx, run.name, args...)
		require.NoError(t, err)
	}
}

// assertPartialIndexRows checks the duplicate key updated (or was skipped) and
// both null keys inserted.
func assertPartialIndexRows(ctx context.Context, t *testing.T, conn *pgx.Conn, update bool) {
	t.Helper()
	var count, nullKeys, v int
	require.NoError(t, conn.QueryRow(ctx,
		"SELECT count(*), count(*) FILTER (WHERE k IS NULL) FROM upsert_partial").Scan(&count, &nullKeys))
	require.NoError(t, conn.QueryRow(ctx, "SELECT v FROM upsert_partial WHERE k = 'a'").Scan(&v))
	assert.Equal(t, 3, count)
	assert.Equal(t, 2, nullKeys)
	if update {
		assert.Equal(t, 2, v, "the duplicate key must update the existing row")
	} else {
		assert.Equal(t, 1, v, "the duplicate key must be skipped")
	}
}

// TestValueBoundConflictPredicateLosesItsIndexUnderAGenericPlanPostgresIntegration
// is the control behind ErrUpsertConflictPredicateBindsValue, written by hand
// because the builder refuses the shape: under a generic plan the bound value
// no longer proves the partial index's predicate. It also proves plan_cache_mode
// reaches the named prepared statements the test above executes.
func TestValueBoundConflictPredicateLosesItsIndexUnderAGenericPlanPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	conn := connectPartialIndexPostgres(ctx, t)

	const bound = `INSERT INTO upsert_partial (id, note, status) VALUES ($1, $2, $3)
		ON CONFLICT (note) WHERE status = $3 DO NOTHING`
	for i, mode := range planCacheModes {
		_, err := conn.Exec(ctx, "SET plan_cache_mode = "+mode)
		require.NoError(t, err)
		name := fmt.Sprintf("bound_%d", i)
		_, err = conn.Prepare(ctx, name, bound)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, name, i+1, "n", "active")
		if mode == "force_custom_plan" {
			require.NoError(t, err)
			continue
		}
		require.ErrorContains(t, err, "no unique or exclusion constraint matching the ON CONFLICT specification")
	}
}
