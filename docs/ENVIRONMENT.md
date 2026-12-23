# `NEKTAR_*` Environment Contract — Shared Agent Brain & Immune System

Every variable below is read directly by the single zero-CGO Go binary (`cmd/nektar`) or its embedded packages (`internal/*` / `nektar-core/*`). None are required for zero-env local boot (`nektar serve` / `nektar up` follow a running BSV Desktop wallet or default to `main`, `127.0.0.1:18420`, `~/.nektar/main`, the 3-tool Immune System `judge` MCP profile [9 tools unified with `nektar-memory`], and embedded BRC-100 wallet custody; pass `--testnet` for isolated Testnet on `:18430`).

> **Load-Bearing Safety Guards:** SpendGuard caps (`NEKTAR_MAX_FEE_SATS_PER_TX`, `NEKTAR_MAX_SPEND_SATS_PER_DAY`) are enforced fail-closed before every broadcast, and each profile directory is locked by its `NETWORK` sentinel (`~/.nektar/main` vs `~/.nektar/test`).

---

## Core Runtime & Custody

| Variable | Default | Purpose |
|---|---|---|
| `NEKTAR_NETWORK` | `main` *(or follows running BSV Wallet)* | Target BSV network (`main` \| `testnet` \| `regtest` \| `memory`) |
| `NEKTAR_DATA_DIR` / `NEKTAR_HOME` | `~/.nektar/main` (`~/.nektar/test` on `testnet`) | Persistent SQLite, BRC-100 `wallet/`, CHIRP objects, and auth tokens |
| `NEKTAR_EPHEMERAL` | `0` | Set `1` to run with in-memory SQLite (`:memory:`) |
| `NEKTAR_WALLET` | `embedded` | Custody mode: `embedded` (built-in SQLite BRC-100), `client` (BSV Desktop `:3321`), or `auto` |
| `NEKTAR_WALLET_WIRE_URL` | `http://127.0.0.1:3321` | Loopback BRC-100 wire URL for BSV Desktop / Metanet Desktop |
| `NEKTAR_WALLET_PROFILE` | `standard` | Wallet UTXO pool profile |
| `NEKTAR_KILL` | `0` | Emergency kill switch (`1`/`true`/`yes`); also triggered by `<dataDir>/KILL` or `~/.nektar/KILL` |
| `NEKTAR_ISOLATED_DAEMON` | `0` | Set `1` in tests to skip updating `~/.nektar/active-daemon.json` |
| `NEKTAR_UNATTENDED` | `0` | Disables interactive prompts in non-TTY / CI deployments |
| `NEKTAR_DENY_FILE` | *(empty)* | Optional path to legal/operator deny-list JSON |

## HTTP, Auth, MCP & Companion Memory

| Variable | Default | Purpose |
|---|---|---|
| `NEKTAR_HTTP_LISTEN` / `NEKTAR_HTTP_PORT` | `127.0.0.1:18420` (`:18430` on `testnet`) | Unified headless HTTP / MCP listen address or port |
| `NEKTAR_PUBLIC_URL` / `NEKTAR_PUBLIC_ENDPOINT` | *(empty)* | Public HTTPS base URL for verification links & Hub endpoints |
| `NEKTAR_VERIFY_BASE` | `<NEKTAR_PUBLIC_URL>/v1/verify` | Base URL embedded in `nektarr1.*` receipt verify footers |
| `NEKTAR_PUBLIC_VERIFY_RELAY` | *(empty)* | Optional public verify relay URL for loopback nodes (`off` to disable) |
| `NEKTAR_TRUST_PROXY` | `0` | Set `1` behind Caddy/Traefik/Ingress to trust `X-Forwarded-Proto`/`Host` |
| `NEKTAR_API_TOKEN` / `NEKTAR_HTTP_TOKEN` | *(auto-generated)* | Bearer token for `/mcp`, `/v1/tools/*`, and headless REST endpoints |
| `NEKTAR_OPERATOR_TOKEN` | *(auto-generated)* | Higher-privilege token for policies, clearances, device sync, and admin mutations |
| `NEKTAR_OPERATOR_PUBKEY` | *(empty)* | Pinned 33-byte compressed cold pubkey required to sign operator policy approvals |
| `NEKTAR_JUDGE_TOKEN` / `NEKTAR_DOCK_TOKEN` / `NEKTAR_DOCK_CLIENT_TOKEN` | *(empty)* | Optional scoped caller / dock bearer tokens |
| `NEKTAR_ALLOWED_AGENT_PUBKEYS` | *(empty)* | Comma-separated compressed secp256k1 pubkeys allowed for agent gate/auth |
| `NEKTAR_AGENT_IDENTITY` / `NEKTAR_CREDENTIAL` / `NEKTAR_CLIENT` | *(empty)* | Agent credential file / client identifier for `nektar gate` |
| `NEKTAR_CONTAINER` | `0` (`1` in Dockerfile) | Forces non-loopback bind and auto-generated mode-0600 auth tokens |
| `NEKTAR_INSECURE_LOOPBACK` | `0` | Test/dev-only loopback bypass (never active on `main`, behind proxies, or in containers) |
| `NEKTAR_TOOL_PROFILE` | `judge` | Exposed Immune System MCP `tools/list` surface (`judge` [3 tools, default] \| `strict-readonly` \| `operator`) |
| `NEKTAR_TOOL_PRICES` / `NEKTAR_PRICES` | *(empty)* | Optional BRC-105 HTTP 402 prices per tool |
| `NEKTAR_VERDICT_PRICE_SATS` | `0` | Optional BRC-105 HTTP 402 price (sats) for metered `POST /v1/adjudicate` |
| `NEKTAR_CHECKOUT_HMAC_SECRET` | *(empty)* | Optional HMAC secret for enterprise fiat checkout webhooks in Formal Store |
| `NEKTAR_MCP_NO_AUTOSTART` | `0` | Set `1` to prevent `nektar mcp` from auto-spawning a shared background daemon |
| `NEKTAR_MEMORY_URL` / `NEKTAR_MEMORY_TOKEN` / `NEKTAR_NO_MEMORY` / `NEKTAR_NO_COMPANION` | `http://127.0.0.1:18422` / *(auto)* / `0` | Companion `nektar-memory` daemon URL, bearer token, or `1` to skip companion auto-start |
| `NEKTAR_SERVER_URL` | *(auto-detected)* | Explicit Nektar HTTP daemon URL override for CLI commands |
| `NEKTAR_MODEL_PROVIDER` / `NEKTAR_MODEL_RELEASE` / `NEKTAR_MODEL_ID` | `nektar` / `0.1.0` | Declared model identity attached to receipts (declared, not zkML-proven) |

## Chain, PoW Headers, SpendGuard & Sponsored Notarization

| Variable | Default | Purpose |
|---|---|---|
| `NEKTAR_HEADERS_SOURCE` / `NEKTAR_HEADER_SOURCES` | Auto (`woc:test` on testnet; dual-witness on `main`) | Witnessed PoW header sources (`>=2` distinct non-circular sources required on `main`) |
| `NEKTAR_CHAIN_SPEC` | Auto (`woc:test` / `woc:main`) | Chain query endpoint spec |
| `NEKTAR_SETTLE_SPEC` | Auto (`broadcaster:testnet` / `broadcaster:main`) | Transaction broadcast/settlement endpoint spec |
| `NEKTAR_SETTLE_DEPTH` | Auto (`2` testnet / `6` main) | Required block confirmation depth for value-final settlement |
| `NEKTAR_FEE_RATE_SAT_KB` | Default fee rate | Transaction fee rate override in sats/KB |
| `NEKTAR_MAX_FEE_SATS_PER_TX` / `NEKTAR_MAX_FEE_PER_TX` | `10000` | SpendGuard per-transaction max fee cap (sats) |
| `NEKTAR_MAX_SPEND_SATS_PER_DAY` / `NEKTAR_MAX_SPEND_SATS_DAY` / `NEKTAR_MAX_SPEND_PER_DAY` | `100000` | SpendGuard rolling 24h max spend cap (sats) |
| `NEKTAR_ZERO_CONF_MAX_SATS` / `NEKTAR_ZERO_CONF_AGG_SATS` | SpendGuard defaults | Per-tx and aggregate 0-conf acceptance ceilings (sats) |
| `NEKTAR_MIN_BROADCAST_INTERVAL_MS` | `0` | Minimum milliseconds between broadcasts |
| `NEKTAR_ARCADE_KEY` / `NEKTAR_WOC_KEY` / `NEKTAR_RPC_USER` / `NEKTAR_RPC_PASS` | *(empty)* | Optional API/RPC credentials for broadcaster, WoC, or regtest node |
| `NEKTAR_ANCHOR_CADENCE_SEC` | `20` | Debounced dirty-Space batch timestamping interval (seconds) |
| `NEKTAR_SPONSOR_URL` | `https://testnet.nektar.run` | Testnet cold-start starter-fuel faucet origin (`off` to disable) |
| `NEKTAR_SPONSOR_NOTARIZE_URL` / `NEKTAR_SPONSOR_RELAYS` | `https://overlay.nektar.run` (`overlay2.nektar.run` failover) | 0-sat BRC-104 Sponsored Notarization Hub origin (or comma-separated failover Hub URLs) receiving 32-byte Merkle roots (`off` or `NEKTAR_OFFLINE=1` to disable) |
| `NEKTAR_OFFLINE` | `0` | Disables background Hub timestamping and sponsor relays for strict local-only daemon operation (`1` / `true`, or persisted by `nektar up --offline`) |
| `NEKTAR_KILL_SWITCH` / `NEKTAR_KILL` | `0` | Immediate emergency spend & broadcast halt (`1` / `true`; complements live `<dataDir>/KILL` file check) |
| `NEKTAR_REQUIRE_JUDGE_GATE` / `NEKTAR_NO_BASELINE_SHIELD` | `1` (paired autostart) / `0` | Enforces fail-closed `:18420` Immune-System policy gating in `nektar-memory` and seeds baseline `Public`-zone governance bans on startup |
| `NEKTAR_TRUSTED_PROXIES` / `NEKTAR_ALLOWED_ORIGINS` | *(loopback only)* | Trusted reverse-proxy CIDRs and explicit loopback CORS origin allowlist |
| `NEKTAR_PAYEE_KEY` / `NEKTAR_PAYEE_KEY_FILE` | *(node identity)* | Optional separate payee public/private key configuration for BRC-105 Live Oracle settlements |
| `NEKTAR_SPONSOR_ENABLED` / `NEKTAR_SPONSOR_POW_BITS` / `NEKTAR_SPONSOR_HOURLY_CAP_SATS` / `NEKTAR_SPONSOR_DAILY_CAP_SATS` / `NEKTAR_SPONSOR_RESERVE_FLOOR_SATS` | `0` / Hub defaults | Hub-side BRC-104 Sponsored Notarization toggle, anti-spam PoW bits, hourly/daily spend caps, and reserve alert floor |
| `NEKTAR_MAX_MTP_DRIFT_MIN` | `150` | Maximum allowed drift (minutes) between local clock and consensus BSV PoW header `MedianTimePast` |

## Discovery, LightBSV Hub & Fabric

| Variable | Default | Purpose |
|---|---|---|
| `NEKTAR_MARKET_HOSTS` | Network seed hosts | Comma-separated Hub URLs to join (optional) |
| `NEKTAR_OVERLAY_ORIGIN` | *(auto)* | Bare-origin HTTPS URL for co-hosted LightBSV Overlay Hub |
| `NEKTAR_BBOX_OFFICE` / `NEKTAR_HANDLE` | `default` / *(empty)* | NAT bbox office name and optional bfinger handle |
| `NEKTAR_EMBED_HUB` / `NEKTAR_HUB_DIR` / `NEKTAR_HUB_PORT` | `0` / `~/.nektar-hub` / `18421` | Embedded Go Overlay Hub mount, config directory, and listen port |
| `NEKTAR_HUB_TRANSPORT` / `NEKTAR_HUB_ENGINE_LISTEN` / `NEKTAR_LISTEN` | `relay` / *(empty)* | Hub-to-Hub BRC-149 object plane relay and bare-origin engine listener |
| `NEKTAR_HALLS` / `NEKTAR_LANES` | *(empty)* / all `a..p` | Optional Hub hall identifiers and BRC-87 shard nibble lanes |
| `NEKTAR_HUB_BRC223_UDP` / `NEKTAR_HUB_BRC223_PUBLISH` / `NEKTAR_FABRIC_*` | *(empty)* | Optional BRC-223 UDP multicast / Fabric ingress, advertise, distribute, allow-CIDR, and upstream settings |
| `NEKTAR_BSTORE_PROVIDER_CONFIG` / `NEKTAR_BSTORE_UPLOAD_POW_BITS` | *(empty)* / `0` | Optional BStore provider configuration and upload PoW gate |
| `NEKTAR_FAUCET_DAILY_CAP` | `50000` | Daily testnet faucet cap (sats) |

## Backup, Upgrade & Operator CLI

| Variable | Default | Purpose |
|---|---|---|
| `NEKTAR_BACKUP_DIR` / `NEKTAR_BACKUP_BSTORE_URL` / `NEKTAR_BACKUP_INDEX_PATH` / `NEKTAR_BACKUP_INTERVAL` / `NEKTAR_BACKUP_KEEP` / `NEKTAR_BACKUP_PASSPHRASE` | *(disabled)* / `6h` / `7` | Streamed `O(1 MiB)` `NKTBAK02` BRC-42 + AES-256-GCM WAL-safe backup sink, schedule, retention, and bare-metal passphrase |
| `NEKTAR_DOMAIN` / `NEKTAR_SERVICE_ENV_FILE` | *(empty)* | Native Hub deployment domain and systemd/service env file path |
| `NEKTAR_UPGRADE_API_URL` / `NEKTAR_ALLOW_TEST_RELEASE_KEY` | GitHub Releases / `0` | Release check endpoint override and test-only signature key override |
