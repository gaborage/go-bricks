package outbox

import (
	"context"
	"fmt"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// idempotentInserter is the store capability a keyed event needs: an insert that
// writes nothing when a row with the record's ID already exists, and leaves the
// transaction usable. Both vendor stores and lazyStore implement it; the Store
// interface does not carry it, so implementers outside the package are unaffected.
type idempotentInserter interface {
	insertIfAbsent(ctx context.Context, tx dbtypes.Tx, record *Record) error
}

// insertKeyed writes a keyed record through the store's idempotent insert. A store
// without one is refused rather than given a plain insert: on PostgreSQL a duplicate
// plain insert aborts the caller's transaction.
func insertKeyed(ctx context.Context, store Store, tx dbtypes.Tx, record *Record) error {
	inserter, ok := store.(idempotentInserter)
	if !ok {
		return fmt.Errorf("outbox: store %T cannot skip a duplicate event id, which a keyed event needs", store)
	}
	return inserter.insertIfAbsent(ctx, tx, record)
}

// The publisher reaches a vendor store only through lazyStore, so all three must keep
// the capability: a missing forward would refuse every keyed event at runtime.
var (
	_ idempotentInserter = (*postgresStore)(nil)
	_ idempotentInserter = (*oracleStore)(nil)
	_ idempotentInserter = (*lazyStore)(nil)
)
