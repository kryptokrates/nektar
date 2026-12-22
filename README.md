# nektar

**Shared memory, hard safety locks, and 1-click proof cards for your AI coding agents.**

Works quietly on your own computer with **Claude Code, Cursor, Codex, OpenBot, Hermes, and Gemini**.  
No cloud database. No account. No crypto wallet required.

<p align="center">
  <a href="https://nektar.run"><strong>nektar.run</strong></a> &middot;
  <a href="https://nektar.run/docs"><strong>Docs</strong></a> &middot;
  <a href="https://nektar.run/llms.txt"><strong>For AI Agents (llms.txt)</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-memory"><strong>nektar-memory</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-core"><strong>nektar-core</strong></a>
</p>

---

## Why Nektar Exists

If you use AI coding agents every day, you have probably hit these three problems:

1. **Agents forget everything:** Yesterday Claude solved a nasty bug. Today Cursor wastes 20 minutes rediscovering it — or repeats the exact same failed attempt.
2. **Agents can do dangerous things:** One bad prompt or hallucination and an agent tries `git push --force`, deletes files, or leaks an API key.
3. **You can't easily prove what the AI actually tested:** In a Pull Request or client handoff, it's hard to tell what was genuinely tested versus what the AI just claimed worked.

**Nektar fixes all three automatically in the background.**

---

## What Nektar Does (In Plain English)

- **1. Remembers only what actually worked:** Nektar watches your agents quietly (no manual *"please save this"*). It only promotes a fix to your shared memory if **tests actually passed after the last edit**. Failed dead-ends are kept separate so agents don't repeat them.
- **2. Catches stale memories automatically:** Before handing an old note to an agent, Nektar checks your live codebase in `<2 ms`. If the file changed or was deleted, the agent gets warned instead of misled.
- **3. Stops dangerous commands outside the AI:** `nektar protect` enforces hard local rules *before* a tool runs — blocking force-pushes, destructive deletes, and secret leaks even if the LLM hallucinates.
- **4. Creates 1-click Proof Cards:** Turn any completed task into a single offline `.proof.html` file or GitHub PR summary showing *what changed, which tests passed, and that nothing was altered afterward*. Anyone can verify it offline without an account.

---

Run `nektar demo -open` to see it work, or check **[docs/GUIDE.md](docs/GUIDE.md)** if something isn't working.

## Start in 30 Seconds

### 1. Install

```sh
# macOS / Linux
curl -fsSL https://nektar.run/install.sh | sh

# Windows (PowerShell)
irm https://nektar.run/install.ps1 | iex

# Hermes Agent (1-line plugin)
hermes plugins install kryptokrates/nektar-hermes --enable
```

### 2. Connect your AI tools & turn on safety rules

```sh
nektar setup
```

That's it. `nektar setup` detects Claude Code, Cursor, Codex, OpenBot, Hermes, and Gemini, connects them automatically, and turns on baseline safety rules. (Using **Obsidian** or plain Markdown folders? Zero plugins needed: run `nektar ingest ~/Obsidian/MyVault` and `nektar materialize ~/Obsidian/MyVault -format obsidian` — see [Using Nektar with Obsidian](docs/GUIDE.md#7-using-nektar-with-obsidian).)

### 3. See it work in 60 seconds (optional)

```sh
nektar demo -open
```

Runs a quick two-agent demo (Agent A fixes a bug and passes tests → Agent B immediately reuses the verified fix) and opens a real offline `.proof.html` Proof Card in your browser.

---

## Everyday Commands

You rarely need to touch the terminal once `nektar setup` is done. When you do, these are the only commands you need:

| Command | What it does |
|---|---|
| `nektar` | Shows a live status overview (connected agents, saved fixes, safety shield status). |
| `nektar setup` | Connects your AI coding tools and starts the local background engine. |
| `nektar protect` | Turns on safety rules (`--autopilot`, `--web-shield`, `--spend-limit 50eur`). Run `nektar rules` to read them in plain English. |
| `nektar proof` | Opens your latest 1-click `.proof.html` Proof Card (`nektar share -open -copy` to preview secrets & copy a PR/Slack summary). |
| `nektar undo` | Cancels a recent auto-saved memory within 5 minutes before it is timestamped. |
| `nektar verify` | Audits your whole workspace (memory, code drift, safety shield; `--strict` for CI) — or pass any `.proof.html`, PR `.md`, `.zip`, or `.receipt.json` to verify it offline. |
| `nektar adopt <file>` | Safely verifies and imports someone else's `.proof.html` fix into your own agents' memory. |

---

## Privacy & Honesty Promise

> [!IMPORTANT]
> - **Your data stays on your device:** Notes, code, and secrets stay locally on your machine. Wrap any sensitive paragraph in `> [!LOCK]` to keep it encrypted even when sharing.
> - **No account or wallet needed:** Free background timestamping only sends a tiny 32-byte anonymous fingerprint (never your text or code). Pass `--offline` anytime for strict local-only mode.
> - **What a Proof Card proves (and doesn't):** A Proof Card proves that work steps, files, and rules were **recorded, executed in order, and not altered afterward** — never that a human claim is objectively true in the real world. Nektar uses cryptographic selective disclosure, not ZK-SNARKs.

---

<details>
<summary><strong>Advanced: Hard Formal Rules &amp; Offline Receipts (<code>assert</code> / <code>rule</code> / <code>adjudicate</code>)</strong></summary>

When you want custom deterministic allow/deny rules outside an LLM prompt (evaluated by a pure-Go Google Mangle Datalog engine):

```sh
# 1. Save structured facts
nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'

# 2. Add a deterministic allow rule (base-level prohibitions can never be bypassed)
nektar rule -shard finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Evaluate and save a standalone offline receipt
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json

# 4. Verify 100% offline
nektar verify verdict.receipt.json
```

Run `nektar help --all` to see all advanced commands, including MCP server controls (`nektar serve` / `up` / `down`).

</details>

<details>
<summary><strong>For Power Users: Hub Operators, Self-Funding &amp; Spend Vaults</strong></summary>

- **Run your own private or public timestamp Hub:** `nektar hub up --domain overlay.example.com` (automatic HTTPS via Caddy, plus OpenTofu IaC templates in [`deploy/iac/hetzner`](deploy/iac/hetzner) and [`deploy/iac/gcp`](deploy/iac/gcp)). See [nektar.run/docs#hub-operators](https://nektar.run/docs#hub-operators).
- **2-of-2 Agent Spend Vaults:** `go run ./examples/vault-1000sat` and `nektar vault --help`.
- **Optional self-funding:** Run `nektar wallet address --qr` and `nektar wallet sync` (or `--wallet client` for local BSV Desktop) only if you want direct on-chain timestamps, Spend Vaults, or to host a Hub.

</details>

<details>
<summary><strong>For Developers &amp; Auditors: Architecture &amp; Build From Source</strong></summary>

Nektar is split into three clean zero-CGO pure-Go repositories:
- **`nektar` (this repo):** Unified CLI + formal Robot Judge (`:18420`, grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246), using one canonical Google Mangle engine `codeberg.org/TauCeti/mangle-go`).
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Automatic Markdown memory daemon (`:18422`), code-drift verifier, Proof Card exporter, Secret Doors, and IDE hooks.
- **[`nektar-core`](https://github.com/kryptokrates/nektar-core):** Shared pure-Go storage, Git-DAG, `CLKA v3` encryption, wallet custody, archive verification, and Hub substrate.

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .
```

See [CHANGELOG.md](CHANGELOG.md) for release notes.

</details>

## Further Reading

| Guide | What it covers |
|---|---|
| [examples/two-agents-60s](examples/two-agents-60s/README.md) &middot; [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/vault-1000sat](examples/vault-1000sat/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) &middot; [examples/community-md-pool](examples/community-md-pool/README.md) | 60-second runnable demos for agent handoffs, tool blocking, spend vaults, and anti-poisoning pools. |
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
