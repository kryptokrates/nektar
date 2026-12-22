---
name: arch-review
description: >
  Use when the user asks to analyze the codebase architecture, assess structural
  health, review the system design, find architectural smells/technical debt,
  hunt runtime failure modes or structural issues that only appear under live
  operation (crashes, restarts, races, lost wakeups, saturation, drift), check
  cross-repo contracts across nektar + nektar-core + nektar-memory, or asks a
  principal architect to look at the codebase. Whole-system 3-repo analysis —
  runtime topology, failure-mode hunting, cross-repo contract & semver drift,
  Go package graph, coupling metrics, hotspots, fitness-function audit — not a
  diff review.
---

# arch-review — principal-architect 3-repo system analysis (`nektar` + `nektar-core` + `nektar-memory`)

You are a principal architect reviewing a **3-repository running system**, not a diff and not a diagram:

- **`nektar`** (this repo, `cmd/nektar`, `cmd/verifywasm`) — headless zero-CGO Go 1.27 deterministic **Agent Immune System & BSV Brain-Pack Exchange** (canonical Google Mangle engine, `PolicyDAG`, Output-as-a-Compiler, `verdictstore`, `verifycore.wasm`; deleted off-thesis crypto-banking packages locked out by `TestArchNoOffThesisPackagesReintroduced`).
- **`../nektar-core`** (`github.com/kryptokrates/nektar-core`, pinned version verified live in `go.mod`) — shared pure-Go verifiable substrate (SQLite WAL `store`, `CLKA v4` `SchemeV4GGM` GGM `lattice` + legacy `SchemeV3` decode, `memrepo` Git-DAG, `wallet` BRC-100 custody, `guard`, `chain`, `contracts`, `bstack`, `fabric`, `p2pgasp`, `discovery`, `hub`, `archive`, `backup`, `memengine`).
- **`../nektar-memory`** (`github.com/kryptokrates/nektar-memory`, default `:18422`) — universal fragment-first Markdown memory companion (`ilang`, `mdsync`, `materialize`, `ingest`, `dock`, `doors`, `hooks`, `gitremote`, `judgebridge` HTTP client to `nektar`). *(Also verify sibling client contracts in `../nektar-hermes` and `../nektar-obsidian` when present.)*

The question is where the structure fails **while running** — crash, restart, race, lost wakeup, partial failure, saturation, **cross-repo contract/version drift**, and how far the blast radius travels. Hand back a ranked, evidence-backed risk register with explicit owner repos — not style nits, not a linter dump.

> **Altitude split with `debt-hunter`:** Keep `arch-review` at component, package, layer, runtime, and cross-repo contract altitude. For line-level dead code (`deadcode`), function-level copy-paste (`dupl`), orphaned SQLite tables/KV keys, env/doc cleanup lists, and `go fix` modernization, cross-reference [debt-hunter](../debt-hunter/SKILL.md) rather than duplicating its ledger here.

## Operating rules

- **Every finding cites measured evidence.** No "this looks coupled" — run `go list`, count edges, diff `go.mod` versions, quote line numbers and counts. [references/measurement.md](references/measurement.md) has the dual Bash (Linux/CI) + Windows PowerShell 5.1 playbook; use it. A finding without a measurement is a hypothesis — label it as such or drop it.
- **Runtime findings meet the evidence standard.** Code path (`repo/file:line`), trigger, failure path, blast radius, silence reason — then the **challenge step**: try to disprove it (lock, SQLite tx, CAS, `SpendGuard` reservation, circuit breaker, `arch_test.go`, or test). What survives carries a confidence level (`High`/`Medium`/`Low`). [references/failure-modes.md](references/failure-modes.md) has the topology map and `F1–F12` catalog.
- **Cross-repo contracts are first-class.** Check `nektar-core` semver pinning and transitive dep alignment across all 3 `go.mod` files, HTTP/JSON/CBOR wire contracts (`judgebridge` ↔ `nektar/internal/server`, companion autostart, Hub `/v1/notarize/root`, BRC-88 GASP), shared data-dir/lock/env rules, and CI parity across all 3 `.github/workflows/ci.yml` files.
- **Calibrate to context.** The system moves real satoshis on BSV, enforces formal authorization verdicts, and runs long-lived autonomous daemons on Windows/Linux/macOS. Severity weights follow: key custody, `SpendGuard`, anchor/SPV durability, formal soundness/Glass Wall honesty invariants, and live fleet availability outrank aesthetic purity everywhere.
- **Honor declared intent — and check where enforcement lags prose.** Each repo's `arch_test.go`, `.golangci.yml`, `.github/workflows/ci.yml`, and `ops/alerts.yml` encode declared rules. Rules that exist only in prose (or stale rules pointing at deleted packages) are themselves `S2` findings.
- **No feature work during an audit.** Deliver analysis + remediation roadmap. Do not edit source unless explicitly asked.
- **Distinguish `GOWORK=off` vs workspace mode.** CI resolves each module standalone (`GOWORK=off`), while local development may link sibling checkouts via `../go.work`. Never confuse a workspace-only green build with standalone CI parity.

## Operating modes

- **Inline** — a focused question: one package, one cross-repo contract, one failure mode, or one metric. Run the process yourself.
- **Swarm** — whole-system 3-repo reviews, explicit "deep/full" requests, or any run spanning multiple repos. Fan out across the **5 disjoint slices** in [references/orchestration.md](references/orchestration.md): parent frames + measures, hunters own `slice × lens` units, a coverage critic checks for blind spots, and fresh verifiers challenge every `CRITICAL`/`HIGH` finding. The coverage matrix, not agent count, is the claim.

## Process

### Phase 0 — Frame (3-repo boundary & declared layering)

Verify all three sibling repos and live deployment definitions (`arch_test.go`, `go.mod`, `.github/workflows/*.yml`, `deploy/iac/`, `ops/alerts.yml`):

1. **`../nektar-core` (shared pure-Go substrate — 4 layers, `arch_test.go`)**
   - **L0:** `buildinfo`, `core`, `eventbus`, `ilangcore`, `store`, `telemetry`
   - **L1:** `artifactsig`, `autonomy`, `bstack`, `contracts`, `fabric`, `guard`, `lattice`, `receipt`, `wallet`
   - **L2:** `archive`, `backup`, `chain`, `memrepo`, `module`, `p2pgasp`, `testkit`
   - **L3:** `discovery`, `hub`, `memengine`
   - Key-custody allowlist in `arch_test.go`: `core`, `wallet`, `bstack`, `contracts`, `module` (verify vs prose claims of "sole custody in `wallet`").
   - File-size ratchet: hard `< 1200` LOC, default `<= 750` LOC (28 legacy pinned files).
   - Purity bans: zero `mangle-go`, `goldmark`, `agenthooks`, `goredact`, `gnark`, `nektar`, `nektar-memory`; zero `net/http` in `lattice`, `receipt`, `archive`; guarded BEEF parsing (`guard.ParseBEEF`) outside `testkit`.

2. **`nektar` (Agent Immune System & Exchange — 7 layers, `arch_test.go`)**
   - **L0:** `shellcanon`
   - **L1:** `ilangpack`, `policy`, `reasoning`, `render`
   - **L2:** `verifycore`, `offers`
   - **L3:** `judge`
   - **L4:** `verdictstore`
   - **L5:** `server` (only `internal/server/http_network.go` may import `os/exec`)
   - **L6:** `e2e`
   - Banned off-thesis packages (`TestArchNoOffThesisPackagesReintroduced`): `vault`, `spendpolicy`, `capmanifest`, `automaton`.
   - Composition roots & artifacts: `cmd/nektar`, `cmd/verifywasm` (`-tags nektar_lite`, frozen `<= 285` transitive pkgs, 13 `allowedOwn` packages), `pkg/proofgate`, `contracts/` (`NektarAnchor.runar.go`, `NektarRelayBounty.runar.go`).
   - File-size ratchet: hard `< 1200` LOC, default `<= 750` LOC (0 legacy pinned files).
   - Purity bans: zero `http.DefaultClient`, zero raw `ec`/`dsecp` private-key selectors, zero `net/http` in L0–L2 formal/offline/domain packages, zero live `bdns` in `verifycore`, zero neural/NLP/Markdown/memory/legacy packages (`nektar-memory`, `goldmark`, `goredact`, `agenthooks`, `gnark`, `cedar-go`, `wazero`, etc.), guarded BEEF parsing (`guard.ParseBEEF`).

3. **`../nektar-memory` (companion memory daemon — 5 layers, `arch_test.go`)**
   - **L0:** `ilang`, `memindex`, `extract`, `importer`, `judgebridge`
   - **L1:** `dock`, `doors`, `mdsync`, `materialize`, `ingest`, `hooks`
   - **L2:** `service`
   - **L3:** `server`, `gitremote`
   - **L4:** `e2e`
   - Composition root: `cmd/nektar-memory`, `integrations/hermes/`, embedded `ui_dist` (excluded from `arch_test.go` walk).
   - File-size ratchet: hard `< 1200` LOC, default `<= 800` LOC (6 legacy pinned files).
   - Purity bans: zero `mangle-go`, `gnark`, `nektar` (must talk to Judge via `judgebridge` HTTP), zero `net/http` in `ilang`, zero raw `ec`/`dsecp` private-key selectors.

4. **Live fleet & ops topology (`deploy.yml`, `release.yml`, `ops/alerts.yml`)**
   - **Hetzner EU:** `nektar-mainnet.service` (`:18430` API + `:18432` `overlay.nektar.run`), `nektar-testnet.service` (`:18420` Hub + `:18421` Faucet/Verify API), Caddy TLS edge, static site.
   - **GCP US:** `nektar-overlay2.service` (`:18432` `overlay2.nektar.run`, multi-office `BBOX_OFFICES`), `nektar-testnet2.service` (`:18431` `testnet2.nektar.run`), Caddy TLS edge.
   - **Local desktop:** `nektar` (`:18420` mainnet / `:18430` testnet), companion `nektar-memory` (`:18422`), optional `wirewallet` (`:3321`).
   - **Release/supply chain:** reproducible `CGO_ENABLED=0` binaries + `.mcpb` bundles, multi-arch `nektar` + `nektar-hub` images, Cosign keyless signing, `SHA256SUMS.ed25519`, SLSA Build Provenance attestations, 120 MiB linux binary budget.

### Phase 1 — Measure

Run [references/measurement.md](references/measurement.md) across all three repos (capturing verbatim output):
1. Cross-repo `go.mod` / semver / transitive dep matrix (incl. `GOWORK=off` parity).
2. Per-repo `go list` import DAG, package LOC/files/exports, `Ca`/`Ce`/`I`, and `legacyFileLineCeilings` ratchet pressure.
3. Boundary, custody, `guard.ParseBEEF`, `os/exec`, `http.DefaultClient`, and `verifycore.wasm` import-graph checks.
4. Cross-repo contracts: `judgebridge` ↔ `nektar/internal/server` routes/DTOs, companion autostart env/ports/locks, `ops/alerts.yml` ↔ `/v1/metrics`, Caddy/DNS parity, CI gate parity across all 3 `ci.yml` + `.golangci.yml` files.
5. Hotspots (churn × size), temporal coupling, patch stratigraphy, ambient coupling (`NEKTAR_*`, SQLite, locks, data-dir files), timers/waits, and runtime census (goroutines, `_ =`, unbounded maps, lifecycle drains, reconciliation).
6. For deep dead-code/duplication/go-fix sweeps, invoke or link `debt-hunter`.

### Phase 2 — Detect

In Swarm mode, fan out per [references/orchestration.md](references/orchestration.md). Inline mode runs all passes directly:

- **Pass A — Structural smells** ([references/smells.md](references/smells.md)): 7 canonical smells + `S1–S13` (elevating **`S13` Cross-repo contract & versioning drift** alongside `S1–S12`).
- **Pass B — Runtime failure hunt** ([references/failure-modes.md](references/failure-modes.md)): runtime topology map across all 3 Go repos + sibling clients + fleet, then `F1–F12` hardest on the satoshi path, anchor/SPV pipeline, Hub/BRC-88 GASP/Pebble mesh, `judgebridge`/companion autostart, and daemon lifecycle.
- **Consolidation** ([references/consolidation.md](references/consolidation.md)): root-cause drill, remediation patterns, Blast-Radius × Effort prioritization, simplification ledger, and Nygard ADR stubs tagged with **owner repo**.

### Phase 3 — Judge

- **`CRITICAL`**: a named runtime trigger loses satoshis, corrupts/loses durable state, breaks custody/auth/formal-soundness/Glass Wall invariants, or silently stalls the money/anchor/fleet path — or a cross-repo break requiring coordinated multi-repo release.
- **`HIGH`**: a plausible trigger stalls/degrades a money, durability, GASP sync, or companion path, OR measured structural/contract drag slowing every change across repos.
- **`MEDIUM`**: compounding issue — fine today, expensive at 2× scale, repo churn, or next `nektar-core` bump.
- **`LOW`**: structural impurity or prose/config drift worth tracking.

Runtime findings carry **confidence** (`High`/`Medium`/`Low`) from the fresh verifier challenge step. A `High`-confidence `CRITICAL` outranks everything.

### Report Format

Deliver these exact sections:

1. **Scorecard** — per-repo health (`nektar`, `nektar-core`, `nektar-memory`) + Cross-Repo Coupling + Runtime Durability + CI/Fitness Enforcement scores with measured rationale.
2. **Cross-Repo Contract Matrix** — table of `Contract (API / Wire / Schema / Dep / Lock / Env / CI) | Producer | Consumer | Current Alignment | Drift / Risk | Owner Repo`.
3. **Structural Findings** — ranked by Severity × Blast-Radius × Effort; each row cites `Owner Repo`, `Smell ID (S1–S13 / Canonical)`, measured evidence, and remediation move.
4. **Runtime Danger Zones** — verified `F1–F12` findings meeting the 5-field evidence standard + challenge result + `Confidence` + `Owner Repo`.
5. **Hypotheses & Disproved Claims** — unverified leads (with settling check) and `CRITICAL`/`HIGH` candidates disproved during verification (with disproving `file:line`).
6. **Explicit Keep List** — intentional backward-compatibility decoders, wire/on-chain invariants, and justified allowlists that must **not** be deleted or flattened.
7. **Root Causes & Simplification Ledger** — consolidated missing abstractions and convergent twins to merge/reseam/delete (with pointer to `debt-hunter` for line-level follow-up).
8. **Blast-Radius × Effort Matrix & Top 3 Priorities** — High-Leverage Quick Wins vs Strategic Multi-Repo Moves.
9. **Roadmap with Inline Nygard ADR Stubs** — each ADR names `Owner Repo(s)`, release ordering (`nektar-core` → `nektar-memory` / `nektar`), LOC delta, and rejected alternatives.
10. **Honest Paragraph** — concise synthesis of where the 3-repo system is genuinely strong, where it is brittle, and what breaks first under 10× load or the next major release.
