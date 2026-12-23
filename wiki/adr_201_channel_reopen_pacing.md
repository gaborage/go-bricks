# ADR-201: The AMQP Client Alone Paces a Channel Re-open

**Status:** Accepted
**Date:** 2026-12-23
**Breaking:** silently. A channel that closes within `messaging.reconnect.delay` of opening is re-opened after a backoff, where it was re-opened at once. No signature or config key moves.
**Issue:** #1851
**Related:** [ADR-113](adr_113_amqp_topology_redeclare_on_reconnect.md) (the redeclare pass; amended here) · [ADR-119](adr_119_external_exchange_passive_verification.md) (external exchanges; amended here)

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
   channel (the registry's observer, a pooled publisher's observer, a publish) may close it again
   at once and does not wait on its own account.
2. **The wait depends on how long the last channel stayed open.** One open for at least
   `messaging.reconnect.delay` was healthy: its replacement opens at once and the attempt count
   resets. A shorter one adds an attempt and waits a full-jitter backoff on
   `messaging.reconnect.delay` and `messaging.reconnect.maxdelay`: up to 10s, 20s, 40s, then 60s at
   the defaults. It is the window and the series the redial after a connection close already uses.
   The reason of the close does not matter.
3. **The attempt count belongs to one connection.** A redial starts a new one, and the redial
   ladder is unchanged. A connection close or `Close` ends the wait at once.
4. **The client is not ready during the wait**, so a new publish waits in its readiness pre-flight
   and then returns `ErrNotConnected`. A publish already in flight on the closed channel keeps
   waiting for its confirmation and is retried on the next channel, as across a redial.
5. **`reinitdelay` keeps its one meaning:** the wait after a channel that failed to open.
6. **The consumer supervisor keeps two waits of its own**, because neither follows a re-open. The
   floor on short sessions covers a consumer the broker cancels while its channel survives. The
   re-subscribe backoff, with its fixed 60s cap, also covers a consume that a live channel refuses.

## Alternatives rejected

- **Back off the registry's observer after a failed pass.** It leaves every other way to close a
  young channel unpaced: a refused consume, a publish to a missing exchange.
- **Verify external exchanges on a throwaway channel.** The broker deletes the bindings of a deleted
  exchange, and only a new channel makes the registry restore them. Without the channel close the
  queue would stay unbound and look healthy.
- **A new config key.** The base, the cap and the window already exist for connections.

## Consequences

- A missing exchange costs a few channel opens per minute at first and settles at the cap.
- Recovery is no longer immediate: once the exchange is back, the next pass runs when the current
  wait ends, at most `maxdelay` later, and a consumer may add its own re-subscribe backoff.
- The wait covers everything on that client. On the registry's client, consumers of unrelated
  queues stay unsubscribed for it, and five failed re-subscribe attempts in that time mark one as
  given up, which `/ready` reports under `messaging.consumers.critical: true`.
- **A publish to an exchange that stays missing is slow to fail, and holds up its neighbors.** Each
  of its attempts closes a channel, so at the defaults one publish takes about 50s on average where
  it took about 0.4s, and every other publish on that pooled client meets a client that is not
  ready. It ends in `ErrPublishRetriesExhausted` wrapping `ErrPublishNacked` or
  `ErrPublishConfirmTimeout`, in `ErrNotConnected` when a wait outlasts `connectiontimeout`, or in
  the caller's deadline. An outbox record for such an exchange can use its whole
  `outbox.publishtimeout`, and the records behind it wait.
- A publisher whose exchange the registry can restore normally retries after the restore. When its
  retry gets there first, the second 404 closes a young channel and costs a wait of up to 10s.
- A redeclare pass that meets several `PRECONDITION_FAILED` conflicts spends one channel on each, so
  it now takes a backoff per conflict to get past them. Each is still skipped until restart.
- A broker restart recovers as before: it closes the connection, so the redial paces it and the
  first channel on the new connection opens at once.
