package capmanifest

import (
	"fmt"
	"strings"
)

// Canonical Nektar BRC-179 capability IDs (`nektar.<surface>.<method>`).
// Per BRC-179 §15 ("Absence is protection"), raw wallet private-key custody internals
// (`internal/wallet` WIF/key generation/raw signing) are deliberately ABSENT from this inventory.
const (
	// Glass Wall Robot Judge MCP surface (`nektar.judge-mcp.*`).
	CapMCPAdjudicate     = "nektar.judge-mcp.adjudicate"
	CapMCPVerify         = "nektar.judge-mcp.verify"
	CapMCPAssertFact     = "nektar.judge-mcp.assert_fact"
	CapMCPCommitRule     = "nektar.judge-mcp.commit_rule"
	CapMCPLedgerRead     = "nektar.judge-mcp.ledger_read"
	CapMCPLedgerAnchor   = "nektar.judge-mcp.ledger_anchor"
	CapMCPLedgerKeyRing  = "nektar.judge-mcp.ledger_keyring"
	CapMCPLedgerAuto     = "nektar.judge-mcp.ledger_automaton"
	CapMCPNetwork        = "nektar.judge-mcp.network"
	CapMCPNode           = "nektar.judge-mcp.node"
	CapMCPSecurity       = "nektar.judge-mcp.security"
	CapMCPStore          = "nektar.judge-mcp.store"
	CapMCPRecallLegacy   = "nektar.judge-mcp.recall"
	CapMCPRememberLegacy = "nektar.judge-mcp.remember"
	CapMCPAnswerLegacy   = "nektar.judge-mcp.groundedAnswer"
	CapMCPMemoryLegacy   = "nektar.judge-mcp.memory"

	// Gate 2 2-of-2 Spend Vault & BRC-181 Spend Policy HTTP surface (`nektar.vault-http.*`).
	CapVaultGet            = "nektar.vault-http.get"
	CapVaultList           = "nektar.vault-http.list"
	CapVaultPropose        = "nektar.vault-http.propose"
	CapVaultCosign         = "nektar.vault-http.cosign"
	CapVaultCreate         = "nektar.vault-http.create"
	CapVaultRetryAutomaton = "nektar.vault-http.retry_automaton"
	CapVaultPolicyStatus   = "nektar.vault-http.policy_status"
	CapVaultPolicyAttach     = "nektar.vault-http.policy_attach"
	CapVaultPolicySignAttach = "nektar.vault-http.policy_sign_attach"
	CapVaultPolicyFreeze     = "nektar.vault-http.policy_freeze"
	CapVaultPolicyUnfreeze   = "nektar.vault-http.policy_unfreeze"
	CapVaultReconcile        = "nektar.vault-http.reconcile"
	CapEscalationList        = "nektar.vault-http.escalation_list"
	CapEscalationDecide      = "nektar.vault-http.escalation_decide"

	// Opt-in BRC-181 isolated autonomous BRC-100 createAction surface (`nektar.agent-wallet.*`).
	CapAgentWalletCreateAction = "nektar.agent-wallet.create_action"

	// Unified Console same-origin loopback companion proxy (`nektar.companion-http.*`).
	CapCompanionProxy = "nektar.companion-http.proxy"

	// Glass Wall Just-in-Time Door Gate & Anti-Replay Floor HTTP surface (`nektar.door-http.*`).
	CapDoorAdjudicate        = "nektar.door-http.adjudicate"
	CapDoorHandoffSeqAdvance = "nektar.door-http.handoff_seq_advance"
)

// Build-pinned BRC-179 SHA-256 fingerprints for Nektar's canonical exposure profiles.
// Updating any capability's ID, tier, or enabled state changes these fingerprints and
// intentionally breaks CI until reviewed and explicitly re-pinned.
const (
	PinnedFingerprintStrictReadOnly = "7244ab33b6cb00cdcdfca815c7f30526c6665d265fd3e2a70f5350d75f9db795"
	PinnedFingerprintJudge          = "305c32f6d0e2a02c06751c1ffd0c5fff84659129b9ef671a2f5c586e6037b803"
	PinnedFingerprintOperator       = "b47dedfae1399438c5a0496d554f0cada9ffb56bc412f25d9ae2688708e756d1"
)

func boolRef(v bool) *bool { return &v }

// BaseNektarCapabilities returns the complete declared Nektar capability inventory with
// pure BRC-179 tier defaults (allow = null; ONLY READ and VERIFY enabled).
func BaseNektarCapabilities() []Capability {
	return []Capability{
		// Judge MCP surface
		{ID: CapMCPAdjudicate, Product: "nektar", Surface: "judge-mcp", Method: "adjudicate", Tier: TierVerify, Description: "Pure keyless CLKA/GGM Robot Judge adjudication emitting PROVEN/DENIED/UNPROVABLE proofs.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPVerify, Product: "nektar", Surface: "judge-mcp", Method: "verify", Tier: TierVerify, Description: "Offline verification of AuditBundles, nektarr1.* tokens, and signed Law Book .zip archives.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPAssertFact, Product: "nektar", Surface: "judge-mcp", Method: "assert_fact", Tier: TierOps, Description: "Commit typed ground Mangle atoms and CanonicalAssertions into a Law Book.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPCommitRule, Product: "nektar", Surface: "judge-mcp", Method: "commit_rule", Tier: TierOps, Description: "Commit stratified Horn clauses or v2 PolicyDAG rules into a Law Book.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPLedgerRead, Product: "nektar", Surface: "judge-mcp", Method: "ledger_read", Tier: TierRead, Description: "Inspect Law Book roots, transitions, domain DAG, export .zip, or export InstanceDAG.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPLedgerAnchor, Product: "nektar", Surface: "judge-mcp", Method: "ledger_anchor", Tier: TierSpend, Description: "Anchor a Law Book shard batch on BSV via NektarAnchor.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPLedgerKeyRing, Product: "nektar", Surface: "judge-mcp", Method: "ledger_keyring", Tier: TierCrypto, Description: "Issue signed GGM KeyRings, rotate lattice epochs, or set domain/counterparty edges.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPLedgerAuto, Product: "nektar", Surface: "judge-mcp", Method: "ledger_automaton", Tier: TierSpend, Description: "Deploy, step, or halt L1 NektarAutomaton covenants.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPNetwork, Product: "nektar", Surface: "judge-mcp", Method: "network", Tier: TierNetwork, Description: "Discover or join/leave LightBSV Hubs and claim/resolve bfinger handles.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPNode, Product: "nektar", Surface: "judge-mcp", Method: "node", Tier: TierAdmin, Description: "Inspect node status, wallet funding, approvals, and diagnostics.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPSecurity, Product: "nektar", Surface: "judge-mcp", Method: "security", Tier: TierIdentity, Description: "Manage Borg groups, CLKA clearances, PolicyDAG dry-runs, and key rotation/revocation.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPStore, Product: "nektar", Surface: "judge-mcp", Method: "store", Tier: TierSpend, Description: "Publish/order/complete signed Law Book DisclosureSale listings.", GroundedIn: "internal/server/tools_judge.go"},
		{ID: CapMCPRecallLegacy, Product: "nektar", Surface: "judge-mcp", Method: "recall", Tier: TierRead, Description: "Legacy lexical recall tool.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPRememberLegacy, Product: "nektar", Surface: "judge-mcp", Method: "remember", Tier: TierOps, Description: "Legacy fact commit tool.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPAnswerLegacy, Product: "nektar", Surface: "judge-mcp", Method: "groundedAnswer", Tier: TierVerify, Description: "Legacy grounded verification tool.", GroundedIn: "internal/server/mcp.go"},
		{ID: CapMCPMemoryLegacy, Product: "nektar", Surface: "judge-mcp", Method: "memory", Tier: TierOps, Description: "Legacy VCS space management tool.", GroundedIn: "internal/server/mcp.go"},

		// Gate 2 Spend Vault & BRC-181 Policy HTTP surface
		{ID: CapVaultGet, Product: "nektar", Surface: "vault-http", Method: "get", Tier: TierRead, Description: "Inspect a 2-of-2 BSV Spend Vault record.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultList, Product: "nektar", Surface: "vault-http", Method: "list", Tier: TierRead, Description: "List persisted 2-of-2 BSV Spend Vaults.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPropose, Product: "nektar", Surface: "vault-http", Method: "propose", Tier: TierRead, Description: "Build an unsigned 1-input 2-of-2 spend proposal and BIP-143 sighash.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultCosign, Product: "nektar", Surface: "vault-http", Method: "cosign", Tier: TierSpend, Description: "Enforce BRC-181 spend policy + Mangle PROVEN adjudication and co-sign 2-of-2 vault spend.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultCreate, Product: "nektar", Surface: "vault-http", Method: "create", Tier: TierAdmin, Description: "Create and fund a non-custodial 2-of-2 BSV Spend Vault.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultRetryAutomaton, Product: "nektar", Surface: "vault-http", Method: "retry_automaton", Tier: TierOps, Description: "Replay queued PendingAutomatonSteps after a vault spend broadcast.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPolicyStatus, Product: "nektar", Surface: "vault-http", Method: "policy_status", Tier: TierRead, Description: "Inspect BRC-181 allowance ledger counters, freeze state, and stale reservations.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPolicyAttach, Product: "nektar", Surface: "vault-http", Method: "policy_attach", Tier: TierAdmin, Description: "Attach or supersede a signed BRC-181 PolicyRecord on a vault or agent account.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPolicySignAttach, Product: "nektar", Surface: "vault-http", Method: "policy_sign_attach", Tier: TierAdmin, Description: "Diff, sign inside internal/wallet, and attach or supersede a BRC-181 PolicyRecord on a vault.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPolicyFreeze, Product: "nektar", Surface: "vault-http", Method: "policy_freeze", Tier: TierAdmin, Description: "Immediately freeze an autonomous spend allowance (kill switch).", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultPolicyUnfreeze, Product: "nektar", Surface: "vault-http", Method: "policy_unfreeze", Tier: TierAdmin, Description: "Attended operator unfreeze of a frozen BRC-181 allowance.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapVaultReconcile, Product: "nektar", Surface: "vault-http", Method: "reconcile", Tier: TierOps, Description: "Check chain status and reconcile an uncertain BRC-181 reservation.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapEscalationList, Product: "nektar", Surface: "vault-http", Method: "escalation_list", Tier: TierRead, Description: "List sanitized BRC-181 attended escalation referrals without exposing raw KeyRing seeds.", GroundedIn: "internal/server/http_vault.go"},
		{ID: CapEscalationDecide, Product: "nektar", Surface: "vault-http", Method: "escalation_decide", Tier: TierAdmin, Description: "Approve (Check-1 re-entry) or decline an attended BRC-181 spend escalation.", GroundedIn: "internal/server/http_vault.go"},

		// Opt-in BRC-181 isolated agent BRC-100 headless createAction surface (default-off SPEND tier)
		{ID: CapAgentWalletCreateAction, Product: "nektar", Surface: "agent-wallet", Method: "create_action", Tier: TierSpend, Description: "Headless BRC-100 createAction bounded by an isolated BRC-181 signed PolicyRecord.", GroundedIn: "internal/memory/autonomous_spend.go"},

		// Unified Console loopback companion proxy to headless nektar-memory
		{ID: CapCompanionProxy, Product: "nektar", Surface: "companion-http", Method: "proxy", Tier: TierOps, Description: "Same-origin operator-authenticated loopback proxy from the unified Console to headless nektar-memory.", GroundedIn: "internal/server/http_companion_proxy.go"},

		// Glass Wall Just-in-Time Door Gate & Anti-Replay Floor HTTP surface
		{ID: CapDoorAdjudicate, Product: "nektar", Surface: "door-http", Method: "adjudicate", Tier: TierIdentity, Description: "Zero-trusted-boolean Mangle + BRC-100 signed ::PROGRESS + Top-Door ESCALATE adjudication for bsecret:// doors.", GroundedIn: "internal/server/http_doors_gate.go"},
		{ID: CapDoorHandoffSeqAdvance, Product: "nektar", Surface: "door-http", Method: "handoff_seq_advance", Tier: TierOps, Description: "Monotonically advance the Judge's handoff_seq anti-replay floor and pin the Space owner provenance key.", GroundedIn: "internal/server/http_doors_gate.go"},
	}
}

// LedgerActionCapability maps a `ledger` MCP sub-action to its exact BRC-179 capability ID.
func LedgerActionCapability(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", "list", "state", "schema", "transitions", "export_zip", "instance_dag", "get_domains", "automaton_get", "discover_offers", "offer_manifest":
		return CapMCPLedgerRead
	case "anchor", "publish_offer", "revoke_offer", "deploy_rulebook":
		return CapMCPLedgerAnchor
	case "issue_keyring", "rotate_epoch", "set_domains", "set_counterparty":
		return CapMCPLedgerKeyRing
	case "automaton_deploy", "automaton_step", "automaton_halt":
		return CapMCPLedgerAuto
	default:
		// Unknown sub-action deliberately maps to an undeclared ID -> DENY_UNKNOWN (fail-closed).
		return "nektar.judge-mcp.ledger_unknown_" + strings.ToLower(strings.TrimSpace(action))
	}
}

// MCPToolCapability maps an MCP tool name to its BRC-179 capability ID.
func MCPToolCapability(toolName string) string {
	switch strings.TrimSpace(toolName) {
	case "adjudicate":
		return CapMCPAdjudicate
	case "verify":
		return CapMCPVerify
	case "assert_fact":
		return CapMCPAssertFact
	case "commit_rule":
		return CapMCPCommitRule
	case "ledger":
		return CapMCPLedgerRead
	case "network":
		return CapMCPNetwork
	case "node":
		return CapMCPNode
	case "security":
		return CapMCPSecurity
	case "store":
		return CapMCPStore
	case "recall":
		return CapMCPRecallLegacy
	case "remember":
		return CapMCPRememberLegacy
	case "groundedAnswer":
		return CapMCPAnswerLegacy
	case "memory":
		return CapMCPMemoryLegacy
	default:
		return "nektar.judge-mcp." + strings.TrimSpace(toolName)
	}
}

// BuiltinManifestForProfile builds one of Nektar's canonical BRC-179 manifests and returns
// both the manifest and its expected build-pinned fingerprint.
// Supported profiles:
//   - "strict-readonly" (pure BRC-179 tier defaults: READ + VERIFY only)
//   - "judge" (default 5-tool Glass Wall + Gate 2 vault operator overlay)
//   - "operator" (full operator overlay including network/node/security/store/agent-wallet)
func BuiltinManifestForProfile(profile string) (*Manifest, string, error) {
	base, err := NewManifest("0.1.0", "Nektar Robot Judge BRC-179 capability manifest", BaseNektarCapabilities())
	if err != nil {
		return nil, "", err
	}
	prof := strings.ToLower(strings.TrimSpace(profile))
	if prof == "" {
		prof = "judge"
	}
	switch prof {
	case "strict-readonly", "readonly", "verify-only":
		// Disable legacy memory tools explicitly so strict-readonly exposes strictly Judge READ/VERIFY + Vault READ.
		m, err := base.ApplyOverlay(map[string]*bool{
			CapMCPRecallLegacy: boolRef(false),
			CapMCPAnswerLegacy: boolRef(false),
		})
		if err != nil {
			return nil, "", err
		}
		return m, PinnedFingerprintStrictReadOnly, nil
	case "judge":
		m, err := base.ApplyOverlay(map[string]*bool{
			CapMCPAssertFact:       boolRef(true),
			CapMCPCommitRule:       boolRef(true),
			CapMCPLedgerAnchor:     boolRef(true),
			CapMCPLedgerKeyRing:    boolRef(true),
			CapMCPLedgerAuto:       boolRef(true),
			CapMCPRememberLegacy:   boolRef(true),
			CapMCPMemoryLegacy:     boolRef(true),
			CapVaultCosign:         boolRef(true),
			CapVaultCreate:         boolRef(true),
			CapVaultRetryAutomaton: boolRef(true),
			CapVaultPolicyAttach:     boolRef(true),
			CapVaultPolicySignAttach: boolRef(true),
			CapVaultPolicyFreeze:     boolRef(true),
			CapVaultPolicyUnfreeze:   boolRef(true),
			CapVaultReconcile:        boolRef(true),
			CapEscalationDecide:      boolRef(true),
			CapCompanionProxy:        boolRef(true),
			CapDoorAdjudicate:        boolRef(true),
			CapDoorHandoffSeqAdvance: boolRef(true),
		})
		if err != nil {
			return nil, "", err
		}
		return m, PinnedFingerprintJudge, nil
	case "operator", "agent", "memory":
		m, err := base.ApplyOverlay(map[string]*bool{
			CapMCPAssertFact:           boolRef(true),
			CapMCPCommitRule:           boolRef(true),
			CapMCPLedgerAnchor:         boolRef(true),
			CapMCPLedgerKeyRing:        boolRef(true),
			CapMCPLedgerAuto:           boolRef(true),
			CapMCPNetwork:              boolRef(true),
			CapMCPNode:                 boolRef(true),
			CapMCPSecurity:             boolRef(true),
			CapMCPStore:                boolRef(true),
			CapMCPRememberLegacy:       boolRef(true),
			CapMCPMemoryLegacy:         boolRef(true),
			CapVaultCosign:             boolRef(true),
			CapVaultCreate:             boolRef(true),
			CapVaultRetryAutomaton:     boolRef(true),
			CapVaultPolicyAttach:       boolRef(true),
			CapVaultPolicySignAttach:   boolRef(true),
			CapVaultPolicyFreeze:       boolRef(true),
			CapVaultPolicyUnfreeze:     boolRef(true),
			CapVaultReconcile:          boolRef(true),
			CapEscalationDecide:        boolRef(true),
			CapAgentWalletCreateAction: boolRef(true),
			CapCompanionProxy:          boolRef(true),
			CapDoorAdjudicate:          boolRef(true),
			CapDoorHandoffSeqAdvance:   boolRef(true),
		})
		if err != nil {
			return nil, "", err
		}
		return m, PinnedFingerprintOperator, nil
	default:
		return nil, "", fmt.Errorf("%w: unsupported BRC-179 profile %q", ErrManifestStructural, profile)
	}
}
