# consolidation — the leaner 3-repo codebase lens

Load after Phase 1–2 censuses and cross-repo contract checks finish. Turns smells, contract drift, and runtime failures into root causes, remediation moves, Blast-Radius × Effort rankings, and owner-tagged Nygard ADRs. **The deliverable is the missing abstraction, enforced boundary, and dead/redundant paths that go away — not patch N+1.**

## Root-cause drill (per stratified, drifted, or duplicated site)

1. **What invariant does this code maintain?** If it takes 3 sentences, split by invariant.
2. **Which recent fixes were the same failure in a new costume?** Name the missing abstraction.
3. **What makes the bug class unrepresentable?** Atomic Reserve/Commit, keyless `EvaluateLawBookWithKeyRing`, single canonical `mangle-go` + `internal/verifycore`, strict `guard.ParseBEEF`, kernel `Flock`/`LockFileEx`, shared `nektar-core` contract types.
4. **Why did fixes land at callers instead of the seam?** Missing seam in `nektar-core`, unenforced invariant (`S2`), or cross-repo version lag (`S13`).
5. **Who else implements this?** Consolidate convergent twins into the single canonical layer (`nektar-core` if shared; `nektar` if formal-only; `nektar-memory` if UX/sync-only) and delete the duplicate.

Output per site: `[<owner-repo>] <site> keeps breaking because <missing abstraction / contract gap>; the move is <extract / merge / reseam / gate / delete>.`

## Remediation patterns

| Pattern | When the finding is… | Concrete 3-repo move |
| --- | --- | --- |
| Extract shared contract | Same rule/DTO/client implemented in `nektar` and `nektar-memory` | Promote minimal pure-Go contract to `nektar-core` (keeping `mangle-go`/`goldmark` out); thin callers |
| Delete legacy twin / ghost | Retired-era shim, stale `.golangci.yml` rule, or duplicate engine | Remove ghost rule/path and lock absence in `arch_test.go` or `ci.yml` |
| Atomic Reserve/Commit | Spend/payment/UTXO TOCTOU or post-broadcast rollback | `SpendGuard.Reserve`/commit (kill-switch before `overrideGuard`), durable pre-broadcast persist |
| Fail-closed boundary | Swallowed errors, unverified proofs, or permissive config fallback | Latch error state, reject malformed `PresentationPlan`/`queryFacts`/SPV, fail-closed checksums |
| Kernel lock & awaited drain | TOCTOU PID locks, unawaited `Shutdown`, orphan `nektar-memory` | `Flock`/`LockFileEx`, `detectDaemon` routing, ordered shutdown + `wg.Wait()` / `goleak` |
| Fitness gate (`S2`) | Unenforced invariant or 3-repo CI asymmetry | Add Go AST check (`arch_test.go`), `TestMetricsAlertsParity`, `verifycore` import fence, or align all 3 `ci.yml` + `.golangci.yml` |
| Pin & version-sync (`S13`) | `nektar-core` semver skew, `judgebridge` drift, `go.work` masking | Tag `nektar-core`, bump both consumers in lockstep, verify `GOWORK=off`, add contract test |
| Immutable digest + rollback | Unpinned image/deploy or non-idempotent rollout | Reproducible binary + SHA-256 + Ed25519 + Cosign + atomic swap + `/readyz` rollback |

## Blast-Radius × Effort ranking

Classify every recommended action before writing the Roadmap:
- **P0 — High blast radius, Low effort (Do first):** stale/broken CI gates, silent error discards on money paths, missing contract tests, cross-repo version pins, prose-vs-code custody mismatches.
- **P1 — High blast radius, Medium–High effort (Plan via ADR):** splitting `nektar-core` mega-files (`legacyFileLineCeilings`), unifying `judgebridge`/companion contracts, fixing crash-recovery/GASP durability gaps.
- **P2 — Medium blast radius, Low effort (Opportunistic):** tightening `.golangci.yml` parity, removing migration residue, aligning READMEs (`debt-hunter` follow-ups).
- **P3 — Low blast radius (Backlog / Watch):** cosmetic refactors or speculative abstractions with no measured pain.

## ADR stub format (inline Nygard, one per P0/P1 structural move)

```
ADR-<n>: <decision name>   status: proposed | accepted
Owner Repo(s): nektar-core | nektar | nektar-memory  (release order if >1)
Priority: P0 | P1 | P2   Effort: S | M | L
Context: <measured evidence forcing this decision>
Decision: <the structural move in one sentence>
Consequences: <what gets simpler/safer; coordination costs; est. LOC delta; CI gate added>
Rejected: <alternatives considered and why they lose>
```
