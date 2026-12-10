package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// PresentationPlan is the slot-locked output of the LLM Presentation Planner (Step 2):
// the LLM selects committed assertions by ID ("E1", "E2", ...) and specifies template +
// allowlisted discourse connectives, with NO factual text slot to hallucinate or mutate nouns.
type PresentationPlan struct {
	Grounded *bool              `json:"grounded,omitempty"`
	Items    []PlannedAssertion `json:"items,omitempty"`
}

// PlannedAssertion selects one committed CanonicalAssertion by ID for deterministic rendering.
type PlannedAssertion struct {
	AssertionID string `json:"assertionId"`
	Template    string `json:"template,omitempty"`
	Connective  string `json:"connective,omitempty"`
}

type candidateAssertionEntry struct {
	ID        string
	Fragment  memory.RecalledFragment
	Claim     memory.RecalledClaim
	Assertion core.CanonicalAssertion
	Proven    reasoning.Claim
	LexScore  int
}

type assertionGateEvaluation struct {
	Constraint        reasoning.QuestionConstraint
	TypedAll          []candidateAssertionEntry
	Matched           []candidateAssertionEntry
	UnstructuredCount int
	PreLLMRefuse      bool
	RefuseReason      string
}

var (
	allowedCompilerConnectives = map[string]string{
		"":              "",
		"additionally":  "Additionally,",
		"additionally,": "Additionally,",
		"furthermore":   "Furthermore,",
		"furthermore,":  "Furthermore,",
		"however":       "However,",
		"however,":      "However,",
		"in contrast":   "In contrast,",
		"in contrast,":  "In contrast,",
		"meanwhile":     "Meanwhile,",
		"meanwhile,":    "Meanwhile,",
	}

	reTrailingCiteTag = regexp.MustCompile(`\s*\[(?:E?\d+|[^\]]{1,24})\]\s*\.?\s*$`)
)

const assertionPlannerSystemPrompt = `You are Nektar's Presentation Planner. You organize cryptographically committed assertions by ID without ever regenerating or rewriting factual fields.

Rules:
- Select ONLY assertion IDs (e.g. "E1", "E2") that directly answer the user's question and satisfy its exact subject, predicate, role direction, and object type.
- If multiple assertions conflict on the same subject and predicate, include ALL conflicting assertion IDs and set connective "In contrast," on the contrasting assertion.
- If Prior Conversation is provided and the question asks an exclusion follow-up (e.g. "who else", "anything else"), omit assertion IDs already answered in Prior Conversation; if no other assertions answer the question, respond ONLY with {"grounded":false,"items":[]}.
- Allowed connectives (ONLY for items after the first): "", "Additionally,", "Furthermore,", "However,", "In contrast,", "Meanwhile,". Never put any other words in connective.
- Allowed templates: "declarative", "possessive", "direct_answer".
- If none of the assertions answer the question, respond ONLY with {"grounded":false,"items":[]}.
- Respond ONLY with valid JSON matching:
{"grounded":true,"items":[{"assertionId":"E1","template":"declarative","connective":""}]}`

// SanitizeCompilerConnective enforces a strict closed allowlist on discourse transitions so an
// adversarial LLM cannot smuggle unverified propositions inside a connective field.
func SanitizeCompilerConnective(raw string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	if canonical, ok := allowedCompilerConnectives[key]; ok {
		return canonical
	}
	return ""
}

func extractActiveFragmentClaimsForEval(h memory.RecalledFragment) []memory.RecalledClaim {
	if len(h.Claims) > 0 {
		return h.Claims
	}
	txt := strings.TrimSpace(h.Text)
	if txt == "" {
		return nil
	}
	var ca *core.CanonicalAssertion
	if compiled, ok := reasoning.CompileClaimAssertion(0, txt); ok && compiled != nil {
		ca = compiled
	}
	return []memory.RecalledClaim{{
		Index:     0,
		Text:      txt,
		Assertion: ca,
		Active:    true,
	}}
}

func evaluatePlaygroundAssertionCandidates(question string, top []memory.RecalledFragment) assertionGateEvaluation {
	qc := reasoning.ParseQuestionConstraint(question)
	qTerms, shortTerms := extractPlaygroundQueryTermsAndShort(question)
	matchTerms := qTerms
	if len(matchTerms) == 0 {
		matchTerms = shortTerms
	}

	eval := assertionGateEvaluation{Constraint: qc}
	var firstMismatch string
	seenCoord := make(map[string]bool)

	for _, h := range top {
		for _, cl := range extractActiveFragmentClaimsForEval(h) {
			ct := strings.TrimSpace(cl.Text)
			if !cl.Active || ct == "" {
				continue
			}
			coord := fmt.Sprintf("%s#%d#%d", strings.ToLower(strings.TrimSpace(h.Shard)), h.Seq, cl.Index)
			if seenCoord[coord] {
				continue
			}
			seenCoord[coord] = true
			if cl.Assertion == nil {
				eval.UnstructuredCount++
				continue
			}
			entry := buildCandidateAssertionEntry(h, cl, ct, matchTerms)
			eval.TypedAll = append(eval.TypedAll, entry)
			ok, reason := reasoning.AssertionSatisfiesQuestion(qc, *cl.Assertion)
			if !ok {
				if firstMismatch == "" {
					firstMismatch = reason
				}
				continue
			}
			eval.Matched = append(eval.Matched, entry)
		}
	}

	if !qc.Recognized && len(eval.Matched) > 1 {
		eval.Matched = filterUnconstrainedAssertionMatches(eval.Matched)
	}
	for i := range eval.Matched {
		eval.Matched[i].ID = fmt.Sprintf("E%d", i+1)
	}
	if qc.Recognized && len(eval.Matched) == 0 && len(eval.TypedAll) > 0 && eval.UnstructuredCount == 0 {
		eval.PreLLMRefuse = true
		eval.RefuseReason = firstNonEmpty(firstMismatch, "no_matching_typed_assertion")
	}
	return eval
}

func buildCandidateAssertionEntry(h memory.RecalledFragment, cl memory.RecalledClaim, ct string, matchTerms []string) candidateAssertionEntry {
	sel := reasoning.ClaimAt(cl.Index)
	return candidateAssertionEntry{
		Fragment:  h,
		Claim:     cl,
		Assertion: *cl.Assertion,
		Proven: reasoning.Claim{
			Text:    ct,
			Literal: cl.Literal,
			Cites:   []reasoning.FragmentRef{{Shard: h.Shard, Seq: h.Seq, Claim: sel, ClaimHash: cl.ClaimHash}},
			Quotes:  []reasoning.QuoteCite{{Shard: h.Shard, Seq: h.Seq, Claim: sel, Quote: shortStr(ct, 220)}},
		},
		LexScore: overlapScoreTerms(matchTerms, ct),
	}
}

func filterUnconstrainedAssertionMatches(entries []candidateAssertionEntry) []candidateAssertionEntry {
	sorted := append([]candidateAssertionEntry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].LexScore > sorted[j].LexScore
	})
	best := sorted[0].LexScore
	if best <= 0 {
		return sorted[:min(len(sorted), 3)]
	}
	var kept []candidateAssertionEntry
	for _, e := range sorted {
		if e.LexScore == 0 || (len(kept) > 0 && e.LexScore*2 < best) {
			continue
		}
		kept = append(kept, e)
		if len(kept) >= 3 {
			break
		}
	}
	return kept
}

// ValidateRenderedAssertionText enforces deterministic semantic, type, polarity, deontic,
// quantifier, temporal, and qualifier validation against the committed CanonicalAssertion (Step 4).
// Any modified predicate, incompatible ObjectType ("car" vs "phone"), dropped qualifier/temporal
// bound, softened modality ("should" vs "must"), numeric hedge ("about 15s"), or weakened quantifier
// ("Some" vs "All") fails validation immediately.
func ValidateRenderedAssertionText(rendered string, a core.CanonicalAssertion) (bool, string) {
	clean := strings.TrimSpace(reTrailingCiteTag.ReplaceAllString(strings.TrimSpace(rendered), ""))
	if clean == "" {
		return false, "empty_rendered_text"
	}
	low := strings.ToLower(clean)

	if okSubj, reason := validateRenderedSubjectAndObject(low, a); !okSubj {
		return false, reason
	}
	if okPol, reason := validateRenderedPolarityModalityQuantifier(low, a); !okPol {
		return false, reason
	}
	if okQual, reason := validateRenderedTemporalAndQualifiers(low, a); !okQual {
		return false, reason
	}
	return validateRenderedPredicateAndType(clean, low, a)
}

func validateRenderedSubjectAndObject(low string, a core.CanonicalAssertion) (bool, string) {
	if a.Subject != "" && !strings.EqualFold(a.Subject, "user") {
		if !strings.Contains(low, strings.ToLower(strings.TrimSpace(a.Subject))) {
			return false, fmt.Sprintf("missing_subject:%s", a.Subject)
		}
	}
	wantObj := strings.ToLower(strings.TrimSpace(a.Object))
	if wantObj != "" && !strings.Contains(low, wantObj) {
		return false, fmt.Sprintf("missing_object:%s", a.Object)
	}
	// Reject invented numeric hedging ("about 15s", "around $500") when Object itself is exact.
	if !strings.Contains(wantObj, "about") && !strings.Contains(wantObj, "approx") && !strings.Contains(wantObj, "~") {
		for _, hedge := range []string{"about ", "around ", "approximately ", "roughly ", "circa "} {
			if strings.Contains(low, hedge+wantObj) {
				return false, "invented_numeric_hedging"
			}
		}
	}
	return true, ""
}

func validateRenderedPolarityModalityQuantifier(low string, a core.CanonicalAssertion) (bool, string) {
	hasNeg := containsAnyWord(low, "not", "never", "disabled", "cannot", "doesnt", "isnt") ||
		strings.Contains(low, "isn't") || strings.Contains(low, "doesn't")
	wantNeg := strings.EqualFold(a.Polarity, "negative")
	if wantNeg != hasNeg {
		return false, fmt.Sprintf("polarity_mismatch:want_%s", a.Polarity)
	}

	switch strings.ToLower(strings.TrimSpace(a.Deontic)) {
	case "obligation":
		if !containsAnyWord(low, "must", "shall", "required", "mandatory") || containsAnyWord(low, "should", "may", "optional") {
			return false, "deontic_softening_violation"
		}
	case "recommendation":
		if containsAnyWord(low, "must", "shall", "mandatory") {
			return false, "deontic_escalation_violation"
		}
	case "prohibition":
		if !hasNeg && !containsAnyWord(low, "prohibited", "forbidden") {
			return false, "deontic_prohibition_violation"
		}
	}

	switch strings.ToLower(strings.TrimSpace(a.Quantifier)) {
	case "universal":
		if !containsAnyWord(low, "all", "every", "each", "always") || containsAnyWord(low, "some", "sometimes", "partial", "occasionally") {
			return false, "quantifier_weakening_violation"
		}
	case "partial":
		if containsAnyWord(low, "all", "every", "always") {
			return false, "quantifier_escalation_violation"
		}
	}
	return true, ""
}

func validateRenderedTemporalAndQualifiers(low string, a core.CanonicalAssertion) (bool, string) {
	if a.Temporal != "" && !strings.Contains(low, strings.ToLower(strings.TrimSpace(a.Temporal))) {
		return false, fmt.Sprintf("dropped_temporal:%s", a.Temporal)
	}
	for _, q := range a.Qualifiers {
		valLow := strings.ToLower(strings.TrimSpace(q.Value))
		if valLow != "" && !strings.Contains(low, valLow) {
			return false, fmt.Sprintf("dropped_qualifier_value:%s=%s", q.Key, q.Value)
		}
		switch q.Key {
		case "unless":
			if !containsAnyWord(low, "unless") {
				return false, "dropped_qualifier_keyword:unless"
			}
		case "only_if":
			if !strings.Contains(low, "only if") {
				return false, "dropped_qualifier_keyword:only_if"
			}
		case "except":
			if !containsAnyWord(low, "except") {
				return false, "dropped_qualifier_keyword:except"
			}
		}
	}
	return true, ""
}

func validateRenderedPredicateAndType(clean, low string, a core.CanonicalAssertion) (bool, string) {
	if recompiled, ok := reasoning.CompileClaimAssertion(a.Index, clean); ok && recompiled != nil {
		if !strings.EqualFold(recompiled.Predicate, a.Predicate) {
			return false, fmt.Sprintf("predicate_mismatch:%s!=%s", recompiled.Predicate, a.Predicate)
		}
		if !reasoning.TypesCompatible(a.ObjectType, recompiled.ObjectType) {
			return false, fmt.Sprintf("object_type_mismatch:%s!=%s", recompiled.ObjectType, a.ObjectType)
		}
		if !strings.EqualFold(recompiled.Subject, a.Subject) {
			return false, fmt.Sprintf("subject_mismatch:%s!=%s", recompiled.Subject, a.Subject)
		}
		return true, ""
	}
	if strings.HasPrefix(a.Predicate, "favorite_") {
		wantCat := strings.TrimPrefix(a.Predicate, "favorite_")
		hasWantCat := false
		for _, w := range strings.FieldsFunc(low, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
			if reasoning.CanonicalCategoryNoun(w) == wantCat {
				hasWantCat = true
			}
			inferred := reasoning.InferObjectType(w, "")
			if inferred != "entity" && !reasoning.TypesCompatible(a.ObjectType, inferred) {
				return false, fmt.Sprintf("incompatible_category_noun:%s(%s!=%s)", w, inferred, a.ObjectType)
			}
		}
		if !hasWantCat {
			return false, fmt.Sprintf("missing_category_noun:%s", wantCat)
		}
	}
	return true, ""
}

func containsAnyWord(low string, words ...string) bool {
	toks := strings.FieldsFunc(low, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	for _, t := range toks {
		for _, w := range words {
			if t == w {
				return true
			}
		}
	}
	return false
}

// CompileAssertionWithFailSafe validates an optional candidate sentence against committed assertion a,
// rejecting any modified assertion and reverting deterministically to RenderCanonicalAssertion (Steps 3–5).
func CompileAssertionWithFailSafe(candidate string, a core.CanonicalAssertion, template string) (rendered string, reverted bool, reason string) {
	det := reasoning.RenderCanonicalAssertion(a, template)
	if strings.TrimSpace(candidate) == "" {
		return det, false, ""
	}
	ok, why := ValidateRenderedAssertionText(candidate, a)
	if !ok {
		return det, true, why
	}
	return strings.TrimSpace(candidate), false, ""
}

// CompilePresentationPlan renders a validated PresentationPlan deterministically from the committed
// CanonicalAssertion fields, preserving all conflicting active viewpoints on the same (Subject, Predicate)
// and stripping any non-allowlisted discourse connectives.
func CompilePresentationPlan(plan *PresentationPlan, matched []candidateAssertionEntry) ([]reasoning.Claim, [][]reasoning.Claim, bool) {
	if len(matched) == 0 {
		return nil, nil, false
	}
	byID := make(map[string]candidateAssertionEntry, len(matched))
	for _, m := range matched {
		byID[strings.ToUpper(strings.TrimSpace(m.ID))] = m
	}

	var items []PlannedAssertion
	revertedPlan := false
	seenIDs := make(map[string]bool)

	if plan != nil && len(plan.Items) > 0 {
		for _, it := range plan.Items {
			id := strings.ToUpper(strings.TrimSpace(it.AssertionID))
			if _, ok := byID[id]; !ok || seenIDs[id] {
				revertedPlan = true
				continue
			}
			seenIDs[id] = true
			items = append(items, PlannedAssertion{
				AssertionID: id,
				Template:    strings.TrimSpace(it.Template),
				Connective:  SanitizeCompilerConnective(it.Connective),
			})
		}
	}
	if len(items) == 0 {
		if plan != nil {
			revertedPlan = true
		}
		for i, m := range matched {
			id := strings.ToUpper(m.ID)
			seenIDs[id] = true
			conn := ""
			if i > 0 && hasConflictingActiveSibling(matched[:i], m) {
				conn = "In contrast,"
			}
			items = append(items, PlannedAssertion{
				AssertionID: id,
				Template:    "declarative",
				Connective:  conn,
			})
		}
	} else {
		// Never allow a presentation plan to silently omit conflicting active evidence on the same (Subject, Predicate).
		items = appendMissingConflictingViewpoints(items, seenIDs, matched, byID)
	}

	provenClaims := make([]reasoning.Claim, 0, len(items))
	presGroups := make([][]reasoning.Claim, 0, len(items))

	for i, it := range items {
		entry := byID[it.AssertionID]
		sent := reasoning.RenderCanonicalAssertion(entry.Assertion, it.Template)
		if i > 0 {
			conn := SanitizeCompilerConnective(it.Connective)
			if conn == "" && hasConflictingSelectedSibling(items[:i], entry, byID) {
				conn = "In contrast,"
			}
			if conn != "" {
				sent = conn + " " + sent
			}
		}
		sel := reasoning.ClaimAt(entry.Claim.Index)
		compClaim := reasoning.Claim{
			Text:    sent,
			Literal: entry.Claim.Literal,
			Cites:   []reasoning.FragmentRef{{Shard: entry.Fragment.Shard, Seq: entry.Fragment.Seq, Claim: sel, ClaimHash: entry.Claim.ClaimHash}},
			Quotes:  []reasoning.QuoteCite{{Shard: entry.Fragment.Shard, Seq: entry.Fragment.Seq, Claim: sel, Quote: resolveVerifiedQuoteExcerpt("", entry.Proven.Text, sent)}},
		}
		provenClaims = append(provenClaims, entry.Proven)
		presGroups = append(presGroups, []reasoning.Claim{compClaim})
	}
	return provenClaims, presGroups, revertedPlan
}

func hasConflictingActiveSibling(prior []candidateAssertionEntry, cur candidateAssertionEntry) bool {
	for _, p := range prior {
		if strings.EqualFold(p.Assertion.Subject, cur.Assertion.Subject) &&
			strings.EqualFold(p.Assertion.Predicate, cur.Assertion.Predicate) &&
			!strings.EqualFold(p.Assertion.Object, cur.Assertion.Object) {
			return true
		}
	}
	return false
}

func hasConflictingSelectedSibling(prior []PlannedAssertion, cur candidateAssertionEntry, byID map[string]candidateAssertionEntry) bool {
	for _, it := range prior {
		if p, ok := byID[it.AssertionID]; ok {
			if strings.EqualFold(p.Assertion.Subject, cur.Assertion.Subject) &&
				strings.EqualFold(p.Assertion.Predicate, cur.Assertion.Predicate) &&
				!strings.EqualFold(p.Assertion.Object, cur.Assertion.Object) {
				return true
			}
		}
	}
	return false
}

func appendMissingConflictingViewpoints(
	items []PlannedAssertion,
	seenIDs map[string]bool,
	matched []candidateAssertionEntry,
	byID map[string]candidateAssertionEntry,
) []PlannedAssertion {
	for _, cand := range matched {
		id := strings.ToUpper(cand.ID)
		if seenIDs[id] {
			continue
		}
		if hasConflictingSelectedSibling(items, cand, byID) {
			seenIDs[id] = true
			items = append(items, PlannedAssertion{
				AssertionID: id,
				Template:    "declarative",
				Connective:  "In contrast,",
			})
		}
	}
	return items
}

func (tb *Toolbox) invokeAssertionPlannerLLM(
	ctx context.Context,
	httpClient *http.Client,
	backend *playgroundChatBackend,
	question string,
	matched []candidateAssertionEntry,
	history []PlaygroundHistoryTurn,
) (string, int64, error) {
	t0 := time.Now()
	var buf strings.Builder
	for _, m := range matched {
		a := m.Assertion
		fmt.Fprintf(&buf, "[%s | %s#%d#%d] Subject=%q Predicate=%q Object=%q ObjectType=%q Polarity=%q",
			m.ID, m.Fragment.Shard, m.Fragment.Seq, m.Claim.Index,
			a.Subject, a.Predicate, a.Object, a.ObjectType, a.Polarity)
		if a.Deontic != "" {
			fmt.Fprintf(&buf, " Deontic=%q", a.Deontic)
		}
		if a.Quantifier != "" {
			fmt.Fprintf(&buf, " Quantifier=%q", a.Quantifier)
		}
		if a.Temporal != "" {
			fmt.Fprintf(&buf, " Temporal=%q", a.Temporal)
		}
		if len(a.Qualifiers) > 0 {
			qBytes, _ := json.Marshal(a.Qualifiers)
			fmt.Fprintf(&buf, " Qualifiers=%s", string(qBytes))
		}
		buf.WriteString("\n")
	}
	userPrompt := fmt.Sprintf("%sQuestion: %s\n\nCommitted Canonical Assertions:\n%s",
		formatPlaygroundHistoryPrompt(history), question, buf.String())

	timeout := 30 * time.Second
	if backend.IsLocal {
		timeout = 40 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if httpClient == nil || backend.IsLocal {
		httpClient = core.SafeHTTPClient(core.SafeHTTPOpts{
			Timeout:      timeout,
			AllowPrivate: backend.IsLocal,
			RequireHTTPS: !backend.IsLocal,
			MaxRedirects: 2,
		})
	}
	raw, err := invokePlaygroundChatBackend(callCtx, httpClient, backend, assertionPlannerSystemPrompt, userPrompt)
	return raw, max(int64(1), time.Since(t0).Milliseconds()), err
}

func tryParsePresentationPlanOrLegacyClaims(raw string) (*PresentationPlan, []string, bool) {
	jStr := extractJSONObject(raw)
	if jStr == "" {
		return nil, nil, false
	}
	var envelope struct {
		Grounded *bool              `json:"grounded,omitempty"`
		Items    []PlannedAssertion `json:"items,omitempty"`
		Claims   []struct {
			Text string `json:"text"`
		} `json:"claims,omitempty"`
	}
	if json.Unmarshal([]byte(jStr), &envelope) != nil {
		return nil, nil, false
	}
	if len(envelope.Items) > 0 {
		return &PresentationPlan{Grounded: envelope.Grounded, Items: envelope.Items}, nil, true
	}
	if len(envelope.Claims) > 0 {
		texts := make([]string, 0, len(envelope.Claims))
		for _, c := range envelope.Claims {
			if t := strings.TrimSpace(c.Text); t != "" {
				texts = append(texts, t)
			}
		}
		return &PresentationPlan{Grounded: envelope.Grounded}, texts, true
	}
	if envelope.Grounded != nil && !*envelope.Grounded {
		return &PresentationPlan{Grounded: envelope.Grounded}, nil, true
	}
	return nil, nil, false
}

func (tb *Toolbox) runAssertionCompilerPipeline(
	ctx context.Context,
	in twoLayerChatInput,
	matched []candidateAssertionEntry,
) (*PlaygroundResult, twoLayerChatOutcome, bool) {
	out := twoLayerChatOutcome{extraTrace: in.extraTrace}
	if len(matched) == 0 {
		return nil, out, false
	}

	// Zero-LLM deterministic compilation when no external chat backend is configured.
	if in.chatBackend == nil {
		proven, pres, _ := CompilePresentationPlan(nil, matched)
		out.provenClaims = proven
		out.presGroups = pres
		out.compiledActive = true
		out.modelLabel = "Assertion Compiler (deterministic)"
		out.modeOut = "local"
		out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
			Tool:   "assertion-compiler",
			Ms:     1,
			Detail: fmt.Sprintf("Compiled %d committed assertion(s) deterministically (0 LLM calls)", len(proven)),
		})
		return nil, out, true
	}

	raw, llmMs, err := tb.invokeAssertionPlannerLLM(ctx, in.gates.httpClient, in.chatBackend, in.question, matched, in.gates.history)
	if err != nil {
		// Step 5 Fail-Safe: planner error/timeout reverts deterministically to canonical assertion rendering.
		proven, pres, _ := CompilePresentationPlan(nil, matched)
		out.provenClaims = proven
		out.presGroups = pres
		out.compiledActive = true
		out.modelLabel = "Assertion Compiler (fail-safe)"
		out.modeOut = "local"
		out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
			Tool:   "assertion-compiler",
			Ms:     llmMs,
			Detail: fmt.Sprintf("Planner %s unavailable (%s) — reverted to deterministic assertion compilation", in.chatBackend.Label, shortStr(err.Error(), 96)),
		})
		return nil, out, true
	}

	plan, legacyClaims, okJSON := tryParsePresentationPlanOrLegacyClaims(raw)
	if okJSON && plan != nil && plan.Grounded != nil && !*plan.Grounded && len(plan.Items) == 0 && len(legacyClaims) == 0 {
		ans := fmt.Sprintf("Your saved notes don't contain an answer to %q. Under Nektar's honesty rules, no guess or receipt was issued.", in.question)
		return tb.buildUngroundedChatRefusal(in, "live-llm", ans, buildPlaygroundRecalledList(tb.mem.DB(), in.top, in.boughtMap), PlaygroundToolTrace{
			Tool:   in.chatBackend.Label,
			Ms:     llmMs,
			Detail: "Presentation planner reported no matching assertions (honest refusal)",
		}), out, true
	}

	// If an unrestricted NL generator or legacy mock emitted prose claims instead of assertion IDs,
	// run Step 4 deterministic semantic/type validation first; revert to deterministic rendering on ANY mutation!
	if len(legacyClaims) > 0 && (plan == nil || len(plan.Items) == 0) {
		return tb.handleLegacyUnrestrictedClaimsOnAssertions(ctx, in, raw, llmMs, legacyClaims, matched)
	}

	proven, pres, reverted := CompilePresentationPlan(plan, matched)
	out.provenClaims = proven
	out.presGroups = pres
	out.compiledActive = true
	out.modelLabel = in.chatBackend.Label + " · Compiler"
	out.modeOut = "live-llm"
	detail := fmt.Sprintf("Planned %d assertion ID(s) via %s · compiled deterministically", len(proven), in.chatBackend.Label)
	if reverted {
		detail = fmt.Sprintf("Invalid planner IDs from %s — reverted to deterministic assertion compilation", in.chatBackend.Label)
	}
	out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
		Tool:   "assertion-compiler",
		Ms:     llmMs,
		Detail: detail,
	})
	return nil, out, true
}

func (tb *Toolbox) handleLegacyUnrestrictedClaimsOnAssertions(
	ctx context.Context,
	in twoLayerChatInput,
	raw string,
	llmMs int64,
	legacyClaims []string,
	matched []candidateAssertionEntry,
) (*PlaygroundResult, twoLayerChatOutcome, bool) {
	out := twoLayerChatOutcome{extraTrace: in.extraTrace}
	for i, cand := range legacyClaims {
		target := matched[min(i, len(matched)-1)]
		if ok, why := ValidateRenderedAssertionText(cand, target.Assertion); !ok {
			proven, pres, _ := CompilePresentationPlan(nil, matched)
			out.provenClaims = proven
			out.presGroups = pres
			out.compiledActive = true
			out.modelLabel = "Assertion Compiler (fail-safe revert)"
			out.modeOut = "live-llm"
			out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
				Tool:   "assertion-validator",
				Ms:     llmMs,
				Detail: fmt.Sprintf("Rejected mutated assertion from %s (%s) — reverted to deterministic slot rendering", in.chatBackend.Label, why),
			})
			return nil, out, true
		}
	}
	if nliOut, okNLI := tb.tryAuditLegacyClaimsWithNLI(ctx, in, raw, llmMs); okNLI {
		return nil, nliOut, true
	}
	proven, pres, _ := CompilePresentationPlan(nil, matched)
	out.provenClaims = proven
	out.presGroups = pres
	out.compiledActive = true
	out.modelLabel = in.chatBackend.Label + " · Compiler"
	out.modeOut = "live-llm"
	out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
		Tool:   "assertion-compiler",
		Ms:     llmMs,
		Detail: fmt.Sprintf("Validated & compiled %d committed assertion(s)", len(proven)),
	})
	return nil, out, true
}

func (tb *Toolbox) tryAuditLegacyClaimsWithNLI(
	ctx context.Context,
	in twoLayerChatInput,
	raw string,
	llmMs int64,
) (twoLayerChatOutcome, bool) {
	out := twoLayerChatOutcome{extraTrace: in.extraTrace}
	nliMgr := tb.NLIManager()
	if nliMgr == nil || !nliMgr.Ready() {
		return out, false
	}
	synth := parseSynthesizedGroundedClaims(raw, in.chatBackend.Label, in.top)
	if synth == nil || len(synth.Pairs) == 0 {
		return out, false
	}
	kr := tb.resolveTwoLayerKeyedClaims(ctx, in.question, in.top, synth.Pairs, in.appliedRule)
	if len(kr.provenClaims) == 0 {
		return out, false
	}
	out.provenClaims = kr.provenClaims
	out.presGroups = kr.presGroups
	out.paraphraseActive = kr.anyParaphrased
	if out.paraphraseActive {
		out.modelLabel = in.chatBackend.Label
		out.modeOut = "live-llm"
		detail := fmt.Sprintf("Verified %d claim(s) via Assertion-Validator + NLI (%s)", kr.paraphrasedCount, kr.nliModel)
		out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{Tool: in.chatBackend.Label, Ms: llmMs, Detail: detail})
		return out, true
	}
	out.modelLabel = "Exact quotes (drift-gate fallback)"
	out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
		Tool:   "drift-gate",
		Ms:     llmMs,
		Detail: fmt.Sprintf("NLI (%s) rejected paraphrase — substituted exact proven claim(s)", kr.nliModel),
	})
	return out, true
}
