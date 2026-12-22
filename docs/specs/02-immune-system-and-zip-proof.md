---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack} + internal/judge/{lawbook,lawbook_export}
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 2: Immune System & Offline Audit Proofs — Intent & 3am Spec Card

*(Filename keeps the historical `zip-proof` slug for link stability; `.zip` files are offline audit snapshots only — never a commercial product.)*

## User Story (Why You'd Care)

- **Who:** Your agents read untrusted webpages, Telegram/Discord DMs, cron output, and stranger-authored skills.
- **Pain:** One convincing prompt can rewrite `soul.md` / `MEMORY.md`, contradict a locked fact, or leak an API key — and the model is the only judge.
- **Outcome:** Deterministic **Immune System** rules outside the LLM block those writes with `PROVEN` / `DENIED` / `UNPROVABLE` outcomes, and anyone can replay the **Law Book** offline to check.

## Goal (Plain-English Why)

Act as the deterministic **Immune System** outside the LLM so untrusted webpages, Telegram/Discord DMs, overnight `Hermes` crons, and imported notes can never poison `soul.md` / `MEMORY.md`, introduce logical contradictions, or leak **Locked Vault** secrets — and let any auditor or teammate verify offline Law Book audit snapshots 100% locally.

## Hard Invariants (Must Never Break)

- **I1 — Structured Facts Only (Zero Prose Slop):** `validateLawBookFactInputs` (`internal/judge/lawbook.go:245`) rejects raw unstructured prose; executable memory claims must be typed ground Mangle atoms or canonical `::FACT` / `::BOUNDARY` declarations (human notes stay in non-executable `Annotation`).
- **I2 — Base-Zone Prohibition Lock & Default Boot Shield:** `ValidateLatticeMonotonicity` (`internal/judge/lawbook.go:249`) anchors hard bans (`forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`) in the base **`Public`** zone (`0`), and `EnsureBaselineGovernanceImmuneShard` (`internal/judge/governance_baseline.go:42`) arms default `Public`-zone memory-governance bans on daemon startup (`cli_serve.go:398`) paired with `-require-judge-gate` (`companion_autostart.go:57`).
- **I3 — Atomic Contradiction Rejection:** `commitLawBookUnderLock` (`lawbook.go:299`) and `RebuildLawBookIndex` (`lawbook_export.go:24`) run `reasoning.CheckOntologyConsistency` (`lawbook_write_cache.go:344`, `lawbook_export.go:54`) inside the shard lock + SQLite transaction; any conflict or deontic violation aborts the write cleanly.
- **I4 — Single-Engine Offline Replay, 7-Attack Probity Gate & Scoped Export Privacy:** `VerifyLawBookZip` (`internal/verifycore/lawbook_zip_verify.go:85`) runs the identical `mangle-go` engine across CLI, server, and `./cmd/verifywasm` (zero SQLite, zero `net/http`, zip-bomb/path-traversal capped), re-running `validateLawBookZipSemantics` (`reasoning.ValidateLatticeMonotonicity` + `reasoning.CheckOntologyConsistency`) on every signed `.zip` audit snapshot after root/signature/revocation checks so non-monotonic or contradictory archives are rejected offline (`TestVerifyLawBookZipRejectsSignedNonMonotonicAndContradictoryArchives`, `TestProbity7AttackAdversarialMatrix`, `TestWASMDifferentialParity`, `TestArchVerifyWasmImportGraphFrozen`; static `site/verify/` hosting is intentionally removed). Scoped `KeyRing` audit exports (`kr != nil`, `internal/judge/lawbook_export.go`) and public Hub starter packs (`PublishDefaultPackToHub`, `internal/judge/hub_packs.go`) omit node-global `PolicyDAG` rules entirely (`policies/policy_dag.mg` omitted, `PolicyRoot = ""`, `PolicyRuleCount = 0`); owner exports (`kr == nil`) filter out rules constrained strictly to other shards via `filterPolicyRulesForShard`.
- **I5 — Complete Session Trajectories & Append-Only Decision Events:** Exported Proof Cards and GitHub PR Work Proofs seal their `traces/*.jsonl` sequence with a signed `session_end` terminal trace (`totalSteps`, `lastStepSeq`, `terminalState`, `interruptionCount`) verified by `VerifyProofArchiveFaithfulness` so prefix truncation and missing middle steps fail closed (`REFUSED-TRUNCATED-TRAJECTORY`); explicit human approvals of AI recommendations append dedicated `human_approval` trace events without rewriting prior records.
- **I6 — Node-Global Monotonic Issuance Transparency Against Stock-Scam Cherry-Picking (`arXiv:2507.08844v1` §3.1):** `stampIssuerTransparency` (`internal/judge/issuer_transparency.go:75`) stamps every signed `AdjudicationTransition` across all shards (including zero-PII blind commitments for `ZeroRetention` verdicts via `PrepareAdjudicationForIssuerLog` in `nektar-core/core/issuer_transparency.go:70`) with a strictly monotonic 1-based `IssuerSeq` and rolling `IssuerLogRoot` inside the ECDSA-signed CBOR preimage. `verifyAdjudicationIssuerTransparency` (`internal/verifycore/issuer_transparency_verify.go:20`) exposes `partial_disclosure_gap` (`UndisclosedVerdicts`) whenever `KnownIssuerHeadSeq > IssuerSeq` and rejects conflicting `KnownIssuerLogRoots` split-view equivocations fail-closed across Go and `verifycore.wasm` (`TestStockScamCrossShardTransparencyGapAndEquivocation`).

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
