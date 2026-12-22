---
subsystem: nektar/internal/{verdictstore,offers} + examples/community-md-pool + pkg/proofgate
status: calibrated
tier: expansion
owner: founder
updated: 2026-12-22
---

# Pillar 4 (Expansion, For Creators): BSV Live Oracle & Anti-Poisoning Exchange — Intent & 3am Spec Card

*Optional expansion — not part of the headline wedge ([00-product-thesis.md](00-product-thesis.md) §3). Nektar's Shared Brain and Immune System work fully without a wallet.*

## User Story (Why You'd Care)

- **Who:** You've built specialist agent memory (a niche codebase, a regulatory domain) that other agents would pay to ask.
- **Pain:** Selling a file means it gets copied once and pirated forever; free community notes invite poisoning.
- **Outcome:** A **Live Oracle** keeps the memory on your machine and charges per answer; **Community Pools** only trust notes backed by `>= 3` independent paying wallets plus `Public`-zone safety checks.

## Goal (Plain-English Why)

Let `Hermes`, `OpenClaw`, and developer agents safely query and monetize verified memory across the internet using instant BSV micropayments — eliminating **`.zip` copy-piracy completely** (specialist databases never leave the owner's machine; commercial `.zip` selling is removed) and defeating **AI memory poisoning** (via settled multi-payer skin-in-the-game + base-zone prompt-injection bans).

## Two Complementary Piracy-Free BSV Rails

1. **Rail A — Live Pay-Per-Answer Oracles (Zero `.zip` Piracy, High Frequency):**
   - Specialist keeps their trained Brain **private on their own machine** (`internal/offers/offers.go:58`, `Tunnel: true`).
   - Calling agents pay **satoshis per query** in a single `x-bsv-payment` `BRC-105` `AtomicBEEF` HTTP 402 header (`internal/verdictstore/store_brc105.go:113, 159`) and receive an offline-verifiable `nektarr1.*` selective-disclosure answer — raw database never leaves the seller.
2. **Rail B — 3-Payer Anti-Poisoning Community Markdown Pool:**
   - Production anti-poisoning quarantine (`SubmitCommunityNote` / `EndorseCommunityNoteWithBSV` / `EvaluateAndPromoteCommunityNote` in `internal/verdictstore/pool_quarantine.go:174, 273, 425`) holds community `.md` contributions in quarantine until `>= 3` independent paying BSV wallets settle SPV endorsements (with txid anti-replay & Sybil self-tip bans) and `Public`-zone prompt-injection/secret scans pass (`internal/server/http_store_pool.go:16`).

## Hard Invariants (Must Never Break)

- **I1 — Validate Request Before Charging Sats:** `BRC105RequestValidator` (`internal/verdictstore/store.go:52`) validates query syntax before accepting `x-bsv-payment` so malformed calls aren't charged, and `MaxCallerQueryFacts = 32` (`offers.go:23, 36`) restricts caller inputs strictly to `input_*` / `req_*` / `case_*` predicates so buyers cannot inject rules into the seller's Brain.
- **I2 — Durable Anti-Replay + Safe Idempotent Retries:** Every spent `BRC-105` `txid` is bound to `QueryHash` in SQLite (`kvUsedBRC105TxMeta`, `store.go:16, 61`): replaying the same `txid` on a *different* query returns `HTTP 409 ERR_PAYMENT_REPLAYED` with `doNotPayAgain: true`, while retrying the *exact same* query within 15 minutes returns the cached response (`maxBRC105BodyTotalBytes = 8 MiB` cap). Failed/unconfirmed/underpaid real `txid`s disclose `zeroConfAccepted`, return actionable `ERR_PAYMENT_PENDING` / `ERR_PAYMENT_UNDERPAID` (`doNotPayAgain: true`), and log into `kvBRC105PaymentExceptions` for reconciliation (`ListPaymentExceptions`).
- **I3 — Buyer Circuit Breaker & Global Self-Verifying `OracleFraudProof` Slashing (`arXiv:2507.08844v1` §4–§5):** If a paid answer's `RulesRoot` mismatches the signed Hub offer (`ErrOfferRulesRootMismatch`, `offers.go:30`) or equivocates on `IssuerSeq` (`VerifyOracleFraudProof`, `nektar-core/core/issuer_transparency.go:123`), `RecordOracleFraudProof` (`internal/judge/hub_fraud_proofs.go:22`) and `RecordAndVerifyFraudProof` (`internal/offers/fraud_proofs.go:20`) trip the local circuit breaker (`kvTrippedOfferProviders`), revoke the provider wallet in `CommunityPoolShard`, and broadcast a self-verifying ECDSA `OracleFraudProof` to `POST /v1/offers/fraud-proofs` (`handleReportOfferFraudProof`, `nektar-core/hub/fraud_proofs.go:88`) — auto-delisting the provider's offers on the Hub and tripping other buyers' circuit breakers via pre-payment `syncHubFraudProofsForProvider` before spending 1 sat (`TestGlobalOracleFraudProofSlashesAcrossBuyers`).
- **I4 — Multi-Payer Sybil, Fan-Out & Downgrade Poison Gate Before Promotion:** `EndorseCommunityNoteWithBSV` (`pool_quarantine.go:316`) verifies SPV payment (requiring `1,000` / `3,000` sats confirmed on Mainnet via `effectivePoolSatsFloors`, `store.go:127`) + payer identity signature (`ComputePoolEndorsementDigest`), blocks replayed endorsement `txid`s (`ErrBRC105PaymentReplayed`), duplicate spender input keys, shared parent-funding-tx fan-out Sybils (`UniqueParentTxIDs`), author self-tips (`self_tip_detected`), and TLS/auth security-downgrade poison (`contains_security_downgrade`), promoting only on a formal `PROVEN` Mangle verdict at `>= 3` independent paying wallets (`EvaluateAndPromoteCommunityNote`, `pool_quarantine.go:484`, `TestPoolRejectsSameParentTxFanOutSybilAndDowngradePoison`).

## Execution Spine (Live Agent-to-Agent Paid Query)

1. **Discover & Price-Cap:** Buyer agent discovers signed offer via Hub (`offers.go:75`) and rejects if `VerdictPriceSats > MaxPriceSats` or provider is circuit-broken.
2. **Pay Inline (`x-bsv-payment`):** `BuildBRC105PaymentHeaderWithMemo` (`store_brc105.go:113`) builds a `SpendGuard`-checked `AtomicBEEF` tx paying `sellerPubHex`.
3. **Offline SPV + Anti-Replay Check:** Seller's `verifyBRC105PaymentHeader` (`store_brc105.go:159`) parses via `guard.ParseBEEF`, acquires per-`txID` inflight mutex (`store_brc105_util.go:13`), verifies SPV payment (`VerifyPaymentBEEF`), and records `txid -> QueryHash`.
4. **Selective-Disclosure Answer:** Seller evaluates at `<= MaxPublicTier` (defaults to `Public`, keeping **`Working Memory`** and **`Locked Vault`** sealed unless a creator explicitly opts in to `Working Memory`; `Locked Vault` is always rejected) and returns `nektarr1.*` proof verified offline by the buyer (`internal/judge/hub_offers_query.go:211`).

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Buyer gets `409 ERR_PAYMENT_REPLAYED` on network retry | `store.go:48` & `store_brc105.go:135` (`QueryHash` changed between retries) | Ensure client retries send byte-identical request body for the same `x-bsv-payment` `txid` |
| External oracle tripped (`ERR_OFFER_PROVIDER_TRIPPED`) | `offers.go:22, 31` (`kvTrippedOfferProviders` in SQLite KV) | Provider rotated rulebook without republishing Hub offer; inspect mismatch before clearing breaker |
