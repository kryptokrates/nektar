# nektar

**Hard safety rules, spend limits, and tamper-proof receipts for AI agents — verifiable 100% offline.**

`nektar` is a single, local-first Go binary that sits outside your AI model. It lets you write clear allow/deny rules, block risky tool calls before they run, cap AI spending in 2-of-2 approval vaults, and export standalone `.receipt.json` proofs anyone can verify offline — with **zero LLM calls** inside the rule engine and **zero wallet setup** required to start. See [CHANGELOG.md](CHANGELOG.md) for release notes.

> **Looking for encrypted Markdown memory for Hermes, Claude, Cursor, or Codex?**
> Use the companion **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory)** — install for Hermes in one line:
> `hermes plugins install kryptokrates/nektar-memory#integrations/hermes --enable && hermes memory setup nektar-memory`

<p align="center">
  <a href="https://nektar.run"><strong>nektar.run</strong></a> &middot;
  <a href="https://nektar.run/docs"><strong>Plain-English Docs</strong></a> &middot;
  <a href="https://nektar.run/verify?sample=1"><strong>Offline Receipt Verifier</strong></a> &middot;
  <a href="https://nektar.run/llms.txt"><strong>llms.txt (For AI Agents)</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-memory"><strong>nektar-memory</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-core"><strong>nektar-core</strong></a>
</p>

---

## Why Nektar? (In Plain English)

AI agents are great at proposing actions, but prompts alone are not a safety boundary. A single prompt injection or hallucination can run the wrong shell command, leak an API key, or spend too much money.

Nektar puts a deterministic **Rule Engine** between your AI and the real world:

| What you want to do | How Nektar solves it | Try it in 60 seconds |
|---|---|---|
| **Prove an AI followed your rules** | Every check returns strictly `PROVEN`, `DENIED`, or `UNPROVABLE` with a standalone `.receipt.json` proof verifiable offline. | `nektar adjudicate ... -out verdict.receipt.json` |
| **Block dangerous AI tool calls** | Intercepts shell commands, file edits, and web calls in Claude, Cursor, Codex, Gemini, and Hermes before they run (fail-closed). | `go run ./examples/gate-60s` |
| **Cap how much an AI can spend** | 2-of-2 Spend Vault requires both the AI and your Rule Engine to co-sign, enforcing per-tx/daily caps and human approval for exceptions. | `go run ./examples/vault-1000sat` |
| **Protect sensitive HTTP APIs** | Drop-in reverse proxy / Go middleware that rejects requests missing a fresh, request-bound Nektar proof header. | `go run ./examples/proofgated-api` |
| **Keep encrypted AI Markdown memory** | Pair with headless [`nektar-memory`](https://github.com/kryptokrates/nektar-memory) (`:18422`) for Obsidian-friendly `> [!LOCK]` notes, auto-captured coding sessions, `[[wikilink]]` graphs, and zero-LLM duplicate/conflict checks. | `nektar-memory up` |
| **Run your own public or team Hub** | Host a lightweight timestamp & encrypted sync server with automatic HTTPS, daily spend caps, encrypted backups, and 15-min watchdogs. | `nektar hub up --domain overlay.example.com` |

### Why Not Just Use Markdown Files, Session Indexers, or Vector/Graph Memory?

Plain Markdown vaults (Obsidian, raw Git folders), local session indexers (`shmem`, Basic Memory), and LLM cognitive/graph memory (`GBrain`, Hindsight, Honcho, Cognee) give agents *advisory context* — an LLM can still ignore a prose instruction, leak plaintext secrets, or drift during background LLM summarization. Pairing **`nektar`** + **`nektar-memory`** gives you fast local Markdown, `[[wikilink]]` backlinks, and automatic coding-session capture **plus** `> [!LOCK]` secret protection, signed handoffs, fail-closed PreToolUse blocking, 2-of-2 Spend Vaults, and offline-verifiable `.receipt.json` proofs — with **zero wallet setup** and **zero LLM calls** inside the rule engine.

---

## Install & 60-Second Quickstart

### 1. Install `nektar`

```sh
# macOS / Linux
curl -fsSL https://nektar.run/install.sh | sh

# Windows (PowerShell)
irm https://nektar.run/install.ps1 | iex

# Or build from source (Go 1.27+, zero CGO)
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
```

### 2. Save a rule, check an action, and verify offline

```sh
# 1. Save structured facts (free-form prose and ambiguous floats are rejected)
nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'

# 2. Add a deterministic allow rule (safety bans are always enforced at the base level)
nektar rule   -shard finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Check an action and export a standalone tamper-proof receipt
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json

# 4. Verify the receipt 100% offline (in terminal or at https://nektar.run/verify)
nektar verify verdict.receipt.json

# 5. Export a full readable signed .zip archive for third-party offline audit
nektar ledger export -shard finance -out finance-lawbook.zip
nektar verify finance-lawbook.zip -query 'can_spend("agent-1", "eur", 9000)'
```

### 3. Run the headless MCP & HTTP server

```sh
nektar serve
# Headless REST & 5-tool MCP server at http://127.0.0.1:18420/mcp
```

---

## Free to Start — Automatic 0-Sat Timestamping & Optional Funding

You do **not** need to buy cryptocurrency or set up a wallet to start using `nektar`:

- **Free automatic timestamping (default):** Every 20 seconds, Nektar hashes your latest changes into a single 32-byte fingerprint (your rules and notes never leave your machine) and timestamps it for free via two redundant live Mainnet Hubs (`https://overlay.nektar.run` → automatic failover to `https://overlay2.nektar.run`).
- **Optional self-funding (for direct timestamps, Spend Vaults, or running a Hub):**
  ```sh
  nektar wallet address --qr   # Send e.g. 5,000–20,000 sats from any BSV wallet
  nektar wallet sync           # Sync confirmed balance
  nektar wallet status         # Check balance & daily SpendGuard limits
  ```
  *(Optional local BSV Desktop integration via `--wallet client` on `http://127.0.0.1:3321` is also supported; direct deposit to `nektar wallet address` + `nektar wallet sync` works reliably everywhere.)*

---

## For Hub Operators (Run Your Own Nektar Hub)

Want to host a private Hub for your company or contribute a public Mainnet Hub (like `overlay.nektar.run` and `overlay2.nektar.run`)?

A Hub timestamps 32-byte fingerprints, relays encrypted syncs/backups, and resolves `name@yourdomain` handles — **without ever seeing plaintext private notes**.

```sh
# Quick start on any Linux VM with automatic HTTPS (Caddy)
nektar hub up --domain overlay.example.com

# Fund your Hub's sponsor wallet (e.g. 20,000 sats covers ~70+ batches)
nektar wallet address
nektar wallet sync

# Run the full production Hub pre-flight checklist
nektar doctor --mainnet --hub
```

For production deployments, use the ready-made OpenTofu templates in [`deploy/iac/hetzner`](deploy/iac/hetzner) and [`deploy/iac/gcp`](deploy/iac/gcp), which configure:
- **`NEKTAR_MAX_SPEND_PER_DAY=25000`** — hard daily spend ceiling so spam can never drain your Hub wallet.
- **`NEKTAR_OPERATOR_PUBKEY`** — offline cold operator key so a compromised server cannot raise its own spend limits.
- **`NEKTAR_BACKUP_DIR`** — automatic scheduled encrypted SQLite backups.
- **`nektar-hub-watchdog.timer`** — 15-minute health, disk, and low-balance alert timer.

---

## Command & MCP Cheat Sheet

### CLI Commands (`cmd/nektar`)

| Command | Plain-English Purpose |
|---|---|
| `nektar serve` / `up` / `down` | Start or stop the headless local HTTP API and MCP server (`:18420`). |
| `nektar assert` / `rule` / `policy` | Save typed facts, allow/deny rules, and hard blocklists into a Rule Book. |
| `nektar clearance` | Mint a scoped, expiring access key file so an agent can only read approved tiers and time windows. |
| `nektar adjudicate` | Ask the Rule Engine a deterministic question (`PROVEN` / `DENIED` / `UNPROVABLE`) and export `.receipt.json`. |
| `nektar verify` | Independently verify `.receipt.json`, compact `nektarr1.*` / `nektarp1.*` tokens, or signed `.zip` archives offline. |
| `nektar gate` | Block risky AI tool calls (`claude`, `cursor`, `codex`, `gemini`, `hermes`) or run a proof-gated HTTP proxy. |
| `nektar vault` | Create 2-of-2 Spend Vaults, set spending caps, review paused approvals (`escalations` / `decide`), and reconcile retries. |
| `nektar ledger` | Inspect Git history, decision logs, trigger timestamps, rotate keys, or export readable signed `.zip` snapshots. |
| `nektar wallet` / `status` / `doctor` / `ops` | Built-in wallet, Mainnet/Hub health checks, encrypted backups, and capability manifest verification. |
| `nektar hub` / `handle` / `store` / `automaton` | Connect to or host Hubs, claim `name@domain` handles, run optional paid Rule Books, or deploy L1 state machines. |

### Default 5-Tool `"judge"` MCP Profile (`:18420/mcp` or stdio)

1. **`assert_fact`** — Save typed facts into a Rule Book (rejects prose and floats).
2. **`commit_rule`** — Add deterministic allow/deny rules (enforces base-level prohibitions).
3. **`adjudicate`** — Evaluate an action (`PROVEN`, `DENIED`, `UNPROVABLE`) and emit a signed receipt.
4. **`verify`** — Check receipts or signed `.zip` snapshots offline.
5. **`ledger`** — Inspect Rule Book history, decision logs, timestamps, or export signed `.zip` archives.

*(Set `NEKTAR_TOOL_PROFILE=operator` to add 3 admin tools: `network`, `node`, `security`.)*

---

## Honesty Rule — What a Receipt Proves (and What It Doesn't)

> [!IMPORTANT]
> - **Recorded + Unaltered + Derivable, NOT Objective Truth:** A Nektar receipt proves that facts and rules were **saved, not tampered with afterward, and logically produce the verdict** — never that a fact someone entered is objectively true in the real world.
> - **Cryptographic Selective Disclosure, NOT ZK-SNARKs:** Proofs reveal only the cited records plus their Merkle paths (`gnark` / ZK-SNARKs are intentionally excluded and banned by `arch_test.go`).
> - **Partial `UNPROVABLE` Receipts:** A short `UNPROVABLE` receipt is a signed statement from the operator; independent third-party replay of `UNPROVABLE` requires a full signed `.zip` snapshot (`nektar ledger export`).

---

<details>
<summary><strong>Technical Architecture &amp; Protocol Details (For Developers &amp; Auditors)</strong></summary>

### 3-Repo Pure-Go Stack (Zero CGO)
- **[`nektar-core`](https://github.com/kryptokrates/nektar-core):** Shared pure-Go verifiable substrate (`store`, `wallet`, `lattice`, `memrepo`, `ilangcore`, `contracts`, `chain`, `archive`, `hub`, `memengine`). Sole raw private-key custody lives in `nektar-core/wallet`.
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Universal encrypted Markdown memory daemon, 6-tool MCP server, `git-remote-nektar` (`nektar://`), Secret Doors (`bsecret://`), offline MIT iLang v5.0, and Hermes Agent plugin.
- **`nektar` (this repo):** Formal Robot Judge grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246), using one canonical Google Mangle engine (`codeberg.org/TauCeti/mangle-go`) compiled identically into CLI, server, and `site/verify/verifycore.wasm` (5.30 MiB Brotli, zero SQLite).

### Key Subsystems
- **`internal/reasoning`:** Proof-emitting Google Mangle fixed-point engine (`TieredRulesDAG`, `RulesRoot` Ψ, `ABoxIndexRoot`, `ABoxPrefixSliceProof`, L0 prohibition monotonicity, `nektarr1.*` CBOR receipts, zero `net/http`).
- **`internal/policy`:** Merkle-committed v2 `PolicyDAG` (π) with complete `forbid` stratum verification and `DetectPolicyConflicts`.
- **`internal/render`:** Zero-reflect Output-as-a-Compiler preventing untrusted LLMs from injecting fake numbers or negations into verified facts.
- **`internal/verifycore`:** Single-engine offline verifier for `.receipt.json` `AuditBundle`, `nektarr1.*` / `nektarp1.*`, `PolicyDAGProof`, AtomicBEEF/BUMP SPV, and `nektar-lawbook-archive/v2` (and `v1`) `.zip` archives.
- **`internal/judge` & `{automaton,vault,offers}`:** Precompiled GGM-keyless Robot Judge service, L1 `NektarAutomaton` covenant manager, 2-of-2 BRC-181 Spend Vaults, and Hub Rulebook Service Offers.
- **Cryptography & Governance Standards:** `CLKA v3` depth-64 binary-HKDF GGM `KeyRing`s (keyless adjudication), `BRC-100` embedded wallet & provenance, `BRC-104` 0-sat Sponsored Notarization, `BRC-105` HTTP 402 metering, `BRC-179` build-pinned capability manifests, `BRC-181`/`BRC-326` 2-of-2 Spend Vaults, `BRC-369` + Rúnar Bitcoin Script covenants (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), and `NKTBAK02` AES-256-GCM backups.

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
| [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/vault-1000sat](examples/vault-1000sat/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) &middot; [examples/community-md-pool](examples/community-md-pool/README.md) | 60-second runnable demos for tool blocking, 2-of-2 spend vaults, proof-gated HTTP APIs, and an anti-poisoning community `.md` knowledge pool with micropayment reputation. |
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/verify](https://nektar.run/verify) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs, offline browser verifier, and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and production operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
