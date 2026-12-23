# nektar zero-Docker native Windows installer (pure 7-bit ASCII for Windows PowerShell 5.1 & PowerShell 7):
#   irm https://nektar.run/install.ps1 | iex
#   & ([scriptblock]::Create((irm https://nektar.run/install.ps1))) -Testnet
#   & ([scriptblock]::Create((irm https://nektar.run/install.ps1))) -WithMemory
#   & ([scriptblock]::Create((irm https://nektar.run/install.ps1))) -NoUp
param(
  [switch]$Up,
  [switch]$NoUp,
  [switch]$BinaryOnly,
  [switch]$WithMemory,
  [switch]$NoMemory,
  [switch]$NoTUI,
  [switch]$NoSetup,
  [switch]$Mainnet,
  [switch]$Testnet,
  [Alias('MainnetConfirm')]
  [string]$Confirm = '',
  [string]$Wallet = '',
  [switch]$InstallService,
  [switch]$NoService,
  [switch]$Native
)

$ErrorActionPreference = 'Stop'
$InstallDir = if ($env:NEKTAR_BIN_DIR) { $env:NEKTAR_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'nektar' }

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

Write-Output "`n== nektar install (native single static Go binary -- zero Docker, zero Node.js) =="
$zip = Join-Path $env:TEMP 'nektar-windows-amd64.zip'
$sums = Join-Path $env:TEMP 'nektar-SHA256SUMS'
$releaseTag = if ($env:NEKTAR_VERSION) { $env:NEKTAR_VERSION.Trim() } else { 'v1.3.0-rc.2' }
$baseDl = if ($env:NEKTAR_RELEASE_BASE_URL) { $env:NEKTAR_RELEASE_BASE_URL.TrimEnd('/') } else { "https://github.com/kryptokrates/nektar/releases/download/$releaseTag" }
Write-Output '-- downloading nektar-windows-amd64.zip and SHA256SUMS from release source'
Invoke-WebRequest -UseBasicParsing -Uri "$baseDl/nektar-windows-amd64.zip" -OutFile $zip
try {
  Invoke-WebRequest -UseBasicParsing -Uri "$baseDl/SHA256SUMS" -OutFile $sums
  $line = Get-Content $sums | Where-Object { $_ -match 'nektar-windows-amd64\.zip$' } | Select-Object -First 1
  if (-not $line) {
    throw 'nektar-windows-amd64.zip missing from SHA256SUMS -- refusing unverified binary'
  }
  $want = ($line -split '\s+')[0].ToLowerInvariant()
  if (-not $want -or $want.Length -ne 64) {
    throw 'Invalid SHA-256 entry in SHA256SUMS -- refusing unverified binary'
  }
  $got = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash.ToLowerInvariant()
  if ($got -ne $want) {
    throw "SHA-256 mismatch for nektar-windows-amd64.zip (got $got, want $want)"
  }
  Write-Output '[OK] verified SHA-256 checksum for nektar-windows-amd64.zip'
  $extractTmp = Join-Path $env:TEMP ("nektar-extract-" + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $extractTmp | Out-Null
  Expand-Archive -Path $zip -DestinationPath $extractTmp -Force
  $sigFile = Join-Path $env:TEMP 'nektar-SHA256SUMS.ed25519'
  $hasSig = $false
  try {
    Invoke-WebRequest -UseBasicParsing -Uri "$baseDl/SHA256SUMS.ed25519" -OutFile $sigFile -ErrorAction Stop
    $hasSig = $true
  } catch {
    # Tagged releases always ship SHA256SUMS.ed25519 -- a missing signature is treated as tampering.
    if ($env:NEKTAR_REQUIRE_RELEASE_SIG -ne '0') {
      Remove-Item $extractTmp -Recurse -Force -ErrorAction SilentlyContinue
      throw 'SHA256SUMS.ed25519 missing from release -- refusing unsigned binary (set NEKTAR_REQUIRE_RELEASE_SIG=0 to override)'
    }
  }
  if ($hasSig) {
    $tmpExe = Join-Path $extractTmp 'nektar.exe'
    & $tmpExe version --verify-sums $sums $sigFile
    if ($LASTEXITCODE -ne 0) {
      Remove-Item $extractTmp -Recurse -Force -ErrorAction SilentlyContinue
      throw 'Ed25519 release signature verification failed'
    }
    Remove-Item $sigFile -Force -ErrorAction SilentlyContinue
  }
  $destExe = Join-Path $InstallDir 'nektar.exe'
  if (Test-Path $destExe) {
    # Stop any running Nektar background daemon so replacing nektar.exe never hits Windows file-lock Access Denied.
    foreach ($net in @('testnet', 'main')) {
      try { & $destExe down --network $net 2>$null | Out-Null } catch {
        try { & $destExe stop --network $net 2>$null | Out-Null } catch {}
      }
    }
    Start-Sleep -Milliseconds 300
    try {
      Move-Item -Path (Join-Path $extractTmp 'nektar.exe') -Destination $destExe -Force
    } catch {
      $oldExe = "$destExe.old"
      Remove-Item $oldExe -Force -ErrorAction SilentlyContinue
      Rename-Item -Path $destExe -NewName (Split-Path $oldExe -Leaf) -Force
      Move-Item -Path (Join-Path $extractTmp 'nektar.exe') -Destination $destExe -Force
    }
  } else {
    Move-Item -Path (Join-Path $extractTmp 'nektar.exe') -Destination $destExe -Force
  }
  Remove-Item $extractTmp -Recurse -Force -ErrorAction SilentlyContinue
} finally {
  Remove-Item $sums -Force -ErrorAction SilentlyContinue
  Remove-Item $zip -Force -ErrorAction SilentlyContinue
}
$exe = Join-Path $InstallDir 'nektar.exe'
$verLine = try { (& $exe version 2>$null | Select-Object -First 1) } catch { '' }
if ($verLine) {
  Write-Output "[OK] installed native $verLine -> $exe"
} else {
  Write-Output "[OK] installed native nektar.exe -> $exe"
}

$pathAdded = $false
if ($env:NEKTAR_NO_PATH_MODIFY -ne '1') {
  $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (-not $userPath -or ($userPath -split ';' | Where-Object { $_ -ieq $InstallDir }).Count -eq 0) {
    $newPath = if ($userPath) { "$userPath;$InstallDir" } else { $InstallDir }
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    $pathAdded = $true
    Write-Output "[OK] added $InstallDir to User PATH"
  }
}
if (($env:Path -split ';' | Where-Object { $_ -ieq $InstallDir }).Count -eq 0) {
  $env:Path = "$env:Path;$InstallDir"
}

if (-not $NoMemory) {
  $memZip = Join-Path $env:TEMP 'nektar-memory-windows-amd64.zip'
  $memSums = Join-Path $env:TEMP 'nektar-memory-SHA256SUMS'
  $memBaseDl = if ($env:NEKTAR_MEMORY_RELEASE_BASE_URL) { $env:NEKTAR_MEMORY_RELEASE_BASE_URL.TrimEnd('/') } else { "https://github.com/kryptokrates/nektar-memory/releases/download/$releaseTag" }
  $memExe = Join-Path $InstallDir 'nektar-memory.exe'
  $memDownloaded = $false
  try {
    try {
      Invoke-WebRequest -UseBasicParsing -Uri "$memBaseDl/nektar-memory-windows-amd64.zip" -OutFile $memZip -ErrorAction Stop
      $memDownloaded = $true
    } catch {
      Write-Output "[WARN] optional nektar-memory download skipped: $($_.Exception.Message)"
    }
    if ($memDownloaded) {
      Invoke-WebRequest -UseBasicParsing -Uri "$memBaseDl/SHA256SUMS" -OutFile $memSums -ErrorAction Stop
      $memLine = Get-Content $memSums | Where-Object { $_ -match 'nektar-memory-windows-amd64\.zip$' } | Select-Object -First 1
      if (-not $memLine) {
        throw 'nektar-memory-windows-amd64.zip missing from nektar-memory SHA256SUMS -- refusing unverified companion binary'
      }
      $memWant = ($memLine -split '\s+')[0].ToLowerInvariant()
      if (-not $memWant -or $memWant.Length -ne 64) {
        throw 'Invalid SHA-256 entry in nektar-memory SHA256SUMS -- refusing unverified companion binary'
      }
      $memGot = (Get-FileHash -Algorithm SHA256 -Path $memZip).Hash.ToLowerInvariant()
      if ($memGot -ne $memWant) {
        throw "SHA-256 mismatch for nektar-memory-windows-amd64.zip (got $memGot, want $memWant)"
      }
      Write-Output '[OK] verified SHA-256 checksum for nektar-memory-windows-amd64.zip'
      if (Test-Path $memExe) {
        try { & $memExe down 2>$null | Out-Null } catch {}
        Start-Sleep -Milliseconds 300
      }
      $memTmp = Join-Path $env:TEMP ("nektar-mem-extract-" + [Guid]::NewGuid().ToString('N'))
      New-Item -ItemType Directory -Force -Path $memTmp | Out-Null
      Expand-Archive -Force -Path $memZip -DestinationPath $memTmp
      $srcMemExe = Join-Path $memTmp 'nektar-memory.exe'
      if (Test-Path $memExe) {
        try {
          Move-Item -Path $srcMemExe -Destination $memExe -Force
        } catch {
          $oldMem = "$memExe.old"
          Remove-Item $oldMem -Force -ErrorAction SilentlyContinue
          Rename-Item -Path $memExe -NewName (Split-Path $oldMem -Leaf) -Force
          Move-Item -Path $srcMemExe -Destination $memExe -Force
        }
      } else {
        Move-Item -Path $srcMemExe -Destination $memExe -Force
      }
      Remove-Item $memTmp -Recurse -Force -ErrorAction SilentlyContinue
      try { & $memExe remote-install | Out-Null } catch {}
      Write-Output "[OK] installed companion nektar-memory.exe + git-remote-nektar.exe -> $InstallDir"
    }
  } finally {
    Remove-Item $memSums -Force -ErrorAction SilentlyContinue
    Remove-Item $memZip -Force -ErrorAction SilentlyContinue
  }
}

if (-not $NoTUI) {
  $tuiZip = Join-Path $env:TEMP 'nektar-tui-windows-amd64.zip'
  $tuiSums = Join-Path $env:TEMP 'nektar-tui-SHA256SUMS'
  $tuiBaseDl = if ($env:NEKTAR_TUI_RELEASE_BASE_URL) { $env:NEKTAR_TUI_RELEASE_BASE_URL.TrimEnd('/') } else { 'https://github.com/kryptokrates/nektar-tui/releases/latest/download' }
  $tuiExe = Join-Path $InstallDir 'nektar-tui.exe'
  $tuiDownloaded = $false
  try {
    try {
      Invoke-WebRequest -UseBasicParsing -Uri "$tuiBaseDl/nektar-tui-windows-amd64.zip" -OutFile $tuiZip -ErrorAction Stop
      $tuiDownloaded = $true
    } catch {
      Write-Output "[WARN] optional nektar-tui download skipped: $($_.Exception.Message)"
    }
    if ($tuiDownloaded) {
      Invoke-WebRequest -UseBasicParsing -Uri "$tuiBaseDl/SHA256SUMS" -OutFile $tuiSums -ErrorAction Stop
      $tuiLine = Get-Content $tuiSums | Where-Object { $_ -match 'nektar-tui-windows-amd64\.zip$' } | Select-Object -First 1
      if (-not $tuiLine) {
        throw 'nektar-tui-windows-amd64.zip missing from nektar-tui SHA256SUMS -- refusing unverified companion binary'
      }
      $tuiWant = ($tuiLine -split '\s+')[0].ToLowerInvariant()
      if (-not $tuiWant -or $tuiWant.Length -ne 64) {
        throw 'Invalid SHA-256 entry in nektar-tui SHA256SUMS -- refusing unverified companion binary'
      }
      $tuiGot = (Get-FileHash -Algorithm SHA256 -Path $tuiZip).Hash.ToLowerInvariant()
      if ($tuiGot -ne $tuiWant) {
        throw "SHA-256 mismatch for nektar-tui-windows-amd64.zip (got $tuiGot, want $tuiWant)"
      }
      Write-Output '[OK] verified SHA-256 checksum for nektar-tui-windows-amd64.zip'
      $tuiTmp = Join-Path $env:TEMP ("nektar-tui-extract-" + [Guid]::NewGuid().ToString('N'))
      New-Item -ItemType Directory -Force -Path $tuiTmp | Out-Null
      Expand-Archive -Force -Path $tuiZip -DestinationPath $tuiTmp
      $srcTuiExe = Join-Path $tuiTmp 'nektar-tui.exe'
      if (Test-Path $tuiExe) {
        try {
          Move-Item -Path $srcTuiExe -Destination $tuiExe -Force
        } catch {
          $oldTui = "$tuiExe.old"
          Remove-Item $oldTui -Force -ErrorAction SilentlyContinue
          Rename-Item -Path $tuiExe -NewName (Split-Path $oldTui -Leaf) -Force
          Move-Item -Path $srcTuiExe -Destination $tuiExe -Force
        }
      } else {
        Move-Item -Path $srcTuiExe -Destination $tuiExe -Force
      }
      Remove-Item $tuiTmp -Recurse -Force -ErrorAction SilentlyContinue
      Write-Output "[OK] installed companion nektar-tui.exe -> $tuiExe"
    }
  } finally {
    Remove-Item $tuiSums -Force -ErrorAction SilentlyContinue
    Remove-Item $tuiZip -Force -ErrorAction SilentlyContinue
  }
}

$shouldUp = (-not $NoUp) -and (-not $BinaryOnly)
$shouldService = (-not $NoService) -and $shouldUp
$shouldSetup = (-not $NoSetup) -and $shouldUp

if ($shouldUp) {
  $upArgs = @('up')
  if ($Mainnet) {
    $upArgs += @('--network', 'main')
  } elseif ($Testnet) {
    $upArgs += @('--network', 'testnet')
  }
  if ($Wallet) {
    $upArgs += @('--wallet', $Wallet)
  }
  if ($shouldService) {
    $upArgs += '--install-service'
  }
  & $exe @upArgs
  if ($shouldSetup) {
    try {
      & $exe setup
    } catch {
      Write-Output "[WARN] nektar setup skipped: $($_.Exception.Message)"
    }
  }
} else {
  Write-Output "`nNext:"
  Write-Output "  nektar               # open interactive terminal workspace (Brain, Rules, Receipts, History, Agents, Settings)"
  Write-Output "  nektar setup         # connect Claude Code, Cursor, Codex, Gemini, OpenClaw & Hermes + arm baseline Rules"
  Write-Output "  nektar demo -open    # run the 60-second Brain + Rules live showcase`n"
}

if (Get-Command hermes -ErrorAction SilentlyContinue) {
  Write-Output "`nHermes Agent detected! Enable the Nektar plugin in one command:"
  Write-Output "  hermes plugins install kryptokrates/nektar-hermes --enable"
}

Write-Output "`nInstallation complete. Run 'nektar' to launch your interactive terminal workspace."
Write-Output "  Binary: $exe"
if ($pathAdded) {
  Write-Output "  Note: Open a new terminal (or restart your IDE) before running 'nektar', or invoke directly:"
  Write-Output "        $exe status"
}
