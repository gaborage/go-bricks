# ADR-186: Every Compact a jose Door Opens Must Be Canonical Base64url

**Status:** Accepted
**Date:** 2026-12-10
**Issue:** #2164
**Related:** [ADR-150](adr_150_jose_missing_kid_policy_opt_in.md) (its replay note pointed here) · [ADR-107](adr_107_jose_bare_jwe_mode.md) (the replay-blind seal code) · [ADR-097](adr_097_sealed_amqp_messages.md) (sealed events)

## Context

Every compact the jose crypto adapter parses passes one pre-check first (`boundedSegments`, run
by `PeekProtectedHeader`, `Decrypt`, `Verify` and `CompactSegments`): a part count of 3 or 5, a
16 KiB bound on the encoded protected header, and a base64url character set with no padding and
no interior whitespace. go-jose then decodes each segment with the lenient
`base64.RawURLEncoding`, which ignores the spare bits the last character of a segment carries
past its last whole byte: the low 4 bits at `len%4 == 2`, the low 2 at `len%4 == 3`. A segment at
those lengths had 16 or 4 accepted spellings of the same bytes, and because go-jose rebuilds the
JWS signing input and the JWE AAD from the decoded bytes, a token re-spelled there still verified
or decrypted. A compact carried inside another's signed payload or AEAD plaintext is pinned by
that layer; the outermost one is not.

The framework's own dedup keys come from the signed `jti` and were unaffected. A consumer ledger
keyed on a digest of the outer string was not: a captured token could be replayed under another
spelling, the realistic case being bare-JWE mode.

## Decision

1. **The pre-check refuses non-zero spare bits.** A non-empty segment whose last character
   carries a non-zero spare bit is refused, inside the same pre-check and before any decode.
   The check reads one character and allocates nothing; there is no second, strict decode pass.
   An empty segment (the detached JWS middle) passes, and surrounding whitespace is still
   trimmed, not refused.
2. **The refusal keeps every wire code.** It is `ErrNotCompact` wrapping the new internal
   sentinel `ErrNonCanonicalEncoding`, reachable with `errors.Is` from framework-internal callers
   and never logged, following the 16 KiB header bound. Each door answers with the code it
   already uses for a malformed compact: `JOSE_MALFORMED` (a JWE, `AttachDetachedJWS`),
   `JOSE_INNER_NOT_JWS` (the nested inner JWS), `JOSE_OUTER_NOT_JWS` (the JWS-of-JWE outer),
   `NOT_SEALED` (the sealed outer JWS) and `SEAL_PAYLOAD_UNDECODABLE` (the sealed Subject JWE).
3. **The `auth` bearer verifier is unchanged.** It parses with go-jose's `ParseSignedCompact`
   directly, without these pre-checks; a denylist of bearer credentials keys on `jti`
   ([auth.md](auth.md#security)).

## Alternatives considered

- **Keep the gap and document it.** Rejected: nothing said it was deliberate, and every door
  would keep accepting several outer strings for one token.
- **A `Strict()` re-decode.** Rejected: it would decode every segment, ciphertext included, a
  second time to judge one character per segment.
- **Refuse surrounding whitespace too.** Rejected: go-jose strips it, a token read from a file
  can carry a trailing newline, and refusing it would break callers this change does not target.
- **A production-traffic sweep before shipping.** Replaced by a sweep of every compact the
  repository holds: the framework retains no inbound compact, RFC 4648 §3.5 has encoders zero
  these bits, and go-bricks' own `Seal` output is canonical.

## Consequences

- **Breaking:** an inbound peer whose encoder emits non-zero spare bits opened on v0.74.0 and is
  now refused with its door's existing code. The fix is on the peer: encode canonically.
- A compact a jose door opens (`jose.Open`, `AttachDetachedJWS`, an `httpclient` JOSE `Inbound`
  policy, a jose-tagged route, `jose/sealed` and `messaging/sealed`) has exactly one spelling per
  segment, so a re-spelled copy of a given compact no longer opens. A digest of the trimmed outer
  string identifies that one compact, not the message inside it: a JWE takes a fresh random IV, so
  the same content sealed twice gives two outer strings. Where a mode signs, replay identity stays
  in the signed content, the `jti` (`messaging.Metadata.DedupKey()` with `inbox.ProcessOnce` for
  sealed events); bare JWE signs nothing, so it carries no replay identity of its own. The `auth`
  bearer verifier is not a jose door and still accepts a re-spelled bearer token, so a bearer
  denylist keys on `jti` (Decision 3), never on the token string.
- `TestOpenTamperNeverAltersPayloadProperty` now asserts that a one-character tamper never opens.

## References

- `jose/internal/cryptoadapter/extra.go` (`boundedSegments`, `hasZeroSpareBits`, `ErrNonCanonicalEncoding`)
- `jose/internal/cryptoadapter/extra_test.go` (`TestSegmentChecksMatchStrictDecode`, `TestSegmentChecksDoNotAllocate`, `TestCompactPreCheckRefusesNonCanonicalSpareBits`), `jose/opener_test.go` (`TestOpenRefusesNonCanonicalSpareBits`), `jose/jwsofjwe_test.go` (`TestOpenJWSofJWERefusesNonCanonicalSpareBits`), `jose/detached_test.go` (`TestAttachDetachedJWSRefusesNonCanonicalSpareBits`), `jose/sealed/open_test.go` (`TestDoorsRefuseNonCanonicalSpareBits`), `messaging/sealed/opener_test.go` (`TestOpenerRefusesNonCanonicalSpareBits`)
- RFC 4648 §3.5 (canonical encoding)
- See [migrations.md](migrations.md) `[C75.16]`.
