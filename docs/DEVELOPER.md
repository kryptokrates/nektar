# Developer guide (DOC-002)

Pure-Go 1.27 single-binary (`CGO_ENABLED=0`) developer reference for Nektar. See also [Product Thesis & Blueprint](specs/00-product-thesis.md), [AGENTS.md](../AGENTS.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [OPERATIONS.md](OPERATIONS.md), and [ENVIRONMENT.md](ENVIRONMENT.md).

## Core invariants

1. **Never hand-write Bitcoin Script.** Custom locking logic is a Rúnar covenant in `contracts/src/*.runar.go`, compiled into `../../nektar-core/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile`.
2. **Every production `.go` file stays `<= 750` LOC.** Enforced with zero legacy ceiling exceptions by `TestArchFileSizeRatchet` in `arch_test.go`.
3. **Short timeouts.** Keep unit tests fast and deterministic; use in-memory SQLite and `memory` chain network for unit/integration suites.
4. **Errors are never swallowed in tests or durable state writes.** Negative tests assert specific error reasons; CI fails on `_ = ...Save/Commit/Record(...)`.
5. **Production and tests use the same code path.** No mock-only bypasses of SPV, Mangle `PolicyDAG`, BRC-179 capability pins, or SpendGuard invariants.
6. **Every new cryptographic structure** needs negative tests and an entry in [PROOFS.md](PROOFS.md).
7. **Keep Go dependencies tidy.** Run `go mod tidy -diff`, `go vet ./...`, `golangci-lint run ./...`, and `go test -race ./...`.

## Package map

Shared verifiable primitives (`core`, `epistemic`, `store`, `lattice`, `wallet`, `contracts`, `chain`, `memrepo`, `bstack`, `fabric`, `discovery`, `hub`, `backup`, `guard`, `receipt`, `archive`, `memengine`) live in the sibling pure-Go module **`github.com/kryptokrates/nektar-core`** (`../nektar-core`). This repository (`nektar`) holds:

| Package | Responsibility |
| --- | --- |
| `cmd/nektar` | Single static zero-CGO CLI (`setup`, `serve`, `up`, `down`, `protect`, `rules`, `assert`, `rule`, `policy`, `clearance`, `adjudicate`, `gate`, `verify`, `share`, `adopt`, `ledger`, `trace`, `sync`, `status`, `doctor`, `wallet`, `hub`, `handle`, `ops`) |
| `internal/shellcanon` | Layer-0 pure-Go shell AST canonicalizer unwrapping launchers, flag aliases, pipelines, and symlinks |
| `internal/ilangpack` | Universal DNF `UniversalRuleSpec` compiler, typeahead visualizer, and base `Public`-level iLang v5.0 Rules packs |
| `internal/reasoning` | Single canonical Google Mangle (`codeberg.org/TauCeti/mangle-go`) engine, precompiled cone-of-influence `CompiledProgram`, `TieredRulesDAG`, Public-level prohibition monotonicity, `nektarr1.*` receipts (zero `net/http`) |
| `internal/policy` | Paper §14 Merkle-committed v2 Mangle `PolicyDAG` with precompiled `forbid`-stratum evaluation, conflict detector, and signed `azr\x01` decision receipts (zero `net/http`) |
| `internal/render` | Zero-reflect Output-as-a-Compiler template registry, closed finite discourse-connector guard, and signed §18 `OutputDAG` (zero `net/http`) |
| `internal/verifycore` | Pure-Go offline SPV, `AuditBundle`, `nektarr1.*` / `nektarp1.*` (including `SweepCoverageProof`), `PolicyDAGProof`, `ABoxIndex` non-membership, `CompiledOutput`, and signed `nektar-lawbook/json` (`VerifyLawBookJSON`) verifier (zero SQLite, frozen import graph) |
| `pkg/proofgate` | Reusable zero-SQLite HTTP middleware verifying `nektarp1.*` proof headers with replay protection |
| `internal/judge` | Agent Rules domain service embedding `nektar-core/memengine.Service` (`AssertFact`, `CommitRules`, `CommitPolicy`, `ExportLawBookJSON`, keyless `EvaluateLawBookWithKeyRing`, `Adjudicate`, `ListAdjudicationTransitions`) |
| `internal/connprobe` | End-to-end live AI client & Overlay Hub connection verifier (real MCP tool calls + BRC-104 hook handshakes, zero config-only false positives) |
| `internal/server` | Headless 3-tool Rules MCP + 9-tool unified `nektar mcp` bridge (`stdio` + `/mcp`), native `localapp` Control Panel host, and loopback REST API (`/v1/lawbook/*`, `/v1/adjudicate`, `/v1/traces`, `/v1/sync/*`, `/v1/verify/*`) |

## Common commands

- **Build binary:** `CGO_ENABLED=0 go build -o nektar ./cmd/nektar`
- **Vet & test:** `go vet ./... && go test -race ./...`
- **Architecture & terminology-fence tests:** `go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .`
- **Lint:** `golangci-lint run ./...`
- **Recompile Rúnar covenants:** `cd contracts && go run ./cmd/compile`
