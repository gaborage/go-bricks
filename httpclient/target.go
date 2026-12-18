package httpclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/gaborage/go-bricks/internal/credurl"
	"github.com/gaborage/go-bricks/jose"
)

// redactedToken stands in for every part of an outbound URL the client does not print.
const redactedToken = "REDACTED"

// The schemes whose authority the client renders: the two net/http's transport serves.
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// maxKindDepth bounds how many wrapped types reasonKind names after the first.
const maxKindDepth = 3

// errTooManyRedirects is checkRedirect's refusal after maxRedirects hops.
var errTooManyRedirects = fmt.Errorf("httpclient: stopped after %d redirects", maxRedirects)

// renderTarget renders an outbound URL for a log field or an error as its scheme and
// authority followed by /REDACTED, whatever the path. A URL that names no trusted authority
// renders as REDACTED alone. Userinfo, the query, the fragment and an IPv6 zone are never
// rendered.
func renderTarget(u *url.URL) string {
	trusted := trustedAuthority(u)
	if trusted == nil {
		return redactedToken
	}
	return trusted.Scheme + "://" + trusted.Host + "/" + redactedToken
}

// trustedAuthority returns a copy of u without its IPv6 zone, for a span or a metric, when
// u's host and port are what the caller wrote as host and port, and nil otherwise: nil, a
// scheme other than http or https, no host, an opaque URL (one a request interceptor
// builds by hand can carry a Host too), a host url.Parse would not yield, or an unencoded
// '@' after the authority. url.Parse ends the authority at the first '/', '?' or '#', so
// one left unencoded in a password turns password text into the host it reads; the '@'
// left behind is the only mark, and "/users/a@b" has the same shape, so both are refused
// (credurl.HasAtAfterAuthority, the rule the broker URLs use).
func trustedAuthority(u *url.URL) *url.URL {
	if authorityFault(u) != "" {
		return nil
	}
	trusted := *u
	trusted.Host = withoutZone(u.Host)
	return &trusted
}

// withoutZone returns host without the zone of a bracketed IPv6 address: the text from the
// first '%' to the last ']'. url.Parse checks the address and takes any text as its zone,
// a ']' included, so no sink prints one. A '%' in a host without brackets is part of a
// name, and a name is the caller's.
func withoutZone(host string) string {
	if !strings.HasPrefix(host, "[") {
		return host
	}
	address, zone, zoned := strings.Cut(host, "%")
	end := strings.LastIndexByte(zone, ']')
	if !zoned || end < 0 {
		return host
	}
	return address + zone[end:]
}

// sentURL returns a copy of the URL an attempt is about to send. A response interceptor
// or a RoundTripper can rewrite the request's URL afterwards, so every sink that runs
// after the send reads the copy.
func sentURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	sent := *u
	return &sent
}

// authorityFault says in fixed words why trustedAuthority refuses u, and "" when it does
// not. A withheld reason carries it, so "REDACTED" with a withheld reason still tells a
// caller who forgot the scheme what to fix.
func authorityFault(u *url.URL) string {
	switch {
	case u == nil:
		return "the request has no URL"
	case u.Opaque != "":
		return "the request URL is opaque"
	case u.Scheme == "":
		return "the request URL has no scheme"
	case u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS:
		// Any other scheme, however well formed, is text an interceptor or the caller chose.
		// net/http's transport compares the scheme the same way, case included.
		return "the request URL has a scheme that is not http or https"
	case u.Host == "":
		return "the request URL has no host"
	case !hostAsParsed(u):
		// url.Parse never yields such a host; an interceptor that sets Host by hand can.
		return "the request URL has a host that is not a host and port"
	case credurl.HasAtAfterAuthority(u):
		return "the request URL has an unencoded '@' after its authority"
	case !dialablePort(u.Port()):
		return "the request URL has a port outside 1-65535"
	}
	return ""
}

// hostAsParsed reports whether url.Parse yields u.Host back from u's scheme and host
// alone. A host holding userinfo, a path, a query, a fragment or a port that is not
// digits does not: written out, it is escaped or refused, never read back as the same
// host. Three shapes are refused before the parse, which keeps a space inside an IPv6
// zone, takes a ']' in a host that opens with no '[', and counts colons only while
// GODEBUG urlstrictcolons is on: an ASCII space or control byte anywhere, a bracket in a
// host that does not open with one, and a second colon outside a bracketed address. A
// byte above ASCII is left to the parse, which yields it from a caller's URL too.
func hostAsParsed(u *url.URL) bool {
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return false
	}
	afterAddress := u.Host
	if strings.HasPrefix(afterAddress, "[") {
		afterAddress = afterAddress[strings.LastIndexByte(afterAddress, ']')+1:]
	} else if strings.ContainsAny(afterAddress, "[]") {
		return false
	}
	if strings.Count(afterAddress, ":") > 1 {
		return false
	}
	parsed, err := url.Parse((&url.URL{Scheme: u.Scheme, Host: u.Host}).String())
	return err == nil && parsed.Host == u.Host
}

// dialablePort reports an absent port or one in 1-65535. url.Parse accepts any run of
// digits, so any other port is data, not an address.
func dialablePort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}

// redactTransportError returns a fresh *url.Error naming sent as renderTarget renders it,
// never the transport's URL, which after a redirect is the hop or the peer's raw Location.
// Its reason is the transport's only when reasonIsSafe holds.
func redactTransportError(err error, sent *url.URL) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return withholdFor(err, sent)
	}
	reason := urlErr.Err
	if !reasonIsSafe(reason, urlErr.URL, sent) {
		withheld := withholdFor(reason, sent)
		withheld.underURLError = true
		reason = withheld
	}
	return &url.Error{Op: urlErr.Op, URL: renderTarget(sent), Err: reason}
}

// fixedParseReasons are net/url's parse reasons whose whole text is fixed. A reason is
// matched whole, so one that quotes any input never equals one of these.
var fixedParseReasons = []string{
	"net/url: invalid control character in URL",
	"first path segment in URL cannot contain colon",
	"missing protocol scheme",
	"missing ']' in host",
	"net/url: invalid userinfo",
}

// redactInvalidURL replaces a request-build *url.Error, whose URL quotes the caller's URL,
// with one naming REDACTED. Its reason is kept when it is one of fixedParseReasons, so a
// stray newline or a forgotten scheme is still named, and reads "invalid URL" otherwise.
// Any other error is returned unchanged.
func redactInvalidURL(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	reason := urlErr.Err
	if reason == nil || !slices.Contains(fixedParseReasons, reason.Error()) {
		reason = &withheldError{msg: invalidURLReason, err: reason, underURLError: true}
	}
	return &url.Error{Op: urlErr.Op, URL: redactedToken, Err: reason}
}

// safeReason returns reason when reasonIsSafe holds, and a withheld stand-in otherwise. It
// serves a reason no *url.Error sits above, such as a body-read failure.
func safeReason(reason error, hopURL string, sent *url.URL) error {
	if reasonIsSafe(reason, hopURL, sent) {
		return reason
	}
	return withholdFor(reason, sent)
}

// reasonIsSafe reports a transport reason whose text cannot hold a path, query or
// fragment, or bytes the peer chose: a fixed-text sentinel, or a network error whose
// every level the network stack wrote (networkTextIsFixed), and then only when the
// failing hop is the request's own trusted authority, so the address is one the caller
// wrote, or its transport's own proxy, and when the text holds no '%'. Network-stack text
// has one only in an IPv6 zone, which is free text whoever wrote it: the request's host, a
// proxy, a local address, or the resolver's own server. A certificate error is never
// kept: it prints names from the peer's certificate. Nor is a TLS record error, two of
// whose messages print a number the peer sent.
// The type is read from the error that wrote the text, so wrapper text is never printed.
//
//nolint:errorlint // identity on purpose: errors.Is and errors.As would accept a wrapper whose own text is unknown
func reasonIsSafe(reason error, hopURL string, sent *url.URL) bool {
	origin := textOrigin(reason)
	switch origin {
	case context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF,
		ErrRedirectDowngrade, errTooManyRedirects, nethttp.ErrSchemeMismatch,
		errJOSEOutboundNeedsResolver, errJOSEInboundNeedsResolver:
		return true
	}
	switch r := origin.(type) {
	case *rejectedSuccessError:
		_, refusal := r.err.(*plaintextRefusalError)
		return refusal || r.err == errJOSEInboundNeedsResolver
	case *net.OpError:
		hop, err := url.Parse(hopURL)
		return networkTextIsFixed(r) && !strings.Contains(r.Error(), "%") &&
			err == nil && authorityFault(sent) == "" && hop.Host == sent.Host
	}
	return false
}

// networkTextIsFixed reports an error every level of whose text is an operation name, an
// address the dial used, a resolver's verdict, an errno, the I/O deadline or a TLS alert
// name. A *net.OpError prints whatever it wraps, a proxy's certificate error included, so
// each level is judged and an unnamed one fails the whole chain.
//
//nolint:errorlint // identity on purpose, as in reasonIsSafe
func networkTextIsFixed(err error) bool {
	if err == nil {
		return false
	}
	switch e := textOrigin(err).(type) {
	case *net.OpError:
		return networkTextIsFixed(e.Err)
	case *os.SyscallError:
		return networkTextIsFixed(e.Err)
	case syscall.Errno, *net.DNSError, *net.AddrError:
		return true
	default:
		return e == os.ErrDeadlineExceeded || isTLSAlert(e)
	}
}

// isTLSAlert reports the TLS stack's alert error for a code it has a name for
// ("tls: unknown certificate authority"). The peer sends the code; an unnamed one prints
// as the number ("tls: alert(200)") and is not kept. The type is unexported, so it is
// recognized by its declaring package and name.
func isTLSAlert(err error) bool {
	t := reflect.TypeOf(err)
	return t.PkgPath() == "crypto/tls" && t.Name() == "alert" && !strings.HasPrefix(err.Error(), "tls: alert(")
}

// reasonKind names a withheld reason by the Go types of the errors that wrote its text,
// outermost first, so a certificate or dial failure stays recognizable: types only.
//
//nolint:errorlint // identity on purpose, as in reasonIsSafe
func reasonKind(err error) string {
	origin := textOrigin(err)
	kinds := []string{fmt.Sprintf("%T", origin)}
	for range maxKindDepth {
		var inner error
		switch e := origin.(type) {
		case *net.OpError:
			inner = e.Err
		case *os.SyscallError:
			inner = e.Err
		case *tls.CertificateVerificationError:
			inner = e.Err
		}
		if inner == nil {
			break
		}
		origin = textOrigin(inner)
		kinds = append(kinds, fmt.Sprintf("%T", origin))
	}
	return strings.Join(kinds, ": ")
}

// textOrigin follows single wrappers that add no text of their own, such as the TLS
// stack's permanent-error wrapper, to the error that wrote err's text.
func textOrigin(err error) error {
	for {
		inner := errors.Unwrap(err)
		if inner == nil || inner.Error() != err.Error() {
			return err
		}
		err = inner
	}
}

// withholdFor is withhold for a request to sent: when sent's authority is not trusted, the
// text also says why, since the rendered URL is then the bare REDACTED.
func withholdFor(err error, sent *url.URL) *withheldError {
	withheld := withhold(err)
	if fault := authorityFault(sent); fault != "" {
		withheld.msg += ": " + fault
	}
	return withheld
}

// withhold names a withheld reason by its types (reasonKind), or by its code when it is a
// JOSE error: a key misconfiguration fails before the wire and the code is what identifies it.
func withhold(err error) *withheldError {
	kind := reasonKind(err)
	var joseErr *jose.Error
	if errors.As(err, &joseErr) {
		kind = joseErr.Code
	}
	return &withheldError{msg: fmt.Sprintf("%s (%s)", withheldTransportReason, kind), err: err}
}

// withheldError stands in for a reason the client does not print. It has no Unwrap, so a
// reporter that walks the chain and prints each level never reaches the original text, but
// errors.Is, errors.As and Timeout still answer from the original.
type withheldError struct {
	msg string
	err error
	// underURLError marks a node that is a *url.Error's reason. See Timeout.
	underURLError bool
}

func (e *withheldError) Error() string        { return e.msg }
func (e *withheldError) Is(target error) bool { return errors.Is(e.err, target) }

// As answers from the original, except for a *url.Error: its URL is the one withheld.
func (e *withheldError) As(target any) bool {
	if _, ok := target.(**url.Error); ok {
		return false
	}
	return errors.As(e.err, target)
}

// Timeout and Temporary answer as the chain did with the original in this node's place.
// Under a *url.Error that is the original itself, never an error it wraps, because
// (*url.Error).Timeout asserts on its direct reason. Anywhere else errors.As to net.Error
// stops at this node, where it used to walk on, so the first net.Error in the original
// chain answers.
func (e *withheldError) Timeout() bool {
	if !e.underURLError {
		var netErr net.Error
		return errors.As(e.err, &netErr) && netErr.Timeout()
	}
	t, ok := e.err.(interface{ Timeout() bool })
	return ok && t.Timeout()
}

//nolint:staticcheck // net.Error.Temporary is deprecated, but callers that still ask must get the old answer
func (e *withheldError) Temporary() bool {
	if !e.underURLError {
		var netErr net.Error
		return errors.As(e.err, &netErr) && netErr.Temporary()
	}
	t, ok := e.err.(interface{ Temporary() bool })
	return ok && t.Temporary()
}

// finalHop names the URL the response came from: the last redirect hop. It is empty when
// a RoundTripper left Response.Request unset, which reasonIsSafe then reads as a foreign hop.
func finalHop(resp *nethttp.Response) string {
	if resp.Request == nil || resp.Request.URL == nil {
		return ""
	}
	return resp.Request.URL.String()
}
