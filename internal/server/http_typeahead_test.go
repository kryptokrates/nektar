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

	// 1. Default local RuleStandIn works offline without NEKTAR_DECISION_URL.
	t.Setenv(envDecisionModelURL, "")
	res := postTypeahead(ilangpack.TypeaheadRequest{
		Input: "Never let Hermes run rm -rf or read .env in finance",
		Space: "personal",
	})
	if res.Status != "card" || res.Backend != "RuleStandIn (local)" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("unexpected default typeahead response: %+v", res)
	}

	// 2. Unreachable NEKTAR_DECISION_URL fails safely back to local RuleStandIn without failing the request.
	t.Setenv(envDecisionModelURL, "http://127.0.0.1:1/unreachable")
	resFallback := postTypeahead(ilangpack.TypeaheadRequest{
		Input: "Block deleting backups/",
		Space: "personal",
	})
	if resFallback.Status != "card" || resFallback.TemplateKind != "forbid_delete" || resFallback.Backend != "RuleStandIn (local)" {
		t.Fatalf("expected clean fallback to local RuleStandIn, got %+v", resFallback)
	}
}
