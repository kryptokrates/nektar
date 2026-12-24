# Nektar Documentation

> **Honesty Rule:** Cryptographic receipts verify that a memory was **recorded, unaltered, and derivable by consensus block time** — never that its content is objectively true, and model identity is *declared*, not zkML-proven.

## Product Thesis & Calibrated Spec Cards

- [specs/00-product-thesis.md](specs/00-product-thesis.md) — Unified **Memory & Rules** thesis (+ optional creator BSV Live Oracle / Community Pool expansion) and plain-English Access Zones (`Public`, `Working Memory`, `Locked Vault`).
- [specs/01-living-memory-and-drift.md](specs/01-living-memory-and-drift.md) · [specs/02-immune-system-and-zip-proof.md](specs/02-immune-system-and-zip-proof.md) · [specs/03-scoped-handoff-keyrings.md](specs/03-scoped-handoff-keyrings.md) · [specs/04-bsv-memory-pack-exchange.md](specs/04-bsv-memory-pack-exchange.md) (expansion, for creators)
- [specs/05-hooks-secret-doors-and-shellcanon.md](specs/05-hooks-secret-doors-and-shellcanon.md) (enforcement hooks) · [specs/06-companion-bridge-and-daemon-lifecycle.md](specs/06-companion-bridge-and-daemon-lifecycle.md) (runtime seam) · [specs/07-sqlite-wal-anchoring-and-spendguard.md](specs/07-sqlite-wal-anchoring-and-spendguard.md) (storage seam)

## Builder & Operator Guides

- [INTEGRATION.md](INTEGRATION.md) — MCP client integration, `nektar gate` PreToolUse hooks, unified 9-tool Memory + Rules MCP surface (`NEKTAR_TOOL_PROFILE=operator` for admin tools), and `.receipt.json` verification API.
- [PROOFS.md](PROOFS.md) — What each proof proves (and does not prove), from `Provenance` signatures and SPV `ProofBundle`s to standalone `.receipt.json` `AuditBundle` verification.
- [../examples/two-agents-60s/README.md](../examples/two-agents-60s/README.md) — 60-second two-agent verified handoff demo (`go run ./examples/two-agents-60s` and `nektar-memory demo`).
- [OPERATIONS.md](OPERATIONS.md) — Headless daemon lifecycle (`nektar serve`, `nektar up`, `nektar down`), custody, Mainnet Go/No-Go checklist, backups, and emergency kill switch.
- [MAINNET-CANARY.md](MAINNET-CANARY.md) — Controlled 5,000–10,000 sat live BSV Mainnet canary runbook, SpendGuard drill, and `~/.nektar/main/KILL` exercise.
- [THREAT-MODEL.md](THREAT-MODEL.md) — STRIDE boundaries, key-custody guarantees, and residual risks.
- [ENVIRONMENT.md](ENVIRONMENT.md) — Complete `NEKTAR_*` runtime environment variable contract.
- [ADVANCED-INSTALL.md](ADVANCED-INSTALL.md) — Docker/GHCR, BSV Desktop `client` wallet custody (`:3321`), Homebrew, and building from source.
- [ARCHITECTURE.md](ARCHITECTURE.md) & [DEVELOPER.md](DEVELOPER.md) — Layered pure-Go package boundaries (`arch_test.go`), Rúnar covenants, and contributor rules.

## Formal Store, Hubs & Protocol Specs

- [experimental/README.md](experimental/README.md) — Formal Law Book & Paid Verdict Store (`internal/verdictstore`), LightBSV Overlay Hubs, multi-Hub runbooks, protocol RFCs, and TLA+ formal models.
