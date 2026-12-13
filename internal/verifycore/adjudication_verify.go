package verifycore

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

// UnprovableAttestationHonestyNote explicitly discloses that a partial UNPROVABLE receipt
// is an operator-signed non-derivation attestation rather than an independently replayable proof
// unless paired with a full signed `.zip` Law Book snapshot.
const UnprovableAttestationHonestyNote = "Signed operator non-derivation attestation (requires full Law Book .zip snapshot for independent replay)."

func verifyAuditAdjudicationAndRenderOffline(bundle *AuditBundle, out *AuditBundleVerification) error {
	if bundle == nil {
		return nil
	}
	if bundle.Adjudication != nil {
		if err := verifyAuditAdjudicationTransition(bundle, out); err != nil {
			return err
		}
	}
	if bundle.CompiledOutput != nil {
		if err := render.VerifyCompiledOutput(*bundle.CompiledOutput, bundle.ProvenAssertions, nil); err != nil {
			return fmt.Errorf("AuditBundle CompiledOutput verification failed: %w", err)
		}
		out.CompiledOutputVerified = true
	}
	return nil
}

func verifyAuditAdjudicationTransition(bundle *AuditBundle, out *AuditBundleVerification) error {
	adj := bundle.Adjudication
	if err := core.VerifyAdjudicationTransition(*adj, bundle.Receipt.IssuerPub); err != nil {
		return fmt.Errorf("AuditBundle AdjudicationTransition invalid: %w", err)
	}
	if bundle.ABoxRoot != "" && !strings.EqualFold(adj.ABoxRoot, bundle.ABoxRoot) {
		return errors.New("AuditBundle AdjudicationTransition.ABoxRoot mismatches bundle ABoxRoot")
	}
	if bundle.RulesRoot != "" && !strings.EqualFold(adj.RulesRoot, bundle.RulesRoot) {
		return errors.New("AuditBundle AdjudicationTransition.RulesRoot mismatches bundle RulesRoot")
	}
	if bundle.PolicyDAGRoot != "" && !strings.EqualFold(adj.PolicyRoot, bundle.PolicyDAGRoot) {
		return errors.New("AuditBundle AdjudicationTransition.PolicyRoot mismatches bundle PolicyDAGRoot")
	}
	if len(bundle.Receipt.Derivations) > 0 && adj.Verdict != core.VerdictUnprovable {
		wantDigest, err := reasoning.ComputeDerivationDigest(&bundle.Receipt.Derivations[0])
		if err != nil {
			return fmt.Errorf("AuditBundle compute derivation digest: %w", err)
		}
		if !strings.EqualFold(wantDigest, adj.DerivationDigest) {
			return fmt.Errorf("AuditBundle AdjudicationTransition.DerivationDigest mismatch (%s != %s)", adj.DerivationDigest, wantDigest)
		}
	}
	if len(bundle.AdjudicationChain) > 0 {
		headQ, err := core.VerifyAdjudicationChain(bundle.AdjudicationChain, bundle.Receipt.IssuerPub)
		if err != nil {
			return fmt.Errorf("AuditBundle AdjudicationChain invalid: %w", err)
		}
		if !strings.EqualFold(headQ, adj.PostStateRoot) {
			return errors.New("AuditBundle AdjudicationChain tip mismatches AdjudicationTransition.PostStateRoot")
		}
	}
	out.AdjudicationVerdict = string(adj.Verdict)
	out.AdjudicationVerified = true
	if bundle.AttestationOnly || adj.Verdict == core.VerdictUnprovable {
		out.AttestationOnly = true
		if strings.TrimSpace(bundle.HonestyNote) != "" {
			out.HonestyNote = bundle.HonestyNote
		} else {
			out.HonestyNote = UnprovableAttestationHonestyNote
		}
	}
	return nil
}

func collectVerifiedTierRules(bundle *AuditBundle) (map[string]bool, []reasoning.CommittedRule) {
	hashes := make(map[string]bool)
	var committed []reasoning.CommittedRule
	if bundle == nil {
		return hashes, nil
	}
	for _, tp := range bundle.TierRulesProofs {
		for _, r := range tp.Rules {
			rh := reasoning.ComputeRuleHash(r)
			hashes[rh] = true
			committed = append(committed, reasoning.CommittedRule{
				RuleText: r,
				RuleHash: rh,
				Level:    tp.Commitment.Tier,
			})
		}
	}
	return hashes, committed
}

func collectVerifiedPartitionFacts(bundle *AuditBundle) []string {
	if bundle == nil {
		return nil
	}
	var out []string
	for _, pp := range bundle.PredicatePartitionProofs {
		for _, e := range pp.Entries {
			if a, ok := reasoning.ParseGroundFact(e.Atom); ok {
				out = append(out, a.String())
			}
		}
	}
	return out
}

func extractAtomsFromJSONLine(line string) []string {
	var env struct {
		Atoms      []string                  `json:"atoms"`
		Assertions []core.CanonicalAssertion `json:"assertions"`
		Assertion  *core.CanonicalAssertion  `json:"assertion"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return nil
	}
	var out []string
	for _, a := range env.Atoms {
		if parsed, ok := reasoning.ParseGroundFact(a); ok {
			out = append(out, parsed.String())
		}
	}
	for _, ca := range env.Assertions {
		for _, a := range ca.ToMangleAtoms() {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	if env.Assertion != nil {
		for _, a := range env.Assertion.ToMangleAtoms() {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	return out
}

func extractAtomsFromVerifiedFactText(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	var out []string
	// Handle pure multi-line JSON payloads first.
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if parsed := extractAtomsFromJSONLine(trimmed); len(parsed) > 0 {
			return parsed
		}
	}
	for line := range strings.SplitSeq(trimmed, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "{") {
			if parsed := extractAtomsFromJSONLine(s); len(parsed) > 0 {
				out = append(out, parsed...)
				continue
			}
		}
		if a, okA := reasoning.ParseGroundFact(s); okA {
			out = append(out, a.String())
		} else if tr, okT := reasoning.ParseNTripleLine(s); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				out = append(out, atoms...)
			}
		}
	}
	return out
}

// verifyAdjudicationNegationCoverage guarantees that whenever an Adjudication AuditBundle's
// derivation tree relies on any negated premise (!p(...) or !has_newer_revision(...)), the bundle
// MUST supply cryptographic per-tier ABox proofs (non-membership, no-newer-epoch, or complete
// predicate-partition proofs) bound to ABoxRoot so omitted EDB facts can NEVER forge a PROVEN receipt.
func verifyAdjudicationNegationCoverage(bundle *AuditBundle) error {
	if bundle == nil || bundle.Adjudication == nil || len(bundle.Receipt.Derivations) == 0 {
		return nil
	}
	var negAtoms []string
	for i := range bundle.Receipt.Derivations {
		collectNegatedAtomsFromStep(&bundle.Receipt.Derivations[i], &negAtoms)
	}
	if len(negAtoms) == 0 {
		return nil
	}
	if bundle.ABoxRoot == "" {
		return errors.New("AuditBundle derivation uses negation without ABoxRoot cryptographic non-membership commitment")
	}
	hasEpochProof := len(bundle.ABoxNoNewerEpochProofs) > 0
	hasNonMem := len(bundle.ABoxNonMembershipProofs) > 0
	hasPartition := len(bundle.PredicatePartitionProofs) > 0
	for _, neg := range negAtoms {
		atom, ok := reasoning.ParseGroundFact(neg)
		if !ok {
			continue
		}
		if atom.Predicate.Symbol == "has_newer_revision" {
			if !hasEpochProof && !hasPartition {
				return fmt.Errorf("AuditBundle missing ABoxNoNewerEpochProof for negated premise !%s", neg)
			}
			continue
		}
		if !hasNonMem && !hasPartition {
			return fmt.Errorf("AuditBundle missing ABoxNonMembershipProof or PredicatePartitionProof for negated premise !%s", neg)
		}
	}
	return nil
}

func collectNegatedAtomsFromStep(step *reasoning.DerivationStep, out *[]string) {
	if step == nil {
		return
	}
	for i := range step.Premises {
		p := &step.Premises[i]
		if p.Negated {
			*out = append(*out, p.Atom)
		}
		if p.Step != nil {
			collectNegatedAtomsFromStep(p.Step, out)
		}
	}
}
