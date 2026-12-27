---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge} + nektar/cmd/nektar + nektar-memory/internal/doors
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-27
---

# Deterministic Rules, Offline Proofs, Subgraphs, Tool Gates & Secret Doors

*Behavioral contract (`arXiv:2506.13246v1` §§9, 14–19) for evaluating Rules outside the LLM, verifying proofs and partial `InstanceDAG` subgraphs offline, blocking obfuscated tools, and unlocking Secret Doors in RAM. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Enforce a deterministic boundary **outside** the LLM where untrusted inputs, obfuscated commands, and symlinks cannot poison `soul.md` / `MEMORY.md`, execute banned tools, or expose credentials — while anyone verifies verdicts, closed `InstanceDAG` subgraphs, and JSON Rules offline.

## 2. Behavioral Contracts

- **Deterministic `mangle-go` Rules & Base-Zone Monotonicity (`§§9, 14–15`):**
  - Rules accept only ground atoms, stratified Horn clauses, and typed declarations (`::FACT`, `::RULE`, `::BOUNDARY`); prose, floats, and `fn:time:now` stay statically banned.
  - Base prohibitions (`forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`) anchor at **`Public`** (`0`); higher zones never bypass **`Public`** bans. Deontic conflicts abort atomically.
- **Universal DNF Schema (`UniversalRuleSpec` + Connected Sessions + Guided Builder):**
  - Replaces legacy 9-template lexers, `NEKTAR_DECISION_URL`, and local loopback LLMs (Ollama/LM Studio) with one fixed-depth DNF JSON Schema (`conditionGroups[].all[]`, `negated`, `kind: "sub_rule"` via `jsonschema-go`, served at `GET /v1/rules/schema` and MCP `rules(action="rule_schema")`).
  - Simple blocks (`block rm -rf`, `block all tool calls`) compile locally; expressive rules use connected AI sessions (MCP `rules(action="draft_rule", spec=...)` or toolless CLIs via `authornlp` with 1 retry) or the guided `When / And / Then` builder. Candidates validate in `mangle-go` and wait for human **Save** / **Confirm**.
  - `forbid_*` rules sit at Tier `0` (`Public`) per `ValidateTieredMonotonicityClosure` (`R2/R-02`): reversible `"context"` rules carry `!revoked_custom_rule(id)` and `!context_allow_*`; locked `"public"` bans omit `!context_allow_*`. Doors use arity-3 `forbid_door(Actor, Vault, Door)`.
  - Runtime checks project server-verified `agent`, `agent_principal_type` (Owner exempt), `request_unix`, `request_local_minute`, and `request_utc_minute` (node clock sealed in `InputDigest`, `:ge(Now, RegUnix)` skew guard, `TruthNote` disclosure); Memory policies match committed `Seq > 0` ABox facts (`fragment/7`, `fragment_tag/3`, `fragment_stratum/3`; `Vault >= 80` emits zero atoms/tags/drafts), and only `Primary` fragments (`epistemic.Resolve`) auto-sync executable **Rules** or queue **1-click Confirm Drafts** (`/v1/rules/drafts`).
- **Three Verdicts, `IssuerSeq` Transparency, §17 `InstanceDAG` & Offline `verifycore`:**
  - Emits **`PROVEN`**, **`DENIED`**, or **`UNPROVABLE`** (*"Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)"* — mandatory `TruthNote`).
  - Verdicts advance monotonic `IssuerSeq` and `IssuerLogRoot`. Offline checks flag `partial_disclosure_gap`, reject equivocation or truncated chains (`REFUSED-TRUNCATED-TRAJECTORY`), bound `MaxOfflineAnchorAgeSec`, and report `UNCHECKED_UTXO_SPENT_OFFLINE` (`Paper Limit #6`).
  - Deductively closed subgraphs (`InstanceDAGBundle`, `§17`) carry Merkle + MMR proofs to `HeadMMRRoot` and prerequisite causal edges (`VerifyInstanceDAG` rejects cycles or tampering) for partial-context verification.
  - Scoped `nektar-lawbook/json` snapshots omit `PolicyDAG` rules (`PolicyRoot=""`, `PolicyRuleCount=0`). Pure-Go `verifycore` (zero SQLite, HTTP, or DNS) verifies offline.
- **Pre-Tool Execution Gate (`shellcanon` + `nektar gate`):**
  - Unwraps launchers (`env`, `command`, `nohup`, `timeout`, `xargs`, `sudo`), normalizes flag aliases (`rm -fr` → `rm -rf`, `git push +ref` → `--force`), splits pipelines/redirects (`curl | sh`, `eval`), and resolves ancestor symlinks.
  - Warm loopback checks reuse per-boot `X-BSV-Nektar-Gate-Ticket` (`POST /v1/gate/fast`) with 100ms group-committed read-only audit logging while `DENIED` verdicts stay synchronous. Malformed stdin, unreachable **Rules**, permissive `ilang_mode` downgrades, and credential/hook writes (`.env`, `.cred.json`, `.identity.json`; allowing `.env.example`/`.sample`/`.template`) fail closed.
- **Governed Secret Doors (`bsecret://`):**
  - Harvests inline tokens and `.env` secrets into `{{NAME}}` `bsecret://` placeholders (zeroing RAM, passing `> [!LOCK]` to Vault) and seals `HallState` at **Vault** (`80`) with non-seed per-device `LocalDeviceVaultKey` + `bcommon/groupseal` epoch wraps (Frozen Borg v2 `Origin`).
  - RAM unlock verifies non-revoked device (`RevocationSMTRoot`), unwrapped device epoch key, pinned owner key, monotonic `handoff_seq`, fresh ECDSA challenges (`<=300s`), single-use OTP on `Top` Doors, and fails closed if **Rules** stops.

## 3. Hard Invariants

- **I1 — Structured Rules, Base-Zone Lock & Contradiction Abort:** Floats/wall-clock/prose never run; base `Public` bans stay monotonic; conflicts abort atomically.
  - Chokepoints: `nektar/internal/reasoning` (`ValidateLatticeMonotonicity`, `ValidateTieredMonotonicityClosure`, `CheckOntologyConsistency`), `nektar/internal/policy` (`CompilePolicyDAG`, `ProvePolicyDAGLevelIsolation`), `nektar/internal/judge` (`EnsureBaselineGovernanceImmuneShard`).
  - Evidence: `TestPolicyDAGMerkleProofsAndStructuralIsolation`, `TestMemoryAsLawOntologyProofCarryingReceiptAndStrictSPV`, `TestDecisionReceiptSigningAndFraming`.
- **I2 — Pure Offline `verifycore`, §17 `InstanceDAG` Closure & Scoped JSON Privacy:** Zero SQLite/HTTP/MCP imports; verifies `InstanceDAGBundle` proofs/acyclicity and monotonicity/consistency offline on `nektar-lawbook/json` while omitting `PolicyDAG`.
  - Chokepoints: `nektar/internal/verifycore` (`VerifyLawBookJSON`, `VerifyAuditBundle`, `VerifyInstanceDAG`, `ReplayQueryAgainstLawBookJSON`), `nektar/internal/judge` (`Service.ExportLawBookJSON`).
  - Evidence: `TestVerifycoreImportFence`, `TestArchVerifyCoreImportGraphFrozen`, `TestInstanceDAGVerifyCycleSignatureAndTamper`, `TestProbity7AttackAdversarialMatrix`, `TestConsensusTimeRevocationSMTRotationChainAndOfflineAuditBundle`.
- **I3 — Node-Global `IssuerSeq` Anti-Cherry-Picking:** Gaps emit `partial_disclosure_gap`; equivocation fails closed; truncated chains return `REFUSED-TRUNCATED-TRAJECTORY`.
  - Chokepoints: `nektar-core/protocol` (`PrepareAdjudicationForIssuerLog`), `nektar/internal/verifycore` (`VerifyAuditBundle`).
  - Evidence: `TestStockScamCrossShardTransparencyGapAndEquivocation`.
- **I4 — AST Shell/Symlink Canonicalization & Self-Protection:** Launchers, aliases, pipes-to-shell, symlinks, malformed hooks, dead **Rules**, and credential edits fail closed.
  - Chokepoints: `nektar/internal/shellcanon` (`Analyze`), `nektar/cmd/nektar` (`gate` PreToolUse handler).
  - Evidence: `TestShellCanonRedTeamBypasses`, `TestShellCanonSafeCommandsHaveZeroFalsePositives`, `TestGate3_StatelessPreToolUseMultiHarnessAndHardening`, `TestGate3_SymlinkEvasionEditAliasesACLsAndMalformedStdin`, `TestGate3_HermesAndTightenOnlyILangMode`, `TestFastLoopbackGateTicketSub2msAndFailClosed`.
- **I5 — Zero-Plaintext Harvest & Replay-Proof RAM Unlock:** Harvest scrubs plaintext; `HallState` persists encrypted at `Vault` (`80`); unlock checks active device `groupseal` epoch key, pinned owner key, and monotonic `handoff_seq`.
  - Chokepoints: `nektar-memory/internal/doors` (`CheckPushSecretSafety`, `HarvestMarkdownMap`, `Manager.VerifyMemberAndLookup`, `Manager.UnlockDoor`), `nektar/internal/judge` (`Service.ResolveOrPinDoorOwnerPub`, `Service.AdvanceDoorHandoffSeqFloor`).
  - Evidence: `TestDoorsImportUnlockRevokeAndBlogsStream`, `TestDoorsRevokedDeviceCryptographicallyCannotUnwrapRotatedEpoch`, `TestDoorsRejectTamperedSecretPushAndEnforceTopDoorOnceGrant`, `TestEvalPoisonReproducibleSuite`.
- **I6 — Schema-Strict DNF Compilation & Offline Envelope Replay:** Candidates pass `jsonschema-go` + semantic checks, `mangle-go` monotonicity closure, and `render` explanation before Save; `verifycore` replays `request_unix`/`agent` offline.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`, `ParseAndValidateUniversalRuleJSON`, `CompileUniversalRule`, `CompileDraftPreviewForScope`), `nektar/internal/render` (`ExplainMangleClauses`), `nektar/internal/judge/gatectx` (`BuildServerRuntimeFacts`).
  - Evidence: `TestUniversalRuleSchemaDNFAndAgentAgeAllTools`, `TestUniversalRuleDNFMixedBooleanSubRuleAndABoxFragments`, `TestUniversalRuntimeEnvelopeAgentAgeReplayAndAntiSpoof`, `TestUniversalFragmentTagsAutoDraftVaultIsolationAndBatchedRecall`, `TestExplainMangleClauseDeterministicENAndDE`.

## 4. Scope Boundaries & Recovery

- **RFC 8259 JSON Over `.zip`:** Single-file `nektar-lawbook/json` (`<= 32 MiB`) avoids zip-slip/zip-bomb parsing.
- **Owns:** `mangle-go` Rules, `PolicyDAG`, `verifycore`, `InstanceDAG`, `IssuerSeq`, `render`, `shellcanon`/`gate`, `doors`, `UniversalRuleSpec`. **Must NOT touch:** fragment storage (`03`), wallet signing (`05`), or `net/http` in L0–L2 formal code.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Write rejected for monotonicity conflict | `nektar rules` (`rules(action="state")`) | Retract outdated fact or use reversible `"context"` rule; never weaken `Public` base bans. |
| Door unlock fails (`ERR_DOOR_OWNER_MISMATCH` / revoked) | `nektar doctor` & `hygiene(action="doors")` | Re-enroll active device or mint fresh single-use OTP; never bypass owner pinning. |
