package proofgate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"github.com/kryptokrates/nektar/pkg/proofgate"

	"github.com/kryptokrates/nektar-core/protocol"
)

func newTestJudge(t *testing.T) (*judge.Service, string) {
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := port.SigningPubKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return mem, fmt.Sprintf("%x", pub.Compressed())
}

func TestProofGateAdversarialEnforcementAndReverseProxy(t *testing.T) {
	ctx := context.Background()
	judgeSvc, judgePub := newTestJudge(t)
	rogueJudge, _ := newTestJudge(t)

	// Seed legitimate Rules with payout rule + unrelated favourite_phone fact.
	if _, err := judgeSvc.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			`agent_role("bot-1", "trader")`,
			`tx_limit("eur", 5000)`,
			`payout_req("bot-1", "eur", 4500)`,
			`favourite_phone("Alice", "iPhone 17")`,
			`allow_http_request("bot-1", "POST", "/v1/payout")`,
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := judgeSvc.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`can_spend(A, C, Amt) :- payout_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}
	// Seed rogue judge with identical rule so we can test ERR_UNTRUSTED_JUDGE.
	if _, err := rogueJudge.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`allow_http_request("bot-1", "POST", "/v1/payout")`},
	}); err != nil {
		t.Fatalf("rogue AssertFact: %v", err)
	}

	now := time.Now()
	nowMu := func() time.Time { return now }

	// Protected upstream service verifying restored r.Body and stripped spoofed headers.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":          true,
			"bodyEcho":    string(body),
			"verifiedQ":   r.Header.Get("X-Nektar-Verified-Query"),
			"verifiedTr":  r.Header.Get("X-Nektar-Verified-Transition"),
			"verifiedJdg": r.Header.Get("X-Nektar-Verified-Judge"),
		})
	}))
	defer upstream.Close()
	upURL, _ := url.Parse(upstream.URL)

	proxy := httptest.NewServer(proofgate.NewReverseProxy(upURL, proofgate.Config{
		ExpectedIssuerPubHex: judgePub,
		ExpectedShard:        "finance",
		ExpectedPredicate:    "allow_http_request",
		MaxAge:               60 * time.Second,
		MaxClockSkew:         10 * time.Second,
		Now:                  nowMu,
	}))
	defer proxy.Close()

	validBody := []byte(`{"agent":"bot-1","currency":"eur","amount":4500}`)
	reqTmpl, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/payout?env=prod", bytes.NewReader(validBody))
	reqAttrs := proofgate.ComputeRequestContextAttrs(reqTmpl, validBody)

	// Mint valid PROVEN proof token bound to POST /v1/payout?env=prod + body SHA-256.
	provenRes, err := judgeSvc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `allow_http_request("bot-1", "POST", "/v1/payout")`,
		ContextAttrs: reqAttrs,
	})
	if err != nil || provenRes.ProofToken == "" {
		t.Fatalf("Adjudicate PROVEN failed: err=%v tokenLen=%d", err, len(provenRes.ProofToken))
	}
	if len(provenRes.ProofToken) > verifycore.MaxProofHeaderTokenBytes {
		t.Fatalf("nektarp1.* proof header size %d exceeds 8 KiB Nginx/Cloudflare budget (%d)",
			len(provenRes.ProofToken), verifycore.MaxProofHeaderTokenBytes)
	}

	doPost := func(path string, body []byte, hdr string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, proxy.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-Verified-Judge", "spoofed-attacker-key")
		if hdr != "" {
			req.Header.Set(proofgate.DefaultHeaderName, hdr)
		}
		resp, err := proxy.Client().Do(req)
		if err != nil {
			t.Fatalf("HTTP call %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. Missing header -> 401 ERR_PROOF_MISSING
	if code, body := doPost("/v1/payout?env=prod", validBody, ""); code != http.StatusUnauthorized || !strings.Contains(body, "ERR_PROOF_MISSING") {
		t.Fatalf("missing proof: got %d %s", code, body)
	}

	// 2. Oversized header (>8 KiB) -> 431 ERR_PROOF_HEADER_TOO_LARGE
	hugeHdr := verifycore.ProofHeaderTokenPrefix + strings.Repeat("A", verifycore.MaxProofHeaderTokenBytes+64)
	if code, body := doPost("/v1/payout?env=prod", validBody, hugeHdr); code != http.StatusRequestHeaderFieldsTooLarge || !strings.Contains(body, "ERR_PROOF_HEADER_TOO_LARGE") {
		t.Fatalf("oversized header: got %d %s", code, body)
	}

	// 3. Untrusted Judge key -> 403 ERR_UNTRUSTED_JUDGE
	rogueRes, err := rogueJudge.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `allow_http_request("bot-1", "POST", "/v1/payout")`,
		ContextAttrs: reqAttrs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doPost("/v1/payout?env=prod", validBody, rogueRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_UNTRUSTED_JUDGE") {
		t.Fatalf("rogue judge: got %d %s", code, body)
	}

	// 4. Arbitrary-predicate substitution (`favourite_phone` on proxy expecting `allow_http_request`) -> 403 ERR_PREDICATE_MISMATCH
	wrongPredRes, err := judgeSvc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `favourite_phone("Alice", "iPhone 17")`,
		ContextAttrs: reqAttrs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doPost("/v1/payout?env=prod", validBody, wrongPredRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_PREDICATE_MISMATCH") {
		t.Fatalf("wrong predicate: got %d %s", code, body)
	}

	// 5. Query-string smuggling (`?env=prod&amount=999999`) -> 403 ERR_REQUEST_BINDING_MISMATCH
	if code, body := doPost("/v1/payout?env=prod&amount=999999", validBody, provenRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_REQUEST_BINDING_MISMATCH") {
		t.Fatalf("query smuggling: got %d %s", code, body)
	}

	// 6. Body tampering (`amount: 9000`) -> 403 ERR_REQUEST_BINDING_MISMATCH
	if code, body := doPost("/v1/payout?env=prod", []byte(`{"agent":"bot-1","currency":"eur","amount":9000}`), provenRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_REQUEST_BINDING_MISMATCH") {
		t.Fatalf("body tamper: got %d %s", code, body)
	}

	// 7. Tampered ContextAttrs inside bundle fails InputDigest preimage check offline -> 403 ERR_PROOF_INVALID
	tamperedBundle, err := verifycore.DecodeProofHeaderToken(provenRes.ProofToken)
	if err != nil {
		t.Fatal(err)
	}
	tamperedBundle.ContextAttrs["req_uri"] = "/v1/payout?env=prod&hacked=1"
	tamperedTok, err := verifycore.EncodeProofHeaderToken(tamperedBundle)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doPost("/v1/payout?env=prod&hacked=1", validBody, tamperedTok); code != http.StatusForbidden || !strings.Contains(body, "ERR_PROOF_INVALID") {
		t.Fatalf("tampered contextAttrs: got %d %s", code, body)
	}

	// 8. Stale proof (>MaxAge) and future clock skew (>+MaxClockSkew) -> 403 ERR_STALE_PROOF
	origNow := now
	now = origNow.Add(2 * time.Minute)
	if code, body := doPost("/v1/payout?env=prod", validBody, provenRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_STALE_PROOF") {
		t.Fatalf("stale proof: got %d %s", code, body)
	}
	now = origNow.Add(-30 * time.Second)
	if code, body := doPost("/v1/payout?env=prod", validBody, provenRes.ProofToken); code != http.StatusForbidden || !strings.Contains(body, "ERR_STALE_PROOF") {
		t.Fatalf("future proof: got %d %s", code, body)
	}
	now = origNow

	// 9. Valid PROVEN request -> 200 OK, r.Body restored verbatim, spoofed headers replaced by verified Judge pubkey!
	code, body := doPost("/v1/payout?env=prod", validBody, provenRes.ProofToken)
	if code != http.StatusOK {
		t.Fatalf("valid PROVEN request failed: %d %s", code, body)
	}
	var upOut struct {
		OK          bool   `json:"ok"`
		BodyEcho    string `json:"bodyEcho"`
		VerifiedJdg string `json:"verifiedJdg"`
	}
	if err := json.Unmarshal([]byte(body), &upOut); err != nil || !upOut.OK || upOut.BodyEcho != string(validBody) || upOut.VerifiedJdg != judgePub {
		t.Fatalf("unexpected upstream echo (body restoration / verified header check): %s", body)
	}

	// 10. Single-use replay of the exact same PROVEN token -> 409 ERR_PROOF_REPLAYED!
	if code, body := doPost("/v1/payout?env=prod", validBody, provenRes.ProofToken); code != http.StatusConflict || !strings.Contains(body, "ERR_PROOF_REPLAYED") {
		t.Fatalf("replay attack: got %d %s", code, body)
	}
}

func TestInputDigestNilEmptyEquivalenceAndStripAttack(t *testing.T) {
	ctx := context.Background()
	dNil, err := protocol.ComputeAdjudicationInputDigest(`can_spend("bot-1", "eur", 4500)`, -1, nil)
	if err != nil {
		t.Fatalf("ComputeAdjudicationInputDigest(nil): %v", err)
	}
	dEmpty, err := protocol.ComputeAdjudicationInputDigest(`can_spend("bot-1", "eur", 4500)`, -1, map[string]string{})
	if err != nil {
		t.Fatalf("ComputeAdjudicationInputDigest(empty): %v", err)
	}
	if dNil != dEmpty {
		t.Fatalf("nil and empty ContextAttrs must normalize to identical InputDigest: %s != %s", dNil, dEmpty)
	}

	judgeSvc, judgePub := newTestJudge(t)
	if _, err := judgeSvc.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`allow_http_request("bot-1", "POST", "/v1/payout")`},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := judgeSvc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `allow_http_request("bot-1", "POST", "/v1/payout")`,
		ContextAttrs: map[string]string{"req_method": "POST", "req_uri": "/v1/payout"},
	})
	if err != nil || res.Bundle == nil {
		t.Fatalf("Adjudicate: %v", err)
	}
	// Strip ContextAttrs completely (even when PolicyDAGProofs are present!) and recompute BundleHash.
	stripped := *res.Bundle
	stripped.ContextAttrs = nil
	tok, err := verifycore.EncodeProofHeaderToken(&stripped)
	if err != nil {
		t.Fatalf("EncodeProofHeaderToken(stripped): %v", err)
	}
	if _, _, vErr := verifycore.VerifyProofHeaderToken(ctx, tok, judgePub, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
	}); vErr == nil {
		t.Fatal("CRITICAL: stripping ContextAttrs from a signed bundle bypassed InputDigest verification!")
	}
}

func TestProofHeaderTokenRealAnchoredBundleSizeAndOverflow(t *testing.T) {
	ctx := context.Background()
	judgeSvc, judgePub := newTestJudge(t)
	if _, err := judgeSvc.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "anchored-fin",
		Tier:   25,
		Domain: "general",
		Assertions: []protocol.CanonicalAssertion{{
			ID:          "A100",
			Subject:     "bot-1",
			SubjectType: "agent",
			Predicate:   "agent_role",
			Object:      "trader",
			ObjectType:  "role",
			Polarity:    "affirmative",
			EvidenceRef: "E100",
		}},
		Atoms: []string{
			`tx_limit("eur", 5000)`,
			`payout_req("bot-1", "eur", 4500)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := judgeSvc.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "anchored-fin",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`can_spend(A, C, Amt) :- payout_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}
	// Anchor shard on memory chain so AuditBundle carries real BUMP SPV NektarAnchor BEEF!
	if _, err := judgeSvc.AnchorShard(ctx, "anchored-fin"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}
	body := []byte(`{"agent":"bot-1","currency":"eur","amount":4500}`)
	reqTmpl, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/v1/payout", bytes.NewReader(body))
	res, err := judgeSvc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:        "anchored-fin",
		QueryAtom:    `can_spend("bot-1", "eur", 4500)`,
		ContextAttrs: proofgate.ComputeRequestContextAttrs(reqTmpl, body),
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Heading: "Summary",
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "Based on the verified record:"},
					{Kind: "verified_fact", AssertionID: "A100", TemplateID: "en.generic_triple.v1"},
				},
			}},
		},
	})
	if err != nil || res.Bundle == nil {
		t.Fatalf("Adjudicate anchored: %v", err)
	}
	rawJSON, _ := json.Marshal(res.Bundle)
	t.Logf("Real anchored AuditBundle (BUMP SPV + PolicyDAG + !revoked ABox proof + CompiledOutput): raw=%d bytes, proofToken=%d bytes, proofTokenError=%q",
		len(rawJSON), len(res.ProofToken), res.ProofTokenError)
	if res.ProofToken == "" && res.ProofTokenError == "" {
		t.Fatal("Adjudicate returned empty ProofToken with empty ProofTokenError (silent failure)")
	}
	// Verify full SPV-anchored token round-trips cleanly through BEEF pool dedup + RequireAnchored middleware!
	anchoredTok, err := verifycore.EncodeProofHeaderTokenWithLimit(res.Bundle, 16384)
	if err != nil {
		t.Fatalf("EncodeProofHeaderTokenWithLimit(16384) on real anchored bundle failed: %v", err)
	}
	anchoredSrv := httptest.NewServer(proofgate.RequireProven(proofgate.Config{
		ExpectedIssuerPubHex: judgePub,
		ExpectedShard:        "anchored-fin",
		ExpectedPredicate:    "can_spend",
		RequireAnchored:      true,
		MaxHeaderBytes:       16384,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	defer anchoredSrv.Close()
	aReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, anchoredSrv.URL+"/v1/payout", bytes.NewReader(body))
	aReq.Header.Set(proofgate.DefaultHeaderName, anchoredTok)
	aResp, err := anchoredSrv.Client().Do(aReq)
	if err != nil {
		t.Fatalf("anchored gateway call: %v", err)
	}
	_ = aResp.Body.Close()
	if aResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SPV-anchored RequireAnchored gateway, got %d", aResp.StatusCode)
	}

	// Benchmark site/verify/sample.receipt.json too so we track real anchored fixture size.
	samplePath := filepath.Join("..", "..", "site", "verify", "sample.receipt.json")
	if rawSample, rErr := os.ReadFile(samplePath); rErr == nil {
		var sampleBundle verifycore.AuditBundle
		if uErr := json.Unmarshal(rawSample, &sampleBundle); uErr == nil {
			tok, eErr := verifycore.EncodeProofHeaderToken(&sampleBundle)
			t.Logf("site/verify/sample.receipt.json: raw=%d bytes, tokenLen=%d bytes, err=%v", len(rawSample), len(tok), eErr)
		}
	}

	// Explicitly verify ErrProofTokenTooLarge when a bundle exceeds 8 KiB even after flate compression.
	bloated := *res.Bundle
	bloated.ContextAttrs = map[string]string{
		"incompressible_pad": func() string {
			// High-entropy hex string that resists flate compression beyond 8 KiB.
			var sb strings.Builder
			for i := range 600 {
				sb.WriteString(core.ToHex(core.DSHA256([]byte(fmt.Sprintf("pad-%d", i)))))
			}
			return sb.String()
		}(),
	}
	if _, err := verifycore.EncodeProofHeaderToken(&bloated); !errors.Is(err, verifycore.ErrProofTokenTooLarge) {
		t.Fatalf("expected ErrProofTokenTooLarge for oversized bundle, got %v", err)
	}
}
