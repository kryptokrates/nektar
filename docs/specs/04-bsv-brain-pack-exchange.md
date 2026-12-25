---
subsystem: nektar/internal/{verdictstore,offers} + pkg/proofgate
status: calibrated
tier: expansion
owner: founder
updated: 2026-12-25
---

# Pillar 4 (Expansion, For Creators): BSV Live Oracle & Anti-Poisoning Exchange — Intent & 3am Spec Card

*Optional expansion — not the headline wedge (`00` §3); Memory and Rules work fully without a wallet. Product terms (Live Oracle, `MemoryPacket`, `nektarr1.*` receipts): `00` §8.*

## User Story (Why You'd Care)

- **Who:** You've built specialist agent memory (a niche codebase, a regulatory domain) that other agents would pay to ask, or you want to transfer a verified `Public` memory slice to another user without poisoning risk.
- **Pain:** Selling a static file means it gets copied once and pirated forever; importing unverified external notes invites prompt-injection poisoning and stale/superseded claims.
- **Outcome:** A **Live Oracle** keeps the specialist memory on your machine and charges per answer (`BRC-105`), while cross-user fragment transfers use only signed **`MemoryPacket`** (`nektar-memory-packet`) envelopes imported into `Tainted=true` quarantine after fail-closed anti-poisoning and SPV/Overlay freshness checks.

## Goal (Plain-English Why)

Let `Hermes`, `OpenClaw`, and developer agents safely query and monetize verified memory across the internet using instant BSV micropayments — eliminating **copy-piracy completely** (specialist databases never leave the owner's machine; commercial `.zip` selling and Community Pools are removed) and defeating **AI memory poisoning** (via `MemoryPacket` Origin + `TransferHop` signature chains, base-zone prompt-injection scans, and online SPV/Overlay freshness checks).

## Two Complementary Piracy-Free & Anti-Poisoning Rails

1. **Rail A — Live Pay-Per-Answer Oracles (Zero Copy-Piracy, High Frequency):**
   - Specialist keeps their trained Memory **private on their own machine** (`PublishInput` in `internal/offers/offers.go:58`, `Tunnel: true`).
   - Calling agents pay **satoshis per query** in a single `x-bsv-payment` `BRC-105` `AtomicBEEF` HTTP 402 header (`internal/verdictstore/store_brc105.go:113, 159`) and receive an offline-verifiable `nektarr1.*` selective-disclosure answer — raw database never leaves the seller.
2. **Rail B — Signed `MemoryPacket` Quarantine & SPV/Overlay Freshness Gate:**
   - Cross-user `Public` memory transfers use strictly the transaction-style `MemoryPacket` (`AdoptMemoryPacket` in `nektar-memory/internal/service/adopt.go:134`), preserving immutable creator Origin (`OriginShardTag`, `OriginLeaf`, `OriginAnchorTxID`) + per-fragment ECDSA `TransferHop` lineage + blinded `sha256:` payment commitments while rejecting `.receipt.json` (verify-only), `Locked Vault` records, prompt-injection poison, and `SUPERSEDED`/`CONTRADICTED`/`FORGOTTEN` fragments checked via `FreshnessCheckRequest` (`internal/server/freshness_watcher.go:45`).

## Hard Invariants (Must Never Break)

- **I1 — Validate Request Before Charging Sats:** Malformed queries are rejected before payment, and callers can never inject rules into the seller's Memory.
  - Mechanism: `BRC105RequestValidator` (`internal/verdictstore/store.go:52`) validates query syntax before accepting `x-bsv-payment`; `MaxCallerQueryFacts = 32` (`offers.go:23, 36`) restricts caller inputs strictly to `input_*` / `req_*` / `case_*` predicates.
- **I2 — Durable Anti-Replay + Safe Idempotent Retries:** Every spent `txid` binds to one `QueryHash` forever; identical retries get a cached response, different queries are rejected.
  - Mechanism: `txid -> QueryHash` binding in SQLite (`brc105UsedTxMeta`, `store.go:16, 63`); replaying a `txid` on a *different* query returns `HTTP 409 ERR_PAYMENT_REPLAYED` with `doNotPayAgain: true`, retrying the *exact same* query within 15 minutes returns the cached response (`maxBRC105BodyTotalBytes = 8 MiB` cap). Failed/unconfirmed/underpaid `txid`s disclose `zeroConfAccepted`, return actionable `ERR_PAYMENT_PENDING` / `ERR_PAYMENT_UNDERPAID` (`doNotPayAgain: true`), and log into `BRC105PaymentException` (`store.go:28`) for reconciliation (`ListPaymentExceptions`).
- **I3 — Buyer Circuit Breaker & Global Self-Verifying `OracleFraudProof` Slashing (`arXiv:2507.08844v1` §4–§5):** A proven-fraud provider is locally circuit-broken, revoked in `CommunityPoolShard`, and auto-delisted on the Hub — tripping other buyers' breakers before they spend 1 sat.
  - Mechanism: on `RulesRoot` mismatch (`ErrOfferRulesRootMismatch`, `offers.go:30`) or `IssuerSeq` equivocation (`VerifyOracleFraudProof`, `nektar-core/protocol/issuer_transparency.go:123`), `RecordOracleFraudProof` (`internal/judge/hub_fraud_proofs.go:22`) and `RecordAndVerifyFraudProof` (`internal/offers/fraud_proofs.go:20`) trip `kvTrippedOfferProviders` and broadcast a self-verifying ECDSA `OracleFraudProof` to `POST /v1/offers/fraud-proofs` (`handleReportOfferFraudProof`, `nektar-core/hub/fraud_proofs.go:88`); pre-payment `syncHubFraudProofsForProvider` spreads the trip.
  - Evidence: `TestGlobalOracleFraudProofSlashesAcrossBuyers`.
- **I4 — Fail-Closed `MemoryPacket` Anti-Poisoning, Quarantine & Online Freshness Gate:** Imported external packets never execute unscreened, never accept `.receipt.json` or `Locked Vault` records, and fail closed online when superseded or when freshness cannot be verified.
  - Mechanism: `AdoptMemoryPacket` (`nektar-memory/internal/service/adopt.go:134`) verifies `OriginHash` leaf binding + ECDSA Origin/`TransferHop` signatures via `InspectMemoryPacket`, blocks prompt injections/security downgrades via `guard.ScanExternalMarkdownForPoison`, checks `OriginShardTag` freshness over authenticated loopback (`CheckFreshness`, `nektar-memory/internal/judgebridge/verify_bundle.go:53` → `FreshnessCheckRequest`, `internal/server/freshness_watcher.go:45`, failing closed with `ErrAdoptFreshnessUnavailable` unless `--offline` is explicitly set), and imports with `Tainted=true` quarantine (`ImportMemoryPacket`).
  - Evidence: `TestAdoptMemoryPacketOnlyAndRejectsReceiptAndLegacy`.

## Boundaries (In Scope vs. Out of Scope)

- **Owns:** `x-bsv-payment` query path, `MemoryPacket` freshness/quarantine gate, fraud proofs.
- **Must NOT touch:** Wallet custody internals (`SpendGuard`-guarded) or `Locked Vault` answers (always rejected).
- **At the wall:** Custody or `Locked Vault` changes → reject and escalate; money and the `Locked Vault` never widen here.

## Execution Spine (Live Agent-to-Agent Paid Query)

1. **Discover & Price-Cap:** Buyer agent discovers signed offer via Hub (`offers.go:75`) and rejects if `VerdictPriceSats > MaxPriceSats` or provider is circuit-broken.
2. **Pay Inline (`x-bsv-payment`):** `BuildBRC105PaymentHeaderWithMemo` (`store_brc105.go:113`) builds a `SpendGuard`-checked `AtomicBEEF` tx paying `sellerPubHex`.
3. **Offline SPV + Anti-Replay Check:** Seller's `verifyBRC105PaymentHeader` (`store_brc105.go:159`) parses via `guard.ParseBEEF`, acquires per-`txID` inflight mutex (`store_brc105_util.go:13`), verifies SPV payment (`VerifyPaymentBEEF`), and records `txid -> QueryHash`.
4. **Selective-Disclosure Answer:** Seller evaluates at `<= MaxPublicTier` (defaults to `Public`, keeping **`Working Memory`** and **`Locked Vault`** sealed unless a creator explicitly opts in to `Working Memory`; `Locked Vault` is always rejected) and returns `nektarr1.*` proof verified offline by the buyer (`internal/judge/hub_offers_query.go:211`).

## 3am Incident Runbook

|Symptom|First Place to Look|Safe Mitigation|
|---|---|---|
|Buyer gets `409 ERR_PAYMENT_REPLAYED` on network retry|`store.go:48` & `store_brc105.go:135` (`QueryHash` changed between retries)|Ensure client retries send byte-identical request body for the same `x-bsv-payment` `txid`|
|External oracle tripped (`ERR_OFFER_PROVIDER_TRIPPED`)|`offers.go:22, 31` (`kvTrippedOfferProviders` in SQLite KV)|Provider rotated Rules without republishing Hub offer; inspect mismatch before clearing breaker|
