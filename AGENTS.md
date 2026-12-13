# nektar v0.4 — Robot Judge & Agent Safety Governor instructions

**Pure, Deterministic, Proof-Carrying Datalog Merkle Automaton** (`assert → rule → adjudicate → verify`) grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) and compiled as a single zero-CGO Go 1.27 binary (`cmd/nektar`) on the LightBSV stack — zero LLM calls, zero embeddings, zero probabilistic guessing inside the trust boundary.

Every adjudication emits one of exactly three verifiable outcomes:
- **`PROVEN`:** Full canonical Google Mangle (`codeberg.org/TauCeti/mangle-go`) derivation proof tree $\Pi$, per-tier `RulesRoot` ($\Psi$) & `ABoxIndexRoot` inclusion/non-membership proofs, v2 `PolicyDAGProof` ($\pi$) with complete `forbid` stratum verification, unified v2 `AdjudicationTransition` ($q_{i-1} \to q_i$), signed `nektarr1.*` token, and offline `.receipt.json` `AuditBundle`.
- **`DENIED`:** Formal derivation proof of prohibition (`forbid(...)` / `revoked(...)` / `deontic_violation(...)`).
- **`UNPROVABLE`:** Hard epistemic silence (zero prose fallback, zero LLM interpolation). Partial `UNPROVABLE` receipts are explicitly marked as *"Signed operator non-derivation attestation (requires full Law Book .zip snapshot for independent replay)."*

## Core Vocabulary

- **Law Book (Shard):** A local Git-versioned (`internal/memrepo`), CLKA v3 encrypted, BSV-anchored formal knowledge base holding strictly typed ground assertions (`core.CanonicalAssertion` + Mangle ground atoms), stratified Horn-clause rules (`TieredRulesDAG`), and deductive authorization rules (`PolicyDAG`). Raw prose is rejected at write time; non-executable display annotations are never fed to Mangle.
- **CLKA v3 GGM `KeyRing`:** Signed multi-shard, multi-epoch capability bundle (`internal/lattice`) using depth-64 binary-HKDF GGM interval trees rooted per `(shard, tier)` and `(shard, domain)` — mathematically bounding both `MinEpoch` and `MaxEpoch` with $O(\log(\Delta E))$ seeds. `EvaluateLawBookWithKeyRing` holds **zero** wallet/master-key reference: access control is pure cryptography, not software checks.
- **Prohibition Monotonicity:** Prohibitions (`forbid`, `revoked`, `retracted_key`, `PolicyDAG`) are enforced at `L0` (lowest clearance tier) so higher-tier rules can never silently bypass lower-tier restrictions.
- **Output-as-a-Compiler (`internal/render`):** Glass Wall boundary separating untrusted external LLMs from verified facts. External LLMs may only propose a JSON `PresentationPlan` referencing verified `assertionId`s; pure zero-reflect Go compiles facts via hash-committed templates, guards transition glue against negated/numeric/factual injection, and falls back deterministically if violated.
- **Signed Law Book `.zip` (`nektar-lawbook/v1`):** Standard readable `.zip` archive (`facts/*.mg`, `rules/*.mg`, `policy/*.mg`, `.nektar/manifest.json`, `.nektar/proof.json`) verifiable 100% offline in CLI and browser WASM, including full independent replay of `UNPROVABLE` verdicts.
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

- **Core commands:** `serve`, `up`, `down`, `assert`, `rule`, `policy`, `clearance`, `adjudicate`, `automaton`, `verify`, `ledger` (`list|log|show|diff|branch|merge|tag|anchor|export`), `store` (`catalog|publish|order|complete`), `status`, `doctor`, `wallet`, `hub`, `handle`, `ops`.
- **Example end-to-end Robot Judge loop:**
  ```sh
  nektar assert -shard finance -atom 'tx_limit("eur", 5000)' -atom 'agent_role("agent-1", "trader")'
  nektar rule   -shard finance -rule 'can_spend(A, C, Amt) :- agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'
  nektar adjudicate -shard finance -query 'can_spend("agent-1", "eur", 4500)' -out verdict.receipt.json
  nektar verify verdict.receipt.json
  ```
- **Network & Wallet:** Defaults to Mainnet (`~/.nektar/main`, `127.0.0.1:18420`; `--testnet` uses `~/.nektar/test`, `:18430`). Runs a 20s debounced batch-anchor flusher (`NEKTAR_ANCHOR_CADENCE_SEC=20`) using direct Rúnar `NektarAnchor` when funded or 0-sat BRC-104 Sponsored Notarization when unfunded.

## 3. Project Architecture & Build Commands (v0.4 Pure-Go Core)

- **Build single binary:** `CGO_ENABLED=0 go build -o nektar ./cmd/nektar`
- **Vet & test all packages:** `go vet ./...` and `go test -race ./...`
- **Architecture & drift fitness tests:** `go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .`
- **Lint:** `golangci-lint run --new-from-rev=origin/master ./...` (0 new issues required)
- **Rebuild 4-tab Svelte 5 Console (`Law Book · Adjudicate · Audit Ledger · Verify`):**
  `cd ui && npm install && npm run check && npm test && npm run build` then sync `ui/dist/` -> `internal/server/ui_dist/`
- **Rebuild canonical single-engine WASM verifier:**
  `GOOS=js GOARCH=wasm go build -tags nektar_lite -trimpath -ldflags="-s -w" -o site/verify/verifycore.wasm ./cmd/verifywasm`
  `node site/verify/size-budget.mjs --write-precompressed site/verify/verifycore.wasm`
  `node site/verify/verify.check.mjs "$PWD/site/verify/wasm_exec.js" site/verify/verifycore.wasm site/verify/sample.receipt.json`
- **Rúnar covenants (`contracts/src/*.runar.go`):** `NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`, compiled into `internal/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile`.

### Package Map (Layered & Enforced by `arch_test.go`)

- `internal/eventbus` — cursor-numbered non-blocking in-process pub/sub driving zero-poll SSE & worker wakeups
- `internal/core` — canonical hashing (`DSHA256`, `Hash160`), Dual-Class leaves (`0x01`/`0x02`/`0x03`), `CanonicalAssertion`, per-tier ordered Merkle `ABoxIndex` (`ABoxIndexRoot` + adjacent-leaf non-membership proofs), unified v2 `AdjudicationTransition`, SSRF-safe HTTP clients, and fail-closed `SpendGuard`
- `internal/store` — pure-Go SQLite (`modernc.org/sqlite`, zero CGO, split WAL pools) for facts, transitions, anchors, receipts, approvals, and KV state
- `internal/reasoning` — **single canonical Google Mangle engine** (`codeberg.org/TauCeti/mangle-go`), proof-emitting fixed-point search (`EntailsWithProof`, `:lt/:le/:gt/:ge`), `TieredRulesDAG` (`RulesRoot` $\Psi$), L0 prohibition monotonicity, `predicate_schema/3`, monotonic epoch revision (`active_fact/3`, `retracted_key/2`), consensus time, and `nektarr1.*` CBOR receipts (zero `net/http`)
- `internal/policy` — v2 Merkle-committed Google Mangle `PolicyDAG` ($\pi$) with complete `forbid` stratum + `ContextAttrs` verification, multi-dimensional `DetectPolicyConflicts`, LightBSV `bcommon/authz` (`azr\x01`), and PII/secret scrubber (zero `net/http`)
- `internal/lattice` — CLKA v3 (`clka-brc369-v3`) 2-party ECDH, depth-64 GGM binary-HKDF epoch interval trees, signed multi-shard `KeyRing` (`ClearanceRoot` $\mathcal{K}$), and pure keyless `OpenWithKeyRing` (zero `net/http`)
- `internal/render` — zero-reflect deterministic **Output-as-a-Compiler** template registry, strict transition/negation guard, and fail-safe renderer (zero `net/http`, zero LLM imports)
- `internal/wallet` — embedded pure-LightBSV BRC-100 SQLite wallet engine — sole raw private-key custody boundary
- `internal/contracts` — `//go:embed` Rúnar covenant artifacts (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), offline SPV `VerifyFragment`, and BRC-369 `keyed` paid disclosure
- `internal/verifycore` — pure-Go offline SPV, `AdjudicationTransition`, `DerivationStep`, `PolicyDAGProof`, `ABoxIndex` non-membership, `CompiledOutput`, and signed `.zip` Law Book (`nektar-lawbook/v1`) verifier compiled identically into CLI, server, and `verifycore.wasm`
- `internal/chain` — single `Port` over `internal/wallet` or `wirewallet` (`127.0.0.1:3321`) + dual-witness PoW headers + `SpendGuard` + `NETWORK` sentinel isolation
- `internal/memrepo` — Git-compatible content-addressed Law Book DAG (`CommitObject`, `TreeObject`, `BlobObject`), pure-Go `go-git/v5` diff/diff3 merge, and offline SPV bundle codecs
- `internal/bstack`, `internal/fabric`, `internal/discovery`, `module/`, `internal/hub` — LightBSV overlay host, BRC-223 fabric, BRC-104 Sponsored Notarization batcher, BRC-88 GASP repair, `blogs`/`bsecret`/`borg`/`bfinger`
- `internal/memory` — Robot Judge domain service (`AssertFact`, `CommitRules`, `CommitPolicy`, `ExportLawBookZip`, keyless `EvaluateLawBookWithKeyRing`, `Adjudicate`, `ListAdjudicationTransitions`, decoupled L1 `NektarAutomaton` adapter, `AnchorShard`, `ApplySponsoredNotarization`)
- `internal/verdictstore` — lean Formal Law Book & Paid Verdict Store (`DisclosureSale` fair exchange, `BRC-105` HTTP 402 pay-per-verdict middleware, constant-time HMAC enterprise fiat checkout)
- `internal/server` — Glass Wall 5-tool `"judge"` MCP (`stdio` + `/mcp`), REST API (`/v1/lawbook/*`, `/v1/adjudicate`, `/v1/render`, `/v1/automaton/*`, `/v1/verify/*`, `/v1/store/*`), and embedded 4-tab Svelte 5 Console (`Law Book · Adjudicate · Audit Ledger · Verify`)
- `internal/backup`, `internal/autonomy` — streamed `NKTBAK02` AES-256-GCM backups & PoW clock-drift/spend-anomaly watchdog
- `internal/e2e` — Flagship Robot Judge E2E Suites 1–4 & holistic integration tests
- `cmd/nektar`, `cmd/verifywasm` — single zero-CGO CLI and canonical single-engine browser WASM verifier

## Key Custody (`NEKTAR_WALLET`)

- **`embedded` (default):** `internal/wallet` pure-LightBSV BRC-100 SQLite wallet (`NEKTAR_DATA_DIR/wallet/wallet.sqlite`). Raw private keys never leave `internal/wallet` (enforced by `arch_test.go`).
- **`client` (opt-in via `--wallet client` / `NEKTAR_WALLET=client`):** `wirewallet` over loopback `http://127.0.0.1:3321` (BSV Desktop / Metanet Desktop) verified against `GetNetwork == cfg.Network` and guarded by `SpendGuard`.

## Honesty Rule & Selective Disclosure Boundary

- **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Nektar proves inclusion, derivation, non-membership, and on-chain anchoring via **cryptographic selective disclosure** (revealing cited committed atoms + Merkle paths) — not ZK-SNARKs (`gnark` is prohibited by `arch_test.go`).
- **Epistemic Boundary:** Proofs establish **recorded + unaltered + derivable from the locked Law Book** — never that a committed axiom is objectively true in the real world.
- **Partial `UNPROVABLE` Receipts:** Always label partial `UNPROVABLE` receipts honestly as signed operator non-derivation attestations; independent third-party replay of `UNPROVABLE` requires the full signed Law Book `.zip` snapshot. Never omit `TruthNote` or fabricate a receipt footer.
