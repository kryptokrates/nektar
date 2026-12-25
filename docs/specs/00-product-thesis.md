---
subsystem: product-thesis
altitude: L1-thesis
status: calibrated
owner: founder
updated: 2026-12-25
---

# Nektar Product Thesis

> **One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.**
>
> Runs locally across **`Claude Code`, `Cursor`, `Codex`, `Gemini`**, and 24/7 assistants (**`Hermes`, `OpenClaw`**) via **MCP and pre-tool hooks**. Never proxies LLM traffic; zero cloud account or wallet.

*Next: [`01-system-blueprint.md`](01-system-blueprint.md) (30,000-foot system model) and behavioral specs [`02`–`05`](01-system-blueprint.md#5-repository--spec-routing-table).*

### Tuesday Example

- **11:00 (`Cursor`):** Fix auth bug → Nektar saves it with file provenance, isolates `> [!LOCK]` secrets, and swaps inline keys into **Secret Doors**.
- **15:00 (`Claude Code`):** Recalls the verified fix automatically — or warns `<2 ms` later if auth files changed.
- **03:00 (`Hermes`):** Poisoned webpage tries editing `soul.md` or running destructive commands. **Rules** block it outside the LLM.

## 1. Problem & Users

Daytime IDEs and 24/7 assistants keep separate fragile `MEMORY.md` / `soul.md` files. Fixes get rediscovered, notes rot silently, secrets sit exposed, and untrusted inputs hijack instructions. Model judgement is not a security boundary.

- **Primary:** Solo builders pairing IDE agents with a 24/7 assistant.
- **Second wave:** Teams handing off bounded slices.
- **Optional:** Creators running paid **Live Oracles** without copying raw notes.

## 2. Wedge & Zero Lock-In

1. **Memory:** Shared encrypted local store checked against workspace files in `<2 ms`.
2. **Rules:** Deterministic checks **outside** the LLM gate writes, secrets, and dangerous tools.
3. **Tamper-Evident History:** Every 20s Nektar timestamps an anonymous 32-byte hash to public Hubs (`--offline` disables).
4. **\$0 & Plain-Text Exit:** MIT-licensed locally; zero account or wallet. Export Markdown/Obsidian anytime; receipts verify 100% offline.

## 3. Why Not Just…?

| Alternative | Strength | Gap Nektar Closes |
|---|---|---|
| **Built-in IDE memory** | Zero vendor setup | Siloed per app; no drift check; LLM decides trust. |
| **Cloud memory APIs** | Hosted SaaS retrieval | External servers; probabilistic only; no tool gate. |
| **Plain `MEMORY.md` / Obsidian** | Readable git files | No staleness signal; plaintext secrets; overwritable. |
| **Prompt evals & filters** | Scores model behavior | Never protects persistent state or shell tools underneath. |

## 4. Non-Goals & Honesty

- **One product:** Never split IDE agents and 24/7 assistants.
- **Memory-first calm UX:** Daily value is recall, drift hygiene, and secret safety (~50×/day), not popups (~1×/day).
- **Quarantined billing:** Paid **Live Oracles** stay in creator screens; free flows never prompt for wallets. Crypto-banking and `.zip` sales remain deleted.
- **Recorded, not omniscient:** Proofs show *recorded + unaltered + derivable from locked Rules* — never external truth or LLM internals (`PROVEN` / `DENIED` / `UNPROVABLE`).

## 5. Canonical Glossary

Orthogonal coordinates: **Space** (*project*) and **Access Zone** (*read clearance*). Never mix them, never print raw wire numbers in UI copy, and only call **`Locked Vault`** (or Obsidian folders) a "vault".

| Term | Plain-English Meaning |
|---|---|
| **Memory** | Single encrypted local store shared by connected agents. |
| **Fragment (`space#seq`)** | Immutable, content-hashed truth unit linked by revision edges. |
| **Read-Only Projection** | One-way Markdown/Obsidian export — never authoritative over fragments. |
| **Rules** | Deterministic facts and policies enforced outside the LLM. |
| **Space / Domain** | **Space** = project namespace (`"finance"`); **Domain** = topic (`"billing"`). |
| **Access Zones** | **`Public`** (shareable + un-overridable base bans) · **`Working Memory`** (private local agents) · **`Locked Vault`** (`> [!LOCK]` owner-only secrets). |
| **Drift check** | `<2 ms` verification of cited files before recall. |
| **Handoff Key** | Expiring scoped key opening one `(Space, Domain, Zone, Epoch)` slice without the master key. |
| **Secret Door** | Swaps inline keys into `{{NAME}}` placeholders unlocked only in RAM. |
| **Timestamping / Device sync** | **Timestamping** = 32-byte history hash; **Device sync** = opt-in E2EE sync across your machines. |
| **Proof Bundle / Memory-Pack** | Offline `.receipt.json` / `nektar-lawbook/json` verdict vs signed `Public` `MemoryPacket` transfer. |
| **Live Oracle** | Optional creator pay-per-answer endpoint keeping raw Memory local. |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable / blocked by base `Public` ban / not derivable (hard silence). |
