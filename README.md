# nektar

**One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.**

Runs locally as a ~22 MB background daemon across **Claude Code, Cursor, Codex, Gemini**, zero-plugin **Obsidian**, and 24/7 assistants (**Hermes, OpenClaw**) — wired in via **MCP and pre-tool-call hooks**, so it never proxies your LLM API traffic.  
Free & MIT-licensed forever in local mode. No cloud database. No account. No wallet required.

<p align="center">
  <a href="https://nektar.run"><strong>nektar.run</strong></a> &middot;
  <a href="https://nektar.run/docs"><strong>Docs</strong></a> &middot;
  <a href="https://nektar.run/llms.txt"><strong>For AI Agents (llms.txt)</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-memory"><strong>nektar-memory</strong></a> &middot;
  <a href="https://github.com/kryptokrates/nektar-core"><strong>nektar-core</strong></a>
</p>

---

## Why Nektar Exists

Whether you run daytime coding agents (**Claude Code / Cursor / Codex**) or a 24/7 **Hermes / OpenClaw** assistant, they all hit the same three failures:

1. **Isolated, drifting memory (Epistemic & Contextual Drift):** Yesterday's breakthrough lives in one tool's fragile `MEMORY.md` file. Tomorrow another agent wastes 20 minutes rediscovering it — or trusts a stale fragment after the code changed.
2. **Poisonable memory & leaky secrets:** An agent reading untrusted webpages, Telegram/Discord DMs, or stranger-authored skills can have its `soul.md` / `MEMORY.md` hijacked, run `rm -rf`, or leak an API key.
3. **Unverifiable sharing:** Passing raw Markdown files around gives zero proof of what was tested and invites prompt injection into another agent's memory.

**Nektar solves all three with one local-first engine underneath all your agents.**

---

## Three Core Pillars (Plus Optional Creator Expansion)

- **1. One Shared Immutable Memory (Contextual-Drift-Checked):** Encrypts verified work fixes as immutable **Memory Fragments** automatically across Claude Code, Cursor, Codex, Gemini, Hermes, OpenClaw, and Obsidian (no manual *"please save this"*), keeps failed dead-ends separate, and runs a `<2 ms` **Contextual Drift** check against live files before recall so stale fragments are flagged automatically. Optional end-to-end encrypted sync of your rules, facts, and fragment summaries between your own machines: `nektar sync pair` (or encrypted Git Space push via `nektar-memory remote-install`).
- **2. Policy Graph Rules Outside the AI:** Deterministic rules (`nektar protect`) run outside the LLM — stopping prompt injection from overwriting `soul.md` / `MEMORY.md`, blocking `git push --force` and destructive deletes, rejecting contradictory writes, and keeping secrets isolated even while you sleep. **Tamper-evident by default:** every 20 seconds a free 32-byte **Memory Anchor** is committed via **Clock Anchoring** on public Hubs (establishing **Consensus-Time**), so history can't be quietly rewritten later (`--offline` turns it off).
- **3. Scoped Clearance & Delegated Graph Instances:** Grant a teammate, contractor, or auditor **one exact slice** of Immutable Memory (which project `Space`, which topic `Domain`, which `Access Level`, which epochs) using expiring cryptographic **Clearance KeyRings** (`Privilege-Level Seeds`) or portable **Delegated Graph Instances** (`MemoryPacket`) — with **zero** master-key exposure.

*Optional expansion for creators:* **Live Pay-Per-Answer BSV Oracles** — share verified `nektar-lawbook/json` Policy Graph snapshots or host pay-per-answer HTTP 402 **Live Oracles** (`nektar store`, `--tunnel`) that keep specialist fragments on your machine with zero `.zip` copy-piracy.

### Access Lattice: Three One-Word Access Levels (`Context` · `Public` · `Vault`)

| Access Level | Who Can Read It | What Belongs Here |
|---|---|---|
| **`Context`** | Your connected local AI agents | Default private AI context shared across Claude Code, Cursor, Codex, Hermes, and OpenClaw on your machine — inline-editable by you. |
| **`Public`** | Safe to share externally | Reusable Delegated Graph Instances (`MemoryPacket`), Reconstructive Certificates, and base Policy Graph bans (higher levels can never override base bans). |
| **`Vault`** | Isolated secrets (`> [!LOCK]` / `bsecret://`) | API keys, tokens, and secrets — separated from the AI Memory feed, hidden from prompts/search, and redacted on export. |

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

### 2. Connect your AI tools & turn on the Rules

```sh
nektar setup
```

That's it. `nektar setup` detects Claude Code, Cursor, Codex, Gemini, OpenClaw, and Hermes, connects them to your shared **Context**, and turns on baseline Rules. (Using **Obsidian** or plain Markdown folders? Zero plugins needed: run `nektar ingest ~/Obsidian/MyVault` and `nektar materialize ~/Obsidian/MyVault-NektarView -format obsidian --read-only` — see [Using Nektar with Obsidian](docs/GUIDE.md#7-using-nektar-with-obsidian).)

### 3. See it work in 60 seconds (optional)

```sh
nektar demo -open
```

Runs a quick two-agent demo (Agent A fixes a bug and passes tests → Agent B immediately reuses the verified fix) and verifies the signed offline Reconstructive Certificate / `MemoryPacket` Delegated Graph Instance.

---

## Everyday Commands

You rarely need to touch the terminal once `nektar setup` is done. When you do, these are the only commands you need:

| Command | What it does |
|---|---|
| `nektar` | Shows a live Memory + Rules status overview (connected agents, saved fixes, active rules). |
| `nektar setup` | Connects your AI tools and starts the local background engine. |
| `nektar protect` | Arms Rules packs (`--autopilot`, `--web-shield`, `--spend-limit 50eur`). Run `nektar rules` to read them in plain English. |
| `nektar proof` | Previews **Context** / **Vault** Access Level boundaries and exports a signed `MemoryPacket` Delegated Graph Instance (`.json`) or Reconstructive Certificate (verify in the local Nektar app or `nektar verify`). |
| `nektar handoff --copy` | Generates a compact, secret-scrubbed context packet to switch mid-task between Claude Code, Cursor, Codex, Gemini, or Hermes. |
| `nektar undo` | Cancels a recent auto-saved Memory Fragment within 5 minutes before Clock Anchoring commits it. |
| `nektar verify` | Audits your workspace (memory, Contextual Drift, Policy Graph Rules; `--strict` for CI) — or checks any PR `.md`, `MemoryPacket` JSON, `.receipt.json` Reconstructive Certificate, or `nektar-lawbook/json` snapshot offline (or in the local Nektar app). |
| `nektar adopt <file>` | Safely verifies and imports someone else's `MemoryPacket` JSON fix into quarantine before active recall. |

---

## Privacy, Cost, Exit & Failure Guarantee

> [!IMPORTANT]
> - **Your data stays on your device:** **Context** and **Vault** items stay encrypted locally on your machine. Wrap any sensitive paragraph in `> [!LOCK]` to move it automatically into **Vault** (out of search, chat bots, and exports). Forgotten inline API keys are auto-swapped into `bsecret://` **Vault** handles (`{{NAME}}`).
> - **\$0 forever & zero lock-in:** Local **Immutable Memory**, **Policy Graph Rules**, offline **Reconstructive Certificates**, **Clearance KeyRings**, opt-in **Device sync**, and Hub-sponsored **Clock Anchoring** (a 32-byte anonymous Memory Anchor, disabled with `--offline`) need zero account, zero subscription, and zero wallet. Leave anytime with `nektar materialize ~/Notes -format md` (or `-format obsidian`) — and if `nektar.run` disappears tomorrow, every `.receipt.json` and `nektar-lawbook/json` snapshot still verifies 100% offline in the local Nektar app or `nektar verify`.
> - **Fail-safe on both sides:** Protected commands and governed writes **fail closed** (`DENIED` / `UNPROVABLE` — never guess when Nektar stops or lacks proof), while read-only memory prefetch fails open on timeout (`<140 ms` budget) so typing never freezes.
> - **What a Reconstructive Certificate proves (and doesn't):** Proofs verify that fragments, steps, and rules were **saved, executed in order, consistent, and not altered afterward** — never that a human claim is objectively true in the real world. Nektar uses cryptographic selective disclosure, not ZK-SNARKs.

---

<details>
<summary><strong>Advanced: Policy Graph Rules, Scoped Clearance KeyRings &amp; Reconstructive Certificates</strong></summary>

Write deterministic allow/deny rules outside any LLM prompt (evaluated by a single pure-Go Google Mangle engine), export scoped `nektar-lawbook/json` snapshots, and verify them offline:

```sh
# 1. Save structured facts
nektar assert -space finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'

# 2. Add a deterministic allow rule (base Public-level bans can never be bypassed)
nektar rule -space finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Evaluate and save a standalone Reconstructive Certificate
nektar adjudicate -space finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json

# 4. Mint a scoped Clearance KeyRing (one Space, Domain, Access Level & epoch window — never Vault)
nektar clearance -space finance -domains billing -min-epoch 1 -max-epoch 10 -zones public,context -out handoff.keyring.json

# 5. Export & verify a scoped JSON Rules snapshot 100% offline (checks Merkle roots, signatures, monotonicity & consistency)
nektar ledger export -space finance -out finance-lawbook.json
nektar verify verdict.receipt.json
nektar verify finance-lawbook.json -query 'can_spend("agent-1", "eur", 4500)'
```

Run `nektar help --all` to see all advanced commands, including MCP server controls (`nektar serve` / `up` / `down`).

</details>

<details>
<summary><strong>For Power Users: Live Pay-Per-Answer Oracles &amp; Hub Operators</strong></summary>

- **Monetize specialist knowledge without copy piracy (Live Oracle):** Keep your rule-gated Memory private on your machine and serve pay-per-answer `nektarr1.*` selective-disclosure proofs over BRC-105 HTTP 402 (`x-bsv-payment`).
- **Run your own private or public Clock Anchoring Hub:** `nektar hub up --domain overlay.example.com` (automatic HTTPS via Caddy, plus OpenTofu IaC templates in [`deploy/iac/hetzner`](deploy/iac/hetzner) and [`deploy/iac/gcp`](deploy/iac/gcp)). See [nektar.run/docs#hub-operators](https://nektar.run/docs#hub-operators).
- **Optional self-funding:** Run `nektar wallet address --qr` and `nektar wallet sync` only if you want direct on-chain Clock Anchoring, paid Live Oracles, or to host a Hub.
</details>

<details>
<summary><strong>For Developers &amp; Auditors: Architecture, Specs &amp; Build From Source</strong></summary>

Nektar is split into three zero-CGO pure-Go repositories grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246):
- **`nektar` (this repo):** Unified CLI + Policy Graph Rules & Proof Engine (`:18420`, single canonical `codeberg.org/TauCeti/mangle-go` engine).
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Shared local Immutable Memory daemon (`:18422`), `<2 ms` Contextual Drift checker, **Vault** Access Level siphoning, `MemoryPacket` Delegated Graph Instance exporter, Secret Doors, and IDE hooks.
- **[`nektar-core`](https://github.com/kryptokrates/nektar-core):** Shared pure-Go storage, Git-DAG (`memrepo`), `CLKA v3` Access Lattice encryption & Clearance `KeyRing` slices, wallet custody, archive verification, and Hub substrate.

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .
```

See [docs/specs/00-product-thesis.md](docs/specs/00-product-thesis.md) and [docs/specs/01-system-blueprint.md](docs/specs/01-system-blueprint.md) for the calibrated 6-file spec suite (`00`–`05`: product thesis, 30,000-foot system blueprint, surfaces, memory/sync, rules/proofs/doors, and runtime/storage/oracles) and [CHANGELOG.md](CHANGELOG.md) for release notes.

</details>

## Further Reading

| Guide | What it covers |
|---|---|
| [docs/specs/00-product-thesis.md](docs/specs/00-product-thesis.md) &middot; [01-system-blueprint.md](docs/specs/01-system-blueprint.md) | Product thesis, 30,000-foot system blueprint, and behavioral specs `02`–`05` (Surfaces, Memory & Sync, Rules & Doors, Runtime & Oracles). |
| [examples/community-md-pool](examples/community-md-pool/README.md) &middot; [examples/two-agents-60s](examples/two-agents-60s/README.md) &middot; [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) | Runnable demos for anti-poisoning Delegated Graph Instances, agent handoffs, tool blocking, and proof-gated APIs. |
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
