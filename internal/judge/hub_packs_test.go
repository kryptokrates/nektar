package judge

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/hub"
)

func TestApplyParameterizedPackAll5DefaultsPassBuiltInSelfTests(t *testing.T) {
	svc := newBatchTestService(t)
	ctx := context.Background()

	cases := []struct {
		packID string
		params map[string]string
	}{
		{"soul_baseline", map[string]string{"agent_id": "hermes-1"}},
		{"overnight_autopilot", map[string]string{"agent_id": "nightly-bot"}},
		{"web_chat_shield", map[string]string{"agent_id": "support-bot"}},
		{"wallet_spend_guard", map[string]string{"agent_id": "max", "currency": "usd", "max_amount": "400"}},
		{"community_md_pool", map[string]string{"agent_id": "alice", "min_tip_sats": "250"}},
	}

	for _, tc := range cases {
		res, err := svc.ApplyParameterizedPack(ctx, ApplyPackInput{
			Shard:            "tpl-" + tc.packID,
			PackID:           tc.packID,
			Params:           tc.params,
			Lang:             "en",
			SeedStarterRules: true,
			RunSelfTests:     true,
		})
		if err != nil {
			t.Fatalf("ApplyParameterizedPack(%s): %v", tc.packID, err)
		}
		if !res.AllTestsPassed || len(res.SelfTests) < 3 {
			t.Fatalf("pack %s self-tests failed: %+v", tc.packID, res.SelfTests)
		}
		if len(res.ExplainedRules) < 2 {
			t.Fatalf("pack %s missing plain-language rule explanations", tc.packID)
		}
		if trs, lErr := svc.ListAdjudicationTransitions("tpl-" + tc.packID); lErr != nil || len(trs) != 0 {
			t.Fatalf("pack %s self-tests polluted live transition ledger: len=%d err=%v", tc.packID, len(trs), lErr)
		}
		if recs := svc.ListPaidMeterAuditRecords(); len(recs) != 0 {
			t.Fatalf("pack %s self-tests polluted paid meter audit: len=%d", tc.packID, len(recs))
		}
	}
}

func TestPublishDiscoverAndInstallDefaultPackViaHub(t *testing.T) {
	hNode, err := hub.NewNode(hub.Config{
		Network: "memory",
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer func() { _ = hNode.Close() }()

	ts := httptest.NewServer(hNode.Handler())
	defer ts.Close()

	publisher := newBatchTestService(t)
	consumer := newBatchTestService(t)
	ctx := context.Background()

	// 1. Publisher builds, self-tests, signs, and publishes wallet_spend_guard to Hub.
	pubRes, err := publisher.PublishDefaultPackToHub(ctx, "wallet_spend_guard", map[string]string{
		"agent_id":   "shop-assistant",
		"currency":   "usd",
		"max_amount": "750",
	}, ts.URL)
	if err != nil {
		t.Fatalf("PublishDefaultPackToHub: %v", err)
	}
	if !pubRes.Verified || pubRes.SelfTests < 3 || pubRes.Pack.ZipSHA256 == "" {
		t.Fatalf("unexpected publish result: %+v", pubRes)
	}

	// 2. Consumer discovers the signed pack from the Hub catalog.
	found := consumer.FetchHubPackCatalog(ctx, []string{ts.URL})
	if len(found) != 1 || found[0].ID != "wallet_spend_guard" || found[0].Source != "hub" {
		t.Fatalf("expected 1 hub pack wallet_spend_guard, got %+v", found)
	}

	// 3. Consumer installs from Hub with full offline cryptographic verification!
	imp, err := consumer.InstallPackFromHub(ctx, ts.URL, "wallet_spend_guard", "imported-spend-guard")
	if err != nil {
		t.Fatalf("InstallPackFromHub: %v", err)
	}
	if imp.ImportedFacts == 0 || imp.ImportedRules == 0 {
		t.Fatalf("expected imported facts and rules, got %+v", imp)
	}

	// 4. Verify imported rules adjudicate deterministically on consumer node!
	okAdj, err := consumer.Adjudicate(ctx, AdjudicateInput{
		Shard:     "imported-spend-guard",
		QueryAtom: `can_spend("shop-assistant", "usd", 375)`,
	})
	if err != nil || okAdj.Verdict != "PROVEN" {
		t.Fatalf("expected PROVEN for 375 <= 750 on imported hub pack, got res=%+v err=%v", okAdj, err)
	}
	denyAdj, err := consumer.Adjudicate(ctx, AdjudicateInput{
		Shard:     "imported-spend-guard",
		QueryAtom: `can_spend("shop-assistant", "usd", 751)`,
	})
	if err != nil || denyAdj.Verdict != "DENIED" {
		t.Fatalf("expected DENIED for 751 > 750 on imported hub pack, got res=%+v err=%v", denyAdj, err)
	}
	if !strings.Contains(denyAdj.VerifyURL, "/v1/verify/nektarr1.") {
		t.Fatalf("expected local verify URL, got %q", denyAdj.VerifyURL)
	}
}

func TestApplyParameterizedPackIdempotentAcrossRepeatedSetupRuns(t *testing.T) {
	svc := newBatchTestService(t)
	ctx := context.Background()

	var firstRuleCount, firstFragCount int
	for i := 0; i < 20; i++ {
		res, err := svc.ApplyParameterizedPack(ctx, ApplyPackInput{
			Shard:            "safety",
			PackID:           "soul_baseline",
			Params:           map[string]string{"agent_id": "hermes-1"},
			Lang:             "en",
			SeedStarterRules: true,
			RunSelfTests:     i == 0,
		})
		if err != nil {
			t.Fatalf("ApplyParameterizedPack run #%d failed: %v", i+1, err)
		}
		st, err := svc.GetLawBookState("safety")
		if err != nil {
			t.Fatalf("GetLawBookState run #%d: %v", i+1, err)
		}
		cnt, err := svc.DB().CountShardFragments("safety")
		if err != nil {
			t.Fatalf("CountShardFragments run #%d: %v", i+1, err)
		}
		if i == 0 {
			firstRuleCount = st.RuleCount
			firstFragCount = cnt
		} else if st.RuleCount != firstRuleCount || cnt != firstFragCount {
			t.Fatalf("run #%d duplicated fragments/rules: got rules=%d frags=%d, want rules=%d frags=%d",
				i+1, st.RuleCount, cnt, firstRuleCount, firstFragCount)
		}
		_ = res
	}
}
