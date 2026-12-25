package chainrt

import (
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar/internal/ilangpack/semframe"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

type chainReq struct {
	key string
	val string
	seq int
}

type activeChainRuleSpec struct {
	agent       string
	toolClass   string
	doorName    string
	headPred    string
	contains    []string
	prefixes    []string
	eqTargets   []string
	exceptSlugs []string
	reqs        []chainReq
	isLaw       bool
	isMemoryGov bool
	hasQuorum   bool
	hasNoFunds  bool
	hasUntrust  bool
	hasChainHop bool
}

type incomingGateCall struct {
	cwd        string
	harness    string
	toolClass  string
	verb       string
	doorName   string
	target     string
	subActions []shellcanon.SubAction
}

type ruleEvalContext struct {
	harness         string
	quorumSigned    string
	strictUntrusted bool
	browsedWeb      bool
	unattended      bool
	ctx             map[string]string
	target          string
	obs             []GateObservation
	subRules        map[string]parsedSubRule
	evalZeroFunds   func() bool
}

func aggregateSpecNeeds(specs []activeChainRuleSpec, isGateReq bool) (needQuorum, needZeroFunds, needUntrust bool) {
	needQuorum = isGateReq
	for _, sp := range specs {
		needQuorum = needQuorum || sp.hasQuorum
		needZeroFunds = needZeroFunds || sp.hasNoFunds
		needUntrust = needUntrust || sp.hasUntrust
	}
	return needQuorum, needZeroFunds, needUntrust
}

func buildIncomingGateCall(harness string, ctx map[string]string) incomingGateCall {
	call := incomingGateCall{
		cwd:       ctx["gate_cwd"],
		harness:   harness,
		toolClass: strings.ToLower(strings.TrimSpace(ctx["gate_tool_class"])),
		verb:      strings.ToUpper(strings.TrimSpace(ctx["ilang_verb"])),
		doorName:  strings.TrimSpace(ctx["door_name"]),
		target:    ctx["gate_target"],
	}
	if call.toolClass == "shell" && call.target != "" {
		call.subActions = shellcanon.CanonicalizeToolCall(call.cwd, call.toolClass, call.target).SubActions
	}
	return call
}

func sortSpecsByMatch(specs []activeChainRuleSpec, call incomingGateCall) {
	sort.SliceStable(specs, func(i, j int) bool {
		return ruleMatchesIncoming(specs[i], call) && !ruleMatchesIncoming(specs[j], call)
	})
}

func hasAgentScopedTargetMatch(specs []activeChainRuleSpec, call incomingGateCall) bool {
	for _, sp := range specs {
		if sp.agent != "" && matchesTargetIgnoringAgent(sp, call) {
			return true
		}
	}
	return false
}

func evaluateExceptions(specs []activeChainRuleSpec, call incomingGateCall, _ map[string]string, harness, quorumSigned string, needQuorum bool) ([][2]string, []string) {
	pairs := make([][2]string, 0, 8)
	if harness != "" {
		pairs = append(pairs, [2]string{"gate_harness", harness})
	}
	if needQuorum {
		pairs = append(pairs, [2]string{"quorum_signed", quorumSigned})
	}
	var matchedSlugs []string
	for _, sp := range specs {
		for _, slug := range sp.exceptSlugs {
			if slices.Contains(matchedSlugs, slug) {
				continue
			}
			if incomingMatchesExceptSlug(call, sp.toolClass, slug) {
				matchedSlugs = append(matchedSlugs, slug)
				pairs = appendPairUnique(pairs, "except_"+slug, "true")
			}
		}
	}
	return pairs, matchedSlugs
}

func applyExceptCtx(ctx map[string]string, slugs []string) map[string]string {
	if len(slugs) == 0 {
		return ctx
	}
	ctx = ensureCtxMap(ctx)
	for _, slug := range slugs {
		ctx["except_"+slug] = "true"
	}
	return ctx
}

func appendPairUnique(pairs [][2]string, k, v string) [][2]string {
	for _, p := range pairs {
		if p[0] == k && p[1] == v {
			return pairs
		}
	}
	return append(pairs, [2]string{k, v})
}

func collectOverlaysAndLawPairs(
	specs []activeChainRuleSpec,
	call incomingGateCall,
	ev ruleEvalContext,
	baseCtx map[string]string,
	lawPairs [][2]string,
) (map[string]string, []map[string]string, [][2]string, bool) {
	primary := cloneContextAttrs(baseCtx)
	var extraOverlays []map[string]string
	emitToolUntrust := false

	for _, sp := range specs {
		if (sp.agent != "" && sp.agent != call.harness) || !ruleMatchesIncoming(sp, call) {
			continue
		}
		matchedReqs, usedBrowseUntrust, ok := evaluateRuleReqs(sp.reqs, sp.isMemoryGov, ev)
		if !ok {
			continue
		}
		if usedBrowseUntrust {
			emitToolUntrust = true
		}
		primary, extraOverlays, lawPairs = applyRuleMatchToOverlays(baseCtx, primary, extraOverlays, lawPairs, matchedReqs, usedBrowseUntrust)
	}
	overlays := make([]map[string]string, 0, 1+len(extraOverlays))
	if primary != nil {
		overlays = append(overlays, primary)
	}
	overlays = append(overlays, extraOverlays...)
	return primary, overlays, lawPairs, emitToolUntrust
}

func applyRuleMatchToOverlays(
	baseCtx, primary map[string]string,
	extraOverlays []map[string]string,
	lawPairs [][2]string,
	matchedReqs []chainReq,
	usedBrowseUntrust bool,
) (map[string]string, []map[string]string, [][2]string) {
	conflict := false
	for _, r := range matchedReqs {
		if r.key == "untrusted_channel" || r.key == "quorum_signed" || r.key == "gate_harness" {
			continue
		}
		lawPairs = appendPairUnique(lawPairs, r.key, r.val)
		if cur, exists := primary[r.key]; exists && cur != r.val {
			conflict = true
		}
	}
	if usedBrowseUntrust {
		primary = ensureCtxMap(primary)
		primary["untrusted_channel"] = "true"
	}
	if !conflict {
		for _, r := range matchedReqs {
			if r.key == "untrusted_channel" || r.key == "quorum_signed" || r.key == "gate_harness" {
				continue
			}
			primary = ensureCtxMap(primary)
			primary[r.key] = r.val
		}
		return primary, extraOverlays, lawPairs
	}
	ov := ensureCtxMap(cloneContextAttrs(baseCtx))
	if usedBrowseUntrust {
		ov["untrusted_channel"] = "true"
	}
	for _, r := range matchedReqs {
		if r.key == "quorum_signed" || r.key == "gate_harness" {
			continue
		}
		ov[r.key] = r.val
	}
	for _, existing := range extraOverlays {
		if maps.Equal(existing, ov) {
			return primary, extraOverlays, lawPairs
		}
	}
	return primary, append(extraOverlays, ov), lawPairs
}

func parseActiveChainRuleSpecs(polRules []string, lawByTier map[int][]string) []activeChainRuleSpec {
	var specs []activeChainRuleSpec
	parseSet := func(clauses []string, isLaw bool) {
		for _, raw := range clauses {
			if !ruleClauseHasChainTags(raw) {
				continue
			}
			c := strings.TrimSpace(raw)
			if !strings.HasSuffix(c, ".") {
				c += "."
			}
			unit, err := parse.Unit(strings.NewReader(c + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range unit.Clauses {
				if sp, ok := clauseToChainSpec(cl, isLaw); ok {
					specs = append(specs, sp)
				}
			}
		}
	}
	parseSet(polRules, false)
	for _, rules := range lawByTier {
		parseSet(rules, true)
	}
	return specs
}

func ruleClauseHasChainTags(raw string) bool {
	return strings.Contains(raw, "chain_hop_") || strings.Contains(raw, "quorum_signed") ||
		strings.Contains(raw, "untrusted_channel") || strings.Contains(raw, "gate_harness") ||
		strings.Contains(raw, "subrule_") || strings.Contains(raw, "except_") || strings.Contains(raw, "chain_cond(")
}

func clauseToChainSpec(cl ast.Clause, isLaw bool) (activeChainRuleSpec, bool) {
	headSym := cl.Head.Predicate.Symbol
	sp := activeChainRuleSpec{
		isLaw:       isLaw,
		headPred:    headSym,
		isMemoryGov: headSym == "forbid_memory_op",
	}
	for _, prem := range cl.Premises {
		addPremiseToChainSpec(&sp, prem)
	}
	if len(sp.reqs) == 0 && sp.agent == "" && len(sp.exceptSlugs) == 0 {
		return activeChainRuleSpec{}, false
	}
	sort.SliceStable(sp.reqs, func(i, j int) bool { return sp.reqs[i].seq < sp.reqs[j].seq })
	return sp, true
}

func addPremiseToChainSpec(sp *activeChainRuleSpec, prem ast.Term) {
	if neg, isNeg := prem.(ast.NegAtom); isNeg {
		recordNegAtomToChainSpec(sp, neg.Atom)
		return
	}
	if eq, isEq := prem.(ast.Eq); isEq {
		if l, okL := eq.Left.(ast.Variable); okL && l.Symbol == "Target" {
			if r, okR := astStringVal(eq.Right); okR {
				sp.eqTargets = append(sp.eqTargets, r)
			}
		}
		return
	}
	if atom, ok := prem.(ast.Atom); ok {
		recordAtomToChainSpec(sp, atom)
	}
}

func recordNegAtomToChainSpec(sp *activeChainRuleSpec, atom ast.Atom) {
	pred := atom.Predicate.Symbol
	if pred != "context_attr" && pred != "chain_cond" {
		return
	}
	offset := 0
	if pred == "chain_cond" {
		offset = 1
	}
	if len(atom.Args) < 2+offset {
		return
	}
	k, okK := astStringVal(atom.Args[offset])
	if okK && strings.HasPrefix(k, "except_") {
		slug := strings.TrimPrefix(k, "except_")
		if slug != "" && !slices.Contains(sp.exceptSlugs, slug) {
			sp.exceptSlugs = append(sp.exceptSlugs, slug)
		}
	}
}

func recordAtomToChainSpec(sp *activeChainRuleSpec, atom ast.Atom) {
	switch atom.Predicate.Symbol {
	case "context_attr", "chain_cond":
		recordKeyValPremise(sp, atom)
	case "untrusted_channel":
		sp.hasUntrust = true
		sp.reqs = append(sp.reqs, chainReq{key: "untrusted_channel", val: "true"})
	case "req_memory_op":
		sp.isMemoryGov = true
	case "req_tool":
		recordReqToolPremise(sp, atom)
	case "req_verb":
		recordReqVerbPremise(sp, atom)
	case "req_door_unlock":
		if len(atom.Args) >= 2 {
			if d, okD := astStringVal(atom.Args[1]); okD {
				sp.doorName = d
			}
		}
	case ":string:contains", ":match_cons":
		if len(atom.Args) >= 2 {
			if lit, okL := astStringVal(atom.Args[1]); okL {
				sp.contains = append(sp.contains, lit)
			}
		}
	case ":match_prefix", ":string:starts_with":
		if len(atom.Args) >= 2 {
			if lit, okL := astStringVal(atom.Args[1]); okL {
				sp.prefixes = append(sp.prefixes, lit)
			}
		}
	}
}

func recordKeyValPremise(sp *activeChainRuleSpec, atom ast.Atom) {
	offset := 0
	if atom.Predicate.Symbol == "chain_cond" {
		offset = 1
	}
	if len(atom.Args) < 2+offset {
		return
	}
	k, okK := astStringVal(atom.Args[offset])
	v, okV := astStringVal(atom.Args[offset+1])
	if okK && okV {
		recordSpecAttr(sp, k, v)
	}
}

func recordReqToolPremise(sp *activeChainRuleSpec, atom ast.Atom) {
	if len(atom.Args) < 3 {
		return
	}
	if tc, okTC := astStringVal(atom.Args[1]); okTC {
		sp.toolClass = strings.ToLower(tc)
	}
	if tgt, okT := astStringVal(atom.Args[2]); okT {
		sp.eqTargets = append(sp.eqTargets, tgt)
	}
}

func recordReqVerbPremise(sp *activeChainRuleSpec, atom ast.Atom) {
	if len(atom.Args) < 2 {
		return
	}
	if v, okV := astStringVal(atom.Args[1]); okV {
		verbToClass := map[string]string{"READ": "file_read", "WRIT": "file_write", "DEL": "delete"}
		if tc, ok := verbToClass[strings.ToUpper(v)]; ok {
			sp.toolClass = tc
		}
	}
}

func recordSpecAttr(sp *activeChainRuleSpec, k, v string) {
	switch k {
	case "gate_harness":
		sp.agent = NormalizeAgentName(v)
	case "gate_tool_class":
		sp.toolClass = strings.ToLower(strings.TrimSpace(v))
	case "memory_op":
		sp.isMemoryGov = true
	case "door_name":
		sp.doorName = v
	case "gate_target":
		if strings.TrimSpace(v) != "" && v != "Target" {
			sp.eqTargets = append(sp.eqTargets, v)
		}
	case "quorum_signed":
		sp.hasQuorum = true
		sp.reqs = append(sp.reqs, chainReq{key: k, val: v})
	case "untrusted_channel":
		sp.hasUntrust = true
		sp.reqs = append(sp.reqs, chainReq{key: k, val: v})
	default:
		if k == "no_funds" || v == "no_funds" {
			sp.hasNoFunds = true
		}
		if strings.HasPrefix(k, "chain_hop_") || strings.HasPrefix(k, "subrule_") {
			sp.hasChainHop = true
			stepNo, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(k, "chain_hop_"), "subrule_"))
			sp.reqs = append(sp.reqs, chainReq{key: k, val: v, seq: stepNo})
		}
	}
}

func astStringVal(t ast.BaseTerm) (string, bool) {
	c, ok := t.(ast.Constant)
	if !ok || c.Type != ast.StringType {
		return "", false
	}
	return c.Symbol, true
}

func ruleMatchesIncoming(sp activeChainRuleSpec, call incomingGateCall) bool {
	if sp.agent != "" && sp.agent != call.harness {
		return false
	}
	return matchesTargetIgnoringAgent(sp, call)
}

func matchesTargetIgnoringAgent(sp activeChainRuleSpec, call incomingGateCall) bool {
	if sp.doorName != "" && !strings.EqualFold(sp.doorName, call.doorName) {
		return false
	}
	candidates := make([][2]string, 1, 1+len(call.subActions))
	candidates[0] = [2]string{call.toolClass, call.target}
	for _, sa := range call.subActions {
		candidates = append(candidates, [2]string{strings.ToLower(sa.ToolClass), sa.Canonical})
	}
	for _, cand := range candidates {
		if sp.toolClass != "" && !toolClassMatches(sp.toolClass, cand[0], call.verb) {
			continue
		}
		if targetConstraintsMatch(sp, cand[1]) {
			return true
		}
	}
	return false
}

func toolClassMatches(want, gotTC, gotVerb string) bool {
	return want == gotTC || (want == "delete" && gotVerb == "DEL")
}

func targetConstraintsMatch(sp activeChainRuleSpec, target string) bool {
	lowTgt := strings.ToLower(filepath.ToSlash(strings.TrimSpace(target)))
	for _, eq := range sp.eqTargets {
		if !strings.EqualFold(strings.TrimSpace(eq), strings.TrimSpace(target)) {
			return false
		}
	}
	for _, sub := range sp.contains {
		if !strings.Contains(lowTgt, strings.ToLower(sub)) {
			return false
		}
	}
	for _, pre := range sp.prefixes {
		if !strings.HasPrefix(lowTgt, strings.ToLower(pre)) {
			return false
		}
	}
	return true
}

func evaluateRuleReqs(reqs []chainReq, isMemoryGov bool, ev ruleEvalContext) ([]chainReq, bool, bool) {
	var minSeq uint64
	usedBrowseUntrust := false
	matched := make([]chainReq, 0, len(reqs))
	for _, req := range reqs {
		nextSeq, usedBrowse, ok := evaluateSingleReq(req, isMemoryGov, ev, minSeq)
		if !ok {
			return nil, false, false
		}
		if usedBrowse {
			usedBrowseUntrust = true
		}
		minSeq = nextSeq
		matched = append(matched, req)
	}
	return matched, usedBrowseUntrust, true
}

func evaluateSingleReq(req chainReq, isMemoryGov bool, ev ruleEvalContext, minSeq uint64) (uint64, bool, bool) {
	switch {
	case req.key == "quorum_signed":
		return minSeq, false, req.val == ev.quorumSigned
	case req.key == "untrusted_channel":
		effUntrust := ev.strictUntrusted
		usedBrowse := false
		if !effUntrust && !isMemoryGov && ev.browsedWeb {
			effUntrust = true
			usedBrowse = true
		}
		return minSeq, usedBrowse, (req.val == "true") == effUntrust
	case req.val == "mode_unattended":
		return minSeq, false, isUnattendedContext(ev)
	case req.val == "no_funds":
		return minSeq, false, ev.evalZeroFunds()
	case isBranchOrEnvHopVal(req.val):
		return minSeq, false, matchesBranchOrEnv(req.val, ev.ctx, ev.target)
	case strings.HasPrefix(req.key, "subrule_"):
		seq, ok := matchSubRuleHop(req.val, ev, minSeq, make(map[string]bool), 0)
		return seq, false, ok
	default:
		seq, ok := matchHistoryHop(req.val, ev.obs, minSeq)
		return seq, false, ok
	}
}

func isUnattendedContext(ev ruleEvalContext) bool {
	if ev.unattended || strings.EqualFold(ev.ctx["mode"], "unattended") || strings.EqualFold(ev.ctx["unattended"], "true") {
		return true
	}
	return ev.harness == "cron" || ev.harness == "autopilot"
}

func isBranchOrEnvHopVal(v string) bool {
	return v == "main_branch" || v == "master_branch" || v == "release_branch" || v == "production_env"
}

func matchesBranchOrEnv(want string, ctx map[string]string, target string) bool {
	branch := strings.ToLower(firstNonEmpty(ctx["gate_git_branch"], ctx["git_branch"], ctx["branch"]))
	env := strings.ToLower(firstNonEmpty(ctx["gate_env"], ctx["env"]))
	switch want {
	case "main_branch":
		return branch == "main" || strings.HasSuffix(branch, "/main")
	case "master_branch":
		return branch == "master" || strings.HasSuffix(branch, "/master")
	case "release_branch":
		return branch == "release" || strings.HasPrefix(branch, "release/") || strings.HasPrefix(branch, "release-")
	case "production_env":
		return env == "prod" || env == "production" || hasProdEnvSegment(target)
	}
	return false
}

// hasProdEnvSegment checks whether target contains an exact path/file/domain segment "prod" or "production"
// without false-positiving on words like "product.md" or "reproduce.sh".
func hasProdEnvSegment(target string) bool {
	low := strings.ToLower(strings.TrimSpace(target))
	if low == "" {
		return false
	}
	segStart := 0
	for i := 0; i <= len(low); i++ {
		if i == len(low) || isSegmentSep(low[i]) {
			seg := low[segStart:i]
			if seg == "prod" || seg == "production" {
				return true
			}
			segStart = i + 1
		}
	}
	return false
}

func isSegmentSep(b byte) bool {
	switch b {
	case '/', '\\', '.', '-', '_', ':', ' ', '\t', '=', '?', '&':
		return true
	}
	return false
}

func matchHistoryHop(hopVal string, obs []GateObservation, minSeq uint64) (uint64, bool) {
	return matchHistoryHopWithMode(hopVal, obs, minSeq, false)
}

func matchSubRuleTerminalHop(hopVal string, obs []GateObservation, minSeq uint64, exceptSlugs []string) (uint64, bool) {
	want := strings.ToLower(strings.TrimSpace(hopVal))
	if want == "" {
		return minSeq, true
	}
	for _, o := range obs {
		if o.Seq <= minSeq || !observationMatchesHop(o, want) {
			continue
		}
		if len(exceptSlugs) > 0 && observationExcludedBySlugs(o, exceptSlugs) {
			continue
		}
		return o.Seq, true
	}
	return 0, false
}

func observationExcludedBySlugs(o GateObservation, exceptSlugs []string) bool {
	call := incomingGateCall{
		harness:   o.Harness,
		toolClass: o.ToolClass,
		verb:      o.Verb,
		doorName:  o.DoorName,
		target:    o.Target,
	}
	for _, slug := range exceptSlugs {
		if incomingMatchesExceptSlug(call, o.ToolClass, slug) {
			return true
		}
	}
	return false
}

func matchHistoryHopWithMode(hopVal string, obs []GateObservation, minSeq uint64, includeBlocked bool) (uint64, bool) {
	want := strings.ToLower(strings.TrimSpace(hopVal))
	if want == "" {
		return minSeq, true
	}
	for _, o := range obs {
		if !includeBlocked && o.Blocked {
			continue
		}
		if o.Seq > minSeq && observationMatchesHop(o, want) {
			return o.Seq, true
		}
	}
	return 0, false
}

func observationMatchesHop(o GateObservation, want string) bool {
	switch {
	case strings.HasPrefix(want, "read_"):
		return (o.ToolClass == "file_read" || o.Verb == "READ") && targetMatchesHopSlug(o.Target, strings.TrimPrefix(want, "read_"))
	case strings.HasPrefix(want, "write_"):
		return (o.ToolClass == "file_write" || o.Verb == "WRIT") && targetMatchesHopSlug(o.Target, strings.TrimPrefix(want, "write_"))
	case strings.HasPrefix(want, "cmd_"):
		return (o.ToolClass == "shell" || o.Verb == "EXEC") && targetMatchesHopSlug(o.Target, strings.TrimPrefix(want, "cmd_"))
	case strings.HasPrefix(want, "del_"):
		return (o.ToolClass == "delete" || o.Verb == "DEL") && targetMatchesHopSlug(o.Target, strings.TrimPrefix(want, "del_"))
	case strings.HasPrefix(want, "door_"):
		return o.DoorName != "" && targetMatchesHopSlug(o.DoorName, strings.TrimPrefix(want, "door_"))
	case strings.HasPrefix(want, "net_"):
		return (o.ToolClass == "network" || strings.Contains(o.Target, "://") || strings.Contains(o.Target, ".")) &&
			targetMatchesHopSlug(o.Target, strings.TrimPrefix(want, "net_"))
	default:
		return targetMatchesHopSlug(o.Target, want) || targetMatchesHopSlug(o.DoorName, want)
	}
}

func targetMatchesHopSlug(raw, wantSlug string) bool {
	if strings.TrimSpace(raw) == "" || wantSlug == "" {
		return false
	}
	if wantSlug == "*" {
		return true
	}
	base := filepath.Base(filepath.ToSlash(raw))
	for _, cand := range []string{base, raw} {
		for _, norm := range []string{SanitizeHopVal(cand), semframe.SlugifyLower(cand)} {
			if norm == wantSlug || strings.Contains(norm, wantSlug) {
				return true
			}
		}
	}
	return false
}

func extractActorTermFromQueries(queryAtom, prohibAtom string, queryFacts []string) string {
	for _, f := range queryFacts {
		if strings.HasPrefix(f, "req_tool(") || strings.HasPrefix(f, "req_verb(") ||
			strings.HasPrefix(f, "req_door_unlock(") || strings.HasPrefix(f, "req_memory_op(") {
			if a := extractConstActorFromAtom(f); a != "" {
				return a
			}
		}
	}
	if a := extractConstActorFromAtom(prohibAtom); a != "" {
		return a
	}
	return extractConstActorFromAtom(queryAtom)
}

func extractConstActorFromAtom(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	a, err := parse.Atom(clean)
	if err != nil {
		return ""
	}
	idx := 0
	switch a.Predicate.Symbol {
	case "req_memory_op", "forbid_memory_op", "allow_write", "allow_unseal", "allow_export":
		idx = 1
	}
	if idx >= len(a.Args) {
		return ""
	}
	if c, ok := a.Args[idx].(ast.Constant); ok {
		return c.String()
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
