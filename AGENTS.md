# nektar — Robot Judge & Agent Safety Governor instructions

**Pure, Deterministic, Proof-Carrying Datalog Merkle Automaton** (`assert → rule → adjudicate → verify`) grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) and compiled as a single zero-CGO Go 1.27 binary (`cmd/nektar`) on the LightBSV stack — zero LLM calls, zero embeddings, zero probabilistic guessing inside the trust boundary.

Every adjudication emits one of exactly three verifiable outcomes:
- **`PROVEN`:** Full canonical Google Mangle (`codeberg.org/TauCeti/mangle-go`) derivation proof tree $\Pi$, per-tier `RulesRoot` ($\Psi$) & `ABoxIndexRoot` inclusion/non-membership proofs, v2 `PolicyDAGProof` ($\pi$) with complete `forbid` stratum verification, unified v2 `AdjudicationTransition` ($q_{i-1} \to q_i$), signed `nektarr1.*` token, and offline `.receipt.json` `AuditBundle`.
- **`DENIED`:** Formal derivation proof of prohibition (`forbid(...)` / `revoked(...)` / `deontic_violation(...)`).
- **`UNPROVABLE`:** Hard epistemic silence (zero prose fallback, zero LLM interpolation). Partial `UNPROVABLE` receipts are explicitly marked as *"Signed operator non-derivation attestation (requires full Law Book .zip snapshot for independent replay)."*

## Core Vocabulary

- **Law Book (Shard):** A local Git-versioned (`nektar-core/memrepo`), CLKA v3 encrypted, BSV-anchored formal knowledge base holding strictly typed ground assertions (`core.CanonicalAssertion` + Mangle ground atoms), stratified Horn-clause rules (`TieredRulesDAG`), and deductive authorization rules (`PolicyDAG`). Raw prose is rejected at write time; non-executable display annotations are never fed to Mangle.
- **CLKA v3 GGM `KeyRing`:** Signed multi-shard, multi-epoch capability bundle (`nektar-core/lattice`) using depth-64 binary-HKDF GGM interval trees rooted per `(shard, tier)` and `(shard, domain)` — mathematically bounding both `MinEpoch` and `MaxEpoch` with $O(\log(\Delta E))$ seeds. `EvaluateLawBookWithKeyRing` holds **zero** wallet/master-key reference: access control is pure cryptography, not software checks.
- **Prohibition Monotonicity:** Prohibitions (`forbid`, `revoked`, `retracted_key`, `PolicyDAG`) are enforced at `L0` (lowest clearance tier) so higher-tier rules can never silently bypass lower-tier restrictions.
- **Output-as-a-Compiler (`internal/render`):** Glass Wall boundary separating untrusted external LLMs from verified facts. External LLMs may only propose a JSON `PresentationPlan` referencing verified `assertionId`s; pure zero-reflect Go compiles facts via hash-committed templates, guards transition glue against negated/numeric/factual injection, and falls back deterministically if violated.
- **Signed Law Book `.zip` (`nektar-lawbook-archive/v2`):** Standard readable `.zip` archive (`facts/*.mg`, `rules/*.mg`, `policy/*.mg`, `.nektar/manifest.json`, `.nektar/proof.json`, backward-compatible with `nektar-lawbook/v1`) verifiable 100% offline in CLI and browser WASM, including full independent replay of `UNPROVABLE` verdicts.
- **Receipt:** Standalone **`.receipt.json` (`AuditBundle`)** and compact **`nektarr1.*`** tokens carrying full derivation + SPV proofs verified by **one single canonical `mangle-go` engine** across CLI, server, and `verifycore.wasm`.
- **Formal Store (`internal/verdictstore`):** Lean, opt-in commercial layer for publishing signed `.zip` Law Books (BRC-369 + Rúnar `DisclosureSale` fair exchange) and metered `POST /v1/adjudicate` endpoints (`BRC-105` HTTP 402 + HMAC enterprise fiat checkout).
- **Hub:** Bare-origin LightBSV discovery, `bstore`, `bbox`, `borg`, `bfinger`, 0-sat BRC-104 Sponsored Notarization (`POST /v1/notarize/root`, sending only a 32-byte Merkle root), and relay servers (`nektar hub`).

## 1. Glass Wall Governor Loop (5 Default `"judge"` MCP Tools)

- **`"judge"` profile (5 tools — default):** `assert_fact`, `commit_rule`, `adjudicate`, `verify`, `ledger`.
- **`"operator"` / extended profiles (`NEKTAR_TOOL_PROFILE=operator`):** adds `network`, `node`, `security` (and `publishSite` when configured).

When an external agent operates across the Glass Wall:
1. **Commit typed facts / rules** via `assert_fact` and `commit_rule` (validated by `mangle-go` parser, `predicate_schema/3`, `analysis.Stratify`, L0 prohibition monotonicity, and active-ABox consistency inside `RunRepoTx`).
2. **Adjudicate formally** via `adjudicate` (pass `shard`, `queryAtom`, optional `prohibitionQueryAtom`, `atAnchor`, `keyRing`, or `presentationPlan`).
3. **Never fabricate verdicts or footers:** Only emit `receipt: nektarr1.<token>` when returned by `adjudicate`; if `UNPROVABLE`, report `UNPROVABLE` and do not guess.
4. **Verify independently** via `verify` (`.receipt.json`, `nektarr1.*`, or signed Law Book `.zip`).

## 2. Quickstart & CLI Surface

- **Core commands:** `serve`, `up`, `down`, `assert`, `rule`, `policy`, `clearance`, `adjudicate`, `gate` (PreToolUse gate, `snippet`, `proxy`), `vault`, `automaton`, `verify`, `ledger` (`list|log|show|diff|branch|merge|tag|anchor|export|verify`), `trace`, `store` (`catalog|publish|order|complete`), `status`, `doctor`, `wallet`, `hub`, `handle`, `ops`.
- **Example end-to-end Robot Judge loop:**
  ```sh
  nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")' -atom 'spend_request("agent-1", "eur", 4500)'
  nektar rule   -shard finance -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'
  nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json
  nektar verify verdict.receipt.json
  ```
- **Network & Wallet:** Defaults to Mainnet (`~/.nektar/main`, `127.0.0.1:18420`; `--testnet` uses `~/.nektar/test`, `:18430`). Runs a 20s debounced batch-anchor flusher (`NEKTAR_ANCHOR_CADENCE_SEC=20`) using direct Rúnar `NektarAnchor` when funded or 0-sat BRC-104 Sponsored Notarization when unfunded.

## 3. Project Architecture & Build Commands (Pure-Go Core)

- **Build single binary:** `CGO_ENABLED=0 go build -o nektar ./cmd/nektar`
- **Vet & test all packages:** `go vet ./...` and `go test -race ./...`
- **Architecture & drift fitness tests:** `go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .`
- **Lint:** `golangci-lint run --new-from-rev=origin/master ./...` (0 new issues required)
- **Rebuild canonical single-engine WASM verifier (`site/verify`):**
  `GOOS=js GOARCH=wasm go build -tags nektar_lite -trimpath -ldflags="-s -w" -o site/verify/verifycore.wasm ./cmd/verifywasm`
  `node site/verify/size-budget.mjs --write-precompressed site/verify/verifycore.wasm`
  `node site/verify/verify.check.mjs "$PWD/site/verify/wasm_exec.js" site/verify/verifycore.wasm site/verify/sample.receipt.json`
- **Rúnar covenants (`contracts/src/*.runar.go`):** `NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`, compiled into `../nektar-core/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile`.

### Package Map (Layered & Enforced by `arch_test.go`)

Shared verifiable primitives (storage, BRC-100 wallet, CLKA v3 lattice, Git-DAG `memrepo`, Rúnar contracts, LightBSV stack, offline SPV archive codecs, and base `memengine`) live in the sibling pure-Go module **`github.com/kryptokrates/nektar-core`** (`../nektar-core`, linked via `../go.work`) and are shared without duplication with the optional **`nektar-memory`** universal Markdown memory companion (`../nektar-memory`, default `:18422`). This repository (`nektar`) holds the headless formal Robot Judge, Mangle reasoning/policy/verification engines, Output-as-a-Compiler renderer, and Formal Store:

- `github.com/kryptokrates/nektar-core/{eventbus,core,store,lattice,wallet,contracts,chain,memrepo,bstack,fabric,discovery,module,hub,backup,autonomy,guard,receipt,archive,memengine}` — shared zero-CGO pure-Go verifiable substrate (sole raw private-key custody in `nektar-core/wallet`)
- `internal/capmanifest` — BRC-179 fail-closed build-pinned capability manifest & runtime enforcer (`Enforcer`, `BuiltinManifestForProfile`)
- `internal/ilangpack` — canonical Hermes-first L0 iLang v5.0 safety & rulebook packs compiled deterministically to Mangle
- `internal/spendpolicy` — BRC-181 signed Spend Policy records, delegation attenuation (`ValidateChildPolicy`), and stateful `AgentAllowance` UTXO reservation ledger
- `internal/reasoning` — **single canonical Google Mangle engine** (`codeberg.org/TauCeti/mangle-go`), proof-emitting fixed-point search (`EntailsWithProof`, `:lt/:le/:gt/:ge`), `TieredRulesDAG` (`RulesRoot` $\Psi$), L0 prohibition monotonicity, `predicate_schema/3`, monotonic epoch revision (`active_fact/3`, `retracted_key/2`), consensus time, and `nektarr1.*` CBOR receipts (zero `net/http`)
- `internal/policy` — v2 Merkle-committed Google Mangle `PolicyDAG` ($\pi$) with complete `forbid` stratum + `ContextAttrs` verification, multi-dimensional `DetectPolicyConflicts`, re-exporting `nektar-core/guard` (zero `net/http`)
- `internal/render` — zero-reflect deterministic **Output-as-a-Compiler** template registry, strict transition/negation guard, and fail-safe renderer (zero `net/http`, zero LLM imports)
- `internal/verifycore` — pure-Go offline SPV, `AdjudicationTransition`, `DerivationStep`, `PolicyDAGProof`, `ABoxIndex` non-membership, `CompiledOutput`, and signed `.zip` Law Book (`nektar-lawbook-archive/v2` & `v1`) verifier compiled identically into CLI, server, and `verifycore.wasm`
- `pkg/proofgate` — reusable zero-SQLite HTTP middleware verifying `nektarp1.*` proof headers with replay protection
- `internal/automaton` — pure Layer-2 L1 `NektarAutomaton` finite-state covenant manager (`Deploy`, `Step`, `Halt`, `Get`)
- `internal/vault` — pure Layer-2 BRC-181 2-of-2 Spend Vault persistence, locking, UTXO resolution, proposal builder, and wire-tx topology validator
- `internal/offers` — pure Layer-2 Hub Rulebook Service Offer policy store, caller `queryFacts` validator, and provider circuit breaker
- `internal/judge` — Robot Judge domain service embedding `nektar-core/memengine.Service` (`AssertFact`, `CommitRules`, `CommitPolicy`, `ExportLawBookZip`, keyless `EvaluateLawBookWithKeyRing`, `Adjudicate`, `ListAdjudicationTransitions`)
- `internal/verdictstore` — lean Formal Law Book & Paid Verdict Store (`DisclosureSale` fair exchange, `BRC-105` HTTP 402 pay-per-verdict middleware, constant-time HMAC enterprise fiat checkout)
- `internal/server` — Headless Glass Wall 5-tool `"judge"` MCP (`stdio` + `/mcp`) and REST API (`/v1/lawbook/*`, `/v1/adjudicate`, `/v1/render`, `/v1/automaton/*`, `/v1/verify/*`, `/v1/store/*`)
- `internal/e2e` — Flagship Robot Judge E2E Suites 1–4 & holistic integration tests
- `cmd/nektar`, `cmd/verifywasm` — single zero-CGO CLI and canonical single-engine browser WASM verifier

## Key Custody (`NEKTAR_WALLET`)

- **`embedded` (default):** `nektar-core/wallet` pure-LightBSV BRC-100 SQLite wallet (`NEKTAR_DATA_DIR/wallet/wallet.sqlite`). Raw private keys never leave `nektar-core/wallet` (enforced by `arch_test.go`).
- **`client` (opt-in via `--wallet client` / `NEKTAR_WALLET=client`):** `wirewallet` over loopback `http://127.0.0.1:3321` (BSV Desktop / Metanet Desktop) verified against `GetNetwork == cfg.Network` and guarded by `SpendGuard`.

## Honesty Rule & Selective Disclosure Boundary

- **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Nektar proves inclusion, derivation, non-membership, and on-chain anchoring via **cryptographic selective disclosure** (revealing cited committed atoms + Merkle paths) — not ZK-SNARKs (`gnark` is prohibited by `arch_test.go`).
- **Epistemic Boundary:** Proofs establish **recorded + unaltered + derivable from the locked Law Book** — never that a committed axiom is objectively true in the real world.
- **Partial `UNPROVABLE` Receipts:** Always label partial `UNPROVABLE` receipts honestly as signed operator non-derivation attestations; independent third-party replay of `UNPROVABLE` requires the full signed Law Book `.zip` snapshot. Never omit `TruthNote` or fabricate a receipt footer.

## Engineering, UX & CI Guardrails

- **Plain-English UX & Zero Hosted `/verify`:** Lead `site/index.html`, READMEs, and default CLI help with concrete developer value (one message per section), keeping protocol/crypto internals in expandable `<details>` or advanced help. Never link to `https://nektar.run/verify`; proof sharing uses self-verifying offline `.proof.html` archives and local `GET /v1/verify/{tok}`.
- **Fragment-First Memory (Editor-Independent):** Encrypted SQLite/Git-DAG fragments are the sole source of truth; Markdown files and Obsidian vaults are reconstructable projections (`ingest` / `materialize`) requiring zero vendor plugins.
- **Live-Daemon CLI Routing:** CLI commands that inspect or trigger state/backups (`ops backup {now|status}`, etc.) must check `detectDaemon(...)` and delegate over loopback HTTP when `nektar up` is active — never call `openRuntime(...)` unconditionally on a live data dir (`instance.lock`).
- **Loopback HTTP Hardening (`:18420` & `:18422`):** Enforce loopback `Host` header validation (`403` on DNS rebinding), loopback-gated CORS, and outer `http.MaxBytesReader` caps on all loopback listeners.
- **CI & Windows Test Hygiene:**
  - Always verify with `GOWORK=off` (`go test` and `golangci-lint run --new-from-rev=origin/master ./...`) before tagging or pushing so local checks match standalone GitHub Actions module resolution.
  - Never write literal synthetic secret tokens (`sk-proj-...`, `sk_live_...`, `ghp_...`, `AKIA...`) in test source — construct them dynamically (`"sk-" + "proj-" + ...`) so GitHub Push Protection (`GH013`) never blocks pushes.
  - In isolated `nektar serve` E2E tests on Windows, pass `NEKTAR_NO_MEMORY=1` so `companion_autostart` does not spawn an untracked `nektar-memory.exe` locking `t.TempDir()`.
