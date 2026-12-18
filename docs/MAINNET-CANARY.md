# Nektar — Small-Sats Mainnet Canary Runbook

> **Honesty Rule:** Nektar proves inclusion, derivation, non-membership, and BSV anchoring via **cryptographic selective disclosure** (`gnark` is banned by `arch_test.go`). Proofs establish **recorded + unaltered + derivable from the locked Law Book** — never that an external axiom is objectively true in the real world.

This runbook takes a pure-Go Nektar Robot Judge node, 2-of-2 Spend Vault, optional headless `nektar-memory` companion, or LightBSV Overlay Hub from Testnet verification to a controlled **5,000–10,000 satoshi** live BSV Mainnet canary.

---

## 1. Custody Separation, `SpendGuard` & Operator Pinning

1. **Recommended: Non-Custodial BSV Desktop Signer (`--wallet client`):**
   ```bash
   nektar serve --wallet client
   ```
   Delegates signing over loopback to **BSV Desktop**, pinned to your workspace identity key (`wallet-mode.json`) and guarded by fail-closed `SpendGuard` caps.
2. **Pin an Off-Box Operator Pubkey on Mainnet:**
   ```bash
   export NEKTAR_OPERATOR_PUBKEY="02<66-hex-compressed-cold-pubkey>"
   ```
   When set, operator policy changes and SpendGuard updates must carry a valid signature from `NEKTAR_OPERATOR_PUBKEY`; the hot node cannot raise its own caps.
3. **Keep hot canary floats small:** Fund an embedded canary wallet with **5,000–10,000 sats** — enough for hundreds of 20-second `NektarAnchor` batches and 2-of-2 Spend Vault canaries. Standard local adjudication + 0-sat BRC-104 Sponsored Notarization on `https://overlay.nektar.run` requires **0 sats**.

---

## 2. Mainnet Pre-Flight Checks (`nektar doctor --mainnet --strict`)

```bash
export NEKTAR_NETWORK="main"
export NEKTAR_HEADERS_SOURCE="woc:main,arcade:https://arcade-v2-us-1.bsvblockchain.tech,arcade:https://arcade-eu-1.bsvblockchain.tech"
export NEKTAR_CHAIN_SPEC="woc:main"
export NEKTAR_SETTLE_SPEC="broadcaster:main"
export NEKTAR_MAX_FEE_SATS_PER_TX=2000
export NEKTAR_MAX_SPEND_SATS_PER_DAY=10000

nektar ops manifest verify -profile strict-readonly
nektar ops manifest verify -profile judge
nektar ops manifest verify -profile operator
nektar doctor --mainnet --strict
```

---

## 3. Bare-Origin LightBSV Hub Canary

```bash
nektar hub up --domain overlay.example.com --mainnet

curl -fsSL https://overlay.example.com/manifest.json
curl -fsSL https://overlay.example.com/readyz
nektar hub canary --hubs https://overlay.nektar.run,https://overlay2.nektar.run --probes 3 --json
```

Verify that `POST /v1/notarize/root` (0-sat BRC-104 Sponsored Notarization) and `/chirp/v1/uploads` (BRC-178 CHIRP object uploads) are live on upgraded Hubs.

---

## 4. Step-by-Step Mainnet Canary Sequence (5,000–10,000 sats)

### Step A — Boot Headless Daemon & Verify Wallet
```bash
nektar serve --listen 127.0.0.1:18420 --network main
nektar wallet address --qr
nektar wallet sync
```

### Step B — Law Book Commit → Adjudicate → Offline Verify
```bash
nektar assert -shard canary -atom 'agent_role("canary-1", "trader")' -atom 'tx_limit("sats", 1000)' -atom 'spend_request("canary-1", "sats", 500)' -anchor
nektar rule   -shard canary -rule 'can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).'
nektar adjudicate -shard canary -query 'can_spend("canary-1", "sats", 500)' -out canary.receipt.json
nektar verify -network main canary.receipt.json
```

### Step C — 2-of-2 Spend Vault (BRC-181 + BRC-326) & Offline Browser Verify
```bash
go run ./examples/vault-1000sat --network main
```
Open `https://nektar.run/verify` and drop the exported `.receipt.json` to confirm a `GREEN` offline single-engine `verifycore.wasm` verdict.

### Step D — Optional Companion `nektar-memory` + `git-remote-nektar` (CHIRP)
```bash
nektar-memory up
git remote add nektar nektar://overlay.nektar.run/canary-brain
git push nektar main
```
Confirm `curl -fsSL http://127.0.0.1:18422/v1/health` shows the live companion daemon, offline MIT iLang canon pin, and Spaces.

### Step E — Encrypted Backup & Kill-Switch Drill (`~/.nektar/main/KILL`)
```bash
nektar ops backup now --out ./backups --keep 14
nektar ops backup verify --dir ./backups

# Verify emergency kill-switch halts automated spending immediately:
touch ~/.nektar/main/KILL
# Clear sentinel when returning to normal operation:
rm -f ~/.nektar/main/KILL
```
