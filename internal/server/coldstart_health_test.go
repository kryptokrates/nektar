package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
)

func TestColdStartHealthEndpointAndVerifyHTML(t *testing.T) {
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
	if _, err := mem.Remember(ctx, memory.RememberInput{Shard: "welcome", Text: "Welcome to Nektar provable memory.", Public: true, AutoAnchor: true}); err != nil {
		t.Fatal(err)
	}
	hubNode, err := hub.NewNode(hub.Config{Network: "memory"})
	if err != nil {
		if !errors.Is(err, hub.ErrHubRequiresUnix) {
			t.Fatal(err)
		}
		hubNode = nil
	} else {
		defer hubNode.Close()
	}
	disc := discovery.New(mem.Base(), nil, nil)
	app, err := NewApp(mem, Config{Hub: hubNode, Discovery: disc})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Health & readiness endpoints return 200 OK.
	for _, ep := range []string{"/v1/health", "/healthz", "/readyz"} {
		hResp, err := http.Get(ts.URL + ep)
		if err != nil || hResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: resp=%v err=%v", ep, hResp, err)
		}
		var hr map[string]any
		_ = json.NewDecoder(hResp.Body).Decode(&hr)
		hResp.Body.Close()
		if hr["ok"] != true {
			t.Fatalf("GET %s expected ok=true, got %+v", ep, hr)
		}
	}

	// 2. GroundedAnswer on welcome shard produces a live verified nektarr1.* receipt.
	frags, err := mem.Recall(ctx, memory.RecallInput{Shard: "welcome", AllowUnanchoredDraft: true})
	if err != nil || len(frags) == 0 {
		t.Fatalf("recall welcome: err=%v count=%d", err, len(frags))
	}
	ga, err := mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  frags[0].Text,
			Cites: []reasoning.FragmentRef{{Shard: "welcome", Seq: frags[0].Seq}},
		}},
	})
	if err != nil || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected live nektarr1.* receipt, got err=%v ga=%+v", err, ga)
	}
	tok := ga.ReceiptToken

	// 3. GET /v1/verify/{tok} with browser Accept: text/html redirects cleanly to https://nektar.run/verify#<tok>.
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/verify/"+tok, nil)
	req.Header.Set("Accept", "text/html")
	vResp, err := noRedir.Do(req)
	if err != nil || vResp.StatusCode != http.StatusFound {
		t.Fatalf("GET /v1/verify HTML redirect failed: resp=%v err=%v", vResp, err)
	}
	vResp.Body.Close()
	if got := vResp.Header.Get("Location"); got != "https://nektar.run/verify#"+tok {
		t.Fatalf("expected redirect to https://nektar.run/verify#<tok>, got %q", got)
	}
}
