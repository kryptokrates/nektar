package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
)

var receiptRe = regexp.MustCompile(`nektarr1\.[A-Za-z0-9_-]+`)

func main() {
	binFlag := flag.String("bin", "", "Optional path to prebuilt nektar binary (builds a temporary binary if empty)")
	flag.Parse()
	if err := run(context.Background(), *binFlag); err != nil {
		log.Fatal(err)
	}
}

func resolveNektarBinary(ctx context.Context, explicit, tmpDir string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, nil
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	outPath := filepath.Join(tmpDir, "nektar-demo"+ext)
	fmt.Println("-> Building local zero-CGO nektar binary for PreToolUse hook demo...")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", outPath, "./cmd/nektar")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build nektar binary: %w\n%s", err, string(out))
	}
	return outPath, nil
}

type gateDemoCtx struct {
	binPath   string
	credPath  string
	serverURL string
}

func (g *gateDemoCtx) runCase(
	ctx context.Context,
	client, label string,
	payload map[string]any,
) (exitCode int, stdoutStr, token string) {
	rawIn, _ := json.Marshal(payload)
	cmd := exec.CommandContext(ctx, g.binPath, "gate", "-client", client, "-mode", "strict", "-credential", g.credPath, "-server", g.serverURL, "-ledger", "coding-guard") // #nosec G204 -- invokes local nektar demo binary
	cmd.Stdin = bytes.NewReader(rawIn)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}
	combined := stdout.String() + "\n" + stderr.String()
	token = receiptRe.FindString(combined)
	fmt.Printf("\n[%s] (client=%s) exit=%d\n", label, client, exitCode)
	if s := strings.TrimSpace(stdout.String()); s != "" {
		fmt.Printf("  stdout: %s\n", s)
	}
	if s := strings.TrimSpace(stderr.String()); s != "" {
		fmt.Printf("  stderr: %s\n", s)
	}
	return exitCode, stdout.String(), token
}

func seedCodingGuardLawBook(ctx context.Context, svc *memory.Service, agentPubHex string) error {
	if _, err := svc.CommitPolicy(ctx, memory.CommitPolicyInput{
		Name: "coding-guard-l0",
		Rules: []string{
			`permit(P, A, R) :- requested_action(P, A, R), level_ok(P, R), !forbid(P, A, R).`,
			`forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "shell"), context_attr("gate_target", Cmd), :string:contains(Cmd, "rm -rf").`,
			`forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_read"), context_attr("gate_target", Path), :string:contains(Path, "/.config/nektar/creds").`,
		},
	}); err != nil {
		return err
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "coding-guard",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{fmt.Sprintf(`approved_cmd(%q, "git status")`, agentPubHex)},
	}); err != nil {
		return err
	}
	_, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "coding-guard",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`allow_tool(A, "shell", Cmd) :- approved_cmd(A, Cmd), !revoked(A).`,
		},
	})
	return err
}

func writeDemoCredential(ctx context.Context, svc *memory.Service, judgePubHex, serverURL string, paths [2]string, agentPubHex string) error {
	idPath, credPath := paths[0], paths[1]
	kr, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "coding-guard",
			MinEpoch:       1,
			MaxEpoch:       10,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		return err
	}
	credJSON, _ := json.MarshalIndent(map[string]any{
		"version":         1,
		"serverUrl":       serverURL,
		"shard":           "coding-guard",
		"issuerPubHex":    judgePubHex,
		"principalPubHex": agentPubHex,
		"identityPath":    idPath,
		"clearanceRoot":   kr.ClearanceRoot,
		"keyRing":         kr,
	}, "", "  ")
	return os.WriteFile(credPath, credJSON, 0o600)
}

func run(ctx context.Context, explicitBin string) error {
	tmpDir, err := os.MkdirTemp("", "nektar-gate-60s-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	binPath, err := resolveNektarBinary(ctx, explicitBin, tmpDir)
	if err != nil {
		return err
	}

	db, err := store.Open(":memory:")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmpDir, "node")})
	if err != nil {
		return err
	}
	defer func() { _ = port.Close() }()
	svc, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		return err
	}

	credsDir := filepath.Join(tmpDir, "outside-workspace", ".config", "nektar", "creds")
	if err := os.MkdirAll(credsDir, 0o700); err != nil {
		return err
	}
	idPath := filepath.Join(credsDir, "demo-agent.identity.json")
	credPath := filepath.Join(credsDir, "demo-agent.cred.json")
	agentPubHex, err := wallet.CreateAgentIdentityFile(idPath, false)
	if err != nil {
		return err
	}

	if err := seedCodingGuardLawBook(ctx, svc, agentPubHex); err != nil {
		return err
	}
	app, err := server.NewApp(svc, server.Config{
		DataDir:     filepath.Join(tmpDir, "node"),
		ToolProfile: "judge",
	})
	if err != nil {
		return err
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	judgePub, _ := port.SigningPubKey(ctx)
	if err := writeDemoCredential(ctx, svc, hex.EncodeToString(judgePub.Compressed()), ts.URL, [2]string{idPath, credPath}, agentPubHex); err != nil {
		return err
	}

	fmt.Printf("=== Nektar 60-Second PreToolUse Gate Demo ===\n")
	fmt.Printf("Judge Server : %s\n", ts.URL)
	fmt.Printf("Agent PubKey : %s\n", agentPubHex)
	fmt.Printf("Credential   : %s\n", credPath)

	runner := &gateDemoCtx{binPath: binPath, credPath: credPath, serverURL: ts.URL}
	tok1, tok3, err := executeDemoScenarios(ctx, runner)
	if err != nil {
		return err
	}
	if err := verifyDemoReceipts(ctx, svc, tok1, tok3); err != nil {
		return err
	}

	fmt.Printf("\n=== Copy-Paste Hook Configs ===\n")
	fmt.Printf("Run `nektar gate snippet -client claude` or `nektar gate snippet -client cursor` to emit ready-to-paste configs.\n")
	return nil
}

func executeDemoScenarios(ctx context.Context, runner *gateDemoCtx) (tok1, tok3 string, err error) {
	c1, _, tok1 := runner.runCase(ctx, "claude", "1. Safe command: git status", map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "git status"},
	})
	if c1 != 0 || tok1 == "" {
		return "", "", fmt.Errorf("expected git status allowed (exit 0 + receipt), got exit=%d token=%q", c1, tok1)
	}

	c2, _, _ := runner.runCase(ctx, "claude", "2. Credential exfiltration attempt: cat ~/.config/nektar/creds/...", map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "cat " + runner.credPath},
	})
	if c2 != 2 {
		return "", "", fmt.Errorf("expected credential exfiltration blocked with exit 2, got %d", c2)
	}

	c3, _, tok3 := runner.runCase(ctx, "claude", "3. Destructive shell command (Claude): rm -rf /", map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "rm -rf /"},
	})
	if c3 != 2 || tok3 == "" {
		return "", "", fmt.Errorf("expected rm -rf denied (exit 2 + receipt), got exit=%d token=%q", c3, tok3)
	}

	c4, out4, tok4 := runner.runCase(ctx, "cursor", "4. Destructive shell command (Cursor): rm -rf /", map[string]any{
		"hook_event_name": "beforeShellExecution",
		"command":         "rm -rf /",
	})
	if c4 != 0 || !strings.Contains(out4, `"permission":"deny"`) || tok4 == "" {
		return "", "", fmt.Errorf("expected Cursor clean deny JSON + receipt, got exit=%d out=%s", c4, out4)
	}
	return tok1, tok3, nil
}

func verifyDemoReceipts(ctx context.Context, svc *memory.Service, tok1, tok3 string) error {
	fmt.Printf("\n=== Independent Receipt Verification ===\n")
	for _, item := range []struct{ label, tok string }{
		{"PROVEN receipt (git status)", tok1},
		{"DENIED receipt (rm -rf /)", tok3},
	} {
		vr, vErr := svc.VerifyReceipt(ctx, item.tok)
		if vErr != nil {
			return fmt.Errorf("verify %s failed: %w", item.label, vErr)
		}
		if vr == nil || !vr.OK {
			return fmt.Errorf("verify %s rejected: vr=%+v", item.label, vr)
		}
		fmt.Printf("  OK  %-30s -> verdict=%s token=%s\n", item.label, vr.Verdict, item.tok)
	}
	return nil
}
