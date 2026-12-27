# Security Policy — nektar v1.3.x ("Memory & Rules")

**Report privately** — open a GitHub Security Advisory on this repository
(`Security` → `Advisories` → `Report a vulnerability`). Do not file public issues
for exploitable vulnerabilities.

## Scope (`v1.3.x` Pure-Go Deterministic Core)

- **Hermetic Network Isolation:** Zero cross-contamination between BSV Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`), enforced via `<dataDir>/NETWORK` sentinels, Base58Check/WIF network-byte guards, and hard `ERR_CROSS_NETWORK_*` checks on signed JSON Rules snapshots (`nektar-lawbook/json`), `nektarr1.*` receipts, `.receipt.json` `AuditBundle` proofs, `.nktbak` backups, and Hub connections.
- **Key Custody & Threshold Recovery:** Raw secp256k1 private keys stay confined to `nektar-core` allowlisted custody packages (`wallet` primary; `core`, `bstack`, `contracts`, `module` low-level helpers per `nektar-core/arch_test.go`), with Argon2id + AES-256-GCM identity sealing in `NKTBAK02` backups and 2-of-3 `GF(256)` Shamir recovery shares (`nektar wallet recovery split|combine`).
- **Cryptographic Clearance Isolation (`CLKA v3` + GGM Binary-HKDF `KeyRing`):** Signed multi-shard `KeyRing`s bound `[MinEpoch, MaxEpoch]` via depth-64 GGM prefix trees rooted per `(shard, tier)` and `(shard, domain)`. `EvaluateLawBookWithKeyRing` takes zero master-key/wallet reference; per-tier `ABoxIndexRoot` and `TieredRulesDAG` prevent cross-tier neighbor leakage, and Public-zone prohibition monotonicity prevents higher-zone rules from bypassing base `forbid`/`revoked` checks.
- **Anti-Forgery Proof Hardening:** v2 `PolicyDAGProof` binds the full committed `forbid` stratum, `RuleCount`, and `ContextAttrs` under `PolicyRoot` ($\pi$) to defeat `forbid`-omission attacks; per-tier big-endian ordered Merkle `ABoxIndex` adjacent-leaf proofs defeat EDB negation-by-omission attacks; transactional `RunRepoTx` consistency checks defeat TOCTOU rule/fact races.
- **Glass Wall Purity (`internal/render` & `arch_test.go`):** Zero `net/http`, LLM clients, vector embeddings, or template reflection inside `reasoning`, `policy`, `lattice`, and `render`. Untrusted external LLM `PresentationPlan`s are compiled through zero-reflect hash-committed templates with strict transition/negation guards and fail-safe deterministic fallback.
- **SPV, Sponsored Notarization, Epistemic Strata & `MemoryPacket` Licensing:** Guarded BEEF parsing (`bcommon/guard.ParseBEEF`), multi-witness PoW header quorum, composite SPV verification for 0-sat BRC-104 Sponsored Notarization (`0x03`, sending only 32-byte roots), ECDSA-signed `Provenance.Modality` (`nektar-core/epistemic`: `Primary` immutability against AI overwrite/path-shadowing and `Tainted=true` `Verified` ceiling on foreign `MemoryPacket` imports), CBOR Key `29` `SweepCoverageProof` completeness witnesses, and `~/.nektar/KILL` (commercial `.zip` selling, Community Pools, and hosted Live Oracles are retired).
- **Loopback & Browser Hardening:** DNS-rebinding `Host` guard, `Sec-Fetch-Site: cross-site|same-site` rejection, `X-Nektar-CSRF: 1` enforcement on browser mutations, and zero browser session/OAuth connector surface.

## Honest Security Model

- **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Proofs use cryptographic selective disclosure (committed atoms + Merkle inclusion/non-membership paths), not ZK-SNARKs (`gnark` is banned).
- **Epistemic Scope:** Cryptographic proofs establish **recorded + unaltered + mathematically derivable from the locked Rules** — never that an asserted fact is objectively true in the real world.
- **Partial `UNPROVABLE` Receipts:** Standalone partial `UNPROVABLE` bundles are signed operator non-derivation attestations; independent third-party replay of `UNPROVABLE` requires the full signed JSON Rules snapshot (`nektar-lawbook/json`).
- **Replaceable Hubs:** Overlay Hubs are untrusted carriers of signed BSV artifacts: a hostile Hub can withhold availability, never forge provenance, forge a derivation proof, or steal escrowed/BRC-29 funds.

Supported release line: `v1.3.x`.
