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
> Runs locally on your machine and wires into **`Claude Code`, `Cursor`, `Codex`, `Gemini`** — plus 24/7 assistants like **`Hermes` and `OpenClaw`** — via **MCP and pre-tool-call hooks**. It never proxies your LLM API traffic, needs no cloud account, and requires no wallet.

*Read [`01-system-blueprint.md`](01-system-blueprint.md) next for the one-page 30,000-foot system model, followed by behavioral specs [`02`–`05`](01-system-blueprint.md#5-repository--spec-routing-table).*

### What That Looks Like on a Tuesday

- **11:00 (`Cursor`):** You fix a flaky auth bug. Nektar saves the verified fix tied to your live auth files, seals any `> [!LOCK]` credentials into your **Locked Vault**, and swaps forgotten inline API keys into **Secret Door** placeholders.
- **15:00 (`Claude Code`):** Opens the same project and recalls that fix automatically — or flags it as drifted in `<2 ms` if your auth files changed since 11:00.
- **03:00 (`Hermes` 24/7):** Reads a poisoned webpage trying to rewrite `soul.md` or run a destructive shell command. Deterministic **Rules** block the action outside the LLM before anything touches disk.

## 1. The Problem & Who It Is For

When you run daytime coding agents alongside a 24/7 assistant, each tool keeps its own fragile `MEMORY.md` or `soul.md`. Fixes get rediscovered, notes silently go stale when code moves, secrets sit in plaintext, and any untrusted webpage, chat DM, or third-party skill can trick an agent into rewriting its own instructions. Model judgement is not a security boundary.

- **Primary user:** Solo multi-agent builders running daytime IDE agents plus a 24/7 assistant.
- **Second wave:** Small teams handing off one bounded project slice to a teammate, contractor, or reviewer.
- **Optional expansion:** Specialist creators answering paid remote questions via a **Live Oracle** without handing out copies of their notes.

## 2. The Wedge & Zero-Lock-In Guarantee

1. **Memory:** One encrypted local memory shared across all your agents, checked against live workspace files in `<2 ms` before recall so stale notes never mislead future sessions.
2. **Rules:** Deterministic rules evaluated **outside** the LLM decide what may enter memory, unlock secrets, or execute dangerous commands.
3. **Tamper-Evident History:** Every 20 seconds Nektar sends a free, anonymous 32-byte fingerprint of recent changes to public Hubs so nobody — including a compromised agent — can quietly rewrite history later (`--offline` disables all outbound traffic).
4. **Zero Cost & One-Command Exit:** Local use is \$0 and MIT-licensed forever with no account or wallet. One command exports everything back to clean plain Markdown or Obsidian folders, and existing proof files verify 100% offline even if `nektar.run` disappears.

## 3. Why Not Just…?

| Alternative | What it handles well | Gap Nektar closes |
|---|---|---|
| **Built-in IDE / chat memory** | Zero setup inside one vendor tool | Siloed per vendor; no live-file drift check; the LLM decides what to trust. |
| **Cloud memory APIs** (mem0, Zep, Letta) | Hosted retrieval for SaaS apps | Notes live on third-party servers; probabilistic retrieval; no deterministic rule gate. |
| **Plain `MEMORY.md` / Obsidian** | Readable local files in git | No staleness check; plaintext secrets; any tricked agent with file access can overwrite it. |
| **Model evals & prompt filters** | Testing which model behaves best | Scores the model rather than protecting the persistent memory and tools underneath it. |

## 4. Hard Non-Goals & Honesty Invariants

- **One brain across daytime and 24/7 agents:** Never split IDE coding agents and 24/7 assistants into separate products.
- **Rules protect Memory (not a standalone compliance cop):** Daily UX centers on memory continuity, drift hygiene, and secret safety (~50×/day), not hostile block screens (~1×/day).
- **Monetization stays out of the front door:** Paid **Live Oracles** are quarantined to creator surfaces; free local surfaces never show wallet or crypto prompts. Autonomous AI crypto-banking and static file selling are permanently removed.
- **Recorded, not omniscient:** Proofs establish *recorded + unaltered + derivable from locked Rules* via selective disclosure (not zero-knowledge proofs) — never external real-world truth or LLM internal reasoning. Every rule check ends in **`PROVEN`**, **`DENIED`**, or **`UNPROVABLE`**.

## 5. Canonical Glossary

Two orthogonal axes govern every record: **Space** (*where* — project namespace) and **Access Zone** (*who may read* — **`Public`**, **`Working Memory`**, **`Locked Vault`**). Never mix them, never expose internal wire integers in user copy, and never call anything except **`Locked Vault`** (or an Obsidian folder) a "vault".

| Term | Plain-English Meaning |
|---|---|
| **Memory** | The single encrypted local memory shared by all connected agents. |
| **Fragment (`space#seq`)** | The single immutable, content-hashed unit of truth linked by append-only revision edges; files are optional one-way projections. |
| **Read-Only Projection** | A one-way Markdown or Obsidian folder export — never authoritative over fragments. |
| **Rules** | Deterministic facts and rules evaluated outside the LLM to guard Memory, tools, and secrets. |
| **Space / Domain** | **Space** = project namespace holding Memory and Rules (e.g. `"finance"`); **Domain** = topic inside a Space (e.g. `"billing"`). |
| **Access Zones** | **`Public`** (safe to share + un-overridable base bans) · **`Working Memory`** (private across your connected local agents) · **`Locked Vault`** (`> [!LOCK]` secrets for you only, hidden from search, chat bots, and exports). |
| **Drift check** | The `<2 ms` check comparing a recalled note against live workspace files. |
| **Handoff Key** | An expiring scoped key opening one `Space + Domain + Access Zone + time window` without exposing the master key. |
| **Secret Door** | A forgotten inline API key or token auto-swapped for a `{{NAME}}` placeholder and unlocked only in RAM under active governance. |
| **Timestamping / Device sync** | **Timestamping** = free 32-byte history fingerprint sent to public Hubs; **Device sync** = opt-in end-to-end encrypted sync across your own paired machines. |
| **Proof Bundle / Memory-Pack** | **Proof Bundle** = offline-verifiable receipt of an evaluation; **Memory-Pack** = signed `Public` fragment transfer packet preserving creator origin and hop lineage. |
| **Live Oracle** | Optional creator setup answering paid remote questions while keeping raw Memory private on the owner's machine. |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable from Rules / blocked by a base `Public` ban / not derivable (hard silence). |
