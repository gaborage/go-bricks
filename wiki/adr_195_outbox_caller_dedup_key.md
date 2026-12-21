# ADR-195: A Keyed Outbox Event Takes a Derived, Idempotent ID

**Status:** Accepted
**Date:** 2026-12-20
**Breaking:** compile-time only (`[C76.4]`): `app.OutboxEvent` gains `DedupKey`, so an unkeyed `app.OutboxEvent{...}` literal stops compiling. An event without a key behaves exactly as before.
**Related:** [ADR-041](adr_041_shared_ledger_tenancy.md) (shared ledger tenancy) · [ADR-087](adr_087_messaging_tenancy_and_tenant_stamp.md) (the tenant stamp) · [ADR-088](adr_088_outbox_ordered_leader_relay.md) (the laned ledger and its relay) · [ADR-097](adr_097_sealed_amqp_messages.md) (§4, the consumer's dedup key)

## Context

`Publish` gave every outbox row a random UUID, and the relay sends that row id as
`x-outbox-event-id` on both lanes, the key `inbox.ProcessOnce` deduplicates on. A producer whose
own input arrives at least once (a webhook its sender retries, a redelivered message) can name
the event it emits deterministically, but had no way to hand that name to the outbox: each retry
committed a second row under a new id, and every consumer saw two events.

The id column is `UUID` on PostgreSQL and `VARCHAR2(36)` on Oracle, and it alone is the primary
key. A caller-chosen id in the inbox grammar (up to 128 characters) does not fit, and in a shared
ledger one tenant's id could suppress another's.

## Decision

The maintainer settled three points (issue #2489):

1. **The caller passes any string as `OutboxEvent.DedupKey`, and the framework turns it into a
   UUID.** The key is never stored, sent or put in an error as written.
2. **Publishing a duplicate succeeds.** It writes nothing and returns the same id with a nil
   error. It is not an error the caller must handle.
3. **Two events are the same when the tenant, the event type, the destination and the key all
   match.**

The implementation follows from them:

- **Derivation.** The id is a version-5 (SHA-1) UUID under the namespace
  `7ac30f60-3dac-4eba-9a01-016621b77c4f`. Its name is seven fields in this order: the lane
  (`amqp` or `stream`), the tenant stamp (empty without a tenant), the event type, the exchange,
  the routing key, the stream and the key. Each field is written as its byte length, a
  big-endian `uint64`, followed by its bytes. The length prefixes make the input unambiguous, so
  moving bytes from one field to the next gives a different id; the lane tag keeps an AMQP
  destination and a stream apart. The exchange and routing key are the values after
  `outbox.defaultexchange` and the `EventType` fallback are applied, so an event relying on the
  defaults and one stating the same values get the same id. Stored rows and consumer ledgers
  hold these ids, so the namespace and the layout never change; fixed vectors computed outside
  Go pin them. The aggregate id and the producing service are not fields: a key names one
  event, so the caller keys each event an input yields, and services that share an event type
  and destination keep their keys apart (a service-name prefix), since an inbox dedups on the
  id alone.
- **Idempotent insert.** A keyed row is written by an insert that skips an id already in the
  ledger and leaves the caller's transaction usable, whatever the existing row's status: the
  inbox ledger's pattern per vendor. PostgreSQL uses `INSERT … ON CONFLICT ("id") DO NOTHING`,
  because a plain duplicate insert raises 23505 and aborts the transaction. Oracle runs the plain
  insert and treats ORA-00001 as already written, because Oracle rolls back only the statement.
  ORA-00001 does not name its constraint, so Oracle confirms the duplicate by reading the id
  back in the same transaction. The swallowed violation is declared expected, so it logs at
  DEBUG. With no row under the id, the plain insert runs once more, undeclared: a violation of
  any other unique index fails loudly, and a row the cleanup job deleted in between is written
  again, the retention limit below met a few milliseconds early. Both vendors need the `id`
  primary key the framework's DDL creates: on a hand-made table without it, a keyed publish
  fails on PostgreSQL (42P10) and writes duplicates on Oracle.
  Under READ COMMITTED (the default), a concurrent duplicate waits for the first transaction:
  it is skipped if that commits and written if it rolls back. Under SERIALIZABLE the same race
  returns an error on both vendors (PostgreSQL's serialization failure, Oracle's ORA-00001),
  and a retry in a new transaction skips the row. The first payload and headers win, and a
  dead-lettered row stays dead-lettered. An unkeyed event keeps the plain insert.
- **No exported store change.** The capability is an unexported interface the two vendor stores
  implement; the publisher holds the vendor store itself. `outbox.Store` and `outbox.Record` do not change, and
  a store without the capability refuses a keyed event rather than falling back to the plain
  insert.
- **`MockOutbox`** records a keyed event once per tenant, event type, exchange, routing key,
  stream and key, as written, and returns the first id. It applies no default exchange and no
  routing-key fallback, so default-vs-explicit equivalence holds only on the real publisher.

Out of scope, as settled: any change to the outbox table, sending a caller's own id in the
event-id header, telling the caller an event was a duplicate, reviving a dead-lettered row, and
consumer-side deduplication (#1362).

## Consequences

- A retried producer publishes once per key, and every consumer deduplicates the retry on the
  id it already uses.
- Three limits stay. Once the cleanup job removes the published row (`outbox.retentionperiod`,
  72h by default), the same key writes a new row with the same id, which an inbox still
  recognizes within `inbox.retentionperiod`. A sealed event is deduplicated by its consumer on
  the seal's own `<sign family>:<jti>` key, which a payload sealed again does not share, so the
  consumer-side safeguard does not cover that case. Changing `outbox.defaultexchange` between
  retries changes the id.
- The id is a hash of fields a reader of the message can mostly guess, so a low-entropy key can
  be recovered from it by trying candidates: the key must not hold a secret or a card number.
- See [migrations.md](migrations.md) `[C76.4]`.
