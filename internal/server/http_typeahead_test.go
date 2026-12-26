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

func TestRulesSchemaFastPathGuidedSpecAndBundle(t *testing.T) {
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

	// 1. GET /v1/rules/schema serves canonical DNF JSON Schema + UI enums.
	sResp, err := ts.Client().Get(ts.URL + "/v1/rules/schema")
	if err != nil || sResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/rules/schema err=%v status=%v", err, sResp)
	}
	var sMeta ilangpack.SchemaMetadata
	if err := json.NewDecoder(sResp.Body).Decode(&sMeta); err != nil {
		t.Fatal(err)
	}
	_ = sResp.Body.Close()
	if sMeta.Version != ilangpack.UniversalRuleVersion || len(sMeta.Schema) == 0 || len(sMeta.ConditionKinds) != 6 {
		t.Fatalf("unexpected schema metadata: %+v", sMeta)
	}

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

	// 2. Simple one-liner fast-path works offline without AI.
	res := postTypeahead(ilangpack.TypeaheadRequest{Input: "block rm -rf", Space: "personal"})
	if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("unexpected fast-path response: %+v", res)
	}

	// 3. Guided UI structured spec compiles offline with zero AI.
	guided := postTypeahead(ilangpack.TypeaheadRequest{
		Space: "personal",
		Spec: &ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "all_agents", ActionScope: "all_agent_tools",
			ConditionGroups: []ilangpack.UniversalConditionGroup{
				{All: []ilangpack.UniversalCondition{{Kind: "agent_age", Op: "ge", Seconds: 600}}},
			},
		},
	})
	if guided.Status != "card" || guided.Card == nil || len(guided.Card.LawRules) != 3 {
		t.Fatalf("unexpected guided spec response: %+v", guided)
	}

	// 4. Rules bundle export & import.
	plainImport := []byte(`{"format":"nektar-ruleset/v1","space":"project/nektar","plainRules":["block rm -rf","block webhook.site"]}`)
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

	ext := authornlp.NewExtractor(authornlp.DiscoverOptions{
		HomeDir: home, LocalAppData: home, AppData: home,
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
		return []byte(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Protect prod.yaml","subjectScope":"agent","agents":["codex"],"actionScope":"tool_classes","classes":["file_write"],"targets":[{"match":"contains","pattern":"prod.yaml","exclusions":[]}],"limitAmount":0,"currency":"","conditionGroups":[]}`), nil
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
	if err := json.NewDecoder(bResp.Body).Decode(&bEnv); err != nil || !bEnv.OK || bEnv.Inventory.ArmedCount != 2 || bEnv.Inventory.PreferredCLI != "codex" {
		_ = bResp.Body.Close()
		t.Fatalf("unexpected inventory: %+v err=%v", bEnv, err)
	}
	_ = bResp.Body.Close()

	cliBody, _ := json.Marshal(ilangpack.TypeaheadRequest{
		Input: "keep codex from messing with prod.yaml", Space: "personal", InvokeAgent: "codex",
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

func TestConnectedAgentFirstBackendsAndMCPRulesDraft(t *testing.T) {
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

	// 1. MCP rules(action="rule_schema") serves canonical UniversalRuleSpec DNF schema.
	rawMeta, err := app.toolbox.ExecRules(ctx, MCPRulesInput{Action: "rule_schema"})
	if err != nil {
		t.Fatalf("rules(rule_schema) failed: %v", err)
	}
	meta, ok := rawMeta.(ilangpack.SchemaMetadata)
	if !ok || meta.Version != ilangpack.UniversalRuleVersion || len(meta.ConditionKinds) != 6 {
		t.Fatalf("unexpected rule_schema result: %#v", rawMeta)
	}

	// 3. Invalid spec rejected with ERR_INVALID_RULE_SPEC and plain-English fixHint.
	badSpec := json.RawMessage(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Bad age","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"","value":"","seconds":0}]}]}`)
	if _, err := app.toolbox.ExecRules(ctx, MCPRulesInput{Action: "draft_rule", Spec: badSpec}); err == nil || !strings.Contains(err.Error(), "ERR_INVALID_RULE_SPEC") || !strings.Contains(err.Error(), "seconds") {
		t.Fatalf("expected ERR_INVALID_RULE_SPEC with seconds fixHint, got %v", err)
	}

	// 4. Valid spec queues pending draft (never auto-armed).
	goodSpec := json.RawMessage(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Block old creds","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"","value":"","seconds":600}]}]}`)
	rawDraft, err := app.toolbox.ExecRules(ctx, MCPRulesInput{Action: "draft_rule", Spec: goodSpec})
	if err != nil {
		t.Fatalf("rules(draft_rule, spec) failed: %v", err)
	}
	draftResp, ok := rawDraft.(map[string]any)
	if !ok || draftResp["ok"] != true || draftResp["spec"] == nil {
		t.Fatalf("unexpected draft_rule response: %#v", rawDraft)
	}
	rawList, err := app.toolbox.ExecRules(ctx, MCPRulesInput{Action: "list_drafts"})
	if err != nil {
		t.Fatalf("rules(list_drafts) failed: %v", err)
	}
	listResp := rawList.(map[string]any)
	if listResp["count"] != 1 {
		t.Fatalf("expected 1 pending draft, got %#v", listResp)
	}
	if len(mem.ListOwnerCustomRules("")) != 0 {
		t.Fatalf("draft_rule must never auto-arm owner custom rules")
	}

	// 5. strict-readonly profile blocks draft_rule.
	ro := NewToolbox(mem, nil, nil, "strict-readonly")
	if _, err := ro.ExecRules(ctx, MCPRulesInput{Action: "draft_rule", Spec: goodSpec}); err == nil || !strings.Contains(err.Error(), "strict-readonly") {
		t.Fatalf("expected strict-readonly rejection for draft_rule, got %v", err)
	}
}
