# Nektar Hardened §7 Deployment Profiles (`arXiv:2506.13246v1`)

Nektar distinguishes **two honest security modes**:
- **`Personal` (default laptop):** Single OS user, in-process wallet custody (`kernel_isolated=false`). Great for local DX; ACLs stop *other* OS users, not processes running as *you*.
- **`Hardened` (§7 physical separation):** Dedicated OS principals (`nektar-signer` vs `nektar`), peer-authenticated local IPC (Windows Named Pipes with SDDL + `GetNamedPipeClientProcessId`, Linux `SO_PEERCRED`, macOS `LOCAL_PEERCRED`), keyless `nektar-memory` (`CustodyKeylessBroker`, holding **zero** master key and **zero** `Locked Vault` grants), and containerized 24/7 bots (`Hermes`, `OpenClaw`) with **zero** mount of Nektar state directories.

## Profiles in This Directory
- **`install-hardened.ps1`** — Windows 11/Server setup using protected `%ProgramData%\nektar` NTFS ACLs denying interactive/agent SIDs + `nektar-signer` Named Pipe (`\\.\pipe\nektar-main-signer`).
- **`docker-compose.bot-sandbox.yml`** — WSL2 / Docker bot sandbox mounting **only** the brokered socket (`~/.nektar*` never mounted).
- **`systemd/`** — Hardened Linux system units (`ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `NoNewPrivileges=yes`, `MemoryDenyWriteExecute=yes`, `CapabilityBoundingSet=`).
- **`launchd/`** — macOS dedicated `_nektarsigner` / `_nektar` LaunchDaemons.

## Manual Red-Team Verification Drills
1. **Exfiltration drill:** From the interactive dev user or bot container, attempt to read `wallet.sqlite`, `nektar-memory.sqlite`, and `identity.json` — OS must return **Access Denied**.
2. **Process-memory drill:** Attempt `OpenProcess` / `ptrace` against `nektar-signer` from the agent user — OS must return **Access Denied**.
3. **Compromised `nektar-memory` drill:** Inspect `nektar-memory` RAM during `Working Memory` recall — confirm zero wallet master key and zero `Locked Vault` (`Level 80`) plaintext/keys exist.
4. **Hook-bypass drill:** Inside the `Hermes`/`OpenClaw` container, bypass `nektar gate` and attempt direct SQLite/disk reads — kernel denies access regardless of LLM behavior.
