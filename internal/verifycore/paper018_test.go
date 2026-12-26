package verifycore

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestOfflineUnspentHonestyAndMaxAgeWindowAndChainEquivocation(t *testing.T) {
	out := &AuditBundleVerification{
		OK:              true,
		Finality:        "block_settled",
		CitationsMined:  1,
		AnchoredMaxHeight: 900000,
	}
	applyAuditBundleFinalityHonesty(out)
	if out.OutpointUnspentChecked || !strings.Contains(out.UnspentCheckNote, "UNCHECKED_UTXO_SPENT_OFFLINE") {
		t.Fatalf("expected explicit UNCHECKED_UTXO_SPENT_OFFLINE honesty notice, got checked=%v note=%q", out.OutpointUnspentChecked, out.UnspentCheckNote)
	}

	b := &AuditBundle{ConsensusTimeMS: 1_000_000} // 1000s unix
	if err := verifyOfflineAnchorAgeWindow(b, AuditVerifyOptions{MaxOfflineAnchorAgeSec: 600, NowUnix: 2000}); err == nil {
		t.Fatal("expected stale offline anchor age (1000s > 600s) to fail closed")
	}
	if err := verifyOfflineAnchorAgeWindow(b, AuditVerifyOptions{MaxOfflineAnchorAgeSec: 1500, NowUnix: 2000}); err != nil {
		t.Fatalf("expected anchor within MaxOfflineAnchorAgeSec to pass, got %v", err)
	}

	// Zero or far-future ConsensusTimeMS MUST fail closed when MaxOfflineAnchorAgeSec > 0!
	if err := verifyOfflineAnchorAgeWindow(&AuditBundle{}, AuditVerifyOptions{MaxOfflineAnchorAgeSec: 600, NowUnix: 2000}); err == nil {
		t.Fatal("expected missing ConsensusTimeMS with MaxOfflineAnchorAgeSec > 0 to fail closed")
	}
	if err := verifyOfflineAnchorAgeWindow(&AuditBundle{ConsensusTimeMS: 3_000_000}, AuditVerifyOptions{MaxOfflineAnchorAgeSec: 600, NowUnix: 2000}); err == nil {
		t.Fatal("expected future ConsensusTimeMS beyond 300s skew to fail closed")
	}

	// AdjudicationChain internal split-view equivocation at same IssuerSeq MUST fail closed
	// BOTH on first verify (KnownIssuerHeadSeq == 0) AND on subsequent verifications (KnownIssuerHeadSeq > 0)!
	adj := &protocol.AdjudicationTransition{IssuerSeq: 2, IssuerLogRoot: strings.Repeat("b", 64)}
	chain := []protocol.AdjudicationTransition{
		{IssuerSeq: 1, IssuerLogRoot: strings.Repeat("a", 64)},
		{IssuerSeq: 2, IssuerLogRoot: strings.Repeat("c", 64)},
	}
	if err := verifyAdjudicationIssuerTransparencyWithChain(adj, chain, AuditVerifyOptions{}, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected split-view AdjudicationChain equivocation at IssuerSeq=2 to fail closed")
	}
	if err := verifyAdjudicationIssuerTransparencyWithChain(adj, chain, AuditVerifyOptions{KnownIssuerHeadSeq: 1}, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected split-view AdjudicationChain equivocation to fail closed even when KnownIssuerHeadSeq > 0")
	}
	_ = context.Background()
}
