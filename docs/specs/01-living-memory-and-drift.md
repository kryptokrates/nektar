---
subsystem: nektar-memory/internal/{service,memindex} + nektar-core/memrepo
status: calibrated
owner: founder
updated: 2026-12-25
---

# Pillar 1: Memory & Drift Check — Intent & 3am Spec Card

*Product terms (Memory, Access Zones, Space, Drift check, Rules): `00` §8 glossary.*

## User Story (Why You'd Care)

- **Who:** You run a 24/7 assistant plus daytime coding agents, each with its own `MEMORY.md`.
- **Pain:** Agent B rediscovers what Agent A learned yesterday — or trusts a note that went stale when the code changed.
- **Outcome:** One encrypted **Memory** for every agent; `[!LOCK]` secrets go straight to the **Locked Vault**, and every recalled note gets a `<2 ms` drift check against your live files.

## Goal (Plain-English Why)

Capture institutional and operational memory as encrypted, reversible Git-DAG fragments that isolate inline secrets (`[!LOCK]`) before indexing and verify recalled notes against the live workspace in `<2 ms` so stale knowledge never misleads teammates or future agents.

## Hard Invariants (Must Never Break)

- **I1 — Write-Time Boundary & Untrusted-Channel Gate:** Untrusted `web`/`telegram`/`discord`/`cron`/`import` writes can never touch `soul/*`/`AGENTS.md`, inject prompt-override text, replay stale `handoff_seq` (monotonic write counter), or forge `@OWNER` provenance.
  - Mechanism: `App.Remember` (`nektar-memory/internal/service/app.go:448`) runs `enforceUntrustedChannelShield` (`judge_autosync.go:92`), `checkAndNormalizeBrainWrite` (`brain_provenance.go:172`), `checkPathlessWriteGovernance` (`memory_verify.go:27`), and default-armed `Judge.CheckPolicyGate` (`app.go:462`) — armed on autostart by `startMemoryCompanionAuto` (`cmd/nektar/companion_autostart.go:20`).
- **I2 — Locked Vault `[!LOCK]` Secret Isolation:** Every `> [!LOCK]` / `[LOCK]` span is extracted before indexing and committed separately; zero plaintext secrets rest in **Working Memory** or SQLite FTS5.
  - Mechanism: `siphonInlineLocksOnRemember` (`nektar-memory/internal/service/remember_lock_siphon.go:91`) commits spans at **Locked Vault** wire tier `80` (`len(Ciphertext) > 0` verified) and rewrites the **Working Memory** note (tier `25`) with `{{NEKTAR_LOCK:...}}` tokens.
- **I3 — Lossless Invertible Revisions:** Every revision commits a byte-exact patch — an exact bijection for forward/backward audit replay.
  - Mechanism: `DeltaPatch` (`Equal`/`Delete`/`Insert` + `OldSHA256`/`NewSHA256`, `nektar-core/memrepo/delta.go:75`).
- **I4 — Bounded `<2 ms` Zero-Config Recall Freshness:** Recalled notes are checked against live files under a hard size cap, and symbol forgiveness never reports a byte-exact match.
  - Mechanism: `EvaluateNoteFreshness` (`nektar-memory/internal/memindex/freshness.go:332`) caps files at `2 MiB` (`maxFreshnessFileLen`), blocks path traversal outside `repoRoot`, auto-binds `repoRoot` (`codegraph.go:281`) even on default `"personal"` pure-MCP writes, and reports explicit `FreshnessBasis` (`exact_file_hash` vs `symbol_match_file_changed`).
- **I5 — Automatic Glass-Wall Bridge (`Remember` → `LawBook`):** `Public` and `Working Memory` notes mirror into `nektar` automatically; **Locked Vault** notes are never transmitted.
  - Mechanism: `autoSyncRememberedNoteToJudge` (`nektar-memory/internal/service/judge_autosync.go:173`) mirrors provenance atoms + `::FACT`/`::RULE`/`::BOUNDARY` declarations (typed rule atoms) for zones `0`/`25` only.
- **I6 — Anti-Garbage-Permanence Epistemic Decay & Append-Only Supersession (`arXiv:2507.08844v1` §3.2):** Uncorroborated `agent_unverified` notes decay out of recall after `14 days`; supersessions evict old notes without mutating audit history.
  - Mechanism: `ClassifyAndRecordNoteBasis` (`nektar-memory/internal/memindex/epistemic.go:63`) tags each note `grounded` (live file hash/receipt), `owner_asserted` (CLI/`soul/*`/`ConfirmNote`), or `agent_unverified`; `DefaultUnverifiedAgentNoteTTL` ages the last to `FreshnessUnverifiedAged` (`freshness.go:30`), suppressed under `ExcludeStale` and hook prefetch (`hooks/runner.go:151`); `App.Supersede` (`nektar-memory/internal/service/epistemic.go:24`) commits AORG `RefinementSupersedes` (append-only replacement edge), evicting `oldSeq` from active recall.
  - Evidence: `TestUnverifiedAgentNoteDecaysWhileGroundedAndOwnerNotesPersist`.
- **I7 — Atomic Fragment Default & Cryptographic Supersession/Corroboration Edges:** Ingest defaults to one document = one immutable atomic fragment, revision edges pin both `TargetHDP` and `TargetLeaf`, and locked stubs carry up to 16-hex `eh:` digests.
  - Mechanism: `ingest.Request.SplitHeadings` defaults to `false` (`nektar-memory/internal/ingest/service.go:60`), routing single-slot documents through `ShatterDocumentAtomic` (`nektar-memory/internal/materialize/shatter.go:169`; call at `shatter_commit.go:123`, single-fragment commit guard at `shatter_commit.go:304`, `commit.go:112,178`); `Supersede` (`internal/service/epistemic.go:47`), `ConfirmNote` (`epistemic.go:82`), `AttachAutoSupersessionEdges` (`internal/spacesync/hygiene.go:88`, edge fields `:153-154`), and `buildSupersedesEdges` (`internal/ingest/commit.go:511`) populate both `TargetHDP` and `TargetLeaf`; `FormatLockedStub` (`internal/mdsync/siphon_render.go:221`) emits up to 16-hex `eh:`, matching `formatLockedStub` (`nektar-obsidian/src/parsers.ts:33`).
- **I8 — Fragment-Canonical Recall, Rebind & Read-Only Explorer:** Recall never collapses distinct immutable fragments sharing identical content hashes, imports remap `DerivedFromIDs` cleanly, and inline-lock navigation preserves Bell–LaPadula elevation.
  - Mechanism: `memory_recall.go:513` preserves every distinct non-forgotten, non-trace fragment on active branch ancestry (`ancestrySeqs`) without collapsing shared `BlobHash` or `ContentSHA256`; `RebindDerivedFromIDs` (`nektar-core/memrepo/capsule_rebind.go:10`) remaps origin-scoped IDs across repos; `populateFragmentExplorer` (`nektar-memory/internal/fraglaw/explorer.go:257`) walks multi-parent lineage/backlinks (`resolveFragTarget`, `internal/memindex/graph_targets.go:8`) and derives `inline_lock` links from `{{NEKTAR_LOCK:...}}` tokens (`reExploreLockToken`, `explorer.go:16`) without weakening Bell–LaPadula monotonicity, served via `GET /v1/spaces/{space}/fragments/{seq}/lineage` and `/explore` (`internal/server/ux_http.go:26-27`) and CLI `cmd/nektar-memory/explore_cmd.go:46`.

## Silent Trade-Offs & Open Product Forks

- **Symbol-Name Forgiveness (`freshness.go:360-363`):** If a cited file's SHA-256 changed while all top-10 cited symbol names (`checkSymbols`) still appear in the file, the memory is `FRESH` rather than `DRIFTED` — avoiding false-positive noise on unrelated edits. *(Open option: add a strict `modified-file` warning tier for high-value commercial memory.)*
- **Default-On Recall Drift Flags (`memory_verify.go:116`):** `applyRecallFreshnessPolicy` runs `<2 ms` drift annotation **by default** (`!opts.SkipDriftCheck || opts.AnnotateDrift`) across MCP `recall`, CLI `recall`, and HTTP `/v1/recall`; callers must pass `SkipDriftCheck: true` to opt out.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** `Remember`/`Recall` write-read path, secret siphon, drift checks, basis decay.
- **Must NOT touch:** Rule evaluation (`nektar` `:18420`, card `02`) or raw key custody.
- **At the wall:** Rules-engine or custody edits → stop and escalate; never widen this card.

## Supporting Feature: Device Sync (Opt-In)

- **What:** Syncs Rules, facts, and 200-rune note summaries across your own machines — `nektar sync pair` prints a `nektarsync1...` token, `nektar sync join <token>` joins from the second machine (`cmd/nektar/sync_cmd.go:320`); raw Markdown Space sync via `nektar-memory remote-install` / `git push nektar main`.
- **How:** `SyncWorker` pushes end-to-end encrypted envelopes through the Timestamping Hubs, woken by scoped SSE (`internal/judge/sync_worker.go:72`); concurrent offline edits land on a separate conflict branch instead of overwriting.
- **Boundary:** Off until paired; costs 0 sats; Hubs only ever see ciphertext.

## Execution Spine

1. **Save Entry:** `App.Remember` (`nektar-memory/internal/service/app.go:448`) resolves clearance level and validates `soul.md` boundaries (+ `Judge.CheckPolicyGate` on `:18420`, default-armed under `nektar` and optional when running `nektar-memory` standalone).
2. **Secret Siphon:** `siphonInlineLocksOnRemember` (`remember_lock_siphon.go:91`) moves secrets into the **Locked Vault** and rewrites **Working Memory** placeholders.
3. **Fragment + Anchor Commit:** `Engine.Remember` embeds the cached BSV chain tip (`NotBeforeHeight` / `NotBeforeBlockHash`) into signed `Provenance` as a zero-latency cryptographic lower time bound and persists ciphertext + Git-DAG delta (`memrepo/delta.go:75`); `AfterRemember` (`app.go:152`) populates FTS5 and `memory_code_anchors` (normalized `\n` file SHA-256 + symbols).
4. **Recall & Drift Check:** `App.Recall` (`app.go:288`) runs FTS5 `<1 ms` candidate lookup, decrypts matching fragments, and runs `EvaluateNoteFreshness` (`freshness.go:332`) to label/filter `STALE` or `DRIFTED` notes.

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Secret appeared in search or export|`remember_lock_siphon.go:16` (`mayContainInlineLockMarkup`) & `stored.Level` check at `:70`|Use `nektar undo` within 5m grace window or retract sequence; verify `> [!LOCK]` syntax|
|Edited code not flagged as drifted|`freshness.go:361` (symbol still present) or caller explicitly set `SkipDriftCheck: true` (`memory_verify.go:116`)|Omit `SkipDriftCheck` on caller or tighten symbol-only `FRESH` rule|
