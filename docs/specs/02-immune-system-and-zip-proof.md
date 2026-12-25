---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack} + internal/judge/{lawbook,lawbook_export}
status: calibrated
owner: founder
updated: 2026-12-25
---

# Pillar 2: Rules & Offline Audit Proofs — Intent & 3am Spec Card

*(Filename keeps the historical `zip-proof` slug for link stability; standard RFC 8259 JSON Rules snapshots `nektar-lawbook/json` replaced `.zip` archives and are offline audit snapshots only — never a commercial product.)*

*Product terms (Rules, Handoff Key, Proof Card, verdicts): `00` §8.*

## User Story (Why You'd Care)

- **Who:** Your agents read untrusted webpages, Telegram/Discord DMs, cron output, and stranger-authored skills.
- **Pain:** One convincing prompt can rewrite `soul.md` / `MEMORY.md`, contradict a locked fact, or leak an API key — and the model is the only judge.
- **Outcome:** Deterministic **Rules** outside the LLM block those writes with `PROVEN` / `DENIED` / `UNPROVABLE` outcomes, and anyone can replay the **Rules** offline to check.

## Goal (Plain-English Why)

Act as the deterministic **Rules** outside the LLM so untrusted webpages, Telegram/Discord DMs, overnight `Hermes` crons, and imported notes can never poison `soul.md` / `MEMORY.md`, introduce logical contradictions, or leak **Locked Vault** secrets — and let any auditor or teammate verify offline Rules audit snapshots 100% locally.

## Hard Invariants (Must Never Break)

- **I1 — Structured Facts Only (Zero Prose Slop):** Executable memory claims must be typed, never raw unstructured prose.
  - Mechanism: `validateLawBookFactInputs` (`internal/judge/lawbook.go:245`) accepts only ground Mangle atoms or canonical `::FACT`/`::BOUNDARY` declarations; human notes stay in non-executable `Annotation`.
- **I2 — Base-Zone Prohibition Lock & Default Boot Shield:** Hard bans anchor in the base `Public` zone (`0`) — higher zones can never bypass them — and default memory-governance bans arm on daemon startup.
  - Mechanism: `ValidateLatticeMonotonicity` (`internal/judge/lawbook.go:249`) anchors `forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`; `EnsureBaselineGovernanceImmuneShard` (`internal/judge/governance_baseline.go:42`) arms defaults on startup (`cli_serve.go:398`) paired with `-require-judge-gate` (`companion_autostart.go:57`).
- **I3 — Atomic Contradiction Rejection:** Conflicting or deontically-invalid writes abort cleanly inside the shard lock + SQLite transaction.
  - Mechanism: `commitLawBookUnderLock` (`lawbook.go:299`) and `RebuildLawBookIndex` (`lawbook_export.go:24`) run `reasoning.CheckOntologyConsistency` (`lawbook_write_cache.go:344`, `lawbook_export.go:54`); any conflict aborts the write.
- **I4 — Single-Engine Offline Replay, 7-Attack Probity Gate & Scoped Export Privacy:** Every signed JSON Rules audit snapshot (`nektar-lawbook/json`) replays offline on the identical `mangle-go` engine, is re-validated semantically after signature checks, and scoped exports omit rules the viewer must not see.
  - Replay: `VerifyLawBookJSON` (`internal/verifycore/lawbook_json.go:329`) runs across CLI, server, and standalone `internal/verifycore` (zero SQLite, zero `net/http`, size-capped), re-running `validateLawBookSemantics` (`reasoning.ValidateLatticeMonotonicity` + `reasoning.CheckOntologyConsistency`) after root/signature/revocation checks so non-monotonic or contradictory snapshots are rejected offline.
  - Privacy: scoped `KeyRing` exports (`kr != nil`, `internal/judge/lawbook_export.go:178`) and public Hub starter packs (`PublishDefaultPackToHub`, `internal/judge/hub_packs.go`) omit node-global `PolicyDAG` rules entirely (`PolicyRules` omitted, `PolicyRoot = ""`, `PolicyRuleCount = 0`); owner exports (`kr == nil`) filter rules constrained strictly to other shards via `filterPolicyRulesForShard`.
  - Evidence: `TestProbity7AttackAdversarialMatrix`, `TestVerifycoreImportFence`, `TestArchVerifyCoreImportGraphFrozen`.
- **I5 — Complete Session Trajectories & Append-Only Decision Events:** Truncated or unsealed session trajectories classify fail-closed, and explicit human approvals are append-only trace events.
  - Mechanism: `RefusalTruncatedTrajectory = "REFUSED-TRUNCATED-TRAJECTORY"` (`internal/verifycore/refusal_codes.go:17`) classifies trajectory errors containing `truncat`, `session_end`, `unsealed`, or `broken trace chain` (`:51`); explicit human approvals use `TraceEventHumanApproval = "human_approval"` (`nektar-core/protocol/transition_trace.go:26`) as an append-only trace event kind without rewriting prior records.
- **I6 — Node-Global Monotonic Issuance Transparency (`arXiv:2507.08844v1` §3.1):** Every signed verdict carries a strictly monotonic `IssuerSeq` + rolling `IssuerLogRoot` (node-global sequence over all verdicts) so Stock-Scam cherry-picking and split-view equivocation are detectable.
  - Mechanism: `stampIssuerTransparency` (`internal/judge/issuer_transparency.go:75`) stamps every signed `AdjudicationTransition` across all shards (including `ZeroRetention` blind commitments — zero-PII records — via `PrepareAdjudicationForIssuerLog`, `nektar-core/protocol/issuer_transparency.go:70`) inside the ECDSA-signed CBOR preimage; `verifyAdjudicationIssuerTransparency` (`internal/verifycore/issuer_transparency_verify.go:20`) exposes `partial_disclosure_gap` (`UndisclosedVerdicts`) whenever `KnownIssuerHeadSeq > IssuerSeq` and rejects conflicting `KnownIssuerLogRoots` fail-closed across CLI, server, and `internal/verifycore`.
  - Evidence: `TestStockScamCrossShardTransparencyGapAndEquivocation`.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** Rules writes, monotonicity/consistency checks, JSON Rules audit export & offline verification, issuance transparency.
- **Must NOT touch:** Memory note storage (`nektar-memory`, card `01`), wallet custody, or any LLM/probabilistic evaluation.
- **At the wall:** If a change needs note storage, wallet, or network calls inside `L0`–`L2` formal packages, stop and escalate — the trust boundary is fitness-enforced.

## Execution Spine

1. **Write Gate:** `Service.AssertFact` / `CommitRules` (`internal/judge/lawbook.go:186, 339`) checks `PolicyDAG` write permission and compiles optional `.ilang` packs (`internal/ilangpack`).
2. **Monotonicity & Consistency:** Enforces base-zone prohibition monotonicity (`lawbook.go:249`) and transactional `CheckOntologyConsistency` (`lawbook_write_cache.go:344`) before sealing and updating `ABoxRoot` + `RulesRoot`.
3. **Export JSON Snapshot:** `ExportLawBookJSON` (`lawbook_export.go:178`) unlocks only records permitted by `KeyRing` into a signed RFC 8259 JSON Rules snapshot (`nektar-lawbook/json`).
4. **Offline Buyer Verify:** `VerifyLawBookJSON` (`lawbook_json.go:329`) recomputes Merkle roots from ground atoms and clauses, validates rotation chains + SMT non-revocation + ECDSA signature, and re-checks monotonicity + ontology consistency offline in `internal/verifycore`.

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Agent write rejected with consistency/monotonicity error|`lawbook.go:249` or `lawbook_export.go:53` (`rep.Conflicts`)|Inspect conflicting active fact or base-zone `forbid` rule; retract outdated fact rather than weakening base bans|
|Offline verifier import test fails after `reasoning`/`verifycore` edit|`arch_test.go` & `internal/verifycore/fence_test.go`|Run `TestArchVerifyCoreImportGraphFrozen` and `TestVerifycoreImportFence`|
