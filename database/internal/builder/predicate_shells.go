package builder

import "github.com/Masterminds/squirrel"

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

// combineLogical is the shared body of Filter.And/Or and JoinFilter.And/Or. The
// families differ only in the concrete wrapper, the operators only in the
// squirrel container C. A nil member is skipped.
func combineLogical[T squirrel.Sqlizer, C logicalContainer](
	filters []T,
	wrap func(squirrel.Sqlizer) T,
) T {
	sqlizers := make(C, 0, len(filters))
	for _, filter := range filters {
		if any(filter) == nil {
			continue
		}
		sqlizers = append(sqlizers, filter)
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
