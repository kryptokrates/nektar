# Adapters — 3-Tier Universal Agent Hooking

MCP alone is pull-only: without lifecycle hooks or handshake context, agents often skip `recall` at session start and lose tool-execution lineage when a session closes.

Nektar solves this across **21 AI apps & SDKs** with a pure-Go **3-Tier Universal Hooking Engine** (`internal/hooks`, `internal/dock`, `internal/server/mcp.go`):

| Tier | Mechanism | Coverage | What happens automatically |
|---|---|---|---|
| **Tier 1** | **Native Lifecycle Hooks (`agenthooks` + `goredact`)** | 10 coding agents: Claude Code, Cursor, Codex CLI, Gemini CLI, GitHub Copilot CLI, Windsurf, Cline, Roo Code, OpenCode, OpenClaw | `< 150 ms` fail-open pre-turn Space recall (`SessionStart`, `UserPromptSubmit`) + serialized hash-chained `0x02` `ClassTrace` capture (`PreToolUse`, `PostToolUse`, `Stop`) with pre-commit `goredact` secret scrubbing |
| **Tier 2** | **Dynamic MCP Handshake Pre-Seeding (`InitializeResult.Instructions`)** | All 21 MCP clients (including Claude Desktop, Zed, VS Code, Continue, Goose, Antigravity, Open WebUI, Postman) | Injects bounded (~1.5 KB) `personal` Space preferences on MCP handshake for non-hooked apps, while emitting a compact 1-line tool hint on hooked apps (`DockGrant.HooksWired`) to prevent double token burn |
| **Tier 3** | **Universal CLI Wrapper (`nektar wrap`)** | Any CLI agent, Aider session, Python/Node script, or CI job | `nektar wrap <space> -- <cmd>` injects `NEKTAR_CONTEXT` / `NEKTAR_MCP_URL` and records hash-chained command & git-diff `0x02` Execution Traces |

## Commands

```sh
# Auto-detect and wire MCP + Tier-1 lifecycle hooks across installed AI apps
nektar dock

# Inspect live connection, config drift, and hook health per client
nektar dock status

# Repo-scoped portable setup (.mcp.json + .agents/skills + .cursor/rules)
nektar dock --project

# Wrap any custom agent or script with Space context + 0x02 trace capture
nektar wrap project/nektar -- python agent.py
```

## Per-App Privacy & `Locked` (`> [!LOCK]`) Isolation

- Every docked client receives a dedicated HMAC-bound token (`nktd1.<client>.*`) governed by its `DockGrant` (`Apps` tab or `POST /v1/dock/grants`).
- **`Private` (`Level 25`, default):** Readable by connected local AI apps permitted by `AllowRW` / `AllowRO` Space patterns.
- **`Locked` (`Level 80`, `> [!LOCK]`):** Withheld from all AI apps by default; any hook trace containing credentials detected by `goredact` is redacted before hashing and auto-elevated to `Locked` (`Level 80`). Operators can grant a time-boxed per-app lease (`15m`, `1h`, or until revoked) from the `Apps` tab.
