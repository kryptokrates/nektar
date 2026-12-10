package reasoning

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
)

// QuestionConstraint represents the deterministic type, subject, predicate, and role constraints
// extracted from a user's question before any LLM presentation planning occurs.
type QuestionConstraint struct {
	Recognized        bool
	WhKind            string // "what" | "who" | "where" | "boolean" | "how_much" | "profile"
	TargetSubject     string // e.g. "user", "Alice", "Primary Postgres" (empty = unbound "?who")
	TargetPredicate   string // e.g. "favorite_car", "lives_in", "runs_on_port"
	TargetObject      string // e.g. "Thailand" in "Who lives in Thailand?"
	TargetRecipient   string // e.g. "Alice" in "Who owes Alice $500?"
	ExpectedObjType   string // e.g. "vehicle", "smartphone", "location", "port"
	AllowPredicateSet map[string]bool
}

var (
	reQMyFav      = regexp.MustCompile(`(?i)^what\s+is\s+my\s+(?:[a-z]{6,10}\s+)?([a-z][a-z0-9 _-]{1,24})\??$`)
	reQMyFavExact = regexp.MustCompile(`(?i)^what\s+is\s+my\s+(?:favou?rite|afvorite|preferred)\s+([a-z][a-z0-9 _-]{1,24})\??$`)
	reQDeMyFav    = regexp.MustCompile(`(?i)^was\s+ist\s+mein\s+lieblings([a-zäöüß]+)\??$`)
	reQPossFav    = regexp.MustCompile(`(?i)^what\s+is\s+([a-z0-9][a-z0-9 #._-]{0,36}?)'s\s+(?:favou?rite|preferred)\s+([a-z][a-z0-9 _-]{1,24})\??$`)
	reQWhatPrefer = regexp.MustCompile(`(?i)^what\s+([a-z][a-z0-9 _-]{1,24})\s+does\s+([a-z0-9][a-z0-9 #._-]{1,36}?)\s+(?:prefer|like\s+best)\??$`)
	reQWhoLives   = regexp.MustCompile(`(?i)^(?:who|anyone|anybody)\s+(?:else\s+)?(?:lives|resides)\s+in\s+(?:the\s+)?([^?]+)\??$`)
	reQWhereLives = regexp.MustCompile(`(?i)^where\s+(?:else\s+)?(?:does|is)\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(?:live|reside|located)\??$`)
	reQWhatPort   = regexp.MustCompile(`(?i)^(?:what|which)\s+port\s+does\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+run\s+on\??$`)
	reQApproved   = regexp.MustCompile(`(?i)^(?:was|is)\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+approved\s+for\s+(?:a\s+|an\s+)?(?:[$€£]\s*\d+(?:[.,]\d+)?\s+)?(refund|bonus|credit)\??$`)
	reQWhoOwes    = regexp.MustCompile(`(?i)^(?:who|anyone|anybody)\s+(?:else\s+)?owes\s+([a-z0-9][a-z0-9 #._-]{1,36}?)(?:\s+[$€£]?\d+(?:[.,]\d+)?)?\??$`)
	reQHowMuchOwe = regexp.MustCompile(`(?i)^how\s+much\s+does\s+([a-z0-9][a-z0-9 #._-]{1,36}?)\s+owe(?:\s+([a-z0-9][a-z0-9 #._-]{1,36}?))?\??$`)
	reQWhichUses  = regexp.MustCompile(`(?i)^(?:which|what)\s+(?:database\s+)?(?:version\s+)?does\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+use\??$`)
	reQEnabledIn  = regexp.MustCompile(`(?i)^is\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+(?:enabled|active)\s+in\s+([a-z0-9_-]+)\??$`)
	reQIsActive   = regexp.MustCompile(`(?i)^(?:is|until\s+when\s+is)\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+active\??$`)
	reQCustAttr   = regexp.MustCompile(`(?i)^what\s+is\s+((?:customer|user|account)\s*#?[a-z0-9_-]+)(?:'s)?\s+(phone|email|tier|plan|region)\??$`)
	reQProfile    = regexp.MustCompile(`(?i)^(?:tell\s+me\s+about|what\s+do\s+(?:we|you)\s+know\s+about|who\s+is)\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\??$`)
	reQHowLongDrn = regexp.MustCompile(`(?i)^how\s+long\s+(?:must|should)\s+(?:the\s+)?([a-z0-9][a-z0-9 #._-]{1,48}?)\s+drain\s+connections\??$`)
	reQHowOftenRt = regexp.MustCompile(`(?i)^how\s+often\s+do\s+([a-z0-9][a-z0-9 #._-]{1,48}?)\s+rotate\??$`)
)

// ParseQuestionConstraint compiles a user question into deterministic structural & type constraints.
func ParseQuestionConstraint(question string) QuestionConstraint {
	q := strings.TrimSpace(question)
	if q == "" {
		return QuestionConstraint{}
	}
	if qc, ok := parseFavoriteOrAttributeQuestion(q); ok {
		return qc
	}
	if qc, ok := parseDomainOrOperationalQuestion(q); ok {
		return qc
	}
	return parseProfileOrFallbackFavQuestion(q)
}

func parseFavoriteOrAttributeQuestion(q string) (QuestionConstraint, bool) {
	if m := reQMyFavExact.FindStringSubmatch(q); m != nil {
		cat := strings.TrimSpace(m[1])
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   "user",
			TargetPredicate: "favorite_" + CanonicalCategoryNoun(cat),
			ExpectedObjType: InferObjectType(cat, ""),
		}, true
	}
	if m := reQDeMyFav.FindStringSubmatch(q); m != nil {
		cat := "lieblings" + strings.ToLower(strings.TrimSpace(m[1]))
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   "user",
			TargetPredicate: "favorite_" + CanonicalCategoryNoun(cat),
			ExpectedObjType: InferObjectType(cat, ""),
		}, true
	}
	if m := reQPossFav.FindStringSubmatch(q); m != nil {
		subj, cat := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   subj,
			TargetPredicate: "favorite_" + CanonicalCategoryNoun(cat),
			ExpectedObjType: InferObjectType(cat, ""),
		}, true
	}
	if m := reQWhatPrefer.FindStringSubmatch(q); m != nil {
		cat, subj := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   subj,
			TargetPredicate: "favorite_" + CanonicalCategoryNoun(cat),
			ExpectedObjType: InferObjectType(cat, ""),
		}, true
	}
	if m := reQCustAttr.FindStringSubmatch(q); m != nil {
		subj, attr := strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2]))
		expType := InferObjectType(attr, "")
		if attr == "phone" {
			expType = "phone_number"
		}
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   subj,
			TargetPredicate: attr,
			ExpectedObjType: expType,
		}, true
	}
	return QuestionConstraint{}, false
}

func parseDomainOrOperationalQuestion(q string) (QuestionConstraint, bool) {
	if m := reQWhoLives.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:        true,
			WhKind:            "who",
			TargetObject:      strings.TrimSpace(m[1]),
			ExpectedObjType:   "location",
			AllowPredicateSet: map[string]bool{"lives_in": true, "resides_in": true},
		}, true
	}
	if m := reQWhereLives.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:        true,
			WhKind:            "where",
			TargetSubject:     strings.TrimSpace(m[1]),
			ExpectedObjType:   "location",
			AllowPredicateSet: map[string]bool{"lives_in": true, "resides_in": true},
		}, true
	}
	if m := reQWhatPort.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "runs_on_port",
			ExpectedObjType: "port",
		}, true
	}
	if m := reQApproved.FindStringSubmatch(q); m != nil {
		subj, kind := strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2]))
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "boolean",
			TargetSubject:   subj,
			TargetPredicate: "approved_for_" + kind,
			ExpectedObjType: "currency_amount",
		}, true
	}
	if m := reQWhoOwes.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "who",
			TargetPredicate: "owes",
			TargetRecipient: strings.TrimSpace(m[1]),
			ExpectedObjType: "currency_amount",
		}, true
	}
	if m := reQHowMuchOwe.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "how_much",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "owes",
			TargetRecipient: strings.TrimSpace(m[2]),
			ExpectedObjType: "currency_amount",
		}, true
	}
	return parseOperationalStateQuestion(q)
}

func parseOperationalStateQuestion(q string) (QuestionConstraint, bool) {
	if m := reQWhichUses.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "uses",
		}, true
	}
	if m := reQEnabledIn.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "boolean",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "enabled_in",
			TargetObject:    strings.TrimSpace(m[2]),
			ExpectedObjType: "environment",
		}, true
	}
	if m := reQIsActive.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "boolean",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "status",
			ExpectedObjType: "status",
		}, true
	}
	if m := reQHowLongDrn.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "drain_connections",
			ExpectedObjType: "duration",
		}, true
	}
	if m := reQHowOftenRt.FindStringSubmatch(q); m != nil {
		return QuestionConstraint{
			Recognized:      true,
			WhKind:          "what",
			TargetSubject:   strings.TrimSpace(m[1]),
			TargetPredicate: "rotate_cadence",
			ExpectedObjType: "duration",
		}, true
	}
	return QuestionConstraint{}, false
}

func parseProfileOrFallbackFavQuestion(q string) QuestionConstraint {
	if m := reQProfile.FindStringSubmatch(q); m != nil {
		subj := strings.TrimSpace(m[1])
		lowSubj := strings.ToLower(subj)
		if !strings.HasPrefix(lowSubj, "the ") && !strings.HasPrefix(lowSubj, "a ") &&
			!strings.HasPrefix(lowSubj, "an ") && !strings.HasPrefix(lowSubj, "my ") {
			return QuestionConstraint{
				Recognized:    true,
				WhKind:        "profile",
				TargetSubject: subj,
			}
		}
	}
	if m := reQMyFav.FindStringSubmatch(q); m != nil {
		cat := strings.TrimSpace(m[1])
		if t := InferObjectType(cat, ""); t != "entity" {
			return QuestionConstraint{
				Recognized:      true,
				WhKind:          "what",
				TargetSubject:   "user",
				TargetPredicate: "favorite_" + CanonicalCategoryNoun(cat),
				ExpectedObjType: t,
			}
		}
	}
	return QuestionConstraint{}
}

// AssertionSatisfiesQuestion deterministically checks whether committed assertion a satisfies qc's
// subject, predicate, object, recipient-role, and ObjectType constraints.
func AssertionSatisfiesQuestion(qc QuestionConstraint, a core.CanonicalAssertion) (bool, string) {
	if !qc.Recognized {
		return true, ""
	}
	if qc.TargetSubject != "" && !subjectsMatch(qc.TargetSubject, a.Subject) {
		return false, fmt.Sprintf("subject_mismatch: expected %q, got %q", qc.TargetSubject, a.Subject)
	}
	pred := strings.ToLower(strings.TrimSpace(a.Predicate))
	if qc.TargetPredicate != "" && !strings.EqualFold(qc.TargetPredicate, pred) {
		return false, fmt.Sprintf("predicate_mismatch: expected %q, got %q", qc.TargetPredicate, pred)
	}
	if len(qc.AllowPredicateSet) > 0 && !qc.AllowPredicateSet[pred] {
		return false, fmt.Sprintf("predicate_not_in_set: got %q", pred)
	}
	if qc.ExpectedObjType != "" && !TypesCompatible(qc.ExpectedObjType, a.ObjectType) {
		return false, fmt.Sprintf("type_mismatch: expected %s, got %s", qc.ExpectedObjType, a.ObjectType)
	}
	if qc.TargetObject != "" && !objectsMatch(qc.TargetObject, a.Object) {
		return false, fmt.Sprintf("object_mismatch: expected %q, got %q", qc.TargetObject, a.Object)
	}
	if qc.TargetRecipient != "" {
		recip := lookupQualifier(a.Qualifiers, "recipient")
		if !subjectsMatch(qc.TargetRecipient, recip) {
			return false, fmt.Sprintf("recipient_direction_mismatch: expected recipient %q, got %q (subject=%q)", qc.TargetRecipient, recip, a.Subject)
		}
	}
	return true, ""
}

func subjectsMatch(want, got string) bool {
	w := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(want), "the ")))
	g := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(got), "the ")))
	if w == "" || g == "" {
		return false
	}
	if w == g {
		return true
	}
	// Handle e.g. "Postgres" matching "Primary Postgres" ONLY when no conflicting engine name is present,
	// whereas "MySQL" MUST NEVER match "Primary Postgres"!
	for db := range knownDatabaseValues {
		if strings.Contains(w, db) && !strings.Contains(g, db) {
			return false
		}
	}
	wToks := contentTokens(w)
	gToks := contentTokens(g)
	if len(wToks) == 0 || len(gToks) == 0 {
		return false
	}
	gSet := make(map[string]bool, len(gToks))
	for _, gt := range gToks {
		gSet[gt] = true
	}
	for _, wt := range wToks {
		if !gSet[wt] {
			return false
		}
	}
	return true
}

func objectsMatch(want, got string) bool {
	w := normalizeLocationAlias(want)
	g := normalizeLocationAlias(got)
	return w == g
}

func normalizeLocationAlias(s string) string {
	low := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "the ")))
	switch low {
	case "united kingdom", "great britain", "britain", "uk":
		return "uk"
	case "united states", "united states of america", "us", "usa":
		return "usa"
	default:
		return low
	}
}
