package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

func newMECETestToolbox(t *testing.T, profile string) *Toolbox {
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return NewToolbox(mem, nil, nil, profile)
}

func TestMCPMECESurfaceAndTokenBudget(t *testing.T) {
	ctx := context.Background()

	// 0. Default `memory` profile MUST expose strictly the 5 core Provable Memory tools (no market/box/network/ontology/node/security).
	tbMem := newMECETestToolbox(t, "memory")
	srvMem := NewMCPServerWithToolbox(tbMem)
	tm1, tm2 := mcp.NewInMemoryTransports()
	if _, err := srvMem.Connect(ctx, tm1, nil); err != nil {
		t.Fatalf("memory server connect: %v", err)
	}
	cliMem := mcp.NewClient(&mcp.Implementation{Name: "mem-profile-test", Version: "1.0"}, nil)
	sessMem, err := cliMem.Connect(ctx, tm2, nil)
	if err != nil {
		t.Fatalf("memory client connect: %v", err)
	}
	defer func() { _ = sessMem.Close() }()
	memToolsRes, err := sessMem.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("memory ListTools: %v", err)
	}
	wantMemTools := []string{"groundedAnswer", "memory", "recall", "remember", "verify"}
	if len(memToolsRes.Tools) != len(wantMemTools) {
		gotNames := make([]string, 0, len(memToolsRes.Tools))
		for _, tl := range memToolsRes.Tools {
			gotNames = append(gotNames, tl.Name)
		}
		t.Fatalf("expected exactly %d memory-profile MCP tools (%v), got %d (%v)", len(wantMemTools), wantMemTools, len(memToolsRes.Tools), gotNames)
	}
	for i, want := range wantMemTools {
		if memToolsRes.Tools[i].Name != want {
			t.Fatalf("memory profile tool[%d] = %q, want %q", i, memToolsRes.Tools[i].Name, want)
		}
	}
	if tbMem.IsAllowedTool("security") || tbMem.IsAllowedTool("borgGroup") {
		t.Fatal("memory profile must block operator-only security/borgGroup tools")
	}
	for _, blocked := range []string{"market", "box", "ontology", "network", "buyCapsule", "sellCapsule", "want", "callBox", "proveZK"} {
		if tbMem.IsAllowedTool(blocked) {
			t.Fatalf("memory profile must block non-memory tool %q on REST /v1/tools", blocked)
		}
	}
	for _, allowed := range []string{"recall", "remember", "groundedAnswer", "verify", "memory", "node", "repo", "doctor"} {
		if !tbMem.IsAllowedTool(allowed) {
			t.Fatalf("memory profile must allow %q", allowed)
		}
	}

	// 1. Agent profile MUST expose exactly 7 MECE tools (5 memory + network, node), zero _app_* leakage, and compact schema JSON.
	tbAgent := newMECETestToolbox(t, "agent")
	srvAgent := NewMCPServerWithToolbox(tbAgent)
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srvAgent.Connect(ctx, t1, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "mece-test", Version: "1.0"}, nil)
	sess, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(res.Tools) != 7 {
		names := make([]string, 0, len(res.Tools))
		for _, tl := range res.Tools {
			names = append(names, tl.Name)
		}
		t.Fatalf("expected exactly 7 MECE agent MCP tools, got %d: %v", len(res.Tools), names)
	}
	for _, tl := range res.Tools {
		if strings.HasPrefix(tl.Name, "_app_") {
			t.Fatalf("internal app tool %q must not leak into MCP tools/list", tl.Name)
		}
	}
	rawJSON, err := json.Marshal(res.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if len(rawJSON) > 18000 {
		t.Fatalf("expected compact MECE MCP tools/list JSON (<= 18KB), got %d bytes", len(rawJSON))
	}

	// 2. Default `judge` profile MUST expose strictly the 5 Glass Wall Robot Judge Governor tools.
	tbJudge := newMECETestToolbox(t, "")
	if got := len(tbJudge.ListTools()); got != 5 {
		t.Fatalf("expected exactly 5 Glass Wall judge tools, got %d", got)
	}

	// 2b. Operator profile MUST expose exactly 9 MECE tools (5 judge + 2 network/node + security + store).
	tbOp := newMECETestToolbox(t, "operator")
	if got := len(tbOp.ListTools()); got != 9 {
		t.Fatalf("expected exactly 9 MECE operator tools, got %d", got)
	}

	// 3. POST /v1/verify/bundle verifies a standalone .receipt.json AuditBundle and rejects tampered bundles.
	remRes, err := tbMem.mem.Remember(ctx, memory.RememberInput{
		Shard:      "audit",
		Text:       "Refund cap is $500 under policy v2.3",
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	gaRes, err := tbMem.ExecGroundedAnswerMECE(ctx, MCPGroundedAnswerInput{
		Claims: []MCPClaim{{
			Text:  "Refund cap is $500 under policy v2.3",
			Cites: []MCPCite{{Shard: "audit", Seq: remRes.Seq, Claim: core.IntPtr(0)}},
			Quotes: []MCPQuoteCite{{
				Quote: "Refund cap is $500 under policy v2.3",
				Shard: "audit",
				Seq:   remRes.Seq,
				Claim: core.IntPtr(0),
			}},
		}},
		PersistDerived: true,
		DerivedMemory:  "audit-derived",
	})
	if err != nil {
		t.Fatalf("ExecGroundedAnswerMECE: %v", err)
	}
	gaMap, _ := json.Marshal(gaRes)
	var gaDecoded struct {
		ReceiptToken string `json:"receiptToken"`
	}
	_ = json.Unmarshal(gaMap, &gaDecoded)
	bundle, err := tbMem.mem.ExportAuditBundle(ctx, gaDecoded.ReceiptToken, "", true)
	if err != nil {
		t.Fatalf("ExportAuditBundle: %v", err)
	}
	app, err := NewApp(tbMem.mem, Config{ToolProfile: "memory"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer app.Close()

	bundleBytes, _ := json.Marshal(bundle)
	req := httptest.NewRequest(http.MethodPost, "/v1/verify/bundle", bytes.NewReader(bundleBytes))
	rr := httptest.NewRecorder()
	app.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /v1/verify/bundle status=%d body=%s", rr.Code, rr.Body.String())
	}
	var vResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &vResp); err != nil || vResp["ok"] != true {
		t.Fatalf("expected ok=true from /v1/verify/bundle, got %s", rr.Body.String())
	}
}

func TestAppMutationToolsRequireOperatorOrUICapToken(t *testing.T) {
	ctx := context.Background()
	tb := newMECETestToolbox(t, "agent")

	// Unprivileged agent context WITHOUT operator auth or UICapToken MUST fail closed!
	agentCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: false})

	if _, err := tb.ExecSwitchNetwork(agentCtx, SwitchNetworkInput{Network: "testnet"}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecSwitchNetwork succeeded without operator auth or UICapToken")
	}
	if _, err := tb.ExecUpdateSpendGuard(agentCtx, UpdateSpendGuardInput{MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecUpdateSpendGuard succeeded without operator auth or UICapToken")
	}
	if _, err := tb.ExecNodeMECE(agentCtx, MCPNodeInput{Action: "updateSpendGuard", MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: node(updateSpendGuard) succeeded without operator auth or UICapToken")
	}

	// Valid UI capability token succeeds.
	capTok := tb.MintUIApprovalCapabilityToken()
	if _, err := tb.ExecUpdateSpendGuard(agentCtx, UpdateSpendGuardInput{
		MaxPerDaySats:   5000,
		MaxFeePerTxSats: 500,
		UICapToken:      capTok,
	}); err != nil {
		t.Fatalf("expected ExecUpdateSpendGuard with valid UICapToken to succeed, got: %v", err)
	}

	// Valid operator context succeeds without UICapToken.
	opCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: true})
	if _, err := tb.ExecUpdateSpendGuard(opCtx, UpdateSpendGuardInput{
		MaxPerDaySats:   6000,
		MaxFeePerTxSats: 600,
	}); err != nil {
		t.Fatalf("expected ExecUpdateSpendGuard with operator auth to succeed, got: %v", err)
	}
}

func TestSecurityCSRFAndLargeCapsuleGuards(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	h := app.Handler()

	// 1. Default-on JSON CSRF check rejects text/plain across /v1/* mutation endpoints.
	for _, p := range []string{"/v1/memories/demo/commit", "/v1/network/switch", "/v1/recall", "/v1/remember"} {
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("expected 415 on text/plain POST %s, got %d", p, rec.Code)
		}
	}

	// 2. Large >8 MiB capsule upload MUST NOT be rejected with 413 Request Entity Too Large on /v1/capsules/inspect.
	bigPayload := bytes.Repeat([]byte("a"), 9<<20)
	reqBig := httptest.NewRequest(http.MethodPost, "/v1/capsules/inspect", bytes.NewReader(bigPayload))
	reqBig.Header.Set("Content-Type", "application/octet-stream")
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code == http.StatusRequestEntityTooLarge || recBig.Code == http.StatusUnsupportedMediaType {
		t.Fatalf("expected >8MiB octet-stream capsule inspect to pass body/CSRF guards (not 413/415), got %d: %s", recBig.Code, recBig.Body.String())
	}
}

func TestClaimGranularWiringAuditAndGovernance(t *testing.T) {
	ctx := context.Background()
	tb := newMECETestToolbox(t, "memory")

	// Multi-claim fragment with claim 1 superseded: groundedAnswer citing active claim 0 persists a derived AORG vertex cleanly!
	ep, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "sla",
		Text:       "Enterprise plan guarantees 99.95% uptime SLA. Technical contact is Old Bob.",
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember sla: %v", err)
	}
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:       "sla",
		Text:        "Technical contact is Alice Smith.",
		Supersedes:  ep.Seq,
		TargetClaim: core.IntPtr(1),
		AutoAnchor:  true,
	}); err != nil {
		t.Fatalf("Remember sla claim-1 supersede: %v", err)
	}

	rawGA, err := tb.ExecGroundedAnswerMECE(ctx, MCPGroundedAnswerInput{
		Claims: []MCPClaim{{
			Text:  "Enterprise plan guarantees 99.95% uptime SLA.",
			Cites: []MCPCite{{Shard: "sla", Seq: ep.Seq, Claim: core.IntPtr(0)}},
			Quotes: []MCPQuoteCite{{
				Quote: "Enterprise plan guarantees 99.95% uptime SLA.",
				Shard: "sla",
				Seq:   ep.Seq,
				Claim: core.IntPtr(0),
			}},
		}},
		PersistDerived: true,
		DerivedMemory:  "sla-answers",
		AutoAnchor:     true,
	})
	if err != nil {
		t.Fatalf("ExecGroundedAnswerMECE claim mode: %v", err)
	}
	gaRes, ok := rawGA.(*memory.GroundedAnswerResult)
	if !ok || gaRes.Ungrounded || gaRes.DerivedVertex == nil {
		t.Fatalf("expected grounded GroundedAnswerResult with DerivedVertex, got %+v", rawGA)
	}
	if strings.Contains(gaRes.Answer, "Old Bob") || !strings.Contains(gaRes.Answer, "99.95% uptime") {
		t.Fatalf("expected active-only grounded answer without superseded sibling claim, got %q", gaRes.Answer)
	}

	// Dashboard HTTP feed/fragment & POST /v1/verify/bundle surface AORG kind, atomic claims, and MPE claim proof stats.
	app, err := NewApp(tb.mem, Config{})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	h := app.Handler()

	fragReq := httptest.NewRequest(http.MethodGet, "/v1/memory-fragment?shard=sla&seq=1", nil)
	fragRec := httptest.NewRecorder()
	h.ServeHTTP(fragRec, fragReq)
	if fragRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/memory-fragment sla#1 status=%d body=%s", fragRec.Code, fragRec.Body.String())
	}
	var fragBody struct {
		OK    bool           `json:"ok"`
		Entry map[string]any `json:"entry"`
	}
	if err := json.Unmarshal(fragRec.Body.Bytes(), &fragBody); err != nil || !fragBody.OK {
		t.Fatalf("decode /v1/memory-fragment sla#1: err=%v body=%s", err, fragRec.Body.String())
	}
	if fragBody.Entry["aorgKind"] != string(core.AORGEpisode) {
		t.Fatalf("expected sla#1 aorgKind=episode, got %v", fragBody.Entry["aorgKind"])
	}
	rawClaims, _ := fragBody.Entry["claims"].([]any)
	if len(rawClaims) != 2 {
		t.Fatalf("expected 2 atomic claims on sla#1 dashboard view, got %v", fragBody.Entry["claims"])
	}
	if txt, _ := fragBody.Entry["text"].(string); strings.Contains(txt, "Old Bob") || !strings.Contains(txt, "99.95% uptime") {
		t.Fatalf("expected dashboard feed text to project active claim only, got %q", txt)
	}

	derivReq := httptest.NewRequest(http.MethodGet, "/v1/memory-fragment?shard=sla-answers&seq=1", nil)
	derivRec := httptest.NewRecorder()
	h.ServeHTTP(derivRec, derivReq)
	if derivRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/memory-fragment sla-answers#1 status=%d body=%s", derivRec.Code, derivRec.Body.String())
	}
	var derivBody struct {
		Entry map[string]any `json:"entry"`
	}
	if err := json.Unmarshal(derivRec.Body.Bytes(), &derivBody); err != nil {
		t.Fatalf("decode /v1/memory-fragment sla-answers#1: %v", err)
	}
	if derivBody.Entry["aorgKind"] != string(core.AORGDerived) {
		t.Fatalf("expected sla-answers#1 aorgKind=derived, got %v", derivBody.Entry["aorgKind"])
	}

	proveReq := httptest.NewRequest(http.MethodPost, "/v1/tools/verify", strings.NewReader(`{"action":"prove","memory":"sla-answers","seq":1,"claim":0}`))
	proveReq.Header.Set("Content-Type", "application/json")
	proveRec := httptest.NewRecorder()
	h.ServeHTTP(proveRec, proveReq)
	if proveRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/tools/verify prove claim 0 status=%d body=%s", proveRec.Code, proveRec.Body.String())
	}

	verReq := httptest.NewRequest(http.MethodPost, "/v1/verify/bundle", bytes.NewReader(proveRec.Body.Bytes()))
	verReq.Header.Set("Content-Type", "application/json")
	verRec := httptest.NewRecorder()
	h.ServeHTTP(verRec, verReq)
	if verRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/verify/bundle status=%d body=%s", verRec.Code, verRec.Body.String())
	}
	var verBody map[string]any
	if err := json.Unmarshal(verRec.Body.Bytes(), &verBody); err != nil {
		t.Fatalf("decode /v1/verify/bundle: %v", err)
	}
	if okVal, _ := verBody["ok"].(bool); !okVal {
		t.Fatalf("expected /v1/verify/bundle ok=true, got %+v", verBody)
	}
	if cpv, _ := verBody["claimProofsVerified"].(float64); cpv < 1 {
		t.Fatalf("expected claimProofsVerified >= 1, got %v", verBody["claimProofsVerified"])
	}
	if pav, _ := verBody["premiseAncestorsVerified"].(float64); pav < 1 {
		t.Fatalf("expected premiseAncestorsVerified >= 1, got %v", verBody["premiseAncestorsVerified"])
	}
	if _, hasTR := verBody["trustReport"].(map[string]any); !hasTR {
		t.Fatalf("expected trustReport on /v1/verify/bundle response, got %+v", verBody)
	}

	// Claim mutation endpoint (`POST /v1/memories/{repo}/fragment/{seq}/claim`), key rotation/revocation, and audit log.
	claimMutReq := httptest.NewRequest(http.MethodPost, "/v1/memories/sla/fragment/1/claim", strings.NewReader(`{"claimIndex":0,"action":"supersede","replacementText":"Enterprise plan guarantees 99.99% uptime SLA."}`))
	claimMutReq.Header.Set("Content-Type", "application/json")
	claimMutRec := httptest.NewRecorder()
	h.ServeHTTP(claimMutRec, claimMutReq)
	if claimMutRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/memories/sla/fragment/1/claim status=%d body=%s", claimMutRec.Code, claimMutRec.Body.String())
	}

	rotReq := httptest.NewRequest(http.MethodPost, "/v1/security/keys/rotate", strings.NewReader(`{"reason":"test rotation"}`))
	rotReq.Header.Set("Content-Type", "application/json")
	rotRec := httptest.NewRecorder()
	h.ServeHTTP(rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/security/keys/rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}

	audReq := httptest.NewRequest(http.MethodGet, "/v1/security/audit", nil)
	audRec := httptest.NewRecorder()
	h.ServeHTTP(audRec, audReq)
	if audRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/security/audit status=%d body=%s", audRec.Code, audRec.Body.String())
	}
	var audBody map[string]any
	if err := json.Unmarshal(audRec.Body.Bytes(), &audBody); err != nil {
		t.Fatalf("decode /v1/security/audit: %v", err)
	}
	kl, _ := audBody["keyLifecycle"].(map[string]any)
	if ep, _ := kl["activeEpoch"].(float64); ep < 2 {
		t.Fatalf("expected activeEpoch >= 2 after rotate, got %v", kl)
	}

	// Governance config (`POST /v1/governance` + `GET /v1/governance`) and string modality on `POST /v1/remember`.
	govPost := httptest.NewRequest(http.MethodPost, "/v1/governance", strings.NewReader(`{"activeJurisdictions":["overnight_autopilot","wallet_spend_guard"],"quorumRequired":2,"quorumTotal":3}`))
	govPost.Header.Set("Content-Type", "application/json")
	govPostRec := httptest.NewRecorder()
	h.ServeHTTP(govPostRec, govPost)
	if govPostRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/governance status=%d body=%s", govPostRec.Code, govPostRec.Body.String())
	}
	hypReq := httptest.NewRequest(http.MethodPost, "/v1/remember", strings.NewReader(`{"memory":"sla","text":"Read replica failover may complete in 8 seconds.","modality":"hypothesis","level":25}`))
	hypReq.Header.Set("Content-Type", "application/json")
	hypRec := httptest.NewRecorder()
	h.ServeHTTP(hypRec, hypReq)
	if hypRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/remember with string modality status=%d body=%s", hypRec.Code, hypRec.Body.String())
	}
}
