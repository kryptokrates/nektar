---
subsystem: nektar-core/{store,memengine,spendguard,core} + nektar-memory/internal/judgebridge + nektar/internal/{verdictstore,offers}
altitude: L2-behavioral
tier: core-plus-expansion
status: calibrated
owner: founder
updated: 2026-12-25
---

# Daemon Runtime, SQLite WAL, Timestamping & Optional Creator Oracles

*Behavioral contract for Part A (always-on `$0` local daemon pairing, crash-safe SQLite WAL, and 20s 0-sat Timestamping) and Part B (optional `SpendGuard` satoshi circuit breaker and `BRC-105` Live Oracles). Product terms: [`00` §5](00-product-thesis.md#5-canonical-glossary); system context: [`01`](01-system-blueprint.md).*

## 1. Goal

Unite decoupled **Rules** (`nektar`, `127.0.0.1:18420`) and **Memory** (`nektar-memory`, `127.0.0.1:18422`) processes into one zero-contention local runtime backed by crash-safe SQLite WAL and free non-blocking **Timestamping** — while gating optional creator **Live Oracles** and wallet spends behind fail-closed `SpendGuard` caps, anti-replay payment binding, and global fraud-proof circuit breakers.

## 2. Behavioral Contracts

### Part A — Always-On Local Runtime, SQLite WAL & Free Timestamping (`$0`, No Wallet)

- **Loopback Daemon Pairing & Cross-Network Isolation (`:18420` ↔ `:18422`):**
  - `nektar up` writes atomic `0600` PID-checked discovery files (`daemon.json` and non-ephemeral `~/.nektar/active-daemon.json`) and auto-starts `nektar-memory` strictly on `127.0.0.1` with `-require-judge-gate` armed by default, scrubbing `NEKTAR_HTTP_TOKEN` and `NEKTAR_OPERATOR_TOKEN` from child process environments.
  - Both daemons reject non-loopback `Host` headers (`403` DNS-rebinding guard), gate CORS to loopback, enforce `http.MaxBytesReader` caps, refuse `main` (`:18420`) vs `testnet` (`:18430`) profile mismatches (`ErrCrossNetworkArtifact`), and break cross-daemon proof-verification recursion via `X-Nektar-No-Companion-Forward: 1`.
  - When `nektar up` holds `instance.lock`, CLI state/backup commands detect the live daemon and delegate over loopback HTTP rather than opening SQLite directly.
- **Single-Writer SQLite WAL & Rebuildable Projections:**
  - Storage opens `nektar.sqlite` with `_txlock=immediate`, `WAL` mode, `MaxOpenConns(1)` writer, an isolated `mode=ro&_pragma=query_only(ON)` reader pool, hardened file ACLs, pre-migration snapshot guards, and automatic `PASSIVE` → `RESTART` WAL checkpoint escalation above `64 MiB`.
  - Commit, branch, and edge tables are disposable projections deterministically rebuildable from immutable fragments (`fragments.domain` persisted first-class) and content-addressed `mem_objects`.
- **Non-Blocking 20-Second Timestamping & Honest Finality:**
  - Auto-captured notes inside their 5-minute `nektar undo` grace window are withheld from anchor batches.
  - Anchor batching serializes on a dedicated anchor lock and **releases the Space write lock before any Hub HTTP call**, preventing slow networks from starving `Remember`, `Adjudicate`, or `nektar gate`. Wallet-funded anchors persist `pending_anchors` intent *before* broadcast and retain rows on `ErrBroadcastUnknown` / `SIGKILL` for deterministic restart reconciliation.
  - Writes embed the cached PoW-verified chain tip (`NotBeforeHeight`) as a lower time bound (`NotBeforeHeight > BlockHeight` fails closed), commit finite lifecycle control transitions (`halted` terminal sink) + split v5 batch roots (`HeadStepStateQ`, `AdjudicationPostStateRoot`, `SupersededSMTRoot`), and label finality honestly (`local_signed`, `mempool_accepted`, `block_settled`, `reorged_orphaned` → `REFUSED-REORGED-BRANCH`).

### Part B — Optional Satoshi Safety & Creator Live Oracles (`nektar store` Expansion)

- **Fail-Closed `SpendGuard` Circuit Breaker:**
  - Defaults to `10,000` sats max fee/tx and `100,000` sats/UTC-day in an append-only NDJSON journal (`spend-guard.json`). Unreadable, empty, or malformed journals block **all** spends (`ErrSpendStateCorrupt`); `~/.nektar/KILL` or `NEKTAR_KILL_SWITCH=1` halts all profiles immediately before any override check; monotonic UTC day keys prevent NTP clock rollbacks or midnight straddles from resetting daily caps.
- **Piracy-Free `BRC-105` Live Oracles & Global Fraud-Proof Slashing:**
  - Specialist memory stays on the creator's machine (static `.zip` sales and Community Pools are permanently removed).
  - Paid HTTP 402 endpoints validate query syntax and bound caller temporary facts (`MaxCallerQueryFacts = 32`, `input_*`/`req_*`/`case_*` predicates only) **before** charging `x-bsv-payment` (`guard.ParseBEEF`).
  - Every spent `txid` binds durably to one `QueryHash` forever: different queries return `HTTP 409 ERR_PAYMENT_REPLAYED` (`doNotPayAgain: true`), identical retries within 15 minutes return the cached response (`8 MiB` total / `1 MiB` per-body cap), and underpaid/pending exceptions log for reconciliation. Answers evaluate at `<= MaxPublicTier` (default **`Public`**; **`Locked Vault`** always rejected).
  - Any `RulesRoot` mismatch against a published Hub offer or `IssuerSeq` equivocation produces a self-verifying ECDSA `OracleFraudProof`, tripping the buyer's local circuit breaker and broadcasting Hub delisting to protect other buyers before payment.

## 3. Hard Invariants

- **I1 — Loopback-Only Companion Pairing, Token Scrubbing & Loop Breaker:** Companion autostart rejects non-loopback URLs, strips parent auth tokens, arms `-require-judge-gate` by default, blocks cross-network mismatches, and prevents verification ping-pong loops.
  - Chokepoints: `nektar/cmd/nektar` (`startMemoryCompanionAuto`), `nektar/internal/server` (`WriteDaemonInfo`, `DetectAnyLiveDaemon`), `nektar-memory/internal/judgebridge` (`Client.CheckPolicyGate`, `Client.VerifyRemote`).
  - Evidence: `TestStdioBridgeCompanionGracefulOfflineAndLoopbackGuard`, `TestDetectAnyLiveDaemonFindsMainnetAndActivePointer`, `TestCanonicalLocalGateDaemonNetwork`, `TestArchDRYAndPurityBoundaries`.
- **I2 — Single-Writer Immediate WAL & Rebuildable Fragment Projections:** Concurrent writers serialize with zero `SQLITE_BUSY` errors while readers run lock-free, and secondary repo/edge tables rebuild cleanly from immutable fragments.
  - Chokepoints: `nektar-core/store` (`Open`, `DB.RunRepoTx`, `DB.CheckpointWAL`), `nektar-core/memengine` (`RebuildMemRepoProjection`).
  - Evidence: `TestMultiHandleWALConcurrentRunRepoTxZeroBusyErrors`, `TestStoreCRUDAndAnchors`.
- **I3 — Lock-Split Pre-Broadcast `pending_anchors` & 5-Minute Undo Hold:** Network anchoring never holds the Space write lock, excludes grace-window undoable fragments, and recovers cleanly across crashes without double-spending or losing batch lineage.
  - Chokepoints: `nektar-core/memengine` (`Service.AnchorShard`, `Service.SavePendingAnchor`).
  - Evidence: `TestCompactMMRProofAndConsistencyProofAcrossMultiBatch`, `TestStoreCRUDAndAnchors`.
- **I4 — Fail-Closed `SpendGuard` Journal, Kill Switch & Monotonic Day Cap:** Corrupt spend journals or active kill switches (`~/.nektar/KILL` / `NEKTAR_KILL_SWITCH=1`) halt every satoshi broadcast before signing or override checks.
  - Chokepoints: `nektar-core/spendguard` (`NewSpendGuard`, `ErrSpendStateCorrupt`, `ErrKillSwitchEngaged`).
  - Evidence: `TestArchPurityAndKeyCustody`, `TestUnifiedServerRESTA2AProxyPaywallAndDashboard`.
- **I5 — Validate-Before-Charge `BRC-105` Anti-Replay & Self-Verifying `OracleFraudProof` Breaker:** Malformed or rule-injecting queries are rejected pre-payment, replayed `txid`s on altered queries fail with `409 ERR_PAYMENT_REPLAYED`, `Locked Vault` stays unreachable, and equivocating providers trip local + Hub circuit breakers.
  - Chokepoints: `nektar/internal/verdictstore` (`Store.MeteredAdjudicateMiddlewareWithValidator`), `nektar/internal/offers` (`ValidateCallerQueryFactsWithAllowlist`, `Store.TripProvider`), `nektar/internal/judge` (`Service.RecordOracleFraudProof`), `nektar-core/protocol` (`VerifyOracleFraudProof`).
  - Evidence: `TestVerdictStoreBRC105MeteringAndDurableAntiReplay`, `TestBRC105RejectValidateBeforeChargeAndCrossQueryReplay409`, `TestRejectCallerQueryFactRuleInjectionAndCapOverflow`, `TestProviderCircuitBreakerTrippedPersistenceAndReset`, `TestGlobalOracleFraudProofSlashesAcrossBuyers`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Two Loopback Processes Over One Monolith:** Isolating Markdown/UI/hook dependencies in `nektar-memory` keeps `nektar`'s formal verification import graph small and frozen (`TestArchVerifyCoreImportGraphFrozen`), while `nektar up` hides the seam. *(Windows E2E tests pass `NEKTAR_NO_MEMORY=1` so untracked child processes never lock `t.TempDir()`.)*
- **Append-Only NDJSON Spend Log Over Whole-File Rewrites:** Appending `O(1)` lines avoids `O(N^2)` disk churn on micropayments while failing closed on truncated corrupt lines.
- **Owns:** Daemon pairing/discovery, `judgebridge`, SQLite WAL, 20s Timestamping, `SpendGuard`, `BRC-105` Live Oracles & fraud proofs. **Must NOT touch:** Raw private-key construction outside `nektar-core` custody packages (`TestArchKeyCustodyBoundary`) or `Locked Vault` disclosure.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Emergency stop needed for any wallet/oracle spend | `touch ~/.nektar/KILL` (or set `NEKTAR_KILL_SWITCH=1`) | Halts all profiles immediately without daemon restart; audit `spend-guard.json` tail before clearing. |
| Memory writes fail with `policy gate ... failed closed` or `ErrCrossNetworkArtifact` | `nektar status` & `nektar doctor` | Run `nektar up` on matching `--mainnet` / `--testnet` profile so `:18420` and `:18422` pair cleanly. |
