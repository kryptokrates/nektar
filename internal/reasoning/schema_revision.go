package reasoning

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// BuiltinSchemaRules returns the canonical Mangle rules enforcing typed domain/range
// constraints (`predicate_schema/3`) over committed `CanonicalAssertion` records (`assertion/9`).
// Any assertion whose SubjectType or ObjectType contradicts the declared schema deterministically
// derives `schema_violation/4` and causes write-time rejection.
func BuiltinSchemaRules() []string {
	return []string{
		`schema_violation(ID, P, ObjType, ReqObjType) :- assertion(ID, _, _, P, _, ObjType, _, _, _), predicate_schema(P, _, ReqObjType), ObjType != ReqObjType.`,
		`schema_violation(ID, P, SubjType, ReqSubjType) :- assertion(ID, _, SubjType, P, _, _, _, _, _), predicate_schema(P, ReqSubjType, _), SubjType != ReqSubjType.`,
	}
}

// BuiltinRevisionRules returns the canonical stratified Datalog rules for non-destructive
// monotonic epoch revision (`asserted_fact/3`, `retracted_key/2` -> `active_fact/3`).
// Updates never overwrite prior facts; historical replay at any block height deterministically
// resolves the highest committed epoch present in that snapshot.
func BuiltinRevisionRules() []string {
	return []string{
		`has_newer_revision(Key, E) :- asserted_fact(Key, _, E2), asserted_fact(Key, _, E), :gt(E2, E).`,
		`has_newer_revision(Key, E) :- asserted_fact(Key, _, E), retracted_key(Key, E2), :ge(E2, E).`,
		`active_fact(Key, Val, E) :- asserted_fact(Key, Val, E), !has_newer_revision(Key, E).`,
	}
}

// BuiltinTemporalAndDeonticRules returns the canonical Mangle rules enforcing Paper §12 bi-temporal
// validity windows (`ValidFromMS <= consensus_time <= ValidToMS`), polarity (`negated_assertion/3`),
// deontic modalities (`obligated/3`, `prohibited/3`, `permitted/3`), and bounded SLA checks (`sla_obligation/4`).
func BuiltinTemporalAndDeonticRules() []string {
	return []string{
		`assertion_window_active(ID) :- assertion(ID, _, _, _, _, _, _, 0, 0).`,
		`assertion_window_active(ID) :- assertion(ID, _, _, _, _, _, _, From, 0), :gt(From, 0), consensus_clock_ms(Now), :le(From, Now).`,
		`assertion_window_active(ID) :- assertion(ID, _, _, _, _, _, _, 0, To), :gt(To, 0), consensus_clock_ms(Now), :le(Now, To).`,
		`assertion_window_active(ID) :- assertion(ID, _, _, _, _, _, _, From, To), :gt(From, 0), :gt(To, 0), consensus_clock_ms(Now), :le(From, Now), :le(Now, To).`,
		`active_assertion(ID, Pred, Subj, Obj) :- assertion(ID, Subj, _, Pred, Obj, _, "affirmative", _, _), assertion_window_active(ID).`,
		`obligated(Subj, Pred, Obj) :- assertion_deontic(ID, "obligation"), assertion(ID, Subj, _, Pred, Obj, _, "affirmative", _, _), assertion_window_active(ID).`,
		`prohibited(Subj, Pred, Obj) :- assertion_deontic(ID, "prohibition"), assertion(ID, Subj, _, Pred, Obj, _, _, _, _), assertion_window_active(ID).`,
		`permitted(Subj, Pred, Obj) :- assertion_deontic(ID, "permission"), assertion(ID, Subj, _, Pred, Obj, _, "affirmative", _, _), assertion_window_active(ID).`,
		`deontic_violation(Subj, Pred, Obj) :- prohibited(Subj, Pred, Obj), active_assertion(_, Pred, Subj, Obj).`,
		`sla_response_met(SLA, TrigKey, T1, WinMs) :- sla_obligation(SLA, TrigKey, RespKey, WinMs), event_time(TrigKey, T1), event_time(RespKey, T2), :le(T1, T2), :le(T2, fn:plus(T1, WinMs)).`,
		`sla_satisfied(SLA, TrigKey, RespKey) :- sla_obligation(SLA, TrigKey, RespKey, WinMs), event_time(TrigKey, T1), sla_response_met(SLA, TrigKey, T1, WinMs).`,
		`sla_violated(SLA, TrigKey, RespKey) :- sla_obligation(SLA, TrigKey, RespKey, WinMs), event_time(TrigKey, T1), consensus_clock_ms(Now), :gt(Now, fn:plus(T1, WinMs)), !sla_response_met(SLA, TrigKey, T1, WinMs).`,
	}
}

// BuiltinTemporalBridgeRulesForFacts synthesizes deterministic L0 Horn clauses `<pred>(Subj, Obj) :- active_assertion(_, "<pred>", Subj, Obj).`
// for any timed `assertion/9` (`ValidFromMS > 0 || ValidToMS > 0`) present in `facts`, allowing downstream domain rules
// to query `<pred>(Subj, Obj)` directly while enforcing `ValidFromMS <= consensus_time <= ValidToMS` in proof trees!
func BuiltinTemporalBridgeRulesForFacts(facts []string) []string {
	seen := make(map[string]bool)
	for _, f := range facts {
		atom, ok := ParseGroundFact(f)
		if !ok || atom.Predicate.Symbol != "assertion" || len(atom.Args) != 9 {
			continue
		}
		pol := strings.Trim(atom.Args[6].String(), `"`)
		if pol != "affirmative" {
			continue
		}
		fromV, err1 := strconv.ParseInt(atom.Args[7].String(), 10, 64)
		toV, err2 := strconv.ParseInt(atom.Args[8].String(), 10, 64)
		if (err1 != nil || fromV == 0) && (err2 != nil || toV == 0) {
			continue
		}
		pred := strings.Trim(atom.Args[3].String(), `"`)
		if isSimpleLowerIdent(pred) && !IsReservedSystemPredicate(pred) && !seen[pred] {
			seen[pred] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	preds := make([]string, 0, len(seen))
	for p := range seen {
		preds = append(preds, p)
	}
	sort.Strings(preds)
	out := make([]string, 0, len(preds))
	for _, p := range preds {
		out = append(out, fmt.Sprintf(`%s(Subj, Obj) :- active_assertion(_, %q, Subj, Obj).`, p, p))
	}
	return out
}

func isSimpleLowerIdent(s string) bool {
	if len(s) == 0 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// BuiltinLawBookRules returns the combined deterministic schema + monotonic revision + bi-temporal/deontic rules
// automatically available inside every Nektar Robot Judge Law Book.
func BuiltinLawBookRules() []string {
	s := BuiltinSchemaRules()
	r := BuiltinRevisionRules()
	t := BuiltinTemporalAndDeonticRules()
	out := make([]string, 0, len(s)+len(r)+len(t))
	out = append(out, s...)
	out = append(out, r...)
	out = append(out, t...)
	return out
}

// FormatPredicateSchemaAtom builds a canonical `predicate_schema(Pred, SubjType, ObjType)` ground atom.
func FormatPredicateSchemaAtom(predicate, subjectType, objectType string) string {
	return fmt.Sprintf("predicate_schema(%s, %s, %s)",
		strconv.Quote(strings.ToLower(strings.TrimSpace(predicate))),
		strconv.Quote(strings.ToLower(strings.TrimSpace(subjectType))),
		strconv.Quote(strings.ToLower(strings.TrimSpace(objectType))),
	)
}

// FormatAssertedFactAtom builds a canonical `asserted_fact(Key, Val, Epoch)` ground atom
// supporting both string and integer values.
func FormatAssertedFactAtom(key string, val any, epoch uint64) string {
	k := strconv.Quote(strings.TrimSpace(key))
	switch v := val.(type) {
	case int:
		return fmt.Sprintf("asserted_fact(%s, %d, %d)", k, v, epoch)
	case int64:
		return fmt.Sprintf("asserted_fact(%s, %d, %d)", k, v, epoch)
	case uint64:
		return fmt.Sprintf("asserted_fact(%s, %d, %d)", k, v, epoch)
	default:
		return fmt.Sprintf("asserted_fact(%s, %s, %d)", k, strconv.Quote(fmt.Sprint(v)), epoch)
	}
}

// FormatRetractedKeyAtom builds a canonical L0 non-destructive tombstone atom `retracted_key(Key, Epoch)`.
func FormatRetractedKeyAtom(key string, epoch uint64) string {
	return fmt.Sprintf("retracted_key(%s, %d)", strconv.Quote(strings.TrimSpace(key)), epoch)
}

// ValidateAssertionSchemas runs Mangle with BuiltinSchemaRules over `facts` + `extraRules`
// and returns all deterministically derived `schema_violation(...)` atoms.
func ValidateAssertionSchemas(facts, extraRules []string) ([]string, error) {
	rules := append(BuiltinSchemaRules(), extraRules...)
	rep, err := CheckOntologyConsistency(facts, rules)
	if err != nil {
		return nil, err
	}
	if rep == nil || rep.Consistent {
		return nil, nil
	}
	var violations []string
	for _, c := range rep.Conflicts {
		if strings.HasPrefix(c, "schema_violation(") {
			violations = append(violations, c)
		}
	}
	sort.Strings(violations)
	return violations, nil
}
