# Nektar Multi-Repo Cryptographic Surface & Calibration

Load this reference when running `crypto-audit` on `nektar` + `../nektar-core` + `../nektar-memory`.
It maps every **active** cryptographic package, covenant, and project-specific
invariant so audits target real trust boundaries instead of deleted/pre-split paths.

---

## 1. Cryptographic Surface Map

### A. Live Rúnar BSV Covenants (`nektar/contracts/src/*.runar.go` + `../nektar-core/contracts/artifacts/*.json`)

| File | Cryptographic Role | Primary Rules to Walk |
| --- | --- | --- |
| `nektar/contracts/src/NektarAnchor.runar.go` | Stateful anchor covenant (`Append`, `Rotate`, `WitnessSettle`) | `script/unpinned-cospend`, `hash/missing-domain-tag` (`TagRprime`), `script/length-prefix-overflow` |
| `nektar/contracts/src/NektarRelayBounty.runar.go` | Relay bounty settlement covenant | `script/unpinned-cospend`, `script/locktime-sequence-bypass`, `script/unbounded-fee-or-underflow`, auth checks |

*(Removed off-thesis/retired covenants — do not expect on disk: `DisclosureSale.runar.go`, `NektarAgentVault.runar.go`, `ClaimVerdict.runar.go`, `NektarGrothClaim.runar.go`, `NektarCheckpointBond.runar.go`, `contracts/sale.go`, `internal/zk/`.)*

### B. Pure-Go Cryptographic Packages (`../nektar-core/*` and `nektar/internal/*`)

| File | Cryptographic Role | Primary Rules to Walk |
| --- | --- | --- |
| `nektar-core/core/hash.go` | `SHA256`, `DSHA256`, `Hash160`, domain tags (`TagLeaf`, `TagRPrime`, `TagAnchorTag`, etc.), `EqualBytes`, `ChainRp` | `hash/missing-domain-tag`, `TagRPrime` vs `TagAnchorTag` consistency, `ct/variable-time-secret-cmp` (verify `EqualBytes` is never used on secrets) |
| `nektar-core/core/merkle.go` | Odd-self-pairing double-SHA-256 Merkle tree (`BuildTree`, `ComputeMerkleProof`, `ReconstructRoot`, `VerifyProof`) | `hash/merkle-second-preimage` (CVE-2012-2459 odd-leaf duplication, height/size enforcement) |
| `nektar-core/core/schema.go` | Fragment & Provenance binary framing (`Field`, `ProvenanceDigest`, `ComputeHDP`, `ComputeLeaf`) | `hash/unframed-concat`, integer overflow in `takeField` (`uint32` -> `int` on 32-bit/signed wrap) |
| `nektar-core/core/canonical.go` | `CanonicalJSON`, `HashOf` | `hash/non-canonical-json` (HTML escaping, float/number canonicality vs RFC 8785) |
| `nektar-core/lattice/{ggm_epoch,keyring,keyring_manifest,lattice}.go` | **`SchemeV4GGM` (`clka-ggm-brc369-v4`)** GGM binary-HKDF epoch keys (`SealFragmentGGM`, `OpenWithKeyRing`, `AllowOwnerVaultInternal`, `ExpiresAt`; legacy `SchemeV3` decode) | `crypto/epoch-secrecy-gap`, `key/unzeroed-secret`, epoch/domain/zone scoping, keyless `KeyRing` isolation |
| `nektar-core/bstack/{bbox_native,bbox_relay_bounty}.go` | E2E Bbox sealing & relay bounty envelopes | `crypto/adhoc-kdf`, `crypto/aad-ambiguity`, `key/missing-point-validation`, `key/unzeroed-secret` |
| `nektar-core/bstack/{vault,vault_borg,bsecret_vault,borg_epoch_guard}.go` | BRC-369 `bcommon/keyed` segment sealing + `BorgGroup` epoch keys & revocation | `crypto/epoch-secrecy-gap` (forward secrecy on revoke, backward access on `AddMember`, key-at-rest wrapping), `crypto/nonce-reuse-or-short-salt` |
| `nektar-core/bstack/{wire,wire_cbor}.go` | Canonical CBOR `nkt1` records + `SignArtifact`/`VerifyArtifact` (ECDSA secp256k1 DER) | `sig/cross-type-replay`, `sig/malleable-der-or-high-s` |
| `nektar-core/bstack/{chirp,module}.go` | BRC-167 CHIRP content-addressed packs & 16-lane overlay validation | `hash/missing-domain-tag`, integrity verification before storage/serve |
| `nektar-core/p2pgasp/{brc103_transport,gasp_peer,mesh}.go` | BRC-103 peer auth & `EpochKey` Proof-of-Possession | `sig/cross-type-replay`, peer auth bypass, unauthenticated epoch key substitution |
| `nektar-core/contracts/{anchor,relay_bounty,rotation}.go` | Embedded Rúnar artifact loader, `EncodeAnchorLockingScript`/`DecodeNektarAnchor`, offline SPV `VerifyFragment` & `VerifyFragmentStructural` | Artifact parity, `VerifyFragmentStructural` never reachable on live networks, `TagRPrime` vs `TagAnchorTag` |
| `nektar-core/wallet/{identity,agent_identity,engine,desktop_bridge}.go` | Root key / WIF `identity.json`, BRC-43 key derivation, embedded vs client wallet custody | `key/plaintext-at-rest`, `key/unzeroed-secret`, Windows ACLs, loopback client boundary |
| `nektar/internal/reasoning/grounding.go` | `Receipt`, `ReceiptHash`, `ReceiptToken`, §16 `MakeDelegation`/`VerifyDelegations`, `AORGraph` hashes | `hash/unframed-concat`, `hash/delimiter-collision`, `sig/unsigned-commitment` |
| `nektar/internal/policy/{dag,dag_compile,conflict}.go` | Canonical `mangle-go` `PolicyDAG` compilation, monotonicity & forbid-omission checks | `hash/delimiter-collision`, `sig/unsigned-commitment`, base `Public`-zone prohibition isolation |
| `nektar/internal/verifycore/{adjudication_verify,audit_bundle_verify,lawbook_zip_verify,probity_verify}.go` | Offline & `verifycore.wasm` verifier (`PROVEN` non-empty canonical derivation equality, `.zip` replay) | `sig/unsigned-commitment`, empty-list bypass (`len(Derivations) == 0`), WASM/native differential parity |
| `nektar/internal/verdictstore/{store,store_brc105,pool_quarantine}.go` | `BRC-105` HTTP 402 Live Oracle checkout token binding & 3-Payer Anti-Poisoning Community Pool | Payment-to-query/checkout replay binding, pool quarantine overwrite guards |
| `nektar/internal/server/{auth_tokens,http_auth,http_auth_brc105,oauth,http_security_trust,security_helpers}.go` | Auto-generated HTTP/operator tokens, OAuth 2.1 + PKCE S256, CSRF, `withAuth`, BRC-105 paywall | `key/unchecked-rng`, `ct/variable-time-secret-cmp`, missing `withAuth` on sync/wallet/key endpoints, empty `Principal{}` privilege escalation |

---

## 2. Nektar-Specific Calibration Rules

1. **Honesty Rule**: Never treat `TruthNote` or declared `ModelIdentity` as
   broken cryptography — Nektar explicitly documents that proofs establish
   *recorded + unaltered + derivable* (not truth of content or zkML). Flag a
   defect ONLY if a code path omits `TruthNote`, fakes a receipt footer, or
   misrepresents a declared field as cryptographically proven.
2. **Zero-CGO Constraint**: Every recommended Go library MUST build with
   `CGO_ENABLED=0`. Reject suggestions requiring CGO/OpenSSL/libsecp256k1 C
   bindings unless explicitly requested.
3. **Wire & On-Chain Compatibility Classification**: Tag every suggested fix as:
   - `[drop-in]` — no wire/on-chain format change (e.g., checking `rand.Read`
     errors, adding `subtle.ConstantTimeCompare`, zeroing buffers, adding input
     validation or `VerifyFragmentStructural` guards).
   - `[wire-v2]` — requires bumping envelope/protocol version (e.g., migrating
     `BboxSealedBody` from `v: 1` raw-SHA256 KDF to `v: 2` `crypto/hkdf`, or
     framing `MakeDelegation` under `nektar:delegation:v2`).
   - `[covenant-redeploy]` — requires recompiling Rúnar `.runar.go` (`cd contracts && CGO_ENABLED=0 go run ./cmd/compile -prototypes`) ->
     `contracts/artifacts/*.json` -> `internal/contracts/artifacts/*.json` and
     keeping backward-compatible decoders for existing on-chain UTXOs.
4. **SPV Boundary Split**: Do not duplicate `spv-strict` (header PoW, BEEF
   ancestry, funding-tree stock, block waits). Cross-reference `spv-strict` if
   an SPV header-trust bug is observed en route; keep `crypto-audit` focused on
   cryptographic soundness, ZK proofs, encryption, framing, keys, and Script
   arithmetic.
