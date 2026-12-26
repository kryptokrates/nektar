---
name: sprint-contract
description: >
  Use BEFORE implementing any non-trivial feature, refactor, or bugfix (>3 files
  or touching T3/T4 custody, formal-soundness, money, or durable-state packages)
  and BEFORE merging/committing multi-file agent work. Enforces Addy Osmani's
  Chapter 5 Sprint Contract, Blast-Radius Tiering, Frozen Scope Box ("what to do
  at the wall"), and Maker-Checker Pre-Merge Evidence Packet so vagueness
  branches, silent God-package growth, and scoreboard-gaming tests never land.
---

# sprint-contract — Upstream Alignment Contract & Maker-Checker Merge Gate

Grounded in Addy Osmani's *Agentic Engineering* (Chapters 1, 2, 4, 5 & 13):
your audit skills (`arch-review`, `spec-delta`, `comprehension-debt`, `debt-hunter`, `crypto-audit`) catch drift *after* code exists. **`sprint-contract` prevents drift upstream** before a single line of production code is written — and verifies completion with an independent maker-checker evidence packet before commit.

> **When to skip (<30-minute rule, Ch. 5):** Skip formal contract negotiation for trivial `<3`-file edits in `T1`/`T2` packages that leave public interfaces, wire schemas, and `docs/specs/*.md` invariants untouched. Never skip on `T3` (durable state / wire / consensus) or `T4` (satoshis / custody / formal soundness / `Vault` Access Level / `internal/verifycore`).

---

## Phase 1 — Draft & Freeze the Sprint Contract (`<300` Words, Before Code)

1. **Orient cleanly (`<40%` context budget):**
   - Read [`docs/specs/00-product-thesis.md`](../../../docs/specs/00-product-thesis.md) §4–§5, [`docs/specs/01-system-blueprint.md`](../../../docs/specs/01-system-blueprint.md), and the matching behavioral spec (`docs/specs/02..05-*.md`).
   - Check blast-radius tier (`T1`–`T4`) and package LOC headroom (`TestArchPackageSizeRatchet`).
2. **Emit a dense `<300`-word Sprint Contract covering Osmani's 7 Categories** (explicit about *what*, silent on micro-recipe unless constrained by wire parity):
   - **1. Goal & Thesis Check (1 paragraph):** What user outcome changes, why it serves the **Memory + Rules** wedge, and confirmation it does **not** reintroduce deleted off-thesis packages (`internal/{vault,spendpolicy,capmanifest,automaton}` — enforced by `TestArchNoOffThesisPackagesReintroduced`).
   - **2. Blast-Radius Tier & Autonomy Mode:** `T4 (S1/S2 tight human sign-off)` | `T3 (S2/S3 contract + adversarial proof)` | `T1/T2 (S3/S4 oracle-gated)`.
   - **3. Checkable Acceptance Criteria (`AC1..ACk`):** Concrete, externally observable assertions (numbers, status codes, exact CLI/MCP outputs — zero *"clean/fast/appropriate"* fluff).
   - **4. Hard Invariants Preserved (`I1..In`):** Which existing `docs/specs/*.md` invariants + safe Go zero-value defaults must remain true.
   - **5. Integration Boundaries & Escape Hatch ("At the Wall"):**
     - **In Scope:** exact packages/files allowed to change.
     - **Out of Scope:** neighbor packages/repos that **must not** be modified.
     - **At the Wall:** *"If implementation requires touching out-of-scope `<pkg>` or exceeding `TestArchPackageSizeRatchet`, STOP and re-negotiate the contract instead of silently widening the diff."*
   - **6. Prior Art & Known Dead-Ends:** Recall `nektar` memory + cite existing helpers to reuse so no second mechanism is stacked on top of an existing one.
   - **7. Explicit Open Forks (Zero Silent Vagueness Branches):** Surface every unresolved choice (timeouts, fail-open vs fail-closed, wire fields) to the human **before** coding.
3. **Freeze on Sign-Off:** For `T3`/`T4` work (or when the user invoked `/plan` or asked for a plan), wait for human sign-off. Once approved, the contract **freezes** for the run — never move the goalposts mid-flight to make a failing check green.

---

## Phase 2 — Scoped Execution Rules (While Coding)

- **Safe Zero-Value Polarity (`RC2`):** Any new option/config struct field governing safety, freshness, or secret redaction must default to **safe when omitted** (`SkipX bool`, never opt-in `EnableSafety bool`).
- **Single Chokepoint (`RC1`):** Enforce invariants inside the lowest storage/parse/eval chokepoint — never paste duplicate `if` checks across CLI, HTTP, and MCP callers.
- **Same-Mutex Re-Entrancy Check:** When adding helper calls inside locked methods, extract `*Locked` callees so the same non-reentrant `sync.Mutex`/`sync.RWMutex` is never acquired twice on one goroutine (e.g., `CommitPolicy` → `setPolicyDAGNamed` deadlock class). Respect `golangci-lint` structural caps (`gocognit`, `nestif`, `revive` 6-arg limit).
- **Zero God-Package Creep:** Respect `<= 750` LOC per file **and** `TestArchPackageSizeRatchet` per package. Delete or consolidate dead helpers before adding new LOC.
- **GH013 Secret Hygiene:** Construct synthetic test secret prefixes dynamically (`"sk-" + "proj-..."`).

---

## Phase 3 — Maker-Checker Evidence Packet (Before Commit / Merge)

*"The agent that did the work never decides the work is good based on 'seems right.' Walk the criteria and prove where each is satisfied in the diff."*

Before declaring done, run the verification gauntlet (or spawn a fresh `research` checker subagent on `T4` changes to critique the diff cold) and present this compact **Evidence Packet**:

1. **Criterion-to-Diff Enumeration Table:**
   `Criterion (AC1..ACk) | Status (SATISFIED / GAP) | Exact Implementation (repo/file:line) | Verifying Test (TestName)`
2. **Mutation Thought-Experiment Proof:** Name the #1 load-bearing guard added/touched (`file:line`) and the exact **adversarial/negative test** that fails if that guard is commented out.
3. **Mechanical Gate Receipts (Verbatim Exit Codes):**
   - Linux/CI: `CGO_ENABLED=1 GOWORK=off go test -race <touched-packages>`
   - Windows zero-CGO: `CGO_ENABLED=0 GOWORK=off go test -count=1 -timeout=60s <touched-packages>` + `go vet ./...` *(pass `NEKTAR_NO_MEMORY=1` only for isolated `internal/e2e` runs on Windows, never for `./cmd/nektar`; pin sibling `nektar-core` SHA before `GOWORK=off` CI runs if `nektar-core` changed)*
   - `golangci-lint run --allow-parallel-runners --new-from-rev=origin/master ./...` (`0 issues.` required)
   - `go test -run "TestArch|TestNoLegacyTerminologyDrift" .` (across every touched Go repo; enforces `TestArchNoOffThesisPackagesReintroduced` and `<= 750` LOC)
   - Offline verifier purity (if touching `reasoning`, `policy`, `render`, `verifycore`, or `nektar-core/{archive,artifactsig,buildinfo,contracts,core,guard,lattice,receipt}`): `TestArchVerifyCoreImportGraphFrozen` + `TestVerifycoreImportFence`
   - `nektar eval poison` (if touching `hooks`, `doors`, `shellcanon`, `gate_cmd`, `judgebridge`, `reasoning`, or `service`)
   - `node .agents/skills/spec-critic/scripts/spec-critic-lint.mjs . --with-siblings` (`totalIssues: 0` required whenever touching `docs/specs/*.md`)
   - `node .agents/skills/spec-delta/scripts/spec-delta-scanner.mjs . --with-siblings` → **`alignmentScore: 100/100`** (`0` broken anchors; *floor check only — pair with Criterion-to-Diff + Mutation proof above, because `100/100` does not prove semantic compliance*)
4. **Spec & Comprehension Sync:** If exported chokepoints, defaults, or `Test*` anchors changed, update `docs/specs/*.md` (without adding brittle `file:line` numbers) in the **same diff** so specs never rot behind code.
