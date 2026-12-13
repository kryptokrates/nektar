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

// BuiltinLawBookRules returns the combined deterministic schema + monotonic revision rules
// automatically available inside every Nektar Robot Judge Law Book.
func BuiltinLawBookRules() []string {
	s := BuiltinSchemaRules()
	r := BuiltinRevisionRules()
	out := make([]string, 0, len(s)+len(r))
	out = append(out, s...)
	out = append(out, r...)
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
