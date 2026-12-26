# Nektar Technical Architecture

> **Start at 30,000 Feet:** Read [`specs/00-product-thesis.md`](specs/00-product-thesis.md) for the product North Star and canonical glossary, [`specs/01-system-blueprint.md`](specs/01-system-blueprint.md) for the one-page system & domain state model, and behavioral specs [`02`–`05`](specs/01-system-blueprint.md#5-repository--spec-routing-table) for subsystem contracts. Formal cryptographic proof semantics and the academic paper mapping live in [`PROOFS.md`](PROOFS.md).

Nektar is a pure-Go (`go 1.27`, `CGO_ENABLED=0`) local **Immutable Memory & Policy Graph Rules** runtime uniting two loopback daemons — **`nektar`** (`127.0.0.1:18420`, deterministic Google Mangle Policy Graph Rules & offline `verifycore`) and **`nektar-memory`** (`127.0.0.1:18422`, encrypted `Memory Fragments`, `<2 ms` Contextual Drift checks, **Vault** Access Level isolation, **Secret Doors**, and client hooks) — over a shared pure-Go verifiable substrate (**`nektar-core`**).

## 1. Layered Pure-Go Package Architecture (`arch_test.go`)

`nektar` enforces strict directed package layering, file/package size ratchets, and offline-verifier purity via CI fitness tests (`TestArchLayerBoundaries`, `TestArchAllowedDependencies`, `TestArchKeyCustodyBoundary`, `TestArchForbiddenImportsAndSymbols`, `TestArchVerifyCoreImportGraphFrozen`, `TestArchNoOffThesisPackagesReintroduced` in [arch_test.go](../arch_test.go)):

```mermaid
flowchart TB
  subgraph L5["Layer 5 — Transport & CLI Surfaces (internal/server, internal/cli, cmd/nektar)"]
    SRV["Unified 9-Tool MCP Bridge · Loopback JSON REST API · Boiled-Down CLI & Control Panel Launcher"]
  end
  subgraph L4["Layer 4 — Metered Oracle Middleware (internal/verdictstore)"]
    VST["Optional Creator Live Oracle (BRC-105 HTTP 402) · Validate-Before-Charge · Durable txid->QueryHash Anti-Replay"]
  end
  subgraph L3["Layer 3 — Rules Service & Reproducible Evals (internal/judge, internal/evalsuite)"]
    MEM["Facts/Rules/Policy Commits · Keyless Scoped Adjudicate · IssuerSeq Transparency · E2EE Device Sync"]
  end
  subgraph L2["Layer 2 — Pure Offline Verifier & Offer Store (internal/verifycore, internal/offers)"]
    VER["Single-Engine verifycore (JSON Rules, .receipt.json, InstanceDAG, Zero SQLite/HTTP) · Hub Offer & Fraud-Proof Breakers"]
  end
  subgraph L1["Layer 1 — Pure Formal Core (internal/{reasoning,policy,render,ilangpack,glasswall})"]
    GOV["Canonical mangle-go · Base-Zone Monotonicity · PolicyDAG v2 · Closed-Grammar Output Compiler (Zero net/http)"]
  end
  subgraph L0["Layer 0 — Leaf Primitives & Shared Substrate (internal/{shellcanon,ipcutil,promscrape}, nektar-core/*)"]
    FND["AST Shell Canonicalizer · SQLite WAL · Git-DAG Fragments · CLKA GGM KeyRing · SpendGuard · Rúnar Covenants"]
  end

  SRV --> VST --> MEM --> VER --> GOV --> FND
```

## 2. Rules Write Path (`AssertFact` / `CommitRules` / `CommitPolicy` — Zero TOCTOU)

```mermaid
sequenceDiagram
  autonumber
  participant C as Operator / Agent (Outside Trust Boundary)
  participant M as judge.Service (Space Mutex + RunRepoTx)
  participant G as mangle-go + Monotonicity + Schema Gate
  participant S as store.DB (SQLite WAL) + memrepo Git-DAG
  participant B as Public Hub (0-Sat Clock Anchoring) or BSV Anchor
  C->>M: AssertFact / CommitRules / CommitPolicy
  M->>G: Reject prose, floats & wall-clock calls · Stratify · Enforce Public-level prohibition monotonicity
  M->>G: Overlay active facts + precompiled rules · Abort transaction on contradiction
  M->>M: Sign Provenance · Seal under GGM (AccessLevel, Domain, Epoch) keys
  M->>S: Atomic BEGIN IMMEDIATE RepoTx: append leaf + update per-level ABoxIndexRoot & TieredRulesDAG
  M->>B: 20s lock-split batch flusher (after 5m undo grace): 32-byte Memory Anchor or NektarAnchor UTXO
```

## 3. Adjudication & Offline Verification Path (`PROVEN` / `DENIED` / `UNPROVABLE`)

```mermaid
sequenceDiagram
  autonumber
  participant R as Caller + Optional Scoped Clearance KeyRing
  participant M as judge.Service.Adjudicate
  participant K as lattice.KeyRing Session (Zero Master Key)
  participant E as Canonical mangle-go + PolicyDAG v2
  participant O as internal/render (Closed-Grammar Output Compiler)
  participant V as internal/verifycore (Zero SQLite / Zero HTTP)
  R->>M: Adjudicate(space, queryAtom, atAnchor, KeyRing)
  M->>K: Decrypt ONLY ground facts & rules covered by KeyRing (allowed Access Levels/domains, Min..MaxEpoch)
  M->>E: Evaluate base Public prohibition query & target query · EntailsManyWithProof
  M->>M: Build Merkle inclusion / non-membership / prefix-slice proofs + PolicyDAGProof
  M->>M: Stamp monotonic IssuerSeq + IssuerLogRoot · Sign AdjudicationTransition & mint nektarr1.* + .receipt.json
  M->>O: Compile optional PresentationPlan via hash-committed templates
  M-->>R: PROVEN / DENIED / UNPROVABLE + TruthNote + .receipt.json
  R->>V: Offline verify .receipt.json or signed nektar-lawbook/json snapshot (roots, sigs, revocation, monotonicity & consistency)
```

## 4. Rúnar Bitcoin Script Covenants (`contracts/src/*.runar.go`)

- **`NektarAnchor` (Singleton Head UTXO):** Enforces `n + 1` sequence monotonicity, Metanet `R'`, `StateHash` (binding `HeadStepStateQ`, `AdjudicationPostStateRoot`, and `SupersededSMTRoot`), and `MmrRoot` across `Append` and `Rotate`.
- **`NektarRelayBounty`:** Multi-hop LightBSV Hub relay bounties *(retired off-thesis `NektarAutomaton` and static `.zip` `DisclosureSale` covenants were permanently removed)*.

## 5. Build & Purity Verification Gates

```sh
CGO_ENABLED=0 go build -o nektar ./cmd/nektar
go vet ./...
go test -race ./...
go test -v -run "TestArch|TestNoLegacyTerminologyDrift" .
golangci-lint run --new-from-rev=origin/master ./...
```
