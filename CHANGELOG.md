# Changelog

## [0.78.0](https://github.com/gaborage/go-bricks/compare/v0.77.0...v0.78.0) (2027-01-01)


### ⚠ BREAKING CHANGES

* **testing:** remove test helpers nothing uses ([#2672](https://github.com/gaborage/go-bricks/issues/2672))
* **config:** honor query.slow.enabled and retire two keys nothing read ([#2671](https://github.com/gaborage/go-bricks/issues/2671))
* **server:** read the jose tag inside a Result payload ([#2663](https://github.com/gaborage/go-bricks/issues/2663))

### Fixed

* **cache:** bracket IPv6 hosts in Redis and quiesce addresses ([#2666](https://github.com/gaborage/go-bricks/issues/2666)) ([dbd64d5](https://github.com/gaborage/go-bricks/commit/dbd64d54b52a5d9fbf939aa073d6297863c71706))
* **config:** honor query.slow.enabled and retire two keys nothing read ([#2671](https://github.com/gaborage/go-bricks/issues/2671)) ([ca26fb2](https://github.com/gaborage/go-bricks/commit/ca26fb234363ba866ea931765866e183db0644cf))
* **deps:** update aws-sdk-go-v2 monorepo ([#2625](https://github.com/gaborage/go-bricks/issues/2625)) ([c1dbc82](https://github.com/gaborage/go-bricks/commit/c1dbc82b5cab293e5de5754a57dd4dfb453d6ca6))
* **deps:** update aws-sdk-go-v2 monorepo ([#2667](https://github.com/gaborage/go-bricks/issues/2667)) ([15a4f66](https://github.com/gaborage/go-bricks/commit/15a4f66b052390a18f34d35383dfe716863091d2))
* **messaging:** wait for the next channel before a publish retry ([#2662](https://github.com/gaborage/go-bricks/issues/2662)) ([3e97325](https://github.com/gaborage/go-bricks/commit/3e97325c8fbccd41554818ebaf0a2c479e2c90cc))
* **migration:** write role passwords with a backslash as E'' constants ([#2668](https://github.com/gaborage/go-bricks/issues/2668)) ([97394b0](https://github.com/gaborage/go-bricks/commit/97394b0a6a320066aedbab918057bf15475717cf))
* **server:** read the jose tag inside a Result payload ([#2663](https://github.com/gaborage/go-bricks/issues/2663)) ([df8f0ca](https://github.com/gaborage/go-bricks/commit/df8f0cac8ce19807b5bdbe63af45e26e5fd561ea))


### Changed

* **testing:** remove test helpers nothing uses ([#2672](https://github.com/gaborage/go-bricks/issues/2672)) ([095b999](https://github.com/gaborage/go-bricks/commit/095b9996b22c40501ea63b7f0b86fdcb8c1bd7f7))

## [0.77.0](https://github.com/gaborage/go-bricks/compare/v0.76.0...v0.77.0) (2026-12-29)


### ⚠ BREAKING CHANGES

* **database:** refuse a blank raw condition ([#2636](https://github.com/gaborage/go-bricks/issues/2636))
* **migration:** refuse a tenant with a connection string in a fleet run ([#2628](https://github.com/gaborage/go-bricks/issues/2628))
* **app:** refuse a write to the shared deps in every startup phase ([#2633](https://github.com/gaborage/go-bricks/issues/2633))
* **app:** refuse a module Init that writes to the shared deps ([#2632](https://github.com/gaborage/go-bricks/issues/2632))
* **config:** refuse typed PostgreSQL fields while PGSERVICE is set ([#2627](https://github.com/gaborage/go-bricks/issues/2627))

### Added

* **config:** fingerprint each config section ([#2630](https://github.com/gaborage/go-bricks/issues/2630)) ([e49d2a1](https://github.com/gaborage/go-bricks/commit/e49d2a1ec642fba3c533b7882671da95b23ba117))
* **server:** let a framework package take a connection over ([#2619](https://github.com/gaborage/go-bricks/issues/2619)) ([207a353](https://github.com/gaborage/go-bricks/commit/207a353392f8fd62686112419d7161263f46ccae))
* **websocket:** serve WebSocket routes to native clients ([#2620](https://github.com/gaborage/go-bricks/issues/2620)) ([1dbb8f0](https://github.com/gaborage/go-bricks/commit/1dbb8f0e010da1e22d262eba29764a922e691cff))


### Fixed

* **app:** refuse a module Init that writes to the shared deps ([#2632](https://github.com/gaborage/go-bricks/issues/2632)) ([c9d07de](https://github.com/gaborage/go-bricks/commit/c9d07de76c9d79fbd67cc0391fb9727dc94d153d))
* **app:** refuse a write to the shared deps in every startup phase ([#2633](https://github.com/gaborage/go-bricks/issues/2633)) ([11eb78d](https://github.com/gaborage/go-bricks/commit/11eb78d219c8a2f203c65d4f99e180cd27685262))
* **config:** refuse typed PostgreSQL fields while PGSERVICE is set ([#2627](https://github.com/gaborage/go-bricks/issues/2627)) ([8ec8fc6](https://github.com/gaborage/go-bricks/commit/8ec8fc608560e9b311fac1c590bbbbfbb92034c2))
* **database:** refuse a blank raw condition ([#2636](https://github.com/gaborage/go-bricks/issues/2636)) ([b728bbf](https://github.com/gaborage/go-bricks/commit/b728bbf8cbeec3050c31c83c2127940b89590bce))
* **deps:** update module github.com/jackc/pgx/v5 to v5.14.1 ([#2618](https://github.com/gaborage/go-bricks/issues/2618)) ([35713fa](https://github.com/gaborage/go-bricks/commit/35713fa7d75ebb907d0efef739c7feacd1491cb0))
* **messaging:** declare startup topology in name order ([#2638](https://github.com/gaborage/go-bricks/issues/2638)) ([0eb2424](https://github.com/gaborage/go-bricks/commit/0eb24245998bfa9cd8745cfed771c3df11827f38))
* **messaging:** hold a consumer stop for keys set up after it ([#2637](https://github.com/gaborage/go-bricks/issues/2637)) ([f5208a4](https://github.com/gaborage/go-bricks/commit/f5208a4860c7687a41d69d1c9124ec1614419875))
* **messaging:** leave topology repair halted when a start fails ([#2626](https://github.com/gaborage/go-bricks/issues/2626)) ([91a5307](https://github.com/gaborage/go-bricks/commit/91a53077f370c11b7f26dac3e56fab06e6e9c8e9))
* **migration:** refuse a tenant with a connection string in a fleet run ([#2628](https://github.com/gaborage/go-bricks/issues/2628)) ([e222867](https://github.com/gaborage/go-bricks/commit/e222867a87912f2ab1fc1ff8937109d3ae7bca17))
* **server:** seal every response a verified JOSE peer gets ([#2634](https://github.com/gaborage/go-bricks/issues/2634)) ([f8a9989](https://github.com/gaborage/go-bricks/commit/f8a9989fa7509b9f7da02f4742532c008f51b3a0))


### Changed

* clear the open SonarCloud code smells ([#2653](https://github.com/gaborage/go-bricks/issues/2653)) ([4b7c274](https://github.com/gaborage/go-bricks/commit/4b7c27488bee6b8714dfa9e81a499ce6caacc505))
* **messaging:** let repair drive a pooled publisher's channels ([#2650](https://github.com/gaborage/go-bricks/issues/2650)) ([c7e9148](https://github.com/gaborage/go-bricks/commit/c7e91480bc62abb6413d3fe830ba17a705b86119))
* **messaging:** move topology repair out of the registry ([#2649](https://github.com/gaborage/go-bricks/issues/2649)) ([da4790e](https://github.com/gaborage/go-bricks/commit/da4790e89d1a72def4d6fb86e44bfa20945cef75))
* **messaging:** record the topology steps once ([#2648](https://github.com/gaborage/go-bricks/issues/2648)) ([961e3d0](https://github.com/gaborage/go-bricks/commit/961e3d028203de249083daccf6b51f1dc730c307))
* **server:** give enveloped and raw routes one response writer ([#2655](https://github.com/gaborage/go-bricks/issues/2655)) ([991c1f7](https://github.com/gaborage/go-bricks/commit/991c1f7748f967862cd94e9d83a257bca0bd176a))
* **server:** move JOSE routes onto the shared response writer ([#2656](https://github.com/gaborage/go-bricks/issues/2656)) ([781ecf1](https://github.com/gaborage/go-bricks/commit/781ecf16ffb789a2bd71b0eb5d93b520fbeee2ab))

## [0.76.0](https://github.com/gaborage/go-bricks/compare/v0.75.0...v0.76.0) (2026-12-24)


### ⚠ BREAKING CHANGES

* **database:** refuse a nil predicate at every builder door ([#2601](https://github.com/gaborage/go-bricks/issues/2601))
* **database:** bind a nested Sqlizer operand as its filter does ([#2598](https://github.com/gaborage/go-bricks/issues/2598))
* **messaging:** back off before re-opening a short-lived channel ([#2606](https://github.com/gaborage/go-bricks/issues/2606))
* **messaging:** stop one key's consumer setup blocking the others ([#2604](https://github.com/gaborage/go-bricks/issues/2604))
* **messaging:** start a long-lived consumer from a root of its own
* **database:** let BuildUpsert target a partial unique index ([#2570](https://github.com/gaborage/go-bricks/issues/2570))
* **outbox:** derive a keyed event's id from OutboxEvent.DedupKey ([#2561](https://github.com/gaborage/go-bricks/issues/2561))

### Added

* **database:** add the upsert option type and its sentinels ([#2569](https://github.com/gaborage/go-bricks/issues/2569)) ([b064043](https://github.com/gaborage/go-bricks/commit/b064043be40b3ad0c28e209611bfb15703e2ea71))
* **database:** let BuildUpsert target a partial unique index ([#2570](https://github.com/gaborage/go-bricks/issues/2570)) ([6d584b7](https://github.com/gaborage/go-bricks/commit/6d584b791d53fc4e73d40d642396580827c26083))
* **outbox:** derive a keyed event's id from OutboxEvent.DedupKey ([#2561](https://github.com/gaborage/go-bricks/issues/2561)) ([fec5acb](https://github.com/gaborage/go-bricks/commit/fec5acbc9438b80e137150208e8a44d9d1c56a57))
* **outbox:** give the stores an insert that skips a duplicate id ([#2560](https://github.com/gaborage/go-bricks/issues/2560)) ([c7ca4fd](https://github.com/gaborage/go-bricks/commit/c7ca4fdb0bc60429706178b5d2978153c1651e20))


### Fixed

* **app:** warn at startup when a tenant database logs query parameters ([#2555](https://github.com/gaborage/go-bricks/issues/2555)) ([219ebd8](https://github.com/gaborage/go-bricks/commit/219ebd84737f7d866ff9462ea5603f8215c1db85))
* **database:** bind a nested Sqlizer operand as its filter does ([#2598](https://github.com/gaborage/go-bricks/issues/2598)) ([39ef84c](https://github.com/gaborage/go-bricks/commit/39ef84c7dd62e7f4c7f444bac37247f359f4b22f))
* **database:** rebind database and cache meters on provider swap ([#2565](https://github.com/gaborage/go-bricks/issues/2565)) ([ddf4e61](https://github.com/gaborage/go-bricks/commit/ddf4e6165a4b0cdcb827025316f90fe52a75829a))
* **database:** refuse a nil predicate at every builder door ([#2601](https://github.com/gaborage/go-bricks/issues/2601)) ([1f2ffc4](https://github.com/gaborage/go-bricks/commit/1f2ffc42e9def1142a66f98788e6390099524ec7))
* **database:** refuse a typed-nil conflict predicate in the options ([#2585](https://github.com/gaborage/go-bricks/issues/2585)) ([26d1701](https://github.com/gaborage/go-bricks/commit/26d17012201a0a9e7db8c276afc10cd70e04f569))
* **deps:** update aws-sdk-go-v2 monorepo ([#2595](https://github.com/gaborage/go-bricks/issues/2595)) ([9aca481](https://github.com/gaborage/go-bricks/commit/9aca48164f742748f6722c79903edb2147206eae))
* **deps:** update module github.com/go-viper/mapstructure/v2 to v2.6.0 ([#2553](https://github.com/gaborage/go-bricks/issues/2553)) ([69ab26a](https://github.com/gaborage/go-bricks/commit/69ab26a19a6e40f3bc8da01f01b28d2a914868c3))
* **deps:** update module github.com/labstack/echo/v5 to v5.5.0 ([#2516](https://github.com/gaborage/go-bricks/issues/2516)) ([d29d07d](https://github.com/gaborage/go-bricks/commit/d29d07de8e89b1bde04c5f950e5a4cd55af4ba46))
* **httpclient:** bind the client's log lines to the request context ([#2586](https://github.com/gaborage/go-bricks/issues/2586)) ([0cbfaca](https://github.com/gaborage/go-bricks/commit/0cbfaca0a7941daf3556c08fc286e63c91a6ecd0))
* **httpclient:** mint one trace header id per call ([#2584](https://github.com/gaborage/go-bricks/issues/2584)) ([9110c8f](https://github.com/gaborage/go-bricks/commit/9110c8f4ff258acfa8f912295b892ad9de13b7c0))
* **httpclient:** rebind meter and client tracer on provider swap ([#2567](https://github.com/gaborage/go-bricks/issues/2567)) ([99a19a1](https://github.com/gaborage/go-bricks/commit/99a19a1bfef0bdd3c10d84860f59918d4393f299))
* **httpclient:** validate the outbound X-Request-ID before sending it ([#2558](https://github.com/gaborage/go-bricks/issues/2558)) ([2a5668b](https://github.com/gaborage/go-bricks/commit/2a5668bead450559ebd01cfc7bab0a896fd9c21e))
* **messaging:** back off before re-opening a short-lived channel ([#2606](https://github.com/gaborage/go-bricks/issues/2606)) ([dc2369a](https://github.com/gaborage/go-bricks/commit/dc2369a034e59123047e52561a198d57e9b3c03e))
* **messaging:** declare owned topology first in a redeclare pass ([#2607](https://github.com/gaborage/go-bricks/issues/2607)) ([04a6713](https://github.com/gaborage/go-bricks/commit/04a67132d8fb804d41db87e377ec5c70797790d4))
* **messaging:** hand typed and sealed door refusals to the refusal handler ([#2592](https://github.com/gaborage/go-bricks/issues/2592)) ([56b17d0](https://github.com/gaborage/go-bricks/commit/56b17d09222c4eb31e4ea750533dbe7616a716d4))
* **messaging:** let a consumer settle a delivery refused for its tenant stamp ([#2588](https://github.com/gaborage/go-bricks/issues/2588)) ([6d9da0c](https://github.com/gaborage/go-bricks/commit/6d9da0c44620bdb5591da0a42f8caff7f66195f8))
* **messaging:** rebind meter and receive tracer on provider swap ([#2566](https://github.com/gaborage/go-bricks/issues/2566)) ([ea052c9](https://github.com/gaborage/go-bricks/commit/ea052c9ede04875beb78bc77e81c8903c4f1b7f0))
* **messaging:** run a refusal handler with no tenant, whoever started it ([#2589](https://github.com/gaborage/go-bricks/issues/2589)) ([4fa6955](https://github.com/gaborage/go-bricks/commit/4fa6955eefd08ab7584a4ff4764c93db1bdd6493))
* **messaging:** start a long-lived consumer from a root of its own ([d3a0f39](https://github.com/gaborage/go-bricks/commit/d3a0f391113e99cfffdf140bfbd6a63fbda2e0c9))
* **messaging:** stop one key's consumer setup blocking the others ([#2604](https://github.com/gaborage/go-bricks/issues/2604)) ([0f615c1](https://github.com/gaborage/go-bricks/commit/0f615c1a857ed8a6508ba87071f2ef47fb492ea6))
* **observability:** add a binding that follows the installed provider ([#2564](https://github.com/gaborage/go-bricks/issues/2564)) ([2f91652](https://github.com/gaborage/go-bricks/commit/2f9165297207b0e119eac8f39bb16fa99e5b07f2))
* **observability:** cancel in-flight flushes when Shutdown starts ([#2559](https://github.com/gaborage/go-bricks/issues/2559)) ([5d2d1ef](https://github.com/gaborage/go-bricks/commit/5d2d1ef3fee89856c9840162b7ab2143fc76318d))
* **scheduler:** store the run's correlation id in the job context ([#2556](https://github.com/gaborage/go-bricks/issues/2556)) ([e6dbbee](https://github.com/gaborage/go-bricks/commit/e6dbbeedb6da7733f73fa8cd73a91f1d4b7d9b2d))


### Changed

* **database:** share one body across the four JOIN doors ([#2599](https://github.com/gaborage/go-bricks/issues/2599)) ([bbc19c2](https://github.com/gaborage/go-bricks/commit/bbc19c206736a615b4a5dbc391aa5c3250a1a6fa))
* **messaging:** drop the registry's own cancelable sleep ([#2605](https://github.com/gaborage/go-bricks/issues/2605)) ([a6f2957](https://github.com/gaborage/go-bricks/commit/a6f29576935ff023b9779b1a07cb55d673b1bbe4))
* **messaging:** yield the port's channel from the connection ([#2597](https://github.com/gaborage/go-bricks/issues/2597)) ([efc4a77](https://github.com/gaborage/go-bricks/commit/efc4a77bb6f90d221de62ca93d15ccde0cc260fe))
* **trace:** validate request ids with a byte loop, not a regexp ([#2554](https://github.com/gaborage/go-bricks/issues/2554)) ([573fc31](https://github.com/gaborage/go-bricks/commit/573fc31e4ad5792b87e1a51503ca79d016e07841))

## [0.75.0](https://github.com/gaborage/go-bricks/compare/v0.74.0...v0.75.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* **messaging:** write one action record per consumed message ([#2534](https://github.com/gaborage/go-bricks/issues/2534))
* **httpclient:** render outbound URLs as scheme and host in logs and spans
* **httpclient:** name the request's own host in transport errors
* **httpclient:** withhold peer text in body-read errors, drop the derived Referer
* **trace:** keep the request's id on published messages ([#2526](https://github.com/gaborage/go-bricks/issues/2526))
* **server:** serve /_sys on an opt-in loopback listener ([#2521](https://github.com/gaborage/go-bricks/issues/2521))
* **scheduler:** admit only localhost on /_sys/job by default
* **jose:** refuse non-canonical base64url in compact pre-checks ([#2510](https://github.com/gaborage/go-bricks/issues/2510))
* **server:** refuse a JOSE policy a route option planted ([#2507](https://github.com/gaborage/go-bricks/issues/2507))
* **migration:** refuse an unsupported tenant database type ([#2508](https://github.com/gaborage/go-bricks/issues/2508))
* **server:** refuse to start on an unbuildable tenant resolver ([#2512](https://github.com/gaborage/go-bricks/issues/2512))
* **observability:** fail startup on a config Validate rejects ([#2497](https://github.com/gaborage/go-bricks/issues/2497))
* **observability:** bound the observability shutdown by its own key ([#2496](https://github.com/gaborage/go-bricks/issues/2496))
* **observability:** bound OTLP/gRPC exports by export.timeout ([#2485](https://github.com/gaborage/go-bricks/issues/2485))
* **observability:** land opentelemetry-go v1.48.0 ([#2478](https://github.com/gaborage/go-bricks/issues/2478))
* **outbox:** refuse a table name outside the store vendor's charset ([#2452](https://github.com/gaborage/go-bricks/issues/2452))

### Added

* **app:** wire the app to the internal sys listener ([#2520](https://github.com/gaborage/go-bricks/issues/2520)) ([7ec3101](https://github.com/gaborage/go-bricks/commit/7ec310134a2dc7610ddcddbb41b9d7184d56bb2d))
* **config:** add ValidateResolver for unvalidated resolver configs ([#2511](https://github.com/gaborage/go-bricks/issues/2511)) ([ea6c457](https://github.com/gaborage/go-bricks/commit/ea6c4570f192a825bd38d7279bc2124aff8cb21f))
* **logger:** add correlation and action ids to context log lines ([#2528](https://github.com/gaborage/go-bricks/issues/2528)) ([085e896](https://github.com/gaborage/go-bricks/commit/085e89642bb0d6c87fef1db0c35ecb719686501a))
* **messaging:** write one action record per consumed message ([#2534](https://github.com/gaborage/go-bricks/issues/2534)) ([d5df7ef](https://github.com/gaborage/go-bricks/commit/d5df7ef6740f13364017e7b7192a5df6121a2df7))
* **server:** add an internal sys listener engine ([#2519](https://github.com/gaborage/go-bricks/issues/2519)) ([5aca973](https://github.com/gaborage/go-bricks/commit/5aca9737230b047450c21469d4ee362f53f337b9))
* **server:** serve /_sys on an opt-in loopback listener ([#2521](https://github.com/gaborage/go-bricks/issues/2521)) ([c37e1e0](https://github.com/gaborage/go-bricks/commit/c37e1e0d24084611d77b966426b4b0bf483d190a))
* **trace:** keep the request's id on published messages ([#2526](https://github.com/gaborage/go-bricks/issues/2526)) ([c228af4](https://github.com/gaborage/go-bricks/commit/c228af47d88df646f1d3c84e347bb7a4a7a7235b))


### Fixed

* **app:** start telemetry before the resource managers ([#2540](https://github.com/gaborage/go-bricks/issues/2540)) ([ddbe9ff](https://github.com/gaborage/go-bricks/commit/ddbe9fff7dea10319ab76aba6d3cde928fd67617))
* **config:** echo a refused value only when it is a plain identifier ([#2515](https://github.com/gaborage/go-bricks/issues/2515)) ([5d00746](https://github.com/gaborage/go-bricks/commit/5d0074679f57669ca76a03ef002d929bd315cc82))
* **deps:** bump golang.org/x/net to v0.64.0 ([#2506](https://github.com/gaborage/go-bricks/issues/2506)) ([bcdb469](https://github.com/gaborage/go-bricks/commit/bcdb4698ed9ab53fde834b5fee008b978302ce0e))
* **deps:** update aws-sdk-go-v2 monorepo ([#2445](https://github.com/gaborage/go-bricks/issues/2445)) ([ea81b9b](https://github.com/gaborage/go-bricks/commit/ea81b9b89d35da2ab7465be80949af4198a3706b))
* **deps:** update aws-sdk-go-v2 monorepo ([#2461](https://github.com/gaborage/go-bricks/issues/2461)) ([ca0809b](https://github.com/gaborage/go-bricks/commit/ca0809b51c4dfe407d53344cdaf40c885506381f))
* **deps:** update aws-sdk-go-v2 monorepo ([#2504](https://github.com/gaborage/go-bricks/issues/2504)) ([9fdf48e](https://github.com/gaborage/go-bricks/commit/9fdf48ed601c5e2d92322ef6a5749f98e857d8cd))
* **deps:** update aws-sdk-go-v2 monorepo ([#2531](https://github.com/gaborage/go-bricks/issues/2531)) ([854d150](https://github.com/gaborage/go-bricks/commit/854d1506c76cae36cac6b0137c8d1ad1953ef783))
* **deps:** update module github.com/rabbitmq/rabbitmq-stream-go-client to v1.10.1 ([#2524](https://github.com/gaborage/go-bricks/issues/2524)) ([a9129ec](https://github.com/gaborage/go-bricks/commit/a9129ec99d1109ab81500ea006ff3ff4533b741e))
* **deps:** update module github.com/redis/go-redis/v9 to v9.24.1 ([#2443](https://github.com/gaborage/go-bricks/issues/2443)) ([5661e97](https://github.com/gaborage/go-bricks/commit/5661e971424f514ce12e6d29daeaf774531e84dc))
* **deps:** update module golang.org/x/term to v0.49.0 ([#2491](https://github.com/gaborage/go-bricks/issues/2491)) ([9cb3158](https://github.com/gaborage/go-bricks/commit/9cb31589351db19cbf590e3f1134430eac79af58))
* **deps:** update module google.golang.org/grpc to v1.86.0 ([#2487](https://github.com/gaborage/go-bricks/issues/2487)) ([ed58fb3](https://github.com/gaborage/go-bricks/commit/ed58fb39e0a2d05f7eaaab59d76f01df750ad05b))
* **deps:** update module software.sslmate.com/src/go-pkcs12 to v0.8.0 ([#2460](https://github.com/gaborage/go-bricks/issues/2460)) ([c2fae75](https://github.com/gaborage/go-bricks/commit/c2fae75d973353659d415a7e262d04342cee8eed))
* **httpclient:** name the request's own host in transport errors ([c228af4](https://github.com/gaborage/go-bricks/commit/c228af47d88df646f1d3c84e347bb7a4a7a7235b))
* **httpclient:** render outbound URLs as scheme and host in logs and spans ([c228af4](https://github.com/gaborage/go-bricks/commit/c228af47d88df646f1d3c84e347bb7a4a7a7235b))
* **httpclient:** withhold peer text in body-read errors, drop the derived Referer ([c228af4](https://github.com/gaborage/go-bricks/commit/c228af47d88df646f1d3c84e347bb7a4a7a7235b))
* **jose:** refuse non-canonical base64url in compact pre-checks ([#2510](https://github.com/gaborage/go-bricks/issues/2510)) ([664c4b5](https://github.com/gaborage/go-bricks/commit/664c4b57251a1627159c896bdf478c83513e36aa))
* **logger:** count database and publish calls in message handlers and jobs ([#2527](https://github.com/gaborage/go-bricks/issues/2527)) ([2fdcf1a](https://github.com/gaborage/go-bricks/commit/2fdcf1af4716c25c2954736de630d70c7c0f41a2))
* **migration:** refuse an unsupported tenant database type ([#2508](https://github.com/gaborage/go-bricks/issues/2508)) ([9314592](https://github.com/gaborage/go-bricks/commit/9314592d3330369bdce22e233ccba92fb3cf6ba7))
* **mutatediff:** close the review follow-ups on the gate's checks ([#2470](https://github.com/gaborage/go-bricks/issues/2470)) ([2b64544](https://github.com/gaborage/go-bricks/commit/2b645449117ae29567fe60dfa994fdd9055ebd44))
* **mutatediff:** count undecided mutants in the nightly baseline ([#2471](https://github.com/gaborage/go-bricks/issues/2471)) ([cf87844](https://github.com/gaborage/go-bricks/commit/cf87844803f5165d57c1d7015168cc52da2da028))
* **mutatediff:** fail a run whose working tree moves under the engine ([#2465](https://github.com/gaborage/go-bricks/issues/2465)) ([fc3b21b](https://github.com/gaborage/go-bricks/commit/fc3b21be3e9a39a88eaabdc74889cb06987fcc02))
* **mutatediff:** judge errored mutants and no-verdict engine exits ([#2462](https://github.com/gaborage/go-bricks/issues/2462)) ([94ee162](https://github.com/gaborage/go-bricks/commit/94ee1625e28a619e9c772451a1a7508690eaa7f9))
* **mutatediff:** judge the gate's own code like any other package ([#2472](https://github.com/gaborage/go-bricks/issues/2472)) ([aaee315](https://github.com/gaborage/go-bricks/commit/aaee315cedb047a0afdf83bb6325b698724724e2))
* **mutatediff:** pin the engine's environment, config file and report names ([#2466](https://github.com/gaborage/go-bricks/issues/2466)) ([7d7ae55](https://github.com/gaborage/go-bricks/commit/7d7ae5534461b473977ada83bbcb429a0e2ed0ea))
* **mutatediff:** quote the names in the gate's fingerprint records ([#2473](https://github.com/gaborage/go-bricks/issues/2473)) ([7cb9b7b](https://github.com/gaborage/go-bricks/commit/7cb9b7bf947a53122d1ac60ea419926cd422f746))
* **mutatediff:** refuse to judge a working tree that is not HEAD ([#2468](https://github.com/gaborage/go-bricks/issues/2468)) ([ae0bc5e](https://github.com/gaborage/go-bricks/commit/ae0bc5ee993f5a113799997b261f4336a44c57bf))
* **mutatediff:** run the engine as a direct child so a cancel reaches it ([#2467](https://github.com/gaborage/go-bricks/issues/2467)) ([f3b35e1](https://github.com/gaborage/go-bricks/commit/f3b35e1d3ddc8f8103388c04c666e53eef4d70ac))
* **observability:** bound OTLP/gRPC exports by export.timeout ([#2485](https://github.com/gaborage/go-bricks/issues/2485)) ([1e16312](https://github.com/gaborage/go-bricks/commit/1e163124f44d464b2011cf99d91ac0b6663cacdf))
* **observability:** bound the observability shutdown by its own key ([#2496](https://github.com/gaborage/go-bricks/issues/2496)) ([7b6b97a](https://github.com/gaborage/go-bricks/commit/7b6b97ab96b71168a80a8cb978050be15b5de975))
* **observability:** fail startup on a config Validate rejects ([#2497](https://github.com/gaborage/go-bricks/issues/2497)) ([14e7e54](https://github.com/gaborage/go-bricks/commit/14e7e54e3149f06e0a8a5848bb16af83f8eb78bc))
* **observability:** feed both dual-mode log routes into one batch processor ([#2535](https://github.com/gaborage/go-bricks/issues/2535)) ([6d5cb29](https://github.com/gaborage/go-bricks/commit/6d5cb29d7cd34bc7e4bec3bdbca056f28708aa11)), refs [#2494](https://github.com/gaborage/go-bricks/issues/2494)
* **observability:** flush and shut down the signals concurrently ([#2483](https://github.com/gaborage/go-bricks/issues/2483)) ([4f56c55](https://github.com/gaborage/go-bricks/commit/4f56c55ee064dd329b994cec7b4612d11197ef38))
* **observability:** keep the trace-routed log tail on shutdown ([#2495](https://github.com/gaborage/go-bricks/issues/2495)) ([0ff1921](https://github.com/gaborage/go-bricks/commit/0ff1921146a4e986f53b3bbe5bccfb5b69d8b8dd))
* **observability:** land opentelemetry-go v1.48.0 ([#2478](https://github.com/gaborage/go-bricks/issues/2478)) ([353b436](https://github.com/gaborage/go-bricks/commit/353b43636e6c9f1ea68803cd75f4cfd0497d31d8))
* **outbox:** refuse a table name outside the store vendor's charset ([#2452](https://github.com/gaborage/go-bricks/issues/2452)) ([bf19c37](https://github.com/gaborage/go-bricks/commit/bf19c370d4f039f2bd66df6379d701712d187d8b))
* **scheduler:** admit only localhost on /_sys/job by default ([6d33481](https://github.com/gaborage/go-bricks/commit/6d3348111cefc44594d63ffb2f2fb1012239a2cd))
* **server:** record a handler error on the server span by type ([#2509](https://github.com/gaborage/go-bricks/issues/2509)) ([6ea55db](https://github.com/gaborage/go-bricks/commit/6ea55db2319f1d73fa2822f84e9e82e7436aa52f))
* **server:** refuse a JOSE policy a route option planted ([#2507](https://github.com/gaborage/go-bricks/issues/2507)) ([d045a02](https://github.com/gaborage/go-bricks/commit/d045a02b09d8da45ab75e9fb00f2d5d6201d3bd4))
* **server:** refuse to start on an unbuildable tenant resolver ([#2512](https://github.com/gaborage/go-bricks/issues/2512)) ([973a9b1](https://github.com/gaborage/go-bricks/commit/973a9b1fc88a880def67a696d309b2ed75735346))


### Changed

* **app:** pass the startup logger to each bootstrap step ([#2539](https://github.com/gaborage/go-bricks/issues/2539)) ([b4097af](https://github.com/gaborage/go-bricks/commit/b4097afbe93f246cb0dc30157a4bba1af8830985))
* **database:** return identifier segments as sub-slices of the input ([#2446](https://github.com/gaborage/go-bricks/issues/2446)) ([005af3d](https://github.com/gaborage/go-bricks/commit/005af3da52cd2f45cc6eca79cd57173c482c4584))
* **logger:** mask context ids once per bind and shrink the line event ([#2529](https://github.com/gaborage/go-bricks/issues/2529)) ([5887177](https://github.com/gaborage/go-bricks/commit/58871777a457bb6f81923536e4f5f31c731c8933))
* **mutatediff:** narrow the engine to the changed lines with --diff ([#2469](https://github.com/gaborage/go-bricks/issues/2469)) ([e585ac5](https://github.com/gaborage/go-bricks/commit/e585ac5b042594ed66c827e68d9b9d05d92fcb6e))
* **observability:** move semconv imports to v1.45.0 ([#2501](https://github.com/gaborage/go-bricks/issues/2501)) ([8489725](https://github.com/gaborage/go-bricks/commit/8489725877a11d604ae90d23ec05a9c95cdc960f))
* **server:** extract the probe listener's lifecycle ([#2518](https://github.com/gaborage/go-bricks/issues/2518)) ([abe259a](https://github.com/gaborage/go-bricks/commit/abe259a6df753b19cebdf86d1d5baa4b0080880e))

## [0.74.0](https://github.com/gaborage/go-bricks/compare/v0.73.0...v0.74.0) (2026-11-26)


### ⚠ BREAKING CHANGES

* **jose:** classify a sealed key resolver fault apart from unknown kid ([#2415](https://github.com/gaborage/go-bricks/issues/2415))
* **database:** add ForUpdateSkipLocked to the select builder ([#2411](https://github.com/gaborage/go-bricks/issues/2411))
* **config:** judge a PGSSLCERT client certificate in typed-field mode ([#2391](https://github.com/gaborage/go-bricks/issues/2391))
* **database:** on Oracle, BuildUpsert returns an error matching dbtypes.ErrSqlizerOperand for a squirrel.Sqlizer insert or update value, where v0.73.0 built a MERGE binding it as an argument. Pass the plain value, or qb.Expr()/qb.MustExpr() with its SECURITY annotation for an intended expression.
* **messaging:** a broker URL or stream URI with an unencoded '@' in its path, query or fragment no longer starts or dials, including a valid vhost or query value; write it %40. See ADR-176 and wiki/migrations.md [C74.3].
* **database:** a squirrel.Sqlizer, or a pointer to one, at a JoinFilterFactory Eq/NotEq/Lt/Lte/Gt/Gte operand or Between bound, or as an UPDATE Set/SetMap/SetStruct, INSERT SetMap/Values, InsertStruct/InsertFields or PostgreSQL BuildUpsert value, fails ToSQL() with dbtypes.ErrSqlizerOperand where its SQL was spliced into the statement. Use qb.Expr()/qb.MustExpr() for an intended expression.
* **server:** refuse every registration after Start ([#2380](https://github.com/gaborage/go-bricks/issues/2380))
* **database:** Having refuses every predicate that is not a string, a RawExpression (or a non-nil pointer to one) or a dbtypes.Filter, and a Filter followed by trailing arguments, with ErrUnsupportedHavingPredicate at ToSQL().
* **messaging:** a deployment whose broker URL, or one static tenant's URL, fails amqp.ParseURI or writes a port outside 1-65535 no longer starts. See ADR-175 and wiki/migrations.md [C74.2].
* **config:** judge the postgresql sslcertmode key and PGSSLCERTMODE ([#2378](https://github.com/gaborage/go-bricks/issues/2378))

### Added

* **jose:** add OpenedDocument.Wipe and clear sealed plaintext copies ([#2410](https://github.com/gaborage/go-bricks/issues/2410)) ([9a86937](https://github.com/gaborage/go-bricks/commit/9a86937dfbb638b77634e639cd1f7a5590089ba5))
* **messaging:** add DeathCount reader for the x-death header ([#2412](https://github.com/gaborage/go-bricks/issues/2412)) ([4ba39a7](https://github.com/gaborage/go-bricks/commit/4ba39a75485a65c186d1b01e11af9a0df11d544e))
* **messaging:** count failed AMQP dials ([#2371](https://github.com/gaborage/go-bricks/issues/2371)) ([e094758](https://github.com/gaborage/go-bricks/commit/e094758207c29f713355930b5dfc23fe7a6fda88)), closes [#2194](https://github.com/gaborage/go-bricks/issues/2194)
* **messaging:** fail startup on a malformed AMQP broker URL ([#2369](https://github.com/gaborage/go-bricks/issues/2369)) ([9d0e8cf](https://github.com/gaborage/go-bricks/commit/9d0e8cf36b8c4d8300af6cca5064225a17f59fe1)), closes [#2194](https://github.com/gaborage/go-bricks/issues/2194)
* **testing:** PostgreSQL container server settings and tmpfs data ([#2409](https://github.com/gaborage/go-bricks/issues/2409)) ([0ed1f48](https://github.com/gaborage/go-bricks/commit/0ed1f488d0a9aa78fef4be6f0dca4f8b73b17aad))


### Fixed

* **cache:** grant CLUSTER SHARDS in the least-privilege Redis ACL ([#2434](https://github.com/gaborage/go-bricks/issues/2434)) ([74488bd](https://github.com/gaborage/go-bricks/commit/74488bd9687740cbd4185963d6710382f0b56739))
* **config:** judge a PGSSLCERT client certificate in typed-field mode ([#2391](https://github.com/gaborage/go-bricks/issues/2391)) ([6fcf6fc](https://github.com/gaborage/go-bricks/commit/6fcf6fc0dd5185e8ff894327c64d09217c79be2d))
* **config:** judge the postgresql sslcertmode key and PGSSLCERTMODE ([#2378](https://github.com/gaborage/go-bricks/issues/2378)) ([fb1b620](https://github.com/gaborage/go-bricks/commit/fb1b6205d908b08d0a52a56d58c57ae0e063ca1e))
* **credurl:** mask a normalized port, decoded text and a rebuilt URI ([#2367](https://github.com/gaborage/go-bricks/issues/2367)) ([72dc8ff](https://github.com/gaborage/go-bricks/commit/72dc8ff96d4cea87a73c4748e54e1c43338b0c5a))
* **credurl:** render a rejected or hostless URL as xxxxx at every door ([#2360](https://github.com/gaborage/go-bricks/issues/2360)) ([d9cae13](https://github.com/gaborage/go-bricks/commit/d9cae1322743876091fbed2ef78da4dc19fe64e4)), closes [#2274](https://github.com/gaborage/go-bricks/issues/2274)
* **database:** add ForUpdateSkipLocked to the select builder ([#2411](https://github.com/gaborage/go-bricks/issues/2411)) ([7774bcc](https://github.com/gaborage/go-bricks/commit/7774bcc388400b8380eba274bf1fe3fc3c9b068f))
* **database:** number insert-select placeholders once per statement ([#2368](https://github.com/gaborage/go-bricks/issues/2368)) ([846dc71](https://github.com/gaborage/go-bricks/commit/846dc71aba9cb5ea3b0e586fc761476c28838f8f))
* **database:** refuse a Sqlizer in an Oracle upsert value ([#2386](https://github.com/gaborage/go-bricks/issues/2386)) ([cfa14d6](https://github.com/gaborage/go-bricks/commit/cfa14d62071a517fd5f1c6c5b5e6efc5467823ad))
* **database:** refuse a Sqlizer operand where the builder spliced it ([#2382](https://github.com/gaborage/go-bricks/issues/2382)) ([c3ee052](https://github.com/gaborage/go-bricks/commit/c3ee052fd3c64173829410e85b5bbdd3e513c968))
* **database:** refuse Having predicates other than string/expr/filter ([#2377](https://github.com/gaborage/go-bricks/issues/2377)) ([26b97ab](https://github.com/gaborage/go-bricks/commit/26b97ab8443133546dcba7c740343621dd9dd775))
* **deps:** update aws-sdk-go-v2 monorepo ([#2348](https://github.com/gaborage/go-bricks/issues/2348)) ([98b5fbf](https://github.com/gaborage/go-bricks/commit/98b5fbfa8f865948475b87f000ed638065bbe5f1))
* **deps:** update aws-sdk-go-v2 monorepo ([#2435](https://github.com/gaborage/go-bricks/issues/2435)) ([08ba12f](https://github.com/gaborage/go-bricks/commit/08ba12f0a405b1aa016f7e664c706b3d180d6997))
* **deps:** update module github.com/alicebob/miniredis/v2 to v2.41.0 ([#2432](https://github.com/gaborage/go-bricks/issues/2432)) ([0d3be71](https://github.com/gaborage/go-bricks/commit/0d3be71b187f934005a9e40dbf8b3b25c9b05db9))
* **deps:** update module github.com/aws/aws-sdk-go-v2/config to v1.33.21 ([#2419](https://github.com/gaborage/go-bricks/issues/2419)) ([175a8d6](https://github.com/gaborage/go-bricks/commit/175a8d63bcd74b932fe3b357a5985121eb5ed0ea))
* **deps:** update module github.com/aws/aws-sdk-go-v2/service/secretsmanager to v1.51.0 ([#2396](https://github.com/gaborage/go-bricks/issues/2396)) ([0ce7033](https://github.com/gaborage/go-bricks/commit/0ce70335a5aafca377712a67aa2f906a55511883))
* **deps:** update module github.com/go-co-op/gocron/v2 to v2.23.2 ([#2425](https://github.com/gaborage/go-bricks/issues/2425)) ([ae9a635](https://github.com/gaborage/go-bricks/commit/ae9a63516039c679a6dd57a43c3109f9da9ee691))
* **deps:** update module github.com/jackc/pgx/v5 to v5.13.0 ([#2384](https://github.com/gaborage/go-bricks/issues/2384)) ([3029cfb](https://github.com/gaborage/go-bricks/commit/3029cfb7686e6e817ff3eddfd4acfffbebd49b4e))
* **deps:** update module github.com/labstack/echo/v5 to v5.4.5 ([#2388](https://github.com/gaborage/go-bricks/issues/2388)) ([c2709af](https://github.com/gaborage/go-bricks/commit/c2709af2685302433c333060ee93e6db2477b415))
* **deps:** update module github.com/labstack/echo/v5 to v5.4.7 ([#2416](https://github.com/gaborage/go-bricks/issues/2416)) ([e121fa9](https://github.com/gaborage/go-bricks/commit/e121fa917194f560f4fbb5b9a83f0feaddbe4055))
* **deps:** update module github.com/rabbitmq/amqp091-go to v1.17.0 ([#2420](https://github.com/gaborage/go-bricks/issues/2420)) ([aef9247](https://github.com/gaborage/go-bricks/commit/aef9247ce6b1ec367124ff28ee51f49255c517a8))
* **deps:** update module github.com/rabbitmq/rabbitmq-stream-go-client to v1.10.0 ([#2417](https://github.com/gaborage/go-bricks/issues/2417)) ([abbc80e](https://github.com/gaborage/go-bricks/commit/abbc80ed4681b0a5244da982fa6f9afb5abd46e2))
* **deps:** update module github.com/redis/go-redis/v9 to v9.24.0 ([#2429](https://github.com/gaborage/go-bricks/issues/2429)) ([be22416](https://github.com/gaborage/go-bricks/commit/be2241632fc40032c1deef5304bf8d21a04b3543))
* **deps:** update module golang.org/x/sync to v0.25.0 ([#2345](https://github.com/gaborage/go-bricks/issues/2345)) ([6162c5e](https://github.com/gaborage/go-bricks/commit/6162c5e120582f7a98f99a68071784fd85658d79))
* **jose:** classify a sealed key resolver fault apart from unknown kid ([#2415](https://github.com/gaborage/go-bricks/issues/2415)) ([1bc46ce](https://github.com/gaborage/go-bricks/commit/1bc46ce86c8aeca3adfcb7231973446185fa56f1))
* **messaging:** refuse a broker URL misread past its authority ([#2370](https://github.com/gaborage/go-bricks/issues/2370)) ([fbc333b](https://github.com/gaborage/go-bricks/commit/fbc333b765352846fd42be20ec849552d713639f))
* **migration:** fixed message for unparseable quiesce connection string ([#2362](https://github.com/gaborage/go-bricks/issues/2362)) ([75f8bf6](https://github.com/gaborage/go-bricks/commit/75f8bf69c22af01fbc2f19e210d12e1cbabecd05))
* **outbox:** charge a mid-batch drop only to the dropped lane's rows ([#2361](https://github.com/gaborage/go-bricks/issues/2361)) ([43a8474](https://github.com/gaborage/go-bricks/commit/43a847401d6b6bb0af232369593527f1da449c20))
* **server:** make registration atomic with Start's seal ([#2379](https://github.com/gaborage/go-bricks/issues/2379)) ([92e403a](https://github.com/gaborage/go-bricks/commit/92e403a197fdebda0b9bd8192d43b36686d3e95f))
* **server:** refuse every registration after Start ([#2380](https://github.com/gaborage/go-bricks/issues/2380)) ([8ad561f](https://github.com/gaborage/go-bricks/commit/8ad561f97e92687d534d34ce9f2dbddb688e794f))
* **testing:** boot the redis cluster fixture on redis 8.12 ([#2433](https://github.com/gaborage/go-bricks/issues/2433)) ([b68b88b](https://github.com/gaborage/go-bricks/commit/b68b88bccd7d993ba6295425e0d42423c92a1ad3))
* **testing:** stop rendering the dsn in the postgresql start log ([#2363](https://github.com/gaborage/go-bricks/issues/2363)) ([1f8f04e](https://github.com/gaborage/go-bricks/commit/1f8f04e9047d79e1a1c0dd5c0b7c3bda79611975))


### Changed

* drop dead code and stale comments in messaging, db and jobs ([#2354](https://github.com/gaborage/go-bricks/issues/2354)) ([0679a77](https://github.com/gaborage/go-bricks/commit/0679a771764822256e807149fddb5314d76bbdb9))
* drop dead code and stale comments in server, app and jose ([#2353](https://github.com/gaborage/go-bricks/issues/2353)) ([f1dd59e](https://github.com/gaborage/go-bricks/commit/f1dd59e0587beb1e065ac1aa39fe6548f651f4fc))

## [0.73.0](https://github.com/gaborage/go-bricks/compare/v0.72.0...v0.73.0) (2026-11-09)


### ⚠ BREAKING CHANGES

* **server:** bind every non-body field only from its own source
* **multitenant:** read the routed path in PathResolver
* **server:** require a tenant existence check from server.TenantMiddleware ([#2343](https://github.com/gaborage/go-bricks/issues/2343))
* **app:** refuse path-tenancy wiring the tenant store cannot vouch for ([#2342](https://github.com/gaborage/go-bricks/issues/2342))
* **server:** write a path-read tenant only when the store holds it ([#2332](https://github.com/gaborage/go-bricks/issues/2332))
* **server:** skip the path tenant on framework /_sys and debug routes ([#2327](https://github.com/gaborage/go-bricks/issues/2327))
* **server:** reserve /_sys and debug roots for framework routes ([#2331](https://github.com/gaborage/go-bricks/issues/2331))
* **server:** render inbound paths from the matched route template ([#2324](https://github.com/gaborage/go-bricks/issues/2324))
* **server:** server.SetupMiddlewares is removed, so a call fails to compile. Build the server with server.New, server.NewWithOptions or the App, and move a hand-built engine's own middleware to RouteRegistrar.Use, a route group, app.GlobalMiddlewareRegisterer or Server.RegisterGlobalMiddleware. Detect with git grep -nw SetupMiddlewares -- '*.go'. See ADR-166 and [C73.28].
* **server:** every spelling of server.TestContextOption, a func used as an option (a func literal passed straight to NewHandlerContextForTest included), a conversion server.TestContextOption(f) and a direct call on an option stop compiling. Rename the type to server.TestContextSeeder, pass the config as the cfg argument, and move any other mutation onto the returned context. See ADR-165 and wiki/migrations.md [C73.27].
* **multitenant:** a static multitenant.tenants key over 64 bytes now fails config validation, and every publish door refuses a non-empty tenant stamp outside ^[a-z0-9-]{1,64}$ with an error wrapping multitenant.ErrInvalidTenantID, sending and persisting nothing. An outbox row stored under such a stamp parks at MaxRetries. The ErrInvalidTenantID text drops "default". See ADR-162 and wiki/migrations.md [C73.22].
* **server:** a well-formed tenant the store does not hold now answers 400 BAD_REQUEST "Invalid tenant" and logs one WARN with reason="unknown tenant", where it answered 500 INTERNAL_ERROR and logged ERROR "unhandled error". A client, contract test, alert or runbook keyed on that 500 or ERROR line must move to the 400 and the WARN, and a typed handler that should answer the same returns server.NewUnknownTenantError(err). See ADR-161 and wiki/migrations.md [C73.21].
* **migration:** hold tenant IDs to the framework tenant-ID grammar ([#2289](https://github.com/gaborage/go-bricks/issues/2289))
* **server:** key the global rate limiter on client IP only ([#2285](https://github.com/gaborage/go-bricks/issues/2285))
* **database:** delete the unjudged qb comparator methods ([#2258](https://github.com/gaborage/go-bricks/issues/2258))
* **config:** refuse sibling config keys that differ only by case ([#2254](https://github.com/gaborage/go-bricks/issues/2254))
* **config:** refuse a root section key spelled other than its name ([#2251](https://github.com/gaborage/go-bricks/issues/2251))
* **server:** refuse reserved engine methods at framework-built doors ([#2242](https://github.com/gaborage/go-bricks/issues/2242))
* **config:** find a delivered key under every spelling decode takes ([#2245](https://github.com/gaborage/go-bricks/issues/2245))
* **config:** default a zero server idle timeout, reject a negative ([#2209](https://github.com/gaborage/go-bricks/issues/2209))
* **config:** refuse the four messaging keys nothing ever read ([#2204](https://github.com/gaborage/go-bricks/issues/2204))
* **server:** answer 413 BODY_TOO_LARGE for every over-limit body ([#2206](https://github.com/gaborage/go-bricks/issues/2206))
* **messaging:** give each App its own seal runtime ([#2157](https://github.com/gaborage/go-bricks/issues/2157))
* **migration:** run a type-less tenant with the runner's vendor ([#2153](https://github.com/gaborage/go-bricks/issues/2153))

### Added

* **app:** refuse global middleware beside a tenant-owned family ([#2303](https://github.com/gaborage/go-bricks/issues/2303)) ([277a4ce](https://github.com/gaborage/go-bricks/commit/277a4ce6548305cb6e46c51b1e0a969b2d2006a6))
* **auth:** read a family's tenant from a verified claim ([#2298](https://github.com/gaborage/go-bricks/issues/2298)) ([d9ca67a](https://github.com/gaborage/go-bricks/commit/d9ca67aa0d595adf32027c17597ef4e24b0dcb11))
* **jose:** add the minimal JWS-of-JWE mode's policy rules ([#2170](https://github.com/gaborage/go-bricks/issues/2170)) ([bd5fd82](https://github.com/gaborage/go-bricks/commit/bd5fd826fa23de49ad74764b63ef541a3eaeb8a0))
* **jose:** let a bare inbound policy accept a missing kid ([#2168](https://github.com/gaborage/go-bricks/issues/2168)) ([5e4e1d3](https://github.com/gaborage/go-bricks/commit/5e4e1d342e477be0c689bb342946a893c1ac307a))
* **jose:** let a bare outbound policy omit the kid ([#2169](https://github.com/gaborage/go-bricks/issues/2169)) ([fd1a56f](https://github.com/gaborage/go-bricks/commit/fd1a56fd2896cd7b6eaef2d4c51b4928a72bbc09))
* **jose:** open the minimal JWS-of-JWE mode ([#2171](https://github.com/gaborage/go-bricks/issues/2171)) ([ac54c1d](https://github.com/gaborage/go-bricks/commit/ac54c1d65fb7be8a0b824fafca0fcdaeaaf00931))
* **jose:** reattach a detached JWS for the minimal mode ([#2172](https://github.com/gaborage/go-bricks/issues/2172)) ([66d4bcf](https://github.com/gaborage/go-bricks/commit/66d4bcffddeb52c7a2aa2f31e00a689694a01593))
* **multitenant:** path-provenance resolve and tenant existence check ([#2326](https://github.com/gaborage/go-bricks/issues/2326)) ([df083d1](https://github.com/gaborage/go-bricks/commit/df083d1f65078302709c27034c502257f09bcff9))
* **server:** add TenantOwnedGroup ([#2307](https://github.com/gaborage/go-bricks/issues/2307)) ([a1496a1](https://github.com/gaborage/go-bricks/commit/a1496a1d464b791e2e8a60c54f48c54058b93673))
* **server:** add the tenant policy and its fault rule ([#2297](https://github.com/gaborage/go-bricks/issues/2297)) ([212749b](https://github.com/gaborage/go-bricks/commit/212749b6f2d10bb744384041b14fc7821802ebe6))
* **server:** attach a tenant-owned family's middleware per route ([#2301](https://github.com/gaborage/go-bricks/issues/2301)) ([28a31f0](https://github.com/gaborage/go-bricks/commit/28a31f0ca720e4efcf6a03f23b91d6d9842da2cf))
* **server:** build a tenant-owned family on the engine ([#2299](https://github.com/gaborage/go-bricks/issues/2299)) ([448055d](https://github.com/gaborage/go-bricks/commit/448055de890da5b62960d5e8090f3b3acba328b3))
* **server:** correlate framework WARN/ERROR lines ([#2322](https://github.com/gaborage/go-bricks/issues/2322)) ([2725da2](https://github.com/gaborage/go-bricks/commit/2725da2841de9bd0ba9d6571aa562a13c30f9fc2))
* **server:** correlate the forwarded-client-cert and IP pre-guard WARNs ([#2330](https://github.com/gaborage/go-bricks/issues/2330)) ([9b34afa](https://github.com/gaborage/go-bricks/commit/9b34afa31d5ce7503eb51f4586ef6db3e22ed43c))
* **server:** correlate the panic and unhandled-error lines ([#2329](https://github.com/gaborage/go-bricks/issues/2329)) ([4becc0f](https://github.com/gaborage/go-bricks/commit/4becc0f1493a20e3ff40971141325631b00b939a))
* **server:** guard tenant-owned family routes at the leaf ([#2305](https://github.com/gaborage/go-bricks/issues/2305)) ([602f462](https://github.com/gaborage/go-bricks/commit/602f46219d74199a83bd0e1e0dee5299c1921e72))
* **server:** refuse trespass on a tenant-owned prefix ([#2302](https://github.com/gaborage/go-bricks/issues/2302)) ([baf0fbc](https://github.com/gaborage/go-bricks/commit/baf0fbcf9ec7efa2ed2c9cf37fa694253878b3e4))
* **server:** run a tenant-owned family's steps on every router answer ([#2300](https://github.com/gaborage/go-bricks/issues/2300)) ([74474f5](https://github.com/gaborage/go-bricks/commit/74474f50fbf5e9bfa83d155a03c8736a959dc953))
* **server:** skip the tenant seat on tenant-owned family routes ([#2304](https://github.com/gaborage/go-bricks/issues/2304)) ([48f8345](https://github.com/gaborage/go-bricks/commit/48f834532ded705e1db2e636a7f2895ef9db3e78))


### Fixed

* **app:** refuse path-tenancy wiring the tenant store cannot vouch for ([#2342](https://github.com/gaborage/go-bricks/issues/2342)) ([a503132](https://github.com/gaborage/go-bricks/commit/a5031325318ed3f09b81f3854c167b1e58be156d))
* **cache:** render a cache key by its length in framework error text ([#2231](https://github.com/gaborage/go-bricks/issues/2231)) ([8f202c8](https://github.com/gaborage/go-bricks/commit/8f202c868eba2fe52e95b96c851f448e6931571e))
* **config:** default a zero server idle timeout, reject a negative ([#2209](https://github.com/gaborage/go-bricks/issues/2209)) ([1c8cc67](https://github.com/gaborage/go-bricks/commit/1c8cc6706f039a9040e8ccd1888a91d7b263fe63))
* **config:** find a delivered key under every spelling decode takes ([#2245](https://github.com/gaborage/go-bricks/issues/2245)) ([455d065](https://github.com/gaborage/go-bricks/commit/455d0658f09a53e059b6452bae0509d8c4f6e42e)), closes [#2210](https://github.com/gaborage/go-bricks/issues/2210)
* **config:** refuse a root section key spelled other than its name ([#2251](https://github.com/gaborage/go-bricks/issues/2251)) ([3d7584a](https://github.com/gaborage/go-bricks/commit/3d7584aea3887b52297d375448cc90f890a27b92))
* **config:** refuse sibling config keys that differ only by case ([#2254](https://github.com/gaborage/go-bricks/issues/2254)) ([e1a1250](https://github.com/gaborage/go-bricks/commit/e1a12501e63ac9e2dfbd6410e3fa7a88b406dc79))
* **config:** refuse the four messaging keys nothing ever read ([#2204](https://github.com/gaborage/go-bricks/issues/2204)) ([9593a11](https://github.com/gaborage/go-bricks/commit/9593a11d52d5792be4e068622c2f626c8783f4e6))
* **database:** delete the unjudged qb comparator methods ([#2258](https://github.com/gaborage/go-bricks/issues/2258)) ([6c14900](https://github.com/gaborage/go-bricks/commit/6c14900f1b25ea952af7b062a10d09929ba054bd))
* **database:** judge list elements and JSON payloads like any operand ([#2255](https://github.com/gaborage/go-bricks/issues/2255)) ([cbccb73](https://github.com/gaborage/go-bricks/commit/cbccb730a75cb88f29d642c398d77a4219a94777))
* **database:** resolve Valuers before list-ness, judge struct inserts ([#2256](https://github.com/gaborage/go-bricks/issues/2256)) ([5eb3516](https://github.com/gaborage/go-bricks/commit/5eb351675572a199fe07e48147e0d8c34c49e515))
* **deps:** bump Go toolchain to 1.27.3 ([#2187](https://github.com/gaborage/go-bricks/issues/2187)) ([db15fca](https://github.com/gaborage/go-bricks/commit/db15fca1a0e6da1b207fc545461908fa0b786294))
* **deps:** update aws-sdk-go-v2 monorepo ([#2179](https://github.com/gaborage/go-bricks/issues/2179)) ([b33a881](https://github.com/gaborage/go-bricks/commit/b33a8811a44bb020bfd9bb210458eeb9bcfe3939))
* **deps:** update aws-sdk-go-v2 monorepo ([#2217](https://github.com/gaborage/go-bricks/issues/2217)) ([84f851a](https://github.com/gaborage/go-bricks/commit/84f851a121b651e55f3ba281842e7b131ce7d2b5))
* **deps:** update aws-sdk-go-v2 monorepo ([#2278](https://github.com/gaborage/go-bricks/issues/2278)) ([b43a44a](https://github.com/gaborage/go-bricks/commit/b43a44a27725e830332a3e1463b16036989bc3a7))
* **deps:** update aws-sdk-go-v2 monorepo ([#2328](https://github.com/gaborage/go-bricks/issues/2328)) ([9f2ff9b](https://github.com/gaborage/go-bricks/commit/9f2ff9b2b77c05b448b4604075a48f8b3b08959d))
* **deps:** update aws-sdk-go-v2 monorepo ([#2338](https://github.com/gaborage/go-bricks/issues/2338)) ([ca11ff7](https://github.com/gaborage/go-bricks/commit/ca11ff7f6f51a10a0747b70a317f70c05a2a758a))
* **deps:** update module github.com/fxamacker/cbor/v2 to v2.10.0 ([#2247](https://github.com/gaborage/go-bricks/issues/2247)) ([4cacc99](https://github.com/gaborage/go-bricks/commit/4cacc99c4fad32a12f75e6b06c0ae66aba6c232d))
* **deps:** update module github.com/go-co-op/gocron/v2 to v2.23.0 ([#2211](https://github.com/gaborage/go-bricks/issues/2211)) ([f47c6b6](https://github.com/gaborage/go-bricks/commit/f47c6b6f3331790411fa1a23df270e8a347e95df))
* **deps:** update module github.com/go-jose/go-jose/v4 to v4.1.8 ([#2279](https://github.com/gaborage/go-bricks/issues/2279)) ([a5c5293](https://github.com/gaborage/go-bricks/commit/a5c5293e685570c8a2aadc07d1e77c621ce7f847))
* **deps:** update module github.com/go-jose/go-jose/v4 to v4.1.9 ([#2335](https://github.com/gaborage/go-bricks/issues/2335)) ([5b3e7a5](https://github.com/gaborage/go-bricks/commit/5b3e7a5b32d57a613f19138876c5e8fcaad90b8f))
* **deps:** update module github.com/go-playground/validator/v10 to v10.30.6 ([#2309](https://github.com/gaborage/go-bricks/issues/2309)) ([d907949](https://github.com/gaborage/go-bricks/commit/d907949054e213d4b12505aa266e6b78b5e1eaa1))
* **deps:** update module github.com/jackc/pgx/v5 to v5.12.0 ([#2283](https://github.com/gaborage/go-bricks/issues/2283)) ([8d2aa96](https://github.com/gaborage/go-bricks/commit/8d2aa96c767b41a831748a8d58a50c636b5658c0))
* **deps:** update module github.com/knadh/koanf/v2 to v2.4.1 ([#2141](https://github.com/gaborage/go-bricks/issues/2141)) ([9d99ef6](https://github.com/gaborage/go-bricks/commit/9d99ef6ed604597734253f0c9cc87b3d22ab7d56))
* **deps:** update module github.com/labstack/echo/v5 to v5.4.1 [security] ([#2191](https://github.com/gaborage/go-bricks/issues/2191)) ([3ecef7e](https://github.com/gaborage/go-bricks/commit/3ecef7eb26f1df2c1a2d6b6f9c07b532a2b5f006))
* **deps:** update module github.com/labstack/echo/v5 to v5.4.2 ([#2183](https://github.com/gaborage/go-bricks/issues/2183)) ([181f7c7](https://github.com/gaborage/go-bricks/commit/181f7c7c9459f4187b2d5011469592036d504412))
* **deps:** update module github.com/labstack/echo/v5 to v5.4.4 ([#2276](https://github.com/gaborage/go-bricks/issues/2276)) ([8603817](https://github.com/gaborage/go-bricks/commit/860381754ffa7d4f3dbb71c8635a162551154c2e))
* **deps:** update module github.com/rabbitmq/amqp091-go to v1.16.0 ([#2176](https://github.com/gaborage/go-bricks/issues/2176)) ([5dc22aa](https://github.com/gaborage/go-bricks/commit/5dc22aab82279ef465d209140b78432b8ca93ef2))
* **deps:** update module google.golang.org/grpc to v1.85.0 ([#2229](https://github.com/gaborage/go-bricks/issues/2229)) ([98f0c16](https://github.com/gaborage/go-bricks/commit/98f0c16beefe8386512fabb0d6b24652d4fef064))
* **deps:** update testcontainers-go monorepo to v0.45.0 ([#2336](https://github.com/gaborage/go-bricks/issues/2336)) ([a99e18a](https://github.com/gaborage/go-bricks/commit/a99e18a3d883628bcf14ebd6d42bb4a719bd28ea))
* **httpclient:** mask credential URLs in HTTP client and migration source errors ([#2269](https://github.com/gaborage/go-bricks/issues/2269)) ([9d6eca8](https://github.com/gaborage/go-bricks/commit/9d6eca8986769523b67655838be229576e3f715e))
* **jose:** parse with go-jose's compact-only parsers ([#2312](https://github.com/gaborage/go-bricks/issues/2312)) ([6772658](https://github.com/gaborage/go-bricks/commit/67726584f60c32899731ffbd1cadbd9fe80185d9))
* **logger:** stop Err panicking on a typed-nil pointer error ([#2152](https://github.com/gaborage/go-bricks/issues/2152)) ([9fb6203](https://github.com/gaborage/go-bricks/commit/9fb6203f614e502f31945a8faf0ddd1766be757b))
* **logger:** write a typed-nil error as null in WithFields ([#2207](https://github.com/gaborage/go-bricks/issues/2207)) ([1a4d3fe](https://github.com/gaborage/go-bricks/commit/1a4d3fe0a13789ac403b57c9df98b400e4c1b225))
* **messaging:** bind AMQP close notifications instead of dropping them ([#2135](https://github.com/gaborage/go-bricks/issues/2135)) ([678166d](https://github.com/gaborage/go-bricks/commit/678166d4e3e8c81756cd78825a974c92dbe6bf14))
* **messaging:** bind seal instruments into each sealer and opener ([#2156](https://github.com/gaborage/go-bricks/issues/2156)) ([3cf2f97](https://github.com/gaborage/go-bricks/commit/3cf2f970dbcffc79519f4ff65207f452015f09ee))
* **messaging:** bind the AMQP meter before reading lifecycle counters ([#2148](https://github.com/gaborage/go-bricks/issues/2148)) ([5f6f520](https://github.com/gaborage/go-bricks/commit/5f6f520413537d3fddc2d66abd26bd55701b3e97))
* **messaging:** give each App its own seal runtime ([#2157](https://github.com/gaborage/go-bricks/issues/2157)) ([babe12d](https://github.com/gaborage/go-bricks/commit/babe12d6160ef9a69aaa57e9216de7b8cfc87e98))
* **messaging:** mask the password in AMQP and stream dial errors ([#2257](https://github.com/gaborage/go-bricks/issues/2257)) ([7fc23fd](https://github.com/gaborage/go-bricks/commit/7fc23fd50483a4c4ce06b23a10fa69d9810d3077))
* **messaging:** mask the password in stream start errors ([#2259](https://github.com/gaborage/go-bricks/issues/2259)) ([3c5d70e](https://github.com/gaborage/go-bricks/commit/3c5d70ed5825b9ca0d1ab754cfd2da56c5dae72a))
* **messaging:** mask the query and misparsed userinfo in dial errors ([#2266](https://github.com/gaborage/go-bricks/issues/2266)) ([03dc32b](https://github.com/gaborage/go-bricks/commit/03dc32bd3ca4a0ce2431d9664c000482ebd54be0))
* **messaging:** mask URL text that AMQP and stream errors quote or echo ([#2267](https://github.com/gaborage/go-bricks/issues/2267)) ([48afed3](https://github.com/gaborage/go-bricks/commit/48afed351b4465a27b63e3a11d70d59f3b5d9588))
* **messaging:** pace the redial after an AMQP connection close ([#2154](https://github.com/gaborage/go-bricks/issues/2154)) ([4a9bbb0](https://github.com/gaborage/go-bricks/commit/4a9bbb0b23254d8e51dc9d19c044d5cc07c3d269))
* **messaging:** render broker_url and stream uri in one posture ([#2268](https://github.com/gaborage/go-bricks/issues/2268)) ([393f231](https://github.com/gaborage/go-bricks/commit/393f231cda3d107dacd90a9d846411539a0de445))
* **migration:** hold tenant IDs to the framework tenant-ID grammar ([#2289](https://github.com/gaborage/go-bricks/issues/2289)) ([c24b8be](https://github.com/gaborage/go-bricks/commit/c24b8be58c8bc02e311237c48be2564bb90c9de6))
* **migration:** run a type-less tenant with the runner's vendor ([#2153](https://github.com/gaborage/go-bricks/issues/2153)) ([4f6f8c0](https://github.com/gaborage/go-bricks/commit/4f6f8c03f803ebb77d45842969497b7abcc8f635))
* **multitenant:** enforce the fixed tenant-ID grammar at the write doors ([#2290](https://github.com/gaborage/go-bricks/issues/2290)) ([526fe86](https://github.com/gaborage/go-bricks/commit/526fe867b41c5faeab4775373433640dceaac2e6))
* **multitenant:** fold the host's case before the subdomain match ([#2288](https://github.com/gaborage/go-bricks/issues/2288)) ([6eaa649](https://github.com/gaborage/go-bricks/commit/6eaa649544827901f497cc6b8eb236fa87864c5d))
* **multitenant:** read the routed path in PathResolver ([0903e48](https://github.com/gaborage/go-bricks/commit/0903e48188104187ed475c251b63345f22ea02a6))
* **scheduler:** stop echoing the job id in an unknown-job 404 ([#2230](https://github.com/gaborage/go-bricks/issues/2230)) ([01d2071](https://github.com/gaborage/go-bricks/commit/01d207180015dbbf7ce483664b6756570876cb98))
* **server:** answer 413 BODY_TOO_LARGE for every over-limit body ([#2206](https://github.com/gaborage/go-bricks/issues/2206)) ([25195a9](https://github.com/gaborage/go-bricks/commit/25195a9ee571697d608ec19c99aad4603c9b3960))
* **server:** bind every admitted JSON media type through one decoder ([#2249](https://github.com/gaborage/go-bricks/issues/2249)) ([424a51e](https://github.com/gaborage/go-bricks/commit/424a51e99c31b2ab1ca3967c8c9fde526f6a5381))
* **server:** bind every non-body field only from its own source ([0903e48](https://github.com/gaborage/go-bricks/commit/0903e48188104187ed475c251b63345f22ea02a6))
* **server:** default server.timeout.idle to 75s, above the ALB's 60s ([#2149](https://github.com/gaborage/go-bricks/issues/2149)) ([c1113c7](https://github.com/gaborage/go-bricks/commit/c1113c7f7d47b9e531c7cd0a938ee4bc4d8e6fcd))
* **server:** describe a route only when one admission step admits it ([#2240](https://github.com/gaborage/go-bricks/issues/2240)) ([08f3cab](https://github.com/gaborage/go-bricks/commit/08f3cabd61591d55b53c0c193cf5e525c67faaee))
* **server:** keep the access line when a request's severity escalates ([#2323](https://github.com/gaborage/go-bricks/issues/2323)) ([7263b17](https://github.com/gaborage/go-bricks/commit/7263b178b95ab0ece54a5974e95685e95cfc47bb))
* **server:** key inline-verb routes the way echo v5.4.1 does ([#2203](https://github.com/gaborage/go-bricks/issues/2203)) ([4eeee15](https://github.com/gaborage/go-bricks/commit/4eeee15349015370eb5323d5d9a46c62e91bea16))
* **server:** key the global rate limiter on client IP only ([#2285](https://github.com/gaborage/go-bricks/issues/2285)) ([6365413](https://github.com/gaborage/go-bricks/commit/63654132e6159a11f097e9a2954e031d4c2e6698)), closes [#2167](https://github.com/gaborage/go-bricks/issues/2167)
* **server:** log the status the client received for handler errors ([#2339](https://github.com/gaborage/go-bricks/issues/2339)) ([d19009f](https://github.com/gaborage/go-bricks/commit/d19009f40d52a3641e09294d229820f4776887d5)), closes [#2213](https://github.com/gaborage/go-bricks/issues/2213)
* **server:** refuse a well-formed unknown tenant as 400, not 500 ([#2292](https://github.com/gaborage/go-bricks/issues/2292)) ([c72d80c](https://github.com/gaborage/go-bricks/commit/c72d80cec8feced4a5703ed5c30a3b40da0b0085))
* **server:** refuse reserved engine methods at framework-built doors ([#2242](https://github.com/gaborage/go-bricks/issues/2242)) ([2721072](https://github.com/gaborage/go-bricks/commit/2721072dd2402d6566c23275579b4582aefd25fe))
* **server:** render inbound paths from the matched route template ([#2324](https://github.com/gaborage/go-bricks/issues/2324)) ([0d3097e](https://github.com/gaborage/go-bricks/commit/0d3097e6ad4f4d54cd1ef0159cfc9dd5154a91fd))
* **server:** render unknown request methods as _OTHER on every sink ([0903e48](https://github.com/gaborage/go-bricks/commit/0903e48188104187ed475c251b63345f22ea02a6))
* **server:** require a tenant existence check from server.TenantMiddleware ([#2343](https://github.com/gaborage/go-bricks/issues/2343)) ([19a671b](https://github.com/gaborage/go-bricks/commit/19a671b1093f7cadc3fb517df62248274fbcb523))
* **server:** reserve /_sys and debug roots for framework routes ([#2331](https://github.com/gaborage/go-bricks/issues/2331)) ([26452d4](https://github.com/gaborage/go-bricks/commit/26452d4260ba2c6e34c83bf0e12811daee45445d))
* **server:** seal test context option as TestContextSeeder (ADR-165) ([#2315](https://github.com/gaborage/go-bricks/issues/2315)) ([a3fb75f](https://github.com/gaborage/go-bricks/commit/a3fb75fe8bfd161e7f2a326646127adf2836cab9))
* **server:** skip the path tenant on framework /_sys and debug routes ([#2327](https://github.com/gaborage/go-bricks/issues/2327)) ([bddd046](https://github.com/gaborage/go-bricks/commit/bddd046664c8785f30f4f3706493dd1c24e78609))
* **server:** unexport SetupMiddlewares ([#2320](https://github.com/gaborage/go-bricks/issues/2320)) ([a6e8418](https://github.com/gaborage/go-bricks/commit/a6e84182c5a5f14b5d29fa96d7f48708b9a1af21))
* **server:** write a path-read tenant only when the store holds it ([#2332](https://github.com/gaborage/go-bricks/issues/2332)) ([e7231fd](https://github.com/gaborage/go-bricks/commit/e7231fd7ae8f47b8bc3551caf8c82a5f59fdd89f))
* **streams:** adopt stream client v1.9.0 and own reconnect backoff ([#2140](https://github.com/gaborage/go-bricks/issues/2140)) ([8a99a20](https://github.com/gaborage/go-bricks/commit/8a99a206d52a5e36ab1861e8cedda22abb30c8cb))
* **streams:** keep shutdown quiet about a lost handle's second close ([#2208](https://github.com/gaborage/go-bricks/issues/2208)) ([51066af](https://github.com/gaborage/go-bricks/commit/51066af035fe8d01f3a3dcff79b9c602d24fbfa3))


### Changed

* **database:** extract the credential-URL renderer into internal/credurl ([#2243](https://github.com/gaborage/go-bricks/issues/2243)) ([18c2c80](https://github.com/gaborage/go-bricks/commit/18c2c801c15b2df80c9aea4779af09e5e52e223e))
* **database:** judge every compare operand in one place ([#2246](https://github.com/gaborage/go-bricks/issues/2246)) ([cb4b15a](https://github.com/gaborage/go-bricks/commit/cb4b15a84fbaa84fe0b426966ec22c800a58c492))
* **database:** list and value positions ask the operand judge ([#2250](https://github.com/gaborage/go-bricks/issues/2250)) ([cd3e563](https://github.com/gaborage/go-bricks/commit/cd3e563142bff7279a006c324d52207e94c5bece))
* **lint:** forbid inbound url and path-value reads repo-wide ([#2321](https://github.com/gaborage/go-bricks/issues/2321)) ([3dd8a94](https://github.com/gaborage/go-bricks/commit/3dd8a9474cbf7f9f41678d9019651b46927a5937))
* **server:** add the mask table for masked route templates ([#2233](https://github.com/gaborage/go-bricks/issues/2233)) ([c42b5e7](https://github.com/gaborage/go-bricks/commit/c42b5e738ae1779644fd325728b873348d2fcde0))
* **server:** build every framework engine on the masking router ([#2314](https://github.com/gaborage/go-bricks/issues/2314)) ([f4a1163](https://github.com/gaborage/go-bricks/commit/f4a11637784f5ca0b6b356e25615b3673c1731f0))
* **server:** extract the client address once per request ([#2325](https://github.com/gaborage/go-bricks/issues/2325)) ([6ae2ef9](https://github.com/gaborage/go-bricks/commit/6ae2ef9314484e38cc1d6f02903c21304d108316))
* **server:** move the route grammar scanner to its own file ([#2252](https://github.com/gaborage/go-bricks/issues/2252)) ([26a5985](https://github.com/gaborage/go-bricks/commit/26a5985043194ad2b0d49882b952aa497ea6917a))
* **server:** router that learns each template's masked rendering ([#2234](https://github.com/gaborage/go-bricks/issues/2234)) ([3ff8bf2](https://github.com/gaborage/go-bricks/commit/3ff8bf2f4e5626b7a1d2299c03e9df99a776cd5f))
* **streams:** defer stream re-creation and drop the reattach seam ([#2150](https://github.com/gaborage/go-bricks/issues/2150)) ([a82e882](https://github.com/gaborage/go-bricks/commit/a82e882031327262c8694460d650028b58f4c0f9))

## [0.72.0](https://github.com/gaborage/go-bricks/compare/v0.71.1...v0.72.0) (2026-10-15)


### ⚠ BREAKING CHANGES

* **database:** refuse an aliased RawExpression at a jf value door ([#2127](https://github.com/gaborage/go-bricks/issues/2127))
* **database:** route InSubquery through the subquery placeholder guard ([#2123](https://github.com/gaborage/go-bricks/issues/2123))
* **inbox:** report the hold drain once per summary window ([#2114](https://github.com/gaborage/go-bricks/issues/2114))
* **config:** judge seal selectors from every layer before the merge ([#2071](https://github.com/gaborage/go-bricks/issues/2071))
* **config:** refuse a malformed keystore generation name at Validate ([#2067](https://github.com/gaborage/go-bricks/issues/2067))
* **config:** refuse sequences under keystore.keys and seal selectors ([#2066](https://github.com/gaborage/go-bricks/issues/2066))
* **migrate:** decode --source-config with the framework's own decoder ([#2065](https://github.com/gaborage/go-bricks/issues/2065))
* **config:** read seal selectors and keystore Unmarshal doors as trees ([#2064](https://github.com/gaborage/go-bricks/issues/2064))
* **config:** refuse junk and quoted dotted keys under keystore.keys ([#2063](https://github.com/gaborage/go-bricks/issues/2063))
* **config:** refuse cache.manager outside the root cache section ([#2054](https://github.com/gaborage/go-bricks/issues/2054))
* **migration:** refuse two tenants that resolve to one migration target ([#2020](https://github.com/gaborage/go-bricks/issues/2020))
* **messaging:** refuse dead-letter routes Validate can see drop ([#2030](https://github.com/gaborage/go-bricks/issues/2030))
* **observability:** keep UpDownCounters and gauges cumulative on delta ([#2012](https://github.com/gaborage/go-bricks/issues/2012))
* **jose/sealed:** refuse a clear case-fold twin of the subject on open ([#2014](https://github.com/gaborage/go-bricks/issues/2014))
* **messaging:** PublishSealed admits only a sign kid it holds privately ([#2017](https://github.com/gaborage/go-bricks/issues/2017))
* **messaging:** move the seal runtime to root internal, drop its doors ([#2013](https://github.com/gaborage/go-bricks/issues/2013))
* **server:** trust server.trustedproxies for X-Forwarded-Host ([#2018](https://github.com/gaborage/go-bricks/issues/2018))
* **multitenant:** believe X-Forwarded-Host only from a trusted peer ([#2015](https://github.com/gaborage/go-bricks/issues/2015))
* **observability:** honor parent sampling decisions ([#2000](https://github.com/gaborage/go-bricks/issues/2000))
* **observability:** keep OTLP/gRPC on TLS when env says insecure ([#1995](https://github.com/gaborage/go-bricks/issues/1995))
* **observability:** make OTLP/HTTP endpoint and TLS config authoritative ([#1994](https://github.com/gaborage/go-bricks/issues/1994))
* **observability:** reject malformed OTLP endpoints ([#1991](https://github.com/gaborage/go-bricks/issues/1991))

### Added

* **config:** accept dotted keystore.keys entry names (ADR-144) ([#2068](https://github.com/gaborage/go-bricks/issues/2068)) ([592e99c](https://github.com/gaborage/go-bricks/commit/592e99c0305a858478420a511961da49e130864c))
* **config:** accept dotted messaging.seal.active selectors (ADR-144) ([#2070](https://github.com/gaborage/go-bricks/issues/2070)) ([ec55d20](https://github.com/gaborage/go-bricks/commit/ec55d2077a219d75ec64b3b7eadb96001ada69f0))
* **config:** decode nested keystore.keys paths as dotted entry names ([#2062](https://github.com/gaborage/go-bricks/issues/2062)) ([6e6e8ac](https://github.com/gaborage/go-bricks/commit/6e6e8acc818e81f62b79b1c2762c12d0c25db344))
* **config:** name a missing source's variables; document ADR-144 ([#2072](https://github.com/gaborage/go-bricks/issues/2072)) ([88802e7](https://github.com/gaborage/go-bricks/commit/88802e7da68329aad5280ba43179ae23bbce7917))
* **config:** read seal selectors and keystore Unmarshal doors as trees ([#2064](https://github.com/gaborage/go-bricks/issues/2064)) ([f3579ed](https://github.com/gaborage/go-bricks/commit/f3579ed83fda9a39d24faf72d2795803e3189fb2))
* **database:** add AssertAllExpectationsMet and unify the no-rows hint ([#2033](https://github.com/gaborage/go-bricks/issues/2033)) ([a0c722a](https://github.com/gaborage/go-bricks/commit/a0c722ade7bb3840ca5d9d33116d576fe4cd813b))
* **database:** record BeginTx options and add WillFailBegin ([#2031](https://github.com/gaborage/go-bricks/issues/2031)) ([b1e88e6](https://github.com/gaborage/go-bricks/commit/b1e88e62327d83a339462313eb35580adccabf5f))
* **jose:** accept dotted kids; a dotted family takes a .v&lt;N&gt; marker ([#2059](https://github.com/gaborage/go-bricks/issues/2059)) ([e483ffa](https://github.com/gaborage/go-bricks/commit/e483ffacc88c7abfce791914ef9169f838002359))
* **keystore:** name the '-'/'.' look-alike when a key is not found ([#2060](https://github.com/gaborage/go-bricks/issues/2060)) ([51e110d](https://github.com/gaborage/go-bricks/commit/51e110d971f2564e6b08acfde5d9b397757da73e))
* **messaging:** opt-in at-least-once dead-lettering for DLQ queues ([#2025](https://github.com/gaborage/go-bricks/issues/2025)) ([5e4f149](https://github.com/gaborage/go-bricks/commit/5e4f149e409532b083419ddb6fa79630ad0e2937))
* **migrate:** add --shared-migrator to go-bricks-migrate ([#2023](https://github.com/gaborage/go-bricks/issues/2023)) ([851eb48](https://github.com/gaborage/go-bricks/commit/851eb487f5a71d4e537043e09c36d97760bdc913))
* **migrate:** add the shared-migrator env resolver and type guard ([#2021](https://github.com/gaborage/go-bricks/issues/2021)) ([d4305f7](https://github.com/gaborage/go-bricks/commit/d4305f74f499016eb2643ce5b8ccc039d5f79b08))
* **migration:** opt-in SCRAM-SHA-256 role passwords for PGRoleSpec ([#2028](https://github.com/gaborage/go-bricks/issues/2028)) ([d99f749](https://github.com/gaborage/go-bricks/commit/d99f749951d17e3954c42b07727570f43c0288e7))
* **multitenant:** ForEachTenant runs a sweep one lease scope per tenant ([#2032](https://github.com/gaborage/go-bricks/issues/2032)) ([415df12](https://github.com/gaborage/go-bricks/commit/415df1220cbe90314d34106dd8404b1742a6a67e))
* **observability:** add metrics.cardinalitylimit key ([#1997](https://github.com/gaborage/go-bricks/issues/1997)) ([9a34474](https://github.com/gaborage/go-bricks/commit/9a3447472dce223c9029c0fe581792cfab8e7f5a))
* **observability:** add metrics.max.batch.size export batching ([#1990](https://github.com/gaborage/go-bricks/issues/1990)) ([d2cccfa](https://github.com/gaborage/go-bricks/commit/d2cccfaea1b31d1a77877e8a14dedcb134369d24))
* **scheduler:** add edges, job state and metrics to Windowed jobs ([#2108](https://github.com/gaborage/go-bricks/issues/2108)) ([c996e5c](https://github.com/gaborage/go-bricks/commit/c996e5cc2f0f62e4203d9583ea722bcc1fff4749))
* **scheduler:** summarize Windowed fixed-rate jobs once per window ([#2107](https://github.com/gaborage/go-bricks/issues/2107)) ([82b0f7c](https://github.com/gaborage/go-bricks/commit/82b0f7ce17fb5b0343dc927ae292539532a2c1d9))
* **sealcli:** accept dotted generations; name the kid to pass ([#2061](https://github.com/gaborage/go-bricks/issues/2061)) ([7100fe0](https://github.com/gaborage/go-bricks/commit/7100fe0f8e63922a254f045570d2dd7c82c7b3af))


### Fixed

* **config:** add ResolveCacheSectionForKey, the cache connect door ([#2055](https://github.com/gaborage/go-bricks/issues/2055)) ([db10edd](https://github.com/gaborage/go-bricks/commit/db10edd36d521fda2087d045f394946a144ab4f1))
* **config:** apply cache-section defaults at the connect door ([#2056](https://github.com/gaborage/go-bricks/issues/2056)) ([f684660](https://github.com/gaborage/go-bricks/commit/f684660e8e8e89b45f9aa0e010cb38efe666cd5a))
* **config:** judge seal selectors from every layer before the merge ([#2071](https://github.com/gaborage/go-bricks/issues/2071)) ([00e43b0](https://github.com/gaborage/go-bricks/commit/00e43b0f573ad69eacb60c0e1cb1e1224faf76b0))
* **config:** refuse a malformed keystore generation name at Validate ([#2067](https://github.com/gaborage/go-bricks/issues/2067)) ([5384158](https://github.com/gaborage/go-bricks/commit/53841585da2b193f8b515124ce6fea5db812f7fa))
* **config:** refuse cache.manager outside the root cache section ([#2054](https://github.com/gaborage/go-bricks/issues/2054)) ([6095eba](https://github.com/gaborage/go-bricks/commit/6095eba1dab10b76cea5bbf256cb79212ad7c639))
* **config:** refuse junk and quoted dotted keys under keystore.keys ([#2063](https://github.com/gaborage/go-bricks/issues/2063)) ([f16c1c5](https://github.com/gaborage/go-bricks/commit/f16c1c567f69905c12587af0fb456fa35a42e796))
* **config:** refuse sequences under keystore.keys and seal selectors ([#2066](https://github.com/gaborage/go-bricks/issues/2066)) ([333e0ad](https://github.com/gaborage/go-bricks/commit/333e0ad098cea18e3c674c85ad66447e9f32e8be))
* **database:** keep a ? in a quoted PostgreSQL upsert insert key ([#2129](https://github.com/gaborage/go-bricks/issues/2129)) ([aede5c9](https://github.com/gaborage/go-bricks/commit/aede5c9d3e40618dfdd8d98a62ff25c3ed52efa2))
* **database:** refuse an aliased RawExpression at a jf value door ([#2127](https://github.com/gaborage/go-bricks/issues/2127)) ([1e43eb6](https://github.com/gaborage/go-bricks/commit/1e43eb65fb6fecdf42d74774936dac2fdab69c3a))
* **database:** refuse RawExpression at f value doors, splice in upserts ([#2126](https://github.com/gaborage/go-bricks/issues/2126)) ([9288362](https://github.com/gaborage/go-bricks/commit/92883628ae2aa8d9833f63d01eeac7357fbcac3d))
* **database:** route InSubquery through the subquery placeholder guard ([#2123](https://github.com/gaborage/go-bricks/issues/2123)) ([a407f5a](https://github.com/gaborage/go-bricks/commit/a407f5a208c40c7c042e21839689448456cb577f))
* **database:** stop the IN doors panicking on scalars and expressions ([#2125](https://github.com/gaborage/go-bricks/issues/2125)) ([ad9adb3](https://github.com/gaborage/go-bricks/commit/ad9adb384a989b766912419c1da0b92c00436e66))
* **deps:** bump golang.org/x/net to v0.60.0 and Go to 1.27.2 ([#2086](https://github.com/gaborage/go-bricks/issues/2086)) ([fd2ed27](https://github.com/gaborage/go-bricks/commit/fd2ed272de3a46f009bbca08a0fafb64c3faea9a))
* **deps:** bump OpenTelemetry Go to v1.47.0 with stable logs ([#1983](https://github.com/gaborage/go-bricks/issues/1983)) ([2267c82](https://github.com/gaborage/go-bricks/commit/2267c82e613bc3b6ea83e7e39173c523ac675978))
* **deps:** update aws-sdk-go-v2 monorepo ([#2073](https://github.com/gaborage/go-bricks/issues/2073)) ([319a935](https://github.com/gaborage/go-bricks/commit/319a935b24f0be3246ce503e2fb27968570d4a59))
* **deps:** update aws-sdk-go-v2 monorepo ([#2081](https://github.com/gaborage/go-bricks/issues/2081)) ([c39bfbc](https://github.com/gaborage/go-bricks/commit/c39bfbc8dc0e76e7dc3b0e035686ed7578fb208c))
* **deps:** update framework and migration tool dependencies ([#2053](https://github.com/gaborage/go-bricks/issues/2053)) ([7eb758c](https://github.com/gaborage/go-bricks/commit/7eb758c7ab193cf221f4bf5f2bae5a1feadb0d97))
* **deps:** update Go modules and CI tool pins ([#2117](https://github.com/gaborage/go-bricks/issues/2117)) ([50820b0](https://github.com/gaborage/go-bricks/commit/50820b01acbe23329b0638ec4f492c5561f163e3))
* **deps:** update module github.com/alicebob/miniredis/v2 to v2.40.0 ([#2084](https://github.com/gaborage/go-bricks/issues/2084)) ([8cfb522](https://github.com/gaborage/go-bricks/commit/8cfb522fbbaa7d6f9597307840d203274a907201))
* **deps:** update module github.com/fxamacker/cbor/v2 to v2.9.6 ([#2074](https://github.com/gaborage/go-bricks/issues/2074)) ([e03e9f1](https://github.com/gaborage/go-bricks/commit/e03e9f1d983720f5a24a39bc3aa3ad4bf2ea59c5))
* **deps:** update module github.com/knadh/koanf/v2 to v2.3.8 ([#2079](https://github.com/gaborage/go-bricks/issues/2079)) ([0b91a65](https://github.com/gaborage/go-bricks/commit/0b91a6547a2fc041e83f73f58e2e72b1b20a972d))
* **deps:** update module golang.org/x/sync to v0.24.0 ([#2082](https://github.com/gaborage/go-bricks/issues/2082)) ([6b7b38c](https://github.com/gaborage/go-bricks/commit/6b7b38cf4e1031eb1be2cabca2e90bec2d9fe0f3))
* **deps:** update module golang.org/x/term to v0.47.0 ([#2083](https://github.com/gaborage/go-bricks/issues/2083)) ([18b688d](https://github.com/gaborage/go-bricks/commit/18b688d545d455f4aba5d22a4e1cfcec6166478f))
* **deps:** update module software.sslmate.com/src/go-pkcs12 to v0.7.4 ([#2085](https://github.com/gaborage/go-bricks/issues/2085)) ([6869cf3](https://github.com/gaborage/go-bricks/commit/6869cf37613c822a2b032fc7ee88977de1bce3f7))
* **inbox:** report the hold drain once per summary window ([#2114](https://github.com/gaborage/go-bricks/issues/2114)) ([d1e68f4](https://github.com/gaborage/go-bricks/commit/d1e68f4e1af77b5bae8d7bb879d5f323426b6335))
* **jose/sealed:** refuse a clear case-fold twin of the subject on open ([#2014](https://github.com/gaborage/go-bricks/issues/2014)) ([6408053](https://github.com/gaborage/go-bricks/commit/6408053ffd45597cd1ab6f14c7573cc656b1ebeb))
* **logger:** write log routing first and own the 128-attribute cap ([#2103](https://github.com/gaborage/go-bricks/issues/2103)) ([ba4b4e3](https://github.com/gaborage/go-bricks/commit/ba4b4e3e86714c52073a114c2c615891addde4c6))
* **messaging:** give shared tenancy the single-tenant publisher defaults ([#2026](https://github.com/gaborage/go-bricks/issues/2026)) ([2bd6a04](https://github.com/gaborage/go-bricks/commit/2bd6a046a24c712717a04df373766303b18e2049))
* **messaging:** move the seal runtime to root internal, drop its doors ([#2013](https://github.com/gaborage/go-bricks/issues/2013)) ([db41ba4](https://github.com/gaborage/go-bricks/commit/db41ba43e59c7ed7d35b2e2657ad46eeb2d7d3b1))
* **messaging:** PublishSealed admits only a sign kid it holds privately ([#2017](https://github.com/gaborage/go-bricks/issues/2017)) ([bf0c2ac](https://github.com/gaborage/go-bricks/commit/bf0c2acb39e973f2983eb3aea619e79562f10207))
* **messaging:** refuse dead-letter routes Validate can see drop ([#2030](https://github.com/gaborage/go-bricks/issues/2030)) ([28bf875](https://github.com/gaborage/go-bricks/commit/28bf875ba784fbe8857ef18d2a62c519b396dbf7))
* **messaging:** start the hold replay consume span as a linked root ([#2105](https://github.com/gaborage/go-bricks/issues/2105)) ([eaa97c1](https://github.com/gaborage/go-bricks/commit/eaa97c17999e8894848785a145d06769742358ae))
* **migrate:** decode --source-config with the framework's own decoder ([#2065](https://github.com/gaborage/go-bricks/issues/2065)) ([ff85d1d](https://github.com/gaborage/go-bricks/commit/ff85d1dc99484fb43e57be796c5c4cbc09433530))
* **migration:** export audit log records as action logs ([#1998](https://github.com/gaborage/go-bricks/issues/1998)) ([f6e63d5](https://github.com/gaborage/go-bricks/commit/f6e63d54fda74db4abea4a57df89c67108edd29e))
* **migration:** refuse two tenants that resolve to one migration target ([#2020](https://github.com/gaborage/go-bricks/issues/2020)) ([6c06b9c](https://github.com/gaborage/go-bricks/commit/6c06b9cc43a4f82b28e697d0dec33f7f4a28bf45))
* **multitenant:** believe X-Forwarded-Host only from a trusted peer ([#2015](https://github.com/gaborage/go-bricks/issues/2015)) ([17ec6b2](https://github.com/gaborage/go-bricks/commit/17ec6b264744571a16a8558fd649520b821232dd))
* **observability:** honor parent sampling decisions ([#2000](https://github.com/gaborage/go-bricks/issues/2000)) ([cae7e3d](https://github.com/gaborage/go-bricks/commit/cae7e3d15aa31252a59cb0211b9bc6aa919b4291))
* **observability:** honor path-bearing OTLP/HTTP endpoints ([#1989](https://github.com/gaborage/go-bricks/issues/1989)) ([97fe3f0](https://github.com/gaborage/go-bricks/commit/97fe3f0e5b5cff9f5ce8f52d2bb08d67be802a71))
* **observability:** keep OTLP/gRPC on TLS when env says insecure ([#1995](https://github.com/gaborage/go-bricks/issues/1995)) ([d1cacb0](https://github.com/gaborage/go-bricks/commit/d1cacb0a577d8b15df10a8f5c2e2bcb67394930b))
* **observability:** keep UpDownCounters and gauges cumulative on delta ([#2012](https://github.com/gaborage/go-bricks/issues/2012)) ([9804052](https://github.com/gaborage/go-bricks/commit/9804052d8b61259aa2b882e4ea5cb6d764dd628c))
* **observability:** make OTLP/HTTP endpoint and TLS config authoritative ([#1994](https://github.com/gaborage/go-bricks/issues/1994)) ([c0fcc39](https://github.com/gaborage/go-bricks/commit/c0fcc3977d5529f4055c70ae63d1893e66061035))
* **observability:** read runtime metrics fresh on every export ([#2094](https://github.com/gaborage/go-bricks/issues/2094)) ([3c9df95](https://github.com/gaborage/go-bricks/commit/3c9df95e49790024b384c7af27fe4ea34c9130b4))
* **observability:** reject malformed OTLP endpoints ([#1991](https://github.com/gaborage/go-bricks/issues/1991)) ([e00af08](https://github.com/gaborage/go-bricks/commit/e00af08026a1198aae4b5ce697a9f43b5c41f77b))
* **observability:** wait for spawned goroutines to exit in cleanup ([#2106](https://github.com/gaborage/go-bricks/issues/2106)) ([b2dc66a](https://github.com/gaborage/go-bricks/commit/b2dc66a221b77533f07344984cd946c7cd8681e0))
* **outbox:** register the relay as a scheduler.Windowed job ([#2111](https://github.com/gaborage/go-bricks/issues/2111)) ([504b498](https://github.com/gaborage/go-bricks/commit/504b498d8026de3a0649c61d8ac98693ce833fc7))
* **resourcepool:** waiters woke before displaced resources closed ([#2008](https://github.com/gaborage/go-bricks/issues/2008)) ([923541e](https://github.com/gaborage/go-bricks/commit/923541e750a4d134be336655eb8afab62bd91c2e))
* **scheduler:** stamp job summary correlation_id and real traceparent ([#2102](https://github.com/gaborage/go-bricks/issues/2102)) ([f0a916b](https://github.com/gaborage/go-bricks/commit/f0a916bc7841153a83359fcc16894ee9e5748f23))
* **server:** trust server.trustedproxies for X-Forwarded-Host ([#2018](https://github.com/gaborage/go-bricks/issues/2018)) ([7d3c330](https://github.com/gaborage/go-bricks/commit/7d3c3300f7774becc8511819bfd94dcaa6dcbebf))


### Changed

* **cache:** move the cache/redis endpoint rules into redisrules ([#2075](https://github.com/gaborage/go-bricks/issues/2075)) ([6ab3804](https://github.com/gaborage/go-bricks/commit/6ab3804cfe8d474d4ac81f79515d96c5e5403fd1))
* **config:** check Redis endpoints through redisrules ([#2076](https://github.com/gaborage/go-bricks/issues/2076)) ([6e5471f](https://github.com/gaborage/go-bricks/commit/6e5471f2fa11aaf98ba0b01f5de4a840142bbad6))
* consolidate semconv imports on v1.43.0 ([#1984](https://github.com/gaborage/go-bricks/issues/1984)) ([3dd9271](https://github.com/gaborage/go-bricks/commit/3dd9271b7cd32f2367f2a8abddbcfbf9e3392c9f))
* **inbox:** project hold drain outcomes into a sink ([#2113](https://github.com/gaborage/go-bricks/issues/2113)) ([abd57e9](https://github.com/gaborage/go-bricks/commit/abd57e9de2ec95fd6306387d027557771fd6c182))
* **keyname:** add the dotted-name rules ADR-144 judges names by ([#2058](https://github.com/gaborage/go-bricks/issues/2058)) ([3a80c24](https://github.com/gaborage/go-bricks/commit/3a80c24b9b9e76e2a2d9b087c752d22efa0a3668))
* **keystore:** one key-name grammar package ([#2047](https://github.com/gaborage/go-bricks/issues/2047)) ([528932c](https://github.com/gaborage/go-bricks/commit/528932c90bb63400e28ffc144f97f41584b9bd67))
* **messaging:** add a private AMQP topic-pattern matcher ([#2029](https://github.com/gaborage/go-bricks/issues/2029)) ([6099e2f](https://github.com/gaborage/go-bricks/commit/6099e2fece4ff8b4dd00b6510655465025daaa5e))
* **migration:** add the per-run migration target key and claim set ([#2016](https://github.com/gaborage/go-bricks/issues/2016)) ([ad57710](https://github.com/gaborage/go-bricks/commit/ad577102958009478468254f09157831d2080ce4))
* **migration:** add the SCRAM-SHA-256 verifier for role passwords ([#2024](https://github.com/gaborage/go-bricks/issues/2024)) ([ad69749](https://github.com/gaborage/go-bricks/commit/ad69749866015f9302dea2dd01eec1d0af5e811f))
* **outbox:** report each relay cycle through a counter sink ([#2110](https://github.com/gaborage/go-bricks/issues/2110)) ([2bda772](https://github.com/gaborage/go-bricks/commit/2bda7722d73d6851998bd9bb4eb06890b7475a34))

## [0.71.1](https://github.com/gaborage/go-bricks/compare/v0.71.0...v0.71.1) (2026-10-03)


### Fixed

* **logger:** mask values logged through pointers and string slices ([25ae805](https://github.com/gaborage/go-bricks/commit/25ae805dc0648f1fa04949d831e7effd195842bf))

## [0.71.0](https://github.com/gaborage/go-bricks/compare/v0.70.0...v0.71.0) (2026-10-03)


### ⚠ BREAKING CHANGES

* **messaging,testing:** drop Client.Consume and unused test consts ([#1949](https://github.com/gaborage/go-bricks/issues/1949))
* **httpclient:** remove trace forwarders and IsJOSEError ([#1948](https://github.com/gaborage/go-bricks/issues/1948))
* **app:** remove hypothetical public seams from app ([#1938](https://github.com/gaborage/go-bricks/issues/1938))
* **database:** remove TrackedDB and the *sql.DB tracking wrapper ([#1940](https://github.com/gaborage/go-bricks/issues/1940))
* **database:** remove dead tracking re-exports ([#1939](https://github.com/gaborage/go-bricks/issues/1939))
* **logger,app,server,database:** remove compatibility shims ([#1935](https://github.com/gaborage/go-bricks/issues/1935))

### Fixed

* **app:** remove hypothetical public seams from app ([#1938](https://github.com/gaborage/go-bricks/issues/1938)) ([8fd1285](https://github.com/gaborage/go-bricks/commit/8fd12856179a2c45697783e8ca8656d97e173720))
* **database:** remove dead tracking re-exports ([#1939](https://github.com/gaborage/go-bricks/issues/1939)) ([c0a2796](https://github.com/gaborage/go-bricks/commit/c0a279600732811b7fb4f2a11b130c5d7cfb4203))
* **database:** remove TrackedDB and the *sql.DB tracking wrapper ([#1940](https://github.com/gaborage/go-bricks/issues/1940)) ([9106519](https://github.com/gaborage/go-bricks/commit/9106519ead3cc09237de3e7431cd89c3df45ba66))
* **httpclient:** remove trace forwarders and IsJOSEError ([#1948](https://github.com/gaborage/go-bricks/issues/1948)) ([748c590](https://github.com/gaborage/go-bricks/commit/748c5902d97d237421194e07d1e7598f55acaf28))
* **logger,app,server,database:** remove compatibility shims ([#1935](https://github.com/gaborage/go-bricks/issues/1935)) ([c3d791e](https://github.com/gaborage/go-bricks/commit/c3d791e69218c80dbf76bf508797c2081d378c88))
* **messaging,testing:** drop Client.Consume and unused test consts ([#1949](https://github.com/gaborage/go-bricks/issues/1949)) ([b4ca1fb](https://github.com/gaborage/go-bricks/commit/b4ca1fb2f928aa2d2b69426d298dccef7f9e816f))
* **resourcepool:** reserve a create's seed lease for every waiter ([#1976](https://github.com/gaborage/go-bricks/issues/1976)) ([0a1ca46](https://github.com/gaborage/go-bricks/commit/0a1ca46ba5b092f7c57ec39c96f309a1851d3380))


### Changed

* collapse single-adapter internal seams ([#1936](https://github.com/gaborage/go-bricks/issues/1936)) ([3ce6cec](https://github.com/gaborage/go-bricks/commit/3ce6cec8f81613f0559174aa74de3b52c2c334be))
* delete dead internal packages and test-only leftovers ([#1934](https://github.com/gaborage/go-bricks/issues/1934)) ([7c63ddb](https://github.com/gaborage/go-bricks/commit/7c63ddb6b02f719d347e78fb6cd9681deec1f658))
* **resourcepool:** drop the churn retry now creates cannot miss ([#1977](https://github.com/gaborage/go-bricks/issues/1977)) ([cadeb1c](https://github.com/gaborage/go-bricks/commit/cadeb1c1df365080e7542012ef4e95950b56d409))

## [0.70.0](https://github.com/gaborage/go-bricks/compare/v0.69.0...v0.70.0) (2026-10-01)


### ⚠ BREAKING CHANGES

* **server:** instrument HTTP with echo-otel/v5 ([#1923](https://github.com/gaborage/go-bricks/issues/1923))
* **app:** mark per-tenant messaging with no tenant broker unavailable ([#1876](https://github.com/gaborage/go-bricks/issues/1876))
* **messaging:** stop consumers within the caller's context ([#1896](https://github.com/gaborage/go-bricks/issues/1896))
* **messaging:** return the jti Publisher.Seal signs ([#1907](https://github.com/gaborage/go-bricks/issues/1907))
* **outbox:** decide the shared ledger's broker check from the plan ([#1875](https://github.com/gaborage/go-bricks/issues/1875))
* **httpclient:** refuse a credentialed https-to-http redirect client-wide ([#1889](https://github.com/gaborage/go-bricks/issues/1889))
* **httpclient:** make a JOSE-rejected 2xx terminal and keep its type ([#1888](https://github.com/gaborage/go-bricks/issues/1888))
* **outbox:** decide the per-tenant ledger's broker check from the plan ([#1871](https://github.com/gaborage/go-bricks/issues/1871))
* **app:** decide resource availability from what the control-plane key holds ([#1864](https://github.com/gaborage/go-bricks/issues/1864))
* **app:** require source.type to agree with the resource source ([#1859](https://github.com/gaborage/go-bricks/issues/1859))

### Added

* **auth:** let NewVerifier start without its issuer key set ([#1890](https://github.com/gaborage/go-bricks/issues/1890)) ([0db7d96](https://github.com/gaborage/go-bricks/commit/0db7d96cae5a0909e77f7b634f59df6bd739bf03))
* **auth:** record verification metrics on resolver-backed verifiers ([#1886](https://github.com/gaborage/go-bricks/issues/1886)) ([d96f02c](https://github.com/gaborage/go-bricks/commit/d96f02c76d7031f69ea50bea7dcd4a691fe00adc))
* **database:** let a caller declare a driver error as expected ([#1906](https://github.com/gaborage/go-bricks/issues/1906)) ([39453a7](https://github.com/gaborage/go-bricks/commit/39453a7b56931dc4b8ae9b335b7b336d83854631))
* **jose:** verify a sealed body without decrypting it ([#1893](https://github.com/gaborage/go-bricks/issues/1893)) ([b2fc442](https://github.com/gaborage/go-bricks/commit/b2fc4428e4fce3b0a69298715513a721f5a0a735))
* **messaging:** republish stored sealed bytes through a verified door ([#1908](https://github.com/gaborage/go-bricks/issues/1908)) ([ea56f26](https://github.com/gaborage/go-bricks/commit/ea56f260683551f3d859c185dabed461db0e2e27))
* **server:** run a leaf-validation hook on app-terminated mTLS ([#1891](https://github.com/gaborage/go-bricks/issues/1891)) ([b4c86bc](https://github.com/gaborage/go-bricks/commit/b4c86bc53823b04f57d7adde7990a159e2050864))
* **server:** verify client certificates on the app-terminated listener ([#1885](https://github.com/gaborage/go-bricks/issues/1885)) ([4a03e08](https://github.com/gaborage/go-bricks/commit/4a03e0822f3c605730a5b59db9b061e8927ca132))


### Fixed

* **app:** decide resource availability from what the control-plane key holds ([#1864](https://github.com/gaborage/go-bricks/issues/1864)) ([8a6eb47](https://github.com/gaborage/go-bricks/commit/8a6eb477538d80ddf9efd78db2f77cf72de67516))
* **app:** mark per-tenant messaging with no tenant broker unavailable ([#1876](https://github.com/gaborage/go-bricks/issues/1876)) ([a225b45](https://github.com/gaborage/go-bricks/commit/a225b45885a6086683a6be3283e6deea7c8ce930))
* **app:** require source.type to agree with the resource source ([#1859](https://github.com/gaborage/go-bricks/issues/1859)) ([e33090c](https://github.com/gaborage/go-bricks/commit/e33090c356100bcb4807c3688a7b9c910f1f503e))
* **httpclient:** make a JOSE-rejected 2xx terminal and keep its type ([#1888](https://github.com/gaborage/go-bricks/issues/1888)) ([ae89b84](https://github.com/gaborage/go-bricks/commit/ae89b8447aaf89ce1d3a47ce99320c9d351c8a23))
* **httpclient:** refuse a credentialed https-to-http redirect client-wide ([#1889](https://github.com/gaborage/go-bricks/issues/1889)) ([4baa4f2](https://github.com/gaborage/go-bricks/commit/4baa4f2f5b93b399e083941f6ecdac0e41eba53e))
* **messaging:** keep the reconnect goroutine quiet after Close ([#1912](https://github.com/gaborage/go-bricks/issues/1912)) ([c6c2ff7](https://github.com/gaborage/go-bricks/commit/c6c2ff7211b25ccd612b197ba0ee1c433d3eeebb))
* **messaging:** return the jti Publisher.Seal signs ([#1907](https://github.com/gaborage/go-bricks/issues/1907)) ([56794b4](https://github.com/gaborage/go-bricks/commit/56794b49f06584a2211e9cf166833ab4870ce36b))
* **messaging:** stop consumers within the caller's context ([#1896](https://github.com/gaborage/go-bricks/issues/1896)) ([558b921](https://github.com/gaborage/go-bricks/commit/558b9215c1afb36999c79c67569ef28a847c3d03))
* **outbox:** decide the per-tenant ledger's broker check from the plan ([#1871](https://github.com/gaborage/go-bricks/issues/1871)) ([266bd37](https://github.com/gaborage/go-bricks/commit/266bd3746d929dbd8c0d8656679deaf167786dd7))
* **outbox:** decide the shared ledger's broker check from the plan ([#1875](https://github.com/gaborage/go-bricks/issues/1875)) ([467549e](https://github.com/gaborage/go-bricks/commit/467549e58e1d86228c49edec9184c890d7662062))
* **outbox:** declare the leader lock and inbox duplicates expected ([#1910](https://github.com/gaborage/go-bricks/issues/1910)) ([209eef5](https://github.com/gaborage/go-bricks/commit/209eef5560e51ef4dca30815a340b8bad146e22f))
* **server:** instrument HTTP with echo-otel/v5 ([#1923](https://github.com/gaborage/go-bricks/issues/1923)) ([4f3c26a](https://github.com/gaborage/go-bricks/commit/4f3c26a818501985590268077c478d5ccd8d2cac))
* **server:** trust X-Forwarded-Proto only from server.trustedproxies ([#1922](https://github.com/gaborage/go-bricks/issues/1922)) ([cf586e2](https://github.com/gaborage/go-bricks/commit/cf586e2db6c00e70ea3e5bcd9710d8e42527a16a))


### Changed

* **app:** decide each resource kind's tenancy and presence once ([#1860](https://github.com/gaborage/go-bricks/issues/1860)) ([08ac8df](https://github.com/gaborage/go-bricks/commit/08ac8df2d1c765cefe4d9e7733f5eb96e24d5056))
* **app:** read database and cache decisions from the resource plan ([#1862](https://github.com/gaborage/go-bricks/issues/1862)) ([e4faefd](https://github.com/gaborage/go-bricks/commit/e4faefdbbbfb9e6b46e665ac7415d33daedd413f))
* **app:** read messaging, streams and sealing decisions from the resource plan ([#1863](https://github.com/gaborage/go-bricks/issues/1863)) ([a44c1a3](https://github.com/gaborage/go-bricks/commit/a44c1a3126a181af292c9037fa05b239cec0592f))
* **auth:** keep the jwks fetch failure's status and cause ([#1887](https://github.com/gaborage/go-bricks/issues/1887)) ([bea57bd](https://github.com/gaborage/go-bricks/commit/bea57bd862c374305b5a837f98ae81e55e637e4e))
* **messaging:** join a registry's consumer supervisors on stop ([#1894](https://github.com/gaborage/go-bricks/issues/1894)) ([411d027](https://github.com/gaborage/go-bricks/commit/411d027544934b10f6ddc5b340adfb2cae8c76f6))
* **messaging:** join the manager's consumers before closing clients ([#1895](https://github.com/gaborage/go-bricks/issues/1895)) ([4a5b5f3](https://github.com/gaborage/go-bricks/commit/4a5b5f3fa520c2b9936db63376fd189fbc57467b))

## [0.69.0](https://github.com/gaborage/go-bricks/compare/v0.68.0...v0.69.0) (2026-09-29)


### ⚠ BREAKING CHANGES

* **server:** reject non-struct request types at handler registration ([#1843](https://github.com/gaborage/go-bricks/issues/1843))
* **messaging:** fail a Mandatory publish the broker returns ([#1835](https://github.com/gaborage/go-bricks/issues/1835))
* **app:** answer /ready with status only ([#1832](https://github.com/gaborage/go-bricks/issues/1832))
* **server:** key duplicate routes by echo node identity ([#1824](https://github.com/gaborage/go-bricks/issues/1824))
* **server:** refuse duplicate routes without app ([#1823](https://github.com/gaborage/go-bricks/issues/1823))

### Added

* **app:** report readiness and manager counters as gauges ([#1820](https://github.com/gaborage/go-bricks/issues/1820)) ([36baecc](https://github.com/gaborage/go-bricks/commit/36baecc0f2ec7e326f2437c0fe79d8197359cd1b))
* **httpclient:** attach a bearer read from a token file at Build ([#1837](https://github.com/gaborage/go-bricks/issues/1837)) ([74221b5](https://github.com/gaborage/go-bricks/commit/74221b568d149be171d0056d54a4ba993c6d33c2))
* **httpclient:** re-read the bearer token file on an interval ([#1838](https://github.com/gaborage/go-bricks/issues/1838)) ([dec7bbb](https://github.com/gaborage/go-bricks/commit/dec7bbbf4210df3f01ecb12a9e030952c1047ed9))
* **messaging:** report a stream the broker lost ([#1830](https://github.com/gaborage/go-bricks/issues/1830)) ([de72866](https://github.com/gaborage/go-bricks/commit/de7286688394c464887a2f9705406463abcef1fd))


### Fixed

* **app:** answer /ready with status only ([#1832](https://github.com/gaborage/go-bricks/issues/1832)) ([7710ceb](https://github.com/gaborage/go-bricks/commit/7710ceb2e18a443596c13d2475abe7a764470244))
* **messaging:** fail a Mandatory publish the broker returns ([#1835](https://github.com/gaborage/go-bricks/issues/1835)) ([6880f15](https://github.com/gaborage/go-bricks/commit/6880f15098d4d0e8fb5537dc1a0ed17d8b6ed25d))
* **server:** key duplicate routes by echo node identity ([#1824](https://github.com/gaborage/go-bricks/issues/1824)) ([97c75ec](https://github.com/gaborage/go-bricks/commit/97c75ecb9414a2cf19ccda3538613705844943e7))
* **server:** log the path the router keyed on as url.path ([#1821](https://github.com/gaborage/go-bricks/issues/1821)) ([c6768da](https://github.com/gaborage/go-bricks/commit/c6768daaf1f905af0eaf797327e5ee6ccdc6ec96))
* **server:** refuse duplicate routes without app ([#1823](https://github.com/gaborage/go-bricks/issues/1823)) ([692ccf0](https://github.com/gaborage/go-bricks/commit/692ccf056169688b801e020fdee53712c105ef8f))
* **server:** reject non-struct request types at handler registration ([#1843](https://github.com/gaborage/go-bricks/issues/1843)) ([9d5584c](https://github.com/gaborage/go-bricks/commit/9d5584c0bd3d8532790fb17dfd93008ca2061e2a))
* **server:** report http.route on jose failures only when a route matched ([#1822](https://github.com/gaborage/go-bricks/issues/1822)) ([ce70be0](https://github.com/gaborage/go-bricks/commit/ce70be0b01e6ec3d1ec042354a0685f9de721348))


### Changed

* **messaging:** correlate broker returns with their publish ([#1834](https://github.com/gaborage/go-bricks/issues/1834)) ([59ac1be](https://github.com/gaborage/go-bricks/commit/59ac1be6c9e7962e67497ae2340caa17877aa7c9))
* **messaging:** listen for broker returns on every channel ([#1833](https://github.com/gaborage/go-bricks/issues/1833)) ([d1b66f6](https://github.com/gaborage/go-bricks/commit/d1b66f6b0c58d4299a3363c644824ca8625c4ff8))
* **messaging:** prepare a stream consumer for reattachment ([#1829](https://github.com/gaborage/go-bricks/issues/1829)) ([a20cc33](https://github.com/gaborage/go-bricks/commit/a20cc339187010a7636f4ac519d6706a18cd42e7))
* **server:** delete the legacy per-request binding chain ([#1844](https://github.com/gaborage/go-bricks/issues/1844)) ([8e0d847](https://github.com/gaborage/go-bricks/commit/8e0d8471497c37f728375361ef63fcc17733e412))

## [0.68.0](https://github.com/gaborage/go-bricks/compare/v0.67.0...v0.68.0) (2026-09-28)


### Added

* **app:** coalesce concurrent readiness judgments and checks ([#1807](https://github.com/gaborage/go-bricks/issues/1807)) ([4f63d42](https://github.com/gaborage/go-bricks/commit/4f63d42c773b7ecf82dfa6505f4bde98f06b4dd9))
* **app:** report probe listener failures and require its seam ([#1804](https://github.com/gaborage/go-bricks/issues/1804)) ([97eaeb0](https://github.com/gaborage/go-bricks/commit/97eaeb02f8cbe47d267887c8db30fb8c03b33315))
* **config:** add server.probes.port and server.probes.host ([#1802](https://github.com/gaborage/go-bricks/issues/1802)) ([8b17a47](https://github.com/gaborage/go-bricks/commit/8b17a471df76ca207f369e02dac84c24ff2e7f36))
* **server:** answer /ready 503 while the server is stopping ([#1801](https://github.com/gaborage/go-bricks/issues/1801)) ([4dd2afe](https://github.com/gaborage/go-bricks/commit/4dd2afe2c48bb1f7249c8dcc0820406d59e5d2c8))
* **server:** describe probe routes on the probe listener ([#1805](https://github.com/gaborage/go-bricks/issues/1805)) ([989d2df](https://github.com/gaborage/go-bricks/commit/989d2dfe26c3711cbdfe6e2ea5e0623d4fab08a2))
* **server:** gate probe /ready on a live application listener ([#1806](https://github.com/gaborage/go-bricks/issues/1806)) ([883901b](https://github.com/gaborage/go-bricks/commit/883901b7ce0c2d6c5ada2b23544e1c9b6a79b2d1))
* **server:** serve probes on an opt-in internal listener ([#1803](https://github.com/gaborage/go-bricks/issues/1803)) ([51441e0](https://github.com/gaborage/go-bricks/commit/51441e012a451692cc9e9d17ffc7bdd8d484647b))


### Fixed

* **deps:** update aws-sdk-go-v2 monorepo ([#1792](https://github.com/gaborage/go-bricks/issues/1792)) ([4f2b3c2](https://github.com/gaborage/go-bricks/commit/4f2b3c2d5835f73e666d643a1ab7d129eb1f16cd))
* **deps:** update module github.com/knadh/koanf/v2 to v2.3.7 ([#1793](https://github.com/gaborage/go-bricks/issues/1793)) ([4e78085](https://github.com/gaborage/go-bricks/commit/4e78085f44c2b8c8e817316b7b55d6fde4b6d326))
* **server:** key the probe exemption on the routed request ([GHSA-h4jw-4c64-48mh](https://github.com/gaborage/go-bricks/security/advisories/GHSA-h4jw-4c64-48mh)) ([1b53097](https://github.com/gaborage/go-bricks/commit/1b53097a2d90bb01fabd7136cc07f651c720afb3))

## [0.67.0](https://github.com/gaborage/go-bricks/compare/v0.66.0...v0.67.0) (2026-09-24)


### ⚠ BREAKING CHANGES

* **migrate:** exit by run verdict and mark every misuse ([#1771](https://github.com/gaborage/go-bricks/issues/1771))

### Added

* **messaging:** reference an exchange another service owns ([#1773](https://github.com/gaborage/go-bricks/issues/1773)) ([56e948b](https://github.com/gaborage/go-bricks/commit/56e948b5016cb5d136da36c44d1d03af21ce2ddc))
* **messaging:** wait for an external exchange at startup ([#1774](https://github.com/gaborage/go-bricks/issues/1774)) ([00b391b](https://github.com/gaborage/go-bricks/commit/00b391b0cff41373910a45c0043d3996aaf5f9d5))
* **migrate:** read migrator identity from the environment ([#1766](https://github.com/gaborage/go-bricks/issues/1766)) ([30a0e58](https://github.com/gaborage/go-bricks/commit/30a0e587b0f8f0171df646a8b883d61396efad3f))
* **migrate:** report what a fleet run did in its summary record ([#1770](https://github.com/gaborage/go-bricks/issues/1770)) ([2a9b366](https://github.com/gaborage/go-bricks/commit/2a9b3661605bbf553fd34100a35789dec2cc81af))


### Fixed

* **app:** read the cache section once per pooled instance ([#1767](https://github.com/gaborage/go-bricks/issues/1767)) ([ce38a24](https://github.com/gaborage/go-bricks/commit/ce38a249d688c0ffeeccaba3ee092f0ab61e093c))
* **cache:** address Redis config errors to settable keys ([#1765](https://github.com/gaborage/go-bricks/issues/1765)) ([a64f434](https://github.com/gaborage/go-bricks/commit/a64f434e11a02d92cfaed94a78fecb3a77a2fb27))
* **deps:** update module github.com/go-playground/validator/v10 to v10.30.5 ([#1782](https://github.com/gaborage/go-bricks/issues/1782)) ([db6aa35](https://github.com/gaborage/go-bricks/commit/db6aa35addf7b87ee3174df0709b72a8fb727caa))
* **messaging:** announce every new ready channel to redeclare observers ([#1769](https://github.com/gaborage/go-bricks/issues/1769)) ([d6a9adb](https://github.com/gaborage/go-bricks/commit/d6a9adb727828ad3378c6ff793d35ac66ad355b7))
* **messaging:** close the client when consumer setup panics ([#1778](https://github.com/gaborage/go-bricks/issues/1778)) ([f5c8583](https://github.com/gaborage/go-bricks/commit/f5c85836619860af4e284397f856b410694facf9))
* **messaging:** drive the redeclare pass from every client for a key ([#1779](https://github.com/gaborage/go-bricks/issues/1779)) ([43b1e08](https://github.com/gaborage/go-bricks/commit/43b1e08354df3ce7df68a46c3178a3ced8d5202f))
* **messaging:** redeclare topology per source, not per registry ([#1776](https://github.com/gaborage/go-bricks/issues/1776)) ([322b24f](https://github.com/gaborage/go-bricks/commit/322b24f6d88d1fa5a13abcce02c09560ce7f4a15))
* **migrate:** exit by run verdict and mark every misuse ([#1771](https://github.com/gaborage/go-bricks/issues/1771)) ([70770be](https://github.com/gaborage/go-bricks/commit/70770be5a319a3dce1b35d3e97eb244b8c4a6ae7))

## [0.66.0](https://github.com/gaborage/go-bricks/compare/v0.65.0...v0.66.0) (2026-09-19)


### ⚠ BREAKING CHANGES

* **messaging:** refuse conflicting exchange re-declarations ([#1736](https://github.com/gaborage/go-bricks/issues/1736))
* **cache:** namespace every cache key under the service name ([#1740](https://github.com/gaborage/go-bricks/issues/1740))
* **messaging:** add DeclareDirectExchange, validate exchange Type ([#1712](https://github.com/gaborage/go-bricks/issues/1712))
* **migration:** give fleet runs a three-way verdict ([#1721](https://github.com/gaborage/go-bricks/issues/1721))
* **config:** refuse a libpq service in a PostgreSQL connectionstring ([#1715](https://github.com/gaborage/go-bricks/issues/1715))
* **messaging:** bind a sealed DedupKey to its delivery ([#1700](https://github.com/gaborage/go-bricks/issues/1700))
* **config:** judge PGSSL* TLS claims against a socket host ([#1699](https://github.com/gaborage/go-bricks/issues/1699))

### Added

* **cache:** authenticate the Redis client as a named ACL user ([#1734](https://github.com/gaborage/go-bricks/issues/1734)) ([ab657f5](https://github.com/gaborage/go-bricks/commit/ab657f55f0f2f32b23540b7cf8a43b6aa93b73c0))
* **cache:** connect to cluster-protocol Redis endpoints ([#1738](https://github.com/gaborage/go-bricks/issues/1738)) ([60db6bc](https://github.com/gaborage/go-bricks/commit/60db6bc818f54b0553664094613e38455b639431))
* **messaging:** add DeclareDirectExchange, validate exchange Type ([#1712](https://github.com/gaborage/go-bricks/issues/1712)) ([f95c84a](https://github.com/gaborage/go-bricks/commit/f95c84a0bb3a52f09ed0af5a95f4624d061980e1))
* **migration:** add skip options to PGRoleSpec ([#1717](https://github.com/gaborage/go-bricks/issues/1717)) ([e432cae](https://github.com/gaborage/go-bricks/commit/e432caecb6e4206b6c905cc6be731c7e10a7d184))
* **migration:** check role floor, prove non-superuser provisioning ([#1718](https://github.com/gaborage/go-bricks/issues/1718)) ([a797717](https://github.com/gaborage/go-bricks/commit/a797717b4838734dc0082c3f1a3efb9788eef256))
* **migration:** overlay a migrator identity in MigrateAll ([#1711](https://github.com/gaborage/go-bricks/issues/1711)) ([2c69076](https://github.com/gaborage/go-bricks/commit/2c69076acc917ec9868bdb6a4f2ee0eb9146e690))
* **migration:** refuse an empty schema on shared-migrator runs ([#1737](https://github.com/gaborage/go-bricks/issues/1737)) ([aa07f53](https://github.com/gaborage/go-bricks/commit/aa07f53a027b0bfc8158def211660a5479891cf7))


### Fixed

* **cache:** namespace every cache key under the service name ([#1740](https://github.com/gaborage/go-bricks/issues/1740)) ([b24c323](https://github.com/gaborage/go-bricks/commit/b24c32373513581c894217b61789abfa68c86ce2))
* **config:** judge PGSSL* TLS claims against a socket host ([#1699](https://github.com/gaborage/go-bricks/issues/1699)) ([19ccede](https://github.com/gaborage/go-bricks/commit/19ccedea2996fb679a211611540bf77025d272d5))
* **config:** refuse a libpq service in a PostgreSQL connectionstring ([#1715](https://github.com/gaborage/go-bricks/issues/1715)) ([481087a](https://github.com/gaborage/go-bricks/commit/481087a8e11a7b69d95512d259bd00745ee29589))
* **database:** mark session dead on Tx-scoped ErrBadConn ([#1697](https://github.com/gaborage/go-bricks/issues/1697)) ([aea633f](https://github.com/gaborage/go-bricks/commit/aea633f68f6331a37cb8ced43797685787b6a255))
* **deps:** update module google.golang.org/grpc to v1.84.0 ([#1726](https://github.com/gaborage/go-bricks/issues/1726)) ([59881c1](https://github.com/gaborage/go-bricks/commit/59881c123592a4d8f2a63b43448e2b17b0f4f5a1))
* **messaging:** bind a sealed DedupKey to its delivery ([#1700](https://github.com/gaborage/go-bricks/issues/1700)) ([6efc095](https://github.com/gaborage/go-bricks/commit/6efc0953f0efcd5199b6fe4ae7e434bc2de8c9db))
* **messaging:** refuse conflicting exchange re-declarations ([#1736](https://github.com/gaborage/go-bricks/issues/1736)) ([a23d916](https://github.com/gaborage/go-bricks/commit/a23d916c17c9eb2c8b1c4d8cc824904616a826a7))
* **migration:** give fleet runs a three-way verdict ([#1721](https://github.com/gaborage/go-bricks/issues/1721)) ([91ef96e](https://github.com/gaborage/go-bricks/commit/91ef96e06dc66985e8feecf516e455a7b0c7ab4a))
* **resourcepool:** invalidate in-flight creates on Remove ([#1698](https://github.com/gaborage/go-bricks/issues/1698)) ([8d6f0b1](https://github.com/gaborage/go-bricks/commit/8d6f0b1e374d5895802d5e1a54ba300fa68249dd))
* **server:** detach JOSE policies when cloning route descriptors ([#1696](https://github.com/gaborage/go-bricks/issues/1696)) ([be12c26](https://github.com/gaborage/go-bricks/commit/be12c2609219b5221aea0de9adf4ab62f311806a))
* **server:** veto Start when Shutdown wins the bind window ([#1695](https://github.com/gaborage/go-bricks/issues/1695)) ([5fe1510](https://github.com/gaborage/go-bricks/commit/5fe1510d62b37f9801cedb91959ce532eb4cfb05))


### Changed

* **sealed:** host CLI doc-spec helper and add Render door ([#1716](https://github.com/gaborage/go-bricks/issues/1716)) ([f8c7ced](https://github.com/gaborage/go-bricks/commit/f8c7ced36c6c51562e97ba77fbae44905d89ff4d))

## [0.65.0](https://github.com/gaborage/go-bricks/compare/v0.64.0...v0.65.0) (2026-09-16)


### ⚠ BREAKING CHANGES

* **migration:** refuse reserved PostgreSQL schema and role names ([#1655](https://github.com/gaborage/go-bricks/issues/1655))
* **database:** declare the session door on database.Interface ([#1650](https://github.com/gaborage/go-bricks/issues/1650))
* **httpclient:** refuse a 2xx response that was not unwrapped ([#1637](https://github.com/gaborage/go-bricks/issues/1637))
* **messaging:** bind sealed dedup admission to a typed DedupKey ([#1630](https://github.com/gaborage/go-bricks/issues/1630))
* **config:** judge a PostgreSQL connection string's own host ([#1642](https://github.com/gaborage/go-bricks/issues/1642))
* **config:** refuse TLS claimed on a unix-socket PostgreSQL host ([#1613](https://github.com/gaborage/go-bricks/issues/1613))

### Added

* **app:** add a post-registration hook to veto the route table ([#1672](https://github.com/gaborage/go-bricks/issues/1672)) ([4ab4c2c](https://github.com/gaborage/go-bricks/commit/4ab4c2c076459c2805e9cc0ac81a01fa41205c2d))
* **auth:** add bearer credential verifier core ([#1601](https://github.com/gaborage/go-bricks/issues/1601)) ([a382762](https://github.com/gaborage/go-bricks/commit/a382762ed4ac6be6f333b4545f83de9351d691b8))
* **auth:** add the bearer verification middleware and docs ([#1604](https://github.com/gaborage/go-bricks/issues/1604)) ([0da0453](https://github.com/gaborage/go-bricks/commit/0da04530db8556ae608fb940c7353993cf37d491))
* **auth:** fetch issuer keys from a JWKS endpoint ([#1603](https://github.com/gaborage/go-bricks/issues/1603)) ([f63254b](https://github.com/gaborage/go-bricks/commit/f63254bed12e3325afd6e3804ce94cb6e055e2d3))
* **cache:** dial Redis over TLS from redis.Config.TLS ([#1593](https://github.com/gaborage/go-bricks/issues/1593)) ([27596ed](https://github.com/gaborage/go-bricks/commit/27596ed83e675d71060d2bffdc0da508a3d85083))
* **cmd:** add bare header flags and visa-mle envelope to seal-payload ([#1620](https://github.com/gaborage/go-bricks/issues/1620)) ([9578aca](https://github.com/gaborage/go-bricks/commit/9578aca9f046503226fda52b8bd7e1745dfe561b))
* **cmd:** add bare-JWE mode and -enc to seal-payload ([#1615](https://github.com/gaborage/go-bricks/issues/1615)) ([dfbc680](https://github.com/gaborage/go-bricks/commit/dfbc6807039f2baedc93d2e91e05102a9113e6b6))
* **cmd:** add open-event, the sealed-event inspection CLI ([#1640](https://github.com/gaborage/go-bricks/issues/1640)) ([068d16c](https://github.com/gaborage/go-bricks/commit/068d16c4537da1946e2c8527bdc5cbeeb2818ed8))
* **config:** add cache.redis.tls and wire it to the Redis client ([#1594](https://github.com/gaborage/go-bricks/issues/1594)) ([fa2a4a0](https://github.com/gaborage/go-bricks/commit/fa2a4a07704d4a7b7ff8208f3992a8f39819a11b))
* **config:** add Strings list getters and LoadFromMap constructor ([#1668](https://github.com/gaborage/go-bricks/issues/1668)) ([8be4800](https://github.com/gaborage/go-bricks/commit/8be480034fd013a2f2f043d69f977afd85b7ae49))
* **config:** scan a PostgreSQL connection string for host and TLS claim ([#1626](https://github.com/gaborage/go-bricks/issues/1626)) ([e7a5b3b](https://github.com/gaborage/go-bricks/commit/e7a5b3bab8d24264df5830fbd0054f0e81cc5dbb))
* **database:** add the dedicated session door ([#1639](https://github.com/gaborage/go-bricks/issues/1639)) ([8530d2d](https://github.com/gaborage/go-bricks/commit/8530d2dedb5e158913577cbce40f462c7c8d2cdb))
* **database:** evict a cached connection on demand ([#1671](https://github.com/gaborage/go-bricks/issues/1671)) ([18ec0d6](https://github.com/gaborage/go-bricks/commit/18ec0d6ce462b60c1db7d487114dc9601ae4f5eb))
* **database:** export upsert precondition sentinels ([#1612](https://github.com/gaborage/go-bricks/issues/1612)) ([6fcc8c6](https://github.com/gaborage/go-bricks/commit/6fcc8c690a52b5649ce1a7db1b590d98d8283dda))
* **httpclient:** name the peer in a refused plaintext 2xx ([#1648](https://github.com/gaborage/go-bricks/issues/1648)) ([fbd11db](https://github.com/gaborage/go-bricks/commit/fbd11db77476006e7c5c8bd096ef81e4d99f31b8))
* **jose:** add SealModeJWSofJWE to the policy surface ([#1610](https://github.com/gaborage/go-bricks/issues/1610)) ([cb8f042](https://github.com/gaborage/go-bricks/commit/cb8f04289ca8433b5929452664c43e607b22b98d))
* **jose:** seal and open SealModeJWSofJWE bodies ([#1623](https://github.com/gaborage/go-bricks/issues/1623)) ([eb53a18](https://github.com/gaborage/go-bricks/commit/eb53a187d9cf559b51824186e72628f68d74406a))
* **logger:** consult a Redactor hook before reflective walk ([#1624](https://github.com/gaborage/go-bricks/issues/1624)) ([154e984](https://github.com/gaborage/go-bricks/commit/154e9848b5c659b312dc62a279924b6fd60f7b08))
* **messaging:** add a DedupKey type and the WireDedupKey door ([#1619](https://github.com/gaborage/go-bricks/issues/1619)) ([58e24cd](https://github.com/gaborage/go-bricks/commit/58e24cded335dbecc9083698e147b105be983072))
* **messaging:** fail readiness once a consumer stops re-subscribing ([#1686](https://github.com/gaborage/go-bricks/issues/1686)) ([cc7346d](https://github.com/gaborage/go-bricks/commit/cc7346d68304b35d06fa1ffeeed4d9d024c25a89))
* **messaging:** track per-consumer AMQP subscription state ([#1684](https://github.com/gaborage/go-bricks/issues/1684)) ([4203525](https://github.com/gaborage/go-bricks/commit/4203525d1d27a5d51fca6542fb69eba80eefd9a6))
* **migration:** add a PGRoleSpec identifier policy hook ([#1646](https://github.com/gaborage/go-bricks/issues/1646)) ([2e5f920](https://github.com/gaborage/go-bricks/commit/2e5f920221feaa4777401403b8d78085e5223379))
* **migration:** add a transaction-scoped PG role door ([#1657](https://github.com/gaborage/go-bricks/issues/1657)) ([fb1c6a6](https://github.com/gaborage/go-bricks/commit/fb1c6a66c899bac0a05da8e82f9bfc78d17d2491))
* **sealcli:** make the signing key source optional per caller ([#1614](https://github.com/gaborage/go-bricks/issues/1614)) ([fd6abd5](https://github.com/gaborage/go-bricks/commit/fd6abd5eb900619e5ab7b4750d1e893640294bef))
* **sealed:** add a type-free OpenDocument door ([#1633](https://github.com/gaborage/go-bricks/issues/1633)) ([950cc5d](https://github.com/gaborage/go-bricks/commit/950cc5d1da13ce5ea8e6f7aa1924e187ad30f012))
* **server:** expose the bound listener address and a ready signal ([#1674](https://github.com/gaborage/go-bricks/issues/1674)) ([096de37](https://github.com/gaborage/go-bricks/commit/096de370ec02ad092f37a7e6cc3e9d3d132f73ae))
* **server:** require the forwarded client cert per route group ([#1670](https://github.com/gaborage/go-bricks/issues/1670)) ([0da67bf](https://github.com/gaborage/go-bricks/commit/0da67bf09d0e9d828a108f1ad1f2f6b836af8c44))


### Fixed

* **config:** judge a PostgreSQL connection string's own host ([#1642](https://github.com/gaborage/go-bricks/issues/1642)) ([4ecc481](https://github.com/gaborage/go-bricks/commit/4ecc4814ba93af8265af8c41639b7b1f0ec002c9))
* **config:** refuse TLS claimed on a unix-socket PostgreSQL host ([#1613](https://github.com/gaborage/go-bricks/issues/1613)) ([c27a817](https://github.com/gaborage/go-bricks/commit/c27a817f3f15a4a97d55cfbaaa7f96b012986770))
* **database:** declare the session door on database.Interface ([#1650](https://github.com/gaborage/go-bricks/issues/1650)) ([fec0716](https://github.com/gaborage/go-bricks/commit/fec071676c9c12e57fd0c6c25c8f32feafb0ebd7))
* **deps:** update aws-sdk-go-v2 monorepo ([#1587](https://github.com/gaborage/go-bricks/issues/1587)) ([b76dc57](https://github.com/gaborage/go-bricks/commit/b76dc57a5b18d333dbef3a7911cc7026a13b3d70))
* **deps:** update aws-sdk-go-v2 monorepo ([#1663](https://github.com/gaborage/go-bricks/issues/1663)) ([c85283d](https://github.com/gaborage/go-bricks/commit/c85283de715aab089609f412876e5e305988b353))
* **deps:** update module github.com/fxamacker/cbor/v2 to v2.9.4 ([#1661](https://github.com/gaborage/go-bricks/issues/1661)) ([e8ec026](https://github.com/gaborage/go-bricks/commit/e8ec026ef8fef2d721994c16c71fc24e502c81a7))
* **deps:** update module github.com/rabbitmq/amqp091-go to v1.15.0 ([#1682](https://github.com/gaborage/go-bricks/issues/1682)) ([904159a](https://github.com/gaborage/go-bricks/commit/904159a96ac757ac6c9729d59e3dd08ed48e464d))
* **httpclient:** refuse a 2xx response that was not unwrapped ([#1637](https://github.com/gaborage/go-bricks/issues/1637)) ([4a5b569](https://github.com/gaborage/go-bricks/commit/4a5b5695cd6bbe85acb0a28b500834b8bddd01a9))
* **jose:** bound the protected header on every compact the adapter parses ([#1647](https://github.com/gaborage/go-bricks/issues/1647)) ([d3233ba](https://github.com/gaborage/go-bricks/commit/d3233ba98ee5bf9dad7c0bd7014fece76c0ebbce))
* **messaging:** bind sealed dedup admission to a typed DedupKey ([#1630](https://github.com/gaborage/go-bricks/issues/1630)) ([73370c5](https://github.com/gaborage/go-bricks/commit/73370c5ccfaacfabbceecba273adb43c9685a2de))
* **messaging:** escalate a failing consumer re-subscribe to WARN ([#1675](https://github.com/gaborage/go-bricks/issues/1675)) ([19affe3](https://github.com/gaborage/go-bricks/commit/19affe318f0ab2c09446252de9f3eb2d1ef73d70))
* **messaging:** re-declare AMQP topology once per new channel ([#1676](https://github.com/gaborage/go-bricks/issues/1676)) ([c1c4da2](https://github.com/gaborage/go-bricks/commit/c1c4da200c7d499176af84edff6ac400a877ea80))
* **migration:** refuse reserved PostgreSQL schema and role names ([#1655](https://github.com/gaborage/go-bricks/issues/1655)) ([ada58f5](https://github.com/gaborage/go-bricks/commit/ada58f557368d7d681f6f24cf2e4ff1f141d2788))


### Changed

* **httpclient:** extract client TLS loader into internal/clienttls ([#1592](https://github.com/gaborage/go-bricks/issues/1592)) ([cd54577](https://github.com/gaborage/go-bricks/commit/cd545774a51e2f73630e9fa46af4d62cad229efe))

## [0.64.0](https://github.com/gaborage/go-bricks/compare/v0.63.0...v0.64.0) (2026-09-10)


### ⚠ BREAKING CHANGES

* **jose:** add a bare-JWE seal mode for out-of-band-authenticated peers ([#1584](https://github.com/gaborage/go-bricks/issues/1584))
* **outbox:** give relayed publishes their standard properties ([#1562](https://github.com/gaborage/go-bricks/issues/1562))
* **messaging:** write every publish property in the framework ([#1564](https://github.com/gaborage/go-bricks/issues/1564))
* **config:** refuse an empty PostgreSQL host on the connect seam ([#1557](https://github.com/gaborage/go-bricks/issues/1557))
* **messaging:** declare both dead-letter queues as quorum queues ([#1559](https://github.com/gaborage/go-bricks/issues/1559))
* **messaging:** fall back to message_id for the unsealed dedup key ([#1560](https://github.com/gaborage/go-bricks/issues/1560))
* **outbox:** bound the schema segment by the store vendor's cap ([#1516](https://github.com/gaborage/go-bricks/issues/1516))
* **database:** enforce per-vendor identifier byte caps at every door ([#1507](https://github.com/gaborage/go-bricks/issues/1507))
* **database:** judge db-tag columns at the INSERT struct doors ([#1490](https://github.com/gaborage/go-bricks/issues/1490))
* **testing:** AssertKeyNotFound refuses a key returned with an error ([#1502](https://github.com/gaborage/go-bricks/issues/1502))
* **testing:** AssertKeyNotFound aborts on an unexpected public key
* **database:** refuse # in PostgreSQL identifiers at every builder door
* **server:** route JOSE error details through the single dev gate
* **database:** order Oracle SET pairs by name; jf.NotEq renders <>

### Added

* **app:** attribute messaging declarations per module ([#1478](https://github.com/gaborage/go-bricks/issues/1478)) ([88001b6](https://github.com/gaborage/go-bricks/commit/88001b67263faa0cf710ba268ab38f04156db006))
* **httpclient:** add JOSE body envelope hooks for Visa MLE ([#1585](https://github.com/gaborage/go-bricks/issues/1585)) ([ed855a6](https://github.com/gaborage/go-bricks/commit/ed855a6ce20b0b40707bc4cf069da2a5589a7215))
* **messaging:** add messaging.publishtimeout aggregate publish bound ([11e098c](https://github.com/gaborage/go-bricks/commit/11e098c384e034fabb2b551f7d669d4705affcb8)), closes [#1250](https://github.com/gaborage/go-bricks/issues/1250)
* **messaging:** refuse a quorum queue whose shape quorum rejects ([#1563](https://github.com/gaborage/go-bricks/issues/1563)) ([f83e240](https://github.com/gaborage/go-bricks/commit/f83e240b5c62231f54bd707d58137156d99b0afd))
* **observability:** install-and-restore helpers for test providers ([#1501](https://github.com/gaborage/go-bricks/issues/1501)) ([bcf8fa0](https://github.com/gaborage/go-bricks/commit/bcf8fa08b8fbf9c9edc539ea83feb382c53d3433))
* **outbox:** give relayed publishes their standard properties ([#1562](https://github.com/gaborage/go-bricks/issues/1562)) ([54d53ab](https://github.com/gaborage/go-bricks/commit/54d53ab7e476b8df427eab1733add78a752c3b29)), closes [#1545](https://github.com/gaborage/go-bricks/issues/1545)
* **streams:** attribute declared streams per module ([b57fcad](https://github.com/gaborage/go-bricks/commit/b57fcad6cce41d8a9f1f6615e501ea5d7451bca0)), closes [#1414](https://github.com/gaborage/go-bricks/issues/1414)
* **streams:** export Publisher.Ready as the stream lane's readiness probe ([#1522](https://github.com/gaborage/go-bricks/issues/1522)) ([2d910d1](https://github.com/gaborage/go-bricks/commit/2d910d1733997296ff5477e1a016242089c531ec))


### Fixed

* **config:** refuse an empty PostgreSQL host on the connect seam ([#1557](https://github.com/gaborage/go-bricks/issues/1557)) ([8ee4e3b](https://github.com/gaborage/go-bricks/commit/8ee4e3b23b1d6a0ecb1dfda28b42b6ba56307b16)), closes [#1544](https://github.com/gaborage/go-bricks/issues/1544) [#1551](https://github.com/gaborage/go-bricks/issues/1551) [#1555](https://github.com/gaborage/go-bricks/issues/1555)
* **config:** warn when a lenient getter swallows a value ([c51efc1](https://github.com/gaborage/go-bricks/commit/c51efc120d621a35f91f19fb2b701a035ee5e84a)), closes [#1111](https://github.com/gaborage/go-bricks/issues/1111)
* **database:** enforce per-vendor identifier byte caps at every door ([#1507](https://github.com/gaborage/go-bricks/issues/1507)) ([dd7ec6e](https://github.com/gaborage/go-bricks/commit/dd7ec6ece560cb3a9aa6f9bd5ed43578bf4ec25a))
* **database:** judge db-tag columns at the INSERT struct doors ([#1490](https://github.com/gaborage/go-bricks/issues/1490)) ([405ae84](https://github.com/gaborage/go-bricks/commit/405ae8465f12cde6aa05355c1ec9e2f0bdf36b71))
* **database:** order Oracle SET pairs by name; jf.NotEq renders &lt;&gt; ([dcc3eb4](https://github.com/gaborage/go-bricks/commit/dcc3eb4e1d89ccf05d7b1de0e05d7439916d4f81)), closes [#1185](https://github.com/gaborage/go-bricks/issues/1185) [#1200](https://github.com/gaborage/go-bricks/issues/1200)
* **database:** redact credential literals from tracked query text ([#1588](https://github.com/gaborage/go-bricks/issues/1588)) ([f0b87b9](https://github.com/gaborage/go-bricks/commit/f0b87b9b1452145a1cf4dc4ada221966650c2ac7))
* **database:** refuse # in PostgreSQL identifiers at every builder door ([84b60aa](https://github.com/gaborage/go-bricks/commit/84b60aa29a1c794b4e5893faad14eb5aa3aa9d99)), closes [#1202](https://github.com/gaborage/go-bricks/issues/1202)
* **deps:** update module golang.org/x/sync to v0.23.0 ([#1567](https://github.com/gaborage/go-bricks/issues/1567)) ([a81f99e](https://github.com/gaborage/go-bricks/commit/a81f99eb28421ed834d026542fa44f3c81b4c51c))
* **deps:** update module golang.org/x/term to v0.46.0 ([#1569](https://github.com/gaborage/go-bricks/issues/1569)) ([665fe7f](https://github.com/gaborage/go-bricks/commit/665fe7f2e8deeca5108863134b2d2abd2af7873b))
* **jose:** add a bare-JWE seal mode for out-of-band-authenticated peers ([#1584](https://github.com/gaborage/go-bricks/issues/1584)) ([5c2b39d](https://github.com/gaborage/go-bricks/commit/5c2b39d10c1cfa72ac791441e465025ecffbd46d))
* **messaging:** bound the publish-slot wait by the caller deadline ([#1505](https://github.com/gaborage/go-bricks/issues/1505)) ([ba4e6e1](https://github.com/gaborage/go-bricks/commit/ba4e6e1da45abf73b54d0979803efed915d49b01))
* **messaging:** declare both dead-letter queues as quorum queues ([#1559](https://github.com/gaborage/go-bricks/issues/1559)) ([793f8b1](https://github.com/gaborage/go-bricks/commit/793f8b147bcadcd17c27c064e7523502887aa2b2))
* **messaging:** fall back to message_id for the unsealed dedup key ([#1560](https://github.com/gaborage/go-bricks/issues/1560)) ([79d5896](https://github.com/gaborage/go-bricks/commit/79d58962325399e940c3c3ce211ea66054bbd9c8))
* **messaging:** mint the publish id once per logical publish ([#1556](https://github.com/gaborage/go-bricks/issues/1556)) ([96e7331](https://github.com/gaborage/go-bricks/commit/96e73316d20956aeb762dc7dfec9c988c1511dab))
* **messaging:** SetupTelemetry restores providers without Shutdown ([#1488](https://github.com/gaborage/go-bricks/issues/1488)) ([210d402](https://github.com/gaborage/go-bricks/commit/210d402f1fa4b426a9e32eb0643c043eee85a17c))
* **messaging:** write every publish property in the framework ([#1564](https://github.com/gaborage/go-bricks/issues/1564)) ([6498663](https://github.com/gaborage/go-bricks/commit/6498663ce612d0d580abdbbf5339e1055027bb5c)), closes [#1545](https://github.com/gaborage/go-bricks/issues/1545)
* **migrate:** encode spaces as %20 in the control-plane URI ([#1554](https://github.com/gaborage/go-bricks/issues/1554)) ([8906d45](https://github.com/gaborage/go-bricks/commit/8906d45857bbe69876026228da7e291ddfd0a4c8))
* **mutatediff:** prune the sandbox build cache at run start ([#1550](https://github.com/gaborage/go-bricks/issues/1550)) ([bc2ce2b](https://github.com/gaborage/go-bricks/commit/bc2ce2b4a50a5a9f61d1ed6bf3e1190876d39c29))
* **outbox:** bound each relay pre-flight readiness check ([#1539](https://github.com/gaborage/go-bricks/issues/1539)) ([269fc2b](https://github.com/gaborage/go-bricks/commit/269fc2b1678eaf232b4155774700f5766df69591))
* **outbox:** bound the schema segment by the store vendor's cap ([#1516](https://github.com/gaborage/go-bricks/issues/1516)) ([8c51f75](https://github.com/gaborage/go-bricks/commit/8c51f7591fd50c155ee017c35060f147503b68fe))
* **server:** route JOSE error details through the single dev gate ([421f58b](https://github.com/gaborage/go-bricks/commit/421f58b60e1d8b84af4888b8ad9d75659c6459f0)), closes [#1163](https://github.com/gaborage/go-bricks/issues/1163)
* **tenantstore:** classify probe failures before wording them ([#1552](https://github.com/gaborage/go-bricks/issues/1552)) ([00e6669](https://github.com/gaborage/go-bricks/commit/00e6669b7ba8a3b468a58d9e928da0bb1857d23b))
* **testing:** AssertKeyNotFound aborts on an unexpected public key ([cde7691](https://github.com/gaborage/go-bricks/commit/cde76910e171d91ffdfd9e37b8f059be3c16c7ee))
* **testing:** AssertKeyNotFound refuses a key returned with an error ([#1502](https://github.com/gaborage/go-bricks/issues/1502)) ([b228822](https://github.com/gaborage/go-bricks/commit/b228822efc130f0abd29d32eb7965e7a4308eb04))
* **testing:** bind StartupTimeout to every container wait strategy ([#1477](https://github.com/gaborage/go-bricks/issues/1477)) ([c7b8d87](https://github.com/gaborage/go-bricks/commit/c7b8d877bd5a9752811ac2c2c62abe54ea721817))
* **testing:** restore OTel globals without shutting down the delegate ([6331fa1](https://github.com/gaborage/go-bricks/commit/6331fa1b47ceee1ac207824ce3f75b5b7b0ea5aa)), closes [#1093](https://github.com/gaborage/go-bricks/issues/1093)


### Changed

* **app:** make the resourcepool error counter lock-free ([9877974](https://github.com/gaborage/go-bricks/commit/9877974a573b9fe1b29bdf5672ab79e20bb1c776)), closes [#1236](https://github.com/gaborage/go-bricks/issues/1236)
* **app:** render the startup declaration counts in struct order ([#1487](https://github.com/gaborage/go-bricks/issues/1487)) ([21ab565](https://github.com/gaborage/go-bricks/commit/21ab56529f6308eca2937ae12e8a743dceeb3cb1))
* **app:** seal each slot's readiness once and judge from the slot list ([#1525](https://github.com/gaborage/go-bricks/issues/1525)) ([61f60d3](https://github.com/gaborage/go-bricks/commit/61f60d3304dc0f8aedd123605337f8959b934bf4))
* **app:** single-source the DeclarationStats log fields ([#1482](https://github.com/gaborage/go-bricks/issues/1482)) ([578f966](https://github.com/gaborage/go-bricks/commit/578f96608aa9cd5d8ed0ff4d99dac3ba66b8de49))
* **config:** derive server.bodylimit in derivedDefaultKeys ([#1480](https://github.com/gaborage/go-bricks/issues/1480)) ([a3024eb](https://github.com/gaborage/go-bricks/commit/a3024ebc6d54a74c0dea80b9e299ef813b54b9f3))
* **config:** lift the static tenant map out of checkMultitenant ([#1528](https://github.com/gaborage/go-bricks/issues/1528)) ([3b5853f](https://github.com/gaborage/go-bricks/commit/3b5853fb36f340088f64bc164b518596d910ed72))
* **config:** normalization owns the server.bodylimit default ([0546c69](https://github.com/gaborage/go-bricks/commit/0546c69e36f61e1fbe347d4d110f6a321108a2bf)), closes [#1031](https://github.com/gaborage/go-bricks/issues/1031)
* **config:** record key presence once at the merge seam ([#1510](https://github.com/gaborage/go-bricks/issues/1510)) ([bb1bc22](https://github.com/gaborage/go-bricks/commit/bb1bc22dd472b37dd113cba0c3e4e3b490ab99e2))
* **database:** give the deferred builder error a single owner ([0df2815](https://github.com/gaborage/go-bricks/commit/0df2815c24b57e1349d4c6b37d02ad9ec33f1f92)), closes [#1197](https://github.com/gaborage/go-bricks/issues/1197)
* **database:** make sqlid compose on the shared identifier grammar ([f79a7bb](https://github.com/gaborage/go-bricks/commit/f79a7bbb44ae6faa7363ab9c1c754502fb3cf723)), closes [#1201](https://github.com/gaborage/go-bricks/issues/1201)
* **database:** make the identifier parser's escape skip index-free ([45f2d38](https://github.com/gaborage/go-bricks/commit/45f2d38a3924c14d33d72f232064133098ff0059)), closes [#1193](https://github.com/gaborage/go-bricks/issues/1193)
* **database:** skip the parser for bare identifier segments ([#1515](https://github.com/gaborage/go-bricks/issues/1515)) ([8393e76](https://github.com/gaborage/go-bricks/commit/8393e760c1da58ffa029332d6b6632611ceb28f7))
* **database:** split resolveOperand into walk and classify ([#1527](https://github.com/gaborage/go-bricks/issues/1527)) ([e4262df](https://github.com/gaborage/go-bricks/commit/e4262df503a36a27409588ad89cbe0b9625ea0b4))
* **database:** thread the renderer through identifier validators ([e1c513c](https://github.com/gaborage/go-bricks/commit/e1c513caa4be3380a6f87bba51c3c3f94a2bdefe))
* **jose:** name the steps inside ScanType and walkToSubject ([#1530](https://github.com/gaborage/go-bricks/issues/1530)) ([1881009](https://github.com/gaborage/go-bricks/commit/18810092d71ba3303a36dbd73469dc3511cdeac2))
* **messaging:** one retry epilogue for every failed publish ([#1532](https://github.com/gaborage/go-bricks/issues/1532)) ([000a161](https://github.com/gaborage/go-bricks/commit/000a161b2e65dd89cea88a588baa7bfb4dfd8764))
* **migration:** split urlArgs into its two decisions ([#1529](https://github.com/gaborage/go-bricks/issues/1529)) ([3416679](https://github.com/gaborage/go-bricks/commit/3416679811f5e7671bde7c78713fbf8df278b6f7))
* **mutatediff:** name the hunk and shard steps ([#1533](https://github.com/gaborage/go-bricks/issues/1533)) ([a5e1ca3](https://github.com/gaborage/go-bricks/commit/a5e1ca3f51c112011354ea630811da5ce3b49868))
* **outbox:** give the relay one Shipper per lane ([#1536](https://github.com/gaborage/go-bricks/issues/1536)) ([c88f2d9](https://github.com/gaborage/go-bricks/commit/c88f2d9cfc4e732fe0a39ff66bfec5eebcfe72e8))

## [0.63.0](https://github.com/gaborage/go-bricks/compare/v0.62.0...v0.63.0) (2026-09-05)


### ⚠ BREAKING CHANGES

* **jose/sealed:** add SealDocument raw-document door ([#1415](https://github.com/gaborage/go-bricks/issues/1415))
* **database:** add SetExpr, SubqueryColumn and Oracle FROM dual ([#1391](https://github.com/gaborage/go-bricks/issues/1391))
* **database:** add ForUpdate and ForUpdateNoWait to the select builder ([#1390](https://github.com/gaborage/go-bricks/issues/1390))
* **messaging:** remove the raw byte publish doors from the module surface ([#1388](https://github.com/gaborage/go-bricks/issues/1388))
* **inbox:** validate header-sourced event ids before the ledger ([#1371](https://github.com/gaborage/go-bricks/issues/1371))

### Added

* **cmd:** add seal-event CLI for sealed AMQP events ([#1417](https://github.com/gaborage/go-bricks/issues/1417)) ([23fb233](https://github.com/gaborage/go-bricks/commit/23fb2335864b2a4611af6375bf9b4e93241a1399))
* **database:** add ForUpdate and ForUpdateNoWait to the select builder ([#1390](https://github.com/gaborage/go-bricks/issues/1390)) ([e2663ea](https://github.com/gaborage/go-bricks/commit/e2663ea276decbe26881947df47289123db59bf0))
* **database:** add SetExpr, SubqueryColumn and Oracle FROM dual ([#1391](https://github.com/gaborage/go-bricks/issues/1391)) ([00c5168](https://github.com/gaborage/go-bricks/commit/00c5168e94c2ba7a203ab5bdc39da728a22c737a))
* **jose/sealed:** add SealDocument raw-document door ([#1415](https://github.com/gaborage/go-bricks/issues/1415)) ([b2ff342](https://github.com/gaborage/go-bricks/commit/b2ff3423cb66487cb13533f6ea462f334a8b89c4))
* **jose:** add cryptoadapter extra-header seams and header peek ([#1369](https://github.com/gaborage/go-bricks/issues/1369)) ([22b29bc](https://github.com/gaborage/go-bricks/commit/22b29bcf9faa3894b19b55806e56096eab33cae0))
* **jose:** add jose/sealed seal tag scanner and Seal ([#1370](https://github.com/gaborage/go-bricks/issues/1370)) ([4e5e3e2](https://github.com/gaborage/go-bricks/commit/4e5e3e2eafa73c1b719d93b8ef6357ae17d2d013))
* **jose:** add sealed.Open with the ordered rule set and vectors ([#1374](https://github.com/gaborage/go-bricks/issues/1374)) ([3131ac6](https://github.com/gaborage/go-bricks/commit/3131ac6b20a26dc67435de51075bb2a847b6d4bb))
* **keystore:** generation entry grammar and family enumeration ([#1368](https://github.com/gaborage/go-bricks/issues/1368)) ([e8c3494](https://github.com/gaborage/go-bricks/commit/e8c3494054ef649ebb4a634eb415e938c6f9dffa))
* **keystore:** messaging.seal.active selector and ActiveGeneration ([#1372](https://github.com/gaborage/go-bricks/issues/1372)) ([4d62c00](https://github.com/gaborage/go-bricks/commit/4d62c0047b67b1c6ec19b9b56786c065b34242f0))
* **keystore:** warn when one entry serves both HTTP jose and sealing ([#1382](https://github.com/gaborage/go-bricks/issues/1382)) ([6d449e2](https://github.com/gaborage/go-bricks/commit/6d449e22c1802d6c6b16120811250a04fa2ede1a))
* **messaging:** add DeclareTypedPublisher and Publisher[T] handle ([#1367](https://github.com/gaborage/go-bricks/issues/1367)) ([a869cee](https://github.com/gaborage/go-bricks/commit/a869ceebc911b7c813bae6ab3cd5cb4aab3fb9be))
* **messaging:** import-gated sealing adapter and the sealed typed publisher ([#1377](https://github.com/gaborage/go-bricks/issues/1377)) ([1423844](https://github.com/gaborage/go-bricks/commit/1423844a16bf3bec1ff39154dfb53cdd71eed3f3))
* **messaging:** publish through the typed publisher handle ([#1376](https://github.com/gaborage/go-bricks/issues/1376)) ([45de896](https://github.com/gaborage/go-bricks/commit/45de8967ac1b57122d28b0840b55946979afe0ae))
* **messaging:** sealed typed consumer, tid rules and PayloadStageOpen ([#1378](https://github.com/gaborage/go-bricks/issues/1378)) ([2c7309a](https://github.com/gaborage/go-bricks/commit/2c7309a4022429e48c8b6092eba9e60d0f30a080))
* **messaging:** v1 lane guards refuse seal-tagged types on streams and outbox ([#1384](https://github.com/gaborage/go-bricks/issues/1384)) ([ba4bb90](https://github.com/gaborage/go-bricks/commit/ba4bb906a39d94878acf6264bea8aec6349db1e2))


### Fixed

* **deps:** update aws-sdk-go-v2 monorepo ([#1291](https://github.com/gaborage/go-bricks/issues/1291)) ([32a9920](https://github.com/gaborage/go-bricks/commit/32a992098da98654b5f4cf4e339b4297d696242c))
* **deps:** update module github.com/alicebob/miniredis/v2 to v2.39.0 ([#1329](https://github.com/gaborage/go-bricks/issues/1329)) ([cc500e0](https://github.com/gaborage/go-bricks/commit/cc500e0347aafed6c0799918c3c4016429c884ff))
* **deps:** update module github.com/go-jose/go-jose/v4 to v4.1.5 ([#1365](https://github.com/gaborage/go-bricks/issues/1365)) ([a354165](https://github.com/gaborage/go-bricks/commit/a354165a0bd483b0b15bf17bf769407fc14965c9))
* **deps:** update module github.com/go-playground/validator/v10 to v10.30.4 ([#1366](https://github.com/gaborage/go-bricks/issues/1366)) ([4a3c442](https://github.com/gaborage/go-bricks/commit/4a3c442f5a0c9e6a55aa899eef9b422e30cf7189))
* **inbox:** validate header-sourced event ids before the ledger ([#1371](https://github.com/gaborage/go-bricks/issues/1371)) ([726b41e](https://github.com/gaborage/go-bricks/commit/726b41ee99e3bbe5c3cb04bf5d298d3c88b05db2))
* **logger:** quote console messages that carry control bytes ([#1373](https://github.com/gaborage/go-bricks/issues/1373)) ([d58e4a7](https://github.com/gaborage/go-bricks/commit/d58e4a7afb1511b2a65362df656359401adeb276))
* **messaging:** remove the raw byte publish doors from the module surface ([#1388](https://github.com/gaborage/go-bricks/issues/1388)) ([99e60ba](https://github.com/gaborage/go-bricks/commit/99e60ba960bdcb4ee1926287cd3ce9483258d7fb))
* **outbox:** persist the tenant stamp on shared-tenancy AMQP rows ([#1342](https://github.com/gaborage/go-bricks/issues/1342)) ([375886b](https://github.com/gaborage/go-bricks/commit/375886b4bd851f1f89400ad2e3d868979ea3e958))
* **server:** escape request-derived values in IP pre-guard rejection log ([#1343](https://github.com/gaborage/go-bricks/issues/1343)) ([2ddc22b](https://github.com/gaborage/go-bricks/commit/2ddc22b1c20c92d511bf360847d9525b613f57a9))


### Changed

* **config:** single-source the cleanup-interval defaults ([#1385](https://github.com/gaborage/go-bricks/issues/1385)) ([a1ad5e6](https://github.com/gaborage/go-bricks/commit/a1ad5e6c021ccf97e54eb5bde5c5aa9dd9cef7de))
* **inbox:** port the ledger and hold store DML to the query builder ([#1394](https://github.com/gaborage/go-bricks/issues/1394)) ([bd3893e](https://github.com/gaborage/go-bricks/commit/bd3893e677feb51b17d664dc812284a4b50e9261))
* **keymaterial:** add producer-key loader and two-kid resolver ([#1410](https://github.com/gaborage/go-bricks/issues/1410)) ([daeedb0](https://github.com/gaborage/go-bricks/commit/daeedb0036a614e71a7ae9f51a7e1d919d3a6f4e))
* **logger:** give the identity log fields one exported definition ([#1389](https://github.com/gaborage/go-bricks/issues/1389)) ([817a1c1](https://github.com/gaborage/go-bricks/commit/817a1c118a07d171e3f68c280817a5acd73ad175))
* **outbox:** port the store DML to the query builder ([#1393](https://github.com/gaborage/go-bricks/issues/1393)) ([8562e72](https://github.com/gaborage/go-bricks/commit/8562e726b9b695acba2b19ba5c7fa2aee5b454bc))
* **streamruntime:** name the single-method interface per S8196 ([#1407](https://github.com/gaborage/go-bricks/issues/1407)) ([8bebd27](https://github.com/gaborage/go-bricks/commit/8bebd2789ce12dba05c2c70fbbbbaf152d8e0f46))

## [0.62.0](https://github.com/gaborage/go-bricks/compare/v0.61.0...v0.62.0) (2026-09-02)


### ⚠ BREAKING CHANGES

* **cache:** demote CacheConfig.Critical to a plain bool ([#1333](https://github.com/gaborage/go-bricks/issues/1333))
* **keystore:** make the secret-length floor mandatory ([#1317](https://github.com/gaborage/go-bricks/issues/1317))
* **cache:** default cache.critical to non-critical ([#1313](https://github.com/gaborage/go-bricks/issues/1313))
* **config:** reject the literal Local timezone ([#1314](https://github.com/gaborage/go-bricks/issues/1314))

### Added

* **app:** expose which resource kinds are configured on ModuleDeps ([#1320](https://github.com/gaborage/go-bricks/issues/1320)) ([0cfbb47](https://github.com/gaborage/go-bricks/commit/0cfbb477719e1b8f388ea25110620964dd08ee8e))
* **cache:** add LoadThrough value-level load-through helper ([#1323](https://github.com/gaborage/go-bricks/issues/1323)) ([94c640d](https://github.com/gaborage/go-bricks/commit/94c640d545ad4c030ad15f747c49eeba5be1efc9))
* **cache:** configurable load-through bound, cache.fill.role ([#1328](https://github.com/gaborage/go-bricks/issues/1328)) ([32c4daa](https://github.com/gaborage/go-bricks/commit/32c4daa694a77b70f4038e680ad1408bad1af0ba))
* **cache:** default cache.critical to non-critical ([#1313](https://github.com/gaborage/go-bricks/issues/1313)) ([3eba221](https://github.com/gaborage/go-bricks/commit/3eba221bab0fe831de7b2b47c7604db5fb94c68d))
* **cache:** record load-through fills as cache.fill.duration ([#1322](https://github.com/gaborage/go-bricks/issues/1322)) ([6ee58ab](https://github.com/gaborage/go-bricks/commit/6ee58aba94c230ee29d6831efd5cbe25e6210892))
* **database:** export a vendor-aware bare-identifier validator ([#1334](https://github.com/gaborage/go-bricks/issues/1334)) ([80c7c2d](https://github.com/gaborage/go-bricks/commit/80c7c2d3ff894076c14175f74eb4dd2303154f04))
* **keystore:** load RSA pairs from password-protected PKCS[#12](https://github.com/gaborage/go-bricks/issues/12) bundles ([#1312](https://github.com/gaborage/go-bricks/issues/1312)) ([a40870a](https://github.com/gaborage/go-bricks/commit/a40870afd690989931aafebf680ddb7403f55782))
* **keystore:** make the secret-length floor mandatory ([#1317](https://github.com/gaborage/go-bricks/issues/1317)) ([5fc5413](https://github.com/gaborage/go-bricks/commit/5fc54132abfaf1474e92af61c9014f6555ed5531))
* **messaging:** typed stream consumers skip poison, never hold it ([#1283](https://github.com/gaborage/go-bricks/issues/1283)) ([8962fe3](https://github.com/gaborage/go-bricks/commit/8962fe385ef97797bc942a5a060521a3d01675f5))


### Fixed

* **cache:** demote CacheConfig.Critical to a plain bool ([#1333](https://github.com/gaborage/go-bricks/issues/1333)) ([a50a05e](https://github.com/gaborage/go-bricks/commit/a50a05e159c0f8265f7b501183c3ce21b8dcc77c))
* **cache:** reject unknown MockCache operation names in assertions ([#1319](https://github.com/gaborage/go-bricks/issues/1319)) ([71ac723](https://github.com/gaborage/go-bricks/commit/71ac723a735a9dd82b4d02227d31c5e7a6413c63))
* **cache:** warn when the cleanup interval cannot beat idle TTL ([#1330](https://github.com/gaborage/go-bricks/issues/1330)) ([885e128](https://github.com/gaborage/go-bricks/commit/885e1282c5b548982ec6e0c401c6282c2e636123))
* **config:** reject the literal Local timezone ([#1314](https://github.com/gaborage/go-bricks/issues/1314)) ([77b342e](https://github.com/gaborage/go-bricks/commit/77b342e48a88d293b0bd55590743bea6c4b5e563))
* **database:** render RawExpression inline in Set, SetMap and Values ([#1332](https://github.com/gaborage/go-bricks/issues/1332)) ([02a004e](https://github.com/gaborage/go-bricks/commit/02a004e5b6c3811e0721c7766115d8c6ea25c9ed))
* **scheduler:** guard the Init timezone door with normalization ([#1331](https://github.com/gaborage/go-bricks/issues/1331)) ([1530d75](https://github.com/gaborage/go-bricks/commit/1530d75caf51fcde5b37836b2217a620930879b5))


### Changed

* **config,app:** one addressing engine behind every config-error door ([#1276](https://github.com/gaborage/go-bricks/issues/1276)) ([d662960](https://github.com/gaborage/go-bricks/commit/d66296015e2942dc6c9adc1b16d45f9cdb287ee3))
* **config:** rename validation.go to defaults.go, matching what remains ([#1293](https://github.com/gaborage/go-bricks/issues/1293)) ([8d41026](https://github.com/gaborage/go-bricks/commit/8d4102656094de53ecd823a749a2c3225f36a08d))
* **config:** split validation.go — link 1/6 ([#1284](https://github.com/gaborage/go-bricks/issues/1284)) ([31b6705](https://github.com/gaborage/go-bricks/commit/31b67055cfdfb732b1227a2835b45b47e9ccf7e5))
* **config:** split validation.go — link 2/6 ([#1285](https://github.com/gaborage/go-bricks/issues/1285)) ([fcd2e32](https://github.com/gaborage/go-bricks/commit/fcd2e3230f5469c54afa3991bb049ee734c45ba2))
* **config:** split validation.go — link 3/6 ([#1286](https://github.com/gaborage/go-bricks/issues/1286)) ([793e579](https://github.com/gaborage/go-bricks/commit/793e5795c174baed72d0093b266fb4ded4f791b2))
* **config:** split validation.go — link 4/6 ([#1287](https://github.com/gaborage/go-bricks/issues/1287)) ([301dfda](https://github.com/gaborage/go-bricks/commit/301dfdaefaa8236b05540d7e4ba3d01b9b5d2516))
* **config:** split validation.go — link 5/6 ([#1288](https://github.com/gaborage/go-bricks/issues/1288)) ([bfa9b74](https://github.com/gaborage/go-bricks/commit/bfa9b7478e61a8d7bfef3b495c15c03a9d772411))
* **config:** split validation.go — link 6/6 ([#1289](https://github.com/gaborage/go-bricks/issues/1289)) ([70cb79c](https://github.com/gaborage/go-bricks/commit/70cb79cfd752116a946fa5ecd7f2037f6cb47407))
* **database:** dispatch identifier quoting through a vendor renderer ([#1277](https://github.com/gaborage/go-bricks/issues/1277)) ([0878c9e](https://github.com/gaborage/go-bricks/commit/0878c9ed3ce65271bc99487d41569f8ae2b83cf3))
* **database:** move the expression methods onto the vendor renderer ([#1278](https://github.com/gaborage/go-bricks/issues/1278)) ([788ff42](https://github.com/gaborage/go-bricks/commit/788ff4250f1e52f7e2943ff3f7670320e43d456d))

## [0.61.0](https://github.com/gaborage/go-bricks/compare/v0.60.0...v0.61.0) (2026-08-31)


### ⚠ BREAKING CHANGES

* **app:** make the streams lane opt-in at the build graph ([#1268](https://github.com/gaborage/go-bricks/issues/1268))
* **app,cache:** address a tenant's cache config error to that tenant ([#1248](https://github.com/gaborage/go-bricks/issues/1248))
* **outbox:** drain each ledger key-ordered under one relay leader ([#1245](https://github.com/gaborage/go-bricks/issues/1245))
* **outbox:** order the ledger by a sequence and mark each row's lane ([#1241](https://github.com/gaborage/go-bricks/issues/1241))
* **config:** reject section names unreachable by env var ([#1243](https://github.com/gaborage/go-bricks/issues/1243))
* **database:** one acceptance rule for BuildUpsert column keys ([#1221](https://github.com/gaborage/go-bricks/issues/1221))
* **trace:** validate a pre-set traceparent before re-emitting it ([#1220](https://github.com/gaborage/go-bricks/issues/1220))
* **migration:** build the PostgreSQL Flyway JDBC URL in the framework ([#1188](https://github.com/gaborage/go-bricks/issues/1188))
* **database:** validate RawExpression aliases against the grammar ([#1203](https://github.com/gaborage/go-bricks/issues/1203))
* **observability:** record span errors by type at every sink ([#1189](https://github.com/gaborage/go-bricks/issues/1189))
* **server:** stop echoing request input in 400 error details ([#1181](https://github.com/gaborage/go-bricks/issues/1181))

### Added

* **app:** shared messaging tenancy on the classic lane ([#1244](https://github.com/gaborage/go-bricks/issues/1244)) ([80e3d71](https://github.com/gaborage/go-bricks/commit/80e3d71d82b7d0d8601f767cc33e9d83e46daf90))
* **config:** give the messaging kind a tenancy ([#1240](https://github.com/gaborage/go-bricks/issues/1240)) ([cbd2b26](https://github.com/gaborage/go-bricks/commit/cbd2b26b3f4cbfcb70b4f92dbf4218cbb98e0a6d))
* **database:** Having accepts qb.Expr and joins the annotation rule ([#1195](https://github.com/gaborage/go-bricks/issues/1195)) ([3093719](https://github.com/gaborage/go-bricks/commit/3093719cccc96bfba0597ded9ea6fbbc6341f856))
* **inbox:** drain the per-tenant hold and publish its backlog ([#1264](https://github.com/gaborage/go-bricks/issues/1264)) ([4665b64](https://github.com/gaborage/go-bricks/commit/4665b64b336bb936edb89bb9756cc43fc670ac73))
* **inbox:** park a failed stream delivery in a per-tenant hold ([#1253](https://github.com/gaborage/go-bricks/issues/1253)) ([479552d](https://github.com/gaborage/go-bricks/commit/479552dcd086b6bc4eca6f696b2433de5a146c1b))
* **logger:** add ErrorRedactor hook at the LogEvent.Err seam ([#1183](https://github.com/gaborage/go-bricks/issues/1183)) ([02b3ba0](https://github.com/gaborage/go-bricks/commit/02b3ba020b6b2f258e56895904dcb2ae6fdbc3e6))
* **messaging:** record settlement outcome on both lanes ([#1269](https://github.com/gaborage/go-bricks/issues/1269)) ([8c5aef1](https://github.com/gaborage/go-bricks/commit/8c5aef1f4cd9b3b851038e3090b03566b59e45b0)), closes [#1064](https://github.com/gaborage/go-bricks/issues/1064)
* **messaging:** retry a failed stream delivery in place within a bound ([#1242](https://github.com/gaborage/go-bricks/issues/1242)) ([da4a5ee](https://github.com/gaborage/go-bricks/commit/da4a5ee4d3dba902955fb2ad7515793acc65efcd))
* **messaging:** shared messaging tenancy on the streams lane ([#1246](https://github.com/gaborage/go-bricks/issues/1246)) ([94c7b85](https://github.com/gaborage/go-bricks/commit/94c7b854c120930e58c71a09c4cf76a1938c6bb8))
* **outbox:** drain each ledger key-ordered under one relay leader ([#1245](https://github.com/gaborage/go-bricks/issues/1245)) ([723e9a0](https://github.com/gaborage/go-bricks/commit/723e9a05b385333fb5dabcbd79c544c4516ae4d0))
* **outbox:** order the ledger by a sequence and mark each row's lane ([#1241](https://github.com/gaborage/go-bricks/issues/1241)) ([8ac578e](https://github.com/gaborage/go-bricks/commit/8ac578e1fcf9869b294af7848ef34b62d4c474bd))
* **outbox:** publish stream-lane rows through the native streams lane ([#1254](https://github.com/gaborage/go-bricks/issues/1254)) ([8690827](https://github.com/gaborage/go-bricks/commit/869082793ae9feb7d9bb24ca07c4ef0cc89ed032))


### Fixed

* **app,cache:** address a tenant's cache config error to that tenant ([#1248](https://github.com/gaborage/go-bricks/issues/1248)) ([70434ed](https://github.com/gaborage/go-bricks/commit/70434edb706c46b5c045f127df4796cdc2756358))
* **app:** make the streams lane opt-in at the build graph ([#1268](https://github.com/gaborage/go-bricks/issues/1268)) ([a8068d2](https://github.com/gaborage/go-bricks/commit/a8068d29852c0ab9e7ce6b9756f23618b3bdef2c)), closes [#1169](https://github.com/gaborage/go-bricks/issues/1169)
* **app:** recover a panicking create inside the resource pool ([#1237](https://github.com/gaborage/go-bricks/issues/1237)) ([8ab1216](https://github.com/gaborage/go-bricks/commit/8ab1216d9d972d79cc80e246e837145f9147d97d))
* **app:** stop folding a telemetry sink outage into shutdown ([#1235](https://github.com/gaborage/go-bricks/issues/1235)) ([b0204cf](https://github.com/gaborage/go-bricks/commit/b0204cfbebfcff971b1cca8b9410d8e24b2d690b))
* **config:** reject section names unreachable by env var ([#1243](https://github.com/gaborage/go-bricks/issues/1243)) ([d8d61e2](https://github.com/gaborage/go-bricks/commit/d8d61e217d96e729dee50e78f162c17b14be3a41))
* **database:** first deferred error wins; sort struct-driven columns ([#1199](https://github.com/gaborage/go-bricks/issues/1199)) ([44c0145](https://github.com/gaborage/go-bricks/commit/44c0145899ded00e97b84d93317621af2688bd63))
* **database:** identifier validators return the normalized identifier ([#1198](https://github.com/gaborage/go-bricks/issues/1198)) ([51def4b](https://github.com/gaborage/go-bricks/commit/51def4ba45249672dac8446c6f84dd3bec91d0eb))
* **database:** jf.Eq renders nil and slices like f.Eq ([#1204](https://github.com/gaborage/go-bricks/issues/1204)) ([c18870d](https://github.com/gaborage/go-bricks/commit/c18870d3e60748ae5869c33185659173f5045df7))
* **database:** one acceptance rule for BuildUpsert column keys ([#1221](https://github.com/gaborage/go-bricks/issues/1221)) ([b156dd8](https://github.com/gaborage/go-bricks/commit/b156dd8ade3494979ee36fce0ef799bd061f8df2))
* **database:** quote only the identifier in Oracle ORDER BY and From ([#1194](https://github.com/gaborage/go-bricks/issues/1194)) ([e781676](https://github.com/gaborage/go-bricks/commit/e7816760599f3f81c4bcca7cd56bbc457a3dfb8c))
* **database:** quote reserved-word columns on Insert Columns and SetMap ([#1186](https://github.com/gaborage/go-bricks/issues/1186)) ([4c4bed9](https://github.com/gaborage/go-bricks/commit/4c4bed927b2d38e31547aacd77308c07954bec99))
* **database:** quote-aware dot split; drop the function pass-through ([#1191](https://github.com/gaborage/go-bricks/issues/1191)) ([db5bb11](https://github.com/gaborage/go-bricks/commit/db5bb1104c4661352d4923cc9bcedf4d8df6515f))
* **database:** reject a nil config from a DBConfigProvider ([#1234](https://github.com/gaborage/go-bricks/issues/1234)) ([1453c3c](https://github.com/gaborage/go-bricks/commit/1453c3c7ec1dd45c46eab0c859a7a63a1f446a55))
* **database:** resolve nil operands at every filter door ([#1222](https://github.com/gaborage/go-bricks/issues/1222)) ([3fbdc7b](https://github.com/gaborage/go-bricks/commit/3fbdc7b714ee6b52ba47000a85f83b21335beae9))
* **database:** validate RawExpression aliases against the grammar ([#1203](https://github.com/gaborage/go-bricks/issues/1203)) ([7d04ef9](https://github.com/gaborage/go-bricks/commit/7d04ef93202e5c92a83254d5702007dd6c9c5613))
* **deps:** update aws-sdk-go-v2 monorepo ([#1103](https://github.com/gaborage/go-bricks/issues/1103)) ([813d537](https://github.com/gaborage/go-bricks/commit/813d53740d9f28e874e7397464fe2d17250f1cc2))
* **deps:** update aws-sdk-go-v2 monorepo ([#1215](https://github.com/gaborage/go-bricks/issues/1215)) ([0cec61d](https://github.com/gaborage/go-bricks/commit/0cec61d8d6eb0a7a056ee9bc9c5ae432126989df))
* **deps:** update module github.com/stretchr/testify to v1.12.1 ([#1086](https://github.com/gaborage/go-bricks/issues/1086)) ([bdf5583](https://github.com/gaborage/go-bricks/commit/bdf5583f00a71b37f68c224f5de281b90cf6c562))
* **deps:** update module go.opentelemetry.io/contrib/instrumentation/runtime to v0.71.0 ([#1214](https://github.com/gaborage/go-bricks/issues/1214)) ([46a242a](https://github.com/gaborage/go-bricks/commit/46a242a17e874131afecdc891797fd98fa4f2cf2))
* **deps:** update module google.golang.org/grpc to v1.83.2 ([#1210](https://github.com/gaborage/go-bricks/issues/1210)) ([a1e5d86](https://github.com/gaborage/go-bricks/commit/a1e5d8669ebecb30d11385d3cfdae7b146bf96fb))
* **deps:** update opentelemetry-go monorepo ([#1211](https://github.com/gaborage/go-bricks/issues/1211)) ([bd71d94](https://github.com/gaborage/go-bricks/commit/bd71d94e7a56bf951df9db09714bf73f26b3e5a6))
* **logger:** mask and redact the error field at the Err seam ([#1223](https://github.com/gaborage/go-bricks/issues/1223)) ([c719edf](https://github.com/gaborage/go-bricks/commit/c719edf4803659309a611c03aa397edd6d9289f2))
* **logger:** mask inside opaque payloads ([#1227](https://github.com/gaborage/go-bricks/issues/1227)) ([55e5fad](https://github.com/gaborage/go-bricks/commit/55e5fad04df3aa36989ef6c1a1fe382118464834))
* **messaging:** bound the publish frame's caller-supplied shortstrs ([#1228](https://github.com/gaborage/go-bricks/issues/1228)) ([dc03ecb](https://github.com/gaborage/go-bricks/commit/dc03ecb52e399f543a64b7f2378bd9353aea4f67))
* **messaging:** gate the decode summary's field path on the payload type ([#1176](https://github.com/gaborage/go-bricks/issues/1176)) ([de4d94d](https://github.com/gaborage/go-bricks/commit/de4d94d6d340d11de01aaf33f88d17e429bec930))
* **messaging:** skip a publish attempt the deadline cannot finish ([#1267](https://github.com/gaborage/go-bricks/issues/1267)) ([753de22](https://github.com/gaborage/go-bricks/commit/753de221b8b369593f76b719e3820c4d4cac615a)), closes [#1137](https://github.com/gaborage/go-bricks/issues/1137)
* **migration:** build the PostgreSQL Flyway JDBC URL in the framework ([#1188](https://github.com/gaborage/go-bricks/issues/1188)) ([e31d290](https://github.com/gaborage/go-bricks/commit/e31d2904c9faee4874a5d2c9f0d828ffc917fceb))
* **observability:** pin the OTLP exporter tests against the shutdown race ([#1226](https://github.com/gaborage/go-bricks/issues/1226)) ([ac2eb3d](https://github.com/gaborage/go-bricks/commit/ac2eb3d53844aac631ec564f233fd4923a82fca9))
* **observability:** record span errors by type at every sink ([#1189](https://github.com/gaborage/go-bricks/issues/1189)) ([9267634](https://github.com/gaborage/go-bricks/commit/926763495c4829db67902c8c599032b5e80ef181))
* **outbox:** dead-letter a destination the broker can never accept ([#1238](https://github.com/gaborage/go-bricks/issues/1238)) ([3c9606e](https://github.com/gaborage/go-bricks/commit/3c9606e5dc1d8081b5de9cbf8463e39af27c9d58))
* **server:** catch panics thrown outside Echo's Recover ([#1224](https://github.com/gaborage/go-bricks/issues/1224)) ([9693566](https://github.com/gaborage/go-bricks/commit/9693566b64af65894131c1865f36dd3b13fc06fe))
* **server:** re-pin the alloc tripwires for the Go 1.27 toolchain ([#1180](https://github.com/gaborage/go-bricks/issues/1180)) ([64d38da](https://github.com/gaborage/go-bricks/commit/64d38da8a6718732a40e1003fe463efff732a797))
* **server:** stop echoing request input in 400 error details ([#1181](https://github.com/gaborage/go-bricks/issues/1181)) ([19d5413](https://github.com/gaborage/go-bricks/commit/19d54132cb282126e41da05416561a210f310656))
* **trace:** validate a pre-set traceparent before re-emitting it ([#1220](https://github.com/gaborage/go-bricks/issues/1220)) ([aad091b](https://github.com/gaborage/go-bricks/commit/aad091b7e0b9a13d26a5108864e2cd9908156ae2))


### Changed

* **database:** collapse the f./jf. twin predicate shells ([#1274](https://github.com/gaborage/go-bricks/issues/1274)) ([d4a5a52](https://github.com/gaborage/go-bricks/commit/d4a5a522991277227e18dffca97b2683feb81bfd))
* **database:** one oracle quoting module in sqllex ([#1271](https://github.com/gaborage/go-bricks/issues/1271)) ([cfd0d55](https://github.com/gaborage/go-bricks/commit/cfd0d5577da47cfc1a2ec80d680ee7ee697401af)), closes [#1257](https://github.com/gaborage/go-bricks/issues/1257)
* **database:** spell the fast-path test without comparison literals ([#1273](https://github.com/gaborage/go-bricks/issues/1273)) ([f6993c2](https://github.com/gaborage/go-bricks/commit/f6993c204bba300d64bf124aa378403fbcf1e4b2))
* **messaging:** drop the recording logger's stored context ([#1239](https://github.com/gaborage/go-bricks/issues/1239)) ([c95c839](https://github.com/gaborage/go-bricks/commit/c95c8391ad297ac4ade0f87f68ab87e655bba043))
* **messaging:** extract one saturating backoff helper ([#1266](https://github.com/gaborage/go-bricks/issues/1266)) ([ec55f8a](https://github.com/gaborage/go-bricks/commit/ec55f8a68b625fd7d6cf9c14b41cd09851b79987)), closes [#1249](https://github.com/gaborage/go-bricks/issues/1249)

## [0.60.0](https://github.com/gaborage/go-bricks/compare/v0.59.0...v0.60.0) (2026-08-24)


### ⚠ BREAKING CHANGES

* **database:** validate the alias handed to Columns.As ([#1166](https://github.com/gaborage/go-bricks/issues/1166))
* **database:** validate RawExpression where it is consumed ([#1165](https://github.com/gaborage/go-bricks/issues/1165))
* **database:** validate every Filter and JoinFilter column identifier ([#1159](https://github.com/gaborage/go-bricks/issues/1159))
* **database:** validate SELECT and INSERT column identifiers ([#1155](https://github.com/gaborage/go-bricks/issues/1155))
* **database:** escape interior quotes and validate every table argument ([#1152](https://github.com/gaborage/go-bricks/issues/1152))
* **server,messaging,scheduler:** report a recovered panic by type ([#1136](https://github.com/gaborage/go-bricks/issues/1136))
* **logger,app:** walk JSON arrays without comparing uncomparable values ([#1131](https://github.com/gaborage/go-bricks/issues/1131))
* **server,config:** derive the client IP only from observed hops ([#1135](https://github.com/gaborage/go-bricks/issues/1135))
* **config:** a delivered-empty debug.allowedips fails configuration resolution ([#1130](https://github.com/gaborage/go-bricks/issues/1130))
* **server,messaging,trace:** validate trace identifiers at every door ([#1128](https://github.com/gaborage/go-bricks/issues/1128))
* **config,database:** address tenant-tree errors and hints to their section ([#1127](https://github.com/gaborage/go-bricks/issues/1127))
* **config:** a delivered-empty bool config value fails startup ([#1122](https://github.com/gaborage/go-bricks/issues/1122))
* **config,app:** a delivered-empty numeric config value fails startup ([#1112](https://github.com/gaborage/go-bricks/issues/1112))
* **config:** delete the unused TestKey* constant surface ([#1108](https://github.com/gaborage/go-bricks/issues/1108))
* **logger:** name key material instead of a bare "key" needle ([#1106](https://github.com/gaborage/go-bricks/issues/1106))
* **config:** address a database section's errors to that section ([#1115](https://github.com/gaborage/go-bricks/issues/1115))
* **database:** upsert column sets must name each column once ([#1105](https://github.com/gaborage/go-bricks/issues/1105))
* **config,scheduler:** one default per scheduler timeout key ([#1107](https://github.com/gaborage/go-bricks/issues/1107))
* **streams:** run the streams lane on the delivery pipeline ([#1082](https://github.com/gaborage/go-bricks/issues/1082))
* **trace:** validate inbound trace identifiers at one seam ([#1081](https://github.com/gaborage/go-bricks/issues/1081))
* **messaging:** the pipeline contains its own tail and invokes settlement ([#1080](https://github.com/gaborage/go-bricks/issues/1080))
* **messaging:** run the AMQP lane on the delivery pipeline ([#1058](https://github.com/gaborage/go-bricks/issues/1058))
* **app:** idle-cleanup maintenance moves into the managers ([#1055](https://github.com/gaborage/go-bricks/issues/1055))
* **app:** fold the dead lifecycle helpers into App and unexport the debug JSON types ([#1045](https://github.com/gaborage/go-bricks/issues/1045))

### Added

* **messaging:** add the delivery pipeline both consume lanes will share ([#1053](https://github.com/gaborage/go-bricks/issues/1053)) ([92d63e0](https://github.com/gaborage/go-bricks/commit/92d63e0e4ad0197ad1ec3bc4ad853020e7876f4e))
* **messaging:** add the fixture that drives the lane contract ([#1073](https://github.com/gaborage/go-bricks/issues/1073)) ([7776004](https://github.com/gaborage/go-bricks/commit/77760045d3a0dce1f44be8ee47301105ac745a56))
* **messaging:** add the identity family and its counter-example lane ([#1075](https://github.com/gaborage/go-bricks/issues/1075)) ([5695f6f](https://github.com/gaborage/go-bricks/commit/5695f6f8047bb4c0724d9d5d641d3a0968f5fc1e))
* **messaging:** add the telemetry family to the lane contract ([#1076](https://github.com/gaborage/go-bricks/issues/1076)) ([9924b1f](https://github.com/gaborage/go-bricks/commit/9924b1f346382ae4346dec0e87459bed2953e21b))
* **messaging:** declare the lane contract both messaging lanes must satisfy ([#1072](https://github.com/gaborage/go-bricks/issues/1072)) ([4ab8fdb](https://github.com/gaborage/go-bricks/commit/4ab8fdb05740f15bbfc13f6e836d1ae28fbd1be8))
* **messaging:** the pipeline contains its own tail and invokes settlement ([#1080](https://github.com/gaborage/go-bricks/issues/1080)) ([c508779](https://github.com/gaborage/go-bricks/commit/c508779a617329208896696d89df91bda4779ac3))


### Fixed

* **config,app:** a delivered-empty numeric config value fails startup ([#1112](https://github.com/gaborage/go-bricks/issues/1112)) ([daefb32](https://github.com/gaborage/go-bricks/commit/daefb32832970dff3b7417b14c5543bf6a738556))
* **config,database:** address tenant-tree errors and hints to their section ([#1127](https://github.com/gaborage/go-bricks/issues/1127)) ([0cd0f68](https://github.com/gaborage/go-bricks/commit/0cd0f68758af7f63cc7aa1526a6b42029aa1d097))
* **config,scheduler:** one default per scheduler timeout key ([#1107](https://github.com/gaborage/go-bricks/issues/1107)) ([9e2fc87](https://github.com/gaborage/go-bricks/commit/9e2fc871f968292f664dd330d2439b31d8c9b313))
* **config:** a delivered-empty bool config value fails startup ([#1122](https://github.com/gaborage/go-bricks/issues/1122)) ([1cede38](https://github.com/gaborage/go-bricks/commit/1cede3896fbffd7fdd134e19e0999c58d155f954))
* **config:** a delivered-empty debug.allowedips fails configuration resolution ([#1130](https://github.com/gaborage/go-bricks/issues/1130)) ([aa97155](https://github.com/gaborage/go-bricks/commit/aa971558b0c6c2a58b1a828635833ddf354aa063))
* **config:** address a database section's errors to that section ([#1115](https://github.com/gaborage/go-bricks/issues/1115)) ([c383588](https://github.com/gaborage/go-bricks/commit/c383588b2a81e81364c94b25e22b0ccc069e193d))
* **config:** delete the unused TestKey* constant surface ([#1108](https://github.com/gaborage/go-bricks/issues/1108)) ([f6b8016](https://github.com/gaborage/go-bricks/commit/f6b80161dfda5ba31ea56beaa83d3ec96e849f9b))
* **database:** escape interior quotes and validate every table argument ([#1152](https://github.com/gaborage/go-bricks/issues/1152)) ([a7cde6c](https://github.com/gaborage/go-bricks/commit/a7cde6c499c51b10dcca18662cff3912964213d3))
* **database:** upsert column sets must name each column once ([#1105](https://github.com/gaborage/go-bricks/issues/1105)) ([443d12b](https://github.com/gaborage/go-bricks/commit/443d12b6d672409207a0b5f80403e56d6bbfed1e))
* **database:** validate every Filter and JoinFilter column identifier ([#1159](https://github.com/gaborage/go-bricks/issues/1159)) ([b8e3941](https://github.com/gaborage/go-bricks/commit/b8e3941902f7414e0c8948ede42ad25cc85ed4b8))
* **database:** validate RawExpression where it is consumed ([#1165](https://github.com/gaborage/go-bricks/issues/1165)) ([f8525f6](https://github.com/gaborage/go-bricks/commit/f8525f64a1d2ace123abf3ba49c64fb49e07dcac))
* **database:** validate SELECT and INSERT column identifiers ([#1155](https://github.com/gaborage/go-bricks/issues/1155)) ([c3eb940](https://github.com/gaborage/go-bricks/commit/c3eb940002a47aa5b01c7a1724761f364b6a4068))
* **database:** validate the alias handed to Columns.As ([#1166](https://github.com/gaborage/go-bricks/issues/1166)) ([0005e97](https://github.com/gaborage/go-bricks/commit/0005e97fcfef0637a367d35f46496d2e3da0bb89))
* **deps:** update module github.com/fxamacker/cbor/v2 to v2.9.3 ([#1060](https://github.com/gaborage/go-bricks/issues/1060)) ([e996b13](https://github.com/gaborage/go-bricks/commit/e996b131ee0bf1edc30316c6d36fd0b8b58e8ee8))
* **deps:** update module github.com/rabbitmq/amqp091-go to v1.14.0 ([#1062](https://github.com/gaborage/go-bricks/issues/1062)) ([0848188](https://github.com/gaborage/go-bricks/commit/084818802d6f36738dbb8241b2be3b1541f34188))
* **deps:** update module github.com/stretchr/testify to v1.12.0 ([#1046](https://github.com/gaborage/go-bricks/issues/1046)) ([9243568](https://github.com/gaborage/go-bricks/commit/924356892409fa4613e8e034e2cbd3aa2cfdb2f1))
* **deps:** update module google.golang.org/grpc to v1.83.1 ([#1085](https://github.com/gaborage/go-bricks/issues/1085)) ([53f3408](https://github.com/gaborage/go-bricks/commit/53f3408b8964293998816954d6e3d69c8d7dd2ce))
* **logger,app:** walk JSON arrays without comparing uncomparable values ([#1131](https://github.com/gaborage/go-bricks/issues/1131)) ([71c1255](https://github.com/gaborage/go-bricks/commit/71c1255157f96814620daf99a5d448d667ce9cc1))
* **logger:** name key material instead of a bare "key" needle ([#1106](https://github.com/gaborage/go-bricks/issues/1106)) ([71a7df9](https://github.com/gaborage/go-bricks/commit/71a7df997b5da6adaa0b0ba065da9a0fcb1738bd))
* **messaging:** align published CorrelationId with X-Request-ID ([#1099](https://github.com/gaborage/go-bricks/issues/1099)) ([db54b50](https://github.com/gaborage/go-bricks/commit/db54b507840e4a44843f468ddb42c465f60d580f))
* **messaging:** re-bind the trace ID, share one outcome-log spine ([#1068](https://github.com/gaborage/go-bricks/issues/1068)) ([03e7c5f](https://github.com/gaborage/go-bricks/commit/03e7c5f9e1f8e430728a400fb7075b72a956b78f))
* **migration:** validate and forward database.tls in the migrate CLI ([#1041](https://github.com/gaborage/go-bricks/issues/1041)) ([a8df861](https://github.com/gaborage/go-bricks/commit/a8df86165127faeb7466b8ab3873e01bfd2f76b4))
* **outbox:** bound the error text the relay persists ([#1084](https://github.com/gaborage/go-bricks/issues/1084)) ([cbd2d9e](https://github.com/gaborage/go-bricks/commit/cbd2d9eb2aff2767cfa4a8b09ee86252d680764b))
* **scheduler:** record job metrics under the traced context ([#1102](https://github.com/gaborage/go-bricks/issues/1102)) ([8c0afcd](https://github.com/gaborage/go-bricks/commit/8c0afcdc26e95b7689b54e88efeff3bac03c7ba2))
* **server,config:** derive the client IP only from observed hops ([#1135](https://github.com/gaborage/go-bricks/issues/1135)) ([da02570](https://github.com/gaborage/go-bricks/commit/da0257063321e9c7590950c38e8cb3201f110ee9))
* **server,messaging,scheduler:** report a recovered panic by type ([#1136](https://github.com/gaborage/go-bricks/issues/1136)) ([e7aef8c](https://github.com/gaborage/go-bricks/commit/e7aef8cc637756be716e5481541f9fa7e94ae20f))
* **server,messaging,trace:** validate trace identifiers at every door ([#1128](https://github.com/gaborage/go-bricks/issues/1128)) ([d715a7c](https://github.com/gaborage/go-bricks/commit/d715a7c5aab9fd0e03b87aa5c0e1036f492a8e94))
* **server:** gate response error detail on debug and development ([#1161](https://github.com/gaborage/go-bricks/issues/1161)) ([dfd77d1](https://github.com/gaborage/go-bricks/commit/dfd77d1789a5b892e13b942b311f49113d6fa082))
* **trace:** validate inbound trace identifiers at one seam ([#1081](https://github.com/gaborage/go-bricks/issues/1081)) ([27acbf6](https://github.com/gaborage/go-bricks/commit/27acbf6ddf051aac5bf2dbdc9f1f9de870f8335e))


### Changed

* **app:** each resource kind owns a slot for probe, pre-init and close ([#1048](https://github.com/gaborage/go-bricks/issues/1048)) ([ccb6889](https://github.com/gaborage/go-bricks/commit/ccb6889d1c13bc77b7f434f81ece75ba88f0c669))
* **app:** fold the dead lifecycle helpers into App and unexport the debug JSON types ([#1045](https://github.com/gaborage/go-bricks/issues/1045)) ([fceb4b8](https://github.com/gaborage/go-bricks/commit/fceb4b8ac6101a4292e9ae2726b4255d515c6660))
* **app:** idle-cleanup maintenance moves into the managers ([#1055](https://github.com/gaborage/go-bricks/issues/1055)) ([db8dfe7](https://github.com/gaborage/go-bricks/commit/db8dfe716619553ac90511cc318d903ae640bbe9))
* **app:** judge every readiness kind from one probe description ([#1042](https://github.com/gaborage/go-bricks/issues/1042)) ([65e243b](https://github.com/gaborage/go-bricks/commit/65e243b7857d9f62ab24c28d8a229ae2651fcaac))
* **app:** render /ready and the debug view from the readiness module ([#1043](https://github.com/gaborage/go-bricks/issues/1043)) ([c3fb714](https://github.com/gaborage/go-bricks/commit/c3fb7144b3e59b5f1408b1dd367c9373e1afb35e))
* **app:** run the start and stop phases through the slots ([#1052](https://github.com/gaborage/go-bricks/issues/1052)) ([5e3d951](https://github.com/gaborage/go-bricks/commit/5e3d951c95410542b405e3e5ca4842aa15398451))
* **config:** derive the owned koanf defaults from normalize ([#1116](https://github.com/gaborage/go-bricks/issues/1116)) ([4c94c8f](https://github.com/gaborage/go-bricks/commit/4c94c8f20b44c8124b9d005fd74dd0c2d266e0c5))
* **config:** fold scheduler timeout defaults into the derived set ([#1117](https://github.com/gaborage/go-bricks/issues/1117)) ([c0104aa](https://github.com/gaborage/go-bricks/commit/c0104aac62595ce8f9965222f765a37675c71d13))
* **messaging:** one consume recorder for both lanes ([#1050](https://github.com/gaborage/go-bricks/issues/1050)) ([41d919f](https://github.com/gaborage/go-bricks/commit/41d919fc4641e6fe0d442d77f029037109001b83))
* **messaging:** run the AMQP lane on the delivery pipeline ([#1058](https://github.com/gaborage/go-bricks/issues/1058)) ([5d6f100](https://github.com/gaborage/go-bricks/commit/5d6f100c59d783876309b54c01ec729c002f3e27))
* **streams:** route the manager through an unexported Environment port ([#1049](https://github.com/gaborage/go-bricks/issues/1049)) ([d8c3b63](https://github.com/gaborage/go-bricks/commit/d8c3b63fb57ff530561e189a2c35c99df9c69fe6))
* **streams:** run the streams lane on the delivery pipeline ([#1082](https://github.com/gaborage/go-bricks/issues/1082)) ([ef35baa](https://github.com/gaborage/go-bricks/commit/ef35baad9ff32dd3f2ab6eafabbce5cc64234039))

## [0.59.0](https://github.com/gaborage/go-bricks/compare/v0.58.1...v0.59.0) (2026-08-17)


### ⚠ BREAKING CHANGES

* **config,keystore:** keystore.secretminlength is a tri-state pointer ([#1039](https://github.com/gaborage/go-bricks/issues/1039))
* **app:** validate the config on every construction path ([#1019](https://github.com/gaborage/go-bricks/issues/1019))
* **config:** fail closed on database.tls misconfiguration ([#1005](https://github.com/gaborage/go-bricks/issues/1005))
* **database:** require upsert conflict columns in the insert set ([#996](https://github.com/gaborage/go-bricks/issues/996))
* **config:** infer type and validate vendor rules on dynamic configs ([#1002](https://github.com/gaborage/go-bricks/issues/1002))
* **database:** reject conflict columns in the upsert update set on both vendors ([#991](https://github.com/gaborage/go-bricks/issues/991))
* **migration:** redact role passwords before the newline split ([#989](https://github.com/gaborage/go-bricks/issues/989))
* **cache:** add CompareAndDelete for safe conditional release ([#977](https://github.com/gaborage/go-bricks/issues/977))
* **messaging:** consume RabbitMQ stream queues over AMQP 0.9.1 ([#967](https://github.com/gaborage/go-bricks/issues/967))
* **server:** derive client IP through trusted proxies, not raw XFF ([#965](https://github.com/gaborage/go-bricks/issues/965))

### Added

* **app:** start native stream consumers during prepareRuntime ([#973](https://github.com/gaborage/go-bricks/issues/973)) ([371236a](https://github.com/gaborage/go-bricks/commit/371236afe467e151e58fb15fc8d0609badd7018e))
* **cache:** add CompareAndDelete for safe conditional release ([#977](https://github.com/gaborage/go-bricks/issues/977)) ([fae813f](https://github.com/gaborage/go-bricks/commit/fae813f115e66c1aa98b6ad8976df65c5a33a856))
* **config:** add the messaging.streams configuration block ([#972](https://github.com/gaborage/go-bricks/issues/972)) ([058a3a3](https://github.com/gaborage/go-bricks/commit/058a3a37e3d75827319e95e4fe96297dd6254660))
* **messaging:** add stream declarations and offset positions ([#970](https://github.com/gaborage/go-bricks/issues/970)) ([4d16e36](https://github.com/gaborage/go-bricks/commit/4d16e36be0a0bc85b14da2fcb1bcabc290bc9373))
* **messaging:** add the native stream consumption manager ([#971](https://github.com/gaborage/go-bricks/issues/971)) ([03c88b2](https://github.com/gaborage/go-bricks/commit/03c88b2bbd156fc5ad5032c976664b5ae43e3750))
* **messaging:** consume RabbitMQ stream queues over AMQP 0.9.1 ([#967](https://github.com/gaborage/go-bricks/issues/967)) ([574bac6](https://github.com/gaborage/go-bricks/commit/574bac6c36093234f7ed8bca66a3a744866b9533))
* **streams:** add confirmed native publishing to plain streams ([#1007](https://github.com/gaborage/go-bricks/issues/1007)) ([dcfd3bc](https://github.com/gaborage/go-bricks/commit/dcfd3bc67cf13d3e3e0c030e829913a887ec5548))
* **streams:** consume super streams as a partitioned group ([#986](https://github.com/gaborage/go-bricks/issues/986)) ([59a3876](https://github.com/gaborage/go-bricks/commit/59a3876e3cb9133d83b4888e15dbd6ec89988b5c))
* **streams:** declare super streams and their consumers ([#984](https://github.com/gaborage/go-bricks/issues/984)) ([59feb6b](https://github.com/gaborage/go-bricks/commit/59feb6b3a19e794f7b3215c7119b719b09a0326c))
* **streams:** publish to super streams by routing key ([#1010](https://github.com/gaborage/go-bricks/issues/1010)) ([acbc8d8](https://github.com/gaborage/go-bricks/commit/acbc8d87ab7ddc14def90f6f285f6215c5ef3d7b))


### Fixed

* **app:** validate the config on every construction path ([#1019](https://github.com/gaborage/go-bricks/issues/1019)) ([6d9733a](https://github.com/gaborage/go-bricks/commit/6d9733a26ba047b6ba91272ef3b05fa6a5c51155))
* **config,keystore:** keystore.secretminlength is a tri-state pointer ([#1039](https://github.com/gaborage/go-bricks/issues/1039)) ([b6efcea](https://github.com/gaborage/go-bricks/commit/b6efceafffb81aae0117b96b6e66d136eaf8f03f))
* **config:** fail closed on database.tls misconfiguration ([#1005](https://github.com/gaborage/go-bricks/issues/1005)) ([f16c35d](https://github.com/gaborage/go-bricks/commit/f16c35d8f331c200ff45c343c9ac028a40120653))
* **config:** infer type and validate vendor rules on dynamic configs ([#1002](https://github.com/gaborage/go-bricks/issues/1002)) ([b30c2f5](https://github.com/gaborage/go-bricks/commit/b30c2f5f8b9055229ffeafa8fd8a7127f322d559))
* **database:** match upsert conflict columns by vendor identity ([#1000](https://github.com/gaborage/go-bricks/issues/1000)) ([42ac212](https://github.com/gaborage/go-bricks/commit/42ac212190f5da9953af4ebc81f31979704f7fa3))
* **database:** reject conflict columns in the upsert update set on both vendors ([#991](https://github.com/gaborage/go-bricks/issues/991)) ([c5ba4df](https://github.com/gaborage/go-bricks/commit/c5ba4df8213ddd9a5a1eb46b4c0e21383d1556ef))
* **database:** require upsert conflict columns in the insert set ([#996](https://github.com/gaborage/go-bricks/issues/996)) ([d554696](https://github.com/gaborage/go-bricks/commit/d554696ce504d69c556e8598a494c84b0007507b))
* **deps:** update aws-sdk-go-v2 monorepo ([#961](https://github.com/gaborage/go-bricks/issues/961)) ([510d359](https://github.com/gaborage/go-bricks/commit/510d3594298c9dc4edd598386edf30d9611cccaf))
* **deps:** update aws-sdk-go-v2 monorepo ([#990](https://github.com/gaborage/go-bricks/issues/990)) ([ee3bac8](https://github.com/gaborage/go-bricks/commit/ee3bac84a0052885ae44c8af6be94111d9ce71e8))
* **deps:** update module github.com/gaborage/go-bricks to v0.58.1 ([#960](https://github.com/gaborage/go-bricks/issues/960)) ([569eea0](https://github.com/gaborage/go-bricks/commit/569eea0c11e3590eb7198e449a18702b8267b896))
* **deps:** upgrade integration images and Renovate-manage the pins ([#993](https://github.com/gaborage/go-bricks/issues/993)) ([be321fe](https://github.com/gaborage/go-bricks/commit/be321fe23574b953212842615487c96476172093))
* **migration:** redact role passwords before the newline split ([#989](https://github.com/gaborage/go-bricks/issues/989)) ([6a0e8d5](https://github.com/gaborage/go-bricks/commit/6a0e8d52fcc34a2e792d9c4d15437a0da23561fa))
* **mutatediff:** exclude the integration-only containers package ([#969](https://github.com/gaborage/go-bricks/issues/969)) ([93d005b](https://github.com/gaborage/go-bricks/commit/93d005bbc69a6339ebc5257abfeac216bd6ea19e))
* **mutate:** sandbox gate builds away from shared GOCACHE ([#1008](https://github.com/gaborage/go-bricks/issues/1008)) ([ed76b9a](https://github.com/gaborage/go-bricks/commit/ed76b9a08d35e76e2545d95c969ed82d6c2f071f))
* **mutate:** skip packages whose dry run yields no report ([#1017](https://github.com/gaborage/go-bricks/issues/1017)) ([f566861](https://github.com/gaborage/go-bricks/commit/f5668617034c0b8e658c968da26701729a735e9e))
* **server:** derive client IP through trusted proxies, not raw XFF ([#965](https://github.com/gaborage/go-bricks/issues/965)) ([925665d](https://github.com/gaborage/go-bricks/commit/925665de08b6fed3a0696dd968c95154e26a35ab))
* **streams:** resume from a known position when an offset query fails ([#985](https://github.com/gaborage/go-bricks/issues/985)) ([f2a17aa](https://github.com/gaborage/go-bricks/commit/f2a17aaebdbf572a2a42ffb840fa91679f896dc7))
* **testing:** permit transient non-exclusive queues in RabbitMQ testcontainer ([#999](https://github.com/gaborage/go-bricks/issues/999)) ([d1943fe](https://github.com/gaborage/go-bricks/commit/d1943feb4b2137b89a7ec08444a5afe2cc936695))


### Changed

* **config,app:** delete the mirrored defaults the bypass required ([#1021](https://github.com/gaborage/go-bricks/issues/1021)) ([2112a3a](https://github.com/gaborage/go-bricks/commit/2112a3aeafb9651e021a217b937cab35fc720af1))
* **config:** one database-section normalization module behind two doors ([#1016](https://github.com/gaborage/go-bricks/issues/1016)) ([0862124](https://github.com/gaborage/go-bricks/commit/0862124247ef8a32162982c89f3280dc5271dc44))
* **config:** presence step heads normalize; split multitenant and databases ([#1033](https://github.com/gaborage/go-bricks/issues/1033)) ([482db21](https://github.com/gaborage/go-bricks/commit/482db210a235859a4f1d018ca0e2c02e11d00096))
* **config:** split cache and messaging into normalize and check phases ([#1035](https://github.com/gaborage/go-bricks/issues/1035)) ([8f0b232](https://github.com/gaborage/go-bricks/commit/8f0b232aba307f1873e147316731f5b0ff8ab5fc))
* **config:** split Validate into normalize and check phases ([#1032](https://github.com/gaborage/go-bricks/issues/1032)) ([3646020](https://github.com/gaborage/go-bricks/commit/3646020146e38f55a15ecfcc4df38954772258e9))

## [0.58.1](https://github.com/gaborage/go-bricks/compare/v0.58.0...v0.58.1) (2026-08-10)


### Fixed

* **app:** request the per-goroutine pprof dump the analyzer parses ([#941](https://github.com/gaborage/go-bricks/issues/941)) ([0859fb1](https://github.com/gaborage/go-bricks/commit/0859fb13e3891369a2891bbb4dd104752e64fbaa))
* **app:** stop doomed cache probe leases and messaging body contradiction ([#947](https://github.com/gaborage/go-bricks/issues/947)) ([c0f23a5](https://github.com/gaborage/go-bricks/commit/c0f23a548df9712ae3082e603b5c49e58d8e4fe0))
* **build:** restore make test-integration package list ([#944](https://github.com/gaborage/go-bricks/issues/944)) ([b4d47ea](https://github.com/gaborage/go-bricks/commit/b4d47ea9167da55efd2207f160d016fa2775b8fd))
* **cache:** clamp sub-millisecond CompareAndSet TTLs to 1ms ([#946](https://github.com/gaborage/go-bricks/issues/946)) ([90207cd](https://github.com/gaborage/go-bricks/commit/90207cd6df94da2ed405f396d2fe1be116be5e68))
* **cache:** preserve sub-second time.Time precision in CBOR ([#937](https://github.com/gaborage/go-bricks/issues/937)) ([b2cf8b9](https://github.com/gaborage/go-bricks/commit/b2cf8b9f11b43115838289db774766b4ee0d0950))
* **cache:** register the documented cache.manager.* metrics ([#936](https://github.com/gaborage/go-bricks/issues/936)) ([595bb58](https://github.com/gaborage/go-bricks/commit/595bb58f7f4b43d72ed2f25c4c648d4fe76ae6f9))
* **config:** reject NaN trace sampling rate ([#953](https://github.com/gaborage/go-bricks/issues/953)) ([f63747b](https://github.com/gaborage/go-bricks/commit/f63747b80298413877cfaec7d21a3788351fdc0e))
* **database:** keep the PostgreSQL DSN out of ParseConfig startup errors ([#945](https://github.com/gaborage/go-bricks/issues/945)) ([9d15521](https://github.com/gaborage/go-bricks/commit/9d15521c33237dbcd086f71d2c12b3843f9acca7))
* **deps:** update aws-sdk-go-v2 monorepo ([#891](https://github.com/gaborage/go-bricks/issues/891)) ([fa5f791](https://github.com/gaborage/go-bricks/commit/fa5f7918862b4151fff2ce2bf65c71850144a506))
* **deps:** update module github.com/gaborage/go-bricks to v0.58.0 ([#930](https://github.com/gaborage/go-bricks/issues/930)) ([f59ef0f](https://github.com/gaborage/go-bricks/commit/f59ef0f9791ccc69976a30ab300527d2c3f98820))
* **deps:** update testcontainers-go monorepo to v0.44.0 ([#910](https://github.com/gaborage/go-bricks/issues/910)) ([0920464](https://github.com/gaborage/go-bricks/commit/09204641fac63053e2223bcef444d8ecf98b694a))
* **messaging:** EnsureConsumers fails closed after manager Close ([#950](https://github.com/gaborage/go-bricks/issues/950)) ([06ac6e5](https://github.com/gaborage/go-bricks/commit/06ac6e5ebd335e9879d6e7a971a9a36e572d5d2b))
* **messaging:** record consume metrics on success and start a receive span ([#940](https://github.com/gaborage/go-bricks/issues/940)) ([799641f](https://github.com/gaborage/go-bricks/commit/799641f3fe3d8549d7249caf4e9b83509c3deb55))
* **migration:** guard tenant-source redirects and cap response reads ([#942](https://github.com/gaborage/go-bricks/issues/942)) ([1e808cb](https://github.com/gaborage/go-bricks/commit/1e808cb54bf4ebba1832d2ceb056c2fae6ed8e67))
* **observability:** sample logs at 0.01% resolution, not whole percent ([#949](https://github.com/gaborage/go-bricks/issues/949)) ([7ab1b32](https://github.com/gaborage/go-bricks/commit/7ab1b32bbab05356f268ad8504ae2459dee455dd))
* **resourcepool:** Close defers leased entries to final release ([#952](https://github.com/gaborage/go-bricks/issues/952)) ([7b8fa84](https://github.com/gaborage/go-bricks/commit/7b8fa846620690413dc29f5e8fc33ca0e2d7fb00))
* **server:** bind header slices of named string types ([#939](https://github.com/gaborage/go-bricks/issues/939)) ([e609408](https://github.com/gaborage/go-bricks/commit/e60940833c692d1485028f58b3949f5936951c06))


### Changed

* **logger:** first-byte dispatch for sensitive-field matching ([#948](https://github.com/gaborage/go-bricks/issues/948)) ([b55194e](https://github.com/gaborage/go-bricks/commit/b55194e75baacf5097f6d638b1e96c0d87eb6f49))
* **messaging/httpclient/database:** guard debug log sites and fold SQL prefix matching ([#954](https://github.com/gaborage/go-bricks/issues/954)) ([89ae7a9](https://github.com/gaborage/go-bricks/commit/89ae7a93940cfab48a54d2b939bf17141b6a11a1))
* **messaging:** drop the per-delivery WithFields logger layer ([#951](https://github.com/gaborage/go-bricks/issues/951)) ([7259011](https://github.com/gaborage/go-bricks/commit/7259011c7a16572f029136290309eacd0aef711e))
* **observability:** single-walk log routing; drop bridge re-walk ([#955](https://github.com/gaborage/go-bricks/issues/955)) ([8c1c017](https://github.com/gaborage/go-bricks/commit/8c1c017c1d01f21ca35b502b649a5f79662b5e8d))

## [0.58.0](https://github.com/gaborage/go-bricks/compare/v0.57.0...v0.58.0) (2026-08-08)


### ⚠ BREAKING CHANGES

* **observability:** log records stop duplicating resource identity ([#929](https://github.com/gaborage/go-bricks/issues/929))
* **logger:** reserve resource-identity namespaces in OTel bridge ([#920](https://github.com/gaborage/go-bricks/issues/920))
* **jose:** remove dead PolicyRegistry from the public API ([#916](https://github.com/gaborage/go-bricks/issues/916))
* **app:** fail startup when the cache manager cannot be built ([#919](https://github.com/gaborage/go-bricks/issues/919))
* **server:** remove unreferenced Test*Timeout constants ([#917](https://github.com/gaborage/go-bricks/issues/917))

### Fixed

* **app:** fail startup when the cache manager cannot be built ([#919](https://github.com/gaborage/go-bricks/issues/919)) ([a0e3ceb](https://github.com/gaborage/go-bricks/commit/a0e3ceb44e12754da644f8b2cbcffccf4b7894d7))
* **database:** keep Oracle pagination above math.MaxInt ([#922](https://github.com/gaborage/go-bricks/issues/922)) ([378e4ba](https://github.com/gaborage/go-bricks/commit/378e4bad95299bebe6b9e5a6cbf6603c45f0554a))
* **deps:** update module github.com/gaborage/go-bricks to v0.57.0 ([#911](https://github.com/gaborage/go-bricks/issues/911)) ([b0627b2](https://github.com/gaborage/go-bricks/commit/b0627b264626f0cb7dfe4fdb93513cc6ad97ec3b))
* **jose:** remove dead PolicyRegistry from the public API ([#916](https://github.com/gaborage/go-bricks/issues/916)) ([3f90ddc](https://github.com/gaborage/go-bricks/commit/3f90ddc3436ceedc925457a3d350fe302bc16364))
* **logger:** reserve resource-identity namespaces in OTel bridge ([#920](https://github.com/gaborage/go-bricks/issues/920)) ([099cd40](https://github.com/gaborage/go-bricks/commit/099cd40ddf2629a423e80c7f8afe41cd884cf48e))
* **observability:** log records stop duplicating resource identity ([#929](https://github.com/gaborage/go-bricks/issues/929)) ([eca4ee1](https://github.com/gaborage/go-bricks/commit/eca4ee1e45968a5aa8089d16a4f7a66ca46e1367))
* **server:** remove unreferenced Test*Timeout constants ([#917](https://github.com/gaborage/go-bricks/issues/917)) ([b633b17](https://github.com/gaborage/go-bricks/commit/b633b17cd0aa7e8c688839b2ef96085f64ebf101))


### Changed

* **mutatediff:** cache clean per-package mutation results ([#923](https://github.com/gaborage/go-bricks/issues/923)) ([6e7717e](https://github.com/gaborage/go-bricks/commit/6e7717e886338bdd9f799a0162b6b76f8bf8bcce))
* **observability:** stop allocating per log record on export ([#918](https://github.com/gaborage/go-bricks/issues/918)) ([8e20490](https://github.com/gaborage/go-bricks/commit/8e2049094fb421a0910d605fded11ebefdbfdb33))

## [0.57.0](https://github.com/gaborage/go-bricks/compare/v0.56.0...v0.57.0) (2026-08-07)


### ⚠ BREAKING CHANGES

* **httpclient:** validate JOSE policies at Build time ([#908](https://github.com/gaborage/go-bricks/issues/908))
* **app:** refuse to register debug endpoints with no access control ([#905](https://github.com/gaborage/go-bricks/issues/905))
* **config:** a delivered-but-empty database identity field fails startup ([#897](https://github.com/gaborage/go-bricks/issues/897))
* **config:** infer database.type from the connectionstring scheme ([#896](https://github.com/gaborage/go-bricks/issues/896))
* **outbox:** fail startup without a usable outbox/inbox database ([#892](https://github.com/gaborage/go-bricks/issues/892))

### Added

* **messaging:** expose delivery metadata to typed consumers ([72da338](https://github.com/gaborage/go-bricks/commit/72da33888e8858a9ff59694390db237657ff3716))
* **messaging:** expose delivery metadata to typed consumers ([#899](https://github.com/gaborage/go-bricks/issues/899)) ([72da338](https://github.com/gaborage/go-bricks/commit/72da33888e8858a9ff59694390db237657ff3716))


### Fixed

* **app:** drop db_stats.connections from /ready's 200 body ([#889](https://github.com/gaborage/go-bricks/issues/889)) ([0854123](https://github.com/gaborage/go-bricks/commit/0854123a0f93925a4716786297dded48c435e11c))
* **app:** fail startup when consumer bootstrap fails for declared consumers ([#907](https://github.com/gaborage/go-bricks/issues/907)) ([34b97cf](https://github.com/gaborage/go-bricks/commit/34b97cfe5666b6d6475c1964702239ed17fc9d8a))
* **app:** refuse to register debug endpoints with no access control ([#905](https://github.com/gaborage/go-bricks/issues/905)) ([ab24463](https://github.com/gaborage/go-bricks/commit/ab24463e51ab6be2e9852f0106b2e2dd5019273f))
* **app:** sanitize every critical probe's /ready error by default ([#888](https://github.com/gaborage/go-bricks/issues/888)) ([79d20cb](https://github.com/gaborage/go-bricks/commit/79d20cb4fed5d0ebf2d78028b93677cce3681175))
* **app:** serve a fixed public error for the database readiness probe ([#887](https://github.com/gaborage/go-bricks/issues/887)) ([fe17325](https://github.com/gaborage/go-bricks/commit/fe17325607a4c8b5fb52a54199ab3f7b1e3ebdc4))
* **app:** warn for named databases with parameter logging enabled ([#909](https://github.com/gaborage/go-bricks/issues/909)) ([f5dbbb7](https://github.com/gaborage/go-bricks/commit/f5dbbb72a4a13854a1ffa57204972c4728907954))
* **config:** a delivered-but-empty database identity field fails startup ([#897](https://github.com/gaborage/go-bricks/issues/897)) ([590ee62](https://github.com/gaborage/go-bricks/commit/590ee6269f41e94d244743ed72d00da65ab996cb)), closes [#880](https://github.com/gaborage/go-bricks/issues/880) [#880](https://github.com/gaborage/go-bricks/issues/880)
* **config:** infer database.type from the connectionstring scheme ([#896](https://github.com/gaborage/go-bricks/issues/896)) ([a790e43](https://github.com/gaborage/go-bricks/commit/a790e43fc84a64d8821778708adfe887b0f2934a))
* **config:** ship parameter logging off in the example config ([#906](https://github.com/gaborage/go-bricks/issues/906)) ([bd304ee](https://github.com/gaborage/go-bricks/commit/bd304ee41dca4294b0bec25971d512d4a4284e00))
* **deps:** update module github.com/gaborage/go-bricks to v0.56.0 ([#884](https://github.com/gaborage/go-bricks/issues/884)) ([ac6b5a8](https://github.com/gaborage/go-bricks/commit/ac6b5a8c45c0bfc0f1da8b14302a9471bc83d427))
* **deps:** update module go.opentelemetry.io/contrib/instrumentation/runtime to v0.70.0 ([#875](https://github.com/gaborage/go-bricks/issues/875)) ([bdcdcf5](https://github.com/gaborage/go-bricks/commit/bdcdcf5570c04d4289db50c89ad4e2ad71e49369))
* **httpclient:** validate JOSE policies at Build time ([#908](https://github.com/gaborage/go-bricks/issues/908)) ([dc5e057](https://github.com/gaborage/go-bricks/commit/dc5e05762b42060ce0c4d6d2cb4662572d882125))
* **outbox:** fail startup without a usable outbox/inbox database ([#892](https://github.com/gaborage/go-bricks/issues/892)) ([90ef35d](https://github.com/gaborage/go-bricks/commit/90ef35d917f6576345e4352abf607625771f231b))

## [0.56.0](https://github.com/gaborage/go-bricks/compare/v0.55.0...v0.56.0) (2026-08-05)


### ⚠ BREAKING CHANGES

* **config:** report an unconfigured database as not_configured ([#881](https://github.com/gaborage/go-bricks/issues/881))
* **app:** report cache health on /ready, strict by default ([#870](https://github.com/gaborage/go-bricks/issues/870))
* **cache:** remove the dead and drifted Manager interface ([#865](https://github.com/gaborage/go-bricks/issues/865))
* **httpclient:** Build returns an error on unsafe transport composition ([#845](https://github.com/gaborage/go-bricks/issues/845))

### Added

* **app:** let modules declare a required database via DatabaseRequirer ([#878](https://github.com/gaborage/go-bricks/issues/878)) ([36f916f](https://github.com/gaborage/go-bricks/commit/36f916fc98a5802def7a28a16033c15702fcf741))
* **cmd:** seal-payload CLI generating compact JWE-of-JWS for curl testing ([#807](https://github.com/gaborage/go-bricks/issues/807)) ([282f495](https://github.com/gaborage/go-bricks/commit/282f495a4a0ff29e23da9228c7fecacff161f98d))
* **jose:** add CheckJTIReplay for cache-backed jti replay detection ([#811](https://github.com/gaborage/go-bricks/issues/811)) ([1b6de4e](https://github.com/gaborage/go-bricks/commit/1b6de4ebdc9a698e1089e813a61e890cd628c5f6))
* **logger:** mask PCI card-data fields by default ([#827](https://github.com/gaborage/go-bricks/issues/827)) ([8a2bf60](https://github.com/gaborage/go-bricks/commit/8a2bf608e56f952d90c289d078559d545ad30b2e))
* **messaging:** typed consumer payload binding ([#849](https://github.com/gaborage/go-bricks/issues/849)) ([20abee0](https://github.com/gaborage/go-bricks/commit/20abee03667b4a3679c635a773988ddb2c6efb0a))
* **mutatediff:** bound the CPU make mutate consumes ([#866](https://github.com/gaborage/go-bricks/issues/866)) ([6c69b3d](https://github.com/gaborage/go-bricks/commit/6c69b3d1dce58eecd45ce87c0666eb2d450bf96e))
* **server,config:** ALB forwarded-client-cert identity middleware ([#801](https://github.com/gaborage/go-bricks/issues/801)) ([07e33c4](https://github.com/gaborage/go-bricks/commit/07e33c490eff313f5e371550711dad521c73ca1c))


### Fixed

* **app:** report cache health on /ready, strict by default ([#870](https://github.com/gaborage/go-bricks/issues/870)) ([639d853](https://github.com/gaborage/go-bricks/commit/639d8538a3085e47f765db3795c21e4fa613679a))
* **cache:** dispatch CAS vs NX on an explicit mode flag ([#830](https://github.com/gaborage/go-bricks/issues/830)) ([460bb0a](https://github.com/gaborage/go-bricks/commit/460bb0aa1ba22e7f284dda0b481ffc0ef5482f11))
* **cache:** fail closed on zero-value CacheManager instead of panicking ([#859](https://github.com/gaborage/go-bricks/issues/859)) ([1760d5f](https://github.com/gaborage/go-bricks/commit/1760d5f6344ccd588c847571334dd0a5265ee332))
* **cache:** remove the dead and drifted Manager interface ([#865](https://github.com/gaborage/go-bricks/issues/865)) ([27ad0e0](https://github.com/gaborage/go-bricks/commit/27ad0e06ba15298ca2e9fb61b378d932ede27763))
* **config:** report an unconfigured database as not_configured ([#881](https://github.com/gaborage/go-bricks/issues/881)) ([917fa18](https://github.com/gaborage/go-bricks/commit/917fa186bc38d5f470bf7fe9e284748eb3f8d4f7))
* **deps:** port to the OTel v1.45.0 attribute value model ([#871](https://github.com/gaborage/go-bricks/issues/871)) ([c77bec3](https://github.com/gaborage/go-bricks/commit/c77bec304dd8a0fdf194cf318337b57fd6ccbfa4))
* **deps:** update aws-sdk-go-v2 monorepo ([#814](https://github.com/gaborage/go-bricks/issues/814)) ([1598492](https://github.com/gaborage/go-bricks/commit/15984926150597e01c6fb23c12057534f510047b))
* **deps:** update aws-sdk-go-v2 monorepo ([#821](https://github.com/gaborage/go-bricks/issues/821)) ([c4880f2](https://github.com/gaborage/go-bricks/commit/c4880f21ccc398601450da5e640d82fb8274c07c))
* **deps:** update aws-sdk-go-v2 monorepo ([#836](https://github.com/gaborage/go-bricks/issues/836)) ([af75184](https://github.com/gaborage/go-bricks/commit/af75184e829b829af7a8a962dc650698b315a4b8))
* **deps:** update module github.com/gaborage/go-bricks to v0.55.0 ([#805](https://github.com/gaborage/go-bricks/issues/805)) ([b685255](https://github.com/gaborage/go-bricks/commit/b68525540c1dad605ca644d17d9c259ff3a83182))
* **deps:** update module github.com/knadh/koanf/parsers/yaml to v1.1.1 ([#863](https://github.com/gaborage/go-bricks/issues/863)) ([2b67a85](https://github.com/gaborage/go-bricks/commit/2b67a852e2e40929cca3690cd4c322e3dde2b498))
* **deps:** update module github.com/knadh/koanf/providers/rawbytes to v1.0.1 ([#868](https://github.com/gaborage/go-bricks/issues/868)) ([bb37fba](https://github.com/gaborage/go-bricks/commit/bb37fba8cfbb462871985a3c5eae601cce10ee46))
* **deps:** update module github.com/redis/go-redis/v9 to v9.22.0 ([#853](https://github.com/gaborage/go-bricks/issues/853)) ([72bf22c](https://github.com/gaborage/go-bricks/commit/72bf22cabce057f3daebb4aa99aa2ea3e22a9817))
* **deps:** update module google.golang.org/grpc to v1.83.0 ([#834](https://github.com/gaborage/go-bricks/issues/834)) ([0cf8c2f](https://github.com/gaborage/go-bricks/commit/0cf8c2faa01a77f17c6933e09139c5185d12a961))
* **deps:** update tools/migration module dependencies ([#874](https://github.com/gaborage/go-bricks/issues/874)) ([e194f38](https://github.com/gaborage/go-bricks/commit/e194f385e45182a89991ec3c7e0d7186a87a6146))
* **httpclient:** Build returns an error on unsafe transport composition ([#845](https://github.com/gaborage/go-bricks/issues/845)) ([3b887b6](https://github.com/gaborage/go-bricks/commit/3b887b65698ff3822b4115306064b8b03d5fd359))
* **httpclient:** compose WithTLSConfig onto an incumbent transport ([#843](https://github.com/gaborage/go-bricks/issues/843)) ([d7b23a5](https://github.com/gaborage/go-bricks/commit/d7b23a5703bf13fb4cc3280cadb9249a854e51b0))
* **httpclient:** do not seal a JOSE body onto bodyless requests ([#858](https://github.com/gaborage/go-bricks/issues/858)) ([fa8d331](https://github.com/gaborage/go-bricks/commit/fa8d3318f415cfd583b0f7c4b1d581b51ab24dc5))
* **httpclient:** stop reporting a discard the replacement cannot cause ([#844](https://github.com/gaborage/go-bricks/issues/844)) ([2626206](https://github.com/gaborage/go-bricks/commit/26262069176b430a3c0b945ec3ecbc4ad671e5d5))
* **jose:** require an issuer or explicit namespace for jti replay keys ([#826](https://github.com/gaborage/go-bricks/issues/826)) ([b234341](https://github.com/gaborage/go-bricks/commit/b234341dd257c0a7f068a890ccf92cbee5938e57))
* **keystore:** never echo the configured secret source in startup errors ([#825](https://github.com/gaborage/go-bricks/issues/825)) ([47beb7d](https://github.com/gaborage/go-bricks/commit/47beb7d5ea5af708b3bec270e49f4e43e2baf9cd))
* **messaging:** align the publish fake with amqp091 tag rollback ([#856](https://github.com/gaborage/go-bricks/issues/856)) ([4ad42b1](https://github.com/gaborage/go-bricks/commit/4ad42b1c66fc014c26c3258558fd62a26e67ec09))
* **messaging:** honor the caller's context on collapsed setup ([#837](https://github.com/gaborage/go-bricks/issues/837)) ([c856333](https://github.com/gaborage/go-bricks/commit/c856333ec3235c3e58a2120c091703e6eb8faf51))
* **messaging:** make the unbounded-publish retry test deterministic ([#851](https://github.com/gaborage/go-bricks/issues/851)) ([3fbf665](https://github.com/gaborage/go-bricks/commit/3fbf665ece6a526dec8b0236ac9d29fee704c4a1))
* **messaging:** merge compatible queue re-declarations ([#847](https://github.com/gaborage/go-bricks/issues/847)) ([76377d9](https://github.com/gaborage/go-bricks/commit/76377d9c8551e3bc56dd5222c9eb57c8ea87d414))
* **migration:** snapshot audit events instead of mutating the caller's struct ([#831](https://github.com/gaborage/go-bricks/issues/831)) ([759b223](https://github.com/gaborage/go-bricks/commit/759b223a739a60ba7ceff2cfdaa7e190ec2ffb67))
* **mutatediff:** scale the mutant timeout to the real suite cost ([#824](https://github.com/gaborage/go-bricks/issues/824)) ([5c183ac](https://github.com/gaborage/go-bricks/commit/5c183ac7ab345166538d46d125ab4c10a642f7d3))
* **mutate:** NOT COVERED sits outside mutants_total in gremlins ([#813](https://github.com/gaborage/go-bricks/issues/813)) ([ee5553e](https://github.com/gaborage/go-bricks/commit/ee5553efb614ebaba01852b1754f674020e47587))
* **resourcepool:** honor waiter contexts and join cleanup on close ([#832](https://github.com/gaborage/go-bricks/issues/832)) ([508799a](https://github.com/gaborage/go-bricks/commit/508799a46451700d38887bcff1a034bb1afc7337))
* **server:** check JOSE content type before reading the request body ([#857](https://github.com/gaborage/go-bricks/issues/857)) ([e264a3a](https://github.com/gaborage/go-bricks/commit/e264a3a9723ba172b987598a935607d9d69b0ec1))
* **server:** honor forwardedclientcert.require when enabled is false ([#838](https://github.com/gaborage/go-bricks/issues/838)) ([35edd1e](https://github.com/gaborage/go-bricks/commit/35edd1e0089d9019d7f819076f541bccd218f9f3))
* **server:** reject duplicated X-Amzn-Mtls headers as absent identity ([#828](https://github.com/gaborage/go-bricks/issues/828)) ([6e56e2d](https://github.com/gaborage/go-bricks/commit/6e56e2d468d52944d8d3f83e6d3b4835e3ea16aa))


### Changed

* **server:** share validator construction with messaging ([#848](https://github.com/gaborage/go-bricks/issues/848)) ([631ec41](https://github.com/gaborage/go-bricks/commit/631ec41578b1dbdc825254fb2bd4fcc9ac8ae91f))

## [0.55.0](https://github.com/gaborage/go-bricks/compare/v0.54.0...v0.55.0) (2026-07-27)


### Added

* **database:** add Execute query/exec helpers with typed errors ([#772](https://github.com/gaborage/go-bricks/issues/772)) ([#774](https://github.com/gaborage/go-bricks/issues/774)) ([aeb1363](https://github.com/gaborage/go-bricks/commit/aeb13633fa9da28c222c5a9038a9e16b11b7af01))
* **httpclient:** config-driven client TLS and client certificates ([#790](https://github.com/gaborage/go-bricks/issues/790)) ([78dcb62](https://github.com/gaborage/go-bricks/commit/78dcb62d58a091b54ff12fa4a0deac3cc8b02d54))
* **server,config:** first-class TLS listener for the HTTP server ([#798](https://github.com/gaborage/go-bricks/issues/798)) ([826fc55](https://github.com/gaborage/go-bricks/commit/826fc55b075ca23036c64e3d0829524db70ea2ea))


### Fixed

* **deps:** update module github.com/gaborage/go-bricks to v0.54.0 ([#770](https://github.com/gaborage/go-bricks/issues/770)) ([9a46cfa](https://github.com/gaborage/go-bricks/commit/9a46cfab8b4c359a50b692c6fc8572f183be550e))
* **httpclient:** apply transport wrappers in layer order at Build ([#773](https://github.com/gaborage/go-bricks/issues/773)) ([c196d76](https://github.com/gaborage/go-bricks/commit/c196d76b0b1e39a8202e6f1b5eb8d1c425d7d699))
* **httpclient:** close req.Body on JOSETransport's pre-read error return ([#792](https://github.com/gaborage/go-bricks/issues/792)) ([3c44db1](https://github.com/gaborage/go-bricks/commit/3c44db193f87f34d6635f5fadf7b691f3155f7fb))
* **httpclient:** reject a nil logger at the construction seam ([#775](https://github.com/gaborage/go-bricks/issues/775)) ([c7e44de](https://github.com/gaborage/go-bricks/commit/c7e44de074ea957b9880eec5a15f17ec49b2b0ab))
* **httpclient:** require DER shape before rejecting a path as key material ([#793](https://github.com/gaborage/go-bricks/issues/793)) ([343faf9](https://github.com/gaborage/go-bricks/commit/343faf95d3960dbb48cb5111548a424bb04da06e))
* **httpclient:** warn when filling the base slot discards its holder ([#797](https://github.com/gaborage/go-bricks/issues/797)) ([9bd1b42](https://github.com/gaborage/go-bricks/commit/9bd1b4270c203db252bffea3ee2aba29aa7ce5a5))
* **keystore:** stop echoing mis-filed key material into startup errors ([#794](https://github.com/gaborage/go-bricks/issues/794)) ([bce1a50](https://github.com/gaborage/go-bricks/commit/bce1a5097c063ab1970375458702ec1d5f46228d))

## [0.54.0](https://github.com/gaborage/go-bricks/compare/v0.53.0...v0.54.0) (2026-07-24)


### Added

* **outbox,inbox:** shared control-plane ledger tenancy for dynamic multi-tenant deployments ([#763](https://github.com/gaborage/go-bricks/issues/763)) ([d21ac0f](https://github.com/gaborage/go-bricks/commit/d21ac0f2650c4a01d45d83eacfc31abd594e48cc))
* **server:** fail fast on duplicate route registration ([#761](https://github.com/gaborage/go-bricks/issues/761)) ([7dbc7e0](https://github.com/gaborage/go-bricks/commit/7dbc7e0f19b3088e3a5cd3681e2599e54ade024b))


### Fixed

* **deps:** update aws-sdk-go-v2 monorepo ([#754](https://github.com/gaborage/go-bricks/issues/754)) ([7fe3c4d](https://github.com/gaborage/go-bricks/commit/7fe3c4d08d8e745077c745dc000ea445f716f606))
* **deps:** update module github.com/gaborage/go-bricks to v0.53.0 ([#755](https://github.com/gaborage/go-bricks/issues/755)) ([ca56b08](https://github.com/gaborage/go-bricks/commit/ca56b08aa4edf266fee27b89d030b5d347856da2))
* **deps:** update module github.com/labstack/echo/v5 to v5.3.1 ([#753](https://github.com/gaborage/go-bricks/issues/753)) ([fc1eb0d](https://github.com/gaborage/go-bricks/commit/fc1eb0d04ffa67eabd7b81a3b887ec045c875c85))

## [0.53.0](https://github.com/gaborage/go-bricks/compare/v0.52.0...v0.53.0) (2026-07-21)


### Added

* **messaging:** declarative dead-letter opt-in via DeclareQueueWithDLQ ([#741](https://github.com/gaborage/go-bricks/issues/741)) ([754328d](https://github.com/gaborage/go-bricks/commit/754328dc168bb9c935859e2a61b7864677301f26))
* **migrate:** add --timeout to go-bricks-migrate to override per-tenant Flyway timeout ([#739](https://github.com/gaborage/go-bricks/issues/739)) ([d55b690](https://github.com/gaborage/go-bricks/commit/d55b69047fb281810cf168427996daef7128cb17))
* **migration:** optional NameFor hook for suffix-style secret-name grammars ([#734](https://github.com/gaborage/go-bricks/issues/734)) ([9b99252](https://github.com/gaborage/go-bricks/commit/9b992522f15b48a7dd76e315d9db4783b0adf3c6))


### Fixed

* **app:** warn when debug endpoints register with no allowlist and no token ([#737](https://github.com/gaborage/go-bricks/issues/737)) ([7418f18](https://github.com/gaborage/go-bricks/commit/7418f18582b4586eafc734ec603b14dbf8cd5f1c))
* **ci:** apidiff gate fails only on the break a PR introduces (delta vs origin/main) ([#723](https://github.com/gaborage/go-bricks/issues/723)) ([dcfa173](https://github.com/gaborage/go-bricks/commit/dcfa173d54ec5b6cb9b2a6f9777cd290648f1478))
* **database:** log the DB error type, not the raw driver message (PII/PAN redaction) ([#738](https://github.com/gaborage/go-bricks/issues/738)) ([0bb571e](https://github.com/gaborage/go-bricks/commit/0bb571ebc0d510463faab36e35af20393eb5f1b5))
* **deps:** update module github.com/gaborage/go-bricks to v0.52.0 ([#725](https://github.com/gaborage/go-bricks/issues/725)) ([37c5302](https://github.com/gaborage/go-bricks/commit/37c530202c06bdb619e017209519286f86927c1f))
* **deps:** update module github.com/rabbitmq/amqp091-go to v1.13.0 ([#749](https://github.com/gaborage/go-bricks/issues/749)) ([b9ea8c5](https://github.com/gaborage/go-bricks/commit/b9ea8c5417d45631026975839493fcab0ad28586))
* **messaging:** run lazy infra setup on a bounded budget detached from the request deadline ([#740](https://github.com/gaborage/go-bricks/issues/740)) ([af1aebb](https://github.com/gaborage/go-bricks/commit/af1aebbf09ff050b517f2f9c589c974d8f4b9128))
* **migration:** pass -schemas/-defaultSchema when the target DatabaseConfig carries a PostgreSQL schema ([#730](https://github.com/gaborage/go-bricks/issues/730)) ([ae4b6ae](https://github.com/gaborage/go-bricks/commit/ae4b6aecbcee642e50a2678b3c062fc297a0c197))
* **migration:** serialize per-tenant provisioning and make CREATE ROLE idempotent under races ([#745](https://github.com/gaborage/go-bricks/issues/745)) ([475f49f](https://github.com/gaborage/go-bricks/commit/475f49fab77e83464490d0359ca391c02b1d5791))
* **migration:** set provisioned roles' default search_path to the tenant schema ([#735](https://github.com/gaborage/go-bricks/issues/735)) ([938d11a](https://github.com/gaborage/go-bricks/commit/938d11a44b0d6f5e15547b6700ac8b6f3d6db660))
* **scheduler:** emit action-log summary on job panic path so 100% sampling holds ([#736](https://github.com/gaborage/go-bricks/issues/736)) ([4fc83fa](https://github.com/gaborage/go-bricks/commit/4fc83fa61e91266b7fe93c3c3231c443e36d4781))
* **server:** log tenant/IP-preguard rejections so denied requests are auditable ([#731](https://github.com/gaborage/go-bricks/issues/731)) ([3152635](https://github.com/gaborage/go-bricks/commit/3152635cfa98cd1da6e40f36798cf866b5f57a03))


### Changed

* **cache:** extract generic internal/resourcepool and rewire CacheManager onto it ([#748](https://github.com/gaborage/go-bricks/issues/748)) ([6db7683](https://github.com/gaborage/go-bricks/commit/6db76833c2763c887dbea97ff12c62fa791f88c7))
* **database:** rewire DbManager onto internal/resourcepool (closes F22-db) ([#750](https://github.com/gaborage/go-bricks/issues/750)) ([e6dacaa](https://github.com/gaborage/go-bricks/commit/e6dacaa69c7c58e9a388532c7cc6a90356cc3dd2))
* **messaging:** rewire the publisher pool onto internal/resourcepool (closes F22-msg) ([#751](https://github.com/gaborage/go-bricks/issues/751)) ([d76de47](https://github.com/gaborage/go-bricks/commit/d76de47781a68cd78f33c2c7d7b12a67a46a1636))
* **migration:** cut parseFlywayJSON cognitive complexity below the gate ([#747](https://github.com/gaborage/go-bricks/issues/747)) ([9fc26cb](https://github.com/gaborage/go-bricks/commit/9fc26cb3b9279fde085a0b14c0cc16d14eab885c))
* **server:** precompute the per-type tag-binding plan at route registration ([#746](https://github.com/gaborage/go-bricks/issues/746)) ([25f748c](https://github.com/gaborage/go-bricks/commit/25f748cca47799f10accc1719f63661348fbbca2))

## [0.52.0](https://github.com/gaborage/go-bricks/compare/v0.51.0...v0.52.0) (2026-07-19)


### ⚠ BREAKING CHANGES

* **messaging:** honor queue/exchange/binding declaration Args at the broker ([#714](https://github.com/gaborage/go-bricks/issues/714))

### Added

* **messaging:** honor queue/exchange/binding declaration Args at the broker ([#714](https://github.com/gaborage/go-bricks/issues/714)) ([b4fdcc2](https://github.com/gaborage/go-bricks/commit/b4fdcc27093322dcbf53b161b60ff38bbd76a937))


### Fixed

* **deps:** update aws-sdk-go-v2 monorepo ([#701](https://github.com/gaborage/go-bricks/issues/701)) ([3ba133d](https://github.com/gaborage/go-bricks/commit/3ba133da50d7e4b11475e2b1d7e25f4425fa2daa))
* **deps:** update module github.com/gaborage/go-bricks to v0.51.0 ([#700](https://github.com/gaborage/go-bricks/issues/700)) ([0d71e99](https://github.com/gaborage/go-bricks/commit/0d71e99718ae18e1f140c1a88a1194c91ff0b7d0))
* **deps:** update module google.golang.org/grpc to v1.82.1 ([#712](https://github.com/gaborage/go-bricks/issues/712)) ([9d41c1a](https://github.com/gaborage/go-bricks/commit/9d41c1a6b9ef67f03d43504f62770a9384c10b3c))

## [0.51.0](https://github.com/gaborage/go-bricks/compare/v0.50.0...v0.51.0) (2026-07-15)


### Added

* **server:** configurable body limit + group-404 guard hardening for echo v5.3.0 ([#711](https://github.com/gaborage/go-bricks/issues/711)) ([3e6f201](https://github.com/gaborage/go-bricks/commit/3e6f201b1dfcb6a860205ccdd05e2e6fa1d6c174))


### Fixed

* **app:** propagate module Shutdown errors so Run reports an unclean shutdown ([#707](https://github.com/gaborage/go-bricks/issues/707)) ([c968ee2](https://github.com/gaborage/go-bricks/commit/c968ee244035df4703d8444db9f1c9f5b8f5e3fd))
* **messaging:** mask AMQP URL query string in redacted log output ([#706](https://github.com/gaborage/go-bricks/issues/706)) ([55bacb6](https://github.com/gaborage/go-bricks/commit/55bacb63cd8750d23bc1da52a91eaf4152ac6597))
* **migration:** signal schema-state-unknown on parent-cancel kill (not only deadline) ([#708](https://github.com/gaborage/go-bricks/issues/708)) ([2ebd6ee](https://github.com/gaborage/go-bricks/commit/2ebd6eeb9579d98924e63c3ae25840daa8dc4415))

## [0.50.0](https://github.com/gaborage/go-bricks/compare/v0.49.1...v0.50.0) (2026-07-14)


### ⚠ BREAKING CHANGES

* **multitenant:** require an explicit composite resolver order (ADR-039) ([#702](https://github.com/gaborage/go-bricks/issues/702))
* **server:** require CORS_DEV_WILDCARD opt-in for dev wildcard CORS (ADR-038) ([#698](https://github.com/gaborage/go-bricks/issues/698))

### Fixed

* **migration:** enforce Flyway timeout with WaitDelay and process-group kill ([#704](https://github.com/gaborage/go-bricks/issues/704)) ([58192fc](https://github.com/gaborage/go-bricks/commit/58192fc373450b750d354a981f4265bee60dbaaa))
* **multitenant:** require an explicit composite resolver order (ADR-039) ([#702](https://github.com/gaborage/go-bricks/issues/702)) ([cafd189](https://github.com/gaborage/go-bricks/commit/cafd1896e568d9133966e1ca12362e6c616ca14b))
* **server:** require CORS_DEV_WILDCARD opt-in for dev wildcard CORS (ADR-038) ([#698](https://github.com/gaborage/go-bricks/issues/698)) ([a7841b4](https://github.com/gaborage/go-bricks/commit/a7841b41ca6fe6847bc0722c07764c587e5a2d0b))

## [0.49.1](https://github.com/gaborage/go-bricks/compare/v0.49.0...v0.49.1) (2026-07-13)


### Fixed

* **database:** apply pool defaults to dynamic-tenant DB configs ([#690](https://github.com/gaborage/go-bricks/issues/690)) ([8f4ce60](https://github.com/gaborage/go-bricks/commit/8f4ce6096b168c8db06677a278400b393236ecee))
* **database:** redact driver error class on DB spans instead of raw message ([#684](https://github.com/gaborage/go-bricks/issues/684)) ([a2a3353](https://github.com/gaborage/go-bricks/commit/a2a33532fa74e2c09248c6242f6f2f11b4da859c))
* **deps:** update module github.com/gaborage/go-bricks to v0.49.0 ([#681](https://github.com/gaborage/go-bricks/issues/681)) ([97ac301](https://github.com/gaborage/go-bricks/commit/97ac301a79e80f7c7e775a2c6609a1357da2a108))
* **docs:** harden pre-push gates to ordered /simplify -&gt; /security-audit -&gt; /code-review ([#697](https://github.com/gaborage/go-bricks/issues/697)) ([df02ba6](https://github.com/gaborage/go-bricks/commit/df02ba69c667ae68643de3924db041f53a219749))
* **docs:** update PR review workflow to clarify SonarCloud issue handling ([#693](https://github.com/gaborage/go-bricks/issues/693)) ([49d1224](https://github.com/gaborage/go-bricks/commit/49d12243f184bef3f030d4fa3219eb89befa7230))
* **httpclient:** shallow-copy caller-provided client before setting Transport ([#689](https://github.com/gaborage/go-bricks/issues/689)) ([4ae82cd](https://github.com/gaborage/go-bricks/commit/4ae82cd5301497daeb688afba862fa63f8806880))
* **inbox,outbox:** initialize store/table per tenant in multi-tenant mode ([#694](https://github.com/gaborage/go-bricks/issues/694)) ([9103c9f](https://github.com/gaborage/go-bricks/commit/9103c9f0c837d66bfcc26bd4071b86195deaa5cc))
* **logger:** fully mask URL-valued sensitive fields ([#683](https://github.com/gaborage/go-bricks/issues/683)) ([d3e61a8](https://github.com/gaborage/go-bricks/commit/d3e61a87bf5e1962e8274dffae07110c2c6889c8))
* **migration:** recover panics in the audit-sink consumer goroutine ([#686](https://github.com/gaborage/go-bricks/issues/686)) ([e0b377f](https://github.com/gaborage/go-bricks/commit/e0b377fc0bf813c03cb78722d4a361aa94118c76))
* **migration:** select the Flyway JSON envelope, not the first brace in noise ([#695](https://github.com/gaborage/go-bricks/issues/695)) ([5aa5c4c](https://github.com/gaborage/go-bricks/commit/5aa5c4ca331fe47a7e4ed92ffa02fdc0c214c60c))
* **scheduler:** register manual job in-flight before tryLock and re-check shutdown ([#687](https://github.com/gaborage/go-bricks/issues/687)) ([49a207b](https://github.com/gaborage/go-bricks/commit/49a207b6fe9d1d7941415f94e76790efccf41e1c))
* **scheduler:** register manual trigger under m.mu before spawn to close Add-after-Wait race ([#688](https://github.com/gaborage/go-bricks/issues/688)) ([b65dd05](https://github.com/gaborage/go-bricks/commit/b65dd05080bbef652b1f7d59565c56feec08a3f6))
* **server:** route unhandled 5xx logs through the filtered framework logger ([#682](https://github.com/gaborage/go-bricks/issues/682)) ([d93dc74](https://github.com/gaborage/go-bricks/commit/d93dc743dd4fb857f0df2cd7ca0e806b78c41999))
* **server:** warn when CORS reflects any origin with credentials (unset APP_ENV) ([#696](https://github.com/gaborage/go-bricks/issues/696)) ([2f32f5b](https://github.com/gaborage/go-bricks/commit/2f32f5baa20fa668c1ec93f0fa13fac34e74a95e))

## [0.49.0](https://github.com/gaborage/go-bricks/compare/v0.48.0...v0.49.0) (2026-07-10)


### ⚠ BREAKING CHANGES

* **migration:** a static config with a non-empty DB password < 8 bytes now fails config validation at startup; a per-tenant migration fails with ErrDatabasePasswordTooShort. Use >=8-byte passwords (or empty for trust/IAM auth).

### Added

* **database:** add database.manager.* config parity (maxsize/idlettl/cleanupinterval) ([#666](https://github.com/gaborage/go-bricks/issues/666)) ([d3c864c](https://github.com/gaborage/go-bricks/commit/d3c864c838fdbb1f9d7d455601099e9a03206e00))
* **messaging:** harden publisher lifecycle defaults ([#660](https://github.com/gaborage/go-bricks/issues/660)) ([b66e253](https://github.com/gaborage/go-bricks/commit/b66e253ba9e1ea26392c916e102beeb3cbb1d0ae))
* **server:** log registered routes at startup behind server.logroutes ([#680](https://github.com/gaborage/go-bricks/issues/680)) ([b165c0e](https://github.com/gaborage/go-bricks/commit/b165c0e42cafad45840789e0417366413ebce27b)), closes [#678](https://github.com/gaborage/go-bricks/issues/678)


### Fixed

* **config:** apply messaging defaults in all deployment modes ([#661](https://github.com/gaborage/go-bricks/issues/661)) ([453d084](https://github.com/gaborage/go-bricks/commit/453d0843cb6c34da8ea4f50d72c00efbcaab1b8a))
* **config:** reject unit-less numeric durations at decode time ([#670](https://github.com/gaborage/go-bricks/issues/670)) ([5db2b3b](https://github.com/gaborage/go-bricks/commit/5db2b3bfae332f70b1cc24dfb9d19d34ca754361))
* **deps:** update aws-sdk-go-v2 monorepo ([#646](https://github.com/gaborage/go-bricks/issues/646)) ([7278bf1](https://github.com/gaborage/go-bricks/commit/7278bf1744f9685655ccc42f6e33ad9f630446a7))
* **deps:** update module github.com/aws/aws-sdk-go-v2/config to v1.32.29 ([#652](https://github.com/gaborage/go-bricks/issues/652)) ([4e5d40a](https://github.com/gaborage/go-bricks/commit/4e5d40a3705723aba43e1fac1002e9b10b563463))
* **deps:** update module github.com/gaborage/go-bricks to v0.48.0 ([#647](https://github.com/gaborage/go-bricks/issues/647)) ([e612fa4](https://github.com/gaborage/go-bricks/commit/e612fa462e8c388e7dca198e62d3f19dff88edf0))
* **deps:** update module github.com/go-co-op/gocron/v2 to v2.22.0 ([#667](https://github.com/gaborage/go-bricks/issues/667)) ([d432325](https://github.com/gaborage/go-bricks/commit/d432325408950e8bb3d96289456932d13cd70232))
* **messaging:** promote eviction/idle-cleanup logs, add counters ([#657](https://github.com/gaborage/go-bricks/issues/657)) ([d40dec6](https://github.com/gaborage/go-bricks/commit/d40dec67c0872ecf99708ef019e198a6ab594c06))
* **messaging:** wait for cold client readiness before publish ([#656](https://github.com/gaborage/go-bricks/issues/656)) ([82de6ba](https://github.com/gaborage/go-bricks/commit/82de6ba39617094e2a373bd133a998f694ffdb17))
* **messaging:** wire reconnect delay keys into client; make cache maxsize mode-aware ([#669](https://github.com/gaborage/go-bricks/issues/669)) ([9da8483](https://github.com/gaborage/go-bricks/commit/9da848355096acd46a5fb4c08d628f980e65bd1d))
* **migration:** harden redactPassword against escaped-form leaks and JSON-token collisions ([#677](https://github.com/gaborage/go-bricks/issues/677)) ([d32975f](https://github.com/gaborage/go-bricks/commit/d32975f8713fbef36ffdf8bca1d6eb42bf76399a))
* **migration:** reject database passwords shorter than 8 bytes ([bb40410](https://github.com/gaborage/go-bricks/commit/bb404106f27d2f3795e15511320783aedb9e24c5)), closes [#675](https://github.com/gaborage/go-bricks/issues/675)
* **migration:** surface unparseable Flyway output and failure envelopes as errors ([#674](https://github.com/gaborage/go-bricks/issues/674)) ([4bcd7f5](https://github.com/gaborage/go-bricks/commit/4bcd7f5321123c1365268c39ce0837931e031905))

## [0.48.0](https://github.com/gaborage/go-bricks/compare/v0.47.0...v0.48.0) (2026-07-06)


### Added

* **server:** add GlobalMiddlewareRegisterer for module-contributed global middleware ([#643](https://github.com/gaborage/go-bricks/issues/643)) ([534d106](https://github.com/gaborage/go-bricks/commit/534d10637b3a6ac9d455f09350691637e42b264c))


### Fixed

* **deps:** update module github.com/gaborage/go-bricks to v0.47.0 ([#641](https://github.com/gaborage/go-bricks/issues/641)) ([25d9b6f](https://github.com/gaborage/go-bricks/commit/25d9b6fb8ef515d565c66117102bbbd3a159afba))

## [0.47.0](https://github.com/gaborage/go-bricks/compare/v0.46.0...v0.47.0) (2026-07-04)


### Added

* **server:** add WithRouteTemplate test option for HandlerContext ([#640](https://github.com/gaborage/go-bricks/issues/640)) ([53d4701](https://github.com/gaborage/go-bricks/commit/53d47010e2b0ad5f2cb3f09a4444e9d807889d78))
* **server:** emit RouteDescriptor for raw RouteRegistrar.Add routes ([#638](https://github.com/gaborage/go-bricks/issues/638)) ([2884188](https://github.com/gaborage/go-bricks/commit/2884188e643710a165166c6ea5ebdb0416275354))


### Fixed

* **deps:** update module github.com/gaborage/go-bricks to v0.46.0 ([#636](https://github.com/gaborage/go-bricks/issues/636)) ([408b038](https://github.com/gaborage/go-bricks/commit/408b038e806f133189beb91cc178e37aacb058ab))

## [0.46.0](https://github.com/gaborage/go-bricks/compare/v0.45.0...v0.46.0) (2026-07-03)


### Added

* **server:** restore route-template and path-param access on HandlerContext ([#635](https://github.com/gaborage/go-bricks/issues/635)) ([6b89824](https://github.com/gaborage/go-bricks/commit/6b898241c94960102fc7600193b3a5ab9f735961))


### Fixed

* **deps:** update module github.com/gaborage/go-bricks to v0.45.0 ([#630](https://github.com/gaborage/go-bricks/issues/630)) ([dddc824](https://github.com/gaborage/go-bricks/commit/dddc824beebadb080317a725cbbe8c5c5ad8543e))

## [0.45.0](https://github.com/gaborage/go-bricks/compare/v0.44.0...v0.45.0) (2026-07-01)


### ⚠ BREAKING CHANGES

* hide echo.* types behind go-bricks boundary abstractions ([#627](https://github.com/gaborage/go-bricks/issues/627))
* advance outbox retry_count on every failure; bound AMQP publish retries ([#626](https://github.com/gaborage/go-bricks/issues/626))

### Added

* hide echo.* types behind go-bricks boundary abstractions ([#627](https://github.com/gaborage/go-bricks/issues/627)) ([b0ef71d](https://github.com/gaborage/go-bricks/commit/b0ef71d1285b9a05eef93abc115f2a621786ba03))


### Fixed

* advance outbox retry_count on every failure; bound AMQP publish retries ([#626](https://github.com/gaborage/go-bricks/issues/626)) ([771493e](https://github.com/gaborage/go-bricks/commit/771493e12b72ce1c48781f5795404eaf7b1e1f9a))
* **deps:** update aws-sdk-go-v2 monorepo ([#621](https://github.com/gaborage/go-bricks/issues/621)) ([aac8687](https://github.com/gaborage/go-bricks/commit/aac86872fb4786b04b4858b4ce09bf8313a4132c))
* **deps:** update module github.com/gaborage/go-bricks to v0.44.0 ([#618](https://github.com/gaborage/go-bricks/issues/618)) ([0deceb6](https://github.com/gaborage/go-bricks/commit/0deceb65a1308eb47355ea7650edd6f8ab282478))
* update deps ([#628](https://github.com/gaborage/go-bricks/issues/628)) ([85fd79a](https://github.com/gaborage/go-bricks/commit/85fd79a9f45a286db82beed88bdef5f1f0281e62))

## [0.44.0](https://github.com/gaborage/go-bricks/compare/v0.43.0...v0.44.0) (2026-06-25)


### ⚠ BREAKING CHANGES

* **deps:** update actions/checkout action to v7 ([#609](https://github.com/gaborage/go-bricks/issues/609))

* **deps:** update actions/checkout action to v7 ([#609](https://github.com/gaborage/go-bricks/issues/609)) ([4023b73](https://github.com/gaborage/go-bricks/commit/4023b73e57900137125606bc9e27ef55967a3c04))


### Fixed

* **deps:** update amqp091-go to v1.12.0 and go-redis to v9.21.0 ([#616](https://github.com/gaborage/go-bricks/issues/616)) ([38ebe32](https://github.com/gaborage/go-bricks/commit/38ebe3211b35706de05db1432bb48289c428549d))
* **deps:** update module github.com/gaborage/go-bricks to v0.43.0 ([#611](https://github.com/gaborage/go-bricks/issues/611)) ([6b3fade](https://github.com/gaborage/go-bricks/commit/6b3fadece0189e495a47c0d0a5cdc5b828c79ff9))
* **deps:** update module github.com/labstack/echo/v5 to v5.2.1 ([#598](https://github.com/gaborage/go-bricks/issues/598)) ([ca838b1](https://github.com/gaborage/go-bricks/commit/ca838b1cf299b4a4e2208c6ee3e0844ad5eeea11))
* **deps:** update testcontainers-go monorepo to v0.43.0 ([#612](https://github.com/gaborage/go-bricks/issues/612)) ([9fa97df](https://github.com/gaborage/go-bricks/commit/9fa97df648014d3dad06692170cb40c1cce32d65))

## [0.43.0](https://github.com/gaborage/go-bricks/compare/v0.42.0...v0.43.0) (2026-06-17)


### ⚠ BREAKING CHANGES

* lease/refcount per-tenant resource handles to close the eviction-while-in-use race ([#606](https://github.com/gaborage/go-bricks/issues/606)) (#607)
* **database:** validate direct-string identifier arguments in the query builder (close M9 SQLi) ([#604](https://github.com/gaborage/go-bricks/issues/604))
* **config:** harden env ingestion, honor explicit keep-alive disable, fail-fast tenant cache ([#601](https://github.com/gaborage/go-bricks/issues/601))

### Fixed

* **app:** consume validated startup-budget and manager-tuning config keys ([#600](https://github.com/gaborage/go-bricks/issues/600)) ([b2acd0e](https://github.com/gaborage/go-bricks/commit/b2acd0e2beca31cd4f99550ffac37f7c57832bac))
* close evicted resource handles outside the manager lock; warn on under-provisioned pools ([#605](https://github.com/gaborage/go-bricks/issues/605)) ([4668189](https://github.com/gaborage/go-bricks/commit/46681897a7eb37ca903876cf5f8463caea60cd66))
* **config:** harden env ingestion, honor explicit keep-alive disable, fail-fast tenant cache ([#601](https://github.com/gaborage/go-bricks/issues/601)) ([489759c](https://github.com/gaborage/go-bricks/commit/489759ce5dc2868af772013c5e80a42c42edb134))
* **database:** correct Oracle identifier quoting in the query builder ([#603](https://github.com/gaborage/go-bricks/issues/603)) ([e8b2949](https://github.com/gaborage/go-bricks/commit/e8b29497ddf370da23a672b0c5ceaeeed03249e0))
* **database:** validate direct-string identifier arguments in the query builder (close M9 SQLi) ([#604](https://github.com/gaborage/go-bricks/issues/604)) ([d86e864](https://github.com/gaborage/go-bricks/commit/d86e864a1899fbf255520b68ce8c8e5e6b25c662))
* **deps:** update aws-sdk-go-v2 monorepo to v1.32.25 ([#584](https://github.com/gaborage/go-bricks/issues/584)) ([8dd6894](https://github.com/gaborage/go-bricks/commit/8dd6894e1900ef61f26196adc32cbe3651c44e4a))
* **deps:** update module github.com/gaborage/go-bricks to v0.42.0 ([#591](https://github.com/gaborage/go-bricks/issues/591)) ([9844b18](https://github.com/gaborage/go-bricks/commit/9844b18b6f79753038ddc4b81a91c4e715eae886))
* **deps:** update module github.com/labstack/echo/v5 to v5.2.0 ([#597](https://github.com/gaborage/go-bricks/issues/597)) ([c55d9de](https://github.com/gaborage/go-bricks/commit/c55d9debaffb7debd60cad47973144c7cb1b87c9))
* **inbox:** support the default (empty) tenant on Oracle ([#593](https://github.com/gaborage/go-bricks/issues/593)) ([57c92f1](https://github.com/gaborage/go-bricks/commit/57c92f1375c7d4e828ccc6bab77f04c39822260d))
* lease/refcount per-tenant resource handles to close the eviction-while-in-use race ([#606](https://github.com/gaborage/go-bricks/issues/606)) ([#607](https://github.com/gaborage/go-bricks/issues/607)) ([e578ffc](https://github.com/gaborage/go-bricks/commit/e578ffcd15100de1e56773a01ea702203cca196d))
* **lint:** enable correctness linters and fix surfaced defects ([#596](https://github.com/gaborage/go-bricks/issues/596)) ([28c027b](https://github.com/gaborage/go-bricks/commit/28c027bf68cb9e2d5798e755c061a46f347afe1c))

## [0.42.0](https://github.com/gaborage/go-bricks/compare/v0.41.0...v0.42.0) (2026-06-11)


### ⚠ BREAKING CHANGES

* **database:** bind PostgreSQL upsert update values (Oracle MERGE parity) ([#583](https://github.com/gaborage/go-bricks/issues/583))
* **database:** honor database.tls.cert/key/ca (fail closed on Oracle) ([#582](https://github.com/gaborage/go-bricks/issues/582))

### Fixed

* **app:** require trusted proxy for debug-endpoint IP allowlist (block XFF spoofing) ([#576](https://github.com/gaborage/go-bricks/issues/576)) ([43b7230](https://github.com/gaborage/go-bricks/commit/43b723090292c98580b37c0f919b67ab9ba522ab))
* **app:** stop inbound work before module teardown on shutdown ([#585](https://github.com/gaborage/go-bricks/issues/585)) ([1d94162](https://github.com/gaborage/go-bricks/commit/1d94162f8db34f778c780c17a909f76c14c627ed))
* **config:** select config.&lt;env&gt;.yaml overlay from APP_ENV ([#578](https://github.com/gaborage/go-bricks/issues/578)) ([35c7291](https://github.com/gaborage/go-bricks/commit/35c72915af04de484e0bb33b9c298ed26ad69525))
* **database:** bind PostgreSQL upsert update values (Oracle MERGE parity) ([#583](https://github.com/gaborage/go-bricks/issues/583)) ([88ecabb](https://github.com/gaborage/go-bricks/commit/88ecabb7a2ca8f21a3e337df4c8e0a61f02aca6c))
* **database:** honor database.tls.cert/key/ca (fail closed on Oracle) ([#582](https://github.com/gaborage/go-bricks/issues/582)) ([37da1eb](https://github.com/gaborage/go-bricks/commit/37da1eb4e305a6289c81a25d26e6f60379ce6d92))
* **database:** number subquery filter placeholders contiguously ([#579](https://github.com/gaborage/go-bricks/issues/579)) ([691dfcd](https://github.com/gaborage/go-bricks/commit/691dfcd63a8649c94270c70335ca820a58251a10))
* **deps:** update aws-sdk-go-v2 monorepo ([#572](https://github.com/gaborage/go-bricks/issues/572)) ([2077d55](https://github.com/gaborage/go-bricks/commit/2077d55f9ca617cdc96b1db09c6c0f6dfdc735ae))
* **deps:** update module github.com/gaborage/go-bricks to v0.41.0 ([#567](https://github.com/gaborage/go-bricks/issues/567)) ([984580f](https://github.com/gaborage/go-bricks/commit/984580f96a1e89b5d9759024f65153dee97549a9))
* **deps:** update module golang.org/x/sync to v0.21.0 ([#568](https://github.com/gaborage/go-bricks/issues/568)) ([9add39a](https://github.com/gaborage/go-bricks/commit/9add39ab742dda3a77d34e9ee02cb1cddbd7444d))
* **deps:** update module golang.org/x/term to v0.44.0 ([#570](https://github.com/gaborage/go-bricks/issues/570)) ([332cf9e](https://github.com/gaborage/go-bricks/commit/332cf9eb94a1fb66aebcc10944d9afc1be817d1d))
* **httpclient:** redact credentials and secrets from logged request URLs ([#575](https://github.com/gaborage/go-bricks/issues/575)) ([c7fed56](https://github.com/gaborage/go-bricks/commit/c7fed56f715ff007f24d143083ca3776c8a58b8c))
* **messaging:** apply reconnect.connectiontimeout to the AMQP client (+ repo-wide doc-drift cleanup) ([#571](https://github.com/gaborage/go-bricks/issues/571)) ([9e0c6c4](https://github.com/gaborage/go-bricks/commit/9e0c6c4a7c0eae69851f0b16c58a39d1a3307772))
* **messaging:** detach lazily-started consumers from the caller/request context ([#577](https://github.com/gaborage/go-bricks/issues/577)) ([8a4197f](https://github.com/gaborage/go-bricks/commit/8a4197fbaea160cb63c6ed3d3af71399f03bf720))
* **migration:** honor Config.DryRun by running validate instead of migrate ([#580](https://github.com/gaborage/go-bricks/issues/580)) ([a4ca6cb](https://github.com/gaborage/go-bricks/commit/a4ca6cb3394671d7c1665725be1274a8e9f158f5))
* **outbox:** resolve tenants in the relay & cleanup jobs (multi-tenant delivery) ([#581](https://github.com/gaborage/go-bricks/issues/581)) ([6ce8bfe](https://github.com/gaborage/go-bricks/commit/6ce8bfe9eda0b395b09da49f27586a65793544f0))
* **outbox:** support the default (empty) exchange on Oracle ([#589](https://github.com/gaborage/go-bricks/issues/589)) ([642c40a](https://github.com/gaborage/go-bricks/commit/642c40ab8b19e1b50999f47ab248adc673b2c441))

## [0.41.0](https://github.com/gaborage/go-bricks/compare/v0.40.1...v0.41.0) (2026-06-07)


### ⚠ BREAKING CHANGES

* **server:** X-Response-Time is no longer emitted by default; set server.responsetime.enabled=true (SERVER_RESPONSETIME_ENABLED=true) to restore it. The exported server.CORS() helper gains a leading exposeResponseTime bool. Part of ADR-026 (perf iteration 2).
* zero-overhead request path when observability and logging are disabled ([#559](https://github.com/gaborage/go-bricks/issues/559))

### Added

* **server:** make X-Response-Time header opt-in (default off) ([#563](https://github.com/gaborage/go-bricks/issues/563)) ([4199c22](https://github.com/gaborage/go-bricks/commit/4199c2239ab770aa014cb32009741f3309bc5ca6))
* zero-overhead request path when observability and logging are disabled ([#559](https://github.com/gaborage/go-bricks/issues/559)) ([a656339](https://github.com/gaborage/go-bricks/commit/a656339d147f36c40274474cd54b5ce4f5aaa7a0))


### Fixed

* **ci:** gate the coverage run on a single "code" signal so SonarCloud always gets a complete report ([#557](https://github.com/gaborage/go-bricks/issues/557)) ([23d9a56](https://github.com/gaborage/go-bricks/commit/23d9a56b5dfbe5cc850e7ee54e8f3e213c868810))
* **database:** default pool idle connections to track max (ADR-025) ([#558](https://github.com/gaborage/go-bricks/issues/558)) ([d365539](https://github.com/gaborage/go-bricks/commit/d365539e7b8e568f0d8e71fbe5f51a2a37cb3616))
* **deps:** update module github.com/gaborage/go-bricks to v0.40.1 ([#553](https://github.com/gaborage/go-bricks/issues/553)) ([32381dc](https://github.com/gaborage/go-bricks/commit/32381dcd7fa1e1e25e32c009f37eddf1670ec7ab))
* **observability:** flat-smush underscored mapstructure config keys ([#554](https://github.com/gaborage/go-bricks/issues/554)) ([#556](https://github.com/gaborage/go-bricks/issues/556)) ([e74c14e](https://github.com/gaborage/go-bricks/commit/e74c14e2ef907b7149efaa5b6bbadd35fdd04674))


### Changed

* **database:** hoist per-vendor statement builders to package init ([#560](https://github.com/gaborage/go-bricks/issues/560)) ([7a62cf0](https://github.com/gaborage/go-bricks/commit/7a62cf0f0796d6802b90cbb70f736124c60e40a7))
* **database:** short-circuit DB-tracking debug log fields when level disabled ([#562](https://github.com/gaborage/go-bricks/issues/562)) ([fa9e819](https://github.com/gaborage/go-bricks/commit/fa9e8199a6ec2a865cee7ed1566be4fac0f96f56))
* **logger:** reuse LogEventAdapter across chained setters (drop per-field wrapEvent alloc) ([#565](https://github.com/gaborage/go-bricks/issues/565)) ([dc85775](https://github.com/gaborage/go-bricks/commit/dc857750b607bafa5da1912c2d5b7aca2e0bb069))
* **server:** typed internal envelope for the default meta ([#564](https://github.com/gaborage/go-bricks/issues/564)) ([69721e6](https://github.com/gaborage/go-bricks/commit/69721e6c4d7fce812851ec92a1117c3a36bf98c5))

## [0.40.1](https://github.com/gaborage/go-bricks/compare/v0.40.0...v0.40.1) (2026-06-05)


### Fixed

* **config:** rename underscored config keys to flat-smushed convention ([#549](https://github.com/gaborage/go-bricks/issues/549)) ([7192f25](https://github.com/gaborage/go-bricks/commit/7192f2558793f789a64bb9e76273af4b381f83f6))
* **deps:** update aws-sdk-go-v2 monorepo ([#541](https://github.com/gaborage/go-bricks/issues/541)) ([f255187](https://github.com/gaborage/go-bricks/commit/f25518768b48a3d22f711d53eb564373266b5e78))
* **deps:** update module github.com/gaborage/go-bricks to v0.40.0 ([#552](https://github.com/gaborage/go-bricks/issues/552)) ([66cb6eb](https://github.com/gaborage/go-bricks/commit/66cb6eb2cc401024fe8dd1df93c48ce770aa5d78))
* **docs:** correct server-path env vars and .env.example orphans ([#551](https://github.com/gaborage/go-bricks/issues/551)) ([38ef705](https://github.com/gaborage/go-bricks/commit/38ef7050b79bcdc47586325d22c9c79bd82e0eb0))

## [0.40.0](https://github.com/gaborage/go-bricks/compare/v0.39.1...v0.40.0) (2026-06-05)


### Added

* **database:** add vendor-aware unique/FK/not-found error classifiers ([#542](https://github.com/gaborage/go-bricks/issues/542)) ([ddc5ca4](https://github.com/gaborage/go-bricks/commit/ddc5ca46f08c554437ff9d3b00ea019b45391ee8))
* **database:** add WithTx/WithTxOptions transaction helpers ([#543](https://github.com/gaborage/go-bricks/issues/543)) ([b64e660](https://github.com/gaborage/go-bricks/commit/b64e6606543c273e9831032cda033f813ca4b327))
* **inbox:** add durable consumer-side idempotency ledger (ProcessOnce) ([#545](https://github.com/gaborage/go-bricks/issues/545)) ([cc2f1c8](https://github.com/gaborage/go-bricks/commit/cc2f1c8d301e966aa897594cb8f7f0924d456a0a))
* **outbox:** export x-outbox-event-id header name and EventIDFromHeaders getter ([#544](https://github.com/gaborage/go-bricks/issues/544)) ([b500dc0](https://github.com/gaborage/go-bricks/commit/b500dc0fa7c0ad2a929a3ae9db6212318abdb96b))


### Fixed

* **config:** split comma-separated env vars into []string fields ([#548](https://github.com/gaborage/go-bricks/issues/548)) ([19e2363](https://github.com/gaborage/go-bricks/commit/19e23633b2af89a8d2c3d3404db65397b1b1cad7))
* **deps:** update module github.com/gaborage/go-bricks to v0.39.1 ([#537](https://github.com/gaborage/go-bricks/issues/537)) ([e9a2691](https://github.com/gaborage/go-bricks/commit/e9a26917565ab51d5e56555f447cf8f7be2db4e0))
* **deps:** update module github.com/jackc/pgx/v5 to v5.10.0 ([#530](https://github.com/gaborage/go-bricks/issues/530)) ([27a59e1](https://github.com/gaborage/go-bricks/commit/27a59e1f933f4e11b927ed7d90a61cc0379f303a))
* **outbox:** derive index names from the table's last segment for schema-qualified names ([#547](https://github.com/gaborage/go-bricks/issues/547)) ([6c1da09](https://github.com/gaborage/go-bricks/commit/6c1da09c197a4f694cd5803050775f9abe4f2da9))


### Changed

* **database:** extract shared SQL table-name validator to internal/sqlid ([#540](https://github.com/gaborage/go-bricks/issues/540)) ([317ebb4](https://github.com/gaborage/go-bricks/commit/317ebb4036ed917856e0597595187fb616dc2274))

## [0.39.1](https://github.com/gaborage/go-bricks/compare/v0.39.0...v0.39.1) (2026-06-03)


### Fixed

* **deps:** update aws-sdk-go-v2 monorepo ([#528](https://github.com/gaborage/go-bricks/issues/528)) ([c293812](https://github.com/gaborage/go-bricks/commit/c293812deebb84dba379a2fdaec2a0eefbfb6f1e))
* **deps:** update module github.com/gaborage/go-bricks to v0.39.0 ([#522](https://github.com/gaborage/go-bricks/issues/522)) ([a583722](https://github.com/gaborage/go-bricks/commit/a58372246e06f1d2530b4039c9d2296425a12740))

## [0.39.0](https://github.com/gaborage/go-bricks/compare/v0.38.0...v0.39.0) (2026-06-02)


### Added

* **migrate:** add --applied-by/--git-sha/--pipeline-run-id audit flags to the CLI ([#525](https://github.com/gaborage/go-bricks/issues/525)) ([8d7a9bf](https://github.com/gaborage/go-bricks/commit/8d7a9bf16503d5cce7b473b537f78d6a964ab6ff))
* **migrate:** add quiesce set|clear|status subcommand to the CLI ([#526](https://github.com/gaborage/go-bricks/issues/526)) ([4ac40a4](https://github.com/gaborage/go-bricks/commit/4ac40a47f07893a5efaf26c933e47702963be634))
* **migration:** deployment quiesce flag with PostgreSQL control plane ([#524](https://github.com/gaborage/go-bricks/issues/524)) ([b0db7fa](https://github.com/gaborage/go-bricks/commit/b0db7fa830fbe4933463ea458b1ab25e4397dbd9))
* **migration:** emit state.transitioned audit events from the provisioning state machine ([#523](https://github.com/gaborage/go-bricks/issues/523)) ([7961fb3](https://github.com/gaborage/go-bricks/commit/7961fb3501cc486c8dca4096d3b1915ccefd1e6c))
* **scheduler:** configurable timezone for scheduled jobs (scheduler.timezone) ([#527](https://github.com/gaborage/go-bricks/issues/527)) ([6bc53dd](https://github.com/gaborage/go-bricks/commit/6bc53ddd4f49685e6ff834549e5956625cc4effb))


### Fixed

* **deps:** update module github.com/alicebob/miniredis/v2 to v2.38.0 ([#519](https://github.com/gaborage/go-bricks/issues/519)) ([8f6bacc](https://github.com/gaborage/go-bricks/commit/8f6bacce523cc3beafdab399fc0d96424701cfed))

## [0.38.0](https://github.com/gaborage/go-bricks/compare/v0.37.0...v0.38.0) (2026-06-02)

> **Note:** The `openapi` entries below never shipped in a tagged release — the tool was removed in #504 (2026-05-31), before v0.38.0 was cut, and now lives in [`gaborage/go-bricks-openapi`](https://github.com/gaborage/go-bricks-openapi).

### ⚠ BREAKING CHANGES

* **database:** rename connection pool metrics to OTEL semconv names ([#516](https://github.com/gaborage/go-bricks/issues/516))

### Added

* **database:** add repository.method attribute to operation duration metric ([#517](https://github.com/gaborage/go-bricks/issues/517)) ([504a0bc](https://github.com/gaborage/go-bricks/commit/504a0bc80bc71d4dad82b9fd25b1c9137fce7def))
* **openapi:** CLI document-metadata flags + UX hardening (PR12) ([#500](https://github.com/gaborage/go-bricks/issues/500)) ([839da1b](https://github.com/gaborage/go-bricks/commit/839da1b0d40c213f6df3b9a8802d9cf02dff7112))
* **openapi:** conformance — servers, security, qualified operationIds, schema gating (PR10) ([#495](https://github.com/gaborage/go-bricks/issues/495)) ([f1d8bf1](https://github.com/gaborage/go-bricks/commit/f1d8bf17cbbecf8e27774ad0c7ff005a0aedd03c))
* **openapi:** cross-package resolution, named-type underlying kind, collision qualification (PR9) ([#494](https://github.com/gaborage/go-bricks/issues/494)) ([0709403](https://github.com/gaborage/go-bricks/commit/07094030e97816c601f009e8efadbfe10efaa71d))
* **openapi:** deepen validator-constraint coverage (PR11) ([#498](https://github.com/gaborage/go-bricks/issues/498)) ([aaebe60](https://github.com/gaborage/go-bricks/commit/aaebe604c4f6f0bd82b176b40264040629d518f1))
* **openapi:** handler-receiver resolution + Result[R] unwrapping (PR3) ([#488](https://github.com/gaborage/go-bricks/issues/488)) ([11267c4](https://github.com/gaborage/go-bricks/commit/11267c45c204b8b80f27e5f031946ee2945a991c))
* **openapi:** promote embedded/anonymous struct fields (PR8) ([#493](https://github.com/gaborage/go-bricks/issues/493)) ([1513f0b](https://github.com/gaborage/go-bricks/commit/1513f0b7fc10fc110dd347a36aa3f8043269c321))
* **openapi:** recursive schema registry with $ref emission (PR5) ([#490](https://github.com/gaborage/go-bricks/issues/490)) ([1f35840](https://github.com/gaborage/go-bricks/commit/1f35840b1d96665657c6e5a2c40ae7497658ae00))
* **openapi:** registration-walk route discovery (PR4) ([#489](https://github.com/gaborage/go-bricks/issues/489)) ([b9f154e](https://github.com/gaborage/go-bricks/commit/b9f154e23d83db7ebd02359b8b331fde04b6c978))
* **openapi:** round-trip golden harness + OpenAPI path templating (PR1) ([#484](https://github.com/gaborage/go-bricks/issues/484)) ([e734329](https://github.com/gaborage/go-bricks/commit/e7343296fd2ea842f9c8fd55c3d8b22f33a0ba65))
* **openapi:** testable Run() seam lifts cmd/main.go off 0% coverage (PR14) ([#502](https://github.com/gaborage/go-bricks/issues/502)) ([5a8862f](https://github.com/gaborage/go-bricks/commit/5a8862f3a13b4d908e4741bba8bc2356c20efa3a))
* **openapi:** typed response envelope + constructor-derived status codes (PR6) ([#491](https://github.com/gaborage/go-bricks/issues/491)) ([b955942](https://github.com/gaborage/go-bricks/commit/b9559423327431c3dc66d9572f071dc7c0093618))
* **openapi:** well-known type formats, map additionalProperties, uint minimum (PR7) ([#492](https://github.com/gaborage/go-bricks/issues/492)) ([65324ac](https://github.com/gaborage/go-bricks/commit/65324ac099060dc706dfdccc2ac3dc4629acba7e))
* **release:** scripted signed-tag release flow + release-please calculator mode ([#512](https://github.com/gaborage/go-bricks/issues/512)) ([795e5c0](https://github.com/gaborage/go-bricks/commit/795e5c02497980e776ba3dff715d9dbc7c4d039d))


### Fixed

* **database:** rename connection pool metrics to OTEL semconv names ([#516](https://github.com/gaborage/go-bricks/issues/516)) ([c28f907](https://github.com/gaborage/go-bricks/commit/c28f9075f5b37d6b35d57a9e932e3ae1fc002e20))
* **deps:** update aws-sdk-go-v2 monorepo ([#479](https://github.com/gaborage/go-bricks/issues/479)) ([f8c93f3](https://github.com/gaborage/go-bricks/commit/f8c93f3627d1aae6229b59ab936863126c1bacd0))
* **deps:** update aws-sdk-go-v2 monorepo ([#486](https://github.com/gaborage/go-bricks/issues/486)) ([6899fc6](https://github.com/gaborage/go-bricks/commit/6899fc694935abad2bb3070a3430e8d05b65fe7a))
* **deps:** update module github.com/gaborage/go-bricks to v0.37.0 ([#474](https://github.com/gaborage/go-bricks/issues/474)) ([a5276ec](https://github.com/gaborage/go-bricks/commit/a5276ec47fb3f7652ae161588d185c31d6cb9b83))
* **deps:** update module github.com/go-playground/validator/v10 to v10.30.3 ([#487](https://github.com/gaborage/go-bricks/issues/487)) ([871c1a1](https://github.com/gaborage/go-bricks/commit/871c1a1a8895c294878ea2e9a2a40e4b167b12ca))
* **deps:** update module github.com/knadh/koanf/v2 to v2.3.5 ([#499](https://github.com/gaborage/go-bricks/issues/499)) ([f7b1626](https://github.com/gaborage/go-bricks/commit/f7b16260ee4e428a4b40da97eb6fd96a30e5cc92))
* **deps:** update module github.com/redis/go-redis/v9 to v9.20.0 ([#477](https://github.com/gaborage/go-bricks/issues/477)) ([602e122](https://github.com/gaborage/go-bricks/commit/602e12244e388fec30c3683f7df9c76ebe8599bd))
* **deps:** update module go.opentelemetry.io/contrib/instrumentation/runtime to v0.69.0 ([#478](https://github.com/gaborage/go-bricks/issues/478)) ([c29de11](https://github.com/gaborage/go-bricks/commit/c29de1188a44e1f30f92f8b34bec8883d9403412))
* **jose,keystore,outbox:** resolve SonarCloud CRITICAL smells + cover nil-map branches ([#483](https://github.com/gaborage/go-bricks/issues/483)) ([5377c88](https://github.com/gaborage/go-bricks/commit/5377c8839b51c05d021e6f004a41c15c95b7c925))
* **messaging:** auto-resubscribe consumers after AMQP reconnect ([#480](https://github.com/gaborage/go-bricks/issues/480)) ([3666d2e](https://github.com/gaborage/go-bricks/commit/3666d2e1684efd7b9c661fbb7d1a22da34238734))
* **messaging:** stop reconnect goroutine on Close for never-ready clients (fixes flaky -race) ([#481](https://github.com/gaborage/go-bricks/issues/481)) ([99bd7da](https://github.com/gaborage/go-bricks/commit/99bd7dafa39546e8859a4379b0d8833d63d230d0))
* **openapi:** cut analyzer cognitive complexity below S3776 ceiling ([#503](https://github.com/gaborage/go-bricks/issues/503)) ([bdc8be1](https://github.com/gaborage/go-bricks/commit/bdc8be1a5859e65c6d24b90d30e854f9e371e2c6))
* **openapi:** strict doctor diagnostics + version-floor reconciliation (PR13) ([#501](https://github.com/gaborage/go-bricks/issues/501)) ([5ef40bd](https://github.com/gaborage/go-bricks/commit/5ef40bd6490cd2720ad03fb0511d785c3d734627))
* **outbox:** propagate trace context HTTP→outbox→consumer ([#482](https://github.com/gaborage/go-bricks/issues/482)) ([70f6163](https://github.com/gaborage/go-bricks/commit/70f61639a77dd4c9c9182daeace75e2d570bb324))
* **server:** extend default OTEL metric attributes instead of replacing them ([#515](https://github.com/gaborage/go-bricks/issues/515)) ([c67d4e7](https://github.com/gaborage/go-bricks/commit/c67d4e73efc4fa525c6511caf5a6553103122299))


### Changed

* **openapi:** single yaml.Marshal struct-graph render (PR2) ([#485](https://github.com/gaborage/go-bricks/issues/485)) ([bbbc6e2](https://github.com/gaborage/go-bricks/commit/bbbc6e244e38b35d52b2b892e8cedeeb4bc7fbb0))
* **wiki:** rename all wiki docs to snake_case + update references ([#506](https://github.com/gaborage/go-bricks/issues/506)) ([55ee62b](https://github.com/gaborage/go-bricks/commit/55ee62b4d32fe1fbaa1c384346a8fe1a282db22c))
