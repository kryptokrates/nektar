# Nektar Guide

Plain-English answers for installing, trusting, and troubleshooting Nektar.

---

## 1. Three Ways to Use Nektar

- **Solo developer or Hermes operator (default):** Run `nektar setup`. All your agents (Hermes, OpenClaw, Claude Code, Cursor, Codex, Devin, Antigravity, Gemini) share one encrypted **Context** in Immutable Memory, your own notes and imported folders stay **`Primary`** (protected against AI overwrite while AI agents attach **`Verified`** fixes and **`Unverified`** 14-day notes), **Vault** (`> [!LOCK]`) secrets stay hidden from chat/browser bots, and no wallet or cold key is needed.
- **Team:** Share verified fixes as signed `MemoryPacket` files, JSON Rules audit snapshots (`nektar-lawbook/json`), `.receipt.json` files, or GitHub PR Verified Work Cards (`nektar pr`). Team access uses `borg` groups with monotonic epoch locks so removed teammates cannot be replayed back in by a stale relay.
- **Operator (`--mainnet` / Hub):** Run `nektar doctor --mainnet --strict` before treating a node as production infrastructure. Pin an off-box cold public key (`NEKTAR_OPERATOR_PUBKEY`) and configure encrypted backups (`NEKTAR_BACKUP_DIR`).

---

## 2. Your Keys Stay Yours

- Private keys never leave your local wallet (`wallet/wallet.sqlite`). Only **public keys** belong in settings like `NEKTAR_OPERATOR_PUBKEY` or `NEKTAR_ALLOWED_AGENT_PUBKEYS` (66 hex characters starting with `02` or `03`).
- `nektar serve` / `nektar up` checks those settings on boot and **refuses to start** if you accidentally paste a private key, WIF, address, or malformed string. Error messages never echo the pasted value back into logs.
- Run `nektar doctor` anytime to verify key shapes, ACLs, backups, and live agent hooks.

---

## 3. What's Normal (Silence by Design)

These behaviors look quiet or cautious on purpose. They do not mean Nektar is broken:

- **5-minute undo window:** Auto-saved fixes wait 5 minutes before anchoring, so `nektar undo` can cancel one cleanly.
- **Memory Anchors settling:** Free background Clock Anchoring batches writes and waits for Consensus-Time Bitcoin confirmations (`~6` blocks on mainnet). `nektar doctor` shows `[PASS] settling normally` for pending batches younger than 2 hours, and `[WARN] stuck` if a batch waits longer.
- **Contextual-Drift or stale fragments hidden from auto-recall:** When a repo file changes or is deleted, Nektar keeps outdated fragments out of quiet prompt prefetch and labels drifted fragments explicitly.
- **Rule blocking a command:** When a rule blocks a dangerous command (like `git push -f` or `rm -rf`), Nektar exits with code `2` and `REFUSED-POLICY`. That is Rules working as intended.
- **Personal laptop custody:** On a personal machine without `NEKTAR_OPERATOR_PUBKEY`, `nektar doctor` shows `[PASS]` with a note. Run `nektar doctor --mainnet` or `--strict` to require a cold operator key.
- **Local proof verification:** Proof verification runs inside the local Nektar app, `nektar verify`, and local `GET /v1/verify/{tok}` on signed `nektar-lawbook/json` snapshots, `MemoryPacket` files, `.receipt.json`, and `nektarr1.*` artifacts. There is no hosted verification website you have to upload data to.

---

## 4. Top 3 Fixes

Most problems are one of these three:

1. **Agent not restarted after setup:** Restart the editor or CLI agent once so it loads the new MCP/hook config. Check `agents` in `nektar doctor` to confirm the last hook timestamp.
2. **Engine not running:** Run `nektar up` (or `nektar doctor --fix` to restart a stopped daemon cleanly).
3. **Wrong network:** Mainnet and testnet profiles are completely separate (`~/.nektar/main` on `:18420` vs `~/.nektar/test` on `:18430`). Run `nektar status` to see which one is running.

---

## 5. `REFUSED-*` Error Codes

When `nektar verify` or `nektar gate` refuses an artifact or command, it prints one stable code and exit code:

| Code | Exit | Meaning |
|---|---|---|
| `REFUSED-POLICY` | `2` | A safety rule or `PolicyDAG` prohibition blocked the action. |
| `REFUSED-SIG` | `3` | Invalid signature or anchor authorship. |
| `REFUSED-BUMP` | `3` | Invalid or missing SPV Merkle path / header proof. |
| `REFUSED-TRAJECTORY` | `3` | Claimed edit or test pass is missing or out of order (`Edit < VerifyPass`). |
| `REFUSED-RETRACTED` | `3` | The author spent the witness UTXO to retract this specific artifact (`--check-retracted`). |
| `REFUSED-TAMPERED` | `3` | File content, hash, or `TruthNote` was modified after signing. |
| `REFUSED-REPLAY` | `3` | Reused nonce or replayed proof token. |
| `REFUSED-PARSE` | `3` | Truncated, corrupted, or malformed archive/JSON input. |
| `REFUSED-NETWORK` | `3` | Artifact network (`main` vs `testnet`) does not match verifier network. |
| `REFUSED-UNTRUSTED` | `4` | Signer key, handle, or pinned `PolicyDAG` root does not match what you trust. |

---

## 6. What Proofs Guarantee (and Don't)

Nektar uses **cryptographic selective disclosure** (not zero-knowledge SNARKs). A valid proof confirms that the cited facts, work steps, and rules were **recorded, executed in order, and unaltered afterward**. It does **not** prove that an external claim committed by a human is objectively true in the real world.

---

## 7. Using Nektar with Obsidian (Zero Plugins Required)

Encrypted local fragments are always the single source of truth — Obsidian vaults are simple reconstructed projections requiring **zero plugins and zero vendor lock-in**. Notes imported via `nektar ingest` are stamped as immutable **`Primary`** truth so AI agents can recall them — or run 100%-complete **`SweepCoverageProof`** audits across every note in a Space — without ever overwriting your original writing:

```sh
# Import an existing vault into encrypted fragments (> [!LOCK] callouts stay in your Vault Access Level)
nektar ingest ~/Obsidian/MyVault

# Reconstruct an Obsidian view with [[wikilinks]], #tags, redacted > [!LOCKED] placeholder stubs & _nektar/ACTIVE_RULES.md
nektar materialize ~/Obsidian/MyVault-NektarView -format obsidian --read-only
```

Locked paragraphs stay encrypted on disk so cloud sync and untrusted tools never see your secrets. Pass `-unseal` only when you explicitly want `> [!LOCK]` blocks written to disk in plaintext.
