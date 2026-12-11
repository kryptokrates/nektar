# `NEKTAR_*` Environment Contract — v0.1 Pure-Go

Every variable below is read directly by the single zero-CGO Go binary (`cmd/nektar`) or its embedded packages (`internal/*`). None are required for zero-env local boot (`nektar serve` / `nektar up` follow a running BSV Desktop wallet or default to `main`, `127.0.0.1:18420`, `~/.nektar/main`, the 10-tool `agent` MCP profile, and embedded BRC-100 wallet custody; pass `--testnet` for isolated Testnet on `:18430`).

> **Load-Bearing Safety Guards:** SpendGuard caps (`NEKTAR_MAX_FEE_SATS_PER_TX`, `NEKTAR_MAX_SPEND_SATS_PER_DAY`) are enforced fail-closed before every broadcast, and each profile directory is locked by its `NETWORK` sentinel (`~/.nektar/main` vs `~/.nektar/test`).

---

## Core Runtime & Custody

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_NETWORK` | `main` *(or follows running BSV Wallet)* | Target BSV network (`main` \| `testnet` \| `regtest` \| `memory`) | `cmd/nektar/{main,cli_serve,cli_up,cli_memory,cli_ops,hub_cmd,hub_deploy,repo_cmd}.go` |
| `NEKTAR_DATA_DIR` | `~/.nektar/main` (`~/.nektar/test` on `testnet`) | Persistent SQLite, BRC-100 `wallet/`, CHIRP objects, and auth tokens | `cmd/nektar/{main,cli_serve_wiring,hub_cmd,hub_deploy}.go` |
| `NEKTAR_EPHEMERAL` | `0` | Set `1` to run with in-memory SQLite (`:memory:`) | `cmd/nektar/{main,cli_serve,cli_mcp}.go` |
| `NEKTAR_WALLET` | `embedded` | Custody mode: `embedded` (built-in SQLite BRC-100), `client` (BSV Desktop `:3321`), or `auto` | `cmd/nektar/{main,cli_serve,cli_up}.go`, `internal/chain/port.go` |
| `NEKTAR_WALLET_WIRE_URL` | `http://127.0.0.1:3321` | Loopback BRC-100 wire URL for BSV Desktop / Metanet Desktop | `cmd/nektar/{main,cli_serve,cli_up,wallet_ops}.go` |
| `NEKTAR_WALLET_PROFILE` | `standard` | Wallet UTXO pool profile | `cmd/nektar/main.go` |
| `NEKTAR_EXPOSE_WALLET_WIRE` | `0` | Opt-in loopback-only BRC-100 wire endpoint at `/v1/wallet/wire/` | `cmd/nektar/cli_serve.go`, `internal/server/wallet_http.go` |
| `NEKTAR_KILL` | `0` | Emergency kill switch (`1`/`true`/`yes`); also triggered by `<dataDir>/KILL` or global `~/.nektar/KILL` | `cmd/nektar/main.go` |
| `NEKTAR_ISOLATED_DAEMON` | `0` | Set `1` in tests to skip updating `~/.nektar/active-daemon.json` | `internal/server/mcp_bridge.go` |

## HTTP, Auth, Proxy & MCP

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_HTTP_PORT` | `18420` (`18430` on `testnet`) | Unified HTTP / MCP / Dashboard / Hub listen port | `cmd/nektar/{main,cli_serve,dock_hook,hub_deploy}.go` |
| `NEKTAR_PUBLIC_URL` | *(empty)* | Public HTTPS base URL for direct A2A trades & verification links (empty = NAT bbox relay) | `cmd/nektar/{main,cli_serve,hub_deploy}.go` |
| `NEKTAR_VERIFY_BASE` | `<NEKTAR_PUBLIC_URL>/v1/verify` | Base URL embedded in `nektarr1.*` receipt verify footers | `cmd/nektar/main.go` |
| `NEKTAR_PUBLIC_VERIFY_RELAY` | *(empty)* | Optional public verify relay URL for loopback nodes (`off` to disable) | `cmd/nektar/main.go` |
| `NEKTAR_TRUST_PROXY` | `0` | Set `1` behind Caddy/Traefik/Ingress to trust `X-Forwarded-Proto`/`Host` | `cmd/nektar/hub_deploy.go`, `internal/server/{http,security_helpers}.go` |
| `NEKTAR_HTTP_TOKEN` / `NEKTAR_API_TOKEN` | *(auto-generated on container/non-loopback)* | Bearer token for `/mcp`, `/v1/tools/*`, `/v1/proxy/*`, and Dashboard | `cmd/nektar/{cli_serve,dock_hook,hub_deploy}.go`, `internal/server/oauth.go` |
| `NEKTAR_OPERATOR_TOKEN` | *(auto-generated on container/non-loopback)* | Higher-privilege token for policies, approvals, pairing codes, host joins, and repo admin mutations | `cmd/nektar/{cli_serve,cli_ops,hub_deploy,repo_cmd,wallet_cmd}.go` |
| `NEKTAR_OPERATOR_PUBKEY` | *(empty)* | Pinned 33-byte compressed cold pubkey required to sign operator spending policies | `cmd/nektar/{main,vault_cmd}.go`, `internal/market/policy.go` |
| `NEKTAR_CONTAINER` | `0` (`1` in Dockerfile) | Forces non-loopback bind and auto-generated mode-0600 auth tokens | `internal/server/auth_tokens.go` |
| `NEKTAR_ENABLE_MARKET` | `1` (enabled by default) | Capsule Market, WASM Boxes, Hub discovery & 10-tool `agent` MCP profile (set `0`/`false`/`off` or `--enable-market=false` for 5-tool memory-only mode) | `cmd/nektar/{main,cli_serve,cli_up,cli_mcp}.go` |
| `NEKTAR_TOOL_PROFILE` | `agent` (`memory` when `NEKTAR_ENABLE_MARKET=0`) | Exposed MCP `tools/list` surface (`agent` [10 tools, default] \| `memory` [5 tools] \| `operator` [11/12 tools]) | `cmd/nektar/{main,cli_serve,cli_mcp}.go`, `internal/server/tools_registry.go` |
| `NEKTAR_TOOL_PRICES` | *(empty)* | Optional BRC-105 HTTP 402 prices per tool (`recall=5,remember=10`) | `cmd/nektar/cli_serve.go`, `internal/server/security_helpers.go` |
| `NEKTAR_MCP_NO_AUTOSTART` | `0` | Set `1` to prevent `nektar mcp` from auto-spawning a shared background daemon | `cmd/nektar/cli_mcp.go` |
| `NEKTAR_OPENAI_UPSTREAM` | `https://api.openai.com` | Upstream URL for L0 OpenAI memory proxy (`/v1/proxy/openai/v1`) | `cmd/nektar/cli_serve.go` |
| `NEKTAR_ANTHROPIC_UPSTREAM` | `https://api.anthropic.com` | Upstream URL for L0 Anthropic memory proxy (`/v1/proxy/anthropic`) | `cmd/nektar/cli_serve.go` |
| `NEKTAR_MODEL_PROVIDER` / `NEKTAR_MODEL_RELEASE` / `NEKTAR_MODEL_ID` | `nektar` / `0.1.0` | Declared model identity attached to receipts (declared, not zkML-proven) | `cmd/nektar/main.go` |

## Chain, PoW Headers & SpendGuard

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_HEADERS_SOURCE` / `NEKTAR_HEADER_SOURCES` | Auto (`woc:test` on testnet; dual-witness `woc:main` + Chaintracks v2 on `main`) | Witnessed PoW header sources (`>=2` distinct non-circular sources required on `main`) | `cmd/nektar/{main,cli_memory,hub_cmd,hub_deploy,repo_cmd}.go` |
| `NEKTAR_CHAIN_SPEC` | Auto (`woc:test` / `woc:main`) | Chain query endpoint spec | `cmd/nektar/{main,cli_memory,hub_cmd}.go` |
| `NEKTAR_SETTLE_SPEC` | Auto (`broadcaster:testnet` / dual-region US+EU `broadcaster:main`) | Transaction broadcast/settlement endpoint spec | `cmd/nektar/{main,cli_memory,hub_cmd,hub_deploy}.go`, `internal/chain/port_tx.go` |
| `NEKTAR_SETTLE_DEPTH` | Auto (`2` testnet / `6` main) | Required block confirmation depth for value-final settlement | `cmd/nektar/main.go`, `internal/server/metrics.go` |
| `NEKTAR_FEE_RATE_SAT_KB` | Default fee rate | Transaction fee rate override in sats/KB | `cmd/nektar/main.go` |
| `NEKTAR_MAX_FEE_SATS_PER_TX` / `NEKTAR_MAX_FEE_PER_TX` | `10000` | SpendGuard per-transaction max fee cap (sats) | `cmd/nektar/main.go` |
| `NEKTAR_MAX_SPEND_SATS_PER_DAY` / `NEKTAR_MAX_SPEND_SATS_DAY` / `NEKTAR_MAX_SPEND_PER_DAY` | `100000` | SpendGuard rolling 24h max spend cap (sats) | `cmd/nektar/main.go` |
| `NEKTAR_SPENDGUARD_FSYNC` | `1` | Toggle fsync on `spend-guard.json` persistence | `internal/core/spendguard.go` |
| `NEKTAR_MIN_BROADCAST_INTERVAL_MS` | `0` | Minimum milliseconds between broadcasts | `cmd/nektar/main.go` |
| `NEKTAR_ARCADE_KEY` / `NEKTAR_WOC_KEY` / `NEKTAR_RPC_USER` / `NEKTAR_RPC_PASS` | *(empty)* | Optional API/RPC credentials for broadcaster, WoC, or regtest node | `cmd/nektar/main.go` |
| `NEKTAR_ANCHOR_CADENCE_SEC` / `NEKTAR_SLEEP_INTERVAL_SEC` | `20` / `600` | Standalone debounced dirty-shard batch anchor interval (`20s` default) and idle distillation `SleepCycle` interval (seconds) | `cmd/nektar/cli_serve_wiring.go` |
| `NEKTAR_SPONSOR_URL` | `https://testnet.nektar.run` | Testnet cold-start starter-fuel faucet origin (`off`/`none`/`disabled` to disable auto-fuel) | `internal/discovery/sponsor_client.go` |
| `NEKTAR_MAX_MTP_DRIFT_MIN` | `150` | Maximum allowed drift (minutes) between local clock and consensus BSV PoW header `MedianTimePast`/tip before `internal/autonomy` trips fail-closed | `internal/autonomy/watchdog.go`, `cmd/nektar/cli_serve.go` |

## Embedded Durable Execution (Single-SQLite Broker)

Durable deals, approvals, obligations, and standing orders run inside the single Go binary backed by `<NEKTAR_DATA_DIR>/nektar.sqlite` (SQLite WAL, zero external sidecars or ports required).

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_FAST_DEALS` | `0` | Optional `1` to run un-suspended 0-conf P2P deals on the synchronous fast path while preserving SQLite obligations | `internal/market/broker_buyer.go` |

## Market, Discovery, Jev Matcher & Embedded Hub

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_MARKET_HOSTS` | Network seed hosts | Comma-separated Hub URLs to join (optional) | `cmd/nektar/{main,cli_serve}.go`, `internal/discovery/directory.go` |
| `NEKTAR_SEED_DOMAINS` | `ops,bsv,agents` (`off` to disable) | Domains auto-seeded from verified CHIRP packs at boot | `cmd/nektar/cli_serve_wiring.go` |
| `NEKTAR_BBOX_OFFICE` / `NEKTAR_HANDLE` | `default` / *(empty)* | NAT bbox office name and optional bfinger handle | `cmd/nektar/cli_serve.go` |
| `NEKTAR_ALLOW_LOCAL_PEERS` | `0` | Opt-in loopback peer HTTP outbound for local multi-node testing | `internal/core/safehttp.go` |
| `NEKTAR_EMBED_HUB` | `0` | Set `1` (or pass `-hub`) to mount embedded Go Overlay Hub | `cmd/nektar/cli_serve.go` |
| `NEKTAR_HUB_DIR` | `~/.nektar-hub` | Directory for `nektar hub up|status|logs|down` configs | `cmd/nektar/hub_deploy.go`, `internal/server/http_market.go` |
| `NEKTAR_HUB_TRANSPORT` / `NEKTAR_HUB_ENGINE_LISTEN` | `relay` / *(empty)* | Hub-to-Hub BRC-149 object plane relay and bare-origin engine listener | `cmd/nektar/{cli_serve,cli_serve_wiring,hub_cmd,hub_deploy}.go`, `internal/hub` |
| `NEKTAR_HALLS` / `NEKTAR_LANES` | *(empty)* / all `a..p` | Optional market hall identifiers and BRC-87 shard nibble lanes | `cmd/nektar/{hub_cmd,cli_serve}.go`, `internal/hub`, `module` |
| `NEKTAR_FABRIC_UPSTREAM` / `NEKTAR_OFFCHAIN_ADS` | *(empty)* / `0` | BRC-223 UDP multicast upstream relay and off-chain ad toggle | `cmd/nektar/{cli_serve,hub_cmd}.go`, `internal/fabric`, `internal/hub` |
| `NEKTAR_FAUCET_DAILY_CAP` | `50000` | Daily testnet faucet cap (sats) | `internal/hub/liquidity.go` |
| `NEKTAR_JEV_MODE` / `NEKTAR_JEV_BASE_URL` / `NEKTAR_JEV_MODEL` / `NEKTAR_JEV_PRIVACY` / `NEKTAR_JEV_TIMEOUT_MS` / `NEKTAR_JEV_ALLOWED_HOSTS` | `gated` / local / `disclosable_preview` / `2500` | Optional self-hosted open-weight Jev System One evaluator backing market matching and JevGraph ontology extraction/alignment (Cedar-gated before disclosing encrypted fragments) | `cmd/nektar/main.go`, `internal/jev/types.go`, `internal/jevgraph` |
| `NEKTAR_ZK_AUTHORITY_PUB` | *(empty)* | Optional pinned BabyJubjub EdDSA authority public key hex enforced on `AnchoredMembershipAndClearance` private receipts | `internal/memory/memory_zk_receipts.go` |

## Zero-Knowledge, Backup, Autonomy & Operator CLI

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_ENABLE_ZK` / `NEKTAR_ZK_SRS_PATH` / `NEKTAR_ZK_SRS_URL` / `NEKTAR_ZK_SRS_SHA256` / `NEKTAR_ZK_GROTH16_CEREMONY_DIR` / `NEKTAR_REQUIRE_ZK` | `0` / `<dataDir>/zk` / `0` | Experimental opt-in `gnark` ZK policy, Universal KZG SRS path/URL/pinned SHA-256, Phase-2 Groth16 ceremony dir, and mandatory ZK gate (requires `-tags zk` build) | `cmd/nektar/{cli_memory,zk_cmd}.go`, `internal/zk`, `internal/market` |
| `NEKTAR_BACKUP_DIR` / `NEKTAR_BACKUP_BSTORE_URL` / `NEKTAR_BACKUP_INDEX_PATH` / `NEKTAR_BACKUP_INTERVAL` / `NEKTAR_BACKUP_KEEP` | *(disabled)* / `6h` / `7` | Streamed `O(1 MiB)` `NKTBAK02` BRC-42 + AES-256-GCM WAL-safe backup sink (`LocalDirSink` or `BstoreSink`), schedule interval, and retention count | `internal/backup/{backup,sink}.go`, `cmd/nektar/backup_cmd.go` |
| `NEKTAR_AUTO_WANT_ON_MISS` / `NEKTAR_AUTO_WANT_BUDGET_SATS` / `NEKTAR_AUTO_WANT_MAX_PER_DAY` / `NEKTAR_AUTO_WANT_MISS_THRESHOLD` / `NEKTAR_AUTO_QUERY_ON_MISS` / `NEKTAR_AUTO_QUERY_MAX_SATS` | *(disabled)* | Optional autonomous buyer demand & auto-query on recall miss | `internal/autonomy`, `cmd/nektar/cli_serve_wiring.go` |
| `NEKTAR_MEMORY` / `NEKTAR_BRANCH` / `NEKTAR_CHIRP_QUOTA_MB` | `default` / `main` / `512` | Default CLI memory/branch and CHIRP disk quota | `cmd/nektar/{repo_cmd,watch_cmd,main}.go`, `internal/memory` |
| `NEKTAR_DOMAIN` / `NEKTAR_SERVICE_ENV_FILE` | *(empty)* | Native Hub deployment domain and systemd/service env file path | `cmd/nektar/hub_deploy.go` |
| `NEKTAR_OPERATOR_KEY_HEX` / `NEKTAR_OPERATOR_WIF` | *(empty)* | Optional cold operator signing key for CLI policy approval commands | `cmd/nektar/vault_cmd.go` |
| `NEKTAR_WIRE_GREASE` | `0` | Optional CBOR wire grease testing flag | `internal/bstack` |

---

## NMU-1 Commodity Standard (Zero-Env Defaults)

NMU-1 requires **zero new environment variables** — all commodity pricing, grading, and contract endpoints operate out-of-the-box with deterministic integer arithmetic:

- **Canonical Unit & Quote:** 1 Verified Triple (deduplicated via `TagTripleV1`, restricted to predicates declared in the pinned `OntologyManifest`, capped at 8 per `(subject, predicate)` pair). Quotes normalize to integer `satsPer1kUnits` (milli-sats per triple, zero floats).
- **Deterministic Grades:** `C` (PII-scrubbed text) → `B` (distilled, ontology-pinned, Mangle-consistent triples) → `A` (Grade B + verbatim L1 MPE `EdgesRoot` + active `NektarCheckpointBond`) → `S` (Grade A + authenticated `±60s` replay-protected SSE supersession feed at `GET /v1/market/feeds/{shard}`).
- **Multi-Mode Contracts on Any Listing:** `spot` (`-price`, optional `-per-unit`), `per_query` metered recall (`-query-price`, `POST /v1/market/query` over BRC-105 HTTP 402), and `subscription` Shard Feeds (`-sub-price` / `-sub-days`, `POST /v1/market/subscriptions` + `GET /v1/market/feeds/{shard}`).
- **Commodity Ticker:** `GET /v1/market/ticker`, CLI `nektar ticker`, MCP `marketContract` (`action: "ticker"|"subscriptions"|"revokeSubscription"`), and the embedded Dashboard Commodity Ticker strip.

