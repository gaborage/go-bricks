//revive:disable-next-line:var-naming // Package name "types" avoids circular imports.
package types

import (
	"errors"
	"fmt"
)

// Sentinel errors for validation failures in type constructors.
// These can be used with errors.Is() for programmatic error checking.
var (
	// ErrEmptyTableName is returned when Table() is called with an empty name.
	ErrEmptyTableName = errors.New("table name cannot be empty")

	// ErrEmptyTableAlias is returned when TableRef.As() is called with an empty alias.
	ErrEmptyTableAlias = errors.New("table alias cannot be empty")

	ErrNilTableRef = errors.New("table reference cannot be nil")

	// ErrOrderingOperandNotComparable is returned when an ordering comparison
	// (<, <=, >, >=) is given an operand that is not a scalar. There is no
	// rendering for one — `col < NULL` is never true whatever the data, and a set
	// has no ordinal meaning — so the door refuses instead of emitting SQL that
	// silently matches nothing.
	//
	// The refused forms are judged AFTER the operand is resolved, so they are
	// wider than their surface spelling: nil; a slice; an array (`[3]int{…}`,
	// which the builder classifies as a list exactly as it does a slice); a typed
	// nil pointer (`(*int)(nil)`, the ordinary spelling of an optional field),
	// which is dereferenced to nil; and a `driver.Valuer` whose Value() resolves
	// to NULL (`sql.NullString{}`). A `[]byte` and a Valuer HOLDING a value stay
	// scalars and are compared normally. A Valuer whose Value() FAILS is a
	// different error: that cause is reported wrapped, not as this sentinel.
	//
	// It lives here rather than in the builder because the builder is an internal
	// package: a sentinel a consumer cannot import is a sentinel a consumer
	// cannot match.
	ErrOrderingOperandNotComparable = errors.New("ordering comparison requires a scalar operand")

	// ErrEmptyExpressionSQL is returned when raw SQL text is empty or only
	// whitespace: by Expr() and every door that validates a RawExpression, and
	// from ToSQL (or BuildUpsert for WithConflictPredicate) for the condition of
	// f.Raw or jf.Raw and the string form of Having (ADR-206).
	ErrEmptyExpressionSQL = errors.New("expression SQL cannot be empty")

	// ErrTooManyAliases is returned when Expr() is called with more than 1 alias.
	ErrTooManyAliases = errors.New("expression accepts maximum 1 alias")

	// ErrInvalidAlias is returned when a RawExpression alias is not a bare
	// unquoted identifier. It replaces the former ErrDangerousAlias substring
	// denylist, which accepted everything it did not list.
	ErrInvalidAlias = errors.New("alias must be an unquoted identifier: a letter or underscore followed by letters, digits, underscore, $ or #")

	// ErrAliasInHaving is returned when a RawExpression carrying an alias, or a
	// non-nil pointer to one, is passed to Having. HAVING takes a predicate, not
	// a projected column, so an alias has nowhere to render; accepting one
	// silently would drop it.
	ErrAliasInHaving = errors.New("alias is not allowed in a HAVING predicate")

	// ErrUnsupportedHavingPredicate is returned when Having receives a predicate
	// outside its accepted forms (see SelectQueryBuilder.Having) or a Filter
	// followed by trailing arguments. The wrapped message names the received
	// type (%T), never its value.
	ErrUnsupportedHavingPredicate = errors.New("HAVING predicate must be a string, a RawExpression (or a non-nil pointer to one) or a Filter")

	// ErrPredicateRequired is returned when a predicate door receives a nil
	// filter, a typed-nil pointer included, or And/Or receives no non-nil one. It
	// surfaces from ToSQL, or from BuildUpsert for WithConflictPredicate, and the
	// message names the door. Having and WithConflictPredicate match it beside
	// ErrUnsupportedHavingPredicate and ErrUpsertInvalidOption (ADR-200).
	ErrPredicateRequired = errors.New("a non-nil predicate is required")

	// ErrAliasInValue is returned when a RawExpression carrying an alias is passed
	// to Set, SetMap or Values. A SET or VALUES cell projects nothing, so an alias
	// has nowhere to render; accepting one silently would drop it.
	ErrAliasInValue = errors.New("alias is not allowed in a SET or VALUES value")

	// ErrAliasInPredicate is returned when a RawExpression carrying an alias, or
	// a non-nil pointer to one, reaches a JoinFilterFactory value door: Eq,
	// NotEq, Lt, Lte, Gt, Gte, either Between bound, In or NotIn. A predicate
	// operand projects nothing, so an alias has nowhere to render; at a value or
	// predicate position accepting one silently would drop it (GroupBy and
	// OrderBy render the body by design).
	ErrAliasInPredicate = errors.New("alias is not allowed in a predicate operand")

	// ErrSqlizerOperand is returned when a squirrel.Sqlizer (a squirrel.Expr, a
	// squirrel map literal, a Filter, any type with ToSql) reaches a position that
	// would splice its SQL: a JoinFilterFactory Eq, NotEq, Lt, Lte, Gt or Gte
	// operand (judged after resolution, so a pointer to one too), either Between
	// bound, or a SET / VALUES cell (Set, SetMap, SetStruct, Values,
	// InsertStruct, InsertFields). A BuildUpsert insert or update value is refused
	// on every vendor, Oracle's MERGE included, which bound it, so one call gets
	// one verdict. A RawExpression is the only spliceable operand (ADR-178).
	ErrSqlizerOperand = errors.New("a squirrel.Sqlizer operand is not allowed (use qb.Expr() for an intended expression)")

	// ErrExpressionInFilter is returned when a RawExpression, or a non-nil
	// pointer to one, reaches a FilterFactory value door: Eq, NotEq, Lt, Lte, Gt,
	// Gte, either Between bound, In or NotIn. A FilterFactory door takes values:
	// an expression belongs to a JoinFilterFactory door, a SET or VALUES value
	// (BuildUpsert included), or an annotated f.Raw.
	ErrExpressionInFilter = errors.New("a RawExpression is not allowed as a Filter operand")

	// ErrRowLockWithPagination is returned by ToSQL on Oracle when a SELECT
	// carries both a row lock (any ForUpdate* call) and a Limit/Offset: the
	// Oracle SQL Language Reference, "Restrictions on the row_limiting_clause",
	// states "You cannot specify this clause with the for_update_clause". The
	// statement is refused here rather than rejected by the database at run time.
	ErrRowLockWithPagination = errors.New("a row lock cannot be combined with Limit/Offset on Oracle (row_limiting_clause restriction)")

	// ErrUpsertConflictColumnsRequired is returned when BuildUpsert gets no conflict columns.
	ErrUpsertConflictColumnsRequired = errors.New("conflict columns required for upsert")

	// ErrUpsertConflictColumnNotInserted is returned when a BuildUpsert conflict column is not an insert column.
	ErrUpsertConflictColumnNotInserted = errors.New("conflict column must be present in insert columns for upsert")

	// ErrUpsertConflictColumnInUpdateSet is returned when a BuildUpsert conflict column is also an update column.
	ErrUpsertConflictColumnInUpdateSet = errors.New("update column collides with conflict column (Oracle MERGE forbids updating ON-clause columns, ORA-38104; rejected on all vendors for parity)")

	// ErrUpsertInvalidOption is returned when a BuildUpsert option is misused: a
	// nil option, a nil conflict predicate, the conflict predicate given twice, or
	// a conflict predicate whose own rendering fails (that error is wrapped too).
	ErrUpsertInvalidOption = errors.New("invalid upsert option")

	// ErrUpsertConflictPredicateBindsValue is returned when a BuildUpsert conflict
	// predicate binds a value: it renders an argument, an unescaped `?` or a `$N`
	// (ADR-196).
	ErrUpsertConflictPredicateBindsValue = errors.New("upsert conflict predicate binds a value: a bound value cannot select a partial index " +
		"(PostgreSQL stops matching it once the statement runs on a generic plan); " +
		"a predicate comparing to a constant belongs in the insert builder's Suffix, with its SECURITY annotation")

	// ErrUpsertConflictPredicateUnsupported is returned when the vendor cannot
	// express a BuildUpsert conflict predicate: Oracle accepts only NotNull on the
	// single conflict column (ADR-196).
	ErrUpsertConflictPredicateUnsupported = errors.New("upsert conflict predicate not supported by this vendor")

	// ErrNilSubquery is returned when ValidateSubquery() is called with nil subquery.
	ErrNilSubquery = errors.New("subquery cannot be nil")

	// ErrInvalidSubquery is returned when subquery validation fails.
	ErrInvalidSubquery = errors.New("invalid subquery")

	// ErrEmptySubquerySQL is returned when subquery produces empty SQL.
	ErrEmptySubquerySQL = errors.New("subquery produced empty SQL")
)

// InvalidAliasError reports an alias argument that the identifier grammar
// refuses. Columns.As panics with this value rather than returning an error:
// its signature has no error channel, and an alias is a developer constant, so a
// violation is a programming error surfaced at construction rather than a
// deferred query error.
//
// It is a distinct type so a recovery site can report the panic by TYPE without
// rendering the refused alias (ADR-081), and so a caller can match it:
//
//	var invalid *dbtypes.InvalidAliasError
//	if errors.As(recovered.(error), &invalid) { ... }
type InvalidAliasError struct {
	// Alias is the refused alias, exactly as it was passed.
	Alias string
}

func (e *InvalidAliasError) Error() string {
	return fmt.Sprintf("invalid table alias %q: must be a bare identifier "+
		"(e.g. \"u\") — an alias becomes SQL syntax and is validated before interpolation", e.Alias)
}
