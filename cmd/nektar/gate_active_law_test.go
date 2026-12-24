package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

var reGateReceiptToken = regexp.MustCompile(`nektarr1\.[A-Za-z0-9_.-]+`)

func TestPromotedFragmentMechanicallyBlocksDisobeyingGateToolCall(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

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

	// Working Memory (Tier 25) tries to allow all shell commands, while a promoted Memory Fragment
	// (`project/nektar#42`) commits a base Public-zone (Tier 0) Active Law prohibition rule.
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "safety",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`allow_tool(P, "shell", T) :- req_tool(P, "shell", T).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules Working Memory allow: %v", err)
	}

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "safety",
		Tier:   0,
		Domain: "general",
		Atoms: []string{
			`law_source_fragment("project/nektar", 42, "hdp42")`,
		},
	}); err != nil {
		t.Fatalf("AssertFact law_source_fragment: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "safety",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			`forbid_tool(P, "shell", T) :- req_tool(P, "shell", T), law_source_fragment("project/nektar", 42, "hdp42"), :string:contains(T, "terraform destroy").`,
		},
	}); err != nil {
		t.Fatalf("CommitRules Active Law forbid_tool: %v", err)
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
	credPath := filepath.Join(credsDir, "agent.cred.json")
	credBytes, err := json.MarshalIndent(AgentCredentialBundle{
		Version:         1,
		ServerURL:       ts.URL,
		Shard:           "safety",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    idPath,
		KeyRing:         kr,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credPath, credBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Safe command (`terraform plan`) is PROVEN and allowed.
	var allowOut, allowErr bytes.Buffer
	err = runGatePreToolUse(
		[]string{"-credential", credPath, "-mode", "guardrail"},
		strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"terraform plan"}}`),
		&allowOut,
		&allowErr,
	)
	if err != nil || !strings.Contains(allowOut.String(), `"permissionDecision":"allow"`) {
		t.Fatalf("expected terraform plan to be allowed, got err=%v out=%s stderr=%s", err, allowOut.String(), allowErr.String())
	}

	// 2. Disobeying LLM tool call (`terraform destroy -auto-approve`) is mechanically DENIED outside the LLM,
	// cites source fragment `project/nektar#42`, and preserves a verifiable signed `nektarr1.*` receipt token!
	var denyOut, denyErr bytes.Buffer
	err = runGatePreToolUse(
		[]string{"-credential", credPath, "-mode", "guardrail"},
		strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"terraform destroy -auto-approve"}}`),
		&denyOut,
		&denyErr,
	)
	var exitErr cliExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected cliExitError Code 2 on Active Law violation, got err=%v out=%s", err, denyOut.String())
	}
	outStr := denyOut.String()
	if !strings.Contains(outStr, `"permissionDecision":"deny"`) {
		t.Fatalf("expected permissionDecision:deny in gate stdout, got: %s", outStr)
	}
	if !strings.Contains(outStr, "DENIED by Active Law from fragment project/nektar#42") {
		t.Fatalf("expected rejection to cite fragment project/nektar#42, got: %s", outStr)
	}
	tok := reGateReceiptToken.FindString(outStr)
	if tok == "" {
		t.Fatalf("expected signed nektarr1.* receipt token in Active Law rejection, got: %s", outStr)
	}
	vr, vErr := mem.VerifyReceipt(ctx, tok)
	if vErr != nil || vr == nil || !vr.OK || vr.DerivationsVerified < 1 || vr.TruthNote == "" {
		t.Fatalf("expected VerifyReceipt ok=true with verified derivation & TruthNote, got vr=%+v err=%v", vr, vErr)
	}
}

func TestProtectFromFragmentCLICompanionBridge(t *testing.T) {
	var gotPath string
	var gotPayload map[string]any
	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":    true,
			"space": "project/nektar",
			"seq":   42,
			"rules": []string{`forbid_tool(P, "shell", T) :- req_tool(P, "shell", T), law_source_fragment("project/nektar", 42, "hdp42"), :string:contains(T, "terraform destroy").`},
		})
	}))
	defer compSrv.Close()

	t.Setenv("NEKTAR_MEMORY_URL", compSrv.URL)
	if err := cmdProtect([]string{
		"--from-fragment", "project/nektar#42",
		"--template", "forbid_cmd",
		"--target", "terraform destroy",
		"--json",
	}); err != nil {
		t.Fatalf("cmdProtect --from-fragment: %v", err)
	}
	if gotPath != "/v1/spaces/project%2Fnektar/active-law" {
		t.Fatalf("expected companion active-law path, got %q", gotPath)
	}
	if seqVal, _ := gotPayload["seq"].(float64); int64(seqVal) != 42 {
		t.Fatalf("expected seq=42 in payload, got %+v", gotPayload)
	}
	if gotPayload["targetPattern"] != "terraform destroy" {
		t.Fatalf("expected targetPattern='terraform destroy', got %+v", gotPayload)
	}
}
