package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// LawBookFactPayload is the canonical JSON payload stored inside a GGM-encrypted Law Book fact record.
// Annotation is strictly non-executable display metadata and is NEVER fed into Mangle evaluation.
type LawBookFactPayload struct {
	Atoms      []string                  `json:"atoms,omitempty"`
	Assertions []core.CanonicalAssertion `json:"assertions,omitempty"`
	Annotation string                    `json:"annotation,omitempty"`
}

// AssertFactInput submits strict ground Mangle atoms and/or typed CanonicalAssertions into a Law Book.
// Raw unstructured prose is rejected deterministically; display notes belong in Annotation only.
type AssertFactInput struct {
	Shard      string                    `json:"shard"`
	Domain     string                    `json:"domain,omitempty"`
	Tier       int                       `json:"tier,omitempty"`
	Atoms      []string                  `json:"atoms,omitempty"`
	Assertions []core.CanonicalAssertion `json:"assertions,omitempty"`
	Annotation string                    `json:"annotation,omitempty"`
	Anchor     bool                      `json:"anchor,omitempty"`
}

// CommitRulesInput submits stratified Horn clauses into a tier-partitioned Law Book.
type CommitRulesInput struct {
	Shard  string   `json:"shard"`
	Domain string   `json:"domain,omitempty"`
	Tier   int      `json:"tier,omitempty"`
	Rules  []string `json:"rules"`
	Anchor bool     `json:"anchor,omitempty"`
}

// CommitPolicyInput submits a Merkle-committed PolicyDAG ruleset.
type CommitPolicyInput struct {
	Name  string   `json:"name,omitempty"`
	Rules []string `json:"rules"`
}

// LawBookStateSummary records the latest canonical per-shard ABoxRoot & RulesRoot commitments.
type LawBookStateSummary struct {
	Shard        string `json:"shard"`
	ABoxRoot     string `json:"aboxRoot"`
	RulesRoot    string `json:"rulesRoot"`
	PolicyRoot   string `json:"policyRoot,omitempty"`
	FactCount    int    `json:"factCount"`
	RuleCount    int    `json:"ruleCount"`
	CurrentEpoch uint64 `json:"currentEpoch"`
}

// LawBookCommitResult reports an atomically validated, GGM-sealed, Git-committed Law Book mutation.
type LawBookCommitResult struct {
	Shard          string   `json:"shard"`
	Seq            int64    `json:"seq"`
	Tier           int      `json:"tier"`
	Domain         string   `json:"domain"`
	Epoch          uint64   `json:"epoch"`
	Atoms          []string `json:"atoms,omitempty"`
	Rules          []string `json:"rules,omitempty"`
	HDP            string   `json:"hdp"`
	Leaf           string   `json:"leaf"`
	CommitHash     string   `json:"commitHash,omitempty"`
	TransitionHash string   `json:"transitionHash,omitempty"`
	StateQ         string   `json:"stateQ,omitempty"`
	ABoxRoot       string   `json:"aboxRoot"`
	RulesRoot      string   `json:"rulesRoot"`
	AnchorTxID     string   `json:"anchorTxid,omitempty"`
}

// AssertFact validates strict ground atoms / typed CanonicalAssertions, enforces L0 prohibition
// lattice monotonicity, runs a transactional active-ABox consistency + schema check inside the
// shard write lock (zero TOCTOU), seals under SchemeV4GGM, and commits atomically to SQLite + Git.
func (s *Service) AssertFact(ctx context.Context, in AssertFactInput) (*LawBookCommitResult, error) {
	shard, dom, err := normalizeLawBookTarget(in.Shard, in.Domain, in.Tier)
	if err != nil {
		return nil, err
	}
	atoms, assertions, err := validateLawBookFactInputs(in.Atoms, in.Assertions)
	if err != nil {
		return nil, err
	}
	if err := reasoning.ValidateLatticeMonotonicity(in.Tier, atoms, nil); err != nil {
		return nil, fmt.Errorf("memory: lattice monotonicity violation: %w", err)
	}

	payload := LawBookFactPayload{
		Atoms:      atoms,
		Assertions: assertions,
		Annotation: strings.TrimSpace(in.Annotation),
	}
	payloadBytes, err := core.CanonicalJSON(payload)
	if err != nil {
		return nil, err
	}

	// Build explicit MPE claims for CanonicalAssertions so selective disclosure proofs bind cleanly.
	var claimSpecs []ClaimSpec
	for i := range assertions {
		a := assertions[i]
		lit := fmt.Sprintf("%s(%q, %q)", a.Predicate, a.Subject, a.Object)
		claimSpecs = append(claimSpecs, ClaimSpec{
			Text:      lit,
			Literal:   lit,
			Assertion: &a,
		})
	}

	remIn := RememberInput{
		Shard:         shard,
		Path:          fmt.Sprintf("facts/tier_%d_%s.json", in.Tier, core.ToHex(core.SHA256(payloadBytes))[:12]),
		MediaType:     "application/json",
		Text:          string(payloadBytes),
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookFact,
		Domain:        dom,
		UseGGM:        true,
		Claims:        claimSpecs,
		CommitMessage: fmt.Sprintf("lawbook: assert %d ground atom(s) at L%d", len(atoms), in.Tier),
	}

	res, state, err := s.commitLawBookUnderLock(ctx, shard, in.Tier, atoms, nil, remIn)
	if err != nil {
		return nil, err
	}
	anchorTxID := ""
	if in.Anchor {
		if batch, aErr := s.AnchorShard(ctx, shard); aErr == nil && batch != nil {
			anchorTxID = batch.TxID
		}
	}
	return &LawBookCommitResult{
		Shard:          shard,
		Seq:            res.Seq,
		Tier:           in.Tier,
		Domain:         dom,
		Epoch:          res.LatticeEpoch,
		Atoms:          atoms,
		HDP:            res.HDP,
		Leaf:           res.Leaf,
		CommitHash:     res.CommitHash,
		TransitionHash: res.TransitionHash,
		StateQ:         res.StateQ,
		ABoxRoot:       state.ABoxRoot,
		RulesRoot:      state.RulesRoot,
		AnchorTxID:     anchorTxID,
	}, nil
}

// CommitRules parses & stratifies Horn clauses, enforces L0 prohibition lattice monotonicity,
// checks transactional active-ABox consistency inside the shard lock, seals under SchemeV4GGM,
// and updates per-tier TieredRulesDAG commitments.
func (s *Service) CommitRules(ctx context.Context, in CommitRulesInput) (*LawBookCommitResult, error) {
	shard, dom, err := normalizeLawBookTarget(in.Shard, in.Domain, in.Tier)
	if err != nil {
		return nil, err
	}
	normRules, err := validateLawBookRuleInputs(in.Rules)
	if err != nil {
		return nil, err
	}
	if err := reasoning.ValidateLatticeMonotonicity(in.Tier, nil, normRules); err != nil {
		return nil, fmt.Errorf("memory: lattice monotonicity violation: %w", err)
	}

	body := strings.Join(normRules, "\n") + "\n"
	remIn := RememberInput{
		Shard:         shard,
		Path:          fmt.Sprintf("rules/tier_%d_%s.mg", in.Tier, core.ToHex(core.SHA256([]byte(body)))[:12]),
		MediaType:     "text/x-mangle",
		Text:          body,
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookRule,
		Domain:        dom,
		UseGGM:        true,
		CommitMessage: fmt.Sprintf("lawbook: commit %d rule(s) at L%d", len(normRules), in.Tier),
	}

	res, state, err := s.commitLawBookUnderLock(ctx, shard, in.Tier, nil, normRules, remIn)
	if err != nil {
		return nil, err
	}
	anchorTxID := ""
	if in.Anchor {
		if batch, aErr := s.AnchorShard(ctx, shard); aErr == nil && batch != nil {
			anchorTxID = batch.TxID
		}
	}
	return &LawBookCommitResult{
		Shard:          shard,
		Seq:            res.Seq,
		Tier:           in.Tier,
		Domain:         dom,
		Epoch:          res.LatticeEpoch,
		Rules:          normRules,
		HDP:            res.HDP,
		Leaf:           res.Leaf,
		CommitHash:     res.CommitHash,
		TransitionHash: res.TransitionHash,
		StateQ:         res.StateQ,
		ABoxRoot:       state.ABoxRoot,
		RulesRoot:      state.RulesRoot,
		AnchorTxID:     anchorTxID,
	}, nil
}

// CommitPolicy compiles, level-isolation checks, conflict-sweeps, and commits a v2 PolicyDAG.
func (s *Service) CommitPolicy(_ context.Context, in CommitPolicyInput) (*policy.PolicyDAG, error) {
	if len(in.Rules) == 0 {
		return nil, errors.New("memory: policy requires at least one Mangle rule")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "default"
	}
	dag, _, err := s.setPolicyDAGNamed(name, in.Rules)
	return dag, err
}

// GetLawBookState returns the latest persisted ABoxRoot / RulesRoot / PolicyRoot summary for shard.
func (s *Service) GetLawBookState(shard string) (*LawBookStateSummary, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	var st LawBookStateSummary
	if ok, err := s.db.GetJSON("lawbook_state:"+sh, &st); err == nil && ok {
		if dag := s.PolicyDAG(); dag != nil {
			st.PolicyRoot = dag.RootHex()
		}
		if s.lattice != nil {
			st.CurrentEpoch = s.lattice.CurrentEpoch(sh)
		}
		return &st, nil
	}
	return &LawBookStateSummary{
		Shard:        sh,
		ABoxRoot:     strings.Repeat("0", 64),
		RulesRoot:    strings.Repeat("0", 64),
		CurrentEpoch: s.lattice.CurrentEpoch(sh),
	}, nil
}

// ExportLawBookZip exports all facts and rules unlocked by `kr` (or an explicit owner KeyRing if kr==nil)
// into a standard, human-readable `.zip` Law Book archive (`nektar-lawbook-archive/v2`) signed by the node key.
func (s *Service) ExportLawBookZip(ctx context.Context, shard string, kr *lattice.KeyRing) ([]byte, *verifycore.LawBookArchiveManifest, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, nil, err
	}
	if kr == nil {
		var err error
		kr, err = s.IssueOwnerKeyRing(ctx, sh, 1, s.lattice.CurrentEpoch(sh), nil, nil)
		if err != nil {
			return nil, nil, err
		}
	}
	factRecs, ruleRecs, manifests, err := s.LoadEncryptedLawBookRecords(ctx, sh, 0)
	if err != nil {
		return nil, nil, err
	}
	uf, err := unlockLawBookFacts(factRecs, kr, manifests)
	if err != nil {
		return nil, nil, err
	}
	rulesByTier, _, _, err := unlockLawBookRules(ruleRecs, kr, manifests)
	if err != nil {
		return nil, nil, err
	}
	var polRules []string
	if dag := s.PolicyDAG(); dag != nil {
		polRules = dag.Rules()
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, nil, err
	}
	return verifycore.ExportLawBookZip(verifycore.LawBookZipInput{
		Shard:         sh,
		ClearanceRoot: kr.ClearanceRoot,
		FactsByTier:   uf.byTier,
		RulesByTier:   rulesByTier,
		PolicyRules:   polRules,
		IssuerPubHex:  hex.EncodeToString(signPub.Compressed()),
		SignDigest: func(digest32 []byte) ([]byte, error) {
			return s.port.SignDigest(ctx, digest32)
		},
	})
}

func normalizeLawBookTarget(shard, domain string, tier int) (string, string, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return "", "", err
	}
	if tier < 0 || tier > lattice.MaxLevel {
		return "", "", fmt.Errorf("memory: invalid clearance tier %d (must be 0..%d)", tier, lattice.MaxLevel)
	}
	dom := strings.TrimSpace(domain)
	if dom == "" {
		dom = lattice.DefaultDomain
	}
	return sh, dom, nil
}

func validateLawBookFactInputs(rawAtoms []string, rawAssertions []core.CanonicalAssertion) ([]string, []core.CanonicalAssertion, error) {
	var atoms []string
	for _, raw := range rawAtoms {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		parsed, ok := reasoning.ParseGroundFact(clean)
		if !ok {
			return nil, nil, fmt.Errorf("memory: Law Book rejects non-ground fact or prose %q (must be a ground Mangle atom)", clean)
		}
		atoms = append(atoms, parsed.String())
	}
	normAssertions := make([]core.CanonicalAssertion, 0, len(rawAssertions))
	for i, a := range rawAssertions {
		if strings.TrimSpace(a.Subject) == "" || strings.TrimSpace(a.Predicate) == "" || strings.TrimSpace(a.Object) == "" {
			return nil, nil, fmt.Errorf("memory: assertion[%d] requires non-empty subject, predicate, and object", i)
		}
		a.Index = i
		norm := core.NormalizeAssertion(a)
		normAssertions = append(normAssertions, norm)
		for _, ma := range norm.ToMangleAtoms() {
			parsed, ok := reasoning.ParseGroundFact(ma)
			if !ok {
				return nil, nil, fmt.Errorf("memory: assertion[%d] produced invalid atom %q", i, ma)
			}
			atoms = append(atoms, parsed.String())
		}
	}
	if len(atoms) == 0 {
		return nil, nil, errors.New("memory: AssertFact requires at least one ground Mangle atom or typed CanonicalAssertion")
	}
	sort.Strings(atoms)
	return atoms, normAssertions, nil
}

func validateLawBookRuleInputs(rawRules []string) ([]string, error) {
	var norm []string
	for _, raw := range rawRules {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !strings.HasSuffix(s, ".") {
			s += "."
		}
		u, err := parse.Unit(strings.NewReader(s + "\n"))
		if err != nil || len(u.Clauses) == 0 {
			return nil, fmt.Errorf("memory: invalid Mangle Horn clause %q: %w", raw, err)
		}
		norm = append(norm, s)
	}
	if len(norm) == 0 {
		return nil, errors.New("memory: CommitRules requires at least one valid Mangle Horn clause")
	}
	// Verify stratification right away before taking shard lock.
	if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{0: norm}); err != nil {
		return nil, fmt.Errorf("memory: rule stratification failed: %w", err)
	}
	return norm, nil
}

func (s *Service) loadActiveShardLawBookOwnerLocked(ctx context.Context, shard string) (map[int][]string, map[int][]string, map[int][]core.ABoxEntry, error) {
	records, err := s.db.ListFragments(shard)
	if err != nil {
		return nil, nil, nil, err
	}
	factsByTier := make(map[int][]string)
	rulesByTier := make(map[int][]string)
	entriesByTier := make(map[int][]core.ABoxEntry)
	openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: s.port.IdentityPubHex()}

	for _, r := range records {
		if r.Forgotten {
			continue
		}
		plain, ok := s.openFragmentPlaintext(ctx, r, openOpts)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(r.Class), ClassLawBookRule) {
			rulesByTier[r.Level] = append(rulesByTier[r.Level], splitNonEmptyRuleClauses(string(plain))...)
			continue
		}
		for _, a := range extractStrictGroundAtomsFromPayload(plain) {
			factsByTier[r.Level] = append(factsByTier[r.Level], a)
			entriesByTier[r.Level] = append(entriesByTier[r.Level], buildABoxEntryForAtom(r.Level, a, r.HDP))
		}
	}
	return factsByTier, rulesByTier, entriesByTier, nil
}

func (s *Service) commitLawBookUnderLock(
	ctx context.Context,
	shard string,
	tier int,
	newAtoms []string,
	newRules []string,
	remIn RememberInput,
) (*RememberResult, *LawBookStateSummary, error) {
	unlock := s.lockShard(shard)
	defer unlock()

	// 1. Load active shard ABox + TBox strictly INSIDE shard lock (zero TOCTOU race!).
	factsByTier, rulesByTier, entriesByTier, err := s.loadActiveShardLawBookOwnerLocked(ctx, shard)
	if err != nil {
		return nil, nil, err
	}
	if len(newAtoms) > 0 {
		factsByTier[tier] = append(factsByTier[tier], newAtoms...)
		for _, a := range newAtoms {
			entriesByTier[tier] = append(entriesByTier[tier], buildABoxEntryForAtom(tier, a, ""))
		}
	}
	if len(newRules) > 0 {
		rulesByTier[tier] = append(rulesByTier[tier], newRules...)
	}

	// 2. Compile TieredRulesDAG (enforces stratification across ALL shard rules) + active-ABox consistency check!
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: cumulative rule stratification failed: %w", err)
	}
	s.mu.RLock()
	globalRules := append([]string(nil), s.rules...)
	s.mu.RUnlock()
	allFacts, allRules := collectActiveConsistencyProgram(factsByTier, rulesByTier, globalRules)
	rep, err := reasoning.CheckOntologyConsistency(allFacts, allRules)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: transactional consistency check failed: %w", err)
	}
	if rep != nil && !rep.Consistent {
		reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
		return nil, nil, fmt.Errorf("memory: Law Book consistency gate rejected commit: %s", strings.Join(reasons, "; "))
	}

	// 3. Prepare, seal under SchemeV4GGM, and commit atomically inside RunRepoTx while holding shard lock!
	prep, err := s.prepareRememberItem(ctx, remIn)
	if err != nil {
		return nil, nil, err
	}
	var txOut rememberTxOutcome
	if err := s.db.RunRepoTx(func(rtx *store.RepoTx) error {
		var txErr error
		txOut, txErr = s.persistRememberTx(ctx, rtx, prep.txParams)
		return txErr
	}); err != nil {
		return nil, nil, err
	}
	res, err := s.finalizeRememberOutcome(ctx, prep, txOut, true, false)
	if err != nil {
		return nil, nil, err
	}

	// 4. Update canonical ABoxRoot & RulesRoot commitment summary.
	aboxIdx, err := core.BuildShardABoxIndex(entriesByTier)
	if err != nil {
		return nil, nil, err
	}
	factCount := 0
	for _, list := range factsByTier {
		factCount += len(list)
	}
	ruleCount := 0
	for _, list := range rulesByTier {
		ruleCount += len(list)
	}
	polRoot := ""
	if dag := s.PolicyDAG(); dag != nil {
		polRoot = dag.RootHex()
	}
	state := &LawBookStateSummary{
		Shard:        shard,
		ABoxRoot:     aboxIdx.TopRootHex(),
		RulesRoot:    rulesDAG.RootHex(),
		PolicyRoot:   polRoot,
		FactCount:    factCount,
		RuleCount:    ruleCount,
		CurrentEpoch: s.lattice.CurrentEpoch(shard),
	}
	_ = s.db.SetJSON("lawbook_state:"+shard, state)
	return res, state, nil
}

func collectActiveConsistencyProgram(factsByTier, rulesByTier map[int][]string, globalRules []string) ([]string, []string) {
	var allFacts []string
	for _, list := range factsByTier {
		allFacts = append(allFacts, list...)
	}
	allRules := append([]string(nil), reasoning.BuiltinLawBookRules()...)
	allRules = append(allRules, globalRules...)
	for _, list := range rulesByTier {
		allRules = append(allRules, list...)
	}
	return allFacts, allRules
}
