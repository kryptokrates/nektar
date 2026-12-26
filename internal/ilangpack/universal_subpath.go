package ilangpack

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
)

const (
	allowPredicateFactName   = "glasswall_allow"
	revokedPredicateFactName = "revoked_glasswall_allow"
)

// AllowGrantView describes an AST-validated `allow_tool` (`glasswall_allow`) capability grant
// surfaced inside the unified Active Rules list and editable in the visual Rule Circuit.
type AllowGrantView struct {
	RuleID    string `json:"ruleId"`
	Agent     string `json:"agent"`
	Space     string `json:"space"`
	ToolClass string `json:"toolClass"`
	Prefix    string `json:"prefix"`
}

func emitDoorClausesSubpath(
	spec UniversalRuleSpec,
	headPred string,
	appendClause func(head, reqAtom string, extra []string),
	nextExclPred func(bindAtom, pat string) string,
	slots *[]TypeaheadTargetSlot,
) {
	doorPred := headPred + "_door"
	if spec.Effect == "require_approval" {
		doorPred = "require_door_approval"
	}
	baseVaultTerm := "Vault"
	if spec.Space != "" {
		baseVaultTerm = strconv.Quote(spec.Space)
	}
	targets := spec.Targets
	if len(targets) == 0 {
		targets = []UniversalTargetMatch{{Match: "wildcard", Pattern: "*"}}
	}
	for _, tgt := range targets {
		explicitVault, parsedTgt, isSubtree, isWildcardAll := core.SplitVaultURIOrDoorPattern(tgt.Pattern)
		vaultTerm := baseVaultTerm
		if explicitVault != "" {
			vaultTerm = strconv.Quote(explicitVault)
		}
		head := fmt.Sprintf("%s(Actor, %s, Target)", doorPred, vaultTerm)
		req := fmt.Sprintf("req_door_unlock(Actor, %s, Target)", vaultTerm)
		bindAtom := fmt.Sprintf("req_door_unlock(_, %s, Target)", vaultTerm)
		extra := buildDoorMatchExtras(tgt, parsedTgt, isSubtree, isWildcardAll, bindAtom, nextExclPred)
		appendClause(head, req, extra)
		*slots = append(*slots, TypeaheadTargetSlot{Kind: "door", Label: "Vault", Target: nonEmptyOr(tgt.Pattern, "*"), Exclusions: tgt.Exclusions, Enabled: true})
	}
}

func buildDoorMatchExtras(
	tgt UniversalTargetMatch,
	parsedTgt string,
	isSubtree, isWildcardAll bool,
	bindAtom string,
	nextExclPred func(bindAtom, pat string) string,
) []string {
	var extra []string
	rawTrim := strings.TrimSpace(tgt.Pattern)
	switch {
	case tgt.Match == "wildcard" && (isWildcardAll || rawTrim == "" || rawTrim == "*"):
	case isSubtree || (tgt.Match == "prefix" && strings.Contains(rawTrim, "/")):
		pref := parsedTgt
		if !isSubtree {
			pref = core.NormalizeDoorFolderPrefix(rawTrim)
		}
		if pref != "" && pref != "*" {
			extra = append(extra, fmt.Sprintf(":string:starts_with(Target, %s)", strconv.Quote(pref+"/")))
		}
	case tgt.Match == "exact":
		extra = append(extra, fmt.Sprintf("Target = %s", strconv.Quote(nonEmptyOr(parsedTgt, core.NormalizeDoorPath(rawTrim)))))
	case tgt.Match == "prefix":
		extra = append(extra, fmt.Sprintf(":string:starts_with(Target, %s)", strconv.Quote(nonEmptyOr(parsedTgt, core.NormalizeDoorIdentifier(rawTrim)))))
	default:
		extra = append(extra, buildDoorContainsGuard(rawTrim))
	}
	for _, ex := range tgt.Exclusions {
		if pat, ok := normalizeDoorExclusionPattern(ex); ok {
			extra = append(extra, fmt.Sprintf("!%s(Target)", nextExclPred(bindAtom, pat)))
		}
	}
	return extra
}

func buildDoorContainsGuard(rawTrim string) string {
	if strings.Contains(rawTrim, "/") {
		if norm := core.NormalizeDoorPath(rawTrim); norm != "" {
			return fmt.Sprintf(":string:contains(Target, %s)", strconv.Quote(norm))
		}
		if pref := core.NormalizeDoorFolderPrefix(rawTrim); pref != "" {
			return fmt.Sprintf(":string:starts_with(Target, %s)", strconv.Quote(pref+"/"))
		}
	}
	return fmt.Sprintf(":string:contains(Target, %s)", strconv.Quote(nonEmptyOr(core.NormalizeDoorIdentifier(rawTrim), rawTrim)))
}

func normalizeDoorExclusionPattern(raw string) (string, bool) {
	exTrim := strings.TrimSpace(raw)
	if exTrim == "" {
		return "", false
	}
	_, exTgt, exSub, exAll := core.SplitVaultURIOrDoorPattern(exTrim)
	if exAll {
		return "", false
	}
	switch {
	case exSub:
		return exTgt + "/", true
	case strings.Contains(exTrim, "/"):
		return nonEmptyOr(core.NormalizeDoorPath(exTrim), exTrim), true
	default:
		return nonEmptyOr(core.NormalizeDoorIdentifier(exTrim), exTrim), true
	}
}

func domainConditionBranches(val, effOp string) [][]string {
	raw := strings.TrimSpace(val)
	if strings.HasSuffix(raw, "/*") || strings.HasSuffix(raw, "/") {
		pref := strings.Trim(strings.ToLower(strings.TrimSuffix(raw, "/*")), "/")
		if pref != "" && effOp != "neq" {
			return [][]string{
				{fmt.Sprintf("fragment(_, _, _, %s, _, _, _)", strconv.Quote(pref))},
				{"fragment(_, _, _, FragDom, _, _, _)", fmt.Sprintf(":string:starts_with(FragDom, %s)", strconv.Quote(pref+"/"))},
			}
		}
	}
	qVal := strconv.Quote(raw)
	if effOp == "neq" {
		return [][]string{{"fragment(_, _, _, FragDom, _, _, _)", fmt.Sprintf("FragDom != %s", qVal)}}
	}
	return [][]string{{fmt.Sprintf("fragment(_, _, _, %s, _, _, _)", qVal)}}
}

func serializeSpecCommentLine(spec UniversalRuleSpec) string {
	b, err := json.Marshal(spec)
	if err != nil || len(b) == 0 {
		return ""
	}
	return "# @universal_spec_json:" + string(b)
}

// ParseGlassWallAllowFacts extracts non-revoked `glasswall_allow(ruleID, agent, toolClass, prefix)` facts.
func ParseGlassWallAllowFacts(space string, facts []string) ([]AllowGrantView, []UnifiedRuleItem) {
	revoked := collectRevokedAllowIDs(facts)
	seen := make(map[string]bool)
	var grants []AllowGrantView
	var items []UnifiedRuleItem
	for _, f := range facts {
		t := strings.TrimSpace(f)
		if !strings.HasPrefix(t, allowPredicateFactName+"(") {
			continue
		}
		q := extractQuotedLiteralsLex(t)
		if len(q) < 4 || q[0] == "" || revoked[q[0]] || seen[q[0]] {
			continue
		}
		seen[q[0]] = true
		agent := nonEmptyOr(NormalizeAgentName(q[1]), strings.ToLower(strings.TrimSpace(q[1])))
		g := AllowGrantView{RuleID: q[0], Agent: agent, Space: space, ToolClass: q[2], Prefix: q[3]}
		grants = append(grants, g)
		items = append(items, allowGrantToUnifiedItem(g))
	}
	return grants, items
}

func collectRevokedAllowIDs(facts []string) map[string]bool {
	revoked := make(map[string]bool)
	for _, f := range facts {
		if strings.HasPrefix(strings.TrimSpace(f), revokedPredicateFactName+"(") {
			if q := extractQuotedLiteralsLex(f); len(q) >= 1 {
				revoked[q[0]] = true
			}
		}
	}
	return revoked
}

func allowGrantToUnifiedItem(g AllowGrantView) UnifiedRuleItem {
	verb := verbForTool(g.ToolClass)
	who := titleWord(g.Agent)
	where, scope := g.Space, "space"
	if g.Space == "" || g.Space == "safety" {
		where, scope = "All spaces", "system"
	}
	return UnifiedRuleItem{
		ID: g.RuleID, Source: "allow_grant", CustomRuleID: g.RuleID,
		Title:    fmt.Sprintf("Proven grant: %s %s", strings.ToLower(verb), g.Prefix),
		Sentence: fmt.Sprintf("%s holds a PROVEN capability grant to %s %s (%s).", who, strings.ToLower(verb), g.Prefix, where),
		Who: who, What: fmt.Sprintf("%s %s", verb, g.Prefix), Where: where, Scope: scope,
		Zone: "context", Effect: "allow_proven", FirewallLayer: "allow", HopCount: 1,
		Enabled: true, Removable: true, Toggleable: true, AllowGrant: &g,
		Lanes: []ExplorerLane{{Verb: verb, Target: g.Prefix, State: "allowed"}},
	}
}
