package judge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/render"
)

const (
	kindRuleDraft = "rule-draft"
	maxRuleDrafts = 50
)

// RuleDraft aliases ilangpack.RuleDraft for judge and server callers.
type RuleDraft = ilangpack.RuleDraft

// CreateRuleDraftInput configures queueing a deterministic iLang rule draft for human review.
type CreateRuleDraftInput struct {
	Shard       string `json:"shard,omitempty"`
	Space       string `json:"space,omitempty"`
	Scope       string `json:"scope,omitempty"` // "system" | "space"
	Prose       string `json:"prose,omitempty"`
	ILangSource string `json:"ilangSource"`
	DraftedBy   string `json:"draftedBy,omitempty"`
	Lang        string `json:"lang,omitempty"`
}

// CommitILangRuleInput compiles and arms an owner-approved iLang rule directly into :18420.
type CommitILangRuleInput struct {
	Shard         string `json:"shard,omitempty"`
	Space         string `json:"space,omitempty"`
	Scope         string `json:"scope,omitempty"` // "system" | "space"
	TemplateKind  string `json:"templateKind,omitempty"`
	TargetPattern string `json:"targetPattern,omitempty"`
	ILangSource   string `json:"ilangSource"`
	Lang          string `json:"lang,omitempty"`
}

// RuleDraftDecisionResult summarizes approving, dismissing, or directly arming an iLang rule.
type RuleDraftDecisionResult struct {
	OK             bool                     `json:"ok"`
	Draft          *RuleDraft               `json:"draft,omitempty"`
	CustomRule     *OwnerCustomRule         `json:"customRule,omitempty"`
	Shard          string                   `json:"shard"`
	PolicyRoot     string                   `json:"policyRoot,omitempty"`
	RulesRoot      string                   `json:"rulesRoot,omitempty"`
	RuleCount      int                      `json:"ruleCount"`
	ExplainedRules []render.RuleExplanation `json:"explainedRules,omitempty"`
}

func (s *Service) loadRuleDrafts() []RuleDraft {
	if s == nil || s.db == nil {
		return nil
	}
	frags, err := s.db.ListFragments(PoliciesShard)
	if err != nil {
		return nil
	}
	byID := make(map[string]RuleDraft)
	var order []string
	for _, f := range frags {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env struct {
			Kind  string    `json:"kind"`
			Draft RuleDraft `json:"draft"`
		}
		if json.Unmarshal(f.Data, &env) != nil || env.Kind != kindRuleDraft || env.Draft.ID == "" {
			continue
		}
		if _, seen := byID[env.Draft.ID]; !seen {
			order = append(order, env.Draft.ID)
		}
		byID[env.Draft.ID] = env.Draft
	}
	out := make([]RuleDraft, 0, len(order))
	for _, id := range slices.Backward(order) {
		out = append(out, byID[id])
		if len(out) >= maxRuleDrafts {
			break
		}
	}
	return out
}

func (s *Service) saveRuleDraftEvent(ctx context.Context, draft RuleDraft) error {
	if s == nil {
		return errors.New("judge: service unavailable")
	}
	_, _, err := s.CommitSystemAuditRecord(ctx, PoliciesShard, kindRuleDraft, map[string]any{
		"kind": kindRuleDraft, "draft": draft,
	}, false)
	return err
}

// CreateRuleDraft validates an agent- or human-drafted iLang rule deterministically and queues it as pending.
func (s *Service) CreateRuleDraft(ctx context.Context, in CreateRuleDraftInput) (*RuleDraft, error) {
	src := strings.TrimSpace(in.ILangSource)
	if src == "" {
		return nil, errors.New("ilangSource is required")
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = strings.TrimSpace(in.Space)
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope != "system" && scope != "space" {
		if sh == "" || sh == "safety" {
			scope = "system"
		} else {
			scope = "space"
		}
	}
	if sh == "" {
		sh = "safety"
	}
	unit, explained, err := ilangpack.CompileDraftPreview(sh, src, in.Lang)
	if err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(in.DraftedBy)
	if actor == "" {
		actor = "agent"
	}
	draft := RuleDraft{
		ID:                  ilangpack.NewRandomID("draft-"),
		Shard:               sh,
		Scope:               scope,
		Prose:               strings.TrimSpace(in.Prose),
		ILangSource:         ilangpack.SanitizeDraftSourceForAgent(src),
		DraftedBy:           actor,
		Status:              "pending",
		CompiledPolicyRules: unit.PolicyDAGRules,
		CompiledLawRules:    unit.AllLawBookRules(),
		ExplainedRules:      explained,
		CreatedAt:           time.Now().Unix(),
	}
	if err := s.saveRuleDraftEvent(ctx, draft); err != nil {
		return nil, err
	}
	return &draft, nil
}

// ListRuleDrafts returns queued iLang rule drafts filtered by status.
func (s *Service) ListRuleDrafts(statusFilter string) []RuleDraft {
	want := strings.ToLower(strings.TrimSpace(statusFilter))
	all := s.loadRuleDrafts()
	out := make([]RuleDraft, 0, len(all))
	for _, d := range all {
		if want == "" || strings.EqualFold(d.Status, want) {
			out = append(out, d)
		}
	}
	return out
}

// CommitOwnerILangRule deterministically compiles owner-confirmed iLang source and commits its clauses.
func (s *Service) CommitOwnerILangRule(ctx context.Context, in CommitILangRuleInput) (*RuleDraftDecisionResult, error) {
	if s == nil {
		return nil, errors.New("judge: service unavailable")
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = strings.TrimSpace(in.Space)
	}
	if sh == "" {
		sh = "safety"
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope == "" {
		if sh == "safety" {
			scope = "system"
		} else {
			scope = "space"
		}
	}
	unit, explained, err := ilangpack.CompileDraftPreviewForScope(sh, scope, in.ILangSource, in.Lang)
	if err != nil {
		return nil, err
	}
	ruleID := ilangpack.NewRandomID("crule_")
	targetShard := sh
	if scope == "system" {
		targetShard = "safety"
	}
	res := &RuleDraftDecisionResult{OK: true, Shard: targetShard, ExplainedRules: explained}
	var committedPolicy []string
	var guardedLaw []string
	if scope == "system" && len(unit.PolicyDAGRules) > 0 {
		dag, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Merge: true, Rules: unit.PolicyDAGRules})
		if pErr != nil {
			return nil, fmt.Errorf("commit policy rule: %w", pErr)
		}
		committedPolicy = append([]string(nil), unit.PolicyDAGRules...)
		res.PolicyRoot = dag.RootHex()
		res.RuleCount = len(committedPolicy)
	} else {
		guardedLaw = ilangpack.AttachCustomRuleRevocationGuard(unit.AllLawBookRules(), ruleID)
		if len(guardedLaw) > 0 {
			if slices.ContainsFunc(guardedLaw, func(cl string) bool { return strings.Contains(cl, "untrusted_channel(") }) {
				_, _ = s.AssertFact(ctx, AssertFactInput{Shard: targetShard, Tier: 0, Domain: "general", Atoms: baselineGovernancePublicFacts[:10]})
			}
			cr, rErr := s.CommitRules(ctx, CommitRulesInput{Shard: targetShard, Tier: 0, Domain: "general", Rules: guardedLaw})
			if rErr != nil {
				return nil, fmt.Errorf("commit lawbook rules: %w", rErr)
			}
			if cr != nil {
				res.RulesRoot = cr.RulesRoot
			}
			res.RuleCount = len(guardedLaw)
		}
	}
	if res.RuleCount == 0 {
		return nil, errors.New("ilang: rule compiled 0 enforceable clauses for selected scope")
	}
	summary := ""
	if len(explained) > 0 {
		summary = explained[0].PlainSentence
	}
	rec := OwnerCustomRule{
		RuleID: ruleID, Shard: sh, TargetShard: targetShard, Scope: scope,
		TemplateKind: strings.TrimSpace(in.TemplateKind), TargetPattern: strings.TrimSpace(in.TargetPattern),
		ILangSource: strings.TrimSpace(in.ILangSource), PlainSummary: summary,
		PolicyRules: committedPolicy, LawRules: guardedLaw, CreatedAt: time.Now().Unix(),
	}
	if err := s.saveOwnerCustomRuleEvent(ctx, rec); err != nil {
		return nil, err
	}
	res.CustomRule = &rec
	return res, nil
}

// DecideRuleDraft approves (compiling and arming as owner) or dismisses a pending RuleDraft.
func (s *Service) DecideRuleDraft(ctx context.Context, id string, approve bool) (*RuleDraftDecisionResult, error) {
	s.ruleDraftMu.Lock()
	defer s.ruleDraftMu.Unlock()
	want := strings.TrimSpace(id)
	if want == "" {
		return nil, errors.New("draft id is required")
	}
	drafts := s.loadRuleDrafts()
	idx := slices.IndexFunc(drafts, func(d RuleDraft) bool { return d.ID == want })
	if idx < 0 {
		return nil, fmt.Errorf("rule draft %q not found", want)
	}
	if drafts[idx].Status != "pending" {
		return nil, fmt.Errorf("rule draft %q is already %s", want, drafts[idx].Status)
	}
	now := time.Now().Unix()
	if !approve {
		drafts[idx].Status, drafts[idx].DecidedAt = "dismissed", now
		if err := s.saveRuleDraftEvent(ctx, drafts[idx]); err != nil {
			return nil, err
		}
		cp := drafts[idx]
		return &RuleDraftDecisionResult{OK: true, Draft: &cp, Shard: cp.Shard}, nil
	}
	committed, err := s.CommitOwnerILangRule(ctx, CommitILangRuleInput{
		Shard: drafts[idx].Shard, Scope: drafts[idx].Scope, ILangSource: drafts[idx].ILangSource,
	})
	if err != nil {
		return nil, err
	}
	drafts[idx].Status, drafts[idx].DecidedAt = "approved", now
	if err := s.saveRuleDraftEvent(ctx, drafts[idx]); err != nil {
		return nil, err
	}
	cp := drafts[idx]
	committed.Draft = &cp
	return committed, nil
}
