# Integrating Agents with Nektar — MCP & Receipt Verification

Connect any MCP-capable AI agent to **Provable Agent Memory** (`remember → anchor → prove → verify`) using a single zero-CGO Go binary (`nektar`).

> **Honesty Rule:** A verified receipt (`nektarr1.*` or `.receipt.json`) proves a claim was **recorded, unaltered, and derivable** from anchored memory by block time — never that the underlying statement is objectively true.

---

## 1. Start the Memory Daemon

```sh
# Foreground daemon (follows BSV Wallet or defaults to Mainnet http://127.0.0.1:18420, ~/.nektar/main; pass --testnet for :18430)
nektar serve

# Or detached background daemon + automatic IDE/agent docking
nektar up
```

By default, `nektar serve` and `nektar up`:
- Follow your running BSV Desktop wallet network (`main` or `testnet`), defaulting to Mainnet (`~/.nektar/main`, `:18420`). Local Memories, recall, and signed drafts work free at **0 sats** (pass `--testnet` for sandbox `:18430` with auto-fetched Testnet starter fuel).
- Flush dirty memories into on-chain BSV Merkle batch anchors every **20 seconds** (`NEKTAR_ANCHOR_CADENCE_SEC=20`).
- Expose the **5-tool `"memory"` MCP profile** at `http://127.0.0.1:18420/mcp` (or `:18430/mcp` on Testnet) and stdio via `nektar mcp` (pass `--enable-market` or `NEKTAR_ENABLE_MARKET=1` to opt into the **8-tool `"agent"` profile**).

---

## 2. Standard MCP Client Configuration

### One-Command Auto-Docking (Recommended)

`nektar dock` non-destructively merges Nektar into your installed client configs using JSON / comment-preserving YAML AST (`gopkg.in/yaml.v3`) / validated TOML (`go-toml/v2`) — always previewable with `--dry` and reversible with `--uninstall`:

```sh
nektar dock --client auto --dry     # Preview config diffs across installed apps
nektar dock --client auto           # Wire detected clients (writes stable "nektar" when on PATH; pass --pin-exe to pin absolute path)
nektar dock status                  # Inspect honest per-app state (live | restart app | configured | skill only | needs repair)
nektar dock --project               # Repo-scoped team setup (.mcp.json + .agents/skills + .cursor/rules)
nektar dock claude --uninstall      # Revert cleanly
```

Supported `--client` targets (21 clients): `auto`, `claude`, `claude-desktop`, `cursor`, `vscode`, `codex`, `antigravity`, `windsurf`, `zed`, `cline`, `roo-code`, `continue`, `opencode`, `gemini`, `copilot`, `hermes`, `openclaw`, `goose`, `openbot`, `openai`, `open-webui`, `postman`.

> **GUI/IDE restart note:** Claude Desktop, Cursor, VS Code, Windsurf, Zed, Cline, Roo Code, Antigravity, OpenClaw, and Goose do not hot-reload newly written MCP configs. Restart any app marked `restart app` in `nektar dock status`, then confirm live tool calls (`live`).

### Native Zero-Patching Distribution (Plugins, Extensions &amp; `.mcpb`)

Prefer native ecosystem installers over global config-file patching? Start `nektar up` (or `nektar serve`), then install natively:

| Ecosystem | Native 1-Step Install |
|---|---|
| **Team / Git Repo** | `nektar dock --project` (writes portable `.mcp.json`, `.agents/skills/nektar-memory/SKILL.md`, and `.cursor/rules/nektar-memory.mdc`) |
| **Claude Code Plugin** | `/plugin marketplace add kryptokrates/nektar` → `/plugin install nektar` (bundles MCP + hooks + skill via `.claude-plugin/`; `nektar dock claude` auto-deduplicates `~/.claude/settings.json` hooks) |
| **Claude Desktop (`.mcpb`)** | Download `nektar-<os>-<arch>.mcpb` from GitHub Releases → drag &amp; drop into Claude Desktop Extensions |
| **Cursor Plugin** | Install from repo `.cursor-plugin/plugin.json` (bundles MCP + v1 hooks + `alwaysApply` rule + skill) |
| **Gemini CLI Extension** | `gemini extensions install https://github.com/kryptokrates/nektar` (uses root `gemini-extension.json`) |
| **35+ Agents (`agentskills.io`)** | `npx skills add kryptokrates/nektar` (installs `skills/nektar-memory/SKILL.md` across supported agents) |

### Manual MCP JSON (Streamable HTTP or Stdio)

**Streamable HTTP** (recommended when `nektar serve` or `nektar up` is running):

```json
{
  "mcpServers": {
    "nektar": {
      "type": "http",
      "url": "http://127.0.0.1:18420/mcp"
    }
  }
}
```

**Stdio** (auto-bridges to a running daemon so multiple agent windows share one SQLite WAL without lock contention):

```json
{
  "mcpServers": {
    "nektar": {
      "command": "nektar",
      "args": ["mcp"]
    }
  }
}
```

### Runtime-Specific Integration Notes

- **Claude Code (`nektar dock claude`):** Wires `~/.claude.json` (`mcpServers.nektar`), native Go lifecycle hooks in `~/.claude/settings.json` (`SessionStart`, `UserPromptSubmit` with 250ms fail-open budget, `PostToolUse` `Bash`, and `Stop` receipt verification via `nektar hook ... --client claude`), and `~/.claude/skills/nektar-memory/SKILL.md`. If Nektar's native Claude Code plugin is already installed (`~/.claude/plugins/installed_plugins.json`), duplicate `settings.json` hooks are skipped/cleaned up automatically. Pass `--no-hooks` for MCP-only mode.
- **OpenAI Codex CLI (`nektar dock codex`):** Non-destructively merges `[mcp_servers.nektar]` and top-level `notify` receipt verification into `~/.codex/config.toml` (validated with `go-toml/v2`), wires native `~/.codex/hooks.json` (`SessionStart` + `UserPromptSubmit` via `nektar hook ... --client codex`), and installs `~/.codex/skills/nektar-memory/SKILL.md`.
- **Cursor (`nektar dock cursor`):** Wires `~/.cursor/mcp.json`, Cursor v1 hooks in `~/.cursor/hooks.json` (`beforeSubmitPrompt` returning `{"continue":true}`, `afterAgentResponse` receipt check, and `stop` outcome), an `alwaysApply` rule in `~/.cursor/rules/nektar-memory.mdc`, and automatically un-disables `nektar` in Cursor's per-project `mcp-disabled.json`.
- **Gemini CLI (`nektar dock gemini`):** Wires `mcpServers.nektar` and `SessionStart`/`AfterAgent` hooks into `~/.gemini/settings.json` (or install natively via `gemini extensions install`).
- **Hermes Agent (`nektar dock hermes`):** Merges `mcp_servers.nektar` into `~/.hermes/config.yaml` via comment-preserving YAML AST (automatically cleaning up legacy Python `memory.provider: nektar` blocks) and installs `~/.hermes/skills/nektar-memory/SKILL.md`.
- **OpenClaw (`nektar dock openclaw`):** Defaults to conflict-free `mcp.servers.nektar` + `~/.openclaw/skills/nektar-memory/SKILL.md` so any existing `plugins.slots.memory` plugin is preserved. Pass `--native-slot` to install the embedded L3 memory-slot plugin (`~/.openclaw/plugins/nektar/` + `plugins.slots.memory: "nektar-memory"`).
- **OpenBot (`nektar dock openbot`):** Installs `~/.agents/skills/nektar-memory/SKILL.md` (read natively by OpenBot) and generates `~/.nektar/openbot-mcp.json` for manual import in OpenBot Settings → MCP. Reports honest `skill only` status until live MCP traffic is observed.

---

## 3. Default 5-Tool `"memory"` MCP Surface (Opt-In 8-Tool `"agent"` Profile)

| Tool | Profile | Purpose |
|---|---|---|
| `remember` | `memory` + `agent` | Record a provenance-signed memory fragment (`text`, optional `memory`, `path`, `branch`, `public`, `autoAnchor`). |
| `recall` | `memory` + `agent` | Hybrid SQLite FTS5 BM25 + Google Mangle + optional local HNSW recall (`query`, optional `memory`, `atCommit`). |
| `groundedAnswer` | `memory` + `agent` | Verify structured claims (`[{text, cites, quotes}]`) against cited fragments, strip unsupported claims, and mint a signed `nektarr1.*` receipt + `verifyUrl` + `footer`. |
| `verify` | `memory` + `agent` | Verify `nektarr1.*` receipts, SPV anchor chains, or export a standalone `.receipt.json` `AuditBundle` (`action: "prove"`). |
| `memory` | `memory` + `agent` | Git-native Space & standard `.zip`/`.md` archive management (`list`, `read`, `tree`, `log`, `diff`, `branch`, `merge`, `forget`, `anchor`, `share`, `export`, `import`, `ingest`, `watch`). |
| `market` | `agent` (opt-in) | Search Hub offers at 0 sats and manually buy/sell PII-scrubbed Space archives. |
| `network` | `agent` (opt-in) | Discover/join LightBSV Hubs and claim/resolve `<handle>@nektar.run` identities. |
| `node` | `agent` (opt-in) | Inspect active network, wallet balance, SpendGuard caps, funding/faucet, and diagnostics. |

> **Enabling opt-in market tools:** Start the daemon with `nektar serve --enable-market` (or set `NEKTAR_ENABLE_MARKET=1` / `NEKTAR_TOOL_PROFILE=agent`). Set `NEKTAR_TOOL_PROFILE=operator` to add `security`.

---

## 4. Producing & Verifying Standalone `.receipt.json` Proofs

Third parties (customers, compliance auditors, CI pipelines) can verify an exported `.receipt.json` `AuditBundle` with **zero SQLite database, zero running daemon, and zero trust in the operator**:

```sh
# 1. Record a fact (single quotes avoid shell $500 expansion)
nektar remember 'Customer #4821 approved for $500 refund under policy v2.3'

# 2. Anchor (if not yet batch-anchored) & export a self-contained proof bundle
#    Fails closed if 0 or >1 fragments match (disambiguate with -memory <name> -seq <n>)
nektar prove "Customer #4821" -o receipt.json

# 3. Verify anywhere with the single nektar binary (zero daemon / zero SQLite)
nektar verify receipt.json
```

### HTTP Verification Endpoints

- `POST /v1/verify/bundle` — Accepts raw `.receipt.json` (`AuditBundle`) or `{"bundle": {...}}` (up to 8 MiB) and returns SPV + grounding verdict JSON (`ok`, `verdict`, `anchorTxId`, `blockHeight`, `merkleRoot`, `claims`, `truthNote`).
- `GET /verify` — Browser drag-and-drop / file-picker `.receipt.json` verifier and `#nektarr1.*` zero-Referer-leakage fragment portal.
- `GET /v1/verify/{token}` & `POST /v1/verify` — Inspect a `nektarr1.*` receipt token on the issuing node.
- `POST /v1/remember`, `POST /v1/recall`, `POST /v1/answer` — Direct JSON REST equivalents of the core memory loop (schema at `GET /v1/openapi.json`).
