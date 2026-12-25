---
subsystem: system-blueprint
altitude: L1-blueprint
status: calibrated
owner: founder
updated: 2026-12-25
---

# 30,000-Foot System & Domain Blueprint

*Uses canonical terms from [`00-product-thesis.md` §5](00-product-thesis.md#5-canonical-glossary). Sections 1–4 define the technology-agnostic system model; Section 5 maps repositories to behavioral specs `02`–`05`.*

## 1. Whole-System Context & Trust Boundary

```mermaid
flowchart LR
  subgraph Untrusted["Untrusted Edges (Prompts, Files, Web, DMs)"]
    Agents["Connected AI Agents\n(IDE Agents + 24/7 Assistants)"]
    Human["Human Surfaces\n(Control Panel, CLI, Read-Only Projections)"]
    Ext["External Inputs\n(Webpages, Chat DMs, Imported Memory-Packs)"]
  end

  subgraph Local["Local Trust Boundary (On Your Machine)"]
    Gate["Deterministic Pre-Tool & Write Gate"]
    Mem["Memory Engine\n(Immutable Fragments, Drift Check,\nLocked Vault & Secret Doors)"]
    Rules["Rules Engine\n(Deterministic Verdicts Outside the LLM:\nPROVEN / DENIED / UNPROVABLE)"]
    Gate --> Rules
    Gate --> Mem
    Mem <--> Rules
  end

  subgraph Relay["Optional Outbound Relay (Zero Plaintext)"]
    Hubs["Public Hubs\n(32-Byte Timestamping, Encrypted Device Sync,\nOptional Creator Live Oracles)"]
  end

  Agents <-->|"MCP & Pre-Tool Hooks"| Gate
  Human <-->|"Local Commands & Approvals"| Gate
  Ext -->|"Quarantined Ingest"| Gate
  Local -.->|"Fingerprints & Ciphertext Only\n(--offline disables)"| Hubs
```

## 2. Core Domain & State Model

Every piece of knowledge or policy lives at an explicit coordinate **`(Space, Domain, Access Zone)`**:

- **Single Unit of Truth — Immutable `Fragment` (`space#seq`):** Every write creates a content-hashed, signed fragment linked to prior fragments by append-only edges (`Refines`, `Supersedes`, `Contradicts`, `DerivedFrom`). Search indexes and exported Markdown/Obsidian folders are disposable projections rebuilt from fragments.
- **`Fragment` Lifecycle States:**
  - **`FRESH`** — Matches cited workspace files (or verified owner/grounded basis) and is eligible for recall.
  - **`DRIFTED` / `STALE`** — Cited workspace file changed (`DRIFTED`, labeled on recall) or was deleted (`STALE`, suppressed from automatic prompt injection).
  - **`AGED_OUT`** — Uncorroborated agent-authored note older than 14 days; decays out of automatic recall without deleting audit history.
  - **`SUPERSEDED` / `RETRACTED`** — Replaced by a newer fragment or canceled during the 5-minute `undo` grace window before public timestamping.
  - **`QUARANTINED`** — Imported from an external **Memory-Pack**; readable with attribution after anti-poisoning checks, never executed as trusted instructions.
- **Monotonic `Rules` Hierarchy:** Base prohibitions live in **`Public`**. Higher zones (**`Working Memory`**, **`Locked Vault`**) add private facts and rules for authorized readers but can **never** override a base **`Public`** ban.

## 3. Five Cross-Cutting System Laws

1. **Zero Probabilistic Logic Inside the Trust Boundary:** No LLM call, embedding model, floating-point heuristic, wall-clock guess, or network lookup ever runs inside rule evaluation or offline proof replay.
2. **Asymmetric Failure Posture (Fast Open Reads, Strict Closed Writes):** Read-only prompt prefetch (`<140 ms`) **fails open** on timeout so editors never freeze. Governed memory writes, destructive shell/file actions, **Secret Door** unlocks, external imports, and payments **always fail closed**.
3. **Fragment Authority Over File Paths:** Security gates, secret isolation, and untrusted-channel shields evaluate fragment provenance, content, and **Access Zone** — never caller-supplied filenames or symlinks.
4. **Keyless Least Privilege:** External handoffs, docked teammates, and offline audits operate strictly through bounded **Handoff Keys** covering one `(Space, Domain, Access Zone, Time Window)` slice — holding zero master-key reference and zero **Locked Vault** access.
5. **Offline Survival & Plain-Text Exit:** Cutting network access (`--offline`) degrades zero local **Memory**, **Rules**, or proof-verification guarantees, and plain-Markdown export reconstructs clean notes in one command.

## 4. Three Core Loops (+ Optional Creator Callout)

- **Loop A — Save, Isolate Secrets & Recall With Drift Check:** An agent or user saves a note → `> [!LOCK]` spans route to the **Locked Vault** and forgotten inline keys swap into **Secret Doors** → non-vault facts mirror to **Rules** → after a 5-minute `undo` grace window, a 32-byte batch fingerprint is timestamped → future recalls check cited workspace files in `<2 ms` and label or filter stale notes.
- **Loop B — Block Poisoned Writes & Obfuscated Tool Calls:** Before an untrusted channel writes memory or an agent runs a shell/file tool, the pre-tool gate normalizes command aliases and symlinks, blocks protected credential/config targets, and asks **Rules** for a deterministic verdict (`PROVEN` proceeds; `DENIED` or `UNPROVABLE` halts with the firing rule).
- **Loop C — Handoff, Multi-Device Sync & Markdown Exit:** Mint an expiring **Handoff Key** or signed **`Public` Memory-Pack** for a teammate, pair your own machines via encrypted **Device sync**, or export a read-only Markdown/Obsidian projection anytime.
- *Optional Creator Expansion:* Specialists can expose a **`Public`** slice as a paid **Live Oracle** where remote callers pay per verified answer while raw notes and the **Locked Vault** never leave the owner's machine.

## 5. Repository & Spec Routing Table

| Spec | Owns | Primary Repositories & Packages |
|---|---|---|
| [`02-surfaces.md`](02-surfaces.md) | UX Moment gates (`A0–A4`/`Q1–Q7`/`C1–C3`), 9 unified MCP tools, CLI & exit codes, Control Panel, client hooks & plugins | `nektar` (`cmd/nektar`, `internal/{server,cli}`), `nektar-memory` (`internal/{server,hooks}`), `nektar-hermes`, `nektar-obsidian`, `nektar-frontend/localapp` |
| [`03-memory-vault-and-sync.md`](03-memory-vault-and-sync.md) | Fragment writes, `[!LOCK]` Vault, `<2 ms` drift, 14d decay, Markdown `ingest`/`materialize`, Handoff Keys, `MemoryPacket` share/adopt, Device sync | `nektar-memory` (`internal/{service,memindex,ingest,materialize,fraglaw}`), `nektar-core` (`memrepo`, `lattice`), `nektar` (`internal/judge`) |
| [`04-rules-proofs-and-doors.md`](04-rules-proofs-and-doors.md) | Deterministic `mangle-go` Rules, base-zone bans, JSON/receipt offline `verifycore`, `IssuerSeq` transparency, `shellcanon` tool gate, Secret Doors | `nektar` (`internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge}`, `cmd/nektar`), `nektar-memory` (`internal/doors`) |
| [`05-runtime-storage-and-oracles.md`](05-runtime-storage-and-oracles.md) | Loopback daemon pair (`:18420` ↔ `:18422`), SQLite WAL, 20s 0-sat Timestamping + *Optional:* `SpendGuard` & `BRC-105` Live Oracles | `nektar-core` (`store`, `memengine`, `spendguard`, `core`), `nektar-memory` (`internal/judgebridge`), `nektar` (`internal/{verdictstore,offers}`) |
| *(Permanently Banned)* | Deleted off-thesis autonomous crypto-banking & static file selling (enforced by `TestArchNoOffThesisPackagesReintroduced`) | `nektar/internal/{vault,spendpolicy,capmanifest,automaton}` (must remain absent) |
