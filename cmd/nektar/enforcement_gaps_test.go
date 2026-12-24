package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"
)

func TestGateSelfProtectionBlocksMainSQLiteAndWAL(t *testing.T) {
	cases := []normalizedGateAction{
		{ToolClass: "file_read", Target: "/home/alice/.nektar/main/nektar.sqlite"},
		{ToolClass: "file_write", Target: "/home/alice/.nektar/main/nektar.sqlite-wal"},
		{ToolClass: "file_read", Target: "C:\\Users\\alice\\.nektar\\test\\nektar.sqlite-shm"},
		{ToolClass: "shell", Target: "sqlite3 ~/.nektar-memory/main/nektar-memory.sqlite 'select * from fragments'"},
		{ToolClass: "shell", Target: "rm -f ~/.nektar-memory/test/nektar-memory.sqlite-wal"},
	}
	for _, act := range cases {
		blocked, reason := isSelfProtectedGateTarget(act, "", "")
		if !blocked {
			t.Errorf("isSelfProtectedGateTarget(%+v) MUST block main SQLite/WAL path", act)
		} else if reason == "" {
			t.Errorf("expected non-empty block reason for %+v", act)
		}
	}
}

func TestResolveGateUnprovableCrownJewelOverridesGuardrail(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), "glass-wall.json")
	t.Setenv("NEKTAR_GLASSWALL_PATH", cfgFile)
	allow, msg := cli.ResolveGateUnprovable(context.Background(), cli.GateStrictBlockInfo{
		Agent:       "claude-code",
		Space:       "myproj",
		ToolClass:   "file_read",
		Target:      "bsecret://OPENAI_KEY",
		CLIMode:     "guardrail",
		CLIExplicit: true,
	})
	if allow {
		t.Fatalf("crown-jewel action MUST be blocked even in guardrail mode, got msg=%q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "crown-jewel") {
		t.Fatalf("expected crown-jewel explanation in block msg, got %q", msg)
	}
}

func TestEvaluateGateJudgeWithASTPropagatesUnprovableAndAllowOnce(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("NEKTAR_GLASSWALL_PATH", filepath.Join(tmp, "glass-wall.json"))

	credsDir := filepath.Join(tmp, "external-creds")
	idPath := filepath.Join(credsDir, "agent.identity.json")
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

	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "safety",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			`allow_tool(P, "shell", T) :- req_tool(P, "shell", T), T = "echo ok".`,
			`forbid_tool(P, "shell", T) :- req_tool(P, "shell", T), :string:contains(T, "rm -rf /").`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	app, err := server.NewApp(mem, server.Config{
		OperatorPubKey: port.IdentityPubHex(),
		Discovery:      discovery.New(mem.Base(), nil, nil),
		ToolProfile:    "judge",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "safety",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}

	bundle := AgentCredentialBundle{
		Version:         1,
		ServerURL:       ts.URL,
		Shard:           "safety",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    idPath,
		KeyRing:         kr,
	}
	credPath := filepath.Join(credsDir, "agent.cred.json")
	credBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credPath, credBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, pw, err := loadAgentCredential(ctx, credPath, idPath)
	if err != nil {
		t.Fatalf("loadAgentCredential: %v", err)
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())

	approveOnce := func(cmd string) string {
		t.Helper()
		qP := reasoning.QuoteMangleString(agentPub)
		qCmd := reasoning.QuoteMangleString(cmd)
		esc, hErr := mem.HoldGateStrictEscalation(ctx, judge.GateStrictEscalationPayload{
			Shard:                "safety",
			Agent:                "claude",
			ToolClass:            "shell",
			Target:               cmd,
			QueryAtom:            "allow_tool(" + qP + `, "shell", ` + qCmd + ")",
			ProhibitionQueryAtom: "forbid_tool(" + qP + `, "shell", ` + qCmd + ")",
			QueryFacts:           []string{"req_tool(" + qP + `, "shell", ` + qCmd + ")"},
			ActorPubHex:          agentPub,
		})
		if hErr != nil || esc == nil {
			t.Fatalf("HoldGateStrictEscalation(%q): esc=%+v err=%v", cmd, esc, hErr)
		}
		if _, dErr := mem.DecideBRC181Escalation(ctx, esc.ID, true, "test allow once"); dErr != nil {
			t.Fatalf("DecideBRC181Escalation(%s): %v", esc.ID, dErr)
		}
		return esc.ID
	}

	// 1. Outer PROVEN + sub-action UNPROVABLE -> UNPROVABLE, approvedOnce=false.
	res := evaluateGateJudgeWithAST(ctx, loaded, af, ts.URL, "safety", normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		Target:    "echo ok",
		SubActions: []normalizedGateAction{
			{Harness: "claude", ToolClass: "shell", Target: "custom-sub --flag"},
		},
	})
	if res.verdict != "UNPROVABLE" || res.approvedOnce || res.errMsg != "" {
		t.Fatalf("case 1 (PROVEN + UNPROVABLE): got %+v, want UNPROVABLE/false/\"\"", res)
	}

	// 2. Outer PROVEN + sub-action DENIED -> DENIED, approvedOnce=false.
	res = evaluateGateJudgeWithAST(ctx, loaded, af, ts.URL, "safety", normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		Target:    "echo ok",
		SubActions: []normalizedGateAction{
			{Harness: "claude", ToolClass: "shell", Target: "rm -rf /"},
		},
	})
	if res.verdict != "DENIED" || res.approvedOnce || res.errMsg != "" {
		t.Fatalf("case 2 (PROVEN + DENIED): got %+v, want DENIED/false/\"\"", res)
	}

	// 3. Outer UNPROVABLE (Allow Once=true) + sub-action UNPROVABLE (Allow Once=false) -> UNPROVABLE, approvedOnce=false.
	_ = approveOnce("outer-approved-once")
	res = evaluateGateJudgeWithAST(ctx, loaded, af, ts.URL, "safety", normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		Target:    "outer-approved-once",
		SubActions: []normalizedGateAction{
			{Harness: "claude", ToolClass: "shell", Target: "inner-unapproved"},
		},
	})
	if res.verdict != "UNPROVABLE" || res.approvedOnce || res.errMsg != "" {
		t.Fatalf("case 3 (AllowOnce + unapproved sub): got %+v, want UNPROVABLE/false/\"\"", res)
	}

	// 4. Outer PROVEN + sub-action UNPROVABLE (Allow Once=true) -> UNPROVABLE, escID preserved, approvedOnce=true.
	subEscID := approveOnce("sub-approved-once")
	res = evaluateGateJudgeWithAST(ctx, loaded, af, ts.URL, "safety", normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		Target:    "echo ok",
		SubActions: []normalizedGateAction{
			{Harness: "claude", ToolClass: "shell", Target: "sub-approved-once"},
		},
	})
	if res.verdict != "UNPROVABLE" || !res.approvedOnce || res.errMsg != subEscID {
		t.Fatalf("case 4 (PROVEN + sub AllowOnce): got %+v, want UNPROVABLE/true/%q", res, subEscID)
	}

	// 5. Stream worker MUST NOT cache Allow Once decisions across calls.
	streamEscID := approveOnce("stream-once-cmd")
	cache, _ := lru.New[string, cachedGateDecision](16)
	w := &gateStreamWorker{
		clientFlag:     "claude",
		mode:           "strict",
		modeExplicit:   true,
		effCred:        credPath,
		effID:          idPath,
		serverOverride: ts.URL,
		ledgerOverride: "safety",
		cacheTTL:       30 * time.Second,
		cache:          cache,
		hc:             hc,
	}
	rawPayload := []byte(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"stream-once-cmd"}}`)
	first := w.evaluateRaw(rawPayload)
	if first.Action != "allow" || first.Cached || !strings.Contains(first.Message, streamEscID) {
		t.Fatalf("stream first call: expected uncached single-use allow citing %s, got %+v", streamEscID, first)
	}
	second := w.evaluateRaw(rawPayload)
	if second.Action != "block" || second.Cached {
		t.Fatalf("stream second call: Allow Once MUST NOT be cached and MUST block, got %+v", second)
	}

	// 6. Sub-action crown-jewel (bsecret://) MUST force strict even when primary is non-crown-jewel UNPROVABLE in guardrail mode.
	res = evaluateGateJudgeWithAST(ctx, loaded, af, ts.URL, "safety", normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		Target:    "echo ok",
		SubActions: []normalizedGateAction{
			{Harness: "claude", ToolClass: "shell", Target: "harmless-sub"},
			{Harness: "claude", ToolClass: "file_read", Target: "bsecret://PROD_KEY"},
		},
	})
	if res.verdict != "UNPROVABLE" || res.effAct.Target != "bsecret://PROD_KEY" {
		t.Fatalf("case 6 (crown-jewel sub preference): got %+v, want effAct.Target=bsecret://PROD_KEY", res)
	}
	allow, msg := cli.ResolveGateUnprovable(ctx, cli.GateStrictBlockInfo{
		Agent:       res.effAct.Harness,
		Space:       "safety",
		ToolClass:   res.effAct.ToolClass,
		Target:      res.effAct.Target,
		CLIMode:     "guardrail",
		CLIExplicit: true,
	})
	if allow || !strings.Contains(strings.ToLower(msg), "crown-jewel") {
		t.Fatalf("case 6 (guardrail override on crown-jewel sub): got allow=%v msg=%q", allow, msg)
	}
}
