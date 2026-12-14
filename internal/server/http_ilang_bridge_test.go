package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/memory"
)

func TestPolicyDAGMergeAndILangRestrictiveAdjudication(t *testing.T) {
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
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

	postJSON := func(path string, body any) (int, []byte) {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-CSRF", "1")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// Seed a basic Law Book rule where agent-1 can spend <= 5000 EUR.
	code, raw := postJSON("/v1/lawbook/finance/facts", memory.AssertFactInput{
		Tier: 25,
		Atoms: []string{
			`entity_role("agent-1", "trader")`,
			`asserted_fact("tx_limit:eur", 5000, 1)`,
			`request_spend("agent-1", "eur", 4500)`,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("seed facts HTTP %d: %s", code, raw)
	}
	code, raw = postJSON("/v1/lawbook/finance/rules", memory.CommitRulesInput{
		Tier: 25,
		Rules: []string{
			`can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), entity_role(A, "trader"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).`,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("seed rules HTTP %d: %s", code, raw)
	}

	// Merge an iLang M5-M8 restrictive hard-stop rule into the active PolicyDAG without wiping permit rules.
	ilangForbid := `forbid(P, A, R) :- requested_action(P, A, R), context_attr("ilang_restrictive", "true").`
	code, raw = postJSON("/v1/policies/dag", memory.CommitPolicyInput{
		Name:  "default",
		Merge: true,
		Rules: []string{ilangForbid},
	})
	if code != http.StatusOK {
		t.Fatalf("merge policy HTTP %d: %s", code, raw)
	}
	var polResp struct {
		OK        bool     `json:"ok"`
		RuleCount int      `json:"ruleCount"`
		Rules     []string `json:"rules"`
	}
	if err := json.Unmarshal(raw, &polResp); err != nil {
		t.Fatal(err)
	}
	if !polResp.OK || polResp.RuleCount < 8 || !slices.Contains(polResp.Rules, ilangForbid) {
		t.Fatalf("expected merged PolicyDAG containing default permits + iLang forbid, got %+v", polResp)
	}

	m8Block := ilangcore.SynthesizeRestrictiveAbortJudgeBlock("M8", "survival_hard_stop")
	m1Block := ilangcore.FormatJudgeBlockFixed(map[string]int64{
		"int": 9500, "cap": 9500, "csq": 9500, "rel": 9500, "cer": 9500,
		"aut": 9500, "rev": 9500, "evd": 9500, "sov": 9500, "ine": 9500, "ext": 9500,
	}, 9500, "routine_trader_spend")

	// 1. M8 ::JUDGE{v5.0} block MUST fail closed with DENIED at Layer A.
	code, raw = postJSON("/v1/adjudicate", memory.AdjudicateInput{
		Shard:           "finance",
		QueryAtom:       `can_spend("agent-1", "eur", 4500)`,
		ILangJudgeBlock: m8Block,
	})
	if code != http.StatusOK {
		t.Fatalf("adjudicate M8 HTTP %d: %s", code, raw)
	}
	var adjResp struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal(raw, &adjResp); err != nil {
		t.Fatal(err)
	}
	if adjResp.Verdict != "DENIED" {
		t.Fatalf("expected M8 restrictive context to return DENIED, got %q (%s)", adjResp.Verdict, raw)
	}

	// 2. Valid M1/M2 ::JUDGE{v5.0} block allows derivable query (PROVEN), and NEVER weakens an underivable query (UNPROVABLE).
	code, raw = postJSON("/v1/adjudicate", memory.AdjudicateInput{
		Shard:           "finance",
		QueryAtom:       `can_spend("agent-1", "eur", 4500)`,
		ILangJudgeBlock: m1Block,
	})
	if code != http.StatusOK {
		t.Fatalf("adjudicate M1 HTTP %d: %s", code, raw)
	}
	_ = json.Unmarshal(raw, &adjResp)
	if adjResp.Verdict != "PROVEN" {
		t.Fatalf("expected valid ::JUDGE query to return PROVEN, got %q", adjResp.Verdict)
	}

	code, raw = postJSON("/v1/adjudicate", memory.AdjudicateInput{
		Shard:           "finance",
		QueryAtom:       `can_spend("agent-1", "eur", 999999)`,
		ILangJudgeBlock: m1Block,
	})
	if code != http.StatusOK {
		t.Fatalf("adjudicate M1 over-limit HTTP %d: %s", code, raw)
	}
	_ = json.Unmarshal(raw, &adjResp)
	if adjResp.Verdict != "UNPROVABLE" {
		t.Fatalf("M1 must never loosen a Mangle limit rule; expected UNPROVABLE, got %q", adjResp.Verdict)
	}

	// 3. Removing the custom iLang forbid rule via merge+removeRules restores normal evaluation cleanly.
	code, raw = postJSON("/v1/policies/dag", memory.CommitPolicyInput{
		Name:        "default",
		Merge:       true,
		RemoveRules: []string{ilangForbid},
	})
	if code != http.StatusOK {
		t.Fatalf("remove policy rule HTTP %d: %s", code, raw)
	}
	polResp = struct {
		OK        bool     `json:"ok"`
		RuleCount int      `json:"ruleCount"`
		Rules     []string `json:"rules"`
	}{}
	_ = json.Unmarshal(raw, &polResp)
	if slices.Contains(polResp.Rules, ilangForbid) || polResp.RuleCount < 7 {
		t.Fatalf("expected iLang forbid removed while keeping default permits, got %+v", polResp)
	}
}
