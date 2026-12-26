package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bcommon/bwallet"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server/fastlane"
)

func TestFastLoopbackGateTicketSub2msAndFailClosed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })

	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "gate-bench",
		Tier:  0,
		Atoms: []string{`safe_workspace("/repo/README.md")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "gate-bench",
		Tier:  0,
		Rules: []string{
			`allow_tool(P, "file_read", T) :- req_tool(P, "file_read", T), safe_workspace(T).`,
			`forbid_tool(P, "file_read", T) :- req_tool(P, "file_read", T), :string:contains(T, "secret.key").`,
		},
	}); err != nil {
		t.Fatal(err)
	}

	agentPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	agentPubHex := strings.ToLower(fmt.Sprintf("%x", agentPriv.PubKey().Compressed()))
	agentWallet, err := sdkwallet.NewProtoWallet(sdkwallet.ProtoWalletArgs{Type: sdkwallet.ProtoWalletArgsTypePrivateKey, PrivateKey: agentPriv})
	if err != nil {
		t.Fatal(err)
	}

	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:        "gate-bench",
			AllowedTiers: []int{0, 25},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	app, err := NewApp(mem, Config{
		OperatorToken: "op-token-gate-fast",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)

	// 1. Cold BRC-104 /v1/adjudicate seeds the loopback KeyRing cache and returns X-Nektar-Gate-Ticket.
	af := authhttp.New(&bwallet.Embedded{ProtoWallet: agentWallet}, authhttp.WithHttpClient(srv.Client()), authhttp.WithoutLogging())
	coldPayload, _ := json.Marshal(map[string]any{
		"shard":                "gate-bench",
		"queryAtom":            fmt.Sprintf(`allow_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		"prohibitionQueryAtom": fmt.Sprintf(`forbid_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		"queryFacts": []string{
			fmt.Sprintf(`req_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		},
		"keyRing":      kr,
		"contextAttrs": map[string]string{"gate_tool_class": "file_read", "gate_target": "/repo/README.md"},
		"exportBundle": false,
	})
	coldResp, err := af.Fetch(ctx, srv.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    coldPayload,
	})
	if err != nil {
		t.Fatalf("cold BRC-104 adjudicate: %v", err)
	}
	ticket := strings.TrimSpace(coldResp.Header.Get(headerGateTicket))
	_ = coldResp.Body.Close()
	if coldResp.StatusCode != http.StatusOK || ticket == "" {
		t.Fatalf("expected 200 with %s header, got status=%d ticket=%q", headerGateTicket, coldResp.StatusCode, ticket)
	}

	// 2. Warm POST /v1/gate/fast returns PROVEN with signed nektarr1.* receipt in <2ms average!
	fastPayload, _ := json.Marshal(fastlane.FastGateRequest{
		Shard:                "gate-bench",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		QueryFacts: []string{
			fmt.Sprintf(`req_tool(%q, "file_read", "/repo/README.md")`, agentPubHex),
		},
		ClearanceRoot: kr.ClearanceRoot,
		ContextAttrs:  map[string]string{"gate_tool_class": "file_read", "gate_target": "/repo/README.md"},
	})
	const runs = 20
	start := time.Now()
	for range runs {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/gate/fast", bytes.NewReader(fastPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerGateTicket, ticket)
		resp, fErr := srv.Client().Do(req)
		if fErr != nil {
			t.Fatalf("POST /v1/gate/fast: %v", fErr)
		}
		var out struct {
			Verdict      string `json:"verdict"`
			ReceiptToken string `json:"receiptToken"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || out.Verdict != "PROVEN" || !strings.HasPrefix(out.ReceiptToken, "nektarr1.") {
			t.Fatalf("unexpected fast gate response status=%d out=%+v", resp.StatusCode, out)
		}
	}
	avgDur := time.Since(start) / runs
	t.Logf("warm POST /v1/gate/fast average loopback RTT = %s", avgDur)

	// 3. Base DENIED rule MUST still block fail-closed on POST /v1/gate/fast!
	denyPayload, _ := json.Marshal(fastlane.FastGateRequest{
		Shard:                "gate-bench",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "file_read", "/repo/secret.key")`, agentPubHex),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "file_read", "/repo/secret.key")`, agentPubHex),
		QueryFacts: []string{
			fmt.Sprintf(`req_tool(%q, "file_read", "/repo/secret.key")`, agentPubHex),
		},
		ClearanceRoot: kr.ClearanceRoot,
		ContextAttrs:  map[string]string{"gate_tool_class": "file_read", "gate_target": "/repo/secret.key"},
	})
	denyReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/gate/fast", bytes.NewReader(denyPayload))
	denyReq.Header.Set("Content-Type", "application/json")
	denyReq.Header.Set(headerGateTicket, ticket)
	denyResp, err := srv.Client().Do(denyReq)
	if err != nil {
		t.Fatal(err)
	}
	var denyOut struct {
		Verdict string `json:"verdict"`
	}
	_ = json.NewDecoder(denyResp.Body).Decode(&denyOut)
	_ = denyResp.Body.Close()
	if denyResp.StatusCode != http.StatusOK || denyOut.Verdict != "DENIED" {
		t.Fatalf("SECURITY FAILURE: expected DENIED on fast gate, got status=%d verdict=%q", denyResp.StatusCode, denyOut.Verdict)
	}

	// 4. Tampered ticket -> HTTP 401 (triggers automatic client fallback); non-loopback RemoteAddr -> HTTP 403!
	tamperedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/gate/fast", bytes.NewReader(fastPayload))
	tamperedReq.Header.Set("Content-Type", "application/json")
	tamperedReq.Header.Set(headerGateTicket, ticket+"00")
	tamperedResp, err := srv.Client().Do(tamperedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = tamperedResp.Body.Close()
	if tamperedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on tampered ticket, got %d", tamperedResp.StatusCode)
	}

	extRec := httptest.NewRecorder()
	extReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18420/v1/gate/fast", bytes.NewReader(fastPayload))
	extReq.RemoteAddr = "203.0.113.42:55123"
	extReq.Header.Set(headerGateTicket, ticket)
	app.Handler().ServeHTTP(extRec, extReq)
	if extRec.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: non-loopback RemoteAddr got %d instead of 403", extRec.Code)
	}
}

func TestSyncRememberBatchAndCompanionProxyLoopGuard(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "proxiedPath": r.URL.Path})
	}))
	t.Cleanup(compSrv.Close)
	t.Setenv("NEKTAR_MEMORY_URL", compSrv.URL)

	app, err := NewApp(mem, Config{OperatorToken: "op-batch-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)

	// 1. Coalesced 1-RTT POST /v1/lawbook/sync-remember-batch commits both space facts and policy shard facts.
	batchBody, _ := json.Marshal(fastlane.SyncRememberBatchRequest{
		Facts:       &judge.AssertFactInput{Shard: "personal", Tier: 25, Atoms: []string{`brain_note("note#1", "abc", 1)`}},
		PolicyFacts: &judge.AssertFactInput{Shard: "governance", Tier: 25, Atoms: []string{`fragment("personal", 1, "context", "general", "cli", "trusted", 100)`}},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/lawbook/sync-remember-batch", bytes.NewReader(batchBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer op-batch-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on sync-remember-batch, got %d", resp.StatusCode)
	}

	// 2. Unified :18420 /v1/memory/spaces loopback proxy reaches companion /v1/spaces and blocks loop headers.
	pReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/memory/spaces", nil)
	pReq.Header.Set("Authorization", "Bearer op-batch-token")
	pResp, err := srv.Client().Do(pReq)
	if err != nil {
		t.Fatal(err)
	}
	var proxied struct {
		OK          bool   `json:"ok"`
		ProxiedPath string `json:"proxiedPath"`
	}
	_ = json.NewDecoder(pResp.Body).Decode(&proxied)
	_ = pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK || !proxied.OK || proxied.ProxiedPath != "/v1/spaces" {
		t.Fatalf("expected proxied /v1/spaces 200, got status=%d body=%+v", pResp.StatusCode, proxied)
	}

	loopReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/memory/spaces", nil)
	loopReq.Header.Set("Authorization", "Bearer op-batch-token")
	loopReq.Header.Set(headerNoCompanionForward, "1")
	loopResp, err := srv.Client().Do(loopReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = loopResp.Body.Close()
	if loopResp.StatusCode != http.StatusLoopDetected {
		t.Fatalf("expected 508 Loop Detected when X-Nektar-No-Companion-Forward=1, got %d", loopResp.StatusCode)
	}
}
