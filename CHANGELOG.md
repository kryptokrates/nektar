# Changelog

All notable changes to `nektar` are documented in this file.

## [1.0.0] — Current Release

### Unified Front Door (`nektar`), 1-Click Proof Cards & Zero-Datalog Safety Shield
- **Universal Fragment-First `ingest` & `materialize`:** Exposes `nektar ingest` and `nektar materialize` (`-format auto|md|obsidian|txt|llms-txt`, `-at <commit|tag>`, owner-only `-unseal`, anti-clobber protection) so encrypted local fragments remain the single Source of Truth with zero boot-time file watchers.
- **End-to-End Memory Verification & Loopback Gate Self-Healing:** Bare `nektar verify` (`--strict` for CI) runs a 4-pillar Workspace Memory & Safety Shield Audit (Integrity, Provenance & Write Governance, `<2 ms` Live Code-Drift Freshness, and Safety Shield health); `nektar verify <target>` verifies `.proof.html` Proof Cards (including hash-chained `traces/*.jsonl` chronological `Edit < Test-Pass` faithfulness), GitHub PR `.md` Proof blocks, plain `.md` notes, `.receipt.json`, signed `.zip` archives, `nektarp1.*`, and `nektarr1.*`. `nektar gate` automatically self-heals a stopped canonical loopback daemon (`127.0.0.1:18420` / `:18430`) and spawns detached background daemons cleanly across Windows job objects (`CREATE_BREAKAWAY_FROM_JOB`).
- **One Command (`nektar`):** Unified live Brain + Shield Pulse (bare `nektar`), 1-command onboarding (`nektar setup` across Claude Code, Cursor, Codex, Gemini, OpenClaw, Hermes, and Obsidian), 1-click self-verifying offline Proof Cards (`nektar proof`, `nektar share`, `.proof.html` with 4-question summary & browser Web Crypto SHA-256 tamper check), 5-minute pre-anchor `nektar undo`, and universal offline verification (`nektar verify` across `.proof.html`, `.receipt.json`, signed `.zip`, and `nektarr1.*`).
- **1-Command Safety Shield (`nektar protect` & `nektar rules`):** Zero-Datalog activation of the 5 built-in safety rulebooks (`soul_baseline`, `--autopilot`, `--web-shield`, `--spend-limit 50eur`, `community_md_pool`) with built-in golden self-tests, plain-English 1:1 Mangle explanation (`nektar rules`), automatic `0600` local credential provisioning, and non-destructive IDE hook wiring.

### Core Formal Engine & Selective Disclosure
- **Pure-Go Deterministic Immune System (`CGO_ENABLED=0`):** Single static binary grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) with one canonical Google Mangle (`codeberg.org/TauCeti/mangle-go`) engine across CLI, HTTP/MCP server, and offline WASM verifier (`cmd/verifywasm`).
- **Three Verifiable Outcomes:** `PROVEN` (full derivation tree $\Pi$ + Merkle/SPV proofs), `DENIED` (formal `forbid`/`revoked` proof), and `UNPROVABLE` (hard epistemic silence, zero LLM fallback).
- **Cryptographic Access Control (`CLKA v3` GGM `KeyRing`):** Time-, tier-, and domain-bounded keyless evaluation with L0 prohibition monotonicity, per-tier `RulesRoot` ($\Psi$) and `ABoxIndexRoot`, `ABoxPrefixSliceProof`, and v2 `PolicyDAGProof` ($\pi$).
- **Output-as-a-Compiler (`internal/render`):** Zero-reflect template compiler guarding external LLM presentation plans against numeric/negation injection.
- **Offline Verification & Archives:** Standalone `.receipt.json` (`AuditBundle`), compact `nektarr1.*` CBOR tokens, `nektarp1.*` HTTP proof headers, and signed readable `.zip` Law Book archives (`nektar-lawbook/v1`).

### Enforcement Gates, Spend Vaults & iLang v5.0 Compiler
- **Three Enforcement Gates:**
  1. `pkg/proofgate` + `nektar gate proxy` HTTP middleware binding `req_method`, `req_uri`, `req_body_sha256`, and replay-tracked `Transition.ID`.
  2. **2-of-2 BSV Spend Vaults** enforcing Mangle `can_spend_sats(...)`, signed `BRC-181` (`brc-181/agent-policy/1`) spend bounds, single external P2PKH output + `maxFeeSats` + dust floor + `0x41` sighash, Attended `ESCALATE` with Check-1 re-entry, and `BRC-326` uncertain-delivery reconciliation.
  3. **Stateless Fail-Closed `nektar gate` PreToolUse hook** for Claude Code, Cursor, Codex, Gemini, and Hermes (symlink resolution, edit-tool normalization, credential fencing, and monotonic `f_v5` tightening).
- **iLang v5.0 Core Compiler (`nektar-core/ilangcore` + `internal/ilangpack`):** Deterministic fixed-point `f_v5` evaluation (zero floats), closed `::RULE` safety compiler with source hash binding, server-side irreversible-action clamping, and zero-trust BRC-100 owner-signature verification on L0 syncs.
- **Built-In Safety Rulebooks:** 5 Hermes-first default safety rulebooks + built-in `community_md_pool` anti-poisoning pack and 60-second runnable demos (`examples/gate-60s`, `examples/vault-1000sat`, `examples/proofgated-api`, `examples/community-md-pool`).

### Headless Architecture, Self-Verifying `.proof.html` Proof Cards, LightBSV Anchoring & Hub Ops
- **100% Headless Local Runtime (`:18420` & `:18422`) + Account-Free `.proof.html` Proof Cards:** Zero cloud dashboard; every verified agent task exports to a standalone bilingual (DE/EN) `.proof.html` Proof Card with an embedded signed `.zip` and live browser Web Crypto SHA-256 integrity check (zero uploads, zero server).
- **Free 0-Sat Timestamping & Multi-Hub Failover:** 20s debounced batch anchoring via Rúnar `NektarAnchor` when funded or 0-sat `BRC-104` Sponsored Notarization with automatic failover (`overlay.nektar.run` -> `overlay2.nektar.run`) and post-mining BUMP upgrades.
- **Hub Operator Tooling:** Zero-Docker `nektar hub up`, OpenTofu IaC for Hetzner and GCP (`deploy/iac/`), `BRC-179` build-pinned capability manifests, `NKTBAK02` encrypted backups, and optional creator `BRC-105` Live Oracles & 3-payer Community Pools (`internal/verdictstore`).
