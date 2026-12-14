# Operations Guide — Nektar v0.6.0 (Pure-Go)

> **Honesty Rule:** Proofs establish **recorded, unaltered, and derivable from the locked Law Book** — never that an external axiom is objectively true in the real world. Selective disclosure only (`gnark` is banned by `arch_test.go`).

---

## 1. Prerequisites & Build (Zero CGO, Single Binary)

- **Go 1.27+** (zero CGO required — pure-Go SQLite via `modernc.org/sqlite`)
- **Node.js 24+** *(only when rebuilding the unified 5-tab Svelte 5 Console under `ui/` or running `verifycore.wasm` checks)*

```sh
# Build native static binary
CGO_ENABLED=0 go build -o nektar ./cmd/nektar

# Static cross-compile (Linux / Windows)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o nektar ./cmd/nektar
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o nektar.exe ./cmd/nektar

# Rebuild the single unified 5-tab Svelte 5 Console (Rules · Check · History · Verify · Brain)
cd ui && npm install && npm run check && npm test && npm run build
# Sync ui/dist/ -> internal/server/ui_dist/ before rebuilding Go
```

---

## 2. Running & Operating a Node

`nektar serve` and `nektar up` start the Robot Judge daemon on BSV Mainnet (`127.0.0.1:18420`, `~/.nektar/main`; pass `--testnet` for `:18430`, `~/.nektar/test`, or `--network memory` for 100% offline testing):
- Exposes the **5-tool `"judge"` MCP profile** (`assert_fact`, `commit_rule`, `adjudicate`, `verify`, `ledger`), BRC-179 capability-pinned REST API, and the **single unified 5-tab Svelte 5 Console** (`Rules · Check · History · Verify · Brain`).
- Optional headless **`nektar-memory`** companion (`:18422` Mainnet / `:18432` Testnet) plugs automatically into the unified `Brain` tab over same-origin loopback proxy (`/v1/companion/memory/*`) with zero duplicate UI.
- Attended BRC-181 `ESCALATE` holds are enabled by default in `nektar serve`; set `NEKTAR_UNATTENDED=1` on headless servers to force `ESCALATE` strictly to `REJECT`.

```sh
nektar serve                   # Foreground Robot Judge daemon (:18420)
nektar up --install-service    # Background daemon + OS login autostart
nektar down                    # Graceful shutdown
```

### Custody & Funding Operations

- **Embedded BRC-100 SQLite wallet (default):** Stored inside `<dataDir>/wallet/wallet.sqlite`. Raw private keys never leave `nektar-core/wallet`.
- **BSV Desktop custody (`--wallet client`):** Delegates signing over loopback, verified against `GetNetwork == cfg.Network` and guarded by `SpendGuard`.
- **Common wallet commands:**
  ```sh
  nektar wallet status
  nektar wallet address --qr
  nektar wallet fund --from-desktop --sats 10000
  nektar wallet sync
  nektar wallet sweep --to <cold-bsv-address>
  ```

### Health, Metrics & Self-Diagnosis

```sh
nektar status --json
nektar ops manifest verify -profile judge
nektar doctor --mainnet --strict
```

HTTP observability & verification endpoints (`:18420` Mainnet / `:18430` Testnet):
- `GET /.well-known/nektar` — BRC-179 build-pinned capability manifest
- `GET /v1/health`, `GET /healthz`, `GET /readyz` — Liveness & readiness probes (returns `503` on live networks if SPV headers are unsynced or stale > 2h)
- `GET /v1/metrics` (and Bearer-guarded `/metrics`) — Prometheus metrics matching `ops/alerts.yml` (including `nektar_brc181_uncertain_reservations`)
- `POST /v1/verify/bundle`, `POST /v1/verify/lawbook`, `GET /verify` — Standalone offline `.receipt.json` & signed Law Book `.zip` verification

---

## 3. Mainnet Go / No-Go Checklist

| Gate | Command / Check | Pass Criterion |
|---|---|---|
| **Vet, Arch, Drift & Tests** | `GOWORK=off go vet ./... && go test -v . && go test -race ./...` | All packages, frozen WASM import graph, and zero-drift checks pass |
| **BRC-179 Capability Pins** | `nektar ops manifest verify -profile strict-readonly\|judge\|operator` | All 3 build-pinned digests verified |
| **Mainnet Pre-Flight** | `nektar doctor --mainnet --strict` | `>= 2` PoW header witnesses, ARC broadcasters, `SpendGuard`, and `NEKTAR_OPERATOR_PUBKEY` green |
| **WASM Verifier & CSP** | `node site/verify/size-budget.mjs site/verify/verifycore.wasm` + `verify.check.mjs` | `< 5.50 MiB` Brotli, `sample.receipt.json` green, 1-char tamper rejected, Caddy CSP includes `'wasm-unsafe-eval'` |
| **Canary & Vaults** | Complete [MAINNET-CANARY.md](MAINNET-CANARY.md) | Anchored verdict + 2-of-2 Spend Vault + 0-sat Sponsored Notarization verified |
| **Backup & Kill-Switch** | `nektar ops backup now && nektar ops backup verify` + `~/.nektar/KILL` | Encrypted `NKTBAK02` snapshot verifies and kill switch halts spending immediately |

---

## 4. Emergency Controls & Backup / Recovery

```sh
# Emergency kill switch (honored immediately on boot and runtime):
touch ~/.nektar/KILL          # global stop (Testnet + Mainnet)
touch ~/.nektar/main/KILL     # Mainnet-only stop

# Streamed WAL-safe encrypted backups (NKTBAK02):
nektar ops backup now --out ./backups --keep 14
nektar ops backup verify --dir ./backups
```

---

## 5. Overlay Hub Operations

For multi-Hub LightBSV deployment (`overlay.nektar.run` + `overlay2.nektar.run`), see [experimental/RUNBOOK-MULTI-HUB.md](experimental/RUNBOOK-MULTI-HUB.md), [experimental/rfcs/RFC-007-glass-wall-ilang-lightbsv-interop.md](experimental/rfcs/RFC-007-glass-wall-ilang-lightbsv-interop.md), and [MAINNET-CANARY.md](MAINNET-CANARY.md).
