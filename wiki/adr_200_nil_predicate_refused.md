# ADR-200: A Nil Predicate Is Refused at Every Door

**Status:** Accepted
**Date:** 2026-12-23
**Breaking:** yes, at `ToSQL()` (`[C76.8]`). `Where`, `Not` and the four JOIN doors refuse a nil filter, and `And`/`Or` refuse a call with no non-nil member. No signature or configuration key moves, and a statement built from non-nil filters renders byte-identical SQL and arguments.
**Amends:** [ADR-196](adr_196_upsert_conflict_predicate.md) (an empty `And` no longer passes the upsert conflict-predicate check)
**Related:** [ADR-177](adr_177_having_accepts_closed_predicate_forms.md) (`Having` refuses nil; extended here to the other predicate doors) · [ADR-199](adr_199_embedded_predicate_binds_as_written.md) (a nested predicate renders as it does un-nested) · [ADR-031](adr_031_query_builder_identifier_validation.md) (a violation is deferred to `ToSQL()`)

## Context

`Having` and `WithConflictPredicate` refuse a nil predicate. Every other door gave its own answer,
the same on PostgreSQL and Oracle:

| Call | Result |
| --- | --- |
| `qb.Select("id").From("users").Where(nil)` | `SELECT id FROM users`: the filter is dropped |
| `qb.Update("users").Set("a", 1).Where(nil)`, `qb.Delete("users").Where(nil)` | a bare `WHERE`, rejected by the database |
| `f.Not(nil)`, `JoinOn("orders", nil)` and its three siblings | a nil-pointer panic |
| `f.And()`, `f.And(nil)` | `(1=1)`: every row |
| `f.Or()`, `f.Or(nil)` | `(1=0)`: no row |
| `f.And(nil, f.Eq("a", 1))` | `(a = $1)`: the nil member is skipped |

A filter variable that no branch assigned, or a condition slice that stayed empty, therefore read
every row of a table with no error, or under `And()` updated or deleted every row.

## Decision

1. **One function, `admitPredicate`, judges a predicate before it enters a clause.** `Where` on
   SELECT, UPDATE and DELETE, `Not`, and `JoinOn`, `LeftJoinOn`, `RightJoinOn` and `InnerJoinOn`
   refuse a nil filter with the new sentinel `dbtypes.ErrPredicateRequired`. The four JOIN doors
   share one body.
2. **`And` and `Or`, of both families, skip a nil member beside a non-nil one and refuse a call
   with none**, whether it got no arguments or only nil ones. An optional condition can still be
   passed as is; an empty set of conditions is not a predicate.
3. **A typed-nil pointer is refused, never skipped**, as `Having` does, even beside a non-nil
   member of `And`/`Or`, where an untyped nil is skipped. It is a mistake in the caller, not an
   omitted condition.
4. **The refusal is deferred and names the door and the type**, never a value:
   `Where: a non-nil predicate is required: got <nil>`. A builder records it like any other first
   error. `Not`, `And` and `Or` return a filter that carries it, so it surfaces from the statement
   that holds the filter, however deeply nested, a subquery, `Having` and an upsert conflict
   predicate included.
5. **An empty `And` and an empty `Or` name different remedies**, because they meant opposite things.
   An empty `And` matched every row, so its message says to call `Where` only with at
   least one non-nil member; for a slice that holds no nil, that is
   `if len(filters) > 0 { q = q.Where(f.And(filters...)) }`. An empty `Or` matched no row,
   and dropping the `Where` would turn nothing into everything, so its message says to decide the
   empty case before building the query, usually by returning the empty result without querying.
   The `JoinFilter` family's messages speak of the JOIN instead: an empty `And` joined every row
   pair, and an empty `Or` joined none. Both say to decide the empty case before adding the JOIN,
   and name `CrossJoinOn` as the call that joins every pair.
6. **One sentinel answers a nil predicate at every door.** `Having` and `WithConflictPredicate`
   keep refusing one passed to them directly with `ErrUnsupportedHavingPredicate` and
   `ErrUpsertInvalidOption`, and the error now matches `ErrPredicateRequired` as well.
   Its text gains the suffix `: a non-nil predicate is required`, so only an exact-text match on it
   breaks.

## Alternatives considered

- **Drop a nil filter at every door.** Rejected. It turns a forgotten assignment into an
  unfiltered statement, on UPDATE and DELETE too.
- **Keep `(1=1)`/`(1=0)` for an empty `And`/`Or`.** Rejected. It is the mathematical identity, but
  `Where(f.And(conditions...))` with an empty slice is the same mistake as `Where(nil)`.
- **Refuse any nil member of `And`/`Or`.** Rejected. Skipping one keeps at least one condition in
  force, and callers use it to pass optional conditions.

## Consequences

- **Breaking:** a statement that ran unfiltered, or matched nothing, now fails `ToSQL()`. The
  caller decides: call `Where` only when there is a filter, settle an empty `Or` before the
  query is built, and settle an empty JOIN condition before the JOIN is added.
- An `Update` or `Delete` with no `Where` call is unchanged: omitting the call is how a caller
  says every row.
- A consumer's own pointer implementation whose methods tolerate a nil receiver is refused when
  nil. A nil of another kind (a func, map or slice type) is passed through and its own methods
  answer for it. Only `WithConflictPredicate` refuses those kinds, as before.
- ADR-196 let an empty `And` through the conflict-predicate check as a constant. It is now refused
  with `ErrUpsertInvalidOption`, wrapping `ErrPredicateRequired`; an empty `In` still passes.
- The framework's own callers pass fixed, non-nil filters and are unchanged.

## References

- `database/internal/builder/predicate_shells.go`: `admitPredicate`, `combineLogical`
- `database/internal/builder/query_builder.go`: `joinOn`, the three `Where` methods
- `database/internal/builder/filter.go`: `Not`
- `database/types/errors.go`: `ErrPredicateRequired`
- See [migrations.md](migrations.md) `[C76.8]`.
