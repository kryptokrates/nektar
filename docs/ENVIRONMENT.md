# `NEKTAR_*` Environment Contract — v0.2 Pure-Go

Every variable below is read directly by the single zero-CGO Go binary (`cmd/nektar`) or its embedded packages (`internal/*`). None are required for zero-env local boot (`nektar serve` / `nektar up` follow a running BSV Desktop wallet or default to `main`, `127.0.0.1:18420`, `~/.nektar/main`, the 5-tool `memory` MCP profile, and embedded BRC-100 wallet custody; pass `--testnet` for isolated Testnet on `:18430`, or `--enable-market` for opt-in manual Capsule trading & Hub discovery).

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
| `NEKTAR_KILL` | `0` | Emergency kill switch (`1`/`true`/`yes`); also triggered by `<dataDir>/KILL` or global `~/.nektar/KILL` | `cmd/nektar/main.go` |
| `NEKTAR_ISOLATED_DAEMON` | `0` | Set `1` in tests to skip updating `~/.nektar/active-daemon.json` | `internal/server/mcp_bridge.go` |

## HTTP, Auth & MCP

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_HTTP_PORT` | `18420` (`18430` on `testnet`) | Unified HTTP / MCP / Dashboard / Hub listen port | `cmd/nektar/{main,cli_serve,dock_hook,hub_deploy}.go` |
| `NEKTAR_PUBLIC_URL` | *(empty)* | Public HTTPS base URL for direct trades & verification links (empty = NAT bbox relay) | `cmd/nektar/{main,cli_serve,hub_deploy}.go` |
| `NEKTAR_VERIFY_BASE` | `<NEKTAR_PUBLIC_URL>/v1/verify` | Base URL embedded in `nektarr1.*` receipt verify footers | `cmd/nektar/main.go` |
| `NEKTAR_PUBLIC_VERIFY_RELAY` | *(empty)* | Optional public verify relay URL for loopback nodes (`off` to disable) | `cmd/nektar/main.go` |
| `NEKTAR_TRUST_PROXY` | `0` | Set `1` behind Caddy/Traefik/Ingress to trust `X-Forwarded-Proto`/`Host` | `cmd/nektar/hub_deploy.go`, `internal/server/{http,security_helpers}.go` |
| `NEKTAR_HTTP_TOKEN` / `NEKTAR_API_TOKEN` | *(auto-generated on container/non-loopback)* | Bearer token for `/mcp`, `/v1/tools/*`, and Dashboard | `cmd/nektar/{cli_serve,dock_hook,hub_deploy}.go`, `internal/server/oauth.go` |
| `NEKTAR_OPERATOR_TOKEN` | *(auto-generated on container/non-loopback)* | Higher-privilege token for policies, approvals, pairing codes, host joins, and repo admin mutations | `cmd/nektar/{cli_serve,cli_ops,hub_deploy,repo_cmd,wallet_cmd}.go` |
| `NEKTAR_OPERATOR_PUBKEY` | *(empty)* | Pinned 33-byte compressed cold pubkey required to sign operator policy approvals | `cmd/nektar/main.go`, `internal/market/policy.go` |
| `NEKTAR_CONTAINER` | `0` (`1` in Dockerfile) | Forces non-loopback bind and auto-generated mode-0600 auth tokens | `internal/server/auth_tokens.go` |
| `NEKTAR_ENABLE_MARKET` | `0` (opt-in) | Set `1` (or pass `--enable-market`) to enable manual Capsule Market, Hub discovery & 8-tool `agent` MCP profile | `cmd/nektar/{main,cli_serve,cli_up,cli_mcp}.go` |
| `NEKTAR_TOOL_PROFILE` | `memory` (`agent` when `NEKTAR_ENABLE_MARKET=1`) | Exposed MCP `tools/list` surface (`memory` [5 tools, default] \| `agent` [8 tools] \| `operator` [9/10 tools]) | `cmd/nektar/{main,cli_serve,cli_mcp}.go`, `internal/server/tools_registry.go` |
| `NEKTAR_TOOL_PRICES` | *(empty)* | Optional BRC-105 HTTP 402 prices per tool (`recall=5,remember=10`) | `cmd/nektar/cli_serve.go`, `internal/server/security_helpers.go` |
| `NEKTAR_MCP_NO_AUTOSTART` | `0` | Set `1` to prevent `nektar mcp` from auto-spawning a shared background daemon | `cmd/nektar/cli_mcp.go` |
| `NEKTAR_MODEL_PROVIDER` / `NEKTAR_MODEL_RELEASE` / `NEKTAR_MODEL_ID` | `nektar` / `0.2.0` | Declared model identity attached to receipts (declared, not zkML-proven) | `cmd/nektar/main.go` |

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
| `NEKTAR_ANCHOR_CADENCE_SEC` | `20` | Standalone debounced dirty-shard batch anchor interval (seconds) | `cmd/nektar/cli_serve_wiring.go` |
| `NEKTAR_SPONSOR_URL` | `https://testnet.nektar.run` | Testnet cold-start starter-fuel faucet origin (`off`/`none`/`disabled` to disable auto-fuel) | `internal/discovery/sponsor_client.go` |
| `NEKTAR_SPONSOR_NOTARIZE_URL` | `https://overlay.nektar.run` (`https://testnet.nektar.run` on `testnet`) | 0-sat BRC-104 Sponsored Notarization Hub origin receiving 32-byte `spaceMerkleRoot` digests (`off` to disable) | `internal/discovery/notarize_client.go` |
| `NEKTAR_MAX_MTP_DRIFT_MIN` | `150` | Maximum allowed drift (minutes) between local clock and consensus BSV PoW header `MedianTimePast`/tip before `internal/autonomy` trips fail-closed | `internal/autonomy/watchdog.go`, `cmd/nektar/cli_serve.go` |

## Embedded Durable Execution (Single-SQLite Broker)

Durable deals, approvals, and obligations run inside the single Go binary backed by `<NEKTAR_DATA_DIR>/nektar.sqlite` (SQLite WAL, zero external sidecars or ports required) when `--enable-market` is active.

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_FAST_DEALS` | `0` | Optional `1` to run un-suspended 0-conf P2P deals on the synchronous fast path while preserving SQLite obligations | `internal/market/broker_buyer.go` |

## Opt-In Capsule Market, Discovery & Embedded LightBSV Hub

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

## Backup & Operator CLI

| Variable | Default | Purpose | Readers |
|---|---|---|---|
| `NEKTAR_BACKUP_DIR` / `NEKTAR_BACKUP_BSTORE_URL` / `NEKTAR_BACKUP_INDEX_PATH` / `NEKTAR_BACKUP_INTERVAL` / `NEKTAR_BACKUP_KEEP` | *(disabled)* / `6h` / `7` | Streamed `O(1 MiB)` `NKTBAK02` BRC-42 + AES-256-GCM WAL-safe backup sink (`LocalDirSink` or `BstoreSink`), schedule interval, and retention count | `internal/backup/{backup,sink}.go`, `cmd/nektar/backup_cmd.go` |
| `NEKTAR_MEMORY` / `NEKTAR_BRANCH` / `NEKTAR_CHIRP_QUOTA_MB` | `default` / `main` / `512` | Default CLI memory/branch and CHIRP disk quota | `cmd/nektar/{repo_cmd,main}.go`, `internal/memory` |
| `NEKTAR_DOMAIN` / `NEKTAR_SERVICE_ENV_FILE` | *(empty)* | Native Hub deployment domain and systemd/service env file path | `cmd/nektar/hub_deploy.go` |
| `NEKTAR_OPERATOR_KEY_HEX` / `NEKTAR_OPERATOR_WIF` | *(empty)* | Optional cold operator signing key for CLI policy approval commands | `cmd/nektar/cli_market.go` |
| `NEKTAR_WIRE_GREASE` | `0` | Optional CBOR wire grease testing flag | `internal/bstack` |
