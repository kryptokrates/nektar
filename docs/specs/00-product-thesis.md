---
subsystem: product-thesis
status: calibrated
owner: founder
updated: 2026-12-22
---

# Nektar Product Thesis

> **One shared memory for all your AI agents — that can't be poisoned and never leaks your secrets.**
>
> Runs locally as a ~22 MB background daemon wired into **`Claude Code`, `Cursor`, `Codex`, `Gemini`** — plus 24/7 assistants like **`Hermes` and `OpenClaw`** — via **MCP and pre-tool-call hooks**. It never proxies your LLM API traffic, needs no cloud account, and requires no wallet.

*This page is written for people outside the project. Spec Cards `01`–`07` are the internal engineering contracts behind it: Pillars `01`–`04`, enforcement hooks (`05`), and the daemon & storage seams (`06`–`07`).*

### What That Looks Like on a Tuesday

- **11:00 (`Cursor`):** You fix a flaky auth bug. Nektar saves the verified fix anchored to your auth code's hash and moves a `> [!LOCK]` paragraph holding client creds straight into your **Locked Vault** (and auto-swaps any forgotten inline API key into a **Secret Door** placeholder).
- **15:00 (`Claude Code`):** Hits the same package and recalls that fix automatically — or flags it as drifted in `<2 ms` if your auth code changed since 11:00.
- **03:00 (`Hermes` 24/7):** Reads a poisoned webpage trying to rewrite `soul.md` or run `rm -rf`. Nektar's **Rules** block the write outside the LLM before anything touches disk.

## 1. The Problem (In One Paragraph)

If you run more than one AI agent — say `Claude Code` or `Cursor` during the day plus a 24/7 `Hermes` / `OpenClaw` assistant overnight — each tool keeps its own fragile `MEMORY.md` / `soul.md`. Knowledge gets rediscovered, notes silently go stale when the code changes, and any agent that reads an untrusted webpage, Telegram DM, or stranger-authored skill can rewrite its own memory or leak an API key. The model's "judgement" is the only thing standing between your agents and a poisoned brain — and **taste is not a security boundary**.

## 2. Who It's For (First)

**The solo multi-agent power user:** runs a 24/7 assistant **and** daytime coding agents, already maintains `MEMORY.md` / `soul.md` by hand, and has been bitten at least once by a stale note, a sketchy skill, or a prompt injection.

- **Second wave — small teams:** share one slice of an agent's memory with a teammate or contractor (Pillar 3).
- **Later — creators:** earn from specialist memory without handing out copies (Pillar 4).

## 3. What Nektar Does — The Wedge

**One product, two halves that only make sense together:**

1. **Brain (Pillar 1):** Every connected agent reads and writes one encrypted local memory. Before a note is recalled, Nektar checks it against your live files in `<2 ms` and flags anything that went stale.
2. **Rules (Pillar 2):** Deterministic rules that run **outside** the LLM decide what may enter that memory. Untrusted webpages, chat DMs, overnight crons, and imported skills cannot overwrite `soul.md` / `MEMORY.md`, contradict locked facts, or read secrets — no matter how convincing the prompt.

**Tamper-evident by default:** every 20 seconds Nektar timestamps a 32-byte fingerprint of your latest memory and rules on public Hubs (BSV), so nobody — including a compromised agent — can quietly rewrite history later. AI agents can effortlessly fabricate a convincing log after the fact; timestamping commits a fingerprint into an independently passing history that neither an agent nor an operator can manufacture. Your notes never leave your machine. Timestamping is Hub-sponsored at 0 sats (no wallet needed), queues locally while offline, and `--offline` turns it off.

Supporting features, not the headline:

3. **Handoff Keys (Pillar 3):** Give a teammate, contractor, or auditor exactly one slice of memory — *which project, which topic, which Access Zone, which dates* — without ever sharing your master key.
4. **Creator Exchange (Pillar 4, expansion):** Keep specialist memory private on your own machine and answer paid questions over BSV micropayments, plus community note pools that require `>= 3` independent paying wallets before anything is trusted. Not required to use Nektar.

### Three Access Zones

| Access Zone | Who can read it | What belongs here |
|---|---|---|
| **`Public`** | Anyone you share with (stays local until you export/publish) | Reusable Brain-Packs, Proof Cards, and base Rule bans (placed at the lowest layer only so higher zones can never bypass them — nothing leaves your machine unless you export or publish it). |
| **`Working Memory`** | Your connected local agents only | Everyday private notes shared across your agents, on your machine. |
| **`Locked Vault`** | You only (`> [!LOCK]`) | Passwords, API keys, sensitive passages — hidden from search, blocked from chat bots, redacted on every export. |

### Spec Card Map

| Card | Group | Covers |
|---|---|---|
| [`01`](01-living-memory-and-drift.md) | Pillar 1 | Brain writes, `[!LOCK]` siphon, drift check |
| [`02`](02-immune-system-and-zip-proof.md) | Pillar 2 | Law Book rules, offline proof replay |
| [`03`](03-scoped-handoff-keyrings.md) | Pillar 3 | Scoped Handoff Keys (`KeyRing`) |
| [`04`](04-bsv-brain-pack-exchange.md) | Pillar 4 (expansion) | Live Oracles, Community Pools |
| [`05`](05-hooks-secret-doors-and-shellcanon.md) | Enforcement hooks | Pre-tool gating, Secret Doors, shell canonicalization |
| [`06`](06-companion-bridge-and-daemon-lifecycle.md) | Runtime seam | `:18420` ↔ `:18422` daemon pairing |
| [`07`](07-sqlite-wal-anchoring-and-spendguard.md) | Storage seam | SQLite WAL, timestamping, `SpendGuard` |

## 4. Why Not Just…?

| Alternative | What it's good at | What it leaves open (and Nektar covers) |
|---|---|---|
| **Built-in tool memory** (Claude, Cursor, ChatGPT memories) | Zero setup inside one tool | Locked to one vendor; nothing shared across your other agents; no drift check; the model decides what to write. |
| **Cloud memory APIs** (mem0, Zep, Letta) | Hosted retrieval for app builders | Your memory lives on someone else's server; retrieval is probabilistic; no hard rule layer outside the model. |
| **Plain `MEMORY.md` in git / Obsidian** | Simple, readable, versioned | Manual curation; no staleness detection; any agent with file access can be tricked into rewriting it; secrets sit in plaintext. |
| **Guardrail & eval tools** (Lakera, Promptfoo, model evals) | Choosing and testing *which model* to trust | They score the model; they don't protect the memory it runs on. **Complementary:** evals pick the model, Nektar protects the memory. |

## 5. How We Prove It (No Taste Required)

Only measurable, reproducible claims belong here.

| Claim | Evidence today |
|---|---|
| Stale notes are flagged before recall in `<2 ms` | Spec Card `01` (I4), drift check bounded to `2 MiB` per file |
| Remembering a note costs `~0.47 ms` locally | [`BENCHMARKS.md`](../../BENCHMARKS.md) |
| Guardrails block red-team command rewrites with a receipt | Red-team cases in `cmd/nektar/gate_cmd_test.go` |
| Reproducible zero-LLM memory-poisoning, Stock-Scam cherry-picking & secret-exfiltration corpus blocks 15/15 attacks (`0` false positives) | `nektar eval poison` (`cmd/nektar/eval_cmd.go:55`, `TestEvalPoisonReproducibleSuite`) |
| Every proof replays offline with one engine (CLI, server, browser) | WASM differential parity tests (Spec Card `02`, I4) |

## 6. Hard Non-Goals & Anti-Drift Boundaries

- **One product across daytime and 24/7 agents:** Do not split developer IDEs (`Claude Code`/`Cursor`/`Codex`) and 24/7 assistants (`Hermes`/`OpenClaw`) into separate products — uniting one protected brain across both is the core wedge.
- **Rules protect Brain:** Do not pitch an abstract standalone "decision engine"; **Rules** protect Brain integrity and safe imports.
- **BSV stays out of the headline:** Pillar 4 is an optional creator expansion. Lead every outsider surface with **Brain & Rules**.
- **Removed off-thesis surface (do not reintroduce):** Autonomous AI crypto-banking (`internal/vault` 2-of-2 spend cages, `internal/spendpolicy` BRC-181 allowances, `internal/capmanifest` BRC-179, `internal/automaton` L1 state covenants) has been deleted and is blocked from reintroduction by `TestArchNoOffThesisPackagesReintroduced`.

## 7. Honesty Invariants

- **Recorded, not omniscient:** Proofs establish *recorded + unaltered + consistent with the locked rulebook*, never external real-world truth.
- **Event accountability, not mind-reading:** Receipts and Proof Cards prove what inputs, tool outputs, deterministic verdicts, and human approvals were recorded (and when) — never that an LLM's prose explanation reflects its internal computation.
- **Selective disclosure, not ZK-SNARKs:** Proofs reveal cited committed facts and their Merkle paths.
- **Three outcomes only:** every rule check ends in `PROVEN`, `DENIED`, or `UNPROVABLE` — never a guess.

## 8. Glossary (All Specs, MCP Tools, CLI, Docs & Comments Must Use Exactly These Names)

Two orthogonal axes govern everything in Nektar: **Space** (*where* — project namespace holding both Brain notes and Law Book rules) and **Access Zone** (*who may read* — `public` / `working_memory` / `locked_vault`). Never mix them, and never overload the word "vault" outside **Locked Vault** (or explicit "Obsidian vault").

| Term | Plain English |
|---|---|
| **Brain** | The one encrypted local memory all your agents share (`nektar-memory`, `:18422`). |
| **Rules** | Deterministic rules outside the LLM that decide what may enter or leave memory (`nektar`, `:18420`). |
| **Space** | A project namespace (`space`, e.g. `"finance"`, `"personal"`) holding both your Brain notes and its Law Book *(internally: shard; never exposed as `shard` or `ledger` in UX/MCP/CLI docs)*. |
| **Domain** | A topic inside a Space (e.g. `"billing"`). |
| **Access Zones** | `Public` (`public`) / `Working Memory` (`working_memory`) / `Locked Vault` (`locked_vault`) — who may read a note or rule. Wire numbers (`0`/`25`/`80`) never appear in user copy. |
| **Drift check** | The `<2 ms` comparison of a recalled note against your live files. |
| **Handoff Key** | An expiring key that opens one Space + Domain + Access Zone + epoch window (internally: `KeyRing`). |
| **Secret Door** | An API key or token Nektar found in your notes and swapped for a `{{NAME}}` placeholder (`bsecret://`); the real value stays encrypted on your machine. **Locked Vault** holds passages *you* mark with `> [!LOCK]`; **Secret Doors** catch keys you forgot to mark (never call a Secret Door a "vault"). |
| **Timestamping** | The free, default 32-byte fingerprint sent to public Hubs 20 seconds after edits so history can't be quietly rewritten (`--offline` / `NEKTAR_OFFLINE=1` turns it off). |
| **Device sync** | Opt-in, end-to-end encrypted sync of your Law Book rules, facts, and note summaries between your own machines (`nektar sync pair` / `nektar sync join`), relayed through the same Hubs. |
| **Law Book** | The signed set of facts and rules enforced inside a Space. |
| **Proof Card** | A self-contained `.proof.html` file anyone can open offline to check what an agent did. |
| **Brain-Pack** | A shareable, verifiable bundle of `Public` memory and rules. |
| **Live Oracle** | Specialist memory that stays on its owner's machine and answers paid questions (Pillar 4). |
| **Community Pool** | A quarantine where shared notes need `>= 3` independent paying wallets plus safety checks before promotion (Pillar 4). |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable from the rules / blocked by a base `Public`-zone ban / not derivable — Nektar stays silent. |
