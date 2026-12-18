package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/jose"
)

func TestRenderTarget(t *testing.T) {
	tests := []struct{ name, raw, want string }{
		{name: "ordinary_path", raw: "https://api.example.com/accounts/4111111111111111", want: "https://api.example.com/REDACTED"},
		{name: "root_slash", raw: "https://api.example.com/", want: "https://api.example.com/REDACTED"},
		{name: "no_path", raw: "https://api.example.com", want: "https://api.example.com/REDACTED"},
		{name: "port_kept", raw: "http://10.0.0.1:8080/x", want: "http://10.0.0.1:8080/REDACTED"},
		{name: "ipv6_zone_dropped", raw: "https://[fe80::1%25accounts-" + testPAN + "]:8443/x", want: "https://[fe80::1]:8443/REDACTED"},
		{name: "ipv6_zone_dropped_without_port", raw: "http://[fe80::1%25eth0]/x", want: "http://[fe80::1]/REDACTED"},
		{name: "other_scheme", raw: "ws://api.example.com/x", want: redactedToken},
		{name: "userinfo_query_fragment_dropped", raw: "https://u:pw@api.example.com/x?pan=1#f", want: "https://api.example.com/REDACTED"},
		{name: "escaped_at_in_path_trusted", raw: "https://api.example.com/users/a%40b.example", want: "https://api.example.com/REDACTED"},
		{name: "at_in_path", raw: "https://api.example.com/users/a@b.example/x", want: redactedToken},
		{name: "at_in_query", raw: "https://api.example.com/x?email=a@b.example", want: redactedToken},
		{name: "at_in_fragment", raw: "https://api.example.com/x#a@b", want: redactedToken},
		{name: "opaque", raw: "http:accounts/4111111111111111", want: redactedToken},
		{name: "no_scheme", raw: "//api.example.com/x", want: redactedToken},
		{name: "relative", raw: "/accounts/4111111111111111", want: redactedToken},
		{name: "password_slash", raw: "http://u:12/x@api.example.com/z", want: redactedToken},
		{name: "password_question", raw: "http://u:12?x@api.example.com/z", want: redactedToken},
		{name: "port_above_range", raw: "http://api.example.com:4111111111111111/z", want: redactedToken},
		{name: "port_zero", raw: "http://api.example.com:0/z", want: redactedToken},
		{name: "port_max", raw: "http://api.example.com:65535/z", want: "http://api.example.com:65535/REDACTED"},
		{name: "port_over_max", raw: "http://api.example.com:65536/z", want: redactedToken},
		{name: "password_hash", raw: "http://u:12#x@api.example.com/z", want: redactedToken},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, renderTarget(u))
		})
	}
	assert.Equal(t, redactedToken, renderTarget(nil))
	handBuilt := &url.URL{Scheme: "https", Host: "api.example.com", Opaque: "/accounts/4111111111111111"}
	assert.Equal(t, redactedToken, renderTarget(handBuilt), "an interceptor-built opaque URL is not trusted")
}

func TestAuthorityFault(t *testing.T) {
	tests := []struct{ name, raw, want string }{
		{name: "trusted", raw: "https://api.example.com/x"},
		{name: "opaque", raw: "localhost:8080/x", want: "the request URL is opaque"},
		{name: "no_scheme", raw: "api.example.com/x", want: "the request URL has no scheme"},
		{name: "no_host", raw: "https:///x", want: "the request URL has no host"},
		{name: "at_after_authority", raw: "https://api.example.com/users/a@b", want: "the request URL has an unencoded '@' after its authority"},
		{name: "port_out_of_range", raw: "https://api.example.com:65536/x", want: "the request URL has a port outside 1-65535"},
		{name: "ipv6_zone_trusted", raw: "https://[fe80::1%25eth0]:8443/x"},
		{name: "other_scheme", raw: "ws://api.example.com/x", want: schemeFault},
		{name: "scheme_in_other_case", raw: "HTTPS://api.example.com/x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, authorityFault(u))
		})
	}
	assert.Equal(t, "the request has no URL", authorityFault(nil))

	// A host an interceptor sets by hand is not validated by url.Parse.
	refusedHosts := []string{
		"user:pw@api.example.com", "api.example.com/accounts", "api.example.com?x", "api.example.com#x", "api example.com", "api.example.com\n",
		"a:accounts-" + testPAN, "a:" + testPAN + ":443", `a\accounts\` + testPAN, "a|" + testPAN, "a\x00" + testPAN, "a\v" + testPAN,
		`[fe80::1%accounts\` + testPAN + `]`, "[::1", "::1",
		"a:" + testPAN + "]:443", "a]", "a[b", "a:1[", "[fe80::1%accounts " + testPAN + "]:443", "[fe80::1%accounts\x7f" + testPAN + "]", "[fe80::1%accounts\t" + testPAN + "]",
	}
	assertHostsRefused := func(t *testing.T) {
		for _, host := range refusedHosts {
			for _, scheme := range []string{"https", "http"} {
				handBuilt := &url.URL{Scheme: scheme, Host: host, Path: "/x"}
				assert.Equal(t, "the request URL has a host that is not a host and port", authorityFault(handBuilt), "%s %q", scheme, host)
				assert.Equal(t, redactedToken, renderTarget(handBuilt), "%s %q", scheme, host)
				assert.Nil(t, trustedAuthority(handBuilt), "%s %q", scheme, host)
			}
		}
	}
	assertHostsRefused(t)
	t.Run("without_strict_colons", func(t *testing.T) {
		// With the setting off url.Parse takes a second colon, so the rule holds without it.
		t.Setenv("GODEBUG", "urlstrictcolons=0")
		twoColons := &url.URL{Scheme: "https", Host: "a:1:2"}
		_, err := url.Parse(twoColons.String())
		require.NoError(t, err, "the setting is read in this process")
		assertHostsRefused(t)
	})

	// Only http and https are rendered, spelled as net/http's transport compares them: a
	// scheme set by hand is the setter's text, however well formed.
	for _, scheme := range []string{
		"https/accounts/" + testPAN, "x://api.example.com/accounts/" + testPAN + "#", "acct-" + testPAN,
		"ws", "wss", "unix", "http+unix", "h2c", "httpx", "htt", "HTTP", "HTTPS", "Https",
	} {
		handBuilt := &url.URL{Scheme: scheme, Host: "api.example.com", Path: "/x"}
		assert.Equal(t, schemeFault, authorityFault(handBuilt), scheme)
		assert.Equal(t, redactedToken, renderTarget(handBuilt), scheme)
		assert.Nil(t, trustedAuthority(handBuilt), scheme)
	}
	// A host url.Parse yields is the caller's.
	for _, scheme := range []string{"https", "http"} {
		for _, host := range []string{"api.example.com", "api.example.com:65535", "[::1]:80", "127.0.0.1:1", "a!b"} {
			handBuilt := &url.URL{Scheme: scheme, Host: host, Path: "/x"}
			assert.Empty(t, authorityFault(handBuilt), host)
			assert.Equal(t, scheme+"://"+host+"/REDACTED", renderTarget(handBuilt), host)
		}
	}
}

// schemeFault is the fault of a URL whose scheme is neither http nor https.
const schemeFault = "the request URL has a scheme that is not http or https"

func TestWithoutZone(t *testing.T) {
	tests := []struct{ host, want string }{
		{host: "[fe80::1%eth0]:8443", want: "[fe80::1]:8443"},
		{host: "[fe80::1%eth0]", want: "[fe80::1]"},
		{host: "[fe80::1%accounts-" + testPAN + "]:8443", want: "[fe80::1]:8443"},
		{host: "[fe80::1%a]" + testPAN + "]:1", want: "[fe80::1]:1"},
		{host: "[fe80::1%a]" + testPAN + "]", want: "[fe80::1]"},
		{host: "[fe80::1%a%" + testPAN + "]", want: "[fe80::1]"},
		{host: "[::ffff:192.0.2.1%z]:1", want: "[::ffff:192.0.2.1]:1"},
		{host: "[fe80::1%]:1", want: "[fe80::1]:1"},
		{host: "[fe80::1%]", want: "[fe80::1]"},
		{host: "[::1]:80", want: "[::1]:80"},
		{host: "api.example.com:443", want: "api.example.com:443"},
		{host: "a%b", want: "a%b"},
		{host: "a%b]", want: "a%b]"},
		{host: "[fe80::1%eth0", want: "[fe80::1%eth0"},
		{host: "", want: ""},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, withoutZone(tc.host), tc.host)
		// Every zone here is one url.Parse yields, so each sink drops it.
		handBuilt := &url.URL{Scheme: "https", Host: tc.host, Path: "/x"}
		if authorityFault(handBuilt) != "" {
			continue
		}
		assert.Equal(t, "https://"+tc.want+"/REDACTED", renderTarget(handBuilt), tc.host)
		assert.Equal(t, tc.want, trustedAuthority(handBuilt).Host, tc.host)
	}
}

func TestTrustedAuthorityIsACopyWithoutTheZone(t *testing.T) {
	u, err := url.Parse("https://[fe80::1%25accounts-" + testPAN + "]:8443/x")
	require.NoError(t, err)

	trusted := trustedAuthority(u)
	require.NotNil(t, trusted)
	assert.Equal(t, "fe80::1", trusted.Hostname())
	assert.Equal(t, "8443", trusted.Port())
	assert.Equal(t, "https", trusted.Scheme)
	assert.Equal(t, "[fe80::1%accounts-"+testPAN+"]:8443", u.Host, "the request's own URL keeps its zone")

	plain, err := url.Parse("https://api.example.com:8443/x")
	require.NoError(t, err)
	assert.Equal(t, plain, trustedAuthority(plain))
	assert.Nil(t, trustedAuthority(nil))
}

func TestSentURLIsACopy(t *testing.T) {
	u, err := url.Parse("https://api.example.com:8443/accounts/" + testPAN)
	require.NoError(t, err)

	sent := sentURL(u)
	require.Equal(t, u, sent)
	require.NotSame(t, u, sent)

	u.Scheme, u.Host, u.Opaque = "https/accounts/"+testPAN, "h/accounts/"+testPAN, "x"
	assert.Equal(t, "https://api.example.com:8443/REDACTED", renderTarget(sent), "a later rewrite of the request URL does not reach the copy")
	assert.Nil(t, sentURL(nil))
}

// sameTextError wraps an error without adding text, as the TLS stack's permanentError does.
type sameTextError struct{ err error }

func (e *sameTextError) Error() string { return e.err.Error() }
func (e *sameTextError) Unwrap() error { return e.err }

func TestReasonIsSafe(t *testing.T) {
	sent, err := url.Parse("https://api.example.com:8443/accounts/4111111111111111")
	require.NoError(t, err)
	untrusted, err := url.Parse("https://api.example.com:8443/users/a@b/4111111111111111")
	require.NoError(t, err)
	zoned, err := url.Parse("https://[fe80::1%25accounts-" + testPAN + "]:8443/x")
	require.NoError(t, err)
	// What a dial to that host returns: the address it dialed, zone included.
	zonedDial := &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 8443, Zone: "accounts-" + testPAN},
		Err: &os.SyscallError{Syscall: "connect", Err: syscall.EHOSTUNREACH},
	}
	// The same text with no address on the error, and a resolver reached at a zoned address.
	zonedResolver := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "api.example.com", Server: "[fe80::1%accounts-" + testPAN + "]:53"}}
	zonedAddrError := &net.OpError{Op: "dial", Err: &net.AddrError{Err: "missing port in address", Addr: "fe80::1%accounts-" + testPAN}}
	zonedSource := &net.OpError{Op: "dial", Net: "tcp", Source: zonedDial.Addr, Err: zonedDial.Err}
	const ownHop = "https://api.example.com:8443/accounts/4111111111111111"
	const foreignHop = "https://cdn.example.net/landing"
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	cert := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	peerText := errors.New("certificate is valid for 4111111111111111.example")
	const dialKind = "*net.OpError: *os.SyscallError: syscall.Errno"
	const certKind = "*tls.CertificateVerificationError: x509.UnknownAuthorityError"
	deep := &net.OpError{Op: "dial", Err: peerText}
	for range 4 {
		deep = &net.OpError{Op: "dial", Err: deep}
	}

	tests := []struct {
		name   string
		reason error
		hop    string
		sent   *url.URL
		want   bool
		kind   string // the withheld text's type chain; "" means the reason's own %T
		fault  string // the authority fault the withheld text ends with
	}{
		{name: "canceled_kept", reason: context.Canceled, hop: foreignHop, sent: sent, want: true},
		{name: "deadline_kept", reason: context.DeadlineExceeded, hop: foreignHop, sent: sent, want: true},
		{name: "eof_kept", reason: io.EOF, hop: foreignHop, sent: sent, want: true},
		{name: "unexpected_eof_kept", reason: io.ErrUnexpectedEOF, hop: foreignHop, sent: sent, want: true},
		{name: "downgrade_kept", reason: ErrRedirectDowngrade, hop: foreignHop, sent: sent, want: true},
		{name: "redirect_cap_kept", reason: errTooManyRedirects, hop: foreignHop, sent: sent, want: true},
		{name: "plaintext_refusal_kept", reason: &rejectedSuccessError{err: &plaintextRefusalError{peer: "p", status: 200}}, hop: foreignHop, sent: sent, want: true},
		{name: "other_rejected_success_withheld", reason: &rejectedSuccessError{err: errors.New("jose: bad")}, hop: ownHop, sent: sent},
		{name: "jose_outbound_resolver_kept", reason: errJOSEOutboundNeedsResolver, hop: foreignHop, sent: sent, want: true},
		{name: "jose_inbound_resolver_kept", reason: errJOSEInboundNeedsResolver, hop: foreignHop, sent: sent, want: true},
		{name: "jose_inbound_resolver_on_success_kept", reason: &rejectedSuccessError{err: errJOSEInboundNeedsResolver}, hop: foreignHop, sent: sent, want: true},
		{name: "op_error_own_hop_kept", reason: dial, hop: ownHop, sent: sent, want: true},
		{name: "op_error_foreign_hop_withheld", reason: dial, hop: foreignHop, sent: sent, kind: dialKind},
		{
			name: "op_error_untrusted_sent_withheld", reason: dial, hop: untrusted.String(), sent: untrusted, kind: dialKind,
			fault: ": the request URL has an unencoded '@' after its authority",
		},
		{name: "op_error_zoned_sent_withheld", reason: zonedDial, hop: zoned.String(), sent: zoned, kind: dialKind},
		{name: "addr_error_zoned_sent_withheld", reason: zonedAddrError, hop: zoned.String(), sent: zoned, kind: "*net.OpError: *net.AddrError"},
		{name: "addr_error_zoned_local_address_withheld", reason: zonedAddrError, hop: ownHop, sent: sent, kind: "*net.OpError: *net.AddrError"},
		{name: "dns_error_zoned_server_withheld", reason: zonedResolver, hop: ownHop, sent: sent, kind: "*net.OpError: *net.DNSError"},
		{name: "op_error_zoned_address_withheld", reason: zonedDial, hop: ownHop, sent: sent, kind: dialKind},
		{name: "op_error_zoned_source_withheld", reason: zonedSource, hop: ownHop, sent: sent, kind: dialKind},
		{
			name: "op_error_zoned_proxy_withheld", reason: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: zonedDial}, hop: ownHop, sent: sent,
			kind: "*net.OpError: " + dialKind,
		},
		{name: "op_error_unparseable_hop_withheld", reason: dial, hop: "http://[::1%zz]/", sent: sent, kind: dialKind},
		{name: "op_error_nil_sent_withheld", reason: dial, hop: ownHop, sent: nil, kind: dialKind, fault: ": the request has no URL"},
		{name: "dns_error_kept", reason: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "api.example.com"}}, hop: ownHop, sent: sent, want: true},
		{name: "addr_error_kept", reason: &net.OpError{Op: "dial", Err: &net.AddrError{Err: "missing port in address", Addr: "api.example.com"}}, hop: ownHop, sent: sent, want: true},
		{name: "nested_op_error_kept", reason: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial}, hop: ownHop, sent: sent, want: true},
		{name: "op_error_wrapping_cert_withheld", reason: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: cert}, hop: ownHop, sent: sent, kind: "*net.OpError: " + certKind},
		{name: "op_error_wrapping_text_withheld", reason: &net.OpError{Op: "dial", Err: peerText}, hop: ownHop, sent: sent, kind: "*net.OpError: *errors.errorString"},
		{
			name:   "syscall_error_wrapping_text_withheld",
			reason: &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: peerText}}, hop: ownHop, sent: sent,
			kind: "*net.OpError: *os.SyscallError: *errors.errorString",
		},
		{name: "op_error_nil_inner_withheld", reason: &net.OpError{Op: "dial"}, hop: ownHop, sent: sent},
		{name: "kind_depth_bounded", reason: deep, hop: ownHop, sent: sent, kind: "*net.OpError: *net.OpError: *net.OpError: *net.OpError"},
		{name: "cert_error_own_hop_withheld", reason: cert, hop: ownHop, sent: sent, kind: certKind},
		{name: "cert_error_foreign_hop_withheld", reason: cert, hop: foreignHop, sent: sent, kind: certKind},
		{name: "scheme_mismatch_kept", reason: nethttp.ErrSchemeMismatch, hop: foreignHop, sent: sent, want: true},
		{name: "tls_record_withheld", reason: tls.RecordHeaderError{Msg: "oversized record received with length 41111"}, hop: ownHop, sent: sent},
		{name: "io_deadline_kept", reason: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, hop: ownHop, sent: sent, want: true},
		{name: "same_text_wrapper_seen_through", reason: &sameTextError{err: dial}, hop: ownHop, sent: sent, want: true},
		{name: "same_text_wrapper_named_by_origin", reason: &sameTextError{err: cert}, hop: ownHop, sent: sent, kind: certKind},
		{name: "texted_wrapper_withheld", reason: fmt.Errorf("upstream %s: %w", "/accounts/4111111111111111", context.Canceled), hop: ownHop, sent: sent},
		{name: "custom_error_withheld", reason: errors.New("malformed header: /accounts/4111111111111111"), hop: ownHop, sent: sent},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, reasonIsSafe(tc.reason, tc.hop, tc.sent))
			got := safeReason(tc.reason, tc.hop, tc.sent)
			if tc.want {
				assert.Equal(t, tc.reason, got, "a kept reason is returned itself")
				return
			}
			kind := tc.kind
			if kind == "" {
				kind = fmt.Sprintf("%T", tc.reason)
			}
			assert.Equal(t, "transport error detail withheld ("+kind+")"+tc.fault, got.Error())
		})
	}
}

// timeoutOnlyError reports Timeout and nothing else: no Temporary, so it is not a net.Error.
type timeoutOnlyError struct{}

func (timeoutOnlyError) Error() string { return "deadline hit on /accounts/4111111111111111" }
func (timeoutOnlyError) Timeout() bool { return true }

func TestRedactedReasonForwardsMatchingButNotText(t *testing.T) {
	sentinel := errors.New("sentinel")
	dns := &net.DNSError{Err: "no such host", Name: "api.example.com"}
	inner := fmt.Errorf("lookup /accounts/4111111111111111: %w", &net.OpError{Op: "dial", Err: fmt.Errorf("%w; %w", dns, sentinel)})
	withheld := withhold(inner)

	assert.Equal(t, "transport error detail withheld (*fmt.wrapError)", withheld.Error())
	require.NoError(t, errors.Unwrap(withheld), "a withheld node has no Unwrap")
	require.ErrorIs(t, withheld, sentinel)
	var gotDNS *net.DNSError
	require.ErrorAs(t, withheld, &gotDNS)
	assert.Same(t, dns, gotDNS)

	underURL := func(err error) error {
		withheld := withhold(err)
		withheld.underURLError = true
		return withheld
	}
	t.Run("timeout_forwarded", func(t *testing.T) {
		rendered := &url.Error{Op: "Get", URL: "https://api.example.com/REDACTED", Err: underURL(timeoutOnlyError{})}
		assert.True(t, rendered.Timeout(), "url.Error.Timeout reads the withheld node")
		var netErr net.Error
		require.ErrorAs(t, NewNetworkError(errMsgRequestExecutionFailed, rendered), &netErr)
		assert.True(t, netErr.Timeout())
		assert.False(t, (&url.Error{Err: underURL(errors.New("x"))}).Timeout())
	})

	// (*url.Error).Timeout and Temporary read their direct reason only, so a withheld node
	// must not promote a timeout that a text-adding wrapper hides from net/url.
	t.Run("wrapped_timeout_not_promoted", func(t *testing.T) {
		wrapped := fmt.Errorf("signing transport: %w", timeoutOnlyError{})
		raw := &url.Error{Op: "Get", URL: "https://api.example.com/x", Err: wrapped}
		rendered := &url.Error{Op: "Get", URL: "https://api.example.com/REDACTED", Err: underURL(wrapped)}
		assert.Equal(t, raw.Timeout(), rendered.Timeout())
		assert.False(t, rendered.Timeout())
	})
	t.Run("temporary_forwarded", func(t *testing.T) {
		assert.True(t, (&url.Error{Err: underURL(temporaryOnlyError{})}).Temporary())
		assert.False(t, (&url.Error{Err: underURL(fmt.Errorf("x: %w", temporaryOnlyError{}))}).Temporary())
		assert.False(t, (&url.Error{Err: underURL(errors.New("x"))}).Temporary())
	})

	// With no *url.Error above it, errors.As to net.Error stops at the withheld node, where
	// it used to walk the original chain: a body-read deadline under a text-adding wrapper
	// must stay a timeout.
	t.Run("body_read_timeout_found_in_the_chain", func(t *testing.T) {
		sent, err := url.Parse("https://api.example.com/accounts/4111111111111111")
		require.NoError(t, err)
		raw := fmt.Errorf("gunzip /accounts/4111111111111111: %w", &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded})
		got := NewNetworkError("failed to read response body", safeReason(raw, sent.String(), sent))
		assert.NotContains(t, got.Error(), "4111111111111111")
		var netErr net.Error
		require.ErrorAs(t, got, &netErr)
		assert.True(t, netErr.Timeout())
		assert.True(t, reportsTemporary(got))
		assert.Equal(t, classifyError(NewNetworkError("failed to read response body", raw)), classifyError(got))

		plain := NewNetworkError("failed to read response body", safeReason(errors.New("bad trailer"), sent.String(), sent))
		require.ErrorAs(t, plain, &netErr)
		assert.False(t, netErr.Timeout())
		assert.False(t, reportsTemporary(plain))
	})
}

// reportsTemporary asks the first error in the chain that has a Temporary method.
func reportsTemporary(err error) bool {
	var t interface{ Temporary() bool }
	return errors.As(err, &t) && t.Temporary()
}

// temporaryOnlyError reports Temporary and nothing else.
type temporaryOnlyError struct{}

func (temporaryOnlyError) Error() string   { return "try again" }
func (temporaryOnlyError) Temporary() bool { return true }

func TestRedactInvalidURLWithoutAReason(t *testing.T) {
	got := redactInvalidURL(&url.Error{Op: "parse", URL: "https://api.example.com/accounts/4111111111111111"})
	assert.Equal(t, `parse "REDACTED": invalid URL`, got.Error())
	plain := errors.New("net/http: invalid method")
	assert.Same(t, plain, redactInvalidURL(plain), "an error that is not a *url.Error is returned itself")
}

// TestExecutionErrorKeepsClassification pins that the rendered error classifies as the raw
// one does, so the Do span's error.type (read from the rendered error) matches the attempt
// span's (read from the raw one).
func TestExecutionErrorKeepsClassification(t *testing.T) {
	sent, err := url.Parse("https://api.example.com/accounts/4111111111111111")
	require.NoError(t, err)
	const foreign = "https://cdn.example.net/x"
	tests := []struct {
		name string
		raw  error
	}{
		{name: "dns_on_foreign_hop", raw: &url.Error{Op: "Get", URL: foreign, Err: &net.OpError{Op: "dial", Err: &net.DNSError{Name: "cdn.example.net"}}}},
		{name: "dial_on_foreign_hop", raw: &url.Error{Op: "Get", URL: foreign, Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}},
		{name: "cert_on_foreign_hop", raw: &url.Error{Op: "Get", URL: foreign, Err: &tls.CertificateVerificationError{Err: errors.New("x")}}},
		{name: "timeout_only_withheld", raw: &url.Error{Op: "Get", URL: sent.String(), Err: timeoutOnlyError{}}},
		{name: "canceled_kept", raw: &url.Error{Op: "Get", URL: sent.String(), Err: context.Canceled}},
		{name: "wrapped_timeout_withheld", raw: &url.Error{Op: "Get", URL: sent.String(), Err: fmt.Errorf("broken: %w", timeoutOnlyError{})}},
		{name: "no_url_error", raw: errors.New("/accounts/4111111111111111")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := executionError(tc.raw, sent)
			assert.Equal(t, classifyError(tc.raw), classifyError(got))
			assert.NotContains(t, got.Error(), "4111111111111111")
		})
	}
}

// TestFinalHopFailsClosedWithoutARequest pins the body-read rule for a RoundTripper that
// leaves Response.Request unset: no hop is known, so a network reason is withheld.
func TestFinalHopFailsClosedWithoutARequest(t *testing.T) {
	sent, err := url.Parse("https://api.example.com/accounts/4111111111111111")
	require.NoError(t, err)
	assert.Empty(t, finalHop(&nethttp.Response{}))
	assert.Equal(t, sent.String(), finalHop(&nethttp.Response{Request: &nethttp.Request{URL: sent}}))
	assert.False(t, reasonIsSafe(&net.OpError{Op: "read", Err: errors.New("reset")}, finalHop(&nethttp.Response{}), sent))
}

// TestWithheldReasonHidesANestedURLError pins that errors.As never reaches a *url.Error
// under a withheld node, on the transport path and on the body-read path, where no
// rendered *url.Error sits above it.
func TestWithheldReasonHidesANestedURLError(t *testing.T) {
	nested := &url.Error{Op: "Get", URL: "https://api.example.com/accounts/4111111111111111", Err: io.EOF}
	var got *url.Error
	require.NotErrorAs(t, NewNetworkError("failed to read response body", withhold(nested)), &got)
	require.ErrorIs(t, withhold(nested), io.EOF)
}

func TestWithholdNamesAJOSEErrorByCode(t *testing.T) {
	err := withhold(&jose.Error{Code: "JOSE_KID_UNKNOWN", Message: "no key for /accounts/4111111111111111"})
	assert.Equal(t, "transport error detail withheld (JOSE_KID_UNKNOWN)", err.Error())
}
