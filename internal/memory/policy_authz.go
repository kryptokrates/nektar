package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

var tagJointPolicyCommitV1 = []byte("nektar:policy-joint:v1")

// ComputeJointPolicyHash returns the canonical policy commitment hash (§14).
// When policyHash and dagRootHex are identical (unified PolicyDAG) or one is empty,
// the single 64-hex PolicyDAG Merkle root is returned directly.
func ComputeJointPolicyHash(policyHash, dagRootHex string) string {
	ph := strings.ToLower(strings.TrimSpace(policyHash))
	dr := strings.ToLower(strings.TrimSpace(dagRootHex))
	if ph == "" || strings.EqualFold(ph, dr) {
		return dr
	}
	if dr == "" {
		return ph
	}
	return core.ToHex(core.DSHA256(core.Concat(
		tagJointPolicyCommitV1,
		core.Field([]byte(ph)),
		core.Field([]byte(dr)),
	)))
}

// CombinedPolicyCommitmentHash returns the active Mangle PolicyDAG Merkle root commitment (§14).
func (s *Service) CombinedPolicyCommitmentHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.policyDAG != nil {
		return s.policyDAG.RootHex()
	}
	if s.policyCommit != nil {
		return s.policyCommit.Hash
	}
	return ""
}

func (s *Service) matchesCommittedPolicyHash(policyHash, receiptPolicyHash string) bool {
	if strings.EqualFold(policyHash, receiptPolicyHash) {
		return true
	}
	s.mu.RLock()
	dag := s.policyDAG
	s.mu.RUnlock()
	if dag != nil && strings.EqualFold(ComputeJointPolicyHash(policyHash, dag.RootHex()), receiptPolicyHash) {
		return true
	}
	if s == nil || s.db == nil {
		return false
	}
	polFrags, err := s.db.ListFragments(PoliciesShard)
	if err != nil {
		return false
	}
	for _, f := range polFrags {
		if f.Forgotten || len(f.Data) == 0 {
			continue
		}
		var rec struct {
			Kind    string `json:"kind"`
			RootHex string `json:"rootHex"`
		}
		if json.Unmarshal(f.Data, &rec) == nil && rec.Kind == "mangle-policy-dag" && rec.RootHex != "" {
			if strings.EqualFold(rec.RootHex, receiptPolicyHash) || strings.EqualFold(ComputeJointPolicyHash(policyHash, rec.RootHex), receiptPolicyHash) {
				return true
			}
		}
	}
	return false
}

func hasDeonticProhibitionRule(rules []reasoning.CommittedRule) bool {
	for _, cr := range rules {
		if strings.Contains(cr.RuleText, "prohibited(") {
			return true
		}
	}
	return false
}

func appendRoleFactsFromPlaintext(dst []string, raw []byte, needle []byte) []string {
	if len(raw) == 0 || !bytes.Contains(raw, needle) {
		return dst
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if atom, okA := reasoning.ParseGroundFact(line); okA {
			dst = append(dst, atom.String())
		} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				dst = append(dst, atoms...)
			}
		}
	}
	return dst
}

func (s *Service) collectPrincipalRoleFacts(principalID, principalType string) []string {
	pID := strings.TrimSpace(principalID)
	if pID == "" {
		pID = "anonymous"
	}
	pType := strings.TrimSpace(principalType)
	if pType == "" {
		pType = "Agent"
	}
	facts := []string{
		fmt.Sprintf("rdf_type(%s, %s)", strconv.Quote(pID), strconv.Quote(pType)),
		fmt.Sprintf("rdf_type(%s, %s)", strconv.Quote(pID), strconv.Quote(pID)),
	}
	if s == nil || s.db == nil {
		return facts
	}
	needle := []byte(pID)
	shards, err := s.db.ListShards()
	if err != nil {
		return facts
	}
	for _, sh := range shards {
		if IsSystemShard(sh) && sh != IdentityShard {
			continue
		}
		frags, fErr := s.db.ListFragments(sh)
		if fErr != nil {
			continue
		}
		for _, f := range frags {
			if len(facts) >= 256 {
				return facts
			}
			if !f.Forgotten {
				facts = appendRoleFactsFromPlaintext(facts, f.Data, needle)
			}
		}
	}
	return facts
}

func (s *Service) checkDeonticActionProhibited(
	principal policy.Principal,
	action string,
	rules []reasoning.CommittedRule,
) (bool, string) {
	if !hasDeonticProhibitionRule(rules) {
		return false, ""
	}
	pID := strings.TrimSpace(principal.ID)
	if pID == "" {
		pID = "anonymous"
	}
	var b strings.Builder
	b.WriteString("Decl triple(S, P, O).\n")
	b.WriteString("Decl rdf_type(S, C).\n")
	b.WriteString("Decl triple_modality(H, K, Q).\n")
	b.WriteString("Decl modal_triple(K, Q, S, P, O).\n")
	b.WriteString("Decl same_as(X, Y).\n")
	b.WriteString("Decl different_from(X, Y).\n")
	for _, f := range s.collectPrincipalRoleFacts(pID, principal.Type) {
		if atom, ok := reasoning.ParseGroundFact(f); ok {
			b.WriteString(atom.String())
			b.WriteString(".\n")
		}
	}
	for _, cr := range rules {
		rt := strings.TrimSpace(cr.RuleText)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		b.WriteString(rt)
		b.WriteByte('\n')
	}
	derived, err := reasoning.EvalDatalog(b.String())
	if err != nil {
		return true, "deontic_eval_error"
	}
	wantPID := strconv.Quote(pID)
	wantAct := strconv.Quote(action)
	for atomStr := range derived {
		if !strings.HasPrefix(atomStr, "prohibited(") {
			continue
		}
		atom, ok := reasoning.ParseGroundFact(atomStr)
		if !ok || atom.Predicate.Symbol != "prohibited" || len(atom.Args) < 2 {
			continue
		}
		if atom.Args[0].String() == wantPID && (atom.Args[1].String() == wantAct || atom.Args[1].String() == `"*"`) {
			return true, atomStr
		}
	}
	return false, ""
}

// AuthorizeActionWithContext evaluates the active Mangle Deductive PolicyDAG
// ∧ committed __ontology__ deontic prohibitions (§14) under optional context attributes.
func (s *Service) AuthorizeActionWithContext(
	principal policy.Principal,
	action string,
	resource policy.Resource,
	ctxAttrs map[string]string,
) (policy.Decision, error) {
	s.mu.RLock()
	dag := s.policyDAG
	polText := s.policyText
	rules := make([]reasoning.CommittedRule, len(s.committedRules))
	copy(rules, s.committedRules)
	s.mu.RUnlock()

	if dag != nil {
		dagAllow, dErr := dag.AuthorizeWithContext(principal, action, resource, ctxAttrs)
		if dErr != nil {
			return policy.Decision{Allow: false}, dErr
		}
		if !dagAllow {
			return policy.Decision{Allow: false, Reasons: []string{"mangle-policy-dag-deny"}}, nil
		}
	} else {
		dec, err := policy.AuthorizeWithContextMap(polText, principal, action, resource, ctxAttrs)
		if err != nil || !dec.Allow {
			return dec, err
		}
	}
	if prohibited, atom := s.checkDeonticActionProhibited(principal, action, rules); prohibited {
		return policy.Decision{Allow: false, Reasons: []string{"deontic-ontology-prohibition:" + atom}}, nil
	}
	return policy.Decision{Allow: true}, nil
}

// AuthorizeSell evaluates Action="sell" across PolicyDAG ∧ DeonticOntology (§14).
func (s *Service) AuthorizeSell(principal policy.Principal, resource policy.Resource, allowRawOverride bool) (policy.Decision, error) {
	if !allowRawOverride {
		sh := strings.ToLower(strings.TrimSpace(resource.Shard))
		if strings.HasPrefix(sh, "code-") || strings.HasPrefix(sh, "repo-") {
			return policy.Decision{Allow: false, Reasons: []string{"private-code-shard-sell-forbidden"}}, nil
		}
	}
	ctxAttrs := map[string]string{"allowRawOverride": strconv.FormatBool(allowRawOverride)}
	return s.AuthorizeActionWithContext(principal, "sell", resource, ctxAttrs)
}
