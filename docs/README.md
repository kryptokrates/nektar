# Nektar Documentation

> **Honesty Rule:** Cryptographic proofs verify that a memory was **recorded, unaltered, and derivable by consensus block time** — never that its content is objectively true, and model identity is *declared*, not zkML-proven.

## Product Thesis & Calibrated Spec Stack

- [specs/00-product-thesis.md](specs/00-product-thesis.md) — Active **Immutable Memory & Policy Graph Rules** epistemic decision thesis, sovereign `#5 → #500` compounding graph, canonical **Epistemic Strata** (`Primary` · `Verified` · `Unverified`), **`SweepCoverageProof`** completeness sweeps, `arXiv:2506.13246v1` Delegated Graph Instances (`MemoryPacket`) & Clearance KeyRings (`KeyRing`), and one-word Access Levels (`Context`, `Public`, `Vault`).
- [specs/01-system-blueprint.md](specs/01-system-blueprint.md) — One-page 30,000-foot system context, 3-layer keep gate & DAG lifecycle, system laws, core loops, and repo routing table.
- [specs/02-surfaces.md](specs/02-surfaces.md) · [specs/03-memory-vault-and-sync.md](specs/03-memory-vault-and-sync.md) · [specs/04-rules-proofs-and-doors.md](specs/04-rules-proofs-and-doors.md) · [specs/05-runtime-storage-and-anchoring.md](specs/05-runtime-storage-and-anchoring.md)

## Builder & Operator Guides

- [INTEGRATION.md](INTEGRATION.md) — MCP client integration, `nektar gate` PreToolUse hooks, unified 9-tool Memory + Rules MCP surface (including `stratum` filtering and `mode="exhaustive"` sweeps), and `.receipt.json` verification API.
- [PROOFS.md](PROOFS.md) — What each proof proves (and does not prove), from `Provenance.Modality` signatures, `SweepCoverageProof` completeness witnesses, and SPV `ProofBundle`s to standalone `.receipt.json` `AuditBundle` verification.
- [../examples/two-agents-60s/README.md](../examples/two-agents-60s/README.md) — 60-second two-agent verified handoff demo (`go run ./examples/two-agents-60s` and `nektar-memory demo`).
- [OPERATIONS.md](OPERATIONS.md) — Headless daemon lifecycle (`nektar serve`, `nektar up`, `nektar down`), custody, Mainnet Go/No-Go checklist, backups, and emergency kill switch.
- [MAINNET-CANARY.md](MAINNET-CANARY.md) — Controlled 5,000–10,000 sat live BSV Mainnet canary runbook, SpendGuard drill, and `~/.nektar/main/KILL` exercise.
- [THREAT-MODEL.md](THREAT-MODEL.md) — STRIDE boundaries, key-custody guarantees, and residual risks.
- [ENVIRONMENT.md](ENVIRONMENT.md) — Complete `NEKTAR_*` runtime environment variable contract.
- [ADVANCED-INSTALL.md](ADVANCED-INSTALL.md) — Docker/GHCR, Homebrew, and building from source.
- [ARCHITECTURE.md](ARCHITECTURE.md) & [DEVELOPER.md](DEVELOPER.md) — Layered pure-Go package boundaries (`arch_test.go`), Rúnar covenants, and contributor rules.

## Hubs & Experimental Protocol Specs

- [experimental/README.md](experimental/README.md) — LightBSV Overlay Hubs, multi-Hub runbooks, historical wire RFCs, and TLA+ formal models.
