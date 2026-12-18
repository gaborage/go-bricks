package httpclient

import (
	"errors"
	nethttp "net/http"
	"strings"
)

// maxRedirects restates net/http's default cap, which a CheckRedirect replaces.
const maxRedirects = 10

const headerReferer = "Referer"

// ErrRedirectDowngrade reports a refused redirect from https to http whose next
// hop would carry Authorization, Cookie or Proxy-Authorization. It is terminal:
// the client never retries it. The error never carries the header's value.
var ErrRedirectDowngrade = errors.New("httpclient: refusing a redirect from https to http: it would send a credential header in cleartext")

// redirectCredentialHeaders are the request-side credentials among the six
// headers net/http treats as sensitive on a redirect.
var redirectCredentialHeaders = [...]string{headerAuthorization, "Cookie", "Proxy-Authorization"}

// guardRedirects installs checkRedirect on a client that has no redirect policy
// of its own; a caller's CheckRedirect governs entirely.
func guardRedirects(c *nethttp.Client) {
	if c.CheckRedirect == nil {
		c.CheckRedirect = checkRedirect
	}
}

// checkRedirect refuses a hop from https to http that would carry a credential
// header. net/http copies the headers it forwards onto req before calling
// CheckRedirect, and forwards them to the same hostname whatever the scheme or port.
// It also drops the Referer net/http derives from the previous hop's URL (path, query
// and fragment included), keeping one the caller set on the request.
func checkRedirect(req *nethttp.Request, via []*nethttp.Request) error {
	if req.Header.Get(headerReferer) != via[0].Header.Get(headerReferer) {
		req.Header.Del(headerReferer)
	}
	if len(via) >= maxRedirects {
		return errTooManyRedirects
	}
	if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" && carriesCredential(req) {
		return ErrRedirectDowngrade
	}
	return nil
}

// carriesCredential reports a credential in the hop's URL userinfo, which net/http turns
// into Authorization after CheckRedirect returns, or any non-empty value under a
// credential header, whatever the key's casing and however many values it holds.
func carriesCredential(req *nethttp.Request) bool {
	if req.URL.User != nil {
		return true
	}
	for key, values := range req.Header {
		if isCredentialHeader(key) && hasNonEmpty(values) {
			return true
		}
	}
	return false
}

func isCredentialHeader(key string) bool {
	for _, name := range redirectCredentialHeaders {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func hasNonEmpty(values []string) bool {
	for _, v := range values {
		if v != "" {
			return true
		}
	}
	return false
}
