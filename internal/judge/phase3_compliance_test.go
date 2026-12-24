package judge

import (
	"bytes"
	"context"
	"encoding/hex"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestPhase3AutomatonTransitionsDecisionChainAnd80BHeaders(t *testing.T) {
	ctx := context.Background()
	svc, _ := openPhase2TestService(t)

	// 1. O-11: Wall-clock invariance of StateQ + finite control delta(FromPhase, Symbol) = ToPhase.
	qA, err := core.NextStepStateQ(
		core.Zero32Bytes(),
		core.SHA256([]byte("in")),
		core.SHA256([]byte("commit")),
		core.SHA256([]byte("tree")),
		core.SHA256([]byte("pol")),
		core.SHA256([]byte("ont")),
	)
	if err != nil {
		t.Fatalf("NextStepStateQ: %v", err)
	}
	trEarly := core.TransitionRecord{
		Shard:        "auto",
		Seq:          1,
		PrevStateQ:   core.Zero32Bytes(),
		InputDigest:  core.SHA256([]byte("in")),
		NextStateQ:   qA,
		CommitHash:   core.SHA256([]byte("commit")),
		TreeHash:     core.SHA256([]byte("tree")),
		PolicyHash:   core.SHA256([]byte("pol")),
		OntologyHash: core.SHA256([]byte("ont")),
		Timestamp:    1700000001,
		FromPhase:    string(core.AutomatonPhaseGenesis),
		Symbol:       string(core.AutomatonSymRemember),
		ToPhase:      string(core.AutomatonPhaseIngested),
	}
	priv, _ := ec.NewPrivateKey()
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())
	signTr := func(tr *core.TransitionRecord) {
		if sErr := core.SignTransitionRecord(tr, pubHex, func(dig []byte) ([]byte, error) {
			sig, err := priv.Sign(dig)
			if err != nil {
				return nil, err
			}
			return sig.Serialize(), nil
		}); sErr != nil {
			t.Fatalf("SignTransitionRecord: %v", sErr)
		}
		tr.Hash, _ = core.ComputeTransitionHash(*tr)
	}
	signTr(&trEarly)
	trLate := trEarly
	trLate.Timestamp = 1899999999
	signTr(&trLate)
	outEarly, err1 := core.VerifyTransitionChain(core.Zero32Bytes(), []core.TransitionRecord{trEarly})
	outLate, err2 := core.VerifyTransitionChain(core.Zero32Bytes(), []core.TransitionRecord{trLate})
	if err1 != nil || err2 != nil || !bytes.Equal(outEarly, outLate) {
		t.Fatalf("expected identical deterministic StateQ across timestamps: err1=%v err2=%v", err1, err2)
	}

	// 2. Live shard lifecycle: Remember -> Supersede -> Anchor -> GroundedAnswer -> ExportAuditBundle.
	r1, err := svc.Remember(ctx, RememberInput{
		Shard:      "sla",
		Text:       `ticket_opened("T-100").`,
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember r1: %v", err)
	}
	r2, err := svc.Remember(ctx, RememberInput{
		Shard:      "sla",
		Text:       `ticket_resolved("T-100").`,
		Public:     true,
		Supersedes: 0,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember r2: %v", err)
	}

	// O-13: Verify real 80-byte BlockHeaderHex (160 hex chars) on ProofBundle and tamper rejection.
	pb, vr, err := svc.Prove(ctx, "sla", r2.Seq)
	if err != nil || pb == nil || vr == nil || !vr.OK {
		t.Fatalf("Prove sla#%d: pb=%v vr=%+v err=%v", r2.Seq, pb, vr, err)
	}
	if len(pb.Anchor.BlockHeaderHex) != 160 || pb.Anchor.HeaderTimeUnix <= 0 || vr.HeaderTimeUnix != pb.Anchor.HeaderTimeUnix {
		t.Fatalf("expected verified 80-byte BlockHeaderHex + HeaderTimeUnix, got hdrLen=%d linkTime=%d vrTime=%d",
			len(pb.Anchor.BlockHeaderHex), pb.Anchor.HeaderTimeUnix, vr.HeaderTimeUnix)
	}
	tamperedPB := *pb
	// Flip one nibble in the timestamp bytes [68:72] (hex chars 136..144) of the 80-byte block header.
	hdrRunes := []byte(tamperedPB.Anchor.BlockHeaderHex)
	if hdrRunes[136] == 'a' {
		hdrRunes[136] = 'b'
	} else {
		hdrRunes[136] = 'a'
	}
	tamperedPB.Anchor.BlockHeaderHex = string(hdrRunes)
	badVR := contracts.VerifyFragmentStructural(tamperedPB)
	if badVR.OK || badVR.Reason != "HeaderMismatch" {
		t.Fatalf("expected tampered 80-byte BlockHeaderHex to fail closed with HeaderMismatch, got %+v", badVR)
	}

	// O-12: GroundedAnswer commits unified DecisionTuple into __decisions__ and binds DecisionHash into Receipt.
	ga, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  `ticket_resolved("T-100").`,
			Cites: []reasoning.FragmentRef{{Shard: "sla", Seq: r2.Seq}},
			Quotes: []reasoning.QuoteCite{{
				Quote: `ticket_resolved("T-100").`,
				Shard: "sla",
				Seq:   r2.Seq,
			}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.Ungrounded || ga.Receipt == nil {
		t.Fatalf("GroundedAnswer: err=%v ga=%+v", err, ga)
	}
	if len(ga.Receipt.DecisionHash) != 64 {
		t.Fatalf("expected 64-hex DecisionHash on Receipt, got %q", ga.Receipt.DecisionHash)
	}
	decRoot, decCount, err := svc.VerifyDecisionChain()
	if err != nil || decCount == 0 || len(decRoot) != 64 {
		t.Fatalf("VerifyDecisionChain failed: root=%s count=%d err=%v", decRoot, decCount, err)
	}

	// O-11 + O-13: ExportAuditBundle includes ShardTransitions and verifies offline; tampered transition fails closed.
	bundle, err := svc.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, ExportAuditOptions{})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts: %v", err)
	}
	if len(bundle.ShardTransitions["sla"]) < 2 {
		t.Fatalf("expected >=2 v2 transitions in bundle.ShardTransitions[sla], got %d", len(bundle.ShardTransitions["sla"]))
	}
	verOut, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !verOut.OK || verOut.TransitionsVerified < 2 {
		t.Fatalf("VerifyAuditBundle expected green with TransitionsVerified>=2, got %+v err=%v", verOut, err)
	}
	badBundle := *bundle
	badTrs := append([]core.TransitionRecord(nil), bundle.ShardTransitions["sla"]...)
	badTrs[1].FromPhase = string(core.AutomatonPhaseHalted)
	badBundle.ShardTransitions = map[string][]core.TransitionRecord{"sla": badTrs}
	badBundle.BundleHash, _ = computeAuditBundleHash(badBundle)
	badVer, _ := VerifyAuditBundle(ctx, &badBundle, AuditVerifyOptions{OfflineStructural: true})
	if badVer.OK {
		t.Fatalf("expected tampered automaton phase in AuditBundle to fail closed, got %+v", badVer)
	}
	_ = r1
}

func TestPhase3CausalClosure(t *testing.T) {
	// Strict Causal Closure: premise anchored AFTER conclusion MUST fail closed!
	if err := reasoning.ValidateCausalTimeOrder(105, 1700063000, 100, 1700060000); err == nil {
		t.Fatal("expected causal closure check to reject premise anchored strictly after conclusion")
	}
	if err := reasoning.ValidateCausalTimeOrder(100, 1700060000, 105, 1700063000); err != nil {
		t.Fatalf("expected valid causal order to pass: %v", err)
	}
}
