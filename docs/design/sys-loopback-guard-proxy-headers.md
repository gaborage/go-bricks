# Research: what a proxy-header guard on loopback `/_sys` access actually catches

Status: **research**. The deliverable is this document; it proposes no code. It decides how
much the design may claim for the guard below, and no more.

> Written before [ADR-187](../../wiki/adr_187_loopback_grant_requires_no_relay_marker.md), which
> adopted the guard and also narrowed the scheduler's localhost-only default to exactly
> `127.0.0.1` and `::1`. "Today" and "proposed" below describe v0.74.0.

## Question

The zero-config rule for `/_sys/` operator endpoints grants a request whose address
`IsLoopback()`. Today that is the localhost-only branch of `scheduler/cidr_middleware.go`
(`isLocalhost`), applied to the address `server.ClientIP` returns. A reverse proxy or sidecar on the same host
or pod connects from a loopback address, so relayed outside traffic looks local. The proposed
guard denies a loopback-granted request that carries any of `Forwarded`, `X-Forwarded-For`,
`X-Real-IP`, `X-Forwarded-Host`, `X-Forwarded-Proto` or `Via`. The premise: a relay usually
adds one of these, and a caller cannot remove a header the relay adds after it has read the
request.

The guard is only as good as the last same-host hop. If that hop adds none of the six, it
fails open. A caller who wants in simply sends none of them.

All sources were fetched on 2026-12-11. Source-code citations are pinned to the commit
listed in [Pinned sources](#pinned-sources).

## Bottom line

**The guard catches relayed traffic by default when the last same-host hop is:**

- **Any Envoy HTTP listener**, including the Istio sidecar on HTTP ports. The connection
  manager sets `x-forwarded-proto` whenever it is absent, whatever `use_remote_address` says.
  Route or filter configuration that removes it later was not examined.
- **Caddy** (`X-Forwarded-For`, `-Proto`, `-Host` and `Via`).
- **Traefik** (`X-Forwarded-For`, `X-Real-Ip`, `-Proto`, `-Host`).
- **Go `httputil.ReverseProxy` with a `Director`.** It appends `X-Forwarded-For`.
- **oauth2-proxy and the ngrok edge.** Each adds `X-Forwarded-For`.
- **Tailscale Serve.** It always sets `X-Forwarded-Host`.
- **HAProxy with `option forwardfor`.**

**It depends for Dapr sidecar-to-sidecar invocation.** Dapr adds `X-Forwarded-For`,
`X-Forwarded-Host` and `Forwarded`, and its callee sidecar delivers them as headers. But that
delivery step also drops any header a `Connection` metadata entry nominates, except `dapr-*`
headers (section 10).

**It fails open (no header added, loopback granted) when the last same-host hop is:**

- **nginx `proxy_pass` with no `proxy_set_header`.** By default nginx changes only `Host` and
  `Connection`.
- **HAProxy HTTP mode without `option forwardfor`**, and **HAProxy TCP mode**.
- **Any L4 relay:** nginx `stream`, HAProxy TCP, socat, an NLB-style pass-through. The PROXY
  protocol is not an HTTP header.
- **The Istio sidecar on a port treated as TCP.** That is a port named or `appProtocol`-declared
  `tcp`, or one where protocol sniffing fails. On IPv4 the app sees peer `127.0.0.6`, which is
  loopback, and gets no headers.
- **Go `httputil.ReverseProxy` with a `Rewrite` that does not call `SetXForwarded`.** It
  strips the client's forwarding headers and adds none.

**Upstream-hop headers can rescue a transparent last hop, but only by luck.** An ALB in front
of a default nginx still delivers its own `X-Forwarded-For` and `X-Forwarded-Proto`, because
nginx passes request headers through. That protection belongs to the deployment, not to the
guard.

**The finding most likely to change the design is Istio.** Since 1.10, in the default inbound
mode, the sidecar connects to the app from the source address `127.0.0.6`. Go's `IsLoopback`
accepts it (first octet 127). So without the guard, the bare loopback rule grants **every
IPv4 mesh caller and every gateway-routed request** on the pod. With the guard, HTTP ports
are caught through `x-forwarded-proto`, but TCP and opaque ports still fail open.

## Summary table

"Adds" means the hop writes or appends the header to the request it sends upstream.
"Pass" means it forwards the client's value unchanged. "No" means the hop does not add the
header; a client value still passes through unless the cell says "strips". "None" is used
for L4 hops, which neither see nor add HTTP headers. "Peer" is the TCP peer address the app
sees when this hop is the last one.

| Last hop (default unless noted) | XFF | X-Real-IP | X-Forwarded-Proto / -Host | Via | Forwarded | Peer the app sees | Guard catches? |
| --- | --- | --- | --- | --- | --- | --- | --- |
| nginx `proxy_pass`, no `proxy_set_header` | pass | pass | pass | no | pass | loopback when upstream is `127.0.0.1` | **No** |
| nginx `proxy_pass` + `X-Real-IP $remote_addr` (F5 guide example) | pass | adds | pass | no | pass | loopback | Yes |
| nginx `stream` (L4) | none (L4) | none | none | none | none | loopback | **No** |
| HAProxy HTTP, no `option forwardfor` | pass | pass | pass | unverified | no (`option forwarded` is opt-in) | loopback | **No** |
| HAProxy HTTP + `option forwardfor` | adds (new header at end) | pass | pass | unverified | opt-in | loopback | Yes |
| HAProxy TCP mode / `send-proxy` | none (PROXY protocol is not HTTP) | none | none | none | none | loopback | **No** |
| Envoy HCM, `use_remote_address: false` (default) | pass | pass | XFP **adds if absent**; XFH only on host rewrite + `append_x_forwarded_host` | no (`via` empty) | pass | loopback | Yes (XFP), HTTP listeners only |
| Envoy HCM, `use_remote_address: true` (edge) | adds | pass | XFP overwrites if `xff_num_trusted_hops` is 0 | no | pass | loopback | Yes |
| Istio sidecar inbound, HTTP port (1.10+, IPv4, REDIRECT) | pass | pass | XFP adds if absent | no | pass | **`127.0.0.6`** (loopback) | Yes (XFP) |
| Istio sidecar inbound, TCP/opaque port | none | none | none | none | none | **`127.0.0.6`** (loopback) | **No (fails open)** |
| Istio sidecar, IPv6-only pod | as above | | | | | `::6` (not loopback) | n/a: loopback rule denies |
| Istio sidecar, TPROXY interception | as above | | | | | original client IP | n/a: loopback rule denies |
| Linkerd proxy inbound (2.11+) | no | no | no | no | no (gateway only) | unverified (connects to the pod's original address) | **No** if the peer is loopback |
| Traefik | adds (append) | adds if absent | adds if absent (untrusted client values deleted first) | no | pass | loopback | Yes |
| Caddy `reverse_proxy` | adds (replaces untrusted) | no | adds | **adds** | no | loopback | Yes |
| Go `httputil.ReverseProxy`, `Director` | adds (append) | no | pass | no | pass | loopback | Yes (XFF) |
| Go `httputil.ReverseProxy`, `Rewrite` without `SetXForwarded` | strips | no | strips | no | strips | loopback | **No** |
| AWS ALB (upstream hop only) | adds (append default; `preserve`/`remove` modes) | not documented | XFP adds (+ `X-Forwarded-Port`) | unverified | unverified | ALB node IP | Only if the same-host hop passes headers through |
| AWS NLB (upstream hop only) | none (L4) | none | none | none | none | client or NLB IP | n/a |
| `kubectl port-forward` (containerd) | none | none | none | none | none | loopback (`localhost` in the pod netns) | Granted, as intended |
| `kubectl exec ... curl localhost` | none | none | none | none | none | loopback | Granted, as intended |
| Dapr sidecar (remote invocation) | adds | no | XFH adds | no | adds | loopback (`127.0.0.1` app channel) | Depends (`Connection` nomination, section 10) |
| oauth2-proxy | adds (append) | no | pass | no | pass | loopback | Yes |
| Tailscale Serve | adds | no | XFH adds; XFP only over TLS | no | no | loopback | Yes |
| ngrok (edge, via agent) | adds (append) | no | adds | not documented | not documented | loopback | Yes |
| Cloudflare edge via `cloudflared` | Cloudflare edge adds; Tunnel unverified | no | XFP edge adds | unverified | unverified | loopback | Unverified |

## 1. nginx

**`proxy_pass` (http module).** By default nginx rewrites only two request headers and passes
every other client header through:

- "By default, NGINX modifies two header fields in proxied requests, 'Host' and
  'Connection', and eliminates the header fields whose values are empty strings."
  F5 NGINX admin guide, Passing Request Headers:
  <https://docs.f5.com/nginx/admin-guide/web-server/reverse-proxy/>
- `proxy_set_header` defaults to `Host $proxy_host` and `Connection close`, and
  `proxy_pass_request_headers` defaults to `on`, which "indicates whether the header fields of
  the original request are passed to the proxied server".
  <https://nginx.org/en/docs/http/ngx_http_proxy_module.html>
- So a default nginx adds **none** of the six, and passes through whatever the client sent.
  The guard fires only when the caller volunteers a header.

**Common configuration.** The F5 guide's own example adds `proxy_set_header X-Real-IP
$remote_addr;` (same page). `$proxy_add_x_forwarded_for` is the variable for appending:
"the 'X-Forwarded-For' client request header field with the `$remote_addr` variable
appended to it" (ngx_http_proxy_module page). Neither page calls an `X-Forwarded-For` line
recommended. Whether a given nginx trips the guard depends entirely on its config.

**`stream` (L4).** It proxies TCP, UDP and UNIX-domain sockets, so it cannot add HTTP headers.
`proxy_protocol` defaults to `off`; `on` sends PROXY protocol v1 and `v2` (1.31.4+) sends v2.
<https://nginx.org/en/docs/stream/ngx_stream_proxy_module.html>. **Fails open.**

## 2. HAProxy

Text is the HAProxy Configuration Manual, version 3.6 (development), `doc/configuration.txt`.
Lines are cited at the pinned commit.

- **`option forwardfor` is opt-in.** It must be configured: "Enable insertion of the
  X-Forwarded-For header to requests sent to servers". When enabled, "this header is always
  appended at the end of the existing header list", so a client-supplied XFF stays earlier in
  the list. `if-none` adds the header "only if it is not present", so a client-supplied
  XFF suppresses HAProxy's value but is still present. `except <network>` skips the
  header for matching sources; the manual notes "Most common uses are with private networks
  or 127.0.0.1".
  [configuration.txt#L11359-L11420](https://github.com/haproxy/haproxy/blob/628ed522ef0a5274f974b7463ac4cc2e1e0e87bd/doc/configuration.txt#L11359-L11420)
- **`option forwarded` (RFC 7239) is opt-in**: "Enable insertion of the rfc 7239 forwarded
  header in requests sent to servers".
  [#L11220-L11225](https://github.com/haproxy/haproxy/blob/628ed522ef0a5274f974b7463ac4cc2e1e0e87bd/doc/configuration.txt#L11220-L11225)
- **`Via`.** The manual shows `Via` only as a manual example,
  `http-request add-header Via 1.1\ %[env(HOSTNAME)]`
  ([#L25607-L25608](https://github.com/haproxy/haproxy/blob/628ed522ef0a5274f974b7463ac4cc2e1e0e87bd/doc/configuration.txt#L25607-L25608)).
  No primary statement found that HAProxy adds it by default; see Unverified.
- **TCP mode and the PROXY protocol.** `send-proxy` "enforces use of the PROXY protocol over
  any connection established to this server" and carries layer 3/4 addresses, "whatever the
  upper layer protocol". It is a connection preamble, not an HTTP header, and the app must
  parse it explicitly.
  [#L20973-L20990](https://github.com/haproxy/haproxy/blob/628ed522ef0a5274f974b7463ac4cc2e1e0e87bd/doc/configuration.txt#L20973-L20990)
  TCP mode therefore **fails open**.

## 3. Envoy HTTP connection manager

Envoy is at `1.41.0-dev` (`d5ff5874`); the docs page header reads the same.

- **`use_remote_address`.** "If set to true, the connection manager will use the real remote
  address of the client connection ... If set to false or absent, the connection manager will
  use the x-forwarded-for HTTP header."
  [http_connection_manager.proto#L754-L762](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/api/envoy/extensions/filters/network/http_connection_manager/v3/http_connection_manager.proto#L754-L762)
  The docs say to leave it "`false` (the default) on proxies inside the network".
  [headers.rst#L58-L66](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/docs/root/configuration/http/http_conn_man/headers.rst#L58-L66)
- **When Envoy appends to XFF.** "Envoy appends the downstream connection's address to XFF
  only if `use_remote_address` is `true`, and `skip_xff_append` is `false`. With
  `use_remote_address: false`, Envoy does not change XFF, unless an XFF extension sets its
  own `skip_xff_append` to `false`." The XFF extension with `xff_trusted_cidrs` "always
  appends when the downstream address is not in the trusted CIDRs".
  [headers.rst#L265-L272](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/docs/root/configuration/http/http_conn_man/headers.rst#L265-L272)
  The code matches: `appendXff` runs inside `if (config.useRemoteAddress())` guarded by
  `!config.skipXffAppend()`, or in the detection-extension loop when the extension's result
  does not skip.
  [conn_manager_utility.cc#L161-L214](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/source/common/http/conn_manager_utility.cc#L161-L214)
- **`xff_num_trusted_hops`** is the number of right-hand XFF entries to trust; "The default
  is zero". It changes which address is trusted, not whether Envoy appends.
  [proto#L764-L769](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/api/envoy/extensions/filters/network/http_connection_manager/v3/http_connection_manager.proto#L764-L769)
- **`skip_xff_append`.** "If set, Envoy will not append the remote address to the
  x-forwarded-for HTTP header."
  [proto#L832-L840](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/api/envoy/extensions/filters/network/http_connection_manager/v3/http_connection_manager.proto#L832-L840)
- **The connection manager always leaves `x-forwarded-proto` set.** Later route or filter
  removal was not examined. "If the x-forwarded-proto header is
  not set, set it here". This runs unconditionally after the `use_remote_address` branch.
  [conn_manager_utility.cc#L223-L228](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/source/common/http/conn_manager_utility.cc#L223-L228)
  With `use_remote_address: true` and zero trusted hops, Envoy also overwrites a downstream
  value (L182-L186). This is the header that makes the guard work behind any Envoy.
- **`x-forwarded-host`** changes only when a route rewrites `:authority` and sets
  `append_x_forwarded_host`.
  [headers.rst#L393-L405](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/docs/root/configuration/http/http_conn_man/headers.rst#L393-L405)
- **`Via` is off by default.** "Via header value to append to request and response headers.
  If this is empty, no via header will be appended."
  [proto#L842-L844](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/api/envoy/extensions/filters/network/http_connection_manager/v3/http_connection_manager.proto#L842-L844)
  The code appends only `if (!config.via().empty())`
  ([conn_manager_utility.cc#L301-L302](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/source/common/http/conn_manager_utility.cc#L301-L302)).
- **`Forwarded`.** Neither the headers doc nor `conn_manager_utility.cc` writes it.

## 4. Istio sidecar (inbound)

Istio source is at `30f7c2c1` (master; docs site is 1.32).

**Headers.**

- **Inbound sidecar.** The HCM is built with `useRemoteAddress: false`, so it appends nothing
  to XFF. It sets `ForwardClientCertDetails` from proxy headers.
  [listener_inbound.go#L816-L826](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/listener_inbound.go#L816-L826)
  - The default is `APPEND_FORWARD`
    ([proxy_headers.go#L48-L53](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/util/proxy_headers.go#L48-L53)),
    so mTLS traffic gains `x-forwarded-client-cert`.
  - Because it is Envoy, `x-forwarded-proto` is set if absent (section 3).
  - `via` is not set anywhere in `pilot/pkg/networking/core`.
- **Ingress gateway.** HTTP and HTTPS servers use `useRemoteAddress: true`, and
  `xffNumTrustedHops` defaults to 0 unless `gatewayTopology.numTrustedProxies` is set. So the
  gateway appends XFF and overwrites XFP.
  [gateway.go#L694](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/gateway.go#L694),
  [#L716](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/gateway.go#L716),
  [#L736-L750](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/gateway.go#L736-L750)
  Gateway-routed traffic therefore reaches the app with XFF (passed through by the inbound
  sidecar) and XFP.
- **Direct mesh pod-to-pod.** The caller's outbound sidecar uses
  `useRemoteAddress: features.UseRemoteAddress`, i.e. `PILOT_SIDECAR_USE_REMOTE_ADDRESS`,
  default `false`.
  [listener.go#L795-L798](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/listener.go#L795-L798),
  [features/xds.go#L46-L52](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/features/xds.go#L46-L52)
  So a direct mesh call carries **no XFF**. It does carry `x-forwarded-proto`, set by the
  caller's sidecar or else by the callee's.

**Peer address. This decides whether the loopback rule even applies.**

- **The 1.10 change is confirmed.** Before 1.10, the proxy "binds to the eth0 interface and
  redirects all inbound traffic to the lo interface"; in 1.10, "the proxy no longer redirects
  the traffic to the lo interface, but instead forwards it to the application on eth0". The
  old behavior returns with Istiod `PILOT_ENABLE_INBOUND_PASSTHROUGH=false` or a `Sidecar`
  `defaultEndpoint: 127.0.0.1:<port>`. Istio blog, 2021-04-15:
  <https://istio.io/latest/blog/2021/upcoming-networking-changes/>
  - **1.10 changed the destination, not the source.** The app still sees a loopback peer on
    IPv4 (next bullets).
  - No claim is made here about the source address before 1.10.
- **Default mode.** The mesh setting is `inboundTrafficPolicy.mode`. `PASSTHROUGH = 0` is
  the enum zero value and therefore the default: "inbound traffic will be passed through to
  the destination listening on Pod IP". `LOCALHOST = 1` sends to localhost.
  [istio/api config.proto#L213-L228](https://github.com/istio/api/blob/d3422e9dbb9a57a778f81eab06baa6b5966526c7/mesh/v1alpha1/config.proto#L213-L228)
  In PASSTHROUGH, `bind = ""`
  ([cluster.go#L758-L761](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/cluster.go#L758-L761)).
- **The source address is pinned to `127.0.0.6`.** The inbound cluster gets an
  `UpstreamBindConfig` whose source is the passthrough bind IP whenever the bind is not
  localhost. The code comment explains why: "iptables will redirect our own traffic to
  localhost back to us if we do not use the 'magic' upstream bind config".
  [cluster_builder.go#L763-L772](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/cluster_builder.go#L763-L772)
  The constants are `InboundPassthroughBindIpv4 = "127.0.0.6"` and
  `InboundPassthroughBindIpv6 = "::6"`.
  [listener_address.go#L35-L37](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/listener_address.go#L35-L37)
- **Go's verdict.**
  - `net.IP.IsLoopback` returns `ip4[0] == 127` for IPv4, so `127.0.0.6` **is loopback**.
  - For IPv6 it compares against `::1` only, so `::6` **is not**.
  - [net/ip.go#L128-L133](https://github.com/golang/go/blob/1896f602bb6d92a9b610f8832c104321094c014c/src/net/ip.go#L128-L133)
- **TPROXY mode.** With TPROXY interception the inbound listener adds the `original_src`
  filter, so the app sees the real client address.
  [listener_inbound.go#L544-L545](https://github.com/istio/istio/blob/30f7c2c160c02bbfbdb954c7acc84de260776574/pilot/pkg/networking/core/listener_inbound.go#L544-L545)
- **TCP ports get no HTTP processing.** Istio picks a port's protocol from its name prefix or
  `appProtocol`. `tcp` means an "Opaque TCP data stream", and if sniffing cannot tell, "traffic
  will be treated as plain TCP traffic".
  <https://istio.io/latest/docs/ops/configuration/traffic-management/protocol-selection/>
  (1.32). On such a port no Envoy HCM runs, so no header is added. The peer is still
  `127.0.0.6`, and the guard **fails open**.

## 5. Linkerd proxy (inbound)

linkerd2-proxy is at `5e71a7fb`; the changelog is linkerd2 `CHANGES.md` at `70b9887f`.

**Headers.** The inbound proxy adds `l5d-client-id` on mutually authenticated requests and
strips it otherwise. See
[set_identity_header.rs#L5](https://github.com/linkerd/linkerd2-proxy/blob/5e71a7fb2abb1c87bd0d10ccb11382a39587d949/linkerd/app/inbound/src/http/set_identity_header.rs#L5)
and
[#L80-L87](https://github.com/linkerd/linkerd2-proxy/blob/5e71a7fb2abb1c87bd0d10ccb11382a39587d949/linkerd/app/inbound/src/http/set_identity_header.rs#L80-L87).
The changelog for stable-2.11.0 also records it: "Added a `l5d-client-id` header on
mutually-authenticated inbound requests"
([CHANGES.md#L2539](https://github.com/linkerd/linkerd2/blob/70b9887fa5a7eb82fad2437d5bfc373e8d56b82b/CHANGES.md#L2539)).

A search of the whole proxy source finds no code that writes `X-Forwarded-*`, `X-Real-IP` or
`Via`. `Forwarded` is appended only by the **multicluster gateway** (`by=...;for=...;host=...;proto=https`),
not by the inbound sidecar:
[gateway.rs#L105-L115](https://github.com/linkerd/linkerd2-proxy/blob/5e71a7fb2abb1c87bd0d10ccb11382a39587d949/linkerd/app/gateway/src/http/gateway.rs#L105-L115).
A caller's outbound proxy may add `l5d-dst-canonical` when a ServiceProfile route applies
([profile.rs#L284](https://github.com/linkerd/linkerd2-proxy/blob/5e71a7fb2abb1c87bd0d10ccb11382a39587d949/linkerd/app/outbound/src/http/logical/profile.rs#L284)).

**Destination address.** In edge-21.9.3, shipped in 2.11: "the proxy now targets the original
address instead of a port bound on localhost to protect services that are only bound on
loopback from being exposed to other pods".
[CHANGES.md#L2698-L2701](https://github.com/linkerd/linkerd2/blob/70b9887fa5a7eb82fad2437d5bfc373e8d56b82b/CHANGES.md#L2698-L2701)
The TCP connector does a plain `TcpStream::connect(&addr)` with no explicit bind
([connect.rs#L42](https://github.com/linkerd/linkerd2-proxy/blob/5e71a7fb2abb1c87bd0d10ccb11382a39587d949/linkerd/proxy/transport/src/connect.rs#L42)),
so the source address is the kernel's choice. **Which address the app sees is unverified.**

If it is loopback, the guard **fails open**, because none of the six is added. If it is the
pod IP, the loopback rule already denies.

## 6. Traefik

Traefik docs are v3.8; source is at `6b49c6cc`.

- **Client values are deleted first, then set.** Unless the source is trusted
  (`forwardedHeaders.trustedIPs` or `insecure`), Traefik first deletes every managed
  `X-Forwarded-*` and `X-Real-Ip` header.
  [forwarded_header.go#L123-L137](https://github.com/traefik/traefik/blob/6b49c6ccf77487cdbf05b3ff225d0b0721797d50/pkg/middlewares/forwardedheaders/forwarded_header.go#L123-L137)
  It then sets these when they are absent:
  - `X-Real-Ip` (client IP)
  - `X-Forwarded-Proto`
  - `X-Forwarded-Port`
  - `X-Forwarded-Host`
  - `X-Forwarded-Server` (hostname)
  - [#L146-L198](https://github.com/traefik/traefik/blob/6b49c6ccf77487cdbf05b3ff225d0b0721797d50/pkg/middlewares/forwardedheaders/forwarded_header.go#L146-L198)
- **XFF is appended by the proxy.** Its `Rewrite` appends `X-Forwarded-For` unless
  `notAppendXForwardedFor` is set.
  [proxy.go#L67-L81](https://github.com/traefik/traefik/blob/6b49c6ccf77487cdbf05b3ff225d0b0721797d50/pkg/proxy/httputil/proxy.go#L67-L81)
- **`Forwarded` passes through.** "Traefik does not process the RFC 7239 Forwarded header:
  it passes the header from the client to the backend unchanged, whether the client is
  trusted or not."
  <https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/>
- No code in these files writes `Via`.

## 7. AWS ALB and NLB (upstream hops only)

Neither is on the app's host. They matter only when a same-host hop forwards their headers.

- **ALB `X-Forwarded-For`.** The attribute `routing.http.xff_header_processing.mode` is
  `append` (default), `preserve` or `remove`. In `append`, "the load balancer appends the
  client IP address to the existing header".
- **ALB `X-Forwarded-Proto` and `X-Forwarded-Port`.** The ALB "stores the protocol used
  between the client and the load balancer in the X-Forwarded-Proto request header", and
  `X-Forwarded-Port` carries the listener port. No mode is documented for either.
- Source for both bullets:
  <https://docs.aws.amazon.com/elasticloadbalancing/latest/application/x-forwarded-headers.html>
- **ALB `X-Amzn-Trace-Id`.** The ALB "adds or updates the X-Amzn-Trace-Id header before
  sending the request to the target".
  <https://docs.aws.amazon.com/elasticloadbalancing/latest/application/load-balancer-request-tracing.html>
- **NLB** is L4 and adds no HTTP headers.
  - Client IP preservation is enabled by default for instance targets and disabled for IP
    targets on TCP/TLS.
  - Proxy protocol v2 is a per-target-group attribute (`proxy_protocol_v2.enabled`).
  - With TCP listeners the NLB "does not discard or overwrite any existing data, including
    any incoming proxy protocol headers sent by the client".
  - <https://docs.aws.amazon.com/elasticloadbalancing/latest/network/edit-target-group-attributes.html>

## 8. Caddy `reverse_proxy`

- **Documented defaults.** Caddy "passes through incoming headers—including Host—to the
  backend without modifications, with three exceptions": it "sets or augments the
  X-Forwarded-For header field", "sets the X-Forwarded-Proto header field" and "sets the
  X-Forwarded-Host header field". For these, "by default, the proxy will ignore their values
  from incoming requests, to prevent spoofing" unless `trusted_proxies` matches.
  <https://caddyserver.com/docs/caddyfile/directives/reverse_proxy>
- **The source also appends `Via` on the upstream request**, which the docs paragraph does
  not list.
  - It calls `removeConnectionHeaders` and strips the hop-by-hop set first.
  - Then it calls `addForwardedHeaders`.
  - Then it appends `Via: <major>.<minor> Caddy`.
  - [reverseproxy.go#L1069-L1127](https://github.com/caddyserver/caddy/blob/23ef0d17ecbf79da414e48e2918886d4d1356d34/modules/caddyhttp/reverseproxy/reverseproxy.go#L1069-L1127),
    [#L1140-L1235](https://github.com/caddyserver/caddy/blob/23ef0d17ecbf79da414e48e2918886d4d1356d34/modules/caddyhttp/reverseproxy/reverseproxy.go#L1140-L1235)
- Caddy sets neither `X-Real-IP` nor `Forwarded`. Over a Unix socket from an untrusted
  peer, it deletes the three `X-Forwarded-*` headers and returns early. The `Via` append
  still runs, because it sits outside `addForwardedHeaders`.

## 9. `kubectl port-forward` and `kubectl exec ... curl localhost`

- **port-forward (containerd).** The CRI runtime enters the sandbox network namespace and
  dials `localhost:<port>`: `net.Dial("tcp4", fmt.Sprintf("localhost:%d", port))`, falling back
  to `tcp6`. It then `io.Copy`s bytes in both directions.
  [sandbox_portforward_linux.go#L60-L95](https://github.com/containerd/containerd/blob/3837633fe76b8636a291fa1da9d8a435b9b40a5c/internal/cri/server/sandbox_portforward_linux.go#L60-L95)
  - The app sees a loopback peer and only the headers the operator's own client sent.
  - Only containerd was checked; CRI-O is unverified.
- **exec + curl.** No intermediary exists. The request goes from a process in the pod
  straight to the app over loopback.
- Both are **granted** under the guard as long as the operator's client sends none of the
  six. That is the intended operator path.

## 10. Other same-host relays

- **Dapr sidecar.**
  - On service invocation to another app, `invokeRemote` calls
    `addForwardedHeadersToMetadata`. That adds `X-Forwarded-For` (host address),
    `X-Forwarded-Host` (host name) and an RFC 7239 `Forwarded`
    (`for=...;by=...;host=...`), plus `dapr-caller-app-id` / `dapr-callee-app-id`.
    [direct_messaging.go#L315-L328](https://github.com/dapr/dapr/blob/5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4/pkg/messaging/direct_messaging.go#L315-L328),
    [#L596-L629](https://github.com/dapr/dapr/blob/5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4/pkg/messaging/direct_messaging.go#L596-L629)
  - The default app channel address is `127.0.0.1`
    ([runtime/config.go#L85-L86](https://github.com/dapr/dapr/blob/5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4/pkg/runtime/config.go#L85-L86)).
  - These headers are added only on the remote-invocation path.
  - **Delivery to the app.** The callee's HTTP app channel copies invocation metadata onto the
    app request with `InternalMetadataToHTTPHeader`
    ([http_channel.go#L636](https://github.com/dapr/dapr/blob/5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4/pkg/channel/http/http_channel.go#L636)).
  - **That function also honors `Connection`.** It drops hop-by-hop headers and any header
    named by a `Connection` metadata entry: "daprd sets dapr- headers itself, so a caller
    can't nominate them away".
    [messaging/v1/util.go#L258-L301](https://github.com/dapr/dapr/blob/5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4/pkg/messaging/v1/util.go#L258-L301)
  - **Possible bypass.** If a caller's `Connection` header reaches the metadata, it could
    nominate the Dapr-added `X-Forwarded-For`, `X-Forwarded-Host` and `Forwarded` away. Only
    the `dapr-*` headers would remain. See Unverified.
  - `dapr-caller-app-id` is the robust Dapr marker.
- **oauth2-proxy.**
  - It copies the client's `Forwarded`, `X-Forwarded-Host` and `X-Forwarded-Proto`.
  - It appends the peer to `X-Forwarded-For`.
  - It can add identity headers such as `X-Forwarded-User` and `X-Forwarded-Email`.
  - [pkg/upstream/http.go#L215-L241](https://github.com/oauth2-proxy/oauth2-proxy/blob/b5f2ba9ef4e590d28caa256255647e1d438b49aa/pkg/upstream/http.go#L215-L241)
  - Peer is loopback when it proxies to localhost.
- **Tailscale Serve.**
  - Its proxy `Rewrite` calls `addProxyForwardedHeaders`
    ([serve.go#L1034](https://github.com/tailscale/tailscale/blob/c896e0c27a398694b44843ec2c86ec971307eb63/ipn/ipnlocal/serve.go#L1034)).
  - That function always sets `X-Forwarded-Host`. It sets `X-Forwarded-Proto: https` only
    when the inbound request was TLS. It sets `X-Forwarded-For` to the tailnet source address
    only when the serve context is present.
    [serve.go#L1173-L1180](https://github.com/tailscale/tailscale/blob/c896e0c27a398694b44843ec2c86ec971307eb63/ipn/ipnlocal/serve.go#L1173-L1180)
  - It also sets `Tailscale-User-Login`, `-Name`, `-Profile-Pic` and `Tailscale-Headers-Info`
    ([#L1210-L1213](https://github.com/tailscale/tailscale/blob/c896e0c27a398694b44843ec2c86ec971307eb63/ipn/ipnlocal/serve.go#L1210-L1213)).
- **ngrok.**
  - "ngrok adds headers to each HTTP request with information about the original client IP,
    request scheme, and request `host` header value."
  - `x-forwarded-for` and `x-forwarded-proto` are appended. `x-forwarded-host` keeps the
    client's value or is set from `Host`.
  - Operators can remove them with the Remove Headers traffic-policy action.
  - <https://ngrok.com/docs/gateway/endpoints/http.md> (Upstream headers)
- **Cloudflare (`cloudflared` Tunnel).**
  - "CF-Connecting-IP provides the client IP address connecting to Cloudflare to the origin
    web server."
  - For `X-Forwarded-For`: "Cloudflare will append the IP address of the HTTP proxy
    connecting to Cloudflare to the header."
  - `X-Forwarded-Proto` is documented too.
  - <https://developers.cloudflare.com/fundamentals/reference/http-headers/>
  - The page does not say these reach the origin over a Tunnel. See Unverified.

## 11. Hop-by-hop (`Connection`) header removal

**What RFC 9110 requires.** "Intermediaries MUST parse a received Connection header field
before a message is forwarded and, for each connection-option in this field, remove any
header or trailer field(s) from the message with the same name as the connection-option."
RFC 9110 §7.6.1: <https://www.rfc-editor.org/rfc/rfc9110#section-7.6.1>. The RFC sets no
exemption for `X-Forwarded-For`, `Via` or `Forwarded`, so a client can nominate them.

**The primary research.** Nathan Davison, "Abusing HTTP hop-by-hop request headers",
2019-10-31: <https://nathandavison.com/blog/abusing-http-hop-by-hop-request-headers>.

- It shows XFF removal: "by instructing proxies that this header is hop-by-hop, we may end
  up removing this header from the request".
- Its worked example is CloudFoundry gorouter. With XFF stripped upstream, gorouter sets XFF
  to the previous device's address, "effectively cleaning the header of the IP address of the
  original requestor". The strip happens **before** gorouter adds its own value.
- It reports that "HAProxy appears to pass the Connection header through untouched, as does
  Nginx when acting as a proxy", that Apache HTTPD does not forward the list, and that
  Varnish rejects nominations of headers such as `X-Forwarded-For` with a 400.

**Advisories.**

- **Apache httpd CVE-2022-31813** (low, ≤ 2.4.53, fixed 2.4.54): "mod_proxy X-Forwarded-For
  dropped by hop-by-hop mechanism ... may not send the X-Forwarded-* headers to the origin
  server based on client side Connection header hop-by-hop mechanism. This may be used to
  bypass IP based authentication on the origin server/application."
  <https://httpd.apache.org/security/vulnerabilities_24.html>
- **Traefik CVE-2024-45410 / GHSA-62c8-mh53-4cqv** (≤ v2.11.8 and ≤ v3.1.2; fixed in v2.11.9
  and v3.1.3; v1 unpatched): "By setting the following connection header, the
  X-Forwarded-Host header can, for example, be removed: `Connection: close,
  X-Forwarded-Host`".
  <https://github.com/traefik/traefik/security/advisories/GHSA-62c8-mh53-4cqv>

**What matters for the guard.** A bypass must remove **every** header the last same-host hop
adds. A header the hop writes *after* honoring `Connection` survives. Per proxy:

| Proxy | Honors `Connection` nominations? | Its own headers added after the strip? |
| --- | --- | --- |
| Envoy (HTTP/1) | Yes. Nominating `x-forwarded-for`, `x-forwarded-host` or `x-forwarded-proto` **rejects the request with 400**; the code comment cites the Davison post. Other nominations are removed. ([utility.cc#L932-L1003](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/source/common/http/utility.cc#L932-L1003), called from the codec at [codec_impl.cc#L1216-L1226](https://github.com/envoyproxy/envoy/blob/d5ff587475e72010d17945cccffc3ab3f80aa576/source/common/http/http1/codec_impl.cc#L1216-L1226)) | Yes: the codec runs before the HCM sets `x-forwarded-proto` |
| Go `httputil.ReverseProxy`, `Director` | Yes, after `Director` returns. The Go docs warn: "Hop-by-hop headers are removed from the request after Director returns, which can remove headers added by Director." ([reverseproxy.go#L206-L212](https://github.com/golang/go/blob/1896f602bb6d92a9b610f8832c104321094c014c/src/net/http/httputil/reverseproxy.go#L206-L212), [#L505](https://github.com/golang/go/blob/1896f602bb6d92a9b610f8832c104321094c014c/src/net/http/httputil/reverseproxy.go#L505)) | The default XFF append runs after the strip ([#L549-L563](https://github.com/golang/go/blob/1896f602bb6d92a9b610f8832c104321094c014c/src/net/http/httputil/reverseproxy.go#L549-L563)), so XFF survives. A header a `Director` sets itself (for example `X-Real-IP`) can be stripped by the client. |
| Go `httputil.ReverseProxy`, `Rewrite` | Yes, before `Rewrite` ("Hop-by-hop headers are removed from this request before Rewrite is called", [#L40-L42](https://github.com/golang/go/blob/1896f602bb6d92a9b610f8832c104321094c014c/src/net/http/httputil/reverseproxy.go#L40-L42)) | Yes, anything `Rewrite` adds survives |
| Caddy | Yes (`removeConnectionHeaders`) | Yes: XFF/XFP/XFH and `Via` are added after |
| Traefik ≥ v2.11.9 / v3.1.3 | Yes, but managed X-headers cannot be nominated ("Connection header cannot dictate to remove X- headers managed by Traefik", [forwarded_header.go#L211-L216](https://github.com/traefik/traefik/blob/6b49c6ccf77487cdbf05b3ff225d0b0721797d50/pkg/middlewares/forwardedheaders/forwarded_header.go#L211-L216)) | Yes |
| Traefik < v2.11.9 / v3.1.3 | Yes, including its own `X-Forwarded-*` (CVE-2024-45410) | `X-Forwarded-Host` could be removed. XFF is still appended later by the proxy `Rewrite`. |
| Apache httpd ≤ 2.4.53 | Yes, including `X-Forwarded-*` (CVE-2022-31813) | No; fixed in 2.4.54 |
| nginx | Not documented. By default it replaces `Connection` with `close`. | Unverified; Davison's 2019 observation conflicts with the documented default |
| HAProxy | Not documented in the manual | Unverified; Davison 2019 says it forwards the list |

So against current Envoy, Caddy, Traefik and Go-`Rewrite` proxies, a client cannot use
`Connection` to erase what the last hop adds. The realistic exposure is older Traefik or
Apache, and hand-written Go `Director` proxies whose only marker is a header the `Director`
sets.

## 12. What the RFCs require for `Via` and `Forwarded`, and how far products comply

**RFC 9110 §7.6.3 (`Via`).** "A proxy MUST send an appropriate Via header field, as
described below, in each message that it forwards. An HTTP-to-HTTP gateway MUST send an
appropriate Via header field in each inbound request message". RFC 9110 §3.7 defines a
"gateway" as "(a.k.a. 'reverse proxy')". So **every reverse proxy in this document is
required to add `Via`**. <https://www.rfc-editor.org/rfc/rfc9110#section-7.6.3>

Default compliance found:

- **Caddy: complies.**
- **Envoy: does not** (`via` empty by default), so neither does Istio.
- **nginx: does not.** The F5 guide says it modifies only `Host` and `Connection`.
- **Traefik and Go `httputil`: do not** (no `Via` write in the code reviewed).
- **HAProxy:** not documented; see Unverified.
- **ALB and Cloudflare:** their header pages do not mention `Via`; see Unverified.

**`Via` alone is therefore a weak signal.**

**RFC 7239 (`Forwarded`).** It is "an OPTIONAL header field", and "this header field should
be turned off by default". "A proxy MAY remove all 'Forwarded' header fields from a request."
<https://www.rfc-editor.org/rfc/rfc7239#section-4> (also §8.2: default configuration
"SHOULD contain obfuscated identifiers").

Of the products here, only these add it:

- **Dapr** (remote invocation)
- **HAProxy** (`option forwarded`, opt-in)
- **The Linkerd multicluster gateway**

Traefik and oauth2-proxy pass a client's `Forwarded` through unchanged, while Go `Rewrite`
proxies strip it.

## Vendor-specific markers (candidates to widen the list)

Headers a relay adds that are not among the six. Each is evidence of a relay only for the
product that writes it.

| Header | Written by | Source |
| --- | --- | --- |
| `X-Forwarded-Port` | ALB; Traefik; Envoy when `append_x_forwarded_port` | ALB headers page; `forwarded_header.go#L175-L177`; `headers.rst#L382-L390` |
| `X-Forwarded-Server` | Traefik | `forwarded_header.go#L195-L197` |
| `X-Forwarded-Client-Cert` | Envoy/Istio inbound on mTLS (`APPEND_FORWARD` default); Istio gateway (`SANITIZE_SET`) | `proxy_headers.go#L52`; `gateway.go#L739` |
| `X-Request-Id` | Envoy (generated when absent; replaced on edge requests) | `headers.rst#L544-L552` |
| `X-Envoy-Internal`, `X-Envoy-External-Address` | Envoy (internal / edge requests) | `headers.rst` §x-envoy-internal, §x-envoy-external-address |
| `X-Envoy-Attempt-Count` | Envoy route when `include_request_attempt_count`; Istio enables it by default | `proxy_headers.go#L53` (`IncludeRequestAttemptCount: true`) |
| `X-Amzn-Trace-Id` | AWS ALB (adds or updates) | ALB request-tracing page |
| `l5d-client-id` | Linkerd inbound (mTLS only) | `set_identity_header.rs#L5` |
| `l5d-dst-canonical` | Linkerd outbound (ServiceProfile route) | `profile.rs#L284` |
| `CF-Connecting-IP`, `CF-Ray` | Cloudflare edge | Cloudflare HTTP headers page |
| `Tailscale-User-Login`, `Tailscale-User-Name`, `Tailscale-User-Profile-Pic`, `Tailscale-Headers-Info` | Tailscale Serve | `serve.go#L1210-L1213` |
| `dapr-caller-app-id`, `dapr-callee-app-id` | Dapr remote invocation | `direct_messaging.go` |
| `X-Forwarded-User`, `X-Forwarded-Email` | oauth2-proxy (when user headers are passed) | `pkg/upstream/http.go#L35-L38` |

Every one of these is client-writable on a direct loopback connection. Like the six, each is
a relay marker only when the relay writes it *after* reading the client's request.

## Unverified

These items were not confirmed from a primary source. The design must not rely on them.

- **HAProxy `Via`.** Whether HAProxy adds `Via` by default. The manual shows only a manual
  `add-header` example.
- **HAProxy and nginx with `Connection` nominations.** Whether either honors arbitrary
  `Connection` nominations, in current versions. The only evidence is Davison 2019. For
  nginx it conflicts with the documented `Connection: close` default.
- **The peer address Linkerd 2.11+ uses** to connect to the app (pod IP or loopback). The
  connector has no explicit bind; the kernel chooses.
- **The peer address under Istio `LOCALHOST` mode** or a `Sidecar` `defaultEndpoint:
  127.0.0.1`. There is no `UpstreamBindConfig` in that case, so the kernel chooses. A
  loopback peer is expected but not confirmed.
- **Istio ambient mode (ztunnel / waypoint).** Neither headers nor peer address was
  researched.
- **ALB `Via` and `Forwarded`.** Whether ALB adds either; the docs are silent. Also whether
  ALB sets `X-Real-IP`.
- **Cloudflare Tunnel.** Whether `cloudflared` traffic carries `CF-Connecting-IP`,
  `X-Forwarded-For` and `X-Forwarded-Proto` to the origin. Also whether Cloudflare adds `Via`.
- **Dapr and `Connection`.** Whether a caller's `Connection` request header is carried into
  invocation metadata. If it is, the caller can nominate Dapr's forwarding headers away at
  delivery.
- **CRI-O port-forward.** Only containerd's dial target was checked.
- **Caddy release.** Which Caddy release first appended `Via` to upstream requests. Only
  current source was checked.
- **AWS sentence wording.** The ALB, NLB and ALB request-tracing quotes come from fetched
  page text and were not re-grepped from raw HTML. Every other quoted page sentence was
  re-checked against a raw download:
  - nginx.org (both modules) and the F5 guide
  - Istio blog and Istio protocol selection
  - Traefik entrypoints and the Traefik advisory
  - Caddy, ngrok, Cloudflare
  - Davison, Apache httpd, the RFCs

## Pinned sources

| Repository | Commit (HEAD on 2026-12-11) |
| --- | --- |
| envoyproxy/envoy | `d5ff587475e72010d17945cccffc3ab3f80aa576` |
| istio/istio | `30f7c2c160c02bbfbdb954c7acc84de260776574` |
| istio/api | `d3422e9dbb9a57a778f81eab06baa6b5966526c7` |
| linkerd/linkerd2-proxy | `5e71a7fb2abb1c87bd0d10ccb11382a39587d949` |
| linkerd/linkerd2 | `70b9887fa5a7eb82fad2437d5bfc373e8d56b82b` |
| traefik/traefik | `6b49c6ccf77487cdbf05b3ff225d0b0721797d50` |
| caddyserver/caddy | `23ef0d17ecbf79da414e48e2918886d4d1356d34` |
| golang/go | `1896f602bb6d92a9b610f8832c104321094c014c` |
| containerd/containerd | `3837633fe76b8636a291fa1da9d8a435b9b40a5c` |
| dapr/dapr | `5d28ef822fca8c2d104d0ee33d8b64c0c4c47bb4` |
| tailscale/tailscale | `c896e0c27a398694b44843ec2c86ec971307eb63` |
| oauth2-proxy/oauth2-proxy | `b5f2ba9ef4e590d28caa256255647e1d438b49aa` |
| haproxy/haproxy | `628ed522ef0a5274f974b7463ac4cc2e1e0e87bd` (manual 3.6-dev) |
