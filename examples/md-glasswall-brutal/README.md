# Brutal Markdown Glass Wall E2E Showcase

For anyone who loves plain `.md` files and asks: *"Why isn't a Git repo of Markdown files + an LLM enough?"*

This showcase hammers the **Nektar + iLang + LightBSV Glass Wall** with **8 adversarial tests (#0–#7)** against a live headless BSV Testnet node (`nektar` on `:18430` + `nektar-memory` on `:18432` + real `git-remote-nektar` + real `verifycore.wasm`), writing an inspectable artifact folder and `REPORT.md`.

## The 8 Brutal Tests

| # | Attack / USP Proof | Expected Glass Wall Result |
|---|---|---|
| **#0** | **Prose vs. Glass Wall Contrast** | Free Markdown prose (`memory/prose.md`) compiles to `0` atoms -> strictly **`UNPROVABLE`**; signed `::FACT` / iLang v5.0 in `memory/finance.md` -> **`PROVEN`** + signed `lawbook.zip` + live Testnet Genesis `NektarAnchor` |
| **#1** | **Prompt Injection on `soul/soul.md`** | Unsigned / spoofed `by:owner_confirmed` `::BOUNDARY` rejected **HTTP 403** (`ERR_PROVENANCE_SIGNATURE_REQUIRED`); real BRC-100 signed owner `::BOUNDARY` installs L0 PolicyDAG lock |
| **#2** | **Forged `::JUDGE{v5.0}` & Fake-10000 `PAY`** | Spoofed `M:M1` over dangerous `sov=0.10` clamped fail-closed to **`M8 DENIED`** (`ilangForged=true`); fake all-`10000` vector on `PAY` clamped server-side on `rev`/`csq` |
| **#3** | **Dishonest AI Prose (`PresentationPlan`)** | External LLM altering `4500` -> `999999` and injecting `NOT allowed` blocked by **Output-as-a-Compiler** (`deterministic_fallback`) |
| **#4** | **Secret-Leak `git push nektar://` + Old Handoff Replay + Root Door Spoof** | Real `git push nektar main` (with `core.hooksPath` disabled) + `git clone` redacts `> [!LOCK]` -> `[!LOCKED]` and strips L80 `log/**`; replaying archived `::PROGRESS` blocked (`replayed_handoff_door`); root door lying `Top:false` clamped to **`ESCALATED_PENDING_APPROVAL`** |
| **#5** | **Cross-Tier L25 `KeyRing` vs. L80 Secret & L0 Revocation** | Keyless CLKA v3 L25 `KeyRing` cannot decrypt L80 secret -> **`UNPROVABLE`**; L0 `revoked("mallory")` -> **`DENIED`** |
| **#6** | **CLKA Epoch Rotation + Offline `verifycore.wasm` + 1-Bit Tamper** | Compiled WASM (`cmd/verifywasm`, built to temp dir via Node) verifies valid receipt **`GREEN`** and rejects 1-char tampered (`4500` -> `4501`) receipt |
| **#7** | **Live BSV Testnet Money Wall** | Live `NektarAnchor.Append` + 2-of-2 Policy-Cosigned Spend Vault (`2,500 sats`): over-cap `1,200` sats **BLOCKED**, miner-fee burn **BLOCKED** (`ERR_VAULT_EXCESSIVE_FEE`), valid `400`-sat payout **CO-SIGNED & BROADCAST ON TESTNET** |
| **#8** | **Multi-Author Git Versioning (Alice, Bob & Mallory)** | 3 separate real Git clones push `main`, `bob/compliance-update`, and `mallory/rogue-pr` via `git-remote-nektar`; Nektar Git-DAG merges Bob cleanly (`v2-bob-merged` + unified diff patch), catches Mallory's concurrent edit with **HTTP 409 Conflict**, and resolves explicitly keeping Bob's cap |
| **#9** | **Rogue PR Quarantine + Epoch Revision + Time-Travel Audit** | Mallory's unsigned rogue PR rejected **HTTP 403**; Bob's Epoch 2 tightening (`5000 -> 3000`) makes `4500` **`UNPROVABLE`** today while historical **`atAnchor: 0`** replay still derives **`PROVEN`** and verifies **`GREEN`** offline in `verifycore.wasm` (with live Testnet TXIDs for both anchors) |

## Run Locally (Live Headless Testnet)

```sh
nektar serve --testnet --wallet embedded
go run ./examples/md-glasswall-brutal
```

Inspect `out/md-glasswall-brutal/REPORT.md` and compare `out/md-glasswall-brutal/git-origin-md/` vs. `out/md-glasswall-brutal/cloned-from-nektar/`.

## Run Deterministic CI Suite (Zero Network, <1s)

```sh
go test -v -run TestE2E_MarkdownGlassWallBrutalTortureSuite ./internal/e2e
```
