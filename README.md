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
  One static zero-CGO Go 1.27 binary &middot; Single canonical Google Mangle engine (CLI + Browser WASM) &middot; CLKA v3 GGM KeyRings &middot; Bitcoin (BSV) SPV Anchoring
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
  <a href="#the-glass-wall-architecture">Glass Wall</a> &middot;
  <a href="#quickstart">Quickstart</a> &middot;
  <a href="#tamper-detection-in-10-seconds">Tamper Test</a> &middot;
  <a href="#output-as-a-compiler">Output Compiler</a> &middot;
  <a href="#cli--mcp-reference">CLI &amp; MCP</a> &middot;
  <a href="#security-selective-disclosure--honesty-rule">Honesty Rule</a>
</p>

---

## Why Nektar?

Probabilistic LLMs and cosine-similarity vector databases **guess** — they cannot guarantee that a financial approval, compliance decision, or autonomous agent spend cap follows a locked rulebook without hallucination or silent drift.

**Nektar v0.4** is a pure, deterministic Go **Robot Judge** built on [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) and the pure-Go **LightBSV** stack — **zero LLMs, zero vector embeddings, zero probabilistic shortcuts inside the trust boundary**:

- **Locked Law Book (`memrepo` + SQLite WAL):** Stores strictly typed ground assertions (`CanonicalAssertion` + Mangle ground atoms), stratified Horn clauses (`TieredRulesDAG`), and deductive authorization policies (`PolicyDAG`). Enforces `predicate_schema/3`, `analysis.Stratify`, L0 prohibition monotonicity, and active-ABox consistency transactionally at write time — raw prose is rejected deterministically.
- **Cryptographic Clearance Lattices (`CLKA v3` + GGM Binary-HKDF `KeyRing`):** Depth-64 GGM interval trees mathematically bound both `MinEpoch` and `MaxEpoch` per `(shard, tier)` and `(shard, domain)`. `EvaluateLawBookWithKeyRing` holds **zero master-key reference**: two callers with different `KeyRing`s mathematically decrypt and derive only what their keys unlock.
- **Proof-Emitting Fixed-Point Engine (`codeberg.org/TauCeti/mangle-go`):** One single canonical Datalog engine runs identically in CLI, server, and `verifycore.wasm`. Every `adjudicate` call produces strictly **`PROVEN`** (full derivation tree $\Pi$ + per-tier `ABoxIndexRoot` non-membership proofs + v2 `PolicyDAGProof`), **`DENIED`** (formal prohibition proof), or hard **`UNPROVABLE`** silence.
- **Unified Automaton Ledger & BSV SPV Anchoring:** Commits every verdict into hash-chained v2 `AdjudicationTransition` steps ($q_{i-1} \to q_i$) anchored via Rúnar `NektarAnchor` (or 0-sat BRC-104 Hub Sponsored Notarization sending only a 32-byte root), with an optional L1 Rúnar `NektarAutomaton` covenant adapter.
- **Lean Formal Store (`internal/verdictstore`):** Opt-in commercial rail for signed `.zip` Law Books (`nektar-lawbook/v1`) via BRC-369 + Rúnar `DisclosureSale` fair exchange, `BRC-105` HTTP 402 pay-per-verdict metering, and HMAC enterprise fiat checkout.

> Verify a real Robot Judge verdict and tamper with 1 character offline in your browser at **[nektar.run/verify](https://nektar.run/verify)**.

---

## The "Glass Wall" Architecture

```mermaid
flowchart LR
    subgraph OUTSIDE["Outside the Glass Wall (Untrusted Surface)"]
        U["Human Operator / Auditor / 4-Tab Console"]
        A["Untrusted AI Agent / External LLM Planner"]
    end

    subgraph WALL["Glass Wall Boundary (Strict Formal Schema Only)"]
        GW["5-Tool Governor MCP + REST + CLI<br/>assert_fact · commit_rule · adjudicate · verify · ledger"]
        RC["Output-as-a-Compiler (internal/render)<br/>Zero-Reflect Templates + Transition/Negation Guard"]
    end

    subgraph CORE["Inside the Wall — Nektar Robot Judge (100% Deterministic Go)"]
        LB["Locked Law Book (memrepo + SQLite WAL)<br/>Typed Assertions + TieredRulesDAG + PolicyDAG v2 + Per-Tier ABoxIndex"]
        KR["CLKA v3 GGM KeyRing Gate (internal/lattice)<br/>Pure Keyless EvaluateWithKeyRing (Zero Master-Key Fallback)"]
        ME["Canonical Datalog Engine (mangle-go)<br/>Fixed-Point + :lt/:le/:gt/:ge + Monotonic Epochs + EntailsWithProof"]
        AT["Unified v2 AdjudicationTransition Ledger<br/>q_i = DSHA256(q_{i-1} || σ_i || ABoxRoot || Ψ || π || K || H(Π_i) || out_i)"]
        BSV["LightBSV Anchoring & Covenants<br/>NektarAnchor · NektarAutomaton · DisclosureSale · 0-Sat Sponsored Relay"]
    end

    subgraph VERIFY["Zero-Trust Single-Engine Verifier"]
        WASM["verifycore.wasm (5.21 MiB .br) & nektar verify<br/>Same Canonical mangle-go Engine · Offline SPV + Law Book .zip Replay"]
    end

    U & A --> GW --> LB --> KR --> ME --> AT --> BSV
    ME --> RC -. "Verified Spans + Fallback" .-> U & A
    AT -. ".receipt.json / nektar-lawbook/v1 .zip" .-> WASM
    BSV -. "BEEF / BUMP / 0x03 Composite SPV" .-> WASM
```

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

`nektar serve` starts the local Robot Judge daemon (`http://127.0.0.1:18420` Mainnet default; `--testnet` for `:18430`), serving the **5-tool `"judge"` Glass Wall MCP server** and the **4-tab Svelte 5 Console (`Law Book · Adjudicate · Audit Ledger · Verify`)**. Local Law Books, deterministic adjudication, and signed receipts work out of the box with **zero wallet setup and 0 sats**.

---

## Tamper Detection in 10 Seconds

Commit typed facts and a stratified spend-governor rule, adjudicate a query, export a standalone `.receipt.json`, verify it offline — then flip **1 character** and watch verification fail closed:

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

## Output-as-a-Compiler

An untrusted LLM outside the Glass Wall can format results for humans without ever touching truth:

1. `Adjudicate` produces verified `core.CanonicalAssertion`s (`Subject`, `SubjectType`, `Predicate`, `Object`, `ObjectType`, `ValidFromMS`, `ValidToMS`, `EvidenceRef`) checked against `predicate_schema/3`.
2. An external LLM submits a JSON **`PresentationPlan`** referencing verified `assertionId`s and short transition connectors.
3. **`internal/render`** (pure zero-reflect Go inside the trust boundary) fills every factual slot strictly from the verified assertion using hash-committed templates, checks transitions with a **no-new-claims / no-negation guard** (`not`, `never`, `except`, digits, currency symbols), and emits typed spans (`verified_fact` vs `transition`).
4. Any plan violation, unknown `assertionId`, or injected negation immediately discards the LLM plan and falls back to `RenderDeterministic(provenAssertions)` — **zero hallucination can ever leak out**.

---

## CLI & MCP Reference

### CLI Commands (`cmd/nektar`)

| Command | Purpose |
|---|---|
| `nektar serve` / `up` / `down` | Run the Robot Judge daemon, 5-tool Glass Wall MCP server, and 4-tab Svelte 5 Console (`:18420`). |
| `nektar assert` | Commit strictly typed ground atoms or `CanonicalAssertion`s into a Law Book (rejects prose & inconsistent writes). |
| `nektar rule` | Commit stratified Mangle Horn-clause rules into per-tier `TieredRulesDAG` (enforces `analysis.Stratify` & L0 prohibition monotonicity). |
| `nektar policy` | Commit v2 Merkleized `PolicyDAG` authorization rules with complete `forbid` stratum & conflict sweeps. |
| `nektar clearance` | Issue signed multi-shard CLKA v3 GGM binary-HKDF `KeyRing`s bounding `[MinEpoch, MaxEpoch]`, tiers, and domains. |
| `nektar adjudicate` | Run deterministic keyless `KeyRing` adjudication (`PROVEN` / `DENIED` / `UNPROVABLE`), optional `internal/render` compilation, and `.receipt.json` export. |
| `nektar automaton` | Deploy, step, and halt L1 Rúnar `NektarAutomaton` finite-state covenants fed by signed adjudication transitions. |
| `nektar verify` | Offline zero-SQLite verification of `.receipt.json` bundles, `nektarr1.*` tokens, and signed Law Book `.zip` archives (`nektar-lawbook/v1`). |
| `nektar ledger` | Git-native Law Book VCS (`list`, `log`, `show`, `diff`, `branch`, `merge`, `tag`, `anchor`, `export`, `transitions`). |
| `nektar store` | Lean Formal Law Book & Paid Verdict Store (`catalog`, `publish`, `order`, `complete` over `DisclosureSale` + `BRC-105`). |
| `nektar status` / `doctor` / `wallet` / `hub` / `handle` / `ops` | Health diagnostics, BRC-100 wallet custody & SpendGuard, bare-origin LightBSV Hubs, `bfinger` handles, and `NKTBAK02` encrypted backups. |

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
> - **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Nektar implements the deterministic Merkle Automaton, ECDH/GGM Privilege Lattice, Formal Mangle Derivation, and Output-as-a-Compiler layers of `arXiv:2506.13246` using **cryptographic selective disclosure** (revealing cited committed atoms + Merkle paths), not ZK-SNARKs (`gnark` is deliberately excluded and banned by `arch_test.go`).
> - **Truth Boundary:** Cryptographic proofs establish **recorded + unaltered + mathematically derivable from the locked Law Book** — never that an asserted axiom is objectively true in the real world.
> - **Partial `UNPROVABLE` Receipts:** Standalone partial `UNPROVABLE` receipts are honestly marked as signed operator non-derivation attestations; independent third-party replay of `UNPROVABLE` requires a full signed Law Book `.zip` snapshot (`nektar-lawbook/v1`).

- **Strict Purity & Custody Enforcement (`arch_test.go`):** CI statically forbids `net/http` inside `reasoning`, `policy`, `lattice`, and `render`, enforces raw secp256k1 key confinement inside `internal/wallet`, and forbids probabilistic NLP/vector/ZK libraries across the entire Go graph.
- **Network Isolation & SpendGuard:** Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`) are isolated by `NETWORK` sentinels and protected by fail-closed `SpendGuard` limits plus `~/.nektar/KILL`.

---

## Documentation

| Guide | What it covers |
|---|---|
| [nektar.run/verify](https://nektar.run/verify) &middot; [nektar.run/llms.txt](https://nektar.run/llms.txt) | Offline single-engine WASM verifier &amp; agent manual ([AGENTS.md](AGENTS.md)). |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) &middot; [docs/PROOFS.md](docs/PROOFS.md) | Formal `arXiv:2506.13246` mapping, GGM KeyRings, per-tier Merkle ABox/RulesDAG, and proof boundaries. |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) &middot; [docs/MAINNET-CANARY.md](docs/MAINNET-CANARY.md) | Daemon supervision, `NKTBAK02` backups, kill switch, and Mainnet canary checklist. |
| [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md) &middot; [SECURITY.md](SECURITY.md) | Threat model, key custody boundaries, and vulnerability reporting. |

Released under the [MIT License](LICENSE).
