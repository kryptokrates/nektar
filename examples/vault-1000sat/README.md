# 60-Second 1,000-Sat Gate 2 Spend Vault Demo

See a non-custodial 2-of-2 BSV Spend Vault (`OP_2 <AgentPub> <JudgePub> OP_2 OP_CHECKMULTISIG`) enforce **both** a signed BRC-181 Spend Policy and Google Mangle Robot Judge rules, emit BRC-326 structured failure envelopes, exercise attended BRC-181 `ESCALATE` Check-1 re-entry, and verify the emitted `.receipt.json` offline.

## Run in 1 Command (Zero-Cost Local Mode)

```sh
go run ./examples/vault-1000sat
```

## Run on Live BSV Testnet or Mainnet

```sh
# Ensure your node wallet is funded (`nektar wallet status --testnet`)
go run ./examples/vault-1000sat -network testnet -data-dir ~/.nektar/test -to <testnet-bsv-address> -deposit 5000 -out vault-proven.receipt.json
```

## Verify the Receipt Offline

```sh
nektar verify vault-proven.receipt.json
```

Or drag-and-drop `vault-proven.receipt.json` into **`https://nektar.run/verify`** (or your local Console's **Verify** tab at `http://127.0.0.1:18440/verify`).
