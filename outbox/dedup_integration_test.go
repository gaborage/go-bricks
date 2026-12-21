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

// dedupScenarioBudget bounds the scenarios on one vendor, separately from the container
// boot, so a hung duplicate fails its subtest instead of the package's go test timeout.
const dedupScenarioBudget = 2 * time.Minute

// newOracleIT starts an Oracle container and returns a live connection plus a store, the
// Oracle twin of newPostgresIT. The container helper skips the test without Docker.
func newOracleIT(ctx context.Context, t *testing.T) (dbtypes.Interface, Store) {
	t.Helper()
	c := containers.MustStartOracleContainer(ctx, t, nil).WithCleanup(t)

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
	return conn, store
}

func TestOutboxDedupPostgresIntegration(t *testing.T) {
	conn, store, _ := newPostgresIT(context.Background(), t)
	ctx := scenarioContext(t)
	require.NoError(t, store.CreateTable(ctx, conn))
	runDedupScenarios(ctx, t, conn, store, dbtypes.PostgreSQL)
}

func TestOutboxDedupOracleIntegration(t *testing.T) {
	bootCtx, cancelBoot := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancelBoot)
	conn, store := newOracleIT(bootCtx, t)
	ctx := scenarioContext(t)
	require.NoError(t, store.CreateTable(ctx, conn))
	runDedupScenarios(ctx, t, conn, store, dbtypes.Oracle)
}

func scenarioContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), dedupScenarioBudget)
	t.Cleanup(cancel)
	return ctx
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
		// A subtest that fails before its commit must not leave the row and connection held
		// for the scenarios after it; after a commit the rollback is a no-op.
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}

	publishCommitted := func(t *testing.T, event *app.OutboxEvent) string {
		t.Helper()
		tx := begin(t)
		id := publish(t, tx, event)
		require.NoError(t, tx.Commit(ctx))
		return id
	}
	onlyRow := func(t *testing.T, id string) dedupRow {
		t.Helper()
		rows := dedupRowsByID(ctx, t, conn, vendor, id)
		require.Len(t, rows, 1)
		return rows[0]
	}

	t.Run("duplicate_in_one_transaction", func(t *testing.T) {
		tx := begin(t)
		first := publish(t, tx, keyed("same-tx", `{"n":1}`))
		again := publish(t, tx, keyed("same-tx", `{"n":2}`))
		other := publish(t, tx, unkeyed)
		require.NoError(t, tx.Commit(ctx), "the duplicate left the transaction usable")

		assert.Equal(t, first, again)
		assert.JSONEq(t, `{"n":1}`, string(onlyRow(t, first).payload), "the first payload wins")
		onlyRow(t, other) // the write after the duplicate committed
	})

	t.Run("duplicate_in_two_transactions", func(t *testing.T) {
		first := publishCommitted(t, keyed("two-tx", `{"n":1}`))

		tx := begin(t)
		again := publish(t, tx, keyed("two-tx", `{"n":2}`))
		other := publish(t, tx, unkeyed)
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, first, again)
		onlyRow(t, first)
		onlyRow(t, other)
	})

	// A concurrent duplicate waits behind the first transaction's uncommitted row: it is
	// skipped when that transaction commits and written when it rolls back.
	concurrent := []struct {
		name        string
		end         func(tx dbtypes.Tx) error
		wantPayload string
	}{
		{name: "concurrent_duplicate_after_commit", end: func(tx dbtypes.Tx) error { return tx.Commit(ctx) }, wantPayload: `{"n":1}`},
		{name: "concurrent_duplicate_after_rollback", end: func(tx dbtypes.Tx) error { return tx.Rollback(ctx) }, wantPayload: `{"n":2}`},
	}
	for _, tt := range concurrent {
		t.Run(tt.name, func(t *testing.T) {
			tx1 := begin(t)
			first := publish(t, tx1, keyed(tt.name, `{"n":1}`))
			second := publishConcurrently(ctx, t, begin(t), pub, keyed(tt.name, `{"n":2}`))
			require.NoError(t, tt.end(tx1))

			var got publishResult
			select {
			case got = <-second:
			case <-time.After(dedupScenarioBudget / 2):
				t.Fatalf("the concurrent duplicate never returned after the first transaction ended")
			}
			require.NoError(t, got.err)
			assert.Equal(t, first, got.id)
			assert.JSONEq(t, tt.wantPayload, string(onlyRow(t, first).payload))
		})
	}

	t.Run("dead_lettered_row_stays_dead_lettered", func(t *testing.T) {
		first := publishCommitted(t, keyed("dead-lettered", `{"n":1}`))
		require.NoError(t, store.MarkDeadLettered(ctx, conn, first, "poison"))

		again := publishCommitted(t, keyed("dead-lettered", `{"n":2}`))

		assert.Equal(t, first, again)
		row := onlyRow(t, first)
		assert.Equal(t, StatusFailed, row.status)
		assert.Equal(t, 1, row.retryCount)
		assert.JSONEq(t, `{"n":1}`, string(row.payload))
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
