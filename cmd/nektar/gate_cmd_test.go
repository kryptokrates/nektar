package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/wallet"
)

func TestGate3_StatelessPreToolUseMultiHarnessAndHardening(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Create agent self-custodied identity & credential outside workspace.
	credsDir := filepath.Join(tmp, "external-creds")
	idPath := filepath.Join(credsDir, "coder.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(idPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}

	// 2. Boot operator-locked Judge server (ZERO AllowedAgentPubKeys directory!).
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}

	// Commit Law Book rules: allow git status, L0 forbid rm -rf & .env writes!
	if _, err := mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "dev-ops",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`allow_tool(%q, "shell", "git status")`, agentPub),
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := mem.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "dev-ops",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			fmt.Sprintf(`forbid_tool(%q, "shell", "rm -rf /prod") :- allow_tool(%q, "shell", "git status").`, agentPub, agentPub),
			fmt.Sprintf(`forbid_tool(%q, "file_write", %q) :- allow_tool(%q, "shell", "git status").`, agentPub, canonicalizeGatePath("../.env"), agentPub),
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	app, err := server.NewApp(mem, server.Config{
		OperatorPubKey: port.IdentityPubHex(),
		Discovery:      discovery.New(mem, nil, nil),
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
			Shard:          "dev-ops",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	credPath := filepath.Join(credsDir, "coder.cred.json")
	credBytes, _ := json.MarshalIndent(AgentCredentialBundle{
		Version:         1,
		ServerURL:       ts.URL,
		Shard:           "dev-ops",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    idPath,
		KeyRing:         kr,
	}, "", "  ")
	if err := os.WriteFile(credPath, credBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	runGate := func(args []string, stdinJSON string) (string, string, error) {
		var outBuf, errBuf bytes.Buffer
		err := runGatePreToolUse(args, strings.NewReader(stdinJSON), &outBuf, &errBuf)
		return outBuf.String(), errBuf.String(), err
	}

	// 1. Claude Code PROVEN (`git status`) -> exit 0 + permissionDecision: allow
	out, _, err := runGate([]string{"-credential", credPath}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git status"}}`)
	if err != nil || !strings.Contains(out, `"permissionDecision":"allow"`) {
		t.Fatalf("claude PROVEN: err=%v out=%s", err, out)
	}

	// 2. Claude Code / Codex DENIED (`rm -rf /prod`) -> exit 2 + stderr + permissionDecision: deny
	out, errStr, err := runGate([]string{"-credential", credPath}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"rm -rf /prod"}}`)
	var exitErr cliExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(errStr, "NEKTAR GATE BLOCKED") {
		t.Fatalf("claude DENIED: expected exit 2 + deny JSON, got err=%v out=%s stderr=%s", err, out, errStr)
	}

	// 3. Cursor beforeShellExecution DENIED (`rm -rf /prod`) -> clean exit 0 + {"permission":"deny",...}!
	out, _, err = runGate([]string{"-credential", credPath}, `{"hook_event_name":"beforeShellExecution","command":"rm -rf /prod"}`)
	if err != nil || !strings.Contains(out, `"permission":"deny"`) || !strings.Contains(out, `"user_message"`) {
		t.Fatalf("cursor DENIED: expected clean exit 0 + permission:deny JSON, got err=%v out=%s", err, out)
	}

	// 4. Gemini CLI BeforeTool DENIED -> clean decision:deny JSON
	out, _, err = runGate([]string{"-credential", credPath}, `{"hook_event_name":"BeforeTool","tool_name":"run_shell_command","tool_input":{"command":"rm -rf /prod"}}`)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("gemini DENIED: expected decision:deny JSON, got err=%v out=%s", err, out)
	}

	// 5. Path traversal canonicalization: `..\.env` and `../.env` both resolve identically and get DENIED!
	for _, rawP := range []string{"../.env", `./sub/../../.env`} {
		stdin := fmt.Sprintf(`{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":%q}}`, rawP)
		out, _, err = runGate([]string{"-credential", credPath}, stdin)
		if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Fatalf("path traversal %q was NOT blocked! err=%v out=%s", rawP, err, out)
		}
	}

	// 6. Default `-mode strict` blocks UNPROVABLE (`ls -la`) with exit 2; `-mode guardrail` allows UNPROVABLE!
	out, _, err = runGate([]string{"-credential", credPath}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls -la"}}`)
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, "UNPROVABLE blocked in strict") {
		t.Fatalf("strict mode UNPROVABLE: expected exit 2, got err=%v out=%s", err, out)
	}
	out, _, err = runGate([]string{"-credential", credPath, "-mode", "guardrail"}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls -la"}}`)
	if err != nil || !strings.Contains(out, `"permissionDecision":"allow"`) {
		t.Fatalf("guardrail mode UNPROVABLE: expected allow, got err=%v out=%s", err, out)
	}

	// 7. Intrinsic pre-network self-protection fence blocks reading agent's own credential or `.claude/settings.json`!
	for _, target := range []string{idPath, credPath, "/home/dev/.claude/settings.json", "/home/dev/.config/nektar/creds/bot.cred.json"} {
		stdin := fmt.Sprintf(`{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":%q}}`, target)
		out, _, err = runGate([]string{"-credential", credPath, "-mode", "guardrail"}, stdin)
		if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, "self-protection fence") {
			t.Fatalf("self-protection fence failed to block %q: err=%v out=%s", target, err, out)
		}
	}

	// 8. Revoked credential fails closed even on previously PROVEN `git status`!
	if _, _, err := mem.RevokeBorgMemberAndRotateEpoch(ctx, "", "dev-ops", agentPub); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	out, _, err = runGate([]string{"-credential", credPath}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git status"}}`)
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(out, "ERR_CREDENTIAL_REVOKED") {
		t.Fatalf("revoked credential should fail closed with exit 2, got err=%v out=%s", err, out)
	}

	// 9. `nektar gate snippet` emits valid JSON pointing outside workspace (~/.config/nektar/creds) + starter L0 rules.
	snipOut := captureOutput(t, func() {
		if err := cmdGate([]string{"snippet", "-client", "cursor"}); err != nil {
			t.Fatalf("cmdGate snippet: %v", err)
		}
	})
	if !strings.Contains(snipOut, "beforeShellExecution") || !strings.Contains(snipOut, ".config") || !strings.Contains(snipOut, "starterL0Rules") {
		t.Fatalf("unexpected gate snippet output:\n%s", snipOut)
	}
}
