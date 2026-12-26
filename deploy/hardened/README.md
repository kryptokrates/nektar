# Nektar Hardened §7 Deployment Profiles (`arXiv:2506.13246v1`)

Nektar distinguishes **two honest security modes**:
- **`Personal` (default laptop):** Single OS user, in-process wallet custody (`kernel_isolated=false`). Great for local DX; ACLs stop *other* OS users, not processes running as *you*.
- **`Hardened` (§7 physical separation):** Dedicated OS principals (`nektar-signer` vs `nektar-memory` vs `nektar`), peer-authenticated local IPC (Windows Named Pipes with SDDL + `GetNamedPipeClientProcessId`, Linux `SO_PEERCRED`, macOS `LOCAL_PEERCRED`), keyless `nektar-memory` (`CustodyKeylessBroker`, holding **zero** master key and **zero** `Vault` Access Level grants), and containerized 24/7 bots (`Hermes`, `OpenClaw`) with **zero** mount of Nektar state directories.

## Profiles in This Directory
- **`install-hardened.ps1`** — Elevated Windows 11/Server installer (`-Mode Install|Verify|Uninstall -OperatorPubKey <02/03 66-hex>`). Locks `%ProgramData%\nektar-signer\<net>`, `%ProgramData%\nektar-memory\<net>`, and `%ProgramData%\nektar\<net>` to `SYSTEM`+`Administrators` (denying `$AgentUser`), installs `SYSTEM` `ONSTART` tasks with `--allow-sid` + `--ipc`/`-ipc` + `NEKTAR_CUSTODY_MODE=keyless-broker` + `NEKTAR_NO_MEMORY=1`, and writes operator-only launcher scripts inside `%ProgramData%\nektar\bin`.
- **`install-hardened.sh`** — Root Linux / WSL2 installer (`--mode install|verify|uninstall --bin-dir <dir> --operator-pubkey <02/03 66-hex>`). Creates dedicated system users (`nektarsigner`, `nektarmem`, `nektar`) + shared group `nektar-ipc`, isolates per-service `0750` `RuntimeDirectory` sockets (`/run/nektar/main/{signer,memory,rules}/*.sock`) with strict `SO_PEERCRED` UID allowlists (`nektarsigner` allows `nektarmem` only!), locks `0700` state dirs, enables all 3 `systemd` units on boot, and runs the live cross-user red-team drill.
- **`docker-compose.bot-sandbox.yml`** — WSL2 / Docker bot sandbox mounting **only** `/run/nektar/main/rules/rules.sock` (`NEKTAR_RULES_IPC`). `~/.nektar*` is never mounted.
- **`systemd/`** — Hardened Linux system units (`nektar-signer.service`, `nektar-memory.service`, `nektar.service`) with `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `NoNewPrivileges=yes`, `MemoryDenyWriteExecute=yes`, `CapabilityBoundingSet=`, `--ipc`/`-ipc`, and `--allow-uid`/`-allow-uid`.
- **`launchd/` + `install-hardened-macos.sh`** — macOS dedicated `_nektarsigner` / `_nektarmem` / `_nektar` LaunchDaemons (`--mode install|verify|uninstall --bin-dir <dir> --operator-pubkey <02/03 66-hex>`). Isolates per-service `0750` socket dirs under `/var/run/nektar/main/{signer,memory,rules}` with strict `LOCAL_PEERCRED` allowlists (`_nektarsigner` allows `_nektarmem` only!), locks `0700` state dirs under `/var/db/nektar*`, and registers `RunAtLoad` + `KeepAlive` plists under `/Library/LaunchDaemons`.

## Key Seal Providers (`signer.KeySealProvider`)
- **Windows:** `windows-dpapi` (`CryptProtectData` / `CryptUnprotectData` bound to the signer OS principal).
- **macOS:** `macos-keychain` (`/usr/bin/security`, with honest fallback to `passphrase-hkdf` / `file-key-0600` when `NEKTAR_SIGNER_PASSPHRASE` is set or no unlocked Keychain exists; force with `NEKTAR_SIGNER_KEY_SEAL=keychain`).
- **Linux / other Unix:** `passphrase-hkdf` (`NEKTAR_SIGNER_PASSPHRASE`) or `file-key-0600` (`signer-wrap.key`).
- **Physical TPM 2.0 / YubiKey / Secure Enclave:** Plug directly into `signer.KeySealProvider` when deployed on hardware-equipped hosts.

## Manual Red-Team Verification Drills
1. **Exfiltration drill:** From the interactive dev user or bot container, attempt to read `wallet.sqlite`, `nektar-memory.sqlite`, and `identity.json` — OS must return **Access Denied**.
2. **Process-memory drill:** Attempt `OpenProcess` / `ptrace` against `nektar-signer` from the agent user — OS must return **Access Denied**.
3. **Compromised `nektar-memory` drill:** Inspect `nektar-memory` RAM during `Context` Access Level recall — confirm zero wallet master key and zero `Vault` (`Level 80`) plaintext/keys exist.
4. **Hook-bypass drill:** Inside the `Hermes`/`OpenClaw` container, bypass `nektar gate` and attempt direct SQLite/disk reads — kernel denies access regardless of LLM behavior.
