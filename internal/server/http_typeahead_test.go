package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/authornlp"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestTypeaheadHTTPAndOptionalDecisionEndpointFallback(t *testing.T) {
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
	t.Cleanup(func() { mem.Close() })
	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	postTypeahead := func(payload ilangpack.TypeaheadRequest) ilangpack.TypeaheadResult {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/ilang/typeahead", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-CSRF", "1")
		resp, doErr := ts.Client().Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("HTTP %d: %s", resp.StatusCode, raw)
		}
		var out ilangpack.TypeaheadResult
		if decErr := json.NewDecoder(resp.Body).Decode(&out); decErr != nil {
			t.Fatal(decErr)
		}
		return out
	}

	// 1. Default local CapabilityAST works offline without NEKTAR_DECISION_URL.
	t.Setenv(envDecisionModelURL, "")
	res := postTypeahead(ilangpack.TypeaheadRequest{
		Input: "Never let Hermes run rm -rf or read .env in finance",
		Space: "personal",
	})
	if res.Status != "card" || res.Backend != "CapabilityAST (local)" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("unexpected default typeahead response: %+v", res)
	}

	// 1b. Class-wide conditional sentence ("please block browsing when i have no funds") yields a ready 2-hop card, never raw ::BOUNDARY fallback.
	resBrowse := postTypeahead(ilangpack.TypeaheadRequest{
		Input: "please block browsing when i have no funds",
		Space: "project/nektar",
	})
	if resBrowse.Status != "card" || resBrowse.TemplateKind != "forbid_network" || resBrowse.Card == nil || !resBrowse.Card.ReadyToSave || len(resBrowse.Card.Conditions) == 0 {
		t.Fatalf("expected ready 2-hop forbid_network card for class-wide browsing block, got %+v", resBrowse)
	}

	// 2. Unreachable NEKTAR_DECISION_URL fails safely back to local CapabilityAST without failing the request.
	t.Setenv(envDecisionModelURL, "http://127.0.0.1:1/unreachable")
	resFallback := postTypeahead(ilangpack.TypeaheadRequest{
		Input: "Block deleting backups/",
		Space: "personal",
	})
	if resFallback.Status != "card" || resFallback.TemplateKind != "forbid_delete" || resFallback.Backend != "CapabilityAST (local)" {
		t.Fatalf("expected clean fallback to local CapabilityAST, got %+v", resFallback)
	}
	t.Setenv(envDecisionModelURL, "")

	// 3. Export & Import Rules Bundle (supporting slash spaces like "project/nektar" + plainRules + signed nektar-lawbook/json).
	plainImport := []byte(`{"format":"nektar-ruleset/v1","space":"project/nektar","plainRules":["Never let Hermes run rm -rf or read .env in project/nektar","Block webhook.site for all agents"]}`)
	impReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/rules/bundle/import?space=project%2Fnektar", bytes.NewReader(plainImport))
	impReq.Header.Set("Content-Type", "application/json")
	impReq.Header.Set("X-Nektar-CSRF", "1")
	impResp, err := ts.Client().Do(impReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = impResp.Body.Close() }()
	if impResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(impResp.Body)
		t.Fatalf("import bundle HTTP %d: %s", impResp.StatusCode, raw)
	}
	var impOut struct {
		OK            bool                        `json:"ok"`
		ImportedCount int                         `json:"importedCount"`
		Items         []ilangpack.UnifiedRuleItem `json:"items"`
	}
	if err := json.NewDecoder(impResp.Body).Decode(&impOut); err != nil {
		t.Fatal(err)
	}
	if !impOut.OK || impOut.ImportedCount < 1 || len(impOut.Items) == 0 {
		t.Fatalf("unexpected import response: %+v", impOut)
	}

	expReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/rules/bundle?space=project%2Fnektar", nil)
	expResp, err := ts.Client().Do(expReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = expResp.Body.Close() }()
	expBytes, _ := io.ReadAll(expResp.Body)
	if expResp.StatusCode != http.StatusOK || len(expBytes) == 0 {
		t.Fatalf("export bundle HTTP %d: %s", expResp.StatusCode, expBytes)
	}
	var bundle ilangpack.RulesBundle
	if err := json.Unmarshal(expBytes, &bundle); err != nil || bundle.Format != ilangpack.RulesBundleFormatV1 || len(bundle.CustomRules) == 0 {
		t.Fatalf("invalid exported bundle: err=%v bundle=%+v", err, bundle)
	}
}

func TestAuthorNLPBackendsAndUpgradeRoutes(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	for rel, body := range map[string]string{
		".codex/hooks.json":     `{"hooks":{"PreToolUse":[{"command":"nektar gate -client codex"}]}}`,
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[{"command":"nektar gate -client claude"}]}]}}`,
	} {
		p := filepath.Join(home, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(body), 0o600)
	}
	fakeCodex := filepath.Join(home, "codex.cmd")
	_ = os.WriteFile(fakeCodex, []byte("stub"), 0o600)

	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "gemma3:1b"}}})
		case "/api/chat":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]string{
					"content": `{"isRule":true,"actionKind":"forbid_read","agent":"any bot","scope":"","space":"","targets":[{"kind":"","target":"my Gemini files","exclusions":[]},{"kind":"","target":"my secrets","exclusions":[]}],"conditions":[{"kind":"quorum_signed","connector":"Without","target":"approval","span":"unless i approve first"}],"limitAmount":"","currency":"","roleSpans":{"who":"","cond":["unless i approve first"],"what":["gemini","secrets"],"where":""}}`,
				},
			})
		}
	}))
	defer ollamaSrv.Close()

	ext := authornlp.NewExtractor(authornlp.DiscoverOptions{
		HomeDir:      home,
		LocalAppData: home,
		AppData:      home,
		OllamaURL:    ollamaSrv.URL,
		LMStudioURL:  "http://127.0.0.1:1",
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return fakeCodex, nil
			}
			return "", os.ErrNotExist
		},
	})
	cliCalls := 0
	ext.RunCLI = func(_ context.Context, _ string, bin string, args []string, _ string) ([]byte, error) {
		cliCalls++
		if !strings.Contains(strings.Join(args, " "), "features.hooks=false") {
			t.Fatalf("expected anti-recursion features.hooks=false, got %v", args)
		}
		return []byte(`{"isRule":true,"actionKind":"forbid_write","agent":"codex","scope":"","space":"","targets":[{"kind":"forbid_write","target":"prod.yaml","exclusions":[]}],"conditions":[],"limitAmount":"","currency":"","roleSpans":{"who":"codex","cond":[],"what":["prod.yaml"],"where":""}}`), nil
	}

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
	t.Cleanup(func() { mem.Close() })
	app, err := NewApp(mem, Config{AuthorNLP: ext})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	bResp, err := ts.Client().Get(ts.URL + "/v1/authornlp/backends")
	if err != nil || bResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/authornlp/backends err=%v status=%v", err, bResp)
	}
	var bEnv struct {
		OK        bool                       `json:"ok"`
		Inventory authornlp.BackendInventory `json:"inventory"`
	}
	if err := json.NewDecoder(bResp.Body).Decode(&bEnv); err != nil || !bEnv.OK || bEnv.Inventory.ArmedCount != 2 || bEnv.Inventory.FastLoopbackID != "ollama" || bEnv.Inventory.PreferredCLI != "codex" {
		_ = bResp.Body.Close()
		t.Fatalf("unexpected inventory: %+v err=%v", bEnv, err)
	}
	_ = bResp.Body.Close()

	// Unclear phrase -> PreferLocalAI uses Ollama JSON-Schema extractor and returns ready dual-target card.
	bodyBytes, _ := json.Marshal(ilangpack.TypeaheadRequest{
		Input:         "keep billing spreadsheets private unless i approve first",
		Space:         "personal",
		PreferLocalAI: true,
	})
	taReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/ilang/typeahead", bytes.NewReader(bodyBytes))
	taReq.Header.Set("Content-Type", "application/json")
	taReq.Header.Set("X-Nektar-CSRF", "1")
	taResp, err := ts.Client().Do(taReq)
	if err != nil || taResp.StatusCode != http.StatusOK {
		t.Fatalf("POST typeahead PreferLocalAI err=%v", err)
	}
	var taOut ilangpack.TypeaheadResult
	_ = json.NewDecoder(taResp.Body).Decode(&taOut)
	_ = taResp.Body.Close()
	if taOut.Status != "card" || taOut.Card == nil || !taOut.Card.ReadyToSave || taOut.Backend != "Ollama (gemma3:1b)" {
		t.Fatalf("expected Ollama upgrade card, got %+v", taOut)
	}
	if cliCalls != 0 {
		t.Fatalf("expected 0 CLI calls during PreferLocalAI loopback upgrade, got %d", cliCalls)
	}

	// Explicit InvokeAgent="codex" invokes hooked Codex CLI once with anti-recursion flags.
	cliBody, _ := json.Marshal(ilangpack.TypeaheadRequest{
		Input:       "keep codex from messing with prod.yaml",
		Space:       "personal",
		InvokeAgent: "codex",
	})
	cliReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/ilang/typeahead", bytes.NewReader(cliBody))
	cliReq.Header.Set("Content-Type", "application/json")
	cliReq.Header.Set("X-Nektar-CSRF", "1")
	cliResp, err := ts.Client().Do(cliReq)
	if err != nil || cliResp.StatusCode != http.StatusOK {
		t.Fatalf("POST typeahead InvokeAgent err=%v", err)
	}
	var cliOut ilangpack.TypeaheadResult
	_ = json.NewDecoder(cliResp.Body).Decode(&cliOut)
	_ = cliResp.Body.Close()
	if cliOut.Status != "card" || cliOut.Card == nil || !cliOut.Card.ReadyToSave || cliOut.Card.Agent != "codex" || cliCalls != 1 {
		t.Fatalf("expected Codex CLI upgraded card (cliCalls=1), got %+v calls=%d", cliOut, cliCalls)
	}
}
