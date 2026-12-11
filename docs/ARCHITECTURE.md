# nektar architecture

Nektar v0.1 is a pure-Go (`go 1.27`, `CGO_ENABLED=0`, single static binary `cmd/nektar` with zero external sidecars) BSV-native implementation of Craig S. Wright's Merkle Automaton & ECDH-Keyed Immutable Agent Memory framework ([arXiv:2506.13246](https://arxiv.org/abs/2506.13246) — cryptographic proof boundaries documented in [PROOFS.md](PROOFS.md)).

## 1. Layered Pure-Go Architecture (`arch_test.go`)

Nektar enforces strict directed package layering via CI fitness tests (`TestArchLayerBoundaries`, `TestArchKeyCustodyBoundary`, `TestArchForbiddenImportsAndSymbols` in [arch_test.go](../arch_test.go)):

```mermaid
flowchart TB
  subgraph L5["Layer 5 — Transport & UI (internal/server, cmd/nektar)"]
    SRV["MCP (stdio + HTTP) · REST /v1/* · Embedded Svelte 5 UI"]
  end
  subgraph L4["Layer 4 — Opt-In Capsule Market, Markdown Sync & Ingest (internal/market, internal/mdsync, internal/ingest)"]
    MKT["Manual BRC-29 + BRC-369 Capsule Trades · Spend Policy + KILL Switch · .md Plan Sync & Only Me Siphoning · Local Ingest"]
  end
  subgraph L3["Layer 3 — Memory Domain, Discovery & Overlay Hub (internal/memory, internal/discovery, internal/hub)"]
    MEM["NektarMemory · Verify-Before-Decrypt · InstanceDAG · AuditBundle · Embedded LightBSV Hub"]
  end
  subgraph L2["Layer 2 — Chain Port, Git Memory Repos & Backup (internal/chain, internal/memrepo, internal/backup)"]
    CHN["ChainPort · Dual-Witness PoW Headers · Git Commit/Tree/Blob DAG · .nkt Capsules · NKTBAK02"]
  end
  subgraph L1["Layer 1 — Covenants, PolicyDAG, Reasoning, CLKA v3 & Wallet (internal/contracts, internal/policy, internal/reasoning, internal/lattice, internal/wallet, internal/bstack, internal/fabric)"]
    COV["4 Rúnar Covenants (NektarAnchor, NektarAutomaton, NektarRelayBounty, DisclosureSale)"]
    GOV["Mangle PolicyDAG · Stratified Google Mangle · CLKA v3 2-Party ECDH · BRC-100 Wallet"]
  end
  subgraph L0["Layer 0 — Foundational Leaves (internal/core, internal/store, internal/eventbus, internal/dock)"]
    FND["DSHA256 · Odd-Pair Merkle · MMR · 256-Bit Revocation SMT · Merkle Automaton · Pure-Go SQLite WAL + FTS5"]
  end

  SRV --> MKT --> MEM --> CHN --> COV & GOV --> FND
```

## 2. Write Path: `Remember` → CLKA v3 → `AnchorShard`

```mermaid
sequenceDiagram
  autonumber
  participant A as Agent / CLI
  participant M as memory.Service
  participant S as store.DB (SQLite WAL)
  participant C as NektarAnchor (Rúnar)
  participant B as BSV Network
  A->>M: Remember(shard, text/blob, level, refines, premiseRefs)
  M->>M: Floor level >= max(cited levels) · Authorize(PolicyDAG ∧ DeonticOntology)
  M->>M: Sign Provenance · hdp = ComputeHDPV2(d, p) · MPE selective root
  M->>M: Seal under CLKA v3 2-party ECDH key (clka-brc369-v3 + PolicyHash)
  M->>S: Atomic RepoTx: append fragment + Git CommitObject + TransitionRecord (prevQ -> nextQ)
  M->>M: AnchorShard: R = DSHA256-Merkle(leaves), RevocationSMTRoot
  M->>M: BatchMetaHash = ComputeBatchMetaHashV3(Tree, Policy, Ontology, StepQ, SMTRoot)
  M->>C: Spend prior head UTXO -> output 0 {n+1, R, R', StateHash=Q_n, MmrRoot}
  C->>B: Broadcast guarded by SpendGuard · persist AtomicBEEF + BUMP
```

## 3. Read & Grounding Path: Verify-Before-Decrypt + `PolicyDAG` + Contradiction Guard

```mermaid
sequenceDiagram
  autonumber
  participant R as Reader / Verifier
  participant M as memory.Service
  participant P as Mangle PolicyDAG
  participant V as contracts.VerifyFragment
  participant G as Google Mangle + Quote Gate
  R->>M: GroundedAnswer(claims, clearance)
  M->>M: Reject forgotten, superseded, or §15 ancestor-contradicted citations
  M->>P: Authorize(principal, "read", resource) via Merkle-committed PolicyDAG
  M->>V: VerifyFragment SPV (Leaf -> R_n -> NektarAnchor UTXO chain -> BUMP -> PoW headers)
  Note over M,V: Verify-Before-Decrypt: unanchored drafts or failed SPV never reach decryption
  M->>M: Open ciphertext via CLKA v3 TierKeys[l] · inject consensus_time/2 atoms (§12)
  M->>G: GroundWithProofs (strip ungrounded claims, check joint ontology consistency)
  M-->>R: Signed nektarr1.* receipt + TruthNote (exportable as standalone offline AuditBundle)
```

## 4. Rúnar Covenant State Machines (`contracts/src/*.runar.go`)

### 4.1 `NektarAnchor` (Singleton Shard Head UTXO)
- Enforces `n + 1` sequence monotonicity, Metanet `R' = SHA256(TagRPrime || prevR' || R || size)`, `StateHash` ($Q_n$), and `MmrRoot` across single-spend UTXO succession (`Append`) and ownership handover (`Rotate`), keeping `shardId = Hash160(genesisOwner)` immutable.
- Discrete authorship signatures $\sigma_n$ are extractable and verifiable offline via `contracts.ExtractAnchorAuthorship` (Paper Appendix D).

### 4.2 `NektarAutomaton` (On-Chain Merkle DFA, Paper §3)
- Enforces deterministic transitions `(fromQ, eventHash, toQ) ∈ δ` via depth-8 double-SHA-256 Merkle inclusion proofs against `deltaRoot` (up to 256 transitions) and terminal halting `q ∈ F` against `finalRoot` (`contracts/src/NektarAutomaton.runar.go`, `3,326 B` compiled Bitcoin Script).
- Off-chain formal language membership $\mathcal{L}(\mathcal{A}_{\text{Merkle}})$ is verified by `core.VerifyAutomatonAcceptedRun`.

### 4.3 `NektarRelayBounty` & `DisclosureSale` (Relay Incentives & Atomic Capsule Settlement)
- **`NektarRelayBounty`:** Trustless multi-hop LightBSV Hub relay bounty payout verified by deterministic destination delivery proof.
- **`DisclosureSale` (`Buy` + `Refund`):** Minimal buyer-funded hash-preimage covenant revealing `wrapped` with `SHA256(wrapped) == HWrapped` while paying `price` to `sellerPkh` and change to `depositorPkh` (`fee <= maxFee`), with timelocked `Refund` back to the buyer.

## 5. Identity Rotation, 256-Bit SMT Revocation & Non-Destructive Retraction

- **Dual-Signed Rotation Chains (`internal/contracts/rotation.go`):** Every key rotation $C_U^{(i)}$ in `__identity__` carries strict low-$S$ DER signatures from **both** $P_U^{(i-1)}$ and $P_U^{(i)}$ over `TagRotationCertV1`, verified from genesis via `VerifyRotationCertChain` and automatically revoking $P_U^{(i-1)}$.
- **256-Bit Sparse Merkle Revocation Tree (`internal/core/smt.go`):** Maps `SHA256("nektar:smt:key:v1:" || keyId)` across 256 levels with compact non-default sibling proofs (`VerifySMTProof`) for both inclusion (revoked) and non-inclusion (active), anchored in `NektarAnchor.StateHash` via `ComputeBatchMetaHashV3`.
- **Append-Only Retraction (`internal/memory/memory_forget.go`):** `Forget` shreds local plaintext, FTS5 entries, and `keyed_meta` key-wrapping envelopes while preserving anchored `Ciphertext` bytes (so `core.ComputeLeaf` and `VerifyShardChain` remain valid forever), rotating the shard's CLKA epoch, appending a signed tombstone `CommitObject` + `__revocations__` AORG vertex, and reconciling citing receipts via `OnRevision`.

## 6. LightBSV Overlay Sync & Build/Verification Pipeline

- **Zero-Gossip LightBSV Carriers (`internal/bstack`, `internal/hub`):** Market records use canonical RFC 8949 CBOR `nkt1` (`bcommon/record`), private deal messages use BRC-78 `bbox/boxrec` with `bbr\x01` receipts, capsules/packs stream over content-addressed `bstore` + BRC-167 `chirp` closures, and identities resolve via `bdns` + `bfinger` + BRC-180 `/manifest.json`.
- **Verification Gates:**
  ```sh
  go build -o nektar ./cmd/nektar
  go vet ./...
  go test -race ./...
  golangci-lint run ./...
  ```
