# Nektar v0.2 — Small-Sats Mainnet Canary Runbook

> **Honesty Rule:** Nektar proofs establish **recorded + unaltered + derivable by block time** — never that a memory's content is true, and model identity is *declared*, not zkML-proven.

This runbook takes a Pure-Go Nektar node or LightBSV Overlay Hub from Testnet verification to a controlled **5,000–10,000 satoshi** live BSV Mainnet canary with strict fail-closed custody, multi-witness PoW header validation, and embedded single-SQLite WAL durable outbox execution (`nektar.sqlite`, zero sidecars).

---

## 1. Non-Custodial / Hot-Float Separation & SpendGuard

Never keep large treasury funds in an unattended hot wallet.

1. **Recommended: Non-Custodial BSV Desktop Signer (`--wallet client`):**
   ```bash
   nektar serve --wallet client
   ```
   Delegates signing over loopback `http://127.0.0.1:3321` to **BSV Desktop**, pinned to your workspace identity key (`wallet-mode.json`) and guarded by fail-closed `SpendGuard` caps.

2. **Pin an Off-Box Operator Pubkey (optional for headless servers):**
   ```bash
   export NEKTAR_OPERATOR_PUBKEY="02<66-hex-compressed-cold-pubkey>"
   ```
   When set, operator spending policy approvals must carry a valid signature from `NEKTAR_OPERATOR_PUBKEY`; the hot node key cannot raise its own spend caps.

3. **Keep hot canary floats small:** When using `embedded` wallet custody on a headless server, fund the canary wallet with **5,000–10,000 sats** (`~$0.002–$0.005`) — enough for hundreds of 20-second Merkle batch anchors and several `DisclosureSale` canary trades, with negligible blast radius.

---

## 2. Mainnet Pre-Flight Checks (`nektar doctor --mainnet --strict`)

Verify your PoW header witness quorum, settlement broadcaster, and conservative `SpendGuard` caps before funding a canary node:

```bash
export NEKTAR_NETWORK="main"

# >= 2 distinct-origin, non-circular PoW header witnesses
# Default 2-of-3 live Mainnet quorum: WhatsOnChain + official US & EU BSV Association Arcade Chaintracks v2
export NEKTAR_HEADERS_SOURCE="woc:main,arcade:https://arcade-v2-us-1.bsvblockchain.tech,arcade:https://arcade-eu-1.bsvblockchain.tech"
export NEKTAR_CHAIN_SPEC="woc:main"
export NEKTAR_SETTLE_SPEC="broadcaster:main"

# Conservative canary SpendGuard caps
export NEKTAR_MAX_FEE_SATS_PER_TX=2000
export NEKTAR_MAX_SPEND_SATS_PER_DAY=10000
```

Run the strict Mainnet pre-flight check:

```bash
nektar doctor --mainnet --strict
# Expected exit 0 (verdict=green):
#   [PASS] spv_header_sync, arc_broadcaster, spend_guard, sqlite_wal, secret_file_acls
```

---

## 3. Single-SQLite Durable Deals & Outbox (`nektar.sqlite`)

When opt-in market mode (`--enable-market`) is active, deals, approvals, payment claims, and `deliver_purchase` obligations persist inside `<NEKTAR_DATA_DIR>/nektar.sqlite` (SQLite WAL, split single-writer / multi-reader pools) with crash-safe recovery on restart and zero external sidecar processes.

---

## 4. Bare-Origin LightBSV Hub Canary (Optional)

To deploy a Mainnet LightBSV Overlay Hub with BRC-105 termsroute fee enforcement and BRC-104 Sponsored Notarization (`POST /v1/notarize/root`):

```bash
nektar hub up \
  --domain overlay.example.com \
  --mainnet
```

Verify the root BRC-180 manifest and readiness probe:

```bash
curl -fsSL https://overlay.example.com/manifest.json
curl -fsSL https://overlay.example.com/readyz
```

---

## 5. Step-by-Step Mainnet Canary Sequence (5,000–10,000 sats)

### Step A — Boot & Fund

```bash
nektar serve --listen 127.0.0.1:18420 --network main

nektar wallet address --qr   # send 5,000–10,000 real BSV sats (or top up via `nektar wallet fund --from-desktop --sats 10000`)
nektar wallet sync           # verify confirmed balance & UTXOs
nektar doctor --mainnet --strict
```

### Step B — Anchor, Export `.receipt.json` & Verify Offline (1 Real Block)

```bash
nektar remember -memory canary -anchor 'Mainnet canary record #1: verified BSV anchor.'
```

Wait for **1 mined Mainnet block** (~10 minutes), then export and verify a standalone offline proof bundle:

```bash
nektar wallet sync
nektar prove "Mainnet canary record #1" -memory canary -o canary.receipt.json
nektar verify -network main canary.receipt.json --json
# Confirm ok == true, verdict == "green", and spvVerified == true.
```

### Step C — Optional Small-Sats `.nkt` Memory Pack Trade (`--enable-market`)

On **Node B (Seller)** running `nektar serve --enable-market`:

```bash
nektar market policy approve --preset seller
nektar market sell -memory canary -domains canary -price 50 -text "Mainnet canary verified runbook"
```

On **Node A (Buyer)** funded with 5,000 sats running `nektar serve --enable-market`:

```bash
nektar market policy approve --preset buyer
nektar market buy -domains canary -max 100 "Mainnet canary verified runbook"
```

Verify settlement:
1. Buyer `nektar recall "Mainnet canary" -spv` returns the verified record.
2. Payment txid appears on independent block explorers (`whatsonchain.com/tx/<txid>`).

### Step D — Emergency Kill-Switch, Backup & Sweep Drill

Always rehearse emergency controls while the balance is small:

```bash
# 1. Engage operator kill switch (immediately blocks all automated spends)
touch ~/.nektar/main/KILL   # (or global ~/.nektar/KILL, or POST /v1/automation/kill)

# 2. Verify encrypted NKTBAK02 WAL-safe backup
nektar ops backup now --out ./backups
nektar ops backup verify --dir ./backups

# 3. Sweep hot embedded wallet back to cold storage (or --to-desktop)
rm -f ~/.nektar/main/KILL
nektar wallet sweep --to <cold-bsv-address>
```

---

## 6. Go / No-Go Mainnet Checklist

- [ ] `go vet ./...` and `go test -race -count=1 ./...` all packages green
- [ ] `nektar doctor --mainnet --strict` exits `0` with `>= 2` distinct-origin PoW witnesses at live Mainnet tip
- [ ] `NETWORK` directory sentinel active in `~/.nektar/main/NETWORK`
- [ ] `SpendGuard` caps conservative (`NEKTAR_MAX_FEE_SATS_PER_TX <= 2000`, `NEKTAR_MAX_SPEND_SATS_PER_DAY <= 10000`)
- [ ] `nektar ops backup now` and `nektar ops backup verify` green
- [ ] Canary anchor mined & `nektar verify -network main canary.receipt.json` green
- [ ] Kill-switch & wallet sweep drill verified end-to-end
