# nektar — Cockpit Checklist & Guardrails

**North Star ([`docs/specs/00-product-thesis.md`](docs/specs/00-product-thesis.md) · [`01-system-blueprint.md`](docs/specs/01-system-blueprint.md)):** *One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.* Local **Memory & Rules** across `Claude Code`, `Cursor`, `Codex`, `Gemini`, and 24/7 assistants (`Hermes`, `OpenClaw`) via local MCP + pre-tool-call hooks (headline wedge; never an LLM API traffic proxy); the piracy-free BSV **Live Oracle** exchange is an optional **creator expansion** kept out of headlines (`nektar` + `../nektar-core` + `../nektar-memory`, pure Go 1.27, `CGO_ENABLED=0`, formal proofs in [`docs/PROOFS.md`](docs/PROOFS.md)). **Rules** (`mangle-go`) guard **Memory** outside the LLM — **do not** reintroduce removed off-thesis crypto-banking packages (`internal/{vault,spendpolicy,capmanifest,automaton}`) without explicit founder approval (`TestArchNoOffThesisPackagesReintroduced`).

## 1. One-Word Zones, Trust Boundary & Honesty Invariants

- **Use one-word Access Zones (`Context` · `Public` · `Vault`) in user docs & UX:** **`Context`** (wire `25`, `context`, default private AI memory shared across connected local agents & human-editable; accepts legacy `working_memory`), **`Public`** (wire `0`, `public`, safe for MemoryPackets & base Rule bans), and **`Vault`** (wire `80`, `vault`, isolated `[!LOCK]` / `bsecret://` secrets separated from the Memory feed; accepts legacy `locked_vault`).
- **Fragment-centric truth (zero file/sidecar split-brain):** Immutable, hash-addressed **Memory Fragments** (`space#seq`, `HDP`, Access Zone, Domain, Epoch, `Refines` DAG edges) are the single unit of truth across storage, rules, sync, and clients. SQLite secondary/KV tables are disposable rebuildable projections; files are strictly one-way edges (`ingest` in, `readOnlyChmod` `materialize` out to a separate folder). Never gate governance, quarantine, or Secret Door harvesting on caller-chosen `Path`.
- **Zero probabilistic logic inside the trust boundary:** One canonical `codeberg.org/TauCeti/mangle-go` engine powers CLI, server, and `internal/verifycore` (zero LLM calls, zero embeddings, zero `net/http` in L0–L2 formal/offline packages — enforced by `arch_test.go`).
- **Three formal outcomes only:** `PROVEN` (full derivation + Merkle proofs), `DENIED` (base `Public`-zone prohibition proof; higher zones never bypass base bans), or `UNPROVABLE` (hard silence — label partial receipts as *"Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)"*; never omit `TruthNote`).
- **Never fabricate receipts or hosted links:** Only emit `nektarr1.*` tokens literally returned by `adjudicate`/`verify`. Never link to retired hosted verifier URLs (verify offline via `nektar-lawbook/json` snapshots, `.receipt.json`, `MemoryPacket` JSON, the local Nektar app, or `GET /v1/verify/{tok}`).
- **Selective disclosure, not ZK:** Proofs establish *recorded + unaltered + derivable from the locked archive*, never real-world truth of external axioms.
- **Scoped JSON audit exports & offline checks:** Commercial `.zip` selling and Community Pools are intentionally removed (BSV commerce uses Live Pay-Per-Answer `BRC-105` Oracles — zero copy-piracy). Cross-user fragment transfers use ONLY the canonical transaction-style **`MemoryPacket`** (`nektar-memory-packet`, preserving immutable Origin + per-fragment `TransferHop` chains + `OriginHash` leaf binding; `.receipt.json` is strictly verify-only). Offline `KeyRing`-scoped JSON Rules exports (`nektar-lawbook/json`) omit node-global `PolicyDAG` rules; `VerifyLawBookJSON` enforces `ValidateLatticeMonotonicity` + `CheckOntologyConsistency` offline.
- **Keyless evaluation & custody:** `EvaluateLawBookWithKeyRing` holds **zero** wallet/master-key reference (`KeyRing` bounds `MinEpoch..MaxEpoch`). Raw private keys stay confined to `nektar-core` allowlisted custody packages (`wallet` primary; `core`, `bstack`, `contracts`, `module` low-level helpers per `nektar-core/arch_test.go`).

## 2. Build, Purity & CI Gates

- **Build & test:** `CGO_ENABLED=0 go build -o nektar ./cmd/nektar` · `go vet ./...` · `go test -race ./...` *(Linux/CI `CGO_ENABLED=1`; Windows zero-CGO: `go test -count=1 ./...`)*
- **Fitness & lint gates:** `go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .` · `golangci-lint run --new-from-rev=origin/master ./...` (`0` new issues; production files `<= 750` LOC)
- **Standalone CI parity:** Always verify with **`GOWORK=off`** before tagging/pushing so `../go.work` never masks unreleased `nektar-core` drift.
- **Offline verifier purity (when touching `reasoning`, `policy`, `render`, or `verifycore`):**
  `go test -v -run "TestArchVerifyCoreImportGraphFrozen" .`
  `go test -v -run "TestVerifycoreImportFence" ./internal/verifycore`

## 3. Operational & Windows Test Traps (Earned Friction)

- **Live-daemon CLI routing:** Mainnet defaults to `~/.nektar/main` (`127.0.0.1:18420`; `--testnet` uses `~/.nektar/test`, `:18430`). CLI state/backup commands MUST check `detectDaemon(...)` and delegate over loopback HTTP when `nektar up` holds `instance.lock` — never call `openRuntime(...)` unconditionally.
- **Loopback HTTP hardening (`:18420` & `:18422`):** Enforce loopback `Host` header checks (`403` on DNS rebinding), loopback-gated CORS, and outer `http.MaxBytesReader` caps.
- **Windows E2E lock trap:** Pass `NEKTAR_NO_MEMORY=1` in isolated `nektar serve` E2E tests on Windows so `companion_autostart` does not spawn an untracked `nektar-memory.exe` locking `t.TempDir()`.
- **GitHub Push Protection (`GH013`):** Never write literal synthetic secret prefixes (`"sk-" + "proj-..."`, `"sk_" + "live_..."`, `"ghp_" + ...`, `"AKIA" + ...`) in test literals — construct them dynamically.
- **Plain-English UX:** Lead READMEs, `site/index.html`, and default CLI help with concrete user value, keeping protocol/crypto internals in `<details>` or advanced help (`docs/ARCHITECTURE.md`).
