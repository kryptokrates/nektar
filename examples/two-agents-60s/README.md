# 60-Second Two-Agent Demo — Agent A Solves, Agent B Reuses + 1-Click Proof Card

See the core Nektar workflow in 60 seconds with **zero wallet setup**, **zero cloud account**, and **zero LLM calls**:

1. **Agent A** investigates and fixes a duplicate webhook charge bug, runs tests until green, and seals the verified fix while keeping private customer details locked.
2. **Agent B** hits the same problem, immediately receives the verified fix in milliseconds (skipping redundant search/test loops), and verifies it offline.
3. **Self-Verifying Offline Proof Card** generates a compact `#bundle=` proof fragment and offline-verifiable receipt (or a standalone `.proof.html` via `nektar-memory demo -open`).

## Run in 1 Command

```sh
# Deterministic rule-and-proof handoff (this repo)
go run ./examples/two-agents-60s

# Full automatic Claude Code -> Cursor hook-based memory demo (nektar-memory)
nektar-memory demo
```
