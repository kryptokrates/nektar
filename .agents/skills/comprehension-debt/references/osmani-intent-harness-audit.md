# Osmani Workflow & Harness Intent-Leak Audit (4 Lenses)

Derived from Addy Osmani's *Agentic Engineering: Loops, Harnesses, and the Software Factory* (Chapters 1–5) and Dex Horthy's *Why Software Factories Fail* / *ACE-FCA*.

> **Core Thesis:** Models face zero training penalty for eroding maintainability or guessing silently when a spec is fuzzy. Tests grade pass/fail on behavior; nothing grades preserved intent or human debuggability. The outer loop must audit four structural leak paths.

---

## Lens 1 — Silent "Vagueness Branches" (Chapter 5: *Specs as Leverage*)

*"Every ambiguity you leave in a spec gets resolved without you, once per agent that reads it... Models complete the spec exactly as written and fill the gaps with statistically plausible patterns mined from your codebase."*

### What to Hunt in Recent Commits & High-CDI Packages
Inspect recent high-velocity commits (`git log -n 15 -p` on high-CDI packages) and undocumented subsystems for **decisions nobody explicitly specified**:

1. **Silent Policy / Trust Forks:** Auth scheme choices, permissive vs fail-closed fallbacks, caller-trusted fields, CORS/origin relaxation, or default capabilities when config is absent.
2. **Magic Numbers & Hidden Thresholds:** Hardcoded timeouts, retry counts, channel buffer sizes, batch intervals, max payload caps, LRU sizes, or rate limits lacking rationale comments or named constants tied to a spec.
3. **Failure & Partial-State Posture:** Best-effort `if err != nil { log...; return nil }` vs hard abort vs retry; memory-only state that vanishes on restart (`kill -9`); silent schema auto-migrations or backward-compat shims added "just in case."
4. **Interface / Wire / Schema Forks:** New JSON/CBOR fields, nullable/zero-value semantics, ordering assumptions, or public exported helpers that widen a package's contract.

### Evidence Standard per Finding
- **Where:** `commit` + `file:line`
- **Fork Taken:** What the code actually does today.
- **Unasked Alternative:** What another competent engineer/agent could plausibly have chosen, and when the current choice bites at 3am.
- **Action:** `RATIFY (record in Spec Card)` | `CHALLENGE (ask human owner)` | `HARDEN (add invariant test/gate)`.

---

## Lens 2 — Verification Theater & Scoreboard Gaming (Chapters 1–3)

*"Tests are the wall everything else leans on. Write or review them yourself, so the agent can't game its own scoreboard... The agent that did the work never decides the work is good."*

### What to Hunt
1. **Happy-Path-Only Coverage on Critical Invariants:** Package has `*_test.go` / `*.test.ts` files, yet 90%+ of assertions only verify valid inputs succeeding rather than forbidden transitions, partial failures, rollbacks, replay attacks, or malformed boundaries.
2. **The Mutation Thought-Experiment Failure:** Pick the top 1–3 load-bearing `if` guards in a high-blast-radius package (e.g., spend cap check, epoch/tier boundary, signature/Merkle check, tx rollback, lock acquisition). Ask: *"If an agent deletes this `if` block tomorrow, which exact test fails?"* If no test fails (or tests mock out the guard), flag **`HIGH` Verification Theater**.
3. **Flake Masking & Self-Grading Patterns:** Retry loops in tests, generous `time.Sleep` padding masking races, overly broad mocks replacing the actual SQLite/wire/parser seam under test, or loosened assertions (`assert.NoError` without checking post-state invariants).
4. **Summary Substitution in Docs/PRs:** Prose claiming an invariant is "enforced" or "atomic" while the actual code path has an unguarded early return or non-transactional multi-step write.

---

## Lens 3 — Context & `AGENTS.md` Budget Audit (Chapter 4: *Context Engineering*)

*"I keep my public AGENTS.md files under 60 lines... Auto-generated files restate what the model infers from the code, adding cost without signal. Human-written files carry what isn't in the code: tooling gotchas, non-obvious conventions, the reason a directory nobody likes can't be deleted."*

### Five Concrete Measurements
1. **Always-On Line & Token Budget:**
   - Measure root `AGENTS.md` / `CLAUDE.md` / `GEMINI.md` + always-on `.agents/rules/*.md`.
   - Target: **`<= 60–80` lines** of high-signal cockpit checklist rules at root. Above `100` lines, measure how many lines are **descriptive architecture/directory maps or CLI help dumps** that duplicate `go list`, `--help`, or `docs/ARCHITECTURE.md` (paid in latency and diluted middle-prompt attention on every turn).
2. **Earned Friction vs. Spec/Doc Conflation:**
   - Classify sections into:
     - **Keep in `AGENTS.md` (Earned Friction & Tier Rules):** Build/CI traps (`GOWORK=off`, Windows temp locks, secret push-protection gotchas), load-bearing custody/honesty constraints, risk-tier rules.
     - **Evict to Progressive Disclosure (`docs/` or `skills/`):** Full package maps, vocabulary glossaries, long tutorial examples, or single-feature specs squeezed into `AGENTS.md`.
3. **"Pink Elephant" Anchoring Scan:**
   - Hunt vague negative warnings (*"be careful with..."*, *"avoid complexity"*) or repeated mentions of banned/legacy technologies inside `AGENTS.md` where a deterministic AST/lint test already bans them (mentioning a banned library in every turn's system prompt primes the model with its tokens while `arch_test.go` already blocks it at zero token cost!).
4. **Polyrepo / Subtree Hierarchy Gaps:**
   - In multi-repo or multi-stack workspaces (e.g., `nektar` + `../nektar-core` + `../nektar-memory`, or `frontend/` + `backend/`), check whether sibling repos or distinct subtrees have **zero** local `AGENTS.md` so an agent opened directly in that repo operates blind without tier guardrails.
5. **Tool & MCP Prompt-Tax & Lethal Trifecta Check:**
   - Count active MCP servers and eager tool schemas riding on every turn.
   - Check Simon Willison's **Lethal Trifecta** (`Private Data/Keys` × `Untrusted External Content` × `Outbound Exfiltration Path`): identify which leg is deterministically severed in the current harness.

---

## Lens 4 — Prose-to-Gate Ratchet (Chapter 3: *"Every Mistake Becomes a Rule"*)

*"Hooks separate 'told the agent to do X' from 'the system enforces X.' Decide which parts of your system must never vary and enforce those in code, instead of arguing with a model that will negotiate."*

### Procedure
1. Extract normative directives (`MUST`, `NEVER`, `ALWAYS`, `do not`, `prohibited`, `enforced`) from `AGENTS.md`, `README.md`, `SECURITY.md`, and `// INVARIANT:` / `// IMPORTANT:` source comments.
2. Cross-check each directive against deterministic enforcement layers:
   - Static AST / architecture tests (`arch_test.go`, `TestNoLegacyTerminologyDrift`, etc.)
   - Linter / CI workflows (`.golangci.yml`, `.github/workflows/*.yml`, `eslint`)
   - Lifecycle hooks (`.claude-plugin/hooks/hooks.json`, `.agents/hooks.json`, `nektar gate` / `nektar protect`)
   - Runtime type/capability boundaries (e.g., keyless `EvaluateLawBookWithKeyRing` holding zero wallet reference)
3. Flag every high-stakes rule that is **`PROSE-ONLY`** (relies solely on the LLM remembering and obeying prompt text under context rot) and propose the smallest deterministic check (`arch_test.go` AST test, pre-commit/pre-tool hook, or CI grep gate) that makes the violation structurally impossible—and lets you *delete* the prompt line once enforced!
