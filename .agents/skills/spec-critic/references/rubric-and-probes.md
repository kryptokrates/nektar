# Spec-Critic 6-Gate Rubric & Socratic Question Patterns

Synthesized from Leslie Lamport (*Thinking Above the Code*), Peter Naur (*Programming as Theory Building*), Addy Osmani (*Agentic Engineering*), Birgitta Böckeler (Thoughtworks SDD analysis), Sean Grove (*The New Code*), Ryan Lopopolo et al. (*Harness Engineering*), and Armin Ronacher.

---

## 1. The Six Ruthless Gates

| Gate | Question the Spec Must Survive | Classic AI-Era Failure Mode |
|---|---|---|
| **G1 — Altitude Purity** | Does `L1` give a 1-page 30k-foot domain & trust model free of ports/acronyms/paths, and does `L2` stay above `file.go:123` private helpers? | **Bricks Blueprint:** Post-hoc commit changelog citing 30 private functions while hiding the 30k-foot state machine. |
| **G2 — Clean-Room Rebuildability** | Are external inputs, outputs, defaults, limits, and error/exit codes explicit enough to re-implement without reading private helpers? | **Inside-Out Spec:** Internal struct names specified in detail while MCP/CLI/HTTP public behavior is unstated. |
| **G3 — Zero Vagueness Branches** | Are defaults (especially zero-value structs), timeouts, concurrency/conflict resolution, and partial-crash behaviors explicit? | **Silent Agent Guess:** Agent picks `fail-open`, `30s` timeout, or silent overwrite without asking. |
| **G4 — Asymmetric Failure & Boundary Tiering** | Is it explicit what **Always** runs, what **Asks/Escalates at the wall**, and what **Never** happens (fail-open vs. fail-closed)? | **Shortest-Path Shortcut:** Agent widens a package or relaxes a gate to make a test pass. |
| **G5 — Falsifiability & Test Anchors** | Does every invariant state an observable condition + failure outcome and link to a named `Test*` (or flag the missing test upfront)? | **Adjective Theater:** *"Handles errors gracefully with low latency and strong security."* |
| **G6 — Attention Budget & Single Truth** | Is each file under its word ceiling (`L1 <= 650–750w`, `L2 <= 1050w`) with zero cross-doc contradictions or duplicate mechanisms? | **Curse of Instructions / Split-Brain:** 3,000-word Markdown wall where retired formats linger in `AGENTS.md` and old specs. |

---

## 2. High-Signal Socratic Question Archetypes (Order of Operations)

Ask **one question per turn** via `ask_question`, resolving upstream decisions before downstream details:

1. **Altitude & Job Separation Fork (Ask First When Fuzzy):**
   - *"This draft mixes `<30k-foot domain concept / UX copy / low-level wire detail>`. Which altitude owns this document, and where should the evicted half live?"*
2. **Domain State & Truth Ownership Fork:**
   - *"What is the single authoritative state record here, what are its valid state transitions, and which secondary files/tables are disposable projections?"*
3. **Default & Zero-Value Polarity Fork:**
   - *"When a caller invokes `<tool / endpoint / command>` with minimal arguments, is `<safety / drift / auth feature>` ON by default, and how must an explicit opt-out work?"*
4. **Failure, Timeout & Crash Posture Fork:**
   - *"When `<daemon / network Hub / database / external input>` is slow, malformed, or killed mid-write, does this path fail open (with what timeout/cap?) or fail closed (with what exact refusal code and recovery step)?"*
5. **Anti-Stacking & Scope-Cut Fork:**
   - *"The system already has `<existing mechanism>`. Should this extend that single chokepoint, replace it cleanly, or be cut as off-thesis scope creep?"*
