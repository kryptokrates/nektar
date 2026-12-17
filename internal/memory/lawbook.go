package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// LawBookFactPayload is the canonical JSON payload stored inside a GGM-encrypted Law Book fact record.
// Annotation is strictly non-executable display metadata and is NEVER fed into Mangle evaluation.
type LawBookFactPayload struct {
	Atoms                []string                  `json:"atoms,omitempty"`
	Assertions           []core.CanonicalAssertion `json:"assertions,omitempty"`
	Annotation           string                    `json:"annotation,omitempty"`
	ILangSource          string                    `json:"ilangSource,omitempty"`
	ILangSourceSHA256    string                    `json:"ilangSourceSha256,omitempty"`
	ILangCompilerVersion string                    `json:"ilangCompilerVersion,omitempty"`
	ILangCompiledMGSHA   string                    `json:"ilangCompiledMgSha256,omitempty"`
}

// AssertFactInput submits strict ground Mangle atoms, typed CanonicalAssertions, and/or canonical iLang v5.0
// declarations (::FACT, ::STATE, ::DECIDE) into a Law Book.
// Raw unstructured prose is rejected deterministically; display notes belong in Annotation only.
type AssertFactInput struct {
	Shard           string                    `json:"shard"`
	Domain          string                    `json:"domain,omitempty"`
	Tier            int                       `json:"tier,omitempty"`
	Path            string                    `json:"path,omitempty"`
	Atoms           []string                  `json:"atoms,omitempty"`
	Assertions      []core.CanonicalAssertion `json:"assertions,omitempty"`
	ILangSource     string                    `json:"ilangSource,omitempty"`
	Annotation      string                    `json:"annotation,omitempty"`
	Refines         []core.RefinementEdge     `json:"refines,omitempty"`
	CodePins        []core.CodePinRef         `json:"codePins,omitempty"`
	Anchor          bool                      `json:"anchor,omitempty"`
	KeyRing         *lattice.KeyRing          `json:"keyRing,omitempty"`
	PolicyPrincipal *policy.Principal         `json:"policyPrincipal,omitempty"`
	ContextAttrs    map[string]string         `json:"contextAttrs,omitempty"`
}

// CommitRulesInput submits stratified Horn clauses, DL-Lite OntologyAxioms, and/or canonical iLang v5.0
// rule/boundary modules (::RULE, ::BOUNDARY, ::EXCLUDE, [VERB:...] => [...]) into a tier-partitioned Law Book.
type CommitRulesInput struct {
	Shard           string                    `json:"shard"`
	Domain          string                    `json:"domain,omitempty"`
	Tier            int                       `json:"tier,omitempty"`
	Path            string                    `json:"path,omitempty"`
	Rules           []string                  `json:"rules,omitempty"`
	Axioms          []reasoning.OntologyAxiom `json:"axioms,omitempty"`
	ILangSource     string                    `json:"ilangSource,omitempty"`
	Refines         []core.RefinementEdge     `json:"refines,omitempty"`
	CodePins        []core.CodePinRef         `json:"codePins,omitempty"`
	Anchor          bool                      `json:"anchor,omitempty"`
	KeyRing         *lattice.KeyRing          `json:"keyRing,omitempty"`
	PolicyPrincipal *policy.Principal         `json:"policyPrincipal,omitempty"`
	ContextAttrs    map[string]string         `json:"contextAttrs,omitempty"`
}

// CommitPolicyInput submits a Merkle-committed PolicyDAG ruleset (or canonical iLang ::BOUNDARY / ::POLICY source).
// When Merge is true, Rules are merged into the active PolicyDAG (starting from DefaultPolicyDAGRules
// if none is loaded) and any matching RemoveRules are pruned before level-isolation and conflict checks.
type CommitPolicyInput struct {
	Name        string   `json:"name,omitempty"`
	Rules       []string `json:"rules,omitempty"`
	ILangSource string   `json:"ilangSource,omitempty"`
	Merge       bool     `json:"merge,omitempty"`
	RemoveRules []string `json:"removeRules,omitempty"`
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
	Shard          string                  `json:"shard"`
	Seq            int64                   `json:"seq"`
	Path           string                  `json:"path,omitempty"`
	AORGKind       core.AORGKind           `json:"aorgKind,omitempty"`
	Tier           int                     `json:"tier"`
	Domain         string                  `json:"domain"`
	Epoch          uint64                  `json:"epoch"`
	Atoms          []string                 `json:"atoms,omitempty"`
	Rules          []string                 `json:"rules,omitempty"`
	ExplainedRules []render.RuleExplanation `json:"explainedRules,omitempty"`
	HDP            string                  `json:"hdp"`
	Leaf           string                  `json:"leaf"`
	CommitHash     string                  `json:"commitHash,omitempty"`
	TransitionHash string                  `json:"transitionHash,omitempty"`
	DeltaPatchHash string                  `json:"deltaPatchHash,omitempty"`
	StateQ         string                  `json:"stateQ,omitempty"`
	ABoxRoot       string                  `json:"aboxRoot"`
	RulesRoot      string                  `json:"rulesRoot"`
	AnchorTxID           string                  `json:"anchorTxid,omitempty"`
	ILangSourceSHA256    string                  `json:"ilangSourceSha256,omitempty"`
	ILangCompilerVersion string                  `json:"ilangCompilerVersion,omitempty"`
	ILangCompiledMGSHA   string                  `json:"ilangCompiledMgSha256,omitempty"`
	PolicyRoot           string                  `json:"policyRoot,omitempty"`
	AuthzReceipt         *policy.DecisionReceipt `json:"authzReceipt,omitempty"`
}

func (s *Service) authorizeLawBookWrite(
	ctx context.Context,
	shard, class string,
	tier int,
	kr *lattice.KeyRing,
	explicitPrinc *policy.Principal,
	ctxAttrs map[string]string,
) (policy.Principal, *policy.DecisionReceipt, error) {
	var princ policy.Principal
	switch {
	case explicitPrinc != nil:
		princ = *explicitPrinc
	case kr != nil:
		princ = principalFromKeyRing(kr, shard)
	default:
		princ = ownerPrincipal()
	}
	res := policy.Resource{
		Type:  "Fragment",
		ID:    shard,
		Level: int64(tier),
		Shard: shard,
		Class: class,
	}
	dag := s.PolicyDAG()
	allowed := true
	if dag != nil && dag.HasActionRule("write") {
		var err error
		_, allowed, err = dag.EvaluateAndProveWithContext(princ, "write", res, ctxAttrs)
		if err != nil {
			return princ, nil, err
		}
	}
	dr := s.mintSignedAuthzDecisionReceipt(ctx, princ, "write", res, allowed)
	if !allowed {
		s.logAccessEvent(ctx, "lawbook_write", shard, 0, princ, false)
		return princ, dr, fmt.Errorf("memory: PolicyDAG denied write on %s (tier=%d, principal=%s)", shard, tier, princ.ID)
	}
	return princ, dr, nil
}

func (s *Service) mintSignedAuthzDecisionReceipt(
	ctx context.Context,
	principal policy.Principal,
	action string,
	resource policy.Resource,
	allow bool,
) *policy.DecisionReceipt {
	var pc *policy.PolicyCommitment
	if c := s.PolicyCommit(); c != nil {
		pc = c
	} else if dag := s.PolicyDAG(); dag != nil {
		pc = &policy.PolicyCommitment{Name: "active", Hash: dag.RootHex()}
	}
	dr := policy.MakeReceipt(principal, action, resource, pc, allow)
	if s.port != nil && s.port.WalletInterface() != nil {
		if err := s.runOptionalClientWalletSig(ctx, "authz decision", func(callCtx context.Context) error {
			return policy.SignDecisionReceipt(callCtx, s.port.WalletInterface(), chain.Originator, &dr)
		}); err != nil {
			return nil
		}
		return &dr
	}
	return nil
}

// AssertFact validates strict ground atoms / typed CanonicalAssertions, enforces L0 prohibition
// lattice monotonicity, runs a transactional active-ABox consistency + schema check inside the
// shard write lock (zero TOCTOU), seals under SchemeV4GGM, and commits atomically to SQLite + Git.
func (s *Service) AssertFact(ctx context.Context, in AssertFactInput) (*LawBookCommitResult, error) {
	shard, dom, err := normalizeLawBookTarget(in.Shard, in.Domain, in.Tier)
	if err != nil {
		return nil, err
	}
	princ, authzRcpt, err := s.authorizeLawBookWrite(ctx, shard, ClassLawBookFact, in.Tier, in.KeyRing, in.PolicyPrincipal, in.ContextAttrs)
	if err != nil {
		return nil, err
	}
	ilangSHA := ""
	ilangCompVer := ""
	ilangMGSHA := ""
	if strings.TrimSpace(in.ILangSource) != "" {
		unit, cErr := s.CompileILangForShard(shard, in.ILangSource, in.Tier)
		if cErr != nil {
			return nil, fmt.Errorf("memory: compile iLang facts: %w (hint: for domain facts use atoms[] with ground Mangle atoms, e.g. [\"allergy(\\\"maya\\\", \\\"penicillin\\\")\"])", cErr)
		}
		ilangSHA = unit.SourceSHA256
		ilangCompVer = unit.CompilerVersion
		ilangMGSHA = unit.CompiledMGSHA256
		s.recordShardILangBinding(shard, in.Path, in.ILangSource, unit)
		in.Assertions = append(in.Assertions, unit.Assertions...)
		in.Atoms = append(in.Atoms, unit.GroundAtomsTiered...)
		if len(unit.GroundAtomsL0) > 0 {
			if in.Tier == 0 {
				in.Atoms = append(in.Atoms, unit.GroundAtomsL0...)
			} else if len(in.Atoms) == 0 && len(in.Assertions) == 0 {
				in.Tier = 0
				in.Atoms = append(in.Atoms, unit.GroundAtomsL0...)
			} else {
				if _, l0Err := s.AssertFact(ctx, AssertFactInput{
					Shard:           shard,
					Domain:          dom,
					Tier:            0,
					Atoms:           unit.GroundAtomsL0,
					KeyRing:         in.KeyRing,
					PolicyPrincipal: in.PolicyPrincipal,
					ContextAttrs:    in.ContextAttrs,
				}); l0Err != nil {
					return nil, l0Err
				}
			}
		}
		if len(unit.PolicyDAGRules) > 0 {
			if _, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Name: "default", Merge: true, Rules: unit.PolicyDAGRules}); pErr != nil {
				return nil, pErr
			}
		}
		if len(unit.LawBookRulesL0) > 0 {
			if _, rErr := s.CommitRules(ctx, CommitRulesInput{Shard: shard, Domain: dom, Tier: 0, Rules: unit.LawBookRulesL0}); rErr != nil {
				return nil, rErr
			}
		}
		if len(unit.LawBookRulesTier) > 0 {
			if _, rErr := s.CommitRules(ctx, CommitRulesInput{Shard: shard, Domain: dom, Tier: in.Tier, Rules: unit.LawBookRulesTier}); rErr != nil {
				return nil, rErr
			}
		}
	}
	atoms, assertions, err := validateLawBookFactInputs(in.Atoms, in.Assertions)
	if err != nil {
		return nil, err
	}
	if err := reasoning.ValidateLatticeMonotonicity(in.Tier, atoms, nil); err != nil {
		return nil, fmt.Errorf("memory: lattice monotonicity violation: %w", err)
	}

	payload := LawBookFactPayload{
		Atoms:                atoms,
		Assertions:           assertions,
		Annotation:           strings.TrimSpace(in.Annotation),
		ILangSource:          strings.TrimSpace(in.ILangSource),
		ILangSourceSHA256:    ilangSHA,
		ILangCompilerVersion: ilangCompVer,
		ILangCompiledMGSHA:   ilangMGSHA,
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

	targetPath := strings.TrimSpace(in.Path)
	if targetPath == "" {
		targetPath = fmt.Sprintf("facts/tier_%d_%s.json", in.Tier, core.ToHex(core.SHA256(payloadBytes))[:12])
	}
	remIn := RememberInput{
		Shard:         shard,
		Path:          targetPath,
		MediaType:     "application/json",
		Text:          string(payloadBytes),
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookFact,
		Domain:        dom,
		UseGGM:        true,
		Claims:        claimSpecs,
		Refines:       in.Refines,
		CodePins:      in.CodePins,
		CommitMessage: fmt.Sprintf("lawbook: assert %d ground atom(s) at L%d", len(atoms), in.Tier),
	}

	res, state, err := s.commitLawBookUnderLock(ctx, shard, in.Tier, atoms, nil, remIn)
	if err != nil {
		return nil, err
	}
	s.InvalidateCompiledShardCache(shard)
	anchorTxID := ""
	if in.Anchor {
		if batch, aErr := s.AnchorShard(ctx, shard); aErr == nil && batch != nil {
			anchorTxID = batch.TxID
		}
	}
	s.logAccessEvent(ctx, "assert_fact", shard, res.Seq, princ, true)
	return &LawBookCommitResult{
		Shard:          shard,
		Seq:            res.Seq,
		Path:           res.Path,
		AORGKind:       res.AORGKind,
		Tier:           in.Tier,
		Domain:         dom,
		Epoch:          res.LatticeEpoch,
		Atoms:             atoms,
		HDP:               res.HDP,
		Leaf:              res.Leaf,
		CommitHash:        res.CommitHash,
		TransitionHash:    res.TransitionHash,
		DeltaPatchHash:    res.DeltaPatchHash,
		StateQ:            res.StateQ,
		ABoxRoot:          state.ABoxRoot,
		RulesRoot:            state.RulesRoot,
		AnchorTxID:           anchorTxID,
		ILangSourceSHA256:    ilangSHA,
		ILangCompilerVersion: ilangCompVer,
		ILangCompiledMGSHA:   ilangMGSHA,
		AuthzReceipt:         authzRcpt,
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
	princ, authzRcpt, err := s.authorizeLawBookWrite(ctx, shard, ClassLawBookRule, in.Tier, in.KeyRing, in.PolicyPrincipal, in.ContextAttrs)
	if err != nil {
		return nil, err
	}
	rawRules := append([]string(nil), in.Rules...)
	for _, ax := range in.Axioms {
		compiled, aErr := reasoning.CompileAxiom(ax)
		if aErr != nil {
			return nil, fmt.Errorf("memory: compile DL-Lite ontology axiom: %w", aErr)
		}
		rawRules = append(rawRules, compiled...)
	}
	ilangSHA := ""
	ilangCompVer := ""
	ilangMGSHA := ""
	polRoot := ""
	if strings.TrimSpace(in.ILangSource) != "" {
		unit, cErr := s.CompileILangForShard(shard, in.ILangSource, in.Tier)
		if cErr != nil {
			return nil, fmt.Errorf("memory: compile iLang rules: %w (hint: for general domain rules use rules[] with Mangle Horn clauses, e.g. \"allow(P, D) :- req(P, D), :le(D, 500).\")", cErr)
		}
		ilangSHA = unit.SourceSHA256
		ilangCompVer = unit.CompilerVersion
		ilangMGSHA = unit.CompiledMGSHA256
		s.recordShardILangBinding(shard, in.Path, in.ILangSource, unit)
		if len(unit.PolicyDAGRules) > 0 {
			dag, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Name: "default", Merge: true, Rules: unit.PolicyDAGRules})
			if pErr != nil {
				return nil, pErr
			}
			if dag != nil {
				polRoot = dag.RootHex()
			}
		}
		if len(unit.Assertions) > 0 || len(unit.GroundAtomsTiered) > 0 || len(unit.GroundAtomsL0) > 0 {
			if _, fErr := s.AssertFact(ctx, AssertFactInput{
				Shard:           shard,
				Domain:          dom,
				Tier:            in.Tier,
				Assertions:      unit.Assertions,
				Atoms:           append(append([]string(nil), unit.GroundAtomsTiered...), unit.GroundAtomsL0...),
				KeyRing:         in.KeyRing,
				PolicyPrincipal: in.PolicyPrincipal,
				ContextAttrs:    in.ContextAttrs,
			}); fErr != nil {
				return nil, fErr
			}
		}
		if len(unit.LawBookRulesL0) > 0 {
			if in.Tier == 0 || (len(rawRules) == 0 && len(unit.LawBookRulesTier) == 0) {
				in.Tier = 0
				rawRules = append(rawRules, unit.LawBookRulesL0...)
			} else {
				if _, l0Err := s.CommitRules(ctx, CommitRulesInput{
					Shard:           shard,
					Domain:          dom,
					Tier:            0,
					Rules:           unit.LawBookRulesL0,
					KeyRing:         in.KeyRing,
					PolicyPrincipal: in.PolicyPrincipal,
					ContextAttrs:    in.ContextAttrs,
				}); l0Err != nil {
					return nil, l0Err
				}
			}
		}
		rawRules = append(rawRules, unit.LawBookRulesTier...)

		// If the .ilang source compiled solely into PolicyDAG / fact outputs without TieredRulesDAG clauses, return cleanly.
		if len(rawRules) == 0 && (len(unit.PolicyDAGRules) > 0 || len(unit.Assertions) > 0 || len(unit.GroundAtomsTiered) > 0 || len(unit.GroundAtomsL0) > 0) {
			st, _ := s.GetLawBookState(shard)
			aboxRoot, rulesRoot := "", ""
			var ep uint64
			if st != nil {
				aboxRoot = st.ABoxRoot
				rulesRoot = st.RulesRoot
				ep = st.CurrentEpoch
			}
			return &LawBookCommitResult{
				Shard:                shard,
				Tier:                 0,
				Domain:               dom,
				Epoch:                ep,
				Rules:                unit.PolicyDAGRules,
				ABoxRoot:             aboxRoot,
				RulesRoot:            rulesRoot,
				PolicyRoot:           polRoot,
				ILangSourceSHA256:    ilangSHA,
				ILangCompilerVersion: ilangCompVer,
				ILangCompiledMGSHA:   ilangMGSHA,
				AuthzReceipt:         authzRcpt,
			}, nil
		}
	}
	normRules, err := validateLawBookRuleInputs(rawRules)
	if err != nil {
		return nil, err
	}
	if err := reasoning.ValidateLatticeMonotonicity(in.Tier, nil, normRules); err != nil {
		return nil, fmt.Errorf("memory: lattice monotonicity violation: %w", err)
	}

	body := strings.Join(normRules, "\n") + "\n"
	targetPath := strings.TrimSpace(in.Path)
	if targetPath == "" {
		targetPath = fmt.Sprintf("rules/tier_%d_%s.mg", in.Tier, core.ToHex(core.SHA256([]byte(body)))[:12])
	}
	remIn := RememberInput{
		Shard:         shard,
		Path:          targetPath,
		MediaType:     "text/x-mangle",
		Text:          body,
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookRule,
		Domain:        dom,
		UseGGM:        true,
		Refines:       in.Refines,
		CodePins:      in.CodePins,
		CommitMessage: fmt.Sprintf("lawbook: commit %d rule(s) at L%d", len(normRules), in.Tier),
	}

	res, state, err := s.commitLawBookUnderLock(ctx, shard, in.Tier, nil, normRules, remIn)
	if err != nil {
		return nil, err
	}
	s.InvalidateCompiledShardCache(shard)
	anchorTxID := ""
	if in.Anchor {
		if batch, aErr := s.AnchorShard(ctx, shard); aErr == nil && batch != nil {
			anchorTxID = batch.TxID
		}
	}
	s.logAccessEvent(ctx, "commit_rules", shard, res.Seq, princ, true)
	return &LawBookCommitResult{
		Shard:          shard,
		Seq:            res.Seq,
		Path:           res.Path,
		AORGKind:       res.AORGKind,
		Tier:           in.Tier,
		Domain:         dom,
		Epoch:          res.LatticeEpoch,
		Rules:             normRules,
		ExplainedRules:    render.ExplainMangleClauses(normRules, "en"),
		HDP:               res.HDP,
		Leaf:              res.Leaf,
		CommitHash:        res.CommitHash,
		TransitionHash:    res.TransitionHash,
		DeltaPatchHash:    res.DeltaPatchHash,
		StateQ:            res.StateQ,
		ABoxRoot:          state.ABoxRoot,
		RulesRoot:            state.RulesRoot,
		PolicyRoot:           polRoot,
		AnchorTxID:           anchorTxID,
		ILangSourceSHA256:    ilangSHA,
		ILangCompilerVersion: ilangCompVer,
		ILangCompiledMGSHA:   ilangMGSHA,
		AuthzReceipt:         authzRcpt,
	}, nil
}

func normalizePolicyRuleKey(raw string) string {
	t := strings.TrimSpace(raw)
	if t != "" && !strings.HasSuffix(t, ".") {
		t += "."
	}
	return t
}

// CommitPolicy compiles, level-isolation checks, conflict-sweeps, and commits a v2 PolicyDAG.
func (s *Service) CommitPolicy(_ context.Context, in CommitPolicyInput) (*policy.PolicyDAG, error) {
	if strings.TrimSpace(in.ILangSource) != "" {
		unit, cErr := s.CompileILangForShard("default", in.ILangSource, 0)
		if cErr != nil {
			return nil, fmt.Errorf("memory: compile iLang policy: %w (hint: for general domain rules use kind=\"rules\" and rules[] with Mangle Horn clauses, e.g. [\"allow_med(P, M, D) :- med_request(P, M, D), :le(D, 500).\"])", cErr)
		}
		in.Rules = append(in.Rules, unit.PolicyDAGRules...)
	}
	if !in.Merge && len(in.Rules) == 0 {
		return nil, errors.New("memory: policy requires at least one Mangle rule")
	}
	if in.Merge && len(in.Rules) == 0 && len(in.RemoveRules) == 0 {
		return nil, errors.New("memory: merge policy requires at least one rule to add or remove")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "default"
	}
	rules := in.Rules
	if in.Merge {
		var base []string
		if cur := s.PolicyDAG(); cur != nil && len(cur.Rules()) > 0 {
			base = cur.Rules()
		} else {
			base = append([]string(nil), policy.DefaultPolicyDAGRules...)
		}
		removeSet := make(map[string]bool, len(in.RemoveRules))
		for _, rr := range in.RemoveRules {
			if k := normalizePolicyRuleKey(rr); k != "" {
				removeSet[k] = true
			}
		}
		merged := make([]string, 0, len(base)+len(in.Rules))
		for _, r := range base {
			if removeSet[normalizePolicyRuleKey(r)] {
				continue
			}
			merged = append(merged, r)
		}
		merged = append(merged, in.Rules...)
		rules = merged
	}
	dag, _, err := s.setPolicyDAGNamed(name, rules)
	if err == nil {
		s.InvalidateOwnerKeyRingCache("")
		if s.bus != nil {
			s.bus.Publish("policy:"+name, "policy_committed", map[string]any{
				"name": name,
				"root": dag.RootHex(),
			})
		}
	}
	return dag, err
}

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

	aboxIdx, err := core.BuildShardABoxIndex(entriesByTier)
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
	state := &LawBookStateSummary{
		Shard:        sh,
		ABoxRoot:     aboxIdx.TopRootHex(),
		RulesRoot:    rulesDAG.RootHex(),
		PolicyRoot:   polRoot,
		FactCount:    factCount,
		RuleCount:    ruleCount,
		CurrentEpoch: s.lattice.CurrentEpoch(sh),
	}
	_ = s.db.SetJSON("lawbook_state:"+sh, state)
	s.InvalidateCompiledShardCache(sh)
	s.InvalidateOwnerKeyRingCache(sh)
	return state, nil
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
	uf, err := unlockLawBookFactsWithSignerGate(factRecs, kr, manifests, s.IsKeyValidAt)
	if err != nil {
		return nil, nil, err
	}
	rulesByTier, _, _, err := unlockLawBookRulesWithSignerGate(ruleRecs, kr, manifests, s.IsKeyValidAt)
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
		ILangBindings:     s.loadShardILangBindings(sh),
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
		// Collapse multi-line Decl/Clause formatting to a single canonical line so .zip & storage line-splitters stay lossless.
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
	// Verify stratification right away before taking shard lock.
	if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{0: norm}); err != nil {
		return nil, fmt.Errorf("memory: rule stratification failed: %w%s", err, mangleSyntaxHint(strings.Join(norm, " ")))
	}
	return norm, nil
}

func mangleSyntaxHint(src string) string {
	var hints []string
	if strings.Contains(src, "<=") || strings.Contains(src, ">=") || strings.Contains(src, " < ") || strings.Contains(src, " > ") {
		hints = append(hints, "use prefix comparisons :le(A, B), :ge(A, B), :lt(A, B), :gt(A, B) instead of infix <= >= < >")
	}
	if strings.Contains(src, " not ") || strings.HasPrefix(strings.TrimSpace(src), "not ") {
		hints = append(hints, "use !pred(...) instead of 'not pred(...)'")
	}
	if len(hints) == 0 {
		return ` (Mangle example: allow_med(P, M, D) :- med_request(P, M, D), :le(D, 500), !allergy(P, "penicillin").)`
	}
	return " (Mangle hint: " + strings.Join(hints, "; ") + ")"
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
		cls := strings.ToLower(strings.TrimSpace(r.Class))
		if cls == "capsule-merge" || cls == "merge" {
			continue
		}
		plain, ok := s.openFragmentPlaintext(ctx, r, openOpts)
		if !ok {
			continue
		}
		if strings.EqualFold(cls, ClassLawBookRule) {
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
	// Always force remIn.AutoAnchor = false here (explicit in.Anchor runs after releasing lockShard),
	// while passing skipAnchor=false to finalizeRememberOutcome so the 20s debounced auto-anchor flusher
	// receives onRemember(shard) immediately.
	remIn.AutoAnchor = false
	prep, err := s.prepareRememberItem(ctx, remIn)
	if err != nil {
		return nil, nil, err
	}
	var txOut rememberTxOutcome
	if err := s.db.RunRepoTx(func(rtx *store.RepoTx) error {
		var txErr error
		txOut, txErr = s.persistRememberTx(ctx, rtx, prep)
		return txErr
	}); err != nil {
		return nil, nil, err
	}
	res, err := s.finalizeRememberOutcome(ctx, prep, txOut, false, false)
	if err != nil {
		return nil, nil, err
	}

	// 4. Update canonical ABoxRoot & RulesRoot commitment summary using the real committed HDP.
	for _, a := range newAtoms {
		entriesByTier[tier] = append(entriesByTier[tier], buildABoxEntryForAtom(tier, a, res.HDP))
	}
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
