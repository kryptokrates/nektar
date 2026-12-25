---
subsystem: nektar-memory/internal/{service,memindex,ingest,materialize,fraglaw} + nektar-core/{memrepo,lattice} + nektar/internal/judge
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Memory Lifecycle, Locked Vault, Drift, Handoff Keys & Sync

*Behavioral contract for saving, isolating, recalling, exporting, handing off, and syncing Memory across agents, teammates, and your own devices. Product terms: [`00` §5](00-product-thesis.md#5-canonical-glossary); system context: [`01`](01-system-blueprint.md).*

## 1. Goal

Store operational knowledge as immutable, content-hashed **`Fragments` (`space#seq`)** that strip `> [!LOCK]` secrets into the **Locked Vault** before indexing, verify recalled notes against live workspace files in `<2 ms`, decay uncorroborated agent slop automatically, exit cleanly to plain Markdown, and share bounded slices across teammates or personal devices without ever exposing the master key.

## 2. Behavioral Contracts

- **Write Boundary & `[!LOCK]` Secret Siphon:**
  - Untrusted origins (`web`, `telegram`, `discord`, `cron`, `import`) can never write `soul/*` or `AGENTS.md`, inject prompt-override directives, replay stale `handoff_seq` counters, or forge `@OWNER` provenance. Every governed write passes the default-armed **Rules** policy gate.
  - Before any text touches **Working Memory** or full-text search indexes, inline `> [!LOCK]` / `[LOCK]` blocks are extracted, encrypted separately in the **Locked Vault**, and replaced in the host note with `{{NEKTAR_LOCK:...}}` stubs carrying a 16-hex commitment digest.
  - Every revision commits a lossless invertible byte patch (`OldSHA256` ↔ `NewSHA256`) and mirrors `Public` / `Working Memory` typed rule declarations (`::FACT`, `::RULE`, `::BOUNDARY`) to **Rules** — **Locked Vault** content never crosses the bridge.
- **Zero-Config `<2 ms` Drift Check & 14-Day Epistemic Decay:**
  - Recall runs live-file freshness checks **by default** (`SkipDriftCheck=false`), capped at `2 MiB` per file and confined to `repoRoot`. Notes report explicit freshness basis (`exact_file_hash` vs `symbol_match_file_changed`): if a file's hash changed while all cited symbols remain, it stays `FRESH` with basis attribution; if symbols vanished, `DRIFTED`; if the file was deleted, `STALE`.
  - Every note is tagged `grounded` (live file hash/receipt), `owner_asserted` (human CLI/`soul/*`/explicit confirm), or `agent_unverified`. Uncorroborated `agent_unverified` notes age out of active recall after **14 days** (`DefaultUnverifiedAgentNoteTTL`); `Supersede` evicts older notes via append-only edges binding both `TargetHDP` and `TargetLeaf` without mutating history. Recall never collapses distinct active fragments that happen to share identical text hashes.
- **One-Way Markdown Ingest & Plain-Markdown Exit:**
  - `ingest` defaults to one document = one atomic fragment (`SplitHeadings=false`) and rejects remote URLs.
  - `materialize` writes read-only projections (`.md` or Obsidian folders with `[[wikilinks]]`, `#tags`, and redacted lock stubs) to a separate output directory. Plaintext **Locked Vault** output requires explicit local CLI `-unseal`.
- **Free Team Handoff, `Memory-Pack` Transfers & Multi-Device Sync (`$0`, No Wallet):**
  - **Scoped Handoff Keys (`KeyRing`):** Fragments seal under **both** an Access-Zone epoch key and a Domain epoch key (`SchemeGGM`). Issued **Handoff Keys** emit `O(log ΔE)` binary-tree seeds covering only `[MinEpoch, MaxEpoch]` for allowed `Public` / `Working Memory` domains (never `Locked Vault`), expire inclusively (`now <= ExpiresAt`), zeroize intermediate key buffers after use, and open fragments/Rules with zero master-key reference. Advancing to `MaxEpoch + 1` revokes future access without re-encrypting history.
  - **Signed `Memory-Pack` (`MemoryPacket`) Share & Adopt:** Cross-user `Public` transfers use strictly `nektar-memory-packet` JSON preserving immutable creator `Origin` + per-fragment signed `TransferHop` chains. `adopt` rejects `.receipt.json` (verify-only) and `Locked Vault` records, scans Markdown for prompt-injection poison, checks online origin freshness fail-closed (unless `--offline` is explicitly passed), and imports into `Tainted=true` quarantine.
  - **E2EE Device Sync (`nektar sync pair` / `join`):** Off until explicitly paired; relays end-to-end encrypted Rules, facts, and note summaries across owned machines (Hubs see ciphertext only); concurrent offline edits land on dedicated conflict branches rather than overwriting `main`.

## 3. Hard Invariants

- **I1 — Path-Independent Untrusted Write Gate & Pre-Index `[!LOCK]` Siphon:** Zero plaintext `> [!LOCK]` secrets ever land in **Working Memory**, search indexes, or Rules mirrors, and caller-chosen paths never bypass write governance.
  - Chokepoints: `nektar-memory/internal/service` (`App.Remember`), `nektar-memory/internal/mdsync` (`FormatLockedStub`).
  - Evidence: `TestArchNoPathBasedSecurityBypass`, `TestEvalPoisonReproducibleSuite`.
- **I2 — Default-On `<2 ms` Bounded Drift Freshness:** Every default recall checks workspace file freshness within `repoRoot` (`<= 2 MiB`/file) and never reports symbol forgiveness as a byte-exact hash match.
  - Chokepoints: `nektar-memory/internal/memindex` (`Index.EvaluateNoteFreshness`, `FormatDriftWarningBanner`).
  - Evidence: `TestMemoryFreshness_ThreeStageAntiFalsePositiveAndTiming`, `TestPerf01_LargeBrainScalingAndLatencyBudgets`.
- **I3 — 14-Day Slop Decay & Cryptographic Append-Only Supersession:** Unverified agent notes decay after 14 days while owner/grounded notes persist; supersession edges bind `TargetHDP` + `TargetLeaf` without rewriting prior fragments.
  - Chokepoints: `nektar-memory/internal/memindex` (`Index.ClassifyAndRecordNoteBasis`), `nektar-memory/internal/service` (`App.Supersede`, `App.ConfirmNote`).
  - Evidence: `TestUnverifiedAgentNoteDecaysWhileGroundedAndOwnerNotesPersist`, `TestCryptographicKnowledgeDAGAndSignedSuperseding`.
- **I4 — Atomic Local-Only Ingest & Redacted Read-Only Materialize:** Ingest refuses remote URLs and commits atomic fragments by default; materialize writes read-only projections with sealed stubs unless CLI `-unseal` is explicit.
  - Chokepoints: `nektar-memory/internal/ingest` (`Service.Run`), `nektar-memory/internal/materialize` (`ShatterDocumentAtomic`), `nektar-memory/internal/service` (`App.MaterializeSafe`).
  - Evidence: `TestIngest_MixedVault_1To1GitTree_SectionChunks_DockedAIPass2_AndIncrementalSupersedes`, `TestIngest_RemoteURLRejected`, `TestIngest_DryRunAndBlastLimitGuard`.
- **I5 — Keyless Dual-Axis (`Access Zone` × `Domain` × `Epoch`) Handoff Isolation:** External readers hold zero master-key reference, cannot decrypt outside `[MinEpoch, MaxEpoch]` or missing domains/zones, and never receive `Locked Vault` grants.
  - Chokepoints: `nektar-core/lattice` (`Manager.SealFragmentGGM`, `Manager.IssueKeyRing`, `OpenWithKeyRing`, `CoverGGMEpochInterval`), `nektar/internal/judge` (`Service.EvaluateLawBookWithKeyRing`).
  - Evidence: `TestGGMIntervalTreeEnforcesBothMinAndMaxEpochBounds`, `TestCLKAMathematicalKeyRingIsolationTierDomainAndEpoch`, `TestOpenWithKeyRingMixedCustodySkipsForeignAndFailsClosedOnSameCustodyTamper`, `TestArchMemengineKeylessPathNoMasterKey`.
- **I6 — Fail-Closed `MemoryPacket` Quarantine & Non-Destructive E2EE Device Sync:** `adopt` accepts only signed `Public` `MemoryPacket` transfers passing poison + freshness checks into `Tainted=true` quarantine, and device sync preserves offline conflicts on separate branches.
  - Chokepoints: `nektar-memory/internal/service` (`App.AdoptMemoryPacket`), `nektar/internal/judge` (`NewSyncWorker`).
  - Evidence: `TestAdoptMemoryPacketOnlyAndRejectsReceiptAndLegacy`, `TestSyncWorkerRealtimeCrossHubLawBookAndRevocation`, `TestSyncWorkerConflictDeduplication`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Symbol Forgiveness Over Strict Hash Rejection:** Unrelated edits above a function keep a note `FRESH` (`symbol_match_file_changed`) when all top-10 cited symbols remain, avoiding alert fatigue.
- **Binary Epoch Subtrees (`~4 KB`) Over Re-Encryption:** Offboarding a teammate advances the Space epoch in `O(1)` rather than re-encrypting 50,000 historical notes.
- **Inclusive Key Expiry (`now <= ExpiresAt`):** Matches single-use Secret Door grants, whereas marketplace offers expire exclusively (`ExpiresAt <= now`).
- **Owns:** Fragment CRUD, `[!LOCK]` siphon, drift/decay, Markdown `ingest`/`materialize`, `KeyRing` slices, `MemoryPacket` adopt/share, `SyncWorker`. **Must NOT touch:** `mangle-go` solver internals (`04`), wallet signing (`05`), or `Locked Vault` external grants.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Plaintext secret accidentally saved without `> [!LOCK]` | `nektar status` / `hygiene(action="list_undo")` | Run `nektar undo` within the 5-minute grace window (or `hygiene(action="forget")`) and rotate exposed credential. |
| Teammate Handoff Key returns `UNPROVABLE` on expected notes | `handoff(action="simulate_view")` | Re-issue Handoff Key covering the target `Domain`, `Working Memory` zone, and `[MinEpoch..MaxEpoch]` window; advance epoch to revoke old keys. |
