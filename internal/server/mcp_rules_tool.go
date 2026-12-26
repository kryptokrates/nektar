package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

const dockedWorkingMemoryMaxTier = 25

// MCPRulesEntry represents one zone-scoped fact or rule group inside `rules(entries=[...])`.
type MCPRulesEntry struct {
	Zone       string   `json:"zone,omitempty"`
	Tier       int      `json:"tier,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Domain     string   `json:"domain,omitempty"`
	Path       string   `json:"path,omitempty"`
	Atoms      []string `json:"atoms,omitempty"`
	Rules      []string `json:"rules,omitempty"`
	Annotation string   `json:"annotation,omitempty"`
}

// MCPRulesInput is the unified Memory-first Rules tool input (`rules`).
// It consolidates Rules inspection (`list|schema|state|transitions|export_json`) and authoring
// (`add_facts|add_rules`) under plain-English `zone` ("public" | "working_memory" | "locked_vault").
type MCPRulesInput struct {
	Action             string               `json:"action"`
	Space              string               `json:"space,omitempty"`
	Ledger             string               `json:"ledger,omitempty"`
	Shard              string               `json:"shard,omitempty"`
	Zone               string               `json:"zone,omitempty"`
	MaxZone            string               `json:"maxZone,omitempty"`
	Tier               int                  `json:"tier,omitempty"`
	MaxTier            *int                 `json:"maxTier,omitempty"`
	Kind               string               `json:"kind,omitempty"`
	Domain             string               `json:"domain,omitempty"`
	Path               string               `json:"path,omitempty"`
	Atoms              []string             `json:"atoms,omitempty"`
	Rules              []string             `json:"rules,omitempty"`
	Annotation         string               `json:"annotation,omitempty"`
	Entries            []MCPRulesEntry      `json:"entries,omitempty"`
	FactEntries        []MCPAssertFactEntry `json:"factEntries,omitempty"`
	RuleEntries        []MCPCommitRuleEntry `json:"ruleEntries,omitempty"`
	IncludeRules       bool                 `json:"includeRules,omitempty"`
	IncludeTransitions bool                 `json:"includeTransitions,omitempty"`
	KeyRing            map[string]any       `json:"keyRing,omitempty"`
	Anchor             bool                 `json:"anchor,omitempty"`
	Async              bool                 `json:"async,omitempty"`
	HubURL             string               `json:"hubUrl,omitempty"`
	OfferID            string               `json:"offerId,omitempty"`
	Title              string               `json:"title,omitempty"`
	Summary            string               `json:"summary,omitempty"`
	ILangSource        string               `json:"ilangSource,omitempty"`
	Spec               json.RawMessage      `json:"spec,omitempty"`
	Prose              string               `json:"prose,omitempty"`
	Scope              string               `json:"scope,omitempty"`
	Tunnel             bool                 `json:"tunnel,omitempty"`
	VerdictPriceSats   uint64               `json:"verdictPriceSats,omitempty"`
	Query              string               `json:"query,omitempty"`
	QueryAtom          string               `json:"queryAtom,omitempty"`
	QueryFacts         []string             `json:"queryFacts,omitempty"`
	MaxPriceSats       uint64               `json:"maxPriceSats,omitempty"`
	AllowPublicMemory  bool                 `json:"allowPublicMemory,omitempty"`
	MemorySpace        string               `json:"memorySpace,omitempty"`
}

// isExternalCapabilityOnlyCaller returns true for external BRC-104 capability bearers or
// unprivileged non-docked callers that must present an explicit holder-bound KeyRing.
func isExternalCapabilityOnlyCaller(auth CallerAuth) bool {
	return auth.IsCapabilityBearer || (!auth.IsOperator && !auth.IsDockedApp)
}

// isDockedWorkingMemoryCaller returns true for local IDE/assistant sessions authenticated via DockToken.
func isDockedWorkingMemoryCaller(auth CallerAuth) bool {
	return auth.IsDockedApp && !auth.IsOperator && !auth.IsCapabilityBearer
}

// isProtectedBootShieldShard identifies Rules guardrail shards that docked agents may read/adjudicate
// but never overwrite via MCP (preventing prompt-injected agents from weakening their own guardrails).
func isProtectedBootShieldShard(rawShard string) bool {
	s := strings.ToLower(strings.TrimSpace(rawShard))
	if s == "" {
		return false
	}
	return strings.HasPrefix(s, "__") || s == "governance" || s == "safety" || s == "default-shield"
}

func resolveJudgeZoneToTier(rawZone string, fallbackTier int) (int, error) {
	z := strings.ToLower(strings.TrimSpace(rawZone))
	switch z {
	case "":
		return fallbackTier, nil
	case "public":
		return 0, nil
	case "context", "working_memory", "working-memory", "working", "private":
		return dockedWorkingMemoryMaxTier, nil
	case "vault", "locked_vault", "locked-vault", "locked", "secrets", "secret":
		return 80, nil
	default:
		return 0, fmt.Errorf("invalid zone %q (hint: use \"public\", \"context\", or \"vault\")", rawZone)
	}
}

func resolveJudgeMaxZoneCap(ctx context.Context, rawMaxZone string, explicitMaxTier *int) (*int, error) {
	var tierPtr *int
	if strings.TrimSpace(rawMaxZone) != "" {
		t, err := resolveJudgeZoneToTier(rawMaxZone, dockedWorkingMemoryMaxTier)
		if err != nil {
			return nil, err
		}
		tierPtr = &t
	} else if explicitMaxTier != nil {
		cp := *explicitMaxTier
		tierPtr = &cp
	}

	auth, hasAuth := CallerAuthFromContext(ctx)
	if hasAuth && isDockedWorkingMemoryCaller(auth) {
		if tierPtr != nil && *tierPtr >= 80 {
			return nil, errors.New("ERR_LOCKED_VAULT_PROTECTED: docked agents are bounded to Context (hint: pass maxZone=\"context\" or run from a terminal with `nektar` CLI for Vault inspection)")
		}
		capped := dockedWorkingMemoryMaxTier
		if tierPtr != nil && *tierPtr >= 0 && *tierPtr < capped {
			capped = *tierPtr
		}
		return &capped, nil
	}
	return tierPtr, nil
}

// enforceJudgeWriteAccess is the single chokepoint governing Rules mutations across `rules`.
func enforceJudgeWriteAccess(ctx context.Context, toolLabel, shard string, tier int, kind string, anchorSpend bool) error {
	auth, hasAuth := CallerAuthFromContext(ctx)
	if !hasAuth || auth.IsOperator {
		return nil
	}
	if isExternalCapabilityOnlyCaller(auth) {
		return fmt.Errorf("ERR_OPERATOR_REQUIRED: %s requires operator or docked local agent authentication (hint: connect via `nektar setup` or pass OperatorToken)", toolLabel)
	}
	if strings.EqualFold(strings.TrimSpace(kind), "policy") {
		return errors.New("ERR_BOOT_SHIELD_LOCKED: global Rules PolicyDAG changes require human CLI (`nektar protect` / `nektar rules`) or operator authentication")
	}
	effShard := strings.TrimSpace(shard)
	if effShard == "" {
		effShard = "default"
	}
	if isProtectedBootShieldShard(effShard) {
		return fmt.Errorf("ERR_BOOT_SHIELD_LOCKED: Space %q is a protected Rules boot-shield shard (hint: author project/budget rules in a user Space such as \"project\" or \"finance\", or edit boot-shield rules from a terminal with `nektar protect` / `nektar rules`)", effShard)
	}
	if tier >= 80 || tier < 0 {
		return errors.New("ERR_LOCKED_VAULT_PROTECTED: docked agents may write Public or Context rules/facts (zone=\"public\" or \"context\"), never Vault")
	}
	if anchorSpend {
		return errors.New("ERR_OPERATOR_REQUIRED: explicit on-chain spend anchoring requires human CLI or operator authentication (0-sat Hub Clock Anchoring runs automatically)")
	}
	return nil
}

func validateDockedKeyRingNoVault(kr *lattice.KeyRing) error {
	if kr == nil {
		return nil
	}
	for _, g := range kr.Grants {
		for tier := range g.TierEpochSeeds {
			if tier >= 80 || tier < 0 {
				return errors.New("ERR_LOCKED_VAULT_PROTECTED: docked agents cannot unlock Vault Access Level via Clearance KeyRing")
			}
		}
		for _, tier := range g.Scope.AllowedTiers {
			if tier >= 80 || tier < 0 {
				return errors.New("ERR_LOCKED_VAULT_PROTECTED: docked agents cannot unlock Vault Access Level via Clearance KeyRing")
			}
		}
	}
	return nil
}

func (tb *Toolbox) issueDockedWorkingMemoryExportKeyRing(ctx context.Context, shard string) (*lattice.KeyRing, error) {
	if tb == nil || tb.mem == nil || tb.mem.Chain() == nil {
		return nil, errors.New("rules chain identity unavailable for scoped export")
	}
	now := time.Now().Unix()
	return tb.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: tb.mem.Chain().IdentityPubHex(),
		IssuedAt:        now,
		ExpiresAt:       now + 300,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:        shard,
			AllowedTiers: []int{0, dockedWorkingMemoryMaxTier},
		}},
	})
}

// ExecRules executes the unified Memory-first `rules` MCP tool.
func (tb *Toolbox) ExecRules(ctx context.Context, in MCPRulesInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		switch {
		case len(in.Atoms) > 0:
			act = "add_facts"
		case len(in.Rules) > 0:
			act = "add_rules"
		default:
			act = "list"
		}
	}
	if tb.IsStrictReadOnly() && (act == "add_facts" || act == "add_rules" || act == "draft_rule") {
		return nil, fmt.Errorf("%w: rules action %q is disabled under strict-readonly profile", errToolForbidden, act)
	}

	switch act {
	case "add_facts":
		tier, err := resolveJudgeZoneToTier(in.Zone, in.Tier)
		if err != nil {
			return nil, err
		}
		entries := make([]MCPAssertFactEntry, 0, len(in.Entries))
		for i, e := range in.Entries {
			et, zErr := resolveJudgeZoneToTier(e.Zone, e.Tier)
			if zErr != nil {
				return nil, fmt.Errorf("entries[%d]: %w", i, zErr)
			}
			entries = append(entries, MCPAssertFactEntry{
				Tier:       et,
				Domain:     e.Domain,
				Path:       e.Path,
				Atoms:      e.Atoms,
				Annotation: e.Annotation,
			})
		}
		return tb.ExecAssertFact(ctx, MCPAssertFactInput{
			Space:      in.Space,
			Ledger:     in.Ledger,
			Shard:      in.Shard,
			Tier:       tier,
			Domain:     in.Domain,
			Path:       in.Path,
			Atoms:      in.Atoms,
			Annotation: in.Annotation,
			Entries:    entries,
			Anchor:     in.Anchor,
		})

	case "add_rules":
		tier, err := resolveJudgeZoneToTier(in.Zone, in.Tier)
		if err != nil {
			return nil, err
		}
		entries := make([]MCPCommitRuleEntry, 0, len(in.Entries))
		for i, e := range in.Entries {
			et, zErr := resolveJudgeZoneToTier(e.Zone, e.Tier)
			if zErr != nil {
				return nil, fmt.Errorf("entries[%d]: %w", i, zErr)
			}
			entries = append(entries, MCPCommitRuleEntry{
				Kind:   e.Kind,
				Tier:   et,
				Domain: e.Domain,
				Path:   e.Path,
				Rules:  e.Rules,
			})
		}
		return tb.ExecCommitRule(ctx, MCPCommitRuleInput{
			Space:   in.Space,
			Ledger:  in.Ledger,
			Shard:   in.Shard,
			Kind:    in.Kind,
			Tier:    tier,
			Domain:  in.Domain,
			Path:    in.Path,
			Rules:   in.Rules,
			Entries: entries,
			Anchor:  in.Anchor,
		})

	case "rule_schema", "universal_schema":
		return ilangpack.BuildSchemaMetadata()
	case "draft_rule":
		draftIn := judge.CreateRuleDraftInput{
			Space:       in.Space,
			Shard:       in.Shard,
			Scope:       in.Scope,
			Prose:       in.Prose,
			ILangSource: in.ILangSource,
			DraftedBy:   CallerLabelFromContext(ctx),
		}
		var normSpec *ilangpack.UniversalRuleSpec
		rawSpec := bytes.TrimSpace(in.Spec)
		if len(rawSpec) > 0 && !bytes.Equal(rawSpec, []byte("null")) {
			spec, fixHint, err := ilangpack.ParseAndValidateUniversalRuleJSON(rawSpec)
			if err != nil {
				return nil, fmt.Errorf("ERR_INVALID_RULE_SPEC: %w (fix: %s — call rules(action=\"rule_schema\") for the DNF JSON Schema)", err, fixHint)
			}
			defaultSpace := firstNonEmpty(strings.TrimSpace(in.Space), strings.TrimSpace(in.Shard), "personal")
			card, compileHint, cErr := ilangpack.CompileUniversalRule(spec, ilangpack.CompileSpecOptions{DefaultSpace: defaultSpace})
			if cErr != nil {
				return nil, fmt.Errorf("ERR_INVALID_RULE_SPEC: %w (fix: %s)", cErr, compileHint)
			}
			if card == nil || !card.ReadyToSave {
				return nil, fmt.Errorf("ERR_NOT_A_RULE: %s", firstNonEmpty(compileHint, "Set isRule=true to queue an enforceable rule draft."))
			}
			normSpec = &spec
			draftIn.ILangSource = card.ILangSource
			draftIn.Prose = firstNonEmpty(strings.TrimSpace(in.Prose), spec.Title, card.Title)
			draftIn.Scope = firstNonEmpty(strings.TrimSpace(in.Scope), card.Scope)
			draftIn.Space = firstNonEmpty(strings.TrimSpace(in.Space), strings.TrimSpace(in.Shard), spec.Space)
			if draftIn.Scope == "system" && draftIn.Shard == "" && draftIn.Space == "" {
				draftIn.Shard = "safety"
			}
		}
		draft, err := tb.mem.CreateRuleDraft(ctx, draftIn)
		if err != nil {
			return nil, err
		}
		resp := map[string]any{
			"ok":    true,
			"draft": draft,
			"note":  "Queued as pending draft for human confirmation in Needs You (not armed yet).",
		}
		if normSpec != nil {
			resp["spec"] = normSpec
		}
		return resp, nil
	case "list_drafts":
		drafts := tb.mem.ListRuleDrafts("pending")
		return map[string]any{"ok": true, "count": len(drafts), "drafts": drafts}, nil
	default:
		maxT, err := resolveJudgeMaxZoneCap(ctx, in.MaxZone, in.MaxTier)
		if err != nil {
			return nil, err
		}
		return tb.ExecLedger(ctx, MCPLedgerInput{
			Action:             act,
			Space:              in.Space,
			Ledger:             in.Ledger,
			Shard:              in.Shard,
			MaxTier:            maxT,
			IncludeRules:       in.IncludeRules,
			IncludeTransitions: in.IncludeTransitions,
			FactEntries:        in.FactEntries,
			RuleEntries:        in.RuleEntries,
			KeyRing:            in.KeyRing,
			Async:              in.Async,
			HubURL:             in.HubURL,
			OfferID:            in.OfferID,
			Title:              in.Title,
			Summary:            in.Summary,
			Tunnel:             in.Tunnel,
			VerdictPriceSats:   in.VerdictPriceSats,
			Query:              in.Query,
			QueryAtom:          in.QueryAtom,
			QueryFacts:         in.QueryFacts,
			MaxPriceSats:       in.MaxPriceSats,
			AllowPublicMemory:  in.AllowPublicMemory,
			MemorySpace:        in.MemorySpace,
		})
	}
}

func (tb *Toolbox) callRulesTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecRules)
}
