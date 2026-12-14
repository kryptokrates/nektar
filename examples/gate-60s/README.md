# 60-Second Claude Code / Cursor `nektar gate` Demo

See Nektar's stateless PreToolUse gate allow safe commands (`git status`) with a signed `nektarr1.*` receipt while hard-blocking credential exfiltration (`cat ~/.config/nektar/creds/...`) and destructive commands (`rm -rf /`) using self-custodied BRC-104 agent credentials (zero Nektar agent directory).

## Run in 1 Command

```sh
go run ./examples/gate-60s
```

Or on Windows PowerShell:

```powershell
.\examples\gate-60s\run.ps1
```

## What It Demonstrates

1. **`git status` (Claude Code `PreToolUse`):** Returns exit `0` + `permissionDecision: "allow"` + verifiable `nektarr1.*` receipt.
2. **`cat ~/.config/nektar/creds/...`:** Blocked **pre-network** by Nektar's out-of-workspace credential self-protection fence (exit `2`).
3. **`rm -rf /` (Claude Code):** Hard-blocked by L0 Mangle `forbid_tool` rule (exit `2`) with a cryptographically verifiable `nektarr1.*` receipt.
4. **`rm -rf /` (Cursor `beforeShellExecution`):** Emits clean JSON `{"permission":"deny",...}` (exit `0`) + `nektarr1.*` receipt.
5. **Independent Verification:** Verifies both `nektarr1.*` receipts offline.

## Wire Into Your Real Claude Code / Cursor Workspace

```sh
nektar gate snippet -client claude
nektar gate snippet -client cursor
```
