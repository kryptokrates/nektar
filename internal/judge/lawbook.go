package judge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"

	"github.com/kryptokrates/nektar-core/protocol"
)

// LawBookFactPayload is the canonical JSON payload stored inside a GGM-encrypted Rules fact record.
// Annotation is strictly non-executable display metadata and is NEVER fed into Mangle evaluation.
type LawBookFactPayload struct {
	Atoms                []string                      `json:"atoms,omitempty"`
	Assertions           []protocol.CanonicalAssertion `json:"assertions,omitempty"`
	Annotation           string                        `json:"annotation,omitempty"`
	ILangSource          string                        `json:"ilangSource,omitempty"`
	ILangSourceSHA256    string                        `json:"ilangSourceSha256,omitempty"`
	ILangCompilerVersion string                        `json:"ilangCompilerVersion,omitempty"`
	ILangCompiledMGSHA   string                        `json:"ilangCompiledMgSha256,omitempty"`
}

// AssertFactInput submits strict ground Mangle atoms, typed CanonicalAssertions, and/or canonical iLang v5.0
// declarations (::FACT, ::STATE, ::DECIDE) into Rules.
// Raw unstructured prose is rejected deterministically; display notes belong in Annotation only.
type AssertFactInput struct {
	Shard           string                        `json:"shard"`
	Domain          string                        `json:"domain,omitempty"`
	Tier            int                           `json:"tier,omitempty"`
	Path            string                        `json:"path,omitempty"`
	Atoms           []string                      `json:"atoms,omitempty"`
	Assertions      []protocol.CanonicalAssertion `json:"assertions,omitempty"`
	ILangSource     string                        `json:"ilangSource,omitempty"`
	Annotation      string                        `json:"annotation,omitempty"`
	Refines         []core.RefinementEdge         `json:"refines,omitempty"`
	CodePins        []core.CodePinRef             `json:"codePins,omitempty"`
	Anchor          bool                          `json:"anchor,omitempty"`
	KeyRing         *lattice.KeyRing              `json:"keyRing,omitempty"`
	PolicyPrincipal *policy.Principal             `json:"policyPrincipal,omitempty"`
	ContextAttrs    map[string]string             `json:"contextAttrs,omitempty"`
}

// CommitRulesInput submits stratified Horn clauses, DL-Lite OntologyAxioms, and/or canonical iLang v5.0
// rule/boundary modules (::RULE, ::BOUNDARY, ::EXCLUDE, [VERB:...] => [...]) into tier-partitioned Rules.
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
	Name              string            `json:"name,omitempty"`
	Rules             []string          `json:"rules,omitempty"`
	ILangSource       string            `json:"ilangSource,omitempty"`
	Merge             bool              `json:"merge,omitempty"`
	RemoveRules       []string          `json:"removeRules,omitempty"`
	Jurisdiction      string            `json:"jurisdiction,omitempty"`
	DomainInheritance map[string]string `json:"domainInheritance,omitempty"`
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
	CachedSeq    int64  `json:"cachedSeq,omitempty"`
}

// LawBookCommitResult reports an atomically validated, GGM-sealed, Git-committed Rules mutation.
type LawBookCommitResult struct {
	Shard                string                   `json:"shard"`
	Seq                  int64                    `json:"seq"`
	Path                 string                   `json:"path,omitempty"`
	AORGKind             protocol.AORGKind        `json:"aorgKind,omitempty"`
	Tier                 int                      `json:"tier"`
	Domain               string                   `json:"domain"`
	Epoch                uint64                   `json:"epoch"`
	Atoms                []string                 `json:"atoms,omitempty"`
	Rules                []string                 `json:"rules,omitempty"`
	ExplainedRules       []render.RuleExplanation `json:"explainedRules,omitempty"`
	HDP                  string                   `json:"hdp"`
	Leaf                 string                   `json:"leaf"`
	CommitHash           string                   `json:"commitHash,omitempty"`
	TransitionHash       string                   `json:"transitionHash,omitempty"`
	DeltaPatchHash       string                   `json:"deltaPatchHash,omitempty"`
	StateQ               string                   `json:"stateQ,omitempty"`
	ABoxRoot             string                   `json:"aboxRoot"`
	RulesRoot            string                   `json:"rulesRoot"`
	AnchorTxID           string                   `json:"anchorTxid,omitempty"`
	ILangSourceSHA256    string                   `json:"ilangSourceSha256,omitempty"`
	ILangCompilerVersion string                   `json:"ilangCompilerVersion,omitempty"`
	ILangCompiledMGSHA   string                   `json:"ilangCompiledMgSha256,omitempty"`
	PolicyRoot           string                   `json:"policyRoot,omitempty"`
	AuthzReceipt         *policy.DecisionReceipt  `json:"authzReceipt,omitempty"`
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
		if err := policy.SignDecisionReceipt(ctx, s.port.WalletInterface(), chain.Originator, &dr); err != nil {
			return nil
		}
		return &dr
	}
	return nil
}

// AssertFact validates strict ground atoms / typed CanonicalAssertions, enforces L0 prohibition
// lattice monotonicity, runs a transactional active-ABox consistency + schema check inside the
// shard write lock (zero TOCTOU), seals under SchemeGGM, and commits atomically to SQLite + Git.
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
		s.recordShardILangBinding(shard, in.Path, in.ILangSource, unit, in.Tier)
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
			polName := "default"
			if shard != "" && shard != "default" {
				polName = "shard:" + shard
			}
			if _, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Name: polName, Merge: true, Rules: unit.PolicyDAGRules}); pErr != nil {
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
	remIn := RememberInput{
		Shard:         shard,
		Path:          targetPath,
		MediaType:     "application/json",
		Text:          string(payloadBytes),
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookFact,
		Domain:        dom,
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
		Shard:                shard,
		Seq:                  res.Seq,
		Path:                 res.Path,
		AORGKind:             res.AORGKind,
		Tier:                 in.Tier,
		Domain:               dom,
		Epoch:                res.LatticeEpoch,
		Atoms:                atoms,
		HDP:                  res.HDP,
		Leaf:                 res.Leaf,
		CommitHash:           res.CommitHash,
		TransitionHash:       res.TransitionHash,
		DeltaPatchHash:       res.DeltaPatchHash,
		StateQ:               res.StateQ,
		ABoxRoot:             state.ABoxRoot,
		RulesRoot:            state.RulesRoot,
		AnchorTxID:           anchorTxID,
		ILangSourceSHA256:    ilangSHA,
		ILangCompilerVersion: ilangCompVer,
		ILangCompiledMGSHA:   ilangMGSHA,
		AuthzReceipt:         authzRcpt,
	}, nil
}

// CommitRules parses & stratifies Horn clauses, enforces L0 prohibition lattice monotonicity,
// checks transactional active-ABox consistency inside the shard lock, seals under SchemeGGM,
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
		s.recordShardILangBinding(shard, in.Path, in.ILangSource, unit, in.Tier)
		if len(unit.PolicyDAGRules) > 0 {
			polName := "default"
			if shard != "" && shard != "default" {
				polName = "shard:" + shard
			}
			dag, pErr := s.CommitPolicy(ctx, CommitPolicyInput{Name: polName, Merge: true, Rules: unit.PolicyDAGRules})
			if pErr != nil {
				return nil, pErr
			}
			if dag != nil {
				polRoot = dag.RootHex()
			}
		}
		if len(unit.GroundAtomsL0) > 0 {
			if _, fErr := s.AssertFact(ctx, AssertFactInput{
				Shard:           shard,
				Domain:          dom,
				Tier:            0,
				Atoms:           unit.GroundAtomsL0,
				KeyRing:         in.KeyRing,
				PolicyPrincipal: in.PolicyPrincipal,
				ContextAttrs:    in.ContextAttrs,
			}); fErr != nil {
				return nil, fErr
			}
		}
		if len(unit.Assertions) > 0 || len(unit.GroundAtomsTiered) > 0 {
			if _, fErr := s.AssertFact(ctx, AssertFactInput{
				Shard:           shard,
				Domain:          dom,
				Tier:            in.Tier,
				Assertions:      unit.Assertions,
				Atoms:           unit.GroundAtomsTiered,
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
	remIn := RememberInput{
		Shard:         shard,
		Path:          targetPath,
		MediaType:     "text/x-mangle",
		Text:          body,
		Source:        "lawbook",
		Level:         in.Tier,
		Class:         ClassLawBookRule,
		Domain:        dom,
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
		Shard:                shard,
		Seq:                  res.Seq,
		Path:                 res.Path,
		AORGKind:             res.AORGKind,
		Tier:                 in.Tier,
		Domain:               dom,
		Epoch:                res.LatticeEpoch,
		Rules:                normRules,
		ExplainedRules:       render.ExplainMangleClauses(normRules, "en"),
		HDP:                  res.HDP,
		Leaf:                 res.Leaf,
		CommitHash:           res.CommitHash,
		TransitionHash:       res.TransitionHash,
		DeltaPatchHash:       res.DeltaPatchHash,
		StateQ:               res.StateQ,
		ABoxRoot:             state.ABoxRoot,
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
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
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
		seenMerged := make(map[string]bool, len(base)+len(in.Rules))
		merged := make([]string, 0, len(base)+len(in.Rules))
		for _, r := range base {
			k := normalizePolicyRuleKey(r)
			if k == "" || removeSet[k] || seenMerged[k] {
				continue
			}
			seenMerged[k] = true
			merged = append(merged, r)
		}
		for _, r := range in.Rules {
			k := normalizePolicyRuleKey(r)
			if k == "" || removeSet[k] || seenMerged[k] {
				continue
			}
			seenMerged[k] = true
			merged = append(merged, r)
		}
		rules = merged
	}
	dag, _, err := s.setPolicyDAGWithMetaLocked(name, rules, in.Jurisdiction, in.DomainInheritance)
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
