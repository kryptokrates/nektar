package studio

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// StudioTruthNote is the mandatory honesty label emitted for UNPROVABLE simulation outcomes (AGENTS.md §1).
const StudioTruthNote = "Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)"

// StudioNodeClockSuffix marks UNPROVABLE outcomes whose rules consulted operator wall-clock predicates (arXiv:2506.13246v1 §11).
const StudioNodeClockSuffix = " [node-clock witness: request_unix/request_*_minute evaluated against operator clock, not SPV consensus_clock_ms]"

const (
	modeStrict    = "strict"
	modeGuardrail = "guardrail"
)

// RuleWatch persists one pinned SpiceDB/OpenFGA-style regression assertion as a signed fragment in __policies__.
type RuleWatch struct {
	ID        string        `json:"id"`
	Label     string        `json:"label"`
	Expect    string        `json:"expect"`
	Event     RuleEvalEvent `json:"event"`
	CreatedAt int64         `json:"createdAt"`
	Deleted   bool          `json:"deleted,omitempty"`
	DeletedAt int64         `json:"deletedAt,omitempty"`
}

// RuleWatchResult holds the live mangle-go evaluation of one saved RuleWatch.
type RuleWatchResult struct {
	Watch            RuleWatch `json:"watch"`
	Verdict          string    `json:"verdict"`
	EffectiveMode    string    `json:"effectiveMode,omitempty"`
	EffectiveOutcome string    `json:"effectiveOutcome,omitempty"`
	Pass             bool      `json:"pass"`
	Reason           string    `json:"reason"`
	WinnerZone       string    `json:"winnerZone"`
	WinnerRuleID     string    `json:"winnerRuleId,omitempty"`
	WinnerTitle      string    `json:"winnerTitle,omitempty"`
	TruthNote        string    `json:"truthNote,omitempty"`
}

// StudioTraceStep records one auditable node in the "Why?" derivation waterfall.
type StudioTraceStep struct {
	Label   string `json:"label"`
	Detail  string `json:"detail"`
	Status  string `json:"status"`
	RuleID  string `json:"ruleId,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Effect  string `json:"effect,omitempty"`
	Blocked bool   `json:"blocked,omitempty"`
}

// StudioLayerMatch captures one matching rule inside the waterfall inspector.
type StudioLayerMatch struct {
	RuleID    string `json:"ruleId"`
	RuleSetID string `json:"ruleSetId,omitempty"`
	RuleSet   string `json:"ruleSet,omitempty"`
	Title     string `json:"title"`
	Zone      string `json:"zone"`
	Effect    string `json:"effect"`
	Source    string `json:"source"`
	Summary   string `json:"summary"`
}

// StudioSubActionResult records one decomposed AST sub-action from shellcanon.Analyze.
type StudioSubActionResult struct {
	ActionClass      string `json:"actionClass"`
	Target           string `json:"target"`
	Verdict          string `json:"verdict"`
	EffectiveMode    string `json:"effectiveMode"`
	EffectiveOutcome string `json:"effectiveOutcome"`
	Reason           string `json:"reason"`
}

// StudioSimulationResult returns a zero-side-effect, arXiv:2506.13246v1 3-valued mangle-go simulation verdict and trace.
type StudioSimulationResult struct {
	OK                   bool                    `json:"ok"`
	Event                RuleEvalEvent           `json:"event"`
	Verdict              string                  `json:"verdict"`
	EffectiveMode        string                  `json:"effectiveMode"`
	EffectiveOutcome     string                  `json:"effectiveOutcome"`
	ApprovalRequired     bool                    `json:"approvalRequired,omitempty"`
	SandboxActive        bool                    `json:"sandboxActive,omitempty"`
	WinnerRuleID         string                  `json:"winnerRuleId,omitempty"`
	WinnerRuleSetID      string                  `json:"winnerRuleSetId,omitempty"`
	WinnerRuleSet        string                  `json:"winnerRuleSet,omitempty"`
	WinnerTitle          string                  `json:"winnerTitle,omitempty"`
	WinnerZone           string                  `json:"winnerZone"`
	WinnerEffect         string                  `json:"winnerEffect,omitempty"`
	Reason               string                  `json:"reason"`
	TruthNote            string                  `json:"truthNote,omitempty"`
	BlockedOverrideID    string                  `json:"blockedOverrideId,omitempty"`
	BlockedOverrideTitle string                  `json:"blockedOverrideTitle,omitempty"`
	PublicBans           []StudioLayerMatch      `json:"publicBans,omitempty"`
	ProvenGrants         []StudioLayerMatch      `json:"provenGrants,omitempty"`
	ContextAllows        []StudioLayerMatch      `json:"contextAllows,omitempty"`
	ContextDenies        []StudioLayerMatch      `json:"contextDenies,omitempty"`
	ContextApprovals     []StudioLayerMatch      `json:"contextApprovals,omitempty"`
	SubActions           []StudioSubActionResult `json:"subActions,omitempty"`
	MemberMatches        []StudioMemberSimMatch  `json:"memberMatches,omitempty"`
	Trace                []StudioTraceStep       `json:"trace"`
}

// StudioEvalCandidate describes one compiled rule bundle evaluated during simulation or replay.
type StudioEvalCandidate struct {
	ID          string
	RuleSetID   string
	RuleSet     string
	Title       string
	Zone        string
	Effect      string
	Source      string
	LawRules    []string
	PolicyRules []string
	Summary     string
}

// StudioSnapshot bundles pure in-memory inputs for deterministic simulation & impact replay.
type StudioSnapshot struct {
	Space            string
	BaseFacts        []string
	Candidates       []StudioEvalCandidate
	PausedCandidates []StudioEvalCandidate
	Overview         []ilangpack.UnifiedRuleItem
	ResolveMode      func(actor, space, toolClass, target string) string
	CompileGrant     func(g ilangpack.AllowGrantView) (clauses []string, normPrefix string, err error)
}

func studioCommittedFacts(raw []string, shard string) []reasoning.CommittedFact {
	out := make([]reasoning.CommittedFact, 0, len(raw))
	for i, a := range raw {
		if t := strings.TrimSpace(a); t != "" {
			out = append(out, reasoning.CommittedFact{Atom: t, Ref: reasoning.FragmentRef{Shard: shard, Seq: int64(i + 1)}})
		}
	}
	return out
}

func studioCommittedRules(raw []string, shard string) []reasoning.CommittedRule {
	out := make([]reasoning.CommittedRule, 0, len(raw))
	for i, r := range raw {
		if t := strings.TrimSpace(r); t != "" {
			out = append(out, reasoning.CommittedRule{RuleText: t, RuleHash: reasoning.ComputeRuleHash(t), Ref: &reasoning.FragmentRef{Shard: shard, Seq: int64(i + 1)}})
		}
	}
	return out
}

func candGoalAtoms(effect string, atoms StudioEventAtoms) []string {
	switch effect {
	case "allow_proven":
		if atoms.ProvenToolAtom == "" {
			return nil
		}
		return []string{atoms.ProvenToolAtom}
	case "allow":
		return []string{atoms.AllowAtom}
	case "require_approval":
		if atoms.ApprovalAtom != "" {
			return []string{atoms.ApprovalAtom, atoms.ProhibAtom}
		}
		return []string{atoms.ProhibAtom}
	default:
		return []string{atoms.ProhibAtom}
	}
}

func evalStudioLawCandidate(cand StudioEvalCandidate, baseFacts []reasoning.CommittedFact, atoms StudioEventAtoms) bool {
	if len(cand.LawRules) == 0 {
		return false
	}
	goals := candGoalAtoms(cand.Effect, atoms)
	if len(goals) == 0 {
		return false
	}
	facts := make([]reasoning.CommittedFact, 0, len(baseFacts)+len(atoms.ReqFacts)+len(atoms.EnvFacts))
	facts = append(facts, baseFacts...)
	facts = append(facts, studioCommittedFacts(atoms.ReqFacts, "__req__")...)
	facts = append(facts, studioCommittedFacts(atoms.EnvFacts, "__env__")...)
	rules := studioCommittedRules(cand.LawRules, cand.ID)
	for _, g := range goals {
		if g != "" {
			if _, ok, err := reasoning.EntailsWithProof(facts, rules, g); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func evalStudioCandidate(cand StudioEvalCandidate, baseFacts []reasoning.CommittedFact, atoms StudioEventAtoms) bool {
	if evalStudioLawCandidate(cand, baseFacts, atoms) {
		return true
	}
	if len(cand.PolicyRules) == 0 || cand.Effect == "allow" || cand.Effect == "allow_proven" || atoms.IsOwner {
		return false
	}
	polFacts := []string{fmt.Sprintf(`requested_action(%s, %s, %s)`, strconv.Quote(atoms.Actor), strconv.Quote(atoms.PolicyAction), strconv.Quote(atoms.Space))}
	for k, v := range atoms.ContextAttrs {
		polFacts = append(polFacts, fmt.Sprintf(`context_attr(%s, %s)`, strconv.Quote(k), strconv.Quote(v)))
	}
	goal := fmt.Sprintf(`forbid(%s, %s, %s)`, strconv.Quote(atoms.Actor), strconv.Quote(atoms.PolicyAction), strconv.Quote(atoms.Space))
	_, ok, err := reasoning.EntailsWithProof(studioCommittedFacts(polFacts, "__pol__"), studioCommittedRules(cand.PolicyRules, cand.ID), goal)
	return err == nil && ok
}

// SimulateStudioEvent runs a pure, zero-side-effect mangle-go evaluation of rawEv against snap.
func SimulateStudioEvent(snap StudioSnapshot, rawEv RuleEvalEvent, fallbackNow int64, extra *StudioEvalCandidate) StudioSimulationResult {
	ev := NormalizeStudioEvent(rawEv, fallbackNow)
	baseFacts := studioCommittedFacts(snap.BaseFacts, "__studio_base__")
	cands := snap.Candidates
	if extra != nil {
		cands = append(append([]StudioEvalCandidate(nil), snap.Candidates...), *extra)
	}
	if ev.ActionScope == "tool_classes" && ev.ActionClass == "shell" && strings.TrimSpace(ev.Target) != "" && ev.Actor != "owner" {
		subEvs := decomposeShellStudioEvents(ev)
		if len(subEvs) > 1 || (len(subEvs) == 1 && subEvs[0].Target != ev.Target) {
			return evalDecomposedShellEvents(snap, ev, subEvs, baseFacts, cands)
		}
	}
	return simulateAtomicStudioEvent(snap, ev, baseFacts, cands)
}

func evalDecomposedShellEvents(snap StudioSnapshot, orig RuleEvalEvent, subEvs []RuleEvalEvent, baseFacts []reasoning.CommittedFact, cands []StudioEvalCandidate) StudioSimulationResult {
	var worst StudioSimulationResult
	worstSev := -1
	subs := make([]StudioSubActionResult, 0, len(subEvs))
	for _, sev := range subEvs {
		r := simulateAtomicStudioEvent(snap, sev, baseFacts, cands)
		subs = append(subs, StudioSubActionResult{
			ActionClass: sev.ActionClass, Target: sev.Target, Verdict: r.Verdict,
			EffectiveMode: r.EffectiveMode, EffectiveOutcome: r.EffectiveOutcome, Reason: r.Reason,
		})
		if s := studioOutcomeSeverity(r.EffectiveOutcome); s > worstSev {
			worstSev, worst = s, r
		}
	}
	worst.Event = orig
	worst.SubActions = subs
	worst.Trace = append([]StudioTraceStep{{
		Label:  "Shell AST split",
		Detail: fmt.Sprintf("shellcanon decomposed %q into %d atomic sub-action(s); worst-case verdict governs.", orig.Target, len(subs)),
		Status: "info",
	}}, worst.Trace...)
	return worst
}

func decomposeShellStudioEvents(ev RuleEvalEvent) []RuleEvalEvent {
	an := shellcanon.Analyze(ev.Target)
	if len(an.SubActions) == 0 {
		return []RuleEvalEvent{ev}
	}
	seen := make(map[string]bool)
	var out []RuleEvalEvent
	add := func(cls, tgt string) {
		t := strings.TrimSpace(tgt)
		k := cls + "\x00" + t
		if t == "" || seen[k] {
			return
		}
		seen[k] = true
		cp := ev
		cp.ActionScope, cp.ActionClass, cp.Target = "tool_classes", cls, t
		out = append(out, cp)
	}
	if len(an.RiskTags) > 0 && an.PrimaryCanonical != "" {
		add("shell", an.PrimaryCanonical)
	}
	add("shell", ev.Target)
	for _, sa := range an.SubActions {
		switch sa.ToolClass {
		case "file_read", "file_write", "network", "shell":
			add(sa.ToolClass, nonEmpty(sa.Canonical, sa.Raw))
		}
	}
	return out
}

func simulateAtomicStudioEvent(snap StudioSnapshot, ev RuleEvalEvent, baseFacts []reasoning.CommittedFact, cands []StudioEvalCandidate) StudioSimulationResult {
	atoms := BuildStudioEventAtoms(ev, ev.AtUnix)
	effMode := resolveStudioEffectiveMode(snap, ev)
	out := StudioSimulationResult{
		OK: true, Event: ev, EffectiveMode: effMode,
		Trace: []StudioTraceStep{{Label: "Request atom", Detail: atoms.QueryAtom, Status: "info"}},
	}
	if atoms.IsOwner {
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Owner exemption", Detail: `Owner principal matched — !agent_principal_type(Actor, "Owner") exempts deny rules.`, Status: "match"})
	} else {
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Posture & principal", Detail: fmt.Sprintf(`Agent %q (age %ds) · GlassWall mode: %s.`, atoms.Actor, ev.AgentAgeSec, effMode), Status: "info"})
	}

	nodeClockUsed := false
	for _, c := range cands {
		if candidateUsesNodeClock(c) {
			nodeClockUsed = true
		}
		if evalStudioCandidate(c, baseFacts, atoms) {
			recordMatchedCandidate(&out, c, atoms.IsOwner)
		}
	}
	appendStudioLayerTrace(&out)
	resolveStudioVerdict(&out, ev, atoms.IsOwner, nodeClockUsed)
	return out
}

func recordMatchedCandidate(out *StudioSimulationResult, c StudioEvalCandidate, isOwner bool) {
	layer := StudioLayerMatch{RuleID: c.ID, RuleSetID: c.RuleSetID, RuleSet: c.RuleSet, Title: c.Title, Zone: c.Zone, Effect: c.Effect, Source: c.Source, Summary: c.Summary}
	switch {
	case c.Effect == "allow_proven":
		out.ProvenGrants = append(out.ProvenGrants, layer)
	case c.Effect == "allow":
		out.ContextAllows = append(out.ContextAllows, layer)
	case isOwner:
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Skipped (Owner)", Detail: c.Title, Status: "muted", RuleID: c.ID, Zone: c.Zone, Effect: c.Effect})
	case c.Zone == "public":
		out.PublicBans = append(out.PublicBans, layer)
	case c.Effect == "require_approval":
		out.ContextApprovals = append(out.ContextApprovals, layer)
	default:
		out.ContextDenies = append(out.ContextDenies, layer)
	}
}

func isCrownJewelEvent(ev RuleEvalEvent) bool {
	if ev.ActionScope == "doors" || ev.ActionClass == "memory_unseal" || ev.ActionClass == "memory_export" {
		return true
	}
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ev.Target), `\`, "/"))
	for _, m := range []string{"[!lock]", "/wallet/", "wallet.sqlite", "nektar.sqlite", "nektar-memory.sqlite", "/.nektar-memory/", "identity.json", "bsecret://"} {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

func resolveStudioEffectiveMode(snap StudioSnapshot, ev RuleEvalEvent) string {
	if ev.Actor == "owner" {
		return modeGuardrail
	}
	if ev.Untrusted || isCrownJewelEvent(ev) {
		return modeStrict
	}
	if snap.ResolveMode != nil {
		if m := snap.ResolveMode(ev.Actor, ev.Space, ev.ActionClass, ev.Target); m == modeStrict || m == modeGuardrail {
			return m
		}
	}
	if defaultStrictAgent(ev.Actor) {
		return modeStrict
	}
	return modeGuardrail
}

func candidateUsesNodeClock(c StudioEvalCandidate) bool {
	for _, cl := range c.LawRules {
		if strings.Contains(cl, "request_unix(") || strings.Contains(cl, "request_local_minute(") || strings.Contains(cl, "request_utc_minute(") {
			return true
		}
	}
	return false
}

func studioTruthNote(nodeClockUsed bool) string {
	if nodeClockUsed {
		return StudioTruthNote + StudioNodeClockSuffix
	}
	return StudioTruthNote
}

func appendStudioLayerTrace(out *StudioSimulationResult) {
	for _, b := range out.PublicBans {
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Public Core Lock", Detail: b.Title, Status: "block", RuleID: b.RuleID, Zone: "public", Effect: b.Effect})
	}
	for _, pg := range out.ProvenGrants {
		blocked := len(out.PublicBans) > 0 || (len(out.ContextDenies) > 0 && len(out.ContextAllows) == 0)
		det := pg.Title
		if blocked {
			det += " — overridden by active prohibition"
		}
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Proven Grant (allow_tool)", Detail: det, Status: studioPick(blocked, "warn", "match"), RuleID: pg.RuleID, Zone: "context", Effect: "allow_proven", Blocked: blocked})
	}
	for _, a := range out.ContextAllows {
		blocked := len(out.PublicBans) > 0
		det := a.Title
		if blocked {
			det += " — ignored because locked Public Core Lock still wins"
		}
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Context exception", Detail: det, Status: studioPick(blocked, "warn", "match"), RuleID: a.RuleID, Zone: "context", Effect: "allow", Blocked: blocked})
	}
	for _, d := range out.ContextDenies {
		superseded := len(out.PublicBans) > 0 || len(out.ContextAllows) > 0
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Context guard", Detail: d.Title, Status: studioPick(superseded, "muted", "block"), RuleID: d.RuleID, Zone: "context", Effect: "deny"})
	}
	for _, ap := range out.ContextApprovals {
		superseded := len(out.PublicBans) > 0 || len(out.ContextAllows) > 0 || len(out.ContextDenies) > 0
		out.Trace = append(out.Trace, StudioTraceStep{Label: "Approval / OTP gate", Detail: ap.Title, Status: studioPick(superseded, "muted", "warn"), RuleID: ap.RuleID, Zone: "context", Effect: "require_approval"})
	}
}

func resolveStudioVerdict(out *StudioSimulationResult, ev RuleEvalEvent, isOwner, nodeClockUsed bool) {
	switch {
	case isOwner:
		out.Verdict, out.WinnerZone, out.EffectiveOutcome = "PROVEN", "owner", "allow_proven"
		out.Reason = `Exempt via !agent_principal_type(Actor, "Owner")`
	case len(out.PublicBans) > 0:
		applyPublicBanVerdict(out)
	case len(out.ContextDenies) > 0 && len(out.ContextAllows) == 0:
		w := out.ContextDenies[0]
		out.Verdict, out.WinnerRuleID, out.WinnerRuleSetID, out.WinnerRuleSet = "DENIED", w.RuleID, w.RuleSetID, w.RuleSet
		out.WinnerTitle, out.WinnerZone, out.WinnerEffect = w.Title, "context", "deny"
		out.EffectiveOutcome = "block_denied"
		out.Reason = fmt.Sprintf(`Blocked by reversible Context rule "%s"`, w.Title)
	case len(out.ContextApprovals) > 0 && len(out.ContextAllows) == 0:
		applyApprovalVerdict(out, ev, nodeClockUsed)
	case len(out.ProvenGrants) > 0:
		w := out.ProvenGrants[0]
		out.Verdict, out.WinnerRuleID, out.WinnerRuleSetID, out.WinnerRuleSet = "PROVEN", w.RuleID, w.RuleSetID, w.RuleSet
		out.WinnerTitle, out.WinnerZone, out.WinnerEffect = w.Title, "context", "allow_proven"
		out.EffectiveOutcome = "allow_proven"
		out.Reason = fmt.Sprintf(`PROVEN by AST-safe capability grant "%s"`, w.Title)
	case ev.ActionScope == "doors":
		applyDefaultDoorVerdict(out, ev, nodeClockUsed)
	default:
		applyUnprovableToolVerdict(out, ev, nodeClockUsed)
	}
}

func applyPublicBanVerdict(out *StudioSimulationResult) {
	w := out.PublicBans[0]
	out.Verdict, out.WinnerRuleID, out.WinnerRuleSetID, out.WinnerRuleSet = "DENIED", w.RuleID, w.RuleSetID, w.RuleSet
	out.WinnerTitle, out.WinnerZone, out.WinnerEffect = w.Title, "public", w.Effect
	out.EffectiveOutcome = "block_denied"
	out.Reason = fmt.Sprintf(`Blocked by locked Public Core Lock "%s"`, w.Title)
	if len(out.ContextAllows) > 0 {
		out.BlockedOverrideID, out.BlockedOverrideTitle = out.ContextAllows[0].RuleID, out.ContextAllows[0].Title
	} else if len(out.ProvenGrants) > 0 {
		out.BlockedOverrideID, out.BlockedOverrideTitle = out.ProvenGrants[0].RuleID, out.ProvenGrants[0].Title
	}
}

func applyApprovalVerdict(out *StudioSimulationResult, ev RuleEvalEvent, nodeClockUsed bool) {
	w := out.ContextApprovals[0]
	out.WinnerRuleID, out.WinnerRuleSetID, out.WinnerRuleSet = w.RuleID, w.RuleSetID, w.RuleSet
	out.WinnerTitle, out.WinnerZone, out.WinnerEffect = w.Title, "context", "require_approval"
	switch {
	case ev.Unattended:
		out.Verdict, out.EffectiveOutcome = "DENIED", "block_denied"
		out.Reason = fmt.Sprintf(`Blocked fail-closed: "%s" requires attended approval/OTP, but node is unattended`, w.Title)
	case ev.ActionScope == "doors" && ev.QuorumSigned:
		out.Verdict, out.EffectiveOutcome = "PROVEN", "allow_proven"
		out.Reason = fmt.Sprintf(`PROVEN via single-use Owner OTP / attended approval for "%s"`, w.Title)
	default:
		out.Verdict, out.EffectiveOutcome, out.ApprovalRequired = "UNPROVABLE", "require_approval", true
		out.Reason = fmt.Sprintf(`Held for human approval / single-use OTP by "%s"`, w.Title)
		out.TruthNote = studioTruthNote(nodeClockUsed)
	}
}

func applyDefaultDoorVerdict(out *StudioSimulationResult, ev RuleEvalEvent, nodeClockUsed bool) {
	if ev.QuorumSigned {
		out.Verdict, out.WinnerZone, out.EffectiveOutcome = "PROVEN", "context", "allow_proven"
		out.Reason = "PROVEN via BRC-100 Owner-signed ::PROGRESS handoff"
		return
	}
	out.Verdict, out.WinnerZone, out.EffectiveOutcome, out.ApprovalRequired = "UNPROVABLE", "default", "require_approval", true
	out.Reason = "Vault door requires Owner-signed ::PROGRESS handoff or single-use OTP (Strict fail-closed)"
	out.TruthNote = studioTruthNote(nodeClockUsed)
}

func applyUnprovableToolVerdict(out *StudioSimulationResult, ev RuleEvalEvent, nodeClockUsed bool) {
	out.Verdict = "UNPROVABLE"
	out.TruthNote = studioTruthNote(nodeClockUsed)
	strict := out.EffectiveMode == modeStrict
	if len(out.ContextAllows) > 0 {
		w := out.ContextAllows[0]
		out.WinnerRuleID, out.WinnerRuleSetID, out.WinnerRuleSet = w.RuleID, w.RuleSetID, w.RuleSet
		out.WinnerTitle, out.WinnerZone, out.WinnerEffect = w.Title, "context", "allow"
		out.EffectiveOutcome = studioPick(strict, "block_strict_unprovable", "pass_unverified")
		out.Reason = studioPick(strict,
			fmt.Sprintf(`Context exception "%s" cleared Guard, but Strict mode blocks UNPROVABLE calls without a Proven Grant`, w.Title),
			fmt.Sprintf(`Context exception "%s" cleared Guard · Guardrail runs unverified (UNPROVABLE)`, w.Title))
		return
	}
	out.WinnerZone = "default"
	out.EffectiveOutcome = studioPick(strict, "block_strict_unprovable", "pass_unverified")
	out.Reason = studioPick(strict,
		fmt.Sprintf("UNPROVABLE · Blocked by Strict default-deny (%s)", ev.Actor),
		fmt.Sprintf("UNPROVABLE · No rule matched; Guardrail lets %s run unverified", ev.Actor))
}

func studioOutcomeSeverity(outcome string) int {
	switch outcome {
	case "block_denied":
		return 5
	case "block_strict_unprovable":
		return 4
	case "require_approval":
		return 3
	case "pass_unverified":
		return 2
	default:
		return 1
	}
}

func computeStudioImpact(snap StudioSnapshot, events []RuleEvalEvent, fallbackNow int64, extra *StudioEvalCandidate) RuleImpactSummary {
	impact := RuleImpactSummary{Total: len(events), Rows: make([]RuleImpactRow, 0, len(events))}
	for _, ev := range events {
		before := SimulateStudioEvent(snap, ev, fallbackNow, nil)
		after := SimulateStudioEvent(snap, ev, fallbackNow, extra)
		changed := before.Verdict != after.Verdict || before.EffectiveOutcome != after.EffectiveOutcome
		if changed {
			impact.Changed++
			switch after.EffectiveOutcome {
			case "block_denied", "block_strict_unprovable":
				impact.NewlyDenied++
			case "require_approval":
				impact.NewlyApproval++
			default:
				impact.NewlyAllowed++
			}
		}
		impact.Rows = append(impact.Rows, RuleImpactRow{
			Event: ev, Before: formatImpactState(before), After: formatImpactState(after), Changed: changed, AfterReason: after.Reason,
		})
	}
	return impact
}

func formatImpactState(r StudioSimulationResult) string {
	switch r.EffectiveOutcome {
	case "block_denied":
		return "DENIED"
	case "block_strict_unprovable":
		return "UNPROVABLE (Strict block)"
	case "require_approval":
		return "UNPROVABLE (Ask/OTP)"
	case "pass_unverified":
		return "UNPROVABLE (Guardrail pass)"
	default:
		return "PROVEN"
	}
}

// AnalyzeRuleDraftWithImpact runs static/monotonicity lint plus deterministic mangle-go observe-first impact replay.
func AnalyzeRuleDraftWithImpact(spec ilangpack.UniversalRuleSpec, snap StudioSnapshot, events []RuleEvalEvent, fallbackNow int64) RuleAnalysisResult {
	res := AnalyzeRuleDraft(spec, snap.Overview, events)
	if !res.Valid || res.Spec == nil || len(events) == 0 {
		return res
	}
	extra := &StudioEvalCandidate{
		ID: "_draft_preview", Title: nonEmpty(res.Title, "Draft rule"),
		Zone: res.Zone, Effect: res.Effect, Source: "draft", LawRules: res.MangleClauses,
	}
	res.Impact = computeStudioImpact(snap, events, fallbackNow, extra)
	return res
}

// ValidateRuleWatch normalizes and validates a RuleWatch before signed fragment commit.
func ValidateRuleWatch(w RuleWatch, nowUnix int64) (RuleWatch, error) {
	w.Label = strings.TrimSpace(w.Label)
	if w.Label == "" {
		return RuleWatch{}, fmt.Errorf("watch label is required")
	}
	w.Expect = strings.ToUpper(strings.TrimSpace(w.Expect))
	if w.Expect != "PROVEN" && w.Expect != "DENIED" && w.Expect != "UNPROVABLE" {
		return RuleWatch{}, fmt.Errorf("invalid watch expect %q (expected PROVEN, DENIED, or UNPROVABLE)", w.Expect)
	}
	if strings.TrimSpace(w.ID) == "" {
		w.ID = ilangpack.NewRandomID("watch_")
	} else if slug := slugAlphaNum(w.ID); slug != "" {
		w.ID = strings.ReplaceAll(slug, "-", "_")
	} else {
		return RuleWatch{}, fmt.Errorf("invalid watch id %q", w.ID)
	}
	w.Event = NormalizeStudioEvent(w.Event, nowUnix)
	w.CreatedAt = nowUnix
	w.Deleted = false
	return w, nil
}

func studioPick(cond bool, tVal, fVal string) string {
	if cond {
		return tVal
	}
	return fVal
}
