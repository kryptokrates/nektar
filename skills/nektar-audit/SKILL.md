---
name: nektar-audit
description: >
  Trust-boundary security and reliability audit with mandatory false-positive refutation and
  "Find Once, Lock Forever" conversion of confirmed hazards into deterministic Mangle safety rules,
  regression tests, and offline-verifiable Nektar Reconstructive Certificates.
---

# Nektar Audit — Trust-Boundary Review & "Find Once, Lock Forever"

Use this skill when auditing code changes, pull requests, agent tool boundaries, authentication/authorization flows, shell invocations, or spend/webhook logic.

## Step 1: Recall Prior Repo Incidents & Active Guardrails First

Before scanning blindly, check what hazards and invariants have already been verified or locked in this repository:
1. Call `recall(query="security auth boundary vulnerability forbid", includeGraph=true)` or `nektar ask "security boundary"`.
2. Inspect active pre-tool safety and discipline rules with `nektar rules`.

## Step 2: Map Concrete Trust Boundaries

Trace only real attacker- or untrusted-agent-controlled entry points across trust boundaries:
- **External HTTP / Webhook / RPC inputs:** auth bypass, replay/idempotency gaps, SSRF, SQL/command/path injection, deserialization, signature/HMAC constant-time checks.
- **Agent / MCP / Shell tool boundaries:** flag-aliasing bypasses (`-f` vs `--force`, `+ref`, subshells, interpreter `-c` one-liners), secret file exfiltration (`.env`, SSH/cloud keys), unbounded spend or destructive mutations.
- **State & Concurrency boundaries:** TOCTOU races, partial-failure corruption outside transactions, privilege escalation across epochs or clearance tiers.

## Step 3: Mandatory False-Positive Refutation Pass

Before reporting ANY finding, actively attempt to **disprove** it against the actual codebase:
1. Verify concrete reachability from an untrusted input to the sink (cite exact `file:line` call chain).
2. Check upstream middleware, schema validators, AST canonicalizers, transaction wrappers, and existing `nektar rules` L0 policies that may already neutralize the path.
3. **Drop** speculative "best-practice" noise or unreachable paths. Report only findings that survive refutation, ranked by severity (`CRITICAL`, `HIGH`, `MEDIUM`) with exact reproduction prerequisites.

## Step 4: "Find Once, Lock Forever" (Regression Test + Deterministic Rule + Proof)

Unlike one-off Markdown audit reports that another agent forgets three weeks later, lock every confirmed fix permanently:
1. **Write a failing-then-passing regression test** proving the exploit/hazard is closed (`go test`, `pytest`, `vitest`, etc.).
2. **Lock operational/tool hazards deterministically outside the LLM** when applicable:
   - Commit a base **`Public`-level** prohibition or `PolicyDAG` Mangle rule (`nektar rule` / `nektar policy` / `rules(action="add_rules", zone="public", ...)`) so future agents cannot execute the dangerous pattern even under indirect prompt injection.
   - Verify exported `MemoryPacket` Delegated Graph Instances and `.receipt.json` Reconstructive Certificates offline with `nektar verify <file>` (checks Merkle roots, Originator Signatures, Access Lattice monotonicity, and ontology consistency).
   - Verify the active rule in plain English with `nektar rules` or test live blocking via `nektar protect --test "<dangerous command>"`.
3. **Persist the irreducible invariant & export proof:**
   - Record the root cause and trust-boundary invariant in memory (`remember(...)`, keeping any sensitive material inside `> [!LOCK]`).
   - When preparing a PR or audit sign-off, attach verifiable execution proof via `nektar pr --md` or `nektar share -open` (never fabricate `nektarr1.*` tokens, and preserve epistemic honesty: proofs attest recorded + unaltered + derivable from the locked Rules and test run).
