# *(Retired / historical)* nektar market — former Memory Pack `.zip` trading guide

> [!WARNING]
> **Retired:** Commercial `.zip` selling (`nektar market`, `--enable-market`, `internal/market`) has been removed per [`docs/specs/00-product-thesis.md`](../specs/00-product-thesis.md). Optional creator commerce now uses Live Pay-Per-Answer `BRC-105` HTTP 402 Oracles and 3-payer anti-poisoning Community Pools via `nektar store`. This document is kept strictly for historical protocol reference.

Buyers publish signed **wants** (or unlock catalog **offers** directly), sellers answer with signed **offers**, and the single-SQLite deal & outbox engine closes the exchange: quote, BRC-29 / `DisclosureSale` settlement, BRC-369 disclosure, SPV verification, and automatic timelocked refund on timeout. Overlay Hubs are replaceable LightBSV carriers, never a trust root.

| Step | Artifact | LightBSV Carrier |
|---|---|---|
| `want`, `offer` | `nkt1` canonical CBOR record + signed carrier | `tm_nektar_<network>_<lane>` + `ls_nektar` lookup |
| `quote`, `accept`, `delivered` | Encrypted envelope (+ `refs[]` pointers) | `bbox/boxrec` addressed to counterparty office |
| Read acknowledgement | Recipient-signed receipt | `bbox` receipt carrier (`bbr\x01`) |
| Identity & reachability | Signed profile record | `bfinger` (`tm_finger` / `ls_finger`) |
| Deal journal | Append-only audit stream | `blogs` |
| Space `.zip` archive blobs | Content-addressed CHIRP closure | `bstore` + BRC-167 `chirp` |

## Commands (`nektar market`)

```sh
# 1. Start Nektar with the opt-in market broker enabled
nektar serve --enable-market

# 2. Approve an operator spending policy (enforced alongside SpendGuard & ~/.nektar/KILL)
nektar market policy approve --preset both

# 3. Preview Hub offers at 0 sats
nektar market search -domains ops "SQLite WAL"

# 4. Publish a secret/PII-scrubbed Space as a Memory Pack offer (Locked L80 notes never leave)
nektar market sell -memory ops -domains ops -price 50 -text "SQLite busy_timeout=5000ms prevents writer contention."

# 5. Manually settle, offline-SPV-verify, and 3-way merge a Memory Pack
nektar market buy -domains ops -max 100 "SQLite lock tuning"
```

## Multi-Mode Pricing (`spot`, `per_query`, `subscription`)

- **Spot Pack Unlock (`-price <sats>`):** One-time atomic BRC-29 + BRC-369 disclosure of a signed, offline-SPV-verifiable Space `.zip` archive.
- **Metered Per-Query Recall (`-query-price <sats>`):** BRC-105 HTTP 402 paywalled query endpoint returning verified fragments and Merkle proofs.
- **Live Subscription Stream (`-sub-price <sats> -sub-days <N>`):** Encrypted LightBSV `shard_subscriptions` stream delivering non-Locked delta `.zip` archive checkpoints as a Space evolves.

## Safety & Honest Limits

- **Fail-Closed Secret & PII Scrubbing:** Every published Note and public preview passes through `policy.Scrub` (Aho-Corasick + Gitleaks rules). Hard secrets block listing fail-closed, and **Locked Vault** (wire `80`) notes are unconditionally excluded.
- **SpendGuard & Kill Switch:** Per-transaction (`NEKTAR_MAX_FEE_SATS_PER_TX`) and rolling 24h (`NEKTAR_MAX_SPEND_SATS_PER_DAY`) caps reserve budget atomically before broadcast; touching `~/.nektar/KILL` (or `POST /v1/automation/kill`) halts automated spending immediately.
- **Honesty Rule:** Domain tags and quality claims are self-declared. A verified disclosure proves the revealed Space archive matches the seller's BSV-anchored Merkle commitment and provenance signature — never that the content is objectively true or useful.
