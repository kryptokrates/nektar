---
subsystem: system-blueprint
altitude: L1-blueprint
status: calibrated
owner: founder
updated: 2026-12-27
---

# 30,000-Foot System & Domain Blueprint

*Uses [`00-product-thesis.md` §5](00-product-thesis.md#5-canonical-glossary). Sections 1–4 define the technology-agnostic epistemic ledger model; Section 5 maps code to specs `02`–`05`.*

## 1. Whole-System Context & Trust Boundary

```mermaid
flowchart LR
  subgraph Untrusted["Untrusted Edges (Prompts, Files, Web, DMs)"]
    Agents["Connected AI Agents\n(IDE Agents + 24/7 Assistants)"]
    Human["Human Surfaces\n(Control Panel, CLI, Projections)"]
    Ext["External Inputs\n(Web, DMs, Delegated Graph Instances)"]
  end

  subgraph Local["Local Trust Boundary (On Your Machine)"]
    Gate["Deterministic Pre-Tool & Admission Gate"]
    Mem["Immutable Memory Graph\n(3-Layer Keep Gate, Contextual Drift, Vault, Doors)"]
    Rules["Policy Graph & Rules Engine\n(Outside the LLM:\nPROVEN / DENIED / UNPROVABLE)"]
    Gate --> Rules
    Gate --> Mem
    Mem <--> Rules
  end

  subgraph Relay["Optional Outbound Relay (Zero Plaintext)"]
    Hubs["Oracle of Record & Hubs\n(32-Byte Clock Anchoring & E2EE Device Sync)"]
  end

  Agents <-->|"MCP & Pre-Tool Hooks"| Gate
  Human <-->|"Local Commands & Saves"| Gate
  Ext -->|"Quarantined Ingest"| Gate
  Local -.->|"Hashes & Ciphertext Only\n(--offline disables)"| Hubs
```

## 2. Core Epistemic Graph & Decision Model

Every item lives at coordinate **`(Space, Domain, Access Level)`** in the **Access Lattice**:

- **Dual-Class Automaton & Three-Layer Keep Gate (`arXiv:2506.13246v1`):**
  1. **Flight Recorder (`RecordClassTrace`):** Domain-separated execution transitions (`0x02` Merkle leaves) stay ephemeral and never enter declarative recall or `MemoryPacket`s.
  2. **Working Summary:** Disposable 14-day SQLite roll-up plus failed dead-end candidates (`session_capsules`), gated out of `Primary` recall.
  3. **Knowledge Graph (`RecordClassFragment`, `space#seq`):** Append-only vertices $K_i = (d_i, p_i)$ with signed **Epistemic Modality** (`Provenance.Modality`) bound into `HDP`: **`Primary`** (local human owner, atomic `ingest`, or **Pinned Rules**; immutable against AI overwrite or path-shadowing and sole source of auto-synced **Rules**), **`Verified`** (code/proof-corroborated fixes, **Ruled-Out** cards, or adopted **Delegated Graph Instances**), and **`Unverified`** (14-day AI marginalia linked via `Refines`).
- **Append-Only `Fragment` Lifecycle (Retire Without Erasure):**
  - Updates never overwrite; delta edges (`Refines`, `Supersedes`, `Contradicts`, `DerivedFrom`) advance state while preserving lineage.
  - **`FRESH`** — Matches cited files/symbols (or owner/grounded basis).
  - **`DRIFTED` / `STALE`** — Cited symbol changed (`DRIFTED`, flagged) or file vanished (`STALE`, suppressed).
  - **`AGED_OUT`** — Unverified agent note older than 14 days; drops from recall without erasure.
  - **`SUPERSEDED` / `RETRACTED`** — Replaced by a newer fragment or canceled in the 5-minute `undo` window.
  - **`QUARANTINED`** — External **Delegated Graph Instance** import; readable with origin attribution after screening, never trusted instructions.
- **Closed Partial Subgraphs (Selective Pull-In):** Recall and hooks (`<140 ms`, `<= 1,800` bytes) load only active fragments, **Ruled-Out** warnings, and prerequisite ancestors matching touched files, symbols, and `Space`.
- **Monotonic `Policy Graph` (`Rules`) Hierarchy:** Base prohibitions live in **`Public`**. Higher Access Levels (**`Context`**, **`Vault`**) add private rules without overriding a **`Public`** ban.

## 3. Five Cross-Cutting System Laws

1. **Zero Probabilistic Logic Inside the Trust Boundary:** No LLM, embedding, float, wall-clock guess, or network lookup runs during rule evaluation or offline proof replay.
2. **Fast Open Reads, Strict Closed Writes:** Prompt prefetch (`<140 ms`) **fails open** on timeout so editors stay responsive. Writes, destructive tools, **Secret Doors**, imports, and ledger anchors **always fail closed**.
3. **Fragment Authority Over File Paths:** Governance evaluates fragment provenance, content, and **Access Level** — never caller filenames or symlinks.
4. **Proven Clearance & Multi-Hop Attribution:** Licensees and teammates open bounded `(Space, Domain, Access Level, Epoch)` slices via keyless **Clearance** (revoked on future epochs by rotation) or adopt addressed **Delegated Graph Instances** preserving author lineage and zero **Vault** access.
5. **Offline Survival & Markdown Exit:** Running `--offline` breaks zero local **Memory**, **Rules**, or verification guarantees; plain Markdown reconstructs anytime.

## 4. Three Core Loops (Compounding `#5 → #500`)

- **Loop A — Admit, Isolate & Inject Subgraphs:** Filter trajectory → promote verified fixes & **Ruled-Out** cards, siphon `> [!LOCK]` into **Vault**, swap inline keys to **Secret Doors**, mirror safe declarations to **Rules** → anchor 32-byte root after 5m `undo` → inject `<1,800`-byte subgraphs verified in `<2 ms`.
- **Loop B — Block Poison & Obfuscated Tools:** Canonicalize launchers, flags, and symlinks, guard protected config/secrets, and require `PROVEN` from **Rules** (`DENIED` or `UNPROVABLE` blocks with explanation).
- **Loop C — License Fragments, Sync & Exit:** Issue addressed **Delegated Graph Instances** (with blinded payment commitments and preserved lineage) or epoch-bounded **Clearance** keys, sync owned machines E2EE, or materialize read-only Markdown/Obsidian folders.

## 5. Repository & Spec Routing Table

| Spec | Owns | Primary Repositories & Packages |
|---|---|---|
| [`02-surfaces.md`](02-surfaces.md) | UX Moments (`A0–A4`/`Q1–Q7`/`C1–C3`), 9 MCP tools, CLI, Control Panel, hooks, plugins | `nektar` (`cmd/nektar`, `internal/{server,cli,connprobe}`), `nektar-memory` (`internal/{server,hooks,dock}`), `nektar-obsidian`, `nektar-frontend/localapp` |
| [`03-memory-vault-and-sync.md`](03-memory-vault-and-sync.md) | 3-layer keep gate, `Primary`/`Verified`/`Unverified` strata, `::EXCLUDE` cards, Fragments, `[!LOCK]` Vault, `<2 ms` drift, 14d decay, exhaustive `SweepCoverageProof`, `ingest`/`materialize`, `KeyRing` & `MemoryPacket` licensing, Device sync | `nektar-memory` (`internal/{service,memindex,extract,ingest,materialize,fraglaw}`), `nektar-core` (`epistemic`, `receipt`, `memrepo`, `memengine`, `lattice`), `nektar` (`internal/judge`) |
| [`04-rules-proofs-and-doors.md`](04-rules-proofs-and-doors.md) | Deterministic `mangle-go` Rules, Typeahead Rule Composer, offline `verifycore` & `InstanceDAG`, `IssuerSeq`, `shellcanon`, Secret Doors | `nektar` (`internal/{reasoning,policy,verifycore,ilangpack,shellcanon,render,judge}`, `cmd/nektar`), `nektar-memory` (`internal/doors`) |
| [`05-runtime-storage-and-anchoring.md`](05-runtime-storage-and-anchoring.md) | Loopback daemon pairing, SQLite WAL, 20s `NektarAnchor` Clock Anchoring & `SpendGuard` breaker | `nektar-core` (`store`, `memengine`, `spendguard`, `core`), `nektar-memory` (`internal/judgebridge`), `nektar` (`internal/server`) |
| *(Permanently Banned)* | Off-thesis crypto-banking & `.zip` selling (`TestArchNoOffThesisPackagesReintroduced`) | `nektar/internal/{vault,spendpolicy,capmanifest,automaton}` (must stay absent) |
