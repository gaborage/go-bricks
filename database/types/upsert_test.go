package types

import (
	"errors"
	"strings"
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
		{name: "typed_nil_pointer_predicate", opts: []UpsertOption{WithConflictPredicate((*stubPredicate)(nil))}, want: "conflict predicate is a nil *types.stubPredicate"},
		{name: "predicate_twice", opts: []UpsertOption{WithConflictPredicate(predicate), WithConflictPredicate(predicate)}, want: "conflict predicate given 2 times"},
		{name: "nil_predicate_then_predicate", opts: []UpsertOption{WithConflictPredicate(nil), WithConflictPredicate(predicate)}, want: "conflict predicate given 2 times"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, err := ResolveUpsertOptions(tt.opts...)
			require.ErrorIs(t, err, ErrUpsertInvalidOption)
			assert.Contains(t, err.Error(), tt.want)
			assert.Equal(t, strings.HasPrefix(tt.want, "conflict predicate is"), errors.Is(err, ErrPredicateRequired))
			assert.Nil(t, resolved.ConflictPredicate())
		})
	}
}

func TestIsNilValue(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "nil_pointer", value: (*int)(nil), want: true},
		{name: "nil_func", value: (func())(nil), want: true},
		{name: "nil_map", value: map[string]any(nil), want: true},
		{name: "nil_slice", value: []any(nil), want: true},
		{name: "nil_chan", value: chan any(nil), want: true},
		{name: "untyped_nil", value: nil, want: false},
		{name: "pointer", value: new(int), want: false},
		{name: "func", value: func() {}, want: false},
		{name: "empty_map", value: map[string]any{}, want: false},
		{name: "empty_slice", value: []any{}, want: false},
		{name: "struct", value: struct{}{}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isNilValue(tt.value))
		})
	}
}
