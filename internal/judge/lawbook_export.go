package judge

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/protocol"
)

// RebuildLawBookIndex re-validates a shard's active facts and rules after a multi-device sync import
// (enforcing L0 prohibition monotonicity, TieredRulesDAG stratification, and active-ABox consistency),
// recomputes canonical ABoxRoot & RulesRoot, persists lawbook_state:<shard>, and invalidates caches.
func (s *Service) RebuildLawBookIndex(ctx context.Context, shard string) (*LawBookStateSummary, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	unlock := s.lockShard(sh)
	defer unlock()

	factsByTier, rulesByTier, entriesByTier, err := s.loadActiveShardLawBookOwnerLocked(ctx, sh)
	if err != nil {
		return nil, err
	}
	for tier, atoms := range factsByTier {
		if mErr := reasoning.ValidateLatticeMonotonicity(tier, atoms, nil); mErr != nil {
			return nil, fmt.Errorf("memory: synced shard %s L%d monotonicity violation: %w", sh, tier, mErr)
		}
	}
	for tier, clauses := range rulesByTier {
		if mErr := reasoning.ValidateLatticeMonotonicity(tier, nil, clauses); mErr != nil {
			return nil, fmt.Errorf("memory: synced shard %s L%d rule monotonicity violation: %w", sh, tier, mErr)
		}
	}
	if mErr := reasoning.ValidateTieredMonotonicityClosure(factsByTier, rulesByTier, nil); mErr != nil {
		return nil, fmt.Errorf("memory: synced shard %s tiered monotonicity closure violation: %w", sh, mErr)
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: synced shard %s stratification failed: %w", sh, err)
	}
	s.mu.RLock()
	globalRules := append([]string(nil), s.rules...)
	s.mu.RUnlock()
	allFacts, allRules := collectActiveConsistencyProgram(factsByTier, rulesByTier, globalRules)
	rep, err := reasoning.CheckOntologyConsistency(allFacts, allRules)
	if err != nil {
		return nil, fmt.Errorf("memory: synced shard %s consistency check failed: %w", sh, err)
	}
	if rep != nil && !rep.Consistent {
		reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
		return nil, fmt.Errorf("memory: synced shard %s consistency conflict: %s", sh, strings.Join(reasons, "; "))
	}

	aboxIdx, err := abox.BuildShardABoxIndex(entriesByTier)
	if err != nil {
		return nil, err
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
	cachedSeq := int64(0)
	if latest, lErr := s.db.ListRecentShardFragments(sh, 1); lErr == nil && len(latest) > 0 {
		cachedSeq = latest[0].Seq
	}
	state := &LawBookStateSummary{
		Shard:        sh,
		ABoxRoot:     aboxIdx.TopRootHex(),
		RulesRoot:    rulesDAG.RootHex(),
		PolicyRoot:   polRoot,
		FactCount:    factCount,
		RuleCount:    ruleCount,
		CurrentEpoch: s.lattice.CurrentEpoch(sh),
		CachedSeq:    cachedSeq,
	}
	_ = s.db.SetJSON("lawbook_state:"+sh, state)
	s.invalidateWriteStateCache(sh)
	s.InvalidateCompiledShardCache(sh)
	s.InvalidateOwnerKeyRingCache(sh)
	return state, nil
}

// GetLawBookState returns the latest cached ABoxRoot / RulesRoot / PolicyRoot summary for shard,
// rebuilding deterministically from fragments on a cold KV cache miss.
func (s *Service) GetLawBookState(shard string) (*LawBookStateSummary, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	var st LawBookStateSummary
	if ok, err := s.db.GetJSON("lawbook_state:"+sh, &st); err == nil && ok {
		curSeq := int64(0)
		if latest, lErr := s.db.ListRecentShardFragments(sh, 1); lErr == nil && len(latest) > 0 {
			curSeq = latest[0].Seq
		}
		if st.CachedSeq == curSeq && (st.CachedSeq > 0 || curSeq == 0) {
			if dag := s.PolicyDAG(); dag != nil {
				st.PolicyRoot = dag.RootHex()
			}
			if s.lattice != nil {
				st.CurrentEpoch = s.lattice.CurrentEpoch(sh)
			}
			return &st, nil
		}
	}
	unlock := s.lockShard(sh)
	defer unlock()
	factsByTier, rulesByTier, entriesByTier, err := s.loadActiveShardLawBookOwnerLocked(context.Background(), sh)
	if err != nil {
		return nil, err
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, err
	}
	aboxIdx, err := abox.BuildShardABoxIndex(entriesByTier)
	if err != nil {
		return nil, err
	}
	factCount, ruleCount := 0, 0
	for _, list := range factsByTier {
		factCount += len(list)
	}
	for _, list := range rulesByTier {
		ruleCount += len(list)
	}
	polRoot := ""
	if dag := s.PolicyDAG(); dag != nil {
		polRoot = dag.RootHex()
	}
	rebuiltSeq := int64(0)
	if latest, lErr := s.db.ListRecentShardFragments(sh, 1); lErr == nil && len(latest) > 0 {
		rebuiltSeq = latest[0].Seq
	}
	rebuilt := &LawBookStateSummary{
		Shard:        sh,
		ABoxRoot:     aboxIdx.TopRootHex(),
		RulesRoot:    rulesDAG.RootHex(),
		PolicyRoot:   polRoot,
		FactCount:    factCount,
		RuleCount:    ruleCount,
		CurrentEpoch: s.lattice.CurrentEpoch(sh),
		CachedSeq:    rebuiltSeq,
	}
	if factCount > 0 || ruleCount > 0 {
		_ = s.db.SetJSON("lawbook_state:"+sh, rebuilt)
	}
	return rebuilt, nil
}

// ExportLawBookZip exports all facts and rules unlocked by `kr` (or an explicit owner KeyRing if kr==nil)
// into a standard, human-readable `.zip` Rules archive (`nektar-lawbook-archive/v2`) signed by the node key.
// Scoped KeyRing exports (`kr != nil`) omit node-global PolicyDAG rules so unrelated shard/operator ACLs
// never leak to buyers or external recipients. Owner exports (`kr == nil`) filter out rules restricted
// strictly to other shards via positive `resource_shard(_, "<other>")` guards.
func (s *Service) ExportLawBookZip(ctx context.Context, shard string, kr *lattice.KeyRing) ([]byte, *verifycore.LawBookArchiveManifest, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, nil, err
	}
	isScopedExport := kr != nil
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
	uf, err := unlockLawBookFactsWithSignerGate(factRecs, kr, manifests, s.IsKeyValidAt)
	if err != nil {
		return nil, nil, err
	}
	rulesByTier, _, _, err := unlockLawBookRulesWithSignerGate(ruleRecs, kr, manifests, s.IsKeyValidAt)
	if err != nil {
		return nil, nil, err
	}
	var polRules []string
	if !isScopedExport {
		if dag := s.PolicyDAG(); dag != nil {
			polRules = filterPolicyRulesForShard(dag.Rules(), sh)
		}
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, nil, err
	}
	issuerPubHex := hex.EncodeToString(signPub.Compressed())
	genPub, rotChain, _ := s.ResolveGenesisForSigner(issuerPubHex)
	var revProofs []verifycore.AuditRevocationProof
	if issuerPubHex != "" {
		revProofs = append(revProofs, s.buildAuditNonRevocationProof(issuerPubHex, sh, RevocationsShard))
	}
	fp := s.SignerFingerProof()
	var handleStr, idPubHex string
	var signBind func(tag, payload []byte) (string, error)
	if fp != nil {
		handleStr = fp.Handle
	}
	if s.port != nil && s.port.WalletInterface() != nil {
		idPubHex = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
		signBind = func(tag, payload []byte) (string, error) {
			var sigHex string
			err := s.runOptionalClientWalletSig(ctx, bstack.ProtocolName, func(callCtx context.Context) error {
				var sErr error
				sigHex, sErr = bstack.SignArtifactRawWithWallet(callCtx, s.port.WalletInterface(), tag, payload)
				return sErr
			})
			return sigHex, err
		}
	}
	return verifycore.ExportLawBookZip(verifycore.LawBookZipInput{
		Shard:             sh,
		ClearanceRoot:     kr.ClearanceRoot,
		FactsByTier:       uf.byTier,
		RulesByTier:       rulesByTier,
		PolicyRules:       polRules,
		ILangBindings:     s.loadShardILangBindingsForExport(ctx, sh, kr, manifests, isScopedExport),
		IssuerPubHex:      issuerPubHex,
		IssuerHandle:      handleStr,
		FingerProof:       fp,
		SignerIdentityPub: idPubHex,
		SignIdentityBind:  signBind,
		GenesisIssuerPub:  genPub,
		RotationChain:     rotChain,
		RevocationProofs:  revProofs,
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

func validateLawBookFactInputs(rawAtoms []string, rawAssertions []protocol.CanonicalAssertion) ([]string, []protocol.CanonicalAssertion, error) {
	var atoms []string
	for _, raw := range rawAtoms {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		parsed, pErr := reasoning.ParseGroundFactErr(clean)
		if pErr != nil {
			return nil, nil, fmt.Errorf("memory: Rules reject non-ground fact or prose %q: %w", clean, pErr)
		}
		atoms = append(atoms, parsed.String())
	}
	normAssertions := make([]protocol.CanonicalAssertion, 0, len(rawAssertions))
	for i, a := range rawAssertions {
		if strings.TrimSpace(a.Subject) == "" || strings.TrimSpace(a.Predicate) == "" || strings.TrimSpace(a.Object) == "" {
			return nil, nil, fmt.Errorf("memory: assertion[%d] requires non-empty subject, predicate, and object", i)
		}
		a.Index = i
		norm := protocol.NormalizeAssertion(a)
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
		s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
		if s == "" {
			continue
		}
		if !strings.HasSuffix(s, ".") {
			s += "."
		}
		u, err := parse.Unit(strings.NewReader(s + "\n"))
		if err != nil || (len(u.Clauses) == 0 && len(u.Decls) == 0) {
			return nil, fmt.Errorf("memory: invalid Mangle Horn clause or Decl %q: %w%s", raw, err, mangleSyntaxHint(s))
		}
		if dErr := reasoning.ValidateDeterministicMangleUnit(u); dErr != nil {
			return nil, fmt.Errorf("memory: %w", dErr)
		}
		norm = append(norm, s)
	}
	if len(norm) == 0 {
		return nil, errors.New("memory: CommitRules requires at least one valid Mangle Horn clause or Decl")
	}
	if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{0: norm}); err != nil {
		return nil, fmt.Errorf("memory: rule stratification failed: %w%s", err, mangleRuleErrorHint(strings.Join(norm, " "), err))
	}
	return norm, nil
}

func mangleRuleErrorHint(src string, err error) string {
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "unbound") || strings.Contains(msg, "bound variable") || strings.Contains(msg, "range") || strings.Contains(msg, "not bound") {
			return " (Mangle hint: every variable in a rule head, comparison (:le/:lt/:ge/:gt), or negated atom (!pred) must also appear in at least one positive body atom, e.g. spend_request(A, C, Amt))"
		}
	}
	return mangleSyntaxHint(src)
}

func mangleSyntaxHint(src string) string {
	var hints []string
	if strings.Contains(src, "<=") || strings.Contains(src, ">=") || strings.Contains(src, " < ") || strings.Contains(src, " > ") {
		hints = append(hints, "use prefix comparisons :le(A, B), :ge(A, B), :lt(A, B), :gt(A, B) instead of infix <= >= < >")
	}
	if strings.Contains(src, "==") {
		hints = append(hints, "use single = for equality instead of ==")
	}
	if strings.Contains(src, " not ") || strings.HasPrefix(strings.TrimSpace(src), "not ") {
		hints = append(hints, "use !pred(...) instead of 'not pred(...)'")
	}
	if len(hints) == 0 {
		return ` (Mangle example: allow_med(P, M, D) :- med_request(P, M, D), :le(D, 500), !allergy(P, "penicillin").)`
	}
	return " (Mangle hint: " + strings.Join(hints, "; ") + ")"
}

func (s *Service) loadActiveShardLawBookOwnerLocked(ctx context.Context, shard string) (map[int][]string, map[int][]string, map[int][]abox.ABoxEntry, error) {
	records, err := s.db.ListFragments(shard)
	if err != nil {
		return nil, nil, nil, err
	}
	factsByTier := make(map[int][]string)
	rulesByTier := make(map[int][]string)
	seenRulesByTier := make(map[int]map[string]struct{})
	entriesByTier := make(map[int][]abox.ABoxEntry)
	openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: s.port.IdentityPubHex()}

	for _, r := range records {
		if r.Forgotten {
			continue
		}
		cls := strings.ToLower(strings.TrimSpace(r.Class))
		if cls == "capsule-merge" || cls == "merge" {
			continue
		}
		plain, ok := s.openFragmentPlaintext(ctx, r, openOpts)
		if !ok {
			continue
		}
		if strings.EqualFold(cls, ClassLawBookRule) {
			clauses := splitNonEmptyRuleClauses(string(plain))
			tierSeen := seenRulesByTier[r.Level]
			if tierSeen == nil {
				tierSeen = make(map[string]struct{}, len(clauses))
				seenRulesByTier[r.Level] = tierSeen
			}
			for _, cl := range clauses {
				rh := reasoning.ComputeRuleHash(cl)
				if _, dup := tierSeen[rh]; dup {
					continue
				}
				tierSeen[rh] = struct{}{}
				rulesByTier[r.Level] = append(rulesByTier[r.Level], cl)
			}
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
	return s.commitLawBookIncrementalLocked(ctx, shard, tier, newAtoms, newRules, remIn)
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

func eqVarString(left, right ast.BaseTerm) (string, string, bool) {
	v, okV := left.(ast.Variable)
	c, okC := right.(ast.Constant)
	if !okV || !okC {
		return "", "", false
	}
	sv, err := c.StringValue()
	if err != nil {
		return "", "", false
	}
	return v.Symbol, sv, true
}

func collectClauseStringEqs(premises []ast.Term) map[string]string {
	varEq := make(map[string]string)
	for _, pr := range premises {
		eq, ok := pr.(ast.Eq)
		if !ok {
			continue
		}
		if sym, val, okLR := eqVarString(eq.Left, eq.Right); okLR {
			varEq[sym] = val
		} else if sym, val, okRL := eqVarString(eq.Right, eq.Left); okRL {
			varEq[sym] = val
		}
	}
	return varEq
}

func clauseExcludesShard(cl ast.Clause, shard string) bool {
	varEq := collectClauseStringEqs(cl.Premises)
	for _, pr := range cl.Premises {
		atom, ok := pr.(ast.Atom)
		if !ok || atom.Predicate.Symbol != "resource_shard" || len(atom.Args) != 2 {
			continue
		}
		if c, okC := atom.Args[1].(ast.Constant); okC {
			if sv, sErr := c.StringValue(); sErr == nil && sv != shard {
				return true
			}
		} else if v, okV := atom.Args[1].(ast.Variable); okV {
			if sv, okEq := varEq[v.Symbol]; okEq && sv != shard {
				return true
			}
		}
	}
	return false
}

// filterPolicyRulesForShard retains default/global rules and rules matching shard while dropping
// rules whose positive resource_shard(_, s) premises exclusively target other shards.
func filterPolicyRulesForShard(rules []string, shard string) []string {
	if len(rules) == 0 {
		return nil
	}
	out := make([]string, 0, len(rules))
	for _, rt := range rules {
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil || len(u.Clauses) == 0 {
			out = append(out, rt)
			continue
		}
		allExcluded := true
		for _, cl := range u.Clauses {
			if !clauseExcludesShard(cl, shard) {
				allExcluded = false
				break
			}
		}
		if !allExcluded {
			out = append(out, rt)
		}
	}
	return out
}
