package commands

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // pgx stdlib driver for the control-plane *sql.DB
	"github.com/spf13/cobra"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database"
	"github.com/gaborage/go-bricks/migration"
)

// quiesceFlags layers the quiesce-specific flags on top of the shared
// tenant/credential resolution used to locate the control-plane database.
type quiesceFlags struct {
	common *CommonFlags
	table  string
	reason string
	ttl    time.Duration
}

// NewQuiesceCommand builds the `quiesce` parent with set/clear/status children.
//
// DESIGN NOTE: the control-plane quiesce_flags table is located via the SAME
// tenant/credential resolution as the migrate commands — the operator names
// the control-plane target with --tenant and supplies its credentials. v1
// assumes a single "global" scope row living in that database. An
// alternative is a dedicated control-plane connection flag; chosen the reuse
// path to avoid new credential surface.
func NewQuiesceCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quiesce",
		Short: "Set, clear, or query the deployment quiesce flag",
		Long: `Manage the deployment quiesce flag in the control-plane database.

While set, provisioning workers park pending jobs and MigrateAll stops
dispatching new tenants; in-flight work drains. The flag auto-releases at its
TTL (crash-safe) and can be cleared by any operator.`,
		Args: noArgs,
		// Runnable so noArgs fires; a bare `quiesce` still answers with help.
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newQuiesceSetCommand(), newQuiesceClearCommand(), newQuiesceStatusCommand())
	return cmd
}

// Quiesce subcommand names, named so the registration and the Use fields stay
// in sync (and to keep the repeated "status" literal out of production code).
const (
	useQuiesceSet    = "set"
	useQuiesceClear  = "clear"
	useQuiesceStatus = "status"
)

func newQuiesceSetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   useQuiesceSet,
		Short: "Activate (or renew) the deployment quiesce flag",
		Args:  noArgs,
	}
	flags := addQuiesceFlags(cmd)
	cmd.Flags().StringVar(&flags.reason, "reason", "", "Operator-supplied reason recorded with the flag and audit event")
	cmd.Flags().DurationVar(&flags.ttl, "ttl", 0, "Auto-release TTL (0 = default 30m, clamped to 2h)")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return withControlPlaneController(cmd, flags, func(ctx context.Context, ctrl migration.QuiesceController) error {
			return runQuiesceSet(ctx, cmd.OutOrStdout(), ctrl, flags)
		})
	}
	return cmd
}

func newQuiesceClearCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   useQuiesceClear,
		Short: "Deactivate the deployment quiesce flag (operator override)",
		Args:  noArgs,
	}
	flags := addQuiesceFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return withControlPlaneController(cmd, flags, func(ctx context.Context, ctrl migration.QuiesceController) error {
			return runQuiesceClear(ctx, cmd.OutOrStdout(), ctrl, flags.common.AppliedBy, flags.common.JSON)
		})
	}
	return cmd
}

func newQuiesceStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   useQuiesceStatus,
		Short: "Show the deployment quiesce flag status",
		Args:  noArgs,
	}
	flags := addQuiesceFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return withControlPlaneController(cmd, flags, func(ctx context.Context, ctrl migration.QuiesceController) error {
			return runQuiesceStatus(ctx, cmd.OutOrStdout(), ctrl, flags.common.JSON)
		})
	}
	return cmd
}

// addQuiesceFlags attaches the shared tenant/credential flags plus --table and
// --applied-by (the audited principal), returning the quiesce flag bundle.
func addQuiesceFlags(cmd *cobra.Command) *quiesceFlags {
	common := addCommonFlags(cmd)
	qf := &quiesceFlags{common: common}
	cmd.Flags().StringVar(&qf.table, "table", migration.DefaultQuiesceTable, "Control-plane quiesce table name")
	return qf
}

// runQuiesceSet activates the flag and prints the resulting status. Separated
// from the cobra wiring so it can be unit-tested against any QuiesceController.
func runQuiesceSet(ctx context.Context, out io.Writer, ctrl migration.QuiesceController, flags *quiesceFlags) error {
	st, err := ctrl.Set(ctx, migration.QuiesceSetOptions{
		By:     flags.common.AppliedBy,
		Reason: flags.reason,
		TTL:    flags.ttl,
	})
	if err != nil {
		return fmt.Errorf("quiesce set: %w", err)
	}
	return renderStatus(out, st, flags.common.JSON, "Quiesce flag set.")
}

// runQuiesceClear clears the flag, mapping the "nothing active" sentinel to a
// clean, non-error message.
func runQuiesceClear(ctx context.Context, out io.Writer, ctrl migration.QuiesceController, by string, asJSON bool) error {
	st, err := ctrl.Clear(ctx, by)
	if errors.Is(err, migration.ErrQuiesceNotSet) {
		// No-op clear: still emit machine-readable output under --json (a
		// zero/not-quiesced status), matching the status command's shape.
		if asJSON {
			return renderStatus(out, &migration.QuiesceStatus{}, true, "")
		}
		_, werr := fmt.Fprintln(out, "No active quiesce flag to clear.")
		return werr
	}
	if err != nil {
		return fmt.Errorf("quiesce clear: %w", err)
	}
	return renderStatus(out, st, asJSON, "Quiesce flag cleared.")
}

// runQuiesceStatus prints the current status (text or JSON).
func runQuiesceStatus(ctx context.Context, out io.Writer, gate migration.QuiesceGate, asJSON bool) error {
	st, err := gate.Query(ctx)
	if err != nil {
		return fmt.Errorf("quiesce status: %w", err)
	}
	return renderStatus(out, st, asJSON, "")
}

// renderStatus prints a QuiesceStatus as text (with an optional headline) or as
// a JSON object. Extracted so the three subcommands render consistently.
func renderStatus(out io.Writer, st *migration.QuiesceStatus, asJSON bool, headline string) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(quiesceStatusJSONFrom(st))
	}
	if headline != "" {
		if _, err := fmt.Fprintln(out, headline); err != nil {
			return err
		}
	}
	state := "not quiesced"
	switch {
	case st.Active:
		state = "ACTIVE"
	case st.Expired:
		state = "expired (auto-released)"
	case st.ClearedAt != nil:
		state = "cleared"
	}
	_, err := fmt.Fprintf(out, "state=%s set_by=%q reason=%q expires_at=%s\n",
		state, st.SetBy, st.Reason, formatTime(st.ExpiresAt))
	return err
}

// quiesceStatusJSON is the stable JSON shape emitted by --json.
type quiesceStatusJSON struct {
	Active    bool   `json:"active"`
	Expired   bool   `json:"expired"`
	Cleared   bool   `json:"cleared"`
	SetBy     string `json:"setBy"`
	Reason    string `json:"reason"`
	SetAt     string `json:"setAt,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	ClearedAt string `json:"clearedAt,omitempty"`
}

func quiesceStatusJSONFrom(st *migration.QuiesceStatus) quiesceStatusJSON {
	j := quiesceStatusJSON{
		Active: st.Active, Expired: st.Expired, Cleared: st.ClearedAt != nil,
		SetBy: st.SetBy, Reason: st.Reason,
		SetAt: formatTime(st.SetAt), ExpiresAt: formatTime(st.ExpiresAt),
	}
	if st.ClearedAt != nil {
		j.ClearedAt = formatTime(*st.ClearedAt)
	}
	return j
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// controllerOpener resolves the control-plane database and returns a ready
// QuiesceController plus a close func. It is a package var so tests can inject
// an in-memory controller and exercise the full command path without a DB; the
// production value below opens a real pgx connection.
var controllerOpener = func(ctx context.Context, flags *CommonFlags, table string) (migration.QuiesceController, func(), error) {
	db, closeDB, err := openControlPlaneDB(ctx, flags)
	if err != nil {
		return nil, nil, err
	}
	ctrl, err := migration.NewPostgresQuiesceController(db, table)
	if err != nil {
		closeDB()
		// An unusable --table is misuse, and the controller does not exist yet.
		return nil, nil, markNothingAttempted(err)
	}
	// Emit quiesce.set / quiesce.cleared as the migrate path emits migration.applied:
	// a structured JSON log line on stdout; the span goes to the global no-op provider.
	ctrl.WithAudit(migration.NewEmitter(newCLILogger(flags), nil))
	return ctrl, closeDB, nil
}

// withControlPlaneController resolves flags, obtains the control-plane
// controller via controllerOpener, ensures the table exists, and invokes fn.
// The controller's resources are released on return.
func withControlPlaneController(cmd *cobra.Command, flags *quiesceFlags, fn func(context.Context, migration.QuiesceController) error) error {
	if err := resolveFlags(cmd, flags.common); err != nil {
		// Flag resolution failing is a misuse: nothing was attempted.
		return markNothingAttempted(err)
	}
	ctx := cmd.Context()

	ctrl, closeFn, err := controllerOpener(ctx, flags.common, flags.table)
	if err != nil {
		return err
	}
	defer closeFn()

	if err := ctrl.CreateTable(ctx); err != nil {
		return err
	}
	return fn(ctx, ctrl)
}

// openControlPlaneDB resolves the --tenant target's database config via the
// existing credential machinery and opens a pgx *sql.DB to it.
func openControlPlaneDB(ctx context.Context, flags *CommonFlags) (db *sql.DB, closeFn func(), err error) {
	if flags.Tenant == "" {
		return nil, nil, markNothingAttempted(errors.New("quiesce requires --tenant naming the control-plane database target"))
	}
	// Everything below happens before the controller exists, so a failure here
	// dispatched nothing and touched nothing.
	fileStore, err := maybeLoadFileStore(flags)
	if err != nil {
		return nil, nil, markNothingAttempted(err)
	}
	provider, err := buildConfigProvider(ctx, flags, fileStore)
	if err != nil {
		return nil, nil, markNothingAttempted(err)
	}
	dbCfg, err := resolveControlPlaneConfig(ctx, provider, flags.Tenant)
	if err != nil {
		return nil, nil, markNothingAttempted(err)
	}

	opened, err := sql.Open("pgx", controlPlaneDSN(dbCfg))
	if err != nil {
		return nil, nil, markNothingAttempted(fmt.Errorf("open control-plane db: %w", err))
	}
	if err := opened.PingContext(ctx); err != nil {
		_ = opened.Close()
		var parseErr *pgconn.ParseConfigError
		if errors.As(err, &parseErr) {
			return nil, nil, markNothingAttempted(&controlPlaneParseError{tenant: flags.Tenant, err: err})
		}
		return nil, nil, markNothingAttempted(fmt.Errorf("connect control-plane db: %w", err))
	}
	return opened, func() { _ = opened.Close() }, nil
}

// controlPlaneParseError reports a connection string pgx cannot parse without
// rendering it: pgx masks the password in its own text only on a best-effort
// basis. pgx's error stays reachable through errors.As.
type controlPlaneParseError struct {
	tenant string
	err    error
}

func (e *controlPlaneParseError) Error() string {
	return fmt.Sprintf("connect control-plane db for tenant %q: failed to parse PostgreSQL connection string", e.tenant)
}

func (e *controlPlaneParseError) Unwrap() error { return e.err }

// resolveControlPlaneConfig resolves the tenant's database section and checks it is a
// usable PostgreSQL control-plane target.
func resolveControlPlaneConfig(ctx context.Context, provider database.DBConfigProvider, tenant string) (*config.DatabaseConfig, error) {
	dbCfg, err := provider.DBConfig(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("resolve control-plane db config for %q: %w", tenant, err)
	}
	if dbCfg == nil {
		// Local error: this module pins a RELEASED go-bricks, so database.ErrNoDatabaseConfig
		// does not exist here until the next tag — switching to it rides the pin bump.
		return nil, fmt.Errorf("resolve control-plane db config for %q: provider returned no configuration", tenant)
	}
	if dbCfg.Type != "" && dbCfg.Type != config.PostgreSQL {
		return nil, errors.New("quiesce is PostgreSQL-only in v1; the control-plane target's type is not postgresql")
	}
	return dbCfg, nil
}

// dsnHostPort joins host and port for a postgres:// URL, bracketing a bare IPv6
// literal. Any other host is left as written: pgx also reads a comma-separated
// list here, whose entries may carry their own ports.
func dsnHostPort(host string, port int) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return host + ":" + strconv.Itoa(port)
}

// controlPlaneDSN builds a pgx DSN, mirroring the framework's database/postgresql
// connector: an explicit ConnectionString wins verbatim; otherwise the URL is
// assembled from the discrete fields with credentials URL-encoded (so special
// characters in the password can't corrupt the URL, and the password is never
// logged). TLS material (sslmode plus sslrootcert/sslcert/sslkey) is set only when
// the operator configured it — never a forced plaintext downgrade. Wiring the CA
// and client cert/key (not just sslmode) is required so the control-plane connection
// is actually authenticated/mTLS, matching the framework connector (ADR-027).
// Query values carry a space as %20, never "+", since pgx >= v5.11 parses the URI
// with libpq's rules, where "+" is a literal character.
func controlPlaneDSN(c *config.DatabaseConfig) string {
	if c.ConnectionString != "" {
		return c.ConnectionString
	}
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.Username, c.Password),
		Host:   dsnHostPort(c.Host, c.Port),
		Path:   c.Database,
	}
	q := url.Values{}
	if c.TLS.Mode != "" {
		q.Set("sslmode", c.TLS.Mode)
	}
	if c.TLS.CAFile != "" {
		q.Set("sslrootcert", c.TLS.CAFile)
	}
	if c.TLS.CertFile != "" {
		q.Set("sslcert", c.TLS.CertFile)
	}
	if c.TLS.KeyFile != "" {
		q.Set("sslkey", c.TLS.KeyFile)
	}
	// Encode is HTML form encoding, which writes a space as "+"; only a space does,
	// since a literal "+" becomes %2B. Empty values encode to "".
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	return u.String()
}
