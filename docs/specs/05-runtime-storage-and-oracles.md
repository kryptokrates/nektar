---
subsystem: nektar-core/{store,memengine,spendguard,core} + nektar-memory/internal/judgebridge + nektar/internal/{verdictstore,offers}
altitude: L2-behavioral
tier: core-plus-expansion
status: calibrated
owner: founder
updated: 2026-12-25
---

# Daemon Runtime, SQLite WAL, Timestamping & Optional Creator Oracles

*Contract for Part A (`$0` local daemon pair, SQLite WAL, 20s Timestamping) and Part B (optional `SpendGuard` circuit breaker and `BRC-105` Live Oracles). Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal

Pair decoupled **Rules** (`nektar`, `127.0.0.1:18420`) and **Memory** (`nektar-memory`, `127.0.0.1:18422`) into one zero-contention SQLite WAL runtime with free non-blocking **Timestamping** — while gating optional creator **Live Oracles** and spends behind `SpendGuard` caps, anti-replay payment binding, and global fraud-proof circuit breakers.

## 2. Behavioral Contracts

### Part A — Always-On Local Runtime, SQLite WAL & Timestamping (`$0`, No Wallet)

- **Loopback Daemon Pairing & Network Isolation:**
  - `nektar up` writes atomic `0600` PID-checked pointers (`daemon.json`, `~/.nektar/active-daemon.json`) and starts `nektar-memory` on `127.0.0.1` with `-require-judge-gate` armed, stripping `NEKTAR_HTTP_TOKEN` / `NEKTAR_OPERATOR_TOKEN` from child environments.
  - Both daemons reject non-loopback `Host` (`403` DNS-rebinding check), cap bodies with `http.MaxBytesReader`, refuse `main` (`:18420`) vs `testnet` (`:18430`) mismatches (`ErrCrossNetworkArtifact`), and halt verify forwarding loops (`X-Nektar-No-Companion-Forward: 1`).
  - When `nektar up` holds `instance.lock`, CLI commands delegate over loopback HTTP instead of opening SQLite directly.
- **Single-Writer SQLite WAL & Rebuildable Projections:**
  - `nektar.sqlite` opens with `_txlock=immediate`, `WAL`, `MaxOpenConns(1)` writer, `mode=ro&_pragma=query_only(ON)` readers, private ACLs, pre-migration backups, and `PASSIVE` → `RESTART` WAL checkpoints above `64 MiB`.
  - Commit, branch, and edge tables rebuild deterministically from immutable fragments (`fragments.domain` persisted) and `mem_objects`.
- **Non-Blocking 20s Timestamping & Honest Finality:**
  - Notes inside the 5m `undo` window stay un-anchored until expired.
  - Anchoring holds its own lock and **releases the Space write lock before Hub HTTP calls**, avoiding `Remember`/`Adjudicate`/`gate` stalls. Paid anchors write `pending_anchors` intent *before* broadcast and keep rows across `ErrBroadcastUnknown` / `SIGKILL`.
  - Batches embed cached PoW chain height (`NotBeforeHeight > BlockHeight` fails closed), monotonic lifecycle transitions (`halted` sink) + split v5 roots (`HeadStepStateQ`, `AdjudicationPostStateRoot`, `SupersededSMTRoot`), reporting `local_signed`, `mempool_accepted`, `block_settled`, or `reorged_orphaned` (`REFUSED-REORGED-BRANCH`).

### Part B — Optional Satoshi Safety & Creator Live Oracles (`nektar store`)

- **Fail-Closed `SpendGuard` Breaker:** Defaults to `10,000` sats/tx and `100,000` sats/UTC-day in append-only NDJSON (`spend-guard.json`). Corrupt/empty logs abort (`ErrSpendStateCorrupt`); `~/.nektar/KILL` or `NEKTAR_KILL_SWITCH=1` halts all spends immediately before overrides; monotonic UTC day keys defeat clock rollbacks.
- **Piracy-Free `BRC-105` Live Oracles & Streaming Channels:** Raw memory stays on the creator's machine (`.zip` sales and Community Pools are removed). Paid HTTP 402 routes validate query syntax (`MaxCallerQueryFacts = 32`, `input_*`/`req_*`/`case_*` only) before charging `x-bsv-payment` (`guard.ParseBEEF`) or off-chain `X-Nektar-Payment-Channel` vouchers (`min(buyer, seller)` countersigned `X-Nektar-Meter-Voucher`). Spent/funding `txid`s bind uniquely (`HTTP 409 ERR_PAYMENT_REPLAYED`, `doNotPayAgain: true`); identical retries hit 15m cache (`8 MiB` total / `1 MiB` item). Evaluation caps at `<= MaxPublicTier` (default `Public`, never `Vault`), any `RulesRoot` or `IssuerSeq` equivocation produces an ECDSA `OracleFraudProof`, and legacy `bdns`/`bweb` Hub modules stay off unless `NEKTAR_HUB_ENABLE_WEB_DNS=1`.

## 3. Hard Invariants

- **I1 — Loopback Pairing, Token Scrubbing & Loop Breaker:** Autostart enforces loopback, strips secrets, enables `-require-judge-gate`, isolates networks, and halts verify recursion.
  - Chokepoints: `nektar/internal/server` (`App.Handler`, `WriteDaemonInfo`, `DetectAnyLiveDaemon`), `nektar-memory/internal/judgebridge` (`Client.CheckPolicyGate`, `Client.VerifyRemote`).
  - Evidence: `TestStdioBridgeCompanionGracefulOfflineAndLoopbackGuard`, `TestDetectAnyLiveDaemonFindsMainnetAndActivePointer`, `TestCanonicalLocalGateDaemonNetwork`, `TestArchDRYAndPurityBoundaries`.
- **I2 — Immediate Single-Writer WAL & Rebuildable Projections:** Writers serialize without `SQLITE_BUSY` while readers run lock-free and projections rebuild from fragments.
  - Chokepoints: `nektar-core/store` (`Open`, `DB.RunRepoTx`, `DB.CheckpointWAL`), `nektar-core/memengine` (`RebuildMemRepoProjection`).
  - Evidence: `TestMultiHandleWALConcurrentRunRepoTxZeroBusyErrors`, `TestStoreCRUDAndAnchors`.
- **I3 — Lock-Split `pending_anchors` & 5m Undo Hold:** Anchoring releases Space write locks before HTTP, skips undoable drafts, and recovers `pending_anchors` cleanly across crashes.
  - Chokepoints: `nektar-core/memengine` (`Service.AnchorShard`, `Service.SavePendingAnchor`).
  - Evidence: `TestCompactMMRProofAndConsistencyProofAcrossMultiBatch`, `TestStoreCRUDAndAnchors`.
- **I4 — Fail-Closed `SpendGuard`, Kill Switch & UTC Cap:** Corrupt logs or kill switches halt every spend before signing or override checks.
  - Chokepoints: `nektar-core/spendguard` (`NewSpendGuard`, `ErrSpendStateCorrupt`, `ErrKillSwitchEngaged`).
  - Evidence: `TestArchPurityAndKeyCustody`, `TestUnifiedServerRESTA2AProxyPaywallAndDashboard`.
- **I5 — Validate-Before-Charge `BRC-105` & `OracleFraudProof` Breaker:** Bad queries fail pre-payment, altered `txid` replays return `409 ERR_PAYMENT_REPLAYED`, `Vault` stays sealed, and equivocation slashes providers.
  - Chokepoints: `nektar/internal/verdictstore` (`Store.MeteredAdjudicateMiddlewareWithValidator`), `nektar/internal/offers` (`ValidateCallerQueryFactsWithAllowlist`, `Store.TripProvider`), `nektar/internal/judge` (`Service.RecordOracleFraudProof`), `nektar-core/protocol` (`VerifyOracleFraudProof`).
  - Evidence: `TestVerdictStoreBRC105MeteringAndDurableAntiReplay`, `TestBRC105RejectValidateBeforeChargeAndCrossQueryReplay409`, `TestRejectCallerQueryFactRuleInjectionAndCapOverflow`, `TestProviderCircuitBreakerTrippedPersistenceAndReset`, `TestGlobalOracleFraudProofSlashesAcrossBuyers`.

## 4. Silent Trade-Offs & Scope Boundaries

- **Two Loopback Processes Over Monolith:** Keeping UI/Markdown/hooks in `nektar-memory` keeps `nektar`'s verification graph frozen (`TestArchVerifyCoreImportGraphFrozen`). *(Windows E2E tests set `NEKTAR_NO_MEMORY=1` so subprocesses do not lock `t.TempDir()`.)*
- **Append-Only NDJSON Over Rewrites:** `O(1)` appends prevent `O(N^2)` churn and fail closed on corrupt tails.
- **Owns:** Daemon pairing, `judgebridge`, WAL, Timestamping, `SpendGuard`, `BRC-105` Live Oracles & fraud proofs. **Must NOT touch:** raw key custody outside `nektar-core` allowlist (`TestArchKeyCustodyBoundary`) or **Vault** exposure.

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Emergency halt for all spends/oracles | `touch ~/.nektar/KILL` (or `NEKTAR_KILL_SWITCH=1`) | Stops all profiles instantly; inspect `spend-guard.json` before clearing. |
| Writes fail (`policy gate ... failed closed` / `ErrCrossNetworkArtifact`) | `nektar status` & `nektar doctor` | Run `nektar up` on matching `--mainnet`/`--testnet` profile. |
