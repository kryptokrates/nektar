---
subsystem: nektar-core/lattice + nektar/internal/judge/{keyring_issue,keyring_eval}
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 3: Scoped Handoff Keys (`KeyRing`) — Intent & 3am Spec Card

## User Story (Why You'd Care)

- **Who:** You need a teammate, contractor, or auditor to pick up where your agents left off.
- **Pain:** Sharing a memory folder or master key hands over everything — every project, every secret, forever.
- **Outcome:** A **Handoff Key** opens exactly *which project (Space), which topic (Domain), which Access Zone, which dates* — never the **Locked Vault**, and it expires by construction.

## Goal (Plain-English Why)

Let an agent owner or team hand off or audit **one exact slice of an Agent Brain** — bounded by **Space**, **Access Zone (`Public` vs `Working Memory`, never `Locked Vault`)**, **Domain**, and **Time Window (`MinEpoch..MaxEpoch`)** — using pure cryptography so the teammate or contractor never touches the master key and cannot read past or future epochs.

## Hard Invariants (Must Never Break)

- **I1 — Zero Master-Key Evaluation:** `OpenWithKeyRing` (`nektar-core/lattice/keyring.go:45`) and `EvaluateLawBookWithKeyRing` (`nektar/internal/judge/keyring_eval.go`) hold **zero** wallet or master-key reference; if an epoch or zone seed is absent from the `KeyRing`, decryption is mathematically impossible (not an `if` check).
- **I2 — Bounded Time Intervals (`O(log ΔE)` Binary Subtrees):** `CoverGGMEpochInterval` (`keyring.go:260, 283`) emits only the minimal depth-64 binary HKDF subtree seeds covering `[MinEpoch, MaxEpoch]`. Rotating to `MaxEpoch + 1` instantly cuts off future access without re-encrypting historical notes.
- **I3 — Dual Key Lock (Access Zone AND Domain):** `SealFragmentGGM` (`keyring.go:141-185`) seals every record under **both** an Access-Zone epoch key (`Public=0`, `Working Memory=25`, `Locked Vault=80`) and a Domain epoch key; a `KeyRing` must hold matching seeds for **both** dimensions to open a fragment.
- **I4 — Ephemeral Key Zeroization:** Every intermediate `shardMaster`, `tierMaster`, `domMaster`, `lvlKey`, and `domKey` buffer is wiped via `defer core.Zero32Array(...)` (`keyring.go:154-178, 249-284`).

## Silent Trade-Offs ("Why Not X?")

- **Chose GGM Binary Interval Trees over Per-Note Re-Encryption:** Re-encrypting 50,000 agent memories every time a contractor leaves would stall local SQLite; depth-64 GGM covers any `[MinEpoch, MaxEpoch]` range in at most ~128 32-byte seeds (`~4 KB`).
- **Owner Write Gate vs. External Keyless Read:** Only local owner write-time consistency checks call `OpenFragmentGGMForOwner` (`keyring.go:190`); every external query, continuity handoff, or offline audit replay runs strictly through keyless `KeyRing` session opening.
- **Explicit Expiry Convention:** `KeyRing.Scope.ExpiresAt` is **inclusive** (`nowUnix <= ExpiresAt`, `nektar-core/lattice/keyring.go:391`), matching single-use door grants (`door_gate.go:260`), whereas signed Hub marketplace offers expire **exclusively** (`ExpiresAt <= now`, `hub_offers_publish.go:358`).

## Execution Spine

1. **Seal on Write:** `Manager.SealFragmentGGM` (`nektar-core/lattice/keyring.go:141`) derives `(AccessZone, Epoch)` + `(Domain, Epoch)` keys from `shardMaster` and seals ciphertext (`SchemeV4GGM`).
2. **Mint Scoped Handoff Key:** `Manager.IssueKeyRing` (`keyring.go:308`) -> `buildClearanceGrant` (`:230`) computes `CoverGGMEpochInterval` seeds for only the allowed zones (e.g. `Public` + `Working Memory`, omitting `Locked Vault`) and `[MinEpoch..MaxEpoch]`, commits secret-free `ClearanceRoot`, and signs with the node authority key.
3. **Keyless Open / Replay Across Both Memory Spaces & LawBooks:** Teammate or auditor passes `KeyRing` into `App.ExportScopedBrainZip` (`nektar-memory/internal/service/keyring_brain_zip.go:219`, verified offline by `VerifyScopedBrainZip` at `:289`), `ExportLawBookZip` (`nektar/internal/judge/lawbook_export.go:120`), or `EvaluateLawBookWithKeyRing`; records outside `[MinEpoch..MaxEpoch]` or in `Locked Vault` stay cryptographically opaque.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Handoff recipient gets `UNPROVABLE` on expected facts | `KeyRing.Scope.Grants` (`MinEpoch..MaxEpoch` vs `CurrentEpoch`, missing `Domain`, or missing `Working Memory` zone `25`) | Re-issue `KeyRing` covering the epoch range, `Domain`, and Access Zone where the required facts were recorded |
| Contractor offboarded / key revoked | `lattice` shard epoch rotation (`borg` / `AdvanceEpoch`) | Advance shard epoch so old `KeyRing` `MaxEpoch` cannot derive keys for any new memory writes |
