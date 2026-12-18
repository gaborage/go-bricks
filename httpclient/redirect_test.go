package httpclient

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const redirectSecret = "tok-redirect"

// redirectTo answers every request with a 302 to target and counts the requests.
func redirectTo(t *testing.T, target string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewTLSServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		hits.Add(1)
		nethttp.Redirect(w, r, target, nethttp.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// downgradeServers returns an https server redirecting to a plain http server on
// the same hostname and another port, which records every request it receives.
func downgradeServers(t *testing.T) (secure *httptest.Server, hits *atomic.Int64, seen func() []string) {
	t.Helper()
	plain, seen := authServer(t)
	secure, hits = redirectTo(t, plain.URL+"/landing")
	return secure, hits, seen
}

func TestClientRefusesCredentialedRedirectDowngrade(t *testing.T) {
	interceptor := func(_ context.Context, r *nethttp.Request) error {
		r.Header.Set(headerAuthorization, "Bearer "+redirectSecret)
		return nil
	}
	tests := []struct {
		name      string
		configure func(*Builder) *Builder
		req       Request
	}{
		{
			name:      "default_authorization_header",
			configure: func(b *Builder) *Builder { return b.WithDefaultHeader(headerAuthorization, "Bearer "+redirectSecret) },
		},
		{
			name:      "builder_basic_auth",
			configure: func(b *Builder) *Builder { return b.WithBasicAuth("user", redirectSecret) },
		},
		{
			name: "request_authorization_header",
			req:  Request{Headers: map[string]string{headerAuthorization: "Bearer " + redirectSecret}},
		},
		{
			name: "request_basic_auth",
			req:  Request{Auth: &BasicAuth{Username: "user", Password: redirectSecret}},
		},
		{
			name:      "request_interceptor",
			configure: func(b *Builder) *Builder { return b.WithRequestInterceptor(interceptor) },
		},
		{
			name: "authorization_behind_an_empty_first_value",
			configure: func(b *Builder) *Builder {
				return b.WithRequestInterceptor(func(_ context.Context, r *nethttp.Request) error {
					r.Header.Set(headerAuthorization, "")
					r.Header.Add(headerAuthorization, "Bearer "+redirectSecret)
					return nil
				})
			},
		},
		{
			name: "noncanonical_authorization_key",
			configure: func(b *Builder) *Builder {
				return b.WithRequestInterceptor(func(_ context.Context, r *nethttp.Request) error {
					r.Header["authorization"] = []string{"Bearer " + redirectSecret}
					return nil
				})
			},
		},
		{
			name: "cookie_only",
			req:  Request{Headers: map[string]string{"Cookie": "session=" + redirectSecret}},
		},
		{
			name: "proxy_authorization_only",
			req:  Request{Headers: map[string]string{"Proxy-Authorization": "Basic " + redirectSecret}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			secure, hits, seen := downgradeServers(t)
			b := NewBuilder(quietLogger()).WithTransport(secure.Client().Transport)
			if tc.configure != nil {
				b = tc.configure(b)
			}
			c, err := b.Build()
			require.NoError(t, err)

			req := tc.req
			req.URL = secure.URL
			_, err = c.Get(context.Background(), &req)
			require.ErrorIs(t, err, ErrRedirectDowngrade)
			assert.NotContains(t, err.Error(), redirectSecret)
			assert.Empty(t, seen(), "the http hop must never be requested")
			assert.Equal(t, int64(1), hits.Load())
		})
	}
}

func TestClientRefusesRedirectDowngradeToUserinfo(t *testing.T) {
	plain, seen := authServer(t)
	secure, hits := redirectTo(t, strings.Replace(plain.URL, "http://", "http://user:"+redirectSecret+"@", 1)+"/landing")
	c, err := NewBuilder(quietLogger()).WithTransport(secure.Client().Transport).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.NotContains(t, err.Error(), redirectSecret)
	assert.Empty(t, seen(), "the http hop must never be requested")
	assert.Equal(t, int64(1), hits.Load())
}

func TestClientRefusesRedirectDowngradeWithoutRetry(t *testing.T) {
	secure, hits, seen := downgradeServers(t)
	c, err := NewBuilder(quietLogger()).
		WithTransport(secure.Client().Transport).
		WithRetries(2, time.Millisecond).
		WithDefaultHeader(headerAuthorization, "Bearer "+redirectSecret).
		Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.NotContains(t, err.Error(), redirectSecret)
	assert.Empty(t, seen(), "the http hop must never be requested")
	assert.Equal(t, int64(1), hits.Load(), "a refused downgrade is terminal, not retried")
}

func TestClientFollowsRedirectDowngradeWithoutCredential(t *testing.T) {
	secure, _, seen := downgradeServers(t)
	c, err := NewBuilder(quietLogger()).WithTransport(secure.Client().Transport).Build()
	require.NoError(t, err)

	resp, err := c.Get(context.Background(), &Request{URL: secure.URL, Headers: map[string]string{"X-Trace": "t"}})
	require.NoError(t, err)
	assert.Equal(t, nethttp.StatusOK, resp.StatusCode)
	assert.Equal(t, []string{""}, seen())
}

func TestCheckRedirectAllowsDowngradeWithoutCredential(t *testing.T) {
	first := &nethttp.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com"}}
	hop := &nethttp.Request{URL: &url.URL{Scheme: "http", Host: "cdn.example.net"}, Header: nethttp.Header{}}
	require.NoError(t, checkRedirect(hop, []*nethttp.Request{first}), "net/http stripped the credentials, so nothing leaks")

	hop.Header.Set(headerAuthorization, "Bearer x")
	require.ErrorIs(t, checkRedirect(hop, []*nethttp.Request{first}), ErrRedirectDowngrade)
}

func TestClientGuardsCallerClientWithoutRedirectPolicy(t *testing.T) {
	secure, _, seen := downgradeServers(t)
	custom := secure.Client()
	require.Nil(t, custom.CheckRedirect)

	c, err := NewBuilder(quietLogger()).
		WithHTTPClient(custom).
		WithDefaultHeader(headerAuthorization, "Bearer "+redirectSecret).
		Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.Empty(t, seen())
	assert.Nil(t, custom.CheckRedirect, "Build must not mutate the caller's client")
}

func TestClientKeepsCallerRedirectPolicy(t *testing.T) {
	secure, _, seen := downgradeServers(t)
	custom := secure.Client()
	custom.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nil }

	c, err := NewBuilder(quietLogger()).
		WithHTTPClient(custom).
		WithDefaultHeader(headerAuthorization, "Bearer "+redirectSecret).
		Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.NoError(t, err)
	assert.Equal(t, []string{"Bearer " + redirectSecret}, seen(), "the caller's policy governs, downgrade included")
}

func TestClientFollowsSameSchemeRedirectWithAuthorization(t *testing.T) {
	tests := []struct {
		name   string
		newSrv func(nethttp.Handler) *httptest.Server
	}{
		{name: "https_to_https", newSrv: httptest.NewTLSServer},
		{name: "http_to_http", newSrv: httptest.NewServer},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var landed atomic.Value
			srv := tc.newSrv(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
				if r.URL.Path == "/start" {
					nethttp.Redirect(w, r, "/landing", nethttp.StatusFound)
					return
				}
				landed.Store(r.Header.Get(headerAuthorization))
			}))
			t.Cleanup(srv.Close)

			c, err := NewBuilder(quietLogger()).
				WithHTTPClient(srv.Client()).
				WithDefaultHeader(headerAuthorization, "Bearer "+redirectSecret).
				Build()
			require.NoError(t, err)

			resp, err := c.Get(context.Background(), &Request{URL: srv.URL + "/start"})
			require.NoError(t, err)
			assert.Equal(t, nethttp.StatusOK, resp.StatusCode)
			assert.Equal(t, "Bearer "+redirectSecret, landed.Load())
		})
	}
}

func TestClientCapsRedirectsAtTen(t *testing.T) {
	srv := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if n < maxRedirects {
			nethttp.Redirect(w, r, "/"+strconv.Itoa(n+1), nethttp.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := NewBuilder(quietLogger()).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: srv.URL + "/1"})
	require.NoError(t, err, "nine redirects are followed")
	_, err = c.Get(context.Background(), &Request{URL: srv.URL + "/0"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "httpclient: stopped after 10 redirects")
}

func TestBearerTokenFileRefusesRedirectDowngradeWithoutRetry(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "token", []byte(redirectSecret))
	secure, hits, seen := downgradeServers(t)

	c, err := NewBuilder(quietLogger()).
		WithHTTPClient(secure.Client()).
		WithRetries(2, time.Millisecond).
		WithBearerTokenFile(path, BearerTokenFileOptions{}).
		Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.NotContains(t, err.Error(), redirectSecret)
	assert.Empty(t, seen(), "the http hop must never be requested")
	assert.Equal(t, int64(1), hits.Load(), "a refused downgrade is terminal, not retried")
}

func TestBearerTokenFileFollowsSameSchemeRedirect(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "token", []byte(redirectSecret))
	var landed atomic.Value
	secure := httptest.NewTLSServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.URL.Path == "/start" {
			nethttp.Redirect(w, r, "/landing", nethttp.StatusFound)
			return
		}
		landed.Store(r.Header.Get(headerAuthorization))
	}))
	t.Cleanup(secure.Close)

	c, err := NewBuilder(quietLogger()).WithHTTPClient(secure.Client()).WithBearerTokenFile(path, BearerTokenFileOptions{}).Build()
	require.NoError(t, err)

	resp, err := c.Get(context.Background(), &Request{URL: secure.URL + "/start"})
	require.NoError(t, err)
	assert.Equal(t, nethttp.StatusOK, resp.StatusCode)
	assert.Equal(t, "Bearer "+redirectSecret, landed.Load())
}

func TestBearerTokenFileKeepsCallerRedirectPolicy(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "token", []byte(redirectSecret))
	secure, _, seen := downgradeServers(t)
	custom := secure.Client()
	custom.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nil }

	c, err := NewBuilder(quietLogger()).WithHTTPClient(custom).WithBearerTokenFile(path, BearerTokenFileOptions{}).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.NoError(t, err)
	assert.Equal(t, []string{"Bearer " + redirectSecret}, seen(), "the caller's policy governs, downgrade included")
}

func TestClientRefusesADowngradeAfterAnUpgradeHop(t *testing.T) {
	plain, seen := authServer(t)
	secure, hits := redirectTo(t, strings.Replace(plain.URL, "http://", "http://user:"+redirectSecret+"@", 1)+"/landing")
	entry := httptest.NewServer(nethttp.RedirectHandler(secure.URL, nethttp.StatusFound))
	t.Cleanup(entry.Close)
	c, err := NewBuilder(quietLogger()).WithTransport(secure.Client().Transport).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: entry.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.Empty(t, seen(), "the http hop after the https one must never be requested")
	assert.Equal(t, int64(1), hits.Load())
}

// locationSecrets are the parts of a credentialed URL no error may render.
var locationSecrets = []string{"zq9x", "u:", "token", "frag"}

func assertNoLocationSecret(t *testing.T, err error) {
	t.Helper()
	for _, secret := range locationSecrets {
		assert.NotContains(t, err.Error(), secret)
	}
}

func TestClientRedirectErrorDropsLocationCredentials(t *testing.T) {
	plain, seen := authServer(t)
	secure, _ := redirectTo(t, strings.Replace(plain.URL, "http://", "http://u:zq9x@", 1)+"/landing?token=zq9x#frag")
	c, err := NewBuilder(quietLogger()).WithTransport(secure.Client().Transport).Build()
	require.NoError(t, err)

	_, err = c.Get(context.Background(), &Request{URL: secure.URL})
	require.ErrorIs(t, err, ErrRedirectDowngrade)
	assert.Equal(t, `network error: request execution failed: Get "`+secure.URL+`/REDACTED": `+ErrRedirectDowngrade.Error(), err.Error())
	assert.NotContains(t, err.Error(), strings.TrimPrefix(plain.URL, "http://"), "the refused hop is never named")
	assertNoLocationSecret(t, err)
	assert.Empty(t, seen())
}

// net/http quotes a Location it cannot parse, or a header line it cannot read, in the
// *url.Error's reason: peer text, withheld by type. The response is written raw so a
// control byte reaches the client.
func TestClientLocationParseErrorWithholdsTheLocation(t *testing.T) {
	const parseReason = "transport error detail withheld (*errors.errorString)"
	tests := []struct{ name, location, want string }{
		{name: "absolute_password_location", location: "https://u:zq9x%zz@api.example/x?token=zq9x#frag", want: parseReason},
		{name: "scheme_relative_userinfo", location: "//u:zq9x%zz@api.example/x", want: parseReason},
		{name: "scheme_less_userinfo", location: ":zq9x@api.example/x", want: parseReason},
		{name: "relative_query_only", location: "/x%zz?token=zq9x", want: parseReason},
		{name: "control_byte_header_line", location: "/x\x01?token=zq9x", want: "transport error detail withheld (*fmt.wrapError)"},
	}
	c, err := NewBuilder(quietLogger()).Build()
	require.NoError(t, err)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
				conn, buf, _ := w.(nethttp.Hijacker).Hijack()
				buf.WriteString("HTTP/1.1 302 Found\r\nLocation: " + tc.location + "\r\nContent-Length: 0\r\n\r\n")
				buf.Flush()
				conn.Close()
			}))
			t.Cleanup(srv.Close)

			_, err := c.Get(context.Background(), &Request{URL: srv.URL})
			require.Error(t, err)
			assert.Equal(t, `network error: request execution failed: Get "`+srv.URL+`/REDACTED": `+tc.want, err.Error())
			assertNoLocationSecret(t, err)
		})
	}
}

func TestClientRequestBuildErrorWithholdsTheURL(t *testing.T) {
	tests := []struct{ name, url, want string }{
		{name: "password_escape_withheld", url: "https://u:zq9x%zz@api.example/x?token=zq9x#frag", want: `parse "REDACTED": invalid URL`},
		{name: "password_read_as_port_withheld", url: "https://user:s3@cret:zq9x", want: `parse "REDACTED": invalid URL`},
		{name: "path_escape_withheld", url: "https://api.example/x%zz?token=zq9x#frag", want: `parse "REDACTED": invalid URL`},
		{name: "host_character_withheld", url: "https://api example/x?token=zq9x", want: `parse "REDACTED": invalid URL`},
		{name: "control_character_named", url: "https://api.example/x?token=zq9x\n", want: `parse "REDACTED": net/url: invalid control character in URL`},
		{name: "leading_space_named", url: " https://api.example/x?token=zq9x", want: `parse "REDACTED": first path segment in URL cannot contain colon`},
		{name: "missing_scheme_named", url: "://api.example/x?token=zq9x", want: `parse "REDACTED": missing protocol scheme`},
		{name: "open_bracket_named", url: "https://[::1/x?token=zq9x", want: `parse "REDACTED": missing ']' in host`},
		{name: "userinfo_named", url: "https://u ser:zq9x@api.example/x", want: `parse "REDACTED": net/url: invalid userinfo`},
	}
	c, err := NewBuilder(quietLogger()).Build()
	require.NoError(t, err)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.Get(context.Background(), &Request{URL: tc.url})
			require.Error(t, err)
			assert.Equal(t, "network error: failed to create HTTP request: "+tc.want, err.Error())
			assertNoLocationSecret(t, err)
		})
	}
}

// TestExecutionErrorRedactsTheURLError pins the terminal error's URL to the sent request's
// authority, never the *url.Error's own URL, which after a redirect is the hop or the raw
// Location, and keeps a reason only when its text cannot quote a path.
func TestExecutionErrorRedactsTheURLError(t *testing.T) {
	sent, err := url.Parse("https://user:" + redirectSecret + "@api.example:8443/accounts/4111111111111111?token=zq9x#frag")
	require.NoError(t, err)
	tests := []struct {
		name   string
		hopURL string
		cause  error
		want   string
	}{
		{name: "sentinel_kept", hopURL: "http://u:zq9x@other.example/landing?token=zq9x#frag", cause: ErrRedirectDowngrade, want: ErrRedirectDowngrade.Error()},
		{name: "unparseable_hop_ignored", hopURL: "http://user:" + redirectSecret + "@[::1%zz]/", cause: errTooManyRedirects, want: errTooManyRedirects.Error()},
		{
			name:   "quoting_reason_withheld",
			hopURL: sent.String(),
			cause:  errors.New(`refusing "https://u:zq9x@h/4111111111111111"`),
			want:   "transport error detail withheld (*errors.errorString)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			urlErr := &url.Error{Op: "Get", URL: tc.hopURL, Err: tc.cause}
			got := executionError(urlErr, sent)
			assert.Equal(t, `network error: request execution failed: Get "https://api.example:8443/REDACTED": `+tc.want, got.Error())
			assertNoLocationSecret(t, got)
			assert.NotContains(t, got.Error(), "4111111111111111")
			assert.Equal(t, tc.hopURL, urlErr.URL, "the transport's error is never mutated")
			require.ErrorIs(t, got, tc.cause)
			var rendered *url.Error
			require.ErrorAs(t, got, &rendered)
			assert.NotSame(t, urlErr, rendered, "the transport's *url.Error is not in the chain")
		})
	}
}
