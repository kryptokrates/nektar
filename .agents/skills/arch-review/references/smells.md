# Smell catalog — 3-repo `nektar` / `nektar-core` / `nektar-memory`

Seven canonical architectural smells (Lippert/Rook, arc42) + system-specific `S1–S13`. Every finding must attach measured evidence from [measurement.md](measurement.md) and name its **owner repo**.

> For line-level dead code, `dupl` copy-paste clones, orphaned SQLite tables/KV keys, and `go fix` modernization, delegate to [`debt-hunter`](../../debt-hunter/SKILL.md).

## Canonical seven

1. **Cyclic dependency:** Go forbids package cycles at compile time, so hunt **logical cycles** (callbacks/closures/atomic pointers wiring `server ↔ judge ↔ hub`, `memengine.Hooks` back-edge coupling, shared SQLite tables bridging packages, or `nektar ↔ nektar-memory` bidirectional HTTP assumptions).
2. **Unstable dependency:** stable roots (`nektar-core/{core,store,eventbus,ilangcore}`, `nektar/internal/{reasoning,policy,render,capmanifest,shellcanon}`, `nektar-memory/internal/ilang`) depending on volatile service/transport layers (`server`, `hub`, `verdictstore`, `service`, `gitremote`).
3. **Hub-like dependency:** high `Ca` AND high `Ce` on a volatile package. (Leaf roots with high `Ca` and low `Ce` are healthy; a mid/top package with both high `Ca` and high `Ce` is a blast-radius bottleneck.)
4. **God component:** >3,500 non-test LOC or >60 exports serving unrelated concerns, OR growing pinned files in `legacyFileLineCeilings` (`nektar-core` has 28, `nektar-memory` has 6, `nektar` has 0).
5. **Feature concentration / smear:** one user-facing flow (e.g., paid verdict `DisclosureSale`, BRC-181 Spend Vault execution, fragment capture → `materialize`, or offline `.zip` replay) smeared across 5+ packages or 2+ repos with incidental coupling.
6. **Scattered functionality:** BEEF/BRC-29/BRC-105 verification, auth principal enforcement, loopback hardening, HTTP client setup, or retry/backoff logic duplicated across packages or repos instead of centralized in `nektar-core`.
7. **Ambiguous interface:** wide exported surfaces mixing production APIs with test/internal helpers, or unguarded bypass entrypoints next to guarded ones (e.g., keyless `EvaluateLawBookWithKeyRing` vs wallet-bearing paths, or raw `transaction.*` next to `guard.ParseBEEF`).

## System-specific smells (`S1–S13`)

- **S1. Ambient coupling (env / fs / SQLite):** `NEKTAR_*` env vars read in >1 package or repo with implicit defaults, shared data-dir files (`operator-token`, `http-token`, `daemon.json`, `spend-guard.json`, `instance.lock`), or multiple packages querying the same SQLite tables directly.
- **S2. Unenforced invariant (or stale gate):** architectural rules living only in prose (`README.md`/`AGENTS.md`) with no `arch_test.go` or CI check — **OR** drift between prose and actual gates (e.g., `allowedPrivateKeyPkgs` allowing 5 packages while prose says "sole custody in `wallet`", stale `.golangci.yml` `depguard` targeting moved `internal/core`, disabled `nilerr`/`contextcheck` in one repo's `ci.yml`).
- **S3. Trust-boundary smearing:** untrusted inputs (external LLM `PresentationPlan`, untainted/tainted `queryFacts`, unauthenticated Hub/BBOX envelopes, caller-supplied `Principal` JSON, `judgebridge` payloads, imported Markdown/ChatGPT exports, unverified seller SPV bundles) crossing into trusted Mangle/policy/payment/wallet paths without type or validation separation.
- **S4. Restart-invisible state:** in-memory maps/caches/queues treated as durable across daemon restarts (`kill -9` loses replay protection, uncertain-spend state, rate-limit posture, or pending anchors).
- **S5. Binary / image / artifact / WASM skew:** `contracts/src/*.runar.go` out of sync with `nektar-core/contracts/artifacts/*.json{,.gz}`, `cmd/verifywasm` (`-tags nektar_lite`) drifting from `internal/verifycore`, `ui_dist` in `nektar-memory` drifting from source, release binaries built differently from GHCR images (`nektar`, `nektar-hub`) or `.mcpb` bundles, or unpinned image/action tags.
- **S6. Convergent implementation:** same domain contract implemented 2–3+ times across packages or repos (duplicate anchor/proof refresh loops, duplicate BRC-29/BRC-105 payment checks, duplicate receipt verifiers outside `verifycore`, duplicate CLI-vs-daemon state readers).
- **S7. Patch stratigraphy:** high fix-density (>40% fix commits with ≥4 touches) in a file or subsystem indicating a missing core abstraction.
- **S8. Timer sprawl:** uncoordinated hardcoded timeouts/tickers, stacked retry layers across `judgebridge` → `server` → `chain`/`hub`, or short unary HTTP client timeouts reused on streaming/GASP RPCs.
- **S9. Single point of failure:** single SQLite writer without kernel OS lock, single unvalidated external indexer/ARC endpoint, single Hub office/region assumption, or fail-open config/state file corruption.
- **S10. Event-substitute wait:** `time.Sleep` spin-polling where `nektar-core/eventbus`, SSE, `context`, or channel wakeups already exist.
- **S11. Migration residue (ghost artifacts & stale guards):** leftover code, env vars, CI checks, `.golangci.yml` rules, comments, or docs from retired eras (Restate/`Awakeable`, `go-workflows`, Cedar, RISC Zero/circom/Bulletproofs, TS monorepo, moved `internal/core`/`market`/`deals`/`memory`, removed `/verify` web route) that confuse operators or mask real drift.
- **S12. Test-only exported fossils:** exported functions, types, or flags unreachable from production composition roots (`cmd/nektar`, `cmd/verifywasm`, `cmd/nektar-memory`) surviving solely for legacy `*_test.go` callers *(coordinate cleanup with `debt-hunter`)*.
- **S13. Cross-repo contract & versioning drift *(elevated first-class lens)*:**
  - **Dependency skew:** `nektar` and `nektar-memory` pinning different `nektar-core` versions, differing `go` toolchains, or drifted transitive deps (`go-sdk`, `bcommon`, `bstore`, `overlay-bridge`, `sqlite`, `mcp/go-sdk`, `x/*`).
  - **Wire/API drift:** `nektar-memory/internal/judgebridge` routes, request/response JSON tags, auth headers, or error semantics diverging from `nektar/internal/server`.
  - **Workspace masking:** green local builds via `../go.work` hiding broken standalone `GOWORK=off` CI builds or unreleased `nektar-core` API assumptions.
  - **Daemon/companion contract drift:** `companion_autostart` binary/flag/port/lock/env expectations drifting from `cmd/nektar-memory`.
  - **CI & policy asymmetry:** security/correctness gates (`govulncheck`, `gosec`, `nilerr`, `contextcheck`, `arch_test.go` ceilings, cross-compile smoke) enabled in one repo and silently disabled or absent in another.
  - **Prose/doc drift across repos:** `nektar-core/README.md`, `nektar-memory/README.md`, and `nektar/AGENTS.md` disagreeing on package maps, custody allowlists, or embedded UI status.
