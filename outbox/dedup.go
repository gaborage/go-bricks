package outbox

import (
	"context"
	"encoding/binary"
	"fmt"

	"github.com/google/uuid"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// dedupNamespace is the name-based UUID namespace every keyed event ID is derived
// under (ADR-195). Stored rows and consumer ledgers hold IDs derived from it, so it
// and the layout in dedupEventID never change.
var dedupNamespace = uuid.MustParse("7ac30f60-3dac-4eba-9a01-016621b77c4f")

// dedupEventID derives a keyed event's ID: a version-5 UUID over the record's lane,
// tenant stamp, event type, exchange, routing key and stream, then the caller's key,
// each field preceded by its length as a big-endian uint64. The fixed field order and
// the length prefixes make the input unambiguous, so moving bytes between adjacent
// fields changes the ID, and the lane tag keeps an AMQP destination and a stream
// apart. The record's destination fields must already hold the resolved destination.
func dedupEventID(stamp string, record *Record, key string) string {
	fields := [...]string{record.Lane, stamp, record.EventType, record.Exchange, record.RoutingKey, record.Stream, key}
	size := 8 * len(fields)
	for _, field := range fields {
		size += len(field)
	}
	name := make([]byte, 0, size)
	for _, field := range fields {
		name = binary.BigEndian.AppendUint64(name, uint64(len(field))) // #nosec G115 -- a length is never negative
		name = append(name, field...)
	}
	return uuid.NewSHA1(dedupNamespace, name).String()
}

// idempotentInserter is the store capability a keyed event needs: an insert that
// writes nothing when a row with the record's ID already exists, and leaves the
// transaction usable. Both vendor stores implement it; the Store interface does not
// carry it, so implementers outside the package are unaffected.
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

// The publisher is handed the vendor store itself, so both must keep the capability:
// a missing one would refuse every keyed event at runtime.
var (
	_ idempotentInserter = (*postgresStore)(nil)
	_ idempotentInserter = (*oracleStore)(nil)
)
