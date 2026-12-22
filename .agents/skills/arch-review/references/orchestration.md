# orchestration — 3-repo multi-agent review runs

How a whole-system `arch-review` fans out across `nektar`, `../nektar-core`, and `../nektar-memory`. Narrow questions (one package, one failure mode, one contract) run inline and never delegate.

## Roles

- **Parent** — frames Phase 0 across all 3 repos, runs Phase 1 measurements itself verbatim, owns the `slice × lens` coverage matrix, launches hunters, runs the coverage critic, launches fresh verifiers for every `CRITICAL`/`HIGH` finding, performs global consolidation + Cross-Repo Contract Matrix synthesis, and writes the final report.
- **Hunters (`research` subagents)** — read-only explorers assigned disjoint `slice × lens` units; return structured JSON findings meeting the evidence standard.
- **Coverage Critic (`research` subagent)** — checks the matrix + `reviewed_paths` for missed packages across all 3 repos, unexamined lifecycle/rollback modes, unverified cross-repo boundaries, or missed `F1–F12`/`S1–S13` families.
- **Fresh Verifiers (`research` subagents)** — independent agents whose sole job is to **disprove** every `CRITICAL` and `HIGH` finding from source before it enters the final report. No hunter ever verifies its own finding.

## Canonical 3-repo slices (5 disjoint units)

| Slice | Owner Repo(s) | Packages & paths |
| --- | --- | --- |
| `core-substrate-money` | `nektar-core` | `core`, `store`, `eventbus`, `ilangcore`, `telemetry`, `buildinfo`, `artifactsig`, `autonomy`, `guard`, `lattice`, `receipt`, `wallet`, `chain`, `contracts` |
| `hub-mesh-fabric` | `nektar-core` | `bstack`, `fabric`, `p2pgasp`, `discovery`, `memrepo`, `backup`, `archive`, `module`, `memengine`, `hub`, `testkit` |
| `judge-formal-core` | `nektar` | `internal/{shellcanon,ilangpack,policy,reasoning,render,verifycore,offers,judge,verdictstore}`, `pkg/proofgate`, `contracts/` (`NektarAnchor`, `NektarRelayBounty`), `cmd/verifywasm/` |
| `companion-memory` | `nektar-memory` | `cmd/nektar-memory/`, `internal/{ilang,memindex,extract,importer,judgebridge,dock,doors,mdsync,materialize,ingest,hooks,service,server,gitremote,e2e}`, `ui_dist`, `integrations/hermes/` |
| `runtime-edge-ops` | `nektar` + fleet/CI | `cmd/nektar/`, `internal/server/` (incl. companion autostart, REST/MCP, loopback hardening), `deploy/iac/`, `ops/alerts.yml`, `install/`, `packaging/mcpb/`, and `.github/workflows/*.yml` + `.golangci.yml` + `arch_test.go` across **all 3 repos** |

Lenses: `smells` ([smells.md](smells.md)) — including `S13` cross-repo contract & versioning drift — and `failure` ([failure-modes.md](failure-modes.md)).

## Default full-run plan

- Wave 1 (parallel hunters):
  - `core-substrate-money` (`failure` + `smells` — split into 2 hunters if >20 files in scope)
  - `hub-mesh-fabric` (`failure` + `smells`)
  - `judge-formal-core` (`failure` + `smells` — focus formal soundness, Glass Wall, WASM fence, `BRC-105` Live Oracles, 3-Payer Community Pools)
  - `companion-memory` (`smells` + `failure` — focus `judgebridge` contract, `hooks`, `mdsync`/`materialize`, `gitremote`, `doors`)
  - `runtime-edge-ops` (`smells` + `failure` — focus daemon lifecycle, companion autostart, loopback security, Hetzner/GCP deploy/rollback, 3-repo CI & `go.mod` parity)
- Wave 2: mandatory **Coverage Critic** (1–2 targeted re-waves max for genuine gaps; explicitly confirm `nektar-core` ↔ `nektar` and `nektar-core` ↔ `nektar-memory` and `nektar-memory/judgebridge` ↔ `nektar/server` edges were all traced on *both* sides).
- Wave 3: mandatory **Fresh Verifier** pass challenging every `CRITICAL` and `HIGH` finding (rejected findings move to *Hypotheses & Disproved Claims* with disproving `repo/file:line`).

## Structured hunter result contract

Every hunter returns JSON with:
- `slice`: one of the 5 canonical slice names
- `lens`: `smells` | `failure` | `both`
- `units`: `[{ coverage_id, disposition, reviewed_paths, unresolved }]`
- `contracts_checked`: `[{ contract, producer, consumer, status, drift_detail }]`
- `findings`: `[{ owner_repo, kind, rule, title, where, evidence, severity, failure_detail, recommendation, effort }]`
- `hypotheses`: `[{ owner_repo, claim, settling_check }]`
- `uncovered`: `[{ area, reason }]`
