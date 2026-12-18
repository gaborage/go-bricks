package httpclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/gaborage/go-bricks/jose"
	jositest "github.com/gaborage/go-bricks/jose/testing"
)

// testPAN is the standard test card number, the needle no sink may print.
const testPAN = "4111111111111111"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// rawServer answers every request with raw bytes built from the request, then closes the
// connection, so a test can send what net/http's server never would.
func rawServer(t *testing.T, write func(r *http.Request) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString(write(r))
		_ = buf.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func handlerServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// loopbackOnly dials 127.0.0.1 and refuses every other host without a DNS lookup, so a
// password misread as a host never leaves the machine.
func loopbackOnly() *http.Transport {
	var d net.Dialer
	return &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.HasPrefix(addr, "127.0.0.1:") {
			return d.DialContext(ctx, network, addr)
		}
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("refused by test dialer")}
	}}
}

// refusingDialer dials nothing and answers as a refused connection does: the error names
// the address it was asked to dial.
func refusingDialer() *http.Transport {
	return &http.Transport{DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
		return nil, &net.OpError{
			Op: "dial", Net: network, Addr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr)),
			Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED},
		}
	}}
}

// sweepSinks returns every rendered string the client emitted for one call: the error
// chain level by level, the *url.Error's URL, every log field, every span name,
// attribute, status and event, and every metric attribute.
func sweepSinks(t *testing.T, err error, fl *fakeLogger, spans, metrics []string) []string {
	t.Helper()
	var out []string
	for e := err; e != nil; e = errors.Unwrap(e) {
		out = append(out, "error: "+e.Error())
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		out = append(out, "url.Error.URL: "+urlErr.URL)
	}
	for _, ev := range fl.events {
		for k, v := range ev.fields {
			out = append(out, fmt.Sprintf("log %s %s=%v", ev.level, k, v))
		}
	}
	out = append(out, spans...)
	return append(out, metrics...)
}

// metricAttributes renders every attribute of every data point the client recorded.
func metricAttributes(rm metricdata.ResourceMetrics) []string {
	var out []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			for _, set := range pointAttributes(m.Data) {
				for _, kv := range set.ToSlice() {
					out = append(out, fmt.Sprintf("metric %s %s=%s", m.Name, kv.Key, kv.Value.String()))
				}
			}
		}
	}
	return out
}

// pointAttributes returns the attribute set of each data point of a sum or a histogram.
func pointAttributes(data metricdata.Aggregation) []attribute.Set {
	switch d := data.(type) {
	case metricdata.Sum[int64]:
		return sumSets(d.DataPoints)
	case metricdata.Sum[float64]:
		return sumSets(d.DataPoints)
	case metricdata.Histogram[int64]:
		return histogramSets(d.DataPoints)
	case metricdata.Histogram[float64]:
		return histogramSets(d.DataPoints)
	}
	return nil
}

func sumSets[N int64 | float64](points []metricdata.DataPoint[N]) []attribute.Set {
	sets := make([]attribute.Set, 0, len(points))
	for i := range points {
		sets = append(sets, points[i].Attributes)
	}
	return sets
}

func histogramSets[N int64 | float64](points []metricdata.HistogramDataPoint[N]) []attribute.Set {
	sets := make([]attribute.Set, 0, len(points))
	for i := range points {
		sets = append(sets, points[i].Attributes)
	}
	return sets
}

// spanStrings renders every span's name, status, attributes and event attributes.
func spanStrings(stubs tracetest.SpanStubs) []string {
	var out []string
	for i := range stubs {
		s := &stubs[i]
		out = append(out, "span name: "+s.Name, "span status: "+s.Status.Description)
		for _, a := range s.Attributes {
			out = append(out, fmt.Sprintf("span %s=%s", a.Key, a.Value.String()))
		}
		for _, e := range s.Events {
			for _, a := range e.Attributes {
				out = append(out, fmt.Sprintf("span event %s %s=%s", e.Name, a.Key, a.Value.String()))
			}
		}
	}
	return out
}

type outboundCase struct {
	name      string
	url       func() string
	method    string
	body      []byte
	headers   map[string]string
	build     func(*Builder) *Builder
	ctx       func() (context.Context, context.CancelFunc)
	secrets   []string // beyond testPAN
	wantErr   string   // substring of err.Error(); "" means no error
	wantLog   string   // every url log field equals this
	untrusted bool     // no server.address, server.port or url.scheme anywhere
	check     func(t *testing.T, err error)
}

func runOutboundCase(t *testing.T, tc *outboundCase) {
	tp, cleanupTracer := setupTestTracerForClient(t)
	defer cleanupTracer()
	mp, cleanupMeter := setupClientTestMeterProvider(t)
	defer cleanupMeter()

	fl := &fakeLogger{}
	b := NewBuilder(fl).WithLogPayloads(true)
	if tc.build != nil {
		b = tc.build(b)
	}
	c, err := b.Build()
	require.NoError(t, err)

	ctx := context.Background()
	if tc.ctx != nil {
		var cancel context.CancelFunc
		ctx, cancel = tc.ctx()
		defer cancel()
	}
	method := tc.method
	if method == "" {
		method = http.MethodGet
	}
	_, err = c.Do(ctx, method, &Request{URL: tc.url(), Body: tc.body, Headers: tc.headers})

	if tc.wantErr == "" {
		require.NoError(t, err)
	} else {
		require.Error(t, err)
		assert.Contains(t, err.Error(), tc.wantErr)
	}
	if tc.check != nil {
		tc.check(t, err)
	}

	sinks := sweepSinks(t, err, fl, spanStrings(tp.Exporter.GetSpans()), metricAttributes(mp.Collect(t)))
	assertSinksClean(t, tc, sinks, fl)
}

// assertSinksClean checks every swept line for the case's secrets and url.path, and every
// logged url field against the case's expected rendering.
func assertSinksClean(t *testing.T, tc *outboundCase, sinks []string, fl *fakeLogger) {
	t.Helper()
	for _, line := range sinks {
		for _, secret := range append([]string{testPAN, "%34111"}, tc.secrets...) {
			assert.NotContains(t, line, secret)
		}
		assert.NotContains(t, line, "url.path")
		if tc.untrusted {
			assertNoAuthority(t, line)
		}
	}

	var urls int
	for _, ev := range fl.events {
		if u, ok := ev.fields["url"]; ok {
			urls++
			assert.Equal(t, tc.wantLog, u, "%s url field", ev.level)
		}
	}
	assert.Positive(t, urls, "the request line was logged")
}

// assertNoAuthority checks one swept line of a request whose authority is not trusted:
// spans and active_requests omit server.address, server.port and url.scheme, and the
// duration and body-size metrics carry them empty, as they do for any URL-less request.
func assertNoAuthority(t *testing.T, line string) {
	t.Helper()
	for _, key := range []string{"server.address=", "server.port=", "url.scheme="} {
		_, value, found := strings.Cut(line, key)
		if !found {
			continue
		}
		if strings.HasPrefix(line, "span ") || strings.HasPrefix(line, "metric http.client.active_requests ") {
			t.Errorf("%s must be omitted: %s", key, line)
			continue
		}
		assert.Contains(t, []string{"", "0"}, value, line)
	}
}

// needleCertServer serves TLS with a self-signed certificate whose DNS name holds the test
// number. It returns the port and a transport that dials that server whatever host the
// URL names and verifies against an empty pool, so the verifier reports the peer's names.
func needleCertServer(t *testing.T) (port string, transport func() *http.Transport) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"cvv-123." + testPAN + ".example"},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	_, port, err = net.SplitHostPort(addr)
	require.NoError(t, err)
	return port, func() *http.Transport {
		var d net.Dialer
		return &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return d.DialContext(ctx, network, addr)
			},
		}
	}
}

// unnamedAlertServer answers every TLS handshake with a fatal alert whose code, 200, has
// no name, so the client's error would print the number the peer chose. It returns the
// server's https origin.
func unnamedAlertServer(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				hello := make([]byte, 4096)
				if _, err := conn.Read(hello); err != nil {
					return
				}
				// record: alert, TLS 1.2, length 2; alert: fatal, code 200
				_, _ = conn.Write([]byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, 200})
				// Wait for the client to hang up: closing with unread bytes can reset the
				// connection before the client has read the alert.
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return "https://" + ln.Addr().String()
}

func slowServer(t *testing.T) *httptest.Server {
	return handlerServer(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
}

// TestClientOutboundSinksNeverPrintThePath drives real calls whose path, query or
// fragment carries a card number through every failure the client reports, and sweeps
// every sink the client writes: the error chain, the *url.Error URL, log fields, spans
// and metrics.
func TestClientOutboundSinksNeverPrintThePath(t *testing.T) {
	acct := "/accounts/" + testPAN + "?cvv=123#frag"
	ok := handlerServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	notFound := handlerServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	slow := slowServer(t)
	plain := handlerServer(t, func(http.ResponseWriter, *http.Request) {})
	tlsSrv := httptest.NewTLSServer(http.RedirectHandler(plain.URL+"/v2/accounts/"+testPAN, http.StatusFound))
	t.Cleanup(tlsSrv.Close)
	loop := handlerServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v2"+r.URL.Path, http.StatusFound)
	})
	dead := handlerServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/v2/accounts/"+testPAN+"?cvv=123", http.StatusFound)
	})
	misparse := handlerServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://u:12/x@127.0.0.1:1/v2/accounts/"+testPAN)
		w.WriteHeader(http.StatusFound)
	})
	headerEcho := rawServer(t, func(r *http.Request) string {
		return "HTTP/1.1 200 OK\r\nbad line " + r.URL.Path + "\r\n\r\n"
	})
	statusEcho := rawServer(t, func(r *http.Request) string {
		return "HTTP/1.1 " + r.URL.Path + " OK\r\n\r\n"
	})
	responseEcho := rawServer(t, func(r *http.Request) string { return "HTTP/1.1" + r.URL.Path + "\r\n\r\n" })
	versionEcho := rawServer(t, func(r *http.Request) string { return "HTTP/" + r.URL.Path + " 200 OK\r\n\r\n" })
	initialLineEcho := rawServer(t, func(r *http.Request) string {
		return "HTTP/1.1 200 OK\r\n " + r.URL.Path + "\r\n\r\n"
	})
	trailerEcho := rawServer(t, func(r *http.Request) string {
		return "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X-T\r\n\r\n5\r\nhello\r\n0\r\n" + r.URL.Path + "\r\n\r\n"
	})
	shortBody := rawServer(t, func(*http.Request) string {
		return "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello"
	})
	certPort, certTransport := needleCertServer(t)
	alertSrv := unnamedAlertServer(t)
	f := jositest.NewBidirectionalFixture(t)
	withJOSE := func(b *Builder) *Builder {
		return b.WithJOSE(JOSEConfig{Outbound: f.ClientOutbound, Inbound: f.ClientInbound, Resolver: f.Resolver}).WithPeerName("issuer")
	}
	joseTampered := handlerServer(t, func(w http.ResponseWriter, _ *http.Request) {
		compact, err := jose.Seal([]byte(`{"ok":true}`), f.PeerOutbound, f.Resolver)
		if err != nil {
			return
		}
		parts := strings.Split(compact, ".")
		parts[3] = strings.Repeat("A", len(parts[3]))
		w.Header().Set("Content-Type", jose.ContentType)
		_, _ = w.Write([]byte(strings.Join(parts, ".")))
	})
	origin := func(srv *httptest.Server) string { return srv.URL + "/REDACTED" }
	at := func(s string) func() string { return func() string { return s } }
	srvAt := func(srv *httptest.Server, path string) func() string { return func() string { return srv.URL + path } }
	canceled := func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}

	cases := []outboundCase{
		{name: "success", url: srvAt(ok, acct), wantLog: origin(ok)},
		{name: "http_404", url: srvAt(notFound, acct), wantErr: "status 404", wantLog: origin(notFound)},
		{
			name: "dial_refused", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			wantErr: `request execution failed: Get "http://127.0.0.1:1/REDACTED": dial tcp 127.0.0.1:1:`,
		},
		{
			name: "dial_refused_after_retries", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			build:   func(b *Builder) *Builder { return b.WithRetries(2, time.Millisecond) },
			wantErr: `Get "http://127.0.0.1:1/REDACTED": dial tcp 127.0.0.1:1:`,
		},
		{
			name: "ctx_canceled_before_send", url: at("http://127.0.0.1:1" + acct), ctx: canceled, wantLog: "http://127.0.0.1:1/REDACTED",
			wantErr: `Get "http://127.0.0.1:1/REDACTED": context canceled`,
		},
		{
			name: "ctx_canceled_in_flight", url: srvAt(slow, acct), wantLog: origin(slow),
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(50*time.Millisecond, cancel)
				return ctx, cancel
			},
			wantErr: `Get "` + origin(slow) + `": context canceled`,
			check:   func(t *testing.T, err error) { assert.ErrorIs(t, err, context.Canceled) },
		},
		{
			name: "client_timeout", url: srvAt(slow, acct), wantLog: origin(slow), wantErr: "timeout",
			build: func(b *Builder) *Builder { return b.WithTimeout(50 * time.Millisecond) },
			check: func(t *testing.T, err error) { assert.True(t, IsErrorType(err, TimeoutError)) },
		},
		{
			name: "at_in_path", url: at("http://127.0.0.1:1/users/a@b.example/cards/" + testPAN), wantLog: "REDACTED", untrusted: true,
			secrets: []string{"b.example", "127.0.0.1"}, wantErr: `Get "REDACTED": transport error detail withheld (*net.OpError: *os.SyscallError: syscall.Errno)`,
		},
		{
			name: "opaque", url: at("http:accounts/" + testPAN), wantLog: "REDACTED", untrusted: true,
			wantErr: `Get "REDACTED": transport error detail withheld`,
		},
		{
			name: "password_slash", url: at("http://u:12/x@127.0.0.1:1" + acct), wantLog: "REDACTED", untrusted: true,
			build: func(b *Builder) *Builder { return b.WithTransport(loopbackOnly()) }, secrets: []string{"u:12"},
			wantErr: `Get "REDACTED": transport error detail withheld (*net.OpError: *errors.errorString)`,
		},
		{
			name: "password_question", url: at("http://u:12?x@127.0.0.1:1" + acct), wantLog: "REDACTED", untrusted: true,
			build: func(b *Builder) *Builder { return b.WithTransport(loopbackOnly()) }, secrets: []string{"u:12"},
			wantErr: `Get "REDACTED": transport error detail withheld (*net.OpError: *errors.errorString)`,
		},
		{
			name: "password_hash", url: at("http://u:12#x@127.0.0.1:1" + acct), wantLog: "REDACTED", untrusted: true,
			build: func(b *Builder) *Builder { return b.WithTransport(loopbackOnly()) }, secrets: []string{"u:12"},
			wantErr: `Get "REDACTED": transport error detail withheld (*net.OpError: *errors.errorString)`,
		},
		{
			name: "refused_redirect_downgrade", url: srvAt(tlsSrv, acct), wantLog: origin(tlsSrv),
			headers: map[string]string{headerAuthorization: "Bearer t"},
			build:   func(b *Builder) *Builder { return b.WithTransport(tlsSrv.Client().Transport) },
			wantErr: `Get "` + origin(tlsSrv) + `": ` + ErrRedirectDowngrade.Error(),
			check:   func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrRedirectDowngrade) },
		},
		{
			name: "redirect_cap", url: srvAt(loop, "/accounts/"+testPAN), wantLog: origin(loop),
			wantErr: `Get "` + origin(loop) + `": httpclient: stopped after 10 redirects`,
		},
		{
			name: "dead_redirect_target", url: srvAt(dead, acct), wantLog: origin(dead),
			wantErr: `Get "` + origin(dead) + `": transport error detail withheld (*net.OpError: *os.SyscallError: syscall.Errno)`,
			check: func(t *testing.T, err error) {
				var opErr *net.OpError
				assert.ErrorAs(t, err, &opErr, "the withheld reason stays matchable")
			},
		},
		{
			name: "misparsed_location_hop", url: srvAt(misparse, acct), wantLog: origin(misparse), secrets: []string{"u:12"},
			build:   func(b *Builder) *Builder { return b.WithTransport(loopbackOnly()) },
			wantErr: `Get "` + origin(misparse) + `": transport error detail withheld (*net.OpError: *errors.errorString)`,
		},
		{
			name: "peer_echoes_path_in_header_line", url: srvAt(headerEcho, acct), wantLog: origin(headerEcho),
			wantErr: `Get "` + origin(headerEcho) + `": transport error detail withheld (`,
		},
		{
			name: "peer_echoes_path_in_status_line", url: srvAt(statusEcho, acct), wantLog: origin(statusEcho),
			wantErr: `Get "` + origin(statusEcho) + `": transport error detail withheld (`,
		},
		{
			name: "peer_echoes_path_as_response_line", url: srvAt(responseEcho, acct), wantLog: origin(responseEcho),
			wantErr: `Get "` + origin(responseEcho) + `": transport error detail withheld (`,
		},
		{
			name: "peer_echoes_path_as_version", url: srvAt(versionEcho, acct), wantLog: origin(versionEcho),
			wantErr: `Get "` + origin(versionEcho) + `": transport error detail withheld (`,
		},
		{
			name: "peer_echoes_path_in_initial_header_line", url: srvAt(initialLineEcho, acct), wantLog: origin(initialLineEcho),
			wantErr: `Get "` + origin(initialLineEcho) + `": transport error detail withheld (`,
		},
		{
			// Only the attempt is untrusted: the Do span and active_requests read the caller's URL.
			name: "interceptor_built_opaque_url", url: srvAt(ok, "/x"), wantLog: "REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithRequestInterceptor(func(_ context.Context, r *http.Request) error {
					r.URL.Opaque = "/accounts/" + testPAN
					return nil
				})
			},
		},
		{
			name: "interceptor_built_scheme", url: srvAt(ok, "/x"), wantLog: "REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithRequestInterceptor(func(_ context.Context, r *http.Request) error {
					r.URL.Scheme = "https/accounts/" + testPAN
					return nil
				})
			},
			wantErr: `Get "REDACTED": transport error detail withheld (*errors.errorString): ` + schemeFault,
		},
		{
			name: "interceptor_built_well_formed_scheme", url: srvAt(ok, "/x"), wantLog: "REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithRequestInterceptor(func(_ context.Context, r *http.Request) error {
					r.URL.Scheme = "acct-" + testPAN
					return nil
				})
			},
			wantErr: `Get "REDACTED": transport error detail withheld (*errors.errorString): ` + schemeFault,
		},
		{
			name: "caller_scheme_not_http", url: at("acct-" + testPAN + "://127.0.0.1:1/x"), wantLog: "REDACTED", untrusted: true,
			wantErr: `Get "REDACTED": transport error detail withheld (*errors.errorString): ` + schemeFault,
		},
		{
			// A dial error prints the address it dialed, zone included.
			name: "ipv6_zone_dropped", url: at("http://[fe80::1%25accounts-" + testPAN + "]:1" + acct), wantLog: "http://[fe80::1]:1/REDACTED",
			build:   func(b *Builder) *Builder { return b.WithTransport(refusingDialer()) },
			wantErr: `Get "http://[fe80::1]:1/REDACTED": transport error detail withheld (*net.OpError: *os.SyscallError: syscall.Errno)`,
			check: func(t *testing.T, err error) {
				var opErr *net.OpError
				require.ErrorAs(t, err, &opErr)
				assert.Contains(t, opErr.Error(), testPAN, "the dial error names the zone, which is why it is withheld")
			},
		},
		{
			name: "interceptor_built_host", url: srvAt(ok, "/x"), wantLog: "REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithTransport(loopbackOnly()).WithRequestInterceptor(func(_ context.Context, r *http.Request) error {
					r.URL.Host = "a:accounts-" + testPAN
					return nil
				})
			},
			wantErr: `Get "REDACTED": transport error detail withheld (*net.OpError: *errors.errorString): the request URL has a host that is not a host and port`,
		},
		{
			// The attempt's metrics are recorded after the response interceptors ran.
			name: "response_interceptor_rewrites_url", url: srvAt(ok, acct), wantLog: origin(ok),
			build: func(b *Builder) *Builder {
				return b.WithResponseInterceptor(func(_ context.Context, r *http.Request, _ *http.Response) error {
					r.URL.Scheme, r.URL.Host = "https/accounts/"+testPAN, "h/accounts/"+testPAN
					return nil
				})
			},
		},
		{
			name: "round_tripper_rewrites_url", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					r.URL.Scheme, r.URL.Host = "https/accounts/"+testPAN, "h/accounts/"+testPAN
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
				}))
			},
		},
		{
			// The error names the URL as sent, not what the RoundTripper left in the request.
			name: "round_tripper_rewrites_url_then_fails", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					r.URL.Host = "acct-" + testPAN + ".internal"
					return nil, errors.New("refused")
				}))
			},
			wantErr: `Get "http://127.0.0.1:1/REDACTED": transport error detail withheld (*errors.errorString)`,
		},
		{
			// The body-read error judges the URL as sent, so it carries no fault of the rewrite's.
			name: "response_interceptor_rewrites_url_before_body_read_fails", url: srvAt(trailerEcho, acct), wantLog: origin(trailerEcho),
			build: func(b *Builder) *Builder {
				return b.WithResponseInterceptor(func(_ context.Context, r *http.Request, _ *http.Response) error {
					r.URL.Scheme, r.URL.Host = "https/accounts/"+testPAN, "h/accounts/"+testPAN
					return nil
				})
			},
			wantErr: "network error: failed to read response body: transport error detail withheld (textproto.ProtocolError)",
			check:   func(t *testing.T, err error) { assert.NotContains(t, err.Error(), "the request URL") },
		},
		{
			name: "https_to_plain_server", url: func() string { return strings.Replace(plain.URL, "http://", "https://", 1) + acct },
			wantLog: strings.Replace(origin(plain), "http://", "https://", 1),
			wantErr: "http: server gave HTTP response to HTTPS client",
		},
		{
			name: "unknown_authority_named_by_type", url: srvAt(tlsSrv, acct), wantLog: origin(tlsSrv),
			wantErr: `Get "` + origin(tlsSrv) + `": transport error detail withheld (*tls.CertificateVerificationError: `,
			check: func(t *testing.T, err error) {
				var certErr *tls.CertificateVerificationError
				assert.ErrorAs(t, err, &certErr, "the certificate detail stays reachable")
			},
		},
		{
			name: "unnamed_tls_alert_withheld", url: at(alertSrv + acct), wantLog: alertSrv + "/REDACTED",
			wantErr: `Get "` + alertSrv + `/REDACTED": transport error detail withheld (*net.OpError: tls.alert)`,
		},
		{
			name: "scheme_forgotten", url: at("api.example.com" + acct), wantLog: "REDACTED", untrusted: true,
			wantErr: `Get "REDACTED": transport error detail withheld (*errors.errorString): the request URL has no scheme`,
		},
		{
			name: "peer_certificate_names_withheld", url: at("https://localhost:" + certPort + acct),
			wantLog: "https://localhost:" + certPort + "/REDACTED",
			build:   func(b *Builder) *Builder { return b.WithTransport(certTransport()) },
			wantErr: `Get "https://localhost:` + certPort + `/REDACTED": transport error detail withheld (*tls.CertificateVerificationError: x509.HostnameError)`,
		},
		{
			name: "proxy_certificate_names_withheld", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			build: func(b *Builder) *Builder {
				tr := certTransport()
				tr.Proxy = http.ProxyURL(&url.URL{Scheme: "https", Host: "localhost:" + certPort})
				return b.WithTransport(tr)
			},
			wantErr: `Get "http://127.0.0.1:1/REDACTED": transport error detail withheld (*net.OpError: *tls.CertificateVerificationError: x509.HostnameError)`,
		},
		{
			name: "consumer_round_tripper_text_withheld", url: at("http://127.0.0.1:1" + acct), wantLog: "http://127.0.0.1:1/REDACTED",
			build: func(b *Builder) *Builder {
				return b.WithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return nil, fmt.Errorf("upstream refused %s", r.URL.Path)
				}))
			},
			wantErr: `Get "http://127.0.0.1:1/REDACTED": transport error detail withheld (*errors.errorString)`,
		},
		{
			name: "body_read_trailer_echo_withheld", url: srvAt(trailerEcho, acct), wantLog: origin(trailerEcho),
			wantErr: "network error: failed to read response body: transport error detail withheld (textproto.ProtocolError)",
		},
		{
			name: "body_read_unexpected_eof_kept", url: srvAt(shortBody, acct), wantLog: origin(shortBody),
			wantErr: "network error: failed to read response body: unexpected EOF",
		},
		{
			name: "jose_plaintext_refusal_kept", method: http.MethodPost, body: []byte(`{"x":1}`), url: srvAt(ok, acct), wantLog: origin(ok),
			build:   withJOSE,
			wantErr: `Post "` + origin(ok) + `": httpclient: successful response was not JOSE-protected (peer: "issuer", status: 200)`,
			check:   func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrJOSEPlaintextResponse) },
		},
		{
			name: "jose_open_failure_withheld", method: http.MethodPost, body: []byte(`{"x":1}`), url: srvAt(joseTampered, acct), wantLog: origin(joseTampered),
			build:   withJOSE,
			wantErr: `Post "` + origin(joseTampered) + `": transport error detail withheld (JOSE_DECRYPT_FAILED)`,
			check:   func(t *testing.T, err error) { assert.True(t, jose.IsError(err), "the JOSE error stays matchable") },
		},
	}
	for i := range cases {
		t.Run(cases[i].name, func(t *testing.T) { runOutboundCase(t, &cases[i]) })
	}
}

// TestClientSpansCarryATrustedAuthority pins the other side of the untrusted rule: for an
// ordinary URL the call span and the attempt span both name the host and the scheme.
func TestClientSpansCarryATrustedAuthority(t *testing.T) {
	tp, cleanupTracer := setupTestTracerForClient(t)
	defer cleanupTracer()
	srv := handlerServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	c, err := NewBuilder(quietLogger()).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: srv.URL + "/accounts/" + testPAN})
	require.NoError(t, err)

	lines := spanStrings(tp.Exporter.GetSpans())
	count := func(want string) (n int) {
		for _, line := range lines {
			if line == want {
				n++
			}
		}
		return n
	}
	assert.Equal(t, 2, count("span server.address=127.0.0.1"), "the call span and the attempt span")
	assert.Equal(t, 2, count("span url.scheme=http"), "the call span and the attempt span")
}

// TestClientDropsTheDerivedReferer pins the framework redirect policy: net/http sets the
// previous hop's URL, path and query included, as Referer on every followed redirect; the
// client drops it, keeps a Referer the caller set, and leaves a caller's own policy alone.
func TestClientDropsTheDerivedReferer(t *testing.T) {
	landing := func(got *atomic.Value) *httptest.Server {
		return handlerServer(t, func(_ http.ResponseWriter, r *http.Request) { got.Store(r.Header.Get("Referer")) })
	}
	tests := []struct {
		name       string
		sameHost   bool
		headers    map[string]string
		httpClient *http.Client
		want       func(entry string) string
	}{
		{name: "cross_host_dropped", want: func(string) string { return "" }},
		{name: "same_host_dropped", sameHost: true, want: func(string) string { return "" }},
		{name: "caller_referer_kept", headers: map[string]string{"Referer": "https://caller.example/"}, want: func(string) string { return "https://caller.example/" }},
		{
			name:       "caller_policy_governs",
			httpClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return nil }},
			want:       func(entry string) string { return entry },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got atomic.Value
			target := landing(&got)
			var entry *httptest.Server
			if tc.sameHost {
				entry = handlerServer(t, func(w http.ResponseWriter, r *http.Request) {
					if strings.HasPrefix(r.URL.Path, "/landing") {
						got.Store(r.Header.Get("Referer"))
						return
					}
					http.Redirect(w, r, "/landing", http.StatusFound)
				})
			} else {
				entry = handlerServer(t, func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, target.URL+"/landing", http.StatusFound)
				})
			}
			b := NewBuilder(quietLogger())
			if tc.httpClient != nil {
				b = b.WithHTTPClient(tc.httpClient)
			}
			c, err := b.Build()
			require.NoError(t, err)

			entryURL := entry.URL + "/accounts/" + testPAN + "?cvv=123"
			_, err = c.Get(context.Background(), &Request{URL: entryURL, Headers: tc.headers})
			require.NoError(t, err)
			assert.Equal(t, tc.want(entryURL), got.Load())
		})
	}
}

// TestClientPrintsConsumerErrorTextAsWritten characterizes the named residual: text a
// consumer writes into a ClientError its RoundTripper returns, or into a request
// interceptor's error, is printed as written. Consumer code must not quote the URL.
func TestClientPrintsConsumerErrorTextAsWritten(t *testing.T) {
	const written = "consumer text /accounts/" + testPAN
	tests := []struct {
		name  string
		build func(*Builder) *Builder
	}{
		{name: "round_tripper_client_error", build: func(b *Builder) *Builder {
			return b.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, NewValidationError(written, "path")
			}))
		}},
		{name: "request_interceptor_error", build: func(b *Builder) *Builder {
			return b.WithRequestInterceptor(func(context.Context, *http.Request) error { return errors.New(written) })
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := tc.build(NewBuilder(quietLogger())).Build()
			require.NoError(t, err)
			_, err = c.Get(context.Background(), &Request{URL: "http://127.0.0.1:1/x"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), written)
		})
	}
}
