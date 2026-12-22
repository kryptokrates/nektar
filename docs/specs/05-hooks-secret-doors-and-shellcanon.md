---
subsystem: nektar/internal/shellcanon + nektar/cmd/nektar/{gate_cmd,protect_cmd} + nektar-memory/internal/{hooks,doors} + nektar/internal/judge/door_gate
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 2B: Pre-Tool Hooks, Secret Doors & Shell Canonicalization — Intent & 3am Spec Card

## User Story (Why You'd Care)

- **Who:** Your coding agents (`Claude Code`, `Cursor`, `Codex`, `Gemini`) and 24/7 assistants (`Hermes`, `OpenClaw`) execute shell commands and write files autonomously.
- **Pain:** Obfuscated commands (`git push +main`, `env rm -fr /`, symlinked writes, `python -c`, `curl | sh`) bypass string regexes, and forgotten inline API keys leak into commits or tool calls.
- **Outcome:** Deterministic **Immune System** hooks canonicalize shell ASTs and symlinks fail-closed before execution, while **Secret Doors** replace raw keys with `{{NAME}}` placeholders unlocked only in RAM under active device + **Law Book** governance.

## Goal (Plain-English Why)

Intercept destructive tool actions and secret leaks **outside** the LLM before disk or network effects occur — keeping pre-hook context prefetch invisible (`<150 ms`) while enforcing fail-closed `PROVEN` / `DENIED` / `UNPROVABLE` gates on shell execution, credential/soul files, and **Secret Door** (`bsecret://`) unlocks.

## Hard Invariants (Must Never Break)

- **I1 — Shell & Symlink Canonicalization Before Adjudication:** `shellcanon.Analyze` (`nektar/internal/shellcanon/canonicalize.go:68`) unwraps transparent launchers (`env`, `command`, `nohup`, `timeout`, `xargs`, `sudo`), normalizes destructive flag aliases (`rm -fr` → `rm -rf`, `git push +ref` → `--force`, `curl|bash` / `eval` → `pipe-to-sh`), and `resolveGateSymlinks` (`nektar/cmd/nektar/gate_cmd.go:122`) resolves symlinks via the nearest existing ancestor *before* checking the self-protection fence or Mangle rules.
- **I2 — Fail-Closed PreToolUse Gate & Self-Protection Fence:** `runGatePreToolUse` (`nektar/cmd/nektar/gate_cmd.go:562`) rejects empty/malformed stdin, missing credentials, unreachable `:18420`, and any read/write targeting `.cred.json`, `.identity.json`, `.env`, or hook configs (`isSelfProtectedGateTarget`, `:621`). Bare permissive `ilang_mode` (`M1..M4`) from callers is ignored (`queryGateJudge`, `:512`).
- **I3 — Fail-Closed Secret Door Harvest & Push Scrub:** `CheckPushSecretSafety` (`nektar-memory/internal/doors/doors.go:135`) blocks plaintext `.env` / `env/ledger.env` and unharvested vendor tokens (`ErrPlaintextSecretRefused`) while allowing `> [!LOCK]` blocks through to **Locked Vault** siphoning; `HarvestMarkdownMap` (`harvest.go:220`) seals secrets into `bsecret://`, zeros raw buffers (`core.ZeroBytes`), and stores zero plaintext in `HarvestReport`.
- **I4 — Zero-Trusted-Boolean Governed Door Unlock:** `VerifyMemberAndLookup` (`nektar-memory/internal/doors/doors.go:523`) verifies active device hall membership + `RevocationSMTRoot` *before* decryption, and `ResolveOrPinDoorOwnerPub` / `AdvanceDoorHandoffSeqFloor` (`nektar/internal/judge/door_gate.go:130, 175`) pin the owner key and ratchet `handoff_seq` server-side so unprivileged callers can never override the owner key or replay old `::PROGRESS` blocks.
- **I5 — Bounded Pre-Hook Latency & Stale-Note Suppression:** `DefaultPreHookTimeout = 140ms` and `MaxInjectedContextBytes = 1800` (`nektar-memory/internal/hooks/runner.go:29-33`) keep IDE hooks invisible and suppress `FreshnessStale` deleted-file notes (`:151`) from prompt injection.

## Silent Trade-Offs ("Why Not X?")

- **Fail-Open Prefetch (`<140 ms`) vs. Fail-Closed Enforcement (`nektar gate`):** Memory context prefetch (`hooks/runner.go:29`) fails open on timeout so typing never freezes, whereas destructive tool gating (`cmd/nektar/gate_cmd.go:536`) and governed **Secret Door** unlocks (`doors.go:40`) **always** fail closed if the **Immune System** (`:18420`) is unreachable.
- **Safe `.env.example` Template Carve-Out (`gate_cmd.go:283`):** `.env.example`/`.sample`/`.template` rewrite to `dotenv.*` during target classification so agents can document templates without weakening the hard `.env` secret ban.

## Execution Spine

1. **Hook Entry:** Agent fires `PreToolUse` JSON into `runGatePreToolUse` (`cmd/nektar/gate_cmd.go:562`) → `normalizeGatePayload` (`:293`).
2. **AST + Symlink Unwrap:** `resolveGateSymlinks` (`:122`) + `shellcanon.Analyze` (`shellcanon/canonicalize.go:68`) decompose compound commands and redirects into atomic `SubActions`.
3. **Fence & Adjudicate:** Self-protection fence (`:621`) blocks credential/hook tampering locally; `queryGateJudge` (`:487`) evaluates every sub-action at `:18420` (`/v1/adjudicate`).
4. **Secret Door Unlock (When Needed):** `VerifyMemberAndLookup` (`doors.go:523`) + `/v1/doors/adjudicate` (`door_gate.go:251`) verify active device, `handoff_seq` floor, and single-use `Top` Door OTP/grant before resolving `bsecret://` strictly in RAM.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Legitimate shell command blocked by `nektar gate` | `shellcanon.Analyze` (`canonicalize.go:68`) & `gate_cmd.go:664` (`DENIED` / `UNPROVABLE` stderr receipt) | Run `nektar rules` or `nektar verify <receipt>`; switch `-mode guardrail` if blocking only explicit `Public` bans |
| Door unlock rejected (`ERR_DOOR_OWNER_MISMATCH` or `ErrDeviceRevokedOrUnauthorized`) | `door_gate.go:138` (`door_pinned_owner_pub_v1:<space>`) & `doors.go:531` (`HallState.Devices`) | Re-enroll active device via `doors` hall or re-issue operator OTP; never weaken owner pin check |
