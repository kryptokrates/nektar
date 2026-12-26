---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge} + nektar/cmd/nektar + nektar-memory/internal/doors
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Deterministic Rules, Offline Proofs, Tool Gates & Secret Doors

*Behavioral contract for evaluating Rules outside the LLM, verifying proofs offline, blocking obfuscated tools, and unlocking Secret Doors in RAM. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Enforce a deterministic boundary **outside** the LLM where untrusted web/DM inputs, obfuscated commands, and symlinks cannot poison `soul.md` / `MEMORY.md`, execute banned tools, or expose credentials — while anyone verifies verdicts and JSON Rules offline without trusting Nektar.

## 2. Behavioral Contracts

- **Deterministic `mangle-go` Rules & Base-Zone Monotonicity:**
  - Rules accept only ground Mangle atoms, stratified Horn clauses, and typed declarations (`::FACT`, `::RULE`, `::BOUNDARY`). Prose stays in comments; floats and `fn:time:now` are statically banned.
  - Base prohibitions (`forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`) anchor in **`Public`** (`0`) and auto-arm at boot; higher zones can never override a **`Public`** ban.
  - Deontically inconsistent writes abort atomically inside the Space lock and database transaction.
- **Plain-English Typeahead Composer (`RuleStandIn` + Opt-In Decision Model):**
  - Routes plain English across 9 canonical templates (`forbid_cmd`, `forbid_write`, `forbid_read`, `forbid_delete`, `forbid_network`, `forbid_mcp`, `forbid_door`, `forbid_untrusted_memory`, `spend_limit`) extracting `agent`, `space`, `zone`, compound `targets[]`, and `limit`/`currency` locally in `<2 ms` with zero API keys.
  - Optional `NEKTAR_DECISION_URL` (`400 ms` fallback to local routing) scores template/slot UI proposals only — never live verdicts. Candidates must compile via `mangle-go`, back-translate 1:1 to English, pass synthetic dry-runs, and wait for human **Save**.
- **Three Verdicts, `IssuerSeq` Transparency & Offline `verifycore`:**
  - Returns **`PROVEN`** (derivation + Merkle proof), **`DENIED`** (`Public` ban proof), or **`UNPROVABLE`** (*"Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)"* — mandatory `TruthNote`).
  - Verdicts advance node-global monotonic `IssuerSeq` and rolling `IssuerLogRoot` (blind commitments for `ZeroRetention`). Offline checks persist local issuer checkpoints, flag `partial_disclosure_gap` (`KnownIssuerHeadSeq > IssuerSeq`), fail closed on equivocated `IssuerLogRoot` / `AdjudicationChain` or truncated session chains (`REFUSED-TRUNCATED-TRAJECTORY`), enforce `MaxOfflineAnchorAgeSec` windows, and emit `UNCHECKED_UTXO_SPENT_OFFLINE` (`Paper Limit #6`).
  - Scoped `nektar-lawbook/json` snapshots omit node-global `PolicyDAG` rules (`PolicyRoot=""`, `PolicyRuleCount=0`). One pure-Go `verifycore` package (zero SQLite, HTTP, or DNS) replays Merkle, signature, revocation-SMT, monotonicity, and consistency checks offline.
- **Pre-Tool Execution Gate (`shellcanon` + `nektar gate`):**
  - Unwraps launchers (`env`, `command`, `nohup`, `timeout`, `xargs`, `sudo`), normalizes flag aliases (`rm -fr` → `rm -rf`, `git push +ref` → `--force`), splits compound pipelines/redirects (`curl | sh`, `eval`), and resolves ancestor symlinks.
  - Malformed stdin, unreachable **Rules** daemon, permissive caller `ilang_mode` downgrades, and protected credential/hook writes (`.env`, `.cred.json`, `.identity.json`; allowing `.env.example`/`.sample`/`.template`) fail closed.
- **Governed Secret Doors (`bsecret://`):**
  - Inline vendor tokens and `.env` secrets harvest into `{{NAME}}` `bsecret://` placeholders (zeroing RAM, blocking raw pushes while passing `> [!LOCK]` to Vault).
  - RAM unlock checks non-revoked device membership (`RevocationSMTRoot`), pinned owner pubkey, monotonic `handoff_seq` against `::PROGRESS` replay, fresh ECDSA caller challenges (`<=300s`) on HTTP requests, single-use OTP on `Top` Doors, and fails closed if **Rules** is unreachable.

## 3. Hard Invariants

- **I1 — Structured Rules, Base-Zone Lock & Atomic Contradiction Abort:** Floats/wall-clock/prose never execute, base `Public` bans hold monotonically, and conflicting writes abort cleanly.
  - Chokepoints: `nektar/internal/reasoning` (`ValidateLatticeMonotonicity`, `ValidateTieredMonotonicityClosure`, `CheckOntologyConsistency`), `nektar/internal/policy` (`CompilePolicyDAG`, `ProvePolicyDAGLevelIsolation`), `nektar/internal/judge` (`EnsureBaselineGovernanceImmuneShard`).
  - Evidence: `TestPolicyDAGMerkleProofsAndStructuralIsolation`, `TestMemoryAsLawOntologyProofCarryingReceiptAndStrictSPV`, `TestDecisionReceiptSigningAndFraming`.
- **I2 — Pure Offline `verifycore` & Scoped JSON Privacy:** `verifycore` has zero SQLite/HTTP/MCP imports, checks monotonicity/consistency offline on `nektar-lawbook/json`, and scoped snapshots omit `PolicyDAG`.
  - Chokepoints: `nektar/internal/verifycore` (`VerifyLawBookJSON`, `VerifyAuditBundle`, `ReplayQueryAgainstLawBookJSON`), `nektar/internal/judge` (`Service.ExportLawBookJSON`).
  - Evidence: `TestVerifycoreImportFence`, `TestArchVerifyCoreImportGraphFrozen`, `TestProbity7AttackAdversarialMatrix`, `TestConsensusTimeRevocationSMTRotationChainAndOfflineAuditBundle`.
- **I3 — Node-Global `IssuerSeq` Anti-Cherry-Picking:** Omitted verdicts trigger `partial_disclosure_gap`, equivocated heads fail closed, and truncated chains return `REFUSED-TRUNCATED-TRAJECTORY`.
  - Chokepoints: `nektar-core/protocol` (`PrepareAdjudicationForIssuerLog`), `nektar/internal/verifycore` (`VerifyAuditBundle`).
  - Evidence: `TestStockScamCrossShardTransparencyGapAndEquivocation`.
- **I4 — AST Shell/Symlink Canonicalization & Self-Protection:** Launchers, aliases, pipes-to-shell, symlinks, malformed hooks, dead **Rules**, and credential/hook edits fail closed.
  - Chokepoints: `nektar/internal/shellcanon` (`Analyze`), `nektar/cmd/nektar` (`gate` PreToolUse handler).
  - Evidence: `TestShellCanonRedTeamBypasses`, `TestShellCanonSafeCommandsHaveZeroFalsePositives`, `TestGate3_StatelessPreToolUseMultiHarnessAndHardening`, `TestGate3_SymlinkEvasionEditAliasesACLsAndMalformedStdin`, `TestGate3_HermesAndTightenOnlyILangMode`.
- **I5 — Zero-Plaintext Harvest & Replay-Proof RAM Unlock:** Harvest scrubs plaintext and unlock enforces active device, pinned owner key, and monotonic `handoff_seq`.
  - Chokepoints: `nektar-memory/internal/doors` (`CheckPushSecretSafety`, `HarvestMarkdownMap`, `Manager.VerifyMemberAndLookup`, `Manager.UnlockDoor`), `nektar/internal/judge` (`Service.ResolveOrPinDoorOwnerPub`, `Service.AdvanceDoorHandoffSeqFloor`).
  - Evidence: `TestDoorsImportUnlockRevokeAndBlogsStream`, `TestDoorsRejectTamperedSecretPushAndEnforceTopDoorOnceGrant`, `TestEvalPoisonReproducibleSuite`.
- **I6 — Deterministic Typeahead Compilation & English Round-Trip:** Candidates pass `mangle-go` compile, stratification/monotonicity, and `render` explanation before Save activates.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`, `CompileDraftPreviewForScope`), `nektar/internal/render` (`ExplainMangleClauses`).
  - Evidence: `TestTypeaheadAbstainsAndLocksTemplateCompoundSlots`, `TestExplainMangleClauseDeterministicENAndDE`.

## 4. Silent Trade-Offs & Scope Boundaries

- **RFC 8259 JSON Over `.zip` Archives:** Single-file `nektar-lawbook/json` (`<= 32 MiB`) avoids zip-slip/zip-bomb parsing while staying diffable and offline-checkable.
- **Fail-Closed Gates vs `.env.example`:** Destructive hooks fail closed if **Rules** stops, while `.env.example`/`.sample`/`.template` stay editable as non-secret templates.
- **Owns:** `mangle-go` Rules, `PolicyDAG`, `verifycore`, `IssuerSeq`, `render`, `shellcanon`/`gate`, `doors`, Typeahead. **Must NOT touch:** fragment storage (`03`), wallet signing (`05`), or `net/http` in L0–L2 formal code.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Write rejected for rule/monotonicity conflict | `nektar rules` (`rules(action="state")`) | Retract outdated fact or tighten higher zone; never weaken `Public` base bans. |
| Door unlock fails (`ERR_DOOR_OWNER_MISMATCH` / revoked) | `nektar doctor` & `hygiene(action="doors")` | Re-enroll active device or mint fresh single-use OTP; never bypass owner pinning. |
