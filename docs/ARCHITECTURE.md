# nektar architecture

Nektar v0.2 is a pure-Go (`go 1.27`, `CGO_ENABLED=0`, single static binary `cmd/nektar` with zero external sidecars) BSV-native implementation of Craig S. Wright's Merkle Automaton & ECDH-Keyed Immutable Agent Memory framework ([arXiv:2506.13246](https://arxiv.org/abs/2506.13246) — cryptographic proof boundaries documented in [PROOFS.md](PROOFS.md)).

## 1. Formal `arXiv:2506.13246` & LightBSV Mapping

| Paper Section / Primitive | Pure-Go Implementation |
|---|---|
| **§3 Merkle Automaton (`Input → Transition → Justified Output`)** | Domain-separated Dual-Class leaves in `internal/core`: **`0x01` `ClassNote`** (human/curated Notes) and **`0x02` `ClassTrace`** (RFC 8949 canonical CBOR `CanonicalTransition` steps hash-chained per session via `PrevTraceHash`, serialized inside SQLite `BEGIN IMMEDIATE`, with compressed Zstd + CLKA v3 payloads in `trace_payloads`), plus on-chain `NektarAutomaton`. |
| **§§6–7 Two-Party ECDH / HKDF Lattice (`clka-brc369-v3`)** | `internal/lattice` derives disjoint per-tier AES-256-GCM keys binding `PolicyHash`, exposed in UX as 2 states: **`Private` (`Level 25`)** and **`Locked` (`Level 80`, `> [!LOCK]`)**. |
| **§8 Append-Only Knowledge DAG & Refinement Edges** | `internal/memrepo` + `internal/memory`: Git-compatible `CommitObject`/`TreeObject`/`BlobObject` DAG, `Refines` (`derived_from`, `supersedes`, `contradicts`), and `DerivedFromIDs` linking Notes back to `0x02` Execution Traces. |
| **§§5, 9, 12, 15 Provenance-Constrained Inference & Consensus Time** | `internal/reasoning`: Verify-Before-Decrypt SPV checks, `consensus_time/2` injection, contradiction blocking, stratified Google Mangle (`mangle-go`) + quote grounding, and signed `nektarr1.*` / `.receipt.json` `AuditBundle` proofs. |
| **§14 Merkle-Committed `PolicyDAG`** | `internal/policy`: Mangle deductive authorization rules committed in `__policies__`, verified for structural level isolation (`ProvePolicyDAGLevelIsolation`) and signed with LightBSV `bcommon/authz` (`azr\x01`) decision receipts. |
| **Zero-Wallet Composite Sponsored Notarization (`0x03`)** | `internal/hub` (`POST /v1/notarize/root`) + `internal/verifycore` (`CompositeNotarizationProof`): unfunded nodes authenticate via BRC-104 and send **only a 32-byte `spaceMerkleRoot`**; the Hub batches leaf `SHA256(0x03 || clientPub33 || spaceId32 || spaceSeq8 || spaceRoot32)` into an on-chain BSV `NektarAnchor` batch and returns a 2-level composite SPV proof verifiable offline. |

## 2. Layered Pure-Go Architecture (`arch_test.go`)

Nektar enforces strict directed package layering via CI fitness tests (`TestArchLayerBoundaries`, `TestArchKeyCustodyBoundary`, `TestArchForbiddenImportsAndSymbols` in [arch_test.go](../arch_test.go)):

```mermaid
flowchart TB
  subgraph L5["Layer 5 — Transport, 3-Tier Hooking & UI (internal/server, internal/hooks, cmd/nektar)"]
    SRV["MCP (stdio + HTTP + HooksWired Pre-Seeding) · agenthooks + goredact · nektar wrap · 3-Tab Svelte 5 UI"]
  end
  subgraph L4["Layer 4 — Importer, Markdown Sync, Ingest & Opt-In Market (internal/importer, internal/mdsync, internal/ingest, internal/market)"]
    MKT["Zero-LLM Importer · .md Plan Sync & Locked (> [!LOCK]) Siphoning · Local Ingest · Opt-In BRC-29 + BRC-369 Pack Store"]
  end
  subgraph L3["Layer 3 — Memory Domain, Discovery & Overlay Hub (internal/memory, internal/discovery, internal/hub)"]
    MEM["Dual-Class Spaces (0x01 Notes + 0x02 Traces) · Verify-Before-Decrypt · ExportPack · AuditBundle · Sponsored Notarization Hub"]
  end
  subgraph L2["Layer 2 — Chain Port, Git Memory Repos & Backup (internal/chain, internal/memrepo, internal/backup)"]
    CHN["ChainPort · Dual-Witness PoW Headers · Git Commit/Tree/Blob DAG · Standard .zip Space Archives · NKTBAK02"]
  end
  subgraph L1["Layer 1 — Covenants, PolicyDAG, Reasoning, CLKA v3 & Wallet (internal/contracts, internal/policy, internal/reasoning, internal/lattice, internal/wallet, internal/bstack, internal/fabric)"]
    COV["4 Rúnar Covenants (NektarAnchor, NektarAutomaton, NektarRelayBounty, DisclosureSale)"]
    GOV["Mangle PolicyDAG · Stratified Google Mangle · CLKA v3 2-Party ECDH · BRC-100 Wallet"]
  end
  subgraph L0["Layer 0 — Foundational Leaves & Offline Verifier (internal/core, internal/verifycore, internal/store, internal/eventbus, internal/dock)"]
    FND["DSHA256 · Dual-Class Leaves · MMR · 256-Bit Revocation SMT · verifycore (<2.5 MiB .br WASM) · Pure-Go SQLite WAL + FTS5"]
  end

  SRV --> MKT --> MEM --> CHN --> COV & GOV --> FND
```

## 3. Write Path: `Remember` / `AppendTrace` → CLKA v3 → Direct or Sponsored Notarization

```mermaid
sequenceDiagram
  autonumber
  participant A as Agent / Hook / CLI
  participant M as memory.Service
  participant S as store.DB (SQLite WAL)
  participant C as NektarAnchor or Sponsored Hub
  participant B as BSV Network
  A->>M: Remember(0x01 Note) or AppendTrace(0x02 CanonicalTransition)
  M->>M: Pre-commit goredact + Scrub (auto-elevate secrets to Locked L80)
  M->>M: Floor level >= max(cited levels) · Authorize(PolicyDAG ∧ DeonticOntology)
  M->>M: Sign Provenance · Seal under CLKA v3 2-party ECDH key
  M->>S: Atomic BEGIN IMMEDIATE RepoTx: append fragment/trace + PrevTraceHash + Git CommitObject
  M->>M: 20s Batch Flusher: R = DSHA256-Merkle(0x01 + 0x02 leaves), RevocationSMTRoot
  M->>C: Direct NektarAnchor UTXO spend (funded) OR BRC-104 POST /v1/notarize/root (32-byte R only)
  C->>B: Broadcast guarded by SpendGuard · persist AtomicBEEF + BUMP (+ CompositeNotarizationProof)
```

## 4. Read & Grounding Path: Verify-Before-Decrypt + `PolicyDAG` + Contradiction Guard

```mermaid
sequenceDiagram
  autonumber
  participant R as Reader / Verifier
  participant M as memory.Service
  participant P as Mangle PolicyDAG
  participant V as verifycore / contracts.VerifyFragment
  participant G as Google Mangle + Quote Gate
  R->>M: GroundedAnswer(claims, clearance)
  M->>M: Reject forgotten, superseded, or §15 ancestor-contradicted citations
  M->>P: Authorize(principal, "read", resource) via Merkle-committed PolicyDAG
  M->>V: Verify SPV (Leaf -> SpaceRoot -> Direct NektarAnchor OR 0x03 Hub Batch -> BUMP -> PoW headers)
  Note over M,V: Verify-Before-Decrypt: unanchored drafts or failed SPV never reach decryption
  M->>M: Open ciphertext via CLKA v3 TierKeys[l] · inject consensus_time/2 atoms (§12)
  M->>G: GroundWithProofs (strip ungrounded claims, check joint ontology consistency)
  M-->>R: Signed nektarr1.* receipt + TruthNote (exportable as standalone .receipt.json AuditBundle)
```

## 5. Rúnar Covenant State Machines (`contracts/src/*.runar.go`)

- **`NektarAnchor` (Singleton Space Head UTXO):** Enforces `n + 1` sequence monotonicity, Metanet `R' = SHA256(TagRPrime || prevR' || R || size)`, `StateHash` ($Q_n$), and `MmrRoot` across single-spend UTXO succession (`Append`) and ownership handover (`Rotate`), keeping `shardId = Hash160(genesisOwner)` immutable.
- **`NektarAutomaton` (On-Chain Merkle DFA, Paper §3):** Enforces deterministic transitions `(fromQ, eventHash, toQ) ∈ δ` via depth-8 double-SHA-256 Merkle inclusion proofs against `deltaRoot` and terminal halting `q ∈ F` against `finalRoot`.
- **`NektarRelayBounty` & `DisclosureSale`:** Trustless multi-hop LightBSV Hub relay bounty payouts and buyer-funded hash-preimage atomic Space archive disclosures (`SHA256(wrapped) == HWrapped`, `fee <= maxFee`, timelocked `Refund`).

## 6. Identity Rotation, 256-Bit SMT Revocation, Trace Compaction & Verification

- **Dual-Signed Rotation & 256-Bit SMT Revocation (`internal/contracts/rotation.go`, `internal/core/smt.go`):** Every key rotation in `__identity__` is dual-signed by outgoing and incoming keys, verified from genesis (including on `SponsoredSignerPubHex` for sponsored receipts), with compact 256-level Sparse Merkle non-revocation proofs anchored in `ComputeBatchMetaHashV3`.
- **Append-Only Retraction & Trace Compaction:** `Forget` shreds local plaintext, FTS5 entries, and `keyed_meta` envelopes while preserving anchored `Ciphertext` bytes so `VerifyShardChain` stays valid forever. `CompactTraces` prunes bulky Zstd side-payloads in `trace_payloads` after age/size budgets while keeping every 32-byte `0x02` `CanonicalTransition` leaf and Merkle proof intact.
- **Verification Gates:**
  ```sh
  go build -o nektar ./cmd/nektar
  go vet ./...
  go test -race ./...
  golangci-lint run ./...
  ```
