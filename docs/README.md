# Nektar Documentation

> **Honesty Rule:** Cryptographic receipts verify that a memory was **recorded, unaltered, and derivable by consensus block time** — never that its content is objectively true, and model identity is *declared*, not zkML-proven.

## Builder & Operator Guides

- [INTEGRATION.md](INTEGRATION.md) — 21-client docking (Claude Code, Claude Desktop `.mcpb`, Cursor, Codex CLI, VS Code, Gemini CLI, Hermes Agent, OpenClaw, OpenBot), repo-scoped `nektar dock --project`, 5-tool memory-first default MCP surface (8-tool agent profile with `--enable-market`), and `.receipt.json` verification API.
- [PROOFS.md](PROOFS.md) — What each proof proves (and does not prove), from `Provenance` signatures and SPV `ProofBundle`s to standalone `.receipt.json` `AuditBundle` verification.
- [OPERATIONS.md](OPERATIONS.md) — Daemon lifecycle (`nektar serve`, `nektar up`, `nektar down`), custody, Mainnet Go/No-Go checklist, backups, and emergency kill switch.
- [MAINNET-CANARY.md](MAINNET-CANARY.md) — Controlled 5,000–10,000 sat live BSV Mainnet canary runbook, SpendGuard drill, and `~/.nektar/main/KILL` exercise.
- [THREAT-MODEL.md](THREAT-MODEL.md) — STRIDE boundaries, key-custody guarantees, and residual risks.
- [ENVIRONMENT.md](ENVIRONMENT.md) — Complete `NEKTAR_*` runtime environment variable contract.
- [ADVANCED-INSTALL.md](ADVANCED-INSTALL.md) — Docker/GHCR, BSV Desktop `client` wallet custody (`:3321`), Homebrew, and building from source.
- [ARCHITECTURE.md](ARCHITECTURE.md) & [DEVELOPER.md](DEVELOPER.md) — Layered pure-Go package boundaries (`arch_test.go`), Rúnar covenants, and contributor rules.

## Opt-In Capsule Market, Hubs & Protocol Specs

- [experimental/README.md](experimental/README.md) — Opt-in manual `.nkt` Capsule trading (`--enable-market` / `NEKTAR_ENABLE_MARKET=1`), LightBSV Overlay Hubs, multi-Hub runbooks, protocol RFCs, and TLA+ formal models.
