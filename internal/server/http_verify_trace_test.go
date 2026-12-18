package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
)

func TestVerifyInspectorHTMLAndXSSAndAuthRedaction(t *testing.T) {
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{
		VerifyBaseURL: "http://127.0.0.1:18420/v1/verify",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Save a private fragment containing an XSS probe payload.
	f1, err := mem.Remember(ctx, judge.RememberInput{
		Shard: "sec",
		Path:  "notes/xss.md",
		Text:  "Secret port 5439 <script>alert(1)</script> configured.",
		Level: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.AnchorShard(ctx, "sec"); err != nil {
		t.Fatal(err)
	}

	ga, err := mem.GroundedAnswer(ctx, judge.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Secret port 5439 <script>alert(1)</script> configured.",
			Cites: []reasoning.FragmentRef{{Shard: "sec", Seq: f1.Seq}},
		}},
	})
	if err != nil || ga.Ungrounded {
		t.Fatalf("GroundedAnswer failed: err=%v ga=%+v", err, ga)
	}

	app, err := NewApp(mem, Config{
		APIToken:      "read-tok",
		OperatorToken: "op-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Unauthenticated JSON & HTML MUST redact private receipt plaintext, sources, and spans.
	reqUnauth, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/verify/"+ga.ReceiptToken, nil)
	reqUnauth.Header.Set("Accept", "application/json")
	respUnauth, err := http.DefaultClient.Do(reqUnauth)
	if err != nil {
		t.Fatal(err)
	}
	defer respUnauth.Body.Close()
	bodyUnauth, _ := io.ReadAll(respUnauth.Body)
	if strings.Contains(string(bodyUnauth), "5439") || strings.Contains(string(bodyUnauth), "alert(1)") {
		t.Fatalf("unauthenticated /v1/verify leaked private fragment plaintext: %s", string(bodyUnauth))
	}

	// 2. Browser Accept: text/html on GET /v1/verify/{tok} renders a self-contained local HTML status card without leaking private text.
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reqHTML, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/verify/"+ga.ReceiptToken, nil)
	reqHTML.Header.Set("Accept", "text/html")
	reqHTML.Header.Set("Authorization", "Bearer op-tok")
	respHTML, err := noRedir.Do(reqHTML)
	if err != nil {
		t.Fatal(err)
	}
	defer respHTML.Body.Close()
	htmlBytes, _ := io.ReadAll(respHTML.Body)
	if respHTML.StatusCode != http.StatusOK || !strings.Contains(string(htmlBytes), ga.ReceiptToken) {
		t.Fatalf("expected 200 local HTML receipt card, got status=%d body=%q", respHTML.StatusCode, string(htmlBytes))
	}
	if strings.Contains(string(htmlBytes), "5439") || strings.Contains(string(htmlBytes), "alert(1)") {
		t.Fatalf("local HTML verify card leaked private fragment plaintext: %s", string(htmlBytes))
	}

	// 3. Authenticated JSON on GET /v1/verify/{tok} returns verified receipt without HTML injection.
	reqJSON, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/verify/"+ga.ReceiptToken, nil)
	reqJSON.Header.Set("Accept", "application/json")
	reqJSON.Header.Set("Authorization", "Bearer op-tok")
	respJSON, err := http.DefaultClient.Do(reqJSON)
	if err != nil {
		t.Fatal(err)
	}
	defer respJSON.Body.Close()
	jsonBytes, _ := io.ReadAll(respJSON.Body)
	if respJSON.StatusCode != http.StatusOK || !strings.Contains(string(jsonBytes), `"ok":true`) {
		t.Fatalf("expected valid JSON verify response, status=%d body=%s", respJSON.StatusCode, string(jsonBytes))
	}
	if strings.Contains(string(jsonBytes), "<script>alert(1)</script>") {
		t.Fatalf("expected JSON-escaped script payload, got raw <script> in %s", string(jsonBytes))
	}
}
