# Contributing to Nektar

Bug fixes, AI client hooking improvements, deterministic Rules, LightBSV overlay-hub work, and docs are all welcome.

## Ground Rules

- **Go 1.27 pure-Go core (`CGO_ENABLED=0`, standalone CI parity with `GOWORK=off`):**
  - `go vet ./...` and `go test -race ./...` must be green before pushing.
  - `CGO_ENABLED=0 go build -o nektar ./cmd/nektar` must compile cleanly across Linux, macOS, and Windows.
  - If you modify `internal/reasoning`, `internal/policy`, `internal/render`, or `internal/verifycore`, run `go test -v -run "TestArchVerifyCoreImportGraphFrozen" .` and `go test -v -run "TestVerifycoreImportFence" ./internal/verifycore`.
- **Architectural fitness invariants (enforced in CI via `arch_test.go` and `drift_guard_test.go`):**
  - Raw `ec.PrivateKey` custody stays strictly confined to allowlisted `nektar-core` custody packages (`wallet` primary; `core`, `bstack`, `contracts`, `module`).
  - Outbound HTTP in `discovery`, `hub`, and `backup` must use SSRF-safe `core.SafeHTTPClientForNetwork` (never `http.DefaultClient`).
  - Never silently discard (`_ =`) errors on durable state, wallet, anchor, or obligation mutations.
  - Do not reintroduce removed off-thesis crypto-banking packages (`internal/{vault,spendpolicy,capmanifest,automaton}`) without explicit founder approval.
- **Honesty rule:** every proof establishes *recorded + unaltered + derivable* — never that a memory's content is true. Never emit a receipt footer for an ungrounded answer.

## Areas Where Contributions Matter Most

- Immutable Memory (`nektar-memory`) hooking, canonical `nektar-core/epistemic` (`Primary` · `Verified` · `Unverified`) protection, `[!LOCK]` Vault secret isolation, Contextual Drift checks, and `SweepCoverageProof` exhaustive sweeps
- Deterministic Rules and offline receipt verification (`internal/judge`, `internal/reasoning`, `internal/policy`, `internal/verifycore`)
- Pre-tool-call safety gates across Claude Code, Cursor, Codex, Devin, Antigravity, Gemini, Hermes, and OpenClaw (`cmd/nektar/gate_cmd.go`)
- Embedded LightBSV Overlay Hub & 0-sat BRC-104 Sponsored Notarization (`nektar-core/hub`, BRC-223 topics, `ls_nektar`, GASP sync)
- Recipient-addressed `MemoryPacket` Delegated Graph Instances & epoch-bounded `KeyRing` licensing (`nektar-core/memrepo`, `nektar-core/lattice`)
