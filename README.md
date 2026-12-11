<p align="center">
  <a href="https://nektar.run">
    <img src="logo.svg" width="88" alt="Nektar logo" />
  </a>
</p>

<h1 align="center">nektar</h1>

<p align="center">
  <strong>Provable, encrypted, Git-versioned memory for AI agents — with offline-verifiable cryptographic receipts.</strong>
</p>

<p align="center">
  One static zero-CGO Go binary &middot; Local SQLite + Git DAG &middot; Automatic Bitcoin (BSV) Merkle anchoring &middot; Works with every MCP client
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
  <a href="#tamper-detection-in-10-seconds">Tamper Test</a> &middot;
  <a href="#how-it-works">How It Works</a> &middot;
  <a href="#connect-your-ai-tools">MCP &amp; Docking</a> &middot;
  <a href="#cli-reference">CLI</a> &middot;
  <a href="#security-custody--honesty-rule">Security</a> &middot;
  <a href="https://nektar.run/docs/">Docs</a>
</p>

<p align="center">
  <a href="https://nektar.run/verify">
    <img src="site/og-card.jpg" width="760" alt="Nektar — Provable Agent Memory & Offline Receipt Verification" />
  </a>
</p>

---

## Why Nektar?

Markdown files and vector databases give your AI text — **never proof**.

When a support, finance, ops, or engineering agent makes a decision and someone later asks *"What exact record did the agent rely on, and has anyone edited it since?"*, plain files and cloud dashboards force everyone to trust the operator.

**Nektar** runs locally as a single static binary (`127.0.0.1:18420`, zero Docker, zero cloud account) around one verifiable loop:

```text
remember (0.47 ms)  ──►  anchor (20s Merkle batch)  ──►  prove (.receipt.json)  ──►  verify (0.041 ms offline)
```

| Capability | Markdown / Plain Git | Vector DB / Cloud Memory | **Nektar** |
|---|---|---|---|
| **Tamper detection** | History can be edited or rebased silently | Operator controls DB rows | **1-byte change breaks Merkle + SPV proof** |
| **Offline third-party audit** | No | Requires trusting vendor API | **Standalone ~2 KB `.receipt.json` (zero daemon, zero SQLite)** |
| **Hallucination stripping** | None | Best-effort prompt RAG | **Deductive grounding (`groundedAnswer`) strips uncited claims** |
| **Secret isolation** | Every agent can `cat` disk files | Plaintext or server-side keys | **`Only Me` (`> [!ONLY-ME]`) siphoned off disk into CLKA `Level 80`** |
| **Multi-agent `.md` sync** | Concurrent edits clobber each other | Not file-native | **CommonMark AST 3-way merge + Git-native branches & time-travel** |
| **Identity & custody** | Local config files | Vendor accounts & API keys | **Self-controlled BSV Desktop (BRC-100) key pinned to workspace** |
| **Runtime footprint** | Files only | Docker / Python / SaaS | **Single ~27 MB zero-CGO Go binary (~22 MB RAM)** |

> Try a live receipt and flip a single byte in your browser with zero install at **[nektar.run/verify](https://nektar.run/verify)**.

---

## Quickstart

### 1. Install

**macOS & Linux**
```sh
curl -fsSL https://nektar.run/install.sh | sh
```

**Windows (PowerShell)**
```powershell
irm https://nektar.run/install.ps1 | iex
```

**From source (Go 1.27+)** *(or verify SHA-256 `checksums.txt` on [GitHub Releases](https://github.com/kryptokrates/nektar/releases))*
```sh
go install github.com/kryptokrates/nektar/cmd/nektar@latest
```

### 2. Start the Local Daemon

```sh
nektar serve
```

Starts on `http://127.0.0.1:18420` (`~/.nektar/main`) — or automatically matches a running **BSV Desktop** wallet (`main` or `testnet`). Local memories, recall, and signed receipts work immediately at **0 sats**, with automatic 20-second Merkle batch anchoring.

*(The install scripts run `nektar up` automatically; pass `--no-up` to install the binary only. Want a free faucet-funded Testnet sandbox? Run `nektar up --testnet` on `:18430`. Want air-gapped local testing? Run `nektar up --offline`.)*

---

## Tamper Detection in 10 Seconds

Save a record, export a self-contained proof, verify it offline — then flip **one byte** and watch verification fail closed:

```sh
# 1. Save a provenance-signed, encrypted memory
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

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ ✓ GREEN · Verified & unaltered              1 memory · Anchored on BSV     │
├────────────────────────────────────────────────────────────────────────────┤
│ Customer #4821 approved for $500 refund under policy v2.3.                 │
│ ═══════════════════════════════════════       ═══════════                  │
│   └─ cited: default#1 · Merkle root 9f4e2a18…c71b · signed by BSV Desktop  │
│                                                                            │
│ receipt: nektarr1.9f4e2a18c71b…                                            │
│ Proofs establish recorded, unaltered, and derivable — never objective truth│
└────────────────────────────────────────────────────────────────────────────┘
```

*(Working offline without a funded wallet? Pass `--allow-unanchored` to `nektar prove` and verify drafts with `nektar verify --offline-structural receipt.json`. Pin production audits to Mainnet with `nektar verify -network main receipt.json`.)*

---

## Core Features

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>Standalone Cryptographic Receipts</h3>
      Export <code>.receipt.json</code> (<code>AuditBundle</code>) or grounded <code>nektarr1.*</code> tokens containing cited fragments, Merkle paths, SPV proofs, and signed root-identity bindings. Verifiable offline in <code>0.041 ms</code> with zero database access.
    </td>
    <td width="50%" valign="top">
      <h3>Encrypted Git-Native Memories</h3>
      Content-addressed commits, branches, diffs, 3-way merges, and <code>atCommit</code> time-travel recall. Encrypted by default with CLKA v3; <code>&gt; [!ONLY-ME]</code> blocks are siphoned off disk into <code>Level 80</code> so coding agents never leak secrets.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>Single Self-Controlled Identity</h3>
      Pin your workspace strictly to your non-custodial <strong>BSV Desktop</strong> (BRC-100) identity key. Raw private keys never leave your wallet; your canonical identity is derived automatically from your key and enriched read-only via <code>bfinger</code>.
    </td>
    <td width="50%" valign="top">
      <h3>20s Automatic BSV Merkle Anchoring</h3>
      Dirty memories batch automatically into a double-SHA-256 Merkle root anchored via the R&uacute;nar <code>NektarAnchor</code> covenant — 1 transaction per batch (fractions of a cent per 1,000 memories).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>Deductive Grounding (Mangle)</h3>
      Route factual AI responses through <code>groundedAnswer</code>. Every claim must cite a verified record; unsupported assertions are stripped automatically and never receive a receipt footer.
    </td>
    <td width="50%" valign="top">
      <h3>Opt-In Capsules &amp; LightBSV Hubs</h3>
      Enable <code>--enable-market</code> to package memories as offline-verifiable <code>.nkt</code> Capsules with fail-closed PII scrubbing, atomic BRC-29 + BRC-369 settlement, and zero-Docker LightBSV discovery hubs.
    </td>
  </tr>
</table>

---

## How It Works

```mermaid
flowchart LR
  subgraph AI["AI Clients (MCP / CLI)"]
    C1["Claude / Cursor / Windsurf"]
    C2["Codex / Antigravity / VS Code"]
  end

  subgraph Local["Nektar Single Binary (127.0.0.1:18420)"]
    MCP["MCP Server + Dashboard UI"]
    MEM["Git DAG + SQLite FTS5 + CLKA v3"]
    MNG["Google Mangle Grounding + PolicyDAG"]
    ANC["20s Merkle Batch Flusher"]
  end

  subgraph Identity["Self-Controlled Key Custody"]
    DESK["BSV Desktop (BRC-100 · :3321)"]
  end

  subgraph Chain["Bitcoin (BSV) + Offline Audit"]
    BSV["NektarAnchor Covenant (SPV)"]
    VER["Standalone .receipt.json Verifier"]
  end

  C1 & C2 -->|"remember / recall / groundedAnswer"| MCP
  MCP --> MEM
  MCP --> MNG
  MEM --> ANC
  ANC -->|"Sign via BRC-100"| DESK
  DESK -->|"1 tx / batch"| BSV
  MNG -->|"Export .receipt.json"| VER
  BSV -.->|"Merkle Path + PoW Headers"| VER
```

---

## Connect Your AI Tools

### One-Command Auto-Dock (Non-Clobbering)

Wire Nektar into every installed AI app on your machine without overwriting existing configs:

```sh
nektar dock           # Configure Claude Code, Claude Desktop, Cursor, Windsurf, Antigravity, Codex, VS Code & more
nektar dock status    # Check live connection status per client
nektar dock --project # Add portable .mcp.json + skills/rules to the current Git repo
```

### Native Extensions & Manual MCP Config

- **Claude Code:** `/plugin marketplace add kryptokrates/nektar` then `/plugin install nektar`
- **Claude Desktop:** Download the 1-click `nektar-<os>-<arch>.mcpb` bundle from [GitHub Releases](https://github.com/kryptokrates/nektar/releases)
- **Gemini CLI:** `gemini extensions install https://github.com/kryptokrates/nektar`
- **Universal Skills (35+ agents):** `npx skills add kryptokrates/nektar`
- **Any MCP Client (Streamable HTTP):**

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

*(Prefer stdio? Set `"command": "nektar", "args": ["mcp"]` — it auto-bridges to your running daemon with zero SQLite lock contention. When daemon auth is enabled, pass `Authorization: Bearer <token>` from `<data-dir>/http-token` or let `nektar dock` wire it automatically.)*

### MCP Tool Surface

By default, Nektar exposes a minimal **5-tool `"memory"` profile**:

| Tool | What it does |
|---|---|
| `remember` | Commit a provenance-signed, encrypted memory record. |
| `recall` | Hybrid SQLite FTS5 BM25 + Mangle + optional local neural recall (supports `atCommit: "anchor/<N>"` time-travel). |
| `groundedAnswer` | Verify claims against cited records, strip ungrounded prose, and return a signed `nektarr1.*` receipt footer. |
| `verify` | Verify `nektarr1.*` tokens, check SPV anchor proofs, or export standalone `.receipt.json` bundles. |
| `memory` | Git-native branches, diffs, merge, `forget`, `.nkt` Capsule export/import, local file/Obsidian `ingest`, and `.md` plan `watch`. |

*(Pass `--enable-market` or `NEKTAR_ENABLE_MARKET=1` to opt into the 8-tool `"agent"` profile adding `market`, `network`, and `node`.)*

---

## CLI Reference

The default `nektar --help` surface focuses on 10 everyday commands:

| Command | Description |
|---|---|
| `nektar serve` | Run the local daemon, MCP server, and embedded Svelte 5 dashboard (`:18420`). |
| `nektar up` / `down` | Start (detached + auto-dock) or stop the background daemon. |
| `nektar dock` | Wire Nektar non-destructively into installed AI clients (`dock status` to inspect). |
| `nektar remember <text>` | Save an encrypted, provenance-signed memory record. |
| `nektar recall <query>` | Search memories with BM25 + deductive/neural recall. |
| `nektar prove <query>` | Export a standalone offline-verifiable `.receipt.json` bundle. |
| `nektar verify <file\|token>` | Verify a `.receipt.json` file or `nektarr1.*` receipt offline (zero daemon). |
| `nektar status` | Inspect daemon health, anchor cadence, identity pin, and balance. |
| `nektar wallet` | Inspect wallet custody, toggle `main` / `test`, or manage funding. |

<details>
<summary><strong>Full CLI Subsystems (<code>nektar help --all</code>)</strong></summary>

- `nektar ask <question>` — Grounded terminal Q&A with clickable citation links and receipt footers.
- `nektar mem <subcmd>` — Git-native Memory VCS (`list`, `switch`, `commit`, `anchor`, `forget`, `log`, `show`, `diff`, `tree`, `branch`, `merge`, `tag`, `checkout`, `export`, `import`, `ingest`, `watch`, `unseal`, `embed`).
- `nektar doctor [--mainnet --strict]` — Pre-flight health and dual-witness PoW header verification.
- `nektar ops <backup|service|seed|version|upgrade>` — Chunked AES-256-GCM (`NKTBAK02`) WAL-safe backups and OS service supervision.
- `nektar market <search|buy|want|sell|policy>` — Opt-in manual `.nkt` Capsule trading with PII scrubbing and spend caps.
- `nektar hub <list|join|leave|up|down|status|logs|run>` — Bare-origin LightBSV Overlay Hub discovery and zero-Docker hosting.
- `nektar handle <claim|show|resolve|rotate|retire>` — SPV-verified `bfinger` / BRC-169 handle tools.

</details>

---

## Performance & Footprint

Measured on consumer laptop hardware (`Intel Core i7-9750H`, amd64, Go 1.27 zero-CGO — methodology in [BENCHMARKS.md](BENCHMARKS.md)):

| Metric | Measured Value |
|---|---|
| **Remember** (sign + SQLite FTS5 index) | **`0.47 ms/op`** |
| **Offline SPV verification** (Merkle + signature + PoW header) | **`0.041 ms/op`** |
| **Merkle anchor append** (on-chain commitment + verify) | **`10.19 ms/op`** |
| **Standalone `.receipt.json` size** | **`~1.8 – 3.2 KB`** |
| **Anchoring cost** (20s Merkle batches) | **Fractions of a cent per 1,000 memories** |
| **Binary / idle RAM / cold boot** | **`27.4 MB` static binary &middot; `22.3 MB` RAM &middot; `1.07s` boot** |

---

## Security, Custody & Honesty Rule

> [!IMPORTANT]
> **Honesty Rule:** Proofs establish **recorded + unaltered + derivable** — never that a memory's content is objectively true in the real world. AI model identity is _declared_, not zkML-proven. Unverified or ungrounded answers never emit a receipt footer.

- **Non-Custodial BSV Desktop Custody (Recommended):** Run with [BSV Desktop](https://desktop.bsvb.tech/) (`--wallet client` or connect in the dashboard). Your workspace pins to your BSV Desktop identity key on disk (`wallet-mode.json`), fails closed on any profile/key mismatch, signs BRC-29/BRC-43 proofs without raw private keys ever leaving BSV Desktop, and derives your canonical identity automatically from your key.
- **Strict Network Isolation & SpendGuard:** Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`) are strictly isolated by `NETWORK` sentinels and protected by fail-closed per-transaction/daily `SpendGuard` limits plus an instant `~/.nektar/KILL` switch.
- **Reproducible Verification:** Every release ships with SHA-256 `checksums.txt` on GitHub Releases, and the entire binary compiles with `CGO_ENABLED=0` from pure Go source. See [SECURITY.md](SECURITY.md) for disclosure policy and [docs/PROOFS.md](docs/PROOFS.md) for exact cryptographic guarantees vs. explicit non-proofs.

---

## Building from Source

<details>
<summary><strong>Developer Build, Test &amp; Architecture Commands</strong></summary>

```sh
# Build the single static binary
CGO_ENABLED=0 go build -o nektar ./cmd/nektar

# Vet & run tests with race detector
go vet ./...
go test -race ./...

# Lint locally (enforced in CI)
golangci-lint run ./...

# Rebuild the embedded Svelte 5 dashboard UI
cd ui && npm install && npm run build
# Sync ui/dist/ -> internal/server/ui_dist/

# Recompile embedded Rúnar covenant artifacts (contracts/src/*.runar.go)
cd contracts && go run ./cmd/compile
```

**Repository layout:**
- `cmd/nektar/` — Single static CLI entrypoint
- `internal/memory/`, `internal/memrepo/`, `internal/mdsync/` — Core memory service, Git DAG, `.nkt` Capsules, 3-way `.md` sync
- `internal/reasoning/`, `internal/policy/`, `internal/lattice/` — Google Mangle grounding, Merkle `PolicyDAG`, CLKA v3 encryption
- `internal/chain/`, `internal/wallet/`, `internal/contracts/` — BRC-100 custody boundary, SPV verification, embedded Rúnar covenants
- `internal/bstack/`, `internal/discovery/`, `internal/hub/`, `internal/market/` — LightBSV overlay, `bfinger`, bare-origin Hubs, opt-in Capsule market
- `internal/server/`, `internal/dock/`, `ui/` — MCP server, REST API, AI client docking, embedded Svelte 5 dashboard

</details>

---

## Documentation

| Guide | What it covers |
|---|---|
| [nektar.run/docs](https://nektar.run/docs/) &middot; [nektar.run/llms.txt](https://nektar.run/llms.txt) | Interactive handbook &amp; single-file LLM context manual ([AGENTS.md](AGENTS.md)). |
| [docs/INTEGRATION.md](docs/INTEGRATION.md) | MCP setups (Claude, Cursor, Windsurf, Antigravity, Codex, VS Code) and `POST /v1/verify/bundle`. |
| [docs/PROOFS.md](docs/PROOFS.md) | Exact cryptographic guarantees vs. explicit non-proofs for every primitive. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) | System design, invariants, and threat model. |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) &middot; [docs/MAINNET-CANARY.md](docs/MAINNET-CANARY.md) | Production daemon ops, backups, kill switch, and Mainnet pre-flight checklist. |

---

## Contributing & License

Contributions, bug reports, and security audits are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md).

Released under the [MIT License](LICENSE).

<p align="center">
  If Nektar helps you build more trustworthy AI agents, consider giving the repo a ⭐<br />
  <a href="https://nektar.run">nektar.run</a> &middot; <a href="https://nektar.run/verify">Live Verifier</a> &middot; <a href="https://nektar.run/docs/">Docs</a> &middot; <a href="https://x.com/nektardotrun">@nektardotrun</a>
</p>
