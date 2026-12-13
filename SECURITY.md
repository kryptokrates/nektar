# Security Policy — nektar v0.2

**Report privately** — open a GitHub Security Advisory on this repository
(`Security` → `Advisories` → `Report a vulnerability`). Do not file public issues
for exploitable vulnerabilities.

## Scope (`v0.2.x` Pure-Go Core)

- **Hermetic Network Isolation:** Zero cross-contamination between BSV Mainnet (`~/.nektar/main`, `:18420`) and Testnet (`~/.nektar/test`, `:18430`), enforced via `<dataDir>/NETWORK` sentinels, Base58Check/WIF network-byte guards, and hard `ERR_CROSS_NETWORK_*` checks on Space `.zip` Archives, `nektarr1.*` Receipts, `.receipt.json` `AuditBundle` proofs, `.nktbak` backups, `:3321` `wirewallet`, and Hub connections.
- **Key Custody & Threshold Recovery:** Raw secp256k1 private keys never leave `internal/wallet` (`wallet/identity.json` 0600 ACL + `wallet/wallet.sqlite`, enforced by `arch_test.go`), with optional Argon2id + AES-256-GCM identity sealing in `NKTBAK02` backups and 2-of-3 `GF(256)` Shamir recovery shares (`nektar wallet recovery split|combine`).
- **Pre-Commit Trace Redaction & 2-State `Locked` Isolation:** Lifecycle hook traces (`0x02` `ClassTrace`) are scrubbed prior to hashing or SQLite storage via `goredact` + `policy.Scrub`; any trace containing credentials auto-elevates to `Locked` (`CLKA Level 80`) and is excluded from shareable `.zip` / `.md` Space archives and `.receipt.json` bundles.
- **SPV, Sponsored Notarization & Zero-Stranded-Sats:** Guarded BEEF parsing (`bcommon/guard.ParseBEEF`), multi-witness PoW header quorum, composite SPV verification for 0-sat BRC-104 Sponsored Notarization (`0x03`, sending only 32-byte `spaceMerkleRoot` digests), `chaintoken.MinedCheck` on `bfinger` state tokens, atomic `SpendGuard` + `spendpolicy` reservations, and durable SQLite `deliver_purchase` outbox recovery across crashes.
- **Loopback, Browser & SEP-1865 Sandbox Hardening:** DNS-rebinding `Host` guard, `Sec-Fetch-Site: cross-site|same-site` rejection, `X-Nektar-CSRF: 1` enforcement on browser mutations, prefetch-safe `SameSite=Strict` `/pair`, and zero-external-origin CSP (`default-src 'none'`) across all `ui://nektar/*` MCP Apps.

## Honest Security Model

Cryptographic proofs establish **recorded + unaltered + derivable** — never that a memory's content is objectively true, and model identity is _declared_, not zkML-proven. Overlay Hubs are replaceable carriers of signed BSV artifacts: a hostile Hub can withhold availability, never forge provenance or steal escrowed/BRC-29 funds.

Supported release line: `v0.2.x`.
