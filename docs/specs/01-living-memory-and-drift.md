---
subsystem: nektar-memory/internal/{service,memindex} + nektar-core/memrepo
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 1: Living, Drift-Checked Memory — Intent & 3am Spec Card

## Goal (Plain-English Why)

Capture institutional and operational memory as encrypted, reversible Git-DAG fragments that isolate inline secrets (`[!LOCK]`) before indexing and verify recalled notes against the live workspace in `<2 ms` so stale knowledge never misleads successors, teammates, or buyers.

## Hard Invariants (Must Never Break)

- **I1 — Write-Time Boundary Gate:** `App.Remember` (`nektar-memory/internal/service/app.go:407`, `brain_provenance.go:172`, `checkPathlessWriteGovernance` in `memory_verify.go:34`) — reached by MCP/HTTP/CLI, `ImportSource` (`app.go:777`), and `InProcessBackend.RememberNote` hooks — rejects any write that violates `soul/soul.md` `::BOUNDARY` rules, replays a stale `handoff_seq`, or forges `@OWNER` provenance.
- **I2 — Locked Vault `[!LOCK]` Secret Isolation:** `siphonInlineLocksOnRemember` (`nektar-memory/internal/service/remember_lock_siphon.go:91`) extracts every `> [!LOCK]` / `[LOCK]` span, commits it separately in the **Locked Vault** (wire tier `80`, `len(Ciphertext) > 0` verified), and replaces it in the **Working Memory** note (wire tier `25`) with a `{{NEKTAR_LOCK:...}}` token — zero plaintext secrets rest in **Working Memory** or enter SQLite FTS5.
- **I3 — Lossless Invertible Revisions:** Every revision commits a byte-exact `DeltaPatch` (`Equal` / `Delete` / `Insert` + `OldSHA256` + `NewSHA256` in `nektar-core/memrepo/delta.go:75`), forming an exact bijection for forward/backward audit replay.
- **I4 — Bounded `<2 ms` Recall Freshness:** `EvaluateNoteFreshness` (`nektar-memory/internal/memindex/freshness.go:301`) caps inspected workspace files at `2 MiB` (`maxFreshnessFileLen`) and prevents path traversal outside `repoRoot` (`safeResolveRepoFile`).

## Silent Trade-Offs & Open Product Forks

- **Symbol-Name Forgiveness (`freshness.go:329-332`):** If a cited file's SHA-256 changed while all top-10 cited symbol names (`checkSymbols`) still appear in the file, Nektar classifies the memory as `FRESH` rather than `DRIFTED` to avoid false-positive noise on unrelated edits. *(Open option: add a strict `modified-file` warning tier for high-value commercial memory.)*
- **Default-On Recall Drift Flags (`memory_verify.go:116`):** `applyRecallFreshnessPolicy` runs `<2 ms` drift annotation **by default** (`!opts.SkipDriftCheck || opts.AnnotateDrift`) across MCP `recall`, CLI `recall`, and HTTP `/v1/recall`; callers must pass `SkipDriftCheck: true` to opt out.

## Execution Spine

1. **Save Entry:** `App.Remember` (`nektar-memory/internal/service/app.go:399`) resolves clearance level and validates `soul.md` boundaries (+ optional `Judge.CheckPolicyGate` on `:18420`).
2. **Secret Siphon:** `siphonInlineLocksOnRemember` (`remember_lock_siphon.go:91`) moves secrets into the **Locked Vault** and rewrites **Working Memory** placeholders.
3. **Fragment + Anchor Commit:** `Engine.Remember` persists ciphertext + Git-DAG delta (`memrepo/delta.go:75`); `AfterRemember` (`app.go:152`) populates FTS5 and `memory_code_anchors` (normalized `\n` file SHA-256 + symbols).
4. **Recall & Drift Check:** `App.Recall` (`app.go:288`) runs FTS5 `<1 ms` candidate lookup, decrypts matching fragments, and runs `EvaluateNoteFreshness` (`freshness.go:301`) to label/filter `STALE` or `DRIFTED` notes.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Secret appeared in search or export | `remember_lock_siphon.go:16` (`mayContainInlineLockMarkup`) & `stored.Level` check at `:70` | Use `nektar undo` within 5m grace window or retract sequence; verify `> [!LOCK]` syntax |
| Edited code not flagged as drifted | `freshness.go:330` (symbol still present) or caller explicitly set `SkipDriftCheck: true` (`memory_verify.go:116`) | Omit `SkipDriftCheck` on caller or tighten symbol-only `FRESH` rule |
