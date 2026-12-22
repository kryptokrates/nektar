# nektar architecture (Rule-Gated Agent Brain, Immune System & BSV Exchange — `arXiv:2506.13246v1` + Mangle + LightBSV)

> **Product North Star:** See [`specs/00-product-thesis.md`](specs/00-product-thesis.md) for the unified thesis (**Shared Brain & Immune System** across Hermes, OpenClaw, Claude Code, Cursor, Codex, and Obsidian + poison-proof BSV Brain-Pack & Live Oracle exchange) and plain-English Access Zones (**`Public`** `0`, **`Working Memory`** `25`, **`Locked Vault`** `80`).

Nektar is a pure-Go (`go 1.27`, `CGO_ENABLED=0`, single static binary `cmd/nektar` with zero external sidecars) deterministic, proof-carrying Datalog Merkle Automaton achieving **100% non-ZK coverage of [`arXiv:2506.13246v1`](https://arxiv.org/html/2506.13246v1)** (§§1–12, §§14–20, Appendices A–E; intentionally excluding §13 ZK-SNARKs) in full combination with **Google Mangle (`codeberg.org/TauCeti/mangle-go`)** and the pure-Go **LightBSV** stack. Cryptographic selective-disclosure boundaries are documented in [PROOFS.md](PROOFS.md).

## 1. Formal `arXiv:2506.13246v1`, Google Mangle & LightBSV Mapping

| Paper Section / Primitive | Pure-Go Implementation |
|---|---|
| **§3 Merkle Automaton (`q_{i-1}, σ_i, Π_i → q_i`)** | Unified v2 `AdjudicationTransition` (`nektar-core/core/adjudication_transition.go`, `0x02` Merkle leaf, persisted in SQLite `adjudication_transitions`) committing `(PreStateRoot, InputDigest, ABoxRoot, RulesRoot, PolicyRoot, ClearanceRoot, RevocationSMTRoot, DerivedTier, Verdict, DerivationDigest, OutputDigest, PostStateRoot)` into `BatchAnchorMeta.HeadStepStateQ → NektarAnchor.StateHash`, plus real SpendGuard-checked L1 Rúnar `NektarAutomaton` broadcasts (`Deploy`, `Step`, `Halt`). |
| **§§6–7 Two-Party ECDH + GGM Privilege Lattice & Domain DAG** | `nektar-core/lattice` (`ggm_epoch.go`, `keyring.go`, `clearance_transport.go`): depth-64 GGM binary-HKDF interval trees rooted per `(shard, tier)` and `(shard, domain)` + GGM-sealed `BuildManifestGGM` Domain Dominance DAG edge tokens, LightBSV `bbox` (`box\x01`) / `bsecret` (`ses\x01`) KeyRing vaulting, `borg` revocation-triggered epoch rotation, and honest `MaxDisclosedTier` (`PARTIALLY_REDACTED_ATTESTATION` + `SealedDerivations` keyless **Locked Vault** replay). |
| **§§8–9 Append-Only AORG DAG, Prefix-Slice Proofs & Integer-Only Mangle** | `nektar-core/memrepo` + `nektar-core/core/abox_prefix_slice.go` + `internal/reasoning/proof_transform.go`: `Refines`/`Supersedes`/`Contradicts` AORG delta commits, hashed zero-leakage $O(k + \log M)$ `ABoxPrefixSliceProof` (`EntityMapRootHex`) proving completeness for `\|> do fn:group_by(...)` aggregations and `!IDB` negations without leaking sibling entities, and static ban of IEEE-754 floats (`:float:*`, `fn:float:*`) and `fn:time:now`. |
| **§§10–12, 17, 19 Delegation, Deontic SLAs, Header Time, `InstanceDAG` & Rotation** | BRC-93 attenuated capability chains (`VerifyDelegationChain`), SPV 80-byte PoW `HeaderTimeUnix * 1000` (`consensus_clock_ms/1` with `MedianTimePast` floor), bi-temporal `ValidFromMS`/`ValidToMS` + `sla_obligation/4` rules, standalone offline `VerifyInstanceDAGBundle` (CLI + server + WASM), and transition-pinned `RevocationSMTRoot` snapshots distinguishing routine rotation from compromise. |
| **§14 Always-On `PolicyDAG` v2 & Offline `azr\x01` Authz** | `internal/policy`: enforced on `AssertFact`, `CommitRules`, and `Adjudicate` (+ per-citation `"read"` gates), with complete `forbid`-stratum `PolicyDAGProof`s, zero-wallet BRC-43 `VerifyDecisionReceipt` (`azr\x01`) in `verifycore.wasm`, and `NEKTAR_ACCESS_LOG=1` `__access__` audit vertices. |
| **§18 Closed-Grammar Output Compiler & `OutputDAG`** | `internal/render`: hash-committed polarity/deontic-preserving templates, closed finite discourse-connector/heading grammar for `slot_compiled` transition glue, and 5-property topological `OutputDAG` (`VerifyOutputDAG` + terminal ECDSA $\sigma_i$). |
| **LightBSV Native Settlement, Identity & Replication** | Optional creator `BRC-105` AtomicBEEF pay-per-verdict headers & 3-payer anti-poisoning Community Pools (legacy L1 `DisclosureSale` commercial `.zip` selling is retired), strictly offline `bfinger` (`bf\x01` + `bfr\x01`) handle SPV proofs in `verifycore.wasm` (`net/http` & `bdns` statically banned in `verifycore`), and `blogs` / `bstore` / `beefcat` / `ls_nektar` (`lawbook_release`, `adjudication_head`) / BRC-223 `fabric` replication. |
| **Honest Scope (Selective Disclosure vs. §13 ZK)** | Nektar uses **cryptographic selective disclosure** (committed atoms + Merkle inclusion, adjacent-leaf non-membership, and hashed prefix-slice paths), **not** ZK-SNARKs (`gnark` is excluded and prohibited by `arch_test.go`). |

## 2. Layered Pure-Go Architecture (`arch_test.go`)

Nektar enforces strict directed package layering and Immune System purity via CI fitness tests (`TestArchLayerBoundaries`, `TestArchKeyCustodyBoundary`, `TestArchForbiddenImportsAndSymbols`, `TestArchFrozenOffThesisSurface` in [arch_test.go](../arch_test.go)):

```mermaid
flowchart TB
  subgraph L5["Layer 5 — Headless Glass Wall Transport (internal/server, cmd/nektar, cmd/verifywasm)"]
    SRV["5-Tool Judge MCP (stdio + /mcp) · Headless JSON REST API · Single-Engine verifycore.wasm"]
  end
  subgraph L4["Layer 4 — Lean Formal Store (internal/verdictstore)"]
    VST["Optional Creator Live Oracle (BRC-105 HTTP 402) · 3-Payer Community Pool · HMAC Checkout (legacy DisclosureSale retired)"]
  end
  subgraph L3["Layer 3 — Immune System Domain & Extracted Subdomains (internal/judge, internal/automaton, internal/vault, internal/offers)"]
    MEM["LawBook (AssertFact/CommitRules/CommitPolicy) · Precompiled Keyless Adjudicate · L1 Automaton · 2-of-2 Spend Vault · Hub Offers"]
  end
  subgraph L2["Layer 2 — Chain Port, Git Law Book DAG, Discovery & Hub (nektar-core/{chain,memrepo,backup,discovery,hub})"]
    CHN["ChainPort · Dual-Witness PoW Headers · Git Commit/Tree/Blob DAG · Sponsored Notarization Hub · NKTBAK02"]
  end
  subgraph L1["Layer 1 — Pure Formal Core, Covenants & Wallet (internal/{reasoning,policy,render,spendpolicy,capmanifest}, nektar-core/{lattice,contracts,wallet,bstack,fabric})"]
    COV["Rúnar Covenants (NektarAnchor, NektarRelayBounty; frozen NektarAutomaton; legacy DisclosureSale) · BRC-100 Wallet"]
    GOV["Canonical Precompiled mangle-go · PolicyDAG v2 · CLKA v3 GGM KeyRing · Zero-Reflect Output Compiler (Zero net/http)"]
  end
  subgraph L0["Layer 0 — Foundational Primitives & Offline Verifier (nektar-core/{core,store,eventbus}, internal/verifycore)"]
    FND["DSHA256 · CanonicalAssertion · Per-Tier ABoxIndex · AdjudicationTransition · Single-Engine verifycore · SQLite WAL"]
  end

  SRV --> VST --> MEM --> CHN --> COV & GOV --> FND
```

## 3. Write Path: `AssertFact` / `CommitRules` / `CommitPolicy` (Zero TOCTOU)

```mermaid
sequenceDiagram
  autonumber
  participant C as Operator / Agent (Outside Glass Wall)
  participant M as judge.Service (Shard Mutex + RunRepoTx)
  participant G as mangle-go + Monotonicity + Schema Gate
  participant S as store.DB (SQLite WAL) + memrepo Git DAG
  participant B as BSV Network (NektarAnchor or 0-Sat Hub)
  C->>M: AssertFact(atoms / CanonicalAssertions) or CommitRules / CommitPolicy
  M->>G: Reject prose/variables · Check predicate_schema/3 · analysis.Stratify · L0 prohibition monotonicity
  M->>G: Overlay active ABox + Precompiled Rules · CheckPrecompiledABoxConsistency (abort tx on conflict)
  M->>M: Sign Provenance · Seal under CLKA v3 GGM Epoch/Tier/Domain key
  M->>S: Atomic BEGIN IMMEDIATE RepoTx: append leaf + update per-tier ABoxIndexRoot & TieredRulesDAG
  M->>B: 20s Batch Flusher or explicit Anchor: NektarAnchor UTXO OR BRC-104 POST /v1/notarize/root (32-byte root)
```

## 4. Adjudication & Offline Verification Path (`PROVEN` / `DENIED` / `UNPROVABLE`)

```mermaid
sequenceDiagram
  autonumber
  participant R as Caller + Signed CLKA v3 KeyRing
  participant M as judge.Service.Adjudicate
  participant K as lattice.KeyRingSession (Zero Master Key)
  participant E as Canonical Precompiled mangle-go + PolicyDAG v2
  participant O as internal/render (Output Compiler)
  participant V as verifycore / verifycore.wasm (Same mangle-go)
  R->>M: Adjudicate(shard, queryAtom, atAnchor, KeyRing, optional PresentationPlan)
  M->>K: Decrypt ONLY ground atoms & rules unlockable by KeyRing (L0..allowedTiers, Min..MaxEpoch)
  M->>E: Inject consensus_time/2 · Evaluate prohibition query & target query · EntailsManyWithProof
  M->>M: Build per-tier ABoxIndex non-membership proofs + RuleInclusionProofs + PolicyDAGProof
  M->>M: Commit signed AdjudicationTransition (q_{i-1} -> q_i) & mint nektarr1.* + .receipt.json
  M->>O: Compile PresentationPlan via zero-reflect templates + transition guard (or deterministic fallback)
  M-->>R: PROVEN / DENIED / UNPROVABLE + CompiledOutput + .receipt.json
  R->>V: Offline verify .receipt.json or full signed nektar-lawbook-archive/v2 .zip (roots, signature, monotonicity & consistency; zero SQLite)
```

## 5. Rúnar Covenant State Machines (`contracts/src/*.runar.go`)

- **`NektarAnchor` (Singleton Law Book Head UTXO):** Enforces `n + 1` sequence monotonicity, Metanet `R'`, `StateHash` ($Q_n$ bound to latest `AdjudicationTransition.PostStateRoot`), and `MmrRoot` across `Append` and `Rotate`.
- **`NektarAutomaton` (On-Chain Merkle DFA, Paper §3):** Enforces deterministic transitions `(fromQ, eventHash, toQ) ∈ δ` via depth-8 double-SHA-256 Merkle inclusion proofs against `deltaRoot` and terminal halting `q ∈ F` against `finalRoot`. Fed cleanly by signed Nektar verdicts via `internal/automaton` and `internal/judge/automaton_adapter.go`.
- **`DisclosureSale` *(legacy/retired)* & `NektarRelayBounty`:** Hash-preimage fair exchange (`DisclosureSale` retained only for reference after commercial `.zip` selling was retired in favor of Live Pay-Per-Answer `BRC-105` Oracles), and multi-hop LightBSV Hub relay bounties.

## 6. Verification Gates

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
golangci-lint run --new-from-rev=origin/master ./...
```
