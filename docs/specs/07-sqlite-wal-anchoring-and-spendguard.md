---
subsystem: nektar-core/{store,memengine,core}
status: calibrated
owner: founder
updated: 2026-12-22
---

# Substrate Seam: SQLite WAL Storage, Crash-Safe Timestamping & `SpendGuard` — Intent & 3am Spec Card

## User Story (Why You'd Care)

- **Who:** Your local daemon runs 24/7, saving agent memories, **Timestamping** 32-byte roots every 20 seconds, and optionally paying sats for **Live Oracles**.
- **Pain:** A power loss, `kill -9`, NTP clock jump, or runaway agent loop can corrupt local SQLite, orphan an on-chain anchor UTXO, or drain a funded BSV wallet.
- **Outcome:** Single-writer SQLite WAL + pre-broadcast `pending_anchors` + fail-closed `SpendGuard` daily/per-tx caps guarantee crash-recoverable state and bounded satoshi spend even across crashes and clock skews.

## Goal (Plain-English Why)

Provide the crash-safe persistence and satoshi-safety floor underneath every Nektar binary: zero-CGO SQLite WAL with lock-free concurrent readers, two-phase `pending_anchors` recovery around network broadcasts, and a fail-closed `SpendGuard` circuit breaker that blocks corrupt journals, kill switches, and cap overruns before any satoshi leaves the machine.

## Hard Invariants (Must Never Break)

- **I1 — Single-Writer Immediate WAL + Isolated Read Pool:** `store.Open` (`nektar-core/store/db.go:168`) opens `nektar.sqlite` with `_txlock=immediate`, `journal_mode(WAL)`, `MaxOpenConns(1)` on the writer (`:197`) plus a separate `mode=ro&_pragma=query_only(ON)` reader pool (`:212`), hardens file ACLs on `.sqlite`/`-wal`/`-shm` (`:208`), and runs atomic versioned migrations (`GuardAndSnapshotSQLite` + `RunAtomicMigrationTx`, `:389-396`).
- **I2 — Lock-Split & Pre-Broadcast `pending_anchors` Crash Recovery:** `Service.AnchorShard` (`nektar-core/memengine/memory_anchor.go:488`) serializes network broadcasts on `lockAnchor(shard)` and releases `lockShard(shard)` before slow sponsor-relay HTTP calls (`:495, 554, 612`) so **Timestamping** never starves `Remember` / `Adjudicate` / `nektar gate`. For wallet-funded anchors, `SavePendingAnchor` (`:575`) persists batch intent *before* building/broadcasting, and retains the row on `ErrBroadcastUnknown` (`:616`) so `checkExistingPendingAnchor` (`:42`) reconciles on restart.
- **I3 — 5-Minute Undo Grace Hold Before Timestamping:** `filterAnchorableFragments` (`nektar-core/memengine/memory_anchor.go:418`) excludes auto-captured notes still inside their 5-minute Undo grace window (`SetAnchorHoldCheck`, `:409`) so `nektar undo` can cleanly retract accidental auto-saves before their fingerprint is timestamped on-chain.
- **I4 — Fail-Closed `SpendGuard` Journal, Kill Switch & Monotonic UTC Day Floor:** `NewSpendGuard` (`nektar-core/core/spendguard.go:234`) defaults to `10,000` sats max fee/tx and `100,000` sats/day (`:19-21`). An unreadable, empty, or malformed `spend-guard.json` sets `corruptErr` (`ErrSpendStateCorrupt`, `nektar-core/core/spendguard_journal.go:35-40, 112`) blocking **all** spends fail-closed; `KillSwitchActive` (`spendguard.go:168`) halts spends immediately on `NEKTAR_KILL_SWITCH=1` or `<dataDir>/KILL` (including parent `~/.nektar/KILL`, `:180`); and `loadNDJSON` (`spendguard_journal.go:122`) enforces a monotonic UTC `dayKey` floor while carrying forward active pre-midnight reservations so neither backward NTP clock steps nor midnight straddles reset daily caps.
- **I5 — Two-Sided Time Bounds, Honest Finality Latency & Long-Horizon Evidence Renewal:** Online writes record the cached PoW-verified BSV chain tip (`NotBeforeHeight`, `NotBeforeBlockHash`) in signed `Provenance` as a zero-latency cryptographic **lower bound**, paired with the settled anchor block as the **upper bound** (inverting `NotBeforeHeight > BlockHeight` fails closed). Offline and online verifiers explicitly distinguish `local_signed` (naming pending 5-minute undo grace / 20-second Hub batch latency), `mempool_accepted`, `block_settled`, and `reorged_orphaned` (`REFUSED-REORGED-BRANCH` whenever a BUMP disagrees with the tracked PoW chain — never presenting an orphaned branch as settled). Aging `.zip` archives support RFC-4998-style `evidence_renewal` envelopes (`.nektar/renewals.json` wrapping `.nektar/prior-archive.zip` intact under a fresh signature/anchor).

## Silent Trade-Offs ("Why Not X?")

- **Append-Only NDJSON Spend Journal over Whole-File JSON Rewrites (`spendguard.go:108`):** Rewriting full JSON on every micropayment caused `O(N^2)` disk churn; `spendLogEntry` appends `O(1)` lines (`res`, `commit`, `cancel`, `rec`, `refund`, `roll`) while keeping transparent read migration from legacy snapshots (`loadLegacySnapshot`, `spendguard_journal.go:62`).
- **64 MiB WAL Auto-Escalation (`store/db.go:244`):** `CheckpointWAL` uses non-blocking `PASSIVE` checkpoints during normal operation and escalates to `RESTART` only if `.sqlite-wal` exceeds `64 MiB`, preventing VPS disk exhaustion without stalling readers.

## Execution Spine (Wallet-Funded Anchor Batch)

1. **Snapshot Under Shard Lock:** `AnchorShard` (`memengine/memory_anchor.go:488`) acquires `lockAnchor` + `lockShard`, filters grace-held fragments (`:518`), computes Merkle `root`, chained `Rp`, `MmrRoot`, and `nextStateQ` (`:530-536`).
2. **Pre-Broadcast Durable Intent:** Reconciles any prior `pending_anchors` (`:542`), signs batch authorship (`:568`), and writes `SavePendingAnchor` (`:575`) to SQLite WAL.
3. **SpendGuard-Checked Build & Broadcast:** Calls `buildAnchorTx` (`:603`) → wallet reserves budget in `SpendGuard` (`spendguard.go:124`), broadcasts, or falls back to zero-sat Hub sponsor relay (`:605-613`) after releasing `lockShard`.
4. **Crash / Unknown Exit:** On `ErrBroadcastUnknown` (`:616`) or `SIGKILL` post-broadcast, `pending_anchors` stays on disk and reconciles deterministically on the next `AnchorShard` / startup pass.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| All wallet broadcasts fail with `spendguard: persisted state file corrupt` | `core/spendguard_journal.go:13` & `<dataDir>/spend-guard.json` | Inspect tail line of `spend-guard.json` for partial disk-full truncation; never delete without checking today's wallet tx history |
| Emergency runaway-spend stop needed immediately | `~/.nektar/KILL` or `NEKTAR_KILL_SWITCH=1` (`spendguard.go:168`, `cmd/nektar/main.go:624`) | Touch `~/.nektar/KILL` (halts all profiles immediately without restarting daemons) |
