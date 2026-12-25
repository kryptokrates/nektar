package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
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
