package builder

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/Masterminds/squirrel"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// This file holds the generic bodies shared by Filter and JoinFilter — And/Or,
// Eq..Gte, Between, In, NotIn, Null/NotNull (#1259). The one real interface
// difference between the families — a jf value door splices a RawExpression,
// an f value door refuses it with ErrExpressionInFilter (a WHERE-side
// expression takes an annotated f.Raw) — is a doorFamily argument the value
// shells thread down to expressionOperand.

// logicalContainer is the squirrel wrapper And/Or fold into. squirrel.And and
// squirrel.Or are both named []squirrel.Sqlizer types that also render
// themselves, so combineLogical can pre-size the EXACT container type each
// unrolled method built by hand, rather than assembling a plain slice and
// converting it after the fact.
type logicalContainer interface {
	~[]squirrel.Sqlizer
	squirrel.Sqlizer
}

// admitPredicate judges a predicate once, before a door dereferences it or hands
// it to squirrel, which drops a nil one from a SELECT and renders a bare WHERE
// in an UPDATE or DELETE (ADR-200). Having and the upsert conflict predicate
// match the same sentinel beside their own.
func admitPredicate(door string, predicate squirrel.Sqlizer) error {
	if predicate == nil || isNilPointer(predicate) {
		return fmt.Errorf("%s: %w: got %T", door, dbtypes.ErrPredicateRequired, predicate)
	}
	return nil
}

// isNilPointer reports a typed-nil pointer, which squirrel would dereference.
func isNilPointer(v any) bool {
	r := reflect.ValueOf(v)
	return r.Kind() == reflect.Pointer && r.IsNil()
}

// admitRawSQL judges the text of a raw predicate. A blank one renders a clause
// with no predicate, or is dropped by squirrel's And and Or, so the statement
// runs with one condition fewer (ADR-206). The error names the door, never the
// arguments.
func admitRawSQL(door, condition string) error {
	if strings.TrimSpace(condition) == "" {
		return fmt.Errorf("%s: %w", door, dbtypes.ErrEmptyExpressionSQL)
	}
	return nil
}

// rawPredicate is the shared body of Filter.Raw and JoinFilter.Raw.
func rawPredicate[T squirrel.Sqlizer](condition string, args []any, wrap func(squirrel.Sqlizer) T) T {
	if err := admitRawSQL("Raw", condition); err != nil {
		return wrap(errorSqlizer{err: err})
	}
	return wrap(squirrel.Expr(condition, args...))
}

// logicalDoor names And or Or and says what to do about a call with no real
// member. The remedies differ because an empty And matches every row and an
// empty Or none: skipping Where keeps the first meaning and inverts the second.
// A JoinFilter guards a JOIN, not a Where, so its family has its own.
type logicalDoor struct {
	name  string
	empty string
}

var (
	andDoor = logicalDoor{
		name: "And",
		empty: "an empty And would match every row; call Where only with at least one non-nil member; " +
			"if filters holds no nil: if len(filters) > 0 { q = q.Where(f.And(filters...)) }",
	}
	orDoor = logicalDoor{
		name: "Or",
		empty: "an empty Or would match no row, and dropping the Where instead would match every row; " +
			"decide the empty case before building the query, usually by returning the empty result without querying",
	}
	joinAndDoor = logicalDoor{
		name: "And",
		empty: "an empty And would join every row pair; decide the empty case before adding the JOIN, " +
			"and call CrossJoinOn if every pair is intended",
	}
	joinOrDoor = logicalDoor{
		name: "Or",
		empty: "an empty Or would join no row pair; decide the empty case before adding the JOIN; " +
			"CrossJoinOn would join every pair instead",
	}
)

// combineLogical is the shared body of Filter.And/Or and JoinFilter.And/Or. The
// families differ only in the concrete wrapper, the operators only in the
// squirrel container C. A nil member beside a real one is skipped, so a caller
// can pass an optional condition as is; with no real member there is no
// predicate to render, and an empty And would match every row.
func combineLogical[T squirrel.Sqlizer, C logicalContainer](
	door logicalDoor,
	filters []T,
	wrap func(squirrel.Sqlizer) T,
) T {
	sqlizers := make(C, 0, len(filters))
	for _, filter := range filters {
		if any(filter) == nil {
			continue
		}
		if err := admitPredicate(door.name, filter); err != nil {
			return wrap(errorSqlizer{err: err})
		}
		sqlizers = append(sqlizers, filter)
	}
	if len(sqlizers) == 0 {
		return wrap(errorSqlizer{err: fmt.Errorf("%s: %w: got no non-nil member; %s", door.name, dbtypes.ErrPredicateRequired, door.empty)})
	}
	return wrap(sqlizers)
}

// comparePredicate is the shared body of Filter and JoinFilter Eq, NotEq, Lt,
// Lte, Gt, Gte, In and NotIn: quote the column, judge the operand, render the
// answer. A column failure or a refused operand is lifted through errorSqlizer,
// whose ToSql defers the error to the parent query's build.
func comparePredicate[T squirrel.Sqlizer](
	qb *QueryBuilder,
	column, op string,
	value any,
	family doorFamily,
	wrap func(squirrel.Sqlizer) T,
) T {
	quotedColumn, err := qb.quoteColumnForQuery(column)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	judged, err := judgeOperand(op, value, family)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	return wrap(renderPredicate(quotedColumn, op, judged))
}

// betweenPredicate is the shared body of Filter.Between and
// JoinFilter.Between. Each bound is an ordering operand judged on its own —
// lower under `>=`, upper under `<=` — so there is no rendering of
// `col >= NULL`, and each renders itself, a jf expression bound spliced beside
// a bound value.
func betweenPredicate[T squirrel.Sqlizer](
	qb *QueryBuilder,
	column string,
	lowerBound, upperBound any,
	family doorFamily,
	wrap func(squirrel.Sqlizer) T,
) T {
	quotedColumn, err := qb.quoteColumnForQuery(column)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	lower, err := judgeOperand(">=", lowerBound, family)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	upper, err := judgeOperand("<=", upperBound, family)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	return wrap(squirrel.And{
		renderPredicate(quotedColumn, ">=", lower),
		renderPredicate(quotedColumn, "<=", upper),
	})
}

// nullPredicate is the shared body of Filter.Null/NotNull and
// JoinFilter.Null/NotNull: quote the column and render whichever squirrel
// wrapper against a nil value — squirrel.Eq with a nil value renders IS
// NULL, squirrel.NotEq renders IS NOT NULL, exactly as the compare doors
// already render a nil operand, so a NULL check and a nil-operand comparison
// mean one thing rendered one way.
//
// negate selects IS NOT NULL over IS NULL.
//
// On a resolution failure, errorSqlizer (filter.go) is lifted through the
// same wrap used for real predicates — its ToSql defers the error to the
// parent query's build.
func nullPredicate[T squirrel.Sqlizer](
	qb *QueryBuilder,
	column string,
	negate bool,
	wrap func(squirrel.Sqlizer) T,
) T {
	quotedColumn, err := qb.quoteColumnForQuery(column)
	if err != nil {
		return wrap(errorSqlizer{err: err})
	}
	if negate {
		return wrap(squirrel.NotEq{quotedColumn: nil})
	}
	return wrap(squirrel.Eq{quotedColumn: nil})
}
