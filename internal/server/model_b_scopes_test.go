package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestModelBThreeScopesEndToEnd(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	t.Cleanup(func() { _ = port.Close() })

	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	mkt := market.NewEngine(mem, market.DefaultPolicy())
	disc := discovery.New(mem, nil, nil)
	broker := market.NewBroker(mem, mkt, disc, market.BrokerConfig{})

	const (
		apiTok  = "ext-viewer-token-level0-12345"
		dockTok = "local-docked-apps-token-l25-67890"
		opTok   = "operator-master-token-l100-abcde"
	)

	app, err := NewApp(mem, mkt, Config{
		DataDir:       dir,
		APIToken:      apiTok,
		DockToken:     dockTok,
		OperatorToken: opTok,
		Discovery:     disc,
		Broker:        broker,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(app.Close)

	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	// 1. Seed one note in each of the 3 Model B scopes:
	//    - Shareable (L0)
	//    - My AI Apps (L25)
	//    - Only Me (L80)
	shareableNote, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "pub-mem",
		Text:       "SHAREABLE_FACT_ALPHA: Public SDK release is v1.4.2.",
		Level:      0,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember Shareable: %v", err)
	}
	aiAppsNote, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "ai-mem",
		Text:       "MY_AI_APPS_FACT_BETA: Staging Postgres runs on port 5439.",
		Level:      25,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember My AI Apps: %v", err)
	}
	onlyMeNote, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "vault-mem",
		Text:       "ONLY_ME_VAULT_GAMMA: Recovery safe combination is 44-19-82.",
		Level:      80,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember Only Me: %v", err)
	}

	callRecall := func(token, clientHeader, query string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"query": query})
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/recall", bytes.NewReader(body))
		if rErr != nil {
			t.Fatal(rErr)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-CSRF", "1")
		if clientHeader != "" {
			req.Header.Set("X-Nektar-Client", clientHeader)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recall status=%d body=%s", resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	// 2. External APIToken (Level 0) sees Shareable (L0), NEVER My AI Apps (L25) or Only Me (L80).
	if out := callRecall(apiTok, "", "SHAREABLE_FACT_ALPHA"); !strings.Contains(out, "SHAREABLE_FACT_ALPHA") {
		t.Fatalf("expected APIToken L0 to read Shareable note, got: %s", out)
	}
	if out := callRecall(apiTok, "", "MY_AI_APPS_FACT_BETA"); strings.Contains(out, "MY_AI_APPS_FACT_BETA") {
		t.Fatalf("APIToken L0 leaked My AI Apps (L25) note: %s", out)
	}
	if out := callRecall(apiTok, "", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("APIToken L0 leaked Only Me (L80) note: %s", out)
	}

	// 3. Store guardrail:
	//    - listing `vault-mem` (all L80 Locked notes) on Store MUST fail closed with Locked guidance
	//    - non-operator HTTP caller cannot publish `ai-mem` (L25 Private)
	//    - authorized operator publishing `ai-mem` (L25 Private) or `pub-mem` (L0) succeeds after fail-closed scrub!
	if _, sErr := app.toolbox.ExecSell(ctx, SellToolInput{Shard: onlyMeNote.Shard, Domains: []string{"ops"}, PriceSats: 25}); sErr == nil || !strings.Contains(sErr.Error(), "Locked") {
		t.Fatalf("expected Store listing on Locked Space to fail with Locked guidance, got err=%v", sErr)
	}
	nonOpCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsDockedApp: true, DockClientID: "cursor", ClearanceLevel: DefaultDockedAppClearance})
	if _, sErr := app.toolbox.ExecSell(nonOpCtx, SellToolInput{Shard: aiAppsNote.Shard, Domains: []string{"ops"}, PriceSats: 25}); sErr == nil {
		t.Fatal("expected non-operator Store listing on Private Space to fail closed")
	}
	if _, sErr := app.toolbox.ExecSell(ctx, SellToolInput{Shard: shareableNote.Shard, Domains: []string{"ops"}, PriceSats: 25}); sErr != nil {
		t.Fatalf("expected Store listing on L0 Space to succeed, got err=%v", sErr)
	}
	// Note: keep ai-mem at L25 for step 4's docked-app L25 recall check before promoting it.

	// 4. Docked AI apps (HMAC-bound nktd1.<client>.* tokens = Level 25 by default) read Shareable (L0) + My AI Apps (L25),
	//    and are BLOCKED from Only Me (L80) by default!
	claudeTok := core.DeriveClientDockToken(dockTok, "claude-code")
	cursorTok := core.DeriveClientDockToken(dockTok, "cursor")
	if out := callRecall(claudeTok, "claude-code", "MY_AI_APPS_FACT_BETA"); !strings.Contains(out, "MY_AI_APPS_FACT_BETA") {
		t.Fatalf("expected docked Claude (L25) to read My AI Apps note, got: %s", out)
	}
	if out := callRecall(claudeTok, "claude-code", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("docked Claude read Only Me vault note BEFORE operator unlock: %s", out)
	}

	// 5. Operator unlocks Only Me vault ONLY for `claude` (`POST /v1/dock/access`):
	//    - HMAC-bound `claude-code` token now reads `ONLY_ME_VAULT_GAMMA`
	//    - HMAC-bound `cursor` token (not unlocked!) remains blocked from `ONLY_ME_VAULT_GAMMA`!
	//    - Unbound raw master dockTok with spoofed header MUST also remain blocked!
	doOpPost := func(path string, payload map[string]any) (int, string) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+opTok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nektar-CSRF", "1")
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	if code, raw := doOpPost("/v1/dock/access", map[string]any{"client": "claude", "allowVault": true}); code != http.StatusOK {
		t.Fatalf("POST /v1/dock/access failed: code=%d body=%s", code, raw)
	}
	if out := callRecall(claudeTok, "claude-code", "ONLY_ME_VAULT_GAMMA"); !strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("expected vault-unlocked Claude to read Only Me note, got: %s", out)
	}
	if out := callRecall(cursorTok, "cursor", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("non-unlocked Cursor leaked Only Me vault note: %s", out)
	}
	if out := callRecall(dockTok, "claude-code", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("unbound master dock token with spoofed header leaked Only Me vault note: %s", out)
	}

	// 6. Derived note from Only Me cannot be downgraded below Only Me, whereas the root Only Me note
	//    CAN be reclassified by the operator down to My AI Apps (L25)!
	derivedVault, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "vault-derived",
		Text:  "Derived vault summary.",
		Refines: []core.RefinementEdge{{
			TargetShard: onlyMeNote.Shard,
			TargetSeq:   onlyMeNote.Seq,
			Kind:        core.RefinementDerivedFrom,
		}},
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember derived vault: %v", err)
	}
	if derivedVault.Seq <= 0 {
		t.Fatalf("invalid derived seq: %+v", derivedVault)
	}
	if code, raw := doOpPost(fmt.Sprintf("/v1/memories/%s/fragment/%d/scope", derivedVault.Shard, derivedVault.Seq), map[string]any{"level": 25}); code == http.StatusOK {
		t.Fatalf("expected downgrading derived note below Only Me premise to fail, got 200: %s", raw)
	}

	// Reclassify root `onlyMeNote` from Only Me (80) -> My AI Apps (25) and anchor:
	code, raw := doOpPost(fmt.Sprintf("/v1/memories/%s/fragment/%d/scope", onlyMeNote.Shard, onlyMeNote.Seq), map[string]any{"level": 25})
	if code != http.StatusOK {
		t.Fatalf("operator reclassify root Only Me -> My AI Apps failed: code=%d body=%s", code, raw)
	}
	if _, aErr := mem.AnchorShard(ctx, onlyMeNote.Shard); aErr != nil {
		t.Fatalf("AnchorShard after reclassify: %v", aErr)
	}
	// Now even `cursor` (default L25, without vault unlock) can read the reclassified note!
	if out := callRecall(dockTok, "cursor", "ONLY_ME_VAULT_GAMMA"); !strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("expected Cursor (L25) to read note after operator reclassified it to My AI Apps (L25), got: %s", out)
	}
}
