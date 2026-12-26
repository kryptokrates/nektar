# Nektar Frozen Pre-Audit Cryptographic Specification (`CRYPTO-SPEC`)

**Status:** Frozen pre-audit baseline (`nektar-core@9e23ea6`)  
**Grounding Paper:** Craig S. Wright, *On Immutable Memory Systems for Artificial Agents* ([arXiv:2506.13246v1](https://arxiv.org/html/2506.13246v1))  
**Toolchain:** Go `1.27.5`, `CGO_ENABLED=0` for `nektar` and `nektar-memory` (optional `-tags libsecp256k1` CGO seam confined exclusively to `nektar-signer`).

---

## 1. Trust Model, Profiles & Explicit Non-Goals

- **`Personal` mode (default laptop):** Single OS user, in-process wallet (`kernel_isolated=false`). OS file ACLs protect against *other* OS users only, not processes running as the same interactive user.
- **`Hardened` §7 mode (`deploy/hardened/`):** Dedicated OS principals (`nektar-signer`, `nektarmem`, `nektar`), kernel-verified local IPC (`nektar-core/ipc`: Windows overlapped Named Pipes with SDDL + `GetNamedPipeClientProcessId`; Linux `SO_PEERCRED`; macOS `LOCAL_PEERCRED`), keyless `nektar-memory` (`memengine.NewKeyless` refusing any `tier >= 80` `KeyRing`), and containerized 24/7 bots with zero state-dir bind mounts.
- **Selective disclosure, NOT Zero-Knowledge:** Proofs establish *recorded + unaltered + derivable from the locked archive* — never real-world truth of external axioms or unverified user inputs.
- **Three formal outcomes only:** `PROVEN`, `DENIED` (base `Public`-level prohibition), or `UNPROVABLE` (hard silence; partial receipts always include `TruthNote`).
- **Remaining out-of-code assurance steps:** Independent human cryptographic audit (separate Go TCB and Rúnar Bitcoin Script scopes below) and optional physical HSM/TPM 2.0/YubiKey provider implementing `signer.KeySealProvider`.

---

## 2. Audit Manifest (Shrunk TCB)

| Scope | Packages | Prod LOC | Notes |
| :--- | :--- | :---: | :--- |
| **Audit Package A — Go Applied Crypto TCB** | `nektar-core/core` (`4,338`), `merkle` (`1,914`), `abox` (`1,638`), `lattice`, `ipc`, `signer`, `nektar/cmd/nektar-signer`, `nektar/internal/verifycore` | `~8k` core math + verifier | `core` shrunk 69% from `14,050` LOC (`legacyPkgCeilings["core"]` removed). |
| **Audit Package B — Bitcoin Script Covenants** | `nektar-core/contracts/` (`anchor*.go`, `rotation.go`, `relay_bounty.go`, `runar_runtime*.go`, `script_vm.go`) | `~3.4k` | Audit separately with a Bitcoin Script specialist. |
| **Out of crypto TCB** | `spendguard`, `sqliteutil`, `sysutil`, `store`, `cmd/nektar` UX | — | Operational caps, SQLite plumbing, CLI/TUI surface. |

---

## 3. Canonical Primitives & Domain-Separation Tags

- **Hash conventions (`nektar-core/core/hash.go`):**
  - `DSHA256` (`SHA256(SHA256(x))`): Merkle trees, receipts, signatures, transitions, `BatchAnchorMeta`, `ChainStateQ`.
  - Single `SHA256`: `ComputeHDPV2`, `ComputeLeaf` / `ComputeLeafWithEH`, BRC-167 CHIRP chunk digests, `contentSha256`.
- **Canonical `ComputeLeafWithEH` preimage (`core/schema_provenance.go`):**
  ```text
  SHA256(
    TagLeaf ("nektar:leaf:v1") ||
    pad32(hdp) || pad32(eh) || pad32(mpeRoot) || pad32(contentSha256) ||
    pad32(commitHash) || pad32(transitionHash) ||
    U32LE(len(normRecordClass)) || normRecordClass ||
    U32LE(max(level, 0)) ||
    boolByte(public) || boolByte(tainted) || boolByte(distilled) ||
    pad32(deltaPatchHash) [|| pad32(originHash)  /* only when OriginJSON non-empty */]
  )
  ```
- **Frozen historical exception (`protocol/legacy_anchor_v2.go`):** `TagBatchMetaV2` (`"nektar:batch-meta:v2"`) is frozen read-only solely to replay real BSV Mainnet block `#977626` (`bought/mainnet-v1` anchor `n=0`). Enforced by `TestArchNoNewWritersToTagBatchMetaV2`.
- **Pre-audit note on `ChainStateQ` (`core/hash.go:202`):** `ChainStateQ(prevQ, newR, batchMetaHash, newMmrRoot)` computes `DSHA256(pad32(prevQ) || pad32(newR) || pad32(batchMetaHash) || pad32(newMmrRoot))` with **no** `TagStateQ` prefix (`TagStateQ` in `core/hash.go:39` is unused by `ChainStateQ` — documented verbatim here and verified by `scripts/verify_vectors.py`).
- **Domain tags policy:** Do not rename `:v1`/`:v2`/`:v3` domain tags piecemeal; any tag normalization occurs once at a major protocol epoch bump.

---

## 4. Key Schedule & `SchemeGGM` Dual-Lock Access Control

```text
walletRoot
  └─▶ BRC-42 / 2-party ECDH (FastECDHSharedCompressed via ScalarMultConstTime)
        └─▶ shardMaster = HKDF-SHA256(ecdhSecret, "nektar:ggm:shard-master")
              ├─▶ tierMaster   = HKDF-SHA256(shardMaster, shard || tier)
              │     └─▶ Depth-64 GGM binary cover: CoverGGMEpochInterval(tierMaster, minE, maxE)
              └─▶ domainMaster = HKDF-SHA256(shardMaster, shard || domain)
                    └─▶ Depth-64 GGM binary cover: CoverGGMEpochInterval(domainMaster, minE, maxE)
```

- **Access Lattice (`Access Levels`):** `Public` (`0`), `Context` (`25`), `Vault` (`80`).
- **Dual lock:** Opening requires matching seeds for **both** `(tier, epoch)` and `(domain, epoch)` inside a signed canonical-CBOR `KeyRing` whose `ClearanceRoot` commits `CounterpartyPub` (`verifyKeyRingGrantsParity` enforces 1:1 parity).
- **Split custody (`nektar-signer`):** `POST /signer/v1/mint-keyring` refuses any grant with `tier >= 80` and `POST /signer/v1/unlock-locked-vault` refuses all calls unless carrying a strict low-S BIP-66 ECDSA signature from pinned `NEKTAR_OPERATOR_PUBKEY`. `memengine.NewKeyless` independently refuses any `KeyRing` containing `tier >= 80`.

---

## 5. Canonical CBOR & Signature Rules

- **RFC 8949 CDE canonical CBOR** (`core/cbor.go`): deterministic map key ordering, unknown **even** critical keys rejected (`ErrUnknownCriticalKey`), unknown **odd** keys preserved.
- **`TransitionRecord`** (`core/schema.go`, `core/transition_sig.go`): odd keys `13` (`FromPhase`), `15` (`Symbol`), `17` (`ToPhase`), `19` (`SignerPub`), `21` (`SignatureHex`). Phase fields and strict ECDSA signature (`"nektar:transition-sig"`) are mandatory in `VerifyTransitionChain`.
- **ECDSA policy:** Strict BIP-66 DER + low-S canonical (`S <= N/2`) enforced by `FastVerifyStrictBytes` / `FastVerifyStrictHex`.
- **Pure-Go constant-time curve (`core/ec_consttime.go`):** Renes-Costello-Batina complete projective addition (`ePrint 2015/1060 Alg. 7 & 9`), `w=4` fixed-window `ScalarMultConstTime`, precomputed `64×16` `ScalarBaseMultConstTime`, and straight-line branchless Fermat `wallet.gf256Inv` (`a^254`).

---

## 6. Automated Assurance Gates & Golden Vectors

| Gate | Command / Workflow | Baseline Status |
| :--- | :--- | :--- |
| **Assembly branch audit** | `bash nektar-core/scripts/check_ct_asm.sh` (in `ci.yml`) | `0` secret-dependent branches (`cmovProjPoint`/`rcbAdd`/`rcbDouble`/`projToJacobian`: 1 stack check each; `gf256Inv`: 13 fixed loop `JL`s) |
| **Statistical timing (`dudect`)** | `go test -tags=ct_timing -run TestDudect ./core ./wallet` | `ScalarBaseMultConstTime` `t=0.095`, `ScalarMultConstTime` `t=-1.950`, `gf256Inv` `t=-0.144` |
| **Wycheproof vectors** | `go test -run TestWycheproof ./core` | `1,624` vectors PASS (`476` ECDSA, `752` ECDH, `86` HKDF-SHA256, `310` AES-GCM) |
| **Native Go fuzzers** | `nektar-core/.github/workflows/fuzz-soak.yml` | All `24/24` fuzz targets wired |
| **Cross-language golden vectors** | `py.exe nektar-core/scripts/verify_vectors.py` | Independent stdlib Python verifies `ComputeLeafWithEH`, block `#977626` `TagBatchMetaV2`/`ChainStateQ`, and GGM cover partition |
| **Architecture & custody fences** | `TestArch*` (all 3 repos) + `TestVerifycoreImportFence` | Frozen import cones, `TestArchNoNewWritersToTagBatchMetaV2`, `TestArchMemengineKeylessPathNoMasterKey` |
