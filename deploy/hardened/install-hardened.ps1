#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Installs, verifies, or removes Hardened §7 Nektar isolation on Windows
  (arXiv:2506.13246v1 §7: dedicated SYSTEM custody tasks + protected NTFS ACLs + peer-auth Named Pipes).
#>
param(
  [ValidateSet("Install","Verify","Uninstall")]
  [string]$Mode = "Install",
  [ValidateSet("main","testnet")]
  [string]$Network = "main",
  [string]$AgentUser = $env:USERNAME,
  [string]$OperatorPubKey = $env:NEKTAR_OPERATOR_PUBKEY,
  [string]$BinDir = (Join-Path $env:LOCALAPPDATA "nektar")
)
$ErrorActionPreference = "Stop"

$signerDir = Join-Path $env:ProgramData "nektar-signer\$Network"
$memDir    = Join-Path $env:ProgramData "nektar-memory\$Network"
$rulesDir  = Join-Path $env:ProgramData "nektar\$Network"
$progBin   = Join-Path $env:ProgramData "nektar\bin"

$signerPipe = "\\.\pipe\nektar-$Network-signer"
$memPipe    = "\\.\pipe\nektar-$Network-memory"
$rulesPipe  = "\\.\pipe\nektar-$Network-rules"

$taskSigner = "NektarSigner-$Network"
$taskMem    = "NektarMemory-$Network"
$taskRules  = "NektarRules-$Network"

function Resolve-UserSID([string]$Account) {
  $nt = New-Object System.Security.Principal.NTAccount($Account)
  return $nt.Translate([System.Security.Principal.SecurityIdentifier]).Value
}

if ($Mode -eq "Uninstall") {
  foreach ($t in @($taskRules, $taskMem, $taskSigner)) {
    & schtasks.exe /Delete /TN $t /F 2>$null | Out-Null
  }
  Write-Host "Removed scheduled tasks ($taskSigner, $taskMem, $taskRules). Data directories preserved under $env:ProgramData."
  return
}

if ($Mode -eq "Verify") {
  foreach ($d in @($signerDir, $memDir, $rulesDir)) {
    if (-not (Test-Path $d)) { throw "Missing hardened directory: $d" }
    Write-Host "ACL $d"
    & icacls.exe $d
  }
  foreach ($t in @($taskSigner, $taskMem, $taskRules)) {
    & schtasks.exe /Query /TN $t /FO LIST | Select-String -Pattern "TaskName|Status|Next Run"
  }
  & (Join-Path $progBin "nektar.exe") doctor --strict
  return
}

# --- Install ---
if ([string]::IsNullOrWhiteSpace($OperatorPubKey) -or $OperatorPubKey -notmatch "^(02|03)[0-9a-fA-F]{64}$") {
  throw "Pass -OperatorPubKey <02/03 66-hex compressed cold operator pubkey> (or set NEKTAR_OPERATOR_PUBKEY)."
}

$systemSID = "S-1-5-18"
$agentSID  = Resolve-UserSID $AgentUser

foreach ($b in @("nektar.exe","nektar-memory.exe","nektar-signer.exe")) {
  $src = Join-Path $BinDir $b
  if (-not (Test-Path $src)) { throw "Binary not found: $src" }
}

New-Item -ItemType Directory -Force -Path $signerDir, $memDir, $rulesDir, $progBin | Out-Null
foreach ($b in @("nektar.exe","nektar-memory.exe","nektar-signer.exe")) {
  Copy-Item -Force -Path (Join-Path $BinDir $b) -Destination (Join-Path $progBin $b)
}

# Lock down binaries (read/exec for SYSTEM+Admins+Agent, write strictly SYSTEM+Admins).
& icacls.exe $progBin /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" "${AgentUser}:(OI)(CI)RX" | Out-Null

# Lock down state directories strictly to SYSTEM+Administrators, denying direct reads/writes from AgentUser.
foreach ($d in @($signerDir, $memDir, $rulesDir)) {
  & icacls.exe $d /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null
  & icacls.exe $d /deny "${AgentUser}:(OI)(CI)F" | Out-Null
}

$memFlags = if ($Network -eq "testnet") { "-testnet" } else { "" }

# Wrapper scripts inside locked $progBin keep task strings clean and avoid cmd quoting hazards.
@"
@echo off
set NEKTAR_OPERATOR_PUBKEY=$OperatorPubKey
"$progBin\nektar-signer.exe" --network $Network --data-dir "$signerDir" --endpoint "$signerPipe" --allow-sid $systemSID
"@ | Set-Content -Encoding ASCII -Path (Join-Path $progBin "run-signer-$Network.cmd")

@"
@echo off
set NEKTAR_CUSTODY_MODE=keyless-broker
set NEKTAR_SIGNER_ENDPOINT=$signerPipe
"$progBin\nektar-memory.exe" serve $memFlags -data-dir "$memDir" -ipc "$memPipe" -allow-sid $systemSID,$agentSID
"@ | Set-Content -Encoding ASCII -Path (Join-Path $progBin "run-memory-$Network.cmd")

@"
@echo off
set NEKTAR_CUSTODY_MODE=keyless-broker
set NEKTAR_SIGNER_ENDPOINT=$signerPipe
set NEKTAR_OPERATOR_PUBKEY=$OperatorPubKey
set NEKTAR_NO_MEMORY=1
"$progBin\nektar.exe" serve --network $Network --data-dir "$rulesDir" --ipc "$rulesPipe" --allow-sid $systemSID,$agentSID
"@ | Set-Content -Encoding ASCII -Path (Join-Path $progBin "run-rules-$Network.cmd")

foreach ($w in @("run-signer-$Network.cmd","run-memory-$Network.cmd","run-rules-$Network.cmd")) {
  $wp = Join-Path $progBin $w
  & icacls.exe $wp /inheritance:r /grant:r "SYSTEM:F" "Administrators:F" | Out-Null
}

& schtasks.exe /Create /F /SC ONSTART /RU SYSTEM /RL HIGHEST /TN $taskSigner /TR "`"$progBin\run-signer-$Network.cmd`"" | Out-Null
& schtasks.exe /Create /F /SC ONSTART /RU SYSTEM /RL HIGHEST /TN $taskMem    /TR "`"$progBin\run-memory-$Network.cmd`"" | Out-Null
& schtasks.exe /Create /F /SC ONSTART /RU SYSTEM /RL HIGHEST /TN $taskRules  /TR "`"$progBin\run-rules-$Network.cmd`""  | Out-Null

# Start in strict dependency order: signer -> memory -> rules.
& schtasks.exe /Run /TN $taskSigner | Out-Null
Start-Sleep -Seconds 2
& schtasks.exe /Run /TN $taskMem | Out-Null
Start-Sleep -Seconds 2
& schtasks.exe /Run /TN $taskRules | Out-Null

Write-Host "Hardened §7 stack installed and started under SYSTEM:"
Write-Host "  Signer pipe : $signerPipe (allow-sid=$systemSID only)"
Write-Host "  Memory pipe : $memPipe (allow-sid=$systemSID,$agentSID)"
Write-Host "  Rules  pipe : $rulesPipe (allow-sid=$systemSID,$agentSID)"
Write-Host "  Locked dirs : $signerDir, $memDir, $rulesDir (denied to $AgentUser)"
Write-Host "Verify next with: .\install-hardened.ps1 -Mode Verify -Network $Network -AgentUser $AgentUser"
