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

	disc := discovery.New(mem, nil, nil)

	const (
		apiTok  = "ext-viewer-token-level0-12345"
		dockTok = "local-docked-apps-token-l25-67890"
		opTok   = "operator-master-token-l100-abcde"
	)

	app, err := NewApp(mem, Config{
		DataDir:       dir,
		APIToken:      apiTok,
		DockToken:     dockTok,
		OperatorToken: opTok,
		Discovery:     disc,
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
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "pub-mem",
		Text:       "SHAREABLE_FACT_ALPHA: Public SDK release is v1.4.2.",
		Level:      0,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("Remember Shareable: %v", err)
	}
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "ai-mem",
		Text:       "MY_AI_APPS_FACT_BETA: Staging Postgres runs on port 5439.",
		Level:      25,
		AutoAnchor: true,
	}); err != nil {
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

	// 3. Docked AI apps (HMAC-bound nktd1.<client>.* tokens = Level 25) read Shareable (L0) + My AI Apps (L25),
	//    and are BLOCKED from Only Me (L80); Operator token reads all three scopes!
	claudeTok := core.DeriveClientDockToken(dockTok, "claude-code")
	cursorTok := core.DeriveClientDockToken(dockTok, "cursor")
	if out := callRecall(claudeTok, "claude-code", "MY_AI_APPS_FACT_BETA"); !strings.Contains(out, "MY_AI_APPS_FACT_BETA") {
		t.Fatalf("expected docked Claude (L25) to read My AI Apps note, got: %s", out)
	}
	if out := callRecall(claudeTok, "claude-code", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("docked Claude leaked Only Me vault note: %s", out)
	}
	if out := callRecall(cursorTok, "cursor", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("docked Cursor leaked Only Me vault note: %s", out)
	}
	if out := callRecall(dockTok, "claude-code", "ONLY_ME_VAULT_GAMMA"); strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("unbound master dock token leaked Only Me vault note: %s", out)
	}
	if out := callRecall(opTok, "", "ONLY_ME_VAULT_GAMMA"); !strings.Contains(out, "ONLY_ME_VAULT_GAMMA") {
		t.Fatalf("expected operator token to read Only Me vault note, got: %s", out)
	}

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

	// 4. Derived note from Only Me cannot be downgraded below Only Me, whereas the root Only Me note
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
