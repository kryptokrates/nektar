# Threat model (SEC-001)

Reviewed: **2026-12-18**. Scope: the pure-Go Nektar packages (`internal/*`, `nektar-core/*`, `cmd/nektar`, `contracts/src/*.runar.go`), headless MCP/HTTP interfaces, Formal Law Book & Paid Verdict Store (`internal/verdictstore`), 2-of-2 BRC-181 Spend Vaults (`internal/vault`, `internal/spendpolicy`), LightBSV Hubs, object storage, and BSV chain integrations. STRIDE per component; §5 adversaries from `arXiv:2506.13246` remain primary: malicious writers, provers, verifiers, network intermediaries, and key thieves.

This document describes implementation boundaries and residual risks. Test references identify relevant Go regression coverage, not an external audit. The [README](../README.md) describes the product; [PROOFS.md](PROOFS.md) describes proof semantics; [OPERATIONS.md](OPERATIONS.md) describes operating conditions.

## Security claim

**Portable knowledge and portable payment let providers compete. They do not make a provider honest.**

Nektar checks the evidence attached to an exchange: signatures, commitments, record provenance, inclusion against configured headers, and applicable payment conditions. These checks do not establish factual truth, useful inference, a complete market view, permanent storage, or the future availability of a counterparty.

A memory product is identified by its records and commitments. Different knowledge remains different knowledge. Accepting the same settlement asset neither standardizes service quality nor makes compute, storage, and verification interchangeable. The wider service economy is a market vision; its participants, acceptance terms, metering, privacy, and delivery guarantees require separate assessment.

### Assets and adversaries

| Asset                             | What an attacker may try to do                                                                                  |
| --------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| Signing, fee, and encryption keys | Impersonate the agent, spend its funds, decrypt its memory or recovery notes.                                   |
| Funds and reserved capital        | Induce unauthorized purchases, drain fees, duplicate funding, or strand a payment.                              |
| Memory, answers, and provenance   | Substitute bytes, forge attribution, poison knowledge, or present unsupported claims as verified facts.         |
| Policies and approval authority   | Broaden scope, approve an exception with agent credentials, or reset effective limits through state loss.       |
| Recovery state and delivery       | Hide an unfinished obligation, replay a message, lose a disclosure, or prevent a deadline action.               |
| Journal and stored evidence       | Omit, reorder, replace, or withhold records; present partial evidence as a complete account.                    |
| Privacy and availability          | Correlate identities and timing, leak questions, exhaust resources, or isolate a reader behind colluding hosts. |

A signed counterparty can still be malicious. Several keys need not mean several independent businesses. The operator's machine, runtime configuration, policy approvals, local storage, and dependency chain are trusted components; compromising them defeats assumptions that cryptography alone cannot restore.

## Trust boundaries

```mermaid
flowchart LR
  agent["Agent / LLM: untrusted instructions and content"] -->|"Scoped MCP / HTTP tools"| svc["Nektar runtime: local keys and state"]
  operator["Operator: trusted approval authority"] -->|"Policies and exceptions"| svc
  peers["Counterparties: untrusted claims and inputs"] <-->|"Signed records / encrypted messages"| hosts["Configured delivery hosts: availability and metadata exposure"]
  svc <-->|"Publish / retrieve / verify locally"| hosts
  svc -->|"Signed transactions"| chain["BSV consensus and payment scripts"]
  services["Header, transaction, broadcaster services"] -->|"Headers, bytes, status hints, proofs"| svc
  svc <-->|"Digest-bound evidence and packs"| storage["Object gateway: untrusted returned bytes"]
  verifier["Reader: own tracker and acceptance policy"] -->|"Check evidence"| services
  authority["Clearance authority: trusted by configuration"] -->|"Credentials bound to holder"| agent
```

The agent process is not an isolated custodian merely because its tools are scoped. An agent with shell access to the runtime's files or environment may reach keys or operator authority outside MCP. Deployment isolation is a separate requirement.

## STRIDE

| Component                   | Threat                                                                                                                                       | Mitigation                                                                                                                                                                                                                                                                        | Test                                                                                                               |
| --------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| Anchor chain                | **T**ampering: a forked or rewritten history                                                                                                 | head UTXO single-spend; Rúnar checks n+1, R' chaining, owner sig; readers must verify the presented chain against accepted anchors                                                                                                                                                | contract and anchor tests; decoder fuzzing                                                                         |
| Anchor chain                | **S**poofing: shard squatting via forged genesis                                                                                             | shard id = hash160(genesisOwner); expected shard pinned by the verifier                                                                                                                                                                                                           | `tm.test`, `zk-integration` (shard mismatch)                                                                       |
| Proof bundles               | **T**ampering: leaf, path, BEEF, tail                                                                                                        | full recomputation; leaf-count binding; tail must end at the proven anchor                                                                                                                                                                                                        | verify tests, fuzz (120 mutations)                                                                                 |
| Regtest broadcast           | **D**oS / ambiguity: TX_MISSING_PARENT, timeouts                                                                                             | identical re-broadcast with backoff; own-attempt adoption; fail-fast dry funding                                                                                                                                                                                                  | anchor retry tests                                                                                                 |
| Confirmations               | **T**ampering by BUMP mix-up                                                                                                                 | each tx keeps only its own BUMP (regression: a descendant's BUMP was assigned to ancestors)                                                                                                                                                                                       | `anchorchain.test` regression                                                                                      |
| Identity                    | **S**poofing: replayed or self-chosen challenge                                                                                              | nonces issued by the instance, 5-min TTL; binding must match the answering pubkey; separate challenge domain tag                                                                                                                                                                  | `internal/server/` BRC-104 auth tests                                                                              |
| Policy DAG (§14)            | **E**levation / policy bug / level leak                                                                                                      | Instance-level Mangle `PolicyDAG`; structural level-isolation verification (`ProvePolicyDAGLevelIsolation`); caller-supplied facts rejected; `VerifyPolicyDAGProof` checks Merkle rule inclusion against trusted `PolicyDAGRoot`                                                    | `internal/policy/dag_isolation_test.go`, `internal/judge/audit_bundle_test.go`                                     |
| Encryption (CLKA v3)        | **I**nfo disclosure: cross-tier compromise or pre-SPV oracle                                                                                 | Disjoint per-tier HKDF keys (`clka-brc369-v3`) + mandatory Verify-Before-Decrypt (`VerifyFragment` SPV before opening ciphertexts)                                  | `nektar-core/lattice/lattice_test.go`, `internal/judge/epistemic_v2_test.go`                                       |
| Encryption                  | **D**ata loss: dedup collision or broken anchored leaf on `Forget`                                                                           | `ComputeHDPV2` binds plaintext+provenance before sealing; `Forget` shreds `Data`/`KeyedMeta` while preserving anchored `Ciphertext` so `ComputeLeaf` stays valid    | `internal/judge/retraction_contradiction_test.go`                                                                  |
| Contradiction & Revision (§15) | **T**ampering / stale citation: citing contradicted or superseded records                                                                 | `HasUnresolvedContradiction` blocks contradicted citations; current-tip `VerifyReceipt` fails closed (`"red"`), `OnRevision` appends `receipt:withdrawal`           | `internal/judge/retraction_contradiction_test.go`                                                                  |
| HTTP / MCP API              | input abuse / unauthorized calls                                                                                                             | Bounded JSON body limits, bearer token & OAuth 2.1 gates, `judge` vs `strict-readonly` vs `operator` BRC-179 profiles, SSRF-safe HTTP clients (`core.SafeHTTPClientForNetwork`) | `internal/server/`, `arch_test.go`                                                                                 |
| Decoders                    | **D**oS / confusion by malformed input                                                                                                       | Canonical RFC 8949 CDE CBOR (`nkt1`), strict BIP-66 low-$S$ DER ECDSA, bounded Merkle/MMR/BEEF parsers                                                               | `nektar-core/core/`, `nektar-core/bstack/`                                                                         |
| Supply chain                | CGO / external sidecar bloat                                                                                                                 | Pure-Go `CGO_ENABLED=0` static binary, `go.sum` cryptographic checksums, zero Node/Rust/Docker runtime dependencies                                                  | `go mod verify`, `arch_test.go`                                                                                    |
| Secrets                     | leakage via repo                                                                                                                             | `.env`, `.state/` gitignored; RPC creds from env only                                                                                                                                                                                                                             | `git check-ignore`                                                                                                 |
| Repudiation                 | writer denies a record                                                                                                                       | signed provenance, signed inclusion promises, anchored receipts                                                                                                                                                                                                                   | audit bundle                                                                                                       |

## Market and service boundaries

### Agent authority and spending

The default agent tool profile restricts HTTP/MCP exposure. An approved automation policy constrains the runtime's domains, roles, purchase amount, fees, locked capital, unconfirmed exposure, and AI provider/egress choices. A seller can still poison a record or embed instructions designed to persuade a model to buy, disclose, or execute something outside the intended task. Purchased content must be treated as data, not authority.

Policy and exception approval belong to the operator CLI or the separately authenticated approval endpoint. The agent bearer is not approval authority. Revoking a policy stops new work; existing financial obligations continue to be monitored. Manual owner tools are recorded in the ledger but are not all bounded by automation caps. A scoped automation policy is not a global wallet spending guarantee.

HTTP authentication prefers **BRC-104 mutual secp256k1 authentication** (`POST /.well-known/auth` via `bstore/auth104`), authorizing the node's own BRC-100 identity key or pinned `NEKTAR_OPERATOR_PUBKEY` as operator and optional `NEKTAR_ALLOWED_AGENT_PUBKEYS` as agent-scoped callers with zero static shared secrets. For headless HTTP and MCP clients that cannot send BRC-104 headers, bearer tokens (`NEKTAR_API_TOKEN` / `NEKTAR_HTTP_TOKEN` and `NEKTAR_OPERATOR_TOKEN`) and OAuth 2.1 (`nkt_at_*`, strictly non-operator) are supported (zero browser cookies or HTML sessions). Authentication is enforced automatically in containers, on non-loopback binds, behind reverse proxies (non-loopback `NEKTAR_PUBLIC_URL` or `NEKTAR_TRUST_PROXY=1`), and on BSV mainnet even on loopback (`ShouldRequireAuth`); only dev/testnet/memory bare-metal loopback runs unauthenticated when no tokens or pubkeys are configured. Public discovery, pack, verification (`/v1/verify` is IP-rate-limited and concurrency-bounded), and status-callback routes have separate exposure; global request rate limits and deployment firewalling remain operator responsibilities for internet-exposed hosts.

The local ledger persists transaction intent and input leases before outcomes are known, and retries can reuse the same transaction bytes. Broadcaster status is reconciled; an ambiguous submission must not be treated as permission to create another payment. Rejection or unknown status can interrupt progress, and repeated refused refunds or unresolved state can require operator action.

### Offers, Live Oracles, and 3-Payer Community Pools

Offers and Live Pay-Per-Answer `BRC-105` Oracles bind the seller's identity, network, shard `RulesRoot`, and price cap (`MaxPriceSats`); `txid -> QueryHash` binding and buyer circuit breakers (`kvTrippedOfferProviders`) constrain replay and rulebook bait-and-switch. Commercial `.zip` file selling is intentionally omitted so specialist databases never leave the owner's machine. These checks authenticate the advertised exchange and selective-disclosure `nektarr1.*` proof, not a seller's real-world domain competence.

Community Markdown Pools quarantine submissions until at least 3 distinct BSV input-funding wallets settle SPV endorsements (blocking author self-tips and replayed `txid`s) and `Public`-zone prompt-injection/secret scans pass. Economic skin-in-the-game raises the cost of Sybil poisoning; it does not prove an endorsed note is factually true.

### Host discovery, publication, and network privacy

Current automation sends records and encrypted envelopes over HTTP(S) to configured hosts; signed identity records can advertise a counterparty's host list. Readers validate returned records locally. Resolving a signed identity record establishes control of the signing key and the record's checked history, not a real-world identity or the latest possible global state. Host URL filters constrain resolved destinations; redirects, DNS, TLS, and operator-supplied endpoints remain deployment and egress boundaries.

Publication acknowledgements are not consensus, possession proofs, or durable replication guarantees. In `submitAll`, `took` counts successful HTTP responses; `admitted` separately records advertised output admission. Automation currently rejects want/offer publication when a target host is missed. Even successful responses from every target do not guarantee later retrieval. Multiple hosts help only to the extent that they are independently available and serve useful evidence; there is no mandatory majority vote on record truth.

Envelope encryption protects message content from hosts without recipient keys. It does not hide all sender/recipient identifiers, timestamps, sizes, public domain tags, public questions, or connection patterns. Fixed endpoints, DNS, network intermediaries, and colluding hosts remain correlation and denial-of-service points. More hosts, outbound-only connections, or larger address space do not establish anonymity.

Broadcaster SSE supplies outbound status updates when configured; webhook handling remains another surface. Neither delivery mechanism makes a status string a mined proof. Callbacks use the configured callback token when present, and carried or fetched inclusion evidence is checked against the runtime's tracker before confirmation is delivered. Callback tokens in request URLs may be exposed to service/proxy logs. Reconnect cursors and events do not establish exactly-once business execution or uninterrupted delivery; reconciliation remains necessary.

### Buyer and seller recovery

Encrypted self-notes can reconstruct escrowed purchases and quoted sales after loss of the automation database. Buyer notes bind the signed want and offer to the observable escrow; seller notes restore the original sale identity. Foreign senders and invalid binding evidence are rejected. Held delivery envelopes avoid acknowledging a disclosure away before the purchase settles.

This is recovery of specific deal state, not recovery of the entire agent. It requires retained keys, underlying memory, available valid notes, and restoration of approved policy; seller execution may need re-enabling. Policies, budgets, earlier operations, and source memory are not rebuilt by these notes. Notes expire, at most after seven days, and hosts can withhold them. Database loss can destroy the accounting context needed to enforce previous limits; do not assume a recovered deal reconstructs the old aggregate budget. A failed recovery does not itself cancel an on-chain obligation.

### Journals and evidence storage

Deal journals contain numbered, linked batches of state transitions, causes, and evidence digests. A reader can recover a missing batch from a sibling host, report unresolved internal gaps, and recompute an interval commitment against verified anchor coverage. Publication and anchoring are asynchronous; pending events are not automatically covered by a mined checkpoint.

A consistent presented prefix does not prove that no later batches exist. A complete-looking recorded interval does not reveal suppressed real-world events, a withheld latest tail, or events the producer never logged. `complete` and `anchoredThrough` describe checked coverage, not truth or universal freshness. A compromised producer can suppress future logging, and journal metadata may expose activity even without private payloads.

Optional object storage records a reference containing a digest and checks fetched bytes against it. The expected digest must come from a trusted or verified reference; a digest supplied alongside attacker-chosen content proves no independent identity. A matching digest does not prove durable storage, independent replicas, a complete bucket listing, or availability. The size checks in `getVerified` include checks after download; they are not a streaming memory-usage guarantee against a malicious response.

Stored trade-evidence bundles are redacted. Verification reports checks that cannot be performed without withheld fields; unavailable checks must not be presented as passed. Redaction is not encryption and still exposes the remaining metadata. The storage integration does not supply provider possession challenges, automatic storage-market payouts, or service guarantees.

## Residual risks

- **Origin falsehood**: by design, out of scope for cryptography (labelled everywhere).
- **Embedded local fee key**: in default `embedded` custody (`nektar-core/wallet`), the operator root/fee key is online and stored in `wallet/identity.json` as a `0600` ACL-hardened WIF file (NOT encrypted at rest; secondary keys in `nektar.sqlite` are encrypted at rest via BRC-42). Host compromise exposes the local fee float.
  - Mitigations: a small float; per-tx, per-day and interval caps (`SpendGuard`) enforced before broadcast and fail-closed on unresolvable input values or a negative fee; `NEKTAR_WALLET=client` (BSV Desktop BRC-100 custody on `127.0.0.1:3321` with zero local spending keys); `NEKTAR_OPERATOR_PUBKEY` for cold policy signing & BRC-104 operator auth; encrypted backups (`nektar-core/backup`) that snapshot `spend-guard.json` + SQLite together.
  - Out of scope for embedded local mode: hardware HSM/KMS integration and OS keychain sealing of `identity.json`. Use `NEKTAR_WALLET=client` or small working floats on shared hosts.
- **Chain data and status providers**: transaction broadcasters, header services, and transaction/proof APIs can fail, censor, or present stale views. A 200/202 response or a status event is not mined confirmation.
  - Main/testnet runtime uses `WitnessedTracker` (`nektar-core/chain/witness.go`, `witness_spec.go`), which enforces fail-closed multi-witness PoW quorum (`>= 2` distinct-origin non-Native witnesses, default 2-of-3 across BSVA Arcade EU/US + WoC, strictly origin-disjoint from `chainSpec`/`settleSpec`, OR a co-located loopback BRC-135 `lane:` checked against network PoW floors), plus 80-byte PoW validation, 6-block prev-hash linkage, 11-block `MedianTimePast`, and active reorg detection. Regtest uses its configured node/tracker.
  - Multi-witness agreement raises the bar above a single lying source, but colluding witnesses, eclipsed networks, and finality policy (`SettleDepth`, default 6 on mainnet) remain part of the trust boundary.
- **Clearance authority honesty** is assumed (trust is by configuration).
- **Challenge TTL**: a nonce can be reused by the same caller within 5 minutes on the same instance.
- **Security-state persistence**: OAuth clients/tokens, payment claims, Spend Vault reservations, and Store order state persist in pure-Go SQLite (`nektar.sqlite` via `nektar-core/store/`) and survive restarts.
- **Ingest signatures** are enforced only when `requireSignedProvenance` is set or a `sourcePub` is supplied. Unsigned agent notes remain possible by configuration.
- **Finality** is a policy parameter (`finalityDepth`). Reads that matter should use `requireFinal`.
- **No external audit / pen test yet** (SEC-004/005): required before mainnet.
- **Key-compromise playbook** (SEC-008): rotate (on-chain) → revoke old key (SMT root anchored) → re-encrypt future writes under new seeds. Previously disclosed plaintext and records decryptable by a stolen seed cannot be made secret again by rotation. Deleting the operator's old seed does not delete an attacker's copy. Rotate and revoke to limit future exposure, preserve incident evidence, and assess every affected record and outstanding payment.
- **Rúnar Go compiler trust (`github.com/icellan/runar/packages/runar-go`)**: compiled Bitcoin Script covenants (`contracts/src/*.runar.go` → `../nektar-core/contracts/artifacts/*.json{,.gz}`) are only as correct as the pinned compiler version in `go.mod`. Mitigations: negatives are exercised against BSV Chronicle VM execution (`nektar-core/contracts/*_test.go`), and artifacts are rebuilt deterministically via `cd contracts && go run ./cmd/compile`. Any compiler upgrade requires re-running the full covenant suite before deploy.
- **Covenant residual limits**: `NektarAnchor` and `NektarRelayBounty` (plus frozen `NektarAutomaton`) prove UTXO succession, Merkle/state commitment, and relay settlement — never the real-world truth or usefulness of committed axioms. On-chain anchor roots and transaction metadata are publicly visible on BSV.
- **GOAL-v8 residuals**:
  - **Level floor covers only declared premises** — `premiseRefs` floor the new record's level at `max(cited)`, but the caller _asserts_ the citation set. A writer that derives from a level-5 record without citing it can still write level-0 — the floor enforces the lattice over the declared derivation graph, not knowledge itself (same fundamental limit as the paper's; taint tracking inside the model is out of scope).
  - **`__access__` leaks the access pattern when enabled** — the opt-in audit shard records who decrypted what when, in plaintext. Enable `NEKTAR_ACCESS_LOG` only where that tradeoff is acceptable; the flag is off by default. The log is for the honest operator's auditability — a writer with process access could suppress entries, so it is not a tamper-proof monitor.
  - **Rotation ledger completeness** — `verifyAnchoredRotationChain` proves the cert chain _as presented_ links genesis→latest; an operator withholding the newest cert makes `activePub` stale but never forged (a lower bound). Completeness needs the covenant to carry cert state, which the anchor layout doesn't (documented divergence).
  - **Delegation map is caller-asserted** — D1 binds `opts.delegations` into the signed receipt, but the caller chooses which delegations to declare. An omitted delegation is invisible to the signature; each declared entry is independently verified (`verifyReceiptDelegations`).
  - **Model binding is attestation, not execution** — `receipt.model` commits `{id, params, weightsHash}` but nothing proves those params ran; the LLM output remains non-deterministic (inherent).
  - **Signed-offer relayability stands** — an unexpired offer can still be forwarded to another buyer (harmless: they bind their own `depositorPkh`); `expiresAt` now bounds the window.

## Regression coverage for the current market surfaces

These files are evidence to inspect and rerun for relevant implementation changes. Their presence is not a security certification, proof of production deployment, or a claim that a regtest tracker establishes public-network consensus.

| Surface                                              | Relevant Go source and regression coverage                                                                  |
| ---------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Tool, BRC-104, OAuth 2.1, and loopback auth boundaries | `internal/server/http_auth.go`, `internal/server/tools_registry.go`, `internal/server/mcp.go` |
| Budget, `SpendGuard` & recovery                        | `nektar-core/core/spendguard.go`, `nektar-core/backup/` *(off-thesis spend vaults/policies removed)* |
| Live `BRC-105` Oracles & 3-Payer Anti-Poisoning Pools | `internal/verdictstore/{store_brc105,pool_quarantine}.go`, `internal/offers/`                               |
| Hub publication, `bdns`/`bfinger` discovery & replay | `nektar-core/discovery/`, `nektar-core/hub/`, `internal/offers/`                                            |
| `blogs` audit streams, MMR & `VerifyShardChain`      | `nektar-core/memengine/`, `nektar-core/bstack/`                                                             |
| CHIRP object integrity & non-destructive redaction   | `nektar-core/memengine/`, `nektar-core/memrepo/`                                                            |

For execution prerequisites and distinctions between `memory`, `testnet`, and `main`, use [OPERATIONS.md](OPERATIONS.md) and [PROOFS.md](PROOFS.md). The wider market vision does not extend any of these guarantees to an unrelated service merely because it accepts BSV.
