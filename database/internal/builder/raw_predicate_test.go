package builder

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

const (
	blankRaw = "Raw: expression SQL cannot be empty"
	// blankRawArg stands for a caller's value, which no refusal may repeat.
	blankRawArg = "argument-value"
)

// TestBlankRawPredicateIsRefusedWhereverItIsHeld pins ADR-206: a blank condition
// fails the build through every holder, beside a real member too, where it
// rendered a bare clause or was dropped.
func TestBlankRawPredicateIsRefusedWhereverItIsHeld(t *testing.T) {
	conditions := []struct {
		name, sql string
		args      []any
	}{
		{name: "empty", sql: ""},
		{name: "whitespace", sql: " \t\n"},
		{name: "empty_with_argument", sql: "", args: []any{blankRawArg}},
		{name: "whitespace_with_argument", sql: "  ", args: []any{blankRawArg}},
	}
	// Filter and JoinFilter share a method set, so each family's Raw reaches every holder.
	families := []struct {
		name string
		raw  func(qb *QueryBuilder, sql string, args []any) dbtypes.Filter
	}{
		// SECURITY: Manual SQL review completed - fixed blank test input
		{name: "f", raw: func(qb *QueryBuilder, sql string, args []any) dbtypes.Filter { return qb.Filter().Raw(sql, args...) }},
		// SECURITY: Manual SQL review completed - fixed blank test input
		{name: "jf", raw: func(qb *QueryBuilder, sql string, args []any) dbtypes.Filter {
			return qb.JoinFilter().Raw(sql, args...)
		}},
	}
	holders := []struct {
		name, prefix string
		build        func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer
	}{
		{name: "alone", build: func(_ *QueryBuilder, p dbtypes.Filter) sqlRenderer { return p }},
		{name: "select_where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).Where(p) }},
		{name: "update_where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return qb.Update("t").Set("a", 1).Where(p) }},
		{name: "delete_where", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return qb.Delete("t").Where(p) }},
		{name: "delete_and_beside_real", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return qb.Delete("t").Where(qb.Filter().And(p, qb.Filter().Eq("a", 1)))
		}},
		{name: "or_beside_real", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).Where(qb.Filter().Or(qb.Filter().Eq("a", 1), p))
		}},
		{name: "join_and_beside_real", prefix: "JoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).JoinOn("u", qb.JoinFilter().And(qb.JoinFilter().Eq("a", 1), p))
		}},
		{name: "not", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).Where(qb.Filter().Not(p)) }},
		{name: "join_on", prefix: "JoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).JoinOn("u", p) }},
		{name: "left_join_on", prefix: "LeftJoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).LeftJoinOn("u", p) }},
		{name: "right_join_on", prefix: "RightJoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).RightJoinOn("u", p) }},
		{name: "inner_join_on", prefix: "InnerJoinOn filter error: ", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).InnerJoinOn("u", p) }},
		{name: "exists", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer {
			return selectFrom(qb).Where(qb.Filter().Exists(selectFrom(qb).Where(p)))
		}},
		{name: "having", build: func(qb *QueryBuilder, p dbtypes.Filter) sqlRenderer { return selectFrom(qb).GroupBy("id").Having(p) }},
	}
	for _, v := range inListVendors {
		for _, fam := range families {
			for _, c := range conditions {
				label := v.vendor + "_" + fam.name + "_" + c.name + "_"
				for _, h := range holders {
					t.Run(label+h.name, func(t *testing.T) {
						qb := NewQueryBuilder(v.vendor)

						sql, args, err := h.build(qb, fam.raw(qb, c.sql, c.args)).ToSQL()

						require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
						require.EqualError(t, err, h.prefix+blankRaw)
						assert.Empty(t, sql)
						assert.Empty(t, args)
					})
				}
				t.Run(label+"conflict_predicate", func(t *testing.T) {
					qb := NewQueryBuilder(v.vendor)

					sql, args, err := upsertWithPredicate(qb, fam.raw(qb, c.sql, c.args))

					require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
					require.ErrorIs(t, err, dbtypes.ErrUpsertInvalidOption)
					assert.NotContains(t, err.Error(), blankRawArg)
					assert.Empty(t, sql)
					assert.Empty(t, args)
				})
			}
		}
	}
}

// TestBlankHavingStringIsRefused covers the string form, which reaches squirrel
// without passing through Raw.
func TestBlankHavingStringIsRefused(t *testing.T) {
	for _, v := range inListVendors {
		for _, tt := range []struct {
			name, pred string
			args       []any
		}{
			{name: "empty", pred: ""},
			{name: "whitespace", pred: " \t\n"},
			{name: "empty_with_argument", pred: "", args: []any{blankRawArg}},
		} {
			t.Run(v.vendor+"_"+tt.name, func(t *testing.T) {
				// SECURITY: Manual SQL review completed - fixed blank test input
				sql, args, err := selectFrom(NewQueryBuilder(v.vendor)).GroupBy("id").Having(tt.pred, tt.args...).ToSQL()

				require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
				require.EqualError(t, err, "Having: expression SQL cannot be empty")
				assert.Empty(t, sql)
				assert.Empty(t, args)
			})
		}
	}
}

// TestNonBlankRawConditionIsNotTrimmed pins that only blankness is judged: the
// text renders as written, surrounding whitespace included.
func TestNonBlankRawConditionIsNotTrimmed(t *testing.T) {
	for _, v := range inListVendors {
		t.Run(v.vendor, func(t *testing.T) {
			qb := NewQueryBuilder(v.vendor)

			// SECURITY: Manual SQL review completed - constant text, value parameterized
			raw := qb.Filter().Raw(" a = ? ", 1)
			// SECURITY: Manual SQL review completed - constant text, no value
			sql, args, err := selectFrom(qb).Where(raw).GroupBy("id").Having(" COUNT(*) > 0 ").ToSQL()

			require.NoError(t, err)
			assert.Equal(t, "SELECT id FROM t WHERE  a = "+v.placeholder+"  GROUP BY id HAVING  COUNT(*) > 0 ", sql)
			assert.Equal(t, []any{1}, args)
		})
	}
}
