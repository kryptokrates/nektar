# RFC-007: The Glass Wall — Nektar (`arXiv:2506.13246`) × LightBSV × `ilang.ai` / `Mem-Forever` Interoperability

- **Status:** Implemented (`v0.5.5`)
- **Depends On:** [ARCHITECTURE.md](../../ARCHITECTURE.md), [PROOFS.md](../../PROOFS.md), [RFC-005](RFC-005-four-pillars-lightbsv-inversion.md), [RFC-006](RFC-006-complete-lightbsv-cutover.md), [MARKET-WIRE.md](../MARKET-WIRE.md)
- **Target Scope:**
  - **`nektar-core`** (shared pure-Go substrate: `memrepo`, `lattice`, `bstack/{bsecret,borg,blogs,bstore,bfinger}`, `memengine/memory_forget.go`)
  - **`nektar-memory`** (`git-remote-nektar` argv0 remote helper, `internal/ilang` offline MIT canon, `internal/doors`, `internal/gitremote`, `internal/mdsync`, `internal/judgebridge`, `skills/nektar-glasswall/SKILL.md`)
  - **`nektar`** (pure formal Robot Judge: Google Mangle + `PolicyDAG`, BRC-179/181/326, 2-of-2 BSV Spend Vaults, `nektar gate -client hermes`, opt-in L1 `NektarAutomaton` covenant)

---

## 1. Thesis: Own the Glass Wall Across a Clean 3-Layer Stack

AI agent memory and governance divide cleanly across one architectural boundary — **the Glass Wall**:

| Layer | Technology | What It Owns | What It Must Never Do |
|---|---|---|---|
| **Outside the Glass Wall (Working Brain)** | `nektar-memory` + offline MIT `ilang` (`ilang-spec`/`ilang-dict`) + `Mem-Forever` / `Imprint` layout | Fast, mutable Markdown brains (`BRAIN.md`, `memory/*.md`, `handoff/CURRENT.md`, `soul/`, `*.dna.md`, `log/`), 88 iLang verbs, 11-dim deterministic `f_v5`, `::PROGRESS` handoffs, ~400-token session boot packets, selective forgetting, and 21-client docking. | Trusting LLM scores to bypass spend limits or policy rules; storing unencrypted plaintext secrets on disk. |
| **The Glass Wall (Cryptographic Airlock)** | **`nektar` v0.5.5** (`arXiv:2506.13246`) | Pure deterministic formal adjudication (Google Mangle + v2 `PolicyDAG`), CLKA v3 GGM `KeyRing` cryptographic access control, BRC-179 capability pins, BRC-181 signed Spend Policies, BRC-326 failure semantics, 2-of-2 BSV Spend Vaults, `NektarAnchor` + opt-in `NektarAutomaton`, 256-bit SMT revocation, and standalone offline `.receipt.json` / `nektarr1.*` / `.zip` verification via `internal/verifycore`. | Ingesting raw unstructured prose, chat UX, behavioral `.dna.md` heuristics, or LLM calls inside the trust boundary. |
| **Behind the Glass Wall (Sovereign Network)** | **LightBSV (`nektar-core/bstack` + `hub`)** | Zero-GitHub transport & persistence (`overlay-engine`, `bstore`/CHIRP), epoch-sealed secrets & machine doors (`bsecret` + `borg` + BRC-100), RFC 6962 interval-anchored owner audit streams (`blogs`), sovereign handles (`bfinger` + `bdns`), and atomic selective-disclosure settlement (`DisclosureSale` + `bbox` + BRC-105). | Application-specific prompt languages or LLM context management. |

**3-Repo Separation Rule (Enforced by `arch_test.go`):**
- **`nektar-memory`** owns `git-remote-nektar`, offline MIT `internal/ilang`, Markdown AST syncing, and the `Mem-Forever` path-to-LightBSV mapper (zero `mangle-go`, zero raw private keys).
- **`nektar`** stays 100% pure formal Robot Judge — receiving only structured ```` ```nektar-facts ````, tighten-only `ilang_mode` context attributes, and opt-in `NektarAutomaton` step requests over BRC-104 via `judgebridge`.
- **`nektar-core`** holds the shared verifiable substrate with zero code duplication across both products.

---

## 2. Bridge 1: `git-remote-nektar` (Zero-Friction `Mem-Forever` Transport)

### 2.1 Why Git Hooks Must Not Be Used
`ilang-ai/Mem-Forever` deliberately invokes Git with `core.hooksPath` pointed at an empty directory (`engine/no-hooks`) so untrusted repo hooks never execute. Any integration relying on `.git/hooks/post-commit` or `pre-push` is silently bypassed.

### 2.2 Standard Git Remote Helper (`nektar://`)
`nektar-memory` ships a pure-Go standard Git remote helper (`git-remote-nektar`, dispatched from the single zero-CGO `nektar-memory` binary via argv0/symlink or `nektar-memory remote-helper`):

```sh
git remote add nektar nektar://my-brain
git push nektar main
git clone nektar://my-brain ./restored-brain
```

Because `git push` / `git fetch` / `git clone` speak Git's native stdin/stdout remote-helper protocol (`capabilities`, `list`, `import`, `export`) directly to `git-remote-nektar`, it runs **even when `core.hooksPath=engine/no-hooks` is active**, requiring zero changes to existing Git workflows or `Mem-Forever` folders.

- **Local-First + Optional Zero-GitHub Hub Sync:**
  - `nektar://<space>` commits instantly into local encrypted `memrepo` + `blogs`/`bsecret` (offline-ready, 0-sat default with 20s `NektarAnchor` / 0-sat BRC-104 Sponsored Notarization).
  - When a LightBSV Hub is configured (or explicitly addressed as `nektar://<hub-host>/<space>`), `git-remote-nektar` replicates encrypted `.zip` / `bstore` capsules over bare-origin LightBSV `overlay-engine` (`tm_nektar_*`) for zero-GitHub multi-device sync.

### 2.3 Canonical `Mem-Forever` / `Imprint` Path-to-LightBSV Mapping

| Source Path | Default CLKA Tier | Nektar / LightBSV Primitive | Behavior |
|---|---|---|---|
| `memory/*.md` | Private (`L25`; `> [!LOCK]` auto-siphoned to `L80`) | `nektar-core/memrepo` + `NektarAnchor` Merkle leaves | Each note is encrypted, quotable, SPV-verifiable, and selectively exportable as a standard `.zip` (`nektar-archive/v2`) or `bstore` bundle. |
| `handoff/CURRENT.md` | Private (`L25`) | `HandoffReview` + hash-chained `TransitionRecord` (20s `NektarAnchor` / 0-sat Sponsored default) + opt-in L1 `NektarAutomaton` via `judgebridge` | Validates `::PROGRESS{date\|done\|next\|unverified}`, guards against dropped `unverified` items, stamps verifiable `nektarr1.*` receipt callouts, and optionally steps a funded L1 `NektarAutomaton` covenant. |
| `log/**` (verbatim owner prompts) | Locked (`L80`) | Append-only RFC 6962 `blogs` stream (`blb\x01`/`bla\x01`) + Locked `L80` fragment | Preserves verbatim owner inputs in an interval-anchored audit stream; **never** disclosed on shareable clones or public exports. |
| `soul/**`, `*.dna.md` (`Imprint`) | Private (`L25`, or `L80` if `> [!LOCK]`) | Disjoint CLKA tier; optional signed `bfinger` (`bfr\x01`) attestation | Protects private behavioral DNA; optionally publishes an attested versioned profile under `<handle>@nektar.run`. |
| `BRAIN.md` | Private (`L25`) | `TreeObject` manifest root + ~400-token `SessionBootPacket` | Anchors the exact compact session boot view active at commit time. |
| `env/ledger.env` | **REFUSED in plaintext** | Upgraded via `nektar-memory doors import` → `bsecret://` (`ses\x01`) + `borg` (`tm_borg_*`) + 256-bit SMT | **Fail-closed push refusal** prevents encoded plaintext secrets from entering `memrepo` or `NektarAnchor`; prints the 1-line `nektar-memory doors import env/ledger.env` upgrade command. |

### 2.4 Filtered Remote Semantics & Dual-Remote Expectation
Because `git-remote-nektar` intentionally transforms `> [!LOCK]` blocks into `> [!LOCKED]` stubs and withholds `L80` `log/**` payloads from shareable clones, **`nektar://` is a filtered cryptographic remote — not a raw Git SHA mirror**:
- **Divergent commit SHAs are expected:** A fresh `git clone nektar://<space>` reconstructs a clean, redacted working tree whose Git commit SHAs differ from an unredacted GitHub `origin`.
- **Dual-remote hygiene:** Operators running both `origin` (GitHub/Gitee) and `nektar` (`nektar://`) should push from their primary working tree to `nektar` (or migrate exclusively to `nektar://<hub>/<space>` over LightBSV `bstore`), and must **not** merge a redacted `nektar://` clone back onto an unredacted `origin` branch by accident.

---

## 3. Bridge 2: 100% Offline MIT iLang + Tighten-Only `f_v5` Across the Glass Wall

`nektar-memory/internal/ilang` embeds the SHA-256-pinned MIT `ilang-spec` and `ilang-dict` canon directly into the binary (`//go:embed`, zero calls to `mcp.ilang.ai`, zero Python dependency) and exposes it via the 6th MCP tool (`ilang`) and `skills/nektar-glasswall/SKILL.md`:

| iLang Operation | Tool / Command | Cryptographic Effect |
|---|---|---|
| `[WRIT:@MEMORY\|tier=private] => [SEAL:@NEKTAR]` | `nektar-memory` `remember` / `git push nektar main` | Seals under CLKA v3 key, queues for 20s `NektarAnchor` / 0-sat Sponsored Notarization. |
| `[READ:@MEMORY\|asOf=block] => [PROVE:@NEKTAR]` | `nektar-memory` `recall` → `groundedAnswer` | Verifiable recall + signed `nektarr1.*` receipt footer. |
| `[VERI:@RECEIPT]` | `verify` (`nektar-memory` or `nektar`) | Offline structural + SPV verification feeding non-spoofable provenance into agent decisions. |
| `[PRUNE:@MEMORY]` (*Selective Forgetting*) | `memory {action: "forget"}` | Executes Cryptographic Selective Forgetting (§3.1). |
| `::JUDGE{v5.0}` (`f_v5` → `M1..M8`) | `judgebridge` / `nektar gate -client hermes` | **Strictly tighten-only:** deterministic Go recomputes `f_v5(V)` (rejecting forged `M:M1` claims). Restrictive modes (`M5`–`M8`) forward `ilang_restrictive="true"` to `PolicyDAG` to block/escalate; `M1` can **never** weaken a Mangle rule, L0 prohibition, or BRC-181 spend limit. |

### 3.1 Cryptographic Selective Forgetting (`nektar-core/memengine/memory_forget.go`)
Pruning stale working context beats unbounded hoarding without breaking historical audits:
1. Shreds local plaintext, SQLite FTS5 index tokens, and key-wrapping envelopes.
2. Rotates the shard's CLKA epoch key and appends a signed tombstone + 256-bit `RevocationSMTRoot` entry.
3. Preserves anchored ciphertext hashes so historical `NektarAnchor` Merkle paths remain mathematically verifiable forever while the forgotten payload is permanently unreadable.

---

## 4. Bridge 3: Cryptographic Machine Doors (`bsecret://` + `borg` + 256-bit SMT)

Replaces `Mem-Forever`'s unencrypted/encoded `env/ledger.env` and manual OTP grants:
- `nektar-memory doors import env/ledger.env` parses door rows, seals every secret into a ciphertext-only `ses\x01` record via `nektar-core/bstack.PutBsecretVaultSecret` (`bsecret://<vault>/<door>`), and binds device access to a personal `borg` hall (`tm_borg_*`) keyed by each machine's BRC-100 identity key.
- `nektar-memory doors unlock <door>` decrypts strictly in RAM for an authorized device key.
- `nektar-memory doors revoke-device <pubHex>` revokes a lost laptop in one step (removing device admission, updating the 256-bit revocation state, and rotating vault epoch keys).

---

## 5. Honesty Rule & Selective Disclosure Boundary

- **Selective Disclosure, NOT Zero-Knowledge SNARKs:** Nektar proves inclusion, adjacent-leaf non-membership, prefix-slice completeness, formal Mangle derivation, and BSV anchoring via **cryptographic selective disclosure** over standard `.zip` (`nektar-archive/v2` / `nektar-lawbook/v1`) and `.receipt.json` `AuditBundle` artifacts (`gnark` is prohibited by `arch_test.go`).
- **What is proven:** That a committed `Mem-Forever` note, `handoff/CURRENT.md` transition, `log/` batch root, or Law Book verdict was signed by the declared key, anchored under BSV consensus time, unaltered since commit, and (for Robot Judge verdicts) formally derivable from the locked Law Book.
- **What is NOT proven:** Objective real-world truth of an external axiom, semantic infallibility of an LLM's 11-dimension `f_v5` input vector, or zkML proof of model weights.
