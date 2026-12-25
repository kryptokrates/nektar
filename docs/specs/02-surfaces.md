---
subsystem: nektar/internal/{server,cli} + nektar/cmd/nektar + nektar-memory/internal/{server,hooks} + nektar-hermes + nektar-obsidian
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Client Surfaces: MCP, CLI, Control Panel, Hooks & UX Gates

*Behavioral contract for every human and AI interface entering Nektar. Product terms: [`00` §5](00-product-thesis.md#5-canonical-glossary); system context: [`01`](01-system-blueprint.md).*

## 1. Goal & Persona Moment Routing

Expose one calm, wallet-free local **Memory & Rules** experience across IDE coding agents, 24/7 assistants, the native Control Panel, and scriptable CLI commands — without leaking crypto plumbing into daily workflows or bloating agent context windows.

| Surface | User Moment | Must Answer Immediately | Must Quarantine / Omit |
|---|---|---|---|
| `site/index.html` & top of `README.md` | **A0–A4** (60s pre-install trust gate) | Concrete Tuesday pain, local zero-wallet privacy, \$0 + plain-`.md` exit + 60s `nektar demo -open`, offline proof verification, asymmetric fail-open/fail-closed posture | Wire zone numbers (`0`/`25`/`80`), BSV jargon, creator monetization |
| CLI, 9-tool MCP, hooks, Control Panel & `docs/GUIDE.md` | **Q1–Q7** (Day 1–30 daily loop) | Connected-agent hook liveness (`Q1`), drift/slop/5m `undo` (`Q2`), active `Space` (`Q3`), **Locked Vault** + **Secret Doors** (`Q4`), `<140 ms` / low-token budget (`Q5`), 10s rule-block diagnosis & morning summary (`Q6`), `share -preview` / `handoff` (`Q7`) | Unprompted wallet banners, onboarding fluff, raw Datalog requirements |
| `nektar store` & `/docs#creators` | **C1–C3** (2% opt-in creators) | Selective-disclosure IP non-exposure (`C1`), `UNPROVABLE` buyer-demand gaps (`C2`), settled satoshis & tunnel health under `SpendGuard` (`C3`) | Any claim of static `.zip` or fragment file selling |

## 2. Unified 9-Tool MCP Contract (`nektar mcp`)

`nektar mcp` multiplexes the local **Memory** (`:18422`) and **Rules** (`:18420`) daemons over stdio into **9 compact default tools** (deduplicating `verify` through `:18420`). Unrecognized tool profiles fail closed to `strict-readonly` (exposing only read-only `rules`, `adjudicate`, `verify`).

| Tool | Role | Behavioral Defaults & Safety Caps |
|---|---|---|
| `remember` | Save note or `::EXCLUDE` dead-end | `space="personal"`, `zone="working_memory"`, `branch="main"`; auto-binds `cwd` repo root; siphons `> [!LOCK]` into **Locked Vault** before indexing. |
| `recall` | Search across Spaces | Searches all allowed Spaces when `space=""`; runs `<2 ms` live-file **Drift check** by default (`SkipDriftCheck=false`); `anchoredOnly=false` allows local drafts unless strict consensus finality is requested. |
| `groundedAnswer` | Verify cited claims | Requires explicit `claims[].citations[]` (`space`, `seq`); emits offline-verifiable proof binding cited fragments. |
| `spaces` | Manage Spaces, branches & projections | Actions: `list`, `fragments`, `lineage`, `explore`, `read`, `log`, `branches`, `branch`, `diff`, `merge`, `tag`, `tags`, `graph`, `backlinks`, `sessions`, `promote_session`, `pin_authority`, `ingest`, `materialize` (MCP forces `Unseal=false` so agents cannot dump **Locked Vault** plaintext to disk). |
| `hygiene` | Health, `undo`, doors & sync | Defaults to `action="summary"`; supports `verify_workspace`, 5m `undo`/`list_undo`, `confirm`/`refute`/`forget`, `consolidate`, `doors`, `clients`, `audit` (capped at `100`), and paired `sync`. |
| `handoff` | Handoffs, `MemoryPacket` & keys | Actions: `share`/`share_preview`/`adopt` (`MemoryPacket`), `boot_packet`/`paste_packet`/`handoff_review`, `promote_to_judge`, and `issue_keyring`/`list_keyrings`/`revoke_keyring`/`simulate_view`/`rotate_epoch`. |
| `rules` | Inspect, author or export Rules | Defaults to `action="list"` (or `add_facts`/`add_rules` when `atoms`/`rules` are supplied; base bans live in `zone="public"`); `export_json` emits signed RFC 8259 `nektar-lawbook/json` snapshots; docked clients are capped to `maxZone="working_memory"`. |
| `adjudicate` | Deterministic `1..32` rule checks | Evaluates ground queries (+ up to 32 temporary `input_*`/`req_*`/`case_*` `queryFacts`); returns `PROVEN`, `DENIED`, or `UNPROVABLE` with literal `receiptToken` and mandatory `truthNote`. |
| `verify` | Offline proof & freshness check | Verifies `nektarr1.*`/`nektarp1.*` tokens, PR proof Markdown, `.receipt.json` bundles, `nektar-lawbook/json` snapshots (`lawBookJson`/`lawBookJsonPath`), `instance_dag`, and `freshness_*` checks. |

## 3. CLI, Exit Codes, Control Panel & Client Plugins

- **Frozen Default CLI Surface:** `nektar --help` exposes at most 18 top-level commands, centered on 7 core verbs (`setup`, `up`, `down`, `ask`, `remember`, `verify`, `status`) and 3 groups (`memory`, `rules`, `system`). Operator/wallet verbs stay behind `--help-all`.
- **Deterministic Exit Codes:**
  - `0` — Success (or structured JSON-deny hook payload required by `Cursor` / `Gemini` hook protocols).
  - `1` — Runtime, I/O, or evaluation suite error.
  - `2` — `REFUSED-POLICY` rule/gate block (`Claude Code` / `Codex` / `Hermes` pre-tool block) or unknown CLI command.
  - `3` — `REFUSED-SIG` / `BUMP` / `TRAJECTORY` / `TRUNCATED-TRAJECTORY` / `RETRACTED` / `TAMPERED` / `REPLAY` / `PARSE` / `NETWORK` / `REORGED-BRANCH` verification failure.
  - `4` — `REFUSED-UNTRUSTED` signer key, handle, or pinned `PolicyDAG` root mismatch.
- **Desktop Control Panel (`Tailscale Model`) & Live Rule Typeahead:** Running `nektar` on a desktop opens the native `localapp` window (auto-starting daemons, hiding to tray on close, auto-pinning `cwd` `Space`, zero wallet clutter for free users); headless hosts print `nektar status`. In the **Rules** view (and mirrored on `nektar.run`), a 40 ms debounced **Typeahead Rule Composer** assembles a structured Rule Card live as the user types plain English: short fragments and questions abstain silently; matched intents lock a rule template, skip re-routing on subsequent keystrokes, bind extracted slots (`agent`, `space`, `zone`, compound `targets[]`, `limit`/`currency`), toggle gated optional rows, compile deterministically via `mangle-go` + plain-English explanation + dry-run self-test before enabling **Save Rule**, and fall back to the pruned iLang/Mangle editor when no template fits — alongside a collapsible right-hand **Decision Trace** drawer (`gate`, `route`, `bind`, `source_span`, `ms`, `LLM calls: 0`).
- **Hooks, `Hermes` & `Obsidian` Edges:** Pre-prompt context prefetch caps latency at `140 ms` and injected bytes at `1,800` (failing open on timeout while suppressing `STALE`, `AGED_OUT`, paused, or disallowed-Space notes). `Hermes` verifies outbound `nektarr1.*` tokens before delivery and blocks fabricated receipts; `Obsidian` renders `{{NEKTAR_LOCK:...}}` stubs unlocked strictly in RAM.

## 4. Hard Invariants

- **I1 — Fail-Closed MCP Profile & Docked Zone Ceiling:** Unknown MCP profiles expose only read-only verification tools, and docked clients never read or evaluate `locked_vault` (`80`) records or dump unsealed projections.
  - Chokepoints: `nektar/internal/server` (`NewMCPServerForClient`), `nektar-memory/internal/server` (`NewMCPServerForClient`).
  - Evidence: `TestStdioBridgeUnifiedCompanionMultiplexing`, `TestRunStdioBridgeReconnectKeepsDockedClientClearance`, `TestNoLegacyTerminologyInMCPSchemasAndRuntimeHints`.
- **I2 — Boiled-Down Wallet-Free Default CLI:** Default `nektar --help` never leaks off-thesis (`vault`, `automaton`) or raw wallet/hub operator commands.
  - Chokepoints: `nektar/cmd/nektar` (`defaultCLICommands`), `nektar/internal/cli` (`NewRootCmd`).
  - Evidence: `TestArchDefaultCLIHeadlineWedgeFrozen`, `TestQuietSteveJobsOutputDiet`, `TestCobraNounVerbTreeAndHiddenCompatAliases`.
- **I3 — Bounded `<140 ms` Fail-Open Prefetch With Symlink & Space Isolation:** Context prefetch never traverses symlinks outside workspace roots, never injects paused/disallowed Spaces or deleted-file `STALE` notes, and never blocks typing on timeout.
  - Chokepoints: `nektar-memory/internal/hooks` (`NewRunner`, `ReadWorkspaceFileSafe`, `RedactAndClassifyBytes`).
  - Evidence: `TestTier1HookRunnerPrePostSecretGuardAndStopDirectives`, `TestOpenRootRejectsEscapeAndSymlinkTraversal`, `TestPrefetchSuppressesPausedAndDisallowedSpaceNotes`.
- **I4 — Zero Fabricated Receipts Across Client Plugins:** Outbound assistant replies and cross-client workflows reject unverified or synthetic `nektarr1.*` proof tokens.
  - Chokepoints: `nektar-hermes` (`verify_receipt_token`, `on_transform_llm_output`), `nektar-obsidian` (`RamSecretVault`, `formatLockedStub`).
  - Evidence: `TestOutboundReceiptGuard`, `TestNektarNativeToolsAndApprovalGate`, `TestCrossClientSeams_CodexClaudeObsidianHermes`.
- **I5 — Zero-Key Typeahead Abstention & Human-Gated Rule Commit:** The Control Panel and web Typeahead Rule Composer abstain on incomplete/question inputs, never auto-arm rules on keystrokes, disable Save when required slots or deterministic compilation fail, and default to offline local routing with zero external LLM/Decision-Model calls.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`), `nektar/internal/server` (`RegisterRoutes`).
  - Evidence: `TestTypeaheadAbstainsAndLocksTemplateCompoundSlots`, `TestTypeaheadHTTPAndOptionalDecisionEndpointFallback`.

## 5. Scope Boundaries & Operator Recovery

- **Owns:** MCP schemas/mux, CLI tree & exit codes, hook prefetch envelopes, `Hermes`/`Obsidian`/`localapp` surface contracts, UX Moment routing.
- **Must NOT touch:** Fragment encryption internals (`03`), `mangle-go` derivation soundness (`04`), or SQLite WAL/wallet custody (`05`).

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Editor/agent does not recall recent notes (`Q1`) | `nektar doctor` (check `agents` hook freshness & active `Space`) | Restart IDE/agent once after `nektar setup`; verify `nektar status` matches `--mainnet` vs `--testnet`. |
| Legitimate action exits `2` (`REFUSED-POLICY`) | `nektar verify <receiptToken>` or inspect stderr firing rule | Approve single action in Control Panel / CLI or adjust `Space` protection mode (`Guardrail` vs `Strict`) without `nektar down`. |
