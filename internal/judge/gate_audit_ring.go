package judge

import (
	"context"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/judge/auditring"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

type fastReadOnlyGateSpec struct {
	in             AdjudicateInput
	shard          string
	normQuery      string
	issuerPubHex   string
	polRoot        string
	derivDigest    string
	atAnchor       int64
	derivedTier    int
	verdict        protocol.AdjudicationVerdict
	finalStep      *reasoning.DerivationStep
	evalRes        *KeylessEvalResult
	kr             *lattice.KeyRing
	polPrinc       policy.Principal
	clk            adjConsensusClock
	ilangVerdict   *ilangcore.FV5Verdict
	ilangForged    bool
	ilangEscalated bool
	opApprovedOnce bool
	approvalReq    bool
	usesEnv        bool
}

func (s *Service) tryFinalizeFastReadOnlyGate(ctx context.Context, g fastReadOnlyGateSpec) (*AdjudicateResult, bool, error) {
	if !g.in.ReadOnlyFastGate || g.verdict == protocol.VerdictDenied || g.ilangEscalated ||
		g.opApprovedOnce || g.approvalReq || g.in.Anchor || g.in.ExportBundle == nil || *g.in.ExportBundle {
		return nil, false, nil
	}
	redactDeriv := g.in.MaxDisclosedTier != nil && g.derivedTier > *g.in.MaxDisclosedTier && g.finalStep != nil
	rcpt, rcptToken, err := s.buildSignedAdjudicationReceipt(ctx, adjReceiptSpec{
		queryAtom: g.normQuery, verdict: g.verdict, step: g.finalStep, redactDeriv: redactDeriv,
		rulesRoot: g.evalRes.RulesDAG.RootHex(), polRoot: g.polRoot, issuerPubHex: g.issuerPubHex,
		delegations: g.in.Delegations, zeroRetention: true,
	})
	if err != nil {
		return nil, true, err
	}
	var chainKey string
	var chainObs any
	if s.chainRuntime != nil {
		if k, list := s.chainRuntime.RecordGateObservationWithOutcome(g.in.ContextAttrs, g.clk.timeMS/1000, false); k != "" && len(list) > 0 {
			chainKey, chainObs = k, list
		}
	}
	if s.gateAudit != nil {
		s.gateAudit.Enqueue(auditring.Event{Shard: g.shard, Principal: g.polPrinc, Allowed: true, ChainAgentKey: chainKey, ChainObs: chainObs})
	} else {
		if chainKey != "" && chainObs != nil && s.db != nil {
			_ = s.appendKeyedStateFrag(ctx, AccessLogShard, kindGateChainObs, chainKey, chainObs)
		}
		s.logAccessEvent(ctx, "adjudicate_fast_gate", g.shard, 0, g.polPrinc, true)
	}
	var visibleStep *reasoning.DerivationStep
	if !redactDeriv {
		visibleStep = g.finalStep
	}
	honesty := ""
	if g.verdict == protocol.VerdictUnprovable {
		honesty = verifycore.UnprovableAttestationHonestyNote
	}
	verifyURL := ""
	if rcptToken != "" {
		verifyURL = FormatVerifyURL(DefaultUniversalVerifyBaseURL, rcptToken)
	}
	truth := reasoning.TruthNote
	if g.usesEnv {
		truth += gatectx.NodeClockTruthNoteSuffix
	}
	return &AdjudicateResult{
		Verdict: g.verdict, QueryAtom: g.normQuery, Shard: g.shard, AtAnchor: g.atAnchor,
		DerivedTier: g.derivedTier, Proof: visibleStep, DerivationDigest: g.derivDigest,
		ABoxRoot: g.evalRes.ABoxIndex.TopRootHex(), RulesRoot: g.evalRes.RulesDAG.RootHex(),
		PolicyRoot: g.polRoot, ClearanceRoot: g.kr.ClearanceRoot, ReceiptToken: rcptToken,
		VerifyURL: verifyURL, ReceiptVerifiedLocal: rcptToken != "", AnchorStatus: "amber",
		Finality: "local_signed", Receipt: rcpt, AttestationOnly: g.verdict == protocol.VerdictUnprovable,
		HonestyNote: honesty, TruthNote: truth, ILangVerdict: g.ilangVerdict, ILangForged: g.ilangForged,
	}, true, nil
}
