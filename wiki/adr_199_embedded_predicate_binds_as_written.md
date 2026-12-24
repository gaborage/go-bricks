# ADR-199: An Embedded Predicate Keeps the Arguments It Rendered With

**Status:** Accepted
**Date:** 2026-12-23
**Breaking:** yes, silently (`[C76.7]`). A `squirrel.Sqlizer` operand the builder binds is now bound under `Not`, `Exists`, `NotExists`, `InSubquery` and `SubqueryColumn` too, where its SQL was spliced into the statement. No signature or configuration key moves, and a statement with no such operand renders byte-identical SQL and arguments.
**Related:** [ADR-178](adr_178_sqlizer_operand_refused_where_spliced.md) (which operands are spliced, bound or refused; extended here) · [ADR-148](adr_148_insubquery_placeholder_guard.md) (one placeholder pass numbers an embedded subquery) · [ADR-147](adr_147_predicate_alias_refusal.md) and [ADR-158](adr_158_unjudged_qb_comparators_deleted.md) (every comparison passes the operand judge)

## Context

ADR-178 settled what each value door does with a `squirrel.Sqlizer`: a `jf` compare door refuses
it, and the `f` doors, `In`/`NotIn` and list elements bind it as one argument. A `RawExpression`
is the only operand spliced.

That held only for a predicate placed directly in a statement. Four sites render a predicate or a
subquery first and embed the result: `Not`, `Exists`/`NotExists`, `InSubquery` and
`SubqueryColumn`. Each handed the rendered SQL and arguments to `squirrel.Expr(sql, args...)`,
which expands every argument that is itself a Sqlizer. The operand the judge had just bound was
spliced one level up, on both vendors:

| Call, with `now := squirrel.Expr("NOW()")` | Rendered (PostgreSQL) | Arguments |
| --- | --- | --- |
| `f.Eq("c", now)` | `c = $1` | `now` |
| `f.Not(f.Eq("c", now))` | `NOT (c = NOW())` | none |
| `f.Exists(sub)`, `sub` filtered by `f.Eq("c", now)` | `EXISTS (SELECT … WHERE c = NOW())` | none |

One operand meant two things depending on whether its predicate was nested, and the spliced SQL
had passed none of the `RawExpression` checks and carried no `// SECURITY:` annotation at its call
site.

## Decision

**A nested predicate renders exactly what it renders un-nested, inside its wrapper.** The four
sites embed through `boundSQL`, the type that already carries a spliced list's arguments: SQL plus
arguments bound as written, never expanded.

1. The operand judge stays the only place that decides whether an operand is spliced. Embedding
   decides nothing: `f.Not(f.Eq("c", now))` renders `NOT (c = $1)` with `now` as its argument.
2. What a door splices on purpose is SQL by the time it is embedded, so it is unchanged: a
   `RawExpression` at a `jf` door under `Not`, and a Sqlizer argument of `f.Raw`/`jf.Raw`, whose
   call site carries the annotation.
3. The statement's single placeholder pass still numbers the embedded arguments, and a subquery
   from another `SelectQueryBuilder` implementation is still refused when it renders `$N` or `:N`
   (ADR-148). Its arguments are bound as written too, and so are the arguments trailing a
   string or `RawExpression` `Having` in an embedded subquery, which an un-nested one already binds.

## Alternatives considered

- **Refuse a Sqlizer at the `f` doors, nested or not.** Rejected here. It reports the mistake at
  build time, but it reverses ADR-178's decision to leave the binding positions alone and changes
  calls this defect does not touch.
- **Refuse it only when nested.** Rejected. It keeps the property at fault: a predicate's meaning
  would still depend on where it is placed.

## Consequences

- **Breaking, silently:** `ToSQL()` returns no error for an affected statement. The driver
  receives a Go value it normally rejects, so the statement fails at execution, as its un-nested
  form already did. Remedy: replace the inner filter and keep its wrapper, with
  `f.Raw("c = NOW()")` or `jf.Eq("c", qb.MustExpr("NOW()"))`, each with its `// SECURITY:`
  annotation. An `f` door refuses a `RawExpression` with
  `ErrExpressionInFilter`, so wrapping the operand in `qb.Expr()` alone is not enough.
- On PostgreSQL, a `BuildUpsert` conflict predicate (ADR-196) that hides a Sqlizer under `Not` now
  counts as binding a value and is refused with `ErrUpsertConflictPredicateBindsValue`, as its un-nested
  form is.

## References

- `database/internal/builder/helpers.go`: `boundSQL`, `renderSubquery`, `judgeOperand`
- `database/internal/builder/filter.go`: `Not`, `buildExistsFilter`, `InSubquery`
- `database/internal/builder/query_builder.go`: `SubqueryColumn`
- See [migrations.md](migrations.md) `[C76.7]`.
