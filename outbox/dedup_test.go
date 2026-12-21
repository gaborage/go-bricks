package outbox

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInsertKeyedRefusesAStoreWithoutIdempotentInsert(t *testing.T) {
	store := &mockStore{}
	err := insertKeyed(context.Background(), store, &mockTx{}, &Record{ID: "id"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot skip a duplicate event id")
	assert.Empty(t, store.insertedRecords, "a keyed record never falls back to the plain insert")
}
