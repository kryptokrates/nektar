# Nektar Documentation

> **Honesty Rule:** Cryptographic receipts verify that a memory was **recorded, unaltered, and derivable by consensus block time** — never that its content is objectively true, and model identity is *declared*, not zkML-proven.

## Builder & Operator Guides

- [INTEGRATION.md](INTEGRATION.md) — MCP client integration, `nektar gate` PreToolUse hooks, 5-tool `"judge"` default MCP surface (`NEKTAR_TOOL_PROFILE=operator` for admin tools), and `.receipt.json` verification API.
- [PROOFS.md](PROOFS.md) — What each proof and 1-click browser Proof Card (`#bundle=` / `#archive=`) proves (and does not prove), from `Provenance` signatures and SPV `ProofBundle`s to standalone `.receipt.json` `AuditBundle` verification.
- [../examples/two-agents-60s/README.md](../examples/two-agents-60s/README.md) — 60-second two-agent verified handoff demo (`go run ./examples/two-agents-60s` and `nektar-memory demo`).
- [OPERATIONS.md](OPERATIONS.md) — Headless daemon lifecycle (`nektar serve`, `nektar up`, `nektar down`), custody, Mainnet Go/No-Go checklist, backups, and emergency kill switch.
- [MAINNET-CANARY.md](MAINNET-CANARY.md) — Controlled 5,000–10,000 sat live BSV Mainnet canary runbook, SpendGuard drill, and `~/.nektar/main/KILL` exercise.
- [THREAT-MODEL.md](THREAT-MODEL.md) — STRIDE boundaries, key-custody guarantees, and residual risks.
- [ENVIRONMENT.md](ENVIRONMENT.md) — Complete `NEKTAR_*` runtime environment variable contract.
- [ADVANCED-INSTALL.md](ADVANCED-INSTALL.md) — Docker/GHCR, BSV Desktop `client` wallet custody (`:3321`), Homebrew, and building from source.
- [ARCHITECTURE.md](ARCHITECTURE.md) & [DEVELOPER.md](DEVELOPER.md) — Layered pure-Go package boundaries (`arch_test.go`), Rúnar covenants, and contributor rules.

## Formal Store, Hubs & Protocol Specs

- [experimental/README.md](experimental/README.md) — Formal Law Book & Paid Verdict Store (`internal/verdictstore`), LightBSV Overlay Hubs, multi-Hub runbooks, protocol RFCs, and TLA+ formal models.
