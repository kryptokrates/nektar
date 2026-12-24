---
subsystem: nektar-memory/internal/judgebridge + nektar/cmd/nektar/companion_autostart + nektar/internal/server/mcp_bridge
status: calibrated
owner: founder
updated: 2026-12-22
---

# Cross-Repo Seam: Loopback Companion Bridge (`:18420` ↔ `:18422`) — Intent & 3am Spec Card

*Product terms (Memory, Rules, `nektarr1.*` receipts): `00` §8 glossary. The two daemons: `nektar` = Rules (`:18420`), `nektar-memory` = Memory (`:18422`).*

## User Story (Why You'd Care)

- **Who:** You run `nektar up` once and connect `Claude Code`, `Cursor`, `Codex`, `Gemini`, and `Hermes` simultaneously.
- **Pain:** Multiple agent processes fighting over one SQLite file corrupt or lock local state, while cross-network Mainnet/Testnet cross-talk or missing policy gates silently weaken your **Rules**.
- **Outcome:** One loopback daemon pair (`nektar` `:18420` + `nektar-memory` `:18422`) shares one **Memory** across every client with zero SQLite contention, strict network matching, and fail-closed policy gating.

## Goal (Plain-English Why)

Keep **Memory** (`nektar-memory`) and **Rules** (`nektar`) cleanly decoupled across repositories (`TestArchForbiddenImportsAndSymbols` / `TestArchDRYAndPurityBoundaries`) while uniting them at runtime over authenticated loopback HTTP (`127.0.0.1`) with zero split-brain DB creation, zero infinite forwarding loops, and fail-closed policy enforcement.

## Hard Invariants (Must Never Break)

- **I1 — Loopback-Only Auto-Start & Default-Armed Policy Gate:** The companion spawns only on loopback, never inherits parent tokens, and arms the policy gate by default.
  - Mechanism: `startMemoryCompanionAuto` (`nektar/cmd/nektar/companion_autostart.go:20`) rejects non-loopback `NEKTAR_MEMORY_URL` hosts (`:38`), strips parent `NEKTAR_HTTP_TOKEN` / `NEKTAR_OPERATOR_TOKEN` from child env (`:78`), and passes `-require-judge-gate` by default (`:57`) unless `NEKTAR_NO_JUDGE_GATE=1` is explicitly set.
- **I2 — Fail-Closed `CheckPolicyGate` & Zero-Trust `::JUDGE` Bridge:** The pre-write verdict call fails closed on any non-`PROVEN` verdict or unreachable Rules daemon; `::JUDGE` governance attributes forward raw for server-side re-verification — never trusted booleans.
  - Mechanism: `Client.CheckPolicyGate` (`nektar-memory/internal/judgebridge/client.go:478`) fails closed on missing URL, timeout, or non-`"PROVEN"` (`:510`); `AttachILangTightenAttrs` (`:132`) forwards raw `::JUDGE{v5.0}` blocks (synthesizing restrictive `M8` on forged `M:` headers); `AdjudicateDoorUnlock` (`:615`) fails closed whenever `:18420` is unreachable.
- **I3 — Cross-Daemon Verification Loop Breaker:** The two daemons can never enter an infinite recursion loop verifying an unknown receipt token.
  - Mechanism: `VerifyRemote` (`nektar-memory/internal/judgebridge/client.go:517`) sets `HeaderNoCompanionForward` (`X-Nektar-No-Companion-Forward: 1`, `:330, 520`) so `:18420` and `:18422` never forward the same `nektarr1.*` token back and forth.
- **I4 — Atomic PID-Checked Daemon Discovery & Cross-Network Guard:** Discovery files (`daemon.json`/`active-daemon.json` telling clients which daemon is live) are atomic and PID-checked; temp/test dirs and wrong networks are refused.
  - Mechanism: `WriteDaemonInfo` (`nektar/internal/server/mcp_bridge.go:100`) writes `daemon.json` atomically (`0600`), `WriteActiveDaemonPointer` (`:131`) skips temp/isolated dirs (`NEKTAR_ISOLATED_DAEMON=1`), `detectLiveDaemonAtFile` (`:163`) rejects non-loopback URLs and stale PID mismatches (`:202`), and `verifyDaemonNetworkMatch` (`:430`) aborts on `ErrCrossNetworkArtifact` (`main` vs `testnet`).

## Silent Trade-Offs ("Why Not X?")

- **Two Loopback Binaries over Single Monolithic Binary:** Compiling Markdown/FTS5/UI/hook dependencies into `nektar` would bloat the formal **Rules** trust boundary (`arch_test.go:161`). Process separation + `judgebridge` HTTP keeps `nektar` formal-only while `nektar up` hides the two-process seam completely.
- **Windows Temp-Dir Lock Guard (`companion_autostart.go:21`):** Isolated Windows E2E tests pass `NEKTAR_NO_MEMORY=1` (or `ephemeral`) so an untracked `nektar-memory.exe` child never holds `t.TempDir()` open after test teardown.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** Daemon pairing/autostart, discovery files, the `judgebridge` loopback client, MCP stdio fan-in, clean shutdown.
- **Must NOT touch:** Note storage internals (card `01`), rule evaluation (card `02`), non-loopback binding.
- **At the wall:** If a feature needs a non-loopback listener or cross-repo storage access, stop and escalate — never bind beyond `127.0.0.1`.

## Execution Spine

1. **Boot & Pair:** `nektar up` / `serve` writes `<dataDir>/daemon.json` (`mcp_bridge.go:100`) and calls `startMemoryCompanionAuto` (`companion_autostart.go:20`) spawning `nektar-memory serve -addr 127.0.0.1:18422 -judge-url http://127.0.0.1:18420 -require-judge-gate`.
2. **MCP Stdio Fan-In:** Connected IDEs run `nektar mcp`, which discovers the live daemon via `DetectAnyLiveDaemon` (`mcp_bridge.go:219`), checks `verifyDaemonNetworkMatch` (`:430`), and multiplexes JSON-RPC over loopback HTTP (`postBridgeLine`, `:379`).
3. **Governed Write & Mirror:** `nektar-memory` checks `Judge.CheckPolicyGate` (`judgebridge/client.go:478`) before mutating governed paths and mirrors `Public` / `Working Memory` declarations via `SyncFacts` / `SyncVerifiedILang` (`:408, 443`).
4. **Clean Shutdown:** Canceling `nektar` signals `os.Interrupt` to `nektar-memory` with a `1.5s` kill deadline (`companion_autostart.go:109`) and removes `daemon.json` only if owned by the exiting PID (`mcp_bridge.go:153`).

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Writes in `nektar-memory` fail with `policy gate ... failed closed`|`judgebridge/client.go:478` & `nektar status` (`:18420` health)|Restart `nektar up` so `:18420` is reachable, or inspect base `Public`-zone bans in `governance` shard|
|CLI / MCP hits wrong network (`ErrCrossNetworkArtifact`)|`~/.nektar/active-profile.json`, `active-daemon.json` & `mcp_bridge.go:430`|Pass explicit `--mainnet` / `--testnet` or restart `nektar down && nektar up` on the intended network|
