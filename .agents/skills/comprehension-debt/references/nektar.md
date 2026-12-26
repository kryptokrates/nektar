# Nektar 3-Repo Overlay (`nektar` + `nektar-core` + `nektar-memory`)

Load this overlay whenever running `comprehension-debt` inside `nektar`, `../nektar-core`, or `../nektar-memory`.

## 0. Thesis Priority & Wedge Alignment (`docs/specs/00-product-thesis.md`)

Always prioritize human 3am calibration according to `00-product-thesis.md` (`thesisRole` in `comprehension-radar.mjs`):

1. **`CORE_WEDGE` (Drill First — Pillars 1+2):** *One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.* Covers **Memory** (`nektar-memory` + `nektar-core/{store,memrepo,memengine}`) and deterministic **Rules** (`nektar/internal/{judge,reasoning,policy,verifycore,ilangpack,shellcanon,render,server}`) wired locally via MCP + pre-tool-call hooks across `Claude Code`, `Cursor`, `Codex`, `Gemini`, `Obsidian`, and 24/7 `Hermes`/`OpenClaw` (never an LLM API proxy).
2. **`CONTINUITY_TEAM` (Second Wave — Pillar 3):** Expiring **Clearance KeyRings** (`KeyRing` in `nektar-core/{lattice,archive,backup}`) scoped by `Space` (project) + `Domain` (topic) + `Access Level` + `[MinEpoch..MaxEpoch]`.
3. **`CREATOR_EXPANSION` (Optional Expansion — `docs/specs/05`, `tier: core-plus-expansion`):** Piracy-free BSV **Live Oracles** (`BRC-105` HTTP 402 `x-bsv-payment` in `internal/{verdictstore,offers}`) and live BSV covenants (`nektar/contracts/src/{NektarAnchor,NektarRelayBounty}.runar.go`; commercial `.zip` selling and Community Pools are intentionally removed).
4. **`BANNED_OFF_THESIS` (Deleted — Do Not Reintroduce):** Autonomous AI crypto-banking (`nektar/internal/{vault,spendpolicy,capmanifest,automaton}`). All 4 packages are deleted and locked out by `TestArchNoOffThesisPackagesReintroduced` (`nektar/arch_test.go`). If any file reappears there, flag **`UNAUTHORIZED_CREEP`** immediately.

## 1. Blast-Radius Calibration ("Autonomy Tracks Who Gets Hurt When It's Wrong")

Addy Osmani's Rule (Ch. 1–2): *Autonomy and review rigor track blast radius — money, auth, security, and external answerability sit at the tightest tier regardless of how clean tests look.*

In the 3-repo Nektar system, packages map to four blast-radius tiers:

| Tier | Weight | Who Gets Hurt at 3am | Packages |
|---|---|---|---|
| **T4 — Satoshi, Custody & Soundness Core** | `3.0×` | Real BSV satoshis lost/locked, forged/unsound `PROVEN` verdict, leaked private keys or CLKA epoch plaintexts, broken Glass Wall or offline verifier purity | `nektar-core/{wallet,guard,contracts,lattice,chain,receipt,artifactsig}`, `nektar/internal/{reasoning,policy,verifycore,shellcanon,render}`, `nektar/contracts` (`NektarAnchor`, `NektarRelayBounty`) |
| **T3 — Durable State, Consensus & Commercial Wire** | `2.2×` | Corrupted SQLite WAL / Git-DAG Rules, stalled batch anchors, broken `BRC-105` HTTP 402 Live Oracle anti-replay or `OracleFraudProof` slashing, Hub/GASP split-brain, `judgebridge` cross-repo contract break | `nektar-core/{store,memrepo,memengine,hub,p2pgasp,fabric,bstack,archive,backup,autonomy}`, `nektar/internal/{judge,verdictstore,server,offers}`, `nektar-memory/internal/{judgebridge,doors,hooks}` |
| **T2 — Companion Sync, CLI Routing & Edge Middleware** | `1.5×` | `instance.lock` contention against live daemon, stale Markdown projection / `materialize` drift, replay gap on `proofgate`, companion autostart hang on Windows | `nektar/cmd/nektar`, `nektar/pkg/proofgate`, `nektar-core/{module,discovery,core,eventbus,ilangcore}`, `nektar-memory/internal/{service,server,materialize,ingest,ilang,memindex,extract,importer,dock,gitremote}`, `nektar-memory/cmd/*` |
| **T1 — Tooling, Demos & Telemetry** | `1.0×` | Low production blast radius; easy rollback | `examples/*`, `nektar-core/{testkit,telemetry,buildinfo}`, `internal/e2e`, `site/*` |

## 2. Known Cognitive-Debt Multipliers Specific to Nektar

When drilling a Nektar subsystem in **Mode 2 (`drill`)**, pay special attention to these high-density seams where dense formal notation in `docs/ARCHITECTURE.md` often hides the operational mental model:

1. **Academic Paper Notation vs. Concrete Go Structs:** `docs/ARCHITECTURE.md` maps `arXiv:2506.13246v1` symbols ($\Pi_i, \Psi, \pi, q_{i-1} \to q_i$, AORG, `SchemeGGM` CLKA). Always translate math symbols directly into concrete Go types, SQLite tables, and CBOR/JSON wire bytes during Beat 2.
2. **Cross-Repo Invisible Seams (`../go.work` vs `GOWORK=off`):** Logic often jumps from `nektar/internal/judge` → `nektar-core/memengine` → `nektar-core/memrepo` → `nektar-core/lattice` (or from `nektar-memory/internal/judgebridge` over loopback `:18420` into `nektar/internal/server`). Always trace across the repo boundary in the `file:line` Execution Spine rather than stopping at the module import edge!
3. **One Canonical Verifier Engine:** Changes in `internal/reasoning`, `internal/policy`, `internal/render`, or `internal/verifycore` compile into one shared offline verifier for CLI and HTTP server (`TestArchVerifyCoreImportGraphFrozen`, `<= 285` transitive packages in `arch_test.go`).
4. **Live-Daemon vs. Direct-SQLite CLI Dual Path:** Commands run while `nektar up` holds `instance.lock` must route via `detectDaemon(...)` over loopback HTTP rather than calling `openRuntime(...)` directly.
5. **Honesty & Selective-Disclosure Boundary:** Never describe Nektar proofs as ZK-SNARKs, and never claim a receipt proves an external axiom is true in the real world (only *recorded + unaltered + derivable from the locked Rules*).
6. **Plain-English Access Lattice & `00` §5 Glossary Lock (`arXiv:2506.13246v1`):** Never use raw `Level 25` / `Level 80` wire numbers as user nouns. Always use the exact `00-product-thesis.md` §5 Glossary terms: **`Immutable Memory`** (**`Memory`**), **`Memory Fragment`**, **`Policy Graph`** (**`Rules`**), **`Access Lattice`** & **`Access Levels`** (**`Public`** wire `0`, **`Context`** wire `25`, **`Vault`** wire `80`), **`Contextual Drift`** check, **`Space`** (project), **`Domain`** (topic), **`Clearance`** (`KeyRing` with `Privilege-Level Seeds`), **`Reconstructive Certificate`** (`.receipt.json`), **`Delegated Graph Instance`** (`MemoryPacket`), **`Clock Anchoring`** (`Consensus-Time`), **`Live Oracle`**, and **`PROVEN` / `DENIED` / `UNPROVABLE`**.

## 3. Nektar Harness Baseline Checkpoints (for Mode 1 Lens 3 & Lens 4)

- All 5 sibling repos (`nektar`, `nektar-core`, `nektar-memory`, `nektar-hermes`, `nektar-obsidian`) ship concise `AGENTS.md` cockpit checklists (15–31 lines each), and `nektar/docs/specs/` spans `00..05`. Check for drift between sibling `AGENTS.md` rules and live code/tests rather than assuming rules live only in `nektar/AGENTS.md`.
- Cross-check `nektar/AGENTS.md` against `arch_test.go` (and `../nektar-core/arch_test.go`, `../nektar-memory/arch_test.go`) to separate **already-enforced AST invariants** (candidates to trim from prompt prose) from **prose-only operational rules** (candidates to ratchet into `arch_test.go` or CI).
