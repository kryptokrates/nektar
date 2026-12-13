package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestRobotJudgeReadImportPassesAndPairedVerifyEndpoints(t *testing.T) {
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

	// 1. Seed facts (ground atoms + schema + typed assertion) and a rule.
	code, raw := postJSON("/v1/lawbook/finance/facts", memory.AssertFactInput{
		Tier: 25,
		Atoms: []string{
			`predicate_schema("favourite_phone", "person", "smartphone")`,
			`entity_role("agent-1", "trader")`,
			`asserted_fact("tx_limit:eur", 5000, 1)`,
			`request_spend("agent-1", "eur", 4500)`,
		},
		Assertions: []core.CanonicalAssertion{{
			ID:          "A1",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_phone",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
		Annotation: "Seeded finance facts",
	})
	if code != http.StatusOK {
		t.Fatalf("POST /facts status=%d body=%s", code, raw)
	}
	code, raw = postJSON("/v1/lawbook/finance/rules", memory.CommitRulesInput{
		Tier: 25,
		Rules: []string{
			`can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), entity_role(A, "trader"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).`,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("POST /rules status=%d body=%s", code, raw)
	}

	// 2. GET /v1/lawbook/finance/contents returns unlocked facts, assertions, schemas, and rules.
	resp, err := ts.Client().Get(ts.URL + "/v1/lawbook/finance/contents")
	if err != nil {
		t.Fatal(err)
	}
	var contents memory.LawBookContents
	if err := json.NewDecoder(resp.Body).Decode(&contents); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(contents.Facts) == 0 || len(contents.Rules) == 0 || len(contents.Schemas) == 0 {
		t.Fatalf("expected non-empty contents (facts=%d rules=%d schemas=%d)", len(contents.Facts), len(contents.Rules), len(contents.Schemas))
	}
	if contents.Schemas[0].Predicate != "favourite_phone" || contents.Schemas[0].ObjectType != "smartphone" {
		t.Fatalf("unexpected parsed schema: %+v", contents.Schemas[0])
	}

	// 3. Export .zip -> Import into finance_copy -> Reject tampered .zip fail-closed!
	expResp, err := ts.Client().Get(ts.URL + "/v1/lawbook/finance/export")
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := io.ReadAll(expResp.Body)
	_ = expResp.Body.Close()
	if expResp.StatusCode != http.StatusOK || len(zipBytes) == 0 {
		t.Fatalf("export failed: status=%d len=%d", expResp.StatusCode, len(zipBytes))
	}

	code, raw = postJSON("/v1/lawbook/finance_copy/import", map[string]any{
		"zipBase64": base64.StdEncoding.EncodeToString(zipBytes),
	})
	if code != http.StatusOK {
		t.Fatalf("import valid .zip failed: status=%d body=%s", code, raw)
	}

	tampered := append([]byte(nil), zipBytes...)
	tampered[len(tampered)/2] ^= 0xff
	code, _ = postJSON("/v1/lawbook/finance_bad/import", map[string]any{
		"zipBase64": base64.StdEncoding.EncodeToString(tampered),
	})
	if code == http.StatusOK {
		t.Fatalf("expected tampered .zip import to be rejected fail-closed, got 200")
	}

	// 4. Issue Access Pass -> List -> Revoke by passId.
	code, raw = postJSON("/v1/clearances", map[string]any{
		"label": "Finance Analyst Pass",
		"grants": []map[string]any{{
			"shard":          "finance",
			"minEpoch":       1,
			"maxEpoch":       1,
			"allowedTiers":   []int{0, 25},
			"allowedDomains": []string{"default"},
		}},
	})
	if code != http.StatusOK {
		t.Fatalf("issue pass status=%d body=%s", code, raw)
	}
	var issued struct {
		PassID        string `json:"passId"`
		ClearanceRoot string `json:"clearanceRoot"`
	}
	if err := json.Unmarshal(raw, &issued); err != nil || issued.PassID == "" || issued.ClearanceRoot == "" {
		t.Fatalf("unexpected issued pass response: %s", raw)
	}

	listResp, err := ts.Client().Get(ts.URL + "/v1/clearances?shard=finance")
	if err != nil {
		t.Fatal(err)
	}
	var passList struct {
		Count  int                       `json:"count"`
		Passes []memory.AccessPassRecord `json:"passes"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&passList)
	_ = listResp.Body.Close()
	if passList.Count != 1 || passList.Passes[0].Label != "Finance Analyst Pass" || passList.Passes[0].Status != "active" {
		t.Fatalf("unexpected pass list: %+v", passList)
	}

	code, raw = postJSON("/v1/clearances/revoke-rotate", map[string]any{
		"shard":  "finance",
		"passId": issued.PassID,
	})
	if code != http.StatusOK {
		t.Fatalf("revoke pass status=%d body=%s", code, raw)
	}
	listResp2, _ := ts.Client().Get(ts.URL + "/v1/clearances?shard=finance")
	_ = json.NewDecoder(listResp2.Body).Decode(&passList)
	_ = listResp2.Body.Close()
	if passList.Passes[0].Status != "revoked" {
		t.Fatalf("expected pass status revoked, got %+v", passList.Passes[0])
	}

	// 5. Deploy Automaton -> List Automatons.
	code, raw = postJSON("/v1/automaton/deploy", memory.DeployAutomatonInput{
		ID:           "lock-1",
		Shard:        "finance",
		InitialState: "PENDING",
		FinalStates:  []string{"RELEASED"},
		Rules:        []memory.AutomatonRuleSpec{{FromState: "PENDING", Symbol: "PROVEN:can_spend", ToState: "RELEASED"}},
		LocalOnly:    true,
	})
	if code != http.StatusOK {
		t.Fatalf("deploy automaton status=%d body=%s", code, raw)
	}
	autoResp, err := ts.Client().Get(ts.URL + "/v1/automaton?shard=finance")
	if err != nil {
		t.Fatal(err)
	}
	var autoList struct {
		Count      int                      `json:"count"`
		Automatons []memory.AutomatonRecord `json:"automatons"`
	}
	_ = json.NewDecoder(autoResp.Body).Decode(&autoList)
	_ = autoResp.Body.Close()
	if autoList.Count != 1 || autoList.Automatons[0].ID != "lock-1" {
		t.Fatalf("unexpected automaton list: %+v", autoList)
	}

	// 6. Adjudicate UNPROVABLE -> Verify bundle both raw and wrapped with paired .zip!
	code, raw = postJSON("/v1/adjudicate", map[string]any{
		"shard":     "finance",
		"queryAtom": `can_spend("agent-1", "eur", 9000)`,
	})
	if code != http.StatusOK {
		t.Fatalf("adjudicate status=%d body=%s", code, raw)
	}
	var adj struct {
		Verdict string          `json:"verdict"`
		Bundle  json.RawMessage `json:"bundle"`
	}
	_ = json.Unmarshal(raw, &adj)
	if adj.Verdict != "UNPROVABLE" || len(adj.Bundle) == 0 {
		t.Fatalf("expected UNPROVABLE with bundle, got verdict=%s", adj.Verdict)
	}

	code, raw = postJSON("/v1/verify/bundle", map[string]any{
		"bundle":            adj.Bundle,
		"offlineStructural": true,
		"allowUnanchored":   true,
		"zipBase64":         base64.StdEncoding.EncodeToString(zipBytes),
	})
	if code != http.StatusOK {
		t.Fatalf("verify wrapped bundle status=%d body=%s", code, raw)
	}
	var verResp struct {
		OK                bool `json:"ok"`
		IndependentReplay *struct {
			OK      bool   `json:"ok"`
			Verdict string `json:"verdict"`
		} `json:"independentReplay"`
	}
	_ = json.Unmarshal(raw, &verResp)
	if !verResp.OK || verResp.IndependentReplay == nil || !verResp.IndependentReplay.OK || verResp.IndependentReplay.Verdict != "UNPROVABLE" {
		t.Fatalf("expected OK wrapped bundle + UNPROVABLE independentReplay, got %s", raw)
	}
}
