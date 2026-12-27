# Integrating Agents with Nektar — Headless MCP, Gate & Proof Verification

Connect any MCP-capable AI agent to the **Nektar Memory & Rules** (`assert → rule → adjudicate → verify`) and `nektar gate` PreToolUse blocker using a single zero-CGO Go binary (`nektar`).

> **Honesty Rule:** A verified proof (`nektarr1.*` or `.receipt.json`) proves a verdict was **recorded, unaltered, and derivable** from the locked Rules by consensus block time — never that an external premise is objectively true.

---

## 1. Start the Headless Nektar Rules Daemon

```sh
# Foreground headless daemon (follows BSV Wallet or defaults to Mainnet http://127.0.0.1:18420, ~/.nektar/main; pass --testnet for :18430)
nektar serve

# Or detached background daemon
nektar up
```

By default, `nektar serve` and `nektar up`:
- Default to Mainnet (`~/.nektar/main`, `:18420`). Local Rules commits, adjudications, and 0-sat BRC-104 Sponsored Notarization work free at **0 sats**.
- Flush dirty Rules into on-chain BSV Merkle batch anchors every **20 seconds** (`NEKTAR_ANCHOR_CADENCE_SEC=20`).
- Expose the headless **3-tool Rules MCP profile** (`rules`, `adjudicate`, `verify`) at `http://127.0.0.1:18420/mcp` (or `:18430/mcp` on Testnet) and the unified **9-tool Memory + Rules** stdio bridge via `nektar mcp` (set `NEKTAR_TOOL_PROFILE=operator` to add `network`, `node`, `security`).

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

Supported `--client` targets (22 clients): `auto`, `claude`, `claude-desktop`, `cursor`, `vscode`, `codex`, `devin`, `antigravity`, `windsurf`, `zed`, `cline`, `roo-code`, `continue`, `opencode`, `gemini`, `copilot`, `hermes`, `openclaw`, `goose`, `openbot`, `openai`, `open-webui`, `postman`.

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

- **Claude Code (`nektar dock claude`):** Wires `~/.claude.json` (`mcpServers.nektar`), native Go lifecycle hooks in `~/.claude/settings.json` (`SessionStart`, `UserPromptSubmit` with 250ms fail-open budget, `PostToolUse` `Bash`, and `Stop` proof verification via `nektar hook ... --client claude`), and `~/.claude/skills/nektar-memory/SKILL.md`. If Nektar's native Claude Code plugin is already installed (`~/.claude/plugins/installed_plugins.json`), duplicate `settings.json` hooks are skipped/cleaned up automatically. Pass `--no-hooks` for MCP-only mode.
- **OpenAI Codex CLI (`nektar dock codex`):** Non-destructively merges `[mcp_servers.nektar]` and top-level `notify` proof verification into `~/.codex/config.toml` (validated with `go-toml/v2`), wires native `~/.codex/hooks.json` (`SessionStart` + `UserPromptSubmit` via `nektar hook ... --client codex`), and installs `~/.codex/skills/nektar-memory/SKILL.md`.
- **Cursor (`nektar dock cursor`):** Wires `~/.cursor/mcp.json`, Cursor v1 hooks in `~/.cursor/hooks.json` (`beforeSubmitPrompt` returning `{"continue":true}`, `afterAgentResponse` proof check, and `stop` outcome), an `alwaysApply` rule in `~/.cursor/rules/nektar-memory.mdc`, and automatically un-disables `nektar` in Cursor's per-project `mcp-disabled.json`.
- **Gemini CLI (`nektar dock gemini`):** Wires `mcpServers.nektar` and `SessionStart`/`AfterAgent` hooks into `~/.gemini/settings.json` (or install natively via `gemini extensions install`).
- **Hermes Agent (`nektar dock hermes`):** Merges `mcp_servers.nektar` and native `hooks:` (`pre_tool_call`, `pre_llm_call`, `post_tool_call`, `on_session_end`) into `config.yaml`, pre-seeds `shell-hooks-allowlist.json`, removes retired Python plugins, and installs `skills/nektar-memory/SKILL.md`.
- **OpenClaw (`nektar dock openclaw`):** Defaults to conflict-free `mcp.servers.nektar` + `~/.openclaw/skills/nektar-memory/SKILL.md` so any existing `plugins.slots.memory` plugin is preserved. Pass `--native-slot` to install the embedded L3 memory-slot plugin (`~/.openclaw/plugins/nektar/` + `plugins.slots.memory: "nektar-memory"`).
- **OpenBot (`nektar dock openbot`):** Installs `~/.agents/skills/nektar-memory/SKILL.md` (read natively by OpenBot) and generates `~/.nektar/openbot-mcp.json` for manual import in OpenBot Settings → MCP. Reports honest `skill only` status until live MCP traffic is observed.

---

## 3. Unified 9-Tool Memory + Rules MCP Surface (`nektar mcp`)

`nektar mcp` multiplexes Memory (`:18422`) and Rules (`:18420`) over stdio into **9 focused MCP tools** supporting one-word Access Levels (`Context` · `Public` · `Vault`; wire `context`, `public`, `vault`), canonical Epistemic Strata (`Primary` · `Verified` · `Unverified`; `stratum`: `primary`, `verified`, `agent`), and 100%-complete `SweepCoverageProof` document audits:

| MCP Tool | Subsystem | Purpose |
|---|---|---|
| `remember` | Memory (`:18422`) | Save, supersede (`supersedes`), refine (`refines` linking AI notes to immutable `Primary` records), or rule out (`exclude=true`) encrypted Memory Fragments (`> [!LOCK]` auto-routes to `Vault`). |
| `recall` | Memory (`:18422`) | Focused `<5 ms` subgraph search (`mode="focused"`) or snapshot-pinned 100%-complete sweeps (`mode="exhaustive"` / `read_exhaustive`, `cursor`, `partition`, `unmatchedRefs`) filtered by `stratum` (`primary` \| `verified` \| `agent`) with `<2 ms` Contextual Drift checks. |
| `groundedAnswer` | Memory (`:18422`) | Verify verbatim `claims[]` (`space#seq` citations) and optional `sweepScope` (`{space, stratum, setDigest}`) completeness witnesses, returning a `nektarr1.*` Reconstructive Certificate (with CBOR Key `29` `SweepCoverageProof`). |
| `spaces` | Memory (`:18422`) | List/read Spaces, manage Git branches/diffs/merges, inspect `Refines` lineage graphs, sessions, `pin_authority`, `ingest`, and `materialize`. |
| `hygiene` | Memory (`:18422`) | Curate & audit Memory (`summary`, `verify_workspace`, 5m `undo`/`list_undo`, `confirm`/`refute`/`forget` [fail-closed on `Primary` for AI callers], `doors` `bsecret://` Vault handles, `consolidate`, `clients`, `audit`, `sync`). |
| `handoff` | Memory (`:18422`) | Cross-agent & cross-user transfer (`share` / `share_preview` / `adopt` `MemoryPacket` Delegated Graph Instances, `issue_keyring` / `revoke_keyring` / `rotate_epoch` `KeyRing` licenses, `boot_packet`, `promote_to_judge`). |
| `rules` | Rules (`:18420`) | List/inspect Rules by `space`, draft plain-English DNF Rules (`rule_schema`, `draft_rule`), author ground Mangle atoms (`add_facts`) and stratified rules (`add_rules`) with base `Public`-level prohibition monotonicity, or export scoped `nektar-lawbook/json` snapshots (`export_json`). |
| `adjudicate` | Rules (`:18420`) | Run pure keyless CLKA/GGM Rules adjudication (`1..32` `queries[]`) in a `space`, emitting strictly `PROVEN`, `DENIED`, or `UNPROVABLE` + `nektarr1.*` proof and `TruthNote`. |
| `verify` | Rules (`:18420`) | Offline verifier for `nektarr1.*` / `nektarp1.*` tokens (including `SweepCoverageProof`), PR proof `markdown`, `.receipt.json` Reconstructive Certificates (`AuditBundle`), `MemoryPacket` JSON, `instance_dag`, and signed `nektar-lawbook/json` snapshots. |

---

## 4. Producing & Verifying Standalone `.receipt.json` Proofs

Third parties (customers, compliance auditors, CI pipelines) can verify an exported `.receipt.json` `AuditBundle` with **zero SQLite database, zero running daemon, and zero trust in the operator**:

```sh
nektar assert -space finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'
nektar rule -space finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'
nektar adjudicate -space finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json
nektar verify verdict.receipt.json
```

### HTTP Verification Endpoints

- `POST /v1/verify/bundle` — Accepts raw `.receipt.json` (`AuditBundle`) or `{"bundle": {...}}` (up to 8 MiB) and returns SPV + derivation verdict JSON.
- `POST /v1/verify/lawbook` — Offline verification and optional query replay of signed `nektar-lawbook/json` Rules snapshots.
- `GET /v1/verify/{token}` & `POST /v1/verify` — Inspect a `nektarr1.*` proof token on the issuing node (renders a self-contained local HTML status card for browser `Accept: text/html` requests, JSON for APIs).
- `POST /v1/adjudicate`, `POST /v1/lawbook/{space}/facts`, `POST /v1/lawbook/{space}/rules` — Direct JSON REST equivalents of the Rules loop.
