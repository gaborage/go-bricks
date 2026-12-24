package builder

import (
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// ========== combineLogical ==========

// otherFilter is a dbtypes.Filter implementation that is NOT the package's own
// concrete Filter type.
type otherFilter struct {
	sql string
}

//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (o otherFilter) ToSql() (sql string, args []any, err error) { return o.sql, nil, nil }
func (o otherFilter) ToSQL() (sql string, args []any, err error) { return o.ToSql() }

var (
	_ dbtypes.Filter     = otherFilter{}
	_ dbtypes.JoinFilter = otherFilter{}
)

func TestCombineLogicalSkipsNilFilters(t *testing.T) {
	filters := []dbtypes.Filter{
		nil,
		Filter{sqlizer: squirrel.Expr("a = ?", 1)},
		nil,
		Filter{sqlizer: squirrel.Expr("b = ?", 2)},
	}

	combined := combineLogical[dbtypes.Filter, squirrel.And](andDoor, filters, wrapFilter)

	sql, args, err := combined.ToSQL()
	require.NoError(t, err)
	assert.Equal(t, "(a = ? AND b = ?)", sql)
	assert.Equal(t, []any{1, 2}, args)
}

func TestCombineLogicalUsesOrContainer(t *testing.T) {
	filters := []dbtypes.JoinFilter{
		JoinFilter{sqlizer: squirrel.Expr("a.id = b.id")},
		JoinFilter{sqlizer: squirrel.Expr("a.id = c.id")},
	}

	combined := combineLogical[dbtypes.JoinFilter, squirrel.Or](joinOrDoor, filters, wrapJoinFilter)

	sql, _, err := combined.ToSQL()
	require.NoError(t, err)
	assert.Equal(t, "(a.id = b.id OR a.id = c.id)", sql)
}

func TestCombineLogicalRendersAForeignImplementation(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	sql, _, err := qb.Filter().And(otherFilter{sql: "x = 1"}, qb.Filter().Null("y")).ToSQL()

	require.NoError(t, err)
	assert.Equal(t, "(x = 1 AND y IS NULL)", sql)
}

// ========== predicate admission ==========

// sqlRenderer is what a predicate and a whole statement have in common.
type sqlRenderer interface {
	ToSQL() (sql string, args []any, err error)
}

func selectFrom(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
	return qb.Select("id").From("t")
}

func upsertWithPredicate(qb *QueryBuilder, p dbtypes.Filter) (sql string, args []any, err error) {
	return qb.BuildUpsert("t", []string{"k"}, map[string]any{"k": 1, "a": 2}, map[string]any{"a": 2},
		dbtypes.WithConflictPredicate(p))
}

// predicateDoors lists every door that refuses a nil predicate with
// ErrPredicateRequired; label is the name its refusal carries. Filter and
// JoinFilter share a method set, so one value feeds both families.
var predicateDoors = []struct {
	name, label string
	build       func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer
}{
	{name: "select_where", label: "Where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).Where(p) }},
	{name: "update_where", label: "Where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return qb.Update("t").Set("a", 1).Where(p) }},
	{name: "delete_where", label: "Where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return qb.Delete("t").Where(p) }},
	{name: "join_on", label: "JoinOn", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).JoinOn("u", p) }},
	{name: "left_join_on", label: "LeftJoinOn", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).LeftJoinOn("u", p) }},
	{name: "right_join_on", label: "RightJoinOn", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).RightJoinOn("u", p) }},
	{name: "inner_join_on", label: "InnerJoinOn", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).InnerJoinOn("u", p) }},
	{name: "not", label: "Not", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return qb.Filter().Not(p) }},
}

func requireRefused(t *testing.T, built sqlRenderer, wantMsg string) {
	t.Helper()
	sql, args, err := built.ToSQL()
	require.ErrorIs(t, err, dbtypes.ErrPredicateRequired)
	require.EqualError(t, err, wantMsg)
	assert.Empty(t, sql)
	assert.Empty(t, args)
}

const predicateRequired = ": a non-nil predicate is required: got "

// The remedies differ on purpose: skipping Where keeps what an empty And meant
// and inverts what an empty Or meant, and a JoinFilter's concerns the JOIN.
const (
	emptyAnd = "And" + predicateRequired + "no non-nil member; an empty And would match every row; " +
		"call Where only with at least one non-nil member; if filters holds no nil: if len(filters) > 0 { q = q.Where(f.And(filters...)) }"
	emptyOr = "Or" + predicateRequired + "no non-nil member; an empty Or would match no row, " +
		"and dropping the Where instead would match every row; decide the empty case before building the query, " +
		"usually by returning the empty result without querying"
	emptyJoinAnd = "And" + predicateRequired + "no non-nil member; an empty And would join every row pair; " +
		"decide the empty case before adding the JOIN, and call CrossJoinOn if every pair is intended"
	emptyJoinOr = "Or" + predicateRequired + "no non-nil member; an empty Or would join no row pair; " +
		"decide the empty case before adding the JOIN; CrossJoinOn would join every pair instead"
)

// TestPredicateDoorsRefuseANilPredicate pins ADR-200: no door panics on a nil
// predicate, drops it or renders a clause without one, and one sentinel matches
// at all of them.
func TestPredicateDoorsRefuseANilPredicate(t *testing.T) {
	var nilVariable dbtypes.Filter
	inputs := []struct {
		name string
		pred dbtypes.Filter
		got  string
	}{
		{name: "untyped_nil", pred: nil, got: "<nil>"},
		{name: "nil_interface_variable", pred: nilVariable, got: "<nil>"},
		{name: "typed_nil_pointer", pred: (*Filter)(nil), got: "*builder.Filter"},
		{name: "typed_nil_foreign_pointer", pred: (*otherFilter)(nil), got: "*builder.otherFilter"},
	}
	for _, v := range inListVendors {
		for _, d := range predicateDoors {
			for _, in := range inputs {
				t.Run(v.vendor+"_"+d.name+"_"+in.name, func(t *testing.T) {
					requireRefused(t, d.build(NewQueryBuilder(v.vendor), in.pred), d.label+predicateRequired+in.got)
				})
			}
		}
		for _, in := range inputs {
			t.Run(v.vendor+"_having_"+in.name, func(t *testing.T) {
				sql, _, err := selectFrom(NewQueryBuilder(v.vendor)).Having(in.pred).ToSQL()

				require.ErrorIs(t, err, dbtypes.ErrPredicateRequired)
				require.ErrorIs(t, err, dbtypes.ErrUnsupportedHavingPredicate)
				assert.Empty(t, sql)
			})
			t.Run(v.vendor+"_conflict_predicate_"+in.name, func(t *testing.T) {
				sql, _, err := upsertWithPredicate(NewQueryBuilder(v.vendor), in.pred)

				require.ErrorIs(t, err, dbtypes.ErrPredicateRequired)
				require.ErrorIs(t, err, dbtypes.ErrUpsertInvalidOption)
				assert.Empty(t, sql)
			})
		}
	}
}

// TestAndOrRefuseWhenNoMemberIsReal pins the zero-member half of the rule: an
// empty And would match every row and an empty Or none.
func TestAndOrRefuseWhenNoMemberIsReal(t *testing.T) {
	for _, v := range inListVendors {
		qb := NewQueryBuilder(v.vendor)
		f, jf := qb.Filter(), qb.JoinFilter()
		eq := f.Eq("a", 1)
		typedNil := (*otherFilter)(nil)
		const nilPointer = predicateRequired + "*builder.otherFilter"
		tests := []struct {
			name string
			pred dbtypes.Filter
			want string
		}{
			{name: "f_and_no_args", pred: f.And(), want: emptyAnd},
			{name: "f_or_no_args", pred: f.Or(), want: emptyOr},
			{name: "jf_and_no_args", pred: jf.And(), want: emptyJoinAnd},
			{name: "jf_or_no_args", pred: jf.Or(), want: emptyJoinOr},
			{name: "f_and_all_nil", pred: f.And(nil, nil), want: emptyAnd},
			{name: "f_or_all_nil", pred: f.Or(nil, nil), want: emptyOr},
			{name: "jf_and_all_nil", pred: jf.And(nil, nil), want: emptyJoinAnd},
			{name: "jf_or_all_nil", pred: jf.Or(nil, nil), want: emptyJoinOr},
			{name: "f_and_typed_nil_beside_real", pred: f.And(eq, typedNil), want: "And" + nilPointer},
			{name: "f_or_typed_nil_beside_real", pred: f.Or(eq, typedNil), want: "Or" + nilPointer},
			{name: "jf_and_typed_nil_beside_real", pred: jf.And(eq, typedNil), want: "And" + nilPointer},
			{name: "jf_or_typed_nil_beside_real", pred: jf.Or(eq, typedNil), want: "Or" + nilPointer},
		}
		for _, tt := range tests {
			t.Run(v.vendor+"_"+tt.name, func(t *testing.T) {
				requireRefused(t, tt.pred, tt.want)
			})
		}
	}
}

// TestAndOrSkipANilMemberBesideAReal pins the half that stays: an optional
// condition is passed as is, down to one real member.
func TestAndOrSkipANilMemberBesideAReal(t *testing.T) {
	for _, v := range inListVendors {
		qb := NewQueryBuilder(v.vendor)
		f, jf := qb.Filter(), qb.JoinFilter()
		tests := []struct {
			name string
			pred dbtypes.Filter
		}{
			{name: "f_and", pred: f.And(nil, f.Eq("a", 1))},
			{name: "f_or", pred: f.Or(f.Eq("a", 1), nil)},
			{name: "jf_and", pred: jf.And(nil, jf.Eq("a", 1))},
			{name: "jf_or", pred: jf.Or(jf.Eq("a", 1), nil)},
		}
		for _, tt := range tests {
			t.Run(v.vendor+"_"+tt.name, func(t *testing.T) {
				sql, args, err := selectFrom(qb).Where(tt.pred).ToSQL()

				require.NoError(t, err)
				assert.Equal(t, "SELECT id FROM t WHERE (a = "+v.placeholder+")", sql)
				assert.Equal(t, []any{1}, args)
			})
		}
	}
}

// TestRefusedPredicateSurfacesWhereverItIsNested pins that a refused filter
// carries its refusal, and the door that made it, into any larger statement.
func TestRefusedPredicateSurfacesWhereverItIsNested(t *testing.T) {
	refusals := []struct {
		name string
		pred func(f dbtypes.FilterFactory) dbtypes.Filter
		msg  string
	}{
		{name: "not_nil", pred: func(f dbtypes.FilterFactory) dbtypes.Filter { return f.Not(nil) }, msg: "Not" + predicateRequired + "<nil>"},
		{name: "empty_and", pred: func(f dbtypes.FilterFactory) dbtypes.Filter { return f.And() }, msg: emptyAnd},
		{name: "empty_or", pred: func(f dbtypes.FilterFactory) dbtypes.Filter { return f.Or() }, msg: emptyOr},
	}
	nests := []struct {
		name   string
		prefix string
		build  func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer
	}{
		{name: "where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).Where(p) }},
		{name: "and", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).Where(qb.Filter().And(qb.Filter().Eq("a", 1), p))
		}},
		{name: "or", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).Where(qb.Filter().Or(qb.Filter().Eq("a", 1), p))
		}},
		{name: "not", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).Where(qb.Filter().Not(p)) }},
		{name: "update_beside_real", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return qb.Update("t").Set("a", 1).Where(qb.Filter().Eq("a", 1)).Where(p)
		}},
		{name: "delete_beside_real", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return qb.Delete("t").Where(qb.Filter().Eq("a", 1)).Where(p)
		}},
		{name: "exists", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).Where(qb.Filter().Exists(selectFrom(qb).Where(p)))
		}},
		{name: "having", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).GroupBy("id").Having(p) }},
		{name: "join", prefix: "JoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).JoinOn("u", p) }},
	}
	for _, v := range inListVendors {
		for _, r := range refusals {
			for _, n := range nests {
				t.Run(v.vendor+"_"+r.name+"_"+n.name, func(t *testing.T) {
					qb := NewQueryBuilder(v.vendor)
					requireRefused(t, n.build(qb, r.pred(qb.Filter())), n.prefix+r.msg)
				})
			}
			t.Run(v.vendor+"_"+r.name+"_conflict_predicate", func(t *testing.T) {
				qb := NewQueryBuilder(v.vendor)

				sql, args, err := upsertWithPredicate(qb, r.pred(qb.Filter()))

				require.ErrorIs(t, err, dbtypes.ErrPredicateRequired)
				require.ErrorIs(t, err, dbtypes.ErrUpsertInvalidOption)
				assert.Contains(t, err.Error(), r.msg)
				assert.Empty(t, sql)
				assert.Empty(t, args)
			})
		}
	}
}

// The list doors (In/NotIn through comparePredicate) and nullPredicate have no
// direct tests here: every branch (empty/non-empty list, IN and NOT IN,
// column-validation error, operand-resolution error, the jf expression splice
// and its blank-SQL refusal, the f expression refusal, Oracle reserved-word
// quoting) is already exercised through
// both families' In/NotIn/Null/NotNull in filter_test.go and join_filter_test.go,
// plus the shared column-validation and cyclic-pointer suites
// (TestFilterColumnsValidateIdentifiers, TestOperandResolutionRefusesACyclicPointer).
// A byte-for-byte duplicate at this layer would not add coverage.
