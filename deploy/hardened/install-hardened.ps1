#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Prepares Hardened §7 directory ACLs on Windows for nektar-signer and nektar-memory.
  Denies interactive/agent user SIDs read access to %ProgramData%\nektar-signer.
#>
param(
  [string]$Network = "main",
  [string]$AgentUser = $env:USERNAME
)
$ErrorActionPreference = "Stop"

$signerDir = Join-Path $env:ProgramData "nektar-signer\$Network"
$daemonDir = Join-Path $env:ProgramData "nektar\$Network"
New-Item -ItemType Directory -Force -Path $signerDir, $daemonDir | Out-Null

# Reset inheritance and restrict signer custody directory strictly to SYSTEM and Administrators.
icacls $signerDir /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null
icacls $signerDir /deny "${AgentUser}:(OI)(CI)F" | Out-Null

# Restrict daemon state directory strictly to SYSTEM and Administrators (deny agent user direct DB reads).
icacls $daemonDir /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null
icacls $daemonDir /deny "${AgentUser}:(OI)(CI)F" | Out-Null

Write-Host "Hardened ACLs applied:"
Write-Host "  Signer custody : $signerDir (denied to $AgentUser)"
Write-Host "  Daemon state   : $daemonDir (denied to $AgentUser)"
Write-Host ""
Write-Host "Next steps:"
Write-Host "  1. Set NEKTAR_OPERATOR_PUBKEY=<02/03 66-hex cold operator pubkey>"
Write-Host "  2. Launch nektar-signer.exe --network $Network --data-dir `"$signerDir`" (as SYSTEM/service account)"
Write-Host "  3. Launch nektar-memory with NEKTAR_CUSTODY_MODE=keyless-broker and NEKTAR_SIGNER_ENDPOINT=\\.\pipe\nektar-$Network-signer"
Write-Host "  4. Verify via: nektar doctor --strict"
