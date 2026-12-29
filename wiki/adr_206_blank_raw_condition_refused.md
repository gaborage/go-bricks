# ADR-206: A Blank Raw Condition Is Refused

**Status:** Accepted
**Date:** 2026-12-29
**Breaking:** yes, at `ToSQL()` (`[C77.6]`). `f.Raw`, `jf.Raw` and the string form of `Having` refuse a condition that is empty or only whitespace. No signature or configuration key moves, and a non-blank condition renders byte-identical SQL and arguments.
**Related:** [ADR-200](adr_200_nil_predicate_refused.md) (a nil predicate is refused at every door; its check looks at nil only) · [ADR-177](adr_177_having_accepts_closed_predicate_forms.md) (the forms `Having` accepts) · [ADR-082](adr_082_identifier_arguments_validated_at_every_door.md) (`RawExpression.Validate()` refuses a blank body)

## Context

The two `Raw` doors and `Having`'s string form handed their text to squirrel unchecked, the same on
PostgreSQL and Oracle:

| Call | Result |
| --- | --- |
| `Where(f.Raw(""))` on SELECT, UPDATE, DELETE | a bare `WHERE`, rejected by the database |
| `Where(f.Raw("", 5))` | the same, with the argument dropped |
| `f.Not(f.Raw(""))`, `JoinOn("orders", jf.Raw(""))` | `NOT ()`, a bare `ON` |
| `Having("")` | a bare `HAVING` |
| `f.And(f.Raw(""), f.Eq("a", 1))`, and `Or` | `(a = $1)`: the blank member is dropped |

The last row does not fail at all: a `DELETE` built that way ran with one condition fewer than its
caller wrote. A blank `RawExpression` body was already refused with `ErrEmptyExpressionSQL`.

## Decision

1. **A condition that is blank after trimming whitespace is refused**, with or without arguments,
   by `f.Raw`, `jf.Raw` and the string form of `Having`. Only blankness is judged: a non-blank
   condition is not trimmed.
2. **The error matches the existing `dbtypes.ErrEmptyExpressionSQL`**, the sentinel a blank
   `RawExpression` already answers with. One mistake, raw SQL text with nothing in it, has one
   sentinel at every door.
3. **The refusal is deferred and names the door, never an argument**:
   `Raw: expression SQL cannot be empty`. `Raw` returns a filter that carries it, so it surfaces from
   whatever holds the filter: `Where`, `Not`, `And` and `Or` beside a real member too, the JOIN
   doors, a subquery and `Having`. From `BuildUpsert`, a conflict predicate's error matches
   `ErrUpsertInvalidOption` as well.

## Alternatives considered

- **`ErrPredicateRequired`.** Rejected. ADR-200 documents it for a nil filter, which a caller may
  handle as "no condition was given". Here a condition was given, and its text is empty.
- **A new sentinel.** Rejected. It would split one mistake over two errors, by the door it came
  through.
- **Skip a blank member of `And`/`Or`, as an untyped nil is skipped.** Rejected. Nil is how a caller
  says "no condition"; a blank string is text that went missing.
- **Refuse a condition that holds only a comment.** Rejected. It renders no predicate either, but
  telling needs an SQL parser, and `RawExpression` does not judge its body beyond blankness.

## Consequences

- **Breaking:** a statement whose blank member was dropped, and so ran, now fails `ToSQL()`. One
  that rendered a bare clause fails earlier, before it reaches the database.
- A caller that passed a blank string for an optional condition passes a literal nil to `And`/`Or`
  instead, or does not call `Where`.
- The other raw doors that take text, an INSERT's `Prefix`, `Suffix` and `Options`, are unchanged:
  they hold no predicate.

## References

- `database/internal/builder/predicate_shells.go`: `admitRawSQL`, `rawPredicate`
- `database/internal/builder/query_builder.go`: `Having`
- `database/types/errors.go`: `ErrEmptyExpressionSQL`
- See [migrations.md](migrations.md) `[C77.6]`.
