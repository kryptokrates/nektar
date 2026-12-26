---
subsystem: product-thesis
altitude: L1-thesis
status: calibrated
owner: founder
updated: 2026-12-26
---

# Nektar Product Thesis

> **One shared memory for all your AI agents — that decides what to keep, retire, and recall, can't be poisoned, and never leaks secrets.**
>
> Runs locally across **`Claude Code`, `Cursor`, `Codex`, `Gemini`**, and **`Hermes`, `OpenClaw`** via **MCP and hooks**. Zero LLM proxy, cloud account, or wallet.

*Next: [`01-system-blueprint.md`](01-system-blueprint.md) and specs `02`–`05`.*

### Tuesday Example

- **11:00 (`Cursor`):** Fix auth bug and pass tests → Nektar promotes verified work (saving failed tries as **Ruled-Out** cards), isolates `> [!LOCK]` secrets, and swaps inline keys into **Secret Doors**.
- **15:00 (`Claude Code`):** Pulls a `<1,800`-byte subgraph for touched files — or warns in `<2 ms` if code drifted.
- **03:00 (`Hermes`):** Poisoned webpage edits `soul.md` or runs destructive commands. **Rules** block it outside the LLM.

## 1. Storage Is Not Memory — Three Decisions

Appending chat summaries to prompts or databases is storage, not memory. Nektar decides **outside** the LLM:

1. **What to keep:** Chatter stays ephemeral; verified trajectories and owner facts become **Fragments**, while failed tries become **Ruled-Out** cards and **Rules**.
2. **What to retire:** `<2 ms` **Drift checks**, 14-day decay on unverified agent notes, and revision edges retire stale items without erasing history.
3. **What to pull in:** Hooks load only the closed `<1,800`-byte subgraph matching active files, symbols, and `Space` — cutting token bills.

## 2. The `#5 → #500` Flywheel & Fragment Monetization

*"What does Nektar know at #500 vs #5?"* — **Compounding graphs, zero vendor harvesting:**

- **Session `#5 → #500` (Local):** Verified fixes, **Ruled-Out** cards, and **Rules** extend an append-only graph. Session #500 skips 495 dead-ends with smaller prompts.
- **Customer `#5 → #500` (Commerce):** Authors monetize verified **Fragments** via addressed **Memory-Packs** (preserving blinded payment commitments and author lineage across resales) or expiring **Handoff Keys** licensing encrypted `(Domain, Zone, Epoch)` slices where epoch rotation cuts off future updates. Payment rails stay decoupled; daily UX stays wallet-free.

## 3. Why Not Just…?

| Alternative | Strength | Gap Nektar Closes |
|---|---|---|
| **Cloud memory APIs** | Hosted storage | Unverified summaries; vendor holds data; zero tool gate. |
| **Big context windows** | Zero curation | Higher latency and bills; stale transcripts rot. |
| **IDE `MEMORY.md`** | Built in | Siloed; plaintext secrets; overwritable by injection. |
| **Prompt filters** | Scores outputs | Model judgement never guards state or shell tools. |

## 4. Non-Goals & Honesty

- **Zero harvesting:** Never uploads **Context** or **Vault** notes to a vendor cloud.
- **Wallet-free daily UX:** \$0 MIT local store with Markdown exit; `.zip` sales and crypto-banking stay deleted.
- **Recorded, not omniscient:** 20s ledger **Timestamping** (`--offline` disables) and offline proofs verify *recorded + unaltered + derivable* — never external truth (`PROVEN` / `DENIED` / `UNPROVABLE`).

## 5. Canonical Glossary

Orthogonal coordinates: **Space** (*project*) and **Access Zone** (*clearance*). Never mix them, print wire numbers, or leak **`Vault`** into AI recall.

| Term | Meaning |
|---|---|
| **Memory** | Active local knowledge graph shared across agents. |
| **Fragment (`space#seq`)** | Immutable, hashed truth unit linked by revision edges. |
| **Ruled-Out Card** | Dead-end record stopping agents from repeating failed tries. |
| **Read-Only Projection** | One-way Markdown export — never authoritative over fragments. |
| **Rules** | Deterministic policies enforced outside the LLM. |
| **Space / Domain** | **Space** = project (`"finance"`); **Domain** = topic (`"billing"`). |
| **Access Zones** | **`Context`** (private agents + human edits) · **`Public`** (shareable + base bans) · **`Vault`** (isolated `> [!LOCK]` & `bsecret://` secrets). |
| **Drift check** | `<2 ms` file and symbol check before recall. |
| **Handoff Key** | Expiring key opening one `(Space, Domain, Zone, Epoch)` slice. |
| **Memory-Pack** | Addressed signed `Public` bundle preserving lineage and blinded payment commitments. |
| **Secret Door** | Swaps inline keys into `{{NAME}}` placeholders unlocked in RAM. |
| **Timestamping / Device sync** | **Timestamping** = 32-byte root on the ledger of record; **Device sync** = E2EE machine sync. |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable / blocked by base `Public` ban / not derivable (hard silence). |
