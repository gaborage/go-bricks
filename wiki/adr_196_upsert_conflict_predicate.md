# ADR-196: An Upsert Conflict Target Can Carry a Predicate That Binds No Value

**Status:** Accepted
**Date:** 2026-12-20 (amended 2026-12-23, ADR-200)
**Breaking:** yes, for implementers only. `types.QueryBuilderInterface.BuildUpsert` gains a trailing `opts ...UpsertOption` parameter, so a type that implements it stops compiling until it adds the parameter (`[C76.5]`). Every existing call compiles unchanged and, without an option, renders byte-identical SQL and arguments on both vendors.
**Related:** [ADR-028](adr_028_pg_upsert_binds_update_values.md) (PostgreSQL upsert binds update values, vendor parity) · [ADR-071](adr_071_upsert_column_sets_name_each_column_once.md) (upsert column sets name each column once) · [ADR-082](adr_082_identifier_arguments_validated_at_every_door.md) (raw-SQL doors carry a review annotation)

> **Amended (2026-12-23, by [ADR-200](adr_200_nil_predicate_refused.md)):** an `And` or `Or` with no
> non-nil member is refused as a conflict predicate on both vendors, where PostgreSQL's build check
> passed an empty `And` as the constant `(1=1)`.

## Context

`BuildUpsert` named its conflict target by columns only, so it could not reach a partial unique
index such as `UNIQUE (k) WHERE k IS NOT NULL`: PostgreSQL infers the arbiter index from the
conflict target and answers `there is no unique or exclusion constraint matching the ON CONFLICT
specification` unless the target carries a predicate that implies the index's own. The only route
was the insert builder's `Suffix` with a hand-written `ON CONFLICT … WHERE …` and its raw-SQL
review annotation, which works on PostgreSQL only.

PostgreSQL proves that implication when it plans the statement. The framework runs on pgx, whose
default execution mode prepares and caches statements, so after a few executions a statement runs
on a generic plan, where a bound parameter's value is unknown. Triage ran the question on
PostgreSQL 18.7 with prepared statements against two partial unique indexes, on
`k WHERE k IS NOT NULL` and on `k WHERE status = 'active'`:

| Conflict-target predicate | Custom plan | Generic plan |
| --- | --- | --- |
| `k IS NOT NULL` (binds nothing) | works | works |
| `status = $3`, value `'active'` | works | fails |
| `status = $3`, value `'inactive'` | fails (no index matches) | fails |

Under the default `plan_cache_mode = auto`, the `status = $3` statement succeeded at first and
failed once PostgreSQL switched it to a generic plan. A predicate that binds a value therefore
passes its first executions on a connection and fails later in production, and only an execution
test under a generic plan shows it.

Oracle has no partial indexes. Its unique index stores no all-null key, and `BuildUpsert`'s
`MERGE` compares the conflict columns with `=`, which never matches a null. For a single conflict
column, a `NOT NULL` exclusion is therefore what Oracle already does. For a composite key it is
not: Oracle enforces uniqueness on a partly-null key, where a PostgreSQL partial index on
`a IS NOT NULL` would not.

## Decision

1. **A trailing variadic option.** `BuildUpsert(table, conflictColumns, insertColumns,
   updateColumns, opts ...UpsertOption)`. `types.WithConflictPredicate(f types.Filter)` is the
   one option. `UpsertOption` is a function over `types.UpsertOptions`; an implementation reads
   the set through `types.ResolveUpsertOptions(opts...)` and `UpsertOptions.ConflictPredicate()`.
   A new builder method was rejected because the predicate belongs to the same statement, and a
   changed signature because it breaks every caller where the variadic breaks only implementers.
   The new names live in `database/types` only: the `database` package re-exports none of the
   Filter types the option takes, so it does not re-export the option either.
2. **Only a predicate that binds no value.** The predicate is rendered when the statement is
   built. A predicate whose rendering carries an argument, an unescaped `?` that squirrel's
   placeholder pass would number (it would bind the statement's next value), or a `$N` naming one
   of the statement's own parameters (a literal included, as ADR-148's subquery guard; a `$` inside
   an identifier such as `col$1` is not one) is refused with
   `types.ErrUpsertConflictPredicateBindsValue` before anything runs. The `$N` scan is lexical,
   so it also refuses a quoted identifier holding one after a non-identifier character, such as
   `"price $1"`: it fails closed, and such a predicate takes the `Suffix` route. Accepted shapes include
   `Null`, `NotNull`, `And`/`Or`/`Not` of those, and an argument-free `Raw` (a `??` escape is
   allowed), which keeps its `// SECURITY:` annotation. An argument-free `Raw` that writes a
   constant inline binds nothing, so the generic-plan hazard does not reach it and it stays
   accepted; it is not advertised, and the docs keep a constant comparison on the `Suffix` route. PostgreSQL renders the predicate after the
   conflict columns, `ON CONFLICT (cols) WHERE <predicate> DO UPDATE …` or `… DO NOTHING`, with
   the Filter API's usual quoting, which leaves a valid column unquoted where the conflict target
   quotes it, so a mixed-case column is named in its quoted spelling (`` f.NotNull(`"ID"`) ``).
3. **Oracle accepts only the single-column null exclusion and renders nothing for it.** With
   exactly one conflict column, a builder `NotNull` on the column that conflict key names (by
   Oracle's identity rule, so `NotNull("k")` matches conflict column `K`) is accepted, and the
   statement is identical to the same call without the option. Every other predicate is refused
   with `types.ErrUpsertConflictPredicateUnsupported`, including `NotNull` on another column, any
   predicate beside a composite key, a `Raw` spelling of the same test, and a predicate written by
   another `Filter` implementation. Adding the predicate to the `MERGE` `ON` clause was rejected:
   it changes which rows match, not which index arbitrates.
4. **Misuse is an error.** A nil option, a nil predicate (a typed nil included, refused by
   `types.ResolveUpsertOptions` for every implementation), the predicate given twice, a predicate
   whose own rendering fails and one that renders no SQL are refused with
   `types.ErrUpsertInvalidOption`; a rendering failure also wraps its own error. Errors are
   returned from `BuildUpsert` and match with `errors.Is`. The refusal text the framework writes
   never carries an argument value; a wrapped rendering error keeps its original text, so a
   `driver.Valuer` error that quotes its input reaches the caller as written.

## Consequences

- A type that implements `QueryBuilderInterface` (a hand-written double, a decorator) must add
  the parameter. `testing/mocks.MockQueryBuilder` records each option as one more trailing
  argument, so a four-argument `On("BuildUpsert", …)` expectation still matches a call without
  options; matching an option needs `mock.MatchedBy`, since testify's `On` panics on a func.
- A partial index whose predicate compares to a constant (`WHERE status = 'active'`) stays on the
  insert builder's `Suffix`, with its review annotation. The Filter API binds every value, and
  rendering constants inline from it would give up its value parameterization.
- On PostgreSQL, a predicate that renders a constant, such as an empty `In` (`(1=0)`), passes the
  build check, by the maintainer's choice; Oracle refuses it (item 3). The
  server refuses it for a partial index on every execution ("no unique or exclusion constraint
  matching the ON CONFLICT specification", checked on PostgreSQL 18), and accepts it only for a
  full unique index, where the statement succeeds and does what it does without the predicate.
  The mistake is an error or has no effect, and never picks a wrong row, so the builder does not
  detect constants.
- The framework's own callers, the inbox stores, pass no option and are unchanged.

## References

- Issue [#2402](https://github.com/gaborage/go-bricks/issues/2402) and its triage comments.
- [migrations.md](migrations.md) `[C76.5]`.
- `database/types/upsert.go`, `database/internal/builder/helpers.go` (`judgeConflictPredicate`),
  `database/internal/builder/postgres.go`, `wiki/database.md#upsert-on-a-partial-unique-index`.
