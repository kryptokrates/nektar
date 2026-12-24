package judge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

func openTestJudge(t *testing.T) (*judge.Service, *chain.Port) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc, port
}

func TestStockScamCrossShardTransparencyGapAndEquivocation(t *testing.T) {
	ctx := context.Background()
	svc, _ := openTestJudge(t)

	// Operator commits contradictory predictions across TWO hidden shards ("pred-up" and "pred-down")
	// plus a 3rd ZeroRetention verdict ("pred-flat").
	for _, tc := range []struct {
		shard string
		atom  string
	}{
		{"pred-up", `direction("ACME", "up")`},
		{"pred-down", `direction("ACME", "down")`},
	} {
		if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
			Shard: tc.shard,
			Tier:  0,
			Atoms: []string{tc.atom},
		}); err != nil {
			t.Fatalf("AssertFact(%s): %v", tc.shard, err)
		}
	}

	resUp, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "pred-up",
		QueryAtom: `direction("ACME", "up")`,
	})
	if err != nil || resUp.Transition.IssuerSeq != 1 {
		t.Fatalf("expected global IssuerSeq=1 on pred-up, got seq=%d err=%v", resUp.Transition.IssuerSeq, err)
	}

	resDown, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "pred-down",
		QueryAtom: `direction("ACME", "down")`,
	})
	if err != nil || resDown.Transition.IssuerSeq != 2 {
		t.Fatalf("expected global IssuerSeq=2 across distinct shard pred-down, got seq=%d err=%v", resDown.Transition.IssuerSeq, err)
	}

	resZero, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "pred-up",
		QueryAtom:     `direction("ACME", "up")`,
		ZeroRetention: true,
	})
	if err != nil || resZero.Transition.IssuerSeq != 3 {
		t.Fatalf("expected ZeroRetention verdict to advance blind global IssuerSeq=3, got seq=%d err=%v", resZero.Transition.IssuerSeq, err)
	}

	head := svc.GetIssuerTransparencyHead()
	if head.Seq != 3 || head.LogRoot != resZero.Transition.IssuerLogRoot {
		t.Fatalf("unexpected transparency head: %+v", head)
	}

	// 1. Cherry-picking ONLY resUp (IssuerSeq=1) when KnownIssuerHeadSeq=3 exposes 2 undisclosed verdicts!
	verGap, err := verifycore.VerifyAuditBundle(ctx, resUp.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:  true,
		AllowUnanchored:    true,
		KnownIssuerHeadSeq: head.Seq,
	})
	if err != nil || !verGap.OK || verGap.Transparency == nil {
		t.Fatalf("VerifyAuditBundle failed: ver=%+v err=%v", verGap, err)
	}
	if verGap.Transparency.Status != "partial_disclosure_gap" || verGap.Transparency.UndisclosedVerdicts != 2 {
		t.Fatalf("expected partial_disclosure_gap with 2 undisclosed verdicts, got %+v", verGap.Transparency)
	}

	// 2. Split-view equivocation (conflicting KnownIssuerLogRoots at IssuerSeq=1) MUST fail closed!
	verEq, err := verifycore.VerifyAuditBundle(ctx, resUp.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
		KnownIssuerLogRoots: map[uint64]string{
			1: strings.Repeat("f", 64),
		},
	})
	if err == nil && (verEq == nil || verEq.OK) {
		t.Fatalf("expected fail-closed rejection on split-view IssuerLogRoot equivocation, got ver=%+v", verEq)
	}
}

func TestGlobalOracleFraudProofSlashesAcrossBuyers(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_OFFER_TEST", "1")
	ctx := context.Background()

	hNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hNode.Close() })
	hubSrv := httptest.NewServer(hNode.Handler())
	t.Cleanup(hubSrv.Close)

	providerSvc, providerPort := openTestJudge(t)
	buyerASvc, _ := openTestJudge(t)
	buyerBSvc, _ := openTestJudge(t)

	providerPub, _ := providerPort.SigningPubKeyHex(ctx)

	// Provider sets up honest-looking shard v1 and signs two offers on the Hub under the same identity.
	if _, err := providerSvc.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "oracle-v1",
		Tier:  0,
		Rules: []string{`allow_trade(Sym) :- req_symbol(Sym).`},
	}); err != nil {
		t.Fatal(err)
	}
	st1, err := providerSvc.GetLawBookState("oracle-v1")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	signOffer := func(id string) hub.RulebookServiceOffer {
		o := hub.RulebookServiceOffer{
			Schema:            hub.RulebookCapabilityManifestSchema,
			ID:                id,
			Title:             "Oracle " + id,
			Summary:           "Deterministic oracle",
			Shard:             "oracle-v1",
			AdjudicateURL:     "http://127.0.0.1:18420/v1/adjudicate",
			ProviderPubHex:    providerPub,
			PayeePubHex:       providerPub,
			VerdictPriceSats:  25,
			PaymentProtocol:   "BRC-105",
			RulesRoot:         st1.RulesRoot,
			ABoxMode:          "anchored_tip",
			Version:           1,
			Status:            "active",
			SupportedVerdicts: []string{"PROVEN", "DENIED", "UNPROVABLE"},
			QueryCapabilities: []hub.QueryCapability{{Predicate: "allow_trade", Arity: 1, Kind: "permission", Tier: 0, PlainSummary: "trade"}},
			HonestyBoundary:   "Recorded rules only.",
			IssuedAt:          now - 60,
			ExpiresAt:         now + 3600,
		}
		hHex, dig, hErr := hub.ComputeOfferManifestHash(o)
		if hErr != nil {
			t.Fatal(hErr)
		}
		sig, sErr := providerPort.SignDigest(ctx, dig)
		if sErr != nil {
			t.Fatal(sErr)
		}
		o.ManifestHash = hHex
		o.ManifestSigHex = core.ToHex(sig)
		raw, _ := json.Marshal(o)
		resp, pErr := http.Post(hubSrv.URL+"/v1/offers", "application/json", strings.NewReader(string(raw)))
		if pErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("publish offer %s failed: resp=%+v err=%v", id, resp, pErr)
		}
		_ = resp.Body.Close()
		return o
	}

	offer1 := signOffer("oracle_alpha")
	_ = signOffer("oracle_beta")

	// Provider silently mutates rulebook WITHOUT updating Hub manifest (bait-and-switch!).
	if _, err := providerSvc.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "oracle-v1",
		Tier:  25,
		Rules: []string{`extra_hidden_clause("bait") :- req_symbol("ACME").`},
	}); err != nil {
		t.Fatal(err)
	}
	dishonestRes, err := providerSvc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:      "oracle-v1",
		QueryAtom:  `allow_trade("ACME")`,
		QueryFacts: []string{`req_symbol("ACME")`},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Buyer A records & broadcasts the self-verifying OracleFraudProof to the Hub!
	rawOffer1, _ := json.Marshal(offer1)
	if _, err := buyerASvc.RecordOracleFraudProof(ctx, protocol.OracleFraudProof{
		Kind:           protocol.FraudKindOfferRootViolation,
		ProviderPubHex: providerPub,
		OfferID:        offer1.ID,
		OfferRawJSON:   rawOffer1,
		TransitionA:    dishonestRes.Transition,
	}, hubSrv.URL); err != nil {
		t.Fatalf("RecordOracleFraudProof: %v", err)
	}

	// Hub auto-revoked BOTH offers by providerPub, AND Buyer B refuses to query before paying 1 sat!
	_, bErr := buyerBSvc.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "oracle_beta",
		QueryAtom:    `allow_trade("ACME")`,
		MaxPriceSats: 100,
	})
	if bErr == nil {
		t.Fatal("expected Buyer B to refuse slashed provider before spending any sats")
	}
}
