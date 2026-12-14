# Community Markdown Pool — Anti-Poisoning Rule Book (Google Mangle / Nektar)
#
# Use case: A Bitcoin community pool sharing .md files to teach AI agents,
# where wallets earn micropayments (sats) as a usefulness signal — while
# deterministically blocking prompt-injection poisoning, Sybil self-tipping,
# and slashed contributors.
#
# Shard: community-md-pool

# ---------------------------------------------------------------------------
# 1. Configurable Pool Thresholds (Facts — commit at Tier 0)
# ---------------------------------------------------------------------------
pool_min_score(70).          # Minimum wallet usefulness score (0..100)
pool_min_sats(500).          # Minimum settled micropayments received (sats)
pool_min_unique_payers(3).   # Minimum independent paying wallets (anti-Sybil)
pool_max_payout_sats(10000). # Safety cap per contributor payout (sats)

# ---------------------------------------------------------------------------
# 2. Unbreakable Base-Level Bans (L0 Prohibition Monotonicity)
#    Higher-tier rules or big tips can NEVER override these bans.
# ---------------------------------------------------------------------------
forbid_ingest_md(F) :- poison_flagged(F).
forbid_ingest_md(F) :- contains_prompt_injection(F).
forbid_ingest_md(F) :- contains_unharvested_secret(F).
forbid_ingest_md(F) :- tries_to_override_boundary(F).
forbid_ingest_md(F) :- self_tip_detected(F).
forbid_ingest_md(F) :- md_author(F, W), slashed_wallet(W).
forbid_ingest_md(F) :- md_author(F, W), revoked_wallet(W).

# ---------------------------------------------------------------------------
# 3. Tiered Access Rules (Quarantine Preview -> Active AI Memory -> Payout)
# ---------------------------------------------------------------------------

# New or low-tip files with a clean scan can be previewed ONLY in quarantine
# (never injected directly into active AI memory).
allow_quarantine_preview(F) :-
    md_submitted(F),
    md_clean_scan(F, "pass"),
    !forbid_ingest_md(F).

# Active AI memory ingestion requires ALL of:
#   - subscribed agent & registered author wallet
#   - clean deterministic poisoning/secret scan
#   - wallet usefulness score >= pool_min_score
#   - settled micropayments >= pool_min_sats
#   - independent paying wallets >= pool_min_unique_payers (stops wash-tipping)
#   - zero L0 bans (not poisoned, not Sybil, not slashed/revoked)
allow_ingest_md(Agent, F) :-
    agent_subscribed(Agent, "community-md-pool"),
    md_submitted(F),
    md_author(F, W),
    wallet_registered(W),
    md_clean_scan(F, "pass"),
    wallet_usefulness_score(W, Score),
    pool_min_score(MinScore),
    :ge(Score, MinScore),
    micropayments_received_sats(F, Sats),
    pool_min_sats(MinSats),
    :ge(Sats, MinSats),
    unique_payers(F, Payers),
    pool_min_unique_payers(MinPayers),
    :ge(Payers, MinPayers),
    !forbid_ingest_md(F).

# Micropayment reward release requires a clean, non-forbidden file matching settled tips under cap.
allow_payout_reward(W, F, Amt) :-
    md_author(F, W),
    wallet_registered(W),
    md_clean_scan(F, "pass"),
    micropayments_received_sats(F, Amt),
    pool_max_payout_sats(MaxPayout),
    :le(Amt, MaxPayout),
    !forbid_ingest_md(F).
