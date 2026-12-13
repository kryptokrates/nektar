# nektar v0.2 — agent instructions

**Provable Agent Memory & Execution Traces** (`remember → anchor → prove → verify`) — encrypted Git-versioned **Spaces** (`0x01` Notes + `0x02` hash-chained Execution Traces), automatic Bitcoin (BSV) Merkle batch notarization (direct `NektarAnchor` or 0-sat BRC-104 Sponsored Notarization), standalone offline-verifiable **Receipts** (`.receipt.json` `AuditBundle` + `nektarr1.*`), `.md` plan sync + `Locked` (`> [!LOCK]`) secret siphoning, zero-LLM `nektar import`, portable standard **`.zip` Space Archives** (plain Markdown + JSONL + `.nektar/proof.json`) and flat `.md` (`nektar share`), opt-in manual Pack trading, and LightBSV **Hubs** compiled as a single zero-CGO Go 1.27 binary (`cmd/nektar`) with zero external sidecars.

## Core Vocabulary

- **Space / Memory:** A local Git-versioned, encrypted-by-default (`clka-brc369-v3`), BSV-anchored knowledge workspace holding human/curated **Notes** (`0x01` `ClassNote`) and hash-chained **Execution Traces** (`0x02` `ClassTrace`). Internally stored as shards; always say *Space* or *Memory* (never *shard*) in user-facing UX.
- **2-State Visibility (`Private` vs `Locked`):** Notes default to **`Private`** (`CLKA Level 25`, readable by connected local AI apps per `DockGrant`). **`Locked`** (`CLKA Level 80`, `> [!LOCK]`) notes are withheld from AI apps by default (unless granted a time-boxed per-app lease) and never leave the device in `.zip` / `.md` Space exports or Store listings.
- **Receipt:** Cryptographic proof of an answer, cited Note, or execution trace chain — standalone **`.receipt.json` (`AuditBundle`)** for zero-SQLite third-party verification and **`nektarr1.*`** for grounded answers.
- **Space Archive (`.zip` / `.md`):** A standard, double-clickable Open Memory Archive `.zip` (`notes/*.md`, optional `traces/*.jsonl`, `README.md`, `MEMORY.md`, and hidden `.nektar/manifest.json` + `.nektar/proof.json`) or flat `.md` (`nektar share`, `nektar import`, `nektar verify`, and tradable via opt-in `nektar market`).
- **Dock:** 1-command non-clobbering 3-tier wiring of Nektar into 21 installed AI apps (`nektar dock`): Tier 1 native lifecycle hooks (10 agents), Tier 2 `HooksWired`-aware MCP `InitializeResult.Instructions` pre-seeding, and Tier 3 `nektar wrap`.
- **Hub:** Bare-origin LightBSV discovery, `bstore`, `bbox`, `borg`, `bfinger`, sponsored notarization (`POST /v1/notarize/root`), and relay servers (`nektar hub`).

## 1. Default Onboarding, Auto-Anchor & Docking

1. **Install & start:** `curl -fsSL https://nektar.run/install.sh | sh` (macOS/Linux) or `irm https://nektar.run/install.ps1 | iex` (Windows), or run `nektar serve` (follows running BSV Desktop wallet or defaults to Mainnet `127.0.0.1:18420` in `~/.nektar/main`; pass `--testnet` for `:18430` in `~/.nektar/test`) / `nektar up --no-open --json` (detached background daemon + auto-dock + live receipt check) / `nektar up --offline` (`< 3s` zero-daemon init).
2. **Default runtime behavior (invisible memory-first; market opt-in):**
   - Serves the calm 3-tab **`Spaces · Apps · Verify`** dashboard (plus `/welcome` zero-terminal onboarding) and exposes the **5-tool `"memory"` MCP profile** (`remember`, `recall`, `groundedAnswer`, `verify`, `memory`) by default at `http://127.0.0.1:18420/mcp` (or `:18430/mcp` on Testnet) and stdio `nektar mcp`.
   - Pass `--enable-market` or `NEKTAR_ENABLE_MARKET=1` (or toggle `Settings -> Extensions`) to opt into the **8-tool `"agent"` MCP profile** (adds `market`, `network`, `node`) and manual Space Archive trading / LightBSV Hub discovery.
   - Runs a **20s debounced batch-anchor flusher** (`NEKTAR_ANCHOR_CADENCE_SEC=20`) anchoring dirty Spaces directly via the Rúnar `NektarAnchor` covenant when funded, or notarizing 32-byte `spaceMerkleRoot` digests at 0 sats via BRC-104 Hub Sponsored Notarization (`POST /v1/notarize/root`) when unfunded.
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

1. Call `recall` first (omit `memory` to search across all readable Spaces; pass `atCommit: "anchor/<N>"` for time-travel recall).
2. Route the final answer through `groundedAnswer` — every claim must cite a verified fragment; ungrounded claims are stripped automatically.
3. Always end the answer with the receipt footer the tool returns:

   ```
   receipt: nektarr1.<token>
   verify: <verifyUrl>
   ```

4. If no receipt comes back, say the answer is ungrounded — never fake a footer.

## 3. CLI Surface & Subsystems

- **Core commands:** `serve`, `up`, `down`, `dock`, `import`, `share`, `wrap`, `remember`, `recall`, `prove`, `verify`, `status`, `wallet`.
- **Extended `nektar help --all` (always callable):**
  - `nektar ask <question>` — Grounded terminal Q&A with underlined clickable OSC 8 / reference-style citation links.
  - `nektar hook <run|install|status>` — Normalized lifecycle hook dispatcher (`agenthooks` + `goredact`) for Tier-1 coding agents.
  - `nektar mem <subcmd>` — Core Git-native Space VCS (`list`, `switch`, `commit`, `recall`, `anchor`, `forget`, `rm`, `log`, `show`, `diff`, `tree`, `branch`, `merge`, `tag`, `checkout`, `export`, `import`, `ingest`, `watch`/`unwatch`, `unseal`, `embed`, `compact-traces`).
  - `nektar doctor [--mainnet --strict]` — Pre-flight health & Mainnet dual-witness PoW header checks.
  - `nektar ops <backup|service|seed|version|upgrade>` — `NKTBAK02` encrypted WAL-safe backups, per-user OS login service supervision, and signed binary upgrades.
  - `nektar market <search|buy|want|sell|policy>` — Opt-in manual atomic BRC-29 + BRC-369 Space Archive trading with fail-closed PII/secret scrubbing and operator spend policies.
  - `nektar hub <list|join|leave|up|down|status|logs|run|bstore-provider|payee>` — LightBSV bare-origin Overlay Hub discovery and zero-Docker hosting.
  - `nektar handle <claim|show|resolve|rotate|retire>` — SPV-verified `bfinger` / BRC-169 `<name>@nektar.run` handles.

## Project Architecture & Commands (v0.2 Pure-Go Core)

- **Build single binary:** `go build -o nektar ./cmd/nektar` (static cross-compile: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/nektar`)
- **Vet & test all packages:** `go vet ./... && go test -race -v ./...`
- **Lint (local):** `golangci-lint run ./...` — config in `.golangci.yml`. Keep new code clean; CI enforces 0 new issues via `--new-from-rev`.
- **Whole-program dead code:** `go run golang.org/x/tools/cmd/deadcode@latest -test ./cmd/nektar` — verify `_test.go` callers across packages before deleting flagged exported funcs.
- **Stale deps:** `go mod tidy -diff` before committing `go.mod`/`go.sum` changes.
- **Rebuild embedded Svelte 5 UI:** `cd ui && npm install && npm run build` then sync `ui/dist/` -> `internal/server/ui_dist/`
- **Rebuild lite WASM verifier:** `GOOS=js GOARCH=wasm go build -tags nektar_lite -trimpath -ldflags="-s -w" -o site/verify/verifycore.wasm ./cmd/verifywasm && node site/verify/size-budget.mjs --write-precompressed site/verify/verifycore.wasm`
- **Rúnar covenant sources & artifacts:** 4 minimal covenants in `contracts/src/*.runar.go` (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), compiled into `internal/contracts/artifacts/*.json{,.gz}` via `cd contracts && go run ./cmd/compile` and embedded into the binary.

### Package Map

- `internal/eventbus` — cursor-numbered, non-blocking in-process pub/sub backbone (`shard:*`, `deal:*`, `hub:*`, `fabric:*`) driving zero-poll SSE & worker wakeups
- `internal/core` — canonical hashing (`DSHA256`, `Hash160`), domain-separated Dual-Class Merkle leaves (`0x01` Note, `0x02` `CanonicalTransition` Trace, `0x03` Composite Sponsored Notarization), SSRF-safe HTTP clients, and `SpendGuard` fail-closed broadcast caps
- `internal/verifycore` — minimal pure-Go SPV, receipt, trace-chain, and composite notarization verifier compiled into both `nektar` and browser `verifycore.wasm` (`-tags nektar_lite`, `< 2.5 MiB` `.br`)
- `internal/store` — pure-Go SQLite (`modernc.org/sqlite`, zero CGO, split single-writer / multi-reader WAL pools) for fragments + FTS5, `trace_sessions` & Zstd/CLKA `trace_payloads`, batch anchors, `nektarr1.*` receipts, citation/memory edges, deals, approvals, and KV state
- `internal/wallet` — embedded pure-LightBSV SQLite wallet engine (`bcommon/bwallet`, `bcommon/purse`, `bcommon/mint`, `bcommon/feepolicy`, `bcommon/chainview`, `DesktopBridge`, `MarketSigner`) — sole raw private-key custody boundary
- `internal/contracts` — `//go:embed` Rúnar covenant artifacts (`NektarAnchor`, `NektarAutomaton`, `NektarRelayBounty`, `DisclosureSale`), locking script codec, offline SPV `VerifyFragment`, and BRC-369 `keyed` paid disclosure
- `internal/chain` — single `Port` over `internal/wallet` (embedded) or `lightwebinc/bcommon/wirewallet` (client) + `overlay-bridge/headers` + `bcommon/publish` + `testchain` with `SpendGuard` reservation enforcement and `NETWORK` sentinel isolation
- `module/` — exported engine-neutral LightBSV overlay host module (`github.com/kryptokrates/nektar/module`) implementing `bcommon/module` and `bcommon/termsroute.Front`
- `internal/bstack` — canonical CBOR market wire (`[1, "nektar"]`), `CarrierPostage`, LightBSV `bbox/boxrec` envelopes, `blogs` anchored audit streams, `bfinger`, `bstore/backend.Native` + `ChirpHost`, `bsecret` vaults + `BorgGroup` BRC-369 epoch sealing, `bweb`, and `ls_nektar`
- `internal/fabric` — native LightBSV BRC-223 UDP multicast topic interest receiver, `interest-relay`, and `distributor` wired to `EventBus`
- `internal/discovery` — 3-tier LightBSV agent/host discovery, `bcommon/knownkeys` TOFU handle pinning, Testnet starter-fuel client, BRC-104 Sponsored Notarization client (`NotarizeSpaceRoot`), BRC-105 paywall client, and BRC-167 `bstore/provider` closure fetching
- `internal/policy` — Paper §14 Merkle-committed Google Mangle Deductive `PolicyDAG` authorizer (`__policies__`), LightBSV `bcommon/authz` (`azr\x01`) signed decision receipts, Aho-Corasick + Gitleaks PII/secret scrubber, and structural level-isolation verification
- `internal/reasoning` — native Google Mangle stratified Datalog (`codeberg.org/TauCeti/mangle-go`), `__ontology__` TBox axioms, claim grounding, bi-temporal AORG, `nektarr1.*` receipts, and §16 delegations
- `internal/lattice` — CLKA v3 (`clka-brc369-v3`) 2-party ECDH lattice key assignment & sealing
- `internal/memrepo` — Git-compatible content-addressed Space DAG objects (`CommitObject`, `TreeObject`, `BlobObject`), invertible delta revisions, pure-Go `go-git/v5` diff/diff3 merge, and standard Open Memory Archive `.zip` / `.md` codec & offline SPV verifier
- `internal/memory` — unified `NektarMemory` domain service (`Remember`, `AppendTrace`, `CompactTraces`, `ExportPack`, `Forget`, `AnchorShard`, `ApplySponsoredNotarization`, `Recall`, `GroundedAnswer`, `VerifyReceipt`, `ExportAuditBundle` / standalone `VerifyAuditBundle`)
- `internal/hooks` — universal 3-tier lifecycle hook normalizer (`agenthooks`) + pre-commit secret redactor (`goredact`) across 10 native-hook coding agents
- `internal/importer` — deterministic zero-LLM rescue importer for ChatGPT `.zip`/`conversations.json`, Claude `.zip`, Cursor/Windsurf/CLAUDE.md/AGENTS.md/Codex instruction files, Memory MCP JSONL, and Obsidian Markdown vaults
- `internal/mdsync` — CommonMark AST 3-way Markdown plan sync across AI apps + `Locked` (`> [!LOCK]`) secret siphoning off disk into CLKA `Level 80`
- `internal/ingest` — local file and Obsidian vault structural Markdown ingestion (`~400`-word chunks)
- `internal/market` — unified operator spend policy + `~/.nektar/KILL` switch, manual atomic BRC-29 + BRC-369 Space Archive trading, single consolidated SQLite deal & outbox engine, and LightBSV `shard_subscriptions`
- `internal/hub` — cross-platform bare-origin LightBSV Go Overlay Host (`go-overlay-services`), BRC-104 Sponsored Notarization batcher (`POST /v1/notarize/root`), BRC-88 GASP + `module.Replayer` repair, and root BRC-180 `/manifest.json`
- `internal/server` — official `modelcontextprotocol/go-sdk` stdio + Streamable HTTP `/mcp` (`HooksWired`-aware pre-seeding, `"memory"` 5-tool default, `"agent"` 8-tool opt-in, `"operator"` 9/10-tool profiles), SEP-1865 MCP Apps, REST API, and 3-tab Svelte 5 dashboard + `/verify` verifier
- `internal/dock` — zero-clobbering MCP & `agenthooks` docking engine for 21 AI clients & SDKs with drift checks and live MCP activity tracking
- `internal/backup` — streamed `O(1 MiB)` chunked AES-256-GCM (`NKTBAK02`) + BRC-42 WAL-safe backups
- `internal/autonomy` — consensus BSV PoW `MedianTimePast`/tip clock-drift & spend-anomaly safety watchdog
- `internal/vector` — local pure-Go HNSW vector index & optional Ollama/local neural embedder
- `internal/e2e` — multi-node end-to-end integration and chaos test suites
- `cmd/nektar` — single static zero-CGO CLI (`serve`, `up`, `down`, `dock`, `import`, `share`, `wrap`, `remember`, `recall`, `prove`, `verify`, `status`, `wallet` + `mem`, `hook`, `doctor`, `ops`, `market`, `hub`, `handle`)

## Key Custody (`NEKTAR_WALLET`)

- **`embedded` (non-sticky default):** `internal/wallet` pure-LightBSV BRC-100 SQLite wallet engine backed by `NEKTAR_DATA_DIR/wallet/wallet.sqlite`. Raw private keys never leave `internal/wallet`.
- **`client` (explicit opt-in via `--wallet client` / `NEKTAR_WALLET=client`):** `lightwebinc/bcommon/wirewallet` over loopback `http://127.0.0.1:3321` (BSV Desktop / Metanet Desktop) verified against `GetNetwork == cfg.Network` and guarded by `SpendGuard`. Refused on `memory`/`regtest`.

## Honesty Rule

Proofs establish **recorded + unaltered + derivable** — never that a memory's content is true, and model identity is _declared_, not zkML-proven. Never omit `TruthNote` or emit a receipt footer for ungrounded answers.
