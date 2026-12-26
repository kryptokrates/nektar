---
name: nektar-release
description: >-
  Run the ordered 4-repository release or non-tag push workflow, zero-CGO Windows
  hot-swap, and live Mainnet verification for nektar-core, nektar-memory, nektar,
  and nektar-obsidian (nektar-hermes is retired; Hermes connects directly to nektar).
  Use when cutting a vX.Y.Z release, pinning and pushing cross-repo changes, bumping
  plugin versions, or hot-swapping daemons.
---

# Nektar 4-Repo Release, Push & Live Hot-Swap Runbook

Follow this exact order so standalone `go.mod` builds pass GitHub Actions (`GOWORK=off`).
On Windows PowerShell 5.1, chain commands with `;` and check `$LASTEXITCODE` (never `&&` or `||`).

## 1. Release or Push `nektar-core` First (if changed)
1. In `../nektar-core` with `GOWORK=off`: run `go test -count=1 ./...` and `golangci-lint run --allow-parallel-runners --new-from-rev=origin/master ./...` (Windows binary: `C:\Users\nedzo\go\bin\golangci-lint.exe`).
2. **Release mode:** commit, tag `vX.Y.Z`, and push `origin master --tags`.
3. **Non-tag "push all to GitHub" mode** *(do not move existing `v0.8.0`/`v1.2.x` tags)*: push `origin master` and record the full commit `<SHA>`.

## 2. Pin Versions & Bump Manifests (`nektar-memory` + `nektar`)
1. **Release mode:** pin `github.com/kryptokrates/nektar-core vX.Y.Z` in both `go.mod` files (`go mod tidy` with `GOWORK=off`).
   **Non-tag push mode** *(avoids Go module proxy lag)*:
   ```powershell
   $env:GOWORK="off"; $env:GOPROXY="direct"
   go get github.com/kryptokrates/nektar-core@<SHA>; go mod tidy; go vet ./...
   ```
   Confirm both `go.mod` files pin the **exact same** `nektar-core` version/pseudo-version.
2. Bump version strings (release mode only) in:
   - `cmd/nektar/main.go` and `../nektar-memory/cmd/nektar-memory/main.go`
   - `.claude-plugin/{plugin,marketplace}.json`, `.cursor-plugin/plugin.json`, `gemini-extension.json` (both repos)
   - `site/index.html` (install/version references)

## 2b. Verify Sibling Non-Go Repos (if changed)
1. **`../nektar-obsidian`:** run `npm test` and `npm run build`. *(Note: `../nektar-hermes` is retired — Hermes talks directly to `nektar` via `mcp_servers.nektar` and native `config.yaml` shell hooks.)*

## 3. Standalone Verification & Secret Preflight (`GOWORK=off`)
1. Run `golangci-lint run --allow-parallel-runners --new-from-rev=origin/master ./...` in both Go consumer repos (`0 issues.` required).
2. Run architecture/drift ratchets (`go test -count=1 . ./skills`), offline verifier fence (`go test -v -run TestVerifycoreImportFence ./internal/verifycore`), installer supply-chain (`TestInstallerSupplyChain`), and live Mainnet smoke (`go test -tags=live_smoke -run TestLiveMainnetOverlayAndQuorumSmoke ./internal/e2e`).
3. Scan `git grep` for literal `sk-proj-`, `sk_live_`, `ghp_`, `AKIA` patterns to prevent `GH013` push blocks.

## 4. Stage Zero-CGO Binaries & Hot-Swap Local Daemons (Windows PowerShell 5.1)
1. Build with `CGO_ENABLED=0` and `GOWORK=off` into `$env:TEMP\nektar-stage` (never inside git working trees).
2. Stop live daemons (`nektar down` + `Stop-Process` filtered to `%LOCALAPPDATA%\nektar*`), copy binaries into `%LOCALAPPDATA%\nektar\`, and run `nektar up`.
3. Verify live: `nektar version`, `nektar-memory version`, `nektar ops backup now`, `nektar ops backup status`, `nektar hub canary --json`, and `nektar doctor`.

## 5. Tag/Push & Post-Push Concurrent-Diff Check
1. Push `../nektar-memory`, `nektar`, and `../nektar-obsidian` (add `--tags` only when cutting a release).
2. Run `git status --short` and `git rev-list --left-right --count origin/master...HEAD` across all 4 active repos. If unexpected uncommitted files appear from a concurrent session, **never revert or push them** — report them cleanly.
