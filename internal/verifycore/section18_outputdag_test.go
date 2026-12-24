package verifycore

import (
	"encoding/hex"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

func TestVerifyAuditOutputDAGEnforcesCitationHDPAndPinnedSignerSection18(t *testing.T) {
	issuerPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	issuerPubHex := hex.EncodeToString(issuerPriv.PubKey().Compressed())
	roguePriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	roguePubHex := hex.EncodeToString(roguePriv.PubKey().Compressed())

	goodHDP := strings.Repeat("a", 64)
	step := &reasoning.DerivationStep{
		DerivedAtom: `allow("alice")`,
		RuleHash:    reasoning.ComputeRuleHash(`allow(X) :- member(X).`),
		RuleText:    `allow(X) :- member(X).`,
		Bindings:    map[string]string{"X": `"alice"`},
		Premises: []reasoning.DerivationNode{{
			Atom:    `member("alice")`,
			FactRef: &reasoning.FragmentRef{Shard: "auth", Seq: 1},
			FactHDP: goodHDP,
		}},
	}
	dig, err := reasoning.ComputeDerivationDigest(step)
	if err != nil {
		t.Fatal(err)
	}
	dag, err := render.BuildOutputDAG(step, dig)
	if err != nil {
		t.Fatal(err)
	}
	const tsMS int64 = 1_766_600_000_000
	dag.TimestampMS = tsMS
	lifted, _ := render.GroundAtomToAssertion(`allow("alice")`, "auth")
	comp := render.CompilePresentation([]protocol.CanonicalAssertion{lifted}, nil, nil, 0)
	comp.OutputDAG = dag
	comp.OutputDigest = render.ComputeCompiledOutputDigest(comp)
	signFn := func(k *ec.PrivateKey) func([]byte) ([]byte, error) {
		return func(d32 []byte) ([]byte, error) {
			sig, sErr := k.Sign(d32)
			if sErr != nil {
				return nil, sErr
			}
			return sig.Serialize(), nil
		}
	}
	if err := render.SignOutputDAG(dag, comp.OutputDigest, tsMS, issuerPubHex, signFn(issuerPriv)); err != nil {
		t.Fatal(err)
	}

	bundle := &AuditBundle{
		Receipt: reasoning.Receipt{
			IssuerPub:   issuerPubHex,
			Derivations: []reasoning.DerivationStep{*step},
		},
		Citations: map[string]AuditFragmentEvidence{
			"auth#1": {Shard: "auth", Seq: 1, HDP: goodHDP},
		},
		CompiledOutput: &comp,
	}
	if err := verifyAuditBundleOutputDAG(bundle, &bundle.Receipt); err != nil {
		t.Fatalf("expected valid OutputDAG + citation HDP + pinned issuer to pass, got %v", err)
	}

	// 1. Citation HDP mismatch MUST fail closed (§18.2).
	badHDPBundle := *bundle
	badHDPBundle.Citations = map[string]AuditFragmentEvidence{
		"auth#1": {Shard: "auth", Seq: 1, HDP: strings.Repeat("b", 64)},
	}
	if err := verifyAuditBundleOutputDAG(&badHDPBundle, &badHDPBundle.Receipt); err == nil {
		t.Fatal("SECURITY FAILURE: OutputDAG accepted edb_fact commitmentHex mismatching verified citation HDP (§18.2)")
	}

	// 2. Missing citation entry MUST fail closed (§18.2).
	missingCitBundle := *bundle
	missingCitBundle.Citations = map[string]AuditFragmentEvidence{}
	if err := verifyAuditBundleOutputDAG(&missingCitBundle, &missingCitBundle.Receipt); err == nil {
		t.Fatal("SECURITY FAILURE: OutputDAG accepted edb_fact referencing missing citation (§18.2)")
	}

	// 3. Rogue signer on OutputDAG != Receipt.IssuerPub MUST fail closed (§18.5).
	rogueDAG := *dag
	if err := render.SignOutputDAG(&rogueDAG, comp.OutputDigest, tsMS, roguePubHex, signFn(roguePriv)); err != nil {
		t.Fatal(err)
	}
	rogueComp := comp
	rogueComp.OutputDAG = &rogueDAG
	rogueBundle := *bundle
	rogueBundle.CompiledOutput = &rogueComp
	if err := verifyAuditBundleOutputDAG(&rogueBundle, &rogueBundle.Receipt); err == nil {
		t.Fatal("SECURITY FAILURE: verifyAuditBundleOutputDAG accepted OutputDAG signed by rogue key (§18.5)")
	}
}

func TestVerifyPremiseAncestryAcyclicRejectsDraftCycleSection18(t *testing.T) {
	prov1, err := core.SerializeProvenanceChecked(core.Provenance{
		Refines: []core.RefinementEdge{{
			TargetShard: "notes",
			TargetSeq:   2,
			Kind:        core.RefinementDerivedFrom,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prov2, err := core.SerializeProvenanceChecked(core.Provenance{
		Refines: []core.RefinementEdge{{
			TargetShard: "notes",
			TargetSeq:   1,
			Kind:        core.RefinementDerivedFrom,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cyclic := map[string]AuditFragmentEvidence{
		"notes#1": {Shard: "notes", Seq: 1, Provenance: prov1, UnanchoredDraft: true},
		"notes#2": {Shard: "notes", Seq: 2, Provenance: prov2, UnanchoredDraft: true},
	}
	if err := verifyPremiseAncestryAcyclic(cyclic); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("SECURITY FAILURE: expected draft premise ancestry cycle to fail (§18.3), got %v", err)
	}

	// Acyclic chain 2 -> 1 MUST pass.
	provRoot, _ := core.SerializeProvenanceChecked(core.Provenance{})
	acyclic := map[string]AuditFragmentEvidence{
		"notes#1": {Shard: "notes", Seq: 1, Provenance: provRoot, UnanchoredDraft: true},
		"notes#2": {Shard: "notes", Seq: 2, Provenance: prov2, UnanchoredDraft: true},
	}
	if err := verifyPremiseAncestryAcyclic(acyclic); err != nil {
		t.Fatalf("expected acyclic draft premise chain to pass, got %v", err)
	}
}
