package observability

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
)

var otlpSignals = []string{"traces", "metrics", "logs"}

const (
	testAttemptTimeout = 300 * time.Millisecond
	// attemptGuard stays well below the exporters' own 10s, so an attempt the key does not bound
	// fails the wait.
	attemptGuard = 3 * time.Second
	// retryWindow is shorter than the exporter's smallest first backoff (2.5s).
	retryWindow = 500 * time.Millisecond
)

// setOTLPTimeoutEnvFarAbove clears the OTLP env of every signal and sets the generic and
// per-signal OTEL_EXPORTER_OTLP_*TIMEOUT to 60s.
func setOTLPTimeoutEnvFarAbove(t *testing.T) {
	t.Helper()
	for _, signal := range otlpSignals {
		clearOTLPEnv(t, signal)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "60000")
	for _, signal := range otlpSignals {
		t.Setenv(otlpSignalEnv(signal, "TIMEOUT"), "60000")
	}
}

// TestOTLPHTTPExportersBoundEachAttemptByTheAttemptKey holds the first request: it must be
// abandoned near export.attempt.timeout, with OTEL_EXPORTER_OTLP_*TIMEOUT set far above it, while
// the export keeps waiting to retry instead of ending with the attempt.
func TestOTLPHTTPExportersBoundEachAttemptByTheAttemptKey(t *testing.T) {
	setOTLPTimeoutEnvFarAbove(t)
	for _, exp := range otlpExporterCases() {
		if !exp.http {
			continue
		}
		t.Run(exp.name, func(t *testing.T) {
			t.Parallel()
			endpoint, abandoned := newStallingHTTPCollector(t)
			export, err := exp.newExport(t, endpoint, true, testAttemptTimeout)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			start := time.Now()
			go func() { done <- export(ctx) }()

			select {
			case <-abandoned:
				assert.GreaterOrEqual(t, time.Since(start), testAttemptTimeout)
			case err := <-done:
				t.Fatalf("the export ended before its first attempt was abandoned: %v", err)
			case <-time.After(attemptGuard):
				t.Fatal("export.attempt.timeout did not bound the first request")
			}
			select {
			case err := <-done:
				t.Fatalf("the export ended with its first attempt, so no retry could run: %v", err)
			case <-time.After(retryWindow):
			}

			cancel()
			select {
			case <-done:
			case <-time.After(attemptGuard):
				t.Fatal("the export ignored its canceled context")
			}
		})
	}
}

// wholeExportCase drives one signal through the provider: config enables only that signal on
// endpoint, and emit queues one item for the next flush.
type wholeExportCase struct {
	name   string
	config func(endpoint string, export ExportConfig) Config
	emit   func(t *testing.T, p Provider)
}

func wholeExportCases() []wholeExportCase {
	return []wholeExportCase{
		{
			name: "traces",
			config: func(endpoint string, export ExportConfig) Config {
				return Config{
					Trace:   TraceConfig{Endpoint: endpoint, Insecure: true, Compression: CompressionNone, Batch: BatchConfig{Timeout: time.Hour}, Export: export},
					Metrics: MetricsConfig{Enabled: BoolPtr(false)},
					Logs:    LogsConfig{Enabled: BoolPtr(false)},
				}
			},
			emit: func(_ *testing.T, p Provider) {
				_, span := p.TracerProvider().Tracer("export-timeout").Start(context.Background(), "probe")
				span.End()
			},
		},
		{
			name: "metrics",
			config: func(endpoint string, export ExportConfig) Config {
				return Config{
					Trace: TraceConfig{Enabled: BoolPtr(false)},
					Metrics: MetricsConfig{
						Enabled: BoolPtr(true), Endpoint: endpoint, Insecure: BoolPtr(true), Compression: CompressionNone, Interval: time.Hour,
						Export: MetricsExportConfig(export),
					},
					Logs: LogsConfig{Enabled: BoolPtr(false)},
				}
			},
			emit: func(t *testing.T, p Provider) {
				counter, err := p.MeterProvider().Meter("export-timeout").Int64Counter("probe")
				require.NoError(t, err)
				counter.Add(context.Background(), 1)
			},
		},
		{
			name: "logs",
			config: func(endpoint string, export ExportConfig) Config {
				return Config{
					Trace:   TraceConfig{Enabled: BoolPtr(false)},
					Metrics: MetricsConfig{Enabled: BoolPtr(false)},
					Logs: LogsConfig{
						Enabled: BoolPtr(true), Endpoint: endpoint, Insecure: BoolPtr(true), Compression: CompressionNone,
						Batch: BatchConfig{Timeout: time.Hour}, Export: export,
					},
				}
			},
			emit: func(_ *testing.T, p Provider) {
				var rec otellog.Record
				rec.SetSeverity(otellog.SeverityError)
				rec.SetBody(attribute.StringValue("probe"))
				p.LoggerProvider().Logger("export-timeout").Emit(context.Background(), rec)
			},
		},
	}
}

// TestExportTimeoutBoundsTheWholeHTTPExport flushes one item per signal to a collector that never
// answers: the flush must end at export.timeout, not at the first attempt's timeout and not
// after the exporter's retries.
func TestExportTimeoutBoundsTheWholeHTTPExport(t *testing.T) {
	const exportTimeout = 600 * time.Millisecond
	for _, tc := range wholeExportCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, signal := range otlpSignals {
				clearOTLPEnv(t, signal)
			}
			t.Setenv(envMetricExportMaxBatchSize, "")
			endpoint, _ := newStallingHTTPCollector(t)
			cfg := tc.config(endpoint, ExportConfig{Timeout: exportTimeout, Attempt: AttemptConfig{Timeout: 200 * time.Millisecond}})
			cfg.Enabled = true
			cfg.Service = ServiceConfig{Name: testServiceName}
			p, err := NewProvider(&cfg)
			require.NoError(t, err)
			t.Cleanup(func() { shutdownWithin(p.Shutdown) })

			tc.emit(t, p)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			start := time.Now()
			_ = p.ForceFlush(ctx)
			elapsed := time.Since(start)

			assert.GreaterOrEqual(t, elapsed, exportTimeout, "the flush ended before export.timeout")
			assert.Less(t, elapsed, 5*time.Second, "export.timeout did not bound the export and its retries")
		})
	}
}

// newStallingHTTPCollector returns the URL of a server that holds every request until the test
// ends, and a channel closed once a client abandons a held request.
func newStallingHTTPCollector(t *testing.T) (url string, abandoned <-chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	gaveUp := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
			once.Do(func() { close(gaveUp) })
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv.URL, gaveUp
}

// TestOTLPGRPCExportersAreBoundedByTheExportTimeoutKey exports to a collector that never answers,
// with OTEL_EXPORTER_OTLP_*TIMEOUT set far above the key: the export must end near
// export.timeout, not at the env value or the exporter's 10s default.
func TestOTLPGRPCExportersAreBoundedByTheExportTimeoutKey(t *testing.T) {
	const (
		exportTimeout = 300 * time.Millisecond
		upperBound    = 3 * time.Second
		guard         = 2 * upperBound
	)
	setOTLPTimeoutEnvFarAbove(t)
	for _, exp := range otlpExporterCases() {
		if exp.http {
			continue
		}
		t.Run(exp.name, func(t *testing.T) {
			t.Parallel()
			export, err := exp.newExport(t, newHangingGRPCCollector(t), true, exportTimeout)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), guard)
			defer cancel()
			start := time.Now()
			err = export(ctx)
			elapsed := time.Since(start)

			require.Error(t, err)
			assert.GreaterOrEqual(t, elapsed, exportTimeout, "the export ended before export.timeout")
			assert.Less(t, elapsed, upperBound, "export.timeout did not bound the export")
		})
	}
}

// newHangingGRPCCollector returns the address of a listener that accepts connections and never
// sends the HTTP/2 preface, so every RPC waits until its deadline.
func newHangingGRPCCollector(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns = append(conns, conn)
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}
