---
name: nektar-release
description: >-
  Run the ordered 3-repository release, zero-CGO Windows hot-swap, and live Mainnet
  verification workflow for nektar-core, nektar-memory, and nektar. Use when cutting
  a new vX.Y.Z release, bumping versions across plugins, or hot-swapping local live daemons.
---

# Nektar 3-Repo Release & Live Hot-Swap Runbook

Follow this exact order so standalone `go.mod` builds pass GitHub Actions (`GOWORK=off`).

## 1. Release `nektar-core` First (if changed)
1. In `../nektar-core` with `GOWORK=off`: run `go test -count=1 ./...` and `golangci-lint run ./...`.
2. Commit, tag `vX.Y.Z`, and push `origin master --tags`.

## 2. Pin Versions & Bump Manifests (`nektar-memory` + `nektar`)
1. Pin `github.com/kryptokrates/nektar-core vX.Y.Z` in both `go.mod` files (`go mod tidy` with `GOWORK=off`).
2. Bump version strings in:
   - `cmd/nektar/main.go` and `../nektar-memory/cmd/nektar-memory/main.go`
   - `.claude-plugin/{plugin,marketplace}.json`, `.cursor-plugin/plugin.json`, `gemini-extension.json` (both repos)
   - `site/index.html` (install/version references)

## 3. Standalone Verification & Secret Preflight (`GOWORK=off`)
1. Run `golangci-lint run --new-from-rev=origin/master ./...` in both repos (`0 issues.` required).
2. Run architecture/drift ratchets (`go test -count=1 . ./skills`), WASM parity (`TestWASMDifferentialParity`), installer supply-chain (`TestInstallerSupplyChain`), and live Mainnet smoke (`go test -tags=live_smoke -run TestLiveMainnetOverlayAndQuorumSmoke ./internal/e2e`).
3. Scan `git grep` for literal `sk-proj-`, `sk_live_`, `ghp_`, `AKIA` patterns to prevent `GH013` push blocks.

## 4. Stage Zero-CGO Binaries & Hot-Swap Local Daemons (Windows PowerShell 5.1)
1. Build with `CGO_ENABLED=0` and `GOWORK=off` into `$env:TEMP\nektar-stage` (never inside git working trees).
2. Stop live daemons (`nektar down` + `Stop-Process` filtered to `%LOCALAPPDATA%\nektar*`), copy binaries into `%LOCALAPPDATA%\nektar\`, and run `nektar up`.
3. Verify live: `nektar version`, `nektar-memory version`, `nektar ops backup now`, `nektar ops backup status`, `nektar hub canary --json`, and `nektar doctor`.

## 5. Tag & Push
1. Commit, tag `vX.Y.Z`, and push `origin master --tags` in `../nektar-memory`, then in `nektar`.
