//go:build integration

package outbox

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/app"
	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	dbtypes "github.com/gaborage/go-bricks/database/types"
	"github.com/gaborage/go-bricks/testing/containers"
)

// These tests drive keyed events through Publish on a real store, proving on each vendor
// what the unit suite can only assert against a fake: a duplicate leaves one row and one
// id, the caller's transaction survives it and commits, a concurrent duplicate waits for
// the first transaction (skipped if it commits, written if it rolls back), and a
// dead-lettered row is left as it is.

// dedupBlockWindow is how long a concurrent duplicate must stay blocked behind the first
// transaction's uncommitted row before that transaction ends.
const dedupBlockWindow = 500 * time.Millisecond

// newOracleIT starts an Oracle container and returns a live connection plus a store whose
// table exists. StartOracleContainer skips the test when Docker is unavailable.
func newOracleIT(ctx context.Context, t *testing.T) (dbtypes.Interface, Store) {
	t.Helper()
	c, err := containers.StartOracleContainer(ctx, t, nil)
	require.NoError(t, err)
	c.WithCleanup(t)

	conn, err := database.NewConnection(&config.DatabaseConfig{
		Type:     database.Oracle,
		Host:     c.Host(),
		Port:     c.Port(),
		Username: c.Username(),
		Password: c.Password(),
		Oracle:   config.OracleConfig{Service: config.ServiceConfig{Name: c.Database()}},
		Pool:     itPoolConfig(),
	}, itLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.Health(ctx))

	store, err := NewOracleStore(itTable)
	require.NoError(t, err)
	require.NoError(t, store.CreateTable(ctx, conn))
	return conn, store
}

func TestOutboxDedupPostgresIntegration(t *testing.T) {
	ctx := context.Background()
	conn, store, _ := newPostgresIT(ctx, t)
	require.NoError(t, store.CreateTable(ctx, conn))
	runDedupScenarios(ctx, t, conn, store, dbtypes.PostgreSQL)
}

func TestOutboxDedupOracleIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	conn, store := newOracleIT(ctx, t)
	runDedupScenarios(ctx, t, conn, store, dbtypes.Oracle)
}

type dedupRow struct {
	status     string
	retryCount int
	payload    []byte
}

func runDedupScenarios(ctx context.Context, t *testing.T, conn dbtypes.Interface, store Store, vendor dbtypes.Vendor) {
	pub := newPublisher(store, "orders", nil)
	keyed := func(key, payload string) *app.OutboxEvent {
		return &app.OutboxEvent{
			EventType: "order.created", AggregateID: "order-1",
			Payload: []byte(payload), DedupKey: key,
		}
	}
	unkeyed := &app.OutboxEvent{EventType: "order.noted", AggregateID: "order-1", Payload: []byte(`{}`)}
	// Both take the subtest's t: a require on the parent from inside a subtest would end
	// the remaining scenarios instead of failing the one that broke.
	publish := func(t *testing.T, tx dbtypes.Tx, event *app.OutboxEvent) string {
		t.Helper()
		id, err := pub.Publish(ctx, tx, event)
		require.NoError(t, err)
		return id
	}
	begin := func(t *testing.T) dbtypes.Tx {
		t.Helper()
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		return tx
	}

	t.Run("duplicate_in_one_transaction", func(t *testing.T) {
		tx := begin(t)
		first := publish(t, tx, keyed("same-tx", `{"n":1}`))
		again := publish(t, tx, keyed("same-tx", `{"n":2}`))
		other := publish(t, tx, unkeyed)
		require.NoError(t, tx.Commit(ctx), "the duplicate left the transaction usable")

		assert.Equal(t, first, again)
		rows := dedupRowsByID(ctx, t, conn, vendor, first)
		require.Len(t, rows, 1)
		assert.JSONEq(t, `{"n":1}`, string(rows[0].payload), "the first payload wins")
		assert.Len(t, dedupRowsByID(ctx, t, conn, vendor, other), 1, "the write after the duplicate committed")
	})

	t.Run("duplicate_in_two_transactions", func(t *testing.T) {
		tx := begin(t)
		first := publish(t, tx, keyed("two-tx", `{"n":1}`))
		require.NoError(t, tx.Commit(ctx))

		tx = begin(t)
		again := publish(t, tx, keyed("two-tx", `{"n":2}`))
		other := publish(t, tx, unkeyed)
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, first, again)
		assert.Len(t, dedupRowsByID(ctx, t, conn, vendor, first), 1)
		assert.Len(t, dedupRowsByID(ctx, t, conn, vendor, other), 1)
	})

	t.Run("concurrent_duplicate_after_commit", func(t *testing.T) {
		tx1 := begin(t)
		first := publish(t, tx1, keyed("concurrent-commit", `{"n":1}`))
		second := publishConcurrently(ctx, t, begin(t), pub, keyed("concurrent-commit", `{"n":2}`))
		require.NoError(t, tx1.Commit(ctx))

		got := <-second
		require.NoError(t, got.err)
		assert.Equal(t, first, got.id)
		rows := dedupRowsByID(ctx, t, conn, vendor, first)
		require.Len(t, rows, 1)
		assert.JSONEq(t, `{"n":1}`, string(rows[0].payload))
	})

	t.Run("concurrent_duplicate_after_rollback", func(t *testing.T) {
		tx1 := begin(t)
		first := publish(t, tx1, keyed("concurrent-rollback", `{"n":1}`))
		second := publishConcurrently(ctx, t, begin(t), pub, keyed("concurrent-rollback", `{"n":2}`))
		require.NoError(t, tx1.Rollback(ctx))

		got := <-second
		require.NoError(t, got.err)
		assert.Equal(t, first, got.id)
		rows := dedupRowsByID(ctx, t, conn, vendor, first)
		require.Len(t, rows, 1, "the second publish wrote the row the first rolled back")
		assert.JSONEq(t, `{"n":2}`, string(rows[0].payload))
	})

	t.Run("dead_lettered_row_stays_dead_lettered", func(t *testing.T) {
		tx := begin(t)
		first := publish(t, tx, keyed("dead-lettered", `{"n":1}`))
		require.NoError(t, tx.Commit(ctx))
		require.NoError(t, store.MarkDeadLettered(ctx, conn, first, "poison"))

		tx = begin(t)
		again := publish(t, tx, keyed("dead-lettered", `{"n":2}`))
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, first, again)
		rows := dedupRowsByID(ctx, t, conn, vendor, first)
		require.Len(t, rows, 1)
		assert.Equal(t, StatusFailed, rows[0].status)
		assert.Equal(t, 1, rows[0].retryCount)
		assert.JSONEq(t, `{"n":1}`, string(rows[0].payload))
	})
}

type publishResult struct {
	id  string
	err error
}

// publishConcurrently publishes event on tx in a goroutine, which commits tx once Publish
// returns. It asserts the publish is still blocked after dedupBlockWindow, behind the
// caller's uncommitted row with the same id.
func publishConcurrently(ctx context.Context, t *testing.T, tx dbtypes.Tx, pub app.OutboxPublisher, event *app.OutboxEvent) <-chan publishResult {
	t.Helper()
	done := make(chan publishResult, 1)
	go func() {
		id, err := pub.Publish(ctx, tx, event)
		if err == nil {
			err = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		done <- publishResult{id: id, err: err}
	}()
	select {
	case got := <-done:
		t.Fatalf("the concurrent duplicate returned before the first transaction ended: %+v", got)
	case <-time.After(dedupBlockWindow):
	}
	return done
}

func dedupRowsByID(ctx context.Context, t *testing.T, conn dbtypes.Interface, vendor dbtypes.Vendor, id string) []dedupRow {
	t.Helper()
	qb := database.NewQueryBuilder(vendor)
	f := qb.Filter()
	var rows []dedupRow
	err := database.ExecuteQueryMany(ctx, conn,
		qb.Select("status", "retry_count", "payload").From(itTable).Where(f.Eq("id", id)),
		"dedup rows by id", func(r *sql.Rows) error {
			var row dedupRow
			if err := r.Scan(&row.status, &row.retryCount, &row.payload); err != nil {
				return err
			}
			rows = append(rows, row)
			return nil
		})
	require.NoError(t, err)
	return rows
}
