# failure-modes — 3-repo runtime-structure lens

Load for Phase 2's runtime hunt. The static `go list` DAG and cross-repo contract matrix show where failure can travel; this catalog hunts where the **running 3-repo system** breaks under crash, restart, race, lost wakeup, partial failure, saturation, or drift.

## Runtime topology map (build from source before hunting)

Map these seven surfaces across `nektar`, `../nektar-core`, and `../nektar-memory`:

1. **Processes, locks & companion lifecycle**
   - `nektar` (`serve`, `up`, `down`, `gate`, `hub`, `wallet`), `nektar-memory` (`:18422`), optional BSV Desktop `wirewallet` (`:3321`).
   - Kernel advisory locking (`instance.lock` across Linux/macOS/Windows), live-daemon CLI routing (`detectDaemon` vs `openRuntime`), `companion_autostart` child lifecycle (incl. `NEKTAR_NO_MEMORY` and orphan cleanup on Windows/POSIX), and graceful shutdown order across HTTP, SSE, Hub/GASP, batch-anchor flusher, `memengine`, `wallet`, and SQLite handles.
2. **Goroutines, tickers & circuit breakers**
   - 20s debounced batch-anchor flusher (`NEKTAR_ANCHOR_CADENCE_SEC`), uncertain-spend reconcilers, Hub federation & BRC-88 GASP replica sync, ARC broadcaster circuit breakers (`gobreaker`), disk-space circuit breakers, wallet monitors, and SSE/subscription loops.
   - Verify every loop exits on `ctx.Done()` / stop channel and is joined (`WaitGroup` / `goleak`).
3. **Event fabric & cross-process RPC**
   - `nektar-core/eventbus`, Hub SSE & `p2pgasp` mesh sync, BBOX store-and-forward (`BBOX_OFFICES`), `nektar-memory/internal/judgebridge` → `nektar/internal/server` HTTP bridge, MCP `stdio` + `/mcp`, PreToolUse `gate` / `proxy`.
   - Verify backlog cursor pagination, backpressure, timeouts, and error propagation across process boundaries.
4. **Durable vs in-memory state**
   - SQLite WAL files (`nektar.sqlite`, `wallet.sqlite`, `hub.sqlite`, `nektar-memory` DBs), Pebble migration (`OVERLAY_AUTO_MIGRATE_PEBBLE=1`), Git-DAG (`memrepo`), JSON/token files (`spend-guard.json`, `operator-token`, `http-token`, `daemon.json`), and in-memory caches/rate buckets/circuit-breaker states.
   - Ask: **`kill -9` right now** — what does boot believe, and can WAL bloat (`>128 MiB`, `NektarSQLiteWALBloated`) starve checkpoints?
5. **External dependencies & live fleet**
   - Multi-ARC broadcasters & WoC fallback (`NektarARCBreakersOpen`), SPV header witnesses (`NektarSPVHeaderStale`), sponsor treasury (`NektarSponsorReserveLow`), peer hubs (Hetzner EU `:18430/:18432` & `:18420/:18421` ↔ GCP US `:18432` & `:18431`), Caddy TLS edge, `wirewallet` (`:3321`), and GitHub Releases / Cosign / Ed25519 upgrade verification.
6. **The satoshi & formal-verdict paths end-to-end**
   - **Money path:** UTXO selection → `SpendGuard.Reserve` (kill-switch checked **before** `overrideGuard`) → tx build (`NektarAnchor`, `NektarRelayBounty`, BRC-29) → durable pre-broadcast persistence → `Broadcast` / `PostFromBEEF` → uncertain-outcome reconciliation → SPV proof verification (`guard.ParseBEEF` + header root check).
   - **Formal-verdict / Glass Wall path:** `assert_fact` / `commit_rule` (`mangle-go` parser, `predicate_schema/3`, `analysis.Stratify`, L0 prohibition monotonicity, `RunRepoTx`) → `EvaluateLawBookWithKeyRing` (keyless `CLKA v4` `SchemeV4GGM` GGM; legacy `SchemeV3` decode) → `PolicyDAG` `forbid` stratum → `internal/render` Output-as-a-Compiler guard → `nektarr1.*` / `.receipt.json` / `.zip` (`nektar-lawbook-archive/v2`) → identical replay in CLI, server, and `internal/verifycore`.
7. **Deployment, upgrade & rollback path (`deploy.yml`, `release.yml`)**
   - SHA-256 verification, atomic binary swap (`/usr/local/bin/nektar.new` → `nektar`), Caddyfile validation & reload with `.bak` rollback, systemd drop-in mutations (`20-bbox-office.conf`, `30-faucet-serve.conf`), `/readyz` + `/manifest.json` health probes, and rollback on failure.

## Evidence standard (every runtime finding)

| Field | Question |
| --- | --- |
| Owner repo & code path | `<repo>/file:line` read directly in this session |
| Trigger | exact runtime event (crash, 429, duplicate request, restart, network split, skew) |
| Failure path | what the code actually executes next |
| Blast radius | how far money/state/verdict/fleet corruption or stall travels |
| Silence reason | why operators, metrics (`ops/alerts.yml`), or callers miss it |

Then run the **challenge step**: hunt for the preventing lock, SQLite tx, CAS, `SpendGuard` reservation, circuit breaker, `arch_test.go`, or test. Assign confidence:
- **High**: whole path traced across producer & consumer; nothing prevents it.
- **Medium**: mechanism confirmed, trigger plausible, guard unclear or untested.
- **Low**: hypothesis — list under *Hypotheses & Disproved Claims* with the settling check.

## F-Catalog (`F1–F12`)

- **F1. Concurrency & check-then-act:** TOCTOU races across lock/token files, SQLite read-then-write outside a single tx/`RunRepoTx`, concurrent `judge` / `memory` access to shared dirs, unsynchronized struct fields across goroutines, and **non-reentrant mutex self-deadlocks** (e.g., `CommitPolicy` calling `setPolicyDAGNamed` while already holding `s.policyMu`; always extract `*Locked` callees).
- **F2. Ordering & lifecycle:** boot/readiness races (`companion_autostart` racing `:18422`, Hub/GASP starting before Pebble migration completes), unawaited `httpSrv.Shutdown` racing deferred `db.Close()`, SSE handlers pinning `Shutdown`, orphaned `nektar-memory.exe` processes on Windows tests/restarts.
- **F3. Crash & restart recovery:** broadcast before durable persistence (double-spend/double-pay on retry or crash), uncertain reservations stranded or mis-aborted, `pending_anchors` promoted prematurely or lost on reboot, interrupted `materialize` / `ingest` writes.
- **F4. Lost wakeup & event gaps:** SSE backlog truncation (filtered vs raw cursor), BRC-88 GASP cursor skew or skipped pages between Hetzner EU & GCP US, `eventbus` dropped wakeups, debounced 20s anchor flusher starving on shutdown.
- **F5. Partial failure & silence:** swallowed errors (`_ =`, `_, _ =`) on durable mutations, anchor save, shred/redaction (`goredact`), or `judgebridge` calls; mid-batch broadcast aborting already-sent txids; transient 429/5xx smeared into `NotFound` or `UNPROVABLE`; corrupt SPV/receipt silently downgraded; `render` transition-guard bypass silently accepted; **`NEKTAR_OFFLINE=1` bypasses** silently disabling required checks; **child-process `os.Environ()` token leaks** (`NEKTAR_OPERATOR_TOKEN`/`API_TOKEN`/`DOCK_TOKEN`).
- **F6. Saturation & unbounded growth:** unbounded `List*` on `/v1/metrics` or admin endpoints, unbounded in-memory maps/caches/rate buckets, SQLite WAL bloat from long-running readers starving checkpoints, disk exhaustion before circuit breaker trips, large Mangle derivation / `shellcanon` AST / 1M-token memory DoS.
- **F7. External dependency & cross-repo failure:** trusting unverified ARC/WoC/seller/Hub proofs, missing/reused unary HTTP client timeouts on streaming/GASP RPCs, `http.DefaultClient` leaks, `wirewallet` degraded fallbacks, **`nektar` ↔ `nektar-memory` version skew** breaking `judgebridge` silently.
- **F8. State machine & invariant drift:** monotonic states overwritten (e.g., settled/halted → failed), replay windows on BRC-105 payment proofs or `proofgate` `nektarp1.*` headers, wallet UTXO split-brain (`outputs` / `transactions` / `SpendGuard`), `active_fact/3` vs `retracted_key/2` epoch monotonicity gaps, `L0` prohibition monotonicity bypasses.
- **F9. Time & economics assumptions:** UTC midnight boundary bugs (`SpendGuard` daily cap release using `time.Now()` vs reservation timestamp), consensus-time vs wall-clock skew in Mangle/`SchemeV4GGM` epoch bounds, sponsor reserve floor drained under burst (`NEKTAR_SPONSOR_RESERVE_FLOOR_SATS`), unverified payment amount before relay/Live Oracle release.
- **F10. Idempotency & replay:** retried `POST /v1/notarize/root`, BRC-105 HTTP 402 verdict calls, Live Oracle/Community Pool checkout steps, or `judgebridge` writes double-charging/double-anchoring; non-idempotent systemd drop-in or Pebble migration on rollback.
- **F11. State lists & contract constants that drift apart:** hardcoded SQL `status IN (...)` lists across `wallet`/`chain`/`hub`, mismatched `BBOX_OFFICES` across Hetzner/GCP deploy scripts, `ops/alerts.yml` thresholds drifting from runtime config, `nektar-core` error strings parsed across repos instead of typed errors/codes.
- **F12. Restart-durability inventory:** every in-memory map/cache/queue across `nektar`, `nektar-core`, and `nektar-memory` audited for `kill -9` recovery and restart rebuild — plus distinguishing genuine ephemeral caches from state that silently breaks durability/security (e.g., replay nonces, rate-limit buckets, uncertain-spend tracking).
