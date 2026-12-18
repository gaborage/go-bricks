# httpclient/ — GoBricks package rules

Repo-wide rules stay in the root [CLAUDE.md](../CLAUDE.md).

## HTTP Client

Production-ready HTTP client: `httpclient.NewBuilder(logger)` fluent chain (`WithTimeout`, `WithRetries`, `WithW3CTrace`, `WithPeerName`) then `Build()`, which returns `(Client, error)` and fails construction when a `WithTransport`/`WithTLSConfig`/`WithHTTPClient` composition would silently discard TLS material or a caller-supplied `RoundTripper` (ADR-044; full example in [llms.txt](../llms.txt)). For full options and interceptor patterns, see [wiki/httpclient.md](../wiki/httpclient.md).

## Outbound URLs are never printed whole (ADR-191)

A log field, span attribute or error this package emits renders an outbound URL with `renderTarget` (scheme and authority, then `/REDACTED`; the bare `REDACTED` unless the scheme is `http` or `https`; an IPv6 zone is never rendered), from the request the client sent. A span or metric reads the URL `trustedAuthority` returns, never `Hostname()` of the request's own. A sink that runs after the send (a span or metric attribute, a returned error) reads the attempt's `sentURL` copy, never `httpReq.URL`: a response interceptor or a `RoundTripper` can rewrite it. Never print `req.URL`, a `*url.Error` from net/http, or a transport or body-read reason directly: wrap with `redactTransportError`/`safeReason`, and add a reason to `reasonIsSafe` or `networkTextIsFixed` only when every level of its text is fixed or names the request's own host; a type that prints peer bytes (certificate names, record lengths) is never kept. New sinks go into the sweep in `outbound_redaction_test.go`. See [wiki/httpclient.md](../wiki/httpclient.md#outbound-url-rendering).
