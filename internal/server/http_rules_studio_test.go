package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestRulesStudioRoutesEndToEnd(t *testing.T) {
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

	// Record one real gate decision so observe-first impact preview runs over real data.
	if _, err := mem.RecordGateDecision(ctx, judge.GateDecisionEvent{
		Agent: "claude", Allow: true, Space: "personal", ToolClass: "shell", Prefix: "git push --force origin main",
	}); err != nil {
		t.Fatal(err)
	}

	doJSON := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, ts.URL+path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-CSRF", "1")
		resp, doErr := ts.Client().Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. POST /v1/rules/analyze reports impact flip over recorded gate event!
	code, anOut := doJSON(http.MethodPost, "/v1/rules/analyze", map[string]any{
		"space": "personal",
		"spec": ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "agent", Agents: []string{"claude"},
			ActionScope: "tool_classes", Classes: []string{"shell"},
			Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "git push --force"}},
		},
	})
	if code != http.StatusOK || anOut["valid"] != true {
		t.Fatalf("POST /v1/rules/analyze failed: code=%d out=%+v", code, anOut)
	}
	impact, _ := anOut["impact"].(map[string]any)
	if impact == nil || impact["total"] != float64(1) || impact["changed"] != float64(1) || impact["newlyDenied"] != float64(1) {
		t.Fatalf("expected impact replay to flip 1 recorded event to DENIED, got %+v", impact)
	}

	// 2. POST /v1/rules/simulate evaluates untrusted write to soul/soul.md -> DENIED (Public baseline).
	code, simOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event": map[string]any{
			"actor": "untrusted", "actionClass": "memory_write", "target": "soul/soul.md", "space": "personal", "untrusted": true,
		},
	})
	if code != http.StatusOK || simOut["verdict"] != "DENIED" || simOut["winnerZone"] != "public" {
		t.Fatalf("POST /v1/rules/simulate failed: code=%d out=%+v", code, simOut)
	}

	// 3. POST/GET/DELETE /v1/rules/watches round-trip cleanly + IssuerSeq untouched by simulate/watches.
	seqBefore := mem.GetIssuerTransparencyHead().Seq
	_ = doJSON
	code, cwOut := doJSON(http.MethodPost, "/v1/rules/watches", map[string]any{
		"label":  "Untrusted blocked from soul/soul.md",
		"expect": "DENIED",
		"event":  map[string]any{"actor": "untrusted", "actionClass": "memory_write", "target": "soul/soul.md", "space": "personal", "untrusted": true},
	})
	if code != http.StatusCreated || cwOut["passed"] != float64(1) || cwOut["total"] != float64(1) {
		t.Fatalf("POST /v1/rules/watches failed: code=%d out=%+v", code, cwOut)
	}
	if got := mem.GetIssuerTransparencyHead().Seq; got != seqBefore {
		t.Fatalf("simulate/watches mutated IssuerSeq: before=%d after=%d", seqBefore, got)
	}
	wMap, _ := cwOut["watch"].(map[string]any)
	wid, _ := wMap["id"].(string)
	code, delOut := doJSON(http.MethodDelete, "/v1/rules/watches/"+wid, nil)
	if code != http.StatusOK || delOut["total"] != float64(0) {
		t.Fatalf("DELETE /v1/rules/watches failed: code=%d out=%+v", code, delOut)
	}

	// 4. Public ban monotonicity check: Context allow CANNOT override locked Public ban on .env.
	pubCard, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "public", Title: "Lock .env",
		SubjectScope: "all_agents", ActionScope: "tool_classes", Classes: []string{"file_write"},
		Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: ".env", Exclusions: []string{".env.example"}}},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard: "safety", Scope: "system", TemplateKind: "tool_classes", TargetPattern: ".env",
		Prose: "Lock .env", ILangSource: pubCard.ILangSource,
	}); err != nil {
		t.Fatal(err)
	}
	allowCard, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "allow", IsRule: true, Zone: "context", Title: "Allow Claude .env",
		SubjectScope: "agent", Agents: []string{"claude"}, ActionScope: "tool_classes", Classes: []string{"file_write"},
		Targets: []ilangpack.UniversalTargetMatch{{Match: "exact", Pattern: ".env"}},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard: "personal", Scope: "space", Agent: "claude", TemplateKind: "tool_classes", TargetPattern: ".env",
		Prose: "Allow Claude .env", ILangSource: allowCard.ILangSource,
	}); err != nil {
		t.Fatal(err)
	}
	code, ovOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event": map[string]any{"actor": "claude", "actionClass": "file_write", "target": ".env", "space": "personal"},
	})
	if code != http.StatusOK || ovOut["verdict"] != "DENIED" || ovOut["winnerZone"] != "public" || ovOut["blockedOverrideId"] == "" {
		t.Fatalf("expected locked Public DENIED with blockedOverrideId, got code=%d out=%+v", code, ovOut)
	}
	code, ownOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event": map[string]any{"actor": "owner", "actionClass": "file_write", "target": ".env", "space": "personal"},
	})
	if code != http.StatusOK || ownOut["verdict"] != "PROVEN" || ownOut["winnerZone"] != "owner" {
		t.Fatalf("expected owner exempt PROVEN, got code=%d out=%+v", code, ownOut)
	}

	// 5. arXiv:2506.13246v1 3-valued verdicts + TruthNote + Strict vs Guardrail posture.
	code, hermOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event": map[string]any{"actor": "hermes", "actionClass": "shell", "target": "git status", "space": "personal"},
	})
	if code != http.StatusOK || hermOut["verdict"] != "UNPROVABLE" || hermOut["effectiveMode"] != "strict" || hermOut["effectiveOutcome"] != "block_strict_unprovable" || hermOut["truthNote"] == "" {
		t.Fatalf("expected hermes UNPROVABLE + strict block_strict_unprovable + truthNote, got code=%d out=%+v", code, hermOut)
	}
	code, dayOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event": map[string]any{"actor": "claude", "actionClass": "shell", "target": "git status", "space": "personal"},
	})
	if code != http.StatusOK || dayOut["verdict"] != "UNPROVABLE" || dayOut["effectiveMode"] != "guardrail" || dayOut["effectiveOutcome"] != "pass_unverified" {
		t.Fatalf("expected claude UNPROVABLE + guardrail pass_unverified, got code=%d out=%+v", code, dayOut)
	}

	// 6. shellcanon AST compound command decomposition + draftGrant allow_tool simulation & crown-jewel refusal.
	code, astOut := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event":      map[string]any{"actor": "hermes", "actionClass": "shell", "target": "git status && rm -rf /", "space": "personal"},
		"draftGrant": map[string]any{"agent": "hermes", "space": "personal", "toolClass": "shell", "prefix": "git status"},
	})
	subs, _ := astOut["subActions"].([]any)
	if code != http.StatusOK || len(subs) < 2 {
		t.Fatalf("expected shellcanon subActions decomposition on compound shell command, got code=%d out=%+v", code, astOut)
	}
	code, grantSim := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event":      map[string]any{"actor": "hermes", "actionClass": "shell", "target": "git status", "space": "personal"},
		"draftGrant": map[string]any{"agent": "hermes", "space": "personal", "toolClass": "shell", "prefix": "git status"},
	})
	if code != http.StatusOK || grantSim["verdict"] != "PROVEN" || grantSim["effectiveOutcome"] != "allow_proven" {
		t.Fatalf("expected draftGrant on git status to derive PROVEN allow_proven, got code=%d out=%+v", code, grantSim)
	}
	code, crownAn := doJSON(http.MethodPost, "/v1/rules/analyze", map[string]any{
		"space":      "personal",
		"allowGrant": map[string]any{"agent": "claude", "space": "personal", "toolClass": "file_read", "prefix": ".env"},
	})
	if code != http.StatusOK || crownAn["valid"] != false {
		t.Fatalf("expected crown-jewel allowGrant on .env to be rejected, got code=%d out=%+v", code, crownAn)
	}

	// 7. Vault slash subpath draftSpec require_approval + segment-boundary isolation (aws/prod/* vs aws/prod_test/*).
	vaultApprovalDraft := ilangpack.UniversalRuleSpec{
		Effect: "require_approval", IsRule: true, Zone: "context", Space: "personal",
		SubjectScope: "all_agents", ActionScope: "doors",
		Targets: []ilangpack.UniversalTargetMatch{{Match: "prefix", Pattern: "aws/prod/*"}},
	}
	code, prodSim := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event":     map[string]any{"actor": "claude", "actionScope": "doors", "actionClass": "door_unlock", "target": "aws/prod/STRIPE_KEY", "space": "personal"},
		"draftSpec": vaultApprovalDraft,
	})
	if code != http.StatusOK || prodSim["effectiveOutcome"] != "require_approval" || prodSim["winnerRuleId"] != "_draft_spec" {
		t.Fatalf("expected aws/prod/STRIPE_KEY matched by _draft_spec require_approval, got code=%d out=%+v", code, prodSim)
	}
	code, sibSim := doJSON(http.MethodPost, "/v1/rules/simulate", map[string]any{
		"event":     map[string]any{"actor": "claude", "actionScope": "doors", "actionClass": "door_unlock", "target": "aws/prod_test/STRIPE_KEY", "space": "personal"},
		"draftSpec": vaultApprovalDraft,
	})
	if code != http.StatusOK || sibSim["verdict"] != "UNPROVABLE" || sibSim["winnerRuleId"] == "_draft_spec" {
		t.Fatalf("expected sibling aws/prod_test/STRIPE_KEY not to match _draft_spec aws/prod/*, got code=%d out=%+v", code, sibSim)
	}
}
