package render

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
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
// underlying a CompiledOutput, bound to a timestamped ECDSA terminal signature (sigma_i = Sign(H(phi_i || T_i || tau_i))).
type OutputDAG struct {
	Nodes            []OutputDAGNode `json:"nodes"`
	Edges            []OutputDAGEdge `json:"edges,omitempty"`
	TerminalNodeID   string          `json:"terminalNodeId"`
	DerivationDigest string          `json:"derivationDigest"`
	TimestampMS      int64           `json:"timestampMs,omitempty"`
	SignerPub        string          `json:"signerPub,omitempty"`
	SignatureHex     string          `json:"signatureHex,omitempty"`
}

// GroundAtomToAssertion deterministically lifts a verified ground Mangle atom `pred(arg0, arg1, ...)`
// into a canonical `core.CanonicalAssertion` so ground Datalog conclusions without explicit `assertion/9`
// metadata can also be rendered through the Glass Wall Output Compiler.
func GroundAtomToAssertion(atomStr, evidenceRef string) (protocol.CanonicalAssertion, bool) {
	return GroundAtomToAssertionWithModality(atomStr, evidenceRef, "")
}

// GroundAtomToAssertionWithModality lifts a verified ground Mangle atom into a CanonicalAssertion
// while preserving explicit deontic modality (e.g. "prohibition" for formal DENIED verdicts).
func GroundAtomToAssertionWithModality(atomStr, evidenceRef, deontic string) (protocol.CanonicalAssertion, bool) {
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
		Deontic:     strings.ToLower(strings.TrimSpace(deontic)),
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

// SignOutputDAG attaches a terminal ECDSA signature
// sigma_i = Sign(DSHA256("nektar:outdag:term:v2" || DerivationDigest || OutputDigest || TimestampMS)) (§18.5).
func SignOutputDAG(
	dag *OutputDAG,
	outputDigest string,
	timestampMS int64,
	signerPubHex string,
	signFn func(digest32 []byte) ([]byte, error),
) error {
	if dag == nil {
		return errors.New("render: nil OutputDAG (§18.5)")
	}
	if signFn == nil {
		return errors.New("render: nil signFn for OutputDAG terminal commitment (§18.5)")
	}
	if timestampMS <= 0 {
		return errors.New("render: OutputDAG timestampMs must be positive (§18.5)")
	}
	pub := strings.ToLower(strings.TrimSpace(signerPubHex))
	if pub == "" {
		return errors.New("render: OutputDAG signerPub required (§18.5)")
	}
	if dag.TimestampMS == 0 {
		dag.TimestampMS = timestampMS
	} else if dag.TimestampMS != timestampMS {
		return fmt.Errorf("render: OutputDAG timestampMs %d mismatches signing timestamp %d (§18.5)", dag.TimestampMS, timestampMS)
	}
	dig := computeOutputDAGTerminalSignDigest(dag.DerivationDigest, outputDigest, dag.TimestampMS)
	sig, err := signFn(dig)
	if err != nil {
		return err
	}
	dag.SignerPub = pub
	dag.SignatureHex = hex.EncodeToString(sig)
	return nil
}

func computeOutputDAGTerminalSignDigest(derivationDigest, outputDigest string, timestampMS int64) []byte {
	return core.DSHA256(core.Concat(
		[]byte("nektar:outdag:term:v2"),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(derivationDigest)))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(outputDigest)))),
		core.Field([]byte(strconv.FormatInt(timestampMS, 10))),
	))
}

func isStrict32ByteHex(s string) bool {
	clean := strings.TrimSpace(s)
	if len(clean) != 64 {
		return false
	}
	raw, err := hex.DecodeString(clean)
	return err == nil && len(raw) == 32
}

// VerifyOutputDAG verifies all 5 Paper §18 Output DAG invariants without pinning a specific signer pubkey.
func VerifyOutputDAG(dag *OutputDAG, step *reasoning.DerivationStep, outputDigest string) error {
	return VerifyOutputDAGWithSigner(dag, step, outputDigest, "")
}

// VerifyOutputDAGWithSigner verifies all 5 Paper §18 Output DAG invariants:
//  1. Closure (18.1): non-empty nodes ending at TerminalNodeID matching step.DerivedAtom.
//  2. Lineage Integrity (18.2): strict 32-byte hex commitments on every node and exact commitment parity with `step`.
//  3. Cycle Prohibition (18.3): strict 3-color DFS acyclicity over Edges.
//  4. Topological Premise-Before-Conclusion Ordering & Canonical Edge Soundness (18.4): TopoIndex(From) < TopoIndex(To)
//     and exact canonical node/edge/ruleHash equality against `BuildOutputDAG(step)` when `step != nil`.
//  5. Terminal ECDSA Commitment (18.5): positive TimestampMS (tau_i), mandatory strict low-S ECDSA signature
//     over (DerivationDigest, outputDigest, TimestampMS), and pinned SignerPub when expectedSignerPub is non-empty.
func VerifyOutputDAGWithSigner(dag *OutputDAG, step *reasoning.DerivationStep, outputDigest, expectedSignerPub string) error {
	if dag == nil {
		return nil
	}
	byID, err := validateOutputDAGNodes(dag)
	if err != nil {
		return err
	}
	if err := validateOutputDAGEdgesAcyclic(dag, byID); err != nil {
		return err
	}
	if step != nil {
		if err := verifyOutputDAGMatchesStep(dag, step); err != nil {
			return err
		}
	}
	return verifyOutputDAGSignature(dag, outputDigest, expectedSignerPub)
}

func validateOutputDAGNodes(dag *OutputDAG) (map[string]OutputDAGNode, error) {
	if len(dag.Nodes) == 0 || strings.TrimSpace(dag.TerminalNodeID) == "" {
		return nil, errors.New("render: OutputDAG requires at least one node and terminalNodeId (§18.1)")
	}
	if !isStrict32ByteHex(dag.DerivationDigest) {
		return nil, errors.New("render: OutputDAG derivationDigest must be 32-byte hex (§18.2)")
	}
	byID := make(map[string]OutputDAGNode, len(dag.Nodes))
	for i, n := range dag.Nodes {
		if n.ID == "" || n.TopoIndex != i {
			return nil, fmt.Errorf("render: OutputDAG node[%d] non-canonical topoIndex %d", i, n.TopoIndex)
		}
		if _, dup := byID[n.ID]; dup {
			return nil, fmt.Errorf("render: duplicate OutputDAG node id %q", n.ID)
		}
		if !isStrict32ByteHex(n.CommitmentHex) {
			return nil, fmt.Errorf("render: OutputDAG node %s invalid 32-byte hex lineage commitment (§18.2)", n.ID)
		}
		if err := validateOutputDAGNodeKind(n, dag.DerivationDigest); err != nil {
			return nil, err
		}
		byID[n.ID] = n
	}
	term, okTerm := byID[dag.TerminalNodeID]
	if !okTerm || term.Kind != "terminal_verdict" {
		return nil, errors.New("render: OutputDAG terminalNodeId missing or not kind=terminal_verdict (§18.1)")
	}
	return byID, nil
}

func validateOutputDAGNodeKind(n OutputDAGNode, derivationDigest string) error {
	switch n.Kind {
	case "edb_fact":
		return nil
	case "derived_step":
		rh := strings.ToLower(strings.TrimSpace(n.RuleHash))
		if !isStrict32ByteHex(rh) {
			return fmt.Errorf("render: OutputDAG derived_step %s invalid 32-byte hex ruleHash (§18.2)", n.ID)
		}
		wantCommit := core.ToHex(core.DSHA256(core.Concat([]byte("nektar:outdag:step:v1"), core.Field([]byte(n.Atom)), core.Field([]byte(rh)))))
		if !strings.EqualFold(wantCommit, strings.TrimSpace(n.CommitmentHex)) {
			return fmt.Errorf("render: OutputDAG derived_step %s commitmentHex mismatches (atom, ruleHash) (§18.4)", n.ID)
		}
		return nil
	case "terminal_verdict":
		if !strings.EqualFold(strings.TrimSpace(n.CommitmentHex), strings.TrimSpace(derivationDigest)) {
			return fmt.Errorf("render: OutputDAG terminal_verdict %s commitmentHex mismatches derivationDigest (§18.5)", n.ID)
		}
		return nil
	default:
		return fmt.Errorf("render: OutputDAG node %s invalid kind %q", n.ID, n.Kind)
	}
}

func validateOutputDAGEdgesAcyclic(dag *OutputDAG, byID map[string]OutputDAGNode) error {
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
	return nil
}

func verifyOutputDAGMatchesStep(dag *OutputDAG, step *reasoning.DerivationStep) error {
	wantDAG, err := BuildOutputDAG(step, "")
	if err != nil {
		return err
	}
	if !strings.EqualFold(wantDAG.DerivationDigest, strings.TrimSpace(dag.DerivationDigest)) {
		return errors.New("render: OutputDAG derivationDigest mismatches proof tree (§18.5)")
	}
	if dag.TerminalNodeID != wantDAG.TerminalNodeID {
		return fmt.Errorf("render: OutputDAG terminalNodeId %q != canonical %q (§18.1)", dag.TerminalNodeID, wantDAG.TerminalNodeID)
	}
	if len(dag.Nodes) != len(wantDAG.Nodes) {
		return fmt.Errorf("render: OutputDAG node count %d != canonical %d (§18.4)", len(dag.Nodes), len(wantDAG.Nodes))
	}
	for i, got := range dag.Nodes {
		want := wantDAG.Nodes[i]
		if got.ID != want.ID || got.Kind != want.Kind || got.Atom != want.Atom ||
			got.FactRef != want.FactRef || !strings.EqualFold(got.RuleHash, want.RuleHash) ||
			!strings.EqualFold(got.CommitmentHex, want.CommitmentHex) || got.TopoIndex != want.TopoIndex {
			return fmt.Errorf("render: OutputDAG node[%d] (%s) mismatches canonical proof step (§18.4)", i, got.ID)
		}
	}
	if len(dag.Edges) != len(wantDAG.Edges) {
		return fmt.Errorf("render: OutputDAG edge count %d != canonical %d (§18.4)", len(dag.Edges), len(wantDAG.Edges))
	}
	for i, got := range dag.Edges {
		if got != wantDAG.Edges[i] {
			return fmt.Errorf("render: OutputDAG edge[%d] %s->%s mismatches canonical %s->%s (§18.4)",
				i, got.FromID, got.ToID, wantDAG.Edges[i].FromID, wantDAG.Edges[i].ToID)
		}
	}
	return nil
}

func verifyOutputDAGSignature(dag *OutputDAG, outputDigest, expectedSignerPub string) error {
	if dag.TimestampMS <= 0 {
		return errors.New("render: OutputDAG missing positive timestampMs (§18.5)")
	}
	signerPub := strings.TrimSpace(dag.SignerPub)
	sigHex := strings.TrimSpace(dag.SignatureHex)
	if signerPub == "" || sigHex == "" {
		return errors.New("render: OutputDAG missing required terminal signature or signerPub (§18.5)")
	}
	if wantPub := strings.TrimSpace(expectedSignerPub); wantPub != "" && !strings.EqualFold(wantPub, signerPub) {
		return fmt.Errorf("render: OutputDAG signerPub %q mismatches expected issuer %q (§18.5)", signerPub, wantPub)
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil {
		return fmt.Errorf("render: invalid OutputDAG signatureHex: %w", err)
	}
	dig := computeOutputDAGTerminalSignDigest(dag.DerivationDigest, outputDigest, dag.TimestampMS)
	if err := core.FastVerifyStrictBytes(signerPub, sigBytes, dig); err != nil {
		return fmt.Errorf("render: OutputDAG terminal ECDSA signature invalid (§18.5): %w", err)
	}
	return nil
}
