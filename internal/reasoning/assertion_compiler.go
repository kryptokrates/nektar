package reasoning

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
)

var (
	reQualUnless = regexp.MustCompile(`(?i),?\s*\bunless\s+(?:it\s+is\s+)?([^.,;!?]+)`)
	reQualOnlyIf = regexp.MustCompile(`(?i),?\s*\bonly\s+if\s+([^.,;!?]+)`)
	reQualExcept = regexp.MustCompile(`(?i),?\s*\bexcept\s+(?:when\s+|if\s+)?([^.,;!?]+)`)
	reQualPolicy = regexp.MustCompile(`(?i)\bunder\s+(?:enterprise\s+sla\s+)?policy\s+([a-z0-9._-]+)`)
	reTemporal   = regexp.MustCompile(`(?i)\b(until|after|before)\s+([0-9]{4}-[0-9]{2}-[0-9]{2}|[a-z0-9][a-z0-9 _-]{1,32}?)(?:[.,;!?]|$)`)

	// Declarative sentence frame patterns (anchored on cleaned core clause)
	reMyFavAfter   = regexp.MustCompile(`(?i)^(.+?)\s+is\s+my\s+(?:favou?rite|preferred)\s+([a-z][a-z0-9 _-]{1,28})$`)
	reMyFavBefore  = regexp.MustCompile(`(?i)^my\s+(?:favou?rite|preferred)\s+([a-z][a-z0-9 _-]{1,28})\s+is\s+(?:the\s+)?(.+)$`)
	rePossFav      = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{0,36}?)'s\s+(?:favou?rite|preferred)\s+([a-z][a-z0-9 _-]{1,28})\s+is\s+(?:the\s+)?(.+)$`)
	reDeMyFav1     = regexp.MustCompile(`(?i)^mein\s+lieblings([a-zäöüß]+)\s+ist\s+(.+)$`)
	reDeMyFav2     = regexp.MustCompile(`(?i)^(.+?)\s+ist\s+mein\s+lieblings([a-zäöüß]+)$`)
	reLivesIn      = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(lives|resides)\s+in\s+(?:the\s+)?(.+)$`)
	reApprovedFor  = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(?:is\s+|was\s+)?approved\s+for\s+(?:a\s+|an\s+)?([$€£]\s*\d+(?:[.,]\d+)?|\d+\s*(?:usd|eur|sats?))\s+(refund|bonus|credit)$`)
	reOwes         = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,36}?)\s+owes\s+([a-z0-9][a-z0-9 #._-]{1,36}?)\s+([$€£]\s*\d+(?:[.,]\d+)?|\d+\s*(?:usd|eur|sats?))(?:\s+for\s+(.+))?$`)
	reRunsOnPort   = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+runs\s+on\s+port\s+(\d{2,5})$`)
	reUses         = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+uses\s+(.+)$`)
	reEnabledIn    = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+is\s+(not\s+)?(enabled|disabled)\s+in\s+([a-z0-9_-]+)$`)
	reStatusActive = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(?:is\s+)?(active|inactive)$`)
	reMustDrain    = regexp.MustCompile(`(?i)^(?:the\s+)?([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(must|shall|should|may)\s+drain\s+connections\s+for\s+([0-9]+\s*[a-z]+)$`)
	reRotateEvery  = regexp.MustCompile(`(?i)^(?:(all|every|some)\s+)?([a-z0-9][a-z0-9 #._-]{1,48}?)\s+rotates?\s+(every\s+[0-9]+\s+[a-z]+)$`)
	reAttrIs       = regexp.MustCompile(`(?i)^((?:customer|user|account)\s*#?[a-z0-9_-]+)\s+(phone|email|tier|plan|region)\s+is\s+(.+)$`)
	reSimpleSVO    = regexp.MustCompile(`^([A-Z][A-Za-z0-9._-]*(?:\s+[A-Z][A-Za-z0-9._-]*)?)\s+(researches|manages|maintains|builds|leads|authors|monitors|supports)\s+([A-Za-z0-9][A-Za-z0-9 ._-]{1,48})$`)
)

// IsFunctionalPredicate reports whether (Subject, Predicate) uniquely determines a single active Object
// under normal state updates (e.g. favorite_phone, lives_in, runs_on_port), enabling automatic supersession hints.
func IsFunctionalPredicate(pred string) bool {
	p := strings.ToLower(strings.TrimSpace(pred))
	if strings.HasPrefix(p, "favorite_") {
		return true
	}
	switch p {
	case "lives_in", "resides_in", "runs_on_port", "status", "phone", "email", "rotate_cadence":
		return true
	default:
		return false
	}
}

// CompileClaimAssertion deterministically compiles an atomic claim sentence into a typed
// core.CanonicalAssertion in <1ms (zero LLM, zero CGO). Complex procedural or multi-clause
// paragraphs return (nil, false) so callers preserve unstructured prose handling cleanly.
func CompileClaimAssertion(index int, claimText string) (*core.CanonicalAssertion, bool) {
	raw := strings.TrimSpace(claimText)
	if !isEligibleDeclarativeAssertionSentence(raw) {
		return nil, false
	}
	clause, temporal, quals := extractAssertionQualifiersAndTemporal(raw)
	rawAssert, ok := matchAssertionClause(clause, temporal)
	if !ok {
		return nil, false
	}
	rawAssert.Index = index
	if rawAssert.SubjectType == "" {
		rawAssert.SubjectType = InferSubjectType(rawAssert.Subject)
	}
	if rawAssert.Polarity == "" {
		rawAssert.Polarity = "affirmative"
	}
	if temporal != "" && rawAssert.Temporal == "" {
		rawAssert.Temporal = temporal
	}
	rawAssert.Qualifiers = append(rawAssert.Qualifiers, quals...)
	norm := core.NormalizeAssertion(rawAssert)
	return &norm, true
}

func isEligibleDeclarativeAssertionSentence(raw string) bool {
	if raw == "" {
		return false
	}
	lowCheck := strings.ToLower(raw)
	for _, pfx := range []string{"when ", "if ", "while ", "to ", "in order to ", "note:", "warning:"} {
		if strings.HasPrefix(lowCheck, pfx) {
			return false
		}
	}
	return strings.Count(raw, ",") < 2 && len(strings.Fields(raw)) <= 20
}

func extractAssertionQualifiersAndTemporal(raw string) (string, string, []core.AssertionQualifier) {
	clause := strings.TrimRight(raw, " \t\r\n.!;")
	var quals []core.AssertionQualifier
	var temporal string

	for _, rule := range []struct {
		re  *regexp.Regexp
		key string
	}{
		{reQualUnless, "unless"},
		{reQualOnlyIf, "only_if"},
		{reQualExcept, "except"},
		{reQualPolicy, "policy"},
	} {
		if m := rule.re.FindStringSubmatchIndex(clause); m != nil {
			val := strings.TrimSpace(clause[m[2]:m[3]])
			quals = append(quals, core.AssertionQualifier{Key: rule.key, Value: val})
			clause = strings.TrimSpace(clause[:m[0]] + clause[m[1]:])
		}
	}
	if m := reTemporal.FindStringSubmatchIndex(clause); m != nil {
		prep := strings.ToLower(strings.TrimSpace(clause[m[2]:m[3]]))
		tval := strings.TrimSpace(clause[m[4]:m[5]])
		temporal = prep + " " + tval
		clause = strings.TrimSpace(clause[:m[0]] + clause[m[1]:])
	}
	return strings.TrimRight(strings.TrimSpace(clause), ",;."), temporal, quals
}

func matchAssertionClause(clause, temporal string) (core.CanonicalAssertion, bool) {
	if a, ok := matchFavoriteOrIdentityClause(clause); ok {
		return a, true
	}
	if a, ok := matchFinancialOrLocationClause(clause); ok {
		return a, true
	}
	return matchOperationalClause(clause, temporal)
}

func matchFavoriteOrIdentityClause(clause string) (core.CanonicalAssertion, bool) {
	if m := reMyFavAfter.FindStringSubmatch(clause); m != nil {
		obj, cat := cleanObj(m[1]), strings.TrimSpace(m[2])
		return core.CanonicalAssertion{
			Subject:     "user",
			SubjectType: "user",
			Predicate:   "favorite_" + CanonicalCategoryNoun(cat),
			Object:      obj,
			ObjectType:  InferObjectType(cat, obj),
		}, true
	}
	if m := reMyFavBefore.FindStringSubmatch(clause); m != nil {
		cat, obj := strings.TrimSpace(m[1]), cleanObj(m[2])
		return core.CanonicalAssertion{
			Subject:     "user",
			SubjectType: "user",
			Predicate:   "favorite_" + CanonicalCategoryNoun(cat),
			Object:      obj,
			ObjectType:  InferObjectType(cat, obj),
		}, true
	}
	if m := rePossFav.FindStringSubmatch(clause); m != nil {
		subj, cat, obj := strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), cleanObj(m[3])
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  "favorite_" + CanonicalCategoryNoun(cat),
			Object:     obj,
			ObjectType: InferObjectType(cat, obj),
		}, true
	}
	if m := reDeMyFav1.FindStringSubmatch(clause); m != nil {
		cat, obj := "lieblings"+strings.ToLower(strings.TrimSpace(m[1])), cleanObj(m[2])
		return core.CanonicalAssertion{
			Subject:     "user",
			SubjectType: "user",
			Predicate:   "favorite_" + CanonicalCategoryNoun(cat),
			Object:      obj,
			ObjectType:  InferObjectType(cat, obj),
		}, true
	}
	if m := reDeMyFav2.FindStringSubmatch(clause); m != nil {
		obj, cat := cleanObj(m[1]), "lieblings"+strings.ToLower(strings.TrimSpace(m[2]))
		return core.CanonicalAssertion{
			Subject:     "user",
			SubjectType: "user",
			Predicate:   "favorite_" + CanonicalCategoryNoun(cat),
			Object:      obj,
			ObjectType:  InferObjectType(cat, obj),
		}, true
	}
	if m := reAttrIs.FindStringSubmatch(clause); m != nil {
		subj, attr, val := strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2])), strings.TrimSpace(m[3])
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  attr,
			Object:     val,
			ObjectType: InferObjectType(attr, val),
		}, true
	}
	return core.CanonicalAssertion{}, false
}

func matchFinancialOrLocationClause(clause string) (core.CanonicalAssertion, bool) {
	if m := reLivesIn.FindStringSubmatch(clause); m != nil {
		subj, verb, loc := strings.TrimSpace(m[1]), strings.ToLower(m[2]), cleanObj(m[3])
		pred := "lives_in"
		if strings.HasPrefix(verb, "resid") {
			pred = "resides_in"
		}
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  pred,
			Object:     loc,
			ObjectType: "location",
		}, true
	}
	if m := reApprovedFor.FindStringSubmatch(clause); m != nil {
		subj, amt, kind := strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), strings.ToLower(strings.TrimSpace(m[3]))
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  "approved_for_" + kind,
			Object:     amt,
			ObjectType: "currency_amount",
		}, true
	}
	if m := reOwes.FindStringSubmatch(clause); m != nil {
		subj, recip, amt, purpose := strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), strings.TrimSpace(m[3]), strings.TrimSpace(m[4])
		qs := []core.AssertionQualifier{{Key: "recipient", Value: recip}}
		if purpose != "" {
			qs = append(qs, core.AssertionQualifier{Key: "for", Value: purpose})
		}
		return core.CanonicalAssertion{
			Subject:     subj,
			SubjectType: "person",
			Predicate:   "owes",
			Object:      amt,
			ObjectType:  "currency_amount",
			Qualifiers:  qs,
		}, true
	}
	return core.CanonicalAssertion{}, false
}

func matchOperationalClause(clause, temporal string) (core.CanonicalAssertion, bool) {
	if m := reRunsOnPort.FindStringSubmatch(clause); m != nil {
		return core.CanonicalAssertion{
			Subject:    strings.TrimSpace(m[1]),
			Predicate:  "runs_on_port",
			Object:     strings.TrimSpace(m[2]),
			ObjectType: "port",
		}, true
	}
	if m := reUses.FindStringSubmatch(clause); m != nil {
		subj, obj := strings.TrimSpace(m[1]), cleanObj(m[2])
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  "uses",
			Object:     obj,
			ObjectType: InferObjectType("", obj),
		}, true
	}
	if m := reEnabledIn.FindStringSubmatch(clause); m != nil {
		pol := "affirmative"
		if strings.TrimSpace(m[2]) != "" || strings.EqualFold(strings.TrimSpace(m[3]), "disabled") {
			pol = "negative"
		}
		return core.CanonicalAssertion{
			Subject:    strings.TrimSpace(m[1]),
			Predicate:  "enabled_in",
			Object:     strings.TrimSpace(m[4]),
			ObjectType: "environment",
			Polarity:   pol,
		}, true
	}
	if m := reStatusActive.FindStringSubmatch(clause); m != nil && temporal != "" {
		pol := "affirmative"
		if strings.EqualFold(strings.TrimSpace(m[2]), "inactive") {
			pol = "negative"
		}
		return core.CanonicalAssertion{
			Subject:    strings.TrimSpace(m[1]),
			Predicate:  "status",
			Object:     "active",
			ObjectType: "status",
			Polarity:   pol,
		}, true
	}
	return matchModalityQuantifierOrSVOClause(clause)
}

func matchModalityQuantifierOrSVOClause(clause string) (core.CanonicalAssertion, bool) {
	if m := reMustDrain.FindStringSubmatch(clause); m != nil {
		subj, mod, dur := strings.TrimSpace(m[1]), strings.ToLower(m[2]), strings.TrimSpace(m[3])
		lowSubj := strings.ToLower(subj)
		if !strings.Contains(lowSubj, " requires ") && !strings.Contains(lowSubj, " states ") && !strings.Contains(lowSubj, " says ") {
			deontic := "obligation"
			switch mod {
			case "should":
				deontic = "recommendation"
			case "may":
				deontic = "permission"
			}
			return core.CanonicalAssertion{
				Subject:    subj,
				Predicate:  "drain_connections",
				Object:     dur,
				ObjectType: "duration",
				Deontic:    deontic,
			}, true
		}
	}
	if m := reRotateEvery.FindStringSubmatch(clause); m != nil {
		quant := ""
		switch strings.ToLower(strings.TrimSpace(m[1])) {
		case "all", "every":
			quant = "universal"
		case "some":
			quant = "partial"
		}
		return core.CanonicalAssertion{
			Subject:    strings.TrimSpace(m[2]),
			Predicate:  "rotate_cadence",
			Object:     strings.TrimSpace(m[3]),
			ObjectType: "duration",
			Quantifier: quant,
		}, true
	}
	if m := reSimpleSVO.FindStringSubmatch(clause); m != nil {
		subj, verb, obj := strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2])), cleanObj(m[3])
		return core.CanonicalAssertion{
			Subject:    subj,
			Predicate:  verb,
			Object:     obj,
			ObjectType: InferObjectType("", obj),
		}, true
	}
	return core.CanonicalAssertion{}, false
}

func cleanObj(s string) string {
	out := strings.TrimSpace(s)
	out = strings.Trim(out, "\"'`")
	return strings.TrimSpace(out)
}

// RenderCanonicalAssertion deterministically compiles a committed CanonicalAssertion into
// human-readable prose without regenerating any factual field via an LLM ("Compiler, Not Author").
// Every committed Subject, Predicate, Object, Polarity, Deontic, Quantifier, Temporal, and Qualifier
// is rendered directly from the immutable record.
func RenderCanonicalAssertion(a core.CanonicalAssertion, _ string) string {
	pred := strings.ToLower(strings.TrimSpace(a.Predicate))
	neg := strings.EqualFold(a.Polarity, "negative")
	base := renderAssertionBaseClause(a, pred, neg)
	base = appendRenderedAssertionQualifiers(base, a)
	if !strings.HasSuffix(base, ".") {
		base += "."
	}
	return base
}

func renderAssertionBaseClause(a core.CanonicalAssertion, pred string, neg bool) string {
	if s, ok := renderFavoriteLocationOrApprovalClause(a, pred, neg); ok {
		return s
	}
	return renderOperationalOrDefaultClause(a, pred, neg)
}

func renderFavoriteLocationOrApprovalClause(a core.CanonicalAssertion, pred string, neg bool) (string, bool) {
	switch {
	case strings.HasPrefix(pred, "favorite_"):
		cat := strings.ReplaceAll(strings.TrimPrefix(pred, "favorite_"), "_", " ")
		isVerb := "is"
		if neg {
			isVerb = "is not"
		}
		if strings.EqualFold(a.Subject, "user") {
			return fmt.Sprintf("Your favorite %s %s %s", cat, isVerb, a.Object), true
		}
		return fmt.Sprintf("%s's favorite %s %s %s", a.Subject, cat, isVerb, a.Object), true
	case pred == "lives_in":
		loc := a.Object
		if strings.EqualFold(loc, "UK") {
			loc = "the UK"
		}
		if neg {
			return fmt.Sprintf("%s does not live in %s", a.Subject, loc), true
		}
		return fmt.Sprintf("%s lives in %s", a.Subject, loc), true
	case pred == "resides_in":
		if neg {
			return fmt.Sprintf("%s does not reside in %s", a.Subject, a.Object), true
		}
		return fmt.Sprintf("%s resides in %s", a.Subject, a.Object), true
	case strings.HasPrefix(pred, "approved_for_"):
		kind := strings.TrimPrefix(pred, "approved_for_")
		if neg {
			return fmt.Sprintf("%s is not approved for a %s %s", a.Subject, a.Object, kind), true
		}
		return fmt.Sprintf("%s is approved for a %s %s", a.Subject, a.Object, kind), true
	case pred == "owes":
		return renderOwesClause(a), true
	default:
		return "", false
	}
}

func renderOwesClause(a core.CanonicalAssertion) string {
	recip := lookupQualifier(a.Qualifiers, "recipient")
	purpose := lookupQualifier(a.Qualifiers, "for")
	base := fmt.Sprintf("%s owes %s", a.Subject, a.Object)
	if recip != "" {
		base = fmt.Sprintf("%s owes %s %s", a.Subject, recip, a.Object)
	}
	if purpose != "" {
		base += " for " + purpose
	}
	return base
}

func renderOperationalOrDefaultClause(a core.CanonicalAssertion, pred string, neg bool) string {
	switch pred {
	case "runs_on_port":
		return renderPolarVerb(a.Subject, "runs on port", "does not run on port", a.Object, neg)
	case "uses":
		return renderPolarVerb(a.Subject, "uses", "does not use", a.Object, neg)
	case "enabled_in":
		return renderPolarVerb(a.Subject, "is enabled in", "is not enabled in", a.Object, neg)
	case "status":
		return renderPolarVerb(a.Subject, "is", "is not", a.Object, neg)
	case "drain_connections":
		return fmt.Sprintf("%s %s drain connections for %s", a.Subject, deonticVerb(a.Deontic), a.Object)
	case "rotate_cadence":
		return fmt.Sprintf("%s%s rotate %s", quantifierPrefix(a.Quantifier), a.Subject, a.Object)
	case "phone", "email", "tier", "plan", "region":
		return fmt.Sprintf("%s %s is %s", a.Subject, pred, a.Object)
	default:
		humanPred := strings.ReplaceAll(pred, "_", " ")
		return renderPolarVerb(a.Subject, humanPred, "does not "+humanPred, a.Object, neg)
	}
}

func renderPolarVerb(subj, posVerb, negVerb, obj string, neg bool) string {
	if neg {
		return fmt.Sprintf("%s %s %s", subj, negVerb, obj)
	}
	return fmt.Sprintf("%s %s %s", subj, posVerb, obj)
}

func deonticVerb(deontic string) string {
	switch deontic {
	case "recommendation":
		return "should"
	case "permission":
		return "may"
	case "prohibition":
		return "must not"
	default:
		return "must"
	}
}

func quantifierPrefix(quant string) string {
	switch quant {
	case "universal":
		return "All "
	case "partial":
		return "Some "
	default:
		return ""
	}
}

func appendRenderedAssertionQualifiers(base string, a core.CanonicalAssertion) string {
	if pol := lookupQualifier(a.Qualifiers, "policy"); pol != "" {
		base += " under policy " + pol
	}
	if a.Temporal != "" {
		base += " " + a.Temporal
	}
	if u := lookupQualifier(a.Qualifiers, "unless"); u != "" {
		base += ", unless " + u
	}
	if o := lookupQualifier(a.Qualifiers, "only_if"); o != "" {
		base += ", only if " + o
	}
	if ex := lookupQualifier(a.Qualifiers, "except"); ex != "" {
		base += ", except " + ex
	}
	return base
}

func lookupQualifier(qs []core.AssertionQualifier, key string) string {
	for _, q := range qs {
		if strings.EqualFold(q.Key, key) {
			return q.Value
		}
	}
	return ""
}
