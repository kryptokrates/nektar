package ilangpack

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/render"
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
// preserving append-only provenance, rule-set attribution, nested sub-rule links, and clean Tier-0 revocation.
type OwnerCustomRule struct {
	RuleID        string   `json:"ruleId"`
	Shard         string   `json:"shard"`
	TargetShard   string   `json:"targetShard"`
	Scope         string   `json:"scope"` // "system" | "space"
	Agent         string   `json:"agent,omitempty"`
	Prose         string   `json:"prose,omitempty"`
	RuleSet       string   `json:"ruleSet,omitempty"`
	RuleSetID     string   `json:"ruleSetId,omitempty"`
	UsesRuleIDs   []string `json:"usesRuleIds,omitempty"`
	TemplateKind  string   `json:"templateKind,omitempty"`
	TargetPattern string   `json:"targetPattern,omitempty"`
	ILangSource   string   `json:"ilangSource"`
	PlainSummary  string   `json:"plainSummary,omitempty"`
	PolicyRules   []string `json:"policyRules,omitempty"`
	LawRules      []string `json:"lawRules,omitempty"`
	ActiveGenID   string   `json:"activeGenId,omitempty"`
	CreatedAt     int64    `json:"createdAt"`
	Paused        bool     `json:"paused,omitempty"`
	PausedAt      int64    `json:"pausedAt,omitempty"`
	Revoked       bool     `json:"revoked,omitempty"`
	RevokedAt     int64    `json:"revokedAt,omitempty"`
}

// ErrPublicLockImmutable refuses live pausing of a monotonic Tier-0 Public Core Lock.
var ErrPublicLockImmutable = errors.New("public Core Lock rules are monotonic and cannot be paused in live state")

// IsCustomRulePublicLock reports whether r is a Tier-0 Public Core Lock that cannot be paused in live state.
func IsCustomRulePublicLock(r OwnerCustomRule) bool {
	meta, _, _, ok := ParseUniversalRuleSourceWithPolicy(r.ILangSource)
	return ok && strings.EqualFold(strings.TrimSpace(meta.Zone), "public")
}

// NewRandomID generates a short hex-suffixed identifier (e.g. "draft-..." or "crule_...").
func NewRandomID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// SanitizeDraftSourceForAgent strips any forged owner tags and marks the draft tentative without regex.
func SanitizeDraftSourceForAgent(raw string) string {
	return rewriteILangProvenanceTags(raw, "agent_inferred", "tentative")
}

// PromoteDraftSourceToOwner normalizes an approved draft's provenance tags to owner_confirmed without regex.
func PromoteDraftSourceToOwner(raw string) string {
	return rewriteILangProvenanceTags(raw, "owner_confirmed", "confirmed")
}

func rewriteILangProvenanceTags(raw, byVal, confVal string) string {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "{") || !strings.Contains(s, "}") {
		return s
	}
	var out strings.Builder
	for len(s) > 0 {
		lb := strings.IndexByte(s, '{')
		if lb < 0 {
			out.WriteString(s)
			break
		}
		rb := strings.IndexByte(s[lb:], '}')
		if rb < 0 {
			out.WriteString(s)
			break
		}
		rb += lb
		out.WriteString(s[:lb+1])
		var segs []string
		for seg := range strings.SplitSeq(s[lb+1:rb], "|") {
			k, _, hasColon := strings.Cut(seg, ":")
			key := strings.ToLower(strings.TrimSpace(k))
			switch {
			case hasColon && key == "owner_sig":
				continue
			case hasColon && key == "by":
				segs = append(segs, "by:"+byVal)
			case hasColon && key == "conf":
				segs = append(segs, "conf:"+confVal)
			default:
				segs = append(segs, seg)
			}
		}
		out.WriteString(strings.Join(segs, "|"))
		out.WriteByte('}')
		s = s[rb+1:]
	}
	return out.String()
}

// RuleDraftPrepInput groups inputs for PrepareRuleDraft.
type RuleDraftPrepInput struct {
	Shard, Space, Scope, Prose, Source, Actor, Lang string
	NowUnix                                         int64
}

// PrepareRuleDraft normalizes scope/shard, deterministically compiles, and constructs a pending RuleDraft.
func PrepareRuleDraft(in RuleDraftPrepInput) (RuleDraft, error) {
	trimmedSrc := strings.TrimSpace(in.Source)
	if trimmedSrc == "" {
		return RuleDraft{}, errors.New("ilangSource is required")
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
	unit, explained, err := CompileDraftPreview(sh, trimmedSrc, in.Lang)
	if err != nil {
		return RuleDraft{}, err
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "agent"
	}
	return RuleDraft{
		ID:                  NewRandomID("draft-"),
		Shard:               sh,
		Scope:               scope,
		Prose:               strings.TrimSpace(in.Prose),
		ILangSource:         SanitizeDraftSourceForAgent(trimmedSrc),
		DraftedBy:           actor,
		Status:              "pending",
		CompiledPolicyRules: unit.PolicyDAGRules,
		CompiledLawRules:    unit.AllLawBookRules(),
		ExplainedRules:      explained,
		CreatedAt:           in.NowUnix,
	}, nil
}

// CompileDraftPreview deterministically compiles and explains an iLang draft or custom rule.
func CompileDraftPreview(shard, src, lang string) (*ilangcore.CompiledUnit, []render.RuleExplanation, error) {
	return CompileDraftPreviewForScope(shard, "", src, lang)
}

// CompileDraftPreviewForScope compiles src and explains ONLY the clauses applicable to scope
// ("system" -> PolicyDAGRules; "space" -> LawBookRules; "" -> union for generic agent drafts).
func CompileDraftPreviewForScope(shard, scope, src, lang string) (*ilangcore.CompiledUnit, []render.RuleExplanation, error) {
	if meta, clauses, polClauses, isUni := ParseUniversalRuleSourceWithPolicy(src); isUni {
		tier := UniversalRuleTier(meta.Zone)
		if err := ValidateUniversalMangleClauses(tier, clauses); err != nil {
			return nil, nil, err
		}
		unit := &ilangcore.CompiledUnit{LawBookRulesL0: clauses, PolicyDAGRules: polClauses}
		if strings.TrimSpace(lang) == "" {
			lang = "en"
		}
		return unit, render.ExplainMangleClauses(clauses, lang), nil
	}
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
		if !r.Revoked && !r.Paused {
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
