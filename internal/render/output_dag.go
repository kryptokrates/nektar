package render

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/protocol"
)

// OutputDAGNode represents one vertex in a Paper §18 proof-bound Output DAG:
// either a committed ground EDB premise (`edb_fact`), an intermediate Horn derivation (`derived_step`),
// or the terminal signed verdict/output node (`terminal_verdict`).
type OutputDAGNode struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"` // "edb_fact" | "derived_step" | "terminal_verdict"
	Atom          string `json:"atom"`
	FactRef       string `json:"factRef,omitempty"`
	RuleHash      string `json:"ruleHash,omitempty"`
	CommitmentHex string `json:"commitmentHex"`
	TopoIndex     int    `json:"topoIndex"`
}

// OutputDAGEdge is a directed premise -> conclusion edge (TopoIndex(FromID) < TopoIndex(ToID)).
type OutputDAGEdge struct {
	FromID string `json:"fromId"`
	ToID   string `json:"toId"`
}

// OutputDAG commits the complete premise-to-conclusion topological derivation structure (§18)
// underlying a CompiledOutput, optionally bound to an ECDSA terminal signature.
type OutputDAG struct {
	Nodes            []OutputDAGNode `json:"nodes"`
	Edges            []OutputDAGEdge `json:"edges,omitempty"`
	TerminalNodeID   string          `json:"terminalNodeId"`
	DerivationDigest string          `json:"derivationDigest"`
	SignerPub        string          `json:"signerPub,omitempty"`
	SignatureHex     string          `json:"signatureHex,omitempty"`
}

// GroundAtomToAssertion deterministically lifts a verified ground Mangle atom `pred(arg0, arg1, ...)`
// into a canonical `core.CanonicalAssertion` so ground Datalog conclusions without explicit `assertion/9`
// metadata can also be rendered through the Glass Wall Output Compiler.
func GroundAtomToAssertion(atomStr, evidenceRef string) (protocol.CanonicalAssertion, bool) {
	atom, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return protocol.CanonicalAssertion{}, false
	}
	pred := atom.Predicate.Symbol
	subj := pred
	obj := "true"
	if len(atom.Args) == 1 {
		subj = strings.Trim(atom.Args[0].String(), `"`)
	} else if len(atom.Args) >= 2 {
		subj = strings.Trim(atom.Args[0].String(), `"`)
		rest := make([]string, len(atom.Args)-1)
		for i := 1; i < len(atom.Args); i++ {
			rest[i-1] = strings.Trim(atom.Args[i].String(), `"`)
		}
		obj = strings.Join(rest, ", ")
	}
	normStr := atom.String()
	id := "ATOM-" + core.ToHex(core.SHA256([]byte(normStr)))[:12]
	return protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          id,
		Subject:     subj,
		SubjectType: "entity",
		Predicate:   pred,
		Object:      obj,
		ObjectType:  "value",
		Polarity:    "affirmative",
		EvidenceRef: evidenceRef,
	}), true
}

// BuildOutputDAG constructs a bottom-up topological OutputDAG from a Mangle DerivationStep (Pi),
// ensuring every premise precedes its conclusion (`TopoIndex(premise) < TopoIndex(conclusion)`).
func BuildOutputDAG(step *reasoning.DerivationStep, derivationDigest string) (*OutputDAG, error) {
	if step == nil {
		return nil, nil
	}
	var nodes []OutputDAGNode
	var edges []OutputDAGEdge
	nodeIdxByKey := make(map[string]string)

	addNode := func(key, kind, atom, factRef, ruleHash, commitHex string) string {
		if id, ok := nodeIdxByKey[key]; ok {
			return id
		}
		idx := len(nodes)
		id := fmt.Sprintf("N%d", idx)
		if strings.TrimSpace(commitHex) == "" {
			commitHex = core.ToHex(core.SHA256([]byte(key)))
		}
		nodes = append(nodes, OutputDAGNode{
			ID:            id,
			Kind:          kind,
			Atom:          atom,
			FactRef:       factRef,
			RuleHash:      ruleHash,
			CommitmentHex: strings.ToLower(strings.TrimSpace(commitHex)),
			TopoIndex:     idx,
		})
		nodeIdxByKey[key] = id
		return id
	}

	var walk func(st *reasoning.DerivationStep) string
	walk = func(st *reasoning.DerivationStep) string {
		var childIDs []string
		visitPremise := func(p reasoning.DerivationNode) {
			if p.Negated || (p.Step == nil && p.FactRef == nil) {
				return
			}
			if p.Step != nil {
				cid := walk(p.Step)
				childIDs = append(childIDs, cid)
				return
			}
			refStr := fmt.Sprintf("%s#%d", p.FactRef.Shard, p.FactRef.Seq)
			hdp := p.FactHDP
			if hdp == "" {
				hdp = core.ToHex(core.SHA256([]byte(refStr + ":" + p.Atom)))
			}
			cid := addNode("edb:"+refStr+":"+p.Atom, "edb_fact", p.Atom, refStr, "", hdp)
			childIDs = append(childIDs, cid)
		}
		if st.Aggregation != nil {
			for _, row := range st.Aggregation.SortedBodyRows {
				for _, rp := range row.Premises {
					visitPremise(rp)
				}
			}
		}
		for _, p := range st.Premises {
			visitPremise(p)
		}
		if strings.TrimSpace(st.RuleText) == "" && (strings.TrimSpace(st.RuleHash) == "" || st.RuleHash == "abox:direct") && len(childIDs) == 1 {
			return childIDs[0]
		}
		rh := strings.TrimSpace(st.RuleHash)
		if len(rh) != 64 {
			rh = reasoning.ComputeRuleHash(st.RuleText)
		}
		stepCommit := core.ToHex(core.DSHA256(core.Concat([]byte("nektar:outdag:step:v1"), core.Field([]byte(st.DerivedAtom)), core.Field([]byte(rh)))))
		myID := addNode("step:"+st.DerivedAtom+":"+rh, "derived_step", st.DerivedAtom, "", rh, stepCommit)
		seenEdge := make(map[string]bool)
		for _, cid := range childIDs {
			if cid != myID && !seenEdge[cid] {
				seenEdge[cid] = true
				edges = append(edges, OutputDAGEdge{FromID: cid, ToID: myID})
			}
		}
		return myID
	}

	rootStepID := walk(step)
	dig := strings.ToLower(strings.TrimSpace(derivationDigest))
	if dig == "" {
		var err error
		dig, err = reasoning.ComputeDerivationDigest(step)
		if err != nil {
			return nil, err
		}
	}
	termID := addNode("terminal:"+step.DerivedAtom+":"+dig, "terminal_verdict", step.DerivedAtom, "", "", dig)
	edges = append(edges, OutputDAGEdge{FromID: rootStepID, ToID: termID})
	return &OutputDAG{
		Nodes:            nodes,
		Edges:            edges,
		TerminalNodeID:   termID,
		DerivationDigest: dig,
	}, nil
}

// SignOutputDAG attaches a terminal ECDSA signature sigma_i = Sign(DSHA256("nektar:outdag:term:v1" || DerivationDigest || OutputDigest)) (§18.5).
func SignOutputDAG(dag *OutputDAG, outputDigest, signerPubHex string, signFn func(digest32 []byte) ([]byte, error)) error {
	if dag == nil || signFn == nil {
		return nil
	}
	dig := computeOutputDAGTerminalSignDigest(dag.DerivationDigest, outputDigest)
	sig, err := signFn(dig)
	if err != nil {
		return err
	}
	dag.SignerPub = strings.ToLower(strings.TrimSpace(signerPubHex))
	dag.SignatureHex = hex.EncodeToString(sig)
	return nil
}

func computeOutputDAGTerminalSignDigest(derivationDigest, outputDigest string) []byte {
	return core.DSHA256(core.Concat(
		[]byte("nektar:outdag:term:v1"),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(derivationDigest)))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(outputDigest)))),
	))
}

// VerifyOutputDAG verifies all 5 Paper §18 Output DAG invariants:
//  1. Closure (18.1): non-empty nodes ending at TerminalNodeID matching step.DerivedAtom.
//  2. Merkle Lineage (18.2): every edb_fact has a 64-hex CommitmentHex and every derived_step has a 64-hex RuleHash.
//  3. Cycle Prohibition (18.3): strict 3-color DFS acyclicity over Edges.
//  4. Topological Premise-Before-Conclusion Ordering & Leaf Completeness (18.4): TopoIndex(From) < TopoIndex(To)
//     for every edge, and every EDB leaf premise in `step` (when provided) is present in `dag.Nodes`.
//  5. Terminal ECDSA Commitment (18.5): DerivationDigest matches step, and optional SignatureHex verifies over (DerivationDigest, outputDigest).
func VerifyOutputDAG(dag *OutputDAG, step *reasoning.DerivationStep, outputDigest string) error {
	if dag == nil {
		return nil
	}
	if len(dag.Nodes) == 0 || strings.TrimSpace(dag.TerminalNodeID) == "" {
		return errors.New("render: OutputDAG requires at least one node and terminalNodeId (§18.1)")
	}
	byID := make(map[string]OutputDAGNode, len(dag.Nodes))
	edbAtoms := make(map[string]bool)
	for i, n := range dag.Nodes {
		if n.ID == "" || n.TopoIndex != i {
			return fmt.Errorf("render: OutputDAG node[%d] non-canonical topoIndex %d", i, n.TopoIndex)
		}
		if _, dup := byID[n.ID]; dup {
			return fmt.Errorf("render: duplicate OutputDAG node id %q", n.ID)
		}
		if len(strings.TrimSpace(n.CommitmentHex)) != 64 {
			return fmt.Errorf("render: OutputDAG node %s missing 64-hex Merkle lineage commitment (§18.2)", n.ID)
		}
		switch n.Kind {
		case "edb_fact":
			edbAtoms[n.Atom] = true
		case "derived_step":
			if len(strings.TrimSpace(n.RuleHash)) != 64 {
				return fmt.Errorf("render: OutputDAG derived_step %s missing 64-hex ruleHash (§18.2)", n.ID)
			}
		case "terminal_verdict":
		default:
			return fmt.Errorf("render: OutputDAG node %s invalid kind %q", n.ID, n.Kind)
		}
		byID[n.ID] = n
	}
	term, okTerm := byID[dag.TerminalNodeID]
	if !okTerm || term.Kind != "terminal_verdict" {
		return errors.New("render: OutputDAG terminalNodeId missing or not kind=terminal_verdict (§18.1)")
	}

	// §18.3 & §18.4: Cycle check + strict topological premise-before-conclusion ordering!
	adj := make(map[string][]string, len(dag.Nodes))
	for _, e := range dag.Edges {
		u, okU := byID[e.FromID]
		v, okV := byID[e.ToID]
		if !okU || !okV {
			return fmt.Errorf("render: OutputDAG edge %s -> %s references unknown node (§18.1)", e.FromID, e.ToID)
		}
		if u.TopoIndex >= v.TopoIndex {
			return fmt.Errorf("render: OutputDAG edge %s(%d) -> %s(%d) violates premise-before-conclusion topological order (§18.4)",
				u.ID, u.TopoIndex, v.ID, v.TopoIndex)
		}
		adj[e.FromID] = append(adj[e.FromID], e.ToID)
	}
	color := make(map[string]int, len(dag.Nodes))
	var dfs func(id string) error
	dfs = func(id string) error {
		color[id] = 1
		for _, nxt := range adj[id] {
			if color[nxt] == 1 {
				return fmt.Errorf("render: cycle detected in OutputDAG at %s -> %s (§18.3)", id, nxt)
			}
			if color[nxt] == 0 {
				if err := dfs(nxt); err != nil {
					return err
				}
			}
		}
		color[id] = 2
		return nil
	}
	for _, n := range dag.Nodes {
		if color[n.ID] == 0 {
			if err := dfs(n.ID); err != nil {
				return err
			}
		}
	}

	// §18.4 Leaf-premise completeness & §18.5 DerivationDigest + ECDSA terminal commitment!
	if step != nil {
		wantDig, err := reasoning.ComputeDerivationDigest(step)
		if err != nil {
			return err
		}
		if !strings.EqualFold(wantDig, strings.TrimSpace(dag.DerivationDigest)) || !strings.EqualFold(wantDig, term.CommitmentHex) {
			return errors.New("render: OutputDAG derivationDigest mismatches proof tree (§18.5)")
		}
		if term.Atom != step.DerivedAtom {
			return fmt.Errorf("render: OutputDAG terminal atom %q != derived conclusion %q (§18.1)", term.Atom, step.DerivedAtom)
		}
		if err := verifyStepLeafPremisesCovered(step, edbAtoms); err != nil {
			return err
		}
	}
	if strings.TrimSpace(dag.SignatureHex) != "" {
		if strings.TrimSpace(dag.SignerPub) == "" {
			return errors.New("render: OutputDAG signatureHex present without signerPub (§18.5)")
		}
		sigBytes, err := hex.DecodeString(strings.TrimSpace(dag.SignatureHex))
		if err != nil {
			return fmt.Errorf("render: invalid OutputDAG signatureHex: %w", err)
		}
		dig := computeOutputDAGTerminalSignDigest(dag.DerivationDigest, outputDigest)
		if err := core.FastVerifyStrictBytes(dag.SignerPub, sigBytes, dig); err != nil {
			return fmt.Errorf("render: OutputDAG terminal ECDSA signature invalid (§18.5): %w", err)
		}
	}
	return nil
}

func verifyStepLeafPremisesCovered(step *reasoning.DerivationStep, edbAtoms map[string]bool) error {
	var walk func(st *reasoning.DerivationStep) error
	walk = func(st *reasoning.DerivationStep) error {
		if st == nil {
			return nil
		}
		check := func(p reasoning.DerivationNode) error {
			if p.Negated || (p.Step == nil && p.FactRef == nil) {
				return nil
			}
			if p.Step != nil {
				return walk(p.Step)
			}
			if p.FactRef != nil && !edbAtoms[p.Atom] {
				return fmt.Errorf("render: OutputDAG omitted EDB leaf premise %q (§18.4 completeness violation)", p.Atom)
			}
			return nil
		}
		if st.Aggregation != nil {
			for _, row := range st.Aggregation.SortedBodyRows {
				for _, rp := range row.Premises {
					if err := check(rp); err != nil {
						return err
					}
				}
			}
		}
		for _, p := range st.Premises {
			if err := check(p); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(step)
}
