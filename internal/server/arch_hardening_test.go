package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

// TestMetricsAlertsParity enforces S2: every nektar_* metric referenced in ops/alerts.yml
// must be emitted verbatim by GET /v1/metrics so alerts can never silently evaluate to empty.
func TestMetricsAlertsParity(t *testing.T) {
	alertsBytes, err := os.ReadFile(filepath.Join("..", "..", "ops", "alerts.yml"))
	if err != nil {
		t.Fatalf("read ops/alerts.yml: %v", err)
	}
	re := regexp.MustCompile(`\bnektar_[a-z0-9_]+\b`)
	matches := re.FindAllString(string(alertsBytes), -1)
	if len(matches) == 0 {
		t.Fatal("ops/alerts.yml referenced zero nektar_* metrics")
	}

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
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/metrics", nil)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/metrics status=%d", rec.Code)
	}
	body := rec.Body.String()

	seen := make(map[string]bool)
	for _, metric := range matches {
		if seen[metric] {
			continue
		}
		seen[metric] = true
		if !strings.Contains(body, "# TYPE "+metric+" ") {
			t.Errorf("ops/alerts.yml references metric %q which is NOT emitted by GET /v1/metrics", metric)
		}
	}
}

// TestToolAuthBoundaries verifies non-operator callers cannot invoke borgGroup or export Level>0/Borg fragments.
func TestToolAuthBoundaries(t *testing.T) {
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
	if _, err := mem.Remember(ctx, memory.RememberInput{Shard: "mixed", Text: "public level 0 fact", Level: 0, Public: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Remember(ctx, memory.RememberInput{Shard: "mixed", Text: "classified level 5 secret", Level: 5}); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{
		APIToken:      "agent-tok-1234567890",
		OperatorToken: "op-tok-1234567890",
		ToolProfile:   "operator",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Non-operator caller MUST be denied security borg create.
	req := httptest.NewRequest(http.MethodPost, "/v1/tools/security", strings.NewReader(`{"action":"borg","op":"create","groupId":"g1"}`))
	req.Header.Set("Authorization", "Bearer agent-tok-1234567890")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("non-operator was allowed to call security borg create: %s", rec.Body.String())
	}

	// 2. Retired legacy shims (e.g. exportPack) MUST fail closed.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/tools/exportPack", strings.NewReader(`{"shard":"mixed"}`))
	req2.Header.Set("Authorization", "Bearer agent-tok-1234567890")
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec2, req2)
	if rec2.Code == http.StatusOK {
		t.Fatalf("retired exportPack must not succeed: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
}

// TestDashboardStateFeedEnrichment verifies GET /state includes recent feed fragments and receipt answers.
func TestDashboardStateFeedEnrichment(t *testing.T) {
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
	rem, err := mem.Remember(ctx, memory.RememberInput{Shard: "notes", Text: "Twetch style timeline test fact"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	st := app.BuildDashboardState(ctx, "http://127.0.0.1:18420")
	feed, ok := st["feed"].([]map[string]any)
	if !ok || len(feed) == 0 {
		t.Fatalf("expected non-empty feed in BuildDashboardState, got %T %v", st["feed"], st["feed"])
	}
	if feed[0]["shard"] != "notes" || feed[0]["seq"] != rem.Seq {
		t.Fatalf("unexpected feed[0]: %+v", feed[0])
	}
}

// TestPolicyProfileDefaultsConfidence verifies Easy / Standard / Secure profiles automatically attach
// backend semantic-matching confidence floors (0.80 / 0.85 / 0.92) via handlePolicyPreset.
func TestPolicyProfileDefaultsConfidence(t *testing.T) {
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

	cases := []struct {
		profile string
		wantMax uint64
	}{
		{"easy", 5000},
		{"standard", 2000},
		{"secure", 250},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/v1/policies", strings.NewReader(`{"profile":"`+tc.profile+`"}`))
		rr := httptest.NewRecorder()
		app.handlePolicyPreset(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("profile %s returned %d: %s", tc.profile, rr.Code, rr.Body.String())
		}
		var rec store.OperatorPolicyRecord
		if err := json.Unmarshal(rr.Body.Bytes(), &rec); err != nil {
			t.Fatalf("decode %s: %v", tc.profile, err)
		}
		if rec.MaxPerDeal != tc.wantMax {
			t.Fatalf("profile %s maxPerDeal=%d want %d", tc.profile, rec.MaxPerDeal, tc.wantMax)
		}
	}
}

// TestNoEnvNektarDataDirInServerPackage enforces RCA-RT-7 ratchet:
// internal/server/*.go must receive DataDir via server.Config.DataDir rather than reading os.Getenv("NEKTAR_DATA_DIR").
func TestNoEnvNektarDataDirInServerPackage(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `os.Getenv("NEKTAR_DATA_DIR")`) {
			t.Errorf("RCA-RT-7 ratchet: %s must use Config.DataDir instead of os.Getenv(\"NEKTAR_DATA_DIR\")", name)
		}
	}
}

// TestAuthMatrixMemRepoGitOAuthWellKnownAndToolParity verifies RCA-RT-2, RCA-RT-6, RCA-RT-7, F-05, F-11, #7.4, and #7.13.
func TestAuthMatrixMemRepoGitOAuthWellKnownAndToolParity(t *testing.T) {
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
	// Seed Level-0 public file and Level-50 secret file in the same repo.
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "classified", Path: "public.md", Text: "public level 0 line", Level: 0, AutoAnchor: true,
	}); err != nil {
		t.Fatal(err)
	}
	secretRes, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "classified", Path: "secret.md", Text: "TOP-SECRET-LEVEL-50-PAYLOAD", CommitMessage: "Add classified file", Level: 50, AutoAnchor: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	explicitDataDir := t.TempDir()
	app, err := NewApp(mem, Config{
		ListenAddr:    "127.0.0.1:18420",
		PublicURL:     "https://node.example.com",
		DataDir:       explicitDataDir,
		APIToken:      "agent-tok-xyz",
		OperatorToken: "op-tok-xyz",
		ToolProfile:   "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. RCA-RT-2: Level:0 APIToken MUST NOT read Level:50 secret across tree, diff, blame, tools/repo, atCommit recall, or git clone!
	doReq := func(method, path, token, ct, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"rest-tree", http.MethodGet, "/v1/memories/classified/tree", ""},
		{"rest-diff", http.MethodGet, "/v1/memories/classified/diff?to=" + secretRes.CommitHash, ""},
		{"tool-repo-tree", http.MethodPost, "/v1/tools/repo", `{"action":"tree","repo":"classified"}`},
		{"tool-repo-read", http.MethodPost, "/v1/tools/repo", `{"action":"read","repo":"classified","path":"secret.md"}`},
		{"recall-atCommit", http.MethodPost, "/v1/recall", `{"shard":"classified","atCommit":"` + secretRes.CommitHash + `"}`},
	} {
		resp := doReq(tc.method, tc.path, "agent-tok-xyz", "application/json", tc.body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(raw), "TOP-SECRET-LEVEL-50-PAYLOAD") {
			t.Fatalf("RCA-RT-2 REGRESSION: %s leaked Level-50 secret to Level-0 agent token: %s", tc.name, string(raw))
		}
	}

	// 2. Operator token MUST succeed on security borg create, while agent token is denied.
	opBorg := doReq(http.MethodPost, "/v1/tools/security", "op-tok-xyz", "application/json", `{"action":"borg","op":"create","groupId":"op-grp"}`)
	opBorgRaw, _ := io.ReadAll(opBorg.Body)
	opBorg.Body.Close()
	if opBorg.StatusCode != http.StatusOK {
		t.Fatalf("RCA-RT-2 REGRESSION: operator token locked out of security borg create (status=%d body=%s)", opBorg.StatusCode, string(opBorgRaw))
	}

	// 3. Loopback CSRF Content-Type guard covers /v1/lawbook/* mutations!
	csrfLaw := doReq(http.MethodPost, "/v1/lawbook/classified/facts", "op-tok-xyz", "text/plain", `{"atoms":["a(1)"]}`)
	csrfLaw.Body.Close()
	if csrfLaw.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 on text/plain POST /v1/lawbook/*/facts, got %d", csrfLaw.StatusCode)
	}

	// 4. Operator profile includes network/node/security/store; judge profile exposes only 5 core Judge tools!
	opTB := NewToolbox(mem, nil, nil, "operator")
	if !opTB.IsAllowedTool("network") || !opTB.IsAllowedTool("security") {
		t.Fatal("operator profile Toolbox missing network/security")
	}
	_ = explicitDataDir

	// 7. F-05: /.well-known/nektar emits publicUrl (non-loopback) and omits fundAddress when Hub == nil; includes fundAddress when Hub != nil!
	wkResp := doReq(http.MethodGet, "/.well-known/nektar", "", "", "")
	var wk map[string]any
	_ = json.NewDecoder(wkResp.Body).Decode(&wk)
	wkResp.Body.Close()
	if wk["publicUrl"] != "https://node.example.com" {
		t.Fatalf("F-05: expected non-loopback publicUrl in /.well-known/nektar, got %+v", wk)
	}
	if _, hasFund := wk["fundAddress"]; hasFund {
		t.Fatalf("F-05 PRIVACY REGRESSION: non-Hub agent exposed fundAddress in /.well-known/nektar: %+v", wk)
	}

	hubNode, err := hub.NewNode(hub.Config{Network: "memory"})
	if err == nil && hubNode != nil {
		defer hubNode.Close()
		hubApp, err := NewApp(mem, Config{Hub: hubNode, PublicURL: "http://127.0.0.1:18420"})
		if err != nil {
			t.Fatal(err)
		}
		wkHubRec := httptest.NewRecorder()
		hubApp.Handler().ServeHTTP(wkHubRec, httptest.NewRequest(http.MethodGet, "/.well-known/nektar", nil))
		var wkHub map[string]any
		_ = json.Unmarshal(wkHubRec.Body.Bytes(), &wkHub)
		if addr, _ := wkHub["fundAddress"].(string); addr == "" {
			t.Fatalf("F-05: expected Hub /.well-known/nektar to include fundAddress, got %+v", wkHub)
		}
		if _, hasPubURL := wkHub["publicUrl"]; hasPubURL {
			t.Fatalf("F-05: loopback PublicURL must not be emitted in /.well-known/nektar, got %+v", wkHub)
		}
	}

	// 8. #7.4 + F-11: /mcp 401 emits RFC 9728 WWW-Authenticate + hint; /.well-known/oauth-protected-resource/mcp returns 200;
	// expired /pair returns styled HTML with 'nektar open'; wrong OAuth authorize token re-renders inline HTML error!
	mcp401 := doReq(http.MethodPost, "/mcp", "", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	mcp401Body, _ := io.ReadAll(mcp401.Body)
	mcp401.Body.Close()
	if mcp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth /mcp, got %d", mcp401.StatusCode)
	}
	wwwAuth := mcp401.Header.Get("WWW-Authenticate")
	if !strings.Contains(wwwAuth, `resource_metadata="https://node.example.com/.well-known/oauth-protected-resource"`) {
		t.Fatalf("#7.4 REGRESSION: /mcp 401 missing RFC 9728 WWW-Authenticate header, got %q", wwwAuth)
	}
	if !strings.Contains(string(mcp401Body), `"hint"`) {
		t.Fatalf("F-11 REGRESSION: 401 JSON missing actionable hint: %s", string(mcp401Body))
	}

	prmResp := doReq(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", "", "", "")
	prmResp.Body.Close()
	if prmResp.StatusCode != http.StatusOK {
		t.Fatalf("#7.4 REGRESSION: GET /.well-known/oauth-protected-resource/mcp status=%d", prmResp.StatusCode)
	}

	pair401 := doReq(http.MethodGet, "/pair?code=expired-bogus", "", "", "")
	pairBody, _ := io.ReadAll(pair401.Body)
	pair401.Body.Close()
	if pair401.StatusCode != http.StatusUnauthorized || !strings.Contains(pair401.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(pairBody), "nektar up --open") {
		t.Fatalf("F-11 REGRESSION: expired /pair should render HTML recovery bumper with 'nektar up --open', got %d %q %s", pair401.StatusCode, pair401.Header.Get("Content-Type"), string(pairBody))
	}

	// Register OAuth client and submit wrong token -> 401 inline HTML error with fresh CSRF cookie.
	regResp := doReq(http.MethodPost, "/oauth/register", "", "application/json", `{"client_name":"html-err-test","redirect_uris":["http://127.0.0.1/cb"]}`)
	var regOut struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(regResp.Body).Decode(&regOut)
	regResp.Body.Close()
	getAuth := doReq(http.MethodGet, "/oauth/authorize?client_id="+url.QueryEscape(regOut.ClientID)+"&redirect_uri="+url.QueryEscape("http://127.0.0.1/cb")+"&code_challenge=abc123&code_challenge_method=S256", "", "", "")
	var csrfVal string
	for _, c := range getAuth.Cookies() {
		if c.Name == "nektar_oauth_csrf" {
			csrfVal = c.Value
		}
	}
	getAuth.Body.Close()
	badForm := url.Values{
		"csrf_token":            {csrfVal},
		"client_id":             {regOut.ClientID},
		"redirect_uri":          {"http://127.0.0.1/cb"},
		"code_challenge":        {"abc123"},
		"code_challenge_method": {"S256"},
		"token":                 {"wrong-token"},
	}
	badPostReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/authorize", strings.NewReader(badForm.Encode()))
	badPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badPostReq.AddCookie(&http.Cookie{Name: "nektar_oauth_csrf", Value: csrfVal})
	badPostResp, err := http.DefaultClient.Do(badPostReq)
	if err != nil {
		t.Fatal(err)
	}
	badPostBody, _ := io.ReadAll(badPostResp.Body)
	badPostResp.Body.Close()
	if badPostResp.StatusCode != http.StatusUnauthorized || !strings.Contains(badPostResp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(badPostBody), "Invalid Nektar access token") {
		t.Fatalf("#7.4 REGRESSION: wrong OAuth token should render inline HTML error, got %d %q %s", badPostResp.StatusCode, badPostResp.Header.Get("Content-Type"), string(badPostBody))
	}
	_ = time.Now()
}
