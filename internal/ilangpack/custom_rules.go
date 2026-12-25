package ilangpack

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/render"
)

var (
	reDraftByTag    = regexp.MustCompile(`(?i)\bby\s*:\s*[a-z0-9_-]+`)
	reDraftConfTag  = regexp.MustCompile(`(?i)\bconf\s*:\s*[a-z0-9_-]+`)
	reDraftOwnerSig = regexp.MustCompile(`(?i)\|?\s*owner_sig\s*:\s*[^|}\s]+`)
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

// OwnerCustomRule records an owner-confirmed Zero-LLM rule committed via + Add Rule,
// preserving append-only provenance and clean Tier-0 revocation.
type OwnerCustomRule struct {
	RuleID        string   `json:"ruleId"`
	Shard         string   `json:"shard"`
	TargetShard   string   `json:"targetShard"`
	Scope         string   `json:"scope"` // "system" | "space"
	TemplateKind  string   `json:"templateKind,omitempty"`
	TargetPattern string   `json:"targetPattern,omitempty"`
	ILangSource   string   `json:"ilangSource"`
	PlainSummary  string   `json:"plainSummary,omitempty"`
	PolicyRules   []string `json:"policyRules,omitempty"`
	LawRules      []string `json:"lawRules,omitempty"`
	CreatedAt     int64    `json:"createdAt"`
	Revoked       bool     `json:"revoked,omitempty"`
	RevokedAt     int64    `json:"revokedAt,omitempty"`
}

// NewRandomID generates a short hex-suffixed identifier (e.g. "draft-..." or "crule_...").
func NewRandomID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// SanitizeDraftSourceForAgent strips any forged owner tags and marks the draft tentative.
func SanitizeDraftSourceForAgent(raw string) string {
	s := strings.TrimSpace(raw)
	s = reDraftOwnerSig.ReplaceAllString(s, "")
	s = reDraftByTag.ReplaceAllString(s, "by:agent_inferred")
	s = reDraftConfTag.ReplaceAllString(s, "conf:tentative")
	return s
}

// PromoteDraftSourceToOwner normalizes an approved draft's provenance tags to owner_confirmed.
func PromoteDraftSourceToOwner(raw string) string {
	s := strings.TrimSpace(raw)
	s = reDraftOwnerSig.ReplaceAllString(s, "")
	s = reDraftByTag.ReplaceAllString(s, "by:owner_confirmed")
	s = reDraftConfTag.ReplaceAllString(s, "conf:confirmed")
	return s
}

// CompileDraftPreview deterministically compiles and explains an iLang draft or custom rule.
func CompileDraftPreview(shard, src, lang string) (*ilangcore.CompiledUnit, []render.RuleExplanation, error) {
	return CompileDraftPreviewForScope(shard, "", src, lang)
}

// CompileDraftPreviewForScope compiles src and explains ONLY the clauses applicable to scope
// ("system" -> PolicyDAGRules; "space" -> LawBookRules; "" -> union for generic agent drafts).
func CompileDraftPreviewForScope(shard, scope, src, lang string) (*ilangcore.CompiledUnit, []render.RuleExplanation, error) {
	ownerPreviewSrc := PromoteDraftSourceToOwner(src)
	unit, err := CompileAndValidate(ownerPreviewSrc, ilangcore.CompileOptions{
		Shard:                 shard,
		DefaultTier:           0,
		EmitLegacyToolAliases: true,
	})
	if err != nil {
		return nil, nil, err
	}
	var scopedRules []string
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "system":
		scopedRules = append(scopedRules, unit.PolicyDAGRules...)
		if len(scopedRules) == 0 {
			scopedRules = append(scopedRules, unit.AllLawBookRules()...)
		}
	case "space":
		scopedRules = append(scopedRules, unit.AllLawBookRules()...)
	default:
		scopedRules = append(scopedRules, unit.PolicyDAGRules...)
		scopedRules = append(scopedRules, unit.AllLawBookRules()...)
	}
	if len(scopedRules) == 0 {
		return nil, nil, errors.New("ilang: source compiled to 0 enforceable rules for selected scope (expected ::BOUNDARY{...} or ::RULE{...})")
	}
	if strings.TrimSpace(lang) == "" {
		lang = "en"
	}
	return unit, render.ExplainMangleClauses(scopedRules, lang), nil
}

// AttachCustomRuleRevocationGuard appends `!revoked_custom_rule(ruleID)` so Tier-0 rules
// can be deactivated in strict append-only fashion without mutating historical leaves.
func AttachCustomRuleRevocationGuard(clauses []string, ruleID string) []string {
	if len(clauses) == 0 || strings.TrimSpace(ruleID) == "" {
		return clauses
	}
	guard := fmt.Sprintf("!revoked_custom_rule(%s)", strconv.Quote(ruleID))
	out := make([]string, 0, len(clauses))
	for _, raw := range clauses {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		c = strings.TrimSuffix(c, ".")
		if strings.Contains(c, ":-") {
			c = c + ", " + guard + "."
		} else {
			c = c + " :- " + guard + "."
		}
		out = append(out, c)
	}
	return out
}

// FilterApplicableCustomRules filters rules matching system scope or wantShard.
func FilterApplicableCustomRules(all []OwnerCustomRule, wantShard string) []OwnerCustomRule {
	want := strings.TrimSpace(wantShard)
	out := make([]OwnerCustomRule, 0, len(all))
	for _, r := range all {
		if r.Scope == "system" || r.TargetShard == "safety" || want == "" ||
			strings.EqualFold(r.Shard, want) || strings.EqualFold(r.TargetShard, want) {
			out = append(out, r)
		}
	}
	return out
}

// SplitCustomRuleForRevoke locates ruleID and computes exclusive PolicyDAG clauses safe to remove.
func SplitCustomRuleForRevoke(all []OwnerCustomRule, ruleID string) (*OwnerCustomRule, []string, error) {
	want := strings.TrimSpace(ruleID)
	if want == "" {
		return nil, nil, errors.New("ruleId is required")
	}
	var target *OwnerCustomRule
	stillNeeded := make(map[string]bool)
	for i := range all {
		r := &all[i]
		if r.RuleID == want {
			cp := *r
			target = &cp
			continue
		}
		if !r.Revoked {
			for _, pr := range r.PolicyRules {
				stillNeeded[pr] = true
			}
		}
	}
	if target == nil {
		return nil, nil, fmt.Errorf("custom rule %q not found", want)
	}
	var toRemove []string
	for _, pr := range target.PolicyRules {
		if !stillNeeded[pr] {
			toRemove = append(toRemove, pr)
		}
	}
	return target, toRemove, nil
}
