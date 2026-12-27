---
subsystem: nektar/internal/{server,cli,connprobe} + nektar/cmd/nektar + nektar-memory/internal/{server,hooks,dock} + nektar-frontend/localapp + nektar-obsidian
altitude: L2-behavioral
status: calibrated
owner: founder
updated: 2026-12-27
---

# Client Surfaces: MCP, CLI, Control Panel, Hooks & UX Gates

*Human and AI interface contract. Glossary: [`00` §5](00-product-thesis.md#5-canonical-glossary); blueprint: [`01`](01-system-blueprint.md).*

## 1. Goal & Persona Moment Routing

Expose one wallet-free **Memory & Rules** surface across IDEs, 24/7 assistants, Control Panel, and CLI — without crypto noise or prompt bloat.

| Surface | User Moment | Must Answer Immediately | Must Quarantine / Omit |
|---|---|---|---|
| `site/index.html`, top `README.md` | **A0–A4** (60s trust gate) | Keep/retire/recall decisions, local privacy, \$0 + `.md` exit + `nektar demo -open`, offline proof checks | Wire integers (`0`/`25`/`80`), BSV jargon, wallets |
| CLI, 9-tool MCP, hooks, `localapp`, `docs/GUIDE.md` | **Q1–Q7** (daily loop) | Hook liveness (`Q1`), drift/decay/5m `undo` + `::EXCLUDE` (`Q2`), active `Space` (`Q3`), **Vault** (`[!LOCK]` + Doors, `Q4`), `<140 ms` / `<1,800 B` subgraph (`Q5`), 10s rule diagnosis (`Q6`), `share -preview` (`Q7`) | Wallet prompts, transcript dumps, raw Datalog |
| `handoff`, `/docs#licensing` | **C1–C3** (licensing) | `Shared` vs `KeptPrivate` preview (`C1`), addressed `MemoryPacket` + `PaymentCommitment` + `Origin` (`C2`), epoch `KeyRing` + `O(1)` rotation (`C3`) | Hosted paywalls, `.zip` sales, **Vault** exports |

## 2. Unified 9-Tool MCP (`nektar mcp`)

`nektar mcp` multiplexes **Memory** and **Rules** over stdio into **9 compact tools** (routing `verify` to **Rules**). Unknown profiles fail closed to `strict-readonly` (`rules`, `adjudicate`, `verify`).

| Tool | Role | Defaults & Safety Caps |
|---|---|---|
| `remember` | Save note / `::EXCLUDE` | `space="personal"`, `zone="context"`, `branch="main"`; binds `cwd`; siphons `> [!LOCK]` to **Vault**. |
| `recall` | Search or sweep Spaces | `mode="focused"` (default Top-K RRF + `<2 ms` Drift) or `mode="exhaustive"` (snapshot-pinned `setDigest`, byte-budgeted `cursor`, `"k/K"` `partition`, lexical `unmatchedRefs`); filters by `stratum` (`primary`\|`verified`\|`agent`\|`all`) + `includeAnnotations`. |
| `groundedAnswer` | Verify cited claims | Requires `claims[].citations[]` (`space`, `seq`); optional `sweepScope` fails closed (`incomplete_sweep` / `epistemic_stratum_mismatch`) unless 100% of active set was swept, binding `SweepCoverageProof` into `nektarr1.*`. |
| `spaces` | Manage Spaces, UI & projections | `list`, `fragments`, `lineage`, `explore`, `read`, `log`, `branches`, `branch`, `diff`, `merge`, `tag`, `tags`, `graph`, `backlinks`, `sessions`, `promote_session`, `pin_authority`, `ingest`, `materialize` (`Unseal=false`), `rpc` (A2UI v1.0 + MCP Apps UI). |
| `hygiene` | Health, `undo`, dead-ends & sync | Default `summary`; `ruled_out_candidates`, `verify_workspace`, 5m `undo`/`list_undo`, `confirm`/`refute`/`forget`, `consolidate`, `doors`, `clients`, `audit` (`<=100`), `sync`. |
| `handoff` | `MemoryPacket`s & `KeyRing`s | `share`/`share_preview`/`adopt` (`recipientPubHex`, `paymentCommitment`), `boot_packet`/`paste_packet`/`handoff_review`, `promote_to_judge`, `issue_keyring`/`list_keyrings`/`revoke_keyring`/`simulate_view`/`rotate_epoch`. |
| `rules` | Inspect, author & export Rules | Default `list` (`add_facts`/`add_rules`; base bans in `public`); `export_json` emits `nektar-lawbook/json`; docked cap `context`. |
| `adjudicate` | Deterministic checks (`1..32`) | Query + `<=32` temp `input_*`/`req_*`/`case_*` `queryFacts`; returns `PROVEN`/`DENIED`/`UNPROVABLE` + `receiptToken` + `truthNote`. |
| `verify` | Offline proof & subgraph checks | Verifies `nektarr1.*`/`nektarp1.*`, PR Markdown, `.receipt.json`, `nektar-lawbook/json`, `MemoryPacket`, `instance_dag`, `freshness_*`. |

## 3. CLI, Exit Codes, Control Panel & Selective Hooks

- **Frozen CLI:** `nektar --help` caps top-level entries at 18: 7 verbs (`setup`, `up`, `down`, `ask`, `remember`, `verify`, `status`) + 3 groups (`memory`, `rules`, `system`); operator commands behind `--help-all`.
- **Exit Codes:** `0` Success (`Cursor`/`Gemini` JSON-deny) · `1` I/O error · `2` `REFUSED-POLICY` / bad CLI arg · `3` `REFUSED-SIG`/`BUMP`/`TRAJECTORY`/`TRUNCATED-TRAJECTORY`/`RETRACTED`/`TAMPERED`/`REPLAY`/`PARSE`/`NETWORK`/`REORGED-BRANCH` · `4` `REFUSED-UNTRUSTED` signer/root mismatch.
- **Control Panel Two-Pane Rules:** `localapp` (tray idle, `cwd` auto-pin, wallet-free primary tabs; `Wallet` under `⋯`) splits **Rules** into two panes: left `35 ms` **Typeahead Composer & Visualizer** underlines triggered words (**Who** amber, **Condition** sky-blue, **Blocked** red, **Where** violet) across 1-hop, parallel, and chained circuits (`Who → Hops 1…N → Nektar → Blocked/Allowed`), hiding Mangle; right lists **Active Rules** (**Import / Export** `nektar-ruleset/v1` + `nektar-lawbook/json`).
- **Selective Hooks, `Hermes` & `Obsidian`:** Pre-prompt hooks cap at `140 ms` / `1,800` bytes (fail-open), pulling active `cwd`/symbol fragments + `::EXCLUDE` warnings while hiding `STALE`/`AGED_OUT`/paused Spaces; `Stop`/`PreCompact` auto-promotes verified sessions into 5m `undo`. `Hermes` blocks unverified `nektarr1.*`; `Obsidian` unlocks `{{NEKTAR_LOCK:...}}` only in RAM.

## 4. Hard Invariants

- **I1 — Fail-Closed MCP Profile & Docked Access-Level Ceiling:** Unknown MCP profiles expose read-only tools only; docked clients never access `vault` (`80`) or unsealed projections.
  - Chokepoints: `nektar/internal/server` (`NewMCPServerForClient`), `nektar-memory/internal/server` (`NewMCPServerForClient`).
  - Evidence: `TestStdioBridgeUnifiedCompanionMultiplexing`, `TestRunStdioBridgeReconnectKeepsDockedClientClearance`, `TestNoLegacyTerminologyInMCPSchemasAndRuntimeHints`.
- **I2 — Boiled-Down Wallet-Free Default CLI:** Default `nektar --help` hides off-thesis (`vault`, `automaton`) and operator/wallet commands.
  - Chokepoints: `nektar/internal/cli` (`NewRootCmd`).
  - Evidence: `TestArchDefaultCLIHeadlineWedgeFrozen`, `TestQuietSteveJobsOutputDiet`, `TestCobraNounVerbTreeAndHiddenCompatAliases`.
- **I3 — Bounded `<140 ms` Selective Prefetch & Verified Work Promotion:** Hooks enforce symlink/Space isolation, inject `::EXCLUDE` warnings within `1,800` bytes, and auto-promote only trajectory-verified sessions.
  - Chokepoints: `nektar-memory/internal/hooks` (`NewRunner`, `ReadWorkspaceFileSafe`, `RedactAndClassifyBytes`, `InProcessBackend.AutoPromoteSession`).
  - Evidence: `TestTier1HookRunnerPrePostSecretGuardAndStopDirectives`, `TestOpenRootRejectsEscapeAndSymlinkTraversal`, `TestPrefetchSuppressesPausedAndDisallowedSpaceNotes`, `TestRuledOutPreHookBudgetAndDedup`, `TestAutoPromoteCompletedWorkAndAgentBRecall`.
- **I4 — Zero Fabricated Receipts:** Outbound replies and hooks reject unverified or synthetic `nektarr1.*` tokens, and vault placeholders unlock only in RAM.
  - Chokepoints: `nektar-memory/internal/hooks` (`Runner`), `nektar/internal/verifycore` (`VerifyToken`), `nektar-obsidian` (`RamSecretVault`, `formatLockedStub`).
  - Evidence: `TestTier1HookRunnerPrePostSecretGuardAndStopDirectives`, `TestCrossClientSeams_CodexClaudeObsidianHermes`.
- **I5 — Zero-Key Schema Abstention & Human-Gated Save:** Authoring abstains on complex prose without AI, compiles simple blocks or DNF specs offline, never auto-arms, and gates **Save** on Mangle validation.
  - Chokepoints: `nektar/internal/ilangpack` (`EvaluateRuleTypeahead`, `BuildUnifiedRulesOverview`), `nektar/internal/server` (`App.Handler`).
  - Evidence: `TestUniversalRuleSchemaDNFAndAgentAgeAllTools`, `TestUniversalRuleRejectsBadJSONAndSemanticErrorsWithFixHint`, `TestRulesSchemaFastPathGuidedSpecAndBundle`.

## 5. Scope Boundaries & Operator Recovery

- **Owns:** MCP schemas/mux, CLI/exit codes, hook prefetch & promotion, `Hermes`/`Obsidian`/`localapp`, UX Moments. **Must NOT touch:** encryption (`03`), `mangle-go` (`04`), or WAL/custody (`05`).

| Observable Symptom | Diagnostic Command | Safe Recovery |
|---|---|---|
| Agent skips recent notes (`Q1`) | `nektar doctor` (check hooks & active `Space`) | Restart editor once after `nektar setup`; match `--mainnet` vs `--testnet` on `nektar status`. |
| Valid action exits `2` (`REFUSED-POLICY`) | `nektar verify <receiptToken>` / stderr rule | Approve once in Control Panel/CLI or switch `Guardrail` vs `Strict` without stopping Nektar. |
