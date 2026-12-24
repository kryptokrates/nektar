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
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/firewall"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

type fwTestHarness struct {
	ctx      context.Context
	tmp      string
	agentPub string
	idPath   string
	credPath string
	fwPath   string
	mem      *judge.Service
	app      *server.App
	ts       *httptest.Server
	kr       *lattice.KeyRing
	opToken  string
}

func newFWTestHarness(t *testing.T) *fwTestHarness {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	fwPath := filepath.Join(tmp, "firewall.json")
	learnPath := filepath.Join(tmp, "firewall-learned.json")
	t.Setenv(firewall.EnvConfigPath, fwPath)
	t.Setenv(firewall.EnvLearnedPath, learnPath)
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

	opToken := "op-" + "test-fw-bearer-token-value-12345"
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
			Shard:          "proj-fw",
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
		Shard:           "proj-fw",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    idPath,
		KeyRing:         kr,
	}, "", "  ")
	if err := os.WriteFile(credPath, credBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return &fwTestHarness{
		ctx:      ctx,
		tmp:      tmp,
		agentPub: agentPub,
		idPath:   idPath,
		credPath: credPath,
		fwPath:   fwPath,
		mem:      mem,
		app:      app,
		ts:       ts,
		kr:       kr,
		opToken:  opToken,
	}
}

func (h *fwTestHarness) opReq(t *testing.T, method, path string, body any) (int, []byte) {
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

func TestFirewallAllowAlwaysCommitsToLawBookAndReplaysOffline(t *testing.T) {
	h := newFWTestHarness(t)
	cfg := firewall.NewDefaultConfig()
	if err := cfg.SetMode("claude", "", firewall.ModeStrict); err != nil {
		t.Fatal(err)
	}
	if err := firewall.Save(h.fwPath, cfg); err != nil {
		t.Fatal(err)
	}

	// Commit Allow Always via operator HTTP route (never firewall.json!).
	code, raw := h.opReq(t, http.MethodPost, "/v1/firewall/allow", map[string]any{
		"agent":           "claude-code",
		"principalPubHex": h.agentPub,
		"space":           "proj-fw",
		"toolClass":       "shell",
		"prefix":          "go test ./...",
	})
	if code != http.StatusOK {
		t.Fatalf("POST /v1/firewall/allow status=%d body=%s", code, string(raw))
	}
	var commitResp struct {
		Rule firewall.CompiledAllowRule `json:"rule"`
	}
	if err := json.Unmarshal(raw, &commitResp); err != nil {
		t.Fatal(err)
	}

	// Verify firewall.json stayed pure (zero allowlist rules).
	fwRaw, _ := os.ReadFile(h.fwPath)
	if strings.Contains(string(fwRaw), "go test") {
		t.Fatalf("firewall.json must NOT store allow rules: %s", string(fwRaw))
	}

	// Adjudicate returns real PROVEN with replayable nektarr1.* receipt.
	res, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-fw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || res.Verdict != core.VerdictProven || !strings.HasPrefix(res.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected PROVEN + nektarr1.* receipt, got res=%+v err=%v", res, err)
	}
	// Verify receipt offline using verifycore + Law Book zip export (zero split-brain!).
	zipBytes, _, err := h.mem.ExportLawBookZip(h.ctx, "proj-fw", h.kr)
	if err != nil {
		t.Fatalf("ExportLawBookZip: %v", err)
	}
	if rep, err := verifycore.VerifyLawBookZip(zipBytes, h.kr.IssuerPubHex); err != nil || !rep.OK {
		t.Fatalf("VerifyLawBookZip failed: rep=%+v err=%v", rep, err)
	}

	// Bypass command with `-exec` stays UNPROVABLE even though it starts with "go test ".
	badRes, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-fw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test -exec=/bin/sh ./...")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || badRes.Verdict == core.VerdictProven {
		t.Fatalf("-exec bypass MUST NOT derive PROVEN, got res=%+v err=%v", badRes, err)
	}

	// Append-only Revoke flips future checks back to UNPROVABLE without deleting history.
	code, raw = h.opReq(t, http.MethodPost, "/v1/firewall/revoke", map[string]any{
		"ruleId": commitResp.Rule.RuleID,
		"space":  "proj-fw",
	})
	if code != http.StatusOK {
		t.Fatalf("POST /v1/firewall/revoke status=%d body=%s", code, string(raw))
	}
	revRes, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-fw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "go test ./internal/firewall")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || revRes.Verdict != core.VerdictUnprovable {
		t.Fatalf("revoked rule MUST return UNPROVABLE, got res=%+v err=%v", revRes, err)
	}
	list, err := h.mem.ListFirewallAllowRules(h.ctx, "proj-fw")
	if err != nil || len(list) == 0 || !list[0].Revoked {
		t.Fatalf("expected revoked entry preserved append-only in Law Book, got %+v err=%v", list, err)
	}
}

func TestFirewallAllowOnceViaSignedEscalationSingleUse(t *testing.T) {
	h := newFWTestHarness(t)
	cfg := firewall.NewDefaultConfig()
	_ = cfg.SetMode("claude", "", firewall.ModeStrict)
	if err := firewall.Save(h.fwPath, cfg); err != nil {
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

	// 3. Exactly ONE call now succeeds with PROVEN + receipt.
	out, err = runOne()
	if err != nil || !strings.Contains(out, "PROVEN") || !strings.Contains(out, "nektarr1.") {
		t.Fatalf("expected single-use PROVEN allow, got err=%v out=%s", err, out)
	}

	// 4. Second call is blocked again (single-use grant consumed!).
	out, err = runOne()
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("second call after single-use Allow Once MUST block exit 2, got err=%v out=%s", err, out)
	}
}

func TestFirewallSelfProtectionAndCannotBypassDeny(t *testing.T) {
	h := newFWTestHarness(t)
	// Self-protection blocks touching firewall.json and firewall-learned.json even in guardrail mode.
	for _, target := range []string{"/home/dev/.nektar/firewall.json", "/home/dev/.nektar/firewall-learned.json"} {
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
		Shard:  "proj-fw",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			fmt.Sprintf(`forbid_tool(%q, "shell", "ls -la") :- req_tool(%q, "shell", "ls -la").`, h.agentPub, h.agentPub),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mem.CommitFirewallAllowRule(h.ctx, firewall.AllowRuleSpec{
		Agent:           "claude",
		PrincipalPubHex: h.agentPub,
		Space:           "proj-fw",
		ToolClass:       "shell",
		Prefix:          "ls",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := h.mem.Adjudicate(h.ctx, judge.AdjudicateInput{
		Shard:                "proj-fw",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "ls -la")`, h.agentPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "ls -la")`, h.agentPub),
		QueryFacts:           []string{fmt.Sprintf(`req_tool(%q, "shell", "ls -la")`, h.agentPub)},
		KeyRing:              h.kr,
	})
	if err != nil || res.Verdict != core.VerdictDenied {
		t.Fatalf("allow_tool MUST NEVER override DENIED/forbid_tool, got res=%+v err=%v", res, err)
	}
}

func TestFirewallLiveFlipOneShotAndStream(t *testing.T) {
	h := newFWTestHarness(t)
	// Missing firewall.json -> claude defaults to guardrail (UNPROVABLE allowed).
	var out, errBuf bytes.Buffer
	line := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls -la"}}`
	if err := runGatePreToolUse([]string{"-credential", h.credPath}, strings.NewReader(line), &out, &errBuf); err != nil || !strings.Contains(out.String(), `"permissionDecision":"allow"`) {
		t.Fatalf("default IDE zone must allow UNPROVABLE, got err=%v out=%s", err, out.String())
	}

	// Persistent -stream session: 1st call allowed (cached in guardrail), then flip firewall.json -> strict, 2nd call MUST block immediately!
	pr, pw := io.Pipe()
	var streamOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runGateStream(gateStreamConfig{
			ClientFlag: "claude",
			Mode:       "guardrail",
			ModeExplicit: true,
			EffCred:    h.credPath,
			CacheTTL:   60 * time.Second,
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

	cfg := firewall.NewDefaultConfig()
	_ = cfg.SetMode("claude", "", firewall.ModeStrict)
	if err := firewall.Save(h.fwPath, cfg); err != nil {
		t.Fatal(err)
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
