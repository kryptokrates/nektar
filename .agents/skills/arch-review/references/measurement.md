# Measurement playbook — 3-repo `nektar` / `nektar-core` / `nektar-memory`

Run from the workspace parent or `nektar/` repo root before judging. Capture output verbatim — evidence travels with every finding. **Zero rows is a command failure, not a finding.**

> **Workspace vs CI mode:**
> - **Standalone CI parity:** always run `go vet`, `go test`, and `golangci-lint` with **`GOWORK=off`** inside each repo so module resolution matches GitHub Actions (where sibling repos are resolved from tagged Go module versions, not `../go.work`).
> - **Cross-repo inspection:** use sibling paths `../nektar-core` and `../nektar-memory` (or a local `../go.work` when testing unreleased changes).
> - **Shell portability:** every multi-step check below gives **Bash (Linux/macOS/CI)** and **Windows PowerShell 5.1** variants. Avoid `&&` / `||` in PowerShell 5.1; use `;`.

---

## 1. Cross-repo `go.mod`, semver & dependency alignment (`S13`)

Compare `go` version, `nektar-core` pin, and shared direct deps (`go-sdk`, `secp256k1`, `bcommon`, `bstore`, `overlay-bridge`, `shard-common`, `modelcontextprotocol/go-sdk`, `sqlite`, `gobreaker`, `prometheus`, `x/*`) across all three `go.mod` files.

**Bash:**
```bash
for r in . ../nektar-core ../nektar-memory; do
  echo "=== $r ==="
  grep -E '^(module |go |	(github\.com/kryptokrates/nektar-core|github\.com/bsv-blockchain/go-sdk|github\.com/modelcontextprotocol/go-sdk|modernc\.org/sqlite|github\.com/lightwebinc/))' "$r/go.mod"
done
# Verify standalone module hygiene matching CI
for r in . ../nektar-core ../nektar-memory; do
  echo "=== go mod tidy -diff ($r) ==="
  (cd "$r" && GOWORK=off go mod tidy -diff)
done
```

**PowerShell 5.1:**
```powershell
foreach ($r in @('.', '..\nektar-core', '..\nektar-memory')) {
  Write-Host "=== $r ==="
  Select-String -Path "$r\go.mod" -Pattern '^(module |go |\t(github\.com/kryptokrates/nektar-core|github\.com/bsv-blockchain/go-sdk|github\.com/modelcontextprotocol/go-sdk|modernc\.org/sqlite|github\.com/lightwebinc/))'
}
foreach ($r in @('.', '..\nektar-core', '..\nektar-memory')) {
  Write-Host "=== go mod tidy -diff ($r) ==="
  Push-Location $r; $env:GOWORK='off'; go mod tidy -diff; Pop-Location
}
```

Check:
- Do `nektar` and `nektar-memory` pin the **exact same** `nektar-core` version?
- Are indirect deps skewed across repos (e.g., `golang.org/x/oauth2`, `protobuf`, `abnf`, `procfs`)?
- Are there `replace` directives in `nektar/go.mod` (e.g., `runar`, `treesitterstub`) that affect reproducibility or upgrades?

---

## 2. Per-repo package inventory & import DAG (`go list`)

Run inside each repo (`nektar`, `../nektar-core`, `../nektar-memory`) with `GOWORK=off`.

**Bash:**
```bash
# nektar
GOWORK=off go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./cmd/... ./pkg/... ./internal/...
# nektar-core
(cd ../nektar-core && GOWORK=off go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./...)
# nektar-memory
(cd ../nektar-memory && GOWORK=off go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./cmd/... ./internal/...)
```

**PowerShell 5.1:**
```powershell
$env:GOWORK='off'
go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./cmd/... ./pkg/... ./internal/...
Push-Location ..\nektar-core; go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./...; Pop-Location
Push-Location ..\nektar-memory; go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports ","}}' ./cmd/... ./internal/...; Pop-Location
```

Compute `Ca` (afferent internal importers), `Ce` (efferent internal imports), and Instability `I = Ce / (Ca + Ce)`. Also measure non-test LOC per file and compare against each repo's `TestArchFileSizeRatchet` (`legacyFileLineCeilings`: `nektar` = 0, `nektar-core` = 28, `nektar-memory` = 6).

Expected architectural shape:
- **Stable roots (low `I`):** `nektar-core/{buildinfo,core,eventbus,ilangcore,store,telemetry}`, `nektar/internal/{shellcanon,reasoning,policy,render,ilangpack}`, `nektar-memory/internal/{ilang,memindex,judgebridge}`.
- **Mid-layer custody/crypto/wire:** `nektar-core/{artifactsig,autonomy,bstack,contracts,fabric,guard,lattice,receipt,wallet,chain,memrepo,archive,backup,module,p2pgasp}`, `nektar/internal/{verifycore,offers}`.
- **Services & hosts (higher `I`):** `nektar-core/{discovery,hub,memengine}`, `nektar/internal/{judge,verdictstore,server}`, `nektar-memory/internal/{dock,doors,mdsync,materialize,ingest,hooks,service,server,gitremote}`.
- **Composition roots / tests (`I = 1.0`):** `cmd/nektar`, `cmd/verifywasm`, `cmd/nektar-memory`, `*/internal/e2e`.

Flag any package >3,500 non-test LOC or >60 exported symbols as a god-package candidate.

---

## 3. Architectural fitness gates & boundary invariants

Run all three repos' `arch_test.go` suites plus `nektar` WASM/drift/vet checks in `GOWORK=off` mode:

**Bash:**
```bash
(GOWORK=off go test -v .)
(cd ../nektar-core && GOWORK=off go test -v -run TestArch .)
(cd ../nektar-memory && GOWORK=off go test -v -run TestArch .)
# Verify WASM verifier transitive package count & frozen import graph
GOWORK=off GOOS=js GOARCH=wasm go list -tags nektar_lite -deps ./cmd/verifywasm | wc -l
```

**PowerShell 5.1:**
```powershell
$env:GOWORK='off'
go test -v .
Push-Location ..\nektar-core; go test -v -run TestArch .; Pop-Location
Push-Location ..\nektar-memory; go test -v -run TestArch .; Pop-Location
$env:GOOS='js'; $env:GOARCH='wasm'; (go list -tags nektar_lite -deps ./cmd/verifywasm).Count; Remove-Item Env:GOOS,Env:GOARCH
```

Also inspect for gaps `arch_test.go` does **not** catch (current baseline `TestArch*` counts: `nektar` = `10` incl. `TestArchNoOffThesisPackagesReintroduced`, `nektar-core` = `5`, `nektar-memory` = `4`):
- Compare `nektar-core/arch_test.go`'s `allowedPrivateKeyPkgs` (`core`, `wallet`, `bstack`, `contracts`, `module`) against README/AGENTS prose claiming "sole custody in `wallet`".
- Compare `.golangci.yml` rules across all 3 repos (stale `depguard` paths like `internal/core`, disabled linters like `nilerr`/`contextcheck` in `nektar-memory/ci.yml`).
- Check `TestMetricsAlertsParity` (`ops/alerts.yml` vs `nektar/internal/server` metrics) and OpenTofu/Caddy/DNS parity (`deploy/iac/`).

---

## 4. Cross-repo contract parity (`S13`)

Inspect every runtime boundary where repos talk without a shared Go import:

1. **`nektar-memory/internal/judgebridge` ↔ `nektar/internal/server`:** list every HTTP route, method, auth header, JSON field, status code, and receipt/error shape assumed by `judgebridge` and match line-for-line against `nektar/internal/server`.
2. **Companion autostart (`nektar` ↔ `nektar-memory`):** inspect `companion_autostart` logic, binary lookup, `NEKTAR_NO_MEMORY`, default port (`:18422`), data-dir/lock isolation (`instance.lock`), and Windows child-process cleanup.
3. **Shared `nektar-core` hooks & types:** check whether `nektar` (`internal/judge`) and `nektar-memory` (`internal/service`) duplicate wrappers or diverge in `memengine.Service` configuration, SQLite pragmas, `SpendGuard` defaults, or anchor cadence.
4. **Hub & federation contracts:** `POST /v1/notarize/root`, BRC-88 GASP sync, `BBOX_OFFICES` (`nektar_cjfgyopwmq` / `nektar_lkzvmbwrnv` / `nektar_vbssaqkmyh`), `OVERLAY_AUTO_MIGRATE_PEBBLE`.
5. **Artifact & release parity:** compare `contracts/src/*.runar.go` vs compiled artifacts in `nektar-core/contracts/artifacts/*.json{,.gz}`, `./cmd/verifywasm` (`-tags nektar_lite`) WASM import-graph/parity gates, and `release.yml` vs `deploy.yml` (tags, checksums, Ed25519, Cosign, rollback units).

**Bash:**
```bash
# Env var usage across all 3 repos (spot shared/conflicting NEKTAR_* contracts)
rg -o 'NEKTAR_[A-Z0-9_]+' cmd/ internal/ deploy/ ../nektar-core/ ../nektar-memory/cmd/ ../nektar-memory/internal/ --glob '!*_test.go' | sort | uniq -c | sort -rn
# Cross-repo HTTP route mentions in judgebridge vs nektar server
rg -n '"/v1/' ../nektar-memory/internal/judgebridge/ internal/server/ --glob '!*_test.go'
```

**PowerShell 5.1:**
```powershell
Select-String -Path (Get-ChildItem cmd,internal,deploy,..\nektar-core,..\nektar-memory\cmd,..\nektar-memory\internal -Recurse -Include *.go,*.yml,*.sh,*.ps1 | Where-Object { $_.Name -notlike '*_test.go' }) -Pattern 'NEKTAR_[A-Z0-9_]+' -AllMatches |
  ForEach-Object { $_.Matches.Value } | Group-Object | Sort-Object Count -Descending | Format-Table Count,Name -AutoSize
Select-String -Path (Get-ChildItem ..\nektar-memory\internal\judgebridge,internal\server -Recurse -Filter *.go | Where-Object { $_.Name -notlike '*_test.go' }) -Pattern '"/v1/'
```

---

## 5. Hotspots — churn × size (Tornhill) & temporal coupling

Run inside each repo (`nektar`, `../nektar-core`, `../nektar-memory`).

**Bash:**
```bash
# Top churn files (last 6 months)
git log --since="6 months ago" --format="@@@%H" --numstat -- cmd internal \
  | awk '/^@@@/{next} NF==3 && $3 ~ /\.go$/ && $3 !~ /_test\.go$/{n[$3]++} END{for(f in n) print n[f], f}' \
  | sort -rn | head -25

# Temporal coupling (files changing together without an import edge)
git log --since="6 months ago" --name-only --format="@@@%H" -- cmd internal \
  | awk '/^@@@/{if(c>1)for(i in s)for(j in s)if(i<j)p[i"|"j]++;delete s;c=0;next}
         $1 ~ /\.go$/ && $1 !~ /_test\.go$/{s[$1]=1;c++} END{for(k in p)print p[k],k}' \
  | sort -rn | head -20

# Patch stratigraphy (fix-density >= 4 commits)
git log --since="6 months ago" --format="@@@%s" --name-only -- cmd internal \
  | awk '/^@@@/{s=tolower($0); f=(s ~ /fix|bug|regress|patch|broke|harden/);next}
         $1 ~ /\.go$/ && $1 !~ /_test\.go$/{n[$1]++; if(f)fx[$1]++}
         END{for(k in n) if(n[k]>=4) printf "%d/%d %.0f%% %s\n", fx[k]+0, n[k], 100*fx[k]/n[k], k}' \
  | sort -rn | head -20
```

**PowerShell 5.1 (churn count without awk):**
```powershell
git log --since="6 months ago" --name-only --pretty=format: -- cmd internal |
  Where-Object { $_ -match '\.go$' -and $_ -notmatch '_test\.go$' } |
  Group-Object | Sort-Object Count -Descending | Select-Object -First 25 Count,Name
```

*(Note: for `nektar-core`, pass `.` instead of `cmd internal` because packages sit at repo root.)*

---

## 6. Ambient coupling, timers & runtime census (`F1–F12`)

Run across all three repos to feed Phase 2 Pass B (`failure-modes.md`).

**Bash:**
```bash
ROOTS="cmd/ internal/ ../nektar-core/ ../nektar-memory/cmd/ ../nektar-memory/internal/"
# SQLite & filesystem state surfaces
rg -n 'sql\.Open|modernc\.org/sqlite|os\.WriteFile|os\.OpenFile|LockFileEx|Flock' $ROOTS --glob '!*_test.go'
# Goroutines (verify ctx cancellation + WaitGroup/ownership)
rg -n '\bgo\s+(func|[a-zA-Z_])' $ROOTS --glob '!*_test.go'
# Timers, sleeps & polling (classify retry vs event-substitute vs substrate)
rg -n 'time\.Sleep|time\.NewTicker|time\.After|time\.NewTimer' $ROOTS --glob '!*_test.go'
# Swallowed errors on money/store/crypto/anchor paths
rg -n '^\s*_\s*=\s*|,\s*_\s*:?=' $ROOTS --glob '!*_test.go'
# Unbounded maps in long-lived structs
rg -n 'make\(map\[' $ROOTS --glob '!*_test.go'
# Lifecycle, shutdown & subprocess execution
rg -n 'signal\.Notify|Shutdown\(|Close\(\)|Stop\(\)|exec\.Command' $ROOTS --glob '!*_test.go'
# Recovery & reconciliation paths
rg -n 'Reconcile|Recover|Pending|Uncertain|UnFail|Rollback|Halt' $ROOTS --glob '!*_test.go'
```

**PowerShell 5.1 (pattern helper for any regex above):**
```powershell
$files = Get-ChildItem cmd,internal,..\nektar-core,..\nektar-memory\cmd,..\nektar-memory\internal -Recurse -Filter *.go |
  Where-Object { $_.Name -notlike '*_test.go' -and $_.FullName -notmatch 'testdata|ui_dist' }
# Swap -Pattern for each census line above:
Select-String -Path $files -Pattern 'sql\.Open|os\.WriteFile|LockFileEx|Flock'
Select-String -Path $files -Pattern 'time\.Sleep|time\.NewTicker|time\.After|time\.NewTimer'
Select-String -Path $files -Pattern 'Reconcile|Recover|Pending|Uncertain|UnFail|Rollback|Halt'
```

---

## 7. CI, security & fleet verification parity

Inspect (and run selectively when validating claims, always with `GOWORK=off`):
- `nektar/.github/workflows/{ci,release,deploy,regtest}.yml` (note: `goda weight`, `deadcode`, 120 MiB linux binary budget, `gauntlet`, fuzz smoke, `crypto-scan.mjs`, `govulncheck`, `gitleaks`, `preflight`, OpenTofu 4 stacks + Caddy/DNS parity)
- `nektar-core/.github/workflows/ci.yml` (check if missing `govulncheck` differences, `race`, cross-compile smoke, or `goleak` tests)
- `nektar-memory/.github/workflows/ci.yml` (check disabled linters `nilerr,contextcheck`, scaling/1M-token soak, cross-compile smoke)
- `ops/alerts.yml` (all 16 alert rules — verify thresholds match live metrics & recovery runbooks)

Any invariant the 3-repo architecture depends on that CI does not enforce is an `S2` finding.

---

## 8. Concept census (architectural duplication) & `debt-hunter` handoff

At architectural altitude, check where the **same domain contract** is implemented independently across repos or packages:
- HTTP client construction & SSRF / DNS-rebinding guards (`SafeHTTPClientForNetwork`, loopback `Host` check, `MaxBytesReader`)
- BEEF / BRC-29 / BRC-104 / BRC-105 / BRC-181 verification & `SpendGuard` reservation paths
- Auth token loading & `ConstantTimeCompare` (`operator-token`, `http-token`, HMAC checkout)
- Retry / backoff / circuit-breaker loops (`gobreaker`, `cenkalti/backoff`, custom tickers)
- Offline archive / receipt verification (`nektar-core/archive`, `nektar-core/receipt`, `nektar/internal/verifycore`, `cmd/verifywasm`)

For line-level `deadcode`, `dupl` clone clusters, orphaned SQLite tables/KV keys, migration ghosts, and `go fix -diff ./...`, hand off to **[`debt-hunter`](../../debt-hunter/SKILL.md)**.
