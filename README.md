# nektar

**One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.**

Runs locally as a ~22 MB background engine with an airy native Desktop Control Panel across **Claude Code, Cursor, Codex, Devin, Antigravity, Gemini**, zero-plugin **Obsidian**, and 24/7 assistants (**Hermes, OpenClaw**) — wired in via **MCP and pre-tool-call hooks**, so it never proxies your LLM API traffic.  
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

Whether you run daytime coding agents (**Claude Code / Cursor / Codex / Devin**) or a 24/7 **Hermes / OpenClaw** assistant, they all hit the same three failures:

1. **Blurred documents & drifting AI notes:** Your authoritative contracts, specs, and notes get mixed together with temporary AI guesses in fragile `MEMORY.md` files — or an agent repeats an outdated fix after the code changed.
2. **Poisonable memory & leaky secrets:** An agent reading untrusted webpages, DMs, or external skills can have its `soul.md` / `MEMORY.md` hijacked, run `rm -rf`, or leak an API key.
3. **Unverifiable sharing & incomplete reviews:** Passing raw Markdown around gives zero proof of what was tested — and standard Top-K search silently skips documents when you ask an agent to audit all 100 contracts in a folder.

**Nektar solves all three with one local-first engine underneath all your agents.**

---

## Three Core Pillars (Plus Optional Fragment Licensing)

- **1. One Shared Immutable Memory (Cleanly Separated & Drift-Checked):** Automatically captures verified fixes as immutable **Memory Fragments** across all your connected agents, keeps your human **`Primary`** documents strictly separated from AI notes and execution logs, and runs a `<2 ms` **Contextual Drift** check against live files before recall so stale advice is flagged immediately. Optional end-to-end encrypted sync between your own machines: `nektar sync pair` (or encrypted Git Space push via `nektar-memory remote-install`).
- **2. Policy Graph Rules Outside the AI:** Deterministic rules (`nektar protect`) run outside the LLM — stopping prompt injection from overwriting `soul.md` / `MEMORY.md` or your `Primary` records, blocking `git push --force` and destructive deletes, and keeping secrets isolated even while you sleep. **Tamper-evident by default:** every 20 seconds a free 32-byte **Memory Anchor** is committed via **Clock Anchoring** on public Hubs (establishing **Consensus-Time**), so history can't be quietly rewritten later (`--offline` turns it off).
- **3. Scoped Clearance, Delegated Graph Instances & Complete Audits:** Grant a teammate or auditor **one exact slice** of Immutable Memory (which `Space`, `Domain`, `Access Level`, and epochs) using expiring **Clearance KeyRings** or recipient-addressed **Delegated Graph Instances** (`MemoryPacket`) with zero master-key exposure — and switch effortlessly between `<1,800`-byte focused subgraphs and 100%-complete document sweeps (**`SweepCoverageProof`**).

*Optional expansion for creators & teams:* **Verifiable Fragment Licensing** — transfer verified `Public` subgraphs via recipient-addressed **`MemoryPacket`**s (preserving immutable author origin, multi-hop lineage, and blinded payment commitments) or issue expiring **`Clearance KeyRing`** licenses.

### Access Lattice: Three One-Word Access Levels (`Context` · `Public` · `Vault`)

| Access Level | Who Can Read It | What Belongs Here |
|---|---|---|
| **`Context`** | Your connected local AI agents + you | Default private AI context shared across Claude Code, Cursor, Codex, Devin, Hermes, and OpenClaw on your machine — inline-editable by you. |
| **`Public`** | Safe to share externally | Reusable Delegated Graph Instances (`MemoryPacket`), Reconstructive Certificates, and base Policy Graph bans (higher levels can never override base bans). |
| **`Vault`** | Isolated secrets (`> [!LOCK]` / `bsecret://`) | API keys, tokens, and private passages — separated from the AI Memory feed, hidden from prompts/search, and redacted on export. |

### Source Truth vs. AI Notes: Three Epistemic Strata (`Primary` · `Verified` · `Unverified`)

| Epistemic Stratum | How It Is Created | Guarantees |
|---|---|---|
| **`Primary`** | Written by you (Control Panel, CLI, Obsidian), imported folders/contracts (`nektar ingest`), or **Pinned Rules** | **Immutable against AI agents** — agents cannot overwrite, delete, or path-shadow `Primary` truth, and only `Primary` records can auto-draft executable **Rules**. |
| **`Verified`** | AI fixes corroborated by live file hashes/tests, **Ruled-Out** dead-ends, or verified **`MemoryPacket`** imports | Active while cited code matches (`<2 ms` Contextual Drift check); external `MemoryPacket` imports cap at `Verified` so foreign data never becomes local `Primary` authority. |
| **`Unverified`** | Working AI notes and hypotheses | Linked back to `Primary` records via `Refines` lineage instead of overwriting them; ages out of recall automatically after 14 days if unconfirmed. |

> **Fast Subgraphs vs. 100% Complete Audits:** Normal turns inject a focused `<1,800`-byte subgraph in `<140 ms`. When you ask an agent to check *every* contract or spec without skipping a single file, Nektar switches to an **Exhaustive Sweep** (`recall` `mode="exhaustive", stratum="primary"`) and seals a cryptographic **`SweepCoverageProof`** proving zero documents were omitted.

---

Run `nektar demo -open` to see it work, or check **[docs/GUIDE.md](docs/GUIDE.md)** if something isn't working.

## Start in 30 Seconds

### 1. Install

```sh
# macOS / Linux
curl -fsSL https://nektar.run/install.sh | sh

# Windows (PowerShell)
irm https://nektar.run/install.ps1 | iex
```

### 2. Connect your AI tools & turn on the Rules

```sh
nektar setup
```

That's it. `nektar setup` detects your installed Desktop apps, IDEs, CLIs, and 24/7 assistants (Claude Code, Claude Desktop, Cursor, Codex, Devin, Antigravity, Gemini, Hermes, OpenClaw, OpenBot), connects them to your shared **Context**, and arms baseline Rules. Open the native Control Panel anytime with `nektar --open` to run live end-to-end connection verification across your AIs and Hubs. (Using **Obsidian** or plain Markdown folders? Zero plugins needed: run `nektar ingest ~/Obsidian/MyVault` and `nektar materialize ~/Obsidian/MyVault-NektarView -format obsidian --read-only` — see [Using Nektar with Obsidian](docs/GUIDE.md#7-using-nektar-with-obsidian).)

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
| `nektar` / `nektar --open` | Prints live Memory + Rules status in your terminal, or opens the native Desktop Control Panel (`Live · Memory · Rules · Proofs`). |
| `nektar setup` | Connects your AI tools and starts the local background engine. |
| `nektar protect` | Arms Rules packs (`--autopilot`, `--web-shield`, `--spend-limit 50eur`). Run `nektar rules` to read them in plain English. |
| `nektar share` | Previews **Shared vs. Private** boundaries (`-preview`) and exports a signed `MemoryPacket` Delegated Graph Instance (`-out fix.packet.json`). |
| `nektar handoff --copy` | Generates a compact, secret-scrubbed context packet to switch mid-task between Claude Code, Cursor, Codex, Devin, Gemini, or Hermes. |
| `nektar undo` | Cancels a recent auto-saved Memory Fragment within 5 minutes before Clock Anchoring commits it. |
| `nektar verify` | Audits your workspace (memory, Contextual Drift, Policy Graph Rules; `--strict` for CI) — or checks any PR `.md`, `MemoryPacket` JSON, `.receipt.json` Reconstructive Certificate (including `SweepCoverageProof`), or `nektar-lawbook/json` snapshot offline. |
| `nektar adopt <file>` | Safely verifies and imports someone else's `MemoryPacket` JSON into `Verified` quarantine (`Tainted=true`) before recall. |

---

## Privacy, Cost, Exit & Failure Guarantee

> [!IMPORTANT]
> - **Your data stays on your device:** **Context** and **Vault** items stay encrypted locally on your machine. Wrap any sensitive paragraph in `> [!LOCK]` to move it automatically into **Vault** (out of search, chat bots, and exports). Forgotten inline API keys are auto-swapped into `bsecret://` **Vault** handles (`{{NAME}}`).
> - **\$0 forever & zero lock-in:** Local **Immutable Memory**, **Policy Graph Rules**, offline **Reconstructive Certificates**, **Clearance KeyRings**, opt-in **Device sync**, and Hub-sponsored **Clock Anchoring** (a 32-byte anonymous Memory Anchor, disabled with `--offline`) need zero account, zero subscription, and zero wallet. Leave anytime with `nektar materialize ~/Notes -format md` (or `-format obsidian`) — and if `nektar.run` disappears tomorrow, every `.receipt.json`, `MemoryPacket`, and `nektar-lawbook/json` snapshot still verifies 100% offline in the local Nektar app or `nektar verify`.
> - **Fail-safe on both sides:** Protected commands, `Primary` immutability guards, and governed writes **fail closed** (`DENIED` / `UNPROVABLE` — never guess when Nektar stops or lacks proof), while read-only memory prefetch fails open on timeout (`<140 ms` budget) so typing never freezes.
> - **What a Reconstructive Certificate proves (and doesn't):** Proofs verify that fragments, 100%-complete document sweeps, steps, and rules were **saved, executed in order, consistent, and not altered afterward** — never that a human claim is objectively true in the real world. Nektar uses cryptographic selective disclosure, not ZK-SNARKs.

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

Run `nektar --help-all` to see all advanced operator commands, including daemon controls (`nektar serve` / `up` / `down`).

</details>

<details>
<summary><strong>For Power Users: Fragment Licensing &amp; Hub Operators</strong></summary>

- **License & transfer verified subgraphs (`MemoryPacket` & `KeyRing`):** Export recipient-addressed `MemoryPacket` Delegated Graph Instances preserving immutable `Origin` + `TransferHop` lineage and blinded `PaymentCommitment`s (`nektar share`), or grant epoch-bounded `Clearance KeyRing` access (`[MinEpoch..MaxEpoch]`, revoked on future updates by rotating epochs).
- **Run your own private or public Clock Anchoring Hub:** `nektar hub up --domain overlay.example.com` (automatic HTTPS via Caddy, plus OpenTofu IaC templates in [`deploy/iac/hetzner`](deploy/iac/hetzner) and [`deploy/iac/gcp`](deploy/iac/gcp)). See [nektar.run/docs#hub-operators](https://nektar.run/docs#hub-operators).
- **Optional self-funding:** Run `nektar wallet address --qr` and `nektar wallet sync` only if you want direct self-funded L1 `NektarAnchor` Clock Anchoring or to sponsor a Hub.
</details>

<details>
<summary><strong>For Developers &amp; Auditors: Architecture, Specs &amp; Build From Source</strong></summary>

Nektar is built from modular zero-CGO pure-Go repositories grounded in [`arXiv:2506.13246v1`](https://arxiv.org/html/2506.13246v1):
- **`nektar` (this repo):** Unified CLI + Policy Graph Rules & Proof Engine (`:18420`, single canonical `codeberg.org/TauCeti/mangle-go` engine, `verifycore`, and `connprobe` live AI/Hub verifier).
- **[`nektar-memory`](https://github.com/kryptokrates/nektar-memory):** Shared local Immutable Memory daemon (`:18422`), `<2 ms` Contextual Drift checker, focused & exhaustive `SweepCoverageProof` recall, **Vault** Access Level siphoning, `MemoryPacket` exporter, Secret Doors, and client hooks.
- **[`nektar-core`](https://github.com/kryptokrates/nektar-core):** Shared pure-Go storage, Dual-Class Merkle Automaton (`RecordClassFragment` vs. `RecordClassTrace`), canonical `epistemic.Resolve` 3-stratum spine (`Primary` · `Verified` · `Unverified`), Git-DAG (`memrepo`), `CLKA v3` Access Lattice encryption & Clearance `KeyRing` slices, wallet custody, archive verification, and Hub substrate.
- **[`nektar-frontend`](https://github.com/kryptokrates/nektar-frontend):** Embedded native Desktop Control Panel (`localapp`: `Live · Memory · Rules · Proofs`).

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .
```

See [docs/specs/00-product-thesis.md](docs/specs/00-product-thesis.md) and [docs/specs/01-system-blueprint.md](docs/specs/01-system-blueprint.md) for the calibrated 6-file spec suite (`00`–`05`: product thesis, 30,000-foot system blueprint, surfaces, memory/sync, rules/proofs/doors, and runtime/storage/anchoring) and [CHANGELOG.md](CHANGELOG.md) for release notes.

</details>

## Further Reading

| Guide | What it covers |
|---|---|
| [docs/specs/00-product-thesis.md](docs/specs/00-product-thesis.md) &middot; [01-system-blueprint.md](docs/specs/01-system-blueprint.md) | Product thesis, 30,000-foot system blueprint, and behavioral specs `02`–`05` (Surfaces, Memory & Sync, Rules & Doors, Runtime & Anchoring). |
| [examples/community-md-pool](examples/community-md-pool/README.md) &middot; [examples/two-agents-60s](examples/two-agents-60s/README.md) &middot; [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) | Runnable demos for anti-poisoning Delegated Graph Instances, agent handoffs, tool blocking, and proof-gated APIs. |
| [nektar.run/docs](https://nektar.run/docs) &middot; [nektar.run/llm.txt](https://nektar.run/llm.txt) | Plain-English web docs and complete agent manual. |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [docs/OPERATIONS.md](docs/OPERATIONS.md) | Deep-dive architecture, cryptographic proofs, and operations. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and security reporting. |

Released under the [MIT License](LICENSE).
