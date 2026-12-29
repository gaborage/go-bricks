# ADR-205: Startup Refuses a Module That Writes to the Shared Dependencies

**Status:** Accepted
**Date:** 2026-12-29
**Closes:** the open re-aim path of [ADR-139](adr_139_sealing_seam_framework_only.md) (path 1, shared `ModuleDeps` and config writes)

## Context

`ModuleRegistry.Register` hands one `*ModuleDeps` to every module's `Init`, and
`ModuleDeps.Config` is the App's own `*config.Config`. A module that assigns a field, or writes
through `deps.Config`, changes what every later module and every later framework read sees:

- a module registered before `keystore.NewModule()` that writes `deps.Config.KeyStore.Keys` makes
  the keystore load its keys, and HTTP jose, sealing and every reader of `deps.KeyStore` use them;
- one registered after it that assigns `deps.KeyStore`, or sets `deps.MeterProvider = nil`,
  re-aims the jose resolver and the seal runtime, or silences their metrics;
- a write to `deps.Config.Auth.JWT` re-aims a verifier a later module builds;
- a write to `deps.Config.Database` or `deps.Config.Messaging` re-aims a connection dialed later,
  because the built-in tenant store keeps pointers to those sections.

A shallow copy of the config does not isolate it: its maps and slices alias the original. The only
guard was the multiple-KeyStore-providers check, which looks at one field when one kind of module
registers. No framework module and no documented pattern writes to either.

## Decision

**The registry compares the shared dependencies with what it handed out, after each module's
`Init`, and refuses any difference.** `Register`, and so `App.RegisterModule`, returns an error
naming the module, the checkpoint, and each `ModuleDeps` field or config section (by its config key)
that changed. It never carries a value.

- **Config:** the `deps.Config` pointer is the same, and so is each top-level section's fingerprint,
  the SHA-256 of its canonical JSON (`config.Config.SectionFingerprints`). A type-walk test fails on
  a config field that encoding could hide. The loaded koanf tree behind `InjectInto` and the config
  getters must be the same one (`config.Config.SameSource`): `*deps.Config = config.Config{…}` keeps
  the pointer and can carry every section over, but drops that tree.
- **`ModuleDeps`:** the flags compare with `==`. An interface field compares by dynamic type, then by
  `==`, which is identity for a pointer. A value that cannot be compared matches on type alone, so
  the comparison never panics. Nil equals nil, so a hand-built `ModuleDeps` works.
- **Baseline:** taken before the first `Init`, and updated only with the fields the registry wires
  for a provider (`Scheduler`, `Outbox`, `Inbox`, `KeyStore`).
- A refused module is not added to the registry, and the write stays detected: a caller that ignores
  the error has its next registration refused too.

There is no key to turn the guard off.

## Limits

- **It does not contain malicious code.** Code in the build can already read every secret in the
  config, and can use `unsafe`, `go:linkname` or a goroutine that writes between checkpoints. The
  guard catches accidental writes and silent re-aiming through ordinary exported API, the bar
  [ADR-096](adr_096_typed_publish_door.md) sets.
- **The func fields are not compared:** `DB`, `DBByName`, `Messaging` and `Cache`. Go cannot compare
  funcs, and `reflect.Value.Pointer` returns one code pointer for the same method on every
  implementer of an interface, and for every closure of one literal, so a replaced resolver would
  compare equal. A module can still replace one.
- An interface value that cannot be compared, and is replaced by another of its type, is not seen.
- The loaded koanf tree behind `InjectInto` and the config getters is compared by identity, not
  content: no exported API writes it, and its getters return copies.
- A write made after the last `Init`, from a later module callback, is not checked.

## Alternatives considered

- **Give each module its own copy of the config and deps.** Rejected: it silently ignores the write,
  and the module that made it runs on a config nobody else has.
- **Deep-clone the config and compare with `reflect.DeepEqual`.** Rejected: a hand-written clone must
  list every reference field, and a missed one is a silent gap.
- **Compare interface fields with `==` alone, or by pointer alone.** Rejected: `==` panics on an
  uncomparable dynamic type, and the OpenTelemetry no-op providers are value structs with no pointer.
- **Turn the func fields into methods.** Rejected here: it breaks every module and test double to
  close a residual only code in the build can use.

## Consequences

- **Breaking.** A module that writes to `ModuleDeps` or its `Config` in `Init` now stops startup,
  including one that did so by accident, such as adding an entry to a config map it read.
- A caller that builds the config by hand finishes it before the first `RegisterModule`. A write
  between two registrations is reported by the next one, under the module being registered.
- Startup encodes the config once per registered module, well under a millisecond each for an
  ordinary config.

## References

- `app/deps_guard.go`, `app/module_registry.go` (`Register`), `config/fingerprint.go`
- [migrations.md](migrations.md) `[C77.3]`. #2146
