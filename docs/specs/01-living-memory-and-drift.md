---
subsystem: nektar-memory/internal/{service,memindex} + nektar-core/memrepo
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 1: Shared Brain & Drift Check — Intent & 3am Spec Card

## User Story (Why You'd Care)

- **Who:** You run a 24/7 assistant plus daytime coding agents, each with its own `MEMORY.md`.
- **Pain:** Agent B rediscovers what Agent A learned yesterday — or trusts a note that went stale when the code changed.
- **Outcome:** One encrypted **Shared Brain** for every agent; `[!LOCK]` secrets go straight to the **Locked Vault**, and every recalled note gets a `<2 ms` drift check against your live files.

## Goal (Plain-English Why)

Capture institutional and operational memory as encrypted, reversible Git-DAG fragments that isolate inline secrets (`[!LOCK]`) before indexing and verify recalled notes against the live workspace in `<2 ms` so stale knowledge never misleads teammates or future agents.

## Hard Invariants (Must Never Break)

- **I1 — Write-Time Boundary & Untrusted-Channel Gate:** `App.Remember` (`nektar-memory/internal/service/app.go:408`) runs `enforceUntrustedChannelShield` (`judge_autosync.go:92`), `checkAndNormalizeBrainWrite` (`brain_provenance.go:172`), `checkPathlessWriteGovernance` (`memory_verify.go:34`), and default-armed `Judge.CheckPolicyGate` (`app.go:432`) — armed on autostart by `startMemoryCompanionAuto` (`cmd/nektar/companion_autostart.go:20`) — rejecting untrusted `web`/`telegram`/`discord`/`cron`/`import` writes to `soul/*`/`AGENTS.md`, prompt-injection overrides, stale `handoff_seq`, or forged `@OWNER` provenance.
- **I2 — Locked Vault `[!LOCK]` Secret Isolation:** `siphonInlineLocksOnRemember` (`nektar-memory/internal/service/remember_lock_siphon.go:91`) extracts every `> [!LOCK]` / `[LOCK]` span, commits it separately in the **Locked Vault** (wire tier `80`, `len(Ciphertext) > 0` verified), and replaces it in the **Working Memory** note (wire tier `25`) with a `{{NEKTAR_LOCK:...}}` token — zero plaintext secrets rest in **Working Memory** or enter SQLite FTS5.
- **I3 — Lossless Invertible Revisions:** Every revision commits a byte-exact `DeltaPatch` (`Equal` / `Delete` / `Insert` + `OldSHA256` + `NewSHA256` in `nektar-core/memrepo/delta.go:75`), forming an exact bijection for forward/backward audit replay.
- **I4 — Bounded `<2 ms` Zero-Config Recall Freshness:** `EvaluateNoteFreshness` (`nektar-memory/internal/memindex/freshness.go:332`) caps inspected workspace files at `2 MiB` (`maxFreshnessFileLen`), prevents path traversal outside `repoRoot`, auto-binds `repoRoot` (`codegraph.go:281`) even on default `"personal"` pure-MCP writes, and reports explicit `FreshnessBasis` (`exact_file_hash` vs `symbol_match_file_changed`) so symbol forgiveness never masquerades as a byte-exact file match.
- **I5 — Automatic Glass-Wall Bridge (`Remember` → `LawBook`):** `autoSyncRememberedNoteToJudge` (`nektar-memory/internal/service/judge_autosync.go:137`) automatically mirrors `Public` (`0`) and `Working Memory` (`25`) provenance atoms and `::FACT`/`::RULE`/`::BOUNDARY` declarations into `nektar` while **never** transmitting `Locked Vault` (`80`) notes.
- **I6 — Anti-Garbage-Permanence Epistemic Decay & Append-Only Supersession (`arXiv:2507.08844v1` §3.2):** `ClassifyAndRecordNoteBasis` (`nektar-memory/internal/memindex/epistemic.go:63`) classifies every note into `grounded` (live workspace file hash or receipt token), `owner_asserted` (CLI/owner/`soul/*` or `ConfirmNote`), or `agent_unverified`. Uncorroborated `agent_unverified` claims decay after `DefaultUnverifiedAgentNoteTTL` (`14 days`) to `FreshnessUnverifiedAged` (`freshness.go:30`), suppressing silent auto-injection under `ExcludeStale` and hook prefetch (`hooks/runner.go:151`), while `App.Supersede` (`nektar-memory/internal/service/epistemic.go:24`) commits AORG `RefinementSupersedes` replacements/refutations that evict `oldSeq` from active recall without mutating historical audit commits (`TestUnverifiedAgentNoteDecaysWhileGroundedAndOwnerNotesPersist`).

## Silent Trade-Offs & Open Product Forks

- **Symbol-Name Forgiveness (`freshness.go:360-363`):** If a cited file's SHA-256 changed while all top-10 cited symbol names (`checkSymbols`) still appear in the file, Nektar classifies the memory as `FRESH` rather than `DRIFTED` to avoid false-positive noise on unrelated edits. *(Open option: add a strict `modified-file` warning tier for high-value commercial memory.)*
- **Default-On Recall Drift Flags (`memory_verify.go:116`):** `applyRecallFreshnessPolicy` runs `<2 ms` drift annotation **by default** (`!opts.SkipDriftCheck || opts.AnnotateDrift`) across MCP `recall`, CLI `recall`, and HTTP `/v1/recall`; callers must pass `SkipDriftCheck: true` to opt out.

## Supporting Feature: Device Sync (Opt-In)

- **What:** Syncs your Law Book rules, facts, and 200-rune note-summary provenance atoms across your own machines (`nektar sync pair` prints a `nektarsync1...` token; `nektar sync join <token>` on the second machine at `cmd/nektar/sync_cmd.go:320`; full raw Markdown Space sync uses `nektar-memory remote-install` / `git push nektar main`).
- **How:** `SyncWorker` pushes end-to-end encrypted envelopes through the same Hubs used for Timestamping, woken by scoped SSE (`internal/judge/sync_worker.go:72`); concurrent offline edits land on a separate conflict branch instead of overwriting.
- **Boundary:** Off until paired; costs 0 sats; Hubs only ever see ciphertext.

## Execution Spine

1. **Save Entry:** `App.Remember` (`nektar-memory/internal/service/app.go:408`) resolves clearance level and validates `soul.md` boundaries (+ `Judge.CheckPolicyGate` on `:18420`, default-armed under `nektar` and optional when running `nektar-memory` standalone).
2. **Secret Siphon:** `siphonInlineLocksOnRemember` (`remember_lock_siphon.go:91`) moves secrets into the **Locked Vault** and rewrites **Working Memory** placeholders.
3. **Fragment + Anchor Commit:** `Engine.Remember` embeds any cached BSV chain tip (`NotBeforeHeight` / `NotBeforeBlockHash`) into signed `Provenance` as a zero-latency cryptographic lower time bound and persists ciphertext + Git-DAG delta (`memrepo/delta.go:75`); `AfterRemember` (`app.go:152`) populates FTS5 and `memory_code_anchors` (normalized `\n` file SHA-256 + symbols).
4. **Recall & Drift Check:** `App.Recall` (`app.go:288`) runs FTS5 `<1 ms` candidate lookup, decrypts matching fragments, and runs `EvaluateNoteFreshness` (`freshness.go:332`) to label/filter `STALE` or `DRIFTED` notes.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Secret appeared in search or export | `remember_lock_siphon.go:16` (`mayContainInlineLockMarkup`) & `stored.Level` check at `:70` | Use `nektar undo` within 5m grace window or retract sequence; verify `> [!LOCK]` syntax |
| Edited code not flagged as drifted | `freshness.go:361` (symbol still present) or caller explicitly set `SkipDriftCheck: true` (`memory_verify.go:116`) | Omit `SkipDriftCheck` on caller or tighten symbol-only `FRESH` rule |
