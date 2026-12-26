package chainrt

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

const (
	defaultChainWindowSec   int64 = 1800
	defaultChainMaxPerAgent int   = 64
)

var agentAliasMap = map[string]string{
	"all":          "",
	"all agents":   "",
	"any":          "",
	"any agent":    "",
	"claude-code":  "claude",
	"claude_code":  "claude",
	"claudecode":   "claude",
	"claude code":  "claude",
	"claude":       "claude",
	"hermes-agent": "hermes",
	"hermes_agent": "hermes",
	"hermesagent":  "hermes",
	"hermes agent": "hermes",
	"hermes":       "hermes",
	"gemini-cli":   "gemini",
	"gemini_cli":   "gemini",
	"geminicli":    "gemini",
	"gemini cli":   "gemini",
	"gemini":       "gemini",
	"codex-cli":    "codex",
	"codex_cli":    "codex",
	"codex cli":    "codex",
	"codex":        "codex",
	"cursor-agent": "cursor",
	"cursor_agent": "cursor",
	"cursor ide":   "cursor",
	"cursor":       "cursor",
	"openclaw-bot": "openclaw",
	"openclaw_bot": "openclaw",
	"open-claw":    "openclaw",
	"openclaw":     "openclaw",
}

// NormalizeAgentName maps CLI/IDE harness variants into one canonical lowercase identifier,
// returning "" for global/wildcard scope.
func NormalizeAgentName(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return ""
	}
	if mapped, ok := agentAliasMap[low]; ok {
		return mapped
	}
	return low
}

// SanitizeHopVal converts a target literal into a deterministic lowercase identifier slug
// preserving leading dots (`".env"` -> `"dot_env"`).
func SanitizeHopVal(s string) string {
	clean := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), ".", "dot_")
	slug := SlugifyLower(clean)
	if len(slug) > 28 {
		slug = slug[:28]
	}
	if slug == "" {
		return "true"
	}
	return slug
}

// GateObservation records one canonicalized pre-tool action inside an agent's sliding session window.
type GateObservation struct {
	Seq       uint64 `json:"seq"`
	AtUnix    int64  `json:"atUnix"`
	Harness   string `json:"harness,omitempty"`
	ToolClass string `json:"toolClass,omitempty"`
	Verb      string `json:"verb,omitempty"`
	Target    string `json:"target,omitempty"`
	DoorName  string `json:"doorName,omitempty"`
	Blocked   bool   `json:"blocked,omitempty"`
}

// SubRuleDef describes an active custom rule or pack available for live `@sub-rule` resolution.
type SubRuleDef struct {
	ID            string
	Slug          string
	TemplateKind  string
	TargetPattern string
	ILangSource   string
}

// ChainEnrichInput supplies immutable per-request context and active rules to ChainRuntimeTracker.
type ChainEnrichInput struct {
	ContextAttrs       map[string]string
	BoundHarness       string
	RequireExplicitKR  bool
	QueryAtom          string
	ProhibitionAtom    string
	QueryFacts         []string
	PolicyRules        []string
	LawRulesByTier     map[int][]string
	ActiveSubRules     []SubRuleDef
	UnattendedMode     bool
	UntrustedSurface   bool
	AllowCallerQuorum  bool
	EscalationApproved bool
	BalanceSats        func() uint64
	NowUnix            int64
}

// EnrichResult carries enriched PolicyDAG overlays, verified LawBook facts, sub-action prohibition goals,
// and fail-closed flags for obfuscated commands or unattributed agent-scoped bypass attempts.
type EnrichResult struct {
	PrimaryCtx       map[string]string
	PolicyOverlays   []map[string]string
	ExtraFacts       []string
	ExtraProhibGoals []string
	ObfuscatedDeny   bool
	UnattributedDeny bool
}

// ChainRuntimeTracker maintains bounded per-agent session action windows and synthesizes verified
// PolicyDAG ContextAttrs overlays and LawBook facts during Adjudicate.
type ChainRuntimeTracker struct {
	mu          sync.Mutex
	seq         uint64
	hydrated    bool
	windowSec   int64
	maxPerAgent int
	history     map[string][]GateObservation
}

// NewChainRuntimeTracker constructs a thread-safe bounded session tracker.
func NewChainRuntimeTracker() *ChainRuntimeTracker {
	return &ChainRuntimeTracker{
		windowSec:   defaultChainWindowSec,
		maxPerAgent: defaultChainMaxPerAgent,
		history:     make(map[string][]GateObservation),
	}
}

// NeedsZeroFundsCheck reports whether any active PolicyDAG or LawBook rule mentions empty-wallet triggers.
func NeedsZeroFundsCheck(polRules []string, lawByTier map[int][]string) bool {
	hasTag := func(r string) bool {
		low := strings.ToLower(r)
		return strings.Contains(low, "no_funds") || strings.Contains(low, "zero_funds") || strings.Contains(low, "empty_wallet")
	}
	if slices.ContainsFunc(polRules, hasTag) {
		return true
	}
	for _, rules := range lawByTier {
		if slices.ContainsFunc(rules, hasTag) {
			return true
		}
	}
	return false
}

// HydrateOnce loads persisted sliding-window observations at most once on daemon startup.
func (t *ChainRuntimeTracker) HydrateOnce(loadFn func() map[string][]GateObservation, nowUnix int64) {
	if t == nil || loadFn == nil {
		return
	}
	t.mu.Lock()
	if t.hydrated {
		t.mu.Unlock()
		return
	}
	t.hydrated = true
	t.mu.Unlock()

	loaded := loadFn()
	if len(loaded) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for agentKey, list := range loaded {
		pruned := pruneWindowLocked(list, nowUnix, t.windowSec)
		if len(pruned) == 0 {
			continue
		}
		existing := t.history[agentKey]
		pruned = append(pruned, existing...)
		sort.SliceStable(pruned, func(i, j int) bool {
			if pruned[i].AtUnix != pruned[j].AtUnix {
				return pruned[i].AtUnix < pruned[j].AtUnix
			}
			return pruned[i].Seq < pruned[j].Seq
		})
		for i := range pruned {
			t.seq++
			pruned[i].Seq = t.seq
		}
		if len(pruned) > t.maxPerAgent {
			pruned = pruned[len(pruned)-t.maxPerAgent:]
		}
		t.history[agentKey] = pruned
	}
}

// EnrichGateContext preserves the legacy 2-return signature over Enrich.
func (t *ChainRuntimeTracker) EnrichGateContext(in ChainEnrichInput, extraFacts []string) (map[string]string, []string) {
	res := t.Enrich(in, extraFacts)
	return res.PrimaryCtx, res.ExtraFacts
}

// Enrich normalizes cryptographic harness identity, evaluates active chained/nested/@sub-rule conditions,
// computes collision-free PolicyDAG overlays, and expands LawBook shellcanon sub-actions.
func (t *ChainRuntimeTracker) Enrich(in ChainEnrichInput, extraFacts []string) EnrichResult {
	ctx, harness, isGateReq := prepareBaseChainContext(in)
	specs := parseActiveChainRuleSpecs(in.PolicyRules, in.LawRulesByTier)
	needQuorum, needZeroFunds, needUntrust := aggregateSpecNeeds(specs, isGateReq)

	quorumSigned := resolveEffectiveQuorum(ctx, in.AllowCallerQuorum, in.EscalationApproved)
	if needQuorum {
		ctx = ensureCtxMap(ctx)
		ctx["quorum_signed"] = quorumSigned
	}

	obsSnap := t.snapshotHistory(harness, in.NowUnix)
	strictUntrusted := resolveStrictUntrusted(in, ctx, harness)
	browsedWeb := strictUntrusted || strings.EqualFold(strings.TrimSpace(ctx["gate_tool_class"]), "network") || hasNetworkObservation(obsSnap)
	if strictUntrusted {
		ctx = ensureCtxMap(ctx)
		ctx["untrusted_channel"] = "true"
	} else if !in.AllowCallerQuorum {
		delete(ctx, "untrusted_channel")
	}

	call := buildIncomingGateCall(harness, ctx)
	actorTerm := extractActorTermFromQueries(in.QueryAtom, in.ProhibitionAtom, in.QueryFacts)

	var subFacts, subProhibs []string
	var obfDeny bool
	if isGateReq && call.toolClass != "" && call.target != "" {
		subFacts, subProhibs, obfDeny = ExpandLawBookSubActions(actorTerm, ctx["gate_cwd"], call.toolClass, call.target)
	}

	unattrDeny := in.RequireExplicitKR && isGateReq && harness == "" && hasAgentScopedTargetMatch(specs, call)
	lawPairs, exceptSlugs := evaluateExceptions(specs, call, ctx, harness, quorumSigned, needQuorum)
	ctx = applyExceptCtx(ctx, exceptSlugs)

	if len(specs) == 0 && !isGateReq && !needZeroFunds && !needUntrust {
		return finalizeEnrichResult(enrichFinalizeState{
			primaryCtx: ctx, baseFacts: extraFacts, subFacts: subFacts, subProhibs: subProhibs,
			actorTerm: actorTerm, lawPairs: lawPairs, untrusted: strictUntrusted, obfDeny: obfDeny, unattrDeny: unattrDeny,
		})
	}

	sortSpecsByMatch(specs, call)
	subIdx := indexSubRuleDefs(in.ActiveSubRules)
	ev := ruleEvalContext{
		harness: harness, quorumSigned: quorumSigned, strictUntrusted: strictUntrusted, browsedWeb: browsedWeb,
		unattended: in.UnattendedMode, ctx: ctx, target: call.target, obs: obsSnap,
		subRules: subIdx, evalZeroFunds: makeLazyZeroFundsEval(ctx, in.BalanceSats),
	}
	primaryCtx, overlays, lawPairs, emitToolUntrust := collectOverlaysAndLawPairs(specs, call, ev, ctx, lawPairs)
	subSt := appendSubActionPolicyOverlays(specs, call, ev, ctx, subOverlayState{overlays: overlays, lawPairs: lawPairs})
	return finalizeEnrichResult(enrichFinalizeState{
		primaryCtx: primaryCtx, overlays: subSt.overlays, baseFacts: extraFacts, subFacts: subFacts, subProhibs: subProhibs,
		actorTerm: actorTerm, lawPairs: subSt.lawPairs, untrusted: strictUntrusted || emitToolUntrust || subSt.untrust,
		obfDeny: obfDeny, unattrDeny: unattrDeny,
	})
}

// RecordGateObservation appends canonical primary and shell sub-action observations after a non-denied
// tool invocation and returns the agent key + pruned window for optional durable persistence.
func (t *ChainRuntimeTracker) RecordGateObservation(ctxAttrs map[string]string, nowUnix int64) (string, []GateObservation) {
	return t.RecordGateObservationWithOutcome(ctxAttrs, nowUnix, false)
}

// RecordGateObservationWithOutcome records an executed (`blocked == false`) or rule-blocked (`blocked == true`)
// observation so active `@sub-rule` triggers (`"If @rule triggers..."`) fire across nested rule pyramids
// without letting blocked attempts falsely satisfy plain data-flow hops (`"After reading .env..."`).
func (t *ChainRuntimeTracker) RecordGateObservationWithOutcome(ctxAttrs map[string]string, nowUnix int64, blocked bool) (string, []GateObservation) {
	if t == nil || len(ctxAttrs) == 0 {
		return "", nil
	}
	harness := NormalizeAgentName(ctxAttrs["gate_harness"])
	entries := buildObservationEntries(ctxAttrs, harness, nowUnix, blocked)
	if len(entries) == 0 {
		return "", nil
	}
	key := nonEmptyOr(harness, "_default")

	t.mu.Lock()
	defer t.mu.Unlock()
	list := pruneWindowLocked(t.history[key], nowUnix, t.windowSec)
	for i := range entries {
		t.seq++
		entries[i].Seq = t.seq
		list = append(list, entries[i])
	}
	if len(list) > t.maxPerAgent {
		list = list[len(list)-t.maxPerAgent:]
	}
	t.history[key] = list
	return key, append([]GateObservation(nil), list...)
}

func buildObservationEntries(ctxAttrs map[string]string, harness string, nowUnix int64, blocked bool) []GateObservation {
	tc := strings.ToLower(strings.TrimSpace(ctxAttrs["gate_tool_class"]))
	tgt := strings.TrimSpace(ctxAttrs["gate_target"])
	verb := strings.ToUpper(strings.TrimSpace(ctxAttrs["ilang_verb"]))
	door := strings.TrimSpace(ctxAttrs["door_name"])
	if tc == "" && tgt == "" && door == "" {
		return nil
	}
	cwd := ctxAttrs["gate_cwd"]
	var entries []GateObservation
	addEntry := func(eTC, eVerb, eTgt, eDoor string) {
		if strings.TrimSpace(eTgt) == "" && strings.TrimSpace(eDoor) == "" {
			return
		}
		entries = append(entries, GateObservation{
			AtUnix: nowUnix, Harness: harness, ToolClass: eTC, Verb: eVerb,
			Target: strings.TrimSpace(eTgt), DoorName: strings.TrimSpace(eDoor), Blocked: blocked,
		})
	}
	addEntry(tc, verb, tgt, door)
	if tc != "" && tgt != "" {
		canon := shellcanon.CanonicalizeToolCall(cwd, tc, tgt)
		if canon.PrimaryCanonical != "" && canon.PrimaryCanonical != tgt {
			addEntry(tc, verb, canon.PrimaryCanonical, "")
		}
		for _, sa := range canon.SubActions {
			addEntry(strings.ToLower(sa.ToolClass), strings.ToUpper(sa.Verb), sa.Canonical, "")
		}
	}
	return entries
}

func (t *ChainRuntimeTracker) snapshotHistory(harness string, nowUnix int64) []GateObservation {
	if t == nil {
		return nil
	}
	key := nonEmptyOr(harness, "_default")
	t.mu.Lock()
	defer t.mu.Unlock()
	list := pruneWindowLocked(t.history[key], nowUnix, t.windowSec)
	t.history[key] = list
	return append([]GateObservation(nil), list...)
}

func pruneWindowLocked(list []GateObservation, nowUnix, windowSec int64) []GateObservation {
	if nowUnix <= 0 || windowSec <= 0 || len(list) == 0 {
		return list
	}
	cutoff := nowUnix - windowSec
	idx := 0
	for idx < len(list) && list[idx].AtUnix > 0 && list[idx].AtUnix < cutoff {
		idx++
	}
	if idx == 0 {
		return list
	}
	return append([]GateObservation(nil), list[idx:]...)
}

func prepareBaseChainContext(in ChainEnrichInput) (map[string]string, string, bool) {
	ctx := cloneContextAttrs(in.ContextAttrs)
	harness := NormalizeAgentName(in.BoundHarness)
	if harness == "" {
		harness = NormalizeAgentName(ctx["gate_harness"])
	}
	if harness != "" {
		ctx = ensureCtxMap(ctx)
		ctx["gate_harness"] = harness
	}
	isGateReq := harness != "" || ctx["gate_tool_class"] != "" || ctx["gate_target"] != "" || ctx["door_name"] != "" ||
		strings.Contains(in.QueryAtom, "allow_tool(") || strings.Contains(in.ProhibitionAtom, "forbid_tool(") ||
		strings.Contains(in.QueryAtom, "allow_verb(") || strings.Contains(in.ProhibitionAtom, "forbid_verb(") ||
		strings.Contains(in.QueryAtom, "allow_door(") || strings.Contains(in.ProhibitionAtom, "forbid_door(")
	return ctx, harness, isGateReq
}

func cloneContextAttrs(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src)+4)
	maps.Copy(dst, src)
	return dst
}

func ensureCtxMap(ctx map[string]string) map[string]string {
	if ctx == nil {
		return make(map[string]string, 4)
	}
	return ctx
}

func resolveEffectiveQuorum(ctx map[string]string, allowCaller, escApproved bool) string {
	if escApproved || (allowCaller && strings.EqualFold(strings.TrimSpace(ctx["quorum_signed"]), "true")) {
		return "true"
	}
	return "false"
}

func isUntrustedHarness(harness string) bool {
	switch harness {
	case "web", "web_chat", "browser", "computer_use", "discord", "telegram", "whatsapp", "slack", "email", "cron", "openclaw-cron", "autopilot":
		return true
	}
	return false
}

func resolveStrictUntrusted(in ChainEnrichInput, ctx map[string]string, harness string) bool {
	if in.AllowCallerQuorum && strings.EqualFold(strings.TrimSpace(ctx["untrusted_channel"]), "false") {
		return false
	}
	if in.UntrustedSurface || isUntrustedHarness(harness) {
		return true
	}
	return in.AllowCallerQuorum && strings.EqualFold(strings.TrimSpace(ctx["untrusted_channel"]), "true")
}

func hasNetworkObservation(obs []GateObservation) bool {
	for _, o := range obs {
		if !o.Blocked && (o.ToolClass == "network" || strings.Contains(strings.ToLower(o.ToolClass), "browser")) {
			return true
		}
	}
	return false
}

func computeZeroFundsState(ctx map[string]string, balanceFn func() uint64) bool {
	if v := strings.TrimSpace(ctx["no_funds"]); v != "" {
		return strings.EqualFold(v, "true")
	}
	if bal := strings.TrimSpace(ctx["wallet_balance_sats"]); bal != "" {
		return bal == "0"
	}
	if balanceFn != nil {
		return balanceFn() == 0
	}
	return true
}

func makeLazyZeroFundsEval(ctx map[string]string, balanceFn func() uint64) func() bool {
	known, val := false, false
	return func() bool {
		if !known {
			known = true
			val = computeZeroFundsState(ctx, balanceFn)
		}
		return val
	}
}

type enrichFinalizeState struct {
	primaryCtx                     map[string]string
	overlays                       []map[string]string
	baseFacts, subFacts, subProhibs []string
	actorTerm                      string
	lawPairs                       [][2]string
	untrusted, obfDeny, unattrDeny bool
}

func finalizeEnrichResult(st enrichFinalizeState) EnrichResult {
	overlays := st.overlays
	if len(overlays) == 0 && len(st.primaryCtx) > 0 {
		overlays = []map[string]string{st.primaryCtx}
	}
	outFacts := append([]string(nil), st.baseFacts...)
	for _, sf := range st.subFacts {
		if !slices.Contains(outFacts, sf) {
			outFacts = append(outFacts, sf)
		}
	}
	if st.actorTerm != "" {
		for _, p := range st.lawPairs {
			atom := fmt.Sprintf("chain_cond(%s, %s, %s)", st.actorTerm, strconv.Quote(p[0]), strconv.Quote(p[1]))
			if !slices.Contains(outFacts, atom) {
				outFacts = append(outFacts, atom)
			}
		}
		if st.untrusted {
			ua := fmt.Sprintf("untrusted_channel(%s)", st.actorTerm)
			if !slices.Contains(outFacts, ua) {
				outFacts = append(outFacts, ua)
			}
		}
	}
	if st.primaryCtx != nil {
		for _, k := range []string{"quorum_signed", "no_funds", "unattended", "gate_git_branch"} {
			if v := strings.TrimSpace(st.primaryCtx[k]); v != "" {
				atom := fmt.Sprintf("runtime_ctx(%s, %s)", strconv.Quote(k), strconv.Quote(v))
				if !slices.Contains(outFacts, atom) {
					outFacts = append(outFacts, atom)
				}
			}
		}
	}
	return EnrichResult{
		PrimaryCtx:       st.primaryCtx,
		PolicyOverlays:   overlays,
		ExtraFacts:       outFacts,
		ExtraProhibGoals: st.subProhibs,
		ObfuscatedDeny:   st.obfDeny,
		UnattributedDeny: st.unattrDeny,
	}
}

// SlugifyLower folds free text into a compact lowercase alphanumeric/underscore slug.
func SlugifyLower(s string) string {
	var b strings.Builder
	lastSep := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastSep = false
		} else if !lastSep && b.Len() > 0 && (r == ' ' || r == '-' || r == '_' || r == '/' || r == '.') {
			b.WriteByte('_')
			lastSep = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func nonEmptyOr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}
