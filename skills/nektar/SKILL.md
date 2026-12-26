---
name: nektar
description: >
  Shared local Immutable Memory, Policy Graph Rules, zero-token verification-before-completion gates, and
  offline signed MemoryPacket Delegated Graph Instances and .receipt.json Reconstructive Certificates across Hermes, OpenClaw, Claude Code, Codex, Cursor,
  Windsurf, and parallel Git worktrees. Layers cleanly underneath workflow skills like obra/superpowers and gstack.
---

# Nektar — Memory & Rules

Every important piece of agent work becomes a reusable, Contextual-Drift-checked Memory Fragment across **Hermes, OpenClaw, Claude Code, Cursor, Codex**, and parallel Git worktrees — protected by deterministic Policy Graph Rules outside the model (`Public`, `Context`, and `Vault` Access Levels in the Access Lattice).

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
3. **Keep secrets in your Vault (`[!LOCK]`):** Wrap sensitive credentials or private identifiers in `> [!LOCK]` blocks (Markdown) or `[LOCK]...[/LOCK]` (plain text). They are isolated from AI prompts and keyword search, blocked from chat/browser bots, and redacted on export. Never paste raw secrets into normal **Context** fragments or outbound commands.
4. **Save irreducible decisions (`remember`):** Persist non-obvious root causes, architectural constraints, and user preferences via `remember(text="<concise finding>")`. Do not duplicate facts that `git` or reading source files directly already shows.
5. **Formal allow/deny checks (`adjudicate`):** For policy or spend boundaries, call `adjudicate(space="<space>", queryAtom="<atom>")` and respect `DENIED` / `UNPROVABLE` fail-closed.
6. **Checkable offline proofs (`verify` & `nektar share`):**
   - Only cite a `nektarr1.*` proof literally returned by `adjudicate`, `verify`, or `nektar share` — never invent a proof token.
   - Export a secret-scrubbed Delegated Graph Instance (`MemoryPacket`) with `nektar share -out fix.packet.json` and verify any Reconstructive Certificate (`.receipt.json`), signed Policy Graph snapshot (`nektar-lawbook/json`), or `MemoryPacket` JSON offline in the local Nektar app or via `nektar verify <file>`.
   - Epistemic honesty: proofs establish that cited records and verification steps were recorded and unaltered — never that an external axiom is objectively true in the real world.
