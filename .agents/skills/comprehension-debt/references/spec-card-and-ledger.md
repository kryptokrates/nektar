# Git-SHA Comprehension Ledger & `<600`-Word 3am Spec Cards

Comprehension decays silently whenever autonomous agents keep shipping into a package you calibrated on weeks ago, or when recovered architectural intent stays trapped inside an ephemeral chat transcript. Two lightweight artifacts prevent both failure modes.

---

## 1. Git-SHA Comprehension Ledger (`.agents/comprehension-ledger.json`)

Tracks **human owner comprehension** per subsystem/package, pinned to both the repository commit SHA (`commitSha`) and the subtree's exact Git tree hash (`treeSha = git rev-parse HEAD:<path>`).

### Why `treeSha` Matters
- If 100 commits land elsewhere in the repository without touching `internal/vault`, `git rev-parse HEAD:internal/vault` equals `treeSha` → status remains **`CALIBRATED (0 drift)`**.
- The instant an agent modifies a single byte inside `internal/vault`, `HEAD:internal/vault != treeSha` → `comprehension-radar.mjs` automatically flips status to **`DRIFTED`** and computes exact `commitsSince`, `linesAdded`, and `linesDeleted` so your next drill reviews **only the delta**!

### Schema (`.agents/comprehension-ledger.json`)

```json
{
  "schema": "comprehension-ledger/v1",
  "updatedAt": "2026-12-22T09:00:00Z",
  "entries": {
    "nektar:internal/vault": {
      "repo": "nektar",
      "path": "internal/vault",
      "status": "CALIBRATED",
      "calibratedAt": "2026-12-22T09:00:00Z",
      "commitSha": "a1b2c3d4e5f6...",
      "treeSha": "9f8e7d6c5b4a...",
      "specCard": "docs/specs/internal-vault.md",
      "keyInvariants": [
        "2-of-2 UTXO reservation locks inside SQLite tx before wire proposal signing",
        "Wire-tx output topology verified fail-closed against SpendPolicy caps"
      ],
      "notes": "Passed 3am crash-between-reserve-and-broadcast drill"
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
  --record internal/vault \
  --repo nektar \
  --status CALIBRATED \
  --spec docs/specs/internal-vault.md \
  --notes "Verified UTXO lock + wire-tx topology fail-closed paths"
```

---

## 2. Concise Intent & 3am Spec Card (`docs/specs/<slug>.md`)

Adapted from Addy Osmani's Chapter 5 (*Specs as Leverage*) 7-category spec discipline (`<800` words max; **target `<600` words**, dense constraints, zero warm-up prose).

Write or update `docs/specs/<slug>.md` **only after user sign-off**. Link its `treeSha` and `commitSha` in frontmatter so agents and humans can immediately tell if a Spec Card is current or stale!

### Template (`docs/specs/<slug>.md` — Strict `<600` Words)

```markdown
---
subsystem: <repo>/<package-or-feature-path>
status: calibrated          # draft | calibrated | drifted
owner: <human-handle>
calibrated_commit: <short-sha>
calibrated_tree: <tree-sha>
updated: <YYYY-MM-DD>
---

# <Subsystem / Feature Name> — Intent & 3am Spec Card

## Goal (Plain-English Why)
<1 paragraph, max 3 sentences: what concrete problem this solves, who gets hurt if it is wrong, and the tie-breaker rule when choosing between implementations.>

## Hard Invariants (Must Never Break)
- **I1 — <Name>:** <What must always hold> — enforced at [`<file.go>`](../../<path/file.go>#L10-L25) and tested by `<TestName>`.
- **I2 — <Name>:** <What must always hold> — enforced at [`<file.go>`](../../<path/file.go>#L40-L55).
- **I3 — <Name>:** <What must always hold>.

## Silent Trade-Offs & Prior Art ("Why Not X?")
- **Chose <A> over <B>:** <1–2 sentences on why the obvious alternative fails or was rejected, e.g., memory pressure, TOCTOU race, WASM binary budget, zero-CGO constraint>.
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
- **Never write an encyclopedia:** Over 600 words dilutes model and human attention. Push deep protocol math to links (`docs/PROOFS.md`, `docs/ARCHITECTURE.md`).
- **Never hide assumptions behind "standard/appropriate":** Replace *"handles errors appropriately"* with *"aborts `RunRepoTx` and leaves `ABoxIndexRoot` unchanged."*
- **Never squeeze Spec Cards into `AGENTS.md`:** `AGENTS.md` is the `<60`-line cross-cutting pilot checklist loaded every turn; `docs/specs/*.md` is loaded on demand only when touching that subsystem.
