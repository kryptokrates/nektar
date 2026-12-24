package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
)

func TestRenderEndpointEnforcesVerifiedAuditBundleSection18(t *testing.T) {
	ctx := context.Background()
	app, _ := newTestAuthApp(t, Config{})
	svc := app.mem
	mux := app.Handler()

	// 1. Raw caller-supplied provenAssertions without a verified AuditBundle MUST be rejected (HTTP 400).
	rawBody, _ := json.Marshal(map[string]any{
		"provenAssertions": []protocol.CanonicalAssertion{{
			ID: "FAKE-1", Subject: "Alice", SubjectType: "person", Predicate: "tx_limit", Object: "999999", ObjectType: "value", Polarity: "affirmative",
		}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("SECURITY FAILURE: expected HTTP 400 when /v1/render called without AuditBundle, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Seed a real Law Book and run Adjudicate to produce an authentic AuditBundle.
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: "rend",
		Atoms: []string{`approved("alice")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "rend",
		Rules:  []string{`allow_access(X) :- approved(X).`},
		Anchor: true,
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}
	adj, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "rend",
		QueryAtom: `allow_access("alice")`,
	})
	if err != nil || adj.Bundle == nil {
		t.Fatalf("Adjudicate: adj=%+v err=%v", adj, err)
	}

	// 2. Tampered AuditBundle MUST be rejected fail-closed (HTTP 403).
	tampered := *adj.Bundle
	tampered.Receipt.Answer = "PROVEN: allow_access(\"mallory\")"
	badBody, _ := json.Marshal(map[string]any{"bundle": &tampered, "allowUnanchored": true, "offlineStructural": true})
	req = httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: expected HTTP 403 for tampered AuditBundle on /v1/render, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Authentic verified AuditBundle + valid PresentationPlan -> HTTP 200 with signed §18 OutputDAG!
	lifted, _ := render.GroundAtomToAssertion(`allow_access("alice")`, "rend")
	goodBody, _ := json.Marshal(map[string]any{
		"bundle":            adj.Bundle,
		"allowUnanchored":   true,
		"offlineStructural": true,
		"plan": &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Heading: "Authorization Verdict",
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "Based on the verified record:"},
					{Kind: "assertion", AssertionID: lifted.ID},
				},
			}},
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 for verified AuditBundle on /v1/render, got %d body=%s", rec.Code, rec.Body.String())
	}
	var out render.CompiledOutput
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode CompiledOutput: %v", err)
	}
	if out.Mode != render.ModeSlotCompiled || out.OutputDAG == nil || out.OutputDAG.TimestampMS <= 0 || out.OutputDAG.SignatureHex == "" {
		t.Fatalf("expected slot_compiled output with timestamped signed §18 OutputDAG, got %+v", out)
	}
	if err := render.VerifyOutputDAG(out.OutputDAG, &adj.Bundle.Receipt.Derivations[0], out.OutputDigest); err != nil {
		t.Fatalf("VerifyOutputDAG on /v1/render output failed: %v", err)
	}
}
