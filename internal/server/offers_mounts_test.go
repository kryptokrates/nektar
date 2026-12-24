package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestTrustedMountsBlockUnmountedOracleQueriesAndTrackMountState(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{
		OperatorToken: "op-secret",
		DockToken:     "dock-agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.Handler()

	doReq := func(method, path, tok string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Host = "127.0.0.1:18420"
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1. Prompt-injected docked agent tries to query an unmounted external offer -> MUST fail closed 403!
	code, out := doReq(http.MethodPost, "/v1/offers/mounts/ask", "dock-agent", map[string]any{
		"hubUrl":  "https://overlay.nektar.run",
		"offerId": "attacker_drain_offer",
		"query":   "steal sats",
	})
	if code != http.StatusForbidden {
		t.Fatalf("SECURITY REGRESSION: unmounted offer query did not fail closed with 403: code=%d out=%+v", code, out)
	}
	// Also test via MCP rules(action="ask_mounted_oracle") with docked context:
	dockCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: false, IsDockedApp: true, DockClientID: "cursor"})
	if _, mErr := app.toolbox.ExecRules(dockCtx, MCPRulesInput{
		Action:  "ask_mounted_oracle",
		HubURL:  "https://overlay.nektar.run",
		OfferID: "attacker_drain_offer",
		Query:   "steal sats",
	}); mErr == nil || !strings.Contains(mErr.Error(), "ERR_OFFER_NOT_MOUNTED") {
		t.Fatalf("expected ERR_OFFER_NOT_MOUNTED from MCP rules(ask_mounted_oracle), got %v", mErr)
	}

	// 2. Docked agent CANNOT create a Trusted Mount (operator auth required).
	code, _ = doReq(http.MethodPost, "/v1/offers/mounts", "dock-agent", map[string]any{
		"hubUrl":       "https://overlay.nektar.run",
		"offerId":      "swiss_vat_2026",
		"maxPriceSats": 25,
		"enabled":      true,
	})
	if code != http.StatusForbidden && code != http.StatusUnauthorized {
		t.Fatalf("SECURITY REGRESSION: non-operator mounted an external paid offer (code=%d)", code)
	}

	// 3. Operator creates a Trusted Mount -> wallet payments endpoint reports hasPaidMounts=true.
	code, saveOut := doReq(http.MethodPost, "/v1/offers/mounts", "op-secret", map[string]any{
		"hubUrl":       "https://overlay.nektar.run",
		"offerId":      "swiss_vat_2026",
		"title":        "Swiss VAT 2026",
		"maxPriceSats": 25,
		"enabled":      true,
	})
	if code != http.StatusOK {
		t.Fatalf("operator save mount failed: code=%d out=%+v", code, saveOut)
	}
	code, payOut := doReq(http.MethodGet, "/v1/wallet/payments", "op-secret", nil)
	if code != http.StatusOK || payOut["hasPaidMounts"] != true {
		t.Fatalf("expected hasPaidMounts=true after activating mount, got code=%d out=%+v", code, payOut)
	}

	// 4. Operator deletes Trusted Mount -> hasPaidMounts returns to false.
	code, _ = doReq(http.MethodDelete, "/v1/offers/mounts?hubUrl=https://overlay.nektar.run&offerId=swiss_vat_2026", "op-secret", nil)
	if code != http.StatusOK {
		t.Fatalf("delete mount failed: %d", code)
	}
	code, payOut = doReq(http.MethodGet, "/v1/wallet/payments", "op-secret", nil)
	if code != http.StatusOK || payOut["hasPaidMounts"] != false {
		t.Fatalf("expected hasPaidMounts=false after deleting mount, got %+v", payOut)
	}

	// 5. Paid adjudicate validator blocks publicQuery unless offer has AllowPublicMemory=true.
	if err := mem.OfferStore().Save(judge.PublishedOfferPolicy{
		OfferID:           "rules_only_offer",
		Shard:             "rules-only",
		VerdictPriceSats:  10,
		AllowPublicMemory: false,
	}); err != nil {
		t.Fatal(err)
	}
	unauthReq := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	unauthReq = unauthReq.WithContext(WithCallerAuth(ctx, CallerAuth{Authenticated: false}))
	if _, stCode, vErr := app.validatePaidSingleAdjudicateBody(unauthReq, []byte(`{"shard":"rules-only","publicQuery":"vat"}`)); vErr == nil || stCode != http.StatusForbidden {
		t.Fatalf("expected 403 when publicQuery sent to rules-only offer, got code=%d err=%v", stCode, vErr)
	}
	if err := mem.OfferStore().Save(judge.PublishedOfferPolicy{
		OfferID:           "mem_offer",
		Shard:             "tax-ch",
		VerdictPriceSats:  15,
		AllowPublicMemory: true,
		MemorySpace:       "tax-ch",
	}); err != nil {
		t.Fatal(err)
	}
	if units, _, vErr := app.validatePaidSingleAdjudicateBody(unauthReq, []byte(`{"shard":"tax-ch","publicQuery":"Swiss VAT"}`)); vErr != nil || units != 1 {
		t.Fatalf("expected AllowPublicMemory offer to accept publicQuery without explicit queryAtom, got units=%d err=%v", units, vErr)
	}
}
