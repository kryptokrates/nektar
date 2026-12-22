# Developer guide (DOC-002)

Pure-Go 1.27 single-binary (`CGO_ENABLED=0`) developer reference for Nektar. See also [Product Thesis & Spec Cards 00–04](specs/00-product-thesis.md), [AGENTS.md](../AGENTS.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [OPERATIONS.md](OPERATIONS.md), and [ENVIRONMENT.md](ENVIRONMENT.md).

## Hard rules

1. **Never hand-write Bitcoin Script.** Custom locking logic is a Rúnar covenant in `contracts/src/*.runar.go`, compiled into `../../nektar-core/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile`.
2. **Every production `.go` file stays `<= 750` LOC.** Enforced with zero legacy ceiling exceptions by `TestArchFileSizeRatchet` in `arch_test.go`.
3. **Short timeouts.** Keep unit tests fast and deterministic; use in-memory SQLite and `memory` chain network for unit/integration suites.
4. **Errors are never swallowed in tests or durable state writes.** Negative tests assert specific error reasons; CI fails on `_ = ...Save/Commit/Record(...)`.
5. **Production and tests use the same code path.** No mock-only bypasses of SPV, Mangle `PolicyDAG`, BRC-179 capability pins, or SpendGuard invariants.
6. **Every new cryptographic structure** needs negative tests and an entry in [PROOFS.md](PROOFS.md).
7. **Keep Go dependencies tidy.** Run `go mod tidy -diff`, `go vet ./...`, `golangci-lint run ./...`, and `go test -race ./...`.

## Package map

Shared verifiable primitives (`core`, `store`, `lattice`, `wallet`, `contracts`, `chain`, `memrepo`, `bstack`, `fabric`, `discovery`, `hub`, `backup`, `guard`, `receipt`, `archive`, `memengine`) live in the sibling pure-Go module **`github.com/kryptokrates/nektar-core`** (`../nektar-core`). This repository (`nektar`) holds:

| Package | Responsibility |
| --- | --- |
| `cmd/nektar` | Single static zero-CGO CLI (`serve`, `up`, `down`, `assert`, `rule`, `policy`, `clearance`, `adjudicate`, `gate`, `vault`, `automaton`, `verify`, `ledger`, `trace`, `store`, `status`, `doctor`, `wallet`, `hub`, `handle`, `ops`) |
| `cmd/verifywasm` | Canonical single-engine WASM verifier (zero SQLite, frozen import graph tested by `TestArchVerifyWasmImportGraphFrozen` + `TestWASMDifferentialParity`) |
| `internal/capmanifest` | *(Frozen off-thesis per `specs/00-product-thesis.md`)* BRC-179 fail-closed build-pinned capability manifests and runtime enforcer (`strict-readonly`, `judge`, `operator`) |
| `internal/ilangpack` | Canonical Hermes/OpenClaw base `Public`-zone iLang v5.0 Immune-System & pool packs compiled deterministically to Mangle |
| `internal/spendpolicy` | *(Frozen off-thesis per `specs/00-product-thesis.md`)* BRC-181 signed Spend Policy records, delegation attenuation (`ValidateChildPolicy`), and stateful `AgentAllowance` UTXO reservation ledger |
| `internal/reasoning` | Single canonical Google Mangle (`codeberg.org/TauCeti/mangle-go`) engine, precompiled cone-of-influence `CompiledProgram`, `TieredRulesDAG`, Public-zone prohibition monotonicity, `nektarr1.*` receipts (zero `net/http`) |
| `internal/policy` | Paper §14 Merkle-committed v2 Mangle `PolicyDAG` with precompiled `forbid`-stratum evaluation, conflict detector, and signed `azr\x01` decision receipts (zero `net/http`) |
| `internal/render` | Zero-reflect Output-as-a-Compiler template registry, closed finite discourse-connector guard, and signed §18 `OutputDAG` (zero `net/http`) |
| `internal/verifycore` | Pure-Go offline SPV, `AuditBundle`, `nektarr1.*` / `nektarp1.*`, `PolicyDAGProof`, `ABoxIndex` non-membership, `CompiledOutput`, and `nektar-lawbook-archive/v2` `.zip` verifier |
| `pkg/proofgate` | Reusable zero-SQLite HTTP middleware verifying `nektarp1.*` proof headers with replay protection |
| `internal/automaton` | *(Frozen off-thesis per `specs/00-product-thesis.md`)* Pure Layer-2 L1 `NektarAutomaton` finite-state covenant manager (`Deploy`, `Step`, `Halt`, `Get`) |
| `internal/vault` | *(Frozen off-thesis per `specs/00-product-thesis.md`)* Pure Layer-2 BRC-181 2-of-2 Spend Vault persistence, locking, UTXO resolution, proposal builder, and wire-tx topology validator |
| `internal/offers` | Pure Layer-2 Hub Rulebook Service Offer policy store, caller `queryFacts` validator, and provider circuit breaker |
| `internal/judge` | Agent Immune System & Law Book domain service embedding `nektar-core/memengine.Service` (`AssertFact`, `CommitRules`, `CommitPolicy`, `ExportLawBookZip`, keyless `EvaluateLawBookWithKeyRing`, `Adjudicate`, `ListAdjudicationTransitions`) |
| `internal/verdictstore` | Optional creator BRC-105 HTTP 402 Live Pay-Per-Answer Oracle, 3-payer anti-poisoning Community Pool & HMAC checkout (commercial `.zip` selling retired) |
| `internal/server` | Headless Glass Wall 5-tool `"judge"` MCP (`stdio` + `/mcp`) and REST API (`/v1/lawbook/*`, `/v1/adjudicate`, `/v1/vaults/*`, `/v1/verify/*`, `/v1/store/*`) |

## Common commands

- **Build binary:** `CGO_ENABLED=0 go build -o nektar ./cmd/nektar`
- **Vet & test:** `go vet ./... && go test -race ./...`
- **Architecture & drift checks:** `go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .`
- **Lint:** `golangci-lint run ./...`
- **Recompile Rúnar covenants:** `cd contracts && go run ./cmd/compile`
