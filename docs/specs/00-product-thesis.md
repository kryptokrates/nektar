---
subsystem: product-thesis
status: calibrated
owner: founder
updated: 2026-12-22
---

# Nektar Product Thesis — Shared Agent Brain, Immune System & BSV Memory Exchange

## One-Sentence Identity

**Nektar is the shared Brain & Immune System underneath all your AI agents (`Hermes`, `OpenClaw`, `Claude Code`, `Cursor`, `Codex`) — so your agents share one drift-free memory, can never get their memory poisoned, and can safely hand off or monetize verified Brain-Packs on BSV.**

## Plain-English Access Zones (Replacing Numeric `0 / 25 / 80` Jargon)

Always use these three human names in docs, specs, and UX (numeric codes exist only as internal wire integers):

1. **`Public` (wire `0`):** Safe to share externally in Brain-Packs, Proof Cards, and base Immune-System bans that higher zones can never override.
2. **`Working Memory` (wire `25`):** Everyday private notes readable by your connected local agents (`Hermes` 24/7 + `Claude`/`Cursor` daytime) — stays private on your machine.
3. **`Locked Vault` (wire `80`):** Passwords, API keys, and `> [!LOCK]` passages — hidden from keyword search (`FTS5`), blocked from Telegram/Discord/browser chat bots, and automatically redacted before any export.

## The Four Load-Bearing Pillars

1. **Pillar 1 — One Shared, Drift-Checked Brain (`nektar-memory` + `nektar-core/{store,memrepo}`):**
   - Encrypted local Git-DAG fragments outlive every monthly agent-tool change and project cleanly to Markdown/Obsidian with zero third-party plugins.
   - `> [!LOCK]` passages siphon straight into the **Locked Vault** before indexing; recalled **Working Memory** notes check live workspace files in `<2 ms` so stale knowledge is flagged automatically.
2. **Pillar 2 — Hard Immune System (`nektar-core/memengine` + `nektar/internal/{reasoning,policy,verifycore,ilangpack}`):**
   - Deterministic Google Mangle rules outside the LLM protect the Brain: untrusted webpages, Telegram DMs, overnight crons, and imported skills cannot hijack `soul.md` / `MEMORY.md`, contradict locked facts, or leak **Locked Vault** secrets.
   - One canonical `mangle-go` engine verifies proofs identically across CLI, server, and browser `verifycore.wasm`.
3. **Pillar 3 — Scoped Handoff Keys (`nektar-core/lattice` + `archive` + `backup`):**
   - `KeyRing` bundles unlock *only* a chosen `(Space, Access Zone, Time Window MinEpoch..MaxEpoch)` using binary key trees — enabling safe contractor/team continuity handoffs with **zero** master-key exposure.
4. **Pillar 4 — Poison-Proof BSV Live Oracle & Anti-Poisoning Exchange (`nektar/internal/{verdictstore,offers}` + `community-md-pool`):**
   - **Live Pay-Per-Answer Oracles (zero `.zip` piracy):** Keep specialist agent memory private on your own machine (`offers publish --tunnel`) and earn BSV micropayments (`BRC-105` HTTP 402 `x-bsv-payment`) per selective-disclosure answer (`nektarr1.*`). Commercial `.zip` selling is intentionally omitted so specialist memory is never pirated after a single download.
   - **3-Payer Anti-Poisoning Community Pools & Proof Cards:** Share free `.proof.html` Proof Cards and gate community Markdown contributions behind `>= 3` independent paying BSV wallets + `Public`-zone prompt-injection and Sybil self-tip bans before promotion.

## Hard Non-Goals & Anti-Drift Boundaries

- **One product across 24/7 and daytime agents:** Do not split `Hermes`/`OpenClaw` and developer IDEs into separate products — uniting one protected brain across both is the core wedge.
- **Rules serve the Brain:** Do not pitch an abstract standalone "decision engine"; rules are the **Immune System** certifying memory integrity and safe imports.
- **Frozen off-thesis surface (do not expand):** Autonomous AI crypto-banking (`internal/vault` 2-of-2 spend cages, `internal/spendpolicy` BRC-181 allowances, `internal/capmanifest` BRC-179, `internal/automaton` L1 state covenants).

## Honesty Invariants

- **Selective disclosure, not ZK-SNARKs:** Proofs reveal cited committed atoms and Merkle/prefix-slice paths.
- **Recorded, not omniscient:** Proofs establish *recorded + unaltered + consistent with the locked rulebook*, never external real-world truth.
