//go:build integration

package builder

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "github.com/sijms/go-ora/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/testing/containers"
)

// TestBuildUpsertConflictNullExclusionOracleIntegration runs the one conflict
// predicate Oracle accepts, which renders nothing, against a plain unique index
// on the single conflict column: a duplicate non-null key updates (or is
// skipped) and two null keys both insert, as PostgreSQL's partial index allows.
func TestBuildUpsertConflictNullExclusionOracleIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)

	ora := containers.MustStartOracleContainer(ctx, t, nil).WithCleanup(t)

	db, err := sql.Open("oracle", ora.ConnectionString())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.PingContext(ctx))

	_, err = db.ExecContext(ctx, `CREATE TABLE upsert_null_key (id NUMBER PRIMARY KEY, k VARCHAR2(20), v NUMBER)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE UNIQUE INDEX uq_upsert_null_key_k ON upsert_null_key (k)`)
	require.NoError(t, err)

	qb := NewQueryBuilder(dbtypes.Oracle)
	predicate := dbtypes.WithConflictPredicate(qb.Filter().NotNull("k"))
	rows := []map[string]any{
		{"id": 1, "k": "a", "v": 1},
		{"id": 2, "k": "a", "v": 2},
		{"id": 3, "k": nil, "v": 3},
		{"id": 4, "k": nil, "v": 4},
	}

	for _, update := range []bool{true, false} {
		t.Run(fmt.Sprintf("update_%t", update), func(t *testing.T) {
			_, err := db.ExecContext(ctx, "TRUNCATE TABLE upsert_null_key")
			require.NoError(t, err)
			for _, row := range rows {
				var updateColumns map[string]any
				if update {
					updateColumns = map[string]any{"v": row["v"]}
				}
				query, args, err := qb.BuildUpsert("upsert_null_key", []string{"k"}, row, updateColumns, predicate)
				require.NoError(t, err)
				_, err = db.ExecContext(ctx, query, args...)
				require.NoError(t, err)
			}

			var count, nullKeys, v int
			require.NoError(t, db.QueryRowContext(ctx,
				"SELECT COUNT(*), COUNT(CASE WHEN k IS NULL THEN 1 END) FROM upsert_null_key").Scan(&count, &nullKeys))
			require.NoError(t, db.QueryRowContext(ctx, "SELECT v FROM upsert_null_key WHERE k = 'a'").Scan(&v))
			assert.Equal(t, 3, count)
			assert.Equal(t, 2, nullKeys)
			if update {
				assert.Equal(t, 2, v, "the duplicate key must update the existing row")
			} else {
				assert.Equal(t, 1, v, "the duplicate key must be skipped")
			}
		})
	}
}
