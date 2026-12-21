# nektar

**Every important agent task automatically becomes a verifiable, reusable memory.**
*(Jede wichtige Agentenarbeit wird automatisch zur überprüfbaren, wiederverwendbaren Erinnerung — ergänzt durch harte lokale Schutzregeln außerhalb der KI.)*

Nektar gives you **one unified CLI (`nektar`)** backed by two isolated zero-CGO Go engines across a cryptographic Glass Wall (zero cloud database, zero wallet setup, zero LLM calls inside the verification boundary):
- **Brain ([`nektar-memory`](https://github.com/kryptokrates/nektar-memory), `:18422`):** Automatically captures verified fixes, filters failed dead-ends, locks private notes (`> [!LOCK]`), offers a 5-minute pre-anchor `nektar undo`, and exports self-verifying offline **`.proof.html` Proof Cards**.
- **Spine (`nektar`, `:18420` — this repo):** Enforces hard pre-tool safety rules outside the AI (`nektar protect`), translates compiled Mangle logic 1:1 into plain English (`nektar rules`), caps agent spending, and signs offline-verifiable receipts (`nektar verify`). See [CHANGELOG.md](CHANGELOG.md) for release notes.

<p align="center">
  <a href="https://nektar.run"><strong>nektar.run</strong></a> &middot;
  <a href="https://nektar.run/docs"><strong>Docs</strong></a> &middot;
  <a href="https://nektar.run/llms.txt"><strong>llms.txt (For AI Agents)</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-memory"><strong>nektar-memory</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-core"><strong>nektar-core</strong></a>
</p>

---

## Experience the 60-Second Aha Moment

Two agents, one problem: **Agent A** investigates a bug, fixes the file, and passes tests — Nektar automatically seals the verified solution while keeping private secrets local. **Agent B** starts on the same problem and reuses the verified fix in milliseconds instead of repeating the investigation.

```sh
# 1. Unified 60-second Brain + Shield demo (memory reuse + DENIED force-push receipt + .proof.html card)
nektar demo -open

# 2. Arm zero-Datalog pre-tool safety rules & inspect them in plain English
nektar protect
nektar rules
nektar protect --test "git push --force origin main"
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

Connect Claude Code, Cursor, Codex, OpenBot, and Gemini — and arm the baseline Safety Shield — in **one command**:

```sh
nektar setup
```

Share any completed agent task as a self-verifying offline **`.proof.html` Proof Card**, undo inside the 5-minute pre-anchor grace window, or verify any proof offline:

```sh
nektar proof                    # Open your latest self-verifying .proof.html Proof Card in 1 click
nektar share -open -copy        # Preview Shared vs. Private secrets & copy PR/Slack summary
nektar undo                     # Cancel a recent auto-saved memory within 5 minutes
nektar adopt fix.proof.html     # Verify signature offline & adopt into your own agents' memory
nektar verify                   # 4-pillar workspace memory, code-drift & safety shield audit (--strict for CI)
nektar verify fix.proof.html    # Universal offline verifier (.proof.html, PR .md, .receipt.json, .zip, nektarr1.*)
```

---

## Hard Safety Rules & Offline Receipts (`nektar`)

When an AI agent needs a hard allow/deny boundary outside the model prompt:

```sh
# 1. Save structured facts (ambiguous prose and floats are rejected)
nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'

# 2. Add a deterministic allow rule (base-level prohibitions can never be bypassed)
nektar rule -shard finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Check an action and save a standalone receipt
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json

# 4. Verify 100% offline in your terminal (no account, nothing uploaded)
nektar verify verdict.receipt.json
```

---

## Everyday Commands & MCP Surface

| Command | Plain-English Purpose |
|---|---|
| `nektar` / `nektar setup` | Live Brain + Shield pulse, or 1-command zero-config setup across Claude Code, Cursor, Codex, OpenBot & Gemini. |
| `nektar protect` / `nektar rules` | Arm zero-Datalog safety packs (`--autopilot`, `--web-shield`, `--spend-limit 50eur`) & view active rules in plain English. |
| `nektar demo` / `share` / `adopt` / `undo` | 60s Brain + Shield demo, self-verifying `.proof.html` Proof Cards, offline adoption, and 5-minute pre-anchor undo. |
| `nektar verify` | Bare 4-pillar workspace memory, code-drift & safety audit (`--strict` for CI), or universal offline verifier for `.proof.html`, PR `.md`, `.receipt.json`, signed `.zip`, `nektarp1.*`, and `nektarr1.*`. |
| `nektar assert` / `rule` / `adjudicate` | Advanced Mangle Datalog facts, rules, and formal verdicts (`nektar help --all`). |
| `nektar serve` / `up` / `down` | Manage the background engine (`:18420` + `:18422`) and 5-tool `"judge"` MCP server (`assert_fact`, `commit_rule`, `adjudicate`, `verify`, `ledger`). |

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
- **`nektar` (this repo):** Formal Robot Judge grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246), using one canonical Google Mangle engine (`codeberg.org/TauCeti/mangle-go`) compiled identically into CLI and server.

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
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and production operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
