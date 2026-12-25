---
name: spec-critic
description: >
  Use when the user wants to review, critique, stress-test, or improve a
  specification, PRD, RFC, design doc, or docs/specs/*.md for AI-coded
  development — either BEFORE code is written or to fix fuzzy abstractions,
  missing 30,000-foot mental models, post-hoc code-changelog bloat, silent
  vagueness branches, unfalsifiable claims, or cross-doc contradictions.
  Runs a <1s deterministic altitude & quality linter, delivers a ruthless <180-word
  diagnosis, and defaults to Interactive Socratic Mode (one question at a time via
  ask_question) before mutating any spec.
---

# spec-critic — Ruthless Socratic Spec Reviewer & 30k-Foot Altitude Enforcer

Grounded in **Leslie Lamport** (*Thinking Above the Code*), **Peter Naur** (*Programming as Theory Building*), **Addy Osmani** (*Agentic Engineering*), **Birgitta Böckeler** (Thoughtworks on Spec-Driven Development), **Sean Grove & Ryan Lopopolo** (OpenAI *The New Code* & *Harness Engineering*), and **Armin Ronacher**:

> *"Architects don't make blueprints out of bricks."* — Leslie Lamport
>
> A specification fails in two opposite directions: **astronautics** (vague prose where AI agents invent silent *"vagueness branches"*) or **bricks blueprints** (post-hoc dumps of private functions and `file.go:123` line numbers that rot on every refactor while leaving public interfaces unspecified).

> **Altitude split with sibling skills:**
> - **`spec-critic` critiques the SPEC ITSELF upstream** (abstraction altitude, 30k-foot clarity, clean-room rebuildability, missing failure modes, word budgets, and cross-doc contradictions) via **Interactive Socratic Mode**.
> - `sprint-contract` freezes a `<300`-word implementation scope contract right before coding a multi-file diff.
> - `spec-delta` audits **live code, production defaults, and tests** against ratified specs downstream.
> - `comprehension-debt` calibrates **human 3am ownership** of existing code.

---

## Core Operating Rules

1. **Interactive Socratic Mode by default — never dump a 2,000-word passive report and never auto-mutate specs.**
   - Passive walls of Markdown trigger rubber-stamping (*"I'd rather review code than all these markdown files"* — Böckeler) and bypass human theory-building (Naur).
   - Measure mechanically first (`<1s`), give a ruthless **`<= 180`-word diagnosis**, and then interview the author **one decision fork at a time** using `ask_question` (always placing your `(Recommended)` choice first).
2. **Enforce strict progressive-disclosure altitudes ("Curse of Instructions" defense):**
   - **`L0` (`AGENTS.md`, `<= 40` lines):** Every-turn cockpit guardrails & build/test traps only.
   - **`L1-thesis` (`00-product-thesis.md`, `<= 650` words):** Product Why, Who, Wedge, Non-Goals, Honesty, and Canonical Glossary. **Zero** ports, crypto/DB/wire acronyms, `arXiv` citations, raw wire integers (`0`/`25`/`80`), or file paths.
   - **`L1-blueprint` (`01-system-blueprint.md`, `<= 750` words):** One-page 30,000-foot system & domain state model (Context Diagram, Domain Nouns & State Lifecycles, System Trust/Failure Laws, Core User/Agent Loops). **Zero** ports, crypto/DB/wire acronyms, `arXiv` citations, or repo/file paths above the single bottom Repo-to-Spec Routing Table.
   - **`L2-behavioral` (`02`–`05` or feature specs, `<= 1,050` words each):** External behavioral contracts (inputs, outputs, defaults, timeouts, error/exit codes), state transitions, hard invariants anchored to **exported package chokepoints + named `Test*` gates**, silent trade-offs (*"Why Not X?"*), and CLI-level operator recovery. **Zero `file.go:123` line numbers and zero private-helper call lists.**
   - **`L3` (`docs/PROOFS.md`, `docs/ARCHITECTURE.md`, source code):** Cryptographic paper math, package import graphs, and implementation lines (`grep`/LSP already find line numbers in 50 ms).

---

## Workflow

### Step 1 — Deterministic Pre-Lint (`<1s`)

Run the zero-dependency linter across the workspace (or pass `--file <draft.md> --altitude L1-blueprint|L2-behavioral` for a standalone draft):

```bash
node .agents/skills/spec-critic/scripts/spec-critic-lint.mjs . --with-siblings --pretty
```

The linter checks 6 deterministic gates:
1. **`altitudeFence`** — Flags ports, protocol/DB acronyms (`GGM`, `CBOR`, `BRC-105`, `SPV`, `FTS5`, `WAL`, `ECDSA`, `HKDF`), `arXiv` citations, or source paths leaking into `L1` (`00`/`01` main body), and flags `file.ext:line` line numbers or unexported helper citations in `L2` (`02`–`05`).
2. **`wordBudget`** — Flags attention-diluting bloat exceeding per-altitude word caps (`L1-thesis <= 650w`, `L1-blueprint <= 750w`, `L2-behavioral <= 1050w`).
3. **`weaselWords`** — Flags unfalsifiable filler (`appropriately`, `properly`, `gracefully`, `seamlessly`, `as needed`, `robustly`, `etc.`) lacking concrete observable bounds or outcomes.
4. **`invariantAnchors`** — Verifies every `I1..In` in `L2-behavioral` specs declares both `Chokepoints:` (exported package/symbol) and `Evidence:` (real `Test*` functions existing in the workspace).
5. **`failurePosture`** — Verifies `L2` specs declare explicit failure behavior (fail-open vs. fail-closed, caps/timeouts, and operator recovery).
6. **`crossDocContradictions`** — Scans `AGENTS.md`, `docs/specs/*.md`, `docs/ARCHITECTURE.md`, `docs/PROOFS.md`, `docs/GUIDE.md`, and `site/llm.txt` for retired-feature split-brains (e.g. `.zip` vs `nektar-lawbook/json`, removed `Community Pools`) and glossary drift.

### Step 2 — Semantic Clean-Room & Vagueness-Branch Critique (Quiet Analysis)

Load [references/rubric-and-probes.md](./references/rubric-and-probes.md) and apply 3 semantic tests that regexes cannot judge:
1. **The Clean-Room Rebuild Test:** If all `.go`/`.ts`/`.py` implementation files vanished tomorrow, could an engineer or coding agent rebuild a behaviorally compatible external interface (tools, flags, defaults, exit/error codes, state transitions) from the spec? What public surface is missing?
2. **The Adversarial Agent Shortcut Test:** Where would a literal-minded coding agent take the shortest path to green tests and violate your actual intent (e.g. Go zero-value `Options{}` turning safety off, trusting a caller path, failing open on timeout, stacking a second mechanism instead of reusing an existing one)?
3. **The Job-Separation Check:** Is one file trying to be a marketing landing page, a system blueprint, a behavioral contract, and a line-by-line code tour at the same time?

### Step 3 — Ruthless `<180`-Word Upfront Diagnosis + Socratic Grill (`ask_question`)

Present:
- **What holds up** (1–2 bullets max).
- **Top ruthless defects** (`3–5` bullets citing exact spec section/line: altitude leaks, missing public contracts, silent vagueness branches, or contradictions).

Then walk down the decision tree **one question at a time** via `ask_question`:
- Start at the **highest-altitude dependency** (30k-foot boundary & job split → external contract & defaults → failure/edge-case forks → scope/cut decisions).
- Prefix your recommended choice with `(Recommended)` and state the trade-off in one crisp clause.
- Never ask what the codebase already answers — inspect the codebase first if checking an existing implementation.

### Step 4 — Apply & Re-Verify (Only After Author Sign-Off)

Once all forks are resolved and the author asks to apply edits:
1. Write or update the spec files strictly within their altitude word budgets.
2. Re-run `node .agents/skills/spec-critic/scripts/spec-critic-lint.mjs . --with-siblings --pretty` and verify **`totalIssues: 0`**.
3. When inside `nektar`, run `go test -run "TestArch|TestNoLegacyTerminologyDrift" .` so terminology and fitness gates stay green.
