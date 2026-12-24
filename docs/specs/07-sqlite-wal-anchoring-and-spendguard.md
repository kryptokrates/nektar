---
subsystem: nektar-core/{store,memengine,core}
status: calibrated
owner: founder
updated: 2026-12-22
---

# Substrate Seam: SQLite WAL Storage, Crash-Safe Timestamping & `SpendGuard` — Intent & 3am Spec Card

*Product terms (Timestamping, Live Oracle): `00` §8. `SpendGuard` = fail-closed breaker capping sats per tx / UTC day.*

## User Story (Why You'd Care)

- **Who:** Your local daemon runs 24/7, saving agent memories, **Timestamping** 32-byte roots every 20 seconds, and optionally paying sats for **Live Oracles**.
- **Pain:** A power loss, `kill -9`, NTP clock jump, or runaway agent loop can corrupt local SQLite, orphan an on-chain anchor UTXO, or drain a funded BSV wallet.
- **Outcome:** Single-writer SQLite WAL + pre-broadcast `pending_anchors` + fail-closed `SpendGuard` daily/per-tx caps guarantee crash-recoverable state and bounded satoshi spend even across crashes and clock skews.

## Goal (Plain-English Why)

Provide the crash-safe persistence and satoshi-safety floor underneath every Nektar binary: zero-CGO SQLite WAL with lock-free concurrent readers, two-phase `pending_anchors` recovery around network broadcasts, and a fail-closed `SpendGuard` circuit breaker that blocks corrupt journals, kill switches, and cap overruns before any satoshi leaves the machine.

## Hard Invariants (Must Never Break)

- **I1 — Single-Writer Immediate WAL + Isolated Read Pool:** One writer connection serializes commits; readers use a separate read-only pool; file permissions are hardened; migrations are atomic.
  - Mechanism: `store.Open` (`nektar-core/store/db.go:168`) opens `nektar.sqlite` with `_txlock=immediate`, `journal_mode(WAL)`, `MaxOpenConns(1)` writer (`:197`) + `mode=ro&_pragma=query_only(ON)` reader pool (`:212`), hardens ACLs on `.sqlite`/`-wal`/`-shm` (`:208`), and runs `GuardAndSnapshotSQLite` + `RunAtomicMigrationTx` (`:389-396`).
- **I2 — Lock-Split & Pre-Broadcast `pending_anchors` Crash Recovery:** Slow network broadcasts never starve writes, and durable intent survives `kill -9`.
  - Mechanism: `Service.AnchorShard` (`nektar-core/memengine/memory_anchor.go:488`) serializes on `lockAnchor(shard)` and releases `lockShard(shard)` before sponsor-relay HTTP (`:495, 554, 612`) so **Timestamping** never starves `Remember`/`Adjudicate`/`nektar gate`; wallet-funded anchors `SavePendingAnchor` (`:575`) *before* building/broadcasting and retain the row on `ErrBroadcastUnknown` (`:616`) for `checkExistingPendingAnchor` (`:42`) restart reconciliation.
- **I3 — 5-Minute Undo Grace Hold Before Timestamping:** Auto-captured notes inside their undo grace window are excluded from anchor batches so `nektar undo` can cleanly retract them before their fingerprint is on-chain.
  - Mechanism: `filterAnchorableFragments` (`nektar-core/memengine/memory_anchor.go:418`) honors `SetAnchorHoldCheck` (`:409`).
- **I4 — Fail-Closed `SpendGuard` Journal, Kill Switch & Monotonic UTC Day Floor:** Corrupt journals block ALL spends; the kill switch halts instantly; NTP steps and midnight straddles can't reset daily caps.
  - Mechanism: `NewSpendGuard` (`nektar-core/spendguard/spendguard.go:234`) defaults to `10,000` sats max fee/tx + `100,000` sats/day (`:19-21`); unreadable/empty/malformed `spend-guard.json` sets `corruptErr` (`ErrSpendStateCorrupt`, `nektar-core/spendguard/spendguard_journal.go:35-40, 112`) blocking all spends; `KillSwitchActive` (`spendguard.go:168`) honors `NEKTAR_KILL_SWITCH=1` or `<dataDir>/KILL` (incl. `~/.nektar/KILL`, `:180`); `loadNDJSON` (`spendguard_journal.go:122`) enforces a monotonic `dayKey` floor while carrying forward active pre-midnight reservations.
- **I5 — Two-Sided Time Bounds, Honest Finality Latency & Long-Horizon Evidence Renewal:** Writes carry a cryptographic lower bound plus a settled upper bound; finality labels never misrepresent pending or orphaned anchors; aging archives can be renewed.
  - Mechanism: cached PoW-verified tip (`NotBeforeHeight`, `NotBeforeBlockHash`) in signed `Provenance` as lower bound + settled anchor block as upper bound (`NotBeforeHeight > BlockHeight` fails closed); verifiers distinguish `local_signed` (naming pending 5-min undo grace / 20-second Hub batch latency), `mempool_accepted`, `block_settled`, `reorged_orphaned` (`REFUSED-REORGED-BRANCH` whenever a BUMP disagrees with the tracked PoW chain); aging `.zip` archives support `evidence_renewal` envelopes (`.nektar/renewals.json` wrapping `.nektar/prior-archive.zip` intact under a fresh signature/anchor).

## Silent Trade-Offs ("Why Not X?")

- **Append-Only NDJSON Spend Journal over Whole-File JSON Rewrites (`spendguard.go:108`):** Rewriting full JSON on every micropayment caused `O(N^2)` disk churn; `spendLogEntry` appends `O(1)` lines while keeping transparent read migration from legacy snapshots (`loadLegacySnapshot`, `spendguard_journal.go:62`).
- **64 MiB WAL Auto-Escalation (`store/db.go:244`):** `CheckpointWAL` uses non-blocking `PASSIVE` checkpoints normally and escalates to `RESTART` only if `.sqlite-wal` exceeds `64 MiB`, preventing VPS disk exhaustion without stalling readers.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** SQLite layout/WAL, anchor batches & `pending_anchors` recovery, the spend journal and caps.
- **Must NOT touch:** Wallet signing/broadcast internals (custody) or rule semantics (card `02`).
- **At the wall:** If a change alters what is spent or signed, stop and escalate — this is a money path.

## Execution Spine (Wallet-Funded Anchor Batch)

1. **Snapshot Under Shard Lock:** `AnchorShard` (`memengine/memory_anchor.go:488`) acquires `lockAnchor` + `lockShard`, filters grace-held fragments (`:518`), computes Merkle `root`, chained `Rp`, `MmrRoot`, and `nextStateQ` (`:530-536`).
2. **Pre-Broadcast Durable Intent:** Reconciles any prior `pending_anchors` (`:542`), signs batch authorship (`:568`), and writes `SavePendingAnchor` (`:575`) to SQLite WAL.
3. **SpendGuard-Checked Build & Broadcast:** Calls `buildAnchorTx` (`:603`) → wallet reserves budget in `SpendGuard` (`spendguard.go:124`), broadcasts, or falls back to zero-sat Hub sponsor relay (`:605-613`) after releasing `lockShard`.
4. **Crash / Unknown Exit:** On `ErrBroadcastUnknown` (`:616`) or `SIGKILL` post-broadcast, `pending_anchors` stays on disk and reconciles deterministically on the next `AnchorShard` / startup pass.

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|All wallet broadcasts fail with `spendguard: persisted state file corrupt`|`spendguard/spendguard_journal.go:13` & `<dataDir>/spend-guard.json`|Inspect tail line of `spend-guard.json` for partial disk-full truncation; never delete without checking today's wallet tx history|
|Emergency runaway-spend stop needed immediately|`~/.nektar/KILL` or `NEKTAR_KILL_SWITCH=1` (`spendguard.go:168`, `cmd/nektar/main.go:624`)|Touch `~/.nektar/KILL` (halts all profiles immediately without restarting daemons)|
