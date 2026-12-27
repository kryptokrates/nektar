---
subsystem: nektar-memory/internal/{service,memindex,extract,ingest,materialize,fraglaw} + nektar-core/{memrepo,memengine,lattice} + nektar/internal/judge
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-27
---

# Epistemic Memory Decisions, Vault, Contextual Drift, Fragment Licensing & Sync

*Behavioral contract (`arXiv:2506.13246v1` §§6–8, 15, 17, 19) for deciding what to keep, retire, recall, export, license, and sync across sessions (`#5 → #500`) and customers. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Replace passive chat-summary storage with an append-only **`Fragment` (`space#seq`)** DAG that promotes verified work and `::EXCLUDE` cards, isolates `> [!LOCK]` secrets in **Vault**, retires stale notes in `<2 ms` without erasure, and monetizes subgraphs via addressed **`MemoryPacket`s** and epoch **`KeyRing`s**.

## 2. Behavioral Contracts

- **Three-Layer Keep Gate & `::EXCLUDE` Dead-Ends (`§§8, 15`):**
  - Tool steps classify into `LayerFlightRecorder` (`1`, ephemeral steps excluded from recall), `LayerWorkingSummary` (`2`, 14d state + `DiscardedAttempts`), and `LayerVerifiedLibrary` (`3`, durable fragments).
  - `ShouldAutoPromoteTrajectory` promotes on `Stop`/`PreCompact` only when `file_edit` is followed by non-empty `verify_pass` (blocking post-test edits and empty runs, queuing in the 5m `undo` window). Failed attempts commit signed `::EXCLUDE` cards (`SaveRuledOut` / `PromoteSessionDeadEnd`, optionally enforced in `nektar gate`) so Session #500 skips Session #5's mistakes.
- **Write Boundary & `[!LOCK]` Secret Siphon (`§7`):**
  - Untrusted origins (`web`, `telegram`, `discord`, `cron`, `import`) cannot write `soul/*` or `AGENTS.md`, inject overrides, replay `handoff_seq`, or forge `@OWNER`. Writes pass the armed **Rules** gate fail-closed.
  - Inline `> [!LOCK]` / `[LOCK]` spans extract to **Vault** as `{{NEKTAR_LOCK:...}}` stubs **before** indexing. Revisions commit invertible delta patches (`OldSHA256` ↔ `NewSHA256`) and mirror `Public`/`Context` declarations (`::FACT`, `::RULE`, `::BOUNDARY`) to **Rules** — **Vault** never crosses.
- **Zero-Config `<2 ms` Contextual Drift & Non-Destructive Retirement (`§§8, 12, 15`):**
  - Recall checks file freshness by default (`SkipDriftCheck=false`, `<= 2 MiB`/file within `repoRoot`), reporting `exact_file_hash` vs `symbol_match_file_changed` (`FRESH` if cited symbols survive, `DRIFTED` if symbols vanish, `STALE` if file deleted).
  - Notes carry one signed MECE epistemic modality (`Provenance.Modality = epistemic:<stratum>`, resolved by `epistemic.Resolve`): **`Primary`** (`"primary"`, local `owner_asserted` / atomic `ingest` / `authority_fragments`), **`Verified`** (`"verified"`, `grounded` code/proof citations, `ruled_out`, trajectory `work_proof`, or foreign `Tainted=true` `MemoryPacket` imports), and **`Unverified`** (`"agent"`, 14-day TTL `agent_unverified`). Non-owner AI clients fail closed when attempting to supersede, refute, forget, or Git-path-shadow `Primary` fragments (`EnforcePrimarySourceMutationGuard`, `enforcePrimaryPathShadowGuard`), linking marginalia via `Refines` (`derived_from`) instead; only local `Primary` fragments auto-compile executable **Rules**.
  - `recall(mode="exhaustive")` pins a canonical active-set `setDigest`, enumerates 100% of fragments via byte-budgeted cursors or `"k/K"` subagent partitions without Top-K omission, exposes `unmatchedRefs` on lexical pre-screens, and logs `read_exhaustive` HDP witnesses verified by `groundedAnswer(sweepScope)` into `nektarr1.*` (`SweepCoverageProof`).
- **One-Way Markdown Ingest & Exit:**
  - `ingest` stores one atomic fragment per file (`SplitHeadings=false`) and rejects URLs. `materialize` writes read-only Markdown/Obsidian folders (`[[wikilinks]]`, `#tags`, redacted stubs) to a separate path; plaintext **Vault** requires CLI `-unseal`.
- **Dual `arXiv:2506.13246v1` Fragment Monetization, `#5 → #500` Lineage & Sync (`§§6–7, 17, 19`):**
  - **Addressed `MemoryPacket`s (`nektar-memory-packet`):** `Share` blocks unresolved dead-ends unless `-allow-draft` (`ErrShareDiscardedDeadEnd`), redacts **Vault** segments (`RedactMemoryPacketAboveZone`), and stamps immutable `Origin` (`OriginLeaf`, `OriginHDP`, Metanet parent signature) + signed `TransferHop` (`RecipientPubHex`, `PrevPacketHash`, blinded `PaymentCommitment = sha256:<64-hex>`). `ForwardMemoryPacket` preserves upstream `Origin` and hop chains across multi-author resales. `AdoptMemoryPacket` is fail-closed against wrong recipients, `.receipt.json` (`ErrAdoptReceiptVerifyOnly`), legacy formats, **Vault** records, prompt injection (`ErrMemoryPacketPoisonBlocked`), or resurrected `SUPERSEDED`/`RETRACTED` fragments (`ErrAdoptOutdated` + DFA anti-resurrection), importing as `Tainted=true`.
  - **Epoch `KeyRing` Subscriptions (`SchemeGGM`):** ECDH + depth-64 GGM covers (`O(log ΔE)`, `~4 KB`, active-epoch leaf memoization zeroed on `RotateEpoch`) bind `CounterpartyPub` to `(Access Level × Domain × [MinEpoch, MaxEpoch])` (`Public`/`Context` only, `now <= ExpiresAt`), running keyless; `krtransport` binds sealed envelopes to issuer and recipient; `rotate_epoch` cuts off `Epoch > MaxEpoch` in `O(1)` without re-encrypting history.
  - **E2EE Device Sync (`nektar sync pair`/`join`):** Off until paired; syncs ciphertext via Hubs, reconciles quiet-flow `HeadSeq` cursor resets, quarantines 5-strike poison frames, and isolates offline conflicts onto branches.

## 3. Hard Invariants

- **I1 — Path-Independent Write Gate & Pre-Index `[!LOCK]` Siphon:** Plaintext `> [!LOCK]` spans never reach **Context**, indexes, or Rules mirrors; caller paths never bypass governance.
  - Chokepoints: `nektar-memory/internal/service` (`App.Remember`), `nektar-memory/internal/mdsync` (`FormatLockedStub`).
  - Evidence: `TestArchNoPathBasedSecurityBypass`, `TestPathCannotBypassGovernanceOrDoors`, `TestEvalPoisonReproducibleSuite`.
- **I2 — Default-On `<2 ms` Bounded Drift Freshness:** Recall checks workspace freshness (`repoRoot`, `<= 2 MiB`/file) and distinguishes symbol forgiveness from exact-hash parity.
  - Chokepoints: `nektar-memory/internal/memindex` (`Index.EvaluateNoteFreshness`, `FormatDriftWarningBanner`).
  - Evidence: `TestMemoryFreshness_ThreeStageAntiFalsePositiveAndTiming`, `TestPerf01_LargeBrainScalingAndLatencyBudgets`.
- **I3 — Signed Epistemic Stratification, Immutable Primary Sources & 14-Day Decay:** Post-test unverified edits never auto-promote; non-owner agents cannot supersede, delete, or path-shadow `Primary` fragments or auto-sync **Rules**; `nektar sync` preserves signed `Provenance.Modality` while foreign `MemoryPacket` adopts cap at `Verified`; `mode="exhaustive"` + `sweepScope` fail closed on partial reads or cross-stratum citations; `Unverified` agent notes expire at 14 days while `Verified` and `Primary` notes persist.
  - Chokepoints: `nektar-core/epistemic` (`Resolve`, `EpistemicModality`), `nektar-memory/internal/extract` (`ClassifyToolStep`, `ShouldAutoPromoteTrajectory`), `nektar-memory/internal/memindex` (`Index.ClassifyAndRecordNoteBasis`), `nektar-memory/internal/service` (`App.EnforcePrimarySourceMutationGuard`, `App.RecallExhaustive`, `App.VerifySweepCoverage`, `App.SaveRuledOut`, `App.Supersede`).
  - Evidence: `TestResolveEpistemic_CanonicalArXiv250613246Mapping`, `TestThreeLayerFlightRecorderAndLibraryRules`, `TestTrajectoryVerify_BlocksPostTestUnverifiedEditAndEmptyTests`, `TestUnverifiedAgentNoteDecaysWhileGroundedAndOwnerNotesPersist`, `TestEpistemicStrata_IngestPrimaryVsAgentNotesAndSupersedeGuard`, `TestUnifiedEpistemicSpine_SyncAdoptPathGuardAndJudgeGate`, `TestExhaustiveRecall_100ContractsZeroOmissionCursorAndPartitions`, `TestGroundedAnswer_SweepScopeRejectsPartialReadAndAgentCitation`.
- **I4 — Atomic Local Ingest & Redacted Materialize:** `ingest` blocks remote URLs and defaults atomic; `materialize` emits read-only redacted outputs unless CLI `-unseal` is passed.
  - Chokepoints: `nektar-memory/internal/ingest` (`Service.Run`), `nektar-memory/internal/materialize` (`ShatterDocumentAtomic`), `nektar-memory/internal/service` (`App.MaterializeSafe`).
  - Evidence: `TestIngest_RemoteURLRejected`, `TestIngest_DryRunAndBlastLimitGuard`.
- **I5 — Keyless Dual-Axis (`Access Level × Domain × Epoch`) `KeyRing` Licensing:** External `KeyRing`s hold zero master-key access, fail-closed outside `[MinEpoch, MaxEpoch]` or ungranted scopes, and never unlock **Vault**.
  - Chokepoints: `nektar-core/lattice` (`Manager.SealFragmentGGM`, `Manager.IssueKeyRing`, `OpenWithKeyRing`, `CoverGGMEpochInterval`), `nektar/internal/judge` (`Service.EvaluateLawBookWithKeyRing`).
  - Evidence: `TestGGMIntervalTreeEnforcesBothMinAndMaxEpochBounds`, `TestCLKAMathematicalKeyRingIsolationTierDomainAndEpoch`, `TestArchMemengineKeylessPathNoMasterKey`.
- **I6 — Fail-Closed `MemoryPacket` Attribution, Anti-Resurrection & Quarantine:** Addressed packets reject wrong recipients, `Vault` bytes, `.receipt.json`, and superseded fragments, preserving multi-hop `Origin` + `PaymentCommitment` chains in `Tainted=true` quarantine.
  - Chokepoints: `nektar-core/memrepo` (`PopulatePacketOriginsAndHops`, `ValidateForeignPacketSafety`, `RedactMemoryPacketAboveZone`), `nektar-core/memengine` (`Service.ExportMemoryPacket`, `Service.ForwardMemoryPacket`, `Service.ImportMemoryPacket`), `nektar-memory/internal/service` (`App.Share`, `App.AdoptMemoryPacket`), `nektar/internal/judge` (`NewSyncWorker`).
  - Evidence: `TestMemoryPacketMultiHopMixedAuthorAndTamperProofOrigin`, `TestPatentItem2SubFragmentLockRedactionInMemoryPacket`, `TestPatentItem6CompiledDFAAntiResurrectionInMemoryPacket`, `TestAdoptMemoryPacketOnlyAndRejectsReceiptAndLegacy`, `TestSyncWorkerConflictDeduplication`, `TestSyncPoisonFrameQuarantineAfter5StrikesAndQuietFlowCursorRewind`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Symbol Forgiveness Over Brittle Hashes:** Keeping `FRESH` (`symbol_match_file_changed`) when top-10 cited symbols survive avoids alert fatigue.
- **GGM Subtrees (`~4 KB`) Over Re-Encryption:** Epoch rotation revokes licensees in `O(1)` without re-encrypting history.
- **Inclusive Key Expiry (`now <= ExpiresAt`):** Matches single-use Door grants deterministically.
- **Owns:** 3-layer keep gate, `::EXCLUDE` cards, Fragments, `[!LOCK]` Vault, drift/decay, `ingest`/`materialize`, `KeyRing` & `MemoryPacket` licensing, `SyncWorker`. **Must NOT touch:** `mangle-go` (`04`), custody (`05`), or **Vault** grants.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Secret saved without `> [!LOCK]` | `nektar status` / `hygiene(action="list_undo")` | Run `nektar undo` within 5 minutes (or `hygiene(action="forget")`) and rotate leaked key. |
| Licensee `KeyRing` or `MemoryPacket` fails closed | `handoff(action="simulate_view")` / `nektar verify` | Match `RecipientPubHex` or re-issue `KeyRing` covering target `Domain`, `Zone`, and `[MinEpoch..MaxEpoch]`. |
