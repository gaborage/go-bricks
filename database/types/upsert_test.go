package types

import (
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubPredicate struct{ squirrel.Sqlizer }

func (p stubPredicate) ToSQL() (sql string, args []any, err error) { return p.ToSql() }

func TestResolveUpsertOptionsWithoutOptions(t *testing.T) {
	resolved, err := ResolveUpsertOptions()
	require.NoError(t, err)
	assert.Nil(t, resolved.ConflictPredicate())
}

func TestResolveUpsertOptionsReturnsTheConflictPredicate(t *testing.T) {
	predicate := stubPredicate{}
	resolved, err := ResolveUpsertOptions(WithConflictPredicate(predicate))
	require.NoError(t, err)
	assert.Equal(t, predicate, resolved.ConflictPredicate())
}

func TestResolveUpsertOptionsRefusesMisuse(t *testing.T) {
	predicate := stubPredicate{}
	tests := []struct {
		name string
		opts []UpsertOption
		want string
	}{
		{name: "nil_option", opts: []UpsertOption{WithConflictPredicate(predicate), nil}, want: "option 2 is nil"},
		{name: "nil_predicate", opts: []UpsertOption{WithConflictPredicate(nil)}, want: "conflict predicate is nil"},
		{name: "predicate_twice", opts: []UpsertOption{WithConflictPredicate(predicate), WithConflictPredicate(predicate)}, want: "conflict predicate given 2 times"},
		{name: "nil_predicate_then_predicate", opts: []UpsertOption{WithConflictPredicate(nil), WithConflictPredicate(predicate)}, want: "conflict predicate given 2 times"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, err := ResolveUpsertOptions(tt.opts...)
			require.ErrorIs(t, err, ErrUpsertInvalidOption)
			assert.Contains(t, err.Error(), tt.want)
			assert.Nil(t, resolved.ConflictPredicate())
		})
	}
}
