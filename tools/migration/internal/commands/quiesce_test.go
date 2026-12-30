package commands

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/migration"
	gbtesting "github.com/gaborage/go-bricks/testing"
)

func TestRunQuiesceSetActivatesAndRenders(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	var out bytes.Buffer
	flags := &quiesceFlags{common: &CommonFlags{AppliedBy: "op@ci"}, reason: "deploy-7", ttl: time.Hour}

	require.NoError(t, runQuiesceSet(context.Background(), &out, ctrl, flags))
	assert.Contains(t, out.String(), "Quiesce flag set")
	assert.Contains(t, out.String(), "ACTIVE")
	assert.Contains(t, out.String(), "op@ci")

	set, _ := ctrl.IsSet(context.Background())
	assert.True(t, set)
}

func TestRunQuiesceSetRejectsNegativeTTL(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	var out bytes.Buffer
	flags := &quiesceFlags{common: &CommonFlags{AppliedBy: "op"}, ttl: -time.Second}

	err := runQuiesceSet(context.Background(), &out, ctrl, flags)
	require.Error(t, err)
	assert.ErrorIs(t, err, migration.ErrInvalidQuiesceTTL)
}

func TestRunQuiesceClearWhenActive(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	_, err := ctrl.Set(context.Background(), migration.QuiesceSetOptions{By: "op", TTL: time.Hour})
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runQuiesceClear(context.Background(), &out, ctrl, "ops", false))
	assert.Contains(t, out.String(), "cleared")

	set, _ := ctrl.IsSet(context.Background())
	assert.False(t, set)
}

func TestRunQuiesceClearWhenInactivePrintsCleanMessage(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	var out bytes.Buffer

	require.NoError(t, runQuiesceClear(context.Background(), &out, ctrl, "ops", false),
		"clearing nothing is not an error at the CLI layer")
	assert.Contains(t, out.String(), "No active quiesce flag")
}

func TestRunQuiesceStatusJSON(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	_, err := ctrl.Set(context.Background(), migration.QuiesceSetOptions{By: "op@ci", Reason: "r", TTL: time.Hour})
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runQuiesceStatus(context.Background(), &out, ctrl, true))
	assert.Contains(t, out.String(), `"active": true`)
	assert.Contains(t, out.String(), `"setBy": "op@ci"`)
}

func TestRunQuiesceStatusTextNotQuiesced(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	var out bytes.Buffer
	require.NoError(t, runQuiesceStatus(context.Background(), &out, ctrl, false))
	assert.Contains(t, out.String(), "not quiesced")
}

func TestNewQuiesceCommandWiresSubcommands(t *testing.T) {
	cmd := NewQuiesceCommand()
	have := map[string]bool{}
	for _, c := range cmd.Commands() {
		have[c.Name()] = true
	}
	for _, want := range []string{"set", "clear", "status"} {
		assert.True(t, have[want], "quiesce must have a %q subcommand", want)
	}
	// --table is on each child.
	for _, c := range cmd.Commands() {
		assert.NotNil(t, c.Flags().Lookup("table"), "%s must have --table", c.Name())
	}
}

func TestControlPlaneDSN(t *testing.T) {
	base := &config.DatabaseConfig{
		Host: "db.internal", Port: 5432, Database: "ctl",
		Username: "migrator", Password: "p@ss:w/rd?", // special chars must be URL-encoded
	}

	// No TLS.Mode → sslmode omitted (never a forced plaintext downgrade); creds encoded.
	dsn := controlPlaneDSN(base)
	assert.Contains(t, dsn, "postgres://")
	assert.Contains(t, dsn, "@db.internal:5432/ctl")
	assert.NotContains(t, dsn, "sslmode", "sslmode must be omitted when TLS.Mode is unset")
	assert.NotContains(t, dsn, "p@ss:w/rd?", "raw special-char password must be percent-encoded")
	assert.Contains(t, dsn, "migrator:")

	// TLS.Mode is honored, matching the framework connector.
	withTLS := *base
	withTLS.TLS.Mode = "require"
	assert.Contains(t, controlPlaneDSN(&withTLS), "sslmode=require")

	// Full TLS material (CA + client cert/key) must be wired so the control-plane
	// connection is authenticated/mTLS — not just sslmode (ADR-027). Assert the encoded
	// literals: a form-decoding oracle reads "+" back as a space and hides the pgx
	// v5.11 bug (see TestControlPlaneDSNRoundTripsThroughPgx).
	fullTLS := *base
	fullTLS.TLS.Mode = "verify-full"
	fullTLS.TLS.CAFile = "/etc/ssl/ca.pem"
	fullTLS.TLS.CertFile = "/etc/ssl/client.crt"
	fullTLS.TLS.KeyFile = "/etc/ssl/client.key"
	fullDSN := controlPlaneDSN(&fullTLS)
	assert.Contains(t, fullDSN, "sslmode=verify-full")
	assert.Contains(t, fullDSN, "sslrootcert=%2Fetc%2Fssl%2Fca.pem")
	assert.Contains(t, fullDSN, "sslcert=%2Fetc%2Fssl%2Fclient.crt")
	assert.Contains(t, fullDSN, "sslkey=%2Fetc%2Fssl%2Fclient.key")

	// An explicit ConnectionString wins verbatim.
	assert.Equal(t, "postgres://verbatim/x",
		controlPlaneDSN(&config.DatabaseConfig{ConnectionString: "postgres://verbatim/x"}))
}

// testCAPEM issues one self-signed certificate for the whole test: pgx only
// PEM-decodes the CA file and parses it, so the key algorithm and the x509
// extensions are irrelevant, and an ECDSA key keeps the cost negligible.
func testCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := gbtesting.SelfSignedCert(t, key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

// writeTestCA writes caPEM as ca.pem inside dir, creating dir if needed, and
// returns the certificate path.
func writeTestCA(t *testing.T, dir string, caPEM []byte) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	path := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(path, caPEM, 0o600))
	return path
}

// TestControlPlaneDSNRoundTripsThroughPgx uses pgx's own URI parser as the oracle:
// pgx >= v5.11.0 follows libpq's rules, where "+" is a literal character and only
// %XX escapes decode, so a TLS file path containing a space must be encoded as %20
// or ParseConfig opens the wrong file ("unable to read CA file").
func TestControlPlaneDSNRoundTripsThroughPgx(t *testing.T) {
	tests := []struct {
		name  string
		caDir string // relative to t.TempDir(); empty means no TLS material
	}{
		{name: "plain"},
		{name: "ca_path_with_space", caDir: "my certs"},
		{name: "ca_path_with_ampersand_equals", caDir: "a&b=c"},
		{name: "literal_plus_in_path", caDir: "a+b"},
	}
	caPEM := testCAPEM(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.DatabaseConfig{
				Host: "db.internal", Port: 5432, Database: "ctl",
				Username: "migrator", Password: "p@ss:w/rd?",
			}
			if tt.caDir != "" {
				cfg.TLS.Mode = "verify-ca"
				cfg.TLS.CAFile = writeTestCA(t, filepath.Join(t.TempDir(), tt.caDir), caPEM)
			}

			connCfg, err := pgx.ParseConfig(controlPlaneDSN(cfg))
			require.NoError(t, err)
			assert.Equal(t, "db.internal", connCfg.Host)
			assert.Equal(t, uint16(5432), connCfg.Port)
			assert.Equal(t, "migrator", connCfg.User)
			assert.Equal(t, "p@ss:w/rd?", connCfg.Password)
			assert.Equal(t, "ctl", connCfg.Database)
			require.NotNil(t, connCfg.TLSConfig, "pgx always builds a TLSConfig; libpq's default sslmode is prefer")
			if tt.caDir == "" {
				// No TLS material configured: pgx falls back to libpq's "prefer", which
				// encrypts opportunistically without verifying the server certificate.
				assert.True(t, connCfg.TLSConfig.InsecureSkipVerify, "prefer must not verify")
				assert.Nil(t, connCfg.TLSConfig.RootCAs, "no CA file must leave the root pool empty")
				return
			}
			// verify-ca checks the chain but not the hostname, so pgx skips the stdlib
			// verification and installs its own callback; the CA pool is the proof the
			// file at the encoded path was actually read.
			assert.NotNil(t, connCfg.TLSConfig.RootCAs, "the configured CA file must reach the root pool")
			assert.NotNil(t, connCfg.TLSConfig.VerifyPeerCertificate, "verify-ca must install a chain check")
		})
	}
}

func TestControlPlaneDSNAcceptsAnIPv6Host(t *testing.T) {
	for _, host := range []string{"fd00::7", "[fd00::7]"} {
		t.Run(host, func(t *testing.T) {
			dsn := controlPlaneDSN(&config.DatabaseConfig{
				Host: host, Port: 5432, Database: "ctl", Username: "migrator", Password: "pw",
			})

			connCfg, err := pgx.ParseConfig(dsn)
			require.NoError(t, err)
			assert.Equal(t, "fd00::7", connCfg.Host)
			assert.Equal(t, uint16(5432), connCfg.Port)
		})
	}
}

func TestControlPlaneDSNKeepsAHostList(t *testing.T) {
	dsn := controlPlaneDSN(&config.DatabaseConfig{
		Host: "a:5433,[fd00::7]:5434,b", Port: 5432, Database: "ctl", Username: "migrator", Password: "pw",
	})

	connCfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	got := []string{net.JoinHostPort(connCfg.Host, strconv.Itoa(int(connCfg.Port)))}
	for _, fb := range connCfg.Fallbacks {
		if hp := net.JoinHostPort(fb.Host, strconv.Itoa(int(fb.Port))); hp != got[len(got)-1] {
			got = append(got, hp)
		}
	}
	assert.Equal(t, []string{"a:5433", "[fd00::7]:5434", "b:5432"}, got)
}

func TestOpenControlPlaneDBRequiresTenant(t *testing.T) {
	_, _, err := openControlPlaneDB(context.Background(), &CommonFlags{}) // no Tenant
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestQuiesceSetWithoutSourceFails(t *testing.T) {
	cmd := NewQuiesceCommand()
	cmd.SetArgs([]string{"set", "--applied-by", "op"}) // no --tenant/--source-*
	cmd.SetContext(context.Background())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	require.Error(t, cmd.Execute(), "missing tenant/source must fail before touching the DB")
}

func TestQuiesceRejectsNonPostgresControlPlane(t *testing.T) {
	dir := t.TempDir()
	yaml := "multitenant:\n  enabled: true\n  tenants:\n    ora:\n      database:\n" +
		"        type: oracle\n        host: \"h\"\n        port: 1521\n" +
		"        username: \"u\"\n        password: \"p\"\n        database: \"d\"\n"
	path := filepath.Join(dir, "t.yaml")
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))

	cmd := NewQuiesceCommand()
	cmd.SetArgs([]string{
		"set", "--tenant", "ora", "--source-config", path,
		"--credentials-from", "config-file", "--applied-by", "op", "--ttl", "1h",
	})
	cmd.SetContext(context.Background())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "PostgreSQL-only",
		"a non-PostgreSQL control-plane target must be rejected before any DB connection")
}

// injectController points controllerOpener at ctrl for the duration of the test,
// so a quiesce command runs its whole path without a database.
func injectController(t *testing.T, ctrl migration.QuiesceController) {
	t.Helper()
	orig := controllerOpener
	controllerOpener = func(context.Context, *CommonFlags, string) (migration.QuiesceController, func(), error) {
		return ctrl, func() {}, nil
	}
	t.Cleanup(func() { controllerOpener = orig })
}

func TestQuiesceCommandPathWithInjectedController(t *testing.T) {
	mem := migration.NewMemoryQuiesceController()
	injectController(t, mem)

	run := func(args ...string) (string, error) {
		cmd := NewQuiesceCommand()
		cmd.SetArgs(append([]string{"--tenant", "cp"}, args...))
		cmd.SetContext(context.Background())
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("set", "--applied-by", "op", "--ttl", "1h")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Quiesce flag set")

	out, err = run("status", "--json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"active": true`)

	out, err = run("clear", "--applied-by", "ops")
	require.NoError(t, err, out)
	assert.Contains(t, out, "cleared")
}

// erroringController fails every read/write to exercise the CLI's error wrapping.
type erroringController struct{ err error }

func (e erroringController) IsSet(context.Context) (bool, error) { return false, e.err }
func (e erroringController) Query(context.Context) (*migration.QuiesceStatus, error) {
	return nil, e.err
}

func (e erroringController) Set(context.Context, migration.QuiesceSetOptions) (*migration.QuiesceStatus, error) {
	return nil, e.err
}

func (e erroringController) Clear(context.Context, string) (*migration.QuiesceStatus, error) {
	return nil, e.err
}
func (e erroringController) CreateTable(context.Context) error { return nil }

func TestRunQuiesceStatusReportsClearedState(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	_, err := ctrl.Set(context.Background(), migration.QuiesceSetOptions{By: "op", TTL: time.Hour})
	require.NoError(t, err)
	_, err = ctrl.Clear(context.Background(), "ops")
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runQuiesceStatus(context.Background(), &out, ctrl, false))
	assert.Contains(t, out.String(), "cleared", "a cleared (non-active) flag renders as cleared")
}

func TestRunQuiesceWrapsControllerErrors(t *testing.T) {
	boom := erroringController{err: errAssert}
	var out bytes.Buffer

	require.Error(t, runQuiesceStatus(context.Background(), &out, boom, false))
	require.Error(t, runQuiesceClear(context.Background(), &out, boom, "op", false))
	flags := &quiesceFlags{common: &CommonFlags{AppliedBy: "op"}, ttl: time.Hour}
	require.Error(t, runQuiesceSet(context.Background(), &out, boom, flags))
}

var errAssert = stringError("control-plane unavailable")

type stringError string

func (e stringError) Error() string { return string(e) }

func TestRunQuiesceStatusReportsExpiredState(t *testing.T) {
	now := time.Now().UTC()
	ctrl := migration.NewMemoryQuiesceController().WithClock(func() time.Time { return now })
	_, err := ctrl.Set(context.Background(), migration.QuiesceSetOptions{By: "op", TTL: time.Minute})
	require.NoError(t, err)
	ctrl.WithClock(func() time.Time { return now.Add(2 * time.Minute) }) // past TTL

	var out bytes.Buffer
	require.NoError(t, runQuiesceStatus(context.Background(), &out, ctrl, false))
	assert.Contains(t, out.String(), "expired")
}

func TestRunQuiesceStatusClearedJSON(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController()
	_, err := ctrl.Set(context.Background(), migration.QuiesceSetOptions{By: "op", TTL: time.Hour})
	require.NoError(t, err)
	_, err = ctrl.Clear(context.Background(), "ops")
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runQuiesceStatus(context.Background(), &out, ctrl, true))
	assert.Contains(t, out.String(), `"cleared": true`)
	assert.Contains(t, out.String(), `"clearedAt"`)
}

// createTableErrController embeds a working memory controller but fails the
// table-provisioning step, exercising withControlPlaneController's DDL guard.
type createTableErrController struct {
	*migration.MemoryQuiesceController
}

func (createTableErrController) CreateTable(context.Context) error { return stringError("ddl failed") }

func TestWithControlPlaneControllerCreateTableError(t *testing.T) {
	injectController(t, createTableErrController{migration.NewMemoryQuiesceController()})

	cmd := NewQuiesceCommand()
	cmd.SetArgs([]string{"status", "--tenant", "cp"})
	cmd.SetContext(context.Background())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	require.Error(t, cmd.Execute(), "a CreateTable failure must abort the command")
}

func TestRunQuiesceClearNoOpEmitsJSON(t *testing.T) {
	ctrl := migration.NewMemoryQuiesceController() // nothing set
	var out bytes.Buffer
	require.NoError(t, runQuiesceClear(context.Background(), &out, ctrl, "ops", true))
	assert.Contains(t, out.String(), `"active": false`, "clear --json must emit machine-readable output on the no-op path")
}

func TestResolveControlPlaneConfigRejectsNilConfig(t *testing.T) {
	boom := errors.New("vault down")
	tests := []struct {
		name     string
		provider *stubProvider
		errFrags []string
	}{
		{
			name:     "nil_config_and_nil_error",
			provider: &stubProvider{},
			errFrags: []string{"no configuration", "tenant-a"},
		},
		{
			name:     "provider_error",
			provider: &stubProvider{err: boom},
			errFrags: []string{"resolve control-plane db config for", "vault down"},
		},
		{
			name:     "non_postgresql_vendor",
			provider: &stubProvider{cfg: &config.DatabaseConfig{Type: "oracle"}},
			errFrags: []string{"PostgreSQL-only in v1"},
		},
		{
			name:     "postgresql_vendor",
			provider: &stubProvider{cfg: &config.DatabaseConfig{Type: config.PostgreSQL}},
		},
		{
			name:     "empty_vendor",
			provider: &stubProvider{cfg: &config.DatabaseConfig{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg *config.DatabaseConfig
			var err error
			require.NotPanics(t, func() {
				cfg, err = resolveControlPlaneConfig(context.Background(), tt.provider, "tenant-a")
			})
			if len(tt.errFrags) == 0 {
				require.NoError(t, err)
				assert.NotNil(t, cfg)
				return
			}
			require.Error(t, err)
			for _, frag := range tt.errFrags {
				assert.ErrorContains(t, err, frag)
			}
		})
	}
}

// runQuiesceStatusAgainst runs `quiesce status` through the real control-plane
// opener against a config file whose tenant carries dbYAML as its database section.
func runQuiesceStatusAgainst(t *testing.T, tenant, dbYAML string) error {
	t.Helper()
	path := writeTenantStoreYAMLContent(t,
		"multitenant:\n  enabled: true\n  tenants:\n    "+tenant+":\n      database:\n"+dbYAML)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	cmd := NewQuiesceCommand()
	cmd.SetArgs([]string{"status", "--tenant", tenant, "--source-config", path, "--credentials-from", "config-file"})
	cmd.SetContext(ctx)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd.Execute()
}

func TestOpenControlPlaneDBRendersFixedMessageOnParseFailure(t *testing.T) {
	const tenant = "cpctl"
	tests := []struct {
		name string
		dsn  string
	}{
		{name: "spaces_around_equals", dsn: "host=cpdb.example.internal user=u password = FAKEpw123 sslmode=verify-ful"},
		{name: "tabs_around_equals", dsn: "host=cpdb.example.internal user=u password\t=\tFAKEpw123 sslmode=verify-ful"},
		{name: "quoted_escaped_quote", dsn: `host=cpdb.example.internal user=u password='FAKE\'pw123 FAKEtail' sslmode=verify-ful`},
		{name: "backslash_escaped_space", dsn: `host=cpdb.example.internal user=u password=FAKE\ pw123 sslmode=verify-ful`},
		{name: "sslmode_typo", dsn: "host=cpdb.example.internal user=u password=FAKEpw123 sslmode=verify-ful"},
		{name: "url_form", dsn: "postgres://u:FAKEpw123@cpdb.example.internal:5432/d?sslmode=verify-ful"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := runQuiesceStatusAgainst(t, tenant,
				"        type: postgresql\n        connectionstring: "+strconv.Quote(tc.dsn)+"\n")
			require.Error(t, err)

			var parseErr *pgconn.ParseConfigError
			require.ErrorAs(t, err, &parseErr, "the case must be a real pgx parse failure")
			require.ErrorIs(t, err, migration.ErrNothingAttempted)
			assert.Equal(t, ExitNothingAttempted, ExitCode(err))

			msg := err.Error()
			assert.Contains(t, msg, `"`+tenant+`"`)
			for _, leak := range []string{"pw123", "FAKEtail", "cpdb.example.internal", "cannot parse"} {
				assert.NotContains(t, msg, leak)
			}
		})
	}
}

func TestOpenControlPlaneDBRendersConnectFailureAsBefore(t *testing.T) {
	tests := []struct {
		name  string
		dbCfg string
	}{
		{
			name: "fields_built_dsn",
			dbCfg: "        type: postgresql\n        host: \"127.0.0.1\"\n        port: 1\n" +
				"        username: \"u\"\n        password: \"FAKEpw123\"\n        database: \"d\"\n",
		},
		{
			name:  "parseable_connection_string",
			dbCfg: "        type: postgresql\n        connectionstring: \"host=127.0.0.1 port=1 user=u password=FAKEpw123 dbname=d\"\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := runQuiesceStatusAgainst(t, "cpctl", tc.dbCfg)
			require.Error(t, err)

			var parseErr *pgconn.ParseConfigError
			assert.NotErrorAs(t, err, &parseErr)
			require.ErrorIs(t, err, migration.ErrNothingAttempted)
			assert.Contains(t, err.Error(), "connect control-plane db: failed to connect to")
			assert.Contains(t, err.Error(), "127.0.0.1")
		})
	}
}

func TestResolveControlPlaneConfigDoesNotEchoTheRejectedType(t *testing.T) {
	secret := fakePassword("type-echo")
	provider := &stubProvider{cfg: &config.DatabaseConfig{Type: "postgresql://user:" + secret + "@db.internal:5432/app"}}

	_, err := resolveControlPlaneConfig(t.Context(), provider, "")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "PostgreSQL-only in v1")
	assert.NotContains(t, err.Error(), secret)
}
