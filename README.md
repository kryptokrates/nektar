<p align="center">
  <a href="https://nektar.run">
    <img src="logo.svg" width="88" alt="Nektar logo" />
  </a>
</p>

<h1 align="center">nektar</h1>

<p align="center">
  <strong>Private memory &amp; verifiable execution traces across all your AI apps — with offline cryptographic receipts.</strong>
</p>

<p align="center">
  One static zero-CGO Go binary &middot; Local SQLite + Git Spaces &middot; 21 AI apps &middot; Automatic Bitcoin (BSV) Merkle notarization
</p>

<p align="center">
  <a href="https://github.com/kryptokrates/nektar/actions/workflows/ci.yml"><img src="https://github.com/kryptokrates/nektar/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/kryptokrates/nektar/releases"><img src="https://img.shields.io/github/v/release/kryptokrates/nektar?color=f7991b&label=Release" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Go-1.27%20Zero--CGO-00ADD8?logo=go&logoColor=white" alt="Go 1.27 Zero-CGO" />
  <img src="https://img.shields.io/badge/MCP-Native-111827" alt="MCP Native" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-16a34a" alt="MIT License" /></a>
  <a href="https://nektar.run"><img src="https://img.shields.io/badge/Web-nektar.run-221e1d" alt="nektar.run" /></a>
</p>

<p align="center">
  <a href="#quickstart">Quickstart</a> &middot;
  <a href="#rescue-existing-memories--chat-exports">Import</a> &middot;
  <a href="#tamper-detection-in-10-seconds">Tamper Test</a> &middot;
  <a href="#universal-3-tier-agent-hooking">21 AI Apps</a> &middot;
  <a href="#cli-reference">CLI</a> &middot;
  <a href="#security-custody--honesty-rule">Security</a> &middot;
  <a href="https://nektar.run/docs/">Docs</a>
</p>

<p align="center">
  <a href="https://nektar.run/verify">
    <img src="site/og-card.jpg" width="760" alt="Nektar — Portable Notes, Execution Traces & Offline Receipt Verification" />
  </a>
</p>

---

## Why Nektar?

Every AI tool locks your preferences, project decisions, and session history inside its own silo — and plain Markdown files or cloud memory APIs give you text, **never proof**.

**Nektar** runs silently on your machine (`127.0.0.1:18420`, single ~27 MB zero-CGO Go binary, zero Docker, zero cloud account) as invisible local memory infrastructure built on [arXiv:2506.13246](https://arxiv.org/abs/2506.13246):

- **The Filing Cabinet (`Spaces` — `0x01` Notes):** Encrypted-by-default (`clka-brc369-v3`), Git-versioned Spaces (`personal`, `project/<slug>`, custom topics) with branches, diffs, 3-way merges, and `atCommit` time-travel.
- **The Desk (Pre-Hook Prefetch):** Relevant Notes are surfaced automatically before each turn across Claude Code, Cursor, Codex, Gemini CLI, Windsurf, Claude Desktop, VS Code, and 14+ other AI apps — zero re-explaining when you switch tools.
- **The Flight Recorder (`0x02` Execution Traces):** Hash-chained Merkle Automaton transitions (`Input → Transition → Justified Output`, `PrevTraceHash`) capture tool calls, file diffs, and grounded citations with pre-commit `goredact` secret scrubbing and compressed Zstd side-storage.

| Capability | Markdown / Plain Git | Cloud Memory / Vector SaaS | **Nektar** |
|---|---|---|---|
| **Portability across AI apps** | Manual copy-paste per tool | Vendor lock-in | **1-command `nektar dock` across 21 AI apps + standard `.zip` / `.md` Space exports** |
| **Execution trace lineage** | Lost when terminal closes | Opaque server logs | **Hash-chained `0x02` `CanonicalTransition` steps linked to Notes** |
| **Tamper detection** | History can be edited or rebased | Operator controls DB rows | **1-byte change breaks Merkle + Bitcoin (BSV) SPV proof** |
| **Offline third-party audit** | No | Requires trusting vendor API | **Standalone ~2 KB `.receipt.json` (zero daemon, zero SQLite)** |
| **Secret isolation** | Every agent can `cat` disk files | Plaintext or cloud keys | **`Locked` (`> [!LOCK]`) siphoned off disk into CLKA `Level 80`** |
| **Zero-wallet onboarding** | Local files only | Paid API keys | **Free local mode + 0-sat Hub Sponsored Notarization (32-byte root only)** |

> Try a live receipt and flip a single byte in your browser with zero install at **[nektar.run/verify](https://nektar.run/verify)**.

---

## Quickstart

### 1. Install & Start

**macOS & Linux**
```sh
curl -fsSL https://nektar.run/install.sh | sh
```

**Windows (PowerShell)**
```powershell
irm https://nektar.run/install.ps1 | iex
```

**From source (Go 1.27+)** *(or verify signed `SHA256SUMS` + `SHA256SUMS.ed25519` on [GitHub Releases](https://github.com/kryptokrates/nektar/releases))*
```sh
go install github.com/kryptokrates/nektar/cmd/nektar@latest
nektar up
```

`nektar up` starts the local background daemon on `http://127.0.0.1:18420`, auto-docks your installed AI apps, and opens the calm 3-tab dashboard (**`Spaces · Apps · Verify`** — or `/welcome` on first run). Local Spaces, recall, traces, and signed receipts work immediately with **zero wallet setup and 0 sats**.

---

## Rescue Existing Memories & Chat Exports

Bring years of scattered context into encrypted local Spaces in seconds — **100% deterministic, zero LLM calls, zero network**:

```sh
# Auto-detect and import CLAUDE.md, AGENTS.md, .cursorrules, .windsurfrules, Codex & Memory MCP files
nektar import --scan

# Rescue ChatGPT Data Export (.zip / conversations.json) or Claude Data Export (.zip)
nektar import ~/Downloads/chatgpt-export.zip --space personal
nektar import ~/Downloads/claude-export.zip --space personal

# Package any Space into a standard, offline-verifiable .zip Space archive (Markdown + .nektar/proof.json; Locked notes never leave)
nektar share project/nektar -o nektar-context.zip
nektar share project/nektar --with-traces --dry-run
```

---

## Tamper Detection in 10 Seconds

Save a Note, export a self-contained proof, verify it offline — then flip **one byte** and watch verification fail closed:

```sh
# 1. Save a provenance-signed, encrypted Note
nektar remember 'Customer #4821 approved for $500 refund under policy v2.3'

# 2. Export a standalone proof bundle (fails closed if 0 or >1 records match)
nektar prove "Customer #4821" -o receipt.json

# 3. Verify offline — zero SQLite, zero daemon, zero trust in your server
nektar verify receipt.json
# ✓ GREEN · Verified & unaltered · Merkle SPV + grounding valid

# 4. Simulate a 1-byte post-hoc edit ($500 -> $900) and re-verify
sed -i.bak 's/\$500/\$900/' receipt.json
nektar verify receipt.json
# ✗ RED · AuditBundle hash / Merkle leaf mismatch (tampered)
```

*(Working air-gapped offline? Pass `--allow-unanchored` to `nektar prove` and verify drafts with `nektar verify --offline-structural receipt.json`. Pin production audits to Mainnet with `nektar verify -network main receipt.json`.)*

---

## Universal 3-Tier Agent Hooking

`nektar dock` wires **21 AI apps & SDKs** non-destructively (preview with `--dry`, revert with `--uninstall`) using a 3-tier continuity engine:

1. **Tier 1 — Native Lifecycle Pre-Hook & Post-Tool Trace Capture (10 agents):** Uses pure-Go normalized lifecycle adapters (`SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `Stop`) across Claude Code, Cursor, Codex CLI, Gemini CLI, GitHub Copilot CLI, Windsurf, Cline, Roo Code, OpenCode, and OpenClaw. Injects relevant Space Notes in `< 150 ms` (fail-open) and records serialized hash-chained `0x02` Execution Traces with pre-commit `goredact` secret scrubbing.
2. **Tier 2 — Dynamic MCP Handshake Pre-Seeding (all 21 MCP clients):** Gives MCP-only apps (Claude Desktop, Zed, VS Code, Continue, Goose, Antigravity, Open WebUI, Postman) automatic `personal` preference continuity via `InitializeResult.Instructions` while emitting compact 1-line hints on hooked clients to prevent double token burn.
3. **Tier 3 — Universal CLI Wrapper (`nektar wrap`):** Wrap any custom agent, Aider session, Python script, or CI job:
   ```sh
   nektar wrap project/payments -- python run_agent.py
   ```

```sh
nektar dock           # Auto-detect & wire installed AI apps + lifecycle hooks
nektar dock status    # Check live connection & hook status per app
nektar dock --project # Write repo-scoped .mcp.json + skills + Cursor rules
```

### 2-State Privacy: `Private` vs `Locked` (`> [!LOCK]`)

- **`Private` (Default — CLKA `Level 25`):** Encrypted at rest; readable by your connected local AI apps according to per-app `Spaces` read/write grants (`Apps` tab).
- **`Locked` (`> [!LOCK]` — CLKA `Level 80`):** Withheld from all AI apps, excluded from `.zip` / `.md` Space exports (`nektar share`), and automatically assigned whenever `goredact` detects credentials in an execution trace or `nektar mem watch` siphons a `> [!LOCK]` block off disk. Unlockable per app with a time-boxed lease (`15m`, `1h`, or until revoked).

---

## How Notarization & Custody Work

```mermaid
flowchart LR
  subgraph AI["21 Connected AI Apps"]
    T1["Tier 1 Hooks + Tier 2 MCP + nektar wrap"]
  end

  subgraph Local["Local Nektar Daemon (127.0.0.1:18420)"]
    MEM["Dual-Class Spaces: 0x01 Notes + 0x02 Traces"]
    CLKA["CLKA v3 Encryption + Mangle PolicyDAG"]
    ROOT["20s Double-SHA-256 Space Merkle Root"]
  end

  subgraph Chain["Bitcoin (BSV) SPV Notarization"]
    SPON["0-Sat Sponsored Hub Relay (32-Byte Root Only)"]
    SELF["Direct NektarAnchor Covenant (Embedded or BSV Desktop :3321)"]
    VER["Offline Verifier (nektar verify / nektar.run/verify WASM)"]
  end

  T1 -->|"recall / remember / groundedAnswer / trace"| MEM
  MEM --> CLKA --> ROOT
  ROOT -->|"Zero-wallet default"| SPON
  ROOT -->|"Funded wallet"| SELF
  SPON & SELF -->|"Composite or Direct BUMP + PoW Headers"| VER
```

- **Zero-Wallet Sponsored Notarization:** Unfunded nodes authenticate via BRC-104 and send **only a 32-byte `spaceMerkleRoot`** to `POST /v1/notarize/root` (zero plaintext or ciphertext ever leaves your machine), receiving a composite Merkle + BSV Mainnet SPV proof (`0x03`) verifiable offline.
- **Direct Self-Custody:** Funded nodes anchor directly via the Rúnar `NektarAnchor` singleton covenant using either the embedded pure-LightBSV SQLite wallet (`~/.nektar/main/wallet`) or non-custodial **BSV Desktop** (`--wallet client` on `127.0.0.1:3321`).

---

## CLI Reference

| Command | Description |
|---|---|
| `nektar up` / `down` | Start (detached background daemon + auto-dock) or stop Nektar (`--install-service` for login autostart). |
| `nektar serve` | Run the foreground daemon, 5-tool Memory MCP server, and 3-tab dashboard (`:18420`). |
| `nektar dock` | Wire Nektar + lifecycle hooks into 21 AI apps (`dock status`, `dock --project`). |
| `nektar import <src>` | Zero-LLM import from `--scan`, Space `.zip` archives, ChatGPT/Claude `.zip`, or Markdown files. |
| `nektar share <space>` | Export a secret-scrubbed, offline-verifiable Space `.zip` archive (Markdown + `.nektar/proof.json`) or flat `.md` (`--format zip\|md`, `--with-traces`, `--dry`). |
| `nektar wrap <space> -- <cmd>` | Run any CLI command or agent script with injected Space context and `0x02` execution trace capture. |
| `nektar remember <text>` | Save an encrypted, provenance-signed Note into a Space. |
| `nektar recall <query>` | Hybrid SQLite FTS5 BM25 + Google Mangle + Knowledge DAG + optional local HNSW recall. |
| `nektar prove <query>` | Export a standalone offline-verifiable `.receipt.json` (`AuditBundle`) proof. |
| `nektar verify <file\|token>` | Verify a `.receipt.json` proof, Space `.zip` archive, or `nektarr1.*` token offline (zero daemon). |
| `nektar status` / `wallet` | Inspect node health, notarization status, SpendGuard limits, and BRC-100 wallet custody. |

<details>
<summary><strong>Extended Subsystems &amp; Opt-In Extensions (<code>nektar help --all</code> / <code>--enable-market</code>)</strong></summary>

- `nektar ask <question>` — Grounded terminal Q&A with clickable OSC 8 / reference-style citation links and `nektarr1.*` receipt footers.
- `nektar mem <subcmd>` — Git-native Space VCS (`list`, `switch`, `commit`, `anchor`, `forget`, `log`, `show`, `diff`, `tree`, `branch`, `merge`, `tag`, `checkout`, `export`, `import`, `ingest`, `watch`, `unseal`, `embed`, `compact-traces`).
- `nektar hook <run|install|status>` — Normalized lifecycle hook runner for Tier-1 coding agents.
- `nektar doctor [--mainnet --strict]` — Pre-flight health and dual-witness PoW header diagnostics.
- `nektar ops <backup|sync|service|seed|version|upgrade>` — Streamed `NKTBAK02` encrypted WAL-safe backups, per-user OS login service supervision, and signed binary upgrades.
- **Opt-In Memory Pack Store, LightBSV Hubs & Handles (`--enable-market` or `Settings → Extensions`):**
  - Hidden in default mode so local memory stays 100% invisible and satoshi-free.
  - Enable via `nektar serve --enable-market` (`NEKTAR_ENABLE_MARKET=1`) or `Settings → Extensions` to unlock the 8-tool `"agent"` MCP profile (`+ market`, `network`, `node`), manual atomic BRC-29 + BRC-369 Space archive trading (`nektar market`), bare-origin LightBSV Overlay Hubs (`nektar hub`), and SPV-verified `bfinger` handles (`nektar handle`).

</details>

---

## Security, Custody & Honesty Rule

> [!IMPORTANT]
> **Honesty Rule:** Proofs establish **recorded + unaltered + derivable** — never that a memory's content is objectively true in the real world. AI model identity is _declared_, not zkML-proven. Unverified or ungrounded answers never emit a receipt footer.

- **Strict Network Isolation & SpendGuard:** Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`) are isolated by `NETWORK` sentinels and guarded by fail-closed `SpendGuard` limits plus `~/.nektar/KILL`.
- **Signed Reproducible Releases:** Every tagged release ships `CGO_ENABLED=0` binaries across Linux, macOS, and Windows with Ed25519-signed `SHA256SUMS.ed25519`, Sigstore Cosign bundles, and GitHub SLSA Build Provenance attestations.

---

## Documentation

| Guide | What it covers |
|---|---|
| [nektar.run/docs](https://nektar.run/docs/) &middot; [nektar.run/llms.txt](https://nektar.run/llms.txt) | Interactive command/MCP/REST handbook &amp; LLM context manual ([AGENTS.md](AGENTS.md)). |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) | Formal `arXiv:2506.13246` mapping, Dual-Class Notes &amp; Traces, LightBSV stack, and proof boundaries. |
| [docs/INTEGRATION.md](docs/INTEGRATION.md) | 21-client docking, 3-tier lifecycle hooking, `.mcpb` bundles, and `POST /v1/verify/bundle`. |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) &middot; [docs/MAINNET-CANARY.md](docs/MAINNET-CANARY.md) | Daemon supervision, `NKTBAK02` backups, kill switch, and Mainnet canary checklist. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | STRIDE threat model, key custody boundaries, and vulnerability reporting. |

Released under the [MIT License](LICENSE).
