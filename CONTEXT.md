# GoBricks

Go framework for building production-grade microservices. Single context: the
vocabulary below names framework concepts the code, tests, ADRs and wiki share.

## Language

### Configuration

**Database section**:
One database configuration block, wherever it sits in the tree — the root
`database`, an entry under `databases`, or a tenant's `database`.
_Avoid_: database config, DB block, DSN block

**Connection string**:
The raw DSN a database section's `connectionstring` key carries, passed to the driver
unparsed apart from type inference (ADR-050) and, for PostgreSQL, a scan of its libpq
service, resolved host and TLS claim: any `service` key, or a non-empty `PGSERVICE` when it has none, is refused
(`[C66.3]`); a host that names nothing is refused, and so is a unix-socket host under a TLS
claim — `sslmode` of `require`/`verify-ca`/`verify-full`, `sslnegotiation=direct`, or
non-empty `sslrootcert`/`sslcert`/`sslkey`, from the DSN or from the matching `PGSSL*`
variable (`[C65.2]`, `[C66.1]`). The seam never otherwise parses it.
_Avoid_: conn string, database URL

**Host source**:
Any of the four places a PostgreSQL connection string's host can be named: the URI
authority, a `?host=` query parameter, a keyword `host=` pair, or the `PGHOST`
environment variable — the last consulted only when the connection string carries no
`host` key of its own at all. A libpq service is not a host source: it is refused.
_Avoid_: host (unqualified, for this concept), PGHOST (as a stand-in for the concept)

**Implicit socket**:
What the driver substitutes when no host source names a host: a unix socket in the
server's own socket directory, where TLS is never negotiated. What `[C64.8]` refuses
for a typed database section — widened by `[C65.6]` to an empty comma-separated `host`
entry — and `[C65.2]` refuses for a connection string.
_Avoid_: default host, empty host (the input shape, not this outcome)

**Placement**:
Where a resource kind's section sits in the tree: `root`, `named`, or `tenant`,
though not every kind uses every value — a database section may be any of the
three, a cache section only `root` or `tenant` (caches have no named
siblings). Placement decides whether the section may be absent, whether a
`manager` block is allowed, and how its errors are addressed.
_Avoid_: role, kind, level, scope

**Normalization**:
Turning a configuration — the whole loaded tree or any one section — into the
shape it is consumed from: inferring what can be inferred, filling documented
defaults, and rejecting only what cannot be shaped (a contradiction, or a value
a consumer would silently drop). A database section is the canonical example:
after normalization a connection can be opened from it.
_Avoid_: defaulting, validation (on its own), sanitizing, hydration

**Check**:
Rejecting a normalized configuration without changing it: required identity
that is still missing, and rules that span fields or sections. Normalization
and check together are what `Validate` does; a normalized configuration that
passes check is valid.
_Avoid_: validation (for this phase alone), verification, assertion, linting

**Strictness**:
How normalization treats an explicit value that contradicts an inferred one:
`startup` fails fast; `connect` tolerates it and lets the vendor's own error
surface at dial. It applies to database sections only: a cache section infers
nothing, so it has one connect door (normalize + check, no strictness arms).
_Avoid_: mode, level, policy, static/dynamic

**Verdict**:
The outcome of resolving a database section: `absent` (no identity delivered —
a supported posture, ADR-047), `normalized`, or the untyped-DSN outcome that
only the caller can judge fatal. Absence is a verdict, never an error.
_Avoid_: result, status, outcome (as a noun in code)

**Presence**:
Whether a configuration key was delivered by the deployment's own layers — the
base configuration, the environment overlay, the environment itself. Two arms:
a key is either absent or delivered. A framework default never delivers a key,
however deep the default sits, and a configuration hand-built in Go delivers
nothing at all, so every one of its keys is absent.
_Avoid_: existence, presence check, provided, set (as a verb for delivery),
exists

**Absence**:
A database section that carries no identity field at all — every identity key
absent in Presence terms. Anything less than absence and less than complete is
misconfiguration.
_Avoid_: missing, unconfigured, disabled, empty

**Tri-state setting**:
A setting whose absence means "the documented default applies", distinct from
an explicit off and from an explicit value. Encoded as a pointer
(`server.logroutes`, `database.pool.keepalive.enabled`) so a hand-built
configuration cannot conflate absent with off — the koanf door tells them apart
by key presence, the literal door only by nil. `keystore.secretminlength` keeps
the pointer but lost its off arm (ADR-095): absent means 32, and a set value
below 32 is rejected, not honored. A setting whose absent and off arms mean the
same thing is not a tri-state and takes a plain type (`cache.critical`, ADR-094
as amended).
_Avoid_: optional, nullable, flag, opt-out (for the setting itself)

**Delivered-but-empty**:
A database section whose identity keys were delivered but every value is
empty (an unset envsubst variable, an empty secretKeyRef): Presence's delivered
arm combined with an empty value, where each door owns what counts as empty.
Misconfiguration, not absence (ADR-051).
_Avoid_: blank, partial, half-configured

### Application lifecycle

**Slot**:
The framework-side module that owns one resource kind's whole application
lifecycle — probe, pre-init, start, close — so that adding a kind is one slot,
not an edit in every place that enumerates kinds. There is one slot per kind
(database, messaging, cache, streams).
_Avoid_: resource kind (that is what fills a slot), manager wrapper, component

**Import gate**:
A capability that engages only when its registration is linked into the build.
For payload sealing, `messaging/sealed` registers the codec from `init`; a
seal-tagged messaging declaration without that registration fails validation at
startup.

**Probe description**:
What a slot hands readiness so its kind can be judged: a fixed component name,
whether the kind is critical, how to lease it, how to check it is live, and
how to snapshot its statistics — read by the debug detail and the readiness
gauges, never by the unauthenticated `/ready` body.
_Avoid_: health check, prober (the exported interface), probe config

**Readiness**:
The single judgment of whether the application may take traffic, and the views
of it — the `/ready` verdict, which is the whole of its body, the debug detail,
and the last verdict. All are produced from the probe descriptions each slot
sealed once after its own start, asked of the slot list at judgment time and
never cached as a set of their own, and from the same list of statuses that
count as ready. These are the framework's views; a consumer may replace the
`/ready` view with its own.
_Avoid_: health (as the noun for this), liveness, ready check, walk

**Last verdict**:
The status the most recent readiness judgment recorded for one kind, kept only
so metrics can report readiness between judgments. It is a view, never an
input: judging never consults it, and it is only as fresh as the last judgment.
_Avoid_: cached readiness, current status

**Application listener**:
The listener that serves module routes, the probes too unless a probe
listener is configured, and the system endpoints too unless a sys listener is.
_Avoid_: main server, public port

**Probe listener**:
The optional second listener that serves only the liveness and readiness
probes, so they are never reachable where module routes are. Say "probe port"
only for its port number.
_Avoid_: health server, management port, internal port

**Sys listener**:
The optional loopback-only listener that serves only the system endpoints (the
scheduler's job API and the debug endpoints), so they are never reachable
where module routes are. Say "sys port" only for its port number.
_Avoid_: admin server, management port, internal port

**Session**:
One WebSocket client's connection as a module sees it: what to answer when the
client sends, and what to send when polled. The framework owns everything else
about the connection and runs one call at a time (ADR-203).
_Avoid_: socket, client, handler, connection (that is the framework's side)

### Messaging

**Lane**:
One of the two broker transports a message travels on: the classic AMQP 0.9.1
lane, or the streams lane. A row, a delivery and a producer each belong to
exactly one; the two are separate connections, so one being down says nothing
about the other.
_Avoid_: transport, channel, path, mode

**Delivery pipeline**:
Everything that happens to one consumed message between "bytes arrived" and
"outcome recorded", regardless of lane: trace extraction, span, per-message
lease scope, handler invocation, panic-to-error, duration and count, failure
log. Yields one outcome — succeeded, handler error, or panicked.
_Avoid_: consume loop, message processing, worker (that is the concurrency
shape around the pipeline, not the pipeline)

**Carrier**:
The header source a lane hands the delivery pipeline so trace context can be
read from it — AMQP 0.9.1 headers for the classic lane, AMQP 1.0 application
properties for the streams lane.
_Avoid_: headers (ambiguous across lanes), propagator, accessor (the code shape)

**Settlement**:
The lane-specific step that turns a delivery outcome into a broker action:
ack or nack-without-requeue on the classic lane, commit-offset or skip on the
streams lane. Policy such as "never requeue" and "commit only after success"
lives here, not in the pipeline.
_Avoid_: ack (one lane's word), commit (the other lane's word), completion

**Environment port**:
The seam through which the streams lane reaches the broker — declaring
streams, querying and storing offsets, constructing consumers and producers —
with the vendor environment as its production adapter and an in-memory fake
for tests.
_Avoid_: env, client (ambiguous with the AMQP client), connection

**Publish bound**:
The aggregate deadline `messaging.publishtimeout` derives for one publish. It
governs every cancellation-aware wait on the publish path — readiness
pre-flight, the serialized publish slot, and the retry loop's confirmation and
backoff waits — never an in-flight socket write, so a broker that stops reading
can hold one publish past the bound until that write returns.
_Avoid_: publish timeout (the key, not the concept), write deadline, socket
timeout

**Message id**:
The AMQP wire property (`message_id`) the framework stamps on every AMQP
publish; a stream publish carries none. It is a framework-minted UUID, minted
once per logical publish and reused by every retry attempt of it, except on an
outbox-relayed publish, where it MIRRORS the event id — the row's own id, the same value as the
`x-outbox-event-id` header, and therefore stable across that row's retries. It is a wire
property and only ever a FALLBACK ledger input: an inbox reads the `x-outbox-event-id` stamp
wherever one is present, and composes a sealed message's identity into a **Dedup key**, which
this property can never stand in for; on an UNSEALED delivery carrying no stamp at all it is
read as the second source of that key, under the same grammar ([C64.11]).
_Avoid_: event id (the outbox row's word), correlation id (the trace field),
dedup key (the composed ledger identity)

**Ledger**:
A framework-owned table in a store that records message state. The _outbox
ledger_ holds rows waiting for the relay; the _inbox ledger_ holds the dedup
keys a consumer has processed. Say which one wherever both could be meant.

**Relay**:
The scheduled job that drains an outbox ledger to its lanes. Every replica runs
one; only the leader drains.

**Leader**:
The one relay instance per outbox ledger that drains on a given tick. A relay
that isn't the leader does nothing that tick, and that's not a failure.
Leadership bounds duplicates; delivery stays at-least-once.
_Avoid_: exactly-once (for leadership)

**Shipper**:
The relay's per-lane adapter. It reports whether its lane is usable where it has
a lane-wide answer (the stream lane's handles are per target, so it answers per
target, inside the attempt), plans one ledger row into a delivery without
reaching a broker, makes exactly one attempt at it, and classifies its own
failure into the relay's outcome vocabulary.
Everything a delivery shares across lanes — leadership, the ledger writes,
ordering and the publish bound — stays outside it.
_Avoid_: publisher (messaging's word), sender, transport, lane client, courier

**External exchange**:
An exchange this service references but does not own: another service declares
it, and this one only binds to it or publishes through it. It is recorded by
name alone and VERIFIED on every declare pass with a passive declare, never
created, so this service cannot race the owner's shape. Verification answers
existence only — a type or durability mismatch is not detectable passively and
is not detected.
_Avoid_: foreign, remote, shared, passive exchange (passive is the wire
mechanic that verifies one, not the thing)

### Tenancy

**Control-plane key**:
The `""` key: the deployment's own resources — the root `database:` and
`messaging:` blocks, or whatever a custom resource source returns for `""`.
Never a tenant: the tenant seat turns away an empty resolution, so no request
carries it as its tenant.
_Avoid_: root key, empty key, default tenant, shared key

**Tenant resolver**:
The strategy that reads a tenant identity from an incoming request: a header,
a path segment, a subdomain, or an ordered chain of those. What it produces is
identification, not authorization; the header, path and subdomain sources all
carry a value the caller wrote.
_Avoid_: tenant middleware, tenant extractor, tenant provider, resolver (bare:
the auth package's key resolver is a different thing)

**Tenant seat**:
Under multitenant, the point on the root chain where the configured tenant
resolver runs. It covers every application request outside a tenant-owned
route family, and it turns away a request without a valid tenant before
module code sees it. Health and readiness probes and tenant-owned families
skip it. Without multitenant there is no seat.
_Avoid_: tenant middleware (names the mechanism, not the role), tenant check,
tenant gate

**Unknown tenant**:
A well-formed tenant identity that names no tenant the deployment serves. The
seat lets it through, because it checks form, not existence. The first per-tenant
accessor refuses it as a client fault when the store's error wraps
`multitenant.ErrUnknownTenant`, as the built-in store's does; a typed handler
passes that error on through `server.NewUnknownTenantError`.
_Avoid_: invalid tenant (that one is malformed), missing tenant

**Client fault**:
A failure the caller caused, such as no credential, a bad credential, or no
usable tenant. Its opposite is a _server fault_.
_Avoid_: deny error, rejection

**Route family**:
Routes registered together under one path prefix that share one policy: who
authenticates them, where their tenant comes from, what their error bodies look
like. A module may register several.
_Avoid_: route group (the router mechanism that carries one), API, module

**Tenant-owned family**:
A route family that resolves its own tenant, after its own authentication
when it has one, instead of passing the tenant seat. Its own `Deny` answers
most client faults raised before it publishes the tenant, and the framework
answers a request too large, a deadline, a cancel and every server fault.
_Avoid_: owned group, tenant group, skip list

**Tenancy**:
Which key a resource kind is resolved and replayed under when multitenant is
enabled: `per-tenant` (the resolved tenant) or `shared` (the control-plane
key). The ledgers carry one; the messaging kind carries one. The database and
cache kinds carry none: under multitenant a module always resolves them per
tenant, while the framework's own readiness probe and a shared ledger still
reach the control-plane key.
_Avoid_: mode, scope, isolation, tenant model

**Resource plan**:
What the deployment says about each resource kind, fixed once when the
application is built: the kind's Tenancy, whether the control-plane key holds
that kind — known present, known absent, or knowable only at runtime — and
what the tenant keys hold, known only for per-tenant messaging on the built-in
store with static tenants. Presence is whatever the source that serves the
control-plane key answers; a source that can only answer at runtime makes it
unknown, never assumed. A kind is unavailable when it resolves on the
control-plane key and that key is known absent, or when it resolves per tenant
and the tenant keys are known absent. Everything at startup that must know where a kind resolves or whether
it is configured reads the plan; nothing re-derives it.
_Avoid_: tenancy verdict (a Verdict is a database section's), posture, mode,
tenancy table

**Replay**:
Applying validated declarations to one key — declare infrastructure, start
consumers — exactly once per key, idempotent on the declaration hash.
_Avoid_: bootstrap, setup, fan-out (the relay's per-tenant pass)

**Tenant stamp**:
The tenant identity a producer writes into the carrier from its authenticated
context — never copied from a payload. The consumer reads it as
identification, not authorization.
_Avoid_: tenant header, tenant tag, tenant id (for the carried value)

**Partition key**:
The value hashed to choose a super-stream partition; on the ordered lane it is
the tenant stamp, so one tenant's messages keep their order.
_Avoid_: routing key (the classic lane's word), shard key, hash key

**Hold**:
Per-tenant parking that keeps every later message for a tenant behind a failed
one until that one succeeds, so order survives a failure without stalling the
tenants that share its partition.
_Avoid_: DLQ (where a classic-lane message goes instead), quarantine, retry
queue, parking lot

### Migration

**Run verdict**:
The classification of a whole `MigrateAll` fleet run by what it dispatched:
clean (at least one tenant listed, every listed tenant dispatched, none failed),
fleet split, or nothing attempted (ADR-115). Distinct from a database section's
**Verdict**; say "run verdict" wherever both could be meant.
_Avoid_: outcome, status, exit code (the CLI maps a run verdict to one)

**Never-dispatched tenant**:
A listed tenant the run stopped before handing to a worker (context done,
quiesce, fail-fast). It has no row in `Results`; a dispatched tenant that a
cancel or timeout interrupted is failed, never this.
_Avoid_: skipped, not attempted (for one tenant), pending

**Type-less tenant**:
A tenant whose database section sets no `type`, so it runs with the vendor of
the runner that migrates it. A tenant with a non-canonical `type` (`postgres`)
is not type-less.
_Avoid_: untyped tenant, default-vendor tenant

### Identity

**Principal**:
The verified identity a bearer credential asserts, carried on the request
context and read back with `PrincipalFromContext`. It is identification, not
authorization: its presence states that a credential verified against the
configured issuer, never what that identity may do.
_Avoid_: user, caller, auth context

**Bearer credential**:
The compact JWS the caller presents in `Authorization: Bearer`. It is what is
verified; the Principal is what verification yields.
_Avoid_: token (on its own)

**Issuer key set**:
The issuer-published JWKS the verifier holds and refreshes — on a ticker, and
on an unknown `kid`. Serving it past its stale ceiling is refused, not
degraded.
_Avoid_: remote keys, JWKS cache

**Deferred key set**:
A verifier built with the opt-in that lets it start without its issuer key set
when the first fetch fails for an outage-class reason. It answers "key set
unavailable" until a later fetch fills it. The default verifier requires the
key set at construction.
_Avoid_: lazy verifier, keyless mode

**Never-fetched**:
The state of an issuer key set no fetch has filled yet. Every lookup in it is
refused as unavailable (503), never as an unknown `kid` (401).
_Avoid_: empty key set (that is a fetched document with no usable keys)

**Outage-class failure**:
A fetch failure an issuer outage produces: a refused connection, a timeout, a
temporary DNS failure, a 5xx or a 429. Tolerated at construction only under a
deferred key set.
_Avoid_: transient error (on its own)

**Configuration-class failure**:
A fetch failure a wrong or untrusted endpoint produces every time: a TLS
verification failure, a host that does not exist, any other non-success status,
a refused redirect, or an oversized, unparseable or empty document. It always
aborts construction.
_Avoid_: permanent error

### Address-based access

**Loopback peer**:
A TCP peer address in `127.0.0.0/8` or `::1`. An observation about the
connection, not an identity: a relay on the same host is a loopback peer too.
_Avoid_: localhost (on its own), local client

**Local caller**:
A process on the same host connecting directly, with no relay. What the
localhost-only default intends to admit; a loopback peer is not necessarily
one.
_Avoid_: localhost user, internal caller

**Relay marker**:
A request header from a fixed list (`Forwarded`, `X-Forwarded-For`,
`X-Real-IP`, `X-Forwarded-Host`, `X-Forwarded-Proto`, `Via`) that signals the
request passed through a proxy. Its presence is counted against a loopback
grant; its value is never believed.
_Avoid_: proxy header, forwarding header (for the list as a whole)

**Loopback grant**:
An access decision whose granted address is a loopback peer. A loopback grant
requires no relay marker.
_Avoid_: localhost access, local grant

### Payload sealing

**Seal**:
Turning one outbound payload into its protected wire form, exactly once, before
it goes out — applying whatever the policy's seal mode says that form is. The
default is both operations: the sealed-event shape encrypts the subject and
signs the whole result; the JWE-of-JWS body shape signs the payload as a compact
JWS and encrypts that. The JWS-of-JWE shape runs the same two operations in the
other order, signing the compact JWE so the signature is the outer layer; its
minimal variant only opens, taking that shape as a kid-less inbound peer signs
it. The bare-JWE shape is encryption alone, for a peer already authenticated
out of band.
Opening reverses whichever shape was sealed; a sealed-shaped body that fails any
open step is poison, never plaintext.
_Avoid_: protect, wrap; and "encrypt" as a synonym for sealing — encryption is
one operation the mode may select, not the name of the act

**Seal mode**:
Which protected shape a policy seals and opens: the signed-then-encrypted
default, the encrypted-then-signed one whose signature is the outer layer, its
minimal variant that only opens, or the bare one whose sender is authenticated
by the transport instead. It is a field on the policy, not a second door: the
same seal and open calls read it.
_Avoid_: bare encryption, raw JWE, MLE (Visa's name for their instance of the
bare shape, not a framework term)

**Visa envelope**:
The wire dress Visa's message-level encryption puts around a bare seal: the
compact JWE travels as the single `encData` member of a JSON object, and a
request announces which Visa Key-ID it was sealed for in a `keyId` header.
Request and response wear the same wrapper. Sender authentication stays the
transport's job, as for any bare seal.
_Avoid_: MLE (Visa's name for the whole arrangement, not a framework term),
encData body, Visa mode (an envelope over the bare seal mode, not a mode of
its own)

**Visa Key-ID**:
The identifier Visa issues per project for one credential set — Visa's
encryption certificate and the client's key pair — with up to three live at
once. It is the value both the `keyId` header and the JWE `kid` carry, so a
Visa peer's key is named by Visa, never by a logical kid or a keystore entry.
Rotation means a second Key-ID goes live beside the first, then the old one is
revoked.
_Avoid_: kid (the wire field, not the identifier), key id (ambiguous), MLE key

**Minimal JWS-of-JWE seal mode**:
The JWS-of-JWE shape for an inbound peer that names keys out of band: an
`RS512` outer signature, an outer `cty` that is absent or `JWE`, and no kid
required on either JOSE object under the policy's opt-in. Its signature covers
the same bytes as the JWS-of-JWE mode's, the compact JWE string, and it only
opens.
_Avoid_: detached mode (detachment is the envelope, not the mode), kid-less
mode (kid handling is a policy field), and any "over" spelling of the mode name

**Detached-signature envelope**:
The wire dress in which a request's JWE travels as a JSON member of the body
and the outer JWS travels in a request header without its payload (RFC 7515
Appendix F). Before open, the caller reattaches the payload. Sender
authentication is the detached signature.
_Avoid_: detached mode, detached JWS mode (an envelope, not a seal mode)

**Canonical encoding**:
The one base64url spelling an encoder emits for a segment: URL alphabet, no
padding, zero spare trailing bits. Every compact the framework opens must use
it. Whitespace around the compact is trimmed, not refused.
_Avoid_: strict base64, normalized token, wire spelling

**Subject**:
The one field of an event declared sensitive: its value travels encrypted
while its sibling routing fields stay clear, and its wire name is what the
signed manifest pins. Everything that is not the subject is signed but
readable.
_Avoid_: sensitive fields (the class, not this role), encrypted block, payload

**Two-kid identity**:
One sealing declaration names two key identities — signing and encryption —
shared verbatim by producer and consumer; each side derives its own role
(private or public) from the same two names, so a shared event struct carries
one contract instead of per-side variants.
_Avoid_: key pair (ambiguous), sender/receiver keys, role-split kids

**Typed door**:
The module-facing publish or consume surface that sees an event as its Go
type — where declaration-driven behavior (sealing, decoding, validation)
engages. Raw bytes below it are framework plumbing, not a module surface
(one exception: the Sealed-bytes door, below), so what the type declares
cannot be bypassed at a call site.
_Avoid_: typed API, generic publisher/consumer (the mechanism, not the seam),
high-level client

**Sealed-bytes door**:
The one module-facing path that takes bytes rather than a Go value: a
seal-tagged typed handle republishing bytes its own seal produced, after
verifying them against the handle's declaration without decrypting. It exists
for producers that persist sealed bytes and must learn at once that a publish
failed; it admits nothing a plain handle, a forged header or a generation
this producer could not have signed (no private key held) could put on the
wire.
_Avoid_: raw publish, bytes publish, escape hatch (it verifies), replay door

**Accept-unsealed**:
A consumer's declared, temporary tolerance of unprotected messages during a
fleet migration. While it stands, that one consumer's authenticity guarantee
is off; it never admits a sealed-shaped body that failed to open.
_Avoid_: plaintext fallback (the forbidden behavior), compatibility mode,
lenient mode

**Logical kid**:
The stable key-family name a sealing declaration carries — it names an
identity (whose signature, whose readership), never a particular key, so
rotation never touches the declaration. What travels on the wire is always a
generation of it.
_Avoid_: key name (ambiguous with the entry), alias, key id (the wire's word)

**Generation**:
One concrete key of a logical kid's family, individually named and
individually retirable. A message is sealed under exactly one generation and
names it, so overlap during rotation is per-message unambiguous.
_Avoid_: version (overloaded), key instance, rotation slot

**Accept set**:
The generations a consumer will open for a declared logical kid: exactly
those provisioned in its own keystore in the inherited role. Provisioning is
the sole trust act — no separate list can widen or re-aim it.
_Avoid_: allowlist (a config shape this deliberately is not), trust list,
key set

**Activation**:
The producer's explicit, reviewable choice of which provisioned generation
seals new traffic. Staging material never activates it; with several
generations present and no choice made, startup refuses to guess.
_Avoid_: cutover (the fleet event, not the setting), promotion, current key
(as a config term)

**Seal runtime**:
The seal facts one App resolves at startup — its key material, its Activation
and its instruments — which every seal-tagged handle that App declares is bound
to. There is one per App, and another App's startup never changes it.
_Avoid_: sealer, seal config, global seal state

**Redelivery**:
The broker or an operator presenting a message again — a crash before ack, a
dead-letter drain, a shovel, an outbox row driven again. Always legitimate,
and byte-identical to its first delivery; the sealing layer must open it
exactly as it opened the first.
_Avoid_: retry (the producer's word), replay (the hostile case), resend

**Replay**:
An attacker re-injecting a captured message. Byte-identical to a redelivery,
so no cryptography tells them apart: the sealing layer can only make the
message's identity un-forgeable, never reject the second arrival.
_Avoid_: redelivery (the legitimate case), duplicate (the observation), attack
(too broad)

**Duplicate**:
What a consumer observes when the same message identity arrives again, for
whichever reason. Judged once, by the consumer's own idempotency contract —
the ledger — never by the sealing layer.
_Avoid_: replay, redelivery (the causes), repeat

**Dedup key**:
The identity a consumer's ledger records for a message. It is a VALUE, not a
string: it carries which door produced it, and the ledger admits it on that
provenance. The sealed form — composed by the framework from the verified
signing identity and the message's signed unique id — only the framework can
produce, and only for the delivery it hands the handler; every other id becomes
a wire key through the one exported door. Provisioning decides who can mint a
sealed one; a header never can.
_Avoid_: event id (the outbox row's word), message id (the wire field), jti
(the slot, not the composed key), idempotency key (the consumer's business
key)

**Message id**:
The AMQP `message_id` property — a wire field the publisher sets, carried by
producers that follow the standard without being go-bricks. It is the SECOND
source of an unsealed Dedup key, read only when the `x-outbox-event-id` stamp
is absent and validated by the same grammar. Never preferred over the stamp,
and never a source for a sealed Dedup key.
_Avoid_: dedup key (what it can become, not what it is), event id (the outbox
row's word), correlation id (the trace field)

### Observability

**Correlation id**:
The id naming one unit of work: an inbound request, a consumed message or a job run. The
context carries it, every line bound to that context logs it as `correlation_id`, and the
calls and messages the unit makes hand it on when it is well formed, so both ends of a hop
log one value, unless a call or message was given an id of its own. A tenant-sweeping job is
one run, so its tenants share one.
_Avoid_: trace id (the tracing backend's, `trace_id`, although Go names such as
`trace.IDFromContext` spell it that way), request id (one exchange's)

**Request id**:
The id one HTTP exchange carried in its request-id header, logged as `request_id` when it is
well formed: on a server line the id the request was served under, on a client line the id
the peer received. It is the correlation id unless the caller sent another value or had no
well-formed one to hand on.
_Avoid_: correlation id (the unit of work's), trace id (the tracing backend's), message id
(the AMQP property)

**Sink**:
A place a framework-reported value ends up: a log field, a span exception
event, a span status description, an audit event. A value the framework reports
once may reach several sinks, and each sink is judged on its own.
_Avoid_: destination, backend, exporter, output

**Off-platform sink**:
A sink whose retention, access model and export path the operator does not
control — today, span exception events and span status descriptions, which
leave with the tracing exporter. A log field is on-platform: the operator owns
its retention and the sensitive-data filter sees it.
_Avoid_: external, third-party, remote

**Opaque payload**:
Bytes or a string whose structure the sensitive-data filter cannot see into
by field name — a pre-encoded JSON document, a JWK, a PEM block, a response
body logged as one value. Masking one is a matter of parsing it or recognising
its shape, never of naming fields.
_Avoid_: pre-encoded payload (one cause, not the class), raw payload (collides
with `RawMessage` and the raw-SQL doors), blob

**Credential literal**:
A secret embedded in SQL statement text because the DDL grammar takes no bind
parameter for it — PostgreSQL `PASSWORD '<literal>'`, Oracle `IDENTIFIED BY
<token>`. It never reaches `args`, so `database/sqlredact` cuts the statement
at the keyword and drops the rest — never masked by field name.
_Avoid_: inline password, hardcoded secret (a different defect), query literal

**Installed provider**:
The tracer or meter provider a test or the application hands the OTel global
setter, replacing whatever was there. Tests install one to capture spans or
metrics and put the previous provider back when they finish; they never shut
an installed provider down.
_Avoid_: global provider, active provider, current provider, test provider (the
double itself, not its installed role)

**Delegate**:
OTel's process-wide forwarder standing in for tracers and meters obtained
before any provider was installed. It latches onto the first installed
provider in the binary and never rebinds, so restoring a previous provider is
safe while shutting any installed provider down can silence every caller that
still goes through it.
_Avoid_: global tracer, default provider, singleton, noop (the delegate is not
the noop it starts as)

### Query building

**Identifier argument**:
A caller-supplied string that becomes SQL _syntax_ — a table, a column, or an
alias. A method may take one beside a bound value, and then only the value is
placeheld: `f.Eq(column, value)` binds the value and writes the identifier into
the statement. Because it becomes syntax, an identifier argument is safe only
where its door validates it against the grammar of its identifier context
first.
_Avoid_: column name, field, parameter, identifier (unqualified)

**Bare identifier**:
An unquoted identifier segment — no dot, alias, or wildcard — validated against
its vendor's grammar and byte cap wherever it arrives from, whether a builder
door, a migration config field, or a consumer's secret store. It has no door
of its own: `database/identifier.Validate` is the one grammar, and every door
that accepts one composes on it.
_Avoid_: simple identifier, plain name, unqualified column

**Bound value**:
A caller-supplied value that reaches the database as a placeholder and never as
syntax. Naming it apart from an identifier argument is what keeps "this API
parameterizes its values" from being read as "this API is safe" — a method that
does the first for one argument may do neither for the other.
_Avoid_: argument, parameter (on its own), binding

**Identifier context**:
Which grammar an identifier argument is validated against at a given door:
`table` (one optional inline alias), `identifier` (bare or qualified), and
`clause` (plus a bounded direction grammar). The context belongs to the door,
not to the caller, so a door that takes a predicate rather than an identifier
has no identifier context and is a raw-SQL door instead — such a door's call
sites carry the inline `// SECURITY: Manual SQL review completed - <rationale>`
annotation (CLAUDE.md, Security Guidelines). A door whose shape no existing
context describes earns a new one rather than the nearest fit.
_Avoid_: validation mode, identifier type, grammar level

**Renderer**:
The per-vendor module that turns validated identifier arguments and
vendor-divergent expressions into SQL text, chosen once per builder so no door
branches on the vendor itself. Validation happens at the door against an
identifier context; rendering happens behind the renderer's seam. The renderer
also supplies the vendor's segment grammar (ADR-100) — which characters a bare
identifier may carry, `#` being Oracle-only — while the door still decides which
tokens of an argument are identifier positions. The renderer also supplies the
vendor's byte cap (`MaxBytes()`), judged per segment behind the same seam.
_Avoid_: dialect, driver, vendor handler, quoting helper

### Testing

**Tripwire guard**:
A test asserting a pinned measurement to catch one specific structural change
(the alloc guards catching a flat-adapter conversion, ADR-026). Its margin
absorbs environment noise and must stay smaller than the signal it exists to
catch; when the environment shifts — a toolchain bump — the pin is re-measured
and re-pinned, never widened.
_Avoid_: perf test, benchmark assertion, alloc test (as the concept)

### Build

**Language floor**:
The `go` directive: the oldest Go a consumer may build the framework with, and
the language version its code is written to. Raising it is a deliberate hop
for every consumer and carries an ADR; a standard-library behavior change
reaches a consumer through THEIR toolchain, never through ours.
_Avoid_: Go version (unqualified), required Go, minimum Go

**Toolchain pin**:
The `toolchain` directive: the exact Go this module's own CI, contributors and
released binaries build with. Invisible to consumers, so a routine dependency
bump may move it — after the suite is green under the new toolchain, and never
by loosening the test that went red.
_Avoid_: Go version (unqualified), build Go, CI Go
