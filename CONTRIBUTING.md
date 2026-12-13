# Contributing to Nektar

Bug fixes, AI client hooking improvements, LightBSV overlay-hub work, Rúnar covenants, UI refinements, and docs are all welcome.

## Ground Rules

- **Go 1.27 single-binary core (zero CGO, zero external sidecars):**
  - `go vet ./...` and `go test -race ./...` must be green before pushing.
  - `CGO_ENABLED=0 go build -o nektar ./cmd/nektar` must compile cleanly across Linux, macOS, and Windows.
  - If you modify `internal/verifycore` or `cmd/verifywasm`, rebuild `verifycore.wasm` with `-tags nektar_lite` and run `node site/verify/size-budget.mjs --write-precompressed site/verify/verifycore.wasm`.
  - If you modify Rúnar covenants in `contracts/src/*.runar.go`, recompile (`cd contracts && CGO_ENABLED=0 go run ./cmd/compile`) and ensure `internal/contracts/artifacts/` is updated cleanly.
  - If you modify the embedded Svelte 5 UI in `ui/`, run `cd ui && npm test && npm run check && npm run knip && npm run build`, sync `ui/dist/` to `internal/server/ui_dist/`, and verify `npx playwright test`.
- **Architectural fitness invariants (enforced in CI via `arch_test.go` and `drift_guard_test.go`):**
  - Raw `ec.PrivateKey` custody stays strictly inside `internal/wallet` (and approved signing/protocol test packages).
  - Outbound HTTP in `discovery`, `hub`, `market`, and `backup` must use SSRF-safe `core.SafeHTTPClientForNetwork` (never `http.DefaultClient`).
  - Never silently discard (`_ =`) errors on durable state, wallet, anchor, or obligation mutations.
- **Honesty rule:** every proof establishes *recorded + unaltered + derivable* — never that a memory's content is true. Never emit a receipt footer for an ungrounded answer.

## Areas Where Contributions Matter Most

- 3-tier universal agent hooking, pre-commit secret redaction, and zero-LLM importers (`internal/hooks`, `internal/dock`, `internal/importer`)
- Dual-Class Spaces (`0x01` Notes + `0x02` Execution Traces), Open Memory Archive `.zip` / `.md` exports, and Google Mangle `PolicyDAG` grounding (`internal/memory`, `internal/memrepo`, `internal/reasoning`, `internal/policy`)
- Embedded LightBSV Overlay Hub & 0-sat BRC-104 Sponsored Notarization (`internal/hub`, BRC-223 topics, `ls_nektar`, GASP sync)
- Opt-in atomic BRC-29 + BRC-369 Memory Pack Store & single-SQLite durable deal/outbox engine (`internal/market`)
- Rúnar Bitcoin Script covenants & offline SPV verification (`contracts/`, `internal/contracts`, `internal/verifycore`)
