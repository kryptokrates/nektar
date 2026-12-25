---
subsystem: nektar/internal/shellcanon + nektar/cmd/nektar/{gate_cmd,protect_cmd} + nektar-memory/internal/{hooks,doors} + nektar/internal/judge/door_gate
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 2B: Pre-Tool Hooks, Secret Doors & Shell Canonicalization â€” Intent & 3am Spec Card

*Product terms (Secret Door, Rules, `PROVEN`/`DENIED`/`UNPROVABLE`): `00` Â§8 glossary. `:18420` = the Rules daemon (`nektar`), always running under `nektar up` â€” see card `06`.*

## User Story (Why You'd Care)

- **Who:** Your coding agents (`Claude Code`, `Cursor`, `Codex`, `Gemini`) and 24/7 assistants (`Hermes`, `OpenClaw`) execute shell commands and write files autonomously.
- **Pain:** Obfuscated commands (`git push +main`, `env rm -fr /`, symlinked writes, `python -c`, `curl | sh`) bypass string regexes, and forgotten inline API keys leak into commits or tool calls.
- **Outcome:** Deterministic **Rules** hooks canonicalize shell ASTs and symlinks fail-closed before execution, while **Secret Doors** replace raw keys with `{{NAME}}` placeholders unlocked only in RAM under active device + **Rules** governance.

## Goal (Plain-English Why)

Intercept destructive tool actions and secret leaks **outside** the LLM before disk or network effects occur â€” keeping pre-hook context prefetch invisible (`<150 ms`) while enforcing fail-closed `PROVEN` / `DENIED` / `UNPROVABLE` gates on shell execution, credential/soul files, and **Secret Door** (`bsecret://`) unlocks.

## Hard Invariants (Must Never Break)

- **I1 â€” Shell & Symlink Canonicalization Before Adjudication:** Obfuscation (launchers, flag aliases, pipes-to-shell, symlinked paths) is normalized before any rule or fence check.
  - Mechanism: `shellcanon.Analyze` (`nektar/internal/shellcanon/canonicalize.go:68`) unwraps `env`/`command`/`nohup`/`timeout`/`xargs`/`sudo`, normalizes `rm -fr` â†’ `rm -rf`, `git push +ref` â†’ `--force`, `curl|bash`/`eval` â†’ `pipe-to-sh`; `resolveGateSymlinks` (`nektar/cmd/nektar/gate_cmd.go:122`) resolves symlinks via nearest existing ancestor *before* the fence or Mangle rules.
- **I2 â€” Fail-Closed PreToolUse Gate & Self-Protection Fence:** Malformed input, missing credentials, unreachable Rules daemon (`:18420`), or credential/hook-config targets are rejected.
  - Mechanism: `runGatePreToolUse` (`nektar/cmd/nektar/gate_cmd.go:590`) rejects empty/malformed stdin + `isSelfProtectedGateTarget` (`:650`) blocks `.cred.json`/`.identity.json`/`.env`/hook-config writes; bare permissive `ilang_mode` (`M1..M4`) from callers is ignored (`queryGateJudge`, `:512`).
- **I3 â€” Fail-Closed Secret Door Harvest & Push Scrub:** Plaintext `.env` / `env/ledger.env` and unharvested vendor tokens are blocked; `> [!LOCK]` blocks pass through to Locked Vault siphoning; harvest stores zero plaintext.
  - Mechanism: `CheckPushSecretSafety` (`nektar-memory/internal/doors/doors.go:135`) raises `ErrPlaintextSecretRefused`; `HarvestMarkdownMap` (`harvest.go:173`) seals secrets into `bsecret://`, zeros raw buffers (`core.ZeroBytes`), stores zero plaintext in `HarvestReport`.
- **I4 â€” Zero-Trusted-Boolean Governed Door Unlock:** Active device membership + revocation root are verified before decryption; owner-key pinning and `handoff_seq` ratchets are enforced server-side so unprivileged callers can never override or replay.
  - Mechanism: `VerifyMemberAndLookup` (`nektar-memory/internal/doors/doors.go:643`) checks hall membership (active, non-revoked devices) + `RevocationSMTRoot`; `ResolveOrPinDoorOwnerPub` / `AdvanceDoorHandoffSeqFloor` (`nektar/internal/judge/door_gate.go:130, 175`) pin owner pub and ratchet the floor against `::PROGRESS` replay.
- **I5 â€” Bounded Pre-Hook Latency & Stale-Note Suppression:** Hooks stay invisible and never inject stale notes into prompts.
  - Mechanism: `DefaultPreHookTimeout = 140ms` + `MaxInjectedContextBytes = 1800` (`nektar-memory/internal/hooks/runner.go:29-33`); `FreshnessStale` deleted-file notes suppressed (`:151`).

## Silent Trade-Offs ("Why Not X?")

- **Fail-Open Prefetch (`<140 ms`) vs. Fail-Closed Enforcement (`nektar gate`):** Memory context prefetch (`hooks/runner.go:29`) fails open on timeout so typing never freezes, whereas destructive tool gating (`cmd/nektar/gate_cmd.go:536`) and governed **Secret Door** unlocks (`doors.go:40`) **always** fail closed if **Rules** (`:18420`) is unreachable.
- **Safe `.env.example` Template Carve-Out (`gate_cmd.go:283`):** `.env.example`/`.sample`/`.template` rewrite to `dotenv.*` during target classification so agents can document templates without weakening the hard `.env` secret ban.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** Pre-tool gating, shell/symlink canonicalization, secret harvest, door unlock adjudication.
- **Must NOT touch:** LLM-side prompt decisions, plaintext secret storage, or weakening fail-closed posture.
- **At the wall:** If a legitimate action is blocked and the fix would weaken the fence or gate, stop â€” escalate to the owner instead of carving exceptions.

## Execution Spine

1. **Hook Entry:** Agent fires `PreToolUse` JSON into `runGatePreToolUse` (`cmd/nektar/gate_cmd.go:590`) â†’ `normalizeGatePayload` (`:293`).
2. **AST + Symlink Unwrap:** `resolveGateSymlinks` (`:122`) + `shellcanon.Analyze` (`shellcanon/canonicalize.go:68`) decompose compound commands and redirects into atomic `SubActions`.
3. **Fence & Adjudicate:** Self-protection fence (`:621`) blocks credential/hook tampering locally; `queryGateJudge` (`:487`) evaluates every sub-action at `:18420` (`/v1/adjudicate`).
4. **Secret Door Unlock (When Needed):** `VerifyMemberAndLookup` (`doors.go:643`) + `/v1/doors/adjudicate` (`door_gate.go:251`) verify active device, `handoff_seq` floor, and single-use `Top` Door OTP/grant before resolving `bsecret://` strictly in RAM.

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Legitimate shell command blocked by `nektar gate`|`shellcanon.Analyze` (`canonicalize.go:68`) & `gate_cmd.go:664` (`DENIED` / `UNPROVABLE` stderr receipt)|Run `nektar rules` or `nektar verify <receipt>`; switch `-mode guardrail` if blocking only explicit `Public` bans|
|Door unlock rejected (`ERR_DOOR_OWNER_MISMATCH` or `ErrDeviceRevokedOrUnauthorized`)|`door_gate.go:138` (`door_pinned_owner_pub_v1:<space>`) & `doors.go:651` (`HallState.Devices`)|Re-enroll active device via `doors` hall or re-issue operator OTP; never weaken owner pin check|
