# Glass Wall Operational Checklist (60-Second Audit)

Nektar enforces a strict **Glass Wall** between your connected AI agents (`Claude Code`, `Cursor`, `Codex`, `Gemini`, `Hermes`, `OpenClaw`) and your secrets (`Locked Vault` `[!LOCK]` blocks, `Secret Doors` `bsecret://` credentials, and your BSV signing identity).

Run through these five checks whenever verifying a workstation, backup disk, or multi-device setup:

## 1. Loopback-Only Daemon Sockets (`:18420` & `:18422`)
- Confirm both background services bind strictly to `127.0.0.1` (never `0.0.0.0`) and reject non-loopback `Host` headers with `HTTP 403`:
  ```bash
  nektar status
  nektar doctor
  ```

## 2. Locked Vault (`[!LOCK]`) Zero-Index & Zero-Leak Boundary
- Any Markdown passage wrapped in `> [!LOCK]` is siphoned into CLKA Level-80 ciphertext (`Locked Vault`) before hitting SQLite FTS5, concept vectors, or multi-device sync capsules (unless `--include-locked-vault` was explicitly enabled).
- Run the offline benchmarks to verify `0` privacy leaks and `0` poison bypasses:
  ```bash
  nektar eval poison
  nektar eval recall
  ```

## 3. Secret Doors (`bsecret://`) & Permanent Glass Wall Audit Log
- Plaintext `.env` and `env/ledger.env` files must never be committed or exposed to agents; seal them into `Secret Doors` (`nektar-memory doors import env/ledger.env`) so agents see only opaque handles while authorized sub-processes receive credentials in-RAM.
- Inspect the permanent, uncapped, secret-free Glass Wall audit log (`vault_audit_log`):
  ```bash
  nektar-memory vault-log -limit 25
  ```
- Avoid repeatedly unsealing Locked Vault notes onto plaintext disk (`UnlockItemToDisk` warns automatically on repeat disk unlocks); prefer viewing `[!LOCK]` notes in-RAM inside Obsidian.

## 4. Revisioned Encrypted Backups & `.sha256` Checksum Cards
- Create a WAL-safe encrypted snapshot (`-rev001.nktbak`, `-rev002.nktbak`, ...) with its companion `.nktbak.sha256` Checksum Card:
  ```bash
  nektar backup create --out ~/nektar-backups
  nektar backup verify ~/nektar-backups/<latest>.nktbak
  ```
- Keep both the `.nktbak` archive and its `.nktbak.sha256` Checksum Card together on external media so bit-rot or truncation is caught *before* decryption.

## 5. Multi-Device Sync Boundary (`nektar sync status`)
- Verify paired devices and active Access Zone boundaries:
  ```bash
  nektar sync status
  ```
- By default, only `Public` and `Working Memory` sync across paired devices; `Secret Doors` **never** leave the local machine. If a laptop is lost or retired, immediately revoke it and rotate the sync epoch key with `nektar sync revoke <device-id>`.
