package builder

import (
	dbsql "database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// A padded spelling of the `name` column, named rather than written inline: the
// padding is the shape under test, and gocritic's mapKey check cannot tell a
// deliberate padded map key from a typo.
const paddedNameKey = " name "

// paddedIDKey is the padded spelling of the `id` column.
const paddedIDKey = " id "

// TestBuildUpsertReportsPreconditionsIdenticallyPerVendor pins each of the three
// upsert preconditions to one sentinel and to a message naming the offending
// columns on every vendor, so a caller matches with errors.Is and never has to
// know which vendor it reached.
func TestBuildUpsertReportsPreconditionsIdenticallyPerVendor(t *testing.T) {
	insertColumns := map[string]any{"id": 1, "name": "a"}

	for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)

			_, _, emptyErr := qb.BuildUpsert("users", nil, insertColumns, nil)
			require.ErrorIs(t, emptyErr, dbtypes.ErrUpsertConflictColumnsRequired)

			_, _, missingErr := qb.BuildUpsert("users", []string{"tenant_id"}, insertColumns, nil)
			require.ErrorIs(t, missingErr, dbtypes.ErrUpsertConflictColumnNotInserted)
			require.ErrorContains(t, missingErr, `"tenant_id"`)

			// The padded conflict key names the update column on both vendors, and
			// the two spellings differ, so the message must carry each one.
			_, _, overlapErr := qb.BuildUpsert("users", []string{paddedIDKey}, insertColumns,
				map[string]any{"id": 2})
			require.ErrorIs(t, overlapErr, dbtypes.ErrUpsertConflictColumnInUpdateSet)
			require.ErrorContains(t, overlapErr, `update column "id"`)
			require.ErrorContains(t, overlapErr, `conflict column " id "`)
		})
	}
}

// TestBuildUpsertMatchesConflictColumnsToInsertSetByVendorIdentity pins the
// insert-set precondition to the vendor's own notion of column identity, the
// same rule the checks around it use. It is the mirror of the overlap check:
// there identity matching widened the REJECTED set, here it widens the ACCEPTED
// one, so these cases prove the widening stops exactly where the vendor's own
// folding stops.
func TestBuildUpsertMatchesConflictColumnsToInsertSetByVendorIdentity(t *testing.T) {
	t.Run("oracle_folds_unquoted_case_variants_to_one_column", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// The full SQL is asserted because the ON clause keeps the caller's
		// spelling while the USING alias keeps the insert key's — the two
		// fragments differ textually and must still name one column.
		sql, args, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"ID": 1, "name": "alice"}, nil)

		require.NoError(t, err, "a case variant of an inserted column is the same Oracle column")
		require.Equal(t,
			"MERGE INTO users target USING (SELECT :1 AS ID, :2 AS name FROM dual) source "+
				"ON (target.id = source.id) "+
				"WHEN NOT MATCHED THEN INSERT (ID, name) VALUES (source.ID, source.name)",
			sql)
		require.Equal(t, []any{1, "alice"}, args)
	})

	t.Run("oracle_folds_whitespace_padded_keys", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// The renderer trims before folding, so " id " and "id" are one column.
		// This one emits valid SQL, so it genuinely builds and writes.
		sql, _, err := qb.BuildUpsert("users", []string{" id "},
			map[string]any{"id": 1, "name": "alice"}, nil)

		require.NoError(t, err)
		require.Contains(t, sql, "ON (target.id = source.id)",
			"the padded spelling must render as the trimmed column")
	})

	t.Run("oracle_function_shaped_keys_are_rejected_outright", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// This pairing once satisfied the membership check and then rendered a
		// MERGE whose USING alias Oracle cannot parse. The build-time rejection
		// (#997) replaces that: the identity fold that made the two spellings
		// match is no longer reached, because neither key can name a column here.
		_, _, err := qb.BuildUpsert("users", []string{"count(*)"},
			map[string]any{"COUNT(*)": 1}, nil)

		require.EqualError(t, err, `conflict column "count(*)" is not a single column name for upsert`)
	})

	t.Run("oracle_accepts_the_reverse_spelling_direction", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// An implementation applying identity to only one side of the
		// comparison would pass one direction and fail the other.
		_, _, err := qb.BuildUpsert("users", []string{"ID"}, map[string]any{"id": 1}, nil)

		require.NoError(t, err)
	})

	t.Run("exact_spellings_still_match_for_every_rendering", func(t *testing.T) {
		// The other half of the claim: identity matching only ever ACCEPTS more,
		// never less, so every spelling that matched itself before still does.
		// Reserved words matter most, because they render quoted and so take
		// upsertColumnName's other branch.
		for _, col := range []string{"id", "level", "number", "MixedCase", "col$"} {
			for _, vendor := range []string{dbtypes.Oracle, dbtypes.PostgreSQL} {
				qb := NewQueryBuilder(vendor)

				_, _, err := qb.BuildUpsert("users", []string{col}, map[string]any{col: 1}, nil)

				require.NoErrorf(t, err, "%s: an exact spelling must still match itself (%q)", vendor, col)
			}
		}
	})

	t.Run("oracle_keeps_quoted_reserved_word_case_variants_distinct", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// Reserved words are quoted, and quoted identifiers stay case-sensitive,
		// so these are two columns and the rejection must survive.
		_, _, err := qb.BuildUpsert("users", []string{"level"}, map[string]any{"LEVEL": 1}, nil)

		require.ErrorIs(t, err, dbtypes.ErrUpsertConflictColumnNotInserted)
		require.ErrorContains(t, err, `column "level"`)
	})

	t.Run("postgresql_keeps_case_variants_distinct_but_not_padding", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// PostgreSQL quotes every identifier, so folding CASE here would accept
		// calls the database rejects. Padding is not case: it is not part of the
		// name on either vendor, so the padded key names the column it matches
		// (#1196).
		_, _, caseErr := qb.BuildUpsert("users", []string{"id"}, map[string]any{"ID": 1}, nil)
		_, _, spaceErr := qb.BuildUpsert("users", []string{" id "}, map[string]any{"id": 1}, nil)

		require.ErrorIs(t, caseErr, dbtypes.ErrUpsertConflictColumnNotInserted)
		require.ErrorContains(t, caseErr, `column "id"`)
		require.NoError(t, spaceErr)
	})
}

// TestBuildUpsertRejectsDuplicateConflictColumnsByVendorIdentity pins the
// uniqueness precondition to the vendor's own notion of column identity. A
// duplicate conflict target is meaningless in both dialects, but only
// PostgreSQL fails on it today — Oracle's ON clause merely repeats a tautology
// and executes fine, so the rejection is what makes one call mean one thing.
func TestBuildUpsertRejectsDuplicateConflictColumnsByVendorIdentity(t *testing.T) {
	t.Run("exact_duplicate_rejected_on_every_vendor", func(t *testing.T) {
		insertColumns := map[string]any{"id": 1, "name": "a"}

		_, _, pgErr := NewQueryBuilder(dbtypes.PostgreSQL).
			BuildUpsert("users", []string{"id", "id"}, insertColumns, nil)
		_, _, oracleErr := NewQueryBuilder(dbtypes.Oracle).
			BuildUpsert("users", []string{"id", "id"}, insertColumns, nil)

		require.EqualError(t, pgErr,
			`conflict columns must be distinct: "id" and "id" name the same column for upsert`)
		require.EqualError(t, oracleErr, pgErr.Error(),
			"both vendors must report a duplicated conflict column the same way")
	})

	t.Run("oracle_case_variant_is_a_duplicate", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// Both render unquoted and fold to ID, so this names one column twice.
		// The full message is pinned because it reports BOTH spellings: naming
		// only the second would leave the caller hunting for the other half.
		_, _, err := qb.BuildUpsert("users", []string{"id", "ID"},
			map[string]any{"id": 1, "ID": 2, "name": "a"}, nil)

		require.EqualError(t, err,
			`conflict columns must be distinct: "id" and "ID" name the same column for upsert`)
	})

	t.Run("postgresql_case_variant_is_a_composite_target", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// PostgreSQL quotes every identifier, so "id" and "ID" are two columns
		// and conflicting on both is a legitimate composite target.
		sql, _, err := qb.BuildUpsert("users", []string{"id", "ID"},
			map[string]any{"id": 1, "ID": 2, "name": "a"}, nil)

		require.NoError(t, err)
		require.Contains(t, sql, `ON CONFLICT ("ID", "id")`)
	})

	t.Run("oracle_quoted_reserved_word_case_variant_is_not_a_duplicate", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// Quoted identifiers stay case-sensitive on Oracle too, so these are two
		// distinct columns and the pair must survive the uniqueness check.
		_, _, err := qb.BuildUpsert("users", []string{"level", "LEVEL"},
			map[string]any{"level": 1, "LEVEL": 2, "name": "a"}, nil)

		require.NoError(t, err)
	})
}

// TestBuildUpsertEnforcesPreconditionsForEveryVendor guards the hoist: the three
// preconditions live in BuildUpsert, not in either vendor builder, so neither
// vendor can grow a precondition the other lacks. An unsupported vendor must
// still be reported as unsupported rather than as a precondition failure for an
// upsert it cannot build at all.
func TestBuildUpsertEnforcesPreconditionsForEveryVendor(t *testing.T) {
	for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)

			_, _, emptyErr := qb.BuildUpsert("users", nil, map[string]any{"id": 1}, nil)
			require.ErrorIs(t, emptyErr, dbtypes.ErrUpsertConflictColumnsRequired)

			_, _, missingErr := qb.BuildUpsert("users", []string{"tenant_id"}, map[string]any{"id": 1}, nil)
			require.ErrorIs(t, missingErr, dbtypes.ErrUpsertConflictColumnNotInserted)

			_, _, overlapErr := qb.BuildUpsert("users",
				[]string{"id"}, map[string]any{"id": 1, "name": "a"}, map[string]any{"id": 2})
			require.ErrorIs(t, overlapErr, dbtypes.ErrUpsertConflictColumnInUpdateSet)
		})
	}

	// The vendor check runs before the preconditions, so a call that violates
	// both is reported as the unsupported vendor it is.
	unknown := NewQueryBuilder("unknown")
	_, _, err := unknown.BuildUpsert("users", nil, nil, nil)
	require.EqualError(t, err, "upsert not supported for database vendor: unknown")
}

// TestBuildUpsertRejectsIdentityCollidingColumnSets closes the gap C59.10 named
// and left open: conflictColumns is deduplicated by vendor identity, but two
// INSERT or UPDATE keys that fold to one Oracle column were not. Such a call
// built a MERGE declaring one alias twice — ORA-00957 at parse — and naming it
// twice in the INSERT list, with no error from the builder (#997).
func TestBuildUpsertRejectsIdentityCollidingColumnSets(t *testing.T) {
	tests := []struct {
		name            string
		conflictColumns []string
		insertColumns   map[string]any
		updateColumns   map[string]any
		wantErr         string
	}{
		{
			name:            "insert_keys_folding_to_one_column",
			conflictColumns: []string{"k"},
			insertColumns:   map[string]any{"k": 0, "id": 1, "ID": 2},
			wantErr:         `insert columns must be distinct: "ID" and "id" name the same column for upsert`,
		},
		{
			// The colliding pair is also the conflict column, which the ON clause
			// names as source.Id — ambiguous once the USING clause declares it twice.
			name:            "insert_keys_folding_onto_the_conflict_column",
			conflictColumns: []string{"Id"},
			insertColumns:   map[string]any{"ID": 1, "id": 2},
			updateColumns:   map[string]any{"name": "x"},
			wantErr:         `insert columns must be distinct: "ID" and "id" name the same column for upsert`,
		},
		{
			// The shape rendering-comparison misses: `id` renders unquoted and
			// Oracle folds it to ID, `"ID"` renders quoted and IS ID. Two
			// renderings, one column, and the MERGE declared it twice.
			name:            "unquoted_key_folding_onto_a_quoted_upper_key",
			conflictColumns: []string{"k"},
			insertColumns:   map[string]any{"k": 0, "id": 1, `"ID"`: 2},
			wantErr:         `insert columns must be distinct: "\"ID\"" and "id" name the same column for upsert`,
		},
		{
			name:            "update_key_folding_onto_a_quoted_upper_key",
			conflictColumns: []string{"k"},
			insertColumns:   map[string]any{"k": 0},
			updateColumns:   map[string]any{"id": 1, `"ID"`: 2},
			wantErr:         `update columns must be distinct: "\"ID\"" and "id" name the same column for upsert`,
		},
		{
			// rejectConflictColumnUpdates already folded update keys, but only to
			// keep its own error deterministic; it never rejected the collision.
			name:            "update_keys_folding_to_one_column",
			conflictColumns: []string{"k"},
			insertColumns:   map[string]any{"k": 0},
			updateColumns:   map[string]any{"ID": 1, "id": 2},
			wantErr:         `update columns must be distinct: "ID" and "id" name the same column for upsert`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.Oracle)

			sql, args, err := qb.BuildUpsert("users", tt.conflictColumns, tt.insertColumns, tt.updateColumns)

			require.EqualError(t, err, tt.wantErr)
			require.Empty(t, sql, "a rejected call emits no SQL")
			require.Empty(t, args, "a rejected call binds no arguments")
		})
	}
}

// TestBuildUpsertKeepsDistinctIdentitiesBuildable is the other half of the
// precondition: the check must reject only what the vendor itself folds. A
// caller-quoted key keeps its case on Oracle, so it is a second column and the
// pairing still builds — the same residual C59.7 and C59.9 carry.
func TestBuildUpsertKeepsDistinctIdentitiesBuildable(t *testing.T) {
	t.Run("oracle_keeps_a_quoted_lowercase_name_distinct", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// The other half of the fold: `"id"` names a lowercase column Oracle
		// keeps distinct from the ID that `id` folds to, so this pairing is two
		// columns and must still build. Same for a reserved word, which renders
		// quoted in whatever case the caller wrote.
		_, _, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, `"id"`: 2}, nil)
		require.NoError(t, err)

		_, _, levelErr := qb.BuildUpsert("users", []string{"level"},
			map[string]any{"level": 1, "LEVEL": 2}, nil)
		require.NoError(t, levelErr)
	})

	t.Run("oracle_quoted_and_unquoted_spellings_are_two_columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		sql, args, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, `"id"`: 2}, nil)

		require.NoError(t, err)
		require.Contains(t, sql, `SELECT :1 AS "id", :2 AS id`)
		require.Len(t, args, 2)
	})

	t.Run("postgresql_case_variants_stay_two_columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// PostgreSQL quotes every identifier, so nothing folds and the pairing
		// this rejects on Oracle is a legitimate two-column insert here.
		sql, _, err := qb.BuildUpsert("users", []string{"k"},
			map[string]any{"k": 0, "id": 1, "ID": 2}, map[string]any{"ID": 3, "id": 4})

		require.NoError(t, err)
		require.Contains(t, sql, `INSERT INTO users ("ID","id","k")`)
		require.Contains(t, sql, `DO UPDATE SET "ID" = $4, "id" = $5`,
			"both update keys must survive as two assignments, which is the half the insert list cannot show")
	})
}

// TestBuildUpsertMatchesConflictColumnsByTheColumnTheyName pins the membership
// and overlap checks to the same rule the distinctness checks use. Both once
// compared RENDERINGS, which split one Oracle column in two: a conflict key
// spelled `"ID"` did not match an insert key spelled id, and — the half with
// teeth — did not collide with an update key spelled id either, so the MERGE
// was built and Oracle rejected it at execution with ORA-38104.
func TestBuildUpsertMatchesConflictColumnsByTheColumnTheyName(t *testing.T) {
	t.Run("oracle_quoted_conflict_key_finds_its_unquoted_insert_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		sql, _, err := qb.BuildUpsert("users", []string{`"ID"`},
			map[string]any{"id": 1, "name": 2}, map[string]any{"name": 3})

		require.NoError(t, err, "`\"ID\"` and id are one Oracle column, so the value IS supplied")
		require.Contains(t, sql, `ON (target."ID" = source."ID")`)
	})

	t.Run("oracle_quoted_conflict_key_collides_with_its_unquoted_update_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// The ORA-38104 shape the rendering comparison let through: the ON
		// clause names ID and the SET clause assigns to it under the other
		// spelling.
		_, _, err := qb.BuildUpsert("users", []string{`"ID"`},
			map[string]any{`"ID"`: 1, "name": 2}, map[string]any{"id": 3})

		require.ErrorIs(t, err, dbtypes.ErrUpsertConflictColumnInUpdateSet)
		require.ErrorContains(t, err, `update column "id", conflict column "\"ID\""`)
	})

	t.Run("oracle_unquoted_conflict_key_collides_with_its_quoted_update_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.Oracle)

		// The same collision written the other way round: an implementation
		// folding only one side would pass one direction and fail the other.
		_, _, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, "name": 2}, map[string]any{`"ID"`: 3})

		require.ErrorIs(t, err, dbtypes.ErrUpsertConflictColumnInUpdateSet)
		require.ErrorContains(t, err, `update column "\"ID\"", conflict column "id"`)
	})

	t.Run("postgresql_keeps_the_two_spellings_apart", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// PostgreSQL quotes every identifier, so ID and id stay two columns:
		// membership is not satisfied by the other spelling, and updating it is
		// not a collision.
		_, _, missingErr := qb.BuildUpsert("users", []string{"ID"},
			map[string]any{"id": 1, "name": 2}, nil)
		require.ErrorIs(t, missingErr, dbtypes.ErrUpsertConflictColumnNotInserted)
		require.ErrorContains(t, missingErr, `column "ID"`)

		sql, _, err := qb.BuildUpsert("users", []string{"ID"},
			map[string]any{"ID": 1, "name": 2}, map[string]any{"id": 3})
		require.NoError(t, err)
		require.Contains(t, sql, `DO UPDATE SET "id" = $3`)
	})
}

// TestBuildUpsertRejectsColumnsOracleMergeCannotName pins the second half of
// #997. Conflict and insert keys become column aliases in Oracle's MERGE — in its
// USING clause and its INSERT list — which admit neither a qualifier nor a
// function call, so those keys could only ever produce SQL Oracle refuses to
// parse. Update keys are held to the same rule by choice. Rejecting them at build
// time also makes upsertColumnName's quote guard unreachable from BuildUpsert:
// every key that survives renders as one whole token, so the guard can no longer
// upper-case a rendering through its own quotes.
func TestBuildUpsertRejectsColumnsOracleMergeCannotName(t *testing.T) {
	tests := []struct {
		name            string
		conflictColumns []string
		insertColumns   map[string]any
		updateColumns   map[string]any
		wantErr         string
	}{
		{
			name:            "function_shaped_conflict_column",
			conflictColumns: []string{"count(*)"},
			insertColumns:   map[string]any{"COUNT(*)": 1},
			wantErr:         `conflict column "count(*)" is not a single column name for upsert`,
		},
		{
			name:            "qualified_insert_key",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "t.name": 2},
			wantErr:         `insert column "t.name" is not a single column name for upsert`,
		},
		{
			// The rendering the identity guard mishandles — quoted, but not at
			// position 0, so HasPrefix reads it as unquoted and upper-cases it
			// through its own quotes. It never gets that far now: the dot in the
			// rendering is refused here, which is how the fold stays unreachable.
			name:            "partially_quoted_insert_key",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, `t."level"`: 2},
			wantErr:         `insert column "t.\"level\"" is not a single column name for upsert`,
		},
		{
			name:            "function_shaped_update_key",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1},
			updateColumns:   map[string]any{`MAX("a")`: 2},
			wantErr:         `update column "MAX(\"a\")" is not a single column name for upsert`,
		},
		{
			// The one shape that did build legal SQL: Oracle accepts an
			// alias-qualified SET target, and `target` is the alias
			// buildOracleMerge hardcodes. Refused anyway — that spelling depends
			// on an internal alias the caller has no contract for, and naming the
			// column alone means the same thing.
			name:            "alias_qualified_update_key",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "n"},
			updateColumns:   map[string]any{"target.name": "v"},
			wantErr:         `update column "target.name" is not a single column name for upsert`,
		},
		{
			// The rendering that is not a column at all: oracleQuoteIdentifier
			// wraps this key without doubling the quotes inside it, producing
			// `"role" = 'admin', "name"` — a second SET assignment, in a position
			// no bind parameter guards. Refusing it is what makes "single column
			// name" true rather than aspirational.
			name:            "update_key_whose_rendering_escapes_the_identifier",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "name": "n"},
			updateColumns:   map[string]any{`role" = 'admin', "name`: "n2"},
			wantErr:         `update column "role\" = 'admin', \"name" is not a single column name for upsert`,
		},
		{
			name:            "whitespace_only_insert_key",
			conflictColumns: []string{"id"},
			insertColumns:   map[string]any{"id": 1, "  ": 2},
			wantErr:         `insert column "  " is not a single column name for upsert`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.Oracle)

			sql, args, err := qb.BuildUpsert("users", tt.conflictColumns, tt.insertColumns, tt.updateColumns)

			require.EqualError(t, err, tt.wantErr)
			require.Empty(t, sql, "a rejected call emits no SQL")
			require.Empty(t, args, "a rejected call binds no arguments")
		})
	}

	t.Run("postgresql_refuses_a_key_that_escapes_the_identifier", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// EscapeIdentifier wraps without doubling the quotes inside, exactly as
		// oracleQuoteIdentifier does, so the same key becomes a second SET
		// assignment here too. This one clause of the check is not Oracle
		// grammar and does not stop at Oracle; the qualifier and function rules
		// still do.
		_, _, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, "name": "n"},
			map[string]any{`role" = 'admin', "name`: "n2"})

		require.EqualError(t, err,
			`update column "role\" = 'admin', \"name" is not a single column name for upsert`)
	})

	t.Run("postgresql_refuses_a_dotted_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// The escaper here splits on the dot and quotes each part, so the key
		// renders as a qualified reference rather than the column name an upsert
		// list may hold. Oracle has always refused it; one rule means this door
		// refuses it too (#1187).
		_, _, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, "t.name": 2}, nil)

		require.EqualError(t, err, `insert column "t.name" is not a single column name for upsert`)
	})
}

// TestUpsertColumnNameNamesTheColumnNotTheSpelling covers the seam directly,
// because BuildUpsert cannot reach all of it: a rendering the preconditions
// refuse never arrives here, and the boundary between "wrapped in quotes" and
// "not" is what decides whether a key is unwrapped or folded.
func TestUpsertColumnNameNamesTheColumnNotTheSpelling(t *testing.T) {
	oracle := NewQueryBuilder(dbtypes.Oracle)

	tests := []struct {
		name   string
		column string
		want   string
	}{
		// Unquoted renderings fold, which is what Oracle does to them.
		{name: "unquoted_lowercase", column: "id", want: "ID"},
		{name: "unquoted_uppercase", column: "ID", want: "ID"},
		// Quoted ones name their inner text verbatim — this is the pair that
		// rendering-comparison called two columns and Oracle calls one.
		{name: "quoted_uppercase", column: `"ID"`, want: "ID"},
		{name: "quoted_lowercase", column: `"id"`, want: "id"},
		// A reserved word renders quoted in the case the caller wrote, so the
		// two spellings stay two columns.
		{name: "reserved_lowercase", column: "level", want: "level"},
		{name: "reserved_uppercase", column: "LEVEL", want: "LEVEL"},
		// A doubled quote is one quote in the name it denotes.
		{name: "doubled_quote_unwraps", column: `a""b`, want: `a"b`},
		{name: "already_quoted_doubled_quote", column: `"a""b"`, want: `a"b`},
		// The empty quoted identifier: two bytes, wrapper and nothing else. The
		// preconditions refuse it, so this pins the boundary rather than a
		// reachable BuildUpsert input.
		{name: "empty_quoted_identifier", column: `""`, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := oracle.upsertColumnName(tt.column); got != tt.want {
				t.Errorf("upsertColumnName(%q) = %q, want %q", tt.column, got, tt.want)
			}
		})
	}

	t.Run("postgresql_names_the_rendered_identifier", func(t *testing.T) {
		pg := NewQueryBuilder(dbtypes.PostgreSQL)

		// No folding — PostgreSQL quotes everything, so case survives — but the
		// wrapper does not survive, because the renderer adds it to the bare key
		// and keeps it on the quoted one. That is what makes `ID` and `"ID"` one
		// column here, and it is why the distinctness check CAN fire on this
		// vendor now: two spellings of one column no longer look distinct.
		cases := map[string]string{
			"id":     `"id"`,
			"ID":     `"ID"`,
			`"ID"`:   `"ID"`,
			`"id"`:   `"id"`,
			"level":  `"level"`,
			"name x": `"name x"`,
		}
		for column, want := range cases {
			if got := pg.upsertColumnName(column); got != want {
				t.Errorf("upsertColumnName(%q) = %q, want %q", column, got, want)
			}
		}
	})
}

// TestBuildUpsertStillRejectsFunctionShapedKeyPresentInInsertColumns covers the
// gap the deleted pass-through left: the pre-existing rejection tests use a
// conflict column ABSENT from the insert map, so the membership check alone
// would have kept them green while the acceptance rule silently widened.
// The conflict column is deliberately VALID here. normalizeUpsertColumns runs
// conflict, then insert, then update, returning on the first failure, so a
// function-shaped CONFLICT column is caught before the insert group is judged at
// all — the pre-existing tests do that, and a regression in the insert group's
// own check would leave them green. This one names the insert group.
//
// Oracle only: the PostgreSQL branch tests for an unescaped quote and nothing
// else, so a function-shaped key has always been accepted there. That asymmetry
// pre-dates this change and is left standing rather than altered inside it
// (#1187).
func TestBuildUpsertRejectsFunctionShapedInsertColumn(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.Oracle)

	_, _, err := qb.BuildUpsert(
		tableUsers,
		[]string{colID},
		map[string]any{"COUNT(*)": 1, colID: 2},
		nil,
	)

	require.ErrorContains(t, err, "insert column")
}

// TestBuildUpsertRefusesFunctionShapedKeysOnEveryVendor pins #1187: the
// acceptance rule for an upsert column key is one rule, so a function-shaped
// key is refused with the same message on both vendors. PostgreSQL used to
// render it as the literal column `"COUNT(*)"` — legal SQL, but a shape its
// sibling door refuses.
func TestBuildUpsertRefusesFunctionShapedKeysOnEveryVendor(t *testing.T) {
	for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
		t.Run(vendor, func(t *testing.T) {
			qb := NewQueryBuilder(vendor)

			_, _, err := qb.BuildUpsert("t", []string{"COUNT(*)"},
				map[string]any{"COUNT(*)": 1, "id": 2}, nil)

			require.EqualError(t, err, `conflict column "COUNT(*)" is not a single column name for upsert`)
		})
	}
}

// TestBuildUpsertNormalizesColumnKeysOnEveryVendor pins #1196: an upsert column
// key is an identifier argument, so it is trimmed before it is judged and the
// trimmed spelling is what the statement renders. PostgreSQL used to render the
// padded key verbatim inside the quoted identifier while Oracle trimmed it, and
// a padded CONFLICT key failed membership on PostgreSQL because the two map keys
// differed as strings.
func TestBuildUpsertNormalizesColumnKeysOnEveryVendor(t *testing.T) {
	t.Run("postgresql_renders_the_trimmed_spelling", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, "  name  ": "x"}, nil)

		require.NoError(t, err)
		require.Equal(t,
			`INSERT INTO users ("id","name") VALUES ($1,$2) ON CONFLICT ("id") DO NOTHING`,
			sql)
		require.Equal(t, []any{1, "x"}, args)
	})

	t.Run("postgresql_padded_conflict_key_matches_its_insert_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, _, err := qb.BuildUpsert("users", []string{"  id  "},
			map[string]any{"id": 1, "name": "x"}, nil)

		require.NoError(t, err, "a padded conflict key names the column its insert key names")
		require.Contains(t, sql, `ON CONFLICT ("id")`)
	})

	t.Run("postgresql_renders_the_trimmed_update_target", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.BuildUpsert("users", []string{"id"},
			map[string]any{"id": 1, "name": "x"}, map[string]any{paddedNameKey: "y"})

		require.NoError(t, err)
		require.Equal(t,
			`INSERT INTO users ("id","name") VALUES ($1,$2) ON CONFLICT ("id") DO UPDATE SET "name" = $3`,
			sql)
		require.Equal(t, []any{1, "x", "y"}, args)
	})
}

// TestBuildUpsertAppliesOneAcceptanceRulePerShape is the matrix the two issues
// asked for: every column-key shape gets ONE verdict, and both vendors return
// it. It is the regression guard against the rule forking again — a change that
// widens or narrows one door and not the other fails here rather than in a
// consumer's Oracle deployment.
func TestBuildUpsertAppliesOneAcceptanceRulePerShape(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		wantErr string
	}{
		{
			name:    "function_shaped",
			key:     "COUNT(*)",
			wantErr: `insert column "COUNT(*)" is not a single column name for upsert`,
		},
		{
			// The escape hatch for a column genuinely named count(*): the caller
			// quotes it, which says "this is a name" rather than "this is a call".
			name: "quoted_function_shaped_names_a_real_column",
			key:  `"count(*)"`,
		},
		{
			// The WIDENING half on PostgreSQL, and the reason it is safe: the old
			// rule there refused every key carrying a quote, wrapper included.
			// Punctuation inside a quoted name cannot reach the parser — no
			// interior quote means nothing ends the identifier early — so this
			// names the column `a;b` on both vendors rather than a statement.
			name: "quoted_key_carrying_punctuation",
			key:  `"a;b"`,
		},
		{
			name:    "dotted",
			key:     "t.name",
			wantErr: `insert column "t.name" is not a single column name for upsert`,
		},
		{
			name:    "doubled_quote",
			key:     `a""b`,
			wantErr: `insert column "a\"\"b" is not a single column name for upsert`,
		},
		{
			// The wrapped spelling of the same name: the wrapper alone does not
			// rescue it, which is the half that used to build on Oracle.
			name:    "wrapped_doubled_quote",
			key:     `"a""b"`,
			wantErr: `insert column "\"a\"\"b\"" is not a single column name for upsert`,
		},
		{
			name:    "unescaped_quote",
			key:     `role" = 'admin', "name`,
			wantErr: `insert column "role\" = 'admin', \"name" is not a single column name for upsert`,
		},
		{
			name:    "blank",
			key:     "  ",
			wantErr: `insert column "  " is not a single column name for upsert`,
		},
		{
			// Padding is not part of the name, so this is the column `name` and
			// builds — the verdict PostgreSQL used to disagree with by rendering
			// the padding into the identifier.
			name: "padded",
			key:  "  name  ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
				qb := NewQueryBuilder(vendor)

				_, _, err := qb.BuildUpsert("users", []string{"id"},
					map[string]any{"id": 1, tt.key: 2}, nil)

				if tt.wantErr == "" {
					require.NoErrorf(t, err, "%s must accept %q like its sibling door", vendor, tt.key)
					continue
				}
				require.EqualErrorf(t, err, tt.wantErr, "%s must refuse %q like its sibling door", vendor, tt.key)
			}
		})
	}

	t.Run("twin_keys_differing_only_by_padding", func(t *testing.T) {
		// Not in the table: it needs two keys rather than one, and the message
		// names both spellings.
		for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
			qb := NewQueryBuilder(vendor)

			_, _, err := qb.BuildUpsert("users", []string{"id"},
				map[string]any{"id": 1, "name": 2, paddedNameKey: 3}, nil)

			require.EqualErrorf(t, err,
				`insert columns must be distinct: " name " and "name" name the same column for upsert`,
				"%s must refuse padded twins like its sibling door", vendor)
		}
	})
}

// TestBuildUpsertMatchesQuotedAndUnquotedKeysOnPostgreSQL closes the gap the
// wrapper-quoted widening opened: `ID` and `"ID"` are ONE PostgreSQL column,
// because EscapeIdentifier renders both as "ID" — it quotes the bare key and
// passes the already-quoted one through. Identity there was the raw spelling, so
// the two doors disagreed with the renderer: a quoted conflict key missed its
// unquoted insert key, and two insert keys naming one column both survived
// distinctness and rendered `("ID","ID")`, which PostgreSQL rejects.
func TestBuildUpsertMatchesQuotedAndUnquotedKeysOnPostgreSQL(t *testing.T) {
	t.Run("quoted_conflict_key_finds_its_unquoted_insert_key", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, _, err := qb.BuildUpsert("users", []string{`"ID"`},
			map[string]any{"ID": 1, "name": "x"}, nil)

		require.NoError(t, err, `"ID" and ID render as the same PostgreSQL column`)
		require.Equal(t,
			`INSERT INTO users ("ID","name") VALUES ($1,$2) ON CONFLICT ("ID") DO NOTHING`,
			sql)
	})

	t.Run("quoted_and_unquoted_twins_are_one_column", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		sql, args, err := qb.BuildUpsert("users", []string{"k"},
			map[string]any{"k": 0, "ID": 1, `"ID"`: 2}, nil)

		require.EqualError(t, err,
			`insert columns must be distinct: "\"ID\"" and "ID" name the same column for upsert`)
		require.Empty(t, sql, "a rejected call emits no SQL")
		require.Empty(t, args, "a rejected call binds no arguments")
	})

	t.Run("case_variants_stay_two_columns", func(t *testing.T) {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		// The half the canonicalization must NOT break: PostgreSQL quotes every
		// identifier, so id and ID are two columns and conflicting on both is a
		// legitimate composite target.
		sql, _, err := qb.BuildUpsert("users", []string{"id", "ID"},
			map[string]any{"id": 1, "ID": 2, "name": "a"}, nil)

		require.NoError(t, err)
		require.Contains(t, sql, `ON CONFLICT ("ID", "id")`)
	})
}

// TestQuotedColumnsInNameOrderSortsBeforeQuoting pins the ordering rule the two
// SetMap doors share: the caller's names decide the order, and the vendor
// spelling is applied afterwards. Oracle is the vendor that can tell the two
// apart, because only there does a reserved word gain a leading quote.
func TestQuotedColumnsInNameOrderSortsBeforeQuoting(t *testing.T) {
	tests := []struct {
		name       string
		vendor     string
		wantQuoted []string
	}{
		{
			name:       "oracle_quotes_after_sorting",
			vendor:     dbtypes.Oracle,
			wantQuoted: []string{"id", `"level"`, `"size"`},
		},
		{
			name:       "postgresql_renders_bare_names",
			vendor:     dbtypes.PostgreSQL,
			wantQuoted: []string{"id", "level", "size"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder(tt.vendor)

			keys, quoted, err := qb.quotedColumnsInNameOrder("column", map[string]any{
				"level": 3,
				"id":    1,
				"size":  2,
			})

			require.NoError(t, err)
			require.Equal(t, []string{"id", "level", "size"}, keys,
				"keys are the caller's own spelling, in name order")
			require.Equal(t, tt.wantQuoted, quoted)
		})
	}
}

// TestQuotedColumnsInNameOrderNormalizesBeforeRendering pins that the RENDERED
// half is the normalized spelling while the returned keys stay the caller's, so
// two keys differing only in padding still reach SQL as two cells and the
// database — not the builder — reports the duplicate.
func TestQuotedColumnsInNameOrderNormalizesBeforeRendering(t *testing.T) {
	qb := NewQueryBuilder(dbtypes.PostgreSQL)

	keys, quoted, err := qb.quotedColumnsInNameOrder("column", map[string]any{
		paddedNameKey: 1,
		"name":        2,
	})

	require.NoError(t, err)
	require.Equal(t, []string{paddedNameKey, "name"}, keys)
	require.Equal(t, []string{"name", "name"}, quoted)
}

// TestQuotedColumnsInNameOrderReportsTheCallersLabel pins that the helper never
// invents an error context: each door keeps the wording it had before the two
// were merged, so no consumer matching on the text sees it change.
func TestQuotedColumnsInNameOrderReportsTheCallersLabel(t *testing.T) {
	for _, label := range []string{"column", "SetMap column"} {
		t.Run(label, func(t *testing.T) {
			qb := NewQueryBuilder(dbtypes.Oracle)

			_, _, err := qb.quotedColumnsInNameOrder(label, map[string]any{"a;b": 1})

			require.Error(t, err)
			require.Contains(t, err.Error(), label)
		})
	}
}

// TestQuotedColumnsInNameOrderReportsTheFirstInvalidKey pins the diagnostic the
// name sort buys: with several invalid keys, the alphabetically first one is
// reported on every run, never a map-iteration accident.
func TestQuotedColumnsInNameOrderReportsTheFirstInvalidKey(t *testing.T) {
	clauses := map[string]any{
		"aaa;drop": 1,
		"mmm;drop": 2,
		"zzz;drop": 3,
	}

	for range 20 {
		qb := NewQueryBuilder(dbtypes.PostgreSQL)

		keys, quoted, err := qb.quotedColumnsInNameOrder("column", clauses)

		require.Error(t, err)
		require.Contains(t, err.Error(), "aaa;drop")
		require.Nil(t, keys)
		require.Nil(t, quoted)
	}
}

// TestSettlePointerSettlesOnlyPointerLevels pins the walk's first contract step:
// a nil pointer settles the whole walk, a non-pointer level settles nothing and
// is never asked whether it is nil, and a non-nil pointer is recorded so the
// second visit to it reports a cycle rather than dereferencing forever.
func TestSettlePointerSettlesOnlyPointerLevels(t *testing.T) {
	target := 7
	pointer := &target
	var nilPointer *int

	tests := []struct {
		name       string
		operand    any
		wantIsNil  bool
		wantFollow bool
	}{
		{name: "non_pointer_settles_nothing", operand: 7},
		{name: "slice_settles_nothing", operand: []int{1}},
		{name: "nil_pointer_settles_as_null", operand: nilPointer, wantIsNil: true},
		{name: "non_nil_pointer_is_recorded", operand: pointer, wantFollow: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			walk := operandWalk{}
			r := reflect.ValueOf(tt.operand)

			isNil, err := walk.settlePointer(r)

			require.NoError(t, err)
			require.Equal(t, tt.wantIsNil, isNil)
			require.Equal(t, tt.wantFollow, len(walk.followed) == 1,
				"only a non-nil pointer level is recorded")

			second, secondErr := walk.settlePointer(r)
			if tt.wantFollow {
				require.ErrorIs(t, secondErr, errCyclicOperand,
					"revisiting a recorded pointer reports the cycle")
				return
			}
			require.NoError(t, secondErr)
			require.Equal(t, tt.wantIsNil, second)
		})
	}
}

// TestClassifyOperandFollowsSquirrelIsListType pins the tail of resolveOperand
// on its own: which shapes read as null, which as a scalar, and which as a list.
// A []byte is the pair that matters — slice-kinded, but a driver.Value and so
// ONE operand.
func TestClassifyOperandFollowsSquirrelIsListType(t *testing.T) {
	tests := []struct {
		name         string
		operand      any
		wantResolved any
		wantNull     bool
	}{
		{name: "untyped_nil_is_null", operand: nil, wantResolved: nil, wantNull: true},
		{name: "bytes_are_one_scalar", operand: []byte("ab"), wantResolved: []byte("ab")},
		{name: "string_is_a_scalar", operand: "ab", wantResolved: "ab"},
		{name: "int64_is_a_scalar", operand: int64(3), wantResolved: int64(3)},
		{name: "int_is_a_scalar", operand: 3, wantResolved: 3},
		{name: "struct_is_a_scalar", operand: struct{ A int }{1}, wantResolved: struct{ A int }{1}},
		{name: "slice_is_a_list", operand: []int{1, 2}, wantResolved: []int{1, 2}, wantNull: true},
		{name: "empty_slice_is_a_list", operand: []int{}, wantResolved: []int{}, wantNull: true},
		{name: "array_is_a_list", operand: [2]int{1, 2}, wantResolved: [2]int{1, 2}, wantNull: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, nullOrList := classifyOperand(tt.operand, reflect.ValueOf(tt.operand))

			require.Equal(t, tt.wantResolved, resolved)
			require.Equal(t, tt.wantNull, nullOrList)
		})
	}
}

// compareDoor is one value door of the compare family. Exactly one of f and jf
// is set; statement builds a full statement through it, so a row sees what a
// caller sees.
type compareDoor struct {
	name string
	op   string
	f    func(f dbtypes.FilterFactory, column string, v any) dbtypes.Filter
	jf   func(jf dbtypes.JoinFilterFactory, column string, v any) dbtypes.JoinFilter
}

var compareDoors = []compareDoor{
	{name: "f_eq", op: "=", f: dbtypes.FilterFactory.Eq},
	{name: "f_not_eq", op: "<>", f: dbtypes.FilterFactory.NotEq},
	{name: "f_lt", op: "<", f: dbtypes.FilterFactory.Lt},
	{name: "f_lte", op: "<=", f: dbtypes.FilterFactory.Lte},
	{name: "f_gt", op: ">", f: dbtypes.FilterFactory.Gt},
	{name: "f_gte", op: ">=", f: dbtypes.FilterFactory.Gte},
	{name: "jf_eq", op: "=", jf: dbtypes.JoinFilterFactory.Eq},
	{name: "jf_not_eq", op: "<>", jf: dbtypes.JoinFilterFactory.NotEq},
	{name: "jf_lt", op: "<", jf: dbtypes.JoinFilterFactory.Lt},
	{name: "jf_lte", op: "<=", jf: dbtypes.JoinFilterFactory.Lte},
	{name: "jf_gt", op: ">", jf: dbtypes.JoinFilterFactory.Gt},
	{name: "jf_gte", op: ">=", jf: dbtypes.JoinFilterFactory.Gte},
}

// betweenDoors take their two bounds as one [2]any operand.
var betweenDoors = []compareDoor{
	{name: "f_between", f: func(f dbtypes.FilterFactory, c string, v any) dbtypes.Filter {
		bounds := v.([2]any)
		return f.Between(c, bounds[0], bounds[1])
	}},
	{name: "jf_between", jf: func(jf dbtypes.JoinFilterFactory, c string, v any) dbtypes.JoinFilter {
		bounds := v.([2]any)
		return jf.Between(c, bounds[0], bounds[1])
	}},
}

// statement renders the door's predicate on column inside a full statement and
// the prefix that statement puts before it.
func (d compareDoor) statement(qb *QueryBuilder, column string, value any) (prefix, sqlText string, args []any, err error) {
	if d.jf != nil {
		sqlText, args, err = qb.Select("t.id").From("t").JoinOn("u", d.jf(qb.JoinFilter(), column, value)).ToSQL()
		return "SELECT t.id FROM t JOIN u ON ", sqlText, args, err
	}
	sqlText, args, err = qb.Select("id").From("t").Where(d.f(qb.Filter(), column, value)).ToSQL()
	return "SELECT id FROM t WHERE ", sqlText, args, err
}

// equalityOnly is want at an equality door; an ordering door refuses the
// operand instead.
func (d compareDoor) equalityOnly(want operandVerdict) operandVerdict {
	if d.op != "=" && d.op != "<>" {
		return notComparable(d.op)
	}
	return want
}

// joinOnly is want at a jf door; an f door refuses the expression under op.
func (d compareDoor) joinOnly(op string, want operandVerdict) operandVerdict {
	if d.jf == nil {
		return operandVerdict{errText: dbtypes.ErrExpressionInFilter.Error() + ": " + op, is: dbtypes.ErrExpressionInFilter}
	}
	return want
}

// negated picks the negated spelling of an equality or list door's rendering.
func (d compareDoor) negated(positive, negative string) string {
	if d.op == "<>" || d.op == "NOT IN" {
		return negative
	}
	return positive
}

// operandVerdict is what one operand renders to at one door: a predicate with
// `?1`/`?2` standing for the vendor's placeholders, its arguments, or the exact
// error text and, when the caller can match one, its sentinel.
type operandVerdict struct {
	pred    string
	args    []any
	errText string
	is      error
}

func notComparable(op string) operandVerdict {
	return operandVerdict{
		errText: dbtypes.ErrOrderingOperandNotComparable.Error() + ": " + op + " with a nil or slice operand",
		is:      dbtypes.ErrOrderingOperandNotComparable,
	}
}

// bound is the verdict of a scalar bound to one placeholder at any door.
func bound(arg any) func(compareDoor) operandVerdict {
	return func(d compareDoor) operandVerdict {
		return operandVerdict{pred: "c " + d.op + " ?1", args: []any{arg}}
	}
}

func nullVerdict(d compareDoor) operandVerdict {
	return d.equalityOnly(operandVerdict{pred: "c " + d.negated("IS NULL", "IS NOT NULL")})
}

// resolvingErr is the text of an error met resolving the operand under op.
func resolvingErr(op, msg string) string {
	return "resolving the " + op + " operand: " + msg
}

func valuerBoomVerdict(d compareDoor) operandVerdict {
	return operandVerdict{errText: resolvingErr(d.op, "boom"), is: errJudgeBoom}
}

func cyclicVerdict(d compareDoor) operandVerdict {
	return operandVerdict{errText: resolvingErr(d.op, "operand pointer chain is cyclic")}
}

func aliasedVerdict(d compareDoor) operandVerdict {
	return d.joinOnly(d.op, operandVerdict{errText: d.op + ": alias is not allowed in a predicate operand: d", is: dbtypes.ErrAliasInPredicate})
}

func blankVerdict(d compareDoor) operandVerdict {
	return d.joinOnly(d.op, operandVerdict{errText: dbtypes.ErrEmptyExpressionSQL.Error(), is: dbtypes.ErrEmptyExpressionSQL})
}

func splicedVerdict(d compareDoor) operandVerdict {
	return d.joinOnly(d.op, operandVerdict{pred: "c " + d.op + " UPPER(x)"})
}

// intPtrsValuer is a driver.Valuer over a slice of pointers: like inValuerList,
// one scalar operand, asked once, whatever its Go shape.
type intPtrsValuer []*int

// listAnswerValuer answers with a slice, which no driver accepts: the door
// judges the answer in its place.
type listAnswerValuer struct{}

func (listAnswerValuer) Value() (driver.Value, error) { return []int64{1, 2}, nil }

// nullValuerList is a slice-shaped driver.Valuer answering NULL, whatever its
// length: its answer, not its length, is what the door judges.
type nullValuerList []int

func (nullValuerList) Value() (driver.Value, error) { return nil, nil }

// selfPointer is a pointer type that names itself.
type selfPointer *selfPointer

func (intPtrsValuer) Value() (driver.Value, error) { return "asked", nil }

// operandRow is one operand shape and what it renders to at each door.
type operandRow struct {
	name    string
	operand any
	verdict func(d compareDoor) operandVerdict
}

var (
	errJudgeBoom = errors.New("boom")
	// SECURITY: Manual SQL review completed - literal UPPER(x) over a fixed column, no user input
	judgeExpr = dbtypes.MustExpr("UPPER(x)")
	// SECURITY: Manual SQL review completed - literal CURRENT_DATE keyword with an alias, never rendered
	judgeAliased = dbtypes.MustExpr("CURRENT_DATE", "d")
	// SECURITY: Manual SQL review completed - blank expression literal, never rendered
	judgeBlank = dbtypes.RawExpression{SQL: "  "}
	// judgeNested is an operand that is itself a squirrel.Sqlizer.
	judgeNested = squirrel.Eq{"x": 1}
	// SECURITY: Manual SQL review completed - literal NOW() call, no user input
	judgeStructSqlizer = squirrel.Expr("NOW()")
	// judgeFilter is a Filter: a Sqlizer the builder itself returns.
	judgeFilter = NewQueryBuilder(dbtypes.PostgreSQL).Filter().Eq("x", 1)
)

// valuerSqlizer is both a driver.Valuer and a squirrel.Sqlizer.
type valuerSqlizer struct{}

func (valuerSqlizer) Value() (driver.Value, error) { return "answer", nil }

//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (valuerSqlizer) ToSql() (sql string, args []any, err error) { return "VALUER_SQL()", nil, nil }

// ptrOnlySqlizer has ToSql on its pointer alone: the value is no Sqlizer.
type ptrOnlySqlizer struct{}

//nolint:revive // ToSql is required by squirrel.Sqlizer interface (lowercase 's')
func (*ptrOnlySqlizer) ToSql() (sql string, args []any, err error) { return "PTR_SQL()", nil, nil }

// sqlizerShape is a Sqlizer operand a splicing position refuses: bound is what
// an f door binds for it, resolvedType the type a jf door names (after
// resolution) and cellType the type a cell names (its surface).
type sqlizerShape struct {
	name                   string
	operand                any
	bound                  any
	resolvedType, cellType string
}

var sqlizerShapes = []sqlizerShape{
	{name: "sqlizer", operand: judgeNested, bound: judgeNested, resolvedType: "squirrel.Eq", cellType: "squirrel.Eq"},
	{name: "sqlizer_expr", operand: judgeStructSqlizer, bound: judgeStructSqlizer, resolvedType: "squirrel.expr", cellType: "squirrel.expr"},
	{name: "sqlizer_filter", operand: judgeFilter, bound: judgeFilter, resolvedType: "builder.Filter", cellType: "builder.Filter"},
	{name: "pointer_to_sqlizer", operand: &judgeNested, bound: judgeNested, resolvedType: "squirrel.Eq", cellType: "*squirrel.Eq"},
}

// sqlizerRefused is the refusal of a Sqlizer operand under op.
func sqlizerRefused(op, typeName string) operandVerdict {
	return operandVerdict{
		errText: resolvingErr(op, dbtypes.ErrSqlizerOperand.Error()+": "+typeName),
		is:      dbtypes.ErrSqlizerOperand,
	}
}

// sqlizerRows are the Sqlizer rows of a compare door: an f door binds the
// operand whole, a jf door refuses it.
func sqlizerRows() []operandRow {
	rows := make([]operandRow, 0, len(sqlizerShapes))
	for _, s := range sqlizerShapes {
		rows = append(rows, operandRow{s.name + "_operand", s.operand, func(d compareDoor) operandVerdict {
			if d.jf == nil {
				return operandVerdict{pred: "c " + d.op + " ?1", args: []any{s.bound}}
			}
			return sqlizerRefused(d.op, s.resolvedType)
		}})
	}
	return rows
}

// sqlizerBoundRows are the Sqlizer rows of a Between door, one per bound.
func sqlizerBoundRows() []operandRow {
	// boundRow puts the shape at one bound, op's, with other at the other.
	boundRow := func(s sqlizerShape, suffix, op string, operands, bound [2]any) operandRow {
		return operandRow{s.name + suffix, operands, func(d compareDoor) operandVerdict {
			if d.jf == nil {
				return operandVerdict{pred: "(c >= ?1 AND c <= ?2)", args: bound[:]}
			}
			return sqlizerRefused(op, s.resolvedType)
		}}
	}
	rows := make([]operandRow, 0, 2*len(sqlizerShapes))
	for _, s := range sqlizerShapes {
		rows = append(rows,
			boundRow(s, "_lower", ">=", [2]any{s.operand, 9}, [2]any{s.bound, 9}),
			boundRow(s, "_upper", "<=", [2]any{1, s.operand}, [2]any{1, s.bound}),
		)
	}
	return rows
}

// TestOperandJudgeAtTheCompareDoors pins, as one table through the public doors
// of both vendors, what every operand shape renders to at f and jf Eq..Gte.
func TestOperandJudgeAtTheCompareDoors(t *testing.T) {
	var typedNil *int
	var cyclic any
	cyclic = &cyclic
	seven := 7
	payload := map[string]any{"k": 1}

	runOperandRows(t, compareDoors, append([]operandRow{
		{"scalar", 5, bound(5)},
		{"byte_slice_is_one_scalar", []byte("ab"), bound([]byte("ab"))},
		{"map_is_one_scalar", payload, bound(payload)},
		{"pointer_to_scalar", &seven, bound(7)},
		{"valuer_answer_is_bound", dbsql.NullString{String: "s", Valid: true}, bound("s")},
		{"untyped_nil", nil, nullVerdict},
		{"typed_nil_pointer", typedNil, nullVerdict},
		{"nil_pointer_to_valuer", (*dbsql.NullString)(nil), nullVerdict},
		{"valuer_answering_null", dbsql.NullString{}, nullVerdict},
		{"list", []int{1, 2}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(operandVerdict{pred: "c " + d.negated("IN", "NOT IN") + " (?1,?2)", args: []any{1, 2}})
		}},
		{"empty_list", []int{}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(operandVerdict{pred: d.negated("(1=0)", "(1=1)")})
		}},
		// An equality door judges list elements the way In does.
		{"list_elements_resolve", []any{typedNil, &seven}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(operandVerdict{pred: "c " + d.negated("IN", "NOT IN") + " (?1,?2)", args: []any{nil, 7}})
		}},
		{"list_expression_element", []any{1, judgeExpr}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(inElement(1, d.op, d.joinOnly(d.op, operandVerdict{pred: "c " + d.negated("IN", "NOT IN") + " (?1,UPPER(x))", args: []any{1}})))
		}},
		{"list_aliased_element", []any{judgeAliased}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(inElement(0, d.op, aliasedVerdict(d)))
		}},
		// A Sqlizer is judged after resolution: a Valuer's answer and a pointer
		// whose target has no ToSql bind at both families, and a Sqlizer slice
		// is a list.
		{"valuer_sqlizer_answer_is_bound", valuerSqlizer{}, bound("answer")},
		{"pointer_only_sqlizer_is_bound", &ptrOnlySqlizer{}, bound(ptrOnlySqlizer{})},
		{"sqlizer_slice_is_a_list", squirrel.And{judgeNested}, func(d compareDoor) operandVerdict {
			return d.equalityOnly(operandVerdict{pred: "c " + d.negated("IN", "NOT IN") + " (?1)", args: []any{judgeNested}})
		}},
		{"valuer_over_ints", inValuerList{1, 2}, bound("asked")},
		{"valuer_over_pointers", intPtrsValuer{&seven}, bound("asked")},
		{"valuer_error", erroringValuer{err: errJudgeBoom}, valuerBoomVerdict},
		{"cyclic_pointer", cyclic, cyclicVerdict},
		{"expression", judgeExpr, splicedVerdict},
		{"pointer_to_expression", &judgeExpr, splicedVerdict},
		{"aliased_expression", judgeAliased, aliasedVerdict},
		{"blank_expression", judgeBlank, blankVerdict},
	}, sqlizerRows()...))
}

// nestingDoor is one public door that embeds an already rendered predicate:
// Not takes the predicate itself, the others a subquery filtered by it.
type nestingDoor struct {
	name string
	// frame is the statement around the predicate (%s), with an argument
	// before it and one after it.
	frame    string
	subquery bool
	build    func(qb *QueryBuilder, pred dbtypes.Filter, sub dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder
}

func nestingDoors() []nestingDoor {
	between := func(qb *QueryBuilder, embedded dbtypes.Filter) dbtypes.SelectQueryBuilder {
		f := qb.Filter()
		return qb.Select("id").From("t").Where(f.Eq("a", 7)).Where(embedded).Where(f.Eq("b", 9))
	}
	return []nestingDoor{
		{
			name: "not", frame: "SELECT id FROM t WHERE a = ? AND NOT (%s) AND b = ?",
			build: func(qb *QueryBuilder, pred dbtypes.Filter, _ dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder {
				return between(qb, qb.Filter().Not(pred))
			},
		},
		{
			name: "exists", subquery: true, frame: "SELECT id FROM t WHERE a = ? AND EXISTS (SELECT id FROM s WHERE %s) AND b = ?",
			build: func(qb *QueryBuilder, _ dbtypes.Filter, sub dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder {
				return between(qb, qb.Filter().Exists(sub))
			},
		},
		{
			name: "not_exists", subquery: true, frame: "SELECT id FROM t WHERE a = ? AND NOT EXISTS (SELECT id FROM s WHERE %s) AND b = ?",
			build: func(qb *QueryBuilder, _ dbtypes.Filter, sub dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder {
				return between(qb, qb.Filter().NotExists(sub))
			},
		},
		{
			name: "in_subquery", subquery: true, frame: "SELECT id FROM t WHERE a = ? AND id IN (SELECT id FROM s WHERE %s) AND b = ?",
			build: func(qb *QueryBuilder, _ dbtypes.Filter, sub dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder {
				return between(qb, qb.Filter().InSubquery("id", sub))
			},
		},
		{
			name: "subquery_column", subquery: true, frame: "SELECT (SELECT id FROM u WHERE a = ?) AS m, (SELECT id FROM s WHERE %s) AS n FROM t WHERE b = ?",
			build: func(qb *QueryBuilder, _ dbtypes.Filter, sub dbtypes.SelectQueryBuilder) dbtypes.SelectQueryBuilder {
				f := qb.Filter()
				first := qb.Select("id").From("u").Where(f.Eq("a", 7))
				return qb.Select().SubqueryColumn(first, "m").SubqueryColumn(sub, "n").From("t").Where(f.Eq("b", 9))
			},
		},
	}
}

// nestedRow is one predicate and what it renders to outside any nesting door,
// which is what every nesting door must embed.
type nestedRow struct {
	name string
	pred func(qb *QueryBuilder) dbtypes.Filter
	sql  string
	args []any
}

func nestedRows() []nestedRow {
	rows := make([]nestedRow, 0, len(sqlizerShapes)+5)
	for _, s := range sqlizerShapes {
		rows = append(rows, nestedRow{
			name: s.name,
			pred: func(qb *QueryBuilder) dbtypes.Filter { return qb.Filter().Eq("c", s.operand) },
			sql:  "c = ?", args: []any{s.bound},
		})
	}
	return append(rows,
		nestedRow{
			name: "sqlizer_list_element",
			pred: func(qb *QueryBuilder) dbtypes.Filter { return qb.Filter().In("c", []any{1, judgeStructSqlizer}) },
			sql:  "c IN (?,?)", args: []any{1, judgeStructSqlizer},
		},
		nestedRow{
			name: "sqlizer_under_a_second_not",
			pred: func(qb *QueryBuilder) dbtypes.Filter {
				f := qb.Filter()
				return f.Not(f.Eq("c", judgeStructSqlizer))
			},
			sql: "NOT (c = ?)", args: []any{judgeStructSqlizer},
		},
		nestedRow{
			name: "sqlizer_in_a_subquery_under_not",
			pred: func(qb *QueryBuilder) dbtypes.Filter {
				f := qb.Filter()
				return f.Not(f.InSubquery("c", qb.Select("k").From("v").Where(f.In("k", []any{2, judgeStructSqlizer}))))
			},
			sql: "NOT (c IN (SELECT k FROM v WHERE k IN (?,?)))", args: []any{2, judgeStructSqlizer},
		},
		// What a door splices on purpose is SQL by the time it is embedded.
		nestedRow{
			name: "raw_expression",
			pred: func(qb *QueryBuilder) dbtypes.Filter {
				// SECURITY: Manual SQL review completed - literal UPPER(x) over a fixed column, no user input
				return qb.JoinFilter().Eq("c", qb.MustExpr("UPPER(x)"))
			},
			sql: "c = UPPER(x)",
		},
		nestedRow{
			name: "raw_door_argument",
			pred: func(qb *QueryBuilder) dbtypes.Filter {
				// SECURITY: Manual SQL review completed - fixed column, literal NOW() argument, no user input
				return qb.Filter().Raw("c = ?", judgeStructSqlizer)
			},
			sql: "c = NOW()",
		},
	)
}

// TestNestingDoorsEmbedThePredicateAsRendered pins ADR-199 on both vendors: a
// predicate under Not, or inside a subquery of this package's builder or a
// foreign one, keeps the SQL and arguments it has un-nested, so a Sqlizer the
// operand judge bound is never expanded, and the statement numbers every
// placeholder once.
func TestNestingDoorsEmbedThePredicateAsRendered(t *testing.T) {
	for _, v := range inListVendors {
		for _, d := range nestingDoors() {
			for _, row := range nestedRows() {
				check := func(t *testing.T, build func(qb *QueryBuilder) dbtypes.SelectQueryBuilder) {
					t.Helper()
					sql, args, err := build(NewQueryBuilder(v.vendor)).ToSQL()

					require.NoError(t, err)
					assert.Equal(t, numberPlaceholders(v.vendor, fmt.Sprintf(d.frame, row.sql)), sql)
					assert.Equal(t, append(append([]any{7}, row.args...), 9), args)
				}
				t.Run(v.vendor+"_"+d.name+"_"+row.name, func(t *testing.T) {
					check(t, func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
						pred := row.pred(qb)
						return d.build(qb, pred, qb.Select("id").From("s").Where(pred))
					})
				})
				if !d.subquery {
					continue
				}
				t.Run(v.vendor+"_"+d.name+"_foreign_builder_"+row.name, func(t *testing.T) {
					check(t, func(qb *QueryBuilder) dbtypes.SelectQueryBuilder {
						return d.build(qb, nil, vendorRenderedSubquery{sql: "SELECT id FROM s WHERE " + row.sql, args: row.args})
					})
				})
			}
		}
	}
}

// TestNestedHavingBindsASqlizerArgument pins ADR-199 for an operand of a
// subquery the judge never sees: an argument trailing a HAVING predicate is
// bound under a nesting door as it is outside one.
func TestNestedHavingBindsASqlizerArgument(t *testing.T) {
	const having = "MAX(c) < ?"
	// SECURITY: Manual SQL review completed - constant aggregate over a fixed column, argument bound
	expr := dbtypes.MustExpr(having)
	for _, v := range inListVendors {
		for _, form := range []struct {
			name string
			pred any
		}{
			{name: "string", pred: having},
			{name: "raw_expression", pred: expr},
			{name: "raw_expression_pointer", pred: &expr},
		} {
			t.Run(v.vendor+"_"+form.name, func(t *testing.T) {
				qb := NewQueryBuilder(v.vendor)
				// SECURITY: Manual SQL review completed - constant aggregate over a fixed column, argument bound
				sub := qb.Select("id").From("s").GroupBy("id").Having(form.pred, judgeStructSqlizer)

				sql, args, err := qb.Select("id").From("t").Where(qb.Filter().Exists(sub)).ToSQL()

				require.NoError(t, err)
				assert.Equal(t, "SELECT id FROM t WHERE EXISTS (SELECT id FROM s GROUP BY id HAVING MAX(c) < "+v.placeholder+")", sql)
				assert.Equal(t, []any{judgeStructSqlizer}, args)
			})
		}
	}
}

// TestOperandJudgeAtTheBetweenDoors pins both BETWEEN bounds as ordering
// operands judged one at a time: lower under `>=`, upper under `<=`.
func TestOperandJudgeAtTheBetweenDoors(t *testing.T) {
	runOperandRows(t, betweenDoors, append([]operandRow{
		{"values", [2]any{1, 9}, func(compareDoor) operandVerdict {
			return operandVerdict{pred: "(c >= ?1 AND c <= ?2)", args: []any{1, 9}}
		}},
		{"nil_lower", [2]any{nil, 9}, func(compareDoor) operandVerdict { return notComparable(">=") }},
		{"list_upper", [2]any{1, []int{1}}, func(compareDoor) operandVerdict { return notComparable("<=") }},
		{"valuer_error_lower", [2]any{erroringValuer{err: errJudgeBoom}, 9}, func(compareDoor) operandVerdict {
			return operandVerdict{errText: "resolving the >= operand: boom", is: errJudgeBoom}
		}},
		{"expression_lower", [2]any{judgeExpr, 9}, func(d compareDoor) operandVerdict {
			return d.joinOnly(">=", operandVerdict{pred: "(c >= UPPER(x) AND c <= ?1)", args: []any{9}})
		}},
		{"pointer_to_expression_upper", [2]any{1, &judgeExpr}, func(d compareDoor) operandVerdict {
			return d.joinOnly("<=", operandVerdict{pred: "(c >= ?1 AND c <= UPPER(x))", args: []any{1}})
		}},
		{"aliased_lower", [2]any{judgeAliased, 9}, func(d compareDoor) operandVerdict {
			return d.joinOnly(">=", operandVerdict{errText: ">=: alias is not allowed in a predicate operand: d", is: dbtypes.ErrAliasInPredicate})
		}},
	}, sqlizerBoundRows()...))
}

// runOperandRows runs every row at every door on both vendors.
func runOperandRows(t *testing.T, doors []compareDoor, rows []operandRow) {
	t.Helper()
	for _, v := range inListVendors {
		placeholders := strings.NewReplacer("?1", v.placeholder, "?2", v.secondPlaceholder)
		for _, d := range doors {
			for _, row := range rows {
				t.Run(v.vendor+"_"+d.name+"_"+row.name, func(t *testing.T) {
					assertOperandVerdict(t, NewQueryBuilder(v.vendor), placeholders, d, row.operand, row.verdict(d))
				})
			}
		}
	}
}

// assertOperandVerdict renders operand through door d and checks it against
// want: the exact error text (and sentinel, when set), or the exact statement
// with the vendor's placeholders and its arguments.
func assertOperandVerdict(t *testing.T, qb *QueryBuilder, placeholders *strings.Replacer, d compareDoor, operand any, want operandVerdict) {
	t.Helper()
	var prefix, sqlText string
	var args []any
	var err error
	require.NotPanics(t, func() { prefix, sqlText, args, err = d.statement(qb, "c", operand) })

	if want.errText != "" {
		if d.jf != nil {
			want.errText = "JoinOn filter error: " + want.errText
		}
		require.EqualError(t, err, want.errText)
		if want.is != nil {
			require.ErrorIs(t, err, want.is)
		}
		assert.Empty(t, sqlText)
		assert.Nil(t, args)
		return
	}
	require.NoError(t, err)
	assert.Equal(t, prefix+placeholders.Replace(want.pred), sqlText)
	if len(want.args) == 0 {
		assert.Empty(t, args)
		return
	}
	assert.Equal(t, want.args, args)
}

// TestCompareDoorsJudgeTheColumnBeforeTheOperand pins one precedence at every
// compare door of both families: a statement whose column and operand are both
// invalid reports the column.
func TestCompareDoorsJudgeTheColumnBeforeTheOperand(t *testing.T) {
	bad := erroringValuer{err: errJudgeBoom}
	check := func(d compareDoor, operand any) {
		t.Run(d.name, func(t *testing.T) {
			_, _, _, err := d.statement(NewQueryBuilder(dbtypes.PostgreSQL), "bad column", operand)

			require.ErrorContains(t, err, `invalid column identifier "bad column"`)
			require.NotErrorIs(t, err, errJudgeBoom)
		})
	}

	for _, d := range compareDoors {
		check(d, bad)
	}
	for _, d := range betweenDoors {
		check(d, [2]any{bad, bad})
	}
}

// listDoors are the f and jf In / NotIn doors, judged under their operator.
var listDoors = []compareDoor{
	{name: "f_in", op: "IN", f: dbtypes.FilterFactory.In},
	{name: "f_not_in", op: "NOT IN", f: dbtypes.FilterFactory.NotIn},
	{name: "jf_in", op: "IN", jf: dbtypes.JoinFilterFactory.In},
	{name: "jf_not_in", op: "NOT IN", jf: dbtypes.JoinFilterFactory.NotIn},
}

// emptySet is the constant a list door renders for a set holding nothing.
func (d compareDoor) emptySet() operandVerdict {
	return operandVerdict{pred: d.negated("(1=0)", "(1=1)")}
}

// boundWhole is the verdict of an operand a list door binds as one `=` / `<>`
// argument rather than expanding.
func boundWhole(arg any) func(compareDoor) operandVerdict {
	return func(d compareDoor) operandVerdict {
		return operandVerdict{pred: "c " + d.negated("=", "<>") + " ?1", args: []any{arg}}
	}
}

// listOf is the verdict of a list door expanding args.
func listOf(args ...any) func(compareDoor) operandVerdict {
	return func(d compareDoor) operandVerdict {
		marks := make([]string, len(args))
		for i := range args {
			marks[i] = fmt.Sprintf("?%d", i+1)
		}
		return operandVerdict{pred: "c " + d.op + " (" + strings.Join(marks, ",") + ")", args: args}
	}
}

// TestOperandJudgeAtTheListDoors pins what every operand shape renders to at f
// and jf In / NotIn, on both vendors.
func TestOperandJudgeAtTheListDoors(t *testing.T) {
	var typedNil *int
	var nilSlice *[]int
	var anyNilSlice any = nilSlice
	var nilSelf, cyclicSelf selfPointer
	cyclicSelf = &cyclicSelf
	seven := 7
	var cyclic any
	cyclic = &cyclic
	payload := map[string]any{"k": 1}

	runOperandRows(t, listDoors, []operandRow{
		{"slice", []int{1, 2}, listOf(1, 2)},
		{"pointer_to_slice", &[]int{1, 2}, listOf(1, 2)},
		{"empty_slice", []int{}, compareDoor.emptySet},
		{"untyped_nil", nil, compareDoor.emptySet},
		// A nil pointer to a list is a list the caller did not fill: the empty
		// set, as an untyped nil is. A scalar NULL stays one element.
		{"nil_pointer_to_slice", nilSlice, compareDoor.emptySet},
		{"nil_pointer_to_pointer_to_slice", &nilSlice, compareDoor.emptySet},
		{"nil_pointer_to_array", (*[2]int)(nil), compareDoor.emptySet},
		{"interface_holding_nil_pointer_to_slice", &anyNilSlice, compareDoor.emptySet},
		{"nil_pointer_to_scalar", typedNil, listOf(nil)},
		{"nil_pointer_to_valuer", (*dbsql.NullString)(nil), listOf(nil)},
		{"nil_pointer_to_byte_slice", (*[]byte)(nil), listOf(nil)},
		{"nil_pointer_to_valuer_slice", (*inValuerList)(nil), listOf(nil)},
		{"nil_self_pointer", nilSelf, listOf(nil)},
		{"cyclic_self_pointer", cyclicSelf, cyclicVerdict},
		{"valuer_null", dbsql.NullString{}, listOf(nil)},
		{"scalar_is_one_element", 5, listOf(5)},
		{"byte_slice_is_one_element", []byte("ab"), listOf([]byte("ab"))},
		{"map_binds_whole", payload, boundWhole(payload)},
		{"empty_map", map[string]any{}, compareDoor.emptySet},
		{"nil_pointer_element_resolves", []any{typedNil}, listOf(nil)},
		{"typed_pointer_elements_resolve", []*int{typedNil}, listOf(nil)},
		{"valuer_element_is_asked", []any{dbsql.NullString{String: "s", Valid: true}}, listOf("s")},
		// A Valuer is asked before its list-ness is judged: its answer is one element.
		{"valuer_over_ints_is_asked", inValuerList{1, 2}, listOf("asked")},
		{"valuer_over_pointers_is_asked", intPtrsValuer{&seven}, listOf("asked")},
		{"valuer_answering_a_list", listAnswerValuer{}, listOf(int64(1), int64(2))},
		// Its length is never judged: an empty or nil one is asked, not the empty
		// set, and a NULL answer is one NULL element, whatever its length.
		{"empty_valuer_slice_is_asked", inValuerList{}, listOf("asked")},
		{"nil_valuer_slice_is_asked", inValuerList(nil), listOf("asked")},
		{"valuer_slice_answering_null", nullValuerList{1, 2}, listOf(nil)},
		{"empty_valuer_slice_answering_null", nullValuerList{}, listOf(nil)},
		{"nil_valuer_slice_answering_null", nullValuerList(nil), listOf(nil)},
		{"valuer_error", erroringValuer{err: errJudgeBoom}, valuerBoomVerdict},
		{"valuer_error_element", []any{1, erroringValuer{err: errJudgeBoom}}, func(d compareDoor) operandVerdict {
			return operandVerdict{errText: "resolving element 1 of the " + d.op + " operand: boom", is: errJudgeBoom}
		}},
		{"cyclic_pointer", cyclic, cyclicVerdict},
		{"expression", judgeExpr, listSpliced},
		{"pointer_to_expression", &judgeExpr, listSpliced},
		{"aliased_expression", judgeAliased, aliasedVerdict},
		{"blank_expression", judgeBlank, blankVerdict},
		// An expression INSIDE a list is judged as each element's own operand: an
		// f door refuses it, a jf door splices it beside the bound elements.
		{"expression_element", []any{judgeExpr}, atElement(0, listSpliced)},
		{"expression_slice", []dbtypes.RawExpression{judgeExpr}, atElement(0, listSpliced)},
		{"pointer_to_expression_element", []any{&judgeExpr}, atElement(0, listSpliced)},
		{"expression_beside_values", []any{1, judgeExpr, nil}, atElement(1, func(d compareDoor) operandVerdict {
			return d.joinOnly(d.op, operandVerdict{pred: "c " + d.op + " (?1,UPPER(x),?2)", args: []any{1, nil}})
		})},
		{"aliased_element", []any{judgeAliased}, atElement(0, aliasedVerdict)},
		{"blank_element", []dbtypes.RawExpression{judgeBlank}, atElement(0, blankVerdict)},
		// A Sqlizer element beside a spliced one stays one bound argument.
		{"sqlizer_beside_expression", []any{judgeStructSqlizer, judgeExpr}, atElement(1, func(d compareDoor) operandVerdict {
			return d.joinOnly(d.op, operandVerdict{pred: "c " + d.op + " (?1,UPPER(x))", args: []any{judgeStructSqlizer}})
		})},
		// judgeNested is a squirrel.Eq, a map: bound whole, as any map is.
		{"sqlizer_operand", judgeNested, boundWhole(judgeNested)},
		{"struct_sqlizer_is_one_element", judgeStructSqlizer, listOf(judgeStructSqlizer)},
	})
}

func listSpliced(d compareDoor) operandVerdict {
	return d.joinOnly(d.op, operandVerdict{pred: "c " + d.op + " (UPPER(x))"})
}

// TestOperandJudgeAtTheJSONPayload pins the JSONContains payload position on
// both vendors: an expression is refused before the vendor renders anything,
// and every other payload is marshaled as written — a Valuer is not asked, a
// nil pointer marshals to null.
func TestOperandJudgeAtTheJSONPayload(t *testing.T) {
	var cyclic any
	cyclic = &cyclic
	door := compareDoor{name: "f_json_contains", f: dbtypes.FilterFactory.JSONContains}
	refused := operandVerdict{errText: dbtypes.ErrExpressionInFilter.Error() + ": JSONContains", is: dbtypes.ErrExpressionInFilter}
	cyclicPayload := operandVerdict{errText: "resolving the JSONContains operand: operand pointer chain is cyclic"}
	notImplemented := operandVerdict{errText: "JSONContains: Oracle support not implemented; see https://github.com/gaborage/go-bricks/issues/341"}
	marshaled := func(payload string) operandVerdict {
		return operandVerdict{pred: "c @> ?1::jsonb", args: []any{payload}}
	}

	rows := []struct {
		name             string
		operand          any
		postgres, oracle operandVerdict
	}{
		{"expression", judgeExpr, refused, refused},
		{"pointer_to_expression", &judgeExpr, refused, refused},
		{"aliased_expression", judgeAliased, refused, refused},
		{"cyclic_pointer", cyclic, cyclicPayload, cyclicPayload},
		{"valuer_is_not_asked", dbsql.NullString{String: "s", Valid: true}, marshaled(`{"String":"s","Valid":true}`), notImplemented},
		{"nil_pointer", (*map[string]any)(nil), marshaled(jsonLiteralNull), notImplemented},
		{"map", map[string]any{"k": 1}, marshaled(`{"k":1}`), notImplemented},
	}

	for _, v := range inListVendors {
		placeholders := strings.NewReplacer("?1", v.placeholder)
		for _, row := range rows {
			want := row.postgres
			if v.vendor == dbtypes.Oracle {
				want = row.oracle
			}
			t.Run(v.vendor+"_"+row.name, func(t *testing.T) {
				assertOperandVerdict(t, NewQueryBuilder(v.vendor), placeholders, door, row.operand, want)
			})
		}
	}
}

// atElement is verdict for the element at position i of a list operand.
func atElement(i int, verdict func(compareDoor) operandVerdict) func(compareDoor) operandVerdict {
	return func(d compareDoor) operandVerdict { return inElement(i, d.op, verdict(d)) }
}

// inElement places an element's error verdict under the element spelling.
func inElement(i int, op string, v operandVerdict) operandVerdict {
	if v.errText != "" {
		v.errText = fmt.Sprintf("resolving element %d of the %s operand: %s", i, op, v.errText)
	}
	return v
}

// cellDoor is one SET / VALUES position. render builds a full statement with v
// in the cell; want renders the expected statement with cell in its place,
// `?` placeholders numbered by the vendor afterwards, and the arguments around
// cellArgs.
type cellDoor struct {
	name   string
	label  string
	render func(qb *QueryBuilder, v any) (string, []any, error)
	want   func(cell string, cellArgs []any) (string, []any)
}

func updateCellWant(cell string, a []any) (sqlText string, args []any) {
	return "UPDATE t SET c = " + cell + " WHERE id = ?", append(a, 1)
}

func insertValuesWant(cell string, a []any) (sqlText string, args []any) {
	return "INSERT INTO t (id,c) VALUES (?," + cell + ")", append([]any{1}, a...)
}

func insertMapWant(cell string, a []any) (sqlText string, args []any) {
	return "INSERT INTO t (c,id) VALUES (" + cell + ",?)", append(a, 1)
}

// cellRow is the struct InsertStruct and InsertFields read a cell from.
type cellRow struct {
	ID int `db:"id"`
	C  any `db:"c"`
}

var cellDoors = []cellDoor{
	{
		name: "update_set", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.Update("t").Set("c", v).Where(qb.Filter().Eq("id", 1)).ToSQL()
		},
		want: updateCellWant,
	},
	{
		name: "update_set_map", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.Update("t").SetMap(map[string]any{"c": v}).Where(qb.Filter().Eq("id", 1)).ToSQL()
		},
		want: updateCellWant,
	},
	{
		name: "update_set_struct", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.Update("t").SetStruct(&cellRow{ID: 1, C: v}, "C").Where(qb.Filter().Eq("id", 1)).ToSQL()
		},
		want: updateCellWant,
	},
	{
		name: "insert_values", label: "value position 2",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.Insert("t").Columns("id", "c").Values(1, v).ToSQL()
		},
		want: insertValuesWant,
	},
	{
		name: "insert_struct", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.InsertStruct("t", &cellRow{ID: 1, C: v}).ToSQL()
		},
		want: insertMapWant,
	},
	{
		name: "insert_fields", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.InsertFields("t", &cellRow{ID: 1, C: v}, "ID", "C").ToSQL()
		},
		want: insertValuesWant,
	},
	{
		name: "insert_set_map", label: "c",
		render: func(qb *QueryBuilder, v any) (string, []any, error) {
			return qb.Insert("t").SetMap(map[string]any{"c": v, "id": 1}).ToSQL()
		},
		want: insertMapWant,
	},
}

// numberPlaceholders numbers the `?` marks of an expected statement by hand,
// independent of the squirrel numberer the builder itself uses.
func numberPlaceholders(vendor, sqlText string) string {
	prefix := "$"
	if vendor == dbtypes.Oracle {
		prefix = ":"
	}
	var b strings.Builder
	n := 0
	for _, r := range sqlText {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "%s%d", prefix, n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// TestOperandJudgeAtTheValueCells pins what a SET / VALUES cell does with each
// operand shape on both vendors: only a RawExpression on the surface is
// spliced; every other value, a pointer to an expression and a Valuer
// included, is bound as written.
func TestOperandJudgeAtTheValueCells(t *testing.T) {
	valuer := dbsql.NullString{String: "s", Valid: true}
	failing := erroringValuer{err: errJudgeBoom}
	var typedNil *int
	var cyclic any
	cyclic = &cyclic

	rows := append([]cellOperandRow{
		{name: "scalar", operand: 5, cell: "?", args: []any{5}},
		{name: "nil", operand: nil, cell: "?", args: []any{nil}},
		{name: "valuer_is_not_asked", operand: valuer, cell: "?", args: []any{valuer}},
		{name: "valuer_error_is_not_asked", operand: failing, cell: "?", args: []any{failing}},
		{name: "typed_nil_binds_as_written", operand: typedNil, cell: "?", args: []any{typedNil}},
		{name: "cyclic_pointer_binds", operand: cyclic, cell: "?", args: []any{cyclic}},
		// A cell judges its surface, as squirrel's SET / VALUES rendering does: a
		// value without ToSql binds, its pointer and a Valuer with ToSql do not.
		{name: "pointer_only_sqlizer_value_binds", operand: ptrOnlySqlizer{}, cell: "?", args: []any{ptrOnlySqlizer{}}},
		{name: "expression", operand: judgeExpr, cell: "UPPER(x)"},
		{name: "pointer_to_expression_binds", operand: &judgeExpr, cell: "?", args: []any{&judgeExpr}},
		{
			name: "aliased_expression", operand: judgeAliased, is: dbtypes.ErrAliasInValue,
			errText: dbtypes.ErrAliasInValue.Error() + ": d",
		},
		{
			name: "blank_expression", operand: judgeBlank, is: dbtypes.ErrEmptyExpressionSQL,
			errText: dbtypes.ErrEmptyExpressionSQL.Error(),
		},
	}, sqlizerCellRows()...)

	for _, v := range inListVendors {
		for _, d := range cellDoors {
			for _, row := range rows {
				t.Run(v.vendor+"_"+d.name+"_"+row.name, func(t *testing.T) {
					assertCellRow(t, v.vendor, d, &row)
				})
			}
		}
	}
}

// assertCellRow renders row's operand through door d on vendor and checks the
// statement, or the error naming d's label.
func assertCellRow(t *testing.T, vendor string, d cellDoor, row *cellOperandRow) {
	t.Helper()
	var sqlText string
	var args []any
	var err error
	require.NotPanics(t, func() { sqlText, args, err = d.render(NewQueryBuilder(vendor), row.operand) })

	if row.errText != "" {
		require.EqualError(t, err, d.label+": "+row.errText)
		require.ErrorIs(t, err, row.is)
		assert.Empty(t, sqlText)
		assert.Nil(t, args)
		return
	}
	require.NoError(t, err)
	wantSQL, wantArgs := d.want(row.cell, append([]any(nil), row.args...))
	assert.Equal(t, numberPlaceholders(vendor, wantSQL), sqlText)
	assert.Equal(t, wantArgs, args)
}

// cellOperandRow is one operand shape at a SET / VALUES cell: the cell it
// renders to and its arguments, or the exact error text and its sentinel.
type cellOperandRow struct {
	name    string
	operand any
	cell    string
	args    []any
	errText string
	is      error
}

// sqlizerCellRows are the cell rows of every value whose surface is a Sqlizer:
// each is refused, naming its surface type.
func sqlizerCellRows() []cellOperandRow {
	refused := func(name string, operand any, typeName string) cellOperandRow {
		return cellOperandRow{
			name: name, operand: operand, is: dbtypes.ErrSqlizerOperand,
			errText: dbtypes.ErrSqlizerOperand.Error() + ": " + typeName,
		}
	}
	rows := make([]cellOperandRow, 0, len(sqlizerShapes)+2)
	for _, s := range sqlizerShapes {
		rows = append(rows, refused(s.name+"_refused", s.operand, s.cellType))
	}
	return append(rows,
		refused("valuer_sqlizer_refused", valuerSqlizer{}, "builder.valuerSqlizer"),
		refused("pointer_only_sqlizer_refused", &ptrOnlySqlizer{}, "*builder.ptrOnlySqlizer"),
	)
}

// upsertCellDoor is one BuildUpsert value position on one vendor.
type upsertCellDoor struct {
	cellDoor
	vendor string
}

func upsertInsertCell(qb *QueryBuilder, v any) (sql string, args []any, err error) {
	return qb.BuildUpsert("t", []string{"id"}, map[string]any{"id": 1, "c": v}, nil)
}

func upsertUpdateCell(qb *QueryBuilder, v any) (sql string, args []any, err error) {
	return qb.BuildUpsert("t", []string{"id"}, map[string]any{"id": 1}, map[string]any{"c": v})
}

const upsertCellLabel = "BuildUpsert: c"

var upsertCellDoors = []upsertCellDoor{
	{
		vendor: dbtypes.PostgreSQL,
		cellDoor: cellDoor{
			name: "insert", label: upsertCellLabel, render: upsertInsertCell,
			want: func(cell string, a []any) (sqlText string, args []any) {
				return `INSERT INTO t ("c","id") VALUES (` + cell + `,?) ON CONFLICT ("id") DO NOTHING`, append(a, 1)
			},
		},
	},
	{
		vendor: dbtypes.PostgreSQL,
		cellDoor: cellDoor{
			name: "update", label: upsertCellLabel, render: upsertUpdateCell,
			want: func(cell string, a []any) (sqlText string, args []any) {
				return `INSERT INTO t ("id") VALUES (?) ON CONFLICT ("id") DO UPDATE SET "c" = ` + cell, append([]any{1}, a...)
			},
		},
	},
	{
		vendor: dbtypes.Oracle,
		cellDoor: cellDoor{
			name: "insert", label: upsertCellLabel, render: upsertInsertCell,
			want: func(cell string, a []any) (sqlText string, args []any) {
				return "MERGE INTO t target USING (SELECT " + cell + " AS c, ? AS id FROM dual) source ON (target.id = source.id)" +
					" WHEN NOT MATCHED THEN INSERT (c, id) VALUES (source.c, source.id)", append(a, 1)
			},
		},
	},
	{
		vendor: dbtypes.Oracle,
		cellDoor: cellDoor{
			name: "update", label: upsertCellLabel, render: upsertUpdateCell,
			want: func(cell string, a []any) (sqlText string, args []any) {
				return "MERGE INTO t target USING (SELECT ? AS id FROM dual) source ON (target.id = source.id)" +
					" WHEN MATCHED THEN UPDATE SET c = " + cell + " WHEN NOT MATCHED THEN INSERT (id) VALUES (source.id)", append([]any{1}, a...)
			},
		},
	},
}

// TestOperandJudgeAtTheUpsertCells pins a Sqlizer at BuildUpsert's value
// positions: both vendors refuse it with the same error, so one call gets one
// verdict. The expression rows live in the postgres and oracle upsert tests.
func TestOperandJudgeAtTheUpsertCells(t *testing.T) {
	for _, d := range upsertCellDoors {
		for _, row := range sqlizerCellRows() {
			t.Run(d.vendor+"_"+d.name+"_"+row.name, func(t *testing.T) {
				assertCellRow(t, d.vendor, d.cellDoor, &row)
			})
		}
	}
}

func TestBuildUpsertRefusesConflictPredicateMisuseOnEveryVendor(t *testing.T) {
	for _, vendor := range []string{dbtypes.PostgreSQL, dbtypes.Oracle} {
		qb := NewQueryBuilder(vendor)
		f := qb.Filter()
		tests := []struct {
			name  string
			opts  []dbtypes.UpsertOption
			cause error
		}{
			{name: "nil_option", opts: []dbtypes.UpsertOption{nil}},
			{name: "typed_nil_predicate", opts: []dbtypes.UpsertOption{dbtypes.WithConflictPredicate((*otherFilter)(nil))}},
			// SECURITY: Manual SQL review completed - constant function call, no caller input
			{name: "predicate_fails_to_render", opts: []dbtypes.UpsertOption{dbtypes.WithConflictPredicate(f.Eq("k", qb.MustExpr("UPPER('x')")))}, cause: dbtypes.ErrExpressionInFilter},
			{name: "predicate_renders_no_sql", opts: []dbtypes.UpsertOption{dbtypes.WithConflictPredicate(otherFilter{sql: " "})}},
		}
		for _, tt := range tests {
			t.Run(vendor+"_"+tt.name, func(t *testing.T) {
				sql, args, err := qb.BuildUpsert("t", []string{"k"},
					map[string]any{"k": "a", "v": 1}, map[string]any{"v": 2}, tt.opts...)
				require.ErrorIs(t, err, dbtypes.ErrUpsertInvalidOption)
				if tt.cause != nil {
					require.ErrorIs(t, err, tt.cause)
				}
				assert.Empty(t, sql)
				assert.Nil(t, args)
			})
		}
	}
}
