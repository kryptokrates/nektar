package policy

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

var (
	// TagPolicyDAGRootV3 domain-separates PolicyDAG top roots binding AllRulesRoot, ForbidRulesRoot,
	// and per-jurisdiction subgraph roots G_r (Paper §14).
	TagPolicyDAGRootV3 = []byte("nektar:policydag:root:v3")
	// TagPolicyJurisdictionV1 domain-separates per-jurisdiction subgraph Merkle leaves.
	TagPolicyJurisdictionV1 = []byte("nektar:policydag:jurisdiction:v1")
)

// PolicyJurisdictionEntry binds a jurisdiction identifier r to its isolated Merkle-rooted subgraph G_r.
type PolicyJurisdictionEntry struct {
	Index        int                 `json:"index"`
	BatchSize    int                 `json:"batchSize"`
	Jurisdiction string              `json:"jurisdiction"`
	RootHex      string              `json:"rootHex"`
	Proof        *merkle.MerkleProof `json:"proof"`
}

func computePolicyJurisdictionLeaf(index int, jurisdiction, rootHex string) []byte {
	return core.DSHA256(core.Concat(
		TagPolicyJurisdictionV1,
		core.U32LE(safeU32Count(index)),
		core.Field([]byte(strings.TrimSpace(jurisdiction))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(rootHex)))),
	))
}

func computePolicyDAGTopRootV3(
	allRoot []byte, allCount int,
	forbidRoot []byte, forbidCount int,
	jMapRoot []byte, jCount int,
) []byte {
	ar := allRoot
	if len(ar) != 32 {
		ar = make([]byte, 32)
	}
	fr := forbidRoot
	if len(fr) != 32 {
		fr = make([]byte, 32)
	}
	jr := jMapRoot
	if len(jr) != 32 {
		jr = make([]byte, 32)
	}
	return core.DSHA256(core.Concat(
		TagPolicyDAGRootV3,
		ar,
		core.U32LE(safeU32Count(allCount)),
		fr,
		core.U32LE(safeU32Count(forbidCount)),
		jr,
		core.U32LE(safeU32Count(jCount)),
	))
}

// extractRuleJurisdictions returns every jurisdiction constant referenced positively via
// active_jurisdiction("r") in rt. Negated !active_jurisdiction(...) stays global across all subgraphs.
func extractRuleJurisdictions(rt string) []string {
	u, err := parse.Unit(strings.NewReader(rt + "\n"))
	if err != nil || len(u.Clauses) != 1 {
		return nil
	}
	seen := make(map[string]bool)
	for _, pr := range u.Clauses[0].Premises {
		at, ok := pr.(ast.Atom)
		if !ok || at.Predicate.Symbol != "active_jurisdiction" || at.Predicate.Arity != 1 {
			continue
		}
		if j, okS := atomStringArg(at, 0); okS {
			seen[strings.TrimSpace(j)] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return sortedMapKeys(seen)
}

type jurisdictionBundle struct {
	global    *PolicyDAG
	subgraphs map[string]*PolicyDAG
	entries   map[string]PolicyJurisdictionEntry
	mapRoot   []byte
}

func buildJurisdictionSubgraphs(normRules []string) (*jurisdictionBundle, error) {
	var globalRules []string
	jRules := make(map[string][]string)
	for _, rt := range normRules {
		js := extractRuleJurisdictions(rt)
		if len(js) == 0 {
			globalRules = append(globalRules, rt)
			continue
		}
		for _, j := range js {
			jRules[j] = append(jRules[j], rt)
		}
	}
	if len(jRules) == 0 {
		return nil, nil
	}
	var global *PolicyDAG
	var err error
	if len(globalRules) > 0 {
		global, err = compilePolicyDAGCore(globalRules, false)
		if err != nil {
			return nil, fmt.Errorf("policy: compile global base subgraph: %w", err)
		}
	}
	jNames := make([]string, 0, len(jRules))
	for j := range jRules {
		jNames = append(jNames, j)
	}
	sort.Strings(jNames)

	subgraphs := make(map[string]*PolicyDAG, len(jNames))
	leaves := make([][]byte, len(jNames))
	for i, j := range jNames {
		combined := make([]string, 0, len(globalRules)+len(jRules[j]))
		combined = append(combined, globalRules...)
		combined = append(combined, jRules[j]...)
		sg, sgErr := compilePolicyDAGCore(combined, false)
		if sgErr != nil {
			return nil, fmt.Errorf("policy: compile jurisdiction subgraph %q: %w", j, sgErr)
		}
		subgraphs[j] = sg
		leaves[i] = computePolicyJurisdictionLeaf(i, j, sg.RootHex())
	}
	tree, tErr := merkle.BuildTree(leaves)
	if tErr != nil {
		return nil, tErr
	}
	entries := make(map[string]PolicyJurisdictionEntry, len(jNames))
	for i, j := range jNames {
		mp, pErr := tree.Proof(i)
		if pErr != nil {
			return nil, pErr
		}
		entries[j] = PolicyJurisdictionEntry{
			Index:        i,
			BatchSize:    len(jNames),
			Jurisdiction: j,
			RootHex:      subgraphs[j].RootHex(),
			Proof:        mp,
		}
	}
	return &jurisdictionBundle{
		global:    global,
		subgraphs: subgraphs,
		entries:   entries,
		mapRoot:   tree.Root,
	}, nil
}

// BuildPolicyInheritanceEdge finalizes a PolicyEdgeCommitment linking prev -> cur using caller-supplied
// consensus timestamp/height and defaulting Jurisdiction / DomainInheritance from the DAGs when omitted.
func BuildPolicyInheritanceEdge(
	prev, cur *PolicyDAG,
	jurisdiction string,
	domainInheritance map[string]string,
	consensusUnix, blockHeight int64,
) (PolicyEdgeCommitment, error) {
	if prev == nil || cur == nil {
		return PolicyEdgeCommitment{}, errors.New("policy: prev and cur PolicyDAG are required")
	}
	j := strings.TrimSpace(jurisdiction)
	if j == "" && len(cur.Jurisdictions()) == 1 {
		j = cur.Jurisdictions()[0]
	}
	var inherit map[string]string
	if len(domainInheritance) > 0 {
		inherit = make(map[string]string, len(domainInheritance))
		maps.Copy(inherit, domainInheritance)
	} else if prevJs := prev.Jurisdictions(); len(prevJs) > 0 {
		curSet := cur.JurisdictionRoots()
		for _, pj := range prevJs {
			if _, kept := curSet[pj]; kept {
				if inherit == nil {
					inherit = make(map[string]string)
				}
				inherit[pj] = pj
			}
		}
	}
	return FinalizePolicyEdge(PolicyEdgeCommitment{
		ParentHash:        prev.RootHex(),
		ChildHash:         cur.RootHex(),
		Timestamp:         consensusUnix,
		BlockHeight:       blockHeight,
		Jurisdiction:      j,
		DomainInheritance: inherit,
	})
}

func lookupCtxJurisdiction(ctxAttrs map[string]string) string {
	for k, v := range ctxAttrs {
		if strings.EqualFold(k, "jurisdiction") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func verifyPolicyJurisdictionProof(proof *PolicyDAGProof, jMapRootBytes []byte) error {
	if proof.JurisdictionCount <= 0 || len(jMapRootBytes) != 32 {
		return errors.New("policy: invalid JurisdictionMapRoot commitment in PolicyDAGProof")
	}
	if proof.JurisdictionRootHex == "" && proof.Jurisdiction == "" {
		return nil
	}
	ctxJ := lookupCtxJurisdiction(proof.ContextAttrs)
	if proof.Jurisdiction == "" || proof.JurisdictionRootHex == "" {
		return errors.New("policy: incomplete jurisdiction subgraph proof fields")
	}
	if proof.Jurisdiction != ctxJ {
		return fmt.Errorf("policy: jurisdiction subgraph %q mismatches context jurisdiction %q", proof.Jurisdiction, ctxJ)
	}
	if proof.JurisdictionIndex < 0 || proof.JurisdictionIndex >= proof.JurisdictionCount {
		return fmt.Errorf("policy: jurisdiction subgraph index %d out of range", proof.JurisdictionIndex)
	}
	if proof.JurisdictionProof == nil || len(proof.JurisdictionProof.Siblings) != merkle.HeightForLeafCount(proof.JurisdictionCount) {
		return errors.New("policy: invalid Merkle proof shape for jurisdiction subgraph")
	}
	leaf := computePolicyJurisdictionLeaf(proof.JurisdictionIndex, proof.Jurisdiction, proof.JurisdictionRootHex)
	if !merkle.VerifyProof(leaf, proof.JurisdictionProof, jMapRootBytes) {
		return fmt.Errorf("policy: jurisdiction subgraph Merkle proof failed for %q", proof.Jurisdiction)
	}
	return nil
}

func verifyPolicyRuleFragmentRef(ref *reasoning.FragmentRef) error {
	if ref == nil {
		return nil
	}
	if ref.Shard != "__policies__" || ref.Seq <= 0 {
		return fmt.Errorf("policy: invalid committed rule FragmentRef %s#%d (expected __policies__ with seq > 0)", ref.Shard, ref.Seq)
	}
	return nil
}

func verifyPolicyInheritanceEdge(proof *PolicyDAGProof) error {
	edge := proof.InheritanceEdge
	if edge == nil {
		return nil
	}
	finalized, err := FinalizePolicyEdge(*edge)
	if err != nil {
		return fmt.Errorf("policy: invalid InheritanceEdge: %w", err)
	}
	if !strings.EqualFold(finalized.EdgeHash, strings.TrimSpace(edge.EdgeHash)) {
		return errors.New("policy: InheritanceEdge edgeHash mismatch")
	}
	if !strings.EqualFold(edge.ChildHash, proof.RootHex) {
		return fmt.Errorf("policy: InheritanceEdge childHash %s != PolicyDAG root %s", edge.ChildHash, proof.RootHex)
	}
	if proof.Jurisdiction != "" && strings.TrimSpace(edge.Jurisdiction) != "" &&
		!strings.EqualFold(strings.TrimSpace(edge.Jurisdiction), proof.Jurisdiction) {
		return fmt.Errorf("policy: InheritanceEdge jurisdiction %q != proof jurisdiction %q", edge.Jurisdiction, proof.Jurisdiction)
	}
	return nil
}

func clonePolicyEdge(src *PolicyEdgeCommitment) *PolicyEdgeCommitment {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.DomainInheritance) > 0 {
		cp.DomainInheritance = make(map[string]string, len(src.DomainInheritance))
		maps.Copy(cp.DomainInheritance, src.DomainInheritance)
	}
	return &cp
}

// Jurisdictions returns the sorted jurisdiction names owning dedicated subgraphs G_r in d.
func (d *PolicyDAG) Jurisdictions() []string {
	if d == nil || len(d.subgraphs) == 0 {
		return nil
	}
	out := make([]string, 0, len(d.subgraphs))
	for j := range d.subgraphs {
		out = append(out, j)
	}
	sort.Strings(out)
	return out
}

// JurisdictionRoots returns a defensive copy mapping each jurisdiction r to its G_r Merkle root hex.
func (d *PolicyDAG) JurisdictionRoots() map[string]string {
	if d == nil || len(d.subgraphs) == 0 {
		return nil
	}
	out := make(map[string]string, len(d.subgraphs))
	for j, sg := range d.subgraphs {
		out[j] = sg.RootHex()
	}
	return out
}

// GlobalRootHex returns the Merkle root hex of the global base subgraph (rules without active_jurisdiction).
func (d *PolicyDAG) GlobalRootHex() string {
	if d == nil {
		return ""
	}
	if d.global != nil {
		return d.global.RootHex()
	}
	return d.rootHex
}

// Subgraph returns the isolated Merkle-rooted subgraph G_r for jurisdiction r, falling back to the
// global base subgraph when r has no dedicated rules.
func (d *PolicyDAG) Subgraph(jurisdiction string) *PolicyDAG {
	if d == nil {
		return nil
	}
	j := strings.TrimSpace(jurisdiction)
	if j != "" && len(d.subgraphs) > 0 {
		if sg, ok := d.subgraphs[j]; ok {
			return sg
		}
	}
	if d.global != nil {
		return d.global
	}
	return d
}

// InheritanceEdge returns a defensive copy of the committed PolicyEdgeCommitment attached to d.
func (d *PolicyDAG) InheritanceEdge() *PolicyEdgeCommitment {
	if d == nil {
		return nil
	}
	return clonePolicyEdge(d.inheritanceEdge)
}

func (d *PolicyDAG) freshShallowClone() *PolicyDAG {
	cp := *d
	cp.cache, _ = lru.New[string, bool](4096)
	cp.proofCache, _ = lru.New[string, cachedPolicyOutcome](4096)
	return &cp
}

// WithInheritanceEdge returns a shallow clone of d carrying edge (RootHex remains unchanged).
func (d *PolicyDAG) WithInheritanceEdge(edge *PolicyEdgeCommitment) *PolicyDAG {
	if d == nil {
		return nil
	}
	cp := d.freshShallowClone()
	cp.inheritanceEdge = clonePolicyEdge(edge)
	return cp
}

// WithRuleFragmentRefs returns a clone of d binding each ruleHash to its real committed __policies__
// fragment sequence. Deterministic Merkle roots remain unchanged.
func (d *PolicyDAG) WithRuleFragmentRefs(refs map[string]reasoning.FragmentRef) *PolicyDAG {
	if d == nil || len(refs) == 0 {
		return d
	}
	cp := d.freshShallowClone()
	committed := make([]reasoning.CommittedRule, len(d.committedRules))
	for i, cr := range d.committedRules {
		next := cr
		if r, ok := refs[cr.RuleHash]; ok && r.Shard == "__policies__" && r.Seq > 0 {
			rc := r
			next.Ref = &rc
		}
		committed[i] = next
	}
	cp.committedRules = committed
	if prog, err := reasoning.CompileCommittedRules(committed); err == nil {
		cp.compiled = prog
	}
	inc := make(map[string]PolicyRuleInclusion, len(d.inclusions))
	for rh, v := range d.inclusions {
		next := v
		if r, ok := refs[rh]; ok && r.Shard == "__policies__" && r.Seq > 0 {
			rc := r
			next.FragmentRef = &rc
		}
		inc[rh] = next
	}
	cp.inclusions = inc
	if len(d.forbidRules) > 0 {
		fr := make([]PolicyRuleInclusion, len(d.forbidRules))
		for i, v := range d.forbidRules {
			next := v
			if r, ok := refs[v.RuleHash]; ok && r.Shard == "__policies__" && r.Seq > 0 {
				rc := r
				next.FragmentRef = &rc
			}
			fr[i] = next
		}
		cp.forbidRules = fr
	}
	if d.global != nil {
		cp.global = d.global.WithRuleFragmentRefs(refs)
	}
	if len(d.subgraphs) > 0 {
		sgs := make(map[string]*PolicyDAG, len(d.subgraphs))
		for j, sg := range d.subgraphs {
			sgs[j] = sg.WithRuleFragmentRefs(refs)
		}
		cp.subgraphs = sgs
	}
	return cp
}
