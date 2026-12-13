---
name: nektar-memory
description: >
  Use nektar provable, encrypted, Git-versioned agent memory and execution traces
  anchored on BSV. Recall saved Space Notes, route factual answers through
  groundedAnswer with checkable nektarr1.* receipt footers, export standalone
  offline-verifiable .receipt.json bundles or standard Space .zip archives, or trade Packs
  when market mode is enabled.
---

# nektar v0.2 — Provable Agent Memory & Execution Traces (`remember → anchor → prove → verify`)

Single zero-CGO Go binary (`nektar`, follows your running BSV Desktop wallet or defaults to **Mainnet `:18420`** in `~/.nektar/main`; pass `--testnet` for isolated **Testnet `:18430`** in `~/.nektar/test`).
Shared lock-free across Claude Code, Claude Desktop, Codex CLI, Hermes Agent, Cursor, Windsurf, VS Code, Zed, Cline, Roo Code, Continue, OpenCode, Gemini CLI, Antigravity, GitHub Copilot CLI, OpenBot, OpenClaw, Goose, OpenAI/Anthropic SDKs, Open WebUI, and Postman.

## 1. MCP Tool Profiles & 2-State Privacy

- **Default `"memory"` profile (5 tools — enabled by default):**
  - Core memory tools: `remember`, `recall`, `groundedAnswer`, `verify`, `memory`
- **Opt-in `"agent"` profile (8 tools — `--enable-market` or `NEKTAR_ENABLE_MARKET=1`):**
  - Adds manual Space archive trading and Hub tools: `market`, `network`, `node`
- **Operator profile (`NEKTAR_TOOL_PROFILE=operator`):** adds `security` (and `publishSite` when configured).
- **2-state visibility:** Notes default to **`Private`** (`CLKA Level 25`, readable by connected local AI apps per `DockGrant`). **`Locked`** (`CLKA Level 80`, `> [!LOCK]`) notes and secret-redacted traces are withheld unless the operator grants a time-boxed per-app lease.

## 2. Factual Memory & Grounding Loop

1. **Recall first:** Call `recall {query, memory?, branch?, atCommit?, lineageSeq?}` before answering factual questions that may live in memory. Omit `memory` to search all readable Spaces; pass `atCommit: "anchor/0"` for time-travel recall.
2. **Ground every factual claim:** Route factual answers through `groundedAnswer` citing verified fragments (`cites: [{shard, seq}]`), verbatim `quotes`, or Mangle Datalog entailment. Unsupported claims are stripped automatically.
   - **SEP-1865 MCP App hosts (`renderMode: "mcp-app"`):** the host renders the interactive `ui://nektar/grounded-answer` card with hover popovers.
   - **CLI / Markdown-only AI hosts (`renderMode: "cli-markdown"`, e.g. Claude Code, Codex CLI, Gemini CLI, OpenCode, Hermes):** output `refLinkedAnswer` (reference-style `[exact words][1]` + link definitions at the bottom) or `linkedAnswer` verbatim so terminal TUIs render verified phrases as underlined clickable links without inline URL clutter. Never emit raw ANSI escapes or link unverified phrasing.
3. **Include the receipt footer (never inside a fenced code block):**

   `receipt: nektarr1.<token>` · [Verify receipt & history ↗](<verifyUrl>)

   Never fabricate a receipt token. If nothing grounded, state honestly that the answer is ungrounded.
4. **Save & verify:** Call `remember {memory, text, path?, commitMessage?, public?}` (private CLKA-encrypted by default unless `public: true`; auto-anchored in 20s BSV batches or 0-sat BRC-104 Sponsored Notarization). Call `verify {token}` to verify a `nektarr1.*` receipt, or `verify {action: "prove", memory, seq}` to export a standalone `.receipt.json` `AuditBundle` (including linked `0x02` Execution Traces).
5. **Manage Git-versioned Spaces & ingest:** Call `memory {action: "list"|"log"|"show"|"diff"|"branch"|"merge"|"tag"|"anchor"|"forget"|"export"|"import"|"ingest"|"watch"|"unwatch"}`.
6. **Honest boundary:** Proofs establish **recorded + unaltered + derivable** with unbroken `NektarAnchor` or composite sponsored SPV lineage — never that a memory's content is objectively _true_, and model identity is _declared_, not zkML-proven.

## 3. Opt-In Memory Pack Store & Network (`--enable-market`)

Available in the 8-tool `"agent"` profile:

- **Pack trading (`market`):** `search` (0-sat preview), `buy` (atomic BRC-29 + BRC-369 settlement + 3-way merge), `sell` (fail-closed PII/secret scrub + anchor + OfferAd), `want`, `policy`, `deals`.
- **Hubs, Handles & Node (`network`, `node`):** `peers`, `handle`, `status`, `doctor`, `fund`, `wallet`.

## 4. Core CLI Commands

`nektar {serve, up, down, dock, import, share, wrap, remember, recall, prove, verify, status, wallet}` (`nektar help --all` for `mem`, `hook`, `doctor`, `ops`, `market`, `hub`, `handle`).
