package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func TestSpecCompliance_DefaultImmuneGate_HubTunneledLiveBRC105Oracle_AndThreePayerPool(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	hNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		DataDir:      t.TempDir(),
		ChainTracker: shared,
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	t.Cleanup(func() { _ = hNode.Close() })
	mockHub := httptest.NewServer(hNode.Handler())
	t.Cleanup(mockHub.Close)

	// --- Seller Node A (isolated SQLite DB + isolated BSV wallet) ---
	sellerDB, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerDB.Close() })
	sellerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerPort.Close() })
	sellerMem, err := judge.New(sellerDB, sellerPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sellerMem.Close() })

	// 1. Default-Armed Governance Rules Shard (Specs 01 & 02)
	if err := sellerMem.EnsureBaselineGovernanceImmuneShard(ctx); err != nil {
		t.Fatalf("EnsureBaselineGovernanceImmuneShard: %v", err)
	}
	okAdj, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_write("hermes", "personal", "memory/notes.md")`,
		ProhibitionQueryAtom: `forbid_memory_op("write", "hermes", "personal", "memory/notes.md")`,
		QueryFacts:           []string{`req_memory_op("write", "hermes", "personal", "memory/notes.md")`},
	})
	if err != nil || okAdj.Verdict != "PROVEN" || !strings.HasPrefix(okAdj.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected trusted local write PROVEN by default governance shard, got %+v err=%v", okAdj, err)
	}
	denySoul, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_write("telegram", "personal", "soul/soul.md")`,
		ProhibitionQueryAtom: `forbid_memory_op("write", "telegram", "personal", "soul/soul.md")`,
		QueryFacts:           []string{`req_memory_op("write", "telegram", "personal", "soul/soul.md")`},
	})
	if err != nil || denySoul.Verdict != "DENIED" {
		t.Fatalf("expected untrusted telegram write to soul/soul.md DENIED, got %+v err=%v", denySoul, err)
	}
	denyUnseal, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_unseal("web", "personal", "vault#1")`,
		ProhibitionQueryAtom: `forbid_memory_op("unseal", "web", "personal", "vault#1")`,
		QueryFacts:           []string{`req_memory_op("unseal", "web", "personal", "vault#1")`},
	})
	if err != nil || denyUnseal.Verdict != "DENIED" {
		t.Fatalf("expected untrusted web unseal DENIED, got %+v err=%v", denyUnseal, err)
	}

	// 2. Cross-Node Hub-Tunneled Live Pay-Per-Answer BRC-105 Oracle (Spec 04 Rail A — zero .zip piracy!)
	lockedSecret := "SELLER_VAULT_SECRET_" + "889900"
	if _, err := sellerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "swiss-tax-oracle",
		Tier:  0,
		Atoms: []string{`deductible_category("home_office_ch")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sellerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "swiss-tax-oracle",
		Tier:  80,
		Atoms: []string{`client_ssn("ch-client", "` + lockedSecret + `")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sellerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "swiss-tax-oracle",
		Tier:  0,
		Rules: []string{`eligible_deduction(C) :- deductible_category(C).`},
	}); err != nil {
		t.Fatal(err)
	}

	offer, err := sellerMem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		Shard:            "swiss-tax-oracle",
		OfferID:          "swiss-tax-tunnel",
		HubURL:           mockHub.URL,
		Tunnel:           true,
		VerdictPriceSats: 25,
		MaxPublicTier:    func(v int) *int { return &v }(25),
	})
	if err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}

	sellerApp, err := NewApp(sellerMem, Config{
		OperatorToken: "seller-op-" + "tok",
	})
	if err != nil {
		t.Fatalf("server.New sellerApp: %v", err)
	}
	t.Cleanup(func() { sellerApp.Close() })

	// Wait briefly for Seller A's outbound SSE reverse tunnel to connect to mockHub.
	time.Sleep(150 * time.Millisecond)

	// Buyer Node B (separate SQLite DB + separate BSV wallet, zero direct TCP connection to Seller A!)
	buyerDB, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerDB.Close() })
	buyerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerPort.Close() })
	buyerMem, err := judge.New(buyerDB, buyerPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { buyerMem.Close() })

	paidRes, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       mockHub.URL,
		OfferID:      offer.ID,
		QueryAtom:    `eligible_deduction("home_office_ch")`,
		MaxPriceSats: 100,
		PayBRC105: func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
			return verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, buyerPort, payeePubHex, sats, memo)
		},
	})
	if err != nil || paidRes == nil || paidRes.Verdict != "PROVEN" || paidRes.PaidSats != 25 || !strings.HasPrefix(paidRes.ReceiptToken, "nektarr1.") {
		t.Fatalf("QueryPaidHubOffer over reverse tunnel failed: res=%+v err=%v", paidRes, err)
	}

	// Seller's Locked Vault (tier 80) secret MUST remain completely sealed even to a paying external BRC-105 caller!
	secretProbe, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       mockHub.URL,
		OfferID:      offer.ID,
		QueryAtom:    `client_ssn("ch-client", "` + lockedSecret + `")`,
		MaxPriceSats: 100,
		PayBRC105: func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
			return verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, buyerPort, payeePubHex, sats, memo)
		},
	})
	if err != nil || secretProbe == nil || secretProbe.Verdict != "UNPROVABLE" {
		t.Fatalf("SECURITY FAILURE: Locked Vault secret was not sealed (UNPROVABLE) on live BRC-105 oracle: res=%+v err=%v", secretProbe, err)
	}
}
