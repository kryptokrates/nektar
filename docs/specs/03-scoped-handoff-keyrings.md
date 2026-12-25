---
subsystem: nektar-core/lattice + nektar/internal/judge/{keyring_issue,keyring_eval}
status: calibrated
owner: founder
updated: 2026-12-25
---

# Pillar 3: Scoped Handoff Keys (`KeyRing`) — Intent & 3am Spec Card

*Product terms (Handoff Key, Space, Domain, Access Zones, Locked Vault): `00` §8 glossary.*

## User Story (Why You'd Care)

- **Who:** You need a teammate, contractor, or auditor to pick up where your agents left off.
- **Pain:** Sharing a memory folder or master key hands over everything — every project, every secret, forever.
- **Outcome:** A **Handoff Key** opens exactly *which project (Space), which topic (Domain), which Access Zone, which dates* — never the **Locked Vault**, and it expires by construction.

## Goal (Plain-English Why)

Let an agent owner or team hand off or audit **one exact slice of Agent Memory** — bounded by **Space**, **Access Zone (`Public` vs `Working Memory`, never `Locked Vault`)**, **Domain**, and **Time Window (`MinEpoch..MaxEpoch`)** — using pure cryptography so the teammate or contractor never touches the master key and cannot read past or future epochs.

## Hard Invariants (Must Never Break)

- **I1 — Zero Master-Key Evaluation:** External readers hold zero wallet or master-key reference; if an epoch or zone seed is absent from the `KeyRing`, decryption is mathematically impossible — not an `if` check.
  - Mechanism: `OpenWithKeyRing` (`nektar-core/lattice/keyring.go:45`), `EvaluateLawBookWithKeyRing` (`nektar/internal/judge/keyring_eval.go`).
- **I2 — Bounded Time Intervals (`O(log ΔE)` Binary Subtrees):** Rotating to `MaxEpoch + 1` instantly cuts off future access without re-encrypting historical notes.
  - Mechanism: `CoverGGMEpochInterval` (`keyring.go:288`) emits only the minimal depth-64 binary HKDF subtree seeds covering `[MinEpoch, MaxEpoch]`.
- **I3 — Dual Key Lock (Access Zone AND Domain):** Every record seals under both an Access-Zone epoch key and a Domain epoch key; a `KeyRing` must hold matching seeds for **both** dimensions.
  - Mechanism: `SealFragmentGGM` (`keyring.go:161`) seals under `Public=0` / `Working Memory=25` / `Locked Vault=80` + Domain keys using `SchemeGGM` (`HKDF-SHA256("nektar:ggm:shard-master")`). First-class `fragments.domain` is persisted (`nektar-core/store/db_epistemic.go:86`) and preferred by `resealSyncedFragment` (`nektar-core/memengine/memory_repo_owner_sync.go:132`) before `domainsByHDP` and `lattice.DefaultDomain` (`:141-146`), while `ExtractFragmentDomain` (`nektar-memory/internal/fraglaw/keyring_zip.go:70`) reads `rec.KeyedMeta` (`SealedEnvelope.Domain`) before falling back to `lattice.DefaultDomain`.
- **I4 — Ephemeral Key Zeroization:** Every intermediate key buffer is wiped after use.
  - Mechanism: `defer core.Zero32Array(...)` on `shardMaster`, `tierMaster`, `domMaster`, `lvlKey`, `domKey` (`keyring.go:178-202, 225-249`).

## Silent Trade-Offs ("Why Not X?")

- **Chose GGM Binary Interval Trees over Per-Note Re-Encryption:** Re-encrypting 50,000 agent memories every time a contractor leaves would stall local SQLite; depth-64 GGM covers any `[MinEpoch, MaxEpoch]` range in at most ~128 32-byte seeds (`~4 KB`).
- **Owner Write Gate vs. External Keyless Read:** Only local owner write-time consistency checks call `OpenFragmentGGMForOwner` (`keyring.go:214`); every external query, continuity handoff, or offline audit replay runs strictly through keyless `KeyRing` session opening.
- **Explicit Expiry Convention:** `KeyRing.Scope.ExpiresAt` is **inclusive** (`nowUnix <= ExpiresAt`, `nektar-core/lattice/keyring.go:427`), matching single-use door grants (`door_gate.go:260`), whereas signed Hub marketplace offers expire **exclusively** (`ExpiresAt <= now`, `hub_offers_publish.go:358`).

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** Fragment sealing (`SchemeGGM`), canonical CBOR `KeyRing` issuance (committing `CounterpartyPub`), scoped keyless open/eval.
- **Must NOT touch:** Wallet or master-key custody, `Locked Vault` grants (never issuable).
- **At the wall:** If a request needs `Locked Vault` material or the master key, refuse — do not widen the grant model; escalate to the owner.

## Execution Spine

1. **Seal on Write:** `Manager.SealFragmentGGM` (`nektar-core/lattice/keyring.go:161`) derives `(AccessZone, Epoch)` + `(Domain, Epoch)` keys from the HKDF-separated `shardMaster` and seals ciphertext (`SchemeGGM`).
2. **Mint Scoped Handoff Key:** `Manager.IssueKeyRing` (`keyring.go:337`) -> `buildClearanceGrant` computes `CoverGGMEpochInterval` seeds for only the allowed zones (e.g. `Public` + `Working Memory`, omitting `Locked Vault`) and `[MinEpoch..MaxEpoch]`, commits secret-free `ClearanceRoot` (canonical CBOR + `CounterpartyPub`), and signs with the node authority key.
3. **Keyless Open / Replay Across Both Memory Spaces & LawBooks:** Teammate or auditor passes `KeyRing` (minted by `App.IssueScopedBrainKeyRing`, `nektar-memory/internal/service/keyring_brain_zip.go:67`) into `App.SimulateView` (`keyring_brain_zip.go:104`), `ExportLawBookJSON` (`nektar/internal/judge/lawbook_export.go:178`), or `EvaluateLawBookWithKeyRing`; records outside `[MinEpoch..MaxEpoch]` or in `Locked Vault` stay cryptographically opaque.

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Handoff recipient gets `UNPROVABLE` on expected facts|`KeyRing.Scope.Grants` (`MinEpoch..MaxEpoch` vs `CurrentEpoch`, missing `Domain`, or missing `Working Memory` zone `25`)|Re-issue `KeyRing` covering the epoch range, `Domain`, and Access Zone where the required facts were recorded|
|Contractor offboarded / key revoked|`lattice` shard epoch rotation (`borg` / `AdvanceEpoch`)|Advance shard epoch so old `KeyRing` `MaxEpoch` cannot derive keys for any new memory writes|
