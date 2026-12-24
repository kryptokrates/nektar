package judge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/render"
)

const (
	kindRuleDraft = "rule-draft"
	maxRuleDrafts = 50
)

var (
	reDraftByTag     = regexp.MustCompile(`(?i)\bby\s*:\s*[a-z0-9_-]+`)
	reDraftConfTag   = regexp.MustCompile(`(?i)\bconf\s*:\s*[a-z0-9_-]+`)
	reDraftOwnerSig  = regexp.MustCompile(`(?i)\|?\s*owner_sig\s*:\s*[^|}\s]+`)
)

// RuleDraft is a quarantined iLang rule drafted by an AI agent (or pasted by a human)
// awaiting explicit human confirmation after deterministic plain-English back-translation.
type RuleDraft struct {
	ID                  string                   `json:"id"`
	Shard               string                   `json:"shard"`
	Scope               string                   `json:"scope"` // "system" | "space"
	Prose               string                   `json:"prose,omitempty"`
	ILangSource         string                   `json:"ilangSource"`
	DraftedBy           string                   `json:"draftedBy"`
	Status              string                   `json:"status"` // "pending" | "approved" | "dismissed"
	CompiledPolicyRules []string                 `json:"compiledPolicyRules,omitempty"`
	CompiledLawRules    []string                 `json:"compiledLawRules,omitempty"`
	ExplainedRules      []render.RuleExplanation `json:"explainedRules,omitempty"`
	CreatedAt           int64                    `json:"createdAt"`
	DecidedAt           int64                    `json:"decidedAt,omitempty"`
}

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
	Shard       string `json:"shard,omitempty"`
	Space       string `json:"space,omitempty"`
	Scope       string `json:"scope,omitempty"` // "system" | "space"
	ILangSource string `json:"ilangSource"`
	Lang        string `json:"lang,omitempty"`
}

// RuleDraftDecisionResult summarizes approving, dismissing, or directly arming an iLang rule.
type RuleDraftDecisionResult struct {
	OK             bool                     `json:"ok"`
	Draft          *RuleDraft               `json:"draft,omitempty"`
	Shard          string                   `json:"shard"`
	PolicyRoot     string                   `json:"policyRoot,omitempty"`
	RulesRoot      string                   `json:"rulesRoot,omitempty"`
	RuleCount      int                      `json:"ruleCount"`
	ExplainedRules []render.RuleExplanation `json:"explainedRules,omitempty"`
}

func sanitizeDraftSourceForAgent(raw string) string {
	s := strings.TrimSpace(raw)
	s = reDraftOwnerSig.ReplaceAllString(s, "")
	s = reDraftByTag.ReplaceAllString(s, "by:agent_inferred")
	s = reDraftConfTag.ReplaceAllString(s, "conf:tentative")
	return s
}

func promoteDraftSourceToOwner(raw string) string {
	s := strings.TrimSpace(raw)
	s = reDraftOwnerSig.ReplaceAllString(s, "")
	s = reDraftByTag.ReplaceAllString(s, "by:owner_confirmed")
	s = reDraftConfTag.ReplaceAllString(s, "conf:confirmed")
	return s
}

func (s *Service) compilePreviewForDraft(shard, src, lang string) (*ilangcore.CompiledUnit, []render.RuleExplanation, error) {
	ownerPreviewSrc := promoteDraftSourceToOwner(src)
	unit, err := ilangpack.CompileAndValidate(ownerPreviewSrc, ilangcore.CompileOptions{
		Shard:                 shard,
		DefaultTier:           0,
		EmitLegacyToolAliases: true,
	})
	if err != nil {
		return nil, nil, err
	}
	allRules := make([]string, 0, len(unit.PolicyDAGRules)+len(unit.AllLawBookRules()))
	allRules = append(allRules, unit.PolicyDAGRules...)
	allRules = append(allRules, unit.AllLawBookRules()...)
	if len(allRules) == 0 {
		return nil, nil, errors.New("ilang: source compiled to 0 enforceable rules (expected ::BOUNDARY{...} or ::RULE{...})")
	}
	if strings.TrimSpace(lang) == "" {
		lang = "en"
	}
	return unit, render.ExplainMangleClauses(allRules, lang), nil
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

func newRuleDraftID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "draft-" + hex.EncodeToString(b[:])
}

// CreateRuleDraft validates an agent- or human-drafted iLang rule deterministically,
// strips any forged owner tags, generates a plain-English back-translation, and queues it
// as "pending" without ever arming it automatically.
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
	unit, explained, err := s.compilePreviewForDraft(sh, src, in.Lang)
	if err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(in.DraftedBy)
	if actor == "" {
		actor = "agent"
	}
	draft := RuleDraft{
		ID:                  newRuleDraftID(),
		Shard:               sh,
		Scope:               scope,
		Prose:               strings.TrimSpace(in.Prose),
		ILangSource:         sanitizeDraftSourceForAgent(src),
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

// ListRuleDrafts returns queued iLang rule drafts filtered by status ("pending", "approved", "dismissed", or "" for all).
func (s *Service) ListRuleDrafts(statusFilter string) []RuleDraft {
	want := strings.ToLower(strings.TrimSpace(statusFilter))
	all := s.loadRuleDrafts()
	out := make([]RuleDraft, 0, len(all))
	for _, d := range all {
		if want != "" && !strings.EqualFold(d.Status, want) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// CommitOwnerILangRule deterministically compiles owner-confirmed iLang source and commits
// its PolicyDAG and/or Rules clauses without overwriting existing armed PolicyDAG rules.
func (s *Service) CommitOwnerILangRule(ctx context.Context, in CommitILangRuleInput) (*RuleDraftDecisionResult, error) {
	if s == nil {
		return nil, errors.New("judge: service unavailable")
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = strings.TrimSpace(in.Space)
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if sh == "" {
		sh = "safety"
	}
	if scope == "" {
		if sh == "safety" {
			scope = "system"
		} else {
			scope = "space"
		}
	}
	unit, explained, err := s.compilePreviewForDraft(sh, in.ILangSource, in.Lang)
	if err != nil {
		return nil, err
	}
	res := &RuleDraftDecisionResult{
		OK:             true,
		Shard:          sh,
		ExplainedRules: explained,
	}
	if scope == "system" && len(unit.PolicyDAGRules) > 0 {
		merged := make([]string, 0)
		if dag := s.PolicyDAG(); dag != nil {
			merged = append(merged, dag.Rules()...)
		}
		for _, r := range unit.PolicyDAGRules {
			if !slices.Contains(merged, r) {
				merged = append(merged, r)
			}
		}
		dag, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Rules: merged})
		if pErr != nil {
			return nil, fmt.Errorf("commit policy rule: %w", pErr)
		}
		res.PolicyRoot = dag.RootHex()
		res.RuleCount += len(unit.PolicyDAGRules)
	}
	lawRules := unit.AllLawBookRules()
	if len(lawRules) > 0 {
		targetShard := sh
		if scope == "system" {
			targetShard = "safety"
		}
		cr, rErr := s.CommitRules(ctx, CommitRulesInput{
			Shard:  targetShard,
			Tier:   0,
			Domain: "general",
			Rules:  lawRules,
		})
		if rErr != nil {
			return nil, fmt.Errorf("commit lawbook rules: %w", rErr)
		}
		if cr != nil {
			res.RulesRoot = cr.RulesRoot
		}
		res.RuleCount += len(lawRules)
	}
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
	idx := -1
	for i := range drafts {
		if drafts[i].ID == want {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("rule draft %q not found", want)
	}
	if drafts[idx].Status != "pending" {
		return nil, fmt.Errorf("rule draft %q is already %s", want, drafts[idx].Status)
	}
	now := time.Now().Unix()
	if !approve {
		drafts[idx].Status = "dismissed"
		drafts[idx].DecidedAt = now
		if err := s.saveRuleDraftEvent(ctx, drafts[idx]); err != nil {
			return nil, err
		}
		cp := drafts[idx]
		return &RuleDraftDecisionResult{OK: true, Draft: &cp, Shard: cp.Shard}, nil
	}
	committed, err := s.CommitOwnerILangRule(ctx, CommitILangRuleInput{
		Shard:       drafts[idx].Shard,
		Scope:       drafts[idx].Scope,
		ILangSource: drafts[idx].ILangSource,
	})
	if err != nil {
		return nil, err
	}
	drafts[idx].Status = "approved"
	drafts[idx].DecidedAt = now
	if err := s.saveRuleDraftEvent(ctx, drafts[idx]); err != nil {
		return nil, err
	}
	cp := drafts[idx]
	committed.Draft = &cp
	return committed, nil
}
