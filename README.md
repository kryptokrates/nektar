<p align="center">
  <a href="https://nektar.run">
    <img src="logo.svg" width="88" alt="Nektar logo" />
  </a>
</p>

<h1 align="center">nektar</h1>

<p align="center">
  <strong>Deterministic, Proof-Carrying Datalog Merkle Automaton ("Robot Judge") &amp; Autonomous Agent Safety Governor.</strong>
</p>

<p align="center">
  One static zero-CGO Go 1.27 binary (v0.5.5) &middot; Single canonical Google Mangle engine (CLI + Browser WASM) &middot; CLKA v3 GGM KeyRings &middot; BRC-179 / BRC-181 / BRC-326 &middot; 2-of-2 BSV Spend Vaults
</p>

<p align="center">
  <a href="https://github.com/kryptokrates/nektar/actions/workflows/ci.yml"><img src="https://github.com/kryptokrates/nektar/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/kryptokrates/nektar/releases"><img src="https://img.shields.io/github/v/release/kryptokrates/nektar?color=f7991b&label=Release" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Go-1.27%20Zero--CGO-00ADD8?logo=go&logoColor=white" alt="Go 1.27 Zero-CGO" />
  <img src="https://img.shields.io/badge/Engine-Mangle%20Datalog-111827" alt="Google Mangle Datalog" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-16a34a" alt="MIT License" /></a>
  <a href="https://nektar.run"><img src="https://img.shields.io/badge/Web-nektar.run-221e1d" alt="nektar.run" /></a>
</p>

<p align="center">
  <a href="#60-second-copy-paste-demos">60-Second Demos</a> &middot;
  <a href="#three-turnkey-enforcement-gates">3 Enforcement Gates</a> &middot;
  <a href="#the-glass-wall-stack">Glass Wall Stack</a> &middot;
  <a href="#quickstart">Quickstart</a> &middot;
  <a href="#cli--mcp-reference">CLI &amp; MCP</a> &middot;
  <a href="#security-selective-disclosure--honesty-rule">Honesty Rule</a>
</p>

---

## Why Nektar?

Probabilistic LLMs and cosine-similarity vector databases **guess** — they cannot guarantee that a financial approval, compliance decision, tool invocation, or autonomous agent spend cap follows a locked rulebook without hallucination or silent drift.

**Nektar v0.5.5** is a pure, deterministic Go **Robot Judge** built on [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) and the pure-Go **LightBSV** stack — **zero LLMs, zero vector embeddings, zero probabilistic shortcuts inside the trust boundary**:

- **Locked Law Book (`memrepo` + SQLite WAL):** Stores strictly typed ground assertions (`CanonicalAssertion` + Mangle ground atoms), stratified Horn clauses (`TieredRulesDAG`), and deductive authorization policies (`PolicyDAG` v2). Enforces `predicate_schema/3`, `analysis.Stratify`, L0 prohibition monotonicity, deterministic numeric/aggregation rules (floats banned in consensus Law Books), and active-ABox consistency transactionally at write time — raw prose is rejected deterministically.
- **Cryptographic Clearance Lattices (`CLKA v3` + GGM Binary-HKDF `KeyRing`):** Depth-64 GGM interval trees mathematically bound both `MinEpoch` and `MaxEpoch` per `(shard, tier)` and `(shard, domain)`. `EvaluateLawBookWithKeyRing` holds **zero master-key reference**: two callers with different `KeyRing`s mathematically decrypt and derive only what their keys unlock.
- **Proof-Emitting Fixed-Point Engine (`codeberg.org/TauCeti/mangle-go`):** One single canonical Datalog engine runs identically in CLI, server, and `verifycore.wasm` (`5.29 MiB` Brotli, frozen import graph enforced by `arch_test.go`). Every `adjudicate` call produces strictly **`PROVEN`** (full derivation tree $\Pi$ + per-tier `ABoxIndexRoot` non-membership & hashed prefix-slice proofs + v2 `PolicyDAGProof`), **`DENIED`** (formal prohibition proof), or hard **`UNPROVABLE`** silence.
- **Production Agent Governance (`BRC-179` + `BRC-181` + `BRC-326`):**
  - **[BRC-179](https://bsv.brc.dev/wallet/0179) Build-Pinned Capability Manifests:** Cryptographically pins the exact allowed capabilities across `strict-readonly`, `judge`, and `operator` profiles (`nektar ops manifest verify`).
  - **[BRC-181](https://bsv.brc.dev/wallet/0181) Signed Autonomous Spend Policies & Attended `ESCALATE`:** Enforces signed per-tx caps, rolling windows, rate limits, destination allowlists, and durable attended `ESCALATE` holds with normative Check-1 re-entry, atomic `deciding` lock, and immediate `KeyRing` seed scrubbing on completion.
  - **[BRC-326](https://bsv.brc.dev/wallet/0326) Structured Failure Presentation:** Cleanly separates `policy-blocked` vs. `permission-denied` vs. `uncertain-delivery` (`ERR_BROADCAST_UNCERTAIN` with captured candidate `txid` and safe chain reconciliation — never a blind Retry button).
- **Unified Automaton Ledger & BSV SPV Anchoring:** Commits every verdict into hash-chained v2 `AdjudicationTransition` steps ($q_{i-1} \to q_i$) anchored via Rúnar `NektarAnchor` (or 0-sat BRC-104 Hub Sponsored Notarization sending only a 32-byte root), with optional L1 Rúnar `NektarAutomaton` covenants and a lean `DisclosureSale` + `BRC-105` Formal Store.

> Verify a real Robot Judge verdict and tamper with 1 character offline in your browser at **[nektar.run/verify](https://nektar.run/verify)**.

---

## 60-Second Copy-Paste Demos

See why Nektar matters in under a minute — zero external setup, zero wallet required (`--network memory` default, `--network testnet|main` supported):

```sh
# Demo 1: Stateless PreToolUse Agent Gate (Claude Code, Cursor, Codex, Gemini, Hermes)
# Proves `git status`, blocks credential exfiltration, hard-blocks `rm -rf /`, and verifies nektarr1.* offline.
go run ./examples/gate-60s

# Demo 2: 1,000-sat 2-of-2 BSV Spend Vault + BRC-181 Limits + Attended ESCALATE + Offline .receipt.json Verify
go run ./examples/vault-1000sat

# Demo 3: Proof-Gated HTTP API Middleware (pkg/proofgate + nektarp1.* request-bound headers)
go run ./examples/proofgated-api
```

---

## Three Turnkey Enforcement Gates

Nektar enforces verdicts cryptographically — never relying on polite system prompts:

| Gate | Mechanism | How Bypass Is Prevented |
|---|---|---|
| **Gate 1 — Proof-Gated API (`pkg/proofgate` & `nektar gate proxy`)** | Drop-in Go HTTP middleware & standalone reverse proxy requiring a fresh `X-Nektar-Proof: nektarp1.*` header. | Binds `req_method`, `req_uri` (path + raw query), and `req_body_sha256` inside `InputDigest`, verifies Judge signature + Mangle derivation offline, and blocks replays via `Transition.ID`. |
| **Gate 2 — 2-of-2 BSV Spend Vault (`nektar vault`)** | 2-of-2 multisig UTXO co-signed by the agent key + Judge key, governed by Mangle `can_spend_sats(...)` + signed **BRC-181** policies. | Agent cannot move funds unilaterally. Judge enforces single external output, `maxFeeSats` cap, dust checks, `0x41` `AllForkID` sighash, atomic `deciding` lock, and BRC-326 `uncertain-delivery` reconciliation. |
| **Gate 3 — Stateless `PreToolUse` Guardrail (`nektar gate`)** | 1-line fail-closed hook for Claude Code, Cursor, Codex, Gemini CLI, and **Hermes** (`nektar-hermes` v0.5.5) using self-sovereign `agent.cred.json` (`~/.config/nektar/creds/`). | Resolves symlinks, normalizes edit aliases to `file_write`, protects credential/hook paths via built-in self-fence, accepts tighten-only `ilang_mode` (`f_v5`), and emits verifiable `nektarr1.*` receipts. |

---

## The Glass Wall Stack (`nektar` × `nektar-memory` × LightBSV)

Nektar enforces a strict **Glass Wall** across three clean, zero-duplication repositories ([RFC-007](docs/experimental/rfcs/RFC-007-glass-wall-ilang-lightbsv-interop.md)):

```mermaid
flowchart LR
    subgraph OUTSIDE["Outside the Glass Wall — Sovereign Working Brain (nektar-memory)"]
        MB["Markdown Brains &amp; Mem-Forever / Imprint<br/>BRAIN.md · memory/*.md · handoff/CURRENT.md · log/**"]
        IL["100% Offline MIT iLang (internal/ilang)<br/>Pinned Canon · ~400-tok Boot · ::PROGRESS · f_v5"]
        GR["git-remote-nektar (nektar://) &amp; Doors<br/>Works with core.hooksPath=no-hooks · bsecret:// + borg · L80 blogs"]
    end

    subgraph WALL["The Glass Wall — Nektar v0.5.5 Robot Judge (100% Deterministic Go)"]
        GW["5-Tool Judge MCP + 3 Enforcement Gates<br/>pkg/proofgate · 2-of-2 BSV Vaults · nektar gate"]
        ME["Canonical Google Mangle + PolicyDAG v2 + CLKA v3 KeyRings<br/>BRC-179 Pins · BRC-181 Spend Policies · BRC-326 Failures · internal/render"]
        AT["Unified v2 AdjudicationTransition Ledger<br/>q_i = DSHA256(q_{i-1} || σ_i || ABoxRoot || Ψ || π || K || H(Π_i) || out_i)"]
    end

    subgraph BSV["Behind the Glass Wall — LightBSV Substrate (nektar-core)"]
        L1["NektarAnchor · NektarAutomaton · DisclosureSale · 0-Sat Sponsored Relay<br/>bstore · bsecret · borg · blogs · bfinger · overlay-engine"]
    end

    subgraph VERIFY["Zero-Trust Single-Engine Verifier"]
        WASM["verifycore.wasm (5.29 MiB .br) &amp; nektar verify<br/>Same Canonical mangle-go Engine · Offline SPV + Law Book .zip Replay"]
    end

    MB & IL --> GR -. "Structured nektar-facts &amp; tighten-only f_v5" .-> GW
    GW --> ME --> AT --> L1
    AT -. ".receipt.json / nektarr1.* / nektar-lawbook/v1 .zip" .-> WASM
    L1 -. "BEEF / BUMP / 0x03 Composite SPV" .-> WASM
```

- **`nektar` (this repo):** Pure formal Robot Judge, Mangle/PolicyDAG engine, Output-as-a-Compiler, BRC-179/181/326, 3 Enforcement Gates, Formal Store, and 4-tab Svelte 5 Console (`Rules · Check · History · Verify`).
- **[`nektar-memory`](../nektar-memory):** Universal Git-versioned Markdown memory companion, 100% offline SHA-256-pinned MIT iLang, `Mem-Forever` brain layout, `git-remote-nektar` (`nektar://` filtered remote), and `bsecret://` + `borg` cryptographic doors.
- **[`nektar-core`](../nektar-core):** Shared pure-Go zero-CGO verifiable substrate (`memrepo`, `lattice`, `wallet`, `contracts`, `chain`, `bstack`, `hub`).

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

**From source (Go 1.27+, `CGO_ENABLED=0`)**
```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
nektar serve
```

`nektar serve` starts the local Robot Judge daemon (`http://127.0.0.1:18420` Mainnet default; `--testnet` for `:18430`), serving the **5-tool `"judge"` Glass Wall MCP server** and the **4-tab Svelte 5 Console (`Rules · Check · History · Verify`)** with live attended BRC-181 `ESCALATE` banners and Spend Vault drawers. Local Law Books, deterministic adjudication, and signed receipts work out of the box with **zero wallet setup and 0 sats**.

### 2. Tamper Detection in 10 Seconds

```sh
# 1. Commit strictly typed ground facts into the Law Book
nektar assert -shard finance \
  -atom 'agent_role("agent-1", "trader")' \
  -atom 'tx_limit("eur", 5000)'

# 2. Commit a stratified Mangle Horn-clause rule (with :le numeric built-in & negation)
nektar rule -shard finance \
  -rule 'can_spend(A, C, Amt) :- agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'

# 3. Adjudicate deterministically and write a standalone proof bundle
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json
# PROVEN · derivationDigest=… · postStateRoot=…

# 4. Exceeding the cap yields hard epistemic silence (zero guessing)
nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 9000)'
# UNPROVABLE

# 5. Verify offline — zero SQLite, zero daemon, same canonical mangle-go engine
nektar verify verdict.receipt.json
# ✓ GREEN · Verified & unaltered · Derivation + ABox non-membership + PolicyDAG valid

# 6. Export full signed Law Book .zip for independent offline UNPROVABLE replay
nektar ledger export -shard finance -out finance-lawbook.zip
nektar verify finance-lawbook.zip -query 'can_spend("agent-1", "eur", 9000)'
```

---

## Output-as-a-Compiler (`internal/render`)

An untrusted LLM outside the Glass Wall can format results for humans without ever touching truth:

1. `Adjudicate` produces verified `core.CanonicalAssertion`s checked against `predicate_schema/3`.
2. An external LLM submits a JSON **`PresentationPlan`** referencing verified `assertionId`s and allowlisted discourse connectors.
3. **`internal/render`** (pure zero-reflect Go inside the trust boundary) fills every factual slot strictly from verified assertions using hash-committed templates, enforces a **closed discourse-connector grammar** (blocking injected claims, digits, and negations), and emits typed spans (`verified_fact` vs. `transition`).
4. Any plan violation or unknown `assertionId` immediately discards the LLM plan and falls back to `RenderDeterministic(provenAssertions)` — **zero hallucination can ever leak out**.

---

## CLI & MCP Reference

### CLI Commands (`cmd/nektar`)

| Command | Purpose |
|---|---|
| `nektar serve` / `up` / `down` | Run the Robot Judge daemon, 5-tool Glass Wall MCP server, and 4-tab Svelte 5 Console (`Rules · Check · History · Verify`, `:18420`). |
| `nektar assert` | Commit strictly typed ground atoms or `CanonicalAssertion`s into a Law Book (rejects prose & inconsistent writes). |
| `nektar rule` | Commit stratified Mangle Horn-clause rules into per-tier `TieredRulesDAG` (enforces `analysis.Stratify` & L0 prohibition monotonicity). |
| `nektar policy` | Commit v2 Merkleized `PolicyDAG` authorization rules with complete `forbid` stratum & conflict sweeps. |
| `nektar clearance` | Issue signed multi-shard CLKA v3 GGM binary-HKDF `KeyRing`s bounding `[MinEpoch, MaxEpoch]`, tiers, and domains. |
| `nektar adjudicate` | Run deterministic keyless `KeyRing` adjudication (`PROVEN` / `DENIED` / `UNPROVABLE`), optional `internal/render` compilation, and `.receipt.json` export. |
| `nektar gate` | Stateless fail-closed `PreToolUse` guardrail (`-client auto\|claude\|cursor\|codex\|gemini\|hermes`, `-ilang-mode`) and `nektar gate proxy` proof-gated reverse proxy. |
| `nektar vault` | Manage 2-of-2 BSV Spend Vaults, signed BRC-181 spend policies (`policy sign-attach`), attended `ESCALATE` decisions (`escalations`, `decide`), and safe chain reconciliation (`reconcile`). |
| `nektar automaton` | Deploy, step, and halt L1 Rúnar `NektarAutomaton` finite-state covenants fed by signed adjudication transitions. |
| `nektar verify` | Offline zero-SQLite verification of `.receipt.json` bundles, `nektarr1.*` / `nektarp1.*` tokens, and signed Law Book `.zip` archives (`nektar-lawbook/v1`). |
| `nektar ledger` | Git-native Law Book VCS (`list`, `log`, `show`, `diff`, `branch`, `merge`, `tag`, `anchor`, `export`, `transitions`). |
| `nektar store` | Lean Formal Law Book & Paid Verdict Store (`catalog`, `publish`, `order`, `complete` over `DisclosureSale` + `BRC-105`). |
| `nektar status` / `doctor` / `wallet` / `hub` / `handle` / `ops` | Health diagnostics, BRC-179 manifest verification (`ops manifest verify`), BRC-100 wallet custody & `SpendGuard`, bare-origin LightBSV Hubs, `bfinger` handles, and `NKTBAK02` encrypted backups. |

### Default 5-Tool `"judge"` Glass Wall MCP Profile

1. **`assert_fact`** — Commit verified ground atoms / typed `CanonicalAssertion`s into a Law Book.
2. **`commit_rule`** — Commit stratified Mangle Horn clauses or v2 `PolicyDAG` rules.
3. **`adjudicate`** — Evaluate a formal query deterministically under a caller `KeyRing` and optional historical `atAnchor` checkpoint (`PROVEN` / `DENIED` / `UNPROVABLE`).
4. **`verify`** — Verify `.receipt.json` bundles, `nektarr1.*` tokens, or signed `.zip` Law Books offline.
5. **`ledger`** — Inspect Law Book state, Git commits/diffs, `AdjudicationTransition` history, BSV anchoring, or export signed `.zip` Law Books.

---

## Security, Selective Disclosure & Honesty Rule

> [!IMPORTANT]
> **Honesty Rule & Cryptographic Scope:**
> - **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Nektar implements the deterministic Merkle Automaton, ECDH/GGM Privilege Lattice, Formal Mangle Derivation, and Output-as-a-Compiler layers of `arXiv:2506.13246` using **cryptographic selective disclosure** (revealing cited committed atoms, adjacent-leaf non-membership proofs, and hashed prefix slices), not ZK-SNARKs (`gnark` is deliberately excluded and banned by `arch_test.go`).
> - **Truth Boundary:** Cryptographic proofs establish **recorded + unaltered + mathematically derivable from the locked Law Book** — never that an asserted axiom is objectively true in the real world.
> - **Partial `UNPROVABLE` & Redacted Receipts:** Standalone partial `UNPROVABLE` receipts are marked as signed operator non-derivation attestations (independent replay of `UNPROVABLE` requires the full signed Law Book `.zip` snapshot `nektar-lawbook/v1`). Higher-tier redacted bundles without a decrypting `KeyRing` are explicitly classified as `PARTIALLY_REDACTED_ATTESTATION`.

- **Strict Purity, Custody & WASM Import-Graph Enforcement (`arch_test.go`):** CI statically forbids `net/http` inside deterministic formal/offline packages, confines raw secp256k1 keys strictly inside `nektar-core/wallet`, freezes the `verifycore.wasm` (`-tags nektar_lite`) import graph and `5.50 MiB` Brotli size budget, and forbids probabilistic NLP/vector/ZK libraries across the entire Go graph.
- **Network Isolation & SpendGuard:** Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`) are isolated by `NETWORK` sentinels and protected by fail-closed `SpendGuard` limits plus `~/.nektar/KILL`.

---

## Documentation

| Guide | What it covers |
|---|---|
| [examples/gate-60s](examples/gate-60s/README.md) &middot; [examples/vault-1000sat](examples/vault-1000sat/README.md) &middot; [examples/proofgated-api](examples/proofgated-api) | 60-second copy-paste live demos for all 3 enforcement gates. |
| [nektar.run/verify](https://nektar.run/verify) &middot; [nektar.run/llms.txt](https://nektar.run/llms.txt) | Offline single-engine WASM verifier &amp; agent manual ([AGENTS.md](AGENTS.md)). |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) &middot; [RFC-007](docs/experimental/rfcs/RFC-007-glass-wall-ilang-lightbsv-interop.md) | Formal `arXiv:2506.13246` mapping, GGM KeyRings, per-tier Merkle ABox/RulesDAG, and Glass Wall interop with `nektar-memory` + offline iLang. |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) &middot; [docs/MAINNET-CANARY.md](docs/MAINNET-CANARY.md) | Daemon supervision, `NKTBAK02` backups, kill switch, and Mainnet canary checklist. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and vulnerability reporting. |

Released under the [MIT License](LICENSE).
