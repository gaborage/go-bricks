package observability

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	gbtesting "github.com/gaborage/go-bricks/testing"
)

// TestOTLPHTTPExportersKeepEnvClientCertAndSignalPrecedence sets generic and per-signal env TLS
// channels that disagree: the export must trust the per-signal CA and present the per-signal
// client pair.
func TestOTLPHTTPExportersKeepEnvClientCertAndSignalPrecedence(t *testing.T) {
	for _, exp := range otlpExporterCases() {
		if !exp.http {
			continue
		}
		t.Run(exp.name, func(t *testing.T) {
			var mu sync.Mutex
			var presented [][]byte
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				mu.Lock()
				presented = append(presented, r.TLS.PeerCertificates[0].Raw)
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
			srv.StartTLS()
			t.Cleanup(srv.Close)

			wrongCA, _ := gbtesting.SelfSignedCertKeyPEM(t)
			genericCert, genericKey := gbtesting.SelfSignedCertKeyPEM(t)
			signalCert, signalKey := gbtesting.SelfSignedCertKeyPEM(t)

			clearOTLPEnv(t, exp.signal)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeTempFile(t, "generic-ca.pem", wrongCA))
			t.Setenv(otlpSignalEnv(exp.signal, "CERTIFICATE"), writeServerCAFile(t, srv))
			t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", writeTempFile(t, "generic.crt", genericCert))
			t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_KEY", writeTempFile(t, "generic.key", genericKey))
			t.Setenv(otlpSignalEnv(exp.signal, "CLIENT_CERTIFICATE"), writeTempFile(t, "signal.crt", signalCert))
			t.Setenv(otlpSignalEnv(exp.signal, "CLIENT_KEY"), writeTempFile(t, "signal.key", signalKey))

			export, err := exp.newExport(t, srv.URL, false, 0)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			require.NoError(t, export(ctx))

			want, _ := pem.Decode(signalCert)
			mu.Lock()
			defer mu.Unlock()
			require.NotEmpty(t, presented)
			for _, raw := range presented {
				assert.Equal(t, want.Bytes, raw, "the exporter did not present the per-signal client certificate")
			}
		})
	}
}

// parityExportTimeout bounds each parity export; a TLS verification failure is not retried, so
// only a hang reaches it.
const parityExportTimeout = 5 * time.Second

// tlsParityFixtures holds the env TLS file paths the parity scenarios combine.
type tlsParityFixtures struct {
	trustedCA, untrustedCA, missing string
	genericCert, genericKey         string
	signalCert, signalKey           string
	labels                          map[string]string
}

func newTLSParityFixtures(t *testing.T, caPath string) tlsParityFixtures {
	t.Helper()
	untrustedCA, _ := gbtesting.SelfSignedCertKeyPEM(t)
	genericCert, genericKey := gbtesting.SelfSignedCertKeyPEM(t)
	signalCert, signalKey := gbtesting.SelfSignedCertKeyPEM(t)
	label := func(certPEM []byte) string {
		block, _ := pem.Decode(certPEM)
		return string(block.Bytes)
	}
	return tlsParityFixtures{
		trustedCA:   caPath,
		untrustedCA: writeTempFile(t, "untrusted-ca.pem", untrustedCA),
		missing:     filepath.Join(t.TempDir(), "missing.pem"),
		genericCert: writeTempFile(t, "generic.crt", genericCert),
		genericKey:  writeTempFile(t, "generic.key", genericKey),
		signalCert:  writeTempFile(t, "signal.crt", signalCert),
		signalKey:   writeTempFile(t, "signal.key", signalKey),
		labels:      map[string]string{label(genericCert): "generic", label(signalCert): "signal"},
	}
}

// tlsParityScenario sets env TLS variables by suffix: a "SIGNAL_" prefix selects the per-signal
// form, anything else the generic one.
type tlsParityScenario struct {
	name string
	env  func(f tlsParityFixtures) map[string]string
}

func tlsParityScenarios() []tlsParityScenario {
	return []tlsParityScenario{
		{name: "generic_ca_only", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA}
		}},
		{name: "signal_ca_only", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"SIGNAL_CERTIFICATE": f.trustedCA}
		}},
		{name: "signal_ca_untrusted_generic_ca_trusted", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA, "SIGNAL_CERTIFICATE": f.untrustedCA}
		}},
		{name: "generic_ca_untrusted_signal_ca_trusted", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.untrustedCA, "SIGNAL_CERTIFICATE": f.trustedCA}
		}},
		{name: "generic_client_pair", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA, "CLIENT_CERTIFICATE": f.genericCert, "CLIENT_KEY": f.genericKey}
		}},
		{name: "generic_and_signal_client_pairs", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{
				"CERTIFICATE":        f.trustedCA,
				"CLIENT_CERTIFICATE": f.genericCert, "CLIENT_KEY": f.genericKey,
				"SIGNAL_CLIENT_CERTIFICATE": f.signalCert, "SIGNAL_CLIENT_KEY": f.signalKey,
			}
		}},
		{name: "signal_ca_unreadable_generic_ca_trusted", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA, "SIGNAL_CERTIFICATE": f.missing}
		}},
		{name: "client_cert_without_key", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA, "CLIENT_CERTIFICATE": f.genericCert}
		}},
		{name: "trusted_ca_client_pair_unloadable", env: func(f tlsParityFixtures) map[string]string {
			return map[string]string{"CERTIFICATE": f.trustedCA, "CLIENT_CERTIFICATE": f.genericCert, "CLIENT_KEY": f.missing}
		}},
	}
}

func setTLSParityEnv(t *testing.T, signal string, env map[string]string) {
	t.Helper()
	clearOTLPEnv(t, signal)
	for key, value := range env {
		if suffix, ok := strings.CutPrefix(key, "SIGNAL_"); ok {
			t.Setenv(otlpSignalEnv(signal, suffix), value)
		} else {
			t.Setenv("OTEL_EXPORTER_OTLP_"+key, value)
		}
	}
}

// clientCertRecorder answers every OTLP request and records the client certificate the TLS
// handshake presented, if any.
type clientCertRecorder struct {
	mu        sync.Mutex
	presented [][]byte
}

func (r *clientCertRecorder) take() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	got := r.presented
	r.presented = nil
	return got
}

// newClientCertRequestingServer starts a TLS server that requests, but does not require, a
// client certificate.
func newClientCertRequestingServer(t *testing.T) (*httptest.Server, *clientCertRecorder) {
	t.Helper()
	rec := &clientCertRecorder{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		var raw []byte
		if len(r.TLS.PeerCertificates) > 0 {
			raw = r.TLS.PeerCertificates[0].Raw
		}
		rec.mu.Lock()
		rec.presented = append(rec.presented, raw)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, rec
}

// newUpstreamHTTPExport builds the signal's OTLP/HTTP exporter as upstream builds it with no
// WithHTTPClient, so it reads the env TLS channels for its own client.
func newUpstreamHTTPExport(t *testing.T, signal, endpoint string) func(context.Context) error {
	t.Helper()
	ctx := context.Background()
	switch signal {
	case "traces":
		exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint))
		require.NoError(t, err)
		t.Cleanup(func() { shutdownWithin(exporter.Shutdown) })
		return func(ctx context.Context) error {
			return exporter.ExportSpans(ctx, tracetest.SpanStubs{{Name: testSpanName}}.Snapshots())
		}
	case "metrics":
		exporter, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(endpoint))
		require.NoError(t, err)
		t.Cleanup(func() { shutdownWithin(exporter.Shutdown) })
		return func(ctx context.Context) error { return exporter.Export(ctx, probeResourceMetrics()) }
	default:
		exporter, err := otlploghttp.New(ctx, otlploghttp.WithEndpointURL(endpoint))
		require.NoError(t, err)
		t.Cleanup(func() { shutdownWithin(exporter.Shutdown) })
		return func(ctx context.Context) error { return exporter.Export(ctx, probeLogRecords()) }
	}
}

// tlsParityOutcome is what one export did: whether it succeeded and which client certificates
// reached the server.
type tlsParityOutcome struct {
	ok        bool
	presented string
}

func runTLSParityExport(t *testing.T, export func(context.Context) error, rec *clientCertRecorder, labels map[string]string) tlsParityOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), parityExportTimeout)
	defer cancel()
	err := export(ctx)
	require.False(t, errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled),
		"the export ran into its deadline instead of settling: %v", err)

	seen := map[string]bool{}
	for _, raw := range rec.take() {
		switch {
		case raw == nil:
			seen["none"] = true
		case labels[string(raw)] != "":
			seen[labels[string(raw)]] = true
		default:
			seen["unknown"] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return tlsParityOutcome{ok: err == nil, presented: strings.Join(names, ",")}
}

// TestOTLPHTTPEnvTLSMirrorMatchesExporterClient exports once through each HTTP exporter as
// upstream builds it with its own client and once through the framework's supplied client, per
// env TLS scenario, and requires both to agree on success and on the client certificate sent.
func TestOTLPHTTPEnvTLSMirrorMatchesExporterClient(t *testing.T) {
	for _, exp := range otlpExporterCases() {
		if !exp.http {
			continue
		}
		t.Run(exp.name, func(t *testing.T) {
			// Every httptest TLS server serves the same certificate, so one CA file trusts each row's.
			caSrv, _ := newClientCertRequestingServer(t)
			fixtures := newTLSParityFixtures(t, writeServerCAFile(t, caSrv))
			outcomes := map[string]tlsParityOutcome{}
			for _, sc := range tlsParityScenarios() {
				t.Run(sc.name, func(t *testing.T) {
					srv, rec := newClientCertRequestingServer(t)
					setTLSParityEnv(t, exp.signal, sc.env(fixtures))

					upstream := runTLSParityExport(t, newUpstreamHTTPExport(t, exp.signal, srv.URL), rec, fixtures.labels)
					export, err := exp.newExport(t, srv.URL, false, 0)
					require.NoError(t, err)
					framework := runTLSParityExport(t, export, rec, fixtures.labels)

					assert.Equal(t, upstream, framework, "upstream %+v, framework %+v", upstream, framework)
					outcomes[sc.name] = upstream
				})
			}
			assertTLSParityNotVacuous(t, outcomes)
		})
	}
}

func assertTLSParityNotVacuous(t *testing.T, outcomes map[string]tlsParityOutcome) {
	t.Helper()
	assert.True(t, outcomes["generic_ca_only"].ok, "the generic CA row must export")
	failed := false
	for _, o := range outcomes {
		failed = failed || !o.ok
	}
	assert.True(t, failed, "no scenario failed, so the table cannot tell precedence apart")
}

// TestOTLPHTTPTransportMirrorsTheExporterSettings pins the values copied from the exporters' own
// transport (otlptracehttp v1.48.0 client.go, ourTransport).
func TestOTLPHTTPTransportMirrorsTheExporterSettings(t *testing.T) {
	assert.Equal(t, 30*time.Second, otlpHTTPDialer.Timeout)
	assert.Equal(t, 30*time.Second, otlpHTTPDialer.KeepAlive)

	transport := newOTLPHTTPTransport()
	assert.NotNil(t, transport.Proxy)
	assert.NotNil(t, transport.DialContext)
	assert.True(t, transport.ForceAttemptHTTP2)
	assert.Equal(t, 100, transport.MaxIdleConns)
	assert.Equal(t, 90*time.Second, transport.IdleConnTimeout)
	assert.Equal(t, 10*time.Second, transport.TLSHandshakeTimeout)
	assert.Equal(t, time.Second, transport.ExpectContinueTimeout)
}

// TestOTLPEnvTLSConfigShapes reads each env TLS shape without a collector: nothing set yields no
// config, and a CA or a client pair alone yields a config carrying only that part.
func TestOTLPEnvTLSConfigShapes(t *testing.T) {
	readers := []struct {
		name   string
		signal string
		read   func() *tls.Config
	}{
		{name: "traces", signal: "TRACES", read: func() *tls.Config { return otlpEnvTLSConfig("TRACES") }},
		{name: "metrics", signal: "METRICS", read: func() *tls.Config { return otlpEnvTLSConfig("METRICS") }},
		{name: "logs", signal: "LOGS", read: otlpLogsEnvTLSConfig},
	}
	for _, r := range readers {
		t.Run(r.name, func(t *testing.T) {
			certPEM, keyPEM := gbtesting.SelfSignedCertKeyPEM(t)

			t.Run("nothing_set", func(t *testing.T) {
				clearOTLPEnv(t, r.signal)
				assert.Nil(t, r.read())
			})
			t.Run("ca_only", func(t *testing.T) {
				clearOTLPEnv(t, r.signal)
				t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeTempFile(t, "ca.pem", certPEM))
				cfg := r.read()
				require.NotNil(t, cfg)
				assert.NotNil(t, cfg.RootCAs)
				assert.Empty(t, cfg.Certificates)
			})
			t.Run("client_pair_only", func(t *testing.T) {
				clearOTLPEnv(t, r.signal)
				t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", writeTempFile(t, "client.crt", certPEM))
				t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_KEY", writeTempFile(t, "client.key", keyPEM))
				cfg := r.read()
				require.NotNil(t, cfg)
				assert.Nil(t, cfg.RootCAs)
				assert.Len(t, cfg.Certificates, 1)
			})
		})
	}
}
