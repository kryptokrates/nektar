---
subsystem: product-thesis
altitude: L1-thesis
status: calibrated
owner: founder
updated: 2026-12-27
---

# Nektar Product Thesis

> **One shared Immutable Memory for all your AI agents — that decides what to keep, retire, and recall, can't be poisoned, and never leaks secrets.**
>
> Runs locally across **`Claude Code`, `Cursor`, `Codex`, `Gemini`**, and **`Hermes`, `OpenClaw`** via **MCP and hooks**. Zero LLM proxy, cloud account, or wallet.

*Next: [`01-system-blueprint.md`](01-system-blueprint.md) and specs `02`–`05`.*

### Tuesday Example

- **11:00 (`Cursor`):** Fix auth bug and pass tests → promotes verified work (saving failed tries as **Ruled-Out** cards), isolates `> [!LOCK]` secrets, swaps inline keys to **Secret Doors**.
- **15:00 (`Claude Code`):** Pulls `<1,800`-byte subgraphs for touched files — or flags drift in `<2 ms`.
- **03:00 (`Hermes`):** Poisoned page edits `soul.md` or runs destructive tools; **Rules** block outside the LLM.

## 1. Storage Is Not Memory — Three Decisions

Appending chat logs is storage, not memory. Nektar decides **outside** the LLM:

1. **Keep:** Execution chatter stays in a disjoint Flight Recorder trace class; owner/ingested facts become immutable **`Primary`** **Fragments**, corroborated work and dead-ends become **`Verified`** **Fragments** / **Ruled-Out** cards, and working AI notes link as 14-day **`Unverified`** **Fragments**.
2. **Retire:** `<2 ms` **Contextual Drift** checks, 14-day **`Unverified`** decay, and revision edges retire stale notes without erasure.
3. **Recall:** Hooks load closed `<1,800`-byte focused subgraphs for active files, symbols, and `Space` — while full-set reviews page snapshot-pinned **Exhaustive Sweeps** sealed by a **`SweepCoverageProof`**.

## 2. The `#5 → #500` Flywheel & Fragment Monetization

- **Session `#5 → #500` (Local):** Verified fixes, **Ruled-Out** cards, and **Rules** compound in an append-only graph — skipping 495 dead-ends with smaller prompts.
- **Customer `#5 → #500` (Commerce):** Authors monetize **Fragments** via addressed **Delegated Graph Instances** (preserving blinded payment commitments and lineage across resales) or expiring **Clearance** keys opening `(Domain, Access Level, Epoch)` slices (epoch rotation revokes future updates). Payment rails stay decoupled; daily UX stays wallet-free.

## 3. Why Not Just…?

| Alternative | Strength | Gap Nektar Closes |
|---|---|---|
| **Cloud memory APIs** | Hosted storage | Unverified summaries; vendor holds data; zero tool gate. |
| **Big context windows** | Zero curation | Higher latency and bills; stale transcripts rot. |
| **IDE `MEMORY.md`** | Built in | Siloed; plaintext secrets; overwritable by injection. |
| **Prompt filters** | Scores outputs | Model judgement never guards state or shell tools. |

## 4. Non-Goals & Honesty

- **Zero harvesting:** Never uploads **Context** or **Vault** data to vendor clouds.
- **Wallet-free UX:** \$0 MIT local store with Markdown exit; `.zip` sales and crypto-banking stay deleted.
- **Recorded, not omniscient:** 20s **Clock Anchoring** (`--offline` disables) and **Reconstructive Certificates** prove *recorded + unaltered + derivable* — never external truth (`PROVEN` / `DENIED` / `UNPROVABLE`).

## 5. Canonical Glossary

Coordinates: **Space** (*project*) and **Access Level** in the **Access Lattice** (*clearance*). Never mix them, print wire numbers, or leak **`Vault`** to AI.

| Term | Meaning |
|---|---|
| **Immutable Memory** | Append-only local knowledge graph shared across agents. |
| **Fragment (`space#seq`)** | Hashed truth unit linked by revision edges. |
| **Ruled-Out Card** | Dead-end record preventing repeated failed tries. |
| **Read-Only Projection** | One-way Markdown export — never authoritative. |
| **Rules (`Policy Graph`)** | Deterministic policies enforced outside the LLM. |
| **Space / Domain** | **Space** = project (`"finance"`); **Domain** = topic (`"billing"`). |
| **Access Lattice (`Access Levels`)** | **`Context`** (private agents + human edits) · **`Public`** (safe to share + base bans) · **`Vault`** (isolated `> [!LOCK]` & `bsecret://` secrets). |
| **Epistemic Strata (`Primary` · `Verified` · `Unverified`)** | **`Primary`** (immutable human/ingested/pinned source truth; sole auto-source of **Rules**) · **`Verified`** (code/proof-corroborated work, **Ruled-Out** cards, or foreign `MemoryPacket`s) · **`Unverified`** (14-day AI notes linked via `Refines`). |
| **Contextual Drift** | `<2 ms` file and symbol freshness check before recall. |
| **Clearance** | Expiring key ring opening one `(Space, Domain, Access Level, Epoch)` slice. |
| **Delegated Graph Instance** | Addressed signed `Public` bundle preserving lineage and blinded payment commitments. |
| **Reconstructive Certificate** | Offline proof binding causality, inclusions, derivations, and optional **`SweepCoverageProof`** 100%-inventory completeness witnesses. |
| **Secret Door** | Swaps inline keys into `{{NAME}}` placeholders unlocked in RAM. |
| **Clock Anchoring / Device sync** | **Clock Anchoring** = 32-byte root establishing **Consensus-Time** on the **Oracle of Record**; **Device sync** = E2EE machine sync. |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable / blocked by base `Public` ban / not derivable (hard silence). |
