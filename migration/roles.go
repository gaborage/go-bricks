package migration

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/gaborage/go-bricks/database"
	"github.com/gaborage/go-bricks/database/identifier"
	"github.com/gaborage/go-bricks/database/sqlredact"
	dbtypes "github.com/gaborage/go-bricks/database/types"
)

// PGRoleSpec describes a PostgreSQL role-pair plus per-tenant schema for the
// migrator-vs-runtime role-separation model defined in issue #378.
//
// Migrator role: owns the per-tenant schema, holds DDL privileges, used
// exclusively by the migration runner. Unless SkipMigratorRole is set, created
// with NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS so even a
// compromised migrator credential cannot escalate itself.
//
// Runtime role: per-tenant LOGIN role granted only DML on the tenant schema.
// Does not own the schema, so PostgreSQL's default ownership model rejects
// ALTER/CREATE/DROP statements from this role without any explicit REVOKE.
// Granted SELECT/INSERT/UPDATE/DELETE on existing AND future tables via
// ALTER DEFAULT PRIVILEGES so subsequent migrations don't need per-script grants.
type PGRoleSpec struct {
	// Schema is the per-tenant schema name (e.g. "tenant_a"). Owned by
	// MigratorRole after provisioning.
	Schema string

	// MigratorRole owns Schema and is used exclusively by the migration runner.
	// Must differ from RuntimeRole.
	MigratorRole string

	// MigratorPassword is optionally assigned to MigratorRole via ALTER ROLE
	// PASSWORD on every call. Useful for the one-time bootstrap and for
	// secret rotation. Leave empty when credentials are managed externally
	// (e.g., the role is created out-of-band and password set via a
	// privileged migration pipeline). PasswordFormat decides whether the
	// statement carries it in plaintext or as a SCRAM-SHA-256 verifier.
	MigratorPassword string

	// RuntimeRole is the per-tenant DML-only role consumed by the running
	// service. Must differ from MigratorRole.
	RuntimeRole string

	// RuntimePassword is optionally assigned to RuntimeRole, with the same
	// semantics and PasswordFormat as MigratorPassword. Passing it on every
	// call makes secret rotation a no-op rerun.
	RuntimePassword string

	// SkipMigratorRole leaves MigratorRole untouched: no CREATE ROLE, attribute
	// lockdown, password or search_path statement is emitted for it. Set it when
	// the migrator is created out of band or shared across tenants. MigratorRole
	// is still required — it remains the schema's AUTHORIZATION and the FOR ROLE
	// target of the default privileges — and MigratorPassword must be empty.
	SkipMigratorRole bool

	// SkipFloorReassert drops the ALTER ROLE that re-applies the attribute floor
	// to a role on every call. CREATE ROLE still carries the full floor, so a
	// role this spec creates starts locked down, but later drift is no longer
	// repaired — report it with CheckPGRoleFloor. A provisioner that is not a
	// superuser needs it: of the five lockdown attributes, PostgreSQL lets a
	// CREATEROLE-only role ALTER only NOCREATEROLE.
	SkipFloorReassert bool

	// PasswordFormat selects how MigratorPassword and RuntimePassword reach
	// ALTER ROLE ... PASSWORD. The zero value, PGPasswordPlaintext, sends each
	// password as given; PGPasswordSCRAMSHA256 sends a SCRAM-SHA-256 verifier
	// computed in process, so the server never receives the plaintext.
	PasswordFormat PGPasswordFormat

	// IdentifierPolicy optionally tightens the identifier rule Validate
	// applies to Schema, MigratorRole and RuntimeRole; nil means the floor alone.
	// Leave the field unset for that — storing a typed nil
	// PGIdentifierCheckerFunc is a non-nil interface, and is refused. A spec
	// holding a PGIdentifierCheckerFunc is not comparable; see that type.
	IdentifierPolicy PGIdentifierChecker
}

// PGPasswordFormat selects how PGRoleSpec passwords are sent to PostgreSQL.
type PGPasswordFormat int

const (
	// PGPasswordPlaintext sends each password as a plaintext literal; the
	// server hashes it under its own password_encryption setting.
	PGPasswordPlaintext PGPasswordFormat = iota

	// PGPasswordSCRAMSHA256 sends each password as a SCRAM-SHA-256 verifier
	// (RFC 5802, RFC 7677) with a fresh 16-byte random salt and 4096
	// iterations, which PostgreSQL stores as-is. Validate then also requires
	// every non-empty password to be printable ASCII.
	PGPasswordSCRAMSHA256
)

const (
	pgSCRAMIterations = 4096
	pgSCRAMSaltLen    = 16
)

// PGIdentifierChecker is a caller-supplied check layered on top of the
// identifier floor (database/identifier.Validate for PostgreSQL). Validate
// consults it once per identifier, after the floor and the reserved-name rule
// have accepted that identifier, so a policy can only refuse
// more — never admit a name either of those rejects. A returned error is
// wrapped with ErrInvalidPGIdentifier and the failing field name, so the policy
// itself does not need to identify the identifier it judged.
type PGIdentifierChecker interface {
	CheckPGIdentifier(value string) error
}

// PGIdentifierCheckerFunc adapts a plain function to PGIdentifierChecker.
//
// A typed nil of this type stored in PGRoleSpec.IdentifierPolicy is NOT the
// same as no policy: the interface value is non-nil, so Validate does consult
// it. Rather than panic on the nil call, the adapter refuses every identifier,
// so such a spec fails Validate instead of taking the process down. Leave the
// field unset for "no policy".
//
// A func value is not comparable, so a PGRoleSpec holding one is not safely
// comparable either. == compares fields in order and stops at the first
// difference, so it panics only when every earlier field is equal and the
// comparison reaches IdentifierPolicy; using such a spec as a map key always
// panics, because hashing reads every field. Compare such specs field by field
// or hold them by pointer; a comparable PGIdentifierChecker implementation keeps
// the spec comparable.
type PGIdentifierCheckerFunc func(value string) error

// errNilPGIdentifierCheckerFunc is what a nil PGIdentifierCheckerFunc refuses
// with; checkIdentifier wraps it with ErrInvalidPGIdentifier like any other
// policy refusal.
var errNilPGIdentifierCheckerFunc = errors.New("migration: IdentifierPolicy holds a nil PGIdentifierCheckerFunc")

// CheckPGIdentifier calls f, or refuses when f is nil.
func (f PGIdentifierCheckerFunc) CheckPGIdentifier(value string) error {
	if f == nil {
		return errNilPGIdentifierCheckerFunc
	}
	return f(value)
}

// checkIdentifier applies the identifier floor to the field's value, then the
// framework's own reserved-name rule, then — when one is configured — the
// caller's policy. A refusal from any of the three is wrapped with
// ErrInvalidPGIdentifier plus the field name and value.
func (s *PGRoleSpec) checkIdentifier(field, value string) error {
	err := checkPGIdentifierFloor(field, value)
	if err == nil && s.IdentifierPolicy != nil {
		err = s.IdentifierPolicy.CheckPGIdentifier(value)
	}
	if err != nil {
		return fmt.Errorf("%w: %s=%q: %w", ErrInvalidPGIdentifier, field, value, err)
	}
	return nil
}

// checkPGIdentifierFloor applies the identifier floor, then the reserved-name
// rule — every check but the caller's policy.
func checkPGIdentifierFloor(field, value string) error {
	if err := identifier.Validate(dbtypes.PostgreSQL, value); err != nil {
		return err
	}
	return checkReservedPGIdentifier(field, value)
}

// checkReservedPGIdentifier refuses the names PostgreSQL owns, per the ADR-061
// amendment: "public" and the "pg_" prefix in both namespaces,
// "information_schema" for schemas alone. Folding is safe because the floor has
// already restricted value to the ASCII grammar.
func checkReservedPGIdentifier(field, value string) error {
	folded := strings.ToLower(value)
	switch {
	case folded == "public",
		folded == "information_schema" && field == pgRoleFieldSchema,
		strings.HasPrefix(folded, "pg_"):
		return ErrReservedPGIdentifier
	}
	return nil
}

// ErrInvalidPGIdentifier is returned by Validate when a role or schema name
// fails the safe-identifier check enforced by ProvisionPGRoles.
var ErrInvalidPGIdentifier = errors.New("migration: PostgreSQL identifier rejected")

// ErrReservedPGIdentifier is returned by Validate when a spec field names
// something PostgreSQL reserves, matched case-insensitively: "public" or a
// "pg_"-prefixed name in any of the three fields, plus "information_schema" for
// Schema alone. It is always wrapped with ErrInvalidPGIdentifier, so a caller
// matching the identifier sentinel keeps matching, and no IdentifierPolicy can
// waive it. Such a name passes every charset check while landing the tenant's
// tables in the schema every role on the instance can read (Schema "public") or
// granting that tenant's DML to every role on the instance (a role named
// "public", which PostgreSQL's RoleSpec maps onto the PUBLIC pseudo-role).
var ErrReservedPGIdentifier = errors.New("migration: identifier is reserved by PostgreSQL")

// ErrPGRolePasswordHasControlChar is returned by Validate when a role password
// contains CR, LF, or NUL. Such a password cannot be carried log-safely through
// the provisioning path: summarizeStmt collapses a failing statement to its
// first line, so an embedded newline would split a redacted summary apart.
// PostgreSQL itself accepts these passwords — the rejection is ours, at this
// API's boundary. Mirrors ErrEnvFieldHasControlChar, which guards the Flyway
// subprocess environment.
var ErrPGRolePasswordHasControlChar = errors.New("migration: role password contains forbidden control character (CR/LF/NUL)")

// ErrPGRolePasswordNotSCRAMSafe is returned by Validate in PGPasswordSCRAMSHA256
// mode when a non-empty role password holds a byte outside printable ASCII
// (0x20-0x7E). Only in that range do PostgreSQL's SASLprep and the client
// drivers' normalization agree, so a verifier computed here is guaranteed to
// match what a client derives at login. CR, LF and NUL are still reported as
// ErrPGRolePasswordHasControlChar, which is checked first.
var ErrPGRolePasswordNotSCRAMSafe = errors.New("migration: role password must be printable ASCII in SCRAM-SHA-256 mode")

// ErrUnknownPGPasswordFormat is returned by Validate when PasswordFormat holds
// a value other than PGPasswordPlaintext or PGPasswordSCRAMSHA256.
var ErrUnknownPGPasswordFormat = errors.New("migration: unknown PGRoleSpec.PasswordFormat")

// ErrPGRoleSkippedMigratorHasPassword is returned by Validate when
// SkipMigratorRole is set together with a non-empty MigratorPassword, so a
// leftover password can never alter a migrator role managed out of band.
var ErrPGRoleSkippedMigratorHasPassword = errors.New("migration: MigratorPassword must be empty when SkipMigratorRole is set")

// Field name constants used in Validate error messages — the identifier
// fields via ErrInvalidPGIdentifier, the password fields via
// ErrPGRolePasswordHasControlChar or ErrPGRolePasswordNotSCRAMSafe — so
// callers (including tests) can assert which field failed without coupling to
// the literal string.
const (
	pgRoleFieldSchema           = "Schema"
	pgRoleFieldMigratorRole     = "MigratorRole"
	pgRoleFieldRuntimeRole      = "RuntimeRole"
	pgRoleFieldMigratorPassword = "MigratorPassword"
	pgRoleFieldRuntimePassword  = "RuntimePassword"
)

// Validate reports whether the spec's identifiers pass
// database/identifier.Validate for PostgreSQL (the shared bare-identifier
// grammar and 63-byte cap), the two roles differ, and neither password carries
// CR, LF, or NUL. Tenant IDs sourced from outside should be normalized to that
// grammar upstream; rejecting at the migration boundary gives a single forcing
// function rather than scattering input filters.
// Every identifier additionally passes the reserved-name rule: "public" and any
// "pg_"-prefixed name are refused case-insensitively with
// ErrReservedPGIdentifier, and "information_schema" is refused for Schema alone.
// A non-nil IdentifierPolicy is consulted once per identifier after the floor
// and the reserved-name rule have accepted it, in Schema → MigratorRole →
// RuntimeRole order, stopping at the first refusal — so a policy can never
// re-admit a reserved name.
// Returns ErrInvalidPGIdentifier wrapped with the offending field name, value
// and the identifier sentinel for an identifier failure, or
// ErrPGRolePasswordHasControlChar wrapped with the offending field name —
// never the value — for a password failure, or
// ErrPGRoleSkippedMigratorHasPassword when SkipMigratorRole is set with a
// non-empty MigratorPassword.
// PasswordFormat must be PGPasswordPlaintext or PGPasswordSCRAMSHA256, else
// ErrUnknownPGPasswordFormat. In SCRAM-SHA-256 mode, after the CR/LF/NUL check
// has passed for both passwords, each non-empty one must also be printable
// ASCII, else ErrPGRolePasswordNotSCRAMSafe wrapped with the field name.
func (s *PGRoleSpec) Validate() error {
	for _, f := range []struct{ name, value string }{
		{pgRoleFieldSchema, s.Schema},
		{pgRoleFieldMigratorRole, s.MigratorRole},
		{pgRoleFieldRuntimeRole, s.RuntimeRole},
	} {
		if err := s.checkIdentifier(f.name, f.value); err != nil {
			return err
		}
	}
	if s.MigratorRole == s.RuntimeRole {
		return fmt.Errorf("%w: MigratorRole and RuntimeRole must differ", ErrInvalidPGIdentifier)
	}
	if s.SkipMigratorRole && s.MigratorPassword != "" {
		return ErrPGRoleSkippedMigratorHasPassword
	}
	return s.validatePasswords()
}

// validatePasswords applies the PasswordFormat check, then the CR/LF/NUL rule to both
// passwords, then, in SCRAM-SHA-256 mode, the printable-ASCII rule.
func (s *PGRoleSpec) validatePasswords() error {
	if s.PasswordFormat != PGPasswordPlaintext && s.PasswordFormat != PGPasswordSCRAMSHA256 {
		return fmt.Errorf("%w: %d", ErrUnknownPGPasswordFormat, s.PasswordFormat)
	}
	passwords := []struct{ name, value string }{
		{pgRoleFieldMigratorPassword, s.MigratorPassword},
		{pgRoleFieldRuntimePassword, s.RuntimePassword},
	}
	for _, f := range passwords {
		if strings.ContainsAny(f.value, "\r\n\x00") {
			return fmt.Errorf("%w: %s", ErrPGRolePasswordHasControlChar, f.name)
		}
	}
	if s.PasswordFormat == PGPasswordSCRAMSHA256 {
		for _, f := range passwords {
			if !isSCRAMSafePassword(f.value) {
				return fmt.Errorf("%w: %s", ErrPGRolePasswordNotSCRAMSafe, f.name)
			}
		}
	}
	return nil
}

// ProvisionPGRoles applies the role-pair + schema described by spec to the
// PostgreSQL instance reachable via db. All statements are idempotent: a
// rerun against an already-provisioned tenant is a no-op, except that
// MigratorPassword / RuntimePassword (when non-empty) are reapplied on
// every call to support secret rotation.
//
// db MUST be authenticated as a superuser, which can run every spec, or as a
// CREATEROLE NOSUPERUSER provisioner holding CREATE on the database, which
// needs three things on PostgreSQL 16+:
//   - spec.SkipFloorReassert (see that field for why);
//   - membership in MigratorRole WITH INHERIT TRUE, SET TRUE — SET for
//     CREATE SCHEMA ... AUTHORIZATION, INHERIT for ALTER DEFAULT PRIVILEGES
//     FOR ROLE and for the grants on the schema the migrator owns. A creator
//     is granted a role with ADMIN alone, so for a migrator this call creates,
//     set createrole_self_grant = 'set, inherit' on the provisioner
//     beforehand; for one created out of band (SkipMigratorRole), a DBA runs
//     GRANT <migrator> TO <provisioner> WITH INHERIT TRUE, SET TRUE once;
//   - ADMIN on every role it alters (a password or search_path), which it holds
//     on the roles it created itself.
//
// The migrator and runtime roles created here cannot self-provision: they
// are denied SUPERUSER, CREATEDB, CREATEROLE, BYPASSRLS, and REPLICATION
// per the deliverables of #378.
//
// Each statement lands independently here: db is a connection, not a
// transaction, so a partial-progress failure leaves the steps that already
// succeeded in place. Callers should rerun the same spec to converge; the
// idempotent template makes that safe. Nothing in the emitted list forces
// that mode — use ProvisionPGRolesTx to run the same list inside a
// transaction the caller owns.
func ProvisionPGRoles(ctx context.Context, db *sql.DB, spec *PGRoleSpec) error {
	if spec == nil {
		return errors.New("migration: ProvisionPGRoles requires a non-nil *PGRoleSpec")
	}
	if db == nil {
		return errors.New("migration: ProvisionPGRoles requires a non-nil *sql.DB")
	}
	return provisionPGRoles(ctx, spec, func(ctx context.Context, stmt string) error {
		_, err := db.ExecContext(ctx, stmt)
		return err
	})
}

// ProvisionPGRolesTx applies the same role-pair + schema list as
// ProvisionPGRoles, but against a caller-owned database.Executor, so
// provisioning can ride the transaction that also creates the tenant's tables,
// ledger and registry row. database.Tx and database.Interface both satisfy
// database.Executor as they stand, so the caller hands over the transaction (or
// the connection) it already holds without an adapter.
//
// Every statement emitted here is ordinary transactional DDL, and CREATE ROLE
// is not among the statements PostgreSQL refuses inside a transaction block;
// the full list and the argument are in wiki/migration_provisioning.md.
//
// exec MUST be authenticated as described on ProvisionPGRoles; a typed-nil
// executor is refused before any statement runs, like a nil interface. A plain
// database.Interface connection also satisfies database.Executor; passed one,
// each statement lands independently exactly as on the ProvisionPGRoles path,
// with the same rerun-to-converge guidance. On a real transaction that guidance does not apply at all: a failed
// statement puts the transaction in a failed block, every later command is
// rejected with 25P02 until the block is ended (or rolled back to a savepoint
// taken before the failure — the one way partial state can survive), and
// ending it discards it.
func ProvisionPGRolesTx(ctx context.Context, exec database.Executor, spec *PGRoleSpec) error {
	if spec == nil {
		return errors.New("migration: ProvisionPGRolesTx requires a non-nil *PGRoleSpec")
	}
	if isNilExecutor(exec) {
		return errors.New("migration: ProvisionPGRolesTx requires a non-nil database.Executor")
	}
	return provisionPGRoles(ctx, spec, func(ctx context.Context, stmt string) error {
		_, err := exec.Exec(ctx, stmt)
		return err
	})
}

// isNilExecutor reports whether exec is unusable: a nil interface, or a non-nil
// interface holding a nil pointer (or other nil-able kind). The second case
// would otherwise panic inside the statement loop instead of being refused at
// the door. Mirrors httpclient.isNilLogger.
func isNilExecutor(exec database.Executor) bool {
	if exec == nil {
		return true
	}
	v := reflect.ValueOf(exec)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan, reflect.Func, reflect.Slice, reflect.UnsafePointer:
		return v.IsNil()
	default:
		return false
	}
}

// provisionPGRoles validates spec and runs the composed statement list through
// run, in order. Both exported doors funnel through here so the statement list,
// its order, and the error wrap cannot drift between them. spec is assumed
// non-nil; run is assumed non-nil.
func provisionPGRoles(ctx context.Context, spec *PGRoleSpec, run func(ctx context.Context, stmt string) error) error {
	if err := spec.Validate(); err != nil {
		return err
	}

	stmts, err := buildPGRoleStatements(spec)
	if err != nil {
		return err
	}
	for i, stmt := range stmts {
		if err := run(ctx, stmt); err != nil {
			return fmt.Errorf("migration: provisioning step %d (%s) failed: %w",
				i, summarizeStmt(stmt), err)
		}
	}
	return nil
}

// PGRoleProvisioningSQL returns the SQL statements that ProvisionPGRoles
// would execute for spec, in order. Use this when operators want to inspect
// or apply the provisioning manually via psql, or feed it into their own
// migration runner (Flyway, Liquibase) rather than the Go helper. The
// executing role needs the privileges listed on ProvisionPGRoles.
//
// Returns Validate's error when spec fails it — ErrInvalidPGIdentifier,
// ErrPGRolePasswordHasControlChar, ErrPGRolePasswordNotSCRAMSafe,
// ErrUnknownPGPasswordFormat or ErrPGRoleSkippedMigratorHasPassword — or an
// error when a SCRAM-SHA-256 verifier cannot be computed. The returned slice
// does not include trailing semicolons; callers concatenating them into a
// single script should add separators themselves.
//
// SECURITY: when spec.MigratorPassword or spec.RuntimePassword is non-empty,
// the returned statements include a credential literal
// (`ALTER ROLE "..." PASSWORD '<secret>'`, or `E'<secret>'` when the password
// holds a backslash): the password in clear in plaintext mode, its
// SCRAM-SHA-256 verifier in PGPasswordSCRAMSHA256 mode. A verifier is
// still a credential — it allows offline password guessing and impersonating
// the server to a client. Treat the returned slice as a sensitive value: do not
// echo it to logs, CI build artifacts, or anywhere the original credential
// wouldn't be acceptable. Callers preparing scripts for review should redact
// the literal before persisting to disk. In SCRAM-SHA-256 mode each call salts
// afresh, so the verifier text differs between calls for the same spec.
func PGRoleProvisioningSQL(spec *PGRoleSpec) ([]string, error) {
	if spec == nil {
		return nil, errors.New("migration: PGRoleProvisioningSQL requires a non-nil *PGRoleSpec")
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return buildPGRoleStatements(spec)
}

// buildPGRoleStatements composes the ordered statement list. Spec is assumed
// to be non-nil and Validate()-clean. The only error is a failure to render a
// SCRAM-SHA-256 verifier; a password is never emitted in plaintext instead.
func buildPGRoleStatements(spec *PGRoleSpec) ([]string, error) {
	schema := quotePGIdent(spec.Schema)
	migrator := quotePGIdent(spec.MigratorRole)
	runtime := quotePGIdent(spec.RuntimeRole)

	type managedRole struct {
		quotedIdent string
		password    string
	}
	roles := make([]managedRole, 0, 2)
	if !spec.SkipMigratorRole {
		roles = append(roles, managedRole{migrator, spec.MigratorPassword})
	}
	roles = append(roles, managedRole{runtime, spec.RuntimePassword})

	// Pre-size for the worst case: 2 roles × (create + lockdown + password) + 8 schema/grant/search_path statements.
	stmts := make([]string, 0, 2*3+8)
	for _, r := range roles {
		if spec.SkipFloorReassert {
			stmts = append(stmts, buildRoleCreate(r.quotedIdent))
		} else {
			stmts = append(stmts, buildRoleCreateAndLockdown(r.quotedIdent)...)
		}
		if r.password != "" {
			literal, err := passwordLiteral(spec.PasswordFormat, r.password)
			if err != nil {
				return nil, err
			}
			stmts = append(stmts, fmt.Sprintf(
				`ALTER ROLE %s PASSWORD %s`,
				r.quotedIdent, quotePGStringLiteral(literal),
			))
		}
	}

	stmts = append(stmts,
		fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s`, schema, migrator),
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, schema, runtime),
		// Existing-object grants — required when reprovisioning a schema
		// that already contains tables created out-of-band.
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %s TO %s`, schema, runtime),
		fmt.Sprintf(`GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %s TO %s`, schema, runtime),
		// Future-object grants — the AC-critical bit: ALTER DEFAULT PRIVILEGES
		// scoped to the migrator role + the tenant schema so tables created
		// by future Flyway migrations auto-grant to the runtime role.
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s`, migrator, schema, runtime),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO %s`, migrator, schema, runtime),
	)
	// Default search_path for both roles: without it, every unqualified
	// statement from either role resolves to public — migrations from the
	// migrator role land in the wrong schema (pre-#716 fallback), and
	// unqualified runtime queries silently miss tenant tables. A skipped
	// migrator keeps its own: the setting is cluster-wide, so a migrator shared
	// across tenants would otherwise point at whichever tenant ran last.
	for _, r := range roles {
		stmts = append(stmts, fmt.Sprintf(`ALTER ROLE %s SET search_path = %s`, r.quotedIdent, schema))
	}
	return stmts, nil
}

// passwordLiteral returns what ALTER ROLE ... PASSWORD carries for password:
// the password itself in plaintext mode, or in SCRAM-SHA-256 mode its verifier
// under a fresh random salt, so every call yields a different string.
func passwordLiteral(format PGPasswordFormat, password string) (string, error) {
	if format == PGPasswordSCRAMSHA256 {
		return scramPasswordLiteral(password)
	}
	return password, nil
}

func scramPasswordLiteral(password string) (string, error) {
	salt := make([]byte, pgSCRAMSaltLen)
	rand.Read(salt) // never returns an error since Go 1.24: it crashes the program instead
	verifier, err := scramSHA256Verifier(password, salt, pgSCRAMIterations)
	if err != nil {
		return "", fmt.Errorf("migration: computing a SCRAM verifier: %w", err)
	}
	return verifier, nil
}

// buildRoleCreateAndLockdown returns the two-statement idempotent template
// that creates a role (if missing) and snaps its attribute floor back to the
// locked-down baseline. Used for both the migrator and runtime roles since
// both share the same NO* attribute requirements.
//
// The CREATE is wrapped in a nested BEGIN/EXCEPTION block that swallows both
// duplicate_object (42710) and unique_violation (23505) rather than checking
// pg_roles first: the check-then-create form races when two provisioners run
// concurrently for the same role name. If the role is already committed the
// CREATE raises duplicate_object; if two sessions both pass CREATE ROLE's
// internal existence check and then collide on the pg_authid rolname unique
// index, the loser raises unique_violation instead — so both must be swallowed
// for the concurrent path to be safe. The ALTER on the next statement
// re-applies the attribute floor on every run so manual drift (e.g. someone ran
// ALTER ROLE ... SUPERUSER) snaps back.
func buildRoleCreateAndLockdown(quotedIdent string) []string {
	return []string{
		buildRoleCreate(quotedIdent),
		fmt.Sprintf(`ALTER ROLE %s %s`, quotedIdent, pgRoleLockdownAttrs),
	}
}

// pgRoleLockdownAttrs is the attribute floor every role the template creates
// starts at.
const pgRoleLockdownAttrs = "NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"

// buildRoleCreate returns the race-safe CREATE ROLE block alone, the first
// statement of buildRoleCreateAndLockdown.
func buildRoleCreate(quotedIdent string) string {
	return fmt.Sprintf(`DO $$ BEGIN
  BEGIN
    CREATE ROLE %s LOGIN %s;
  EXCEPTION WHEN duplicate_object OR unique_violation THEN
    NULL; -- another provisioner created it concurrently; not an error
  END;
END $$`, quotedIdent, pgRoleLockdownAttrs)
}

// ErrPGRoleFloorViolated is returned by CheckPGRoleFloor when a role holds an
// attribute the provisioning floor denies; the message names each one.
var ErrPGRoleFloorViolated = errors.New("migration: role holds attributes above the provisioning floor")

// ErrPGRoleNotFound is returned by CheckPGRoleFloor when no role has the name.
var ErrPGRoleNotFound = errors.New("migration: role not found")

// pgRoleFloorSQL reads the five attributes the provisioning floor denies, in
// the order CheckPGRoleFloor names them.
const pgRoleFloorSQL = `SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls
FROM pg_catalog.pg_roles WHERE rolname = $1`

// CheckPGRoleFloor reports whether role still sits at the attribute floor the
// provisioning template creates roles with: no SUPERUSER, CREATEDB, CREATEROLE,
// REPLICATION or BYPASSRLS. It only reads pg_catalog.pg_roles, so a
// non-superuser provisioner can run it. With PGRoleSpec.SkipFloorReassert set,
// provisioning no longer repairs drift; this reports it instead.
//
// Returns an error for a nil db; ErrInvalidPGIdentifier when role fails the
// identifier floor or the reserved-name rule PGRoleSpec.Validate applies
// (before any query); ErrPGRoleNotFound when no role has the name; the wrapped
// driver error when the read fails; or ErrPGRoleFloorViolated naming every
// attribute held above the floor.
func CheckPGRoleFloor(ctx context.Context, db *sql.DB, role string) error {
	if db == nil {
		return errors.New("migration: CheckPGRoleFloor requires a non-nil *sql.DB")
	}
	if err := checkPGIdentifierFloor("role", role); err != nil {
		return fmt.Errorf("%w: role=%q: %w", ErrInvalidPGIdentifier, role, err)
	}

	var super, createDB, createRole, replication, bypassRLS bool
	err := db.QueryRowContext(ctx, pgRoleFloorSQL, role).
		Scan(&super, &createDB, &createRole, &replication, &bypassRLS)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %q", ErrPGRoleNotFound, role)
	}
	if err != nil {
		return fmt.Errorf("migration: reading the attribute floor of role %q: %w", role, err)
	}

	var held []string
	for _, attr := range []struct {
		name string
		held bool
	}{
		{"SUPERUSER", super},
		{"CREATEDB", createDB},
		{"CREATEROLE", createRole},
		{"REPLICATION", replication},
		{"BYPASSRLS", bypassRLS},
	} {
		if attr.held {
			held = append(held, attr.name)
		}
	}
	if len(held) > 0 {
		return fmt.Errorf("%w: role %q holds %s", ErrPGRoleFloorViolated, role, strings.Join(held, ", "))
	}
	return nil
}

// quotePGIdent returns the PostgreSQL-safe quoted form of ident. Callers must
// have verified ident via identifier.Validate or PGRoleSpec.Validate first;
// the double-quote escaping here is belt-and-suspenders for the (regex-
// rejected) embedded-quote case.
func quotePGIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

// quotePGStringLiteral returns s as a PostgreSQL string literal that reads the
// same under either standard_conforming_strings setting. With it off, a backslash
// escapes the character after it, so a value holding one is written as an E'...'
// constant with its backslashes doubled, as libpq's PQescapeLiteral does.
func quotePGStringLiteral(s string) string {
	quoted := "'" + strings.ReplaceAll(s, `'`, `''`) + "'"
	if !strings.Contains(s, `\`) {
		return quoted
	}
	return "E" + strings.ReplaceAll(quoted, `\`, `\\`)
}

// summarizeStmt returns the first line of stmt, trimmed and truncated to 80
// chars, for use in provisioning error messages. Keeps the wrapping error
// short while still naming the failing statement.
//
// Delegates to sqlredact.Statement, the same helper the database tracking
// wrapper uses, so a failure on ALTER ROLE ... PASSWORD doesn't leak the
// resolved secret into the returned error string (which downstream callers may
// log) and the two redaction sites cannot drift. The scrub runs before the
// first-line split as well as before the 80-char truncation: either cut could
// remove the keyword sqlredact.Statement anchors on, and a password containing
// a newline would then put the leading line of the secret in the summary.
func summarizeStmt(stmt string) string {
	first := sqlredact.Statement(stmt)
	if idx := strings.IndexByte(first, '\n'); idx > 0 {
		first = first[:idx]
	}
	first = strings.TrimSpace(first)
	if len(first) > 80 {
		first = first[:80] + "..."
	}
	return first
}
