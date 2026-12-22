---
name: comprehension-debt
description: >
  Use when the user mentions comprehension debt, cognitive debt, or intent debt;
  wants to understand agent-written code or recent fast commits deeply enough to
  own and debug them at 3am; wants to avoid passive "summary substitution" via
  active Feynman probes, visual mental-model maps, file:line execution spines,
  and 3am incident drills; wants to track Git-SHA comprehension drift across
  sessions; or wants an Addy Osmani Agentic Engineering audit of silent
  "vagueness branches", verification theater, AGENTS.md context bloat, and
  prose-only invariants.
---

# comprehension-debt — Cognitive & Intent Debt Radar + Active 3am Calibration

Grounded in Addy Osmani's *Agentic Engineering: Loops, Harnesses, and the Software Factory*:
when the inner loop gets cheap, failure moves to the **outer loop** — green tests and fluent agent summaries (*"summary substitution"* / *"Zone 3 masquerading as Zone 4"*) leave the accountable human unable to explain silent design forks (*"vagueness branches"*), defend architectural trade-offs, or debug a broken path at 3am.

> **Altitude split with sibling skills:**
> - `arch-review` audits **machine structural & runtime failure modes**.
> - `debt-hunter` audits **dead code, migration ghosts, and safe deletions**.
> - `crypto-audit` audits **cryptographic & covenant soundness**.
> - **`comprehension-debt` closes the human-owner mental-model & intent gap** — never dumping another passive 2,000-word summary that *feels* like understanding while leaving 3am readiness at zero.

## Core Anti-"Summary Substitution" Rules

1. **Never substitute fluent prose for human comprehension.** Keep written explanations dense, plain-English, and bounded (`<250` words before interactive verification). Every claim cites `file:line`.
2. **Audit & calibrate read-only first.** Never mutate repository source, `AGENTS.md`, `docs/specs/`, or `.agents/comprehension-ledger.json` without explicit user sign-off at the end of a calibration or audit pass.
3. **Measure before orienting (protect the 40% context cliff).** Run `scripts/comprehension-radar.mjs` first so git churn, cognitive-load metrics, tree-hash drift, and `AGENTS.md` budgets arrive as compact JSON in `<2s` rather than burning 40% of the context window wandering files.
4. **Apply the Mutation Thought-Experiment to tests.** A test suite only counts against comprehension/intent risk if commenting out the core invariant gate at `file:line` makes an existing test fail.

---

## Operating Modes

Pick the mode matching the user's altitude (default to **Mode 0 (`xray`)** if the user feels lost about the whole system or asks *"are all these pieces even needed?"*; default to **Mode 1 (`radar`)** when hunting hotspots):

- **Mode 0 — `xray` (30,000-Foot Plain-English System Map & Keep/Cut Triage):** Collapses an overgrown codebase into **4–6 plain-English product boxes** (zero acronyms, exact LOC % per box), showing what actually runs for 95% of users vs. bolted-on side-quests so the owner regains big-picture clarity *before* touching any `file:line` detail.
- **Mode 1 — `radar` (Comprehension Debt Radar & Osmani Harness Audit):** Read-only scan across the workspace (and sibling repos when present) ranking top comprehension hotspots, Git-SHA comprehension drift, recent high-velocity agent bursts, and the 4 Osmani Intent & Harness leaks.
- **Mode 2 — `drill <subsystem | path | flow>` (Active 3am Calibration Loop):** Interactive `Feynman Pre-Test → Mental-Model Delta + Reverse-Spec + Visual Map + file:line Spine → 3am Incident Drill → Git-SHA Lock-In & <600-Word Spec Card`. *(Never drop a user into a `file:line` quiz if they don't yet hold the Mode 0 big picture — zoom out first!)*
- **Mode 3 — `diff [rev-range]` (Outer-Loop Recent-Session Gate):** Applies Osmani's *"Last 5 Sessions"* test (`HEAD~5..HEAD` or unstaged diff) to expose silent vagueness branches, scoreboard-gaming tests, and uncalibrated blast-radius edits before they calcify.

---

## Mode 0: `xray` — Plain-English Macro Map ("What Exists & Is It Needed?")

Use immediately whenever an agent-built codebase has outgrown the owner's mental model or when the user replies *"I have no idea"* during a drill:

1. **Group every package into 4–6 Plain-English Product Buckets** (banning internal acronyms from bucket titles) and sum exact production LOC per bucket from `comprehension-radar.mjs --top 100`.
2. **Trace the Everyday User Happy Path:** Show in 4 plain bullets which buckets actually execute during the 95% everyday workflow vs. which buckets sit dark unless an exotic flag/protocol is invoked.
3. **Expose Duplicate / Stacked Concepts:** Name where agents built 2–3 mechanisms for the same job (e.g., two budget ledgers, two policy engines, or protocol compliance nobody uses).
4. **Render a Compact Visual Map (`generative_ui` or Mermaid)** and ask **one human-altitude ownership question** (*"Which of these boxes ARE your real product, and which are candidates to freeze or cut?"*) — zero street-level code riddles until the city map clicks.

---

## Mode 1: `radar` — Comprehension Debt & Intent-Leak Scorecard

1. **Detect repo overlay:** If working in `nektar`, `nektar-core`, or `nektar-memory`, load [references/nektar.md](references/nektar.md) and pass `--with-siblings` so all 3 repositories are scored together.
2. **Run the zero-dependency pre-scanner:**
   ```bash
   node <skill-dir>/scripts/comprehension-radar.mjs <repo-root> --with-siblings
   ```
   Computes per-package **Comprehension Debt Index (`CDI`)**:
   $$\text{CDI} = \text{BlastRadius} \times (\text{ChurnVelocity} + \text{CognitiveLoad}) \times \text{IntentDeficit} \times \text{DriftFactor}$$
   where `CognitiveLoad` measures concurrency/lock/tx primitives, branching/error density, state transitions, and mega-file pressure, and `DriftFactor` compares current `git rev-parse HEAD:<path>` against `.agents/comprehension-ledger.json`.
3. **Run the 4-Lens Osmani Intent & Harness Audit:** Load [references/osmani-intent-harness-audit.md](references/osmani-intent-harness-audit.md) and verify top leads from the scanner against actual code/git history:
   - **Lens 1 — Silent "Vagueness Branches" (Ch. 5):** Unrequested design forks, magic thresholds/timeouts, silent fallbacks, or API/schema choices in recent commits lacking a spec/ADR.
   - **Lens 2 — Verification Theater (Ch. 1–3):** High-CDI packages where green tests miss failure invariants, crash/rollback paths, or adversarial inputs.
   - **Lens 3 — Context & `AGENTS.md` Budget (Ch. 4):** `>60`-line descriptive bloat, *"pink elephant"* anchoring, missing sibling/subdir checklists, and MCP/tool prompt tax.
   - **Lens 4 — Prose-to-Gate Ratchet (Ch. 3):** *"Always/never"* rules living only in prose/comments that belong in `arch_test.go`, pre-tool hooks, or formal rules.
4. **Deliver the Scorecard & Let the User Pick:**
   - **Table 1 — Top Comprehension Hotspots (`CDI` Ranked, Thesis-Weighted):** `Rank | Repo/Package | Thesis Role (CORE_WEDGE / CONTINUITY_TEAM / CREATOR_EXPANSION / FROZEN_OFF_THESIS) | CDI | Why Flagged | Spec Card & Ledger Status`.
   - **Table 2 — Osmani Workflow & Harness Intent Leaks:** `Lens | Where (commit or file:line) | Silent Fork / Leak | Cheapest Outer-Loop Fix`.
   - Ask the user which `CORE_WEDGE` (or newly churned) hotspot to drill first.

---

## Mode 2: `drill <target>` — Active 3am Calibration Protocol

Never skip straight to a long lecture. Walk these four beats interactively:

### Beat 1 — Feynman Pre-Test ("Probe Me First")
Read the core files of `<target>` quietly first (tracing entrypoints, state mutations, locks/txs, and tests). If `<target>` was previously `CALIBRATED` and is now `DRIFTED`, run `git diff <calibratedCommit>..HEAD -- <path>` and focus strictly on the **delta**.

Before explaining, ask **1–2 sharp open questions** (always offering a *"Blank slate — teach me from zero"* option):
- *"How do you currently picture `<target>` handling `<core flow>`, and what invariant prevents `<worst failure>`?"*
- *"If `<dependency / crash / bad input>` hits mid-flight, what do you think happens to durable state?"*

### Beat 2 — Delta + Reverse-Spec + Visual Map + `file:line` Execution Spine
Keep prose tight (`<250` words) and structured around four high-signal artifacts:
1. **Mental-Model Delta** *(if user answered Beat 1)*: `What You Nailed` vs. `Where Code Diverges` vs. `Silent Agent Choice You Didn't Ask For`.
2. **Plain-English Reverse-Spec:**
   - **Why it exists** (1 paragraph, zero academic jargon walls).
   - **Hard Invariants** (3–5 non-negotiable truths + exact `file:line` enforcement).
   - **Silent Trade-Offs / "Why Not X?"** (what the code quietly chose over alternatives).
3. **Interactive Visual Mental-Model Map:** Load the `generative_ui` skill (when available in interactive UI; otherwise emit a focused Mermaid `flowchart` or `stateDiagram-v2`) to render a compact interactive state/flow explorer mapping `Inputs → Invariant Gates → Durable State/Locks → Failure/Rollback Exits`.
4. **One Concrete `file:line` Execution Spine:** Trace **one real concrete input** end-to-end in 5–8 numbered `file:line` hops — explicitly showing **both** the happy commit hop and the exact partial-failure/crash exit.

### Beat 3 — 3am Incident Calibration Drill
Verify retention by asking **2–3 concrete "Predict-the-Break / 3am Triage" questions** (using `ask_question` one at a time, or a short interactive drill):
- **Mutation / Edge probe:** *"Suppose an agent refactor removes or reorders `<specific check at file:line>`. Which invariant breaks, and does any existing test catch it?"*
- **Crash / Race probe:** *"Process dies with `SIGKILL` right after `<step K>` and before `<step K+1>`. On restart, what state are we in and how do we recover?"*
- **3am Triage probe:** *"Pager fires with `<concrete symptom/error>`. Which exact file/function/table do you inspect first?"*

Confirm or gently correct each answer with exact `file:line` proof until the user owns the mental model.

### Beat 4 — Durable Lock-In (Approval-Gated)
Load [references/spec-card-and-ledger.md](references/spec-card-and-ledger.md) and ask the user which durable lock-ins to commit:
1. **Update Git-SHA Comprehension Ledger (`.agents/comprehension-ledger.json`):**
   ```bash
   node <skill-dir>/scripts/comprehension-radar.mjs <repo-root> --record <pkg-path> --status CALIBRATED --notes "<1-line takeaway>"
   ```
   Pins both `commitSha` and `git rev-parse HEAD:<pkg-path>` (`treeSha`) so unrelated commits elsewhere never cause false drift, while future edits inside `<pkg-path>` automatically flip status to `DRIFTED (+A/-D LOC)`.
2. **Write Concise Intent & 3am Spec Card (`docs/specs/<slug>.md`, `<600` words):** Starts with a 3-line plain-English `User Story (Why You'd Care)` (`Who / Pain / Outcome`) using `docs/specs/00-product-thesis.md` §8 Glossary terms, followed by Goal, Hard Invariants, Silent Trade-Offs ("Why Not X?"), Boundaries, 5–8 hop `file:line` Spine, and 3am Incident Runbook.
3. **Optional Harness Ratchet:** If Beat 3 exposed Verification Theater (a missing invariant test) or a Prose-Only rule, propose the smallest regression test or `arch_test.go`/hook gate.

---

## Mode 3: `diff [rev-range]` — Osmani's "Last 5 Sessions" Outer-Loop Gate

1. Inspect `git log -n 5 --stat` (or user-specified `<rev-range>` / uncommitted working tree diff).
2. For each session/commit touching medium-to-high blast-radius code, test Osmani's 4 Accountability Checks:
   - **Spec / Intent Traceability:** Was intent recorded, or did the agent resolve **vagueness branches** silently? List every silent fork (`auth`, `timeouts/retries`, `response/schema shape`, `error/fallback posture`, `state durability`).
   - **Scoreboard Integrity:** Do new/updated tests fail when the core invariant is broken, or do they only test the happy path?
   - **Comprehension Drift Impact:** Which `CALIBRATED` packages in `.agents/comprehension-ledger.json` just flipped to `DRIFTED`?
   - **3am Readiness Verdict:** `READY TO OWN` vs `DRILL REQUIRED (<2-min micro-drill on the exact diff forks)`.
