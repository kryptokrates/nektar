package policy

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TagPolicyEdgeV1 domain-separates §14 deductive policy inheritance edge commitments e_ij.
var TagPolicyEdgeV1 = []byte("nektar:policy-edge:v1")

// PolicyEdgeCommitment represents a signed/anchored policy inheritance edge e_ij = (h_i, h_j, tau_ij, Phi_{i->j}, H)
// mapping parent domain obligations/permissions into a child scope or jurisdiction (Paper §14).
type PolicyEdgeCommitment struct {
	ParentHash        string            `json:"parentHash"`                  // h_i: 64-hex parent policy commitment
	ChildHash         string            `json:"childHash"`                   // h_j: 64-hex child/refined policy commitment
	Timestamp         int64             `json:"timestamp"`                   // tau_ij (consensus block time when anchored; 0 if unanchored)
	BlockHeight       int64             `json:"blockHeight,omitempty"`       // SPV-settled block height when anchored
	Jurisdiction      string            `json:"jurisdiction,omitempty"`      // optional regional/regulatory scope r
	DomainInheritance map[string]string `json:"domainInheritance,omitempty"` // Phi_{i->j}: parent domain -> child domain
	EdgeHash          string            `json:"edgeHash"`                    // 64-hex DSHA256(TagPolicyEdgeV1 || CanonicalJSON)
}

// FinalizePolicyEdge validates e and populates its canonical 64-hex EdgeHash.
func FinalizePolicyEdge(e PolicyEdgeCommitment) (PolicyEdgeCommitment, error) {
	if len(strings.TrimSpace(e.ParentHash)) != 64 || len(strings.TrimSpace(e.ChildHash)) != 64 {
		return PolicyEdgeCommitment{}, errors.New("policy: edge requires 64-hex parentHash and childHash")
	}
	cp := e
	cp.EdgeHash = ""
	raw, err := core.CanonicalJSON(cp)
	if err != nil {
		return PolicyEdgeCommitment{}, err
	}
	e.EdgeHash = core.ToHex(core.DSHA256(core.Concat(TagPolicyEdgeV1, raw)))
	return e, nil
}

// DetectPolicyConflicts checks for structural contradictions Conflict(pi) in a Mangle Deductive PolicyDAG (§14):
//  1. Rejects empty or total-lockout policy sets with zero permit clauses.
//  2. Probes PolicyDAG across canonical request shapes to detect simultaneous permit(P,A,R) ^ forbid(P,A,R)
//     (e.g. a custom permit rule omitting !forbid(P,A,R)) or explicit policy_conflict(...) derivations.
func DetectPolicyConflicts(dag *PolicyDAG) ([]string, error) {
	if dag == nil {
		return nil, errors.New("policy: nil PolicyDAG")
	}
	hasPermit := false
	for _, r := range dag.Rules() {
		if strings.HasPrefix(strings.TrimSpace(r), "permit(") {
			hasPermit = true
			break
		}
	}
	var conflicts []string
	if !hasPermit {
		conflicts = append(conflicts, "policydag: policy contains zero permit rules (total lockout)")
	}
	staticConflicts, err := detectStaticPolicyConflicts(dag.Rules())
	if err != nil {
		return nil, err
	}
	conflicts = append(conflicts, staticConflicts...)
	dagConflicts, err := detectDAGPermitForbidOverlap(dag)
	if err != nil {
		return nil, err
	}
	conflicts = append(conflicts, dagConflicts...)
	// Deduplicate while preserving deterministic sorted output.
	seen := make(map[string]bool, len(conflicts))
	dedup := conflicts[:0]
	for _, c := range conflicts {
		if !seen[c] {
			seen[c] = true
			dedup = append(dedup, c)
		}
	}
	sort.Strings(dedup)
	return dedup, nil
}

type policyProbeSets struct {
	shards        map[string]bool
	classes       map[string]bool
	jurisdictions map[string]bool
	ctx           map[string][2]string
}

func atomStringArg(a ast.Atom, idx int) (string, bool) {
	if idx >= len(a.Args) {
		return "", false
	}
	c, ok := a.Args[idx].(ast.Constant)
	if !ok {
		return "", false
	}
	s, err := c.StringValue()
	return s, err == nil && strings.TrimSpace(s) != ""
}

func (ps *policyProbeSets) inspectAtom(a ast.Atom) {
	switch a.Predicate.Symbol {
	case "resource_shard":
		if s, ok := atomStringArg(a, 1); ok {
			ps.shards[s] = true
		}
	case "resource_class":
		if s, ok := atomStringArg(a, 1); ok {
			ps.classes[s] = true
		}
	case "active_jurisdiction":
		if s, ok := atomStringArg(a, 0); ok {
			ps.jurisdictions[s] = true
		}
	case "context_attr":
		k, okK := atomStringArg(a, 0)
		v, okV := atomStringArg(a, 1)
		if okK && okV {
			ps.ctx[k+"\x00"+v] = [2]string{k, v}
		}
	}
}

func sortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func collectPolicyProbeDomains(rules []string) (shards, classes, jurisdictions []string, ctxPairs [][2]string) {
	ps := &policyProbeSets{
		shards:        map[string]bool{"default": true},
		classes:       map[string]bool{"fact": true},
		jurisdictions: map[string]bool{},
		ctx:           map[string][2]string{},
	}
	for _, rt := range rules {
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil {
			continue
		}
		for _, cl := range u.Clauses {
			for _, pr := range cl.Premises {
				switch v := pr.(type) {
				case ast.Atom:
					ps.inspectAtom(v)
				case ast.NegAtom:
					ps.inspectAtom(v.Atom)
				}
			}
		}
	}
	ctxKeys := make([]string, 0, len(ps.ctx))
	for k := range ps.ctx {
		ctxKeys = append(ctxKeys, k)
	}
	sort.Strings(ctxKeys)
	for _, k := range ctxKeys {
		ctxPairs = append(ctxPairs, ps.ctx[k])
	}
	return sortedMapKeys(ps.shards), sortedMapKeys(ps.classes), sortedMapKeys(ps.jurisdictions), ctxPairs
}

func detectDAGPermitForbidOverlap(dag *PolicyDAG) ([]string, error) {
	shards, classes, jurisdictions, ctxPairs := collectPolicyProbeDomains(dag.Rules())
	// Sweep one active_jurisdiction at a time (plus empty) to match runtime single-jurisdiction
	// semantics — never assert two mutually exclusive jurisdictions simultaneously.
	probeJ := make([]string, 0, len(jurisdictions)+1)
	probeJ = append(probeJ, "")
	probeJ = append(probeJ, jurisdictions...)
	var conflicts []string
	for _, j := range probeJ {
		c, err := probeDAGOverlapForJurisdiction(dag.Rules(), shards, classes, j, ctxPairs)
		if err != nil {
			return nil, err
		}
		conflicts = append(conflicts, c...)
	}
	return conflicts, nil
}

func probeDAGOverlapForJurisdiction(rules, shards, classes []string, jurisdiction string, ctxPairs [][2]string) ([]string, error) {
	var b strings.Builder
	b.WriteString("Decl requested_action(P, A, R).\n")
	b.WriteString("Decl principal_type(P, T).\n")
	b.WriteString("Decl principal_level(P, L).\n")
	b.WriteString("Decl resource_type(R, T).\n")
	b.WriteString("Decl resource_level(R, L).\n")
	b.WriteString("Decl resource_shard(R, S).\n")
	b.WriteString("Decl resource_class(R, C).\n")
	b.WriteString("Decl resource_distilled(R, D).\n")
	b.WriteString("Decl level_ok(P, R).\n")
	b.WriteString("Decl context_attr(K, V).\n")
	b.WriteString("Decl active_jurisdiction(J).\n")
	b.WriteString("Decl forbid(P, A, R).\n")

	actions := []string{"read", "write", "disclose", "sell", "rotate", "revoke"}
	resIdx := 0
	for _, sh := range shards {
		for _, cl := range classes {
			resID := fmt.Sprintf("probe_res_%d", resIdx)
			resIdx++
			fmt.Fprintf(&b, "resource_type(%q, \"Fragment\").\n", resID)
			fmt.Fprintf(&b, "resource_level(%q, \"0\").\n", resID)
			fmt.Fprintf(&b, "resource_shard(%q, %q).\n", resID, sh)
			fmt.Fprintf(&b, "resource_class(%q, %q).\n", resID, cl)
			fmt.Fprintf(&b, "resource_distilled(%q, \"true\").\n", resID)
			for _, p := range []string{"probe_agent", "forbid_probe"} {
				fmt.Fprintf(&b, "level_ok(%q, %q).\n", p, resID)
			}
			for _, act := range actions {
				fmt.Fprintf(&b, "requested_action(\"probe_agent\", %q, %q).\n", act, resID)
				fmt.Fprintf(&b, "forbid(\"forbid_probe\", %q, %q).\n", act, resID)
				fmt.Fprintf(&b, "requested_action(\"forbid_probe\", %q, %q).\n", act, resID)
			}
		}
	}
	for _, p := range []string{"probe_agent", "forbid_probe"} {
		fmt.Fprintf(&b, "principal_type(%q, \"Agent\").\n", p)
		fmt.Fprintf(&b, "principal_level(%q, \"100\").\n", p)
	}
	if jurisdiction != "" {
		fmt.Fprintf(&b, "active_jurisdiction(%q).\n", jurisdiction)
	}
	for _, kv := range ctxPairs {
		fmt.Fprintf(&b, "context_attr(%q, %q).\n", kv[0], kv[1])
	}

	for _, r := range rules {
		b.WriteString(r)
		b.WriteByte('\n')
	}
	derived, err := reasoning.EvalDatalog(b.String())
	if err != nil {
		return nil, err
	}
	var conflicts []string
	for atom := range derived {
		if strings.HasPrefix(atom, "policy_conflict(") {
			conflicts = append(conflicts, "policydag: "+atom)
		}
		if strings.HasPrefix(atom, `permit("forbid_probe",`) {
			conflicts = append(conflicts, "policydag: permit overrides forbid without !forbid guard: "+atom)
		}
	}
	return conflicts, nil
}
