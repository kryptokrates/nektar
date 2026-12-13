# nektar v0.4 architecture ("Robot Judge")

Nektar v0.4 is a pure-Go (`go 1.27`, `CGO_ENABLED=0`, single static binary `cmd/nektar` with zero external sidecars) deterministic, proof-carrying Datalog Merkle Automaton grounded in [`arXiv:2506.13246`](https://arxiv.org/abs/2506.13246) and the pure-Go **LightBSV** stack. Cryptographic selective-disclosure boundaries (and intentional omission of ZK-SNARKs) are documented in [PROOFS.md](PROOFS.md).

## 1. Formal `arXiv:2506.13246` & LightBSV Mapping

| Paper Section / Primitive | Pure-Go v0.4 Implementation |
|---|---|
| **§3 Merkle Automaton (`q_{i-1}, σ_i, Π_i → q_i`)** | Unified v2 `AdjudicationTransition` (`internal/core/adjudication_transition.go`, `0x02` Merkle leaf) committing `(PreStateRoot, InputDigest, ABoxRoot, RulesRoot, PolicyRoot, ClearanceRoot, Verdict, DerivationDigest, OutputDigest, PostStateRoot)` into `NektarAnchor.StateHash`, plus decoupled L1 Rúnar `NektarAutomaton` covenant adapter (`internal/memory/automaton_adapter.go`). |
| **§§6–7 Two-Party ECDH + GGM Privilege Lattice (`clka-brc369-v3`)** | `internal/lattice` (`ggm_epoch.go`, `keyring.go`): depth-64 GGM binary-HKDF interval trees rooted per `(shard, tier)` and `(shard, domain)` cryptographically bounding `[MinEpoch, MaxEpoch]` with $O(\log(\Delta E))$ seeds. `EvaluateLawBookWithKeyRing` holds **zero** master-key/wallet reference. |
| **§8 Append-Only DAG & Non-Destructive Revisions** | `internal/memrepo` + `internal/reasoning/schema_revision.go`: Git-compatible `CommitObject`/`TreeObject`/`BlobObject` DAG + built-in stratified monotonic epoch revision rules (`asserted_fact/3`, `retracted_key/2`, `active_fact/3`) backed by per-tier ordered big-endian Merkle `ABoxIndex` (`ABoxIndexRoot` + adjacent-leaf non-membership proofs). |
| **§§5, 9, 12, 15 Formal Logic & Consensus Time** | Single canonical Google Mangle engine (`codeberg.org/TauCeti/mangle-go`) compiled identically into CLI, server, and `verifycore.wasm`: `predicate_schema/3`, `analysis.Stratify`, L0 prohibition monotonicity, `:lt/:le/:gt/:ge` built-ins, `consensus_time/2` injection, and proof-emitting `EntailsWithProof`. |
| **§14 Merkle-Committed `PolicyDAG` v2** | `internal/policy`: Mangle deductive authorization rules committed in `__policies__` with complete `forbid`-stratum + `RuleCount` + `ContextAttrs` binding in `PolicyDAGProof`, multi-dimensional `DetectPolicyConflicts`, structural level-isolation checks, and LightBSV `bcommon/authz` (`azr\x01`). |
| **Output-as-a-Compiler (Glass Wall)** | `internal/render`: pure zero-reflect Go template compiler + strict no-new-claims / no-negation transition validator + deterministic fallback keeping untrusted external LLMs strictly outside the trust boundary. |
| **Zero-Wallet Composite Sponsored Notarization (`0x03`)** | `internal/hub` (`POST /v1/notarize/root`) + `internal/verifycore`: unfunded nodes authenticate via BRC-104 and send **only a 32-byte Merkle root**; the Hub batches `0x03` leaves into an on-chain BSV `NektarAnchor` batch and returns a 2-level composite SPV proof verifiable offline. |
| **Honest Scope (Selective Disclosure vs. ZK)** | Nektar uses **cryptographic selective disclosure** (committed atoms + Merkle inclusion & adjacent-leaf non-membership paths), **not** ZK-SNARKs (`gnark` is excluded and prohibited by `arch_test.go`). |

## 2. Layered Pure-Go Architecture (`arch_test.go`)

Nektar enforces strict directed package layering and Robot Judge purity via CI fitness tests (`TestArchLayerBoundaries`, `TestArchKeyCustodyBoundary`, `TestArchForbiddenImportsAndSymbols` in [arch_test.go](../arch_test.go)):

```mermaid
flowchart TB
  subgraph L5["Layer 5 — Glass Wall Transport & 4-Tab Console (internal/server, cmd/nektar, cmd/verifywasm)"]
    SRV["5-Tool Judge MCP (stdio + /mcp) · REST API · 4-Tab Svelte 5 Console · Single-Engine verifycore.wasm"]
  end
  subgraph L4["Layer 4 — Lean Formal Store (internal/verdictstore)"]
    VST["Signed Law Book .zip Catalog · DisclosureSale Fair Exchange · BRC-105 HTTP 402 · HMAC Enterprise Checkout"]
  end
  subgraph L3["Layer 3 — Robot Judge Domain, Discovery & Overlay Hub (internal/memory, internal/discovery, internal/hub)"]
    MEM["LawBook (AssertFact/CommitRules/CommitPolicy) · Keyless Adjudicate · Automaton Adapter · Sponsored Notarization Hub"]
  end
  subgraph L2["Layer 2 — Chain Port, Git Law Book DAG & Backup (internal/chain, internal/memrepo, internal/backup)"]
    CHN["ChainPort · Dual-Witness PoW Headers · Git Commit/Tree/Blob DAG · NKTBAK02"]
  end
  subgraph L1["Layer 1 — Pure Formal Core, Covenants & Wallet (reasoning, policy, lattice, render, contracts, wallet, bstack, fabric)"]
    COV["4 Rúnar Covenants (NektarAnchor, NektarAutomaton, NektarRelayBounty, DisclosureSale) · BRC-100 Wallet"]
    GOV["Canonical mangle-go · PolicyDAG v2 · CLKA v3 GGM KeyRing · Zero-Reflect Output Compiler (Zero net/http)"]
  end
  subgraph L0["Layer 0 — Foundational Primitives & Offline Verifier (internal/core, internal/verifycore, internal/store, internal/eventbus)"]
    FND["DSHA256 · CanonicalAssertion · Per-Tier ABoxIndex · AdjudicationTransition · Single-Engine verifycore · SQLite WAL"]
  end

  SRV --> VST --> MEM --> CHN --> COV & GOV --> FND
```

## 3. Write Path: `AssertFact` / `CommitRules` / `CommitPolicy` (Zero TOCTOU)

```mermaid
sequenceDiagram
  autonumber
  participant C as Operator / Agent (Outside Glass Wall)
  participant M as memory.Service (Shard Mutex + RunRepoTx)
  participant G as mangle-go + Monotonicity + Schema Gate
  participant S as store.DB (SQLite WAL) + memrepo Git DAG
  participant B as BSV Network (NektarAnchor or 0-Sat Hub)
  C->>M: AssertFact(atoms / CanonicalAssertions) or CommitRules / CommitPolicy
  M->>G: Reject prose/variables · Check predicate_schema/3 · analysis.Stratify · L0 prohibition monotonicity
  M->>G: Decrypt active ABox + Rules · CheckOntologyConsistency (abort tx on conflict)
  M->>M: Sign Provenance · Seal under CLKA v3 GGM Epoch/Tier/Domain key
  M->>S: Atomic BEGIN IMMEDIATE RepoTx: append leaf + update per-tier ABoxIndexRoot & TieredRulesDAG
  M->>B: 20s Batch Flusher or explicit Anchor: NektarAnchor UTXO OR BRC-104 POST /v1/notarize/root (32-byte root)
```

## 4. Adjudication & Offline Verification Path (`PROVEN` / `DENIED` / `UNPROVABLE`)

```mermaid
sequenceDiagram
  autonumber
  participant R as Caller + Signed CLKA v3 KeyRing
  participant M as memory.Service.Adjudicate
  participant K as lattice.OpenWithKeyRing (Zero Master Key)
  participant E as Canonical mangle-go + PolicyDAG v2
  participant O as internal/render (Output Compiler)
  participant V as verifycore / verifycore.wasm (Same mangle-go)
  R->>M: Adjudicate(shard, queryAtom, atAnchor, KeyRing, optional PresentationPlan)
  M->>K: Decrypt ONLY ground atoms & rules unlockable by KeyRing (L0..allowedTiers, Min..MaxEpoch)
  M->>E: Inject consensus_time/2 · Evaluate prohibition query & target query · EntailsWithProof
  M->>M: Build per-tier ABoxIndex non-membership proofs + RuleInclusionProofs + PolicyDAGProof
  M->>M: Commit signed AdjudicationTransition (q_{i-1} -> q_i) & mint nektarr1.* + .receipt.json
  M->>O: Compile PresentationPlan via zero-reflect templates + transition guard (or deterministic fallback)
  M-->>R: PROVEN / DENIED / UNPROVABLE + CompiledOutput + .receipt.json
  R->>V: Offline verify .receipt.json or full signed nektar-lawbook/v1 .zip (zero SQLite, zero daemon)
```

## 5. Rúnar Covenant State Machines (`contracts/src/*.runar.go`)

- **`NektarAnchor` (Singleton Law Book Head UTXO):** Enforces `n + 1` sequence monotonicity, Metanet `R'`, `StateHash` ($Q_n$ bound to latest `AdjudicationTransition.PostStateRoot`), and `MmrRoot` across `Append` and `Rotate`.
- **`NektarAutomaton` (On-Chain Merkle DFA, Paper §3):** Enforces deterministic transitions `(fromQ, eventHash, toQ) ∈ δ` via depth-8 double-SHA-256 Merkle inclusion proofs against `deltaRoot` and terminal halting `q ∈ F` against `finalRoot`. Fed cleanly by signed Robot Judge verdicts via `internal/memory/automaton_adapter.go`.
- **`DisclosureSale` & `NektarRelayBounty`:** Hash-preimage fair exchange (`SHA256(wrapped) == HWrapped`, timelocked `Refund`) powering `internal/verdictstore` signed Law Book sales, and multi-hop LightBSV Hub relay bounties.

## 6. Verification Gates

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
golangci-lint run --new-from-rev=origin/master ./...
```
