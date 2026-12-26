---
subsystem: nektar/internal/{server,cli} + nektar/cmd/nektar + nektar-memory/internal/{server,hooks} + nektar-hermes + nektar-obsidian
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-25
---

# Client Surfaces: MCP, CLI, Control Panel, Hooks & UX Gates

*Contract for every human and AI interface entering Nektar. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal & Persona Moment Routing

Expose one calm, wallet-free **Memory & Rules** experience across IDEs, 24/7 assistants, the Control Panel, and CLI — without crypto noise or prompt bloat.

| Surface | User Moment | Must Answer Immediately | Must Quarantine / Omit |
|---|---|---|---|
| `site/index.html`, top `README.md` | **A0–A4** (60s trust gate) | Concrete pain, local privacy, \$0 + `.md` exit + `nektar demo -open`, offline proof checks, open-read/closed-write posture | Wire integers (`0`/`25`/`80`), BSV jargon, creator billing |
| CLI, 9-tool MCP, hooks, `localapp`, `docs/GUIDE.md` | **Q1–Q7** (daily loop) | Agent hook liveness (`Q1`), drift/decay/5m `undo` (`Q2`), active `Space` (`Q3`), separated **Vault** (`[!LOCK]` + **Secret Doors**, `Q4`), `<140 ms` context (`Q5`), 10s rule diagnosis (`Q6`), `share -preview` / `handoff` (`Q7`) | Unprompted wallet prompts, onboarding bloat, raw Datalog |
| `nektar store`, `/docs#creators` | **C1–C3** (creator opt-in) | Selective-disclosure IP privacy (`C1`), `UNPROVABLE` gaps (`C2`), sats + tunnel `SpendGuard` health (`C3`) | Static `.zip` or raw file sales |

## 2. Unified 9-Tool MCP (`nektar mcp`)

`nektar mcp` multiplexes **Memory** and **Rules** daemons over stdio into **9 compact tools** (routing `verify` to **Rules**). Unknown profiles fail closed to `strict-readonly` (`rules`, `adjudicate`, `verify`).

| Tool | Role | Defaults & Safety Caps |
|---|---|---|
| `remember` | Save note / `::EXCLUDE` | `space="personal"`, `zone="context"`, `branch="main"`; binds `cwd`; siphons `> [!LOCK]` to **Vault**. |
| `recall` | Search Spaces | Empty `space` searches allowed Spaces; `<2 ms` **Drift check** on (`SkipDriftCheck=false`); `anchoredOnly=false` reads drafts. |
| `groundedAnswer` | Verify cited claims | Requires `claims[].citations[]` (`space`, `seq`); emits offline receipt. |
| `spaces` | Manage Spaces, UI & projections | `list`, `fragments`, `lineage`, `explore`, `read`, `log`, `branches`, `branch`, `diff`, `merge`, `tag`, `tags`, `graph`, `backlinks`, `sessions`, `promote_session`, `pin_authority`, `ingest`, `materialize` (`Unseal=false`), `rpc` (A2UI v1.0 + MCP Apps UI). |
| `hygiene` | Health, `undo`, doors & sync | Default `summary`; `verify_workspace`, 5m `undo`/`list_undo`, `confirm`/`refute`/`forget`, `consolidate`, `doors`, `clients`, `audit` (`<=100`), `sync`. |
| `handoff` | Handoffs, `MemoryPacket` & keys | `share`/`share_preview`/`adopt` (`MemoryPacket`), `boot_packet`/`paste_packet`/`handoff_review`, `promote_to_judge`, `issue_keyring`/`list_keyrings`/`revoke_keyring`/`simulate_view`/`rotate_epoch`. |
| `rules` | Inspect, author & export Rules | Default `list` (`add_facts`/`add_rules`; base bans in `public`); `export_json` emits `nektar-lawbook/json`; docked cap `context`. |
| `adjudicate` | Deterministic checks (`1..32`) | Query + `<=32` temp `input_*`/`req_*`/`case_*` `queryFacts`; returns `PROVEN`/`DENIED`/`UNPROVABLE` + `receiptToken` + `truthNote`. |
| `verify` | Offline proof & freshness | Verifies `nektarr1.*`/`nektarp1.*`, PR Markdown, `.receipt.json`, `nektar-lawbook/json`, `instance_dag`, `freshness_*`. |

## 3. CLI, Exit Codes, Control Panel & Typeahead

- **Frozen CLI:** `nektar --help` caps top-level entries at 18: 7 verbs (`setup`, `up`, `down`, `ask`, `remember`, `verify`, `status`) + 3 groups (`memory`, `rules`, `system`); operator commands behind `--help-all`.
- **Exit Codes:** `0` Success (`Cursor`/`Gemini` JSON-deny) · `1` I/O error · `2` `REFUSED-POLICY` / bad CLI arg · `3` `REFUSED-SIG`/`BUMP`/`TRAJECTORY`/`TRUNCATED-TRAJECTORY`/`RETRACTED`/`TAMPERED`/`REPLAY`/`PARSE`/`NETWORK`/`REORGED-BRANCH` · `4` `REFUSED-UNTRUSTED` signer/root mismatch.
- **Control Panel Two-Pane Rules & Multi-Hop Underlines:** `localapp` (tray idle, `cwd` auto-pin, zero wallet chrome) splits **Rules** into two side-by-side panes: left runs a `35 ms`-debounced **Typeahead Composer & Visualizer** underlining triggered words (**Who** amber, **Condition** sky-blue, **Blocked** red, **Where** violet) across 1-hop, parallel, and multi-hop chained circuits (`Who → Hops 1…N → Nektar → Blocked/Allowed`) hiding raw Mangle/iLang; right lists deduplicated **Active Rules** (**Who · Where**, **Import / Export** `nektar-ruleset/v1` + `nektar-lawbook/json`) selecting any rule onto the left visualizer.
- **Hooks, `Hermes` & `Obsidian`:** Prefetch caps latency at `140 ms` / `1,800` bytes (fail-open, hiding `STALE`/`AGED_OUT`/paused Spaces). `Hermes` blocks unverified outbound `nektarr1.*`; `Obsidian` unlocks `{{NEKTAR_LOCK:...}}` only in RAM.

## 4. Hard Invariants

- **I1 — Fail-Closed MCP Profile & Docked Zone Ceiling:** Unknown MCP profiles expose read-only tools only; docked clients never access `vault` (`80`) or unsealed projections.
  - Chokepoints: `nektar/internal/server` (`NewMCPServerForClient`), `nektar-memory/internal/server` (`NewMCPServerForClient`).
  - Evidence: `TestStdioBridgeUnifiedCompanionMultiplexing`, `TestRunStdioBridgeReconnectKeepsDockedClientClearance`, `TestNoLegacyTerminologyInMCPSchemasAndRuntimeHints`.
- **I2 — Boiled-Down Wallet-Free Default CLI:** Default `nektar --help` hides off-thesis (`vault`, `automaton`) and operator/wallet commands.
  - Chokepoints: `nektar/internal/cli` (`NewRootCmd`).
  - Evidence: `TestArchDefaultCLIHeadlineWedgeFrozen`, `TestQuietSteveJobsOutputDiet`, `TestCobraNounVerbTreeAndHiddenCompatAliases`.
- **I3 — Bounded `<140 ms` Fail-Open Prefetch With Symlink & Space Isolation:** Prefetch blocks symlink escapes, paused/disallowed Spaces, and deleted-file `STALE` notes without blocking typing on timeout.
  - Chokepoints: `nektar-memory/internal/hooks` (`NewRunner`, `ReadWorkspaceFileSafe`, `RedactAndClassifyBytes`).
  - Evidence: `TestTier1HookRunnerPrePostSecretGuardAndStopDirectives`, `TestOpenRootRejectsEscapeAndSymlinkTraversal`, `TestPrefetchSuppressesPausedAndDisallowedSpaceNotes`.
- **I4 — Zero Fabricated Receipts Across Plugins:** Outbound replies reject unverified or synthetic `nektarr1.*` tokens.
  - Chokepoints: `nektar-hermes` (`verify_receipt_token`, `on_transform_llm_output`), `nektar-obsidian` (`RamSecretVault`, `formatLockedStub`).
  - Evidence: `TestOutboundReceiptGuard`, `TestNektarNativeToolsAndApprovalGate`, `TestCrossClientSeams_CodexClaudeObsidianHermes`.
- **I5 — Zero-Key Schema Abstention & Human-Gated Save:** Authoring abstains on questions/complex prose without AI, compiles simple blocks or guided DNF specs offline, never auto-arms rules, and gates **Save** on deterministic Mangle validation.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`, `BuildUnifiedRulesOverview`), `nektar/internal/server` (`App.Handler`).
  - Evidence: `TestUniversalRuleSchemaDNFAndAgentAgeAllTools`, `TestUniversalRuleRejectsBadJSONAndSemanticErrorsWithFixHint`, `TestRulesSchemaFastPathGuidedSpecAndBundle`.

## 5. Scope Boundaries & Operator Recovery

- **Owns:** MCP schemas/mux, CLI tree/exit codes, hook prefetch, `Hermes`/`Obsidian`/`localapp` contracts, UX Moments. **Must NOT touch:** encryption internals (`03`), `mangle-go` soundness (`04`), or WAL/custody (`05`).

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Agent skips recent notes (`Q1`) | `nektar doctor` (check hooks & active `Space`) | Restart editor once after `nektar setup`; match `--mainnet` vs `--testnet` on `nektar status`. |
| Valid action exits `2` (`REFUSED-POLICY`) | `nektar verify <receiptToken>` / stderr rule | Approve once in Control Panel/CLI or switch `Guardrail` vs `Strict` without stopping Nektar. |
