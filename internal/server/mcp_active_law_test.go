package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestHandoffKeyRevokeCascadesAndRotatesEpoch(t *testing.T) {
	ctx := context.Background()
	opWallet, opPub := newEphemeralProtoWallet(t)

	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPub,
		ToolProfile:    "judge",
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Seed Context Access Level (Tier 25) facts and rule at Epoch 1.
	if _, err := app.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "project-nektar",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`handoff_note("frag-1", "epoch1-ok")`},
	}); err != nil {
		t.Fatalf("AssertFact Epoch 1: %v", err)
	}
	if _, err := app.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "project-nektar",
		Tier:   25,
		Domain: "general",
		Rules:  []string{`can_read_handoff(ID) :- handoff_note(ID, _).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Issue two KeyRings:
	// - krRevoked: epochs 1..5 (will be revoked via clearanceRoot cascade)
	// - krEpoch1Only: epochs 1..1 (remains unrevoked, proving forward secrecy after epoch rotation!)
	krRevoked, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "project-nektar",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing krRevoked: %v", err)
	}
	krEpoch1Only, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "project-nektar",
			MinEpoch:       1,
			MaxEpoch:       1,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing krEpoch1Only: %v", err)
	}

	// Pre-revocation: krRevoked evaluates PROVEN on Epoch 1 Context Access Level.
	preRes, err := app.mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "project-nektar",
		QueryAtom: `can_read_handoff("frag-1")`,
		KeyRing:   krRevoked,
	})
	if err != nil || preRes.Verdict != protocol.VerdictProven {
		t.Fatalf("expected PROVEN before revocation, got res=%+v err=%v", preRes, err)
	}

	// 2. Cascade revocation via POST /v1/clearances/revoke-rotate with direct clearanceRoot (used by nektar-memory).
	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	revBody, _ := json.Marshal(map[string]any{
		"shard":         "project-nektar",
		"clearanceRoot": krRevoked.ClearanceRoot,
	})
	revResp, err := opAF.Fetch(ctx, ts.URL+"/v1/clearances/revoke-rotate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    revBody,
	})
	if err != nil {
		t.Fatalf("POST /v1/clearances/revoke-rotate: %v", err)
	}
	revRaw, _ := io.ReadAll(revResp.Body)
	_ = revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke-rotate HTTP %d: %s", revResp.StatusCode, revRaw)
	}
	var revOut struct {
		NewEpoch          uint64 `json:"newEpoch"`
		RevocationSMTRoot string `json:"revocationSmtRoot"`
		Revoked           bool   `json:"revoked"`
	}
	if err := json.Unmarshal(revRaw, &revOut); err != nil {
		t.Fatalf("decode revoke-rotate: %v", err)
	}
	if !revOut.Revoked || revOut.NewEpoch < 2 || revOut.RevocationSMTRoot == "" {
		t.Fatalf("expected revoked=true, newEpoch>=2, non-empty revocationSmtRoot, got: %s", revRaw)
	}

	// 3. Revoked KeyRing immediately fails closed in RevocationSMT!
	if _, rErr := app.mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "project-nektar",
		QueryAtom: `can_read_handoff("frag-1")`,
		KeyRing:   krRevoked,
	}); rErr == nil {
		t.Fatal("expected revoked KeyRing to fail closed after clearanceRoot revocation")
	}

	// 4. Forward secrecy: new Working-Memory facts sealed at Epoch >= 2 are undecryptable by Epoch-1-only KeyRing!
	if _, err := app.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "project-nektar",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`handoff_note("frag-epoch2", "post-rotation-secret")`},
	}); err != nil {
		t.Fatalf("AssertFact Epoch 2: %v", err)
	}
	postRes, err := app.mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "project-nektar",
		QueryAtom: `can_read_handoff("frag-epoch2")`,
		KeyRing:   krEpoch1Only,
	})
	if err != nil {
		t.Fatalf("Adjudicate with Epoch-1 KeyRing: %v", err)
	}
	if postRes.Verdict != protocol.VerdictUnprovable {
		t.Fatalf("expected UNPROVABLE for Epoch-2 fact evaluated with Epoch-1-bounded KeyRing, got %s", postRes.Verdict)
	}
}

func TestMCPUnifiedNineToolSurfaceAndActiveLawResource(t *testing.T) {
	ctx := context.Background()
	tb := newMECETestToolbox(t, "judge")

	// Mock companion serving the 6 MECE Memory tools over SSE + /v1/spaces/{space}/active-law REST resource.
	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/spaces/project-nektar/active-law" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    true,
				"space": "project-nektar",
				"items": []map[string]any{{
					"space":         "project-nektar",
					"seq":           42,
					"templateKind":  "forbid_cmd",
					"targetPattern": "terraform destroy",
				}},
			})
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		if req.Method == "tools/list" {
			payload := map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "remember", "description": "save fragment"},
						{"name": "recall", "description": "hybrid recall"},
						{"name": "groundedAnswer", "description": "grounded answer"},
						{"name": "spaces", "description": "fragment spaces & view_as"},
						{"name": "hygiene", "description": "hygiene & defense_digest"},
						{"name": "handoff", "description": "handoff & scoped_brain_zip"},
					},
				},
			}
			b, _ := json.Marshal(payload)
			_, _ = w.Write([]byte("event: message\ndata: " + string(b) + "\n\n"))
		}
	}))
	defer compSrv.Close()

	// Rules daemon HTTP server exposing /v1/health and /mcp JSON-RPC over Rules' 3-tool profile.
	judgeTools := tb.ListTools()
	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"network":"main"}`))
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "tools/list" {
			toolsOut := make([]map[string]any, 0, len(judgeTools))
			for _, tl := range judgeTools {
				toolsOut = append(toolsOut, map[string]any{"name": tl.Name, "description": tl.Description})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"tools": toolsOut},
			})
		}
	}))
	defer judgeSrv.Close()

	// 1. Unified stdio bridge exposes STRICTLY the 9 MECE tools (zero owner-only skip-rule/webhook tools).
	var stdout bytes.Buffer
	if err := RunStdioBridgeWithOptions(ctx, StdioBridgeOptions{
		DaemonURL:          judgeSrv.URL,
		CompanionMemoryURL: compSrv.URL,
	}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`+"\n"), &stdout); err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &listResp); err != nil {
		t.Fatalf("decode merged tools/list: %v (%s)", err, stdout.String())
	}
	gotNames := make([]string, 0, len(listResp.Result.Tools))
	for _, tl := range listResp.Result.Tools {
		gotNames = append(gotNames, tl.Name)
	}
	sort.Strings(gotNames)
	wantNine := []string{"adjudicate", "groundedAnswer", "handoff", "hygiene", "recall", "remember", "rules", "spaces", "verify"}
	if strings.Join(gotNames, ",") != strings.Join(wantNine, ",") {
		t.Fatalf("unified MCP surface = %v (count=%d), want strictly 9 MECE tools %v", gotNames, len(gotNames), wantNine)
	}

	// 2. Read dynamic MCP resource `nektar://spaces/project-nektar/active-law` via in-memory MCP transport!
	t.Setenv("NEKTAR_MEMORY_URL", compSrv.URL)
	mcpApp, _ := newTestAuthApp(t, Config{ToolProfile: "judge"})
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := mcpApp.MCP().Connect(ctx, t1, nil); err != nil {
		t.Fatalf("mcpApp.MCP().Connect: %v", err)
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "active-law-test-client", Version: "1.0"}, nil)
	sess, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("cli.Connect: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.ReadResource(ctx, &mcp.ReadResourceParams{
		URI: "nektar://spaces/project-nektar/active-law",
	})
	if err != nil || len(res.Contents) == 0 {
		t.Fatalf("ReadResource active-law failed: res=%+v err=%v", res, err)
	}
	var activeLawPayload map[string]any
	if err := json.Unmarshal([]byte(res.Contents[0].Text), &activeLawPayload); err != nil {
		t.Fatalf("decode active-law resource JSON: %v (%s)", err, res.Contents[0].Text)
	}
	if activeLawPayload["ok"] != true || activeLawPayload["space"] != "project-nektar" {
		t.Fatalf("unexpected active-law resource payload: %+v", activeLawPayload)
	}
	if !strings.Contains(res.Contents[0].Text, "terraform destroy") {
		t.Fatalf("expected active-law resource to include promoted fragment gate 'terraform destroy', got: %s", res.Contents[0].Text)
	}
}
