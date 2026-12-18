# ADR-191: Outbound URLs Render as Scheme and Authority Only

**Status:** Accepted
**Date:** 2026-12-15
**Related:** [ADR-167](adr_167_inbound_paths_render_from_route_template.md) (the inbound counterpart) · [ADR-083](adr_083_span_sinks_record_errors_by_type.md) (span sinks record errors by type) · [ADR-129](adr_129_httpclient_refuses_credentialed_https_downgrade.md) (the framework redirect policy) · [ADR-107](adr_107_jose_bare_jwe_mode.md) (the JOSE plaintext refusal) · GHSA-fw55-g4w6-58vj

## Context

An outbound URL path is caller data. A service that calls `GET /accounts/<number>` on a peer puts
that number in the path, and `httpclient` printed the path in three places, with no way to turn
it off:

- the `url` field of the INFO `REST client request` line (and of the DEBUG payload line);
- the `url.path` attribute of the call span and of every attempt span;
- the text of the error a failed request returns. net/http wraps a transport failure in a
  `*url.Error` that quotes the URL, the client wraps that in a `NetworkError`, and callers and
  the framework log the result.

The log filter cannot help: it matches field names, and the value sits inside a URL string.
Earlier changes removed the userinfo, the query and the fragment from the log field and from
the error text, and left the path. ADR-167 closed the same problem on the inbound side by
printing the matched route template; an outbound request has no template the framework can
vouch for.

Three related facts made the error text worse than the log line:

- After a redirect, the URL in net/http's `*url.Error` is the hop that failed, or the peer's raw
  `Location` value when the redirect was refused. The peer controls both.
- The reason in that error can quote peer bytes: a `Location` that does not parse, a malformed
  header or status line, a trailer.
- `url.Parse` ends the authority at the first `/`, `?` or `#`. A password holding one of those
  unencoded is cut there, and what `url.Parse` then reports as the host is password text. The
  only mark left is an unencoded `@` after the authority, and a path such as `/users/a@b` has the
  same shape.

Separately, on every followed redirect net/http derives a `Referer` header from the previous
URL, path and query included, and sends it to the next host.

## Decision

**The client renders an outbound URL as its scheme and authority followed by `/REDACTED`, and
prints a transport error's reason only when that reason cannot hold a path.** Everything is
inside `httpclient`; no exported API or config key is added, and no opt-out exists.

| Place | Before | After |
| --- | --- | --- |
| Log `url` | `https://api.example.com/accounts/<number>` | `https://api.example.com/REDACTED` |
| Span | `url.path=/accounts/<number>` | no `url.path`; `server.address`, `server.port`, `url.scheme` stay |
| Dial error | `Get "https://api.example.com/accounts/<number>": dial tcp …` | `Get "https://api.example.com/REDACTED": dial tcp …` |
| Error on another redirect host | names the hop or the peer's `Location` | `Get "https://api.example.com/REDACTED": transport error detail withheld (*net.OpError: *os.SyscallError: syscall.Errno)` |
| URL that does not parse | `parse "xxxxx": invalid URL` | `parse "REDACTED": invalid URL`, or one of net/url's fixed reasons (`net/url: invalid control character in URL`) |
| URL whose authority is not trusted | varies | `REDACTED` |

1. **Render from the request's own URL.** The log field, the error and the span attributes read
   the URL of the request the client sent, never the URL inside net/http's error.
2. **Refuse an authority that cannot be trusted.** A URL with no host, a scheme other than
   `http` or `https` (none included), an opaque URL, a port outside 1-65535, an unencoded `@`
   in its path, query or fragment, or a host an interceptor set by hand that `url.Parse` would
   not yield (one that does not read back as itself, such as one holding userinfo, a path, a
   space or a port that is not digits) renders as the bare
   `REDACTED`, and its spans and metrics carry no `server.address`, `server.port` or `url.scheme`
   (the duration and body-size metrics carry them empty, as for any request without a URL). A
   caller with an `@` in a path writes it as `%40` to keep the host in its telemetry. A
   withheld reason on such a request ends with the fault in fixed words (`: the request URL has
   no scheme`), so a forgotten scheme is still named. The scheme is compared as net/http's
   transport compares it, exactly and in lower case, which is what `url.Parse` yields: any
   other scheme, however well formed, is text the caller or an interceptor chose, so a client
   whose own `RoundTripper` serves `ws` or `unix` renders `REDACTED` too. A host `url.Parse`
   yields is the caller's and renders as written, without the zone of an IPv6 address: a zone
   is free text (`[fe80::1%25<anything>]`), so `[fe80::1%25eth0]:8443` renders as
   `[fe80::1]:8443`, `server.address` reads `fe80::1`, and this holds for a zone the caller
   wrote as for one an interceptor set. An attempt's span, metrics and
   returned error read a copy of the URL taken when the attempt is sent, so a response
   interceptor or a `RoundTripper` that rewrites the request's URL afterwards cannot put other
   text there.
3. **Print only reasons whose text is fixed or names an address the caller wrote.** Kept on any
   hop: `context.Canceled`, `context.DeadlineExceeded`, `io.EOF`, `io.ErrUnexpectedEOF`,
   `ErrRedirectDowngrade`, the ten-redirect refusal, `http.ErrSchemeMismatch`, the JOSE
   plaintext refusal and the JOSE transport's missing-resolver errors. Kept only when the failing hop is the request's own trusted authority: a
   `*net.OpError` every level of which the network stack wrote, that is an operation name, an
   address, an errno, a resolver's verdict (`*net.DNSError`), an address error, the I/O deadline
   or a TLS alert name. It is withheld when its text holds a `%`: network-stack text has
   one only where it prints an IPv6 zone (the request's own, a proxy's, a local address's or
   the resolver's own server's) or a host name the caller wrote with one. The address in a kept dial error is the one the transport
   dialed, a configured proxy's included: the client compares URLs, so a consumer `RoundTripper` that clones the request and
   dials another address owns what its dial errors carry. Never kept: a certificate verification error, which prints names from
   the peer's certificate; a TLS record error, which can print a number the peer sent; and a
   `*net.OpError` that wraps anything else, a proxy's certificate error for example. A withheld
   reason prints `transport error detail withheld (<Go types>)`, naming the types of the errors
   that wrote the text, outermost first
   (`*tls.CertificateVerificationError: x509.HostnameError`), or the code of a `*jose.Error`.
   The type is read from the error that wrote the text, so a wrapper that adds text is withheld
   whatever it wraps. The same rule covers an error reading the response body.
4. **Keep matching.** A withheld reason has no `Unwrap`, so a reporter that prints each level of
   the chain never reaches the original text, while `errors.Is`, `errors.As`, `Timeout()`, retry
   classification and `error.type` answer as before. One exception: `errors.As` to `*url.Error`
   finds the rendered error, or nothing, never net/http's.
5. **Drop the derived `Referer`.** The framework's redirect policy removes a `Referer` that
   differs from the one the caller set on the request, so the caller's own header is kept. A
   caller's `CheckRedirect` still governs entirely (ADR-129) and is not touched.

Dropping `url.path` also matches the OpenTelemetry HTTP client span conventions, which do not
list it.

## Alternatives considered

- **Let the caller name the endpoint (`URLTemplate`) in the same change.** Deferred. An outbound
  template is written by the caller, so the framework cannot promise it holds no values, and it
  raises API and metric-cardinality questions that do not belong in a fix.
- **An opt-in flag that prints the real path.** Rejected for the reason ADR-167 gives: a flag that
  prints card data is a flag that gets left on.
- **Mask values by pattern.** Rejected. It leaks whatever it does not recognize.
- **Render the bare host.** Rejected. `/REDACTED` tells a reader that something was withheld, as
  the inbound rendering does.
- **Reject a URL with an unencoded `@` after the authority.** Rejected. `url.PathEscape` leaves
  `@` as it is, so calls with an email address in the path would start failing at run time.
- **Reuse `internal/credurl`'s redactors.** Rejected. They keep the path by design for their
  other callers, and cut the userinfo at the last `@`, which is the misparse rule 2 refuses. The
  `@` rule itself is shared: rule 2 calls `credurl.HasAtAfterAuthority`, the check the broker
  URLs use ([ADR-176](adr_176_broker_url_with_at_after_authority_refused.md)).

## Consequences

- **Breaking**, silently: a log query, alert, dashboard or test that reads a concrete path from
  the `url` field or the span's `url.path`, or matches the text of a returned transport error,
  stops matching. See [migrations.md](migrations.md) `[C75.25]`, `[C75.26]` and `[C75.27]`.
- Until an endpoint-name feature exists, every call to one host looks the same in logs and
  traces, static paths included. `peer.service`, the method and the status code still separate
  peers and outcomes.
- A peer that reads the derived `Referer` after a redirect no longer receives it.
- Diagnostics lose detail for reasons outside the kept set: the Go types are printed, and the
  original error still answers `errors.Is` and, when its type is exported, `errors.As`. The text
  of an error with no exported type and no sentinel is not recoverable. That includes the error
  a caller's own `CheckRedirect` returns: give it a sentinel and match it with `errors.Is`, as
  `auth` does for its key-set fetch. A certificate failure no longer says which
  names the certificate is valid for; the type (`x509.HostnameError`,
  `x509.UnknownAuthorityError`, `x509.CertificateInvalidError`) says which check failed.
- Residuals, unchanged and by design:
  - error text a consumer writes in an interceptor or a `RoundTripper` is printed as written;
  - payload logging at DEBUG prints peer headers and bodies, a redirect's `Location` included
    (adding `location` to `log.sensitivefields` masks that header);
  - an inner error a caller extracts with `errors.As`, such as a `*net.OpError` or an x509
    error, still carries its own text, certificate names included;
  - data a caller places in a host name;
  - a `Referer` under a caller's own `CheckRedirect`;
  - telemetry already exported.

## References

- `httpclient/target.go`: `renderTarget`, `trustedAuthority`, `redactTransportError`,
  `redactInvalidURL`, `reasonIsSafe`, `networkTextIsFixed`, `reasonKind`, `withheldError`
- `httpclient/client.go`: `logRequest`, `executionError`, `buildRequest`, `buildResponse`
- `httpclient/redirect.go`: `checkRedirect`
- `httpclient/jose_transport.go`: `plaintextRefusalError`
- `httpclient/internal/tracking/tracing.go`: `spanStartAttributes`
- `httpclient/outbound_redaction_test.go`: the end-to-end sweep of every sink
- See [migrations.md](migrations.md) `[C75.25]`, `[C75.26]`, `[C75.27]`.
