---
subsystem: product-thesis
status: calibrated
owner: founder
updated: 2026-12-23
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

## 2. Who It's For & What They Ask at Each Moment

**Primary persona — the solo multi-agent power user:** runs a 24/7 assistant (`Hermes` / `OpenClaw`) **and** daytime coding agents (`Claude Code` / `Cursor` / `Codex` / `Gemini`), already maintains `MEMORY.md` / `soul.md` by hand, and has been bitten at least once by a stale note, a sketchy skill, or a prompt injection.

- **Second wave — small teams:** share one slice of an agent's memory with a teammate, contractor, or PR reviewer (Pillar 3).
- **Later — creators (optional expansion):** earn from specialist memory without handing out copies (Pillar 4).

A skeptical reader scanning `nektar.run`, an active user on Day 14, and an optional Live Oracle creator ask **completely different questions**. Mixing those moments — or building daily UX around pre-install Merkle skepticism or creator monetization — breaks both trust and retention.

### 2.1 Moment A — Before Installing (60-Second Trust Gate)

*Surfaces: [site/index.html](../../site/index.html), top of [README.md](../../README.md), and [site/docs/index.html](../../site/docs/index.html) `#start`.*

1. **A0 — Concrete Tuesday pain & fit (must land in the first 5 seconds, before `#1–#4`):** *What real AI screw-up does this stop today without wrecking my workflow — and why isn't `CLAUDE.md`, `MEMORY.md`, or built-in IDE memory enough?*
2. **A1 — Privacy & zero-crypto friction (two distinct fears):**
   - *Exfiltration:* Do my notes, secrets, or prompts ever touch your servers or a blockchain? *(No — encrypted fragments stay on your machine, LLM API traffic is never proxied, default timestamping sends only a 32-byte anonymous fingerprint, and `--offline` disables even that.)*
   - *Wallet/stigma friction:* Do I have to buy tokens, manage a wallet, sign up, or explain "blockchain" to my team? *(No account, no wallet, no tokens.)*
3. **A2 — Cost, zero-lock-in exit & 60-second trial:** *Is local use \$0 forever? When does anything ever cost money? If `nektar.run` vanishes tomorrow, can I export back to plain `.md` files and still verify old proofs offline? How do I test it in 60 seconds?* (`nektar setup` + `nektar demo -open`.)
4. **A3 — Independent verification without vendor trust:** *Can an outsider verify a `.zip` proof bundle, `.receipt.json` audit snapshot, or receipt 100% offline without trusting Nektar's servers?* (Local Nektar app, `nektar verify`, `nektar eval poison`.)
5. **A4 — Two-sided failure posture:**
   - *No reckless fail-open:* If Nektar crashes or lacks proof on a risky command or governed write, it stops (`DENIED` / `UNPROVABLE`) — never guesses.
   - *No editor-freezing annoyance:* Read-only `<140 ms` memory prefetch fails open on timeout so typing never stalls, and any block names the exact rule that fired.

### 2.2 Moment B — While Actually Using Nektar (Day 1–30 Retention Gate)

*Surfaces: `nektar` CLI status, MCP tool responses, pre-tool hook feedback, and `nektar doctor`.*

Active users hit **Memory** (`remember` / `recall`) ~50× a day and hit a `DENIED` rule block ~1× a day. Daily UX must center on **Q1–Q7** (ranked by frequency and churn risk), not purely on hostile audit/block screens:

1. **Q1 — Cross-agent continuity & liveness (solving "Silence by Design"):** *"Are all my agents actually wired in right now, and does `Claude Code` already know what `Cursor` or `Hermes` just solved without me re-explaining it?"* (`<20 ms` invisible hooks feel identical to broken hooks unless `nektar` status / `nektar doctor` and recall attribution make cross-agent pickups obvious.)
2. **Q2 — Memory hygiene, drift & slop control:** *"What did my AI auto-save behind my back today, did it go stale when my code changed, and how do I kill a bad note in 5 seconds?"* (Answered by `<2 ms` live file-hash **Drift checks** labeling `FRESH` vs. `DRIFTED`/`STALE`, 14-day decay on uncorroborated `agent_unverified` notes, dead-end separation, the 5-minute `nektar undo` grace window, and `hygiene` `forget`/`refute`.)
3. **Q3 — Project / `Space` bleed:** *"Which `Space` am I in right now — is Client A's repo bleeding into Client B or my personal `Hermes` chat?"* (Explicit `Space` scoping across CLI, MCP, and prefetch.)
4. **Q4 — Forgotten secrets (not just intentional `[!LOCK]`):** *"My agent or I just touched `.env` or pasted an API key without wrapping it in `> [!LOCK]` — can search, chat bots, or sync see it?"* (**Locked Vault** isolates `> [!LOCK]` passages; **Secret Doors** auto-swap forgotten inline tokens into `{{NAME}}` `bsecret://` placeholders; `nektar share -preview` shows an explicit **Shared vs. Private** diff before anything leaves the machine.)
5. **Q5 — Context-window (`/context`) & latency tax:** *"Is Nektar bloating my prompt tokens with giant MCP schemas and old notes, or slowing down my coding loop?"* (Compact unified **9-tool** MCP surface, `1,800`-byte stale-filtered prefetch cap, `<140 ms` pre-hook ceiling, `<5 ms` local search.)
6. **Q6 — 10-second block escape hatch (daytime) & overnight summary (24/7):**
   - *At the keyboard:* *"Why did it say `DENIED` / `UNPROVABLE` (`REFUSED-POLICY`), which exact rule fired or fact was missing, and how do I fix or approve a legit task in 10 seconds without `nektar down`?"*
   - *Morning check (`Hermes` / `OpenClaw`):* *"What did webpages, skills, or DMs try to write or run while I slept, and what did **Rules** block?"*
7. **Q7 — Frictionless handoff & proof preview:** *"An agent hit a rate limit / I'm opening a PR — can I jump tools (`nektar handoff --copy`) or share a signed `.zip` / `.receipt.json` proof (`nektar proof`, `nektar pr`) knowing zero private context slipped in?"*

### 2.3 Moment C — Quarantined Creator Tab Only (Pillar 4 Expansion)

*Surfaces: `nektar store` and [site/docs/index.html](../../site/docs/index.html) `#creators` — never mixed into the front-door pitch.*

Drop *"How much money did I make selling my fragments?"* everywhere: 98% of users never arrive to monetize notes, front-door monetization triggers fear **A1**, and Nektar intentionally removed static fragment/`.zip` sales (which suffer instant copy-piracy). For the ~2% running **Live Oracles** or **Community Pools**, questions fire in this order:

1. **C1 — Private Memory & IP non-exposure:** *"Can outside agents pay per check (`BRC-105` HTTP 402) without my raw notes, full Rules, or **Locked Vault** ever leaving my machine?"* (Selective-disclosure `nektarr1.*` receipts default to `Public` ceiling; **Locked Vault** is always rejected.)
2. **C2 — Unmet buyer demand (`UNPROVABLE` gap signal):** *"Which paid queries returned `UNPROVABLE` this week so I know what high-value facts or rules to add next?"*
3. **C3 — Settled queries, satoshi earnings & node health:** *"How many paid checks settled, what did my Live Oracle earn net of fees under `SpendGuard`, and are my `--tunnel` and wallet healthy?"*

### 2.4 Surface Routing Matrix

| Surface | Target Persona & Moment | Must Answer Clearly | Must Quarantine / Omit |
|---|---|---|---|
| [site/index.html](../../site/index.html) & top of [README.md](../../README.md) | Skeptical builder (60s gate) | **A0–A4** (Tuesday pain, local/zero-wallet privacy, \$0 + plain-`.md` exit + 60s `nektar demo -open`, offline proof, fail-closed safety) | Raw crypto/BSV jargon, wire tier integers (`0`/`25`/`80`), creator earnings |
| `nektar` CLI, MCP, hooks & [docs/GUIDE.md](../GUIDE.md) | Active user (Day 1–30) | **Q1–Q7** (agent hook liveness, drift/slop/5m `undo`, active `Space`, **Locked Vault** + **Secret Doors**, low token/latency tax, 10s rule diagnosis, `share -preview` / `handoff`) | Repeated onboarding pitches or unprompted wallet prompts |
| `nektar store` & `/docs#creators` | Specialist creator (2% opt-in) | **C1–C3** (selective-disclosure IP safety, `UNPROVABLE` demand gaps, settled sats & tunnel health) | Any claim of static fragment/`.zip` selling |

### 2.5 Local Control Panel & Headless CLI Contract (Tailscale Model)

Running `nektar` on desktop (or double-clicking `nektar.exe`) opens a single calm native desktop Control Panel window (`github.com/kryptokrates/nektar-frontend/localapp`, zero browser tab, zero external TUI binary) while keeping all daily work headless:

- **Instant warm start, background tray & `cwd` Space pinning:** Auto-starts local daemons quietly, hides to the system tray on `[×]` so connected AI agents stay protected in the background, and auto-pins to the current directory's `Space` (**Q3**). Header badges show `[OFFLINE]` or `[TESTNET]` only when non-default — never a permanent `MAIN` chain badge. On headless hosts without a desktop display, `nektar` prints the plain-text `nektar status` summary.
- **One calm main screen + focused slide-over sheets:**
  1. **Control Panel (default):** `Protection` (`Guardrail | Strict`), `Memory` (active note count, drifted count, sealed **Locked Vault** count **Q4**), `Agents` (live hook freshness **Q1** + per-agent Space scope), `Needs You` (pending approvals, 5-minute `undo` countdowns, `[DRIFTED]` alerts **Q2**, smart `Wallet low` only when paid `Trusted Mounts` or spending exist), `Todos` (shared Space checklists + signature-safe `::PROGRESS` overrides in `nektar-memory/internal/todos/todos.go`), and `Live Pulse` (last 5 events).
  2. **Focused slide-over sheets on demand:** `Memory` (smart-grouped Spaces, Markdown reader, `[PAUSED]` toggle, RAM-only **Locked Vault** reveal, Scoped Handoff Key export), `Rules` (1-click Rule Packs syncing IDE hooks, 3-step zero-Datalog rule builder, live tester), `Sell Space & Market` (secret-scanned `[Public]` promotion checklist, `Trusted Mount` buyer allowlist, sats-only ledger), `Agents & Health` (`/v1/dock/grants` Space permissions, Doctor, Sync), and `Receipts & Verify` (in-app verification of `nektarr1.*`, `.receipt.json`, and signed `.zip` bundles **Q7**).
- **100% free-default honesty + CLI parity:** Free local users see zero crypto/wallet banners on the main Control Panel (`$0` default). Non-interactive `nektar status`, `--line`, `-p`, and `--help` remain 100% headless and scriptable, while `nektar store status` owns **C1–C3** on the CLI for optional **Live Oracle** creators.

## 3. What Nektar Does — The Wedge

**One product, two halves that only make sense together:**

1. **Memory (Pillar 1):** Every connected agent reads and writes one encrypted local memory. Before a note is recalled, Nektar checks it against your live files in `<2 ms` and flags anything that went stale.
2. **Rules (Pillar 2):** Deterministic rules that run **outside** the LLM decide what may enter that memory. Untrusted webpages, chat DMs, overnight crons, and imported skills cannot overwrite `soul.md` / `MEMORY.md`, contradict locked facts, or read secrets — no matter how convincing the prompt.

**Tamper-evident by default:** every 20 seconds Nektar timestamps a 32-byte fingerprint of your latest memory and rules on public Hubs (BSV), so nobody — including a compromised agent — can quietly rewrite history later. AI agents can effortlessly fabricate a convincing log after the fact; timestamping commits a fingerprint into an independently passing history that neither an agent nor an operator can manufacture. Your notes never leave your machine. Timestamping is Hub-sponsored at 0 sats (no wallet needed), queues locally while offline, and `--offline` turns it off.

Supporting features, not the headline:

3. **Handoff Keys (Pillar 3):** Give a teammate, contractor, or auditor exactly one slice of memory — *which project, which topic, which Access Zone, which dates* — without ever sharing your master key.
4. **Creator Exchange (Pillar 4, expansion):** Keep specialist memory private on your own machine and answer paid questions over BSV micropayments, plus community note pools that require `>= 3` independent paying wallets before anything is trusted. Not required to use Nektar.

### Three Access Zones

| Access Zone | Who can read it | What belongs here |
|---|---|---|
| **`Public`** | Anyone you share with (stays local until you export/publish) | Reusable Memory-Packs, Proof Cards, and base Rule bans (placed at the lowest layer only so higher zones can never bypass them — nothing leaves your machine unless you export or publish it). |
| **`Working Memory`** | Your connected local agents only | Everyday private notes shared across your agents, on your machine. |
| **`Locked Vault`** | You only (`> [!LOCK]`) | Passwords, API keys, sensitive passages — hidden from search, blocked from chat bots, redacted on every export. |

### Cost & Zero-Lock-In Exit Guarantee

- **Local mode is \$0 and MIT-licensed forever:** Local **Memory**, **Rules**, offline proofs, **Handoff Keys**, opt-in encrypted **Device sync**, and Hub-sponsored **Timestamping** require zero account, zero subscription, and zero wallet. Wallets/satoshis only ever enter if you choose to self-host an on-chain Hub (`nektar hub up`) or buy/sell specialist answers on the optional Creator Exchange (`nektar store`).
- **Plain-Markdown exit in one command:** Encrypted local fragments never trap your notes. `nektar materialize ~/Notes -format md` (or `-format obsidian`, plus `-unseal` when you explicitly want **Locked Vault** blocks written out in plaintext) reconstructs clean folders with `[[wikilinks]]` and `#tags` requiring zero Nektar plugins.
- **Offline survival if `nektar.run` disappears tomorrow:** Pass `--offline` (`NEKTAR_OFFLINE=1`) to cut all Hub traffic immediately. Existing `.receipt.json` bundles and `.zip` **Rules** / proof snapshots continue to verify 100% offline forever inside the local Nektar app or the standalone MIT-licensed pure-Go `nektar verify` engine.

### Spec Card Map

| Card | Group | Covers |
|---|---|---|
| [`01`](01-living-memory-and-drift.md) | Pillar 1 | Memory writes, `[!LOCK]` siphon, drift check |
| [`02`](02-immune-system-and-zip-proof.md) | Pillar 2 | Rules, offline proof replay |
| [`03`](03-scoped-handoff-keyrings.md) | Pillar 3 | Scoped Handoff Keys (`KeyRing`) |
| [`04`](04-bsv-brain-pack-exchange.md) | Pillar 4 (expansion) | Live Oracles, Community Pools |
| [`05`](05-hooks-secret-doors-and-shellcanon.md) | Enforcement hooks | Pre-tool gating, Secret Doors, shell canonicalization |
| [`06`](06-companion-bridge-and-daemon-lifecycle.md) | Runtime seam | `:18420` ↔ `:18422` daemon pairing |
| [`07`](07-sqlite-wal-anchoring-and-spendguard.md) | Storage seam | SQLite WAL, timestamping, `SpendGuard` |

## 4. Why Not Just…?

| Alternative | What it's good at | What it leaves open (and Nektar covers) |
|---|---|---|
| **Built-in tool memory** (Claude, Cursor, ChatGPT memories) | Zero setup inside one tool | Locked to one vendor; nothing shared across your other agents; no drift check; the model decides what to write. |
| **Cloud memory APIs** (mem0, Zep, Letta) | Hosted retrieval for app builders | Your memory lives on someone else's server; retrieval is probabilistic; no deterministic rule layer outside the model. |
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
| Every proof replays offline with one engine (CLI, server, `internal/verifycore`) | `TestVerifycoreImportFence` + `TestArchVerifyCoreImportGraphFrozen` (Spec Card `02`, I4) |

## 6. Hard Non-Goals & Anti-Drift Boundaries

- **One product across daytime and 24/7 agents:** Do not split developer IDEs (`Claude Code`/`Cursor`/`Codex`) and 24/7 assistants (`Hermes`/`OpenClaw`) into separate products — uniting one protected brain across both is the core wedge.
- **Rules protect Memory (never a standalone compliance-cop UX):** Do not pitch an abstract standalone "decision engine" or build daily UX exclusively around `DENIED` blocks and hostile audits; users hit **Memory** continuity and drift/slop hygiene (`Q1`–`Q5`, `Q7`) 50× more often than rule blocks (`Q6`).
- **BSV & monetization stay out of the front door:** Pillar 4 (`C1`–`C3`) is an optional creator expansion quarantined to `nektar store` and `/docs#creators`. Lead every outsider surface with **Memory & Rules**, never mix *"protect my private memory"* with *"make money selling fragments"*, and never expose raw Access Zone wire integers (`0`/`25`/`80` or `"Tier-80"`) in user copy.
- **Removed off-thesis surface (do not reintroduce):** Autonomous AI crypto-banking (`internal/vault` 2-of-2 spend cages, `internal/spendpolicy` BRC-181 allowances, `internal/capmanifest` BRC-179, `internal/automaton` L1 state covenants) and commercial `.zip` fragment selling have been deleted and are blocked from reintroduction by `TestArchNoOffThesisPackagesReintroduced`.

## 7. Honesty Invariants

- **Recorded, not omniscient:** Proofs establish *recorded + unaltered + consistent with the locked Rules*, never external real-world truth.
- **Event accountability, not mind-reading:** Receipts and Proof Cards prove what inputs, tool outputs, deterministic verdicts, and human approvals were recorded (and when) — never that an LLM's prose explanation reflects its internal computation.
- **Selective disclosure, not ZK-SNARKs:** Proofs reveal cited committed facts and their Merkle paths.
- **Three outcomes only:** every rule check ends in `PROVEN`, `DENIED`, or `UNPROVABLE` — never a guess.

## 8. Glossary (All Specs, MCP Tools, CLI, Docs & Comments Must Use Exactly These Names)

Two orthogonal axes govern everything in Nektar: **Space** (*where* — project namespace holding both Memory notes and Rules) and **Access Zone** (*who may read* — `public` / `working_memory` / `locked_vault`). Never mix them, and never overload the word "vault" outside **Locked Vault** (or explicit "Obsidian vault").

| Term | Plain English |
|---|---|
| **Memory** | The one encrypted local memory all your agents share (`nektar-memory`, `:18422`). |
| **Fragment (`space#seq`)** | The single immutable, hash-addressed unit of truth (identified by `space#seq` and content digest `HDP`, linked via append-only `Refines`/`Supersedes`/`Contradicts`/`DerivedFrom` DAG edges). Files are strictly optional read-only projections. |
| **HDP** | The cryptographic fragment digest committing payload + signed provenance (recomputed offline to detect any tampering). |
| **Read-Only Projection** | A one-way `materialize` export (`.md`, Obsidian folder with `readOnlyChmod`, `.zip`) written to a separate directory — never authoritative over fragments. | |
| **Rules** | The signed set of facts and deterministic rules outside the LLM that decide what may enter or leave memory (`nektar`, `:18420`). |
| **Space** | A project namespace (`space`, e.g. `"finance"`, `"personal"`) holding both your Memory notes and its Rules *(internally: shard; never exposed as `shard` or `ledger` in UX/MCP/CLI docs)*. |
| **Domain** | A topic inside a Space (e.g. `"billing"`). |
| **Access Zones** | `Public` (`public`) / `Working Memory` (`working_memory`) / `Locked Vault` (`locked_vault`) — who may read a note or rule. Wire numbers (`0`/`25`/`80`) never appear in user copy. |
| **Drift check** | The `<2 ms` comparison of a recalled note against your live files. |
| **Handoff Key** | An expiring key that opens one Space + Domain + Access Zone + epoch window (internally: `KeyRing`). |
| **Secret Door** | An API key or token Nektar found in your notes and swapped for a `{{NAME}}` placeholder (`bsecret://`); the real value stays encrypted on your machine. **Locked Vault** holds passages *you* mark with `> [!LOCK]`; **Secret Doors** catch keys you forgot to mark (never call a Secret Door a "vault"). |
| **Timestamping** | The free, default 32-byte fingerprint sent to public Hubs 20 seconds after edits so history can't be quietly rewritten (`--offline` / `NEKTAR_OFFLINE=1` turns it off). |
| **Device sync** | Opt-in, end-to-end encrypted sync of your Rules, facts, and note summaries between your own machines (`nektar sync pair` / `nektar sync join`), relayed through the same Hubs. |
| **Proof Bundle** | A signed offline `.zip` or `.receipt.json` file anyone can verify in the local Nektar app or `nektar verify` to check what an agent did. |
| **Memory-Pack** | A shareable, verifiable bundle of `Public` memory and rules. |
| **Live Oracle** | Specialist memory that stays on its owner's machine and answers paid questions (Pillar 4). |
| **Community Pool** | A quarantine where shared notes need `>= 3` independent paying wallets plus safety checks before promotion (Pillar 4). |
| **`PROVEN` / `DENIED` / `UNPROVABLE`** | Derivable from the rules / blocked by a base `Public`-zone ban / not derivable — Nektar stays silent. |
