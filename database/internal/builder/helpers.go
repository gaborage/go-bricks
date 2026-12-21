package builder

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/Masterminds/squirrel"

	"github.com/gaborage/go-bricks/database/internal/sqllex"
	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// errCyclicOperand marks an operand whose pointer chain returns to a pointer the
// walk already followed, which no amount of dereferencing will resolve.
var errCyclicOperand = errors.New("operand pointer chain is cyclic")

// sortedKeys returns a deterministically ordered slice of keys from the provided map.
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// valuesByKeyOrder returns a slice of values from m following the order specified in keys.
func valuesByKeyOrder(m map[string]any, keys []string) []any {
	vals := make([]any, 0, len(keys))
	for _, k := range keys {
		vals = append(vals, m[k])
	}
	return vals
}

// valueCell prepares one SET/VALUES cell for squirrel: an expression the judge
// splices becomes squirrel.Expr so no placeholder or argument is emitted, a
// squirrel.Sqlizer squirrel would splice is refused (refuseSqlizer), and any
// other value is returned untouched. args, when given, bind the expression's
// `?` placeholders (SetExpr's door); Set passes none. The label names the
// column in the error.
func valueCell(label string, value any, args ...any) (any, error) {
	judged, err := judgeValueCell(value)
	if err != nil {
		return nil, cellErr(label, err)
	}
	if judged.kind != operandSpliced {
		return judged.value, nil
	}
	return squirrel.Expr(judged.sql, args...), nil
}

// valueCells judges every cell as valueCell does, copying the slice on the
// first spliced expression so a caller's variadic slice is never rewritten;
// label is called only on the error path.
func valueCells(values []any, label func(i int) string) ([]any, error) {
	out := values
	for i, v := range values {
		judged, err := judgeValueCell(v)
		if err != nil {
			return nil, cellErr(label(i), err)
		}
		if judged.kind != operandSpliced {
			continue
		}
		if len(out) == len(values) && &out[0] == &values[0] {
			out = append([]any(nil), values...)
		}
		out[i] = squirrel.Expr(judged.sql)
	}
	return out, nil
}

// judgeValueCell judges one SET / VALUES cell: the value family's judgment,
// then refuseSqlizer on anything it does not splice. The caller names the
// cell in the error (cellErr).
func judgeValueCell(value any) (operand, error) {
	judged, err := judgeOperand("", value, valueFamily)
	if err != nil {
		return operand{}, err
	}
	if judged.kind != operandSpliced {
		if err := refuseSqlizer(judged.value); err != nil {
			return operand{}, err
		}
	}
	return judged, nil
}

// cellErr names the cell a judged value failed in: its column, or its one-based
// position.
func cellErr(label string, err error) error {
	return fmt.Errorf("%s: %w", label, err)
}

// refuseSqlizer refuses a caller's value that squirrel would expand in place
// of a placeholder: a squirrel.Sqlizer, judged as squirrel receives it
// (ADR-178). Only the type is named, never the value.
func refuseSqlizer(value any) error {
	if _, isSqlizer := value.(squirrel.Sqlizer); isSqlizer {
		return fmt.Errorf("%w: %T", dbtypes.ErrSqlizerOperand, value)
	}
	return nil
}

// quotedColumnsInNameOrder sorts a map-shaped column set by the CALLER's names,
// validates each key under the caller's error context, and renders the
// normalized spelling through the vendor renderer — in that order.
//
// Both SetMap doors call it so a map cannot be ordered one way by UPDATE and
// another by INSERT: quoting before sorting orders Oracle by the leading quote
// ("level" ahead of id) and PostgreSQL by the bare name, which is the divergence
// #1185 reported. Sorting names first is also what keeps WHICH invalid key is
// reported deterministic.
//
// The returned keys are the caller's own, so values still follow them: two keys
// differing only in padding normalize alike but stay two cells, and the database
// reports the duplicate instead of one value being silently dropped.
func (qb *QueryBuilder) quotedColumnsInNameOrder(context string, clauses map[string]any) (keys, quoted []string, err error) {
	keys = sortedKeys(clauses)
	quoted = make([]string, len(keys))
	for i, key := range keys {
		rendered, keyErr := qb.quoteColumnWithContext(context, key)
		if keyErr != nil {
			return nil, nil, keyErr
		}
		quoted[i] = rendered
	}
	return keys, quoted, nil
}

// positionLabel labels a VALUES cell by its one-based position.
func positionLabel(i int) string { return fmt.Sprintf("value position %d", i+1) }

// keyLabel labels a SetMap cell by the caller's column key.
func keyLabel(keys []string) func(int) string {
	return func(i int) string { return keys[i] }
}

// upsertColumn pairs a caller's key with the normalized spelling the statement
// renders. Every identity check reads the normalized half — that is what makes
// the acceptance system judge what the renderer emits (#1196) — while a
// rejection names the half the caller wrote, so the message points at their own
// argument.
type upsertColumn struct {
	key        string
	normalized string
}

// normalizeUpsertColumns trims each key, rejects the ones no upsert can name,
// and returns the normalized spellings for the caller to render and compare.
// Returning the normalized identifier is the contract itself, the one
// normalizeAgainst gives every other identifier door: validating a trimmed value
// while rendering the untrimmed one is what left padded keys in the SQL here
// after every other door stopped emitting them (#1158).
//
// It is vendor-neutral on purpose: one rule at both doors is the point of #1187,
// and the Oracle rendering it judges against is the canonical single-token form
// of a key rather than the SQL either vendor emits.
func (qb *QueryBuilder) normalizeUpsertColumns(kind string, columns []string) ([]upsertColumn, error) {
	normalized := make([]upsertColumn, len(columns))
	for i, col := range columns {
		trimmed := strings.TrimSpace(col)
		if !isAcceptableUpsertColumnKey(trimmed) {
			return nil, fmt.Errorf("%s column %q is not a single column name for upsert", kind, col)
		}
		// The KEY shape is vendor-neutral (#1187); which characters a bare key
		// may carry is not, so the vendor judges it here as at every other door
		// (#1202). A quoted key keeps the union grammar, but not an exemption from
		// the vendor's byte cap: validateSegment judges length first and applies
		// the charset half only to a bare key.
		if err := qb.validateSegment(trimmed); err != nil {
			return nil, fmt.Errorf("%s column %q for %s: %w", kind, col, qb.vendor, err)
		}
		normalized[i] = upsertColumn{key: col, normalized: trimmed}
	}
	return normalized, nil
}

// normalizedColumnMap re-keys a caller's column map by the normalized spelling,
// so the vendor builders below name every column the way it was judged.
// Duplicate normalized keys cannot reach here: requireDistinctColumnIdentities
// refuses them on both vendors first.
func normalizedColumnMap(columns map[string]any, keys []upsertColumn) map[string]any {
	normalized := make(map[string]any, len(keys))
	for _, col := range keys {
		normalized[col.normalized] = columns[col.key]
	}
	return normalized
}

// normalizedSpellings returns just the normalized half of each column.
func normalizedSpellings(columns []upsertColumn) []string {
	spellings := make([]string, len(columns))
	for i, col := range columns {
		spellings[i] = col.normalized
	}
	return spellings
}

// requireConflictColumnsInInsertSet keeps one BuildUpsert call meaning one thing
// on both vendors. Oracle's MERGE names every conflict column in its ON clause as
// source.<column>, which the USING SELECT supplies only for inserted columns, so
// an absent one builds invalid SQL. PostgreSQL builds legal SQL — its conflict
// target only picks the arbiter index — but the proposed row then takes the
// column's default, so the conflict fires only when that default collides.
// Rejecting on both makes the caller state the value it is matching on.
//
// Membership is keyed by the column each key names, like the checks around it,
// so a conflict column that names an inserted column in a different spelling is
// accepted on Oracle, where `"ID"` and id are one column.
func (qb *QueryBuilder) requireConflictColumnsInInsertSet(conflictColumns, insertColumns []upsertColumn) error {
	insertIdentities := make(map[string]struct{}, len(insertColumns))
	for _, col := range insertColumns {
		insertIdentities[qb.upsertColumnName(col.normalized)] = struct{}{}
	}

	for _, col := range conflictColumns {
		if _, ok := insertIdentities[qb.upsertColumnName(col.normalized)]; !ok {
			return fmt.Errorf("%w: column %q", dbtypes.ErrUpsertConflictColumnNotInserted, col.key)
		}
	}
	return nil
}

// rejectConflictColumnUpdates keeps one BuildUpsert call meaning one thing on
// both vendors: Oracle's MERGE rejects an updated ON-clause column at execution
// (ORA-38104) while PostgreSQL would accept it, so both builders reject early.
func (qb *QueryBuilder) rejectConflictColumnUpdates(conflictColumns, updateColumns []upsertColumn) error {
	if len(updateColumns) == 0 {
		return nil
	}

	// Keyed by the column each key names, so a spelling that names the same
	// column cannot slip past. The caller passes the update keys in sorted
	// order, which keeps the reported name deterministic when two of them
	// collapse to one column.
	byIdentity := make(map[string]string, len(updateColumns))
	for _, col := range updateColumns {
		if identity := qb.upsertColumnName(col.normalized); byIdentity[identity] == "" {
			byIdentity[identity] = col.key
		}
	}

	for _, col := range conflictColumns {
		if updateCol, ok := byIdentity[qb.upsertColumnName(col.normalized)]; ok {
			return fmt.Errorf("%w: update column %q, conflict column %q", dbtypes.ErrUpsertConflictColumnInUpdateSet, updateCol, col.key)
		}
	}
	return nil
}

// conflictPredicateSQL resolves a BuildUpsert call's options and judges the
// conflict predicate they carry.
func (qb *QueryBuilder) conflictPredicateSQL(opts []dbtypes.UpsertOption, conflicts []upsertColumn) (string, error) {
	options, err := dbtypes.ResolveUpsertOptions(opts...)
	if err != nil {
		return "", err
	}
	return qb.judgeConflictPredicate(options.ConflictPredicate(), conflicts)
}

// judgeConflictPredicate settles a BuildUpsert conflict predicate and returns
// the SQL PostgreSQL renders after its conflict columns: empty without a
// predicate, and always empty on Oracle, which renders nothing for the one
// predicate it accepts (ADR-196). Rendering comes first, so a predicate that
// cannot render is option misuse on both vendors.
func (qb *QueryBuilder) judgeConflictPredicate(predicate dbtypes.Filter, conflicts []upsertColumn) (string, error) {
	if predicate == nil {
		return "", nil
	}
	if isNilValue(predicate) {
		return "", fmt.Errorf("%w: conflict predicate is a nil %T", dbtypes.ErrUpsertInvalidOption, predicate)
	}
	sql, args, err := predicate.ToSQL()
	if err != nil {
		return "", fmt.Errorf("%w: conflict predicate: %w", dbtypes.ErrUpsertInvalidOption, err)
	}
	if strings.TrimSpace(sql) == "" {
		return "", fmt.Errorf("%w: conflict predicate rendered no SQL", dbtypes.ErrUpsertInvalidOption)
	}
	if qb.vendor == dbtypes.Oracle {
		if !qb.isConflictNullExclusion(predicate, conflicts) {
			return "", fmt.Errorf("%w: %s accepts only NotNull on the single conflict column", dbtypes.ErrUpsertConflictPredicateUnsupported, qb.vendor)
		}
		return "", nil
	}
	// A `?` the predicate carries without an argument would still be numbered by
	// squirrel's placeholder pass and bind the statement's next value, and a `$N`
	// written into a Raw names one of the statement's own parameters, so each
	// binds a value as surely as an argument does.
	if len(args) > 0 || hasUnescapedPlaceholder(sql) || dollarPlaceholder.MatchString(sql) {
		return "", dbtypes.ErrUpsertConflictPredicateBindsValue
	}
	return sql, nil
}

// isConflictNullExclusion reports whether predicate is NotNull on the one
// conflict column, judged by the column each spelling names. Oracle needs no
// SQL for it: its unique index stores no all-null key and the MERGE comparison
// never matches a null. A composite key is excluded because Oracle enforces
// uniqueness on a partly-null one, where a PostgreSQL partial index would not.
func (qb *QueryBuilder) isConflictNullExclusion(predicate dbtypes.Filter, conflicts []upsertColumn) bool {
	if len(conflicts) != 1 {
		return false
	}
	// judgeConflictPredicate has already refused a nil *Filter.
	if pointer, ok := predicate.(*Filter); ok {
		predicate = *pointer
	}
	concrete, ok := predicate.(Filter)
	if !ok {
		return false
	}
	notNull, ok := concrete.sqlizer.(squirrel.NotEq)
	if !ok || len(notNull) != 1 {
		return false
	}
	for column, value := range notNull {
		if value == nil && qb.upsertColumnName(column) == qb.upsertColumnName(conflicts[0].normalized) {
			return true
		}
	}
	return false
}

// isNilValue reports a typed nil of any nil-capable kind, whose own methods
// may dereference or call it.
func isNilValue(v any) bool {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return r.IsNil()
	default:
		return false
	}
}

// dollarPlaceholder spots a PostgreSQL positional parameter written into a
// predicate, a literal included; a `$` inside an identifier (col$1) is not one.
// The scan is lexical, so a quoted identifier such as "price $1" is refused too.
var dollarPlaceholder = regexp.MustCompile(`(^|[^A-Za-z0-9_$])\$\d`)

// hasUnescapedPlaceholder reports whether sql carries a `?` that squirrel's
// placeholder pass would number: any `?` not doubled as `??`.
func hasUnescapedPlaceholder(sql string) bool {
	return strings.Contains(strings.ReplaceAll(sql, "??", ""), "?")
}

// upsertColumnName returns the column a key actually names for the active
// vendor, which is what decides whether two keys are one column. Every upsert
// precondition keys on it, so all four judge one column the same way.
//
// It deliberately does not compare RENDERINGS, because two different renderings
// can name one Oracle column: `id` renders unquoted and Oracle folds it to ID,
// while `"ID"` renders quoted and IS ID. Comparing the renderings keeps them
// apart; Oracle does not, and the MERGE then declares one column twice in its
// USING clause (ORA-00957 at parse) or updates an ON-clause column it named in
// the other spelling (ORA-38104 at execution). So the quoted form is unwrapped
// to the text it names and the unquoted form is folded the way Oracle folds it.
// `id` and `"id"` stay two columns, `level` and `LEVEL` stay two (both render
// quoted, cases preserved), and `id` and `"ID"` become one.
//
// The quote test reads the first and last byte, which answers correctly only for
// a rendering that either carries no quote at all or begins AND ends with one.
// normalizeUpsertColumns rules every other shape out ahead of it, and hands
// this the TRIMMED spelling, so padding never reaches the fold.
func (qb *QueryBuilder) upsertColumnName(column string) string {
	if qb.vendor != dbtypes.Oracle {
		// Canonicalized through the RENDERER, the same way the Oracle branch below
		// is. PostgreSQL quotes every identifier, so EscapeIdentifier renders the
		// bare `ID` and the caller-quoted `"ID"` alike as "ID" — one column. Raw
		// spelling was an adequate identity only while a quoted key was refused
		// here; once the wrapper became acceptable, comparing raw spellings made
		// these doors disagree with the SQL: a quoted conflict key missed its
		// unquoted insert key, and two keys naming one column passed distinctness
		// and rendered ("ID","ID"). Case is still preserved, so id and ID remain
		// two columns — which is what PostgreSQL itself does with quoted names.
		return qb.EscapeIdentifier(column)
	}

	rendered := sqllex.QuoteOracleIdentifier(column)
	if sqllex.IsQuotedString(rendered) {
		// The unescape is kept though no key reaching here can carry a doubled
		// quote any more: reading an escaped rendering as the name it denotes is
		// this function's own rule, not a consequence of the door's, and a
		// renderer that starts escaping something else must not silently rename
		// the column.
		return strings.ReplaceAll(rendered[1:len(rendered)-1], `""`, `"`)
	}
	return strings.ToUpper(rendered)
}

// requireDistinctColumnIdentities rejects a column list that names one column
// twice, keyed by the column each key actually names for the vendor: Oracle
// folds the unquoted identifiers it emits and reads a quoted one verbatim, so
// id, ID and "ID" are one column there, while PostgreSQL quotes every identifier
// and sees three — a legitimate composite conflict target.
//
// The caller passes conflictColumns in its own order and the two column maps
// through sortedKeys. A map cannot hold an exact repeat, but two of its keys can
// still name one Oracle column, which builds a MERGE declaring one alias twice
// in its USING clause and naming it twice in the INSERT list. On PostgreSQL a
// two keys collide there when they RENDER alike: one differing only by padding,
// or a bare key against its caller-quoted twin (`ID` and `"ID"`), both of which
// used to render one column twice — `INSERT INTO users ("id","id")` — and fail at
// execution (#1196).
func (qb *QueryBuilder) requireDistinctColumnIdentities(kind string, columns []upsertColumn) error {
	seen := make(map[string]string, len(columns))
	for _, col := range columns {
		identity := qb.upsertColumnName(col.normalized)
		if first, ok := seen[identity]; ok {
			return fmt.Errorf("%s columns must be distinct: %q and %q name the same column for upsert", kind, first, col.key)
		}
		seen[identity] = col.key
	}
	return nil
}

// isAcceptableUpsertColumnKey reports whether a key names one column an upsert
// can carry on either vendor.
func isAcceptableUpsertColumnKey(key string) bool {
	// The two key-only scans come first: they answer with one pass and no
	// allocation, while sqllex.QuoteOracleIdentifier parses the key into segments
	// and may allocate a quoted rendering. A key either of them refuses never
	// pays for that parse.
	return !keyCarriesInteriorQuote(key) &&
		!keyIsFunctionShaped(key) &&
		isSingleColumnName(sqllex.QuoteOracleIdentifier(key))
}

// keyCarriesInteriorQuote reports whether a caller's key carries a quote
// anywhere other than as the wrapper of a quoted identifier.
//
// It reads the KEY because the rendering no longer betrays it. The renderers now
// double an interior quote, so `role" = 'admin', "name` renders as one (absurd)
// column rather than as a second assignment, and the rendering-side test that
// used to catch it passes. Refusing the key keeps ADR-071's rule that the builder
// names only what the caller can have meant.
//
// A DOUBLED quote is refused too, on both vendors — Oracle used to exempt it as
// the legal spelling of a quote inside a name while PostgreSQL refused it. An
// identifier argument carries no quoting of its own; the door quotes. A column
// whose name genuinely contains a quote has NO spelling at this door — the
// signature takes strings, so qb.Expr() cannot reach a key here the way it
// reaches a Select or a predicate. Such a schema needs a hand-written statement
// (database.Raw, with its // SECURITY: annotation). Refusing the spelling here
// is what leaves ONE acceptance rule at this door (#1187).
func keyCarriesInteriorQuote(key string) bool {
	if sqllex.IsQuotedString(key) {
		return strings.Contains(key[1:len(key)-1], `"`)
	}
	return strings.Contains(key, `"`)
}

// keyIsFunctionShaped reports whether an unquoted key carries a parenthesis.
//
// It reads the KEY for the same reason keyCarriesInteriorQuote does: the rendering
// stopped betraying it. `count(*)` used to reach isSingleColumnName verbatim,
// because the Oracle renderer returned anything function-shaped unquoted, and was
// refused there as not a valid segment. That pass-through is gone (#1149), so the
// key now renders as the quoted column `"count(*)"` and reads as a single name.
// Refusing it here keeps the intended acceptance rule rather than widening it as
// a side effect of deleting the branch. A key the caller QUOTED is left alone, as
// before: `"count(*)"` names a column that may genuinely exist.
//
// It is not byte-for-byte the old rule: a paren-bearing string that was NOT a
// well-formed call — `COUNT(` — used to fall through to normal quoting and be
// accepted as the literal column `"COUNT("`, and is refused now. That is a
// narrowing, deliberate and recorded rather than discovered later: an unquoted
// key carrying a parenthesis is not a bare identifier, and a caller who means
// such a column can still say so by quoting it.
func keyIsFunctionShaped(key string) bool {
	return !sqllex.IsQuotedIdentifier(key) && strings.ContainsAny(key, "()")
}

// isSingleColumnName reports whether a rendered identifier is one column name
// and nothing else: not empty, not qualified, a valid segment, and — when
// quoted — carrying no quote that ends the identifier early.
//
// That last test used to be the one with teeth, back when the renderer (now
// sqllex.QuoteOracleIdentifier) wrapped a key without doubling the quotes
// inside it and `role" = 'admin', "name`
// rendered as `"role" = 'admin', "name"` — not a column, but a second assignment
// in a position no bind parameter guards. The renderer escapes now, so no
// rendering it produces should reach this with an early-ending quote, and the
// rule that refuses such a key has moved to keyCarriesInteriorQuote, which reads
// the key itself. The quote test is kept rather than deleted: it is one comparison
// standing between a future renderer change and an injected assignment, and this
// is not the seam to economize on. Its other clauses — empty, qualified, not a
// valid segment — remain load-bearing on their own.
func isSingleColumnName(rendered string) bool {
	if rendered == "" || strings.Contains(rendered, ".") || !sqllex.ValidateSegment(rendered) {
		return false
	}
	if rendered[0] != '"' {
		// sqllex.ValidateSegment took the unquoted branch, whose charset excludes the
		// quote character outright.
		return true
	}
	// sqllex.ValidateSegment's quoted branch has already established both wrapping
	// quotes and a non-empty interior, so these bounds are exact and need no
	// guard of their own. A quote surviving between them ends the identifier
	// early and turns the remainder into SQL.
	return !sqllex.HasUnescapedQuote(rendered[1 : len(rendered)-1])
}

// escapeIdentifiers returns a new slice containing the escaped form of each identifier using qb.EscapeIdentifier.
func (qb *QueryBuilder) escapeIdentifiers(columns []string) []string {
	escaped := make([]string, len(columns))
	for i, col := range columns {
		escaped[i] = qb.EscapeIdentifier(col)
	}
	return escaped
}

// ========== Operand Resolution (shared by Filter and JoinFilter) ==========

// operandWalk carries the two pieces of state the pointer walk accumulates: the
// pointers it has already followed, and whether it has spent its one Valuer
// question. Holding them together keeps the loop body reading as the three
// steps of the contract — settle nil, ask once, dereference — with the
// bookkeeping each step needs behind a call rather than inline.
type operandWalk struct {
	followed    map[uintptr]struct{}
	valuerAsked bool
	// settledNil is the type of the nil pointer the walk settled on, if any.
	settledNil reflect.Type
}

// follow records a non-nil pointer level and reports a chain that returns to a
// pointer already visited, which no amount of dereferencing will resolve.
//
// The map is allocated lazily: most operands are not pointers at all, and one
// that is usually points at a value rather than at another pointer.
func (w *operandWalk) follow(r reflect.Value) error {
	address := r.Pointer()
	if _, seen := w.followed[address]; seen {
		return errCyclicOperand
	}
	if w.followed == nil {
		w.followed = make(map[uintptr]struct{}, 2)
	}
	w.followed[address] = struct{}{}
	return nil
}

// settlePointer performs the walk's first contract step for one level: a nil
// pointer settles the whole walk as an untyped nil, a non-nil one is recorded
// through follow, and a non-pointer level settles nothing.
func (w *operandWalk) settlePointer(r reflect.Value) (isNil bool, err error) {
	if r.Kind() != reflect.Pointer {
		return false, nil
	}
	if r.IsNil() {
		return true, nil
	}
	return false, w.follow(r)
}

// askValuer spends the walk's single Valuer question, replacing *value with the
// answer and reporting whether it asked. Asking at most once is what stops a
// Valuer that answers with another Valuer from spinning the loop.
func (w *operandWalk) askValuer(value *any) (asked bool, err error) {
	v, isValuer := (*value).(driver.Valuer)
	if !isValuer || w.valuerAsked {
		return false, nil
	}
	got, valuerErr := v.Value()
	if valuerErr != nil {
		return false, valuerErr
	}
	w.valuerAsked = true
	*value = got
	return true, nil
}

// doorFamily names the family judging an operand: a FilterFactory door takes
// values only, a JoinFilterFactory door also splices a RawExpression (#1259),
// and a SET / VALUES cell splices one found on its surface.
type doorFamily uint8

const (
	filterFamily doorFamily = iota
	joinFilterFamily
	// valueFamily judges a SET / VALUES cell: only a RawExpression on the
	// surface is spliced, nothing is resolved, so a pointer to an expression
	// and a driver.Valuer bind as written.
	valueFamily
)

// expressionOperand judges an operand that is a dbtypes.RawExpression by the
// door's family: a filterFamily door refuses it; a joinFilterFamily door and a
// SET / VALUES cell splice its SQL verbatim, with no placeholder and no
// argument. A predicate door hands it the RESOLVED operand, so a pointer to an
// expression is judged the same there; a cell hands it the surface value. Its
// alias is refused before Validate() — neither a predicate operand nor a cell
// projects anything — and the rest is validated HERE, at consumption, because
// RawExpression is a plain struct a caller can build without Expr() (#1153).
func expressionOperand(op string, resolved any, family doorFamily) (sql string, isExpr bool, err error) {
	expr, isExpr := resolved.(dbtypes.RawExpression)
	if !isExpr {
		return "", false, nil
	}
	if family == filterFamily {
		return "", true, fmt.Errorf("%w: %s", dbtypes.ErrExpressionInFilter, op)
	}
	if expr.Alias != "" {
		if family == valueFamily {
			return "", true, fmt.Errorf("%w: %s", dbtypes.ErrAliasInValue, expr.Alias)
		}
		return "", true, fmt.Errorf("%s: %w: %s", op, dbtypes.ErrAliasInPredicate, expr.Alias)
	}
	if validateErr := expr.Validate(); validateErr != nil {
		return "", true, validateErr
	}
	return expr.SQL, true, nil
}

// resolveOperand mirrors the prologue of squirrel's Eq.toSQL — resolve a
// driver.Valuer, then dereference a pointer (a nil one becoming an untyped nil)
// — and classifies the RESULT the way squirrel's own isListType does.
//
// Classification and rendering share ONE resolution, and every caller renders
// and binds the value this returns rather than the original. Resolving twice is
// a real defect: a stateful Valuer asked a second time by database/sql can
// answer differently, so a door that classified the first answer and bound the
// original could bind a NULL under `col = ?` — the very `col = NULL` #1167
// exists to remove — or expand an IN list that no longer matches the operand.
//
// Skipping the prologue is a defect too, not a nicety: `sql.NullString{}` and a
// typed nil `*int` are neither `== nil` nor slices in their surface form, so a
// test that looks only at the surface calls them scalars and renders `col = ?`.
// f.Eq resolves them and renders IS NULL, so the doors would disagree on exactly
// the operands most likely to be nil in practice: an optional column read from a
// nullable database field.
//
// A Valuer whose Value() fails returns that error for the caller to WRAP, so
// errors.Is finds the cause. The ordering sentinel is deliberately not attached
// to it: a Valuer failure says nothing about comparability, and reporting it as
// ErrOrderingOperandNotComparable is what discarded the cause before.
func resolveOperand(value any) (resolved any, nullOrList bool, err error) {
	return walkOperand(&operandWalk{}, value)
}

// walkOperand is resolveOperand's walk, started from walk. A walk that begins
// with its Valuer question already spent follows pointers only, which is how a
// JSONContains payload is resolved.
func walkOperand(walk *operandWalk, value any) (resolved any, nullOrList bool, err error) {
	// One level at a time, and the ORDER within a level is the whole contract:
	// test for nil, THEN ask whether this level is a driver.Valuer, and only then
	// dereference. Each step is load-bearing.
	//
	// Nil first, because the two overlap: a `*sql.NullString` satisfies
	// driver.Valuer through NullString's VALUE receiver, so asking a nil one for
	// its value dereferences nil inside ToSQL. squirrel asserts before it tests
	// and panics for exactly that reason (expr.go:168).
	//
	// Assert BEFORE dereferencing, because a Value() declared on a POINTER
	// receiver belongs to `*T` and not to `T` — unwrap first and the operand
	// stops being a Valuer, so it is never asked and binds as a bare struct.
	//
	// Loop, because squirrel unwraps a single level and so did this door: a
	// `**int` with a nil inner pointer left a typed nil `*int`, which is neither
	// `== nil` nor a list, so it was classified a SCALAR and handed back —
	// `col < ?` bound to a nil pointer at an ordering door, the silent-no-rows
	// shape this change removes, one level deeper.
	//
	// The loop tracks the pointers it has already followed, because a chain does
	// NOT have to terminate on its own. An earlier version of this comment
	// argued it did — Go types being finite, each dereference shortens the type
	// — which holds for `**int` and fails the moment an INTERFACE is in the
	// chain: `var v any; v = &v` has type `*any`, dereferences to an `any`
	// holding `*any`, and shortens nothing. That spun ToSQL forever on the
	// request goroutine. A pointer already followed is reported, not followed.
	//
	// Value() is asked at most ONCE across the whole walk, so a Valuer answering
	// with another Valuer cannot spin the door.
	r := reflect.ValueOf(value)
	for {
		isNil, settleErr := walk.settlePointer(r)
		if settleErr != nil {
			return nil, false, settleErr
		}
		if isNil {
			walk.settledNil = r.Type()
			return nil, true, nil
		}

		asked, valuerErr := walk.askValuer(&value)
		if valuerErr != nil {
			return nil, false, valuerErr
		}
		if asked {
			r = reflect.ValueOf(value)
			continue
		}

		if r.Kind() != reflect.Pointer {
			break
		}
		value = r.Elem().Interface()
		r = reflect.ValueOf(value)
	}

	resolved, nullOrList = classifyOperand(value, r)
	return resolved, nullOrList, nil
}

// classifyOperand classifies a fully resolved operand and the reflect.Value the
// walk ended on, the way squirrel's own isListType does: an untyped nil is null,
// a driver.Value — []byte included — is a scalar, and only a slice or array is a
// list.
func classifyOperand(value any, r reflect.Value) (resolved any, nullOrList bool) {
	if value == nil {
		return nil, true
	}
	if driver.IsValue(value) {
		return value, false
	}
	return value, isListKind(r.Kind())
}

// isListKind reports the two kinds squirrel expands into a list.
func isListKind(kind reflect.Kind) bool {
	return kind == reflect.Slice || kind == reflect.Array
}

// Comparison operators whose operand contract differs from the ordering ones':
// nil and slices are meaningful for equality and refused for ordering.
const (
	opEqual    = "="
	opNotEqual = "<>"
)

// The list operators: nil is the empty set, a scalar one element.
const (
	opIn    = "IN"
	opNotIn = "NOT IN"
)

// opJSONContains names the JSONContains payload position: a payload is
// marshaled, never compared, so only an expression is judged there.
const opJSONContains = "JSONContains"

// operandKind is the judge's answer for one operand: how the door renders it.
type operandKind uint8

const (
	// operandBound renders `col op ?` through squirrel's own construct for op,
	// binding the resolved value whole.
	operandBound operandKind = iota
	// operandPlaceholder renders `col op ?` through squirrel.Expr, binding the
	// resolved value as written. Only a jf door answers it, and never for a
	// squirrel.Sqlizer, which it refuses (ADR-178). It stays apart from
	// operandBound because squirrel's own construct asks a still-Valuer
	// resolved value (a Valuer answering a Valuer) a second time.
	operandPlaceholder
	// operandSpliced renders a RawExpression's SQL verbatim, binding nothing.
	operandSpliced
	// operandNullOrSet renders through squirrel's Eq / NotEq: IS [NOT] NULL,
	// IN / NOT IN, or, for an Eq / NotEq door's empty list, squirrel's own
	// empty-set constant.
	operandNullOrSet
	// operandEmptySet renders a list operator's constant for a set holding
	// nothing: "(1=0)" for IN, always false, "(1=1)" for NOT IN, always true.
	operandEmptySet
	// operandSplicedList renders a list holding a spliced expression: sql is the
	// parenthesized list, args bind its other elements, resolved.
	operandSplicedList
)

// operand is the judge's verdict on one operand at one door.
type operand struct {
	kind  operandKind
	value any
	sql   string
	args  []any
}

// judgeOperand is the one place an operand becomes an answer, at every value
// door. A SET / VALUES cell (valueFamily) is judged on its surface by
// judgeCell, IN / NOT IN by judgeList and a JSONContains payload by
// judgePayload. Every other operator is a compare:
// resolve it ONCE (resolveOperand), judge a RawExpression by the door's family
// (expressionOperand), then classify what resolution produced. An ordering
// operator has no rendering for a nil or a set, so it fails closed with
// ErrOrderingOperandNotComparable at `f` and `jf` alike (#1167, #1205); an
// equality operator renders nil as IS [NOT] NULL and a set as IN / NOT IN, its
// elements judged the way an In door judges them (judgeElements). A resolved
// scalar that is a squirrel.Sqlizer is refused at a jf door, which would
// splice it, and bound whole at an f door (ADR-178).
func judgeOperand(op string, value any, family doorFamily) (operand, error) {
	if family == valueFamily {
		return judgeCell(value)
	}
	if op == opIn || op == opNotIn {
		return judgeList(op, value, family)
	}
	if op == opJSONContains {
		return judgePayload(value)
	}
	resolved, nullOrList, err := resolveOperand(value)
	if err != nil {
		return operand{}, wrapOperandErr(op, err)
	}
	exprSQL, isExpr, err := expressionOperand(op, resolved, family)
	if err != nil {
		return operand{}, err
	}
	if isExpr {
		return operand{kind: operandSpliced, sql: exprSQL}, nil
	}
	if !nullOrList && family == joinFilterFamily {
		if err := refuseSqlizer(resolved); err != nil {
			return operand{}, wrapOperandErr(op, err)
		}
		return operand{kind: operandPlaceholder, value: resolved}, nil
	}
	if !nullOrList {
		return operand{kind: operandBound, value: resolved}, nil
	}
	if op != opEqual && op != opNotEqual {
		return operand{}, orderingOperandErr(op)
	}
	if resolved == nil {
		return operand{kind: operandNullOrSet}, nil
	}
	return judgeElements(op, reflect.ValueOf(resolved), resolved, family)
}

// judgePayload judges a JSONContains payload, an f door's operand. It is
// marshaled, never bound, so only its top-level pointer chain is followed —
// asking a Valuer would change what its type marshals to — and an expression
// found at the end is refused. Any other payload is answered as the caller
// wrote it.
func judgePayload(value any) (operand, error) {
	resolved, _, err := walkOperand(&operandWalk{valuerAsked: true}, value)
	if err != nil {
		return operand{}, wrapOperandErr(opJSONContains, err)
	}
	if _, _, err := expressionOperand(opJSONContains, resolved, filterFamily); err != nil {
		return operand{}, err
	}
	return operand{kind: operandBound, value: value}, nil
}

// renderPredicate renders a judged operand against quotedColumn, the one
// rendering every compare door shares; the answer alone decides the form. A
// bound value, a null and a set go through squirrel's own construct for op
// (comparison), so IS [NOT] NULL and IN / NOT IN keep squirrel's spelling;
// operandPlaceholder renders the same `col op ?` token (#1200) through
// squirrel.Expr, operandEmptySet an IN / NOT IN door's constant, and
// operandSplicedList its list through boundSQL.
func renderPredicate(quotedColumn, op string, judged operand) squirrel.Sqlizer {
	if judged.kind == operandSpliced {
		return squirrel.Expr(quotedColumn + " " + op + " " + judged.sql)
	}
	if judged.kind == operandPlaceholder {
		return squirrel.Expr(quotedColumn+" "+op+" ?", judged.value)
	}
	if judged.kind == operandEmptySet {
		return squirrel.Expr(judged.sql)
	}
	if judged.kind == operandSplicedList {
		return boundSQL{sql: quotedColumn + " " + listOperator(op) + " " + judged.sql, args: judged.args}
	}
	return comparison(quotedColumn, op, judged.value)
}

// listOperator spells op's list form: an equality door's list renders as
// IN / NOT IN, the way squirrel spells it.
func listOperator(op string) string {
	if op == opEqual {
		return opIn
	}
	if op == opNotEqual {
		return opNotIn
	}
	return op
}

// boundSQL is SQL whose arguments are bound as written. Unlike squirrel.Expr it
// never expands an argument that is itself a squirrel.Sqlizer, so an element
// beside a spliced expression binds exactly as it would in a plain list.
type boundSQL struct {
	sql  string
	args []any
}

// ToSql returns the SQL and its arguments unchanged.
//
//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (b boundSQL) ToSql() (sql string, args []any, err error) {
	return b.sql, b.args, nil
}

// comparison renders `<column> <op> <value>` through squirrel's construct for
// op, binding the value whole.
func comparison(quotedColumn, op string, value any) squirrel.Sqlizer {
	if op == opEqual {
		return squirrel.Eq{quotedColumn: value}
	}
	if op == opIn {
		return squirrel.Eq{quotedColumn: value}
	}
	if op == opNotEqual {
		return squirrel.NotEq{quotedColumn: value}
	}
	if op == opNotIn {
		return squirrel.NotEq{quotedColumn: value}
	}
	if op == "<" {
		return squirrel.Lt{quotedColumn: value}
	}
	if op == "<=" {
		return squirrel.LtOrEq{quotedColumn: value}
	}
	if op == ">" {
		return squirrel.Gt{quotedColumn: value}
	}
	return squirrel.GtOrEq{quotedColumn: value}
}

// wrapOperandErr and orderingOperandErr are the two spellings every door shares.
// A Valuer failure names the operator it was resolving for; a nil or set operand
// at an ordering door names the same sentinel, written ONCE so the doors that
// report it cannot drift apart in wording while still matching errors.Is.
func wrapOperandErr(op string, err error) error {
	return fmt.Errorf("resolving the %s operand: %w", op, err)
}

func orderingOperandErr(op string) error {
	return fmt.Errorf("%w: %s with a nil or slice operand",
		dbtypes.ErrOrderingOperandNotComparable, op)
}

// valuerType is the interface every list element is tested against ONCE, by
// TYPE, so a list whose elements cannot need resolution or judging is not
// walked at all.
var valuerType = reflect.TypeOf((*driver.Valuer)(nil)).Elem()

// rawExpressionType is the element type a list of expressions is walked for.
var rawExpressionType = reflect.TypeOf(dbtypes.RawExpression{})

// judgeList answers an IN / NOT IN operand with the list squirrel renders,
// resolving EVERY element that could need it the way the compare doors
// resolve a single one: a nil pointer — typed, or pointing at a driver.Valuer —
// becomes an untyped nil, and a Valuer holding a value is asked once, here, so
// its answer is what gets bound.
//
// Squirrel appends list elements to the argument list untouched, so without
// this a nil pointer to a Valuer survived the whole build and crashed at EXEC,
// where database/sql asks it for its value (#1209) — a build-time door
// reporting a run-time panic. Resolving also normalizes what a nil element
// renders as: it was already `IN (NULL)` at the driver, and it stays that,
// spelled by the door instead of by the driver.
//
// A scalar is wrapped in a one-element list rather than left alone, which is
// what keeps `IN (?)` from collapsing into squirrel's `= ?`. That includes a
// []byte, which is a driver.Value and therefore ONE operand, not N.
//
// A set holding nothing answers operandEmptySet, which the pass-through path
// could not tell from a []any length — and so does a nil pointer to a list, a
// list the caller did not fill, as an untyped nil is. A RawExpression the family
// splices answers its SQL in parentheses, in place of a list, and each element
// of a list is judged as its own operand (judgeElements).
func judgeList(op string, values any, family doorFamily) (operand, error) {
	if values == nil {
		return emptySet(op), nil
	}

	// Resolve BEFORE judging list-ness: a driver.Valuer is asked once, whatever
	// its Go shape, and its answer is what the door judges.
	walk := operandWalk{}
	element, isList, resolveErr := walkOperand(&walk, values)
	if resolveErr != nil {
		return operand{}, wrapOperandErr(op, resolveErr)
	}
	if nilList(walk.settledNil) {
		return emptySet(op), nil
	}
	exprSQL, isExpr, exprErr := expressionOperand(op, element, family)
	if exprErr != nil {
		return operand{}, exprErr
	}
	if isExpr {
		return operand{kind: operandSpliced, sql: "(" + exprSQL + ")"}, nil
	}
	// Route on what resolution PRODUCED, not the operand's surface form: a nil
	// is one NULL element; a list — a pointer to a slice resolves to one — is
	// expanded, a []byte being a driver.Value and so ONE operand, not N; a map
	// or chan passes through whole, squirrel binding it as one `= ?` operand,
	// or the empty set when it holds nothing, and its elements are never walked;
	// any other scalar is one element.
	if element == nil {
		return operand{kind: operandNullOrSet, value: []any{nil}}, nil
	}
	resolved := reflect.ValueOf(element)
	if isList {
		if resolved.Len() == 0 {
			return emptySet(op), nil
		}
		return judgeElements(op, resolved, element, family)
	}
	kind := resolved.Kind()
	if kind == reflect.Map || kind == reflect.Chan {
		if resolved.Len() == 0 {
			return emptySet(op), nil
		}
		return operand{kind: operandNullOrSet, value: element}, nil
	}
	return operand{kind: operandNullOrSet, value: []any{element}}, nil
}

// nilList reports whether the nil pointer a walk settled on, of type t, stood
// for a list the caller did not fill: a slice or array under every pointer
// level that classifyOperand would call a list had it been there — neither a
// driver.Value ([]byte) nor, at any level, a driver.Valuer. Any other nil is a
// scalar NULL. A pointer type can name itself (`type P *P`), so a level seen
// twice ends the walk as not a list.
func nilList(t reflect.Type) bool {
	if t == nil {
		return false
	}
	seen := make(map[reflect.Type]struct{}, 2)
	for t.Kind() == reflect.Pointer {
		if t.Implements(valuerType) {
			return false
		}
		if _, cyclic := seen[t]; cyclic {
			return false
		}
		seen[t] = struct{}{}
		t = t.Elem()
	}
	if t.Implements(valuerType) {
		return false
	}
	if driver.IsValue(reflect.Zero(t).Interface()) {
		return false
	}
	return isListKind(t.Kind())
}

// judgeElements judges every element of a list the way a compare door judges
// one operand: resolved once, then an expression judged by the door's family.
// Without an expression it answers the resolved list for squirrel to render;
// with one, the parenthesized list with each expression's SQL in place and every
// other element bound as a `?`. An empty list is the caller's to answer.
func judgeElements(op string, v reflect.Value, values any, family doorFamily) (operand, error) {
	// The ELEMENT TYPE decides whether the list has to be walked. Resolution can
	// only change an element that is a pointer, an interface (which may hold
	// one), or a driver.Valuer, and only a RawExpression element is judged as
	// one; for any other element type the walk is the identity, so walking a
	// []int of a thousand ids would allocate a second thousand-entry list and box
	// every element to return exactly what came in. squirrel then makes its own
	// O(N) pass regardless, so the skipped pass is pure duplication, not a
	// shortcut.
	if identityElements(v.Type().Elem()) {
		return operand{kind: operandNullOrSet, value: values}, nil
	}

	resolved := make([]any, v.Len())
	spliced := false
	for i := range resolved {
		element, _, resolveErr := resolveOperand(v.Index(i).Interface())
		if resolveErr != nil {
			return operand{}, elementErr(i, op, resolveErr)
		}
		_, isExpr, exprErr := expressionOperand(op, element, family)
		if exprErr != nil {
			return operand{}, elementErr(i, op, exprErr)
		}
		if isExpr {
			spliced = true
		}
		resolved[i] = element
	}
	if spliced {
		return splicedList(resolved), nil
	}
	return operand{kind: operandNullOrSet, value: resolved}, nil
}

// identityElements reports an element type the walk cannot change: not a
// pointer, an interface (which may hold one), a driver.Valuer or a
// RawExpression.
func identityElements(elem reflect.Type) bool {
	if elem.Kind() == reflect.Pointer {
		return false
	}
	if elem.Kind() == reflect.Interface {
		return false
	}
	if elem.Implements(valuerType) {
		return false
	}
	return elem != rawExpressionType
}

// splicedList answers a judged list holding a spliced expression: each
// expression's SQL in place, every other element a bound `?`.
func splicedList(resolved []any) operand {
	parts := make([]string, len(resolved))
	var args []any
	for i, element := range resolved {
		if expr, isExpr := element.(dbtypes.RawExpression); isExpr {
			parts[i] = expr.SQL
			continue
		}
		parts[i] = "?"
		args = append(args, element)
	}
	return operand{kind: operandSplicedList, sql: "(" + strings.Join(parts, ",") + ")", args: args}
}

func elementErr(i int, op string, err error) error {
	return fmt.Errorf("resolving element %d of the %s operand: %w", i, op, err)
}

// emptySet answers a set holding nothing with op's constant.
func emptySet(op string) operand {
	if op == opNotIn {
		return operand{kind: operandEmptySet, sql: "(1=1)"}
	}
	return operand{kind: operandEmptySet, sql: "(1=0)"}
}

// judgeCell judges one SET / VALUES cell on its surface: a dbtypes.RawExpression
// is judged by expressionOperand, and any other value is answered as written. A
// cell never resolves, so a pointer to an expression and a driver.Valuer bind
// untouched. A squirrel.Sqlizer is refused by valueCell / valueCells, where
// squirrel would splice it, not here: Oracle's MERGE (mergeCell) binds one.
func judgeCell(value any) (operand, error) {
	exprSQL, isExpr, err := expressionOperand("", value, valueFamily)
	if err != nil {
		return operand{}, err
	}
	if isExpr {
		return operand{kind: operandSpliced, sql: exprSQL}, nil
	}
	return operand{kind: operandBound, value: value}, nil
}

// renderSubquery is the one place a filter or projection subquery becomes
// embedded SQL (ADR-148). It validates sub and renders it with question-mark
// placeholders, so the OUTER statement's single final placeholder pass numbers
// the subquery's and its own parameters consistently. Passing the SelectBuilder
// through directly would let squirrel apply the vendor format ($1/:1) early and
// collide with the outer renumbering (duplicate $1 on PostgreSQL, duplicate :1
// on Oracle). Another implementation (a mock) falls back to its own ToSQL, and
// its output is scanned textually for an already-applied vendor placeholder:
// a literal $N or :N inside a string or comment of that external SQL is
// refused too, which is a known limitation — render such a subquery with this
// package's builder, whose placeholders are never vendor-formatted here.
func renderSubquery(sub dbtypes.SelectQueryBuilder) (sql string, args []any, err error) {
	if invalid := dbtypes.ValidateSubquery(sub); invalid != nil {
		return "", nil, invalid
	}
	if sqb, ok := sub.(*SelectQueryBuilder); ok {
		return questionPlaceholderSelect(sqb).ToSql()
	}
	sql, args, err = sub.ToSQL()
	if err != nil {
		return "", nil, err
	}
	// Another implementation must hand back question-mark placeholders: the
	// outer pass rewrites only `?`, so a `$1`/`:1` it rendered would survive
	// verbatim, collide with the outer statement's numbering, or be invalid on
	// the other vendor.
	if vendorPlaceholder.MatchString(sql) {
		return "", nil, errSubqueryPlaceholderFormat
	}
	return sql, args, nil
}

// questionPlaceholderSelect returns sqb's squirrel builder with ? placeholders,
// for embedding in a statement that numbers them in its own final pass (ADR-148).
func questionPlaceholderSelect(sqb *SelectQueryBuilder) squirrel.SelectBuilder {
	return sqb.buildSelectBuilder().PlaceholderFormat(squirrel.Question)
}

// vendorPlaceholder spots a positional placeholder already rendered in a
// vendor format ($1 / :1) inside an external subquery's SQL.
var vendorPlaceholder = regexp.MustCompile(`[$:]\d+`)

// errSubqueryPlaceholderFormat is the deferred ToSQL error for an external
// SelectQueryBuilder that rendered vendor placeholders.
var errSubqueryPlaceholderFormat = errors.New("subquery must render question-mark placeholders, not $N or :N")
