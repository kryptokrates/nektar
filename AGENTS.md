# nektar v0.1 — agent instructions

**Provable Agent Memory** (`remember → anchor → prove → verify`) — encrypted Git-versioned **Memories**, automatic Bitcoin (BSV) Merkle batch anchors, standalone offline-verifiable **Receipts** (`.receipt.json` `AuditBundle` + `nektarr1.*`), `.md` plan sync + `Only Me` secret siphoning, opt-in manual `.nkt` **Capsules** trading, and LightBSV **Hubs** compiled as a single zero-CGO Go 1.27 binary (`cmd/nektar`) with zero external sidecars.

## Core Vocabulary

- **Memory:** A local Git-versioned, encrypted-by-default, BSV-anchored knowledge workspace (internally stored as shards; always say *Memory* in user-facing UX).
- **Receipt:** Cryptographic proof of an answer or cited record — standalone **`.receipt.json` (`AuditBundle`)** for zero-SQLite third-party verification and **`nektarr1.*`** for grounded answers.
- **Capsule (`.nkt`):** A packaged, offline-verifiable snapshot of a Memory (`nektar mem export|import` and tradable via opt-in `nektar market`).
- **Dock:** 1-command non-clobbering wiring of Nektar into installed AI apps (`nektar dock`).
- **Hub:** Bare-origin LightBSV discovery, `bstore`, `bbox`, `borg`, `bfinger`, and relay servers (`nektar hub`).

## 1. Default Onboarding, Auto-Anchor & Docking

1. **Install & start:** `curl -fsSL https://nektar.run/install.sh | sh` (macOS/Linux) or `irm https://nektar.run/install.ps1 | iex` (Windows), or run `nektar serve` (follows running BSV Desktop wallet or defaults to Mainnet `127.0.0.1:18420` in `~/.nektar/main`; pass `--testnet` for `:18430` in `~/.nektar/test`) / `nektar up --no-open --json` (detached background daemon + auto-dock + live receipt check) / `nektar up --offline` (`< 3s` zero-daemon init).
2. **Default runtime behavior (memory-first; market opt-in):**
   - Exposes the **5-tool `"memory"` MCP profile** (`remember`, `recall`, `groundedAnswer`, `verify`, `memory`) by default at `http://127.0.0.1:18420/mcp` (or `:18430/mcp` on Testnet) and stdio `nektar mcp`.
   - Pass `--enable-market` or `NEKTAR_ENABLE_MARKET=1` to opt into the **8-tool `"agent"` MCP profile** (adds `market`, `network`, `node`) and manual `.nkt` Capsule trading / LightBSV Hub discovery.
   - Runs a **20s debounced batch-anchor flusher** (`NEKTAR_ANCHOR_CADENCE_SEC=20`) anchoring dirty shards via the Rúnar `NektarAnchor` covenant.
   - On `--testnet` 0-sat cold start, auto-fetches SPV-verified starter fuel from `NEKTAR_SPONSOR_URL` (`https://testnet.nektar.run/v1/faucet`), degrading gracefully to signed local memories if offline.
3. **Standalone `.receipt.json` loop:**
   ```sh
   nektar remember 'Customer #4821 approved for $500 refund under policy v2.3'
   nektar prove "Customer #4821" -o receipt.json   # fails closed if 0 or >1 fragments match (-memory/-seq to disambiguate)
   nektar verify receipt.json                      # standalone SPV + grounding check (zero SQLite, zero daemon)
   ```
4. **Network & Wallet:** Automatically matches a running BSV Desktop wallet (`main` or `testnet`) and otherwise defaults to Mainnet (`~/.nektar/main`, `:18420`). Toggle profiles anytime via `nektar wallet network main|test` or `--testnet`.

## 2. Factual Memory & Grounding Loop (5 Default `"memory"` MCP Tools)

- **`"memory"` profile (5 tools — default):** `remember`, `recall`, `groundedAnswer`, `verify`, `memory`.
- **`"agent"` profile (8 tools — opt-in via `--enable-market` / `NEKTAR_ENABLE_MARKET=1`):** adds `market`, `network`, `node`.
- **`"operator"` profile (9/10 tools — `NEKTAR_TOOL_PROFILE=operator`):** adds `security` (and `publishSite` when configured).

When answering a factual question that could come from memory:

1. Call `recall` first (omit `memory` to search across all readable memories; pass `atCommit: "anchor/<N>"` for time-travel recall).
2. Route the final answer through `groundedAnswer` — every claim must cite a verified fragment; ungrounded claims are stripped automatically.
3. Always end the answer with the receipt footer the tool returns:

   ```
   receipt: nektarr1.<token>
   verify: <verifyUrl>
   ```

4. If no receipt comes back, say the answer is ungrounded — never fake a footer.

## 3. CLI Surface & Subsystems

- **Default `nektar --help` (10 commands):** `serve`, `up`, `down`, `dock`, `remember`, `recall`, `prove`, `verify`, `status`, `wallet`.
- **Extended `nektar help --all` (always callable):**
  - `nektar ask <question>` — Grounded terminal Q&A with underlined clickable OSC 8 / reference-style citation links.
  - `nektar mem <subcmd>` — Core Git-native Memory VCS (`list`, `switch`, `commit`, `recall`, `anchor`, `forget`, `rm`, `log`, `show`, `diff`, `tree`, `branch`, `merge`, `tag`, `checkout`, `export`, `import`, `ingest`, `watch`/`unwatch`, `unseal`, `embed`).
  - `nektar doctor [--mainnet --strict]` — Pre-flight health & Mainnet dual-witness PoW header checks.
  - `nektar ops <backup|service|seed|version|upgrade>` — `NKTBAK02` encrypted WAL-safe backups and OS service supervision.
  - `nektar market <search|buy|want|sell|policy>` — Opt-in manual atomic BRC-29 + BRC-369 `.nkt` Capsule trading with fail-closed PII/secret scrubbing and operator spend policies.
  - `nektar hub <list|join|leave|up|down|status|logs|run|bstore-provider|payee>` — LightBSV bare-origin Overlay Hub discovery and zero-Docker hosting.
  - `nektar handle <claim|show|resolve|rotate|retire>` — SPV-verified `bfinger` / BRC-169 `<name>@nektar.run` handles.

## Project Architecture & Commands (v0.1 Pure-Go Core)

- **Build single binary:** `go build -o nektar ./cmd/nektar` (static cross-compile: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/nektar`)
- **Vet & test all packages:** `go vet ./... && go test -race -v ./...`
- **Lint (local):** `golangci-lint run ./...` — config in `.golangci.yml` (`gosec`, `govet`, `errcheck`, `unused`, `dupl`, `gocognit`, `funlen`, `depguard`, …). Keep new code clean; CI enforces 0 new issues via `--new-from-rev`.
- **Whole-program dead code:** `go run golang.org/x/tools/cmd/deadcode@latest -test ./cmd/nektar` — verify `_test.go` callers across packages before deleting flagged exported funcs.
- **Stale deps:** `go mod tidy -diff` before committing `go.mod`/`go.sum` changes.
- **Rebuild embedded Svelte 5 UI:** `cd ui && npm install && npm run build` then sync `ui/dist/` -> `internal/server/ui_dist/`
- **Rúnar covenant sources & artifacts:** 4 minimal covenants in `contracts/src/*.runar.go` (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), compiled into `internal/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile` and embedded into the binary.

### Package Map

- `internal/eventbus` — cursor-numbered, non-blocking in-process pub/sub backbone (`shard:*`, `deal:*`, `hub:*`, `fabric:*`) driving zero-poll SSE & worker wakeups with slow-consumer gap flags
- `internal/core` — canonical hashing (`DSHA256`, `Hash160`), double-SHA-256 Merkle trees, fragment/provenance binary framing, canonical JSON, SSRF-safe HTTP clients, and `SpendGuard` fail-closed broadcast caps
- `internal/store` — pure-Go SQLite (`modernc.org/sqlite`, zero CGO, split single-writer / multi-reader WAL pools) for fragments + FTS5, batch anchors, `nektarr1.*` receipts, citation/memory edges, subscriptions, deals, approvals, payment claims, and KV state
- `internal/wallet` — embedded pure-LightBSV SQLite wallet engine (`bcommon/bwallet`, `bcommon/purse`, `bcommon/mint`, `bcommon/feepolicy`, `bcommon/chainview`, `modernc.org/sqlite` WAL, `DesktopBridge`, `MarketSigner`) with zero GORM or `go-wallet-toolbox` bloat (sole raw private-key custody boundary)
- `internal/contracts` — `//go:embed` Rúnar covenant artifacts (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), locking script codec, full offline SPV `VerifyFragment`, and BRC-369 `keyed` paid disclosure
- `internal/chain` — single `Port` over `internal/wallet` (embedded) or `lightwebinc/bcommon/wirewallet` (client) + `overlay-bridge/headers` + `bcommon/publish` + `testchain` with `SpendGuard` atomic reservation enforcement and per-directory `NETWORK` sentinel isolation
- `module/` — exported engine-neutral LightBSV overlay host module (`github.com/kryptokrates/nektar/module`) implementing `bcommon/module` (`Mount` + `Restore` + `Replayer`) and `bcommon/termsroute.Front`
- `internal/bstack` — canonical CBOR market wire (`[1, "nektar"]`), `CarrierPostage`, LightBSV `bbox/boxrec` envelopes, `blogs` anchored audit streams, `bfinger` profile records, `bstore/backend.Native` + `ChirpHost`, `bsecret` vaults + `BorgGroup` BRC-369 epoch sealing, `bweb`, and `ls_nektar` lookup indexing
- `internal/fabric` — native LightBSV BRC-223 UDP multicast topic interest receiver, `interest-relay`, and `distributor` wired to `EventBus`
- `internal/discovery` — 3-tier LightBSV agent/host discovery, `bcommon/knownkeys` TOFU handle pinning, SPV-verified Testnet starter-fuel client (`EnsureTestnetStarterFuel`), starter postage sponsorship, BRC-104 `AuthFetch` + BRC-105 paywall client, and BRC-167 `bstore/provider` closure fetching
- `internal/policy` — Paper §14 Merkle-committed Google Mangle Deductive `PolicyDAG` authorizer (`__policies__`), LightBSV `bcommon/authz` (`azr\x01`) signed decision receipts, Aho-Corasick + Gitleaks PII/secret scrubber, conflict detection, and bounded level-isolation verification
- `internal/reasoning` — native Google Mangle stratified Datalog (`codeberg.org/TauCeti/mangle-go`), `__ontology__` TBox axioms, claim grounding, bi-temporal AORG, `nektarr1.*` receipts, and §16 delegations
- `internal/lattice` — CLKA v3 (`clka-brc369-v3`) 2-party ECDH lattice key assignment & sealing
- `internal/memrepo` — Git-compatible content-addressed Memory DAG objects (`CommitObject`, `TreeObject`, `BlobObject`), invertible delta revisions, pure-Go `go-git/v5` projection/diff/diff3 merge, and `.nkt` CHIRP Memory Capsule codec & offline SPV verifier
- `internal/memory` — unified `NektarMemory` domain service (`Remember`, `Forget`, `AnchorShard`, `Recall`, `GroundedAnswer`, `VerifyReceipt`, `ExportAuditBundle` / standalone `VerifyAuditBundle` supporting private CLKA v3 `CiphertextSHA256` & 0-conf broadcast SPV ancestry, neural HNSW backfill, and Git-native Memory CRUD)
- `internal/mdsync` — CommonMark AST 3-way Markdown plan sync across AI apps + `Only Me` (`> [!ONLY-ME]`) secret siphoning off disk into CLKA `Level 80`
- `internal/ingest` — local file and Obsidian vault structural Markdown ingestion (`~400`-word chunks)
- `internal/market` — unified operator spend policy + `~/.nektar/KILL` switch, manual atomic BRC-29 + BRC-369 `.nkt` Capsule trading, single consolidated SQLite deal & outbox engine, and LightBSV `shard_subscriptions`
- `internal/hub` — cross-platform pure bare-origin LightBSV Go Overlay Host (`go-overlay-services` `Engine`), BRC-88 GASP + `module.Replayer` repair, and root BRC-180 `/manifest.json`
- `internal/server` — official `modelcontextprotocol/go-sdk` stdio + Streamable HTTP `/mcp` (`"memory"` 5-tool default, `"agent"` 8-tool opt-in, `"operator"` 9/10-tool profiles), SEP-1865 MCP Apps (`ui://nektar/*`), REST API (`POST /v1/verify/bundle`), and Svelte 5 dashboard + `/verify` `.receipt.json` drop verifier
- `internal/dock` — zero-clobbering L1–L3 MCP & hook docking engine for AI clients & SDKs (with binary/config drift health checks and live MCP activity tracking)
- `internal/backup` — streamed `O(1 MiB)` chunked AES-256-GCM (`NKTBAK02`) + BRC-42 WAL-safe backups over `LocalDirSink` or `BstoreSink`
- `internal/autonomy` — consensus BSV PoW `MedianTimePast`/tip clock-drift & spend-anomaly safety watchdog
- `internal/vector` — local pure-Go HNSW vector index & optional Ollama/local neural embedder
- `internal/e2e` — multi-node end-to-end integration and chaos test suites
- `cmd/nektar` — single static zero-CGO CLI (`serve`, `up`, `down`, `dock`, `remember`, `recall`, `prove`, `verify`, `status`, `wallet` by default + `mem`, `doctor`, `ops`, `market`, `hub`, `handle` via `help --all` / `--enable-market`)

## Key Custody (`NEKTAR_WALLET`)

- **`embedded` (non-sticky default):** `internal/wallet` pure-LightBSV BRC-100 SQLite wallet engine backed by `NEKTAR_DATA_DIR/wallet/wallet.sqlite`. Raw private keys never leave `internal/wallet`.
- **`client` (explicit opt-in via `--wallet client` / `NEKTAR_WALLET=client`):** `lightwebinc/bcommon/wirewallet` over loopback `http://127.0.0.1:3321` (BSV Desktop / Metanet Desktop) verified against `GetNetwork == cfg.Network` and guarded by `SpendGuard`. Refused on `memory`/`regtest`.

## Honesty Rule

Proofs establish **recorded + unaltered + derivable** — never that a memory's content is true, and model identity is _declared_, not zkML-proven. Never omit `TruthNote` or emit a receipt footer for ungrounded answers.
