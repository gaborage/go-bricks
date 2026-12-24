package builder

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

func TestBuildPostgreSQLUpsertProducesDeterministicSql(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	insertColumns := map[string]any{
		"name":       "alice",
		"id":         42,
		"tenant_id":  "acme",
		"updated_at": "2023-05-01",
	}
	updateColumns := map[string]any{
		"updated_at": "2023-06-01",
		"name":       "bob",
	}
	conflictColumns := []string{"tenant_id", "id"}

	sql, args, err := qb.BuildUpsert("users", conflictColumns, insertColumns, updateColumns)
	require.NoError(t, err)

	// The on-conflict UPDATE must bind the caller's update values ("bob"/"2023-06-01") as
	// parameters — NOT reuse EXCLUDED (the insert values), which silently ignored them and
	// diverged from Oracle's MERGE. Update placeholders follow the insert placeholders.
	expectedSQL := "INSERT INTO users (\"id\",\"name\",\"tenant_id\",\"updated_at\") VALUES ($1,$2,$3,$4) ON CONFLICT (\"id\", \"tenant_id\") DO UPDATE SET \"name\" = $5, \"updated_at\" = $6"
	if sql != expectedSQL {
		t.Fatalf("unexpected SQL generated: %s", sql)
	}

	// Insert values first (sorted id,name,tenant_id,updated_at), then update values (sorted name,updated_at).
	require.Len(t, args, 6)
	if args[0] != 42 || args[1] != "alice" || args[2] != "acme" || args[3] != "2023-05-01" || args[4] != "bob" || args[5] != "2023-06-01" {
		t.Fatalf("unexpected argument ordering: %v", args)
	}
}

func TestBuildPostgreSQLUpsertBindsUpdateOnlyColumnAbsentFromInsert(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	// "version" is updated but NOT inserted. Under the old EXCLUDED behavior this produced
	// EXCLUDED."version", referencing a column absent from the insert (a runtime SQL error).
	// Binding the value makes it valid.
	insertColumns := map[string]any{"id": 1, "name": "a"}
	updateColumns := map[string]any{"version": 7}

	sql, args, err := qb.BuildUpsert("t", []string{"id"}, insertColumns, updateColumns)
	require.NoError(t, err)
	require.NotContains(t, sql, "EXCLUDED")
	require.Contains(t, sql, "\"version\" = $3")
	require.Equal(t, []any{1, "a", 7}, args)
}

func TestBuildPostgreSQLUpsertDoNothingWhenNoUpdateColumns(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	sql, args, err := qb.BuildUpsert("t", []string{"id"}, map[string]any{"id": 1}, map[string]any{})
	require.NoError(t, err)
	require.Contains(t, sql, "DO NOTHING")
	require.Equal(t, []any{1}, args, "no update values appended for DO NOTHING")
}

// TestBuildPostgreSQLUpsertRejectsConflictColumnAbsentFromInsertSet verifies
// PostgreSQL refuses the conflict target Oracle's MERGE cannot express at all.
// PostgreSQL would emit valid SQL that leaves the conflict column to a table
// default and so matches only when that default collides; rejecting it keeps one
// BuildUpsert call meaning one thing on both vendors.
func TestBuildPostgreSQLUpsertRejectsConflictColumnAbsentFromInsertSet(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	_, _, err := qb.BuildUpsert("users", []string{"id", "tenant_id"}, map[string]any{"id": 1}, nil)

	require.Error(t, err, "conflict column missing from insert columns must be rejected")
	require.Contains(t, err.Error(), "tenant_id",
		"error must name the offending conflict column, not merely the first one")
}

// TestBuildPostgreSQLUpsertRejectsConflictColumnInUpdateSet verifies PostgreSQL
// refuses the same overlap Oracle's MERGE refuses. PostgreSQL would happily emit
// ON CONFLICT ("id") DO UPDATE SET "id" = $N; rejecting it here keeps one
// BuildUpsert call meaning one thing on both vendors.
func TestBuildPostgreSQLUpsertRejectsConflictColumnInUpdateSet(t *testing.T) {
	tests := []struct {
		name            string
		conflictColumns []string
		insertColumns   map[string]any
		updateColumns   map[string]any
		wantErrColumn   string
		wantSQLContains string
		wantDoNothing   bool
	}{
		{
			name:            "conflict_column_only_in_conflict_target",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "alice"},
			updateColumns:   map[string]any{"name": "bob"},
		},
		{
			name:            "column_only_in_update_set",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "alice"},
			updateColumns:   map[string]any{"name": "bob", "version": 7},
		},
		{
			name:            "conflict_column_in_both_rejected",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "alice"},
			updateColumns:   map[string]any{"id": 2, "name": "bob"},
			wantErrColumn:   "id",
		},
		{
			name:            "one_of_several_conflict_columns_overlaps",
			conflictColumns: []string{"id", "tenant_id"},
			insertColumns:   map[string]any{"id": 1, "tenant_id": "acme", "name": "alice"},
			updateColumns:   map[string]any{"tenant_id": "globex"},
			wantErrColumn:   "tenant_id",
		},
		{
			name:            "empty_update_set_builds_without_error",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "alice"},
			updateColumns:   map[string]any{},
			wantDoNothing:   true,
		},
		{
			// The mirror of the Oracle case_variant_of_conflict_column_rejected
			// case, and it must come out the OTHER way: PostgreSQL quotes every
			// identifier, so "id" and "ID" are two different columns and updating
			// "ID" on a conflict against "id" is legal, meaningful SQL. Folding
			// case here would reject a call PostgreSQL executes correctly.
			name:            "case_variant_of_conflict_column_is_a_distinct_column",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "alice"},
			updateColumns:   map[string]any{"ID": 2},
			wantSQLContains: `DO UPDATE SET "ID" =`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.PostgreSQL)

			sql, _, err := qb.BuildUpsert("users", tt.conflictColumns, tt.insertColumns, tt.updateColumns)

			if tt.wantErrColumn != "" {
				require.ErrorIs(t, err, dbtypes.ErrUpsertConflictColumnInUpdateSet)
				require.Contains(t, err.Error(), tt.wantErrColumn,
					"error must name the overlapping column, not merely the first conflict column")
				return
			}

			require.NoError(t, err)
			require.Contains(t, sql, "ON CONFLICT")
			if tt.wantSQLContains != "" {
				require.Contains(t, sql, tt.wantSQLContains)
			}
			if tt.wantDoNothing {
				require.Contains(t, sql, "DO NOTHING",
					"an empty update set must still build, emitting DO NOTHING")
			}
		})
	}
}

// TestBuildPostgreSQLUpsertSplicesARawExpression pins #2120: an expression in
// either map is spliced through valueCell, and only the bound values number
// placeholders, contiguously across the insert and the update.
func TestBuildPostgreSQLUpsertSplicesARawExpression(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	// SECURITY: Manual SQL review completed - literal CURRENT_TIMESTAMP keyword, no user input
	now := dbtypes.MustExpr("CURRENT_TIMESTAMP")

	sql, args, err := qb.BuildUpsert("t", []string{"id"},
		map[string]any{"id": 1, "created": now, "name": "a"},
		map[string]any{"name": "b", "updated": now})

	require.NoError(t, err)
	assert.Equal(t, `INSERT INTO t ("created","id","name") VALUES (CURRENT_TIMESTAMP,$1,$2) ON CONFLICT ("id") DO UPDATE SET "name" = $3, "updated" = CURRENT_TIMESTAMP`, sql)
	assert.Equal(t, []any{1, "a", "b"}, args)
}

func TestBuildPostgreSQLUpsertRefusesAnAliasedRawExpression(t *testing.T) {
	// SECURITY: Manual SQL review completed - literal CURRENT_TIMESTAMP keyword with an alias, never rendered
	aliased := dbtypes.MustExpr("CURRENT_TIMESTAMP", "ts")
	cases := map[string]struct{ insert, update map[string]any }{
		"in_insert_columns": {insert: map[string]any{"id": 1, "created": aliased}, update: map[string]any{"name": "b"}},
		"in_update_columns": {insert: map[string]any{"id": 1}, update: map[string]any{"updated": aliased}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", []string{"id"}, tc.insert, tc.update)

			require.ErrorIs(t, err, dbtypes.ErrAliasInValue)
		})
	}
}

// TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAnUpdateOnlyQuotedKey pins that
// squirrel's placeholder pass leaves a `?` in a quoted update column as written.
func TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAnUpdateOnlyQuotedKey(t *testing.T) {
	cases := map[string]string{
		"single_question_mark":  `"a?b"`,
		"doubled_question_mark": `"a??b"`,
	}

	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			sql, args, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", []string{"id"},
				map[string]any{"id": 1}, map[string]any{key: 2})

			require.NoError(t, err)
			assert.Equal(t, `INSERT INTO t ("id") VALUES ($1) ON CONFLICT ("id") DO UPDATE SET `+key+` = $2`, sql)
			assert.Equal(t, []any{1, 2}, args)
		})
	}
}

// TestBuildPostgreSQLUpsertBindsAPointerToARawExpression pins that a pointer to
// an expression stays a bound value in either map, as Set and Values bind one.
func TestBuildPostgreSQLUpsertBindsAPointerToARawExpression(t *testing.T) {
	// SECURITY: Manual SQL review completed - literal CURRENT_TIMESTAMP keyword, bound not rendered
	now := dbtypes.MustExpr("CURRENT_TIMESTAMP")

	sql, args, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", []string{"id"},
		map[string]any{"id": 1, "created": &now}, map[string]any{"updated": &now})

	require.NoError(t, err)
	assert.Equal(t, `INSERT INTO t ("created","id") VALUES ($1,$2) ON CONFLICT ("id") DO UPDATE SET "updated" = $3`, sql)
	assert.Equal(t, []any{&now, 1, &now}, args)
}

func TestBuildPostgreSQLUpsertRefusesABlankRawExpression(t *testing.T) {
	// SECURITY: Manual SQL review completed - blank expression literal, never rendered
	blank := dbtypes.RawExpression{SQL: "  "}
	cases := map[string]struct{ insert, update map[string]any }{
		"in_insert_columns": {insert: map[string]any{"id": 1, "created": blank}, update: map[string]any{"name": "b"}},
		"in_update_columns": {insert: map[string]any{"id": 1}, update: map[string]any{"updated": blank}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", []string{"id"}, tc.insert, tc.update)

			require.ErrorIs(t, err, dbtypes.ErrEmptyExpressionSQL)
		})
	}
}

// TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAQuotedConflictKey pins that the
// ON CONFLICT target keeps a `?` in a quoted key as written, and that the SET
// placeholder continues the statement's own numbering after it.
func TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAQuotedConflictKey(t *testing.T) {
	cases := map[string]struct {
		update   map[string]any
		wantSQL  string
		wantArgs []any
	}{
		"do_update": {
			update:   map[string]any{"n": "y"},
			wantSQL:  `INSERT INTO t ("a?b","n") VALUES ($1,$2) ON CONFLICT ("a?b") DO UPDATE SET "n" = $3`,
			wantArgs: []any{1, "x", "y"},
		},
		"do_nothing": {
			update:   nil,
			wantSQL:  `INSERT INTO t ("a?b","n") VALUES ($1,$2) ON CONFLICT ("a?b") DO NOTHING`,
			wantArgs: []any{1, "x"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sql, args, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", []string{`"a?b"`},
				map[string]any{`"a?b"`: 1, "n": "x"}, tc.update)

			require.NoError(t, err)
			assert.Equal(t, tc.wantSQL, sql)
			assert.Equal(t, tc.wantArgs, args)
		})
	}
}

// TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAQuotedInsertKey pins that the
// INSERT column list keeps a `?` in a quoted key as written, so the statement's
// placeholders number its values alone.
func TestBuildPostgreSQLUpsertKeepsAQuestionMarkInAQuotedInsertKey(t *testing.T) {
	cases := map[string]struct {
		conflict []string
		insert   map[string]any
		wantSQL  string
	}{
		"single_question_mark": {
			conflict: []string{"id"},
			insert:   map[string]any{`"a?b"`: 1, "id": 2},
			wantSQL:  `INSERT INTO t ("a?b","id") VALUES ($1,$2) ON CONFLICT ("id") DO UPDATE SET "name" = $3`,
		},
		"doubled_question_mark": {
			conflict: []string{"id"},
			insert:   map[string]any{`"a??b"`: 1, "id": 2},
			wantSQL:  `INSERT INTO t ("a??b","id") VALUES ($1,$2) ON CONFLICT ("id") DO UPDATE SET "name" = $3`,
		},
		"question_mark_in_the_conflict_key": {
			conflict: []string{`"a?b"`},
			insert:   map[string]any{`"a?b"`: 1, "name": 2},
			wantSQL:  `INSERT INTO t ("a?b","name") VALUES ($1,$2) ON CONFLICT ("a?b") DO UPDATE SET "name" = $3`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sql, args, err := NewQueryBuilder(dbtypes.PostgreSQL).BuildUpsert("t", tc.conflict, tc.insert, map[string]any{"name": 3})

			require.NoError(t, err)
			assert.Equal(t, tc.wantSQL, sql)
			assert.Equal(t, []any{1, 2, 3}, args)
		})
	}
}

// TestBuildPostgreSQLUpsertResolvesTheEscapedPlaceholderLikeSet pins that an
// update expression renders squirrel's `??` escape the way Set does, beside an
// ordinary key and beside a quoted key that holds a `?` itself.
func TestBuildPostgreSQLUpsertResolvesTheEscapedPlaceholderLikeSet(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	// SECURITY: Manual SQL review completed - literal expression with an escaped question mark, no user input
	escaped := dbtypes.RawExpression{SQL: "NVL(x,'??')"}

	setSQL, _, err := qb.Update("t").Set("b", escaped).Where(qb.Filter().Eq("id", 1)).ToSQL()
	require.NoError(t, err)
	require.Equal(t, "UPDATE t SET b = NVL(x,'?') WHERE id = $1", setSQL)

	cases := map[string]string{
		"ordinary_key":           `"b"`,
		"question_mark_in_a_key": `"a?b"`,
	}
	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			sql, args, err := qb.BuildUpsert("t", []string{"id"}, map[string]any{"id": 1}, map[string]any{key: escaped})

			require.NoError(t, err)
			assert.Equal(t, `INSERT INTO t ("id") VALUES ($1) ON CONFLICT ("id") DO UPDATE SET `+key+` = NVL(x,'?')`, sql)
			assert.Equal(t, []any{1}, args)
		})
	}
}

func TestBuildPostgreSQLUpsertRendersAnArgumentFreeConflictPredicate(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	const insert = `INSERT INTO t ("k","note","v") VALUES ($1,$2,$3) ON CONFLICT ("k") WHERE `

	tests := []struct {
		name      string
		predicate dbtypes.Filter
		where     string
	}{
		{name: "not_null", predicate: f.NotNull("k"), where: `k IS NOT NULL`},
		{name: "null", predicate: f.Null("note"), where: `note IS NULL`},
		{name: "and", predicate: f.And(f.NotNull("k"), f.Null("note")), where: `(k IS NOT NULL AND note IS NULL)`},
		{name: "or", predicate: f.Or(f.NotNull("k"), f.Null("note")), where: `(k IS NOT NULL OR note IS NULL)`},
		{name: "not", predicate: f.Not(f.Null("k")), where: `NOT (k IS NULL)`},
		{name: "dollar_inside_identifier", predicate: f.NotNull("note$1"), where: `note$1 IS NOT NULL`},
		{name: "non_nil_pointer_filter", predicate: &otherFilter{sql: "k IS NOT NULL"}, where: `k IS NOT NULL`},
		// SECURITY: Manual SQL review completed - constant identifier, no value, no caller input
		{name: "raw_without_arguments", predicate: f.Raw(`"k" IS NOT NULL`), where: `"k" IS NOT NULL`},
		// SECURITY: Manual SQL review completed - constant jsonb key test, `??` is squirrel's escaped literal `?`, no caller input
		{name: "raw_with_escaped_question_mark", predicate: f.Raw(`doc ?? 'k'`), where: `doc ? 'k'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sql, args, err := qb.BuildUpsert("t", []string{"k"},
				map[string]any{"k": "a", "note": "n", "v": 1},
				map[string]any{"v": 2},
				dbtypes.WithConflictPredicate(tt.predicate))
			require.NoError(t, err)
			assert.Equal(t, insert+tt.where+` DO UPDATE SET "v" = $4`, sql)
			assert.Equal(t, []any{"a", "n", 1, 2}, args)

			sql, args, err = qb.BuildUpsert("t", []string{"k"},
				map[string]any{"k": "a", "note": "n", "v": 1}, nil,
				dbtypes.WithConflictPredicate(tt.predicate))
			require.NoError(t, err)
			assert.Equal(t, insert+tt.where+` DO NOTHING`, sql)
			assert.Equal(t, []any{"a", "n", 1}, args)
		})
	}
}

func TestBuildPostgreSQLUpsertWithoutOptionsIsUnchanged(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	insert := map[string]any{"k": "a", "v": 1}

	sql, args, err := qb.BuildUpsert("t", []string{"k"}, insert, map[string]any{"v": 2}, []dbtypes.UpsertOption{}...)
	require.NoError(t, err)
	assert.Equal(t, `INSERT INTO t ("k","v") VALUES ($1,$2) ON CONFLICT ("k") DO UPDATE SET "v" = $3`, sql)
	assert.Equal(t, []any{"a", 1, 2}, args)

	sql, args, err = qb.BuildUpsert("t", []string{"k"}, insert, nil)
	require.NoError(t, err)
	assert.Equal(t, `INSERT INTO t ("k","v") VALUES ($1,$2) ON CONFLICT ("k") DO NOTHING`, sql)
	assert.Equal(t, []any{"a", 1}, args)
}

func TestBuildPostgreSQLUpsertRefusesAConflictPredicateThatBindsAValue(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()

	tests := []struct {
		name      string
		predicate dbtypes.Filter
	}{
		{name: "eq", predicate: f.Eq("status", "secret-active")},
		{name: "in", predicate: f.In("status", []string{"secret-active", "secret-pending"})},
		{name: "between", predicate: f.Between("v", 17, 42)},
		{name: "and_with_one_bound_value", predicate: f.And(f.NotNull("k"), f.Gt("v", 17))},
		{name: "sqlizer_bound_under_not", predicate: f.Not(f.Eq("v", judgeStructSqlizer))},
		// SECURITY: Manual SQL review completed - constant identifier, value parameterized
		{name: "raw_with_argument", predicate: f.Raw(`status = ?`, "secret-active")},
		// SECURITY: Manual SQL review completed - constant identifier; the argument without a placeholder is the shape under test
		{name: "raw_with_argument_and_no_placeholder", predicate: f.Raw(`k IS NOT NULL`, "secret-active")},
		// SECURITY: Manual SQL review completed - constant identifier; the unbound `?` is the shape under test
		{name: "raw_with_unbound_placeholder", predicate: f.Raw(`status = ?`)},
		// SECURITY: Manual SQL review completed - constant identifier; the `$N` naming a statement parameter is the shape under test
		{name: "raw_with_dollar_placeholder", predicate: f.Raw(`status = $3`)},
		// SECURITY: Manual SQL review completed - constant identifier; the leading `$N` is the shape under test
		{name: "raw_starting_with_dollar_placeholder", predicate: f.Raw(`$3 IS NOT NULL`)},
		// SECURITY: Manual SQL review completed - constant identifiers; the trailing unbound `?` is the shape under test
		{name: "raw_with_placeholder_after_escaped_one", predicate: f.Raw(`doc ?? 'k' AND status = ?`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sql, args, err := qb.BuildUpsert("t", []string{"k"},
				map[string]any{"k": "a", "v": 1}, map[string]any{"v": 2},
				dbtypes.WithConflictPredicate(tt.predicate))
			require.ErrorIs(t, err, dbtypes.ErrUpsertConflictPredicateBindsValue)
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), "17")
			assert.Empty(t, sql)
			assert.Nil(t, args)
		})
	}
}

func TestBuildPostgreSQLUpsertRendersTheConflictPredicateColumnAsWritten(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)
	f := qb.Filter()
	tests := []struct {
		name      string
		predicate dbtypes.Filter
		where     string
	}{
		{name: "bare_mixed_case_folds", predicate: f.NotNull("ID"), where: `ID IS NOT NULL`},
		{name: "quoted_mixed_case_keeps_case", predicate: f.NotNull(`"ID"`), where: `"ID" IS NOT NULL`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sql, _, err := qb.BuildUpsert("t", []string{"ID"}, map[string]any{"ID": 1}, nil,
				dbtypes.WithConflictPredicate(tt.predicate))
			require.NoError(t, err)
			assert.Equal(t, `INSERT INTO t ("ID") VALUES ($1) ON CONFLICT ("ID") WHERE `+tt.where+` DO NOTHING`, sql)
		})
	}
}
