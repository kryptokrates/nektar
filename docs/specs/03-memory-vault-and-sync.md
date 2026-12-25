---
subsystem: nektar-memory/internal/{service,memindex,ingest,materialize,fraglaw} + nektar-core/{memrepo,lattice} + nektar/internal/judge
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Memory Lifecycle, Locked Vault, Drift, Handoff Keys & Sync

*Behavioral contract for saving, isolating, recalling, exporting, handing off, and syncing Memory across agents, teammates, and devices. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Store knowledge as immutable, content-hashed **`Fragments` (`space#seq`)** stripping `> [!LOCK]` secrets into the **Locked Vault** before indexing, verify notes against workspace files in `<2 ms`, decay uncorroborated agent slop, exit to plain Markdown, and share bounded slices without exposing the master key.

## 2. Behavioral Contracts

- **Write Boundary & `[!LOCK]` Secret Siphon:**
  - Untrusted origins (`web`, `telegram`, `discord`, `cron`, `import`) cannot write `soul/*` or `AGENTS.md`, inject overrides, replay `handoff_seq`, or forge `@OWNER`. Writes pass the armed **Rules** gate.
  - Inline `> [!LOCK]` / `[LOCK]` spans extract to **Locked Vault** and become `{{NEKTAR_LOCK:...}}` stubs (16-hex commitment) **before** indexing.
  - Revisions commit lossless invertible byte patches (`OldSHA256` ↔ `NewSHA256`) and mirror `Public`/`Working Memory` declarations (`::FACT`, `::RULE`, `::BOUNDARY`) to **Rules** — **Locked Vault** never crosses.
- **Zero-Config `<2 ms` Drift Check & 14-Day Decay:**
  - Recall checks file freshness **by default** (`SkipDriftCheck=false`), capped at `2 MiB`/file within `repoRoot`, reporting exact basis (`exact_file_hash` vs `symbol_match_file_changed`). Renamed surroundings with intact cited symbols stay `FRESH`; vanished symbols turn `DRIFTED`; deleted files turn `STALE`.
  - Notes carry `grounded`, `owner_asserted`, or `agent_unverified`. Uncorroborated `agent_unverified` notes decay after **14 days** (`DefaultUnverifiedAgentNoteTTL`). `Supersede` adds append-only edges binding `TargetHDP` + `TargetLeaf`; recall preserves distinct fragments sharing identical text hashes.
- **One-Way Markdown Ingest & Exit:**
  - `ingest` stores one atomic fragment per file (`SplitHeadings=false`) and rejects URLs.
  - `materialize` writes read-only Markdown/Obsidian folders (`[[wikilinks]]`, `#tags`, redacted stubs) to a separate path; plaintext **Locked Vault** requires explicit local CLI `-unseal`.
- **Team Handoff, `MemoryPacket` & Multi-Device Sync (`$0`, No Wallet):**
  - **Handoff Keys (`KeyRing`):** Dual-sealed under Access-Zone + Domain epoch keys (`SchemeGGM`). `O(log ΔE)` tree seeds cover `[MinEpoch, MaxEpoch]` for `Public`/`Working Memory` only, expire inclusively (`now <= ExpiresAt`), zeroize intermediates, and run keyless; epoch rotation revokes future access without re-encrypting history.
  - **Signed `Memory-Pack` (`MemoryPacket`):** Uses `nektar-memory-packet` JSON with immutable `Origin` + signed `TransferHop` chains. `adopt` rejects `.receipt.json` (verify-only) and **Locked Vault** inputs, scans for prompt injection, verifies online origin freshness unless `--offline`, and imports as `Tainted=true`.
  - **E2EE Device Sync (`nektar sync pair`/`join`):** Off until paired; syncs encrypted rules/facts/summaries between owned machines via Hubs (ciphertext only); concurrent offline edits land on conflict branches rather than clobbering `main`.

## 3. Hard Invariants

- **I1 — Path-Independent Write Gate & Pre-Index `[!LOCK]` Siphon:** Plaintext `> [!LOCK]` spans never reach **Working Memory**, indexes, or Rules mirrors; caller paths never bypass governance.
  - Chokepoints: `nektar-memory/internal/service` (`App.Remember`), `nektar-memory/internal/mdsync` (`FormatLockedStub`).
  - Evidence: `TestArchNoPathBasedSecurityBypass`, `TestEvalPoisonReproducibleSuite`.
- **I2 — Default-On `<2 ms` Bounded Drift Freshness:** Recall checks workspace freshness (`repoRoot`, `<= 2 MiB`/file) and never masquerades symbol forgiveness as exact-hash parity.
  - Chokepoints: `nektar-memory/internal/memindex` (`Index.EvaluateNoteFreshness`, `FormatDriftWarningBanner`).
  - Evidence: `TestMemoryFreshness_ThreeStageAntiFalsePositiveAndTiming`, `TestPerf01_LargeBrainScalingAndLatencyBudgets`.
- **I3 — 14-Day Slop Decay & Append-Only Supersession:** Unverified agent notes expire at 14 days while grounded/owner notes persist; supersession binds `TargetHDP` + `TargetLeaf` immutably.
  - Chokepoints: `nektar-memory/internal/memindex` (`Index.ClassifyAndRecordNoteBasis`), `nektar-memory/internal/service` (`App.Supersede`, `App.ConfirmNote`).
  - Evidence: `TestUnverifiedAgentNoteDecaysWhileGroundedAndOwnerNotesPersist`, `TestCryptographicKnowledgeDAGAndSignedSuperseding`.
- **I4 — Atomic Local Ingest & Redacted Materialize:** `ingest` blocks remote URLs and defaults atomic; `materialize` emits read-only redacted outputs unless CLI `-unseal` is passed.
  - Chokepoints: `nektar-memory/internal/ingest` (`Service.Run`), `nektar-memory/internal/materialize` (`ShatterDocumentAtomic`), `nektar-memory/internal/service` (`App.MaterializeSafe`).
  - Evidence: `TestIngest_MixedVault_1To1GitTree_SectionChunks_DockedAIPass2_AndIncrementalSupersedes`, `TestIngest_RemoteURLRejected`, `TestIngest_DryRunAndBlastLimitGuard`.
- **I5 — Keyless Dual-Axis (`Zone × Domain × Epoch`) Isolation:** External keys carry zero master-key access, fail outside `[MinEpoch, MaxEpoch]` or ungranted domains/zones, and never unlock **Locked Vault**.
  - Chokepoints: `nektar-core/lattice` (`Manager.SealFragmentGGM`, `Manager.IssueKeyRing`, `OpenWithKeyRing`, `CoverGGMEpochInterval`), `nektar/internal/judge` (`Service.EvaluateLawBookWithKeyRing`).
  - Evidence: `TestGGMIntervalTreeEnforcesBothMinAndMaxEpochBounds`, `TestCLKAMathematicalKeyRingIsolationTierDomainAndEpoch`, `TestOpenWithKeyRingMixedCustodySkipsForeignAndFailsClosedOnSameCustodyTamper`, `TestArchMemengineKeylessPathNoMasterKey`.
- **I6 — Fail-Closed `MemoryPacket` Quarantine & Non-Destructive Sync:** `adopt` restricts imports to verified `Public` `MemoryPacket`s in `Tainted=true` quarantine; `SyncWorker` isolates concurrent offline branches cleanly.
  - Chokepoints: `nektar-memory/internal/service` (`App.AdoptMemoryPacket`), `nektar/internal/judge` (`NewSyncWorker`).
  - Evidence: `TestAdoptMemoryPacketOnlyAndRejectsReceiptAndLegacy`, `TestSyncWorkerRealtimeCrossHubLawBookAndRevocation`, `TestSyncWorkerConflictDeduplication`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Symbol Forgiveness Over Brittle Hashes:** Keeping `FRESH` (`symbol_match_file_changed`) when cited top-10 symbols survive avoids drift-alert fatigue.
- **GGM Subtrees (`~4 KB`) Over Re-Encryption:** Epoch bumps revoke teammates in `O(1)` without re-encrypting 50,000 historical notes.
- **Inclusive Key Expiry (`now <= ExpiresAt`):** Matches single-use Door grants (marketplace offers expire exclusively: `ExpiresAt <= now`).
- **Owns:** Fragments, `[!LOCK]` Vault, drift/decay, `ingest`/`materialize`, `KeyRing`, `MemoryPacket`, `SyncWorker`. **Must NOT touch:** `mangle-go` internals (`04`), wallet custody (`05`), or external **Locked Vault** grants.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Secret saved without `> [!LOCK]` | `nektar status` / `hygiene(action="list_undo")` | Run `nektar undo` within 5 minutes (or `hygiene(action="forget")`) and rotate leaked key. |
| Handoff Key returns `UNPROVABLE` | `handoff(action="simulate_view")` | Re-issue covering target `Domain`, `Working Memory`, and `[MinEpoch..MaxEpoch]`; rotate epoch to revoke old keys. |
