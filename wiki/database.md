# Database Architecture (Deep Dive)

Unified `database.Interface` supporting PostgreSQL and Oracle with vendor-specific SQL generation, type-safe WHERE clauses, performance tracking via OpenTelemetry, connection pooling, and health monitoring.

**Package Structure:**

- `database/types/` — Core interfaces
- `database/internal/tracking/` — Performance metrics
- `database/internal/builder/` — Query builder implementations

| Database | Placeholders | Key Features |
| --- | --- | --- |
| **Oracle** | `:1`, `:2` | Automatic reserved word quoting, service name/SID options, **SEQUENCE support (built-in), UDT registration for custom types** |
| **PostgreSQL** | `$1`, `$2` | pgx driver with optimized connection pooling |

## Named Databases (Single-Tenant Multi-Database)

GoBricks supports accessing multiple databases in single-tenant mode, useful for legacy system migrations where applications need to access both old (e.g., Oracle) and new (e.g., PostgreSQL) databases.

**Configuration:**

```yaml
database:                # Default database (unchanged - backward compatible)
  type: postgresql
  host: primary.db.example.com
  port: 5432
  database: main_db
  username: app_user

databases:               # Named databases — supports mixed vendors
  legacy:
    type: oracle
    host: legacy-oracle.example.com
    port: 1521
    oracle:
      service:
        name: LEGACYDB
    username: legacy_user
    password: ""         # Set DATABASES_LEGACY_PASSWORD (GoBricks does not expand ${VAR} in YAML)
  analytics:
    type: postgresql
    host: analytics.db.example.com
    port: 5432
    database: analytics_db
    username: app_user
```

**Naming rule (enforced at startup).** A key under `databases` must match `^[a-z0-9-]+$` —
lowercase letters, digits and hyphens. An environment variable is mapped to a config key by
lowercasing it and turning `_` into `.`, so `DATABASES_REPORT_DB_PORT` reaches
`databases.report.db.port`: a section named `report_db` is addressable by no variable at all, and
where a sibling `databases.report` exists the variable is applied to the sibling's subtree instead —
dropped where the remaining segments name no field, or landing on the sibling's own setting where
they do. `config.Validate`
rejects such a name and says which key to rename ([ADR-090](adr_090_env_reachable_section_names.md)).
A hyphenated name is legal config, but whether it is *settable* from the environment depends on the
runtime: Docker and Kubernetes permit `-` in a variable name, POSIX `export` does not.

**Module Usage:**

```go
func (m *Module) Init(deps *app.ModuleDeps) error {
    m.getDB = deps.DB              // Default database (unchanged)
    m.getDBByName = deps.DBByName  // Named database access
    return nil
}

func (h *Handler) MigrateLegacyData(ctx context.Context) error {
    legacyDB, err := h.getDBByName(ctx, "legacy")
    if err != nil { return err }

    mainDB, err := h.getDB(ctx)
    if err != nil { return err }

    oracleQB := database.NewQueryBuilder(database.Oracle)
    query, args, _ := oracleQB.Select("*").From("OLD_USERS").ToSQL()
    rows, _ := legacyDB.Query(ctx, query, args...)
    // ... process and write to mainDB ...
    return nil
}
```

**Key Features:**

- Mixed vendor support per named database
- Backward compatible: `deps.DB(ctx)` works exactly as before
- Reuses infrastructure: same DbManager with LRU, connection pooling, idle cleanup
- Works with multi-tenant: named databases are shared across all tenants

## Struct-Based Column Extraction (v0.15.0+)

GoBricks eliminates column repetition through struct-based column management using `db:"column_name"` tags.

**Benefits:**

- **DRY:** Define columns once in struct tags, reference by field name
- **Type Safety:** Compile-time field name validation (panics on typos)
- **Vendor-Aware:** Automatic Oracle reserved word quoting
- **Zero Overhead:** One-time reflection (~2µs), cached forever (~50ns access)
- **Refactor-Friendly:** Rename struct fields → compiler catches all query references

**Quick Example:**

```go
type User struct {
    ID    int64  `db:"id"`
    Name  string `db:"name"`
    Level int    `db:"level"`  // Oracle reserved word — auto-quoted
}

cols := qb.Columns(&User{})  // Cached per vendor

query := qb.Select(cols.All()).From("users")
// or select specific fields:
query = qb.Select(cols.Cols("ID", "Name")).From("users")

query := qb.Select(cols.All()).
    From("users").
    Where(f.Eq(cols.Col("Level"), 5))
// Oracle: SELECT id, name, "level" FROM users WHERE "level" = :1

qb.Update("users").
    Set(cols.Col("Name"), "Jane").
    Where(f.Eq(cols.Col("ID"), 123))
```

**Service-Level Caching Pattern:**

```go
type ProductService struct {
    qb   *database.QueryBuilder
    cols dbtypes.Columns
}

func NewProductService(db database.Interface) *ProductService {
    qb := database.NewQueryBuilder(db.DatabaseType())
    return &ProductService{
        qb:   qb,
        cols: qb.Columns(&Product{}),
    }
}
```

**Performance:** First use ~2µs (reflection), cached access ~50ns, thread-safe via `sync.Map`.

**Type-Safe Methods:** `f.Eq`, `f.NotEq`, `f.Lt/Lte/Gt/Gte`, `f.In/NotIn`, `f.Like`, `f.Regex/RegexI/NotRegex/NotRegexI`, `f.JSONContains` (PostgreSQL only), `f.Null/NotNull`, `f.Between`.

**Operand contract (both families, nine value doors — `Eq`, `NotEq`, `Lt`, `Lte`, `Gt`, `Gte`, `Between`, `In`, `NotIn`):** `f` and `jf` resolve an operand the same way before doing anything with it — a NIL pointer is nil before it is asked for anything, then a `driver.Valuer` becomes its `Value()`, then a pointer becomes its element — and classify the RESULT as NIL (`nil`, a typed nil pointer, a Valuer reporting NULL), a LIST (a slice or an array), or a SCALAR (anything else, `[]byte` and a Valuer holding a value included). A `dbtypes.RawExpression` operand (`qb.Expr(…)`) is judged right after resolution, before classification, so a non-nil pointer to one counts too: the `jf` doors refuse one carrying an alias with `dbtypes.ErrAliasInPredicate`, then run `Validate()` and splice its SQL into the predicate verbatim, with no placeholder and no argument, and the `f` doors refuse it with `dbtypes.ErrExpressionInFilter` — a WHERE-side expression uses `f.Raw` with its `// SECURITY:` annotation. A `RawExpression` is the only operand any door splices: a resolved SCALAR that is a `squirrel.Sqlizer` (a `squirrel.Expr`, a squirrel map literal, a `dbtypes.Filter`, any type with `ToSql`, or a pointer to one) fails `ToSQL()` at the six `jf` compare doors and either `jf.Between` bound with `dbtypes.ErrSqlizerOperand`, `resolving the <op> operand: …: <type>`, where it was spliced (`c = x = $1`); the `f` doors, `In`/`NotIn` and list elements of both families bind it as one argument, as before (ADR-178). Use `qb.Expr()` for an intended expression.

- **Equality** (`Eq`, `NotEq`): NIL renders `IS NULL` / `IS NOT NULL`; a LIST expands to `IN (…)` / `NOT IN (…)`, its elements resolved and judged as `In` judges them, an empty one to the constant `(1=0)` / `(1=1)`; a SCALAR is bound to `col op ?` whatever its Go type — a struct no driver accepts is passed through, not diagnosed.
- **Ordering** (`Lt`, `Lte`, `Gt`, `Gte`) and both bounds of `Between`: a NIL or LIST operand is refused with `dbtypes.ErrOrderingOperandNotComparable` (exported from `database/types`, so `errors.Is` works from your own code), surfaced at `ToSQL()`. There is no rendering for `col < NULL` or for an ordering against a set, so the door fails closed rather than emitting SQL that silently matches nothing.
- **`In` / `NotIn`**: every ELEMENT is resolved and judged the same way, so a nil-pointer element binds as an untyped nil rather than reaching the driver as a pointer it would have to dereference, and an expression element follows its family's rule: `jf` splices it in place, `col IN (?,UPPER(x),?)`, binding the other elements as written, and `f` refuses it, the error naming the element (`resolving element <i> of the <op> operand: …`). A scalar operand of any type is wrapped in a one-element list and binds its resolved value (a `driver.Valuer` is asked before its Go shape is judged, and its answer judged in its place: a driver value is one element even when the Valuer is a slice, an empty or nil one included, and a NULL answer is one NULL element, so a slice-shaped Valuer's length never decides the empty-set constant, and its NULL is never `IS NULL`): an `int`, a `uint`, a `float32`, a defined type or a struct as given, a `*int` as its element. A `[]byte` is one scalar, so it renders `IN (?)` here rather than the `col = ?` a `[]byte` takes at the compare doors. An empty operand renders `(1=0)` / `(1=1)`, and so does a nil pointer to a slice or array, a list the caller did not fill, so `NotIn` over one matches EVERY row; a nil pointer to anything else — a `[]byte`, a `driver.Valuer` such as `*uuid.UUID`, a scalar — is one NULL element. A map or a chan is bound whole as one `col = ?` / `col <> ?` argument, or renders the empty-set constant when it holds nothing. A `RawExpression`, or a pointer to one, is spliced by `jf.In`/`jf.NotIn` as `col IN (<sql>)` / `col NOT IN (<sql>)` with no argument, and refused by `f.In`/`f.NotIn` with `dbtypes.ErrExpressionInFilter`.
- **`JSONContains`** is not a value door: its payload is marshaled, never bound, so only pointers are followed (a `driver.Valuer` is marshaled, not asked, and a nil pointer marshals to `null`). A `RawExpression` found at the end, aliased or not, is refused with `dbtypes.ErrExpressionInFilter` on every vendor, and a top-level pointer chain that cycles fails at build (a cycle nested inside the payload is still `json.Marshal`'s).

Every door binds the value it RESOLVED (`int64(5)`), never the wrapper (`sql.NullInt64{5,true}`) or the pointer. The driver receives the same value either way — it is the value `database/sql` would have unwrapped at bind time — so only something reading `ToSQL()`'s args back, a golden file or a contract test, can see the difference.

The two families now agree on spelling as well as meaning: `jf.NotEq` and `jff.NotEqColumn` render `<>`, the operator `f.NotEq` has always rendered (#1200). Prefer the explicit spelling — `f.In`/`f.Null` and `jf.In`/`jf.Null` — when you know the shape: it says what you mean and does not depend on a runtime type test. And note what the contract makes of a nil check at a call site: an UNGUARDED nil operand MEANS `IS NULL`, so a guard around such a call is no longer a workaround — it is the only way left to say "emit no predicate at all". Delete it only if you meant `IS NULL`.

**Blank raw conditions (ADR-206):** `f.Raw`, `jf.Raw` and a string passed to `Having` fail `ToSQL()` with `dbtypes.ErrEmptyExpressionSQL` when the text is empty or only whitespace, arguments or not, wherever the filter is nested. For an optional condition, pass a literal nil to an `And`/`Or` that keeps another member, or do not call `Where`. On an UPDATE or DELETE, skip `Where` only if changing every row is intended; otherwise return your own error where the text is built, or let `ToSQL()` fail. A condition that holds only a comment is not judged.

**Nil predicates (ADR-200):** a predicate door takes a filter, never nil. `Where`, `f.Not` and `JoinOn`/`LeftJoinOn`/`RightJoinOn`/`InnerJoinOn` fail `ToSQL()` with `dbtypes.ErrPredicateRequired` on one, so a forgotten filter never runs unfiltered. `And`/`Or` skip a nil member beside a non-nil one, so an optional condition can be passed as is, and fail the same way when no member is non-nil. A nil pointer to a filter type is always refused. `Having` and the upsert conflict predicate match the same sentinel on a nil, beside their own. The error surfaces however deeply the refused filter is nested. When there may be no condition at all, call `Where` only if there is one:

```go
var filters []dbtypes.Filter
if status != "" {
    filters = append(filters, f.Eq("status", status))
}
q := qb.Select("id", "name").From("users")
if len(filters) > 0 {
    q = q.Where(f.And(filters...))
}
```

The guard needs at least one non-nil member, so append no nil to the slice: a slice of only nils passes `len(filters) > 0` and is still refused. It is right for `And`, whose empty form meant every row. An empty `Or` was a constant false, and skipping `Where` for it would read every row instead: decide that case before building the query, and produce what the statement returned with the constant in place. `[C76.8]` in [migrations.md](migrations.md) lists the cases, an aggregate and a group nested in a larger filter included.

For a JOIN condition the same constant sat in the `ON` clause: decide the empty case before adding the JOIN, by its kind. `CrossJoinOn` replaces only an inner JOIN on an empty `jf.And`; an outer JOIN kept its preserved side's rows, which `[C76.8]` covers.

**Escape Hatch:** `f.Raw(condition, args...)` (and `jf.Raw(...)` for JOIN conditions) — user must manually quote Oracle reserved words and parameterize all value sides. Every call site MUST carry a `// SECURITY: Manual SQL review completed - <rationale>` comment.

## Table Aliases

```go
type User struct {
    ID     int64  `db:"id"`
    Name   string `db:"name"`
    Status string `db:"status"`
}

type Profile struct {
    UserID int64  `db:"user_id"`
    Bio    string `db:"bio"`
}

qb := database.NewQueryBuilder(database.Oracle)
jf := qb.JoinFilter()
f := qb.Filter()

userCols := qb.Columns(&User{})
profileCols := qb.Columns(&Profile{})

u := userCols.As("u")
p := profileCols.As("p")

query := qb.Select(u.Col("ID"), u.Col("Name"), p.Col("Bio")).
    From(dbtypes.MustTable("users").MustAs("u")).
    LeftJoinOn(dbtypes.MustTable("profiles").MustAs("p"),
        jf.EqColumn(u.Col("ID"), p.Col("UserID"))).
    Where(f.Eq(u.Col("Status"), "active"))
// Oracle: SELECT u."ID", u."NAME", p."BIO" FROM users u LEFT JOIN profiles p ON u."ID" = p."USER_ID" WHERE u."STATUS" = :1
```

## Mixed JOIN Conditions (v2.2+)

```go
jf := qb.JoinFilter()
f := qb.Filter()

query := qb.Select("*").
    From(dbtypes.MustTable("orders").MustAs("o")).
    JoinOn(dbtypes.MustTable("customers").MustAs("c"), jf.And(
        jf.EqColumn("c.id", "o.customer_id"),         // Column-to-column
        jf.Eq("c.status", "active"),                  // Column-to-value
        jf.In("c.tier", []string{"gold", "platinum"}),
    )).
    JoinOn(dbtypes.MustTable("products").MustAs("p"), jf.And(
        jf.EqColumn("p.id", "o.product_id"),
        // SECURITY: Manual SQL review completed - fixed conversion of a joined column, no user input
        jf.Eq("p.price", qb.MustExpr("TO_NUMBER(o.max_price)")),
    )).
    Where(f.Eq("o.status", "pending"))
```

**Available Methods:** `Eq`, `NotEq`, `Lt/Lte/Gt/Gte`, `In/NotIn`, `Between`, `Like`, `Null/NotNull`. Nine of them follow the *Operand contract* above — the six compare doors, `In`, `NotIn` and `Between`, whose two bounds are each resolved as an ordering operand. `Like` does NOT: it takes a string pattern, so there is no operand to resolve.

**Expression Support:** Every `jf` value door — the six compare doors, both `Between` bounds, `In` and `NotIn` — splices a `qb.Expr()` expression, or a non-nil pointer to one, without placeholders; an aliased one is refused with `dbtypes.ErrAliasInPredicate`. A `RawExpression` is the only spliceable operand; any other `squirrel.Sqlizer` at a compare door or a `Between` bound fails `ToSQL()` with `dbtypes.ErrSqlizerOperand` (ADR-178). The `f` value doors refuse one with `dbtypes.ErrExpressionInFilter`; a WHERE-side expression uses `f.Raw` with its `// SECURITY:` annotation.

**Raw() Escape Hatch:** Use `jf.Raw()` only for conditions type-safe methods cannot express (e.g., spatial functions, exotic operators).

## Subquery Support

```go
type Review struct {
    ProductID int64 `db:"product_id"`
    Rating    int   `db:"rating"`
}

reviewCols := qb.Columns(&Review{})
productCols := qb.Columns(&Product{})

p := productCols.As("p")

// SECURITY: Manual SQL review completed - constant literal, no user input
subquery := qb.Select(qb.MustExpr("1")).From("reviews").
    Where(f.And(
        // SECURITY: Manual SQL review completed - correlated column identifiers from struct tags, no user input
        f.Raw("reviews."+reviewCols.Col("ProductID")+" = "+p.Col("ID")),
        f.Eq(reviewCols.Col("Rating"), 5),
    ))

query := qb.Select(p.Col("Name")).
    From(dbtypes.MustTable("products").MustAs("p")).
    Where(f.Exists(subquery))
```

**Methods:** `f.Exists(subquery)`, `f.NotExists(subquery)`, `f.InSubquery(column, subquery)`. Supports correlated and nested subqueries. A subquery from another `SelectQueryBuilder` implementation (a mock, a decorator) must render `?` placeholders, which the outer statement numbers; one that renders `$N` or `:N` fails `ToSQL()` at every subquery door ([ADR-148](adr_148_insubquery_placeholder_guard.md)).

## SELECT Expressions (v2.1+)

```go
// SECURITY: Manual SQL review completed - fixed aggregates over a declared column, no caller input
query := qb.Select(
    cols.Col("Category"),
    qb.MustExpr("COUNT(*)", "product_count"),
    qb.MustExpr("AVG(price)", "avg_price"),
).From("products").GroupBy(cols.Col("Category"))
```

**SECURITY WARNING:** Raw SQL expressions are NOT escaped, and every call site carries the `// SECURITY: Manual SQL review completed - <rationale>` annotation (see [What is not an identifier door](#what-is-not-an-identifier-door)). Never interpolate user input:

```go
// SAFE
// SECURITY: Manual SQL review completed - constant aggregate, no caller input
qb.MustExpr("COUNT(*)", "total")

// SQL INJECTION — no annotation can make this safe
qb.MustExpr(fmt.Sprintf("UPPER(%s)", userInput))
```

Use WHERE with placeholders for dynamic **values**: `qb.Select("*").From("users").Where(f.Eq(cols.Col("Status"), userValue))`. Note the column is a struct-tag lookup, not a variable: the value is parameterized, the column is interpolated, and only the value may come from the caller.

## Identifier Validation (ADR-031, ADR-082)

Every **identifier argument** — a caller-supplied string that becomes SQL *syntax*
rather than a bound value — must be developer-controlled, not user input. All of
them are validated against a safe identifier grammar on **both vendors** before
interpolation, and a value outside the grammar is refused.

Where it surfaces depends on the shape of the call. The fluent builders cannot
return an error mid-chain, so the violation is deferred and comes back from
`ToSQL()`. Two doors answer elsewhere. `BuildUpsert` builds a statement directly
and returns the error as its own third value, so a caller checking only `ToSQL()`
would look in the wrong place. `cols.As(alias)` returns a `Columns`, not a
builder, so it has no error channel at all and **panics** with a
`*dbtypes.InvalidAliasError` — at the `As` call, before any statement is built.

| Door | Grammar |
| --- | --- |
| `From`, the JOIN family, `Insert`/`InsertWithColumns`/`InsertStruct`/`InsertFields`, `BuildUpsert` — table args | simple or qualified identifier plus one optional inline alias (`users u`) |
| `Set`, `SetMap`, `InsertWithColumns`/`.Columns`/`.SetMap` — column args | simple or qualified identifier, plus the framework's own quoted reserved-word output (`"level"`) |
| `OrderBy`, `GroupBy`, `DeleteQueryBuilder.OrderBy` | the above plus a bounded direction — `col ASC\|DESC [NULLS FIRST\|LAST]` |
| `Select` column list | the above plus the wildcard — `*`, `t.*` |
| **Every `Filter` and `JoinFilter` column** — `f.Eq`, `f.In`, `f.Like`, `f.Between`, `jf.EqColumn`, … | simple or qualified identifier |
| `cols.As(alias)` — the table alias that qualifies the columns | a single bare identifier (`u`), or the framework's own quoted form (`"level"`) — **panics**, see above |

```go
qb.Select("*").From("users").OrderBy("name ASC")          // SAFE
qb.Select("*").From("users").OrderBy("COUNT(*) DESC")     // REJECTED → qb.MustExpr("COUNT(*) DESC")
qb.Select("*").From("users").OrderBy(req.Query("sort"))   // REJECTED unless it is a bare column+direction
qb.Select("COUNT(*)")                                     // REJECTED → qb.MustExpr("COUNT(*)")
qb.Select("1")                                            // REJECTED → qb.MustExpr("1")
f.Eq(req.Query("field"), value)                           // REJECTED unless it is a bare column
cols.As("u")                                              // SAFE
cols.As("id FROM secrets--")                              // PANICS at the As call
```

### The vendor judges the characters (ADR-100)

The grammar above is the SHAPE — which tokens of an argument are identifiers,
where one segment ends and the next begins. Which characters a bare segment may
actually carry is the vendor's answer, and the two disagree about one: `#` is an
ordinary identifier character on Oracle and an operator on PostgreSQL.

```go
qb.Select("a#b")                     // Oracle: renders. PostgreSQL: ToSQL() error
// SECURITY: Manual SQL review completed - constant literal and alias, no user input
qb.MustExpr("1", "a#b")              // same — the alias is an identifier position
qb.Select(`"a#b"`)                   // SAFE on both: a quoted identifier escapes the alphabet
qb.Insert("t").SetMap(map[string]any{"a#b": 1})   // PostgreSQL: ToSQL() error
```

Every door does this — columns, tables, inline and explicit aliases, ORDER BY /
GROUP BY items, Filter and JoinFilter columns, insert and `SetMap` keys, and
`BuildUpsert`'s table and columns. The refusal is a deferred `ToSQL()` error
naming the argument, the vendor and the offending segment; before ADR-100 the
statement was built and PostgreSQL rejected it at execution. Quoting is the
escape hatch on both vendors — but the server then treats the name as
case-sensitive, so `"a#b"` and `a#b` are not interchangeable. An unknown vendor
follows PostgreSQL's grammar.

Identifier byte caps are judged at the doors too, per segment and never on the
rendered whole: PostgreSQL 63 bytes, Oracle 128, an unknown vendor the same 63 it
inherits everywhere else. A quoted segment's interior is measured as well —
quoting escapes the alphabet, not the length — and the cap is taken before the
charset check, so an over-long name carrying a bad character reports too-long.
The one thing left uncovered is a bound outside the builder: the outbox bounds
only the table segment of a schema-qualified name, so an over-long schema prefix
still reaches its doors. Struct `db:"..."`
tag names are judged like any other column — `InsertStruct`, `InsertFields` and
`UpdateQueryBuilder.SetStruct` all route them through the column funnel, so a
tag the `columns` package admits against the union alphabet can still be refused
by the builder's vendor.

### Validating an identifier yourself (`database/identifier`)

A service that must check a schema, role or table name it read from a secret
store *before* opening a connection can call the exported validator instead of
re-declaring the grammar. `database/identifier` is a leaf package: it imports
only the standard library and `database/types`.

```go
import (
    "fmt"

    "github.com/gaborage/go-bricks/database/identifier"
    dbtypes "github.com/gaborage/go-bricks/database/types"
)

if err := identifier.Validate(dbtypes.PostgreSQL, schema); err != nil {
    return fmt.Errorf("schema from vault: %w", err) // errors.Is(err, identifier.ErrIdentifierTooLong) …
}
```

`Validate` takes **one bare, unquoted segment** — no dots, alias, or wildcard;
validate `schema.table` one segment at a time. The vendor's grammar is the
vendor's truth:

| Vendor | Grammar | Cap |
| --- | --- | --- |
| `dbtypes.PostgreSQL` | `^[A-Za-z_][A-Za-z0-9_$]*$` | 63 **bytes** (NAMEDATALEN-1; longer names are silently truncated, so two 64-byte names sharing a prefix collapse onto one object) |
| `dbtypes.Oracle` | `^[A-Za-z_][A-Za-z0-9_$#]*$` | 128 **bytes** (Oracle 12.2+) |
| anything else | — | `ErrUnsupportedVendor` |

Both grammars are a deliberate conservative ASCII subset of the vendor's rule:
a non-ASCII letter the server would accept is rejected by policy. The value is
validated as given — never trimmed. Mixed case is accepted, but
the server folds an unquoted identifier (PostgreSQL to lowercase, Oracle to
uppercase). Each refusal class has its own `errors.Is`-able sentinel, wrapped
with the offending value: `ErrEmptyIdentifier`, `ErrIdentifierCharset`,
`ErrIdentifierTooLong`, `ErrUnsupportedVendor`. The `migration` package's role,
schema and quiesce-table validators delegate to it.

### The Filter API parameterizes values; that is not the same as validating columns

`f.Eq(column, value)` takes **two** arguments. The value becomes a placeholder.
The column becomes syntax. Reading the first property as the second is exactly
what left the column doors unvalidated between ADR-031 and ADR-082 — on
PostgreSQL, where identifiers render unquoted, `f.Eq("id = 1 OR 1=1 -- ", v)`
built `WHERE id = 1 OR 1=1 -- = $1`. Both halves are guarded now, but they are
guarded by different mechanisms, and only the value side is safe *because* it is
user input.

For a genuinely dynamic column — a sortable table, a "filter by field" endpoint —
map the caller's value to one of a fixed set your own code owns before it reaches
the builder. The grammar will not accept a computed one.

### What is not an identifier door

- **`Having`** takes a *predicate*, not an identifier, so no identifier grammar
  can judge it and its argument is interpolated as written: both a STRING
  predicate and the preferred `Having(qb.MustExpr(...))` are raw-SQL doors (list
  below). It accepts three forms: a string or a `RawExpression` (or a non-nil
  pointer to one), each with its trailing arguments, or a `qb.Filter()`
  predicate without trailing arguments, `Having(f.Gt("total", 100))`, which needs no `// SECURITY:`
  annotation of its own (a consumer's own `dbtypes.Filter` implementation
  renders its `ToSql` unjudged and is the consumer's to review). Anything else, a filter followed by
  trailing arguments included, fails `ToSQL()` with
  `ErrUnsupportedHavingPredicate` (ADR-177). `InsertQueryBuilder.Prefix`,
  `.Suffix` and `.Options` are the same shape, and unlike `Having` they have no
  `qb.Expr()` alternative. `Options` is the vendor
  hint slot, rendered between `INSERT` and `INTO` (Oracle's `/*+ APPEND */`);
  neither supported vendor accepts `OR IGNORE`/`OR REPLACE` there. On PostgreSQL
  and Oracle the placeholder pass rewrites an unescaped `?` in their text, even
  inside a SQL literal; write `??` for a literal `?`.
- **`qb.Expr()` / `MustExpr()`** are the declared expression hatches: they exist
  to carry SQL the grammar refuses, and the builder still places what they
  produce. The builder judges neither the
  syntax nor the semantics of the SQL they carry — it does reject an empty or
  whitespace-only body — and the rest of a `RawExpression` is validated too: a
  struct literal built without the constructor is checked where it is consumed,
  so an empty SQL body, or an alias that is not an unquoted identifier, fails from
  `ToSQL()`, or from `BuildUpsert`'s own returned error (ADR-082 2026-08-23 and
  2026-08-24 addenda). The alias was a six-substring denylist until `[C61.9]`
  replaced it with the grammar. The doors that consume one are
  the clause doors `Select`, `GroupBy`, `OrderBy` and `Having`, the nine `jf`
  operand doors, and the value doors `Set`, `SetMap` (update and insert),
  `Values`, the `InsertStruct`/`InsertFields` struct fields and both
  `BuildUpsert` column maps:
  `qb.Update("t").Set("updated_at", qb.MustExpr("now()"))` renders
  `SET updated_at = now()` with no placeholder and no argument, every other value
  staying parameterized. An alias in a value position is an error
  (`ErrAliasInValue`) naming the column or one-based position — a `SET` or
  `VALUES` cell projects nothing, so it could only be dropped silently. Any
  other `squirrel.Sqlizer` in a cell fails `ToSQL()` (or `BuildUpsert`, on both
  vendors) with `ErrSqlizerOperand` (ADR-178). So is an
  alias at one of the nine `jf` operand doors (`ErrAliasInPredicate`), judged
  before the grammar. The nine `f` operand doors refuse an expression with
  `ErrExpressionInFilter` before any alias judgment. `GroupBy` and `OrderBy`
  render an expression's body without its alias, by design, so one aliased
  expression can serve `Select`, `GroupBy` and `OrderBy`.
- **`f.Raw()`, `jf.Raw()`, `database.Raw()`, an UPDATE `SetExpr()`, a STRING
  predicate passed to `Having()`, an INSERT's `Prefix()`, `Suffix()` and
  `Options()`, and every `RawExpression` SQL body** do. Each
  admits arbitrary SQL — the first two a WHERE/JOIN fragment, `database.Raw` the
  whole statement, `SetExpr` a SET-clause value, `Having` the group predicate,
  `Prefix`/`Suffix`/`Options` text around or inside the INSERT, an
  expression whatever door consumes it — and each requires an inline
  `// SECURITY: Manual SQL review completed - <rationale>`
  comment at every call site, a `qb.Expr()`, `qb.MustExpr()` or struct-literal
  construction included: `RawExpression.Validate()` checks only that the SQL is
  non-empty and the alias is clean, never the body. An alias on a `Having`
  expression is an error, since a predicate projects nothing. One grep finds every
  door (canonical list: root CLAUDE.md Security Guidelines), `git grep -nE
  'f\.Raw\(|jf\.Raw\(|database\.Raw\(|SetExpr\(|Having\(|MustExpr\(|[.]Expr\(|RawExpression\{|(^|[^A-Za-z0-9_])(Prefix|Suffix|Options)\('`
  — squirrel's own `Expr` inside `database/internal/builder`, and the `Expr`/`MustExpr`
  doors themselves (`database/types`, the builder, `testing/mocks`), are plumbing; skip those hits.
  The last alternative is unanchored by `.` so a chained call on its own line
  still matches, and the leading non-identifier character keeps out
  `HasPrefix(`, `TrimSuffix(`, `CutPrefix(` and `NewWithOptions(`. Its
  plumbing hits, also skipped:
  - the three door declarations and bodies: `database/types/interfaces.go`
    (`InsertQueryBuilder`), `database/internal/builder/query_builder.go`
    (`(*InsertQueryBuilder).Options/Prefix/Suffix`) and
    `testing/mocks/query_builder_test.go` (`MockInsertQueryBuilder`);
  - the builder's own squirrel `Suffix` calls: the upsert's `ON CONFLICT` in
    `database/internal/builder/postgres.go`, Oracle pagination
    (`applyPagination`) in `query_builder.go`, and the row lock in
    `database/internal/builder/row_lock.go`;
  - `(*TestTx).Options()` in `database/testing` (the recorded `sql.TxOptions`,
    not an INSERT door), and its mentions in `wiki/testing.md`;
  - documentation: the ADR-017 interface listing and these rule copies.
- **`BuildUpsert`'s column maps** answer to the upsert's own preconditions rather
  than to this grammar — a stricter question ("is this one column the vendor's
  upsert syntax can name"). Since `[C61.15]` that question has **one answer on
  both vendors**: a conflict/insert/update key is trimmed, then must be a single
  column name carrying no escaping of its own beyond a plain wrapping quote pair,
  so `COUNT(*)`, `t.name`, `a""b` and `"a""b"` are refused on PostgreSQL too. The
  trimmed spelling is the one rendered, and identity is the RENDERED identifier on
  both vendors — so a key written with surrounding spaces matches its unpadded
  insert key, a map holding both spellings is rejected as one column written
  twice, and on PostgreSQL `ID` and `"ID"` are one column (they render alike)
  while `id` and `ID` stay two. Match the conflict-column preconditions with
  `errors.Is` on `types.ErrUpsertConflictColumnsRequired`,
  `types.ErrUpsertConflictColumnNotInserted` and
  `types.ErrUpsertConflictColumnInUpdateSet`, not by message text (`[C65.1]`).

Valid identifiers on PostgreSQL are left **unquoted**: PostgreSQL folds unquoted
identifiers to lowercase, so quoting a valid one would change which physical
column is referenced. Where a renderer does quote, an interior quote is doubled,
so a name carrying one renders as that name instead of ending the identifier
early.

## Upsert on a Partial Unique Index

`BuildUpsert` names its conflict target by columns. To reach a partial unique index, give the
target a predicate with `types.WithConflictPredicate` ([ADR-196](adr_196_upsert_conflict_predicate.md)):

```go
f := qb.Filter()
query, args, err := qb.BuildUpsert("accounts",
    []string{"external_ref"},
    map[string]any{"id": id, "external_ref": ref, "balance": 0},
    map[string]any{"balance": balance},
    types.WithConflictPredicate(f.NotNull("external_ref")),
)
// PostgreSQL: INSERT INTO accounts (...) VALUES ($1,$2,$3)
//             ON CONFLICT ("external_ref") WHERE external_ref IS NOT NULL DO UPDATE SET "balance" = $4
```

- **Accepted:** a predicate that binds no value: `Null`, `NotNull`, `And`/`Or`/`Not` of those,
  and an argument-free `f.Raw` (with its `// SECURITY:` annotation; `??` writes a literal `?`).
  PostgreSQL renders it after the conflict columns on both arms, `DO UPDATE` and `DO NOTHING`.
  The Filter API leaves a valid column unquoted there while the conflict target quotes it, so
  name a mixed-case column in its quoted spelling: `` f.NotNull(`"ID"`) `` beside conflict column
  `ID`, since `f.NotNull("ID")` names the folded column `id`.
- **Refused at build, before anything runs:** a predicate that binds a value (`Eq`, `In`,
  `Between`, a `Raw` with arguments, an unescaped `?` or a `$N`), with
  `types.ErrUpsertConflictPredicateBindsValue`. The `$N` scan is lexical, so it also refuses a
  quoted identifier holding one, such as `"price $1"`; write such a predicate through `Suffix`. PostgreSQL proves at plan time that the
  predicate implies the index's own, and once pgx's cached statement runs on a generic plan a
  bound value no longer proves it, so such a statement works for its first executions on a
  connection and then fails with `there is no unique or exclusion constraint matching the ON
  CONFLICT specification`.
- **Oracle** has no partial indexes. With exactly one conflict column it accepts `NotNull` on
  that column (judged by the column the spelling names, so `NotNull("k")` matches conflict column
  `K`) and renders nothing for it: its unique index stores no all-null key and the `MERGE`
  comparison never matches a null. Every other predicate, any predicate beside a composite key
  included, is refused with `types.ErrUpsertConflictPredicateUnsupported`.
- **Misuse** — a nil option, a nil predicate, the predicate given twice, or one that fails to
  render or renders nothing — is `types.ErrUpsertInvalidOption`. Match every refusal with
  `errors.Is`. The framework's own refusal text carries no argument value; a wrapped rendering
  failure keeps its original text, such as a `driver.Valuer` error that quotes its input.
- **A predicate that compares to a constant** (`WHERE status = 'active'`) has no Filter form,
  because the Filter API binds every value. It stays on the PostgreSQL-only
  `qb.Insert(...).Suffix("ON CONFLICT … WHERE …")` route, with its review annotation.

## Database-Free Services and Readiness (ADR-047)

The `database:` block is all-or-nothing. Omit it entirely and the service is
database-free: the database probe reports `not_configured`, `/ready` returns **200**, and
`deps.DB(ctx)` returns an error satisfying `config.IsNotConfigured`. Since ADR-120
`/ready`'s body is the verdict alone, so the per-kind status is read off
`data.components.database.status` on `/_sys/health-debug`; `not_configured` also has no
`app.readiness.status` series at all, which is itself the signal. Set *any* identity
field — `type`, `host`, `port`, `database`, `username`, `password`, `connectionstring`,
`oracle.service.name`, `oracle.service.sid` — and the section counts as intended, so an incomplete one **fails startup** rather than
loading and failing at first query. Complete means `type` + `host` + `port` + `username`
plus a target (`database`, or for Oracle `oracle.service.name` / `oracle.service.sid`).

That strictness is the point: an empty section carries no intent, so a dropped secret
mount looks identical to a deliberately database-free service. Making the predicate strict
means only a *literally empty* section is absence.

When the framework BUILDS the DSN it always sends `password=''` even with no password
configured, so `PGPASSWORD` and `~/.pgpass` are never consulted: credentials come from the
section or a secret manager, never from the ambient environment. That guarantee does not
extend to a raw `connectionstring`, which `postgresql.NewConnection` hands to
`pgx.ParseConfig` verbatim — there an absent password DOES fall back to `PGPASSWORD` and then
to the password file, and for a unix-socket host pgx looks up `localhost` in it. Put the
password in the DSN, or use the typed fields.

The `/ready` column below is the status code; the probe status beside it is what
`/_sys/health-debug` and the readiness gauge report, not something the body carries.

| Config | Startup | `/ready` | Probe status |
| --- | --- | --- | --- |
| No `database:` block | starts (one advisory WARN) | 200 | `not_configured` (no gauge series) |
| Complete and reachable | starts | 200 | `healthy` (gauge `1`) |
| Complete but unreachable | starts | **503** — the probe stays `critical` | `unhealthy` (gauge `0`) |
| Any identity field, incomplete | **fails** | n/a | n/a |
| Multi-tenant, `""` resolves nothing | starts | 200 | `per_tenant` (no gauge series) |
| Multi-tenant, root block resolves under `""` | as the two `Complete` rows above | as above — **503** when unreachable, the probe stays `critical` | `healthy` / `unhealthy` (gauge `1`/`0`) |

Two consequences worth knowing:

- **Multi-tenant readiness carries no database signal — unless the `""` key resolves.**
  The probe resolves the fixed `""` key, and `per_tenant` only relabels a verdict of
  *not configured*; it never skips the lease. With static tenants, validation rejects a
  root block outright, so that key cannot resolve and no tenant database has ever been
  probed — `per_tenant` states that plainly rather than claiming the service has no
  database. A multi-tenant deployment that *does* configure a root block (a shared-ledger
  control plane, `outbox.tenancy: shared`) is probed through exactly that key, is still
  `critical`, and returns `503` while it is unreachable — its readiness is not weaker
  than a single-tenant one. Only where the key genuinely does not resolve does nothing
  about a database gate traffic: the probe is still registered `critical: true`, but
  `per_tenant` relabels its not-configured verdict, so no database verdict can fail the
  gate — and there is no startup gate and no WARN.
- **A module that genuinely needs a database should say so.** Implement
  `app.DatabaseRequirer`; registration then aborts startup when the database is absent,
  instead of the service going green and serving errors.

## Connection String Type Inference (ADR-050)

A `connectionstring` alone used to pass validation and then never connect —
`database.NewConnection` dispatches on `type`, so an untyped DSN failed only at first
query. `type` is now inferred from a recognized scheme when it is omitted:
`postgres://`/`postgresql://` → `postgresql`, `oracle://` → `oracle`. A string matching no
scheme is then tried against pgx's keyword/value tokenizer and infers `postgresql` too — but
only when it tokenizes *and* every key it yields has libpq's keyword shape
(`[A-Za-z_][A-Za-z0-9_]*`). pgx is the only keyword-form consumer here, and that positive
shape test is what keeps everyone else out without the seam knowing a single foreign scheme:
a single-line Oracle TNS descriptor (`(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=h)…))`)
tokenizes as one pair whose key is `(DESCRIPTION`, and another vendor's URI or JDBC spelling
fails the same way. An unknown but well-shaped key still infers `postgresql`, because pgx
accepts one and passes it through as a runtime parameter. godror's easy-connect spelling
(`user/pass@host:1521/svc`) has no `=` at all, so it infers nothing (ADR-050 amendment
2026-09-13, `[C65.3]`). Surrounding
whitespace does not defeat the match (a DSN read from a mounted secret often carries a
trailing newline), and the stored connection string is never rewritten — only the
classification tolerates it.

Inference runs at **two** sites, not one. `config.Validate` covers every statically
configured path (`database`, `databases.<name>`, `multitenant.tenants.<id>.database`);
`config.ApplyDatabasePoolDefaults` — the seam `database.DbManager` applies to every config
a dynamic `DBConfigProvider` returns, which never reaches `Validate` — covers the dynamic
path. Both delegate to the same classifier, so extending it is one edit. An explicit
`type` that conflicts with the inferred vendor is a validation error on the `Validate`
path only: the seam runs per connection, where the vendor's own dial error is the better
failure. Identity is otherwise the dial's job on that seam, with one exception: a
PostgreSQL section with no `connectionstring` and an empty `host` is refused there with the
same `MissingFieldError` startup emits, because pgx would substitute libpq's default unix
socket and drop the configured TLS material (ADR-050 amendment 2026-09-07). A raw
`connectionstring` is covered too, on its own resolved host — see "PostgreSQL connection
strings are host-checked too" under TLS below (ADR-050 amendment 2026-09-13, `[C65.2]`).

Any other shape leaves `type` empty — the *effect* of an unrecognized one depends on
the connector: the built-in one (`database.NewConnection`) fails startup with a
`connectionstring has no resolved database type` error naming every affected static path;
a caller-supplied `Options.DatabaseConnector` parses the DSN itself and is exempt **from
that startup guard**. It is not exempt from inference: the config layer is
connector-blind, so a custom connector receives `type` already resolved for a recognized
shape, and one that branches on an empty `cfg.Type` to decide whether to parse the DSN
must be reviewed. A keyword-form DSN that used to stay untyped no longer reaches either
of those paths: it is typed `postgresql`, so it leaves `config.UntypedDatabaseSections` and
gains the PostgreSQL vendor rules, and an explicit `type: oracle` beside one is a conflict
error (`[C65.3]`).

**An Oracle DSN needs no separate identifier.** `oracle://user:pw@host:1521/XE` alone is a
complete config: `buildOracleDSN` returns the connection string verbatim, so
`oracle.service.name`, `oracle.service.sid` and `database` are never consulted in that mode
and none of them is required. Without a connection string the rule is unchanged — exactly
one of the three, and zero or several is still a validation error. The Oracle TLS rejection
is unconditional either way: the whole `database.tls` block — `mode` included — fails
validation even alongside a connection string, because tcps/wallet is not implemented and
silently ignoring TLS settings would leave the operator believing the connection is
encrypted.

## TLS (`database.tls`)

Startup validation rejects every `database.tls` shape pgx would silently discard,
downgrade, or (for `ca: system`) invert
([ADR-062](adr_062_database_tls_fail_closed.md)). All four fields are trimmed
before the checks run. The rules fire at startup wherever `config.Validate` does — the root
`database:` block, every named database, every static tenant entry — and, since #1002, at
connection acquisition for dynamic `DBConfigProvider` records (see "These rules reach dynamic
configs too" below).

- **PostgreSQL — `mode` is an allowlist.** `disable`, `allow`, `prefer`, `require`,
  `verify-ca`, `verify-full`, or unset. A misspelled or wrongly-cased value (`Require`,
  `verify_full`) is a startup error naming `database.tls.mode`; the framework does not
  case-fold, because pgx is case-sensitive and the typo is worth reporting.
- **PostgreSQL — material demands a TLS-mandatory mode.** `cert`, `key` or `ca` may be set
  only under `require`, `verify-ca` or `verify-full`. Under `disable` pgx returns a nil TLS
  config before it reads the certificate files, and under an unset mode (which defaults to
  `prefer`), `allow` or `prefer` it sets `InsecureSkipVerify` plus a plaintext fallback — so
  the material was being discarded or the connection silently downgraded (`ca: system`
  inverted instead: pgx force-upgrades that sentinel to `verify-full` — see the quirks
  below). `cert` and `key` must still be set together.
- **PostgreSQL — a valid mode alone is fine on a TCP host.** `mode: disable` with no material
  stays valid, and so do the opportunistic modes `allow` and `prefer`, which may fall back to
  plaintext: a mode with nothing to discard is a legitimate choice.
- **PostgreSQL — a unix-socket host takes no TLS.** Both host rules below judge the structured
  `host` field only; a section carrying a raw `connectionstring` short-circuits before them and
  keeps pgx's own semantics. A `host` (per comma-separated entry) that is an absolute path
  (`/var/run/postgresql`, or a drive path such as `C:\pg`) is dialed over a unix socket, where
  pgx skips TLS, so `cert`, `key`, `ca` or any `mode` other than `disable` is refused naming
  `database.tls`: remove the `database.tls` block, or use a TCP host.
- **PostgreSQL — no empty host entry.** A `host` with an empty comma-separated entry
  (`db.internal,`, `,db.internal`, `db1,,db2`) is refused naming `database.host`, with or
  without `database.tls`, because pgx substitutes a unix socket for it: remove the stray
  comma and name every host entry.
- **`database.tls` is incompatible with `connectionstring`.** The DSN is used verbatim and
  the block never reaches it, so setting both is a startup error. Put the parameters in the
  DSN instead (`sslmode`, `sslrootcert`, `sslcert`, `sslkey`) — that is also the escape hatch
  for pgx-native semantics these rules refuse, such as `prefer` with a client certificate.
- **Oracle rejects the whole block**, `mode` included (see above).

A raw `connectionstring` is parsed with libpq's exact rules since pgx v5.11.0: double every
backslash in a keyword/value DSN (quoting does not protect it), use `%20` not `+` for a
space in a URI query, and expect the first `@` to end userinfo. A parse failure logs the
constant `failed to parse PostgreSQL config`; unwrap with `errors.As` to
`*pgconn.ParseConfigError` when you need pgx's redacted detail.

**PostgreSQL connection strings are host-checked too (ADR-050 amendment 2026-09-13,
`[C65.2]`).** A
`connectionstring` whose own resolved host — read the way pgx reads it, from the URI
authority, a `?host=` query parameter, a keyword `host=`, or `PGHOST` — names nothing at
all, or carries an empty comma-separated entry, is refused naming `database.connectionstring`,
the same defect `[C64.8]` refuses for the typed `host` field; name a host through one of
those four sources. A libpq service is not one of them: a `connectionstring` carrying a
`service` key, empty included, or running under a non-empty `PGSERVICE` with no `service` key of its own,
is refused before either host rule, because its service file can supply a host that shadows
`PGHOST` and the seam never reads it — inline every key the service section sets, drop
`service=` and unset `PGSERVICE` (`[C66.3]`). A `connectionstring` whose resolved
host is a unix-socket entry while the DSN itself claims TLS (`sslmode` of `require`,
`verify-ca` or `verify-full`, `sslnegotiation=direct`, or non-empty
`sslrootcert`/`sslcert`/`sslkey`) — including when that claim arrives through
`PGSSLMODE`/`PGSSLROOTCERT`/`PGSSLCERT`/`PGSSLKEY`/`PGSSLNEGOTIATION` rather than
the DSN text (`[C66.1]`) — is refused the same way `[C65.6]` refuses it
for the typed fields, and the refusal names every key that claims, not just the first:
drop a claim the DSN itself carries, unset each `PGSSL*` variable that carries an
env-sourced one — or shadow that variable with a non-claiming DSN key, which is what the
rule reached past — or point the DSN at a TCP host, which clears them all. A DSN the
scanner cannot tokenize passes through unjudged, same as it always has.

**Typed fields are refused under `PGSERVICE` too (ADR-062 amendment 2026-12-29, `[C77.1]`).** pgx
ranks a service section above the environment for every key the built DSN does not state, so the
rules here would judge settings pgx then replaces. A PostgreSQL section on typed fields therefore
fails validation while `PGSERVICE` is non-empty, whether or not the service file exists. Keep
the typed values, which pgx already used over the service's, move only the settings they leave
unset (such as `tls.mode`) into the go-bricks config, and unset the variable; a setting with no
typed field goes into its own `PG*` variable (`PGAPPNAME`, `PGOPTIONS`) or into a
`connectionstring` that replaces the fields.

**`sslcertmode` is judged on both doors (ADR-062 amendments 2026-11-10 and 2026-11-12, `[C74.9]`).** The
effective value is the `connectionstring`'s `sslcertmode` key when present, empty included,
else `PGSSLCERTMODE` when set — set but empty counts, unlike the other `PGSSL*` variables —
and the typed fields, whose built DSN carries no such key, read the variable alone. A value
other than exactly `disable`, `allow` or `require` is refused for every PostgreSQL section,
because pgx would fail to parse it at connect; `disable` is refused beside a client
certificate pgx would load, because pgx would then send none. On the typed fields that is
`database.tls.cert`/`key`, else a non-empty `PGSSLCERT`/`PGSSLKEY` unless every host is a unix
socket, or `database.tls.mode` is `disable` and the effective `sslrootcert` (`database.tls.ca`,
else `PGSSLROOTCERT`) is not `system`, which pgx answers with `verify-full` (`PGSSLMODE` is not
read, so an unset mode counts as `prefer`); in a `connectionstring`, an effective non-empty `sslcert`/`sslkey`
(`PGSSLCERT`/`PGSSLKEY` included). The refusal names which source supplied the certificate.
Neither arm counts pgx's default `~/.postgresql/postgresql.crt`/`postgresql.key` pair: nobody
configured it, so `disable` beside it is accepted, and pgx then sends no certificate.
Unset the variable or shadow it with `sslcertmode=allow` in the DSN. No
`sslcertmode` value is a TLS claim, so it never trips the unix-socket rule.

Three pgx quirks worth knowing when choosing a mode: `require` plus `ca` behaves as
`verify-ca` (a documented libpq inheritance), the sentinel `ca: system` means the OS
trust store and forces `verify-full` regardless of the configured mode, and `verify-ca` without
a CA uses the OS trust store and also checks the host name, as `verify-full` does. `require` without
`ca` provides encryption without server authentication — pair it with `ca`, or use
`verify-ca`/`verify-full`, wherever the peer's identity matters.

**These rules reach dynamic configs too.** `ApplyDatabasePoolDefaults` runs the same
vendor-specific validation as `Validate`, so a config a `DBConfigProvider` returns —
inferred or explicitly typed — fails at connection acquisition where it previously
connected with the TLS material silently dropped. A provider that returns a nil config with a nil
error violates the interface contract: `DbManager.Get` rejects it with an error wrapping
`database.ErrNoDatabaseConfig` naming the key, rather than dereferencing it.

## Connection Pool Defaults

| Setting | Default | Purpose |
| --------- | --------- | --------- |
| `pool.max.connections` | 25 | Maximum open connections |
| `pool.idle.connections` | tracks `pool.max.connections` | Idle connection cap (not a floor — no pre-warming). Tracking max avoids connection churn under load; `database/sql` clamps it to max |
| `pool.idle.time` | 5m | Close idle connections (prevents stale connections) |
| `pool.lifetime.max` | 30m | Force periodic recycling (DNS, memory hygiene) |
| `pool.keepalive.enabled` | true | TCP keep-alive probes |
| `pool.keepalive.interval` | 60s | Probe interval (below NAT timeouts) |

> **Idle defaults to max (changed in [ADR-025](adr_025_pool_idle_tracks_max.md)).** Earlier versions defaulted idle to a fixed `2`, which made the pool repeatedly open and close physical connections (TCP+TLS+auth) under sustained load. Idle now defaults to `pool.max.connections` so warm connections are reused. Set a lower `pool.idle.connections` explicitly only when you deliberately want idle connections released back to the database. See [migrations.md](migrations.md#c416-pool-idle-connections-default-now-tracks-poolmaxconnections-was-fixed-2--silent-behavior--when-no-match) for the footprint implications.

**Cloud Provider Idle Timeouts:**

| Provider | Component | Timeout |
| ---------- | ----------- | --------- |
| AWS | NAT Gateway/ALB | 350s |
| GCP | Cloud NAT | 30s |
| Azure | NAT Gateway | 240s |
| On-prem | Firewalls | 60-300s |

**Override defaults:**

```yaml
database:
  pool:
    idle:
      time: 3m
    lifetime:
      max: 15m
    keepalive:
      interval: 30s
```

### Per-tenant connection manager sizing (multi-tenant)

The `pool.*` settings above govern the connection pool **within a single database**. In multi-tenant mode there is a second, outer cap: the `DbManager` keeps at most one connection per tenant key in an LRU cache whose size is `multitenant.limits.tenants`. This is an LRU cap, not a per-tenant guarantee — when more tenants are active than the limit, every request for a not-currently-cached tenant evicts the least-recently-used connection and opens a fresh one. That **eviction thrash** silently degrades latency (each miss pays the full connect cost) without surfacing an error.

Size `multitenant.limits.tenants` to at least the number of tenants you expect to serve concurrently. For **statically-configured** tenants (`multitenant.tenants`) the framework counts them at startup and emits a **WARN** when the manager's max size is below the configured tenant count. For **dynamic** tenant sources the count is unknown at startup, so no warning can be emitted — size the limit against your expected fleet manually.

> Eviction (and idle cleanup) closes the evicted connection **outside** the manager lock, so a slow `Close()` on an evicted tenant never blocks concurrent `Get()` calls for other tenants.
>
> A connection that is **still in use** when evicted (held by an in-flight request, message, or job) is detached from the cache immediately but its `Close()` is **deferred until the last borrower releases its lease** — so an in-use connection is never closed under an active caller ([ADR-032](adr_032_lease_refcount_tenant_handles.md), the M3 fix). The lease is reference-counted by `DbManager` and released by the framework at each request/message/job boundary; **application code is unchanged** (`deps.DB(ctx)` keeps its `(Interface, error)` signature). Direct callers of `DbManager.Get` see a new `ReleaseFunc` third return — see [migrations.md](migrations.md).

#### Evicting one connection (credential rotation)

`DbManager.Remove(key)` evicts a single cached connection, so the next borrow re-resolves that key through `DBConfigProvider.DBConfig` — the recipe for rotating credentials without a restart:

```go
// Once your DBConfigProvider returns the new credentials for tenantID:
if err := application.DBManager().Remove(tenantID); err != nil {
    return err // database.ErrManagerClosed after shutdown, or the wrapped close error
}
// The next deps.DB(ctx) for tenantID connects with the new credentials.
```

- **Key:** `""` is the root database, `config.NamedDatabasePrefix + name` a `databases.<name>` handle (what `deps.DBByName` borrows), and the tenant ID a tenant's database in multi-tenant mode. An unknown key is a nil no-op.
- **Leases:** an idle connection closes before `Remove` returns; a leased one is detached now and closes at its final release. That protects work inside a lease scope (an HTTP request, an AMQP message, a scheduler job) — a goroutine that borrowed a handle outside any scope released its lease immediately and is not protected.
- **In-flight creates:** a `Get` still creating its connection when `Remove` runs is delivered that connection but the pool never caches it — it closes at the final lease release, same as a leased Remove. The next `Get` re-resolves the provider, so credential rotation does not need a second `Remove`.
- **Shutdown and stats:** after `Close`, `Remove` returns `database.ErrManagerClosed`, as `Get` does. `DbManager.Stats()["removals"]` counts every `Remove` that detached a connection (cached or in-flight), leased or not. Since ADR-120 it reaches an operator only through `data.components.database.details` on `/_sys/health-debug`: `/ready` no longer carries it, and no gauge covers `DbManager`'s resourcepool counters — `db.client.connection.*` measures the driver's `sql.DB` pool, which is a different pool.

### Connection-manager pool tunables (`database.manager.*`)

The manager's own lifecycle is operator-tunable, matching the `messaging.publisher.*` and `cache.manager.*` surfaces. All three keys default to today's hardcoded behavior, so leaving them unset changes nothing.

| Key | Default (single-tenant) | Default (multi-tenant) | Purpose |
| ----- | ------------------------- | ------------------------ | --------- |
| `database.manager.maxsize` | `10` | `multitenant.limits.tenants` | Max cached database handles (LRU cap) |
| `database.manager.idlettl` | `1h` | `30m` | Idle timeout before a cached handle is closed |
| `database.manager.cleanupinterval` | `5m` | `5m` | How often the background cleanup sweep runs |

```yaml
database:
  manager:
    maxsize: 20       # raise the LRU cap above the default 10 single-tenant handles
    idlettl: 2h
    cleanupinterval: 10m
```

Each key also binds from the environment (`DATABASE_MANAGER_MAXSIZE`, `DATABASE_MANAGER_IDLETTL`, `DATABASE_MANAGER_CLEANUPINTERVAL`); negative values fail startup naming the key. In multi-tenant mode a zero/unset `maxsize` is **preserved** so the manager keeps scaling the cap to `multitenant.limits.tenants` — set an explicit positive value only to override that scaling. The sweep starts when the manager is constructed — before the first request — and stops in `DbManager.Close()`; calling `StartCleanup` yourself is not required, and a second call while a loop is already running is a no-op.

These keys are set under the primary `database:` section only, but they govern the **single process-wide manager**, which caches the primary handle, every named `databases.<name>` handle (keyed `named:<name>` via `deps.DBByName`), and per-tenant handles. **Count named databases when sizing `maxsize`**: a single-tenant app with the primary plus 12 named databases needs `maxsize >= 13` to avoid LRU eviction churn. A `manager` sub-block under `databases.<name>` or `multitenant.tenants.<id>.database` is rejected at startup — it would otherwise be silently ignored.

## Statement Text in Logs and Spans

Every tracked operation attaches its statement, truncated, to the `query` log field and the `db.query.text` span attribute. Values passed as bind parameters stay out of both (they travel in `args`, gated behind `database.query.log.parameters`), but a literal embedded in the statement itself is logged verbatim — the sensitive-data filter masks by field name and cannot read SQL. Two clause shapes are scrubbed for you: a PostgreSQL `PASSWORD '<literal>'` (in any of that grammar's quotings) and an Oracle `IDENTIFIED BY <password>`. `database/sqlredact` truncates the statement at that keyword, substitutes `[REDACTED]`, and drops everything after it, so the log line names the failing statement without carrying the credential or the clauses that trail it. Nothing else is: a password inside a connection-string literal — `CREATE SUBSCRIPTION … CONNECTION 'host=h password=x'`, a `dblink` argument — is not recognized, because qualifying on `password=` would truncate ordinary DML.

With `query.log.parameters: true` every tracked line also carries the bind values in `args`, verbatim: they are positional under that one key, so no field-name needle in `log.sensitivefields` can mask them, and they leave the process with the logs when OTLP log export is on. Outside development, startup WARNs (it never fails) for each database it can see enabling the flag:

- the root `database`: one WARN;
- each named database (`databases.<name>`): one WARN naming it;
- the static tenants (`multitenant.tenants.<id>.database`): ONE WARN giving the count and the sorted tenant ids, written only when `multitenant.enabled` is true, `source.type` is static and the built-in tenant store serves those entries.

An `Options.ResourceSource`, static or dynamic, is not covered, even a `config.NewTenantStore` passed there: the framework cannot enumerate its tenants' settings at startup, and nothing warns when such a store loads a tenant at runtime. Check that store's database configs yourself.

## Repository Method Attribution

The `db.client.operation.duration` metric carries `db.operation.name` (the SQL verb:
`select`, `insert`, …) but not which application method issued the query. To attribute
query latency to a business operation in dashboards (e.g. `GetCustomer` vs
`InsertTransaction`), tag the context before the call with `database.WithRepositoryMethod`:

```go
func (r *CustomerRepo) GetCustomer(ctx context.Context, id int64) (*Customer, error) {
    ctx = database.WithRepositoryMethod(ctx, "GetCustomer")
    row := r.db.QueryRow(ctx, query, id)
    // ...
}
```

The tracking layer reads the value and adds it as the `repository.method` attribute on
the duration histogram. The attribute is omitted entirely when unset (no empty-string
series). `database.RepositoryMethodFromContext(ctx)` reads the value back for custom
instrumentation.

**Cardinality contract:** the method name MUST be a static, low-cardinality identifier
(a method or function name). Because it becomes a metric attribute, interpolating
per-request data such as IDs or emails would explode metric cardinality.

## Expected Errors

Tracking classifies a statement's error before the caller sees it: anything other than
`sql.ErrNoRows` or `sql.ErrTxDone` is logged as `Database operation error` at ERROR, marks
the span `Error` and escalates request severity. When a statement's failure is an outcome
the caller handles, declare it on that statement's context with
`database.WithExpectedError(ctx, predicate)`; the existing classifiers
(`database.IsLockNotAvailable`, `database.IsUniqueViolation`, …) already fit the predicate
type. A matching error is logged at DEBUG as `Database operation returned an expected error`
with its `error_type`, the span status stays Unset, and request severity is not escalated.
The caller still receives the error unchanged, and metrics are unaffected (the duration
histogram carries no error dimension). A nested declaration composes with an outer one: the
error is expected when either predicate matches.

Scope the declaration to the one statement whose failure is expected. The same code on any
other statement is a real failure: PostgreSQL `55P03` is also raised when `lock_timeout`
expires on a blocking statement, and Oracle `ORA-00054` also covers DDL blocked by another
session's uncommitted DML — so never declare `IsLockNotAvailable` on a statement that waits.

## Execute Helpers

`database.ExecuteQuerySingle` / `ExecuteQueryMany` / `ExecuteUpdate` / `ExecuteUpdateOne` / `ExecuteInsert` collapse the repeated `ToSQL()` → `Query`/`Exec` → `Scan`/`RowsAffected` → error-wrap glue that every SQL repository re-implements. Each helper takes a `database.Executor` (a 2-method `Query`/`Exec` interface satisfied by both `database.Interface` and `database.Tx`, so the same call works inside or outside a transaction) and a `database.SQLProvider` (implemented by every query-builder result, or by `database.Raw(sql, args...)` for hand-written SQL). An `op string` label identifies the call site in errors — it labels errors only and does not feed metrics or tracing; use `database.WithRepositoryMethod(ctx, ...)` for attribution.

| Outcome | Error shape |
| --- | --- |
| Zero-row `SELECT` (`ExecuteQuerySingle`) or an `UPDATE`/`DELETE` that matched no rows when exactly one was expected (`ExecuteUpdateOne`) | `fmt.Errorf("%s: %w", op, database.ErrNoRows)` — `ErrNoRows` wraps `sql.ErrNoRows`, so both `errors.Is(err, database.ErrNoRows)` and `database.IsNotFound(err)` match |
| Build/exec/scan/iterate/close/rows-affected infrastructure failure | `*database.ExecError{Op, Stage, Err}` — `Stage` (type `database.ExecStage`) is one of `StageBuild`, `StageExec`, `StageScan`, `StageIterate`, `StageClose`, `StageRowsAffected`; `errors.As(err, &execErr)` and `errors.Unwrap` reach the underlying driver error. `StageClose` is specific to `ExecuteQuerySingle`: after a successful scan it closes the rows explicitly (mirroring `sql.Row.Scan`) so a driver error surfacing only at `Close` — a truncated result, a connection fault mid-statement — is reported instead of swallowed; `Close` is idempotent, so the helper's deferred `Close` remains a safe early-return net. `StageRowsAffected` covers two distinct failures: the driver's `RowsAffected()` call itself erroring (any helper that inspects it), or — `ExecuteUpdateOne` only — `RowsAffected()` succeeding with a count greater than one, rejected instead of silently reported as success |

Builder input runs unmodified:

```go
q := qb.Select(cols.Cols("ID", "Name")).From("users").Where(f.Eq(cols.Col("ID"), id))
err := database.ExecuteQuerySingle(ctx, tx, q, "user_lookup", &row.ID, &row.Name)
```

A `types.Filter`/`types.JoinFilter` WHERE fragment (e.g. `f.Eq(...)` on its own) also satisfies `SQLProvider` structurally — both embed `squirrel.Sqlizer`, which declares the same-shaped `ToSql()` alongside `ToSQL()` — but it is not a complete statement. Passing one directly to any `Execute*` helper is rejected at `StageBuild` with a clear error, instead of shipping the bare fragment to the driver as if it were a full statement.

**`ExecuteUpdate` vs `ExecuteUpdateOne`:** `ExecuteUpdate` returns the raw affected-row count and does not interpret it at all — any count, including zero, is `(n, nil)` — use it whenever a non-singular match is legitimate (a bulk statement, or an idempotent state transition like `UPDATE sessions SET expired = true WHERE expires_at < now()`, where "matched nothing" isn't an error). `ExecuteUpdateOne` wraps it and enforces an exactly-one-row contract: zero rows affected maps to the same op-labeled `ErrNoRows` as `ExecuteQuerySingle`; **more than one** row affected is rejected as `*ExecError` at `StageRowsAffected` instead of silently reported as success — a broader-than-intended `WHERE` predicate that updates several rows is a data-integrity failure, not a "found it" outcome. Use it for the common case of an UPDATE/DELETE expected to match exactly one row (e.g. `UPDATE users SET active = true WHERE id = $1`). Both policies ship explicitly because only the caller can tell "absent" from "already in the target state" — for example, `UPDATE payments SET status='captured' WHERE id=$1 AND status='authorized'` returning zero rows could mean either a missing payment (404) or an idempotent replay (already captured, not an error); `ExecuteUpdate` leaves that call to the caller instead of guessing:

```go
expire := qb.Update("sessions").
    Set(cols.Col("Expired"), true).
    Where(f.Lt(cols.Col("ExpiresAt"), time.Now()))
n, err := database.ExecuteUpdate(ctx, tx, expire, "expire_sessions") // 0 rows is not an error
if err != nil {
    return fmt.Errorf("expire sessions: %w", err)
}

activate := qb.Update("users").
    Set(cols.Col("Active"), true).
    Where(f.Eq(cols.Col("ID"), id))
err = database.ExecuteUpdateOne(ctx, tx, activate, "activate_user") // 0 rows -> ErrNoRows
if errors.Is(err, database.ErrNoRows) {
    return domain.ErrUserNotFound
}
```

**Row locks.** `ForUpdate()`, `ForUpdateNoWait()` and `ForUpdateSkipLocked()` append the lock clause after pagination on both vendors, so a builder SELECT no longer needs `database.Raw` for it; the last of the three calls wins. `NOWAIT` fails immediately when another session holds the row — match `database.IsLockNotAvailable(err)` — which is the leader-election shape; `SKIP LOCKED` leaves such rows out of the result instead, which is the queue-claim shape (each worker takes rows no other worker holds); plain `FOR UPDATE` blocks. Run any of them inside `database.WithTx`: the lock lives as long as the transaction. On Oracle a lock cannot be combined with `Limit`/`Offset` — the SQL Language Reference's row_limiting_clause restriction — and `ToSQL` fails with `ErrRowLockWithPagination`; PostgreSQL accepts `LIMIT … FOR UPDATE`. So the usual batch claim, `Limit(n)` beside `ForUpdateSkipLocked()`, renders on PostgreSQL only.

```go
// One relay instance leads this ledger: the loser gets 55P03 / ORA-00054, not a wait.
lead := qb.Select("id").From(ledger + "_leader").Where(f.Eq("id", 1)).ForUpdateNoWait()
// Losing the lock is an outcome, not a failure: declare it on this statement only.
lockCtx := database.WithExpectedError(ctx, database.IsLockNotAvailable)
err := database.ExecuteQuerySingle(lockCtx, tx, lead, "lead", &id)
if database.IsLockNotAvailable(err) {
    return errAnotherInstanceLeads
}
```

```go
// PostgreSQL only: claim the next unclaimed job, skipping rows other workers hold.
claim := qb.Select("id").From("jobs").OrderBy("id").Limit(1).ForUpdateSkipLocked()
err := database.ExecuteQuerySingle(ctx, tx, claim, "claim_job", &id) // none free -> ErrNoRows
```

"Lock the row if it exists, insert it otherwise" has no single-statement builder form: PostgreSQL's `ON CONFLICT … DO UPDATE SET c = EXCLUDED.c` idiom updates a conflict column, which `BuildUpsert` refuses on every vendor for Oracle MERGE parity (ORA-38104), and Oracle has no equivalent. Write it as two statements under the transaction — `Select(...).ForUpdate()` then `Insert` on `ErrNoRows` — or keep the PostgreSQL idiom as annotated raw SQL. The two-statement form is safe only when the lookup key carries a unique or primary-key constraint: two transactions can both see `ErrNoRows` before either inserts, so the loser's `Insert` fails with a unique violation (`database.IsUniqueViolation`) and must re-read or retry rather than treat it as an error. Where that re-read runs depends on the vendor: PostgreSQL aborts the whole transaction on SQLSTATE 23505 (every later statement fails with "current transaction is aborted"), so either run the `Insert` under a savepoint and `ROLLBACK TO SAVEPOINT` before re-reading, or roll back and restart the transaction; Oracle's ORA-00001 is statement-level, the transaction stays usable and the re-read can follow on it directly.

**Expressions in SET.** `Set(col, qb.MustExpr("attempts + 1"))` splices an argument-free expression; `SetExpr(col, expr, args...)` is the form for one that binds a value — `SetExpr("lease_until", qb.MustExpr("NOW() + (? * INTERVAL '1 second')"), secs)` — with its `?` placeholders renumbered into the statement's. `SetExpr` is a raw-SQL door like `f.Raw`: the body is never validated, so every call site carries the `// SECURITY: Manual SQL review completed - …` annotation.

**Scalar subqueries in the projection.** `SubqueryColumn(sub, alias)` appends `(sub) AS alias`, so a stats snapshot is one round trip:

```go
// SECURITY: Manual SQL review completed - fixed aggregates over a declared column, no caller input
tenants := qb.Select(qb.MustExpr("COUNT(*)")).From(held).Where(f.Eq("consumer", c))
oldest := qb.Select(qb.MustExpr("MIN(held_since)")).From(held).Where(f.Eq("consumer", c))
stats := qb.Select().SubqueryColumn(tenants, "tenants").SubqueryColumn(oldest, "oldest")
// PostgreSQL: SELECT (SELECT COUNT(*) FROM held WHERE consumer = $1) AS tenants, (…) AS oldest
// Oracle:     … AS oldest FROM dual   — a table-less SELECT gains FROM dual automatically
```

The subquery is validated like an `EXISTS` operand and may not carry a row lock; the alias must be an unquoted identifier.

`database.Raw(sql string, args ...any)` adapts hand-written SQL to the same helpers — it is an escape hatch on par with `Filter.Raw`/`JoinFilter.Raw`, and broader (the SQL string replaces the whole statement, bypassing the builder's identifier validation entirely). **Every** call site requires the same review annotation `f.Raw()`/`jf.Raw()` do:

```go
// SECURITY: Manual SQL review completed - static SQL, no user input concatenated, values parameterized via args
q := database.Raw("SELECT id, name FROM users WHERE tier = $1 UNION SELECT id, name FROM archived_users WHERE tier = $1", tier)
err := database.ExecuteQuerySingle(ctx, tx, q, "tier_lookup", &row.ID, &row.Name)
```

Typical app-side mapping distinguishes the "not found" business outcome from an infrastructure failure:

```go
err := database.ExecuteQuerySingle(ctx, tx, q, "ownership", &row.ID, &row.Name)
switch {
case errors.Is(err, database.ErrNoRows):
    return domain.ErrResourceNotFound // business 404
case err != nil:
    return fmt.Errorf("load ownership: %w", err) // infra 500
}
```

## Dedicated Sessions ([ADR-112](adr_112_database_session_door.md))

`db.Session(ctx)` returns a `database.Session` pinned to ONE physical connection, for state a shared pool connection can silently lose when the next statement lands on a different backend: PostgreSQL advisory locks, `SET`/`ALTER SESSION`, and temporary tables. `Close` is mandatory — an open `Session` holds one of the pool's connections (25 by default) for its whole lifetime. Acquisition is tracked as the `SESSION` operation, the way `Begin` is tracked as `BEGIN` ([ADR-112](adr_112_database_session_door.md)).

The [`types.Session` godoc](../database/types/session.go) is the single authority for the contract: `Close` semantics, `sql.ErrConnDone`, concurrency, open `Rows`, and the tenant-lease scope rule. Read it before using the door.

The example below is PostgreSQL-specific (`pg_advisory_lock`, `$1` placeholders). An Oracle consumer gets no `DBMS_LOCK` without a grant, so its session-scoped uses are `ALTER SESSION` state and global temporary tables.

If the lock only needs to span a single transaction, use `pg_advisory_xact_lock` on an ordinary transaction — no Session needed; the Session door is for state that must outlive a transaction.

```go
import (
    "context"
    "fmt"
    "time"

    "github.com/gaborage/go-bricks/database"
)

const ledgerLockID = 424242

func RelayLedger(ctx context.Context, db database.Interface) (err error) {
    sess, err := db.Session(ctx)
    if err != nil {
        return fmt.Errorf("open session: %w", err)
    }
    defer func() { _ = sess.Close() }()

    if _, err = sess.Exec(ctx, "SELECT pg_advisory_lock($1)", ledgerLockID); err != nil {
        return fmt.Errorf("acquire ledger lock: %w", err)
    }
    // Registered immediately after the lock succeeds, so no later early return
    // can skip it, and (defers run LIFO) it runs BEFORE the Close above: Close
    // returns the connection to the pool without ending the backend, so a
    // session lock that was not released rides along on a recycled connection.
    // The unlock runs on a cleanup context that ignores caller cancellation but
    // is still bounded, so it fires even when ctx is already canceled.
    defer func() {
        unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
        defer cancel()
        if _, unlockErr := sess.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", ledgerLockID); unlockErr != nil && err == nil {
            err = fmt.Errorf("release ledger lock: %w", unlockErr)
        }
    }()

    // The lock and the work it guards run on the same physical connection.
    tx, err := sess.Begin(ctx)
    if err != nil {
        return fmt.Errorf("begin: %w", err)
    }
    defer tx.Rollback(ctx)

    if _, err = tx.Exec(ctx, "UPDATE ledger SET relayed = true WHERE relayed = false"); err != nil {
        return fmt.Errorf("relay: %w", err)
    }
    return tx.Commit(ctx)
}
```

## Session Timezone (Breaking Change — ADR-016)

| Setting | Default | Purpose |
| --- | --- | --- |
| `database.timezone` | `UTC` | IANA timezone applied per session (PostgreSQL via pgx `RuntimeParams`, Oracle via `ALTER SESSION SET TIME_ZONE` on every new physical connection) |

**Behavior:**

- Unset / empty → defaulted to `UTC` at config validation
- IANA name (`Asia/Tokyo`, `America/New_York`) → validated via `time.LoadLocation`, applied per-connection
- `-` sentinel → opt-out; sessions inherit the database server's default (legacy behavior)
- The literal `Local` → rejected by validation ([ADR-093](adr_093_reject_literal_local_timezone.md)). Here `-` is NOT host-local — it is the server-default opt-out above — so a session that must run in the application host's zone names that zone as an explicit IANA name
- Numeric offsets like `+05:30` → rejected by validation. Use IANA `Etc/GMT±N` (note inverted sign)

**Why per-connection?** A single `SET TIME ZONE` after `sql.Open` only fixes the first borrowed connection — later pool members revert to the server default. The implementation routes through `pgx.RuntimeParams` and an Oracle `driver.Connector` wrapper so every new physical connection inherits the configured timezone.

```yaml
database:
  timezone: Asia/Tokyo   # Apply Tokyo time to every session

# Or preserve legacy behavior:
database:
  timezone: "-"
```

## Oracle SEQUENCE Objects (No Configuration Required)

```go
var id int64
err := conn.QueryRow(ctx, "SELECT user_seq.NEXTVAL FROM DUAL").Scan(&id)

_, err = conn.Exec(ctx, "INSERT INTO users VALUES (user_seq.NEXTVAL, :1)", name)
```

**No UDT registration needed** — SEQUENCE returns standard NUMBER type.

## Oracle User-Defined Types (Require Registration)

For custom object/collection types created with `CREATE TYPE`:

```go
type Product struct {
    ID    int64   `udt:"ID"`
    Name  string  `udt:"NAME"`
    Price float64 `udt:"PRICE"`
}

oracleConn := conn.(*oracle.Connection)
err := oracleConn.RegisterType("PRODUCT_TYPE", "PRODUCT_TABLE", Product{})

products := []Product{{ID: 1, Name: "Widget", Price: 19.99}}
_, err = conn.Exec(ctx, "BEGIN bulk_insert_products(:1); END;", products)
```

**When required:** Bulk insert/update with TABLE OF collections, stored procedures with custom object parameters, functions returning complex types.

**Common Error:** `"call register type before use user defined type"` — call `RegisterType()` during initialization.
