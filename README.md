# nektar

**Every important agent task automatically becomes a verifiable, reusable memory — paired with hard safety rules anyone can verify offline.**

Nektar runs locally as two focused Go binaries with **zero cloud database**, **zero wallet setup**, and **zero LLM calls** inside the verification engine:
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Automatic work-proof memory for **Claude Code, Cursor, Codex, OpenBot, Hermes, and Gemini** — captures research, file edits, passing tests, and verified fixes without manual *"please save"*, previews *"Shared vs. Private"* with automatic secret protection, and creates 1-click **Proof Cards** anyone can check in their browser without an account.
- **`nektar` (this repo):** Deterministic rule engine, fail-closed tool call blocker (`nektar gate`), spend caps, and standalone `.receipt.json` proofs (`nektar verify -share-link`). See [CHANGELOG.md](CHANGELOG.md) for release notes.

<p align="center">
  <a href="https://nektar.run"><strong>nektar.run</strong></a> &middot;
  <a href="https://nektar.run/verify?sample=1"><strong>Live Proof Card</strong></a> &middot;
  <a href="https://nektar.run/docs"><strong>Docs</strong></a> &middot;
  <a href="https://nektar.run/llms.txt"><strong>llms.txt (For AI Agents)</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-memory"><strong>nektar-memory</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-core"><strong>nektar-core</strong></a>
</p>

---

## Experience the 60-Second Aha Moment

Two agents, one problem: **Agent A** investigates a bug, fixes the file, and passes tests — Nektar automatically seals the verified solution while keeping private secrets local. **Agent B** starts on the same problem and reuses the verified fix in milliseconds instead of repeating the investigation.

```sh
# 1. Two-agent deterministic handoff + 1-click Proof Card (this repo)
go run ./examples/two-agents-60s

# 2. Full automatic Claude Code -> Cursor hook demo (nektar-memory)
nektar-memory demo

# 3. Block dangerous AI tool calls before they run
go run ./examples/gate-60s
```

---

## Install & Zero-Config Setup

```sh
# macOS / Linux
curl -fsSL https://nektar.run/install.sh | sh

# Windows (PowerShell)
irm https://nektar.run/install.ps1 | iex

# Hermes Agent (1-line plugin)
hermes plugins install kryptokrates/nektar-hermes --enable
```

Connect Claude Code, Cursor, Codex, and OpenBot in **one command** (starts the silent local background service automatically):

```sh
nektar-memory setup
```

Share any completed agent task with a transparent **Shared vs. Private** preview, or adopt a colleague's verified Proof Card in one command:

```sh
nektar-memory share -preview          # See exactly what is shared vs. what stays private
nektar-memory share                   # Auto-scrub secrets & mint a 1-click Proof Card URL
nektar-memory adopt "<proof-card-url>" # Verify signature offline & adopt into memory/adopted/
```

---

## Hard Safety Rules & Offline Receipts (`nektar`)

When an AI agent needs a hard allow/deny boundary outside the model prompt:

```sh
# 1. Save structured facts (ambiguous prose and floats are rejected)
nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'

# 2. Add a deterministic allow rule (base-level prohibitions can never be bypassed)
nektar rule -shard finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Check an action, save a standalone receipt, and print a 1-click Proof Card link
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json -share-link

# 4. Verify offline in terminal or at https://nektar.run/verify (no account, nothing uploaded)
nektar verify verdict.receipt.json
```

---

## Everyday Commands & MCP Surface

| Command | Plain-English Purpose |
|---|---|
| `nektar-memory setup` / `demo` | Connect Claude Code, Cursor, Codex & OpenBot in 1 command, or run the 60s two-agent demo. |
| `nektar-memory ask` / `share` / `adopt` | Search verified Library memories (`~10 ms`), mint a secret-safe 1-click Proof Card, or adopt a verified Proof Card offline. |
| `nektar assert` / `rule` / `policy` | Save typed facts, deterministic allow/deny rules, and unbreakable base-level blocklists. |
| `nektar adjudicate` / `verify` | Evaluate an action (`PROVEN`, `DENIED`, `UNPROVABLE`), export `.receipt.json`, or check proofs offline (`-share-link`). |
| `nektar gate` | Block risky AI tool calls (Claude Code, Cursor, Codex, Gemini, Hermes) or guard HTTP APIs. |
| `nektar serve` / `up` / `down` | Run the headless local HTTP API and 5-tool `"judge"` MCP server (`assert_fact`, `commit_rule`, `adjudicate`, `verify`, `ledger`). |

---

## Honesty Rule — What a Proof Card Proves (and What It Doesn't)

> [!IMPORTANT]
> - **Recorded + Unaltered + Derivable, NOT Objective Truth:** A Nektar Proof Card proves that work steps, cited records, and rules were **saved, not tampered with afterward, and logically match the outcome** — never that an external claim is objectively true in the real world.
> - **Selective Disclosure, NOT ZK-SNARKs:** Proofs reveal only the approved items plus cryptographic fingerprints (`gnark` / ZK-SNARKs are intentionally excluded and banned by `arch_test.go`).
> - **Free Automatic Timestamping:** By default, only a 32-byte fingerprint (never your notes or rules) is timestamped automatically in the background via redundant Hubs — no cryptocurrency or wallet setup required. Pass `--offline` or `-memory-net` anytime for strict local-only mode.

---

<details>
<summary><strong>For Hub Operators, Optional Self-Funding &amp; Spend Vaults</strong></summary>

- **Run your own private or public timestamp Hub:** `nektar hub up --domain overlay.example.com` (automatic HTTPS via Caddy, plus OpenTofu IaC templates in [`deploy/iac/hetzner`](deploy/iac/hetzner) and [`deploy/iac/gcp`](deploy/iac/gcp) with `NEKTAR_MAX_SPEND_PER_DAY` spend ceilings, encrypted backups, and 15-min watchdogs). See [nektar.run/docs#hub-operators](https://nektar.run/docs#hub-operators).
- **2-of-2 Spend Vaults:** `go run ./examples/vault-1000sat` and `nektar vault --help`.
- **Optional self-funding:** Run `nektar wallet address --qr` and `nektar wallet sync` (or `--wallet client` for local BSV Desktop) only if you want to pay for direct on-chain timestamps, Spend Vaults, or hosting a Hub.

</details>

<details>
<summary><strong>Technical Architecture &amp; Protocol Details (For Developers &amp; Auditors)</strong></summary>

### 3-Repo Pure-Go Stack (Zero CGO)
- **[`nektar-core`](https://github.com/kryptokrates/nektar-core):** Shared pure-Go verifiable substrate (`store`, `wallet`, `lattice`, `memrepo`, `ilangcore`, `contracts`, `chain`, `archive`, `hub`, `memengine`). Sole raw private-key custody lives in `nektar-core/wallet`.
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Automatic work-proof Markdown memory daemon, secret-safe Share Preview & Proof Card exporter, 6-tool MCP server, `git-remote-nektar` (`nektar://`), Secret Doors (`bsecret://`), and zero-config IDE hooks.
- **`nektar` (this repo):** Formal Robot Judge grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246), using one canonical Google Mangle engine (`codeberg.org/TauCeti/mangle-go`) compiled identically into CLI, server, and `site/verify/verifycore.wasm`.

### Build & Verification Commands
```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .
```

</details>

## Further Reading

| Guide | What it covers |
|---|---|
| [examples/two-agents-60s](examples/two-agents-60s/README.md) &middot; [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/vault-1000sat](examples/vault-1000sat/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) &middot; [examples/community-md-pool](examples/community-md-pool/README.md) | 60-second runnable demos for two-agent verified handoffs, tool blocking, spend vaults, proof-gated APIs, and anti-poisoning `.md` pools. |
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/verify](https://nektar.run/verify) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs, 1-click offline Proof Card verifier, and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and production operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
