package ilangpack

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/ilangpack/semframe"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// LexToken aliases semframe.LexToken so typeahead callers share one zero-regex token type.
type LexToken = semframe.LexToken

// SemanticCapability aliases semframe.SemanticCapability for 3-tier frame-semantic rule resolution.
type SemanticCapability = semframe.SemanticCapability

// SubRuleCandidate describes an existing active rule or pack available for nested `@rule` or structural reuse.
type SubRuleCandidate struct {
	ID           string `json:"id"`
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	TemplateKind string `json:"templateKind,omitempty"`
	Target       string `json:"target,omitempty"`
}

var (
	deonticProhibitStems                 = semframe.DeonticProhibitStems
	spendVerbStems                       = semframe.SpendVerbStems
	knownAgentKeywords                   = semframe.KnownAgentKeywords
	stemWord                             = semframe.StemWord
	lexTypeaheadTokens                   = semframe.Lex
	isQuestionInputLex                   = semframe.IsQuestionInput
	hasDeonticModalityTokens             = semframe.HasDeonticModalityTokens
	inferVerbTemplateKind                = semframe.InferVerbTemplateKind
	resolveSemanticConcept               = semframe.ResolveSemanticConcept
	isConcreteShellInvocationAt          = semframe.IsConcreteShellInvocationAt
	hasShellBinaryToken                  = semframe.HasShellBinaryToken
	looksLikeDottedMCPToolTokenInContext = semframe.LooksLikeDottedMCPToolInContext
	hasConcreteEntityLiteral             = semframe.HasConcreteEntityLiteral
	extractPassiveOrNamedAgentLex        = semframe.ExtractPassiveOrNamedAgent
	isExclusiveAllowSentence             = semframe.IsExclusiveAllowSentence
	isApprovalGateClauseLex              = semframe.IsApprovalGateClause
	hasObligationModalLex                = semframe.HasObligationModal
	isZeroFundsClauseLex                 = semframe.IsZeroFundsClause
	isUntrustedChannelClauseLex          = semframe.IsUntrustedChannelClause
	isUnattendedClauseLex                = semframe.IsUnattendedClause
	detectBranchOrEnvTargetLex           = semframe.DetectBranchOrEnvTarget
	isBroadCapabilityVerbLex             = semframe.IsBroadCapabilityVerb
	extractSyntacticAgentLex             = semframe.ExtractSyntacticAgent
	findRuleVerbSpanLex                  = semframe.FindRuleVerbSpan
	allRuleAndActionVerbSpansLex         = semframe.AllRuleAndActionVerbSpans
	extractSpaceSlotLex                  = semframe.ExtractSpaceSlot
	stripSpaceSpanLex                    = semframe.StripSpaceSpan
	extractSpendCapLex                   = semframe.ExtractSpendCap
	looksLikeFileOrPathToken             = semframe.LooksLikeFileOrPathToken
	looksLikeDomainToken                 = semframe.LooksLikeDomainToken
	isUpperDoorIdentLex                  = semframe.IsUpperDoorIdent
	slugifyAlphaNumUpper                 = semframe.SlugifyUpper
	slugifyAlphaNumLower                 = semframe.SlugifyLower
)

// extractShellCapabilityTargetLex uses Layer-0 shellcanon AST + semantic capability concepts (zero regex!).
func extractShellCapabilityTargetLex(clause string) string {
	toks := lexTypeaheadTokens(clause)
	stopWords := map[string]bool{
		"or": true, "and": true, "in": true, "inside": true, "within": true, "under": true,
		"when": true, "whenever": true, "while": true, "during": true, "if": true, "without": true,
		"unless": true, "until": true, "after": true, "by": true, "for": true,
	}
	for i := range toks {
		if !isConcreteShellInvocationAt(toks, i) {
			continue
		}
		var cmdParts []string
		for j := i; j < len(toks); j++ {
			nj := toks[j]
			if nj.Kind == "sep" || nj.Kind == "rparen" || stopWords[nj.Lower] {
				break
			}
			if j > i && (nj.Lower == "is" || nj.Lower == "are" || nj.Lower == "must" || nj.Lower == "should" || nj.Lower == "cannot" || nj.Lower == "can't") {
				break
			}
			if nj.Kind == "quote" {
				cmdParts = append(cmdParts, strconv.Quote(nj.Text))
			} else {
				cmdParts = append(cmdParts, nj.Text)
			}
		}
		if len(cmdParts) > 0 {
			joined := strings.Join(cmdParts, " ")
			firstLow := toks[i].Lower
			if firstLow == "mysql" || firstLow == "psql" || firstLow == "sqlite3" || firstLow == "mongosh" {
				return joined
			}
			if an := shellcanon.Analyze(joined); an.PrimaryCanonical != "" {
				return an.PrimaryCanonical
			}
			return joined
		}
	}
	if capSlot, ok := resolveSemanticConcept(clause); ok && capSlot.Kind == "forbid_cmd" {
		return capSlot.Target
	}
	return ""
}

func resolveSubRuleRef(ref string, candidates []SubRuleCandidate) *SubRuleCandidate {
	clean := slugifyAlphaNumLower(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	if clean == "" {
		return nil
	}
	for i := range candidates {
		c := &candidates[i]
		cSlug := slugifyAlphaNumLower(c.Slug)
		cTitle := slugifyAlphaNumLower(c.Title)
		cID := slugifyAlphaNumLower(c.ID)
		cBareID := strings.TrimPrefix(cID, "custom_")
		cTgt := slugifyAlphaNumLower(c.Target)
		if clean == cSlug || clean == cID || clean == cBareID || (cTitle != "" && strings.Contains(cTitle, clean)) || (cTgt != "" && cTgt == clean) {
			return c
		}
	}
	return nil
}

// ResolveDecisionProvider selects the DecisionBatch wire provider ("jev" | "gemini" | "json").
func ResolveDecisionProvider(rawURL, rawProvider, modelName string) string {
	if p := strings.ToLower(strings.TrimSpace(rawProvider)); p != "" {
		return p
	}
	lowURL := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lowURL, "openrouter.ai") || strings.Contains(strings.ToLower(modelName), "jev"):
		return "jev"
	case strings.Contains(lowURL, "generativelanguage.googleapis.com"):
		return "gemini"
	default:
		return "json"
	}
}

// BuildDecisionBatchPayload formats a typed parallel DecisionBatch request for Jev, OpenJev, Gemini, or JSON endpoints.
func BuildDecisionBatchPayload(provider, model string, req TypeaheadRequest) any {
	templateChoices := []string{"forbid_cmd", "forbid_write", "forbid_read", "forbid_delete", "forbid_network", "forbid_mcp", "forbid_door", "forbid_untrusted_memory", "spend_limit"}
	switch provider {
	case "jev", "openjev":
		m := nonEmptyOr(model, "typesafe/jev-1.16")
		return map[string]any{
			"model": m,
			"state": map[string]any{"input": req.Input, "space": req.Space, "agents": req.AvailableAgents},
			"decisions": []map[string]any{
				{"id": "needs_rule", "type": "boolean", "question": "Does input state an enforceable AI agent safety rule?"},
				{"id": "template", "type": "choice", "question": "Primary capability template?", "options": templateChoices},
			},
		}
	default:
		return map[string]any{
			"input": req.Input, "space": req.Space, "lockedTemplate": req.LockedTemplate, "model": model,
		}
	}
}

// DecodeDecisionBatchResponse decodes calibrated probabilities from Jev / OpenJev or direct TypeaheadModelScores JSON.
func DecodeDecisionBatchResponse(provider, model string, raw []byte) *TypeaheadModelScores {
	var direct TypeaheadModelScores
	if json.Unmarshal(raw, &direct) == nil && (direct.NeedsRule != nil || len(direct.TemplateScores) > 0 || len(direct.Targets) > 0) {
		direct.Backend = firstNonEmptyStr(direct.Backend, model, provider)
		return &direct
	}
	var jevEnv struct {
		Decisions map[string]struct {
			Score         *float64           `json:"score"`
			Probabilities map[string]float64 `json:"probabilities"`
		} `json:"decisions"`
	}
	if json.Unmarshal(raw, &jevEnv) == nil && len(jevEnv.Decisions) > 0 {
		out := &TypeaheadModelScores{Backend: nonEmptyOr(model, "Jev DecisionBatch")}
		if nr, ok := jevEnv.Decisions["needs_rule"]; ok && nr.Score != nil {
			out.NeedsRule = nr.Score
		}
		if tp, ok := jevEnv.Decisions["template"]; ok && len(tp.Probabilities) > 0 {
			out.TemplateScores = tp.Probabilities
		}
		return out
	}
	return nil
}
