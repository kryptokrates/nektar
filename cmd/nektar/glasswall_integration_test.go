package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

type gwTestHarness struct {
	ctx      context.Context
	tmp      string
	agentPub string
	idPath   string
	credPath string
	mem      *judge.Service
	app      *server.App
	ts       *httptest.Server
	kr       *lattice.KeyRing
	opToken  string
}

func newGWTestHarness(t *testing.T) *gwTestHarness {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("NEKTAR_NO_AUTOSTART", "1")
	t.Setenv("NEKTAR_NO_MEMORY", "1")

	credsDir := filepath.Join(tmp, "creds")
	idPath := filepath.Join(credsDir, "claude.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(idPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmp, "judge")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	opToken := "op-" + "test-gw-bearer-token-value-12345"
	app, err := server.NewApp(mem, server.Config{
		OperatorPubKey: port.IdentityPubHex(),
		OperatorToken:  opToken,
		Discovery:      discovery.New(mem.Base(), nil, nil),
		ToolProfile:    "judge",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "proj-gw",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	credPath := filepath.Join(credsDir, "claude.cred.json")
	credBytes, _ := json.MarshalIndent(AgentCredentialBundle{
		Version:         1,
		ServerURL:       ts.URL,
		Shard:           "proj-gw",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    idPath,
		KeyRing:         kr,
	}, "", "  ")
	if err := os.WriteFile(credPath, credBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return &gwTestHarness{
		ctx:      ctx,
		tmp:      tmp,
		agentPub: agentPub,
		idPath:   idPath,
		credPath: credPath,
		mem:      mem,
		app:      app,
		ts:       ts,
		kr:       kr,
		opToken:  opToken,
	}
}

func (h *gwTestHarness) opReq(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(h.ctx, method, h.ts.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.opToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestGlassWallAllowAlwaysCommitsToLawBookAndReplaysOffline(t *testing.T) {
	h := newGWTestHarness(t)
	cfg := glasswall.NewDefaultConfig()
	if err := cfg.SetMode("claude", "", glasswall.ModeStrict); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mem.SaveGlassWallConfig(h.ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Commit Allow Always via operator HTTP route (stored strictly in Rules fragments).
	code, raw := h.opReq(t, http.MethodPost, "/v1/glass-wall/allow", map[string]any{
		"agent":           "claude-code",
		"principalPubHex": h.agentPub,
		"space":           "proj-gw",
		"toolClass":       "shell",
		"prefix":          "go test ./...",
	})
	if code != http.StatusOK {
		t.Fatalf("POST /v1/glass-wall/allow status=%d body=%s", code, string(raw))
	}
	var commitResp struct {
		Rule glasswall.CompiledAllowRule `json:"rule"`
	}
	if err := json.Unmarshal(raw, &commitResp); err != nil {
		t.Fatal(err)
	}

	// Verify signed glasswall-config fragment stayed pure (zero allowlist rules).
	if gwRaw, _ := json.Marshal(h.mem.LoadGlassWallConfig()); strings.Contains(string(gwRaw), "go test") {
		t.Fatalf("glasswall-config fragment must NOT store allow rules: %s", string(gwRaw))
	}

	// Adjudicate returns real PROVEN with replayable nektarr1.* receipt.
	res, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-gw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || res.Verdict != protocol.VerdictProven || !strings.HasPrefix(res.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected PROVEN + nektarr1.* receipt, got res=%+v err=%v", res, err)
	}
	// Verify receipt offline using verifycore + JSON Rules export (zero split-brain!).
	lbBytes, _, err := h.mem.ExportLawBookJSON(h.ctx, "proj-gw", h.kr)
	if err != nil {
		t.Fatalf("ExportLawBookJSON: %v", err)
	}
	if rep, err := verifycore.VerifyLawBookJSON(lbBytes, h.kr.IssuerPubHex); err != nil || !rep.OK {
		t.Fatalf("VerifyLawBookJSON failed: rep=%+v err=%v", rep, err)
	}

	// Bypass command with `-exec` stays UNPROVABLE even though it starts with "go test ".
	badRes, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-gw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || badRes.Verdict == protocol.VerdictProven {
		t.Fatalf("-exec bypass MUST NOT derive PROVEN, got res=%+v err=%v", badRes, err)
	}

	// Append-only Revoke flips future checks back to UNPROVABLE without deleting history.
	code, raw = h.opReq(t, http.MethodPost, "/v1/glass-wall/revoke", map[string]any{
		"ruleId": commitResp.Rule.RuleID,
		"space":  "proj-gw",
	})
	if code != http.StatusOK {
		t.Fatalf("POST /v1/glass-wall/revoke status=%d body=%s", code, string(raw))
	}
	revRes, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-gw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test ./internal/glasswall")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || revRes.Verdict != protocol.VerdictUnprovable {
		t.Fatalf("revoked rule MUST return UNPROVABLE, got res=%+v err=%v", revRes, err)
	}
	list, err := h.mem.ListGlassWallAllowRules(h.ctx, "proj-gw")
	if err != nil || len(list) == 0 || !list[0].Revoked {
		t.Fatalf("expected revoked entry preserved append-only in Rules, got %+v err=%v", list, err)
	}
}

func TestGlassWallAllowOnceViaSignedEscalationSingleUse(t *testing.T) {
	h := newGWTestHarness(t)
	cfg := glasswall.NewDefaultConfig()
	_ = cfg.SetMode("claude", "", glasswall.ModeStrict)
	if _, err := h.mem.SaveGlassWallConfig(h.ctx, cfg); err != nil {
		t.Fatal(err)
	}

	runOne := func() (string, error) {
		var out, errBuf bytes.Buffer
		err := runGatePreToolUse(
			[]string{"-credential", h.credPath},
			strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git status"}}`),
			&out, &errBuf,
		)
		return out.String(), err
	}

	// 1. First call blocks exit 2 and creates a pending gate_strict escalation on :18420.
	out, err := runOne()
	var exitErr cliExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, "escalation esc-") {
		t.Fatalf("expected exit 2 + escalation id, got err=%v out=%s", err, out)
	}
	escs, err := h.mem.ListBRC181Escalations("pending", "", 10)
	if err != nil || len(escs) != 1 || escs[0].Kind != "gate_strict" {
		t.Fatalf("expected 1 pending gate_strict escalation, got %+v err=%v", escs, err)
	}

	// 2. Operator approves Allow Once via existing /v1/escalations/{id}/decide endpoint.
	code, raw := h.opReq(t, http.MethodPost, "/v1/escalations/"+escs[0].ID+"/decide", map[string]any{"approve": true, "note": "once"})
	if code != http.StatusOK || !strings.Contains(string(raw), `"approved_executed"`) {
		t.Fatalf("decide status=%d body=%s", code, string(raw))
	}

	// 3. Exactly ONE call now succeeds honestly as Allow Once (UNPROVABLE under Rules) + receipt.
	out, err = runOne()
	if err != nil || !strings.Contains(out, `"permissionDecision":"allow"`) || !strings.Contains(out, "Allowed once by operator approval") || !strings.Contains(out, escs[0].ID) || !strings.Contains(out, "UNPROVABLE") || !strings.Contains(out, "nektarr1.") {
		t.Fatalf("expected honest single-use Allow Once (UNPROVABLE) + receipt, got err=%v out=%s", err, out)
	}

	// 4. Second call is blocked again (single-use grant consumed!).
	out, err = runOne()
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("second call after single-use Allow Once MUST block exit 2, got err=%v out=%s", err, out)
	}
}

func TestGlassWallSelfProtectionAndCannotBypassDeny(t *testing.T) {
	h := newGWTestHarness(t)
	// Self-protection blocks touching glass-wall.json and glass-wall-learned.json even in guardrail mode.
	for _, target := range []string{"/home/dev/.nektar/glass-wall.json", "/home/dev/.nektar/glass-wall-learned.json"} {
		var out, errBuf bytes.Buffer
		stdin := fmt.Sprintf(`{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":%q}}`, target)
		err := runGatePreToolUse([]string{"-credential", h.credPath, "-mode", "guardrail"}, strings.NewReader(stdin), &out, &errBuf)
		var exitErr cliExitError
		if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out.String(), "self-protection fence") {
			t.Fatalf("self-protection must block %s, got err=%v out=%s", target, err, out.String())
		}
	}

	// Commit Tier-0 forbid_tool AND Tier-0 allow_tool for "ls" — base DENY must always win!
	if _, err := h.mem.CommitRules(h.ctx, judge.CommitRulesInput{
		Shard:  "proj-gw",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			fmt.Sprintf(`forbid_tool(%q, "shell", "ls -la") :- req_tool(%q, "shell", "ls -la").`, h.agentPub, h.agentPub),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mem.CommitGlassWallAllowRule(h.ctx, glasswall.AllowRuleSpec{
		Agent:           "claude",
		PrincipalPubHex: h.agentPub,
		Space:           "proj-gw",
		ToolClass:       "shell",
		Prefix:          "ls",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-gw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "ls -la")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "ls -la")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "ls -la")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || res.Verdict != protocol.VerdictDenied {
		t.Fatalf("allow_tool MUST NEVER override DENIED/forbid_tool, got res=%+v err=%v", res, err)
	}
}

type lockedTestBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedTestBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedTestBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestGlassWallLiveFlipOneShotAndStream(t *testing.T) {
	h := newGWTestHarness(t)
	// Missing glass-wall.json -> claude defaults to guardrail (UNPROVABLE allowed).
	var out, errBuf bytes.Buffer
	line := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls -la"}}`
	if err := runGatePreToolUse([]string{"-credential", h.credPath}, strings.NewReader(line), &out, &errBuf); err != nil || !strings.Contains(out.String(), `"permissionDecision":"allow"`) {
		t.Fatalf("default IDE zone must allow UNPROVABLE, got err=%v out=%s", err, out.String())
	}

	// Persistent -stream session: 1st call allowed (cached in guardrail), then flip glass-wall.json -> strict, 2nd call MUST block immediately!
	pr, pw := io.Pipe()
	var streamOut lockedTestBuffer
	done := make(chan error, 1)
	go func() {
		done <- runGateStream(gateStreamConfig{
			ClientFlag:   "claude",
			Mode:         "guardrail",
			ModeExplicit: true,
			EffCred:      h.credPath,
			CacheTTL:     60 * time.Second,
		}, pr, &streamOut)
	}()

	_, _ = io.WriteString(pw, line+"\n")
	waitForLines := func(n int) []string {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			lines := strings.Split(strings.TrimSpace(streamOut.String()), "\n")
			if len(lines) >= n && lines[0] != "" {
				return lines
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d stream lines, got: %s", n, streamOut.String())
		return nil
	}
	lines := waitForLines(1)
	if !strings.Contains(lines[0], `"action":"allow"`) {
		t.Fatalf("expected stream allow before flip, got %s", lines[0])
	}

	// Flip live posture strictly via operator HTTP route (__policies__ fragment, zero glass-wall.json!).
	code, raw := h.opReq(t, http.MethodPost, "/v1/glass-wall/config", map[string]any{
		"action": "mode",
		"agent":  "claude",
		"mode":   glasswall.ModeStrict,
	})
	if code != http.StatusOK {
		t.Fatalf("POST /v1/glass-wall/config mode=strict status=%d body=%s", code, string(raw))
	}
	_, _ = io.WriteString(pw, line+"\n")
	lines = waitForLines(2)
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatalf("runGateStream: %v", err)
	}
	if !strings.Contains(lines[1], `"action":"block"`) {
		t.Fatalf("stream MUST reflect live flip to strict immediately (no hook edit), got %s", lines[1])
	}
}
