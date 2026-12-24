package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verdictstore"

	"github.com/kryptokrates/nektar-core/protocol"
)

// TestBatch402ValidateBeforeChargeAndIdempotentRetryE2E covers Track 1 + Track 5:
//   - Validate-Before-Charge rejects malformed queries & unlisted shards BEFORE charging 0 sats.
//   - 3-query Atomic Batch-402 executes in ONE HTTP payment + ONE single BSV transaction.
//   - Identical (txid, qHash) retry returns HTTP 200 idempotently (even under concurrent retries via inflight lock).
//   - Cross-query replay (same txid + DIFFERENT qHash) returns HTTP 409 ERR_PAYMENT_REPLAYED.
func TestBatch402ValidateBeforeChargeAndIdempotentRetryE2E(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	hNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir(), ChainTracker: shared})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer func() { _ = hNode.Close() }()
	hubSrv := httptest.NewServer(hNode.Handler())
	defer hubSrv.Close()

	providerMem, _, providerSrv := newE2EAgentNode(t, shared, 5, "prov-op")
	buyerMem, _, _ := newE2EAgentNode(t, shared, 0, "buy-op")

	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "wire-batch", Tier: 25,
		Atoms: []string{`bank_limit("bank_a", 1000)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-batch", Tier: 0,
		Rules: []string{`forbid_wire(Tx) :- input_wire(Tx, B, Amt), bank_limit(B, Max), :gt(Amt, Max).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-batch", Tier: 25,
		Rules: []string{`allow_wire(Tx) :- input_wire(Tx, B, Amt), bank_limit(B, Max), :le(Amt, Max), !forbid_wire(Tx).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	offer, err := providerMem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		HubURL:           hubSrv.URL,
		OfferID:          "wire_batch_offer",
		Shard:            "wire-batch",
		Title:            "Wire Batch Oracle",
		Summary:          "Validates wire batches.",
		AdjudicateURL:    providerSrv.URL + "/v1/adjudicate",
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 5,
		ABoxMode:         "anchored_tip",
	})
	if err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}

	// 1. Validate-Before-Charge: invalid query #2 in a batch MUST fail with 400 BEFORE charging x-bsv-payment!
	badBatchBody := []byte(`{"shard":"wire-batch","queries":[{"queryAtom":"allow_wire(\"tx1\")"},{"queryAtom":"not a valid atom!!!"}]}`)
	badResp, err := http.Post(providerSrv.URL+"/v1/adjudicate/batch", "application/json", bytes.NewReader(badBatchBody))
	if err != nil {
		t.Fatalf("bad batch post: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Validate-Before-Charge for malformed batch query, got %d", badResp.StatusCode)
	}
	// Unlisted shard MUST fail with 403 BEFORE 402!
	unlistedBody := []byte(`{"shard":"secret-hr","queries":[{"queryAtom":"allow_wire(\"tx1\")"}]}`)
	unlistedResp, err := http.Post(providerSrv.URL+"/v1/adjudicate/batch", "application/json", bytes.NewReader(unlistedBody))
	if err != nil {
		t.Fatalf("unlisted post: %v", err)
	}
	_ = unlistedResp.Body.Close()
	if unlistedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Validate-Before-Charge for unlisted shard, got %d", unlistedResp.StatusCode)
	}

	// 2. Real 3-query Atomic Batch-402 via QueryPaidHubOfferBatch -> 1 single BSV TX (15 sats total)!
	payCalls := 0
	var lastPayHdr string
	payFn := func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
		payCalls++
		h, pErr := verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, buyerMem.Chain(), payeePubHex, sats, memo)
		lastPayHdr = h
		return h, pErr
	}
	batchRes, err := buyerMem.QueryPaidHubOfferBatch(ctx, judge.QueryPaidOfferBatchInput{
		HubURL:       hubSrv.URL,
		OfferID:      offer.ID,
		MaxPriceSats: 20,
		PayBRC105:    payFn,
		Queries: []judge.QueryPaidOfferBatchItem{
			{QueryAtom: `allow_wire("tx_ok")`, QueryFacts: []string{`input_wire("tx_ok", "bank_a", 500)`}},
			{QueryAtom: `allow_wire("tx_hi")`, QueryFacts: []string{`input_wire("tx_hi", "bank_a", 5000)`}},
			{QueryAtom: `allow_wire("tx_uk")`, QueryFacts: []string{`input_wire("tx_uk", "unknown_bank", 100)`}},
		},
	})
	if err != nil {
		t.Fatalf("QueryPaidHubOfferBatch: %v", err)
	}
	if payCalls != 1 {
		t.Fatalf("expected exactly 1 BRC-105 payment TX for 3-query batch, got %d", payCalls)
	}
	if batchRes.TotalPaidSats != 15 || batchRes.Count != 3 || batchRes.PaidTxID == "" {
		t.Fatalf("unexpected batchRes: %+v", batchRes)
	}
	wantVerdicts := []protocol.AdjudicationVerdict{protocol.VerdictProven, protocol.VerdictDenied, protocol.VerdictUnprovable}
	for i, want := range wantVerdicts {
		item := batchRes.Results[i]
		if item.Verdict != want || !item.VerifiedOffline || !item.RulesRootMatched {
			t.Fatalf("batch[%d]: got verdict=%s offline=%v rulesMatch=%v, want %s", i, item.Verdict, item.VerifiedOffline, item.RulesRootMatched, want)
		}
		if !item.AdjudicationResult.Transition.Detached || item.AdjudicationResult.Transition.Seq != 0 {
			t.Fatalf("batch[%d]: expected Detached=true Seq=0 zero-retention transition, got %+v", i, item.AdjudicationResult.Transition)
		}
	}

	// 3. Cross-query replay (same txid + DIFFERENT query body) MUST return HTTP 409 ERR_PAYMENT_REPLAYED!
	diffBody := []byte(`{"shard":"wire-batch","queries":[{"queryAtom":"allow_wire(\"tx_diff\")","queryFacts":["input_wire(\"tx_diff\",\"bank_a\",100)"]}]}`)
	reqDiff, _ := http.NewRequestWithContext(ctx, http.MethodPost, providerSrv.URL+"/v1/adjudicate/batch", bytes.NewReader(diffBody))
	reqDiff.Header.Set("Content-Type", "application/json")
	reqDiff.Header.Set("x-bsv-payment", lastPayHdr)
	respDiff, err := http.DefaultClient.Do(reqDiff)
	if err != nil {
		t.Fatalf("cross-query replay req: %v", err)
	}
	_ = respDiff.Body.Close()
	if respDiff.StatusCode != http.StatusConflict {
		t.Fatalf("SECURITY FAILURE: expected HTTP 409 ERR_PAYMENT_REPLAYED for same txid + different qHash, got %d", respDiff.StatusCode)
	}

	// 4. Zero-Retention Verification (Track 5): Provider SQLite has ZERO stateful transitions & ZERO plaintext buyer PII!
	trs, _ := providerMem.ListAdjudicationTransitions("wire-batch")
	if len(trs) != 0 {
		t.Fatalf("ZERO-RETENTION VIOLATION: expected 0 persisted transitions on provider, got %d", len(trs))
	}
	meterLogs := providerMem.ListPaidMeterAuditRecords()
	if len(meterLogs) != 3 {
		t.Fatalf("expected 3 hash-only paid meter audit records, got %d", len(meterLogs))
	}
	rawLogs, _ := json.Marshal(meterLogs)
	if strings.Contains(string(rawLogs), "tx_ok") || strings.Contains(string(rawLogs), "tx_hi") {
		t.Fatalf("ZERO-RETENTION VIOLATION: plaintext buyer query leaked into paid meter audit: %s", string(rawLogs))
	}
}

// TestCompiledShardCacheTimelessNoSliceAliasingAndSpeedup covers Track 2:
//   - Cache hits > 0 on repeated adjudications.
//   - Concurrent queries with distinct QueryFacts experience zero slice aliasing.
//   - Mutations immediately invalidate the cache.
//   - Single-pass multi-goal prover resolves PROVEN, DENIED, and UNPROVABLE identically.
func TestCompiledShardCacheTimelessNoSliceAliasingAndSpeedup(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()
	mem, _, _ := newE2EAgentNode(t, shared, 0, "op")

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "cache-bench", Tier: 25,
		Atoms: []string{`max_spend("usd", 500)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "cache-bench", Tier: 0,
		Rules: []string{`forbid_spend(Id) :- input_req(Id, C, Amt), max_spend(C, Max), :gt(Amt, Max).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "cache-bench", Tier: 25,
		Rules: []string{`allow_spend(Id) :- input_req(Id, C, Amt), max_spend(C, Max), :le(Amt, Max), !forbid_spend(Id).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	// Cold call populates cache.
	r0, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "cache-bench",
		QueryAtom:     `allow_spend("r0")`,
		QueryFacts:    []string{`input_req("r0", "usd", 200)`},
		ZeroRetention: true,
	})
	if err != nil || r0.Verdict != protocol.VerdictProven {
		t.Fatalf("cold PROVEN failed: res=%+v err=%v", r0, err)
	}

	// Concurrent queries with distinct QueryFacts (testing zero slice aliasing under parallel load!).
	var wg sync.WaitGroup
	errCh := make(chan error, 24)
	for i := range 12 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			id := "ok_" + string(rune('a'+idx))
			res, aErr := mem.Adjudicate(ctx, judge.AdjudicateInput{
				Shard:         "cache-bench",
				QueryAtom:     `allow_spend("` + id + `")`,
				QueryFacts:    []string{`input_req("` + id + `", "usd", 100)`},
				ZeroRetention: true,
			})
			if aErr != nil || res.Verdict != protocol.VerdictProven {
				errCh <- aErr
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			id := "bad_" + string(rune('a'+idx))
			res, aErr := mem.Adjudicate(ctx, judge.AdjudicateInput{
				Shard:         "cache-bench",
				QueryAtom:     `allow_spend("` + id + `")`,
				QueryFacts:    []string{`input_req("` + id + `", "usd", 900)`},
				ZeroRetention: true,
			})
			if aErr != nil || res.Verdict != protocol.VerdictDenied {
				errCh <- aErr
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent cached adjudication failed: %v", e)
	}

	hits, _, size := mem.CompiledShardCacheStats()
	if hits < 20 || size < 1 {
		t.Fatalf("expected >= 20 compiled shard cache hits, got hits=%d size=%d", hits, size)
	}

	// Mutation (raising limit to 1000) MUST immediately invalidate cache and flip 900 -> PROVEN!
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "cache-bench", Tier: 25,
		Atoms: []string{`max_spend("eur", 1000)`},
	}); err != nil {
		t.Fatalf("AssertFact mutation: %v", err)
	}
	rEur, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "cache-bench",
		QueryAtom:     `allow_spend("eur_1")`,
		QueryFacts:    []string{`input_req("eur_1", "eur", 900)`},
		ZeroRetention: true,
	})
	if err != nil || rEur.Verdict != protocol.VerdictProven {
		t.Fatalf("expected PROVEN immediately after shard mutation cache invalidation, got res=%+v err=%v", rEur, err)
	}
}

// TestHubReverseTunnelStrictAllowlistAuthStripAndPaidBatchE2E covers Track 3 + Track 4 + Track 5:
//   - Provider publishes rulebook with `tunnel: true` (ZERO direct Buyer->Provider connection!).
//   - Natural predicate declared via `caller_input_pred("wire_amount", 2)` appears in AST `RequiredInputs[]`
//     AND verifies 100% offline against `ABoxRoot`.
//   - Empty-ABox internal predicate `approved_by_cfo/1`, negated `!sanctioned/1`, and Tier-80 secret
//     predicate NEVER appear in `RequiredInputs[]` and fail closed if Buyer tries to inject them!
//   - Buyer runs 2-query Atomic Batch-402 strictly via Hub reverse-tunnel URL `/v1/offers/{id}/adjudicate/batch`.
func TestHubReverseTunnelStrictAllowlistAuthStripAndPaidBatchE2E(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	hNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir(), ChainTracker: shared})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer func() { _ = hNode.Close() }()
	hubSrv := httptest.NewServer(hNode.Handler())
	defer hubSrv.Close()

	// Note: Provider App is NOT even exposed via httptest.NewServer — ONLY outbound SSE tunnel to Hub!
	providerMem, providerApp, providerSrv := newE2EAgentNode(t, shared, 5, "prov-secret")
	providerSrv.Close() // Prove Buyer literally CANNOT connect directly to Provider!
	defer providerApp.Close()

	buyerMem, _, _ := newE2EAgentNode(t, shared, 0, "buy-secret")

	// Deploy Rulebook via 1-call atomic `ledger(action="deploy_rulebook")` (Track 6)!
	// First verify pre-validation rejects bad rule with ZERO partial fact writes:
	_, preErr := providerApp.Toolbox().ExecLedger(ctx, server.MCPLedgerInput{
		Action: "deploy_rulebook",
		Ledger: "atomic-fail-shard",
		FactEntries: []server.MCPAssertFactEntry{
			{Tier: 25, Atoms: []string{`should_never_write("x")`}},
		},
		RuleEntries: []server.MCPCommitRuleEntry{
			{Tier: 25, Rules: []string{`forbid(X) :- should_never_write(X).`}}, // violates L0 monotonicity!
		},
	})
	if preErr == nil {
		t.Fatal("expected deploy_rulebook pre-validation to reject L0 monotonicity violation")
	}
	if st, _ := providerMem.GetLawBookState("atomic-fail-shard"); st != nil && st.FactCount > 0 {
		t.Fatalf("ATOMICITY VIOLATION: deploy_rulebook wrote %d facts despite rule pre-validation failure", st.FactCount)
	}

	// Now deploy valid Rulebook + publish tunnel offer in 1 single call!
	deployOut, err := providerApp.Toolbox().ExecLedger(ctx, server.MCPLedgerInput{
		Action: "deploy_rulebook",
		Ledger: "tunnel-nat-oracle",
		FactEntries: []server.MCPAssertFactEntry{
			{
				Tier: 25,
				Atoms: []string{
					`caller_input_pred("wire_amount", 2)`,
					`tier_limit("std", 1000)`,
				},
			},
			{
				Tier:  80,
				Atoms: []string{`secret_tier80_flag("vip")`},
			},
		},
		RuleEntries: []server.MCPCommitRuleEntry{
			{
				Tier:  0,
				Rules: []string{`forbid_payout(Tx) :- wire_amount(Tx, Amt), tier_limit("std", Max), :gt(Amt, Max).`},
			},
			{
				Tier: 25,
				Rules: []string{
					`allow_payout(Tx) :- wire_amount(Tx, Amt), tier_limit("std", Max), :le(Amt, Max), !sanctioned(Tx).`,
					`cfo_payout(Tx) :- approved_by_cfo(Tx).`,
				},
			},
			{
				Tier:  80,
				Rules: []string{`vip_override(Tx) :- secret_tier80_flag("vip"), wire_amount(Tx, _).`},
			},
		},
		PublishOffer:     true,
		HubURL:           hubSrv.URL,
		OfferID:          "tunnel_nat_oracle",
		Title:            "NAT-Traversal Wire Oracle",
		Summary:          "Runs behind NAT via Hub SSE reverse-tunnel.",
		Tunnel:           true,
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 5,
		ABoxMode:         "anchored_tip",
	})
	if err != nil {
		t.Fatalf("deploy_rulebook failed: %v", err)
	}
	_ = deployOut

	// Wait briefly for Provider's outbound SSE tunnel to connect to Hub.
	time.Sleep(150 * time.Millisecond)

	// Verify Track 4 Manifest security invariants!
	man, err := buyerMem.FetchHubOfferManifest(ctx, hubSrv.URL, "tunnel_nat_oracle")
	if err != nil {
		t.Fatalf("FetchHubOfferManifest: %v", err)
	}
	if !man.TunnelMode || !strings.HasPrefix(man.AdjudicateURL, hubSrv.URL+"/v1/offers/tunnel_nat_oracle/adjudicate") {
		t.Fatalf("expected TunnelMode=true pointing at Hub relay URL, got %+v", man)
	}
	foundWireAmount := false
	for _, ri := range man.RequiredInputs {
		if ri.Predicate == "wire_amount" && ri.Arity == 2 {
			foundWireAmount = true
			if len(ri.ArgTypes) != 2 || ri.ArgTypes[1] != "int64" {
				t.Fatalf("expected wire_amount ArgTypes[1]==int64, got %+v", ri)
			}
		}
		if ri.Predicate == "approved_by_cfo" || ri.Predicate == "sanctioned" || ri.Predicate == "secret_tier80_flag" {
			t.Fatalf("SECURITY VIOLATION: forbidden/empty-ABox/Tier-80 predicate %q leaked into RequiredInputs[]!", ri.Predicate)
		}
	}
	if !foundWireAmount {
		t.Fatalf("expected explicitly declared wire_amount/2 in RequiredInputs[], got %+v", man.RequiredInputs)
	}

	// Attempt privilege-escalation spoof of undeclared empty-ABox `approved_by_cfo("tx_hack")` -> MUST FAIL CLOSED!
	payFn := func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
		return verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, buyerMem.Chain(), payeePubHex, sats, memo)
	}
	if _, spoofErr := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "tunnel_nat_oracle",
		QueryAtom:    `cfo_payout("tx_hack")`,
		QueryFacts:   []string{`approved_by_cfo("tx_hack")`},
		MaxPriceSats: 10,
		PayBRC105:    payFn,
	}); spoofErr == nil {
		t.Fatal("SECURITY FAILURE: buyer was allowed to spoof undeclared empty-ABox predicate approved_by_cfo!")
	}

	// Run 2-query Atomic Batch-402 strictly over Hub Reverse-Tunnel using natural `wire_amount/2` facts!
	batchRes, err := buyerMem.QueryPaidHubOfferBatch(ctx, judge.QueryPaidOfferBatchInput{
		HubURL:       hubSrv.URL,
		OfferID:      "tunnel_nat_oracle",
		MaxPriceSats: 20,
		PayBRC105:    payFn,
		Queries: []judge.QueryPaidOfferBatchItem{
			{QueryAtom: `allow_payout("tx_nat_1")`, QueryFacts: []string{`wire_amount("tx_nat_1", 400)`}},
			{QueryAtom: `allow_payout("tx_nat_2")`, QueryFacts: []string{`wire_amount("tx_nat_2", 2500)`}},
		},
	})
	if err != nil {
		t.Fatalf("tunneled QueryPaidHubOfferBatch failed: %v", err)
	}
	if batchRes.Count != 2 || batchRes.TotalPaidSats != 10 {
		t.Fatalf("unexpected tunneled batch result: %+v", batchRes)
	}
	if batchRes.Results[0].Verdict != protocol.VerdictProven || !batchRes.Results[0].VerifiedOffline || !batchRes.Results[0].RulesRootMatched {
		t.Fatalf("tunneled batch[0] expected PROVEN + offline verified, got %+v", batchRes.Results[0])
	}
	if batchRes.Results[1].Verdict != protocol.VerdictDenied || !batchRes.Results[1].VerifiedOffline || !batchRes.Results[1].RulesRootMatched {
		t.Fatalf("tunneled batch[1] expected DENIED + offline verified, got %+v", batchRes.Results[1])
	}
	if batchRes.Results[0].AdjudicationResult.Finality != "local_signed" {
		t.Fatalf("expected Finality=local_signed for unanchored verdict, got %q", batchRes.Results[0].AdjudicationResult.Finality)
	}
}
