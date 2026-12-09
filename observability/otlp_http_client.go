package observability

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// One package-level transport per signal, as each upstream exporter package keeps its own, so
// each signal has its own connection pool for the life of the process.
var (
	otlpTracesTransport  = newOTLPHTTPTransport()
	otlpMetricsTransport = newOTLPHTTPTransport()
	otlpLogsTransport    = newOTLPHTTPTransport()
)

var otlpHTTPDialer = &net.Dialer{
	Timeout:   30 * time.Second,
	KeepAlive: 30 * time.Second,
}

// newOTLPHTTPTransport mirrors the exporters' own transport rather than deriving from
// http.DefaultTransport, which another package may have replaced.
func newOTLPHTTPTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           otlpHTTPDialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// newOTLPHTTPClient is supplied to the OTLP/HTTP exporters because their own WithTimeout bounds
// each attempt and the whole export with one value; here attempt bounds a request and the SDK
// processor's export.timeout bounds the export with its retries; the exporter's one-minute
// retry budget only stops a retry whose backoff would cross it. The client uses the signal's
// transport, or a clone of it carrying tlsCfg when the environment supplies one, as upstream does.
func newOTLPHTTPClient(transport *http.Transport, tlsCfg *tls.Config, attempt time.Duration) *http.Client {
	client := &http.Client{Transport: transport, Timeout: attempt}
	if tlsCfg != nil {
		withTLS := transport.Clone()
		withTLS.TLSClientConfig = tlsCfg
		client.Transport = withTLS
	}
	return client
}

// otlpEnvTLSConfig reads the env TLS channels as the v1.48.0 trace and metric HTTP exporters
// do for the client they build: generic, then per-signal, each value that loads replacing the
// one before. A value that fails to load is skipped; the exporter reports the failure.
func otlpEnvTLSConfig(signal string) *tls.Config {
	cfg := &tls.Config{}
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_" + signal + "_"} {
		applyEnvTLS(cfg, prefix)
	}
	if cfg.RootCAs == nil && len(cfg.Certificates) == 0 {
		return nil
	}
	return cfg
}

func applyEnvTLS(cfg *tls.Config, prefix string) {
	if path := strings.TrimSpace(os.Getenv(prefix + "CERTIFICATE")); path != "" {
		if pool, err := loadPEMCertPool(path); err == nil {
			cfg.RootCAs = pool
		}
	}
	certPath := strings.TrimSpace(os.Getenv(prefix + "CLIENT_CERTIFICATE"))
	keyPath := strings.TrimSpace(os.Getenv(prefix + "CLIENT_KEY"))
	if certPath == "" || keyPath == "" {
		return
	}
	if cert, err := loadClientCert(certPath, keyPath); err == nil {
		cfg.Certificates = []tls.Certificate{cert}
	}
}

// otlpLogsEnvTLSConfig reads the env TLS channels as the v0.24.0 log HTTP exporter does: the
// first set key wins, per-signal before generic, and any failure drops the env TLS config whole;
// the exporter reports the failure.
func otlpLogsEnvTLSConfig() *tls.Config {
	var rootCAs *x509.CertPool
	var err error
	for _, key := range []string{"OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", "OTEL_EXPORTER_OTLP_CERTIFICATE"} {
		if v := os.Getenv(key); v != "" {
			rootCAs, err = loadPEMCertPool(v)
			break
		}
	}
	var certs []tls.Certificate
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_LOGS_", "OTEL_EXPORTER_OTLP_"} {
		certPath, keyPath := os.Getenv(prefix+"CLIENT_CERTIFICATE"), os.Getenv(prefix+"CLIENT_KEY")
		if certPath != "" && keyPath != "" {
			cert, certErr := loadClientCert(certPath, keyPath)
			if certErr == nil {
				certs = []tls.Certificate{cert}
			}
			err = errors.Join(err, certErr)
			break
		}
	}
	if err != nil {
		return nil
	}
	if rootCAs == nil && certs == nil {
		return nil
	}
	return &tls.Config{RootCAs: rootCAs, Certificates: certs}
}

func loadPEMCertPool(path string) (*x509.CertPool, error) {
	b, err := os.ReadFile(path) // #nosec G304 G703 -- an operator-set OTEL_EXPORTER_OTLP_* path, read as the exporter reads it
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("certificate not added")
	}
	return pool, nil
}

func loadClientCert(certPath, keyPath string) (tls.Certificate, error) {
	cert, err := os.ReadFile(certPath) // #nosec G304 G703 -- an operator-set OTEL_EXPORTER_OTLP_* path, read as the exporter reads it
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := os.ReadFile(keyPath) // #nosec G304 G703 -- an operator-set OTEL_EXPORTER_OTLP_* path, read as the exporter reads it
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(cert, key)
}
