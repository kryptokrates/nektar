# Contributing to Nektar

Bug fixes, AI client hooking improvements, deterministic Immune-System rules, LightBSV overlay-hub work, and docs are all welcome.

## Ground Rules

- **Go 1.27 pure-Go core (`CGO_ENABLED=0`, standalone CI parity with `GOWORK=off`):**
  - `go vet ./...` and `go test -race ./...` must be green before pushing.
  - `CGO_ENABLED=0 go build -o nektar ./cmd/nektar` must compile cleanly across Linux, macOS, and Windows.
  - If you modify `internal/reasoning`, `internal/policy`, `internal/render`, or `internal/verifycore`, run `TestArchVerifyWasmImportGraphFrozen`, `TestWASMDifferentialParity ./internal/verifycore`, and verify `GOOS=js GOARCH=wasm CGO_ENABLED=0 go build -tags nektar_lite -trimpath -ldflags="-s -w" -o /tmp/verifycore.wasm ./cmd/verifywasm` (do not recreate removed `site/verify/`).
- **Architectural fitness invariants (enforced in CI via `arch_test.go` and `drift_guard_test.go`):**
  - Raw `ec.PrivateKey` custody stays strictly confined to allowlisted `nektar-core` custody packages (`wallet` primary; `core`, `bstack`, `contracts`, `module`).
  - Outbound HTTP in `discovery`, `hub`, `verdictstore`, and `backup` must use SSRF-safe `core.SafeHTTPClientForNetwork` (never `http.DefaultClient`).
  - Never silently discard (`_ =`) errors on durable state, wallet, anchor, or obligation mutations.
  - Do not expand frozen crypto-banking packages (`internal/{vault,spendpolicy,capmanifest,automaton}`) without explicit founder approval.
- **Honesty rule:** every proof establishes *recorded + unaltered + derivable* — never that a memory's content is true. Never emit a receipt footer for an ungrounded answer.

## Areas Where Contributions Matter Most

- Shared Agent Brain (`nektar-memory`) hooking, `[!LOCK]` secret vaulting, drift checks, and zero-LLM importers
- Deterministic Immune-System rules, Law Books, and offline receipt verification (`internal/judge`, `internal/reasoning`, `internal/policy`, `internal/verifycore`)
- Pre-tool-call safety gates across Claude Code, Cursor, Codex, Gemini, Hermes, and OpenClaw (`cmd/nektar/gate_cmd.go`)
- Embedded LightBSV Overlay Hub & 0-sat BRC-104 Sponsored Notarization (`internal/hub`, BRC-223 topics, `ls_nektar`, GASP sync)
- Optional creator Live Pay-Per-Answer `BRC-105` Oracles & 3-payer anti-poisoning Community Pools (`internal/verdictstore`, `internal/offers`)
