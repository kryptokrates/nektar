# Git-SHA Comprehension Ledger & `<600`-Word 3am Spec Cards

Comprehension decays silently whenever autonomous agents keep shipping into a package you calibrated on weeks ago, or when recovered architectural intent stays trapped inside an ephemeral chat transcript. Two lightweight artifacts prevent both failure modes.

---

## 1. Git-SHA Comprehension Ledger (`.agents/comprehension-ledger.json`)

Tracks **human owner comprehension** per subsystem/package, pinned to both the repository commit SHA (`commitSha`) and the subtree's exact Git tree hash (`treeSha = git rev-parse HEAD:<path>`).

### Why `treeSha` Matters
- If 100 commits land elsewhere in the repository without touching `internal/verifycore`, `git rev-parse HEAD:internal/verifycore` equals `treeSha` → status remains **`CALIBRATED (0 drift)`**.
- The instant an agent modifies a single byte inside `internal/verifycore`, `HEAD:internal/verifycore != treeSha` → `comprehension-radar.mjs` automatically flips status to **`DRIFTED`** and computes exact `commitsSince`, `linesAdded`, and `linesDeleted` so your next drill reviews **only the delta**!

### Schema (`.agents/comprehension-ledger.json`)

```json
{
  "schema": "comprehension-ledger/v1",
  "updatedAt": "2026-12-22T09:00:00Z",
  "entries": {
    "nektar:internal/verifycore": {
      "repo": "nektar",
      "path": "internal/verifycore",
      "status": "CALIBRATED",
      "calibratedAt": "2026-12-22T09:00:00Z",
      "commitSha": "a1b2c3d4e5f6...",
      "treeSha": "9f8e7d6c5b4a...",
      "specCard": "docs/specs/04-rules-proofs-and-doors.md",
      "keyInvariants": [
        "Single mangle-go offline replay across CLI, server, and internal/verifycore",
        "VerifyLawBookJSON re-checks monotonicity and ontology consistency offline"
      ],
      "notes": "Passed 3am offline non-monotonic JSON snapshot & verifycore drill"
    }
  }
}
```

### CLI Commands (via `comprehension-radar.mjs`)

```bash
# Scan workspace & compute exact drift against ledger (read-only)
node <skill-dir>/scripts/comprehension-radar.mjs <repo-root> --with-siblings

# Record a newly calibrated package after user passes Beat 3 (3am Drill)
node <skill-dir>/scripts/comprehension-radar.mjs <repo-root> \
  --record internal/verifycore \
  --repo nektar \
  --status CALIBRATED \
  --spec docs/specs/04-rules-proofs-and-doors.md \
  --notes "Verified offline monotonicity/consistency replay in internal/verifycore"
```

---

## 2. Concise Intent & 3am Spec Card (`docs/specs/<slug>.md`)

Adapted from Addy Osmani's Chapter 5 (*Specs as Leverage*) 7-category spec discipline (`<800` words max; dense constraints, zero warm-up prose; **standalone-readable**: product terms resolve via `00` §8, card-specific jargon gets a ≤one-line inline gloss or a link — never an inlined glossary table).

Write or update `docs/specs/<slug>.md` **only after user sign-off**. Link its `treeSha` and `commitSha` in frontmatter so agents and humans can immediately tell if a Spec Card is current or stale!

### Template (`docs/specs/<slug>.md` — Strict `<800` Words, Standalone-Readable, Constraints Not Prose)

*(Note: `docs/specs/00-product-thesis.md` is the outsider-readable product thesis & canonical glossary; Spec Cards `01`–`0N` are internal 3am engineering contracts that always start with a 3-line plain-English `User Story` header and use exact `00` §8 Glossary names.)*

```markdown
---
subsystem: <repo>/<package-or-brace-glob> [+ <other-repo>/<package>]
status: calibrated          # draft | calibrated | drifted
tier: core                  # omit for core/continuity; set `expansion` for optional non-wedge pillars (e.g. 04)
owner: <human-handle>
calibrated_commit: <short-sha>
calibrated_tree: <tree-sha>
updated: <YYYY-MM-DD>
---

# <Pillar or Subsystem Name> — Intent & 3am Spec Card

*Product terms (<the `00` §8 names this card uses>): `00` §8 glossary. <One inline gloss for any card-specific jargon that can't parse alone, e.g. a port or daemon alias.>*

## User Story (Why You'd Care)

- **Who:** <1 line: the real user & agent setup hitting this path>
- **Pain:** <1 line: what breaks or leaks without this subsystem>
- **Outcome:** <1 line: plain-English guarantee using `00-product-thesis.md` §8 Glossary terms>

## Goal (Plain-English Why)
<1 paragraph, max 3 sentences: what concrete problem this solves, who gets hurt if it is wrong, and the tie-breaker rule when choosing between implementations.>

## Hard Invariants (Must Never Break)
- **I1 — <Name>:** <One plain-English claim sentence: what must always hold>.
  - Mechanism: `<Func>` (`<file.go:line>`), `<Func>` (`<file.go:line>`) — grouped citations, out of prose flow.
  - Evidence: `<TestName>`.

## Silent Trade-Offs & Prior Art ("Why Not X?")
- **Chose <A> over <B>:** <1–2 sentences on why the obvious alternative fails or was rejected, e.g., memory pressure, TOCTOU race, zero-CGO constraint>.
- **Deliberate Magic Numbers / Thresholds:** `<const/flag = value>` because `<reason>`.

## Boundaries (In Scope vs. Out of Scope)
- **Owns:** `<dirs / tables / state>`
- **Must NOT touch / import:** `<forbidden layers, keys, network calls>`
- **At the wall:** If a change requires crossing `<boundary>`, stop and escalate rather than widening this package.

## Execution Spine (One Concrete Request)
1. **Entry:** `<Func>` (`<file:line>`) — validates `<input boundary>`.
2. **Gate:** `<Func>` (`<file:line>`) — enforces `I1` / `I2` fail-closed.
3. **Commit:** `<Func>` (`<file:line>`) — mutates `<table / DAG / UTXO>` atomically under `<lock / tx>`.
4. **Failure / Crash Exit:** If crash or error hits between steps 2–3, `<exact rollback / recovery behavior>`.

## 3am Incident Runbook
| Symptom / Alert | First Place to Look (`file:line` / CLI / Table) | Blast Radius & Safe Mitigation |
|---|---|---|
| `<Symptom 1>` | `<exact entrypoint / table / log key>` | `<what is at risk + safe recovery move>` |
| `<Symptom 2>` | `<exact entrypoint / table / log key>` | `<what is at risk + safe recovery move>` |
```

### Anti-Patterns When Writing Spec Cards (Osmani Ch. 5)
- **Never drift from the `00-product-thesis.md` §5 Glossary (`arXiv:2506.13246v1`):** Use exact canonical names (`Immutable Memory` / `Memory`, `Memory Fragment`, `Policy Graph` / `Rules`, `Access Lattice` & `Access Levels` = `Public` / `Context` / `Vault`, `Clearance` `KeyRing`, `Space`, `Domain`, `Contextual Drift`, `Reconstructive Certificate`, `Delegated Graph Instance` / `MemoryPacket`, `Clock Anchoring`, `Live Oracle`, `PROVEN` / `DENIED` / `UNPROVABLE`). Never use raw wire integers (`0` / `25` / `80`) as user nouns.
- **Never write an encyclopedia:** Over 800 words dilutes model and human attention — a longer spec drops adherence across *all* its rules. Push deep protocol math to links (`docs/PROOFS.md`, `docs/ARCHITECTURE.md`); specs are constraints, not prose.
- **Never inline a glossary or spec map:** Product terms resolve via `00` §5; a card-specific term gets a ≤one-line inline gloss at first use or a link-out. A reader must parse any single card without reading others — but brevity is the mechanism, not a definition table.
- **Never write line-number changelogs:** Anchor invariants to exported Chokepoint packages/symbols and verifying `Test*` names rather than brittle `file.go:123` line numbers.
- **Never hide assumptions behind "standard/appropriate":** Replace *"handles errors appropriately"* with *"aborts `RunRepoTx` and leaves `ABoxIndexRoot` unchanged."*
- **Never squeeze Spec Cards into `AGENTS.md`:** `AGENTS.md` is the `<40`-line cross-cutting pilot checklist loaded every turn; `docs/specs/*.md` is loaded on demand only when touching that subsystem.
