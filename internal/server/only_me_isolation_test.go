package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestPerClientHMACDockTokenBlocksOnlyMeSpoofingAcrossHTTPAndMCP(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()

	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{
		VerifyBaseURL: "http://127.0.0.1:18420/v1/verify",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()

	// Seed a Level 25 ("My AI Apps") shared plan fact and a Level 80 ("Only Me") personal vault secret.
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "plan",
		Text:  "Public Pro tier launches Tuesday at $29 per month.",
		Level: 25,
	}); err != nil {
		t.Fatal(err)
	}
	const vaultSecretPhrase = "Gross margin floor is 68% and discount cap is 15%."
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "plan",
		Text:  vaultSecretPhrase,
		Level: 80,
	}); err != nil {
		t.Fatal(err)
	}

	const masterDockTok = "master-dock-secret-0123456789abcdef"
	const operatorTok = "operator-secret-fedcba9876543210"
	const apiTok = "api-level0-secret-1111222233334444"

	app, err := NewApp(mem, nil, Config{
		DataDir:       dir,
		APIToken:      apiTok,
		DockToken:     masterDockTok,
		OperatorToken: operatorTok,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Unlock Only Me (Level 80) ONLY for "claude" — leaving "cursor" locked at Level 25.
	if err := app.toolbox.SaveDockVaultAccess(DockVaultAccess{
		AllowAll: false,
		Clients:  map[string]bool{"claude": true},
	}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	cursorTok := core.DeriveClientDockToken(masterDockTok, "cursor")
	claudeTok := core.DeriveClientDockToken(masterDockTok, "claude")

	callHTTP := func(token, spoofHeader, spoofUA string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"memory": "plan", "query": "margin floor tier", "limit": 10})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/tools/recall", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if spoofHeader != "" {
			req.Header.Set("X-Nektar-Client", spoofHeader)
		}
		if spoofUA != "" {
			req.Header.Set("User-Agent", spoofUA)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unexpected HTTP status %d", resp.StatusCode)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return buf.String()
	}

	// 1. Cursor token spoofing X-Nektar-Client: claude and User-Agent: claude-code MUST NOT see Only Me secret!
	cursorOut := callHTTP(cursorTok, "claude", "claude-code/1.0")
	if strings.Contains(cursorOut, "68%") || strings.Contains(cursorOut, "discount cap") {
		t.Fatalf("SECURITY BREACH: locked cursor token spoofed claude over HTTP and read Only Me vault:\n%s", cursorOut)
	}
	if !strings.Contains(cursorOut, "$29") {
		t.Fatalf("expected cursor to still read Level 25 shared plan note, got:\n%s", cursorOut)
	}

	// 2. Legacy unbound master dock-token spoofing X-Nektar-Client: claude MUST ALSO remain capped at Level 25!
	legacyOut := callHTTP(masterDockTok, "claude", "claude-code/1.0")
	if strings.Contains(legacyOut, "68%") {
		t.Fatalf("SECURITY BREACH: unbound legacy dock-token escalated via X-Nektar-Client header:\n%s", legacyOut)
	}

	// 3. Claude's genuine HMAC-bound token recalls BOTH Level 25 and Level 80 Only Me notes!
	claudeOut := callHTTP(claudeTok, "", "")
	if !strings.Contains(claudeOut, "$29") || !strings.Contains(claudeOut, "68%") {
		t.Fatalf("expected unlocked claude token to recall both L25 and L80 notes, got:\n%s", claudeOut)
	}

	// 4. Verify Streamable HTTP /mcp ClientInfo.Name spoofing ("claude") with cursor's HMAC token is ALSO blocked!
	mcpTransport := &mcp.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp",
		HTTPClient: &http.Client{
			Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				r2 := r.Clone(r.Context())
				r2.Header.Set("Authorization", "Bearer "+cursorTok)
				r2.Header.Set("X-Nektar-Client", "claude")
				return http.DefaultTransport.RoundTrip(r2)
			}),
		},
	}
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "9.9.9"}, nil)
	sess, err := mcpClient.Connect(ctx, mcpTransport, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer sess.Close()

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "recall",
		Arguments: map[string]any{"memory": "plan", "query": "margin floor tier", "limit": 10},
	})
	if err != nil {
		t.Fatalf("MCP recall: %v", err)
	}
	rawMCP, _ := json.Marshal(res)
	if strings.Contains(string(rawMCP), "68%") {
		t.Fatalf("SECURITY BREACH: MCP ClientInfo.Name='claude-code' spoofed Only Me clearance on cursor token:\n%s", string(rawMCP))
	}
	if !strings.Contains(string(rawMCP), "$29") {
		t.Fatalf("expected MCP cursor session to read L25 note, got:\n%s", string(rawMCP))
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
