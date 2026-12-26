---
subsystem: nektar-core/{store,memengine,spendguard,core} + nektar-memory/internal/judgebridge + nektar/internal/server
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-26
---

# Daemon Runtime, SQLite WAL, Consensus-Time Clock Anchoring & SpendGuard

*Contract (`arXiv:2506.13246v1` §§3–5, 7, 12) for the `$0` local daemon pair, zero-contention SQLite WAL storage, non-blocking 20s blockchain Clock Anchoring (`NektarAnchor` Oracle of Record), and fail-closed `SpendGuard` circuit breakers on optional direct L1 anchors. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Pair decoupled **Rules** (`nektar`, `127.0.0.1:18420`) and **Memory** (`nektar-memory`, `127.0.0.1:18422`) into one zero-contention SQLite WAL runtime with free non-blocking **Clock Anchoring** committing Merkle state transitions to the blockchain as §5's **Oracle of Record** — while bounding any optional self-funded L1 anchor transactions behind `SpendGuard` caps and an instant kill switch.

## 2. Behavioral Contracts

- **Loopback Daemon Pairing & Network Isolation (`§7`):**
  - `nektar up` writes atomic `0600` PID-checked pointers (`daemon.json`, `~/.nektar/active-daemon.json`) and starts `nektar-memory` on `127.0.0.1` with `-require-judge-gate` armed, stripping `NEKTAR_HTTP_TOKEN` / `NEKTAR_OPERATOR_TOKEN` from child environments.
  - Both daemons reject non-loopback `Host` (`403` DNS-rebinding check), cap bodies with `http.MaxBytesReader`, refuse `main` (`:18420`) vs `testnet` (`:18430`) mismatches (`ErrCrossNetworkArtifact`), coalesce post-`Remember` mirroring via `POST /v1/lawbook/sync-remember-batch`, and proxy loopback `:18420/v1/memory/*` while halting forwarding loops (`X-Nektar-No-Companion-Forward: 1`, `508`).
  - When `nektar up` holds `instance.lock`, CLI commands delegate over loopback HTTP instead of opening SQLite directly.
- **Single-Writer SQLite WAL & Rebuildable Projections:**
  - `nektar.sqlite` opens with `_txlock=immediate`, `WAL`, `MaxOpenConns(1)` writer, `mode=ro&_pragma=query_only(ON)` readers, private ACLs, pre-migration backups, and `PASSIVE` → `RESTART` WAL checkpoints above `64 MiB`.
  - Commit, branch, and edge tables are disposable projections that rebuild deterministically from immutable fragments (`fragments.domain` persisted) and `mem_objects`.
- **Non-Blocking 20s Consensus-Time Clock Anchoring & Honest Finality (`§§3–5, 12`):**
  - The blockchain operates strictly as §5's cryptographic **Oracle of Record** (singleton `NektarAnchor` head-UTXO succession committing Merkle batch roots `R_n` and `StateHash`, never a hosted query paywall).
  - Notes inside the 5m `undo` window stay un-anchored until expired (`--offline` disables outbound Clock Anchoring cleanly).
  - Anchoring holds its own lock and **releases the Space write lock before Hub/L1 HTTP calls**, avoiding `Remember`/`Adjudicate`/`gate` stalls. Direct L1 anchors write `pending_anchors` intent *before* broadcast and retain rows across `ErrBroadcastUnknown` / `SIGKILL`.
  - Batches embed cached PoW chain height (`EmbeddedBHeaderTracker` 144-block BSV DAA with retryable near-tip deferral; `NotBeforeHeight > BlockHeight` fails closed), incremental `AnchorRootMemo` (`O(1)` transition / `O(Δk)` supersession SMT roots), monotonic Merkle-Automaton lifecycle transitions (`halted` sink), and split v5 roots (`HeadStepStateQ`, `AdjudicationPostStateRoot`, `SupersededSMTRoot`), reporting `local_signed`, `mempool_accepted`, `block_settled`, or `reorged_orphaned` (`REFUSED-REORGED-BRANCH`).
- **Fail-Closed `SpendGuard` Breaker (Optional Self-Funded L1 Anchoring):**
  - Default free flows use `$0` Hub-sponsored 32-byte Memory Anchor batches with zero wallet setup. When an operator enables direct self-funded L1 `NektarAnchor` transactions, `SpendGuard` enforces `10,000` sats/tx and `100,000` sats/UTC-day in append-only NDJSON (`spend-guard.json`).
  - Corrupt or empty spend logs abort fail-closed (`ErrSpendStateCorrupt`); `~/.nektar/KILL` or `NEKTAR_KILL_SWITCH=1` halts all signing immediately before override checks; monotonic UTC day keys defeat clock rollbacks.

## 3. Hard Invariants

- **I1 — Loopback Pairing, Token Scrubbing & Loop Breaker:** Autostart enforces loopback, strips secrets, enables `-require-judge-gate`, isolates networks, and halts verify recursion.
  - Chokepoints: `nektar/internal/server` (`App.Handler`, `WriteDaemonInfo`, `DetectAnyLiveDaemon`), `nektar-memory/internal/judgebridge` (`Client.CheckPolicyGate`, `Client.SyncRememberBatch`, `Client.VerifyRemote`).
  - Evidence: `TestStdioBridgeCompanionGracefulOfflineAndLoopbackGuard`, `TestSyncRememberBatchAndCompanionProxyLoopGuard`, `TestDetectAnyLiveDaemonFindsMainnetAndActivePointer`, `TestCanonicalLocalGateDaemonNetwork`, `TestArchDRYAndPurityBoundaries`.
- **I2 — Immediate Single-Writer WAL & Rebuildable Projections:** Writers serialize without `SQLITE_BUSY` while readers run lock-free and projections rebuild from fragments.
  - Chokepoints: `nektar-core/store` (`Open`, `DB.RunRepoTx`, `DB.CheckpointWAL`), `nektar-core/memengine` (`RebuildMemRepoProjection`).
  - Evidence: `TestMultiHandleWALConcurrentRunRepoTxZeroBusyErrors`, `TestStoreCRUDAndAnchors`.
- **I3 — Lock-Split `pending_anchors` & 5m Undo Hold:** Anchoring releases Space write locks before network I/O, skips undoable drafts, and recovers `pending_anchors` across crashes.
  - Chokepoints: `nektar-core/memengine` (`Service.AnchorShard`, `Service.SavePendingAnchor`).
  - Evidence: `TestCompactMMRProofAndConsistencyProofAcrossMultiBatch`, `TestStoreCRUDAndAnchors`.
- **I4 — Fail-Closed `SpendGuard`, Kill Switch & UTC Cap:** Corrupt spend logs or engaged kill switches halt every direct L1 spend before signing or override checks.
  - Chokepoints: `nektar-core/spendguard` (`NewSpendGuard`, `ErrSpendStateCorrupt`, `ErrKillSwitchEngaged`).
  - Evidence: `TestArchPurityAndKeyCustody`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Two Loopback Processes Over Monolith:** Keeping UI/Markdown/hooks in `nektar-memory` keeps `nektar`'s verification import cone frozen (`TestArchVerifyCoreImportGraphFrozen`). *(Windows E2E tests set `NEKTAR_NO_MEMORY=1` so subprocesses do not lock `t.TempDir()`.)*
- **Append-Only NDJSON Over Rewrites:** `O(1)` appends prevent `O(N^2)` churn and fail closed on corrupt tails.
- **Owns:** Daemon pairing, `judgebridge`, SQLite WAL, `NektarAnchor` Oracle-of-Record Clock Anchoring, `SpendGuard`. **Must NOT touch:** raw key custody outside `nektar-core` allowlist (`TestArchKeyCustodyBoundary`), **Vault** exposure, or hosted query paywalls.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Emergency halt for direct L1 anchor spends | `touch ~/.nektar/KILL` (or `NEKTAR_KILL_SWITCH=1`) | Stops all profiles instantly; inspect `spend-guard.json` before clearing. |
| Writes fail (`policy gate ... failed closed` / `ErrCrossNetworkArtifact`) | `nektar status` & `nektar doctor` | Run `nektar up` on matching `--mainnet`/`--testnet` profile. |
