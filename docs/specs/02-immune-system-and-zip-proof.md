---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack} + internal/judge/{lawbook,lawbook_export}
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 2: Agent Immune System & Buyer `.zip` Proofs — Intent & 3am Spec Card

## Goal (Plain-English Why)

Act as the deterministic **Immune System** outside the LLM so untrusted webpages, Telegram/Discord DMs, overnight `Hermes` crons, and imported Brain-Packs can never poison `soul.md` / `MEMORY.md`, introduce logical contradictions, or leak **Locked Vault** secrets — and let any recipient verify exported `.zip` Brain-Packs 100% offline.

## Hard Invariants (Must Never Break)

- **I1 — Structured Facts Only (Zero Prose Slop):** `validateLawBookFactInputs` (`internal/judge/lawbook.go:245`) rejects raw unstructured prose; executable memory claims must be typed ground Mangle atoms or canonical `::FACT` / `::BOUNDARY` declarations (human notes stay in non-executable `Annotation`).
- **I2 — Base-Zone Prohibition Lock:** `ValidateLatticeMonotonicity` (`internal/judge/lawbook.go:249`) anchors hard bans (`forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`) in the base **`Public`** zone (`0`) so **`Working Memory`** (`25`) or **`Locked Vault`** (`80`) rules can never override a base prohibition.
- **I3 — Atomic Contradiction Rejection:** `commitLawBookUnderLock` (`lawbook.go:299`) and `RebuildLawBookIndex` (`lawbook_export.go:24`) run `reasoning.CheckOntologyConsistency` (`lawbook_write_cache.go:344`, `lawbook_export.go:54`) inside the shard lock + SQLite transaction; any conflict or deontic violation aborts the write cleanly.
- **I4 — Single-Engine Offline Replay:** `VerifyLawBookZip` (`internal/verifycore/lawbook_zip_verify.go:85`) runs the identical `mangle-go` engine across CLI, server, and browser `verifycore.wasm` (zero SQLite, zero `net/http`, zip-bomb/path-traversal capped).

## Enforced Marketplace Hardening Fixes (Completed 2026-12-22)

- **Fix A — Scoped Export Policy Privacy (`internal/judge/lawbook_export.go`, `internal/verdictstore/store.go`, `internal/judge/hub_packs.go`):** Scoped `KeyRing` exports (`kr != nil`), marketplace listings (`PublishLawBook`), and public Hub starter packs (`PublishDefaultPackToHub`) omit node-global `PolicyDAG` rules entirely (`policies/policy_dag.mg` omitted, `PolicyRoot = ""`, `PolicyRuleCount = 0`). Owner exports (`kr == nil`) filter out rules constrained strictly to other shards via `filterPolicyRulesForShard`.
- **Fix B — Offline Buyer Monotonicity & Consistency Re-Check (`internal/verifycore/lawbook_zip_verify.go`):** `VerifyLawBookZip` runs `validateLawBookZipSemantics` (`reasoning.ValidateLatticeMonotonicity` + `reasoning.CheckOntologyConsistency`) on every signed `.zip` archive after cheap root/signature/revocation verification so buyers reject non-monotonic or contradictory seller archives offline in both Go and `verifycore.wasm` (`TestVerifyLawBookZipRejectsSignedNonMonotonicAndContradictoryArchives`, `TestWASMDifferentialParity`). *(Note: static `site/verify/` hosting was removed in commit `84e9f855`; WASM parity is enforced directly against `./cmd/verifywasm` via `TestArchVerifyWasmImportGraphFrozen` + `TestWASMDifferentialParity`.)*

## Execution Spine

1. **Write Gate:** `Service.AssertFact` / `CommitRules` (`internal/judge/lawbook.go:186, 339`) checks `PolicyDAG` write permission and compiles optional `.ilang` packs (`internal/ilangpack`).
2. **Monotonicity & Consistency:** Enforces base-zone prohibition monotonicity (`lawbook.go:249`) and transactional `CheckOntologyConsistency` (`lawbook_write_cache.go:344`) before sealing and updating `ABoxRoot` + `RulesRoot`.
3. **Export `.zip`:** `ExportLawBookZip` (`lawbook_export.go:120`) unlocks only records permitted by `KeyRing` into human-readable `facts/*.mg` and `rules/*.mg` + signed `.nektar/{manifest,proof}.json`.
4. **Offline Buyer Verify:** `VerifyLawBookZip` (`lawbook_zip_verify.go:85`) recomputes Merkle roots from `.mg` text, validates rotation chains + SMT non-revocation + ECDSA signature, and runs `validateLawBookZipSemantics` (monotonicity + consistency) offline in Go and WASM.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Agent write rejected with consistency/monotonicity error | `lawbook.go:249` or `lawbook_export.go:53` (`rep.Conflicts`) | Inspect conflicting active fact or base-zone `forbid` rule; retract outdated fact rather than weakening base bans |
| WASM verifier test fails after `reasoning`/`verifycore` edit | `arch_test.go:243` & `wasm_differential_parity_test.go` | Run `TestArchVerifyWasmImportGraphFrozen`, `TestWASMDifferentialParity`, and `GOOS=js GOARCH=wasm go build -tags nektar_lite ./cmd/verifywasm` |
