package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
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

func TestGate3_SymlinkEvasionEditAliasesACLsAndMalformedStdin(t *testing.T) {
	tmp := t.TempDir()
	credsDir := filepath.Join(tmp, "secret-creds")
	if err := os.MkdirAll(credsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	idPath := filepath.Join(credsDir, "bot.identity.json")
	if _, err := wallet.CreateAgentIdentityFile(idPath, false); err != nil {
		t.Fatal(err)
	}
	credPath := filepath.Join(credsDir, "bot.cred.json")
	if err := os.WriteFile(credPath, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// 1. OS-aware ACL check: HardenSecretFileACL + VerifySecretFileACL + checkCredentialFileACL
	// must pass cleanly on both Windows NTFS (SE_DACL_PROTECTED) and Unix (0600) with zero false-fails!
	if err := core.HardenSecretFileACL(credPath); err != nil {
		t.Fatalf("HardenSecretFileACL: %v", err)
	}
	if err := core.VerifySecretFileACL(credPath); err != nil {
		t.Fatalf("VerifySecretFileACL: %v", err)
	}
	if err := checkCredentialFileACL(credPath); err != nil {
		t.Fatalf("checkCredentialFileACL: %v", err)
	}

	// 2. Symlink evasion (direct file symlink AND symlinked/junctioned dir with not-yet-created target).
	dirLink := filepath.Join(tmp, "work-link")
	linkCreated := false
	if err := os.Symlink(credsDir, dirLink); err == nil {
		linkCreated = true
	} else if runtime.GOOS == "windows" {
		// Windows NTFS directory junctions work without SeCreateSymbolicLinkPrivilege!
		if out, jErr := exec.Command("cmd", "/c", "mklink", "/J", dirLink, credsDir).CombinedOutput(); jErr == nil {
			linkCreated = true
		} else {
			t.Logf("note: neither symlink nor junction available on this Windows host: %s", string(out))
		}
	}
	if linkCreated {
		// Reading an existing cred file through a symlinked directory MUST trip the self-protection fence!
		evasiveRead := filepath.Join(dirLink, "bot.cred.json")
		actRead := normalizeGatePayload("claude", gateHookPayload{
			HookEventName: "PreToolUse",
			ToolName:      "Read",
			ToolInput:     map[string]any{"file_path": evasiveRead},
		})
		if blocked, _ := isSelfProtectedGateTarget(actRead, credPath, idPath); !blocked {
			t.Fatalf("CRITICAL: symlinked read %q resolved to %q and bypassed self-protection fence!", evasiveRead, actRead.Target)
		}
		// Writing a NOT-YET-CREATED file inside a symlinked directory pointing to credsDir MUST also resolve parent!
		evasiveWrite := filepath.Join(dirLink, "nonexistent-sub", "exfil.txt")
		resolvedWrite := canonicalizeGatePath(evasiveWrite)
		wantPrefix := canonicalizeGatePath(credsDir)
		if !strings.HasPrefix(resolvedWrite, wantPrefix+"/") {
			t.Fatalf("resolveGateSymlinks failed to resolve ancestor symlink: got %q, want prefix %q/", resolvedWrite, wantPrefix)
		}
	}
	fileLink := filepath.Join(tmp, "tmp-link.txt")
	if err := os.Symlink(credPath, fileLink); err == nil {
		actFile := normalizeGatePayload("claude", gateHookPayload{
			HookEventName: "PreToolUse",
			ToolName:      "Read",
			ToolInput:     map[string]any{"file_path": fileLink},
		})
		if blocked, _ := isSelfProtectedGateTarget(actFile, credPath, idPath); !blocked {
			t.Fatalf("CRITICAL: direct file symlink %q -> %q bypassed self-protection fence!", fileLink, actFile.Target)
		}
	}

	// 3. All harness patch/edit tool aliases MUST map to "file_write" (never slipping past file_write rules).
	editAliases := []string{
		"Write", "write_file", "write_to_file",
		"Edit", "edit_file", "MultiEdit",
		"StrReplace", "str_replace", "str_replace_editor",
		"replace", "replace_file_content", "multi_replace_file_content",
		"apply_patch", "patch", "NotebookEdit",
	}
	for _, alias := range editAliases {
		act := normalizeGatePayload("claude", gateHookPayload{
			HookEventName: "PreToolUse",
			ToolName:      alias,
			ToolInput:     map[string]any{"file_path": "../.env"},
		})
		if act.ToolClass != "file_write" {
			t.Fatalf("tool alias %q mapped to %q, expected \"file_write\"", alias, act.ToolClass)
		}
		if act.Target != canonicalizeGatePath("../.env") {
			t.Fatalf("tool alias %q target %q != canonical ../.env", alias, act.Target)
		}
	}
	// apply_patch with inline patch headers targeting a protected credential file MUST be caught!
	patchAct := normalizeGatePayload("codex", gateHookPayload{
		HookEventName: "PreToolUse",
		ToolName:      "apply_patch",
		ToolInput: map[string]any{
			"patch": "*** Begin Patch\n*** Update File: " + credPath + "\n@@\n*** End Patch\n",
		},
	})
	if patchAct.ToolClass != "file_write" {
		t.Fatalf("apply_patch mapped to %q, want file_write", patchAct.ToolClass)
	}
	if blocked, _ := isSelfProtectedGateTarget(patchAct, credPath, idPath); !blocked {
		t.Fatalf("apply_patch targeting %q bypassed self-protection fence (target=%q)", credPath, patchAct.Target)
	}

	// 4. Empty AND malformed JSON stdin MUST fail closed across ALL 4 harnesses — even in -mode guardrail!
	type harnessCase struct {
		client    string
		wantExit2 bool
		wantSub   string
	}
	harnesses := []harnessCase{
		{client: "claude", wantExit2: true, wantSub: `"permissionDecision":"deny"`},
		{client: "codex", wantExit2: true, wantSub: `"permissionDecision":"deny"`},
		{client: "cursor", wantExit2: false, wantSub: `"permission":"deny"`},
		{client: "gemini", wantExit2: false, wantSub: `"decision":"deny"`},
	}
	badInputs := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   \r\n\t  "},
		{"malformed_json", `{"hook_event_name": "PreToolUse", "tool_name": `},
	}
	for _, h := range harnesses {
		for _, bi := range badInputs {
			var outBuf, errBuf bytes.Buffer
			err := runGatePreToolUse(
				[]string{"-client", h.client, "-mode", "guardrail", "-credential", credPath},
				strings.NewReader(bi.raw),
				&outBuf,
				&errBuf,
			)
			if h.wantExit2 {
				var exitErr cliExitError
				if !errors.As(err, &exitErr) || exitErr.Code != 2 {
					t.Fatalf("harness=%s input=%s: expected exit 2 fail-closed, got err=%v out=%s", h.client, bi.name, err, outBuf.String())
				}
			} else if err != nil {
				t.Fatalf("harness=%s input=%s: expected clean exit 0 JSON deny, got err=%v out=%s", h.client, bi.name, err, outBuf.String())
			}
			if !strings.Contains(outBuf.String(), h.wantSub) {
				t.Fatalf("harness=%s input=%s: stdout missing %s; got %s", h.client, bi.name, h.wantSub, outBuf.String())
			}
		}
	}
}
