---
subsystem: system-blueprint
altitude: L1-blueprint
status: calibrated
owner: founder
updated: 2026-12-25
---

# 30,000-Foot System & Domain Blueprint

*Uses [`00-product-thesis.md` §5](00-product-thesis.md#5-canonical-glossary). Sections 1–4 define the technology-agnostic model; Section 5 maps code to specs `02`–`05`.*

## 1. Whole-System Context & Trust Boundary

```mermaid
flowchart LR
  subgraph Untrusted["Untrusted Edges (Prompts, Files, Web, DMs)"]
    Agents["Connected AI Agents\n(IDE Agents + 24/7 Assistants)"]
    Human["Human Surfaces\n(Control Panel, CLI, Projections)"]
    Ext["External Inputs\n(Web, DMs, Memory-Packs)"]
  end

  subgraph Local["Local Trust Boundary (On Your Machine)"]
    Gate["Deterministic Pre-Tool & Write Gate"]
    Mem["Memory Engine\n(Fragments, Drift Check, Vault, Doors)"]
    Rules["Rules Engine\n(Outside the LLM:\nPROVEN / DENIED / UNPROVABLE)"]
    Gate --> Rules
    Gate --> Mem
    Mem <--> Rules
  end

  subgraph Relay["Optional Outbound Relay (Zero Plaintext)"]
    Hubs["Public Hubs\n(32-Byte Timestamps, E2EE Device Sync,\nOptional Live Oracles)"]
  end

  Agents <-->|"MCP & Pre-Tool Hooks"| Gate
  Human <-->|"Local Commands & Saves"| Gate
  Ext -->|"Quarantined Ingest"| Gate
  Local -.->|"Hashes & Ciphertext Only\n(--offline disables)"| Hubs
```

## 2. Core Domain & State Model

Every item lives at coordinate **`(Space, Domain, Access Zone)`**:

- **Immutable `Fragment` (`space#seq`):** Content-hashed, signed record linked by append-only edges (`Refines`, `Supersedes`, `Contradicts`, `DerivedFrom`). Indexes and exported folders are disposable projections.
- **`Fragment` Lifecycle:**
  - **`FRESH`** — Matches cited workspace files (or owner/grounded basis).
  - **`DRIFTED` / `STALE`** — Cited file changed (`DRIFTED`, labeled on recall) or disappeared (`STALE`, suppressed).
  - **`AGED_OUT`** — Uncorroborated agent note older than 14 days; drops from default recall without erasure.
  - **`SUPERSEDED` / `RETRACTED`** — Replaced by a newer fragment or canceled in the 5-minute `undo` window.
  - **`QUARANTINED`** — External **Memory-Pack** import; readable with provenance after screening, never trusted instructions.
- **Monotonic `Rules` Hierarchy:** Base prohibitions live in **`Public`**. Higher zones (**`Working Memory`**, **`Locked Vault`**) add private scope rules but can never override a **`Public`** ban.

## 3. Five Cross-Cutting System Laws

1. **Zero Probabilistic Logic Inside the Trust Boundary:** No LLM, embedding, float, wall-clock guess, or network lookup runs during rule evaluation or offline proof replay.
2. **Fast Open Reads, Strict Closed Writes:** Prompt prefetch (`<140 ms`) **fails open** on timeout so editors stay responsive. Writes, destructive tools, **Secret Doors**, imports, and spends **always fail closed**.
3. **Fragment Authority Over File Paths:** Governance evaluates fragment provenance, content, and **Access Zone** — never caller filenames or symlinks.
4. **Keyless Least Privilege:** Teammates and offline audits hold bounded **Handoff Keys** (`Space + Domain + Zone + Epochs`) with zero master-key or **Locked Vault** access.
5. **Offline Survival & Markdown Exit:** Running `--offline` breaks zero local **Memory**, **Rules**, or verification guarantees; plain Markdown reconstructs anytime.

## 4. Three Core Loops (+ Optional Creator Callout)

- **Loop A — Save, Isolate & Drift-Check:** Save note → siphon `> [!LOCK]` into **Locked Vault**, swap inline keys to **Secret Doors**, mirror safe declarations to **Rules** → timestamp 32-byte hash after 5m `undo` → verify cited files in `<2 ms` on recall.
- **Loop B — Block Poison & Obfuscated Tools:** Canonicalize launchers, flags, and symlinks, guard protected config/secrets, and require `PROVEN` from **Rules** (`DENIED` or `UNPROVABLE` blocks with explanation).
- **Loop C — Handoff, Device Sync & Exit:** Mint expiring **Handoff Keys** or `Public` **Memory-Packs**, sync owned machines E2EE, or materialize read-only Markdown/Obsidian folders.
- *Optional Creator Expansion:* Expose a **`Public`** slice via a **Live Oracle** answering paid queries while keeping source notes local.

## 5. Repository & Spec Routing Table

| Spec | Owns | Primary Repositories & Packages |
|---|---|---|
| [`02-surfaces.md`](02-surfaces.md) | UX Moments (`A0–A4`/`Q1–Q7`/`C1–C3`), 9 MCP tools, CLI, Control Panel, hooks, plugins | `nektar` (`cmd/nektar`, `internal/{server,cli}`), `nektar-memory` (`internal/{server,hooks}`), `nektar-hermes`, `nektar-obsidian`, `nektar-frontend/localapp` |
| [`03-memory-vault-and-sync.md`](03-memory-vault-and-sync.md) | Fragments, `[!LOCK]` Vault, `<2 ms` drift, 14d decay, `ingest`/`materialize`, `KeyRing`, `MemoryPacket`, Device sync | `nektar-memory` (`internal/{service,memindex,ingest,materialize,fraglaw}`), `nektar-core` (`memrepo`, `lattice`), `nektar` (`internal/judge`) |
| [`04-rules-proofs-and-doors.md`](04-rules-proofs-and-doors.md) | Deterministic `mangle-go` Rules, Typeahead Rule Composer, offline `verifycore`, `IssuerSeq`, `shellcanon`, Secret Doors | `nektar` (`internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge}`, `cmd/nektar`), `nektar-memory` (`internal/doors`) |
| [`05-runtime-storage-and-oracles.md`](05-runtime-storage-and-oracles.md) | Loopback daemon pairing, SQLite WAL, 20s Timestamping + *Optional:* `SpendGuard` & `BRC-105` Live Oracles | `nektar-core` (`store`, `memengine`, `spendguard`, `core`), `nektar-memory` (`internal/judgebridge`), `nektar` (`internal/{verdictstore,offers}`) |
| *(Permanently Banned)* | Off-thesis crypto-banking & `.zip` selling (`TestArchNoOffThesisPackagesReintroduced`) | `nektar/internal/{vault,spendpolicy,capmanifest,automaton}` (must stay absent) |
