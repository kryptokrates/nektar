package policy

import (
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/merkle"
)

// DefaultPolicyDAGRules is the sole authoritative Paper §14 Mangle Deductive Policy DAG.
// Every permit/3 head requires verified level dominance (`level_ok(P, R)`) and absence of `forbid/3`.
var DefaultPolicyDAGRules = []string{
	`permit(P, "read", R) :- requested_action(P, "read", R), level_ok(P, R), !forbid(P, "read", R).`,
	`permit(P, "write", R) :- requested_action(P, "write", R), level_ok(P, R), !forbid(P, "write", R).`,
	`permit(P, "disclose", R) :- requested_action(P, "disclose", R), level_ok(P, R), !forbid(P, "disclose", R).`,
	`permit(P, "rotate", R) :- requested_action(P, "rotate", R), level_ok(P, R), !forbid(P, "rotate", R).`,
	`permit(P, "revoke", R) :- requested_action(P, "revoke", R), level_ok(P, R), !forbid(P, "revoke", R).`,
}

// PolicyRuleInclusion proves one canonical Mangle policy rule belongs to PolicyDAG.RootHex (§14).
type PolicyRuleInclusion struct {
	Index       int                    `json:"index"`
	BatchSize   int                    `json:"batchSize"`
	RuleText    string                 `json:"ruleText"`
	RuleHash    string                 `json:"ruleHash"`
	LeafHex     string                 `json:"leafHex"`
	FragmentRef *reasoning.FragmentRef `json:"fragmentRef,omitempty"`
	Proof       *merkle.MerkleProof    `json:"proof"`
}

// PolicyDAGProof is a self-contained, zero-omission Merkle-committed deductive authorization proof (§14).
// Committing AllRulesRoot, ForbidRulesRoot (+ exact counts), and optional per-jurisdiction subgraph
// roots G_r into RootHex prevents omitting any forbid clause or swapping jurisdiction subgraphs offline.
type PolicyDAGProof struct {
	RootHex                string                         `json:"rootHex"`
	AllRulesRootHex        string                         `json:"allRulesRootHex"`
	AllRulesCount          int                            `json:"allRulesCount"`
	ForbidRulesRootHex     string                         `json:"forbidRulesRootHex"`
	ForbidRulesCount       int                            `json:"forbidRulesCount"`
	Jurisdiction           string                         `json:"jurisdiction,omitempty"`
	JurisdictionRootHex    string                         `json:"jurisdictionRootHex,omitempty"`
	JurisdictionMapRootHex string                         `json:"jurisdictionMapRootHex,omitempty"`
	JurisdictionCount      int                            `json:"jurisdictionCount,omitempty"`
	JurisdictionIndex      int                            `json:"jurisdictionIndex,omitempty"`
	JurisdictionProof      *merkle.MerkleProof            `json:"jurisdictionProof,omitempty"`
	InheritanceEdge        *PolicyEdgeCommitment          `json:"inheritanceEdge,omitempty"`
	ContextAttrs           map[string]string              `json:"contextAttrs,omitempty"`
	GoalAtom               string                         `json:"goalAtom"`
	Derivation             *reasoning.DerivationStep      `json:"derivation"`
	Rules                  map[string]PolicyRuleInclusion `json:"rules"`
	ForbidRules            []PolicyRuleInclusion          `json:"forbidRules,omitempty"`
}

type cachedPolicyOutcome struct {
	allow bool
	proof *PolicyDAGProof
}

// PolicyDAG is an immutable, Merkle-committed Mangle Horn-clause policy graph (§14).
type PolicyDAG struct {
	rules                  []string
	committedRules         []reasoning.CommittedRule
	compiled               *reasoning.CompiledProgram
	inclusions             map[string]PolicyRuleInclusion
	allRulesRoot           []byte
	allRulesRootHex        string
	forbidRules            []PolicyRuleInclusion
	forbidRoot             []byte
	forbidRootHex          string
	global                 *PolicyDAG
	subgraphs              map[string]*PolicyDAG
	jurisdictionEntries    map[string]PolicyJurisdictionEntry
	jurisdictionMapRoot    []byte
	jurisdictionMapRootHex string
	inheritanceEdge        *PolicyEdgeCommitment
	rootBytes              []byte
	rootHex                string

	cache      *lru.Cache[string, bool]
	proofCache *lru.Cache[string, cachedPolicyOutcome]
}

func clonePolicyDAGProof(src *PolicyDAGProof) *PolicyDAGProof {
	if src == nil {
		return nil
	}
	cp := *src
	if src.InheritanceEdge != nil {
		cp.InheritanceEdge = clonePolicyEdge(src.InheritanceEdge)
	}
	if len(src.ContextAttrs) > 0 {
		cp.ContextAttrs = make(map[string]string, len(src.ContextAttrs))
		maps.Copy(cp.ContextAttrs, src.ContextAttrs)
	}
	if len(src.Rules) > 0 {
		cp.Rules = make(map[string]PolicyRuleInclusion, len(src.Rules))
		maps.Copy(cp.Rules, src.Rules)
	}
	if len(src.ForbidRules) > 0 {
		cp.ForbidRules = append([]PolicyRuleInclusion(nil), src.ForbidRules...)
	}
	return &cp
}

func buildPolicyCacheKey(principal Principal, action string, resource Resource, ctxAttrs map[string]string) string {
	var sb strings.Builder
	sb.Grow(128 + len(ctxAttrs)*24)
	sb.WriteString(principal.Type)
	sb.WriteByte('|')
	sb.WriteString(principal.ID)
	sb.WriteByte('|')
	sb.WriteString(strconv.FormatInt(principal.Level, 10))
	sb.WriteByte('|')
	sb.WriteString(action)
	sb.WriteByte('|')
	sb.WriteString(resource.Type)
	sb.WriteByte('|')
	sb.WriteString(resource.ID)
	sb.WriteByte('|')
	sb.WriteString(strconv.FormatInt(resource.Level, 10))
	sb.WriteByte('|')
	sb.WriteString(resource.Shard)
	sb.WriteByte('|')
	sb.WriteString(resource.Class)
	sb.WriteByte('|')
	if resource.Distilled {
		sb.WriteByte('1')
	} else {
		sb.WriteByte('0')
	}
	if len(ctxAttrs) > 0 {
		keys := make([]string, 0, len(ctxAttrs))
		for k := range ctxAttrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteByte('|')
			sb.WriteString(strconv.Itoa(len(k)))
			sb.WriteByte(':')
			sb.WriteString(k)
			sb.WriteByte('=')
			v := ctxAttrs[k]
			sb.WriteString(strconv.Itoa(len(v)))
			sb.WriteByte(':')
			sb.WriteString(v)
		}
	}
	return sb.String()
}

func safeU32Count(n int) uint32 {
	if n <= 0 {
		return 0
	}
	return uint32(min(n, 1<<31-1))
}

func computePolicyDAGTopRoot(allRoot []byte, allCount int, forbidRoot []byte, forbidCount int) []byte {
	ar := allRoot
	if len(ar) != 32 {
		ar = make([]byte, 32)
	}
	fr := forbidRoot
	if len(fr) != 32 {
		fr = make([]byte, 32)
	}
	return core.DSHA256(core.Concat(
		core.TagPolicyDAGRootV2,
		ar,
		core.U32LE(safeU32Count(allCount)),
		fr,
		core.U32LE(safeU32Count(forbidCount)),
	))
}

func computePolicyRuleLeaf(index int, ruleHash string) []byte {
	return core.DSHA256(core.Concat(
		[]byte("nektar:policydag:rule:v1"),
		core.U32LE(uint32(index)),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(ruleHash)))),
	))
}

// RootHex returns the 32-byte lowercase hex Merkle root of the PolicyDAG rules.
func (d *PolicyDAG) RootHex() string {
	if d == nil {
		return ""
	}
	return d.rootHex
}

// HasActionRule reports whether d contains at least one permit/3 clause matching action
// (or an unbound action argument). Malformed rules fail closed by returning true.
func (d *PolicyDAG) HasActionRule(action string) bool {
	if d == nil {
		return false
	}
	for _, r := range d.rules {
		u, err := parse.Unit(strings.NewReader(r + "\n"))
		if err != nil || len(u.Clauses) == 0 {
			return true
		}
		for _, cl := range u.Clauses {
			if cl.Head.Predicate.Symbol != "permit" || cl.Head.Predicate.Arity != 3 {
				continue
			}
			c, isConst := cl.Head.Args[1].(ast.Constant)
			if !isConst || c.Type != ast.StringType || c.Symbol == action {
				return true
			}
		}
	}
	return false
}

// Rules returns a defensive copy of the canonical sorted Mangle rules in d.
func (d *PolicyDAG) Rules() []string {
	if d == nil {
		return nil
	}
	out := make([]string, len(d.rules))
	copy(out, d.rules)
	return out
}

func quoteMangleStr(s string) string {
	return reasoning.QuoteMangleString(s)
}

// validatePolicyRequestFacts enforces fail-closed context binding: NO request or context_attr
// fact may ever be silently dropped before PolicyDAG evaluation (which could skip a forbid rule).
func validatePolicyRequestFacts(facts []reasoning.CommittedFact) error {
	for _, cf := range facts {
		if _, ok := reasoning.ParseGroundFact(cf.Atom); !ok {
			return fmt.Errorf("policy: invalid/unparseable request context fact (fail-closed): %q", cf.Atom)
		}
	}
	return nil
}

func buildPolicyRequestFactsWithContext(
	principal Principal,
	action string,
	resource Resource,
	ctxAttrs map[string]string,
) ([]reasoning.CommittedFact, string) {
	pID := principal.ID
	if pID == "" {
		pID = "anonymous"
	}
	pType := principal.Type
	if pType == "" {
		pType = "Agent"
	}
	rID := resource.ID
	if rID == "" {
		rID = "resource"
	}
	rType := resource.Type
	if rType == "" {
		rType = "Fragment"
	}
	distStr := "false"
	if resource.Distilled {
		distStr = "true"
	}
	rawAtoms := []string{
		fmt.Sprintf("requested_action(%s, %s, %s)", quoteMangleStr(pID), quoteMangleStr(action), quoteMangleStr(rID)),
		fmt.Sprintf("principal_type(%s, %s)", quoteMangleStr(pID), quoteMangleStr(pType)),
		fmt.Sprintf("principal_level(%s, %s)", quoteMangleStr(pID), quoteMangleStr(strconv.FormatInt(principal.Level, 10))),
		fmt.Sprintf("resource_type(%s, %s)", quoteMangleStr(rID), quoteMangleStr(rType)),
		fmt.Sprintf("resource_level(%s, %s)", quoteMangleStr(rID), quoteMangleStr(strconv.FormatInt(resource.Level, 10))),
		fmt.Sprintf("resource_shard(%s, %s)", quoteMangleStr(rID), quoteMangleStr(resource.Shard)),
		fmt.Sprintf("resource_class(%s, %s)", quoteMangleStr(rID), quoteMangleStr(resource.Class)),
		fmt.Sprintf("resource_distilled(%s, %s)", quoteMangleStr(rID), quoteMangleStr(distStr)),
	}
	if principal.Level >= resource.Level {
		rawAtoms = append(rawAtoms, fmt.Sprintf("level_ok(%s, %s)", quoteMangleStr(pID), quoteMangleStr(rID)))
	}
	if len(ctxAttrs) > 0 {
		keys := make([]string, 0, len(ctxAttrs))
		for k := range ctxAttrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := ctxAttrs[k]
			rawAtoms = append(rawAtoms, fmt.Sprintf("context_attr(%s, %s)", quoteMangleStr(k), quoteMangleStr(v)))
			if strings.EqualFold(k, "jurisdiction") && strings.TrimSpace(v) != "" {
				rawAtoms = append(rawAtoms, fmt.Sprintf("active_jurisdiction(%s)", quoteMangleStr(strings.TrimSpace(v))))
			}
		}
	}
	facts := make([]reasoning.CommittedFact, 0, len(rawAtoms))
	for i, a := range rawAtoms {
		facts = append(facts, reasoning.CommittedFact{
			Atom: a,
			Ref:  reasoning.FragmentRef{Shard: "__request__", Seq: int64(i + 1)},
			HDP:  core.ToHex(core.SHA256([]byte(a))),
		})
	}
	goal := fmt.Sprintf("permit(%s, %s, %s)", quoteMangleStr(pID), quoteMangleStr(action), quoteMangleStr(rID))
	return facts, goal
}

// Authorize evaluates whether d entails permit(Principal, Action, Resource) (caching pure structural tuples).
func (d *PolicyDAG) Authorize(principal Principal, action string, resource Resource) (bool, error) {
	if d == nil {
		return false, errors.New("policy: nil PolicyDAG")
	}
	cacheKey := buildPolicyCacheKey(principal, action, resource, nil)
	if d.cache != nil {
		if allow, ok := d.cache.Get(cacheKey); ok {
			return allow, nil
		}
	}

	_, allow, err := d.EvaluateAndProve(principal, action, resource)
	if err != nil {
		return false, err
	}
	if d.cache != nil {
		d.cache.Add(cacheKey, allow)
	}
	return allow, nil
}

// AuthorizeWithContext evaluates whether d entails permit(Principal, Action, Resource) under ctxAttrs.
func (d *PolicyDAG) AuthorizeWithContext(
	principal Principal,
	action string,
	resource Resource,
	ctxAttrs map[string]string,
) (bool, error) {
	if len(ctxAttrs) == 0 {
		return d.Authorize(principal, action, resource)
	}
	_, allow, err := d.EvaluateAndProveWithContext(principal, action, resource, ctxAttrs)
	return allow, err
}

// EvaluateAndProve evaluates d on (principal, action, resource) and returns a Merkle-proven PolicyDAGProof when permitted.
func (d *PolicyDAG) EvaluateAndProve(principal Principal, action string, resource Resource) (*PolicyDAGProof, bool, error) {
	return d.EvaluateAndProveWithContext(principal, action, resource, nil)
}

func evalPolicyStep(evalDAG *PolicyDAG, facts []reasoning.CommittedFact, goal string) (*reasoning.DerivationStep, error) {
	if evalDAG.compiled != nil {
		preparsed := reasoning.PreparseCommittedFacts(facts)
		proofs, err := reasoning.EntailsPrecompiledManyWithProof(preparsed, evalDAG.compiled, []string{goal})
		if err != nil {
			return nil, err
		}
		cleanGoal := strings.TrimSuffix(strings.TrimSpace(goal), ".")
		if step := proofs[cleanGoal]; step != nil {
			return step, nil
		}
		if len(proofs) == 1 {
			for _, st := range proofs {
				return st, nil
			}
		}
		return nil, nil
	}
	step, ok, err := reasoning.EntailsWithProof(facts, evalDAG.committedRules, goal)
	if err != nil || !ok {
		return nil, err
	}
	return step, nil
}

func verifyPolicyDAGTopRoot(proof *PolicyDAGProof, expectedRootHex string, allRootBytes, forbidRootBytes []byte) error {
	if proof.JurisdictionCount > 0 || strings.TrimSpace(proof.JurisdictionMapRootHex) != "" {
		jMapRootBytes, jErr := hex.DecodeString(strings.TrimSpace(proof.JurisdictionMapRootHex))
		if jErr != nil || len(jMapRootBytes) != 32 || proof.JurisdictionCount <= 0 {
			return errors.New("policy: invalid JurisdictionMapRoot commitment in PolicyDAGProof")
		}
		recomputedTop := computePolicyDAGTopRootV3(
			allRootBytes, proof.AllRulesCount,
			forbidRootBytes, proof.ForbidRulesCount,
			jMapRootBytes, proof.JurisdictionCount,
		)
		if !strings.EqualFold(core.ToHex(recomputedTop), strings.TrimSpace(expectedRootHex)) {
			return errors.New("policy: PolicyDAGProof v3 top root mismatch (AllRulesRoot, ForbidRulesRoot, JurisdictionMapRoot)")
		}
		return verifyPolicyJurisdictionProof(proof, jMapRootBytes)
	}
	recomputedTop := computePolicyDAGTopRoot(allRootBytes, proof.AllRulesCount, forbidRootBytes, proof.ForbidRulesCount)
	if !strings.EqualFold(core.ToHex(recomputedTop), strings.TrimSpace(expectedRootHex)) {
		return errors.New("policy: PolicyDAGProof top root does not match committed (AllRulesRoot, ForbidRulesRoot)")
	}
	return nil
}

// EvaluateAndProveWithContext evaluates d on (principal, action, resource, ctxAttrs) and returns a PolicyDAGProof when permitted.
func (d *PolicyDAG) EvaluateAndProveWithContext(
	principal Principal,
	action string,
	resource Resource,
	ctxAttrs map[string]string,
) (*PolicyDAGProof, bool, error) {
	if d == nil {
		return nil, false, errors.New("policy: nil PolicyDAG")
	}
	cacheKey := buildPolicyCacheKey(principal, action, resource, ctxAttrs)
	if d.proofCache != nil {
		if hit, ok := d.proofCache.Get(cacheKey); ok {
			if !hit.allow {
				return nil, false, nil
			}
			return clonePolicyDAGProof(hit.proof), true, nil
		}
	}

	facts, goal := buildPolicyRequestFactsWithContext(principal, action, resource, ctxAttrs)
	if err := validatePolicyRequestFacts(facts); err != nil {
		return nil, false, err
	}
	// Route traversal strictly through isolated subgraph G_r when jurisdiction r has dedicated rules.
	evalDAG := d
	var matchedJEntry *PolicyJurisdictionEntry
	if len(d.subgraphs) > 0 {
		ctxJ := lookupCtxJurisdiction(ctxAttrs)
		if entry, ok := d.jurisdictionEntries[ctxJ]; ok && d.subgraphs[ctxJ] != nil {
			evalDAG = d.subgraphs[ctxJ]
			ec := entry
			matchedJEntry = &ec
		} else if d.global != nil {
			evalDAG = d.global
		}
	}
	step, err := evalPolicyStep(evalDAG, facts, goal)
	if err != nil {
		return nil, false, err
	}
	if step == nil {
		if d.proofCache != nil {
			d.proofCache.Add(cacheKey, cachedPolicyOutcome{allow: false})
		}
		return nil, false, nil
	}
	usedRules := make(map[string]PolicyRuleInclusion)
	var collect func(st *reasoning.DerivationStep)
	collect = func(st *reasoning.DerivationStep) {
		if st == nil {
			return
		}
		if st.RuleHash != "" {
			if inc, exists := d.inclusions[st.RuleHash]; exists {
				usedRules[st.RuleHash] = inc
			}
		}
		for i := range st.Premises {
			collect(st.Premises[i].Step)
		}
	}
	collect(step)
	var ctxCopy map[string]string
	if len(ctxAttrs) > 0 {
		ctxCopy = make(map[string]string, len(ctxAttrs))
		maps.Copy(ctxCopy, ctxAttrs)
	}
	forbidCopy := append([]PolicyRuleInclusion(nil), d.forbidRules...)
	outProof := &PolicyDAGProof{
		RootHex:                d.rootHex,
		AllRulesRootHex:        d.allRulesRootHex,
		AllRulesCount:          len(d.rules),
		ForbidRulesRootHex:     d.forbidRootHex,
		ForbidRulesCount:       len(d.forbidRules),
		JurisdictionMapRootHex: d.jurisdictionMapRootHex,
		JurisdictionCount:      len(d.subgraphs),
		InheritanceEdge:        clonePolicyEdge(d.inheritanceEdge),
		ContextAttrs:           ctxCopy,
		GoalAtom:               goal,
		Derivation:             step,
		Rules:                  usedRules,
		ForbidRules:            forbidCopy,
	}
	if matchedJEntry != nil {
		outProof.Jurisdiction = matchedJEntry.Jurisdiction
		outProof.JurisdictionRootHex = matchedJEntry.RootHex
		outProof.JurisdictionIndex = matchedJEntry.Index
		outProof.JurisdictionProof = matchedJEntry.Proof
	}
	if d.proofCache != nil {
		d.proofCache.Add(cacheKey, cachedPolicyOutcome{allow: true, proof: clonePolicyDAGProof(outProof)})
	}
	return outProof, true, nil
}

// VerifyPolicyDAGProof cryptographically verifies offline that proof derives permit(principal, action, resource)
// exclusively from rules committed under expectedRootHex (§14), with zero forbid-stratum omission and full ctxAttrs binding.
func VerifyPolicyDAGProof(proof *PolicyDAGProof, expectedRootHex string, principal Principal, action string, resource Resource) error {
	if proof == nil || proof.Derivation == nil {
		return errors.New("policy: missing PolicyDAGProof or derivation")
	}
	if !strings.EqualFold(proof.RootHex, strings.TrimSpace(expectedRootHex)) {
		return fmt.Errorf("policy: PolicyDAGProof root %s != expected %s", proof.RootHex, expectedRootHex)
	}
	rootBytes, err := hex.DecodeString(strings.TrimSpace(expectedRootHex))
	if err != nil || len(rootBytes) != 32 {
		return errors.New("policy: invalid 32-byte expected PolicyDAG root")
	}
	allRootBytes, err := hex.DecodeString(strings.TrimSpace(proof.AllRulesRootHex))
	if err != nil || len(allRootBytes) != 32 || proof.AllRulesCount <= 0 {
		return errors.New("policy: invalid AllRulesRoot commitment in PolicyDAGProof")
	}
	forbidRootBytes, err := hex.DecodeString(strings.TrimSpace(proof.ForbidRulesRootHex))
	if err != nil || len(forbidRootBytes) != 32 || proof.ForbidRulesCount < 0 {
		return errors.New("policy: invalid ForbidRulesRoot commitment in PolicyDAGProof")
	}
	if err := verifyPolicyDAGTopRoot(proof, expectedRootHex, allRootBytes, forbidRootBytes); err != nil {
		return err
	}
	if eErr := verifyPolicyInheritanceEdge(proof); eErr != nil {
		return eErr
	}
	if len(proof.ForbidRules) != proof.ForbidRulesCount {
		return fmt.Errorf("policy: forbid stratum omission detected (got %d forbid rules, committed %d)", len(proof.ForbidRules), proof.ForbidRulesCount)
	}
	if proof.ForbidRulesCount == 0 {
		zero := make([]byte, 32)
		if !strings.EqualFold(proof.ForbidRulesRootHex, core.ToHex(zero)) {
			return errors.New("policy: non-zero ForbidRulesRoot for zero forbid rules")
		}
	}

	facts, wantGoal := buildPolicyRequestFactsWithContext(principal, action, resource, proof.ContextAttrs)
	if err := validatePolicyRequestFacts(facts); err != nil {
		return err
	}
	wantAtom, okG := reasoning.ParseGroundFact(wantGoal)
	if !okG || proof.Derivation.DerivedAtom != wantAtom.String() {
		return fmt.Errorf("policy: PolicyDAGProof goal %q != expected %q", proof.Derivation.DerivedAtom, wantGoal)
	}
	factMap := make(map[reasoning.FragmentRef]reasoning.CommittedFact, len(facts))
	for _, cf := range facts {
		factMap[cf.Ref] = cf
	}
	for rh, inc := range proof.Rules {
		if !strings.EqualFold(rh, inc.RuleHash) || reasoning.ComputeRuleHash(inc.RuleText) != inc.RuleHash {
			return fmt.Errorf("policy: rule hash mismatch for %q", inc.RuleText)
		}
		leaf := computePolicyRuleLeaf(inc.Index, inc.RuleHash)
		if inc.Proof == nil || inc.BatchSize != proof.AllRulesCount || len(inc.Proof.Siblings) != merkle.HeightForLeafCount(inc.BatchSize) {
			return fmt.Errorf("policy: invalid Merkle proof shape for rule %s", rh)
		}
		if !merkle.VerifyProof(leaf, inc.Proof, allRootBytes) {
			return fmt.Errorf("policy: Merkle inclusion proof failed for rule %s", rh)
		}
		if rErr := verifyPolicyRuleFragmentRef(inc.FragmentRef); rErr != nil {
			return rErr
		}
	}
	seenForbidIdx := make(map[int]bool, proof.ForbidRulesCount)
	for _, inc := range proof.ForbidRules {
		if inc.Index < 0 || inc.Index >= proof.ForbidRulesCount || seenForbidIdx[inc.Index] {
			return fmt.Errorf("policy: duplicate or out-of-range forbid rule index %d", inc.Index)
		}
		seenForbidIdx[inc.Index] = true
		if reasoning.ComputeRuleHash(inc.RuleText) != inc.RuleHash {
			return fmt.Errorf("policy: forbid rule hash mismatch for %q", inc.RuleText)
		}
		leaf := computePolicyRuleLeaf(inc.Index, inc.RuleHash)
		if inc.Proof == nil || inc.BatchSize != proof.ForbidRulesCount || len(inc.Proof.Siblings) != merkle.HeightForLeafCount(inc.BatchSize) {
			return fmt.Errorf("policy: invalid Merkle proof shape for forbid rule %s", inc.RuleHash)
		}
		if !merkle.VerifyProof(leaf, inc.Proof, forbidRootBytes) {
			return fmt.Errorf("policy: Merkle inclusion proof failed for forbid rule %s", inc.RuleHash)
		}
		if rErr := verifyPolicyRuleFragmentRef(inc.FragmentRef); rErr != nil {
			return rErr
		}
	}
	factVer := func(ref reasoning.FragmentRef, expectedHDP string, atom string) error {
		cf, ok := factMap[ref]
		if !ok {
			return fmt.Errorf("policy: unknown request EDB fact ref %s#%d", ref.Shard, ref.Seq)
		}
		parsedWant, okA := reasoning.ParseGroundFact(cf.Atom)
		parsedGot, okB := reasoning.ParseGroundFact(atom)
		if !okA || !okB || parsedWant.String() != parsedGot.String() {
			return fmt.Errorf("policy: request fact mismatch %q vs %q", atom, cf.Atom)
		}
		if expectedHDP != "" && !strings.EqualFold(expectedHDP, cf.HDP) {
			return errors.New("policy: request fact HDP mismatch")
		}
		return nil
	}
	ruleVer := func(_ *reasoning.FragmentRef, ruleHash string, _ string) error {
		if _, ok := proof.Rules[ruleHash]; !ok {
			return fmt.Errorf("policy: rule %s missing Merkle inclusion proof", ruleHash)
		}
		return nil
	}
	ruleDedup := make(map[string]bool, len(proof.Rules)+len(proof.ForbidRules))
	var allRuleStrs []string
	for _, inc := range proof.Rules {
		if !ruleDedup[inc.RuleHash] {
			ruleDedup[inc.RuleHash] = true
			allRuleStrs = append(allRuleStrs, inc.RuleText)
		}
	}
	for _, inc := range proof.ForbidRules {
		if !ruleDedup[inc.RuleHash] {
			ruleDedup[inc.RuleHash] = true
			allRuleStrs = append(allRuleStrs, inc.RuleText)
		}
	}
	var allFactStrs []string
	for _, cf := range facts {
		allFactStrs = append(allFactStrs, cf.Atom)
	}
	negVer := func(posAtom string) error {
		return reasoning.CheckNotEntailed(allFactStrs, allRuleStrs, posAtom)
	}
	return reasoning.VerifyDerivationProofWithNegation(proof.Derivation, factVer, ruleVer, negVer)
}
