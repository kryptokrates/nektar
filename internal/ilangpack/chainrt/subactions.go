package chainrt

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// ExpandLawBookSubActions runs Layer-0 shellcanon AST + realpath + publicsuffix URL canonicalization
// on incoming tool-gate requests so space-scoped LawBook L0 rules (`forbid_tool`, `forbid_verb`)
// enforce identically over direct HTTP/MCP Adjudicate calls and PreToolUse CLI hooks.
func ExpandLawBookSubActions(actorTerm, cwd, toolClass, target string) (facts, prohibGoals []string, obfuscated bool) {
	tc := strings.ToLower(strings.TrimSpace(toolClass))
	raw := strings.TrimSpace(target)
	if tc == "" || raw == "" {
		return nil, nil, false
	}
	canon := shellcanon.CanonicalizeToolCall(cwd, tc, raw)
	if canon.Obfuscated {
		return nil, nil, true
	}
	if actorTerm == "" {
		return nil, nil, false
	}

	addFact := func(atom string) {
		if !slices.Contains(facts, atom) {
			facts = append(facts, atom)
		}
	}
	addGoal := func(atom string) {
		if !slices.Contains(prohibGoals, atom) {
			prohibGoals = append(prohibGoals, atom)
		}
	}

	emitToolPair := func(subTC, subVerb, subTarget string) {
		subTC = strings.ToLower(strings.TrimSpace(subTC))
		subTarget = strings.TrimSpace(subTarget)
		if subTC == "" || subTarget == "" {
			return
		}
		qTC := strconv.Quote(subTC)
		qTgt := strconv.Quote(subTarget)
		addFact(fmt.Sprintf("req_tool(%s, %s, %s)", actorTerm, qTC, qTgt))
		addGoal(fmt.Sprintf("forbid_tool(%s, %s, %s)", actorTerm, qTC, qTgt))
		if v := strings.ToUpper(strings.TrimSpace(subVerb)); v != "" {
			qV := strconv.Quote(v)
			addFact(fmt.Sprintf("req_verb(%s, %s, %s)", actorTerm, qV, qTgt))
		}
	}

	if canon.PrimaryCanonical != "" && canon.PrimaryCanonical != raw {
		emitToolPair(tc, "", canon.PrimaryCanonical)
	}
	for _, sa := range canon.SubActions {
		emitToolPair(sa.ToolClass, sa.Verb, sa.Canonical)
		if sa.Raw != "" && sa.Raw != sa.Canonical && !strings.ContainsAny(strings.TrimSpace(sa.Raw), " \t\r\n") {
			emitToolPair(sa.ToolClass, sa.Verb, sa.Raw)
		}
	}
	return facts, prohibGoals, false
}

type subOverlayState struct {
	overlays []map[string]string
	lawPairs [][2]string
	untrust  bool
}

func appendSubActionPolicyOverlays(
	specs []activeChainRuleSpec,
	call incomingGateCall,
	ev ruleEvalContext,
	baseCtx map[string]string,
	st subOverlayState,
) subOverlayState {
	if call.toolClass != "shell" || len(call.subActions) == 0 {
		return st
	}
	for _, sa := range call.subActions {
		st = evaluateSingleSubActionOverlays(specs, call, ev, baseCtx, sa, st)
	}
	return st
}

func evaluateSingleSubActionOverlays(
	specs []activeChainRuleSpec,
	call incomingGateCall,
	ev ruleEvalContext,
	baseCtx map[string]string,
	sa shellcanon.SubAction,
	st subOverlayState,
) subOverlayState {
	saTC := strings.ToLower(strings.TrimSpace(sa.ToolClass))
	if saTC == "" || saTC == "shell" {
		return st
	}
	targets := []string{strings.TrimSpace(sa.Canonical)}
	if rawT := strings.TrimSpace(sa.Raw); rawT != "" && rawT != targets[0] && !strings.ContainsAny(rawT, " \t\r\n") {
		targets = append(targets, rawT)
	}
	for _, tgt := range targets {
		if tgt == "" {
			continue
		}
		subCall := incomingGateCall{
			harness:   call.harness,
			cwd:       call.cwd,
			toolClass: saTC,
			verb:      strings.ToUpper(strings.TrimSpace(sa.Verb)),
			target:    tgt,
		}
		subBase := buildSubActionBaseCtx(baseCtx, specs, subCall)
		subEv := ev
		subEv.ctx = subBase
		subEv.target = tgt
		_, subOvs, nextPairs, subUntrust := collectOverlaysAndLawPairs(specs, subCall, subEv, subBase, st.lawPairs)
		st.lawPairs = nextPairs
		st.untrust = st.untrust || subUntrust
		st.overlays = appendOverlayUnique(st.overlays, subBase)
		for _, ov := range subOvs {
			st.overlays = appendOverlayUnique(st.overlays, ov)
		}
	}
	return st
}

func buildSubActionBaseCtx(baseCtx map[string]string, specs []activeChainRuleSpec, subCall incomingGateCall) map[string]string {
	subBase := ensureCtxMap(cloneContextAttrs(baseCtx))
	for k := range subBase {
		if strings.HasPrefix(k, "except_") {
			delete(subBase, k)
		}
	}
	subBase["gate_tool_class"] = subCall.toolClass
	subBase["gate_target"] = subCall.target
	if subCall.verb != "" {
		subBase["ilang_verb"] = subCall.verb
	}
	for _, sp := range specs {
		for _, slug := range sp.exceptSlugs {
			if incomingMatchesExceptSlug(subCall, sp.toolClass, slug) {
				subBase["except_"+slug] = "true"
			}
		}
	}
	return subBase
}

func appendOverlayUnique(overlays []map[string]string, ov map[string]string) []map[string]string {
	if len(ov) == 0 {
		return overlays
	}
	for _, ex := range overlays {
		if maps.Equal(ex, ov) {
			return overlays
		}
	}
	return append(overlays, ov)
}
