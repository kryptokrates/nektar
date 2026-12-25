---
subsystem: nektar/internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge} + nektar/cmd/nektar + nektar-memory/internal/doors
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Deterministic Rules, Offline Proofs, Tool Gates & Secret Doors

*Behavioral contract for evaluating Rules outside the LLM, verifying proofs 100% offline, blocking obfuscated shell/file actions, and unlocking Secret Doors in RAM. Product terms: [`00` §5](00-product-thesis.md#5-canonical-glossary); system context: [`01`](01-system-blueprint.md).*

## 1. Goal

Enforce a deterministic trust boundary **outside** the LLM where untrusted prompts, webpages, chat DMs, obfuscated shell commands, and symlink tricks cannot poison `soul.md` / `MEMORY.md`, execute banned actions, or leak inline credentials — and let any outsider replay verdicts and JSON Rules audit snapshots 100% offline with zero trust in Nektar's servers.

## 2. Behavioral Contracts

- **Deterministic `mangle-go` Rules & Base-Zone Monotonicity:**
  - Executable Rules accept only ground Mangle atoms, stratified Horn clauses, and typed declarations (`::FACT`, `::RULE`, `::BOUNDARY`) — unstructured prose stays in non-executable annotations, and IEEE-754 floats plus wall-clock built-ins (`fn:time:now`) are statically banned.
  - Base prohibitions (`forbid`, `revoked`, `retracted_key`, `soul_baseline`, `web_chat_shield`, `overnight_autopilot`) anchor in **`Public`** (`0`) and arm automatically on daemon startup. Higher zones (**`Working Memory`**, **`Locked Vault`**) can never override a **`Public`** ban.
  - Conflicting or deontically inconsistent writes abort atomically inside the Space lock and database transaction before mutating state roots.
- **Plain-English Typeahead Rule Authoring (`RuleStandIn` + Opt-In Decision Model):**
  - Typeahead routes plain-English sentences across 9 canonical templates (`forbid_cmd`, `forbid_write`, `forbid_read`, `forbid_delete`, `forbid_network`, `forbid_mcp`, `forbid_door`, `forbid_untrusted_memory`, `spend_limit`) and extracts compound targets (`agent`, `space`, `zone`, `targets[]`, `limit`/`currency`) locally in `<2 ms` with zero API keys.
  - Users may optionally configure a local or remote Decision Model endpoint (`NEKTAR_DECISION_URL` with `400 ms` fail-back to local rules) strictly for template/slot scoring — never for runtime rule adjudication. Every candidate rule compiles deterministically through `mangle-go`, translates 1:1 back to plain English, runs synthetic `PROVEN`/`DENIED` dry-run checks, and remains un-armed until explicit owner confirmation.
- **Three Verdicts, Issuance Transparency & Single-Engine Offline Verification:**
  - Every adjudication returns **`PROVEN`** (full derivation + Merkle witnesses), **`DENIED`** (base `Public` prohibition proof), or **`UNPROVABLE`** (partial non-derivation labeled *"Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)"* — never omitting `TruthNote`).
  - Every signed verdict across all Spaces stamps a node-global strictly monotonic `IssuerSeq` and rolling `IssuerLogRoot` (using zero-PII blind commitments for `ZeroRetention` calls). Offline verifiers expose `partial_disclosure_gap` when `KnownIssuerHeadSeq > IssuerSeq` and fail closed on conflicting `KnownIssuerLogRoots`. Truncated or unsealed session trajectories refuse with `REFUSED-TRUNCATED-TRAJECTORY`; human approvals append `human_approval` events without rewriting history.
  - Scoped JSON Rules exports (`nektar-lawbook/json`) and public Hub starter packs omit node-global `PolicyDAG` rules when exported under a scoped `KeyRing` (`PolicyRoot = ""`, `PolicyRuleCount = 0`). One pure-Go `verifycore` engine (zero SQLite, zero `net/http`, zero live DNS) powers CLI, server, and standalone verification, re-checking Merkle roots, signatures, key-revocation SMT proofs, lattice monotonicity, and ontology consistency offline.
- **Pre-Tool Execution Gate (`shellcanon` + `nektar gate`):**
  - Before any governed tool call executes, `shellcanon` unwraps command launchers (`env`, `command`, `nohup`, `timeout`, `xargs`, `sudo`), normalizes destructive flag aliases (`rm -fr` → `rm -rf`, `git push +ref` → `--force`), decomposes compound pipelines/redirects (`curl | sh`, `eval`) into atomic sub-actions, and resolves symlinks via the nearest existing ancestor.
  - Malformed hook stdin, unreachable Rules daemon (`:18420`), caller-supplied permissive `ilang_mode` downgrades, and self-protected targets (`.env`, `.cred.json`, `.identity.json`, hook configs — with safe `.env.example`/`.sample`/`.template` carve-outs) are rejected fail-closed.
- **Governed Secret Doors (`bsecret://`):**
  - Forgotten inline vendor tokens and plaintext `.env` secrets are harvested into `{{NAME}}` `bsecret://` placeholders (zeroing raw RAM buffers and refusing unharvested plaintext pushes, while letting `> [!LOCK]` blocks pass to Locked Vault siphoning).
  - Unlocking a **Secret Door** in RAM requires active, non-revoked device membership (`RevocationSMTRoot`), server-pinned Space owner pubkey, monotonic `handoff_seq` floor advancement against `::PROGRESS` replay, and a single-use grant/OTP for `Top` Doors — failing closed if `:18420` is unreachable.

## 3. Hard Invariants

- **I1 — Structured-Only Facts, Base-Zone Prohibition Lock & Atomic Contradiction Abort:** Unstructured prose/floats/wall-clock calls cannot enter executable Rules, higher zones never override `Public` bans, and inconsistent commits abort cleanly.
  - Chokepoints: `nektar/internal/reasoning` (`ValidateLatticeMonotonicity`, `ValidateTieredMonotonicityClosure`, `CheckOntologyConsistency`), `nektar/internal/policy` (`CompilePolicyDAG`, `ProvePolicyDAGLevelIsolation`), `nektar/internal/judge` (`EnsureBaselineGovernanceImmuneShard`).
  - Evidence: `TestPolicyDAGMerkleProofsAndStructuralIsolation`, `TestMemoryAsLawOntologyProofCarryingReceiptAndStrictSPV`, `TestDecisionReceiptSigning`.
- **I2 — Pure Offline `verifycore` Replay & Scoped JSON Policy Privacy:** `verifycore` pulls zero SQLite/HTTP/MCP dependencies, re-validates monotonicity and ontology consistency on `nektar-lawbook/json` after signature checks, and scoped exports leak zero node-global `PolicyDAG` rules.
  - Chokepoints: `nektar/internal/verifycore` (`VerifyLawBookJSON`, `VerifyAuditBundle`, `ReplayQueryAgainstLawBookJSON`), `nektar/internal/judge` (`Service.ExportLawBookJSON`).
  - Evidence: `TestVerifycoreImportFence`, `TestArchVerifyCoreImportGraphFrozen`, `TestProbity7AttackAdversarialMatrix`, `TestConsensusTimeRevocationSMTRotationChainAndOfflineAuditBundle`.
- **I3 — Node-Global `IssuerSeq` Anti-Cherry-Picking & Trajectory Completeness:** Omitted intermediate verdicts surface `partial_disclosure_gap`, equivocated `IssuerLogRoot` heads fail closed, and truncated session chains fail with `REFUSED-TRUNCATED-TRAJECTORY`.
  - Chokepoints: `nektar-core/protocol` (`PrepareAdjudicationForIssuerLog`), `nektar/internal/verifycore` (`VerifyAuditBundle`).
  - Evidence: `TestStockScamCrossShardTransparencyGapAndEquivocation`.
- **I4 — AST Shell/Symlink Canonicalization & Self-Protection Fence:** Launcher wrappers, flag aliases, pipes-to-shell, and symlink escapes normalize before rule checks; malformed stdin, dead `:18420`, or credential/hook writes fail closed.
  - Chokepoints: `nektar/internal/shellcanon` (`Analyze`), `nektar/cmd/nektar` (`gate` `PreToolUse` entrypoint).
  - Evidence: `TestShellCanonRedTeamBypasses`, `TestShellCanonSafeCommandsHaveZeroFalsePositives`, `TestGate3_StatelessPreToolUseMultiHarnessAndHardening`, `TestGate3_SymlinkEvasionEditAliasesACLsAndMalformedStdin`, `TestGate3_HermesAndTightenOnlyILangMode`.
- **I5 — Zero-Plaintext Secret Door Harvest & Replay-Proof RAM Unlock:** Harvest leaves zero plaintext in reports/storage, and door decryption enforces active device membership, pinned owner pubkey, and monotonic `handoff_seq` floors.
  - Chokepoints: `nektar-memory/internal/doors` (`CheckPushSecretSafety`, `HarvestMarkdownMap`, `Manager.VerifyMemberAndLookup`, `Manager.UnlockDoor`), `nektar/internal/judge` (`Service.ResolveOrPinDoorOwnerPub`, `Service.AdvanceDoorHandoffSeqFloor`).
  - Evidence: `TestDoorsImportUnlockRevokeAndBlogsStream`, `TestDoorsRejectTamperedSecretPushAndEnforceTopDoorOnceGrant`, `TestEvalPoisonReproducibleSuite`.
- **I6 — Deterministic Compilation & Plain-English Round-Trip on Typeahead Rules:** Every candidate rule emitted by Typeahead passes `mangle-go` parsing, stratification, and base-zone monotonicity checks plus `render` AST back-translation before the UI unlocks saving.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`, `CompileDraftPreviewForScope`), `nektar/internal/render` (`ExplainMangleClauses`).
  - Evidence: `TestTypeaheadAbstainsAndLocksTemplateCompoundSlots`, `TestExplainMangleClauses`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Standard RFC 8259 JSON Over `.zip` Archives:** Rules snapshots use single-file `nektar-lawbook/json` (`<= 32 MiB`) instead of multi-entry `.zip` containers, eliminating zip-bomb/path-slip attack surface while staying diffable and offline-verifiable.
- **Fail-Closed Enforcement vs. `.env.example` Usability:** Destructive hooks and Door unlocks never fail open when `:18420` is down, while `.env.example`/`.sample`/`.template` classify as safe templates so documentation edits aren't blocked.
- **Owns:** `mangle-go` Rules, `PolicyDAG`, `verifycore`, `IssuerSeq` log, `render` output compiler, `shellcanon`/`nektar gate`, `doors`. **Must NOT touch:** Fragment note persistence (`03`), wallet custody/spending (`05`), or outbound `net/http` inside L0–L2 formal packages.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Fact/rule write rejected with consistency or monotonicity conflict | `nektar rules` (`rules(action="state")`) | Retract the outdated conflicting fact or adjust higher-zone rule; never weaken base `Public` bans. |
| Secret Door unlock fails (`ERR_DOOR_OWNER_MISMATCH` / device unauthorized) | `nektar doctor` & `hygiene(action="doors")` | Re-enroll active device or issue a fresh single-use owner OTP; never bypass owner-key pinning. |
