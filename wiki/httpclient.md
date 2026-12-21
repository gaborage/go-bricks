# HTTP Client (Deep Dive)

The `httpclient` package provides a production-ready outbound HTTP client built around a fluent builder, with W3C trace propagation, retries with full-jitter exponential backoff, and an interceptor chain for cross-cutting concerns. It is the recommended client for any module making outbound HTTP calls within a GoBricks service.

## HTTP Client

The `httpclient` package provides a production-ready HTTP client with built-in observability and resilience.

**Key Features:**

- **Builder pattern**: Fluent configuration via `NewBuilder(logger).WithTimeout(...).Build()`, which returns `(Client, error)` — `Build` fails construction rather than silently building a client with a discarded transport (see [Transport composition](#transport-composition))
- **W3C trace propagation**: Automatic `traceparent`/`tracestate` header injection
- **Retry with backoff**: Exponential backoff with full jitter, configurable max retries
- **Interceptors**: Request/response interceptor chains for cross-cutting concerns
- **Structured logging**: Info-level metadata (no PII), optional debug payload logging

The logger is required: `NewBuilder`/`NewClient` panic on a nil logger at construction time rather than on the first request, since the built client's logging path dereferences it unguarded. The check covers both a nil interface and a non-nil interface holding a nil pointer (e.g. an unassigned `*logger.ZeroLogger` field); a non-nil logger that panics internally remains the caller's contract to keep.

```go
// Builder pattern with trace propagation
client, err := httpclient.NewBuilder(logger).
    WithTimeout(10 * time.Second).
    WithRetries(3, 500 * time.Millisecond).
    WithDefaultHeader("Accept", "application/json").
    WithW3CTrace(true).
    Build()
if err != nil {
    return err
}

resp, err := client.Get(ctx, &httpclient.Request{
    URL: "https://api.example.com/users",
})
```

**Interface:** `Get`, `Post`, `Put`, `Patch`, `Delete` accept `context.Context` and `*Request`; `Do` additionally takes a `method string` (`Do(ctx, method, req)`). All return `*Response` and `error`.

### Transport composition

`RoundTripper` wrappers (e.g. `WithJOSE`) are applied at `Build()` time in a fixed
layer order, not in the order the `With*` options were called: the base transport
from `WithTransport` sits innermost, request signers sit next, and body transforms
such as JOSE sit outermost. This means calling `WithTransport` before or after
`WithJOSE` produces the same client — the JOSE layer can no longer be silently
discarded by a later `WithTransport` call:

```go
// JOSE registered before the transport...
client, err := httpclient.NewBuilder(logger).WithJOSE(cfg).WithTransport(mTLSTransport).Build()
if err != nil {
    return err
}
```

```go
// ...or after — equivalent either way, because layer order beats call order.
client, err := httpclient.NewBuilder(logger).WithTransport(mTLSTransport).WithJOSE(cfg).Build()
if err != nil {
    return err
}
```

A `Transport` set directly on the `*http.Client` passed to `WithHTTPClient` is
**replaced, not wrapped**, as soon as any wrapper option is used: the chain then has
no base transport and dials via `net/http.DefaultTransport` — silently losing your
client certificate, pinned `RootCAs`, `MinVersion` and proxy settings. `Build()`
returns `(nil, error)` when it detects this instead of building a client whose TLS
posture silently doesn't match its configuration. Always supply the base
RoundTripper through `WithTransport`:

```go
// WRONG — mTLS transport would be replaced; Build fails construction instead of
// building a client that dials via net/http.DefaultTransport.
_, err := httpclient.NewBuilder(logger).
    WithHTTPClient(&http.Client{Transport: mTLSTransport}).
    WithJOSE(cfg).Build()
if err != nil {
    // err: "httpclient: unsafe transport composition: transport wrapper registered
    // without WithTransport — ..."
    return err
}
```

```go
// RIGHT — mTLS sits innermost, beneath the JOSE layer.
client, err := httpclient.NewBuilder(logger).WithTransport(mTLSTransport).WithJOSE(cfg).Build()
if err != nil {
    return err
}
```

#### JOSE policy validation at `Build()`

`Build()` also validates the `WithJOSE` policies, which the server's tag scanner has
always done at route registration. Each non-nil policy gets its unset algorithms
filled from the `jose` package defaults (`RS256`, `RSA-OAEP-256`, `A256GCM`,
`application/json`) — except that a `Mode: jose.SealModeBareJWE` policy is never
given a `SigAlg`, because bare mode signs nothing and `Validate` rejects a bare
policy that names one; that omission is what lets `WithJOSE` carry a bare policy
pair. The filled copy is then run through `jose.Policy.Validate`, so a disallowed
algorithm, a kid missing for the policy's direction, or a `Resolver` left nil while
a policy is set now fails construction instead of failing every request. Validation
runs on **copies** — a `jose.Policy` you reuse across builders is never mutated. The
error is its own path, not `ErrUnsafeTransportComposition` (whose meaning stays
transport-slot composition): every one of these policy failures — the nil `Resolver`
included, which reports `JOSE_KEYSTORE_UNAVAILABLE` — wraps a `*jose.Error`, so match
it with `errors.As`, or its sentinel with `errors.Is`. The two body-envelope wiring
failures below are no exception: they report `JOSE_POLICY_ENVELOPE_UNPAIRED` and
`JOSE_POLICY_ENVELOPE_UNBOUNDED` with the `jose.ErrPolicyMismatch` sentinel, under the
same `httpclient: invalid JOSE policy:` prefix.

Kids are **not** resolved at `Build()`. A `KeyResolver` may be backed by key material
loaded lazily, and resolving eagerly would force that load at construction — so an
unknown kid still surfaces per request as `JOSE_KID_UNKNOWN`.

#### JOSE body envelopes (Visa Message Level Encryption)

Some counterparties do not put the compact JOSE serialization on the wire on its own.
Visa **Message Level Encryption** carries it inside a JSON object — `{"encData": "<compact>"}` sent as `application/json` — and answers in the same shape. One optional
interface moves the compact into and out of such a format. It is a single field,
`Envelope`, on both `JOSEConfig` (for `WithJOSE`) and a hand-built `JOSETransport`:

```go
type BodyEnvelope interface {
    Wrap(compact string) (body []byte, contentType string, err error)
    Unwrap(contentType string, body []byte) (compact string, ok bool)
}
```

`Wrap` builds the outbound request body from the compact `jose.Seal` produced and names
the Content-Type to advertise; an **empty** content type sends no `Content-Type` header at
all, rather than a bare one no peer would accept. An error aborts the round trip: no
request is sent. `Unwrap` recognizes and extracts a compact from a buffered response body,
and returning `ok=false` passes that body through untouched. `Wrap` is consulted only when
`Outbound` is set and `Unwrap` only when `Inbound` is set.

One interface rather than two function fields, so `JOSETransport` and `JOSEConfig` stay
**comparable types** — a func-typed field is not comparable at all, and both structs are
exported surface. The type-level guarantee is not a value-level one: `==` on two of these
structs still panics at run time if the `Envelope` interface holds a non-comparable dynamic
value, such as a map-backed envelope implementation.

**A nil `Envelope` is the default shape**: the compact itself is the request body,
advertised as `application/jose`, and a response is unwrapped only when its Content-Type
says `application/jose`. On a **failure** status a body that is not so labelled passes
through untouched; on a success it is refused — see *Successful responses must have been
unwrapped* below.

**An `Envelope` changes the inbound read discipline.** `Unwrap` replaces the Content-Type
gate, and it needs the bytes — so *every* eligible response body is read into memory before
it runs, bounded by `MaxResponseBytes` (`DefaultMaxJOSEBodyBytes`, 10 MiB, when zero) with
the same over-cap `ValidationError`.
Without an `Envelope`, a non-JOSE body on a failure status is never read at all. When
`Unwrap` returns `ok=false` on a failure status the buffered bytes are handed back as the
response body with headers untouched; on a **successful** status, an `Unwrap` that declines
the body is the same violation the Content-Type gate raises in nested mode. The responses
that skip unwrapping entirely are unchanged: no `Inbound` policy, or a shape net/http
guarantees is empty (`204`, `304`, any reply to `HEAD`, and any status below `200`).
On those guaranteed-empty arms the body is closed and replaced with `http.NoBody`, so an
`Inner` that supplied bytes there cannot slip them past the rule. `101 Switching Protocols`
is the exception inside that last group, and not a bodyless reply at all: net/http consumes
the other `1xx` before the final response, but a `101` comes back as a terminal response whose
`Body` is the live upgraded connection, so it is skipped on the status alone and passed
through with that stream intact. A `nil` `Body` is not a skip arm either: it is replaced with
`http.NoBody` and then classified by status, so a 2xx an `Inner` returns without a body is
refused like any other unopened success. With no `Inbound` policy the
transport processes no response at all, and that pass-through is untouched too.

**`Build()` fails closed on an `Envelope` that cannot run.** An `Envelope` with neither an
`Outbound` nor an `Inbound` policy is a construction error
(`JOSE_POLICY_ENVELOPE_UNPAIRED`), because neither half would ever be consulted — the body
would go out unsealed, or a wrapped response would reach the caller as ciphertext. Either
policy alone is fine: one-directional protection is a supported shape.

**A negative `MaxResponseBytes` is refused beside an `Envelope` and an `Inbound` policy**,
not quietly defaulted. Negative means unbounded, and with `Unwrap` deciding, every response
body would be buffered without limit — so `Build()` rejects the trio and `RoundTrip`
rejects it before the request is sent, both as `JOSE_POLICY_ENVELOPE_UNBOUNDED`. A silent
fallback to the default would honour neither value the caller wrote down. Without an
`Envelope` a negative cap still means unbounded: there the Content-Type gate has already
vouched for the body.

`httpclient.VisaMLEEnvelope()` returns the ready-made `BodyEnvelope`. Outbound, it produces
`{"encData":"<compact>"}` as `application/json`. Inbound, it recognizes the reply **by
shape rather than Content-Type**: any JSON object carrying a non-empty string `encData`
member is unwrapped (unknown sibling members are ignored) and everything else — a
plaintext error envelope, say — passes through on a failure status. After a successful
unwrap the caller reads the plaintext with `Content-Type: application/json`.

#### Successful responses must have been unwrapped

Under an `Inbound` policy a **2xx response must have been decrypted** — `application/jose`
plus a successful `jose.Open` in nested mode, an `Unwrap` that returned `ok=true` plus the
same in envelope mode. A 2xx that was not unwrapped is a transport error: `RoundTrip`
returns `nil` and an error matching `errors.Is(err, httpclient.ErrJOSEPlaintextResponse)`,
wrapped with the status and the peer name from `WithPeerName`. The response body is closed
and discarded — it reaches neither the caller nor a response interceptor — and, when the
transport has a usable `Logger`, one WARN records the direction and that same status and
peer plus the `request_id`, read from the trace header on the
outbound request and falling back to the context value — each validated by
`trace.ValidateRequestID`, and the field omitted when neither passes — a custom
`TraceIDHeader` hides the header from the transport, but the context still carries the id
unless the caller set neither. Never the body bytes, those being
exactly what must not be trusted. The refusal is **terminal**: it is exempt from the retry
loop, because the peer answered 2xx and has already honored the request, so retrying would
only duplicate a non-idempotent side effect.

Every other 2xx the transport rejects is terminal on the same ground, whatever `WithRetries`
says: a body over `MaxResponseBytes`, and an `application/jose` body `jose.Open` refuses as
malformed or tampered. The client returns the transport's over-cap error itself — a
`ValidationError` at top level, so `IsErrorType(err, httpclient.ValidationError)` is true and
`NetworkError` false — while a JOSE
failure (`jose.IsError`) and the plaintext refusal keep their `NetworkError` wrap.
The same rejection on a 4xx or 5xx is not terminal: that peer honored nothing, so it retries
like any other transport error.

The reason is what a 2xx asserts. The peer is saying the request was honored; if the reply
carrying that verdict was not decrypted, nothing authenticated it, and a ciphertext stripped
in transit looks exactly like a legitimate plaintext reply. A tampered ciphertext already
failed closed; an **absent** one used to read as a clean success. Under a `SealModeBareJWE`
policy the rule proves only that the body was encrypted to us, not who sent it — there is no
signature, so authenticating the sender remains an out-of-band job (mTLS, a signed header).

Two boundaries. **Failure statuses are unchanged** — a pre-trust error envelope is
plaintext by design, because the peer was never authenticated, so 4xx and 5xx bodies still
reach the caller with their headers untouched. **Empty successes are not violations**: 204,
304 and every reply to `HEAD` are shapes net/http guarantees carry no body, so they are
skipped before the rule applies. A 205 and a 2xx answer to CONNECT are not such shapes: a
JOSE-typed one still reaches `jose.Open` and fails closed there, while a plaintext one is
refused like every other unopened 2xx.

```go
resp, err := client.Post(ctx, &httpclient.Request{URL: peerURL, Body: payload})
if errors.Is(err, httpclient.ErrJOSEPlaintextResponse) {
    // 2xx without protection: there is no authenticated payload to act on.
}
```

`AllowPlaintextSuccess`, a bool on both `JOSEConfig` and `JOSETransport`, restores the old
pass-through for the whole transport. It is the **Strangler-migration knob**: set it while a
peer legitimately answers some 2xx routes in plaintext — a half-migrated API, a health
check, a 202 acknowledgement — and clear it once every route is protected. It is per
transport, not per route, so when only some routes are unprotected prefer two clients, one
strict and one opted out, over leaving the whole integration unguarded.

Wire it with the bare-JWE policy pair from
[jose.md](jose.md#bare-jwe-mode-visa-message-level-encryption) — `A128GCM` has no
go-bricks alias, so the go-jose constant is imported under its own name:

```go
import (
    "github.com/gaborage/go-bricks/httpclient"
    "github.com/gaborage/go-bricks/jose"
    josev4 "github.com/go-jose/go-jose/v4"
)

outbound := &jose.Policy{
    Direction:  jose.DirectionOutbound,
    Mode:       jose.SealModeBareJWE,
    EncryptKid: "visa-mle-encrypt",       // peer public key; the ONLY kid a bare outbound policy may set
    KeyAlg:     jose.DefaultKeyAlg,       // RSA-OAEP-256
    Enc:        josev4.A128GCM,
    Cty:        jose.DefaultCty,          // application/json
    Typ:        "JOSE",                   // JWE protected `typ`
    IATMillis:  true,                     // stamp `iat` in epoch MILLISECONDS at seal time
    ProtectedHeaders: map[string]any{     // copied verbatim into the protected header
        "iss": "acme-payments",
    },
}

inbound := &jose.Policy{
    Direction:  jose.DirectionInbound,
    Mode:       jose.SealModeBareJWE,
    DecryptKid: "our-mle-decrypt",        // our private key; the ONLY kid a bare inbound policy may set
    KeyAlg:     jose.DefaultKeyAlg,
    Enc:        josev4.A128GCM,
    Cty:        jose.DefaultCty,
}

client, err := httpclient.NewBuilder(logger).
    WithTransport(mTLSTransport).                 // MLE is unsigned: the peer is authenticated here
    WithJOSE(httpclient.JOSEConfig{
        Outbound: outbound,
        Inbound:  inbound,
        Resolver: resolver,
        Envelope: httpclient.VisaMLEEnvelope(),
    }).
    Build()
if err != nil {
    return err
}
```

**Per-attempt freshness.** `JOSETransport` sits below the retry loop, so for a request that
carries a body and has an `Outbound` policy set, every retry attempt re-runs `jose.Seal` and
produces a freshly-sealed body; in bare mode, a fresh `iat` is recomputed at seal time only
when `Policy.IATMillis` is `true` — which is what MLE's millisecond `iat` wants. It is a
re-seal, not a uniqueness guarantee: two attempts landing inside the same millisecond share
an `iat`, and `jose.Seal` mints no `jti` at all — a nested policy's `jti` comes from the
signed payload the caller hands it.

### Redirects

net/http strips six headers on a redirect — `Authorization`, `Www-Authenticate`, `Cookie`,
`Cookie2`, `Proxy-Authorization` and `Proxy-Authenticate` — but judges only the hostname, never
the scheme or port: a hop to `http://` on the same hostname or a subdomain of it keeps them. Of
those six, `Authorization`, `Cookie` and `Proxy-Authorization` are the request's credentials.
Unless the `*http.Client` passed to `WithHTTPClient` has a `CheckRedirect` of its own, `Build()`
installs one that refuses a hop from `https` to `http` whose request still carries any of those
three, whatever set it (`WithDefaultHeader`, `WithBasicAuth`, `Request.Headers`, `Request.Auth`,
a request interceptor, `WithBearerTokenFile`). The refusal wraps `httpclient.ErrRedirectDowngrade`,
never carries the header's value, and is never retried. A downgrade hop without them, and every
`https`→`https` or `http`→`http` hop, is followed; the policy keeps net/http's cap of 10
redirects (`httpclient: stopped after 10 redirects`). A caller's `CheckRedirect` governs
entirely and is not chained with this one; the caller's client is never mutated (ADR-129).

The same policy drops the `Referer` header net/http derives on a followed redirect. net/http
sets it to the previous URL, path and query included, so the next host would receive whatever
the request's path carried. A `Referer` the caller set on the request is kept on every hop.
Under a caller's own `CheckRedirect` net/http's behavior is unchanged (ADR-191).

### Outbound URL rendering

A request path is caller data: an account number or a token in `GET /accounts/<number>` must not
reach a log store, a trace backend or an error reporter through the client. Every sink the
client owns renders an outbound URL as its scheme and authority followed by `/REDACTED`, from
the request the client sent (ADR-191). No option turns this off.

| Sink | Rendering |
| --- | --- |
| `url` field of the `REST client request` line (INFO and DEBUG) | `https://api.example.com/REDACTED` |
| Spans | no `url.path`; `server.address`, `server.port`, `url.scheme` |
| Transport error | `network error: request execution failed: Get "https://api.example.com/REDACTED": <reason>` |
| Request-build error | `network error: failed to create HTTP request: parse "REDACTED": invalid URL`, or one of net/url's fixed reasons, such as `net/url: invalid control character in URL` for a stray newline |
| Body-read error | `network error: failed to read response body: <reason>` |

**Untrusted authority.** A URL with no host, a scheme other than `http` or `https` (none
included), an opaque URL, a port outside 1-65535, an unencoded `@` in its path, query or
fragment, or a host a request interceptor set by hand that `url.Parse` would not yield (one
that does not read back as itself, such as one holding userinfo, a path, a space or a port that
is not digits) renders as the bare `REDACTED`, and its
spans carry no `server.address`, `server.port` or `url.scheme`. The scheme must be exactly
`http` or `https`, as `url.Parse` yields it and as net/http's transport compares it: any other,
however well formed, is text the caller or an interceptor chose, so a client whose own
`RoundTripper` serves `ws` or `unix` renders `REDACTED` and is told apart by `peer.service`. A
host `url.Parse` yields is the caller's and renders as written, without the zone of an IPv6
address, which is free text: `[fe80::1%25eth0]:8443` renders as `[fe80::1]:8443` and
`server.address` reads `fe80::1`, whoever wrote the zone. Spans, metrics and the returned
error read the URL as it stood when the attempt was sent, so a response interceptor or a
`RoundTripper` that rewrites the request's URL afterwards changes none of them. `url.Parse` ends the
authority at the first `/`, `?` or `#`, so a password holding one of those unencoded leaves password text where
the host is read, and the `@` left behind is the only mark. A path such as `/users/a@b` has the
same shape: write the `@` as `%40` to keep the host in the client's telemetry. A withheld
error reason on such a request ends with the fault, for example `: the request URL has no
scheme` when the scheme was forgotten.

**Error reasons.** After a redirect, the URL and the reason inside net/http's error belong to
the peer, so the client never prints that URL and prints a reason only when its text is fixed or
names an address the caller wrote:

- always: `context.Canceled`, `context.DeadlineExceeded`, `io.EOF`, `io.ErrUnexpectedEOF`,
  `ErrRedirectDowngrade`, the ten-redirect refusal, `http.ErrSchemeMismatch` and the JOSE
  plaintext refusal;
- only when the failing hop is the request's own host: a `*net.OpError` every level of which
  the network stack wrote (dial and read errnos, DNS verdicts, the I/O deadline, TLS alert
  names such as `remote error: tls: unknown certificate authority`), unless its text holds a `%`.
  Network-stack text has one only where it prints an IPv6 zone (the request's own, a
  proxy's, a local address's or the resolver's own server's) or a host name written with
  one, so such a reason is withheld.

The address inside a kept dial error is the one the transport dialed: the request's own host,
or the proxy the transport is configured with. The client compares the
failing hop's URL with the request's, not the address behind it, so a consumer `RoundTripper`
that clones the request and dials another address (a sidecar, a pinned IP, a unix socket) owns
what its dial errors carry: return an error of your own type from such a transport when the
dialed address must not be printed.

Any other reason reads `transport error detail withheld (<Go types>)`, naming the types of the
errors that wrote the text, outermost first, or the code of a `*jose.Error`. A TLS record
error is never printed, because it can hold a number the peer sent. A certificate
failure is never printed, because its text holds names from the peer's certificate: it reads
`(*tls.CertificateVerificationError: x509.UnknownAuthorityError)` or `(… x509.HostnameError)`.
To log the certificate detail, extract it yourself:

```go
var hostErr x509.HostnameError
if errors.As(err, &hostErr) {
    log.Warn().Str("peer", "partner").Msg("certificate does not cover the host")
}
```

Match errors with `errors.Is`, `errors.As`, `httpclient.IsErrorType` or
`Timeout()`, never by text: all four answer from the original error. `errors.As` to `*url.Error`
is the one exception and yields the rendered error.

**What the client does not cover:**

- error text your own interceptor or `RoundTripper` writes is printed as written, so it must not
  quote the URL (the error your own `CheckRedirect` returns is the opposite case: it is withheld
  by type, so give it a sentinel and match it with `errors.Is`);
- [payload logging](#payload-logging) at DEBUG prints peer headers, a redirect's `Location`
  included;
- an inner error you extract with `errors.As`, such as a `*net.OpError` or an x509 error,
  carries its own text, certificate names included;
- a value placed in a host name is printed with the host;
- telemetry exported before the upgrade is not changed.

To tell endpoints of one peer apart, give each group its own client with its own `WithPeerName`.

### Mutual TLS (client certificates)

`NewClientTLSConfig` turns declarative certificate material into a hardened
`*tls.Config` (TLS 1.2 floor, `InsecureSkipVerify` never set), and `WithTLSConfig`
installs it on the client:

```go
tlsCfg, err := httpclient.NewClientTLSConfig(&httpclient.ClientTLSConfig{
    CertFile:          os.Getenv("PARTNER_CLIENT_CERT"), // PEM path
    KeyFile:           os.Getenv("PARTNER_CLIENT_KEY"),
    CAFile:            os.Getenv("PARTNER_CA"),
    RequireClientCert: true,
})
if err != nil {
    return err
}
client, err := httpclient.NewBuilder(logger).WithTLSConfig(tlsCfg).Build()
if err != nil {
    return err
}
```

**Sourcing.** Each piece — cert, key, CA — comes from either a PEM file path
(`CertFile`/`KeyFile`/`CAFile`) or a **base64-encoded PEM** string
(`CertValue`/`KeyValue`/`CAValue`, for env vars and secret managers). Setting both
sources for the same piece is an error. `Cert*` and `Key*` must be provided
together. `MinVersion` accepts `""`/`"1.2"` (default) or `"1.3"`; `ServerName`
overrides SNI/hostname verification.

**A `CA*` value REPLACES the system roots.** Setting it pins server verification to
that CA alone, so a client configured for a private partner CA can no longer verify
any public-CA endpoint. If you need both, build the pool yourself and hand the
resulting `*tls.Config` to `WithTLSConfig` — and set `MinVersion` explicitly, since
a hand-built config does not get the loader's TLS 1.2 floor:

```go
pool, err := x509.SystemCertPool()
if err != nil {
    return err
}
if !pool.AppendCertsFromPEM(partnerCAPEM) {
    return errors.New("partner CA: no certificate appended")
}
cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
```

Note `AppendCertsFromPEM` returns `true` when *any* block parsed, so it accepts a
partially-corrupt bundle and pins fewer roots than you intended — the failure
`NewClientTLSConfig` rejects outright. Check the count yourself if the bundle
carries more than one root.

**A CA-only config authenticates the SERVER, not the client.** It is valid (root
pinning) and `NewClientTLSConfig` accepts it, but no client certificate is
presented — so a deployment that omitted `Cert*`/`Key*` gets one-way TLS while
believing it configured mTLS. Set `RequireClientCert: true` whenever mutual TLS is
intended: the loader then fails loudly instead of silently degrading.

**No `InsecureSkipVerify`.** The loader never produces a config that skips
verification. The escape hatch is explicit and greppable: build a `*tls.Config` by
hand and pass it to `WithTLSConfig`.

**Base-transport slot.** `WithTLSConfig` fills the same base-transport slot as
`WithTransport`. When the slot already holds a `*http.Transport` — i.e.
`WithTransport` was called with one first — `WithTLSConfig` **clones and reuses
it** as the new base: your proxy, dialer and connection-pool settings survive.
The TLS material is always **overwritten, not merged**: `TLSClientConfig` on
the clone becomes exactly the config you pass to `WithTLSConfig`, and the
incumbent's `TLSClientConfig` — including any non-security fields on it such
as `NextProtos` — is discarded wholesale; copy anything you need from it into
`tlsCfg` yourself before calling `WithTLSConfig`. The clone also clears
`DialTLS`/`DialTLSContext` unconditionally (net/http skips its own TLS
handshake — and so ignores `tlsCfg` entirely — whenever a TLS dialer is set).
The rule for whether any of this is reported as a loss keys on whether the
incumbent carried **meaningful security material** of its own — in
`TLSClientConfig`: certificates, `RootCAs`, `InsecureSkipVerify`, a version
floor/ceiling, cipher suites, curve preferences, a non-default renegotiation
policy, `ServerName`, or a verification hook; or a non-nil `DialTLS`/
`DialTLSContext` (a custom TLS dialer is material of the same class — it can
implement certificate pinning or a TLS tunnel) — not on whether
`TLSClientConfig` is merely non-nil. (`*http.Transport.Clone()` itself can
leave a transport with a non-nil but ALPN-only `TLSClientConfig`, so a plain
nil check would produce false positives.) If the incumbent carries none of
that material, the composition is silent — but silent means *unreported*, not
lossless: the incumbent's `TLSClientConfig` is replaced whatever it held,
`NextProtos` and any other non-security fields on it included. Only meaningful
security material is what the report keys on. If it DOES carry its own client
certificate, pinned roots, or TLS dialer, that material is still discarded by
this replacement, exactly as before this composition existed; only the tuning
fields (proxy, dialer, pool limits) are new — and `Build()` reports this case as
an error (see below) rather than silently discarding it.
"Reuses" also never means warm connections: `Transport.Clone()` copies
exported fields only, never the idle-connection map, so a client built this
way still starts with a cold connection pool. When the slot is empty, the
base is a clone of `http.DefaultTransport`, or an equivalently-configured
transport (same proxy, HTTP/2 and pool settings) when that global has been
replaced. When the slot holds an opaque (non-`*http.Transport`) `RoundTripper`
instead, composition is not possible at all — see the opaque-incumbent case
below. **None of this applies to `WithTLSConfig(nil)`**, which returns
immediately: the slot keeps whatever it held, nothing is cloned, replaced or
cleared, and no displacement is recorded. Wrapper layers always stack on top of
whichever base results:

```go
// mTLS base, JOSE on top — call order is irrelevant.
client, err := httpclient.NewBuilder(logger).WithTLSConfig(tlsCfg).WithJOSE(joseCfg).Build()
if err != nil {
    return err
}
```

```go
// WithTransport supplies a *http.Transport; WithTLSConfig clones it and installs
// tlsCfg — proxy/dialer/pool settings from customTransport survive.
client, err := httpclient.NewBuilder(logger).WithTransport(customTransport).WithTLSConfig(tlsCfg).Build()
if err != nil {
    return err
}
```

**When composition would lose material, `Build()` returns `(nil, error)`**
instead of silently building a client whose TLS posture doesn't match its
configuration. Within `WithTransport`/`WithTLSConfig` base-transport-slot
composition specifically, this fires in three cases: calling `WithTransport`
after `WithTLSConfig` with a replacement that does **not** decide its own TLS —
either an opaque (non-`*http.Transport`) `RoundTripper`, or a `*http.Transport`
carrying neither meaningful `TLSClientConfig` material nor a TLS dialer —
discards the loaded client certificate and pinned roots wholesale; calling
`WithTLSConfig` after `WithTransport` with an **opaque** incumbent discards the
supplied `RoundTripper` along with any proxy, dialer or TLS settings it carried;
and calling `WithTLSConfig` after `WithTransport` with a `*http.Transport`
incumbent whose own `TLSClientConfig` carries **meaningful security material**,
or whose `DialTLS`/`DialTLSContext` is set — its tuning fields do compose into
the new base, but that `TLSClientConfig` (client certificate, pinned roots,
version floor) or TLS dialer is still replaced/cleared, so the discard is real
even though the clone itself succeeds. A fourth, separate case — a wrapper
option registered with no `WithTransport` base, replacing a `WithHTTPClient`
client's own `Transport` — is covered above under
[Transport composition](#transport-composition). The returned error wraps
`httpclient.ErrUnsafeTransportComposition`; classify it with `errors.Is` in your
own `Init()` error handling rather than matching on message text.

**One deliberate carve-out:** if the `RoundTripper` passed to `WithTransport`
*after* `WithTLSConfig` is itself a `*http.Transport` that decides its own TLS —
a `TLSClientConfig` carrying meaningful material, or a `DialTLS`/`DialTLSContext`
— `Build()` does not report a discard. This is the same "does it carry TLS
material" question the compose direction asks, so both call orders answer it
identically. Be clear about what the carve-out means for precedence, though: it
is **not** that both configs survive. The replacement is what takes effect on the
built client; the earlier `tlsCfg` passed to `WithTLSConfig` is entirely ignored
— last-call-wins still governs which TLS material actually reaches the wire, the
carve-out just means that outcome isn't a *surprise* to the caller, since they
configured the replacement themselves:

```go
// myTLSConfig must itself carry meaningful security material — a certificate,
// pinned roots, a version floor. An empty or ALPN-only *tls.Config does NOT
// suppress the discard, and this chain would fail Build().
replacement := &http.Transport{TLSClientConfig: myTLSConfig}

// Succeeds: replacement decides its own TLS, so Build reports no discard — but
// myTLSConfig is what the client actually uses; tlsCfg (passed to WithTLSConfig
// above) is discarded, not merged with it.
client, err := httpclient.NewBuilder(logger).WithTLSConfig(tlsCfg).WithTransport(replacement).Build()
if err != nil {
    return err
}
```

A replacement setting `DialTLSContext` (or the deprecated `DialTLS`) is silent
for the same reason, and there the precedence is net/http's rather than this
builder's: for a non-proxied HTTPS request the custom TLS dialer performs the
handshake, so `TLSClientConfig` is ignored whether it came from `WithTLSConfig`
or from the replacement itself.

The passed `*tls.Config` is cloned, so one loaded config can be shared across
clients safely. The copy is **shallow**, so treat the config and everything it
references as immutable once `WithTLSConfig` has seen it: every reference-typed
field — the `Certificates` slice, the `RootCAs`/`ClientCAs` pools, `NextProtos`,
`CipherSuites`, `CurvePreferences`, `NameToCertificate` — still points at the
caller's storage, and writing through one is a data race against every in-flight
handshake (`tlsCfg.Certificates[0] = newPair` is the tempting one). Reassigning a
whole field on the original config is inert rather than racy, but only for clients
already built. Rotate certificates through `GetClientCertificate`, which the clone
preserves; for anything else, build a fresh config.

### OAuth 1.0a request signing (partner APIs)

Some partner gateways (e.g. Mastercard APIs) authenticate outbound requests with
OAuth 1.0a request signing — RSA-SHA256 over a signature base string plus an
`oauth_body_hash` parameter — rather than OAuth2/JWT.

go-bricks does not ship an OAuth 1.0a signer. The framework provides the
composition seam (`WithRequestInterceptor`); the partner's own published signing
library provides the protocol. This mirrors how `jose/` delegates JWE/JWS to
`github.com/go-jose/go-jose/v4` rather than implementing the spec itself.

```go
import "github.com/mastercard/oauth1-signer-go" // package name is oauth, not oauth1

func oauth1Signer(consumerKey, keyName string, keys app.KeyStore) httpclient.RequestInterceptor {
    return func(_ context.Context, req *http.Request) error {
        key, err := keys.PrivateKey(keyName)
        if err != nil {
            return fmt.Errorf("oauth1: resolve signing key %q: %w", keyName, err)
        }
        signer := &oauth.Signer{ConsumerKey: consumerKey, SigningKey: key}
        if err := signer.Sign(req); err != nil {
            return err
        }
        // The signer swaps req.Body for a plain NopCloser and never updates
        // ContentLength, so an empty body stops being http.NoBody and net/http
        // sends it chunked. Restore the framing.
        if req.ContentLength == 0 {
            req.Body = http.NoBody
            req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
        }
        return nil
    }
}

client, err := httpclient.NewBuilder(deps.Logger).
    WithPeerName("partner-api").
    WithRetries(3, 500*time.Millisecond).
    WithTLSConfig(tlsCfg).
    WithRequestInterceptor(oauth1Signer(cfg.ConsumerKey, "partner-signing", deps.KeyStore)).
    Build()
if err != nil {
    return err
}
```

**Per-attempt re-signing is automatic.** Interceptors run inside `buildRequest`,
which the retry loop calls fresh per attempt, so every retry carries a new
nonce, timestamp and signature.

**The empty-body guard is required.** The signer replaces an `http.NoBody` body
with a plain `NopCloser` without touching `ContentLength`, which makes an empty
POST/PUT/PATCH go out chunked with no Content-Length — and partner edges and
WAFs answer that with 411, 400, or 501, which reads like an auth failure.

**Client TLS still composes.** A hand-rolled `WithTransport` signer builds fine
entirely on its own — the base-transport slot only becomes a problem once
`WithTLSConfig` also joins the chain. When it does, the two fill the same slot,
and what happens depends on what the signer supplied. A raw `*http.Transport`
always composes — its proxy, dialer and pool settings survive into the new base
— and *lossless* composition needs it to carry no meaningful TLS material of its
own; if it carries a client certificate, pinned roots or a TLS dialer, that
material would still be replaced, so `Build()` fails outright instead. A signer
that wraps another `RoundTripper` is opaque, cannot be cloned, and so would be
discarded wholesale — also a `Build()` failure. The interceptor path sidesteps
all of this — it leaves `WithTLSConfig` intact regardless, because interceptors
never touch the base-transport slot.

**Do not let a signed request follow redirects.** go-bricks' default
`CheckRedirect` refuses only a credential-carrying `https`→`http` hop ([Redirects](#redirects)),
so every other redirect is followed below `buildRequest` without re-running interceptors, which either forwards a signature computed
over the wrong URL (same-host redirect) or drops `Authorization` entirely
(cross-host redirect) — install a `CheckRedirect` returning
`http.ErrUseLastResponse` on your own client, or ensure the partner endpoint
does not redirect.

**Limitation: signing does not cover body transforms.** Interceptors run
*before* the transport chain, so the signature covers the body as
`buildRequest` produced it. If you also install a body-transforming layer such
as `WithJOSE`, the signature will NOT cover the transformed bytes. A framework
hook for that case is deferred until the field-level-encryption work
([#765](https://github.com/gaborage/go-bricks/issues/765), untriaged) creates a
consumer for it; today the workaround is a custom `RoundTripper` passed to
`WithTransport` (which does sit beneath body transforms), at the cost of
building the base transport yourself.

### Visa x-pay-token (API key + shared secret)

Some Visa Developer APIs authenticate outbound calls with a per-request HMAC token in an
`x-pay-token` header instead of, or alongside, mutual TLS. The token is a lowercase-hex
HMAC-SHA256 over a concatenation of the timestamp, the resource path, the query string and
the request body, with a short validity window.

go-bricks does not ship an x-pay-token helper. The concatenation is a handful of stdlib
calls; the part that is genuinely easy to get wrong is **which resource path Visa expects**,
and that is per-product data published by Visa — some products use the entire path, others
strip a context path such as `/vdp/`, `/cybersource/`, `/wallet-services-web/` or `/one/`.
**Take the byte order and the path rule from Visa's own current documentation for the
product you are calling**, not from this page; the framework provides the composition seam
(`WithRequestInterceptor`) and the secret storage (`app.KeyStore.Secret`).

```go
import (
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/hex"
    "fmt"
    "io"
    nethttp "net/http"
    "net/url"
    "strconv"
    "strings"
    "time"
)

// resourcePath maps the request URL to the path string the partner includes in the
// token. This is product-specific — consult the partner's documentation. Passing the
// wrong one produces a valid-looking token that the gateway rejects with a bare 401.
func xPayToken(keys app.KeyStore, secretName string, resourcePath func(*url.URL) string) httpclient.RequestInterceptor {
    return func(_ context.Context, req *nethttp.Request) error {
        body, err := bodyForSigning(req)
        if err != nil {
            return fmt.Errorf("x-pay-token: read body: %w", err)
        }

        secret, err := keys.Secret(secretName)
        if err != nil {
            return fmt.Errorf("x-pay-token: resolve secret %q: %w", secretName, err)
        }
        defer func() { clear(secret) }() // caller owns the copy — zeroize after use

        ts := strconv.FormatInt(time.Now().Unix(), 10)

        mac := hmac.New(sha256.New, secret)
        mac.Write([]byte(ts))
        mac.Write([]byte(resourcePath(req.URL)))
        mac.Write([]byte(req.URL.RawQuery))
        mac.Write(body)

        req.Header.Set("x-pay-token", "xv2:"+ts+":"+hex.EncodeToString(mac.Sum(nil)))
        return nil
    }
}

// bodyForSigning returns the request body WITHOUT consuming req.Body.
func bodyForSigning(req *nethttp.Request) ([]byte, error) {
    if req.GetBody == nil { // no body on this request
        return nil, nil
    }
    rc, err := req.GetBody()
    if err != nil {
        return nil, err
    }
    defer rc.Close()
    return io.ReadAll(rc)
}

client, err := httpclient.NewBuilder(deps.Logger).
    WithPeerName("visa-vts").
    WithRetries(3, 500*time.Millisecond).
    WithRequestInterceptor(xPayToken(deps.KeyStore, "visa-shared-secret",
        func(u *url.URL) string { return strings.TrimPrefix(u.Path, "/") })).
    Build()
if err != nil {
    return err
}
```

**Build the query string yourself, sorted.** The token covers `req.URL.RawQuery` exactly as
it will be sent, so the URL you hand `httpclient.Request` must already carry every required
parameter (the API key among them) in the order the partner expects.
`url.Values.Encode()` sorts by key, which is usually what you want. The interceptor must
never reorder the query — that would sign a string the wire does not carry.

**Per-attempt freshness is automatic.** Interceptors run inside `buildRequest`, which
`executeAttempt` calls fresh on every retry, so each attempt carries a new timestamp and a
new token. This matters more here than for OAuth 1.0a: the token has a short validity
window, so a retry that reused the first attempt's timestamp would start failing as soon as
the backoff exceeded it.

**Read the body through `GetBody`, and never replace `req.Body`.** `buildRequest` builds the
body from a `*bytes.Reader`, so net/http populates both `ContentLength` and `GetBody` —
calling `GetBody()` hands you a fresh reader without draining the one that will be sent.
Nil-check it: a request with no body has neither. Draining `req.Body` and re-wrapping it
instead leaves `ContentLength` and `GetBody` stale, and `buildRequest` does **not**
re-normalize framing after interceptors run.

**Do not let a signed request follow redirects.** go-bricks' default `CheckRedirect` refuses
only a credential-carrying `https`→`http` hop ([Redirects](#redirects)), so every other redirect
is followed below `buildRequest` without re-running any interceptor.
On a same-host redirect the token covers the wrong path. On a **cross-host** redirect the
consequence is worse than for OAuth 1.0a: net/http strips only `Authorization`,
`Www-Authenticate`, `Cookie`, `Cookie2`, `Proxy-Authorization` and `Proxy-Authenticate` when
crossing origins — a custom `x-pay-token` header is **not** on that list and is forwarded
verbatim to the redirect target. Install a `CheckRedirect` returning
`http.ErrUseLastResponse` on your own client, or confirm the partner endpoint does not
redirect.

**Client TLS still composes.** The interceptor path leaves `WithTLSConfig` intact regardless,
because interceptors never touch the base-transport slot. A hand-rolled `WithTransport` signer
builds fine entirely on its own; the slot only becomes a problem once `WithTLSConfig` also
joins the chain. A raw `*http.Transport` signer always composes — proxy, dialer and pool
settings survive — and composes *losslessly* only when it carries no meaningful TLS material
of its own; carrying a client certificate, pinned roots or a TLS dialer means that material
would be replaced, so `Build()` fails outright instead. A signer wrapping another
`RoundTripper` is opaque, cannot be cloned, and would be discarded wholesale — also a
`Build()` failure.
Visa presents mutual TLS and x-pay-token as *alternative* authentication methods rather than
requiring both, but some deployments run mTLS at the egress boundary as well — if yours
does, use the interceptor, not a custom transport.

**Limitation: the token does not cover body transforms.** Interceptors run *before* the
transport chain, so the HMAC covers the body as `buildRequest` produced it. If you also
install a body-transforming layer such as `WithJOSE`, the token will NOT cover the
transformed bytes and the partner will reject the request. This combination is realistic for
Visa Token Services, which is both a JOSE and an x-pay-token product. A framework hook that
runs inside the transport chain is deferred to the field-level-encryption work
([#765](https://github.com/gaborage/go-bricks/issues/765)); today the workaround is a custom
`RoundTripper` passed to `WithTransport`, which does sit beneath body transforms, at the
cost of building the base transport yourself.

### Bearer token from a rotating file

`WithBearerTokenFile` sends `Authorization: Bearer <token>` on every request and every retry,
reading the token from a file that something else rotates on disk — a Kubernetes projected
service-account token is the common case. It is code-only: there is no configuration key.

Unlike the OAuth 1.0a and x-pay-token recipes above, this one ships as a helper, because the
framework's safe read error for operator-named secret files (the path quoted and bounded, never
the contents) lives in `internal/secretfile`, out of reach of consumer code.

```go
client, err := httpclient.NewBuilder(deps.Logger).
    WithPeerName("partner-api").
    WithRetries(3, 500*time.Millisecond).
    WithBearerTokenFile("/var/run/secrets/tokens/partner-api", httpclient.BearerTokenFileOptions{}).
    Build()
if err != nil {
    return err
}
```

- **Eager read.** `Build()` trims the path, reads the file, trims surrounding whitespace, and fails when the file
  is missing, unreadable, not a regular file (checked on the opened file, after symlinks are
  followed and before any read; the open does not wait for a FIFO writer, so a FIFO or a device is
  refused unread), larger than 64 KiB, or empty after trimming, or when what is left holds a
  byte other than visible ASCII (`!` through `~`). That refuses an interior newline or space, a
  `Bearer` scheme copied into the file, and a UTF-8 byte order mark.
  The error names the path and never the contents. A path that
  looks like a token passed in its place — one starting `eyJ` as a JWT does, or a bare name with
  no directory and no extension — fails `Build()` before any read and is not echoed; write
  `./token` for a file in the working directory. That check is a heuristic: an opaque token that
  contains `/` or `.` passes it, so it is read as a path, and the startup error can quote it as
  that path.
- **Refresh.** The token is served for `RefreshInterval` (zero means
  `DefaultBearerTokenRefreshInterval`, one minute — client-go's period for the same file; a negative
  value fails `Build()`), then the next attempt re-reads the file. Each attempt checks, so a retry
  that lands after the interval lapsed carries a token rotated since the attempt before it, unless
  another request holds the refresh lock at that moment; within the interval it resends the cached
  one. The read runs on the request path, in the one request that takes a lock, so concurrent
  requests at the boundary cause one read, and there is no background goroutine to stop. A request
  that finds another request holding the refresh lock, whether re-reading the file or only checking
  that a re-read is not yet due, is served the last good token; a stalled read holds only the
  request performing it, which waits whatever its deadline, with nothing logged until the read
  returns. A read stalled past the token's own expiry keeps serving the expired token until it
  returns. A symlink swap (the kubelet's atomic writer) is picked up; so is an in-place write, but a
  writer that truncates and then writes can be caught mid-write. A re-read that finds the file
  empty then fails as a refresh (below): the last good token is kept, and the new token is picked
  up only one full interval later. A re-read that finds a truncated token that is still visible
  ASCII serves it for an interval. So write a temporary file in the same directory and rename it
  over the path: a rename is atomic, as the kubelet's symlink swap is.
- **Failed refresh.** A re-read that fails any check the eager read applies keeps the last good
  token and logs one WARN naming the path; the next re-read is one interval later. Deleting or
  emptying the file therefore does not revoke the cached token.
- **Precedence.** An `Authorization` header the request sets itself — `Request.Headers`, any
  spelling of the key, even with an empty value, or `Request.Auth` — wins over the file. Request interceptors run after the
  token is set, so they see it and can still replace it.
- **Conflicts.** `Build()` fails when the option is combined with `WithBasicAuth` or a default
  `Authorization` header (`WithDefaultHeader`, any spelling): both would claim the same header.
- **Logging.** Under `WithLogPayloads(true)` the header is masked by the logger's
  `SensitiveDataFilter` (its default `auth` and `authorization` needles), and spans never carry
  request headers.
- **Scope.** The token is bound to the client, not to a host: every request carries it, whatever
  URL it names. Use one client per counterparty, and never pass it a URL you did not build (a
  pagination link, a callback URL).
- **Redirects.** net/http forwards the header to the same domain or a subdomain of it, whatever
  the scheme. Like every client's, the default redirect policy refuses a redirect from `https` to
  `http` that would carry it, without retrying ([Redirects](#redirects)); a `CheckRedirect` on
  the `*http.Client` passed to `WithHTTPClient` replaces that policy.

A projected service-account token for that path:

```yaml
spec:
  serviceAccountName: payments
  containers:
    - name: app
      volumeMounts:
        - name: partner-token
          mountPath: /var/run/secrets/tokens
          readOnly: true
  volumes:
    - name: partner-token
      projected:
        sources:
          - serviceAccountToken:
              path: partner-api
              audience: partner-api
              expirationSeconds: 3600
```

The kubelet rewrites the token once it is 80% through `expirationSeconds` (or older than 24
hours) — about 12 minutes before expiry for the 3600 above — so the default one-minute interval
picks the new token up long before the old one lapses. `expirationSeconds` cannot go below 600;
keep `RefreshInterval` at most a tenth of whatever you set: a failed re-read waits a full interval
for the next one, and the rotated token must still arrive before the old one lapses.

## Metrics

### Overview

The `httpclient` package emits five OpenTelemetry instruments under the meter name `go-bricks/httpclient`. All instruments are initialized lazily on first use via `otel.GetMeterProvider()` and governed by `observability.enabled` — when observability is disabled a no-op provider is active and there is zero overhead.

**Meter scope:** `go-bricks/httpclient`

### Instrument Reference

| Name | Kind | Unit | Description |
| --- | --- | --- | --- |
| `http.client.request.duration` | `Float64Histogram` | `s` | Duration of HTTP client requests |
| `http.client.active_requests` | `Int64UpDownCounter` | `{request}` | Number of in-flight HTTP client requests |
| `http.client.request.body.size` | `Int64Histogram` | `By` | Size of HTTP client request bodies |
| `http.client.response.body.size` | `Int64Histogram` | `By` | Size of HTTP client response bodies |
| `http.client.retries.total` | `Int64Counter` | `{retry}` | Total number of HTTP client retry attempts |

> **Duration histogram bucket boundaries (explicit):** `0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10` (seconds). These follow the OTel HTTP client semconv recommendation.

### Attribute Reference

**Base attributes** (present on `http.client.request.duration`, `http.client.request.body.size`, and `http.client.response.body.size`):

| Attribute | Type | Notes |
| --- | --- | --- |
| `peer.service` | string | Logical peer name set via `WithPeerName`. Omitted when not configured. |
| `server.address` | string | Hostname extracted from the request URL. |
| `server.port` | int | Port extracted from URL; defaults to 80 (http) or 443 (https) when absent. |
| `url.scheme` | string | URL scheme (e.g. `"https"`). |
| `http.request.method` | string | Uppercase canonical HTTP method. Non-standard methods emit `"_OTHER"`. |

**Duration-only additional attributes** (on `http.client.request.duration` only):

| Attribute | Notes |
| --- | --- |
| `http.response.status_code` | Integer status code. Omitted on transport errors (no response received). |
| `error.type` | OTel error type enum. Omitted on success and on 4xx/5xx responses — only set for transport-level failures. See `error.type` Enum below. |
| `http.request.resend_count` | Number of prior attempts. `0` on the first (non-retry) attempt. |

**`http.client.active_requests` attributes:**

| Attribute | Type | Notes |
| --- | --- | --- |
| `peer.service` | string | Omitted when `WithPeerName` is not set. |
| `http.request.method` | string | Canonical HTTP method. |
| `server.address` | string | Omitted when URL parsing fails or the URL has no hostname. |

**`http.client.retries.total` attributes:**

| Attribute | Type | Notes |
| --- | --- | --- |
| `peer.service` | string | Omitted when `WithPeerName` is not set. |
| `http.request.method` | string | Canonical HTTP method. |
| `retry.reason` | string | One of `"timeout"`, `"network"`, `"5xx"`, `"build_response"`. |

### `error.type` Enum

| Value | Condition |
| --- | --- |
| `"timeout"` | Framework `TimeoutError`, `context.DeadlineExceeded`, or any `net.Error` where `Timeout() == true` (after more-specific classifiers below are checked). |
| `"context_canceled"` | `context.Canceled` |
| `"name_resolution_error"` | `*net.DNSError` (DNS lookup failure, including DNS timeouts) |
| `"tls_error"` | `*tls.RecordHeaderError` or `*tls.CertificateVerificationError` |
| `"connection_error"` | `*net.OpError` with `Op == "dial"` (TCP connection refused / unreachable) |
| `"interceptor_failed"` | `InterceptorError` from a request or response interceptor |
| `"panic"` | Panic recovered in user-supplied code (interceptor or custom `RoundTripper`). Emitted on both the attempt span and the parent Do span. |
| `"_OTHER"` | Any other `NetworkError` or unclassified error |

### `WithPeerName` Example

Set a low-cardinality logical service name at client construction time. It populates the `peer.service` attribute on all five instruments and is the recommended primary dimension for SLO dashboards.

```go
client, err := httpclient.NewBuilder(log).
    WithTimeout(10 * time.Second).
    WithPeerName("visa-vts").
    Build()
if err != nil {
    return err
}
```

### Cardinality Guidance

Prefer `peer.service` over `server.address` when writing SLO queries and alerts. `peer.service` is a short, stable string set at builder construction time, so cardinality is bounded by the number of downstream services your application calls. `server.address` is the actual hostname resolved at request time and can explode for webhook-dispatcher or fan-out clients that call arbitrary external URLs. No URL path or query string is ever emitted as an attribute.

### JOSE Body-Size Caveat

For clients constructed with `WithJOSE(...)`, the `http.client.request.body.size` and `http.client.response.body.size` histograms measure the plaintext (application-level) body before encryption and after decryption respectively — not the encrypted wire size. A JOSE-aware variant that also records wire sizes is a possible follow-up.

Requests that carry no body are not sealed at all, whatever the method — see [jose.md](jose.md) for what that means for a payload-free `POST`.

### Test Utilities

**External module tests (the common case):** Use the `observability/testing` helpers to install an in-memory meter provider, exercise code that calls httpclient, then assert instruments were recorded:

```go
import (
    "github.com/gaborage/go-bricks/httpclient"
    obtest "github.com/gaborage/go-bricks/observability/testing"
    "go.opentelemetry.io/otel"
)

func TestMyService(t *testing.T) {
    mp := obtest.NewTestMeterProvider()
    prev := otel.GetMeterProvider()
    otel.SetMeterProvider(mp)
    t.Cleanup(func() { otel.SetMeterProvider(prev) })

    // ... exercise code that uses httpclient ...

    rm := mp.Collect(t)
    obtest.AssertMetricExists(t, rm, "http.client.request.duration")
}
```

**Internal httpclient tests only:** `tracking.ResetMeterForTesting()` (in `httpclient/internal/tracking/testing.go`) resets cached instrument state so the next `InitHTTPMeter()` re-registers against whichever provider is active. The `internal/` boundary limits this to code within the `httpclient/**` package tree.

## Tracing

### Overview

The `httpclient` package emits OpenTelemetry **CLIENT** spans for every outbound HTTP call under the tracer name `go-bricks/httpclient`. The tracer is initialized lazily on first use via `otel.GetTracerProvider()` and governed by `observability.enabled` — when observability is disabled the global tracer is a no-op and there is zero overhead per request.

**Tracer scope:** `go-bricks/httpclient`

### Span Tree Structure

Each call to `Client.Do` (and its method shortcuts `Get` / `Post` / etc.) emits:

1. **One parent "Do" span** — the logical request rollup. Opened in `Do` after request validation; closed when `Do` returns with the *final* attempt's status, error type, and response body size.
2. **One child attempt span per attempt** — opened in `executeAttempt` after `buildRequest` succeeds; closed at the same point the per-attempt metric is recorded, so span status and metric attribution stay in sync.

Every attempt span has the parent Do span as its direct parent in the trace tree. No span links are emitted between siblings — parent-child structure plus the `http.request.resend_count` attribute is sufficient to query the retry tree.

### Span Naming

| Condition | Span name |
| --- | --- |
| `PeerName` set via `WithPeerName` | `"{METHOD} {peer}"` (e.g. `"POST stripe"`) |
| `PeerName` unset | `"HTTP {METHOD}"` (e.g. `"HTTP GET"`) |
| Non-standard HTTP method | `METHOD` canonicalises to `"_OTHER"` |

URL paths are **never** in the span name. Without route templating (which the client does not have), path-in-name is a cardinality bomb.

### Attribute Reference

Set at span start (both Do span and attempt span unless noted):

| Attribute | Notes |
| --- | --- |
| `peer.service` | From `WithPeerName`. Omitted when empty. |
| `http.request.method` | Canonical uppercase. `"_OTHER"` for non-standard methods. |
| `server.address` | Hostname from the parsed URL, without an IPv6 zone. Omitted, with `server.port` and `url.scheme`, when the URL's authority is not trusted ([Outbound URL rendering](#outbound-url-rendering)). |
| `server.port` | Port from URL, defaulting to 80 (http) or 443 (https). |
| `url.scheme` | `"http"` or `"https"`. |
| `network.protocol.name` | Constant `"http"`. HTTP/1.1 vs HTTP/2 is not distinguished — the OTel-recommended low-cardinality default. |
| `http.request.resend_count` | **Attempt span only.** Omitted when `0` (first attempt) and always omitted on the parent Do span (which is the rollup, not any single attempt). |

Set at span end:

| Attribute | Notes |
| --- | --- |
| `http.response.status_code` | Set when a response is received. Omitted on transport error. |
| `http.response.body.size` | Set when response body bytes > 0. |
| `error.type` | Set on transport error (status 0), on response-build errors, and on the parent Do span for a terminal HTTP-status error (any 4xx, or 5xx after retries are exhausted — classified as `_OTHER`). Does not mirror the duration histogram's `error.type`, which stays empty for any completed roundtrip regardless of status code. |

`url.full` and `url.path` are **never** emitted. A path is caller data (`/users/{secret-token}/...`), and the OpenTelemetry HTTP client span conventions do not list `url.path`. `server.address` + `url.scheme` + `peer.service` are sufficient for service-graph slicing ([Outbound URL rendering](#outbound-url-rendering), ADR-191).

### Span Status Mapping

OTel HTTP **client** span status convention (different from server spans):

| Outcome | Span status | Exception event? |
| --- | --- | --- |
| 2xx / 3xx response (no err) | `codes.Unset` (default OK) | no |
| 4xx response (no err) | `codes.Unset` | no |
| 5xx response (no err) | `codes.Error`, description `"HTTP {code}"` | no |
| Transport error (no response) | `codes.Error`, description = error.type (or the error's Go `%T` when error.type is empty) | yes — type-only event |
| Non-5xx response + non-nil err (interceptor/build failure on a 2xx/3xx/4xx) | `codes.Error`, description = error.type (or the error's Go `%T` when error.type is empty — never its message). Note: 5xx responses always take the row-3 path regardless of whether err is non-nil — `codes.Error`, description `"HTTP {code}"`. | yes — type-only event |

Rationale for the 4xx-as-OK convention: client spans treat 4xx as a normal flow-control signal (the server told you something legitimate about the request). 5xx signals a server-side failure; transport errors signal a network-side failure on the path between us and the server. Any err alongside a response (e.g. a response interceptor failing on a 200) takes the error path so the span doesn't silently look like a success.

**Type-only exception events.** Where the table says "yes — type-only event," the framework records the exception through `observability.RecordErrorByType`: one `exception` event carrying `exception.type` = the error's outer `%T`, and NO `exception.message` ([ADR-083](adr_083_span_sinks_record_errors_by_type.md)). An exception event and a span status description leave the platform with the tracing exporter, and the error reaching them is not framework-written — Go's stdlib `*url.Error.Error()` includes the full request URL with query string (Go redacts userinfo passwords but not query strings), a response interceptor formats whatever it read, and a caller-supplied `RoundTripper` can put anything there. The framework used to export a query-stripped message, which closed the leak that had been found rather than the class; it now exports no message at all. The classified error-type label (`transport_error`, `interceptor_failed`, …) is framework vocabulary and stays the status description where one exists. The full message is still on the log line. Consumers adding their own span attributes carrying header or body bytes must run their own redaction — the rule covers the framework's own sinks only.

### Trace ID header (`X-Request-ID`)

Every request carries one trace-id header: `X-Request-ID`, unless `WithTraceIDHeader` names
another. When the request does not already carry it, the client fills it from
`WithTraceIDExtractor` (default: the context's id), else `WithTraceIDGenerator` (default: a
UUID), else a fresh UUID, taking the first value the header accepts. Nothing is truncated.
The header is filled per attempt, so when the id is minted rather than taken from the
context, each retry of one call carries a different id, as it always has for a context with
no id.

- **`X-Request-ID`**, compared case-insensitively: only an id `trace.ValidateRequestID` accepts,
  1 to 128 bytes of `A-Z a-z 0-9 _ -`, the bound every other door applies
  ([ADR-070](adr_070_inbound_trace_identifier_validation.md)).
- **Any other header**: any id without a control byte (below `0x20`, or `0x7f`), so a vendor
  format such as `Root=1-67891233-abcdef012345678912345678` under `X-Amzn-Trace-Id` is sent as
  it is, and an id carrying CR/LF is replaced instead of failing the request.
- **An explicit value** set through `Request.Headers` or `WithDefaultHeader` is sent exactly as
  given.

`NewTraceIDInterceptor()` and `NewTraceIDInterceptorFor(header)` apply the same rule to the
context's id, then fall back to a fresh UUID.

The client's request and response log lines carry `request_id` only when
`trace.ValidateRequestID` accepts the header's value, whatever the header or source; otherwise
the field is omitted, with no fallback to the context's id (the JOSE plaintext-refusal WARN
does fall back). A vendor id under a custom header, or an explicit value outside the grammar,
is therefore sent but not logged as `request_id`.

### W3C `traceparent` Propagation

`httpclient` injects `traceparent` / `tracestate` headers per attempt with this precedence:

1. **OTel propagator path** — when a recording span is active on the request context (the attempt span this package opens, *or* a surrounding span from `server/` middleware), `otel.GetTextMapPropagator().Inject(ctx, headerCarrier)` writes the *real* traceparent matching that span. The framework registers a composite of `propagation.TraceContext{}` and `propagation.Baggage{}` as the global propagator.
2. **Legacy fallback** — when `c.config.EnableW3CTrace == true` AND no span is active on the context, the existing `trace.ParentFromContext` / `trace.GenerateTraceParent` path emits a synthetic traceparent. This preserves backward compatibility for callers wiring `httpclient` without an OTel tracer.
3. **Disabled** — `WithW3CTrace(false)` disables W3C injection entirely.

You don't need to change anything to benefit from the OTel propagator — leave `EnableW3CTrace` at its default `true` and register a tracer provider (`app.New(...)` does this automatically when `observability.enabled: true`). Downstream services receive a real traceparent that joins your trace.

### Zero-overhead when disabled

When `observability.enabled: false`, the framework installs `noop.NewTracerProvider()` as the global tracer. `StartHTTPClientSpan` returns a non-recording span; `EndHTTPClientSpan` is a no-op; every span method call is a no-op. The only per-request cost is one `otel.Tracer(...)` lookup (cached after the first call inside `sync.Once`).

### Testing Tracing

Use `observability/testing` helpers — they're exactly the same shape as the metrics test helpers documented above:

```go
import (
    obtest "github.com/gaborage/go-bricks/observability/testing"
    "github.com/gaborage/go-bricks/httpclient/internal/tracking"
    "go.opentelemetry.io/otel"
)

func TestModuleEmitsHTTPSpans(t *testing.T) {
    tp := obtest.NewTestTraceProvider()
    original := otel.GetTracerProvider()
    otel.SetTracerProvider(tp.TracerProvider)
    tracking.ResetTracerForTesting()
    defer func() {
        otel.SetTracerProvider(original)
        tracking.ResetTracerForTesting()
    }()

    // ... exercise code that performs an outbound HTTP call ...

    collector := obtest.NewSpanCollector(t, tp.Exporter)
    collector.AssertCount(2) // 1 parent Do span + 1 child attempt span
    span := collector.WithName("GET stripe").First()
    obtest.AssertSpanAttribute(t, &span, "peer.service", "stripe")
}
```

**Internal httpclient tests only:** `tracking.ResetTracerForTesting()` resets cached tracer state so the next `InitHTTPTracer()` re-registers against whichever provider is active. Same `internal/` boundary as `ResetMeterForTesting`.

## Payload Logging

> **Warning:** payload logging is a debug aid for development/staging only. Enabling it in production widens the audit-log surface and may expose sensitive data to log pipelines.
>
> **PCI/PII workloads must extend the default sensitive-field list.** The framework ships defaults like `password`, `token`, `api_key`, `authorization`, plus card-data names like `cvv` and `otp`, but bare-PAN-style fields not already covered by the defaults (`pan`, `ssn`, `tax_id`, …) need to be added via `log.sensitivefields` in YAML or `app.Options.LoggerFilterConfig` in code before enabling payload logging — see [observability.md](observability.md#sensitive-data-filtering) for the full field list and customization seams.

By default the client logs only request/response metadata (method, the URL's scheme and host, status, elapsed, body size). Debug-level payload logging can be enabled via the builder:

```go
client, err := httpclient.NewBuilder(logger).
    WithLogPayloads(true).
    WithMaxPayloadLogBytes(2048). // default 1024; values ≤ 0 are ignored and the default applies
    Build()
if err != nil {
    return err
}
```

**Content-type-aware logging:** Request and response bodies are handled differently depending on the `Content-Type` header:

| Content-Type | Behaviour |
| --- | --- |
| `application/json` or `*+json` | Body is parsed with `json.Unmarshal`. If the root is a JSON object, it is logged as `body_preview` after `SensitiveDataFilter` walks it to mask sensitive keys (`password`, `token`, `api_key`, …); nested maps and arrays inside that object root are processed recursively. Primitive and array roots are dropped — the filter requires a top-level JSON object with keys to walk and mask, so root-level scalars (`"secret-token"`, `123456`) and bare arrays would land verbatim without one. |
| Everything else (form-urlencoded, binary, multipart, missing/unknown) | Bytes are **not** logged. Instead `body_content_type` and `body_preview_dropped` (byte count) appear in the log. Form-urlencoded bodies often carry credential pairs; multipart and binary blobs are not filterable. |

**JSON parse failure:** If the Content-Type is JSON but the body is malformed (e.g. truncated by `MaxPayloadLogBytes`), `body_content_type` and `body_preview_status: json_parse_failed` are logged instead of raw bytes.

**Peer headers:** with payload logging on, response headers are logged after the sensitive-field filter masks them by name. A redirect response's `Location` is peer-written and can repeat the request's path; add `location` to `log.sensitivefields` to mask it.

**Recommendation:** Keep `WithLogPayloads` disabled in production configs. If you need body inspection in production, log only the specific fields you need at the application layer (before or after the HTTP call) rather than enabling blanket payload logging.
