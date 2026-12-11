# Developer guide (DOC-002)

Pure-Go 1.27 single-binary (`CGO_ENABLED=0`) developer reference for Nektar v0.1. See also [AGENTS.md](../AGENTS.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [OPERATIONS.md](OPERATIONS.md), and [ENVIRONMENT.md](ENVIRONMENT.md).

## Hard rules

1. **Never hand-write Bitcoin Script.** Custom locking logic is a Rúnar covenant in `contracts/src/*.runar.go`, compiled into `contracts/artifacts/*.json` and embedded via `internal/contracts/artifacts/*.json`.
2. **Short timeouts.** Keep unit tests fast and deterministic; use in-memory SQLite and `memory` chain network for unit/integration suites.
3. **Errors are never swallowed in tests.** Negative tests assert specific error reasons.
4. **Production and tests use the same code path.** No mock-only bypasses of SPV, Mangle `PolicyDAG`, or SpendGuard invariants.
5. **Every new cryptographic structure** needs negative tests and an entry in [PROOFS.md](PROOFS.md) and [experimental/CLAIMS.md](experimental/CLAIMS.md).
6. **Keep Go dependencies tidy.** Run `go mod tidy -diff`, `go vet ./...`, `golangci-lint run ./...`, and `go test -race ./...`.

## Package map

| Package | Responsibility |
| --- | --- |
| `cmd/nektar` | Single static zero-CGO CLI: 10 default commands (`serve`, `up`, `down`, `dock`, `remember`, `recall`, `prove`, `verify`, `status`, `wallet`) + extended commands (`mem`, `doctor`, `market`, `hub`, `handle`, `ops` via `nektar help --all`) |
| `internal/core` | Canonical hashing (`DSHA256`, `Hash160`), double-SHA-256 Merkle trees, fragment/provenance binary framing, canonical JSON, SSRF-safe HTTP clients, `SpendGuard` |
| `internal/store` | Pure-Go SQLite (`modernc.org/sqlite`, split writer/reader WAL pools) for fragments + FTS5, anchors, receipts, deals, obligations, KV state |
| `internal/wallet` | Embedded BRC-100 SQLite wallet engine, BRC-43/BRC-29 key derivation, UTXO basket/pool management, Desktop bridge (`:3321`), raw key custody boundary |
| `internal/contracts` | Embedded Rúnar covenant artifacts (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), locking script codec, offline SPV `VerifyFragment`, BRC-369 `keyed` paid disclosure |
| `internal/chain` | Chain `Port` over embedded wallet or `wirewallet`, header verification, broadcast, `SpendGuard` reservation, mainnet confirmation gate |
| `internal/bstack` | Canonical CBOR `nkt1` market wire, LightBSV `bbox`/`bstore`/`chirp`/`blogs`/`bfinger`/`bweb`/`bsecret` envelopes, `BorgGroup` + BRC-369 epoch key sealing |
| `internal/discovery` | 3-tier LightBSV agent/hub discovery (`bfinger`, BRC-180 `/manifest.json`, `nektar://pub/...`), TOFU handle pinning, quorum withholding detection |
| `internal/policy` | Paper §14 Mangle `PolicyDAG` authorizer & structural level-isolation verifier, Aho-Corasick + Gitleaks PII/secret scrubber, signed decision receipts |
| `internal/reasoning` | Native Google Mangle (`mangle-go`) stratified Datalog, claim grounding, bi-temporal AORG, `nektarr1.*` receipts, §16 delegations |
| `internal/memrepo` | Git-compatible content-addressed Memory Repo objects, `go-git/v5` projection/diff/diff3 merge, `.nkt` capsule codec & offline SPV verifier |
| `internal/mdsync` | Markdown plan file synchronization and `Only Me` secret siphoning into private encrypted memories |
| `internal/memory` | Unified `NektarMemory` domain service (`Remember`, `Forget`, `AnchorShard`, `Recall`, `Prove`, `GroundedAnswer`, `VerifyReceipt`, Memory Repo CRUD) |
| `internal/market` | Opt-in manual `.nkt` Capsule trading (`--enable-market`), deterministic offer ranking, operator spending policy, atomic BRC-29 + BRC-369 disclosures over single-SQLite WAL |
| `internal/hub` | Embedded LightBSV Go Overlay Hub (`go-overlay-services`, `bfinger`, `bbox`, `blogs`, `borg`, `bsecret`, `bstore`, SSE `/events`, GASP sync) |
| `internal/server` | Official `modelcontextprotocol/go-sdk` stdio + HTTP `/mcp` (5-tool `memory` default; 8-tool `agent` with `--enable-market`), REST API, BRC-105/402 paywall, embedded Svelte 5 dashboard |

## Common commands

- **Build binary:** `go build -o nektar ./cmd/nektar`
- **Vet & test:** `go vet ./... && go test -race ./...`
- **Lint:** `golangci-lint run ./...`
- **Recompile Rúnar covenants:** `cd contracts && go run ./cmd/compile`
- **Rebuild embedded UI:** `cd ui && npm install && npm run build` (sync `ui/dist/` → `internal/server/ui_dist/`)
