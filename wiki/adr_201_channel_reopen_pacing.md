# ADR-201: The AMQP Client Alone Paces a Channel Re-open

**Status:** Accepted
**Date:** 2026-12-23 (amended 2026-12-29, #2611)
**Breaking:** silently; one silent-behavior atom, `[C76.9]` in [migrations.md](migrations.md). On the client a registry redeclares its topology through, a channel that closes within `messaging.reconnect.delay` of opening is re-opened after a backoff, where it was re-opened at once. No signature or config key moves.
**Issue:** #1851
**Related:** [ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md) (the redeclare pass; amended here) · [ADR-119](adr_119_external_exchange_passive_verification.md) (external exchanges; amended here)

> **Amended (2026-12-29, #2611):** the startup declare now has a fixed order too. It walked the
> exchanges and queues in map order, so a topology with two problems could report a different one at
> each start. The redeclare order below is unchanged.

## Context

When an exchange another service owns disappears at runtime, the registry's passive declare gets a
404, which closes the client's channel. The client re-opened the channel at once, the new channel
woke the registry's redeclare pass, and the pass got the next 404. Against a real broker that loop
wrote about 1,600 WARN lines per second, opened as many channels, and closed the delivery channel
of every consumer sharing the client each time, for as long as the exchange was absent.

Each loop on that path assumed another one paced it. `messaging.reconnect.reinitdelay` applied only
to a channel that failed to open, the registry's observer relied on the client, and a comment said
the client's re-open was paced when it was not.

## Decision

1. **The client's re-open loop is the only place that paces a re-open.** Whatever reacts to a new
   channel may close it again at once and does not wait on its own account.
2. **Only the client that redeclares topology is paced.** The registry marks its own client when it
   starts redeclaring, and the mark is never cleared. The loop above feeds itself only there: a new
   channel runs declares, and a refused declare closes the channel. A channel of any other client, a
   pooled publisher's included, closes when a caller's publish kills it, and a publish gives up after
   `messaging.reconnect.maxpublishattempts`, so nothing runs free. Those clients re-open at once.
3. **On that client the wait depends on how long the last channel stayed open.** One open for at least
   `messaging.reconnect.delay` was healthy: its replacement opens at once and the attempt count
   resets. A shorter one adds an attempt and waits a full-jitter backoff on
   `messaging.reconnect.delay` and `messaging.reconnect.maxdelay`: up to 10s, 20s, 40s, then 60s at
   the defaults. It is the window and the series the redial after a connection close already uses.
   The reason of the close does not matter.
   The time open includes the redeclare pass itself, so a pass that takes `delay` or longer to reach
   its refusal counts as healthy: those re-opens do not back off, and `delay` is their only spacing.
4. **The attempt count belongs to one connection.** A redial starts a new one, and the redial
   ladder is unchanged. A connection close or `Close` ends the wait at once.
5. **The client is not ready during the wait**, so a new publish waits in its readiness pre-flight
   and then returns `ErrNotConnected`. A publish already in flight on the closed channel keeps
   waiting for its confirmation and is retried on the next channel, as across a redial.
6. **`reinitdelay` keeps its one meaning:** the wait after a channel that failed to open.
7. **The consumer supervisor keeps two waits of its own**, because neither follows a re-open. The
   floor on short sessions covers a consumer the broker cancels while its channel survives. The
   re-subscribe backoff, with its fixed 60s cap, also covers a consume that a live channel refuses.

## Alternatives rejected

- **Back off the registry's observer after a failed pass.** It leaves every other way to close a
  young channel of that client unpaced, such as a refused consume.
- **Pace every client.** A publish to a missing exchange closes a channel on each attempt, so one that
  fails in well under a second would take about 50s on average at the defaults, or run to the
  caller's deadline, and would leave the key's publisher client not ready for its other publishes.
  It would slow a failure that is already bounded.
- **Verify external exchanges on a throwaway channel.** The broker deletes the bindings of a deleted
  exchange, and only a new channel makes the registry restore them. Without the channel close the
  queue would stay unbound and look healthy.
- **A new config key.** The base, the cap and the window already exist for connections.

## Consequences

- A missing exchange costs a few channel opens per minute at first and settles at the cap.
- Recovery is no longer immediate: once the exchange is back, the next pass runs when the current
  wait ends, at most `maxdelay` later, and a consumer may add its own re-subscribe backoff.
- The wait covers everything on that client: consumers of unrelated queues stay unsubscribed for it,
  and five failed re-subscribe attempts in that time mark one as given up, which `/ready` reports
  under `messaging.consumers.critical: true`.
- **Publisher clients keep their timing.** The manager builds each pooled publisher a client of its
  own, in single-tenant mode too, so a publish to a missing exchange fails as fast as before.
- **A client that both publishes and consumes is paced when it is the registry's client.** That is a
  service that calls `NewRegistry(client)` and publishes on the same client, or a custom client
  factory that hands one client to both, single-tenant or not. Its publishes meet the same waits: one
  to an exchange that stays missing takes about 50s on average at the defaults, and may end in
  `ErrNotConnected`. Publish on a client of its own to avoid that.
- **A publish that relies on topology repair can now fail while the registry's client waits.** A
  publisher's new channel still drives a redeclare pass, but the pass declares through the registry's
  client. When one exchange stays missing and an exchange this service owns is then deleted too, the
  passes a publish drives fail at once, and the publish returns `ErrPublishRetriesExhausted` (wrapping
  `ErrPublishNacked`) after about 0.4s at the defaults, where the repair used to win. The owned
  exchange comes back in the pass that follows the current wait, at most `maxdelay` later, although
  the other exchange is still missing, because of the order below.
  An owned exchange deleted while that client is healthy is repaired at once, as before.
- **A redeclare pass declares what this service owns first.** A pass ends at its first refusal, so
  its order decides what a missing external exchange holds back. The order is fixed: owned exchanges,
  queues and the bindings between them, then external exchanges, then every other binding; exchanges
  and queues by name, bindings in registration order. Only a binding that needs an exchange this
  service does not own, or a queue this registry does not declare, waits for a missing one. Every
  exchange used to come before any queue, so a missing one kept every queue from being restored. A
  queue the broker lost, an auto-delete queue included, is now re-created during the outage and
  bound to owned exchanges. Its consumers subscribe only after a
  pass gets past the external exchanges, so it collects messages until then, however long that is,
  where a publish to its owned exchange used to find no queue. If it also expires messages and
  dead-letters them to the missing exchange, the broker drops them, although the publish was
  confirmed. That is the default, at-most-once dead-lettering; a quorum queue declared with
  `DeadLetterStrategyAtLeastOnce` keeps them in the queue instead, where they count toward its limits.
  A fixed order has a cost: a declaration the broker keeps refusing with anything but
  `PRECONDITION_FAILED`, such as `ACCESS_REFUSED`, stops the same later steps on every pass, where a
  later exchange could once be reached by luck. The refusal closes the channel, so the pass cannot
  carry on past it. The startup declare keeps a different order: every exchange by name, owned and
  external together, then every queue by name, then the bindings in registration order. It stops at
  the first failure, so it reports the same declaration at every start.
- **A direct `Registry.StartConsumers` during the wait fails.** It checks readiness once and returns
  `AMQP client is not ready`, for up to `maxdelay` instead of one channel open. Only a service that
  stops and restarts consumers on its own registry can meet it: the manager starts a registry once,
  on a new client. A second registry's `DeclareInfrastructure` on that client waits up to 30s.
- A redeclare pass that meets several `PRECONDITION_FAILED` conflicts spends one channel on each, so
  it now takes a backoff per conflict to get past them. Each is still skipped until restart.
- A broker restart recovers as before: it closes the connection, so the redial paces it and the
  first channel on the new connection opens at once.
