---
subsystem: nektar/internal/{verdictstore,offers} + examples/community-md-pool + pkg/proofgate
status: calibrated
owner: founder
updated: 2026-12-22
---

# Pillar 4: BSV Brain-Pack & Live Oracle Exchange — Intent & 3am Spec Card

## Goal (Plain-English Why)

Let `Hermes`, `OpenClaw`, and developer agents safely share, query, and monetize verified memory across the internet using instant BSV micropayments — eliminating both **`.zip` copy-piracy** (via live pay-per-answer tunnels) and **AI memory poisoning** (via settled multi-payer skin-in-the-game + base-zone prompt-injection bans).

## Two Complementary Commercial Rails

1. **Rail A — Live Pay-Per-Answer Oracles (Zero Piracy, High Frequency):**
   - Specialist keeps their trained Brain **private on their own machine** (`internal/offers/offers.go:58`, `Tunnel: true`).
   - Calling agents pay **satoshis per query** in a single `x-bsv-payment` `BRC-105` `AtomicBEEF` HTTP 402 header (`internal/verdictstore/store_brc105.go:62, 108`) and receive an offline-verifiable `nektarr1.*` selective-disclosure answer — raw database never leaves the seller.
2. **Rail B — Atomic Brain-Pack `.zip` Escrow & Anti-Poisoning Pools:**
   - Full or `KeyRing`-scoped `.zip` snapshots sell via Rúnar `DisclosureSale` L1 fair exchange (`internal/verdictstore/store.go:312, 540`): the buyer's on-chain BSV payment (`DisclosureSale.Buy`) atomically reveals the decryption key (`ClaimKeyedSale`) with zero middleman platform.
   - Shared `.md` / Brain-Pack pools (`examples/community-md-pool`) quarantine imports in `memory/imports/` until `>= 3` independent wallets pay settled sats and `Public`-zone prompt-injection/secret scans pass.

## Hard Invariants (Must Never Break)

- **I1 — Validate Request Before Charging Sats:** `BRC105RequestValidator` (`store.go:53`) validates query syntax before accepting `x-bsv-payment` so malformed calls aren't charged, and `MaxCallerQueryFacts = 32` (`offers.go:23, 36`) restricts caller inputs strictly to `input_*` / `req_*` / `case_*` predicates so buyers cannot inject rules into the seller's Brain.
- **I2 — Durable Anti-Replay + Safe Idempotent Retries:** Every spent `BRC-105` `txid` is bound to `QueryHash` in SQLite (`kvUsedBRC105TxMeta`, `store.go:30, 49`): replaying the same `txid` on a *different* query returns `HTTP 409 ERR_PAYMENT_REPLAYED`, while retrying the *exact same* query within 15 minutes returns the cached response (`maxBRC105BodyTotalBytes = 8 MiB` cap).
- **I3 — Buyer Circuit Breaker Against Dishonest Oracles:** If a paid answer's `RulesRoot` mismatches the signed Hub offer or fails local offline verification (`offers.go:29-34`), the buyer node trips a local circuit breaker (`kvTrippedOfferProviders`) so the agent never pays that dishonest oracle again.
- **I4 — Fail-Closed Escrow Unlock:** `CompleteOrderAndUnlock` (`store.go:540-605`) refuses to release a `.zip` without an SPV-verified L1 `DisclosureSale.Buy` transaction (or constant-time HMAC enterprise token) AND runs offline `VerifyLawBookZip` + `ABoxRoot`/`RulesRoot` match before completing.

## Execution Spine (Live Agent-to-Agent Paid Query)

1. **Discover & Price-Cap:** Buyer agent discovers signed offer via Hub (`offers.go:75`) and rejects if `VerdictPriceSats > MaxPriceSats` or provider is circuit-broken.
2. **Pay Inline (`x-bsv-payment`):** `BuildBRC105PaymentHeaderWithMemo` (`store_brc105.go:62`) builds a `SpendGuard`-checked `AtomicBEEF` tx paying `sellerPubHex`.
3. **Offline SPV + Anti-Replay Check:** Seller's `verifyBRC105PaymentHeader` (`store_brc105.go:108`) parses via `guard.ParseBEEF`, acquires per-`txID` inflight mutex (`store.go:160`), verifies SPV payment (`VerifyPaymentBEEF`), and records `txid -> QueryHash`.
4. **Selective-Disclosure Answer:** Seller evaluates at `<= MaxPublicTier` (keeping **`Working Memory`** and **`Locked Vault`** sealed!) and returns `nektarr1.*` proof verified offline by the buyer.

## 3am Incident Runbook

| Symptom | First Place to Look | Safe Mitigation |
|---|---|---|
| Buyer gets `409 ERR_PAYMENT_REPLAYED` on network retry | `store.go:49` & `store_brc105.go:135` (`QueryHash` changed between retries) | Ensure client retries send byte-identical request body for the same `x-bsv-payment` `txid` |
| External oracle tripped (`ERR_OFFER_PROVIDER_TRIPPED`) | `offers.go:22, 31` (`kvTrippedOfferProviders` in SQLite KV) | Provider rotated rulebook without republishing Hub offer; inspect mismatch before clearing breaker |
