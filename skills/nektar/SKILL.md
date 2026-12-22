---
name: nektar
description: >
  Shared local Agent Brain, hard Immune System, zero-token verification-before-completion gates, and
  offline self-verifying .proof.html Proof Cards across Hermes, OpenClaw, Claude Code, Codex, Cursor,
  Windsurf, and parallel Git worktrees. Layers cleanly underneath workflow skills like obra/superpowers and gstack.
---

# Nektar — Shared Agent Brain & Hard Immune System

Every important piece of agent work becomes a reusable, drift-checked memory across **Hermes, OpenClaw, Claude Code, Cursor, Codex**, and parallel Git worktrees — protected by deterministic Immune-System rules outside the model (`Public`, `Working Memory`, and `Locked Vault` Access Zones).

## Quick Setup (Once Per Machine)

```sh
nektar setup
```

Optional zero-token engineering discipline gates (enforced in `<5 ms` by hooks without burning prompt tokens every turn):
- `nektar protect --require-verify` — blocks completing (`Stop`) after code edits until a fresh test or build command passes after the last edit.
- `nektar protect --tdd` — requires touching or running a test before editing production source files (Markdown docs and JSON/YAML/TOML configs pass untouched).
- `nektar protect --freeze <dir>` — locks file edits strictly to the allowed directory, file, or glob scope (`nektar protect --unfreeze` clears the lock).
- `nektar rules` — inspect active safety and discipline rules in plain English.
- `nektar handoff --copy` — generate a compact (~250-token), secret-scrubbed handoff packet (active goal, modified files, `[VERIFIED]` checks, and quarantined dead-ends) to switch mid-task between Claude Code, Codex, or Cursor without losing state.

## Core Agent Workflow

1. **Recall before re-investigating:** Call `recall(query="<keywords>")` (add `includeGraph: true` for `[[wikilinks]]` and code-symbol neighbors) before exploring unfamiliar repository behavior. Linked `git worktree` checkouts automatically share the parent repository's `project/<repo>` Space.
2. **Respect Known Dead-Ends:** If injected context includes `[Known Dead-Ends in This Repo]`, do not repeat those failed commands or hypotheses blindly; investigate why they failed first.
3. **Keep secrets in your Locked Vault (`[!LOCK]`):** Wrap sensitive credentials or private identifiers in `> [!LOCK]` blocks (Markdown) or `[LOCK]...[/LOCK]` (plain text). They are hidden from keyword search, blocked from chat/browser bots, and redacted on export. Never paste raw secrets into normal **Working Memory** notes or outbound commands.
4. **Save irreducible decisions (`remember`):** Persist non-obvious root causes, architectural constraints, and user preferences via `remember(text="<concise finding>")`. Do not duplicate facts that `git` or reading source files directly already shows.
5. **Formal allow/deny checks (`adjudicate`):** For policy or spend boundaries, call `adjudicate(ledger="<rulebook>", queryAtom="<atom>")` and respect `DENIED` / `UNPROVABLE` fail-closed.
6. **Checkable offline proofs (`verify` & `nektar share`):**
   - Only cite a `nektarr1.*` receipt literally returned by `adjudicate`, `verify`, or `nektar share` — never invent a receipt token.
   - Generate a shareable, secret-scrubbed offline Proof Card with `nektar share -open` and verify any `.proof.html`, `.receipt.json`, or `.zip` archive offline via `nektar verify <file>`.
   - Epistemic honesty: proofs establish that cited records and verification steps were recorded and unaltered — never that an external axiom is objectively true in the real world.
