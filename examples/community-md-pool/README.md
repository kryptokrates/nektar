# Community Markdown Pool — Anti-Poisoning Law Book

A ready-to-use Nektar Law Book for a **Bitcoin community pool sharing `.md` files to teach AI agents**, where wallets earn **micropayments (`sats`) as a usefulness signal** — without letting attackers poison anyone's AI memory with malicious files.

## How It Stops AI Memory Poisoning

1. **Quarantine by default (`allow_quarantine_preview`):**
   Every newly submitted `.md` file starts in quarantine (pair with `nektar-memory brain import`, which isolates files in `memory/imports/`, strips foreign signatures, and never touches `soul/`).
2. **Reputation + Anti-Sybil Micropayment Quorum (`allow_ingest_md`):**
   A `.md` file can only enter an AI agent's active memory when **all** of these hold:
   - Author wallet is registered and has a minimum usefulness score (`wallet_usefulness_score >= 70`).
   - File has earned real settled micropayments (`micropayments_received_sats >= 500` sats).
   - Tips come from at least **3 independent wallets** (`unique_payers >= 3`) — defeating single-wallet wash-tipping.
   - File passed deterministic prompt-injection & secret scanning (`md_clean_scan = "pass"`).
3. **Unbreakable `Public`-zone Bans (`forbid_ingest_md`):**
   Because prohibitions run at the base **`Public`** zone, **no tip size (even 50,000 sats) or high wallet score can bribe past a ban**:
   - `poison_flagged(F)`
   - `contains_prompt_injection(F)`
   - `contains_unharvested_secret(F)`
   - `tries_to_override_boundary(F)`
   - `self_tip_detected(F)`
   - `slashed_wallet(W)` / `revoked_wallet(W)`
4. **1-Click Pack (`community_md_pool`):**
   Built directly into `nektar` (`internal/ilangpack/packs/community_md_pool.ilang` → `POST /v1/ilang/packs/community_md_pool/apply`), enforcing settled SPV proofs, quorum checks, `<= Working Memory` clearance ceiling (protecting **`Locked Vault`** secrets), and hard blocks on writing to `soul/` or `handoff/CURRENT.md`.

## Run the 60-Second Live Demo

```sh
go run ./examples/community-md-pool
```

This runs all 6 anti-poisoning scenarios deterministically (zero LLM calls), verifies every emitted `.receipt.json` offline, and exports + verifies a full signed Law Book `.zip` archive offline.

## Apply via CLI in Your Own Node

```sh
# 1. Set pool thresholds
nektar assert -shard community-md-pool -tier 0 \
  -atom 'pool_min_score(70)' \
  -atom 'pool_min_sats(500)' \
  -atom 'pool_min_unique_payers(3)' \
  -atom 'pool_max_payout_sats(10000)'

# 2. Commit L0 anti-poisoning bans & ingestion rules (see rulebook.mg)
nektar rule -shard community-md-pool -tier 0 -rule 'forbid_ingest_md(F) :- contains_prompt_injection(F).'
nektar rule -shard community-md-pool -tier 0 -rule 'forbid_ingest_md(F) :- self_tip_detected(F).'
nektar rule -shard community-md-pool -tier 0 -rule 'forbid_ingest_md(F) :- md_author(F, W), slashed_wallet(W).'

# 3. Adjudicate any submitted .md file and export a tamper-proof receipt
nektar adjudicate -shard community-md-pool \
  -query 'allow_ingest_md("agent-hermes", "md-rust-guide")' \
  -prohibit 'forbid_ingest_md("md-rust-guide")' \
  -out verdict.receipt.json

# 4. Verify the receipt offline anywhere (CLI: nektar verify)
nektar verify verdict.receipt.json
```

See [rulebook.mg](rulebook.mg) for the complete copy-paste rule set.
