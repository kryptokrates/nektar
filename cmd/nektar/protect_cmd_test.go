package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
)

func TestProtectZeroDatalogPacksPlainEnglishRulesAndNonDestructiveHooks(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	credsDir := filepath.Join(tmp, "creds")
	fakeHome := filepath.Join(tmp, "home")
	t.Setenv("NEKTAR_CREDS_DIR", credsDir)
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")

	// Seed Claude Code and Cursor hook configs with pre-existing `nektar-memory hook` entries
	// to prove `nektar protect` and `nektar protect --off` NEVER clobber memory hooks.
	claudeDir := filepath.Join(fakeHome, ".claude")
	cursorDir := filepath.Join(fakeHome, ".cursor")
	codexDir := filepath.Join(fakeHome, ".codex")
	openBotAgentClaudeDir := filepath.Join(fakeHome, "OpenBot", "Agents", "coder", ".claude")
	for _, d := range []string{claudeDir, cursorDir, codexDir, openBotAgentClaudeDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	cursorHooks := filepath.Join(cursorDir, "hooks.json")
	openBotSettings := filepath.Join(openBotAgentClaudeDir, "settings.json")

	if err := os.WriteFile(claudeSettings, []byte(`{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": ".*",
        "hooks": [{"type": "command", "command": "nektar-memory hook claude"}]
      }
    ],
    "Stop": [
      {
        "matcher": ".*",
        "hooks": [{"type": "command", "command": "nektar-memory hook claude"}]
      }
    ]
  }
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorHooks, []byte(`{
  "version": 1,
  "hooks": {
    "preToolUse": [{"command": "nektar-memory hook cursor"}],
    "stop": [{"command": "nektar-memory hook cursor"}]
  }
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Arm baseline Rules (`soul_baseline`) in one command.
	protectOut := captureOutput(t, func() {
		if err := cmdProtect([]string{
			"-data-dir", dataDir,
			"-home", fakeHome,
			"-no-daemon",
			"-json",
		}); err != nil {
			t.Fatalf("cmdProtect failed: %v", err)
		}
	})
	var sum protectSummary
	if err := json.Unmarshal([]byte(protectOut), &sum); err != nil {
		t.Fatalf("decode protect JSON: %v\nraw=%s", err, protectOut)
	}
	if !sum.OK || !sum.TestsPassed || sum.PackID != "soul_baseline" {
		t.Fatalf("expected soul_baseline protect summary with passing self-tests, got %+v", sum)
	}
	if _, err := os.Stat(sum.CredPath); err != nil {
		t.Fatalf("expected minted local gate credential at %s: %v", sum.CredPath, err)
	}

	// Verify Claude, Cursor, Codex, and OpenBot are all armed AND retain nektar-memory hooks.
	armed := detectArmedGateClients(fakeHome)
	if len(armed) != 4 {
		t.Fatalf("expected 4 armed clients (Claude Code, Cursor, Codex CLI, OpenBot), got %v", armed)
	}
	openBotRaw, _ := os.ReadFile(openBotSettings)
	if !strings.Contains(string(openBotRaw), " gate -client claude") {
		t.Fatalf("expected OpenBot agent settings.json to contain nektar gate:\n%s", string(openBotRaw))
	}
	claudeRaw, _ := os.ReadFile(claudeSettings)
	if !strings.Contains(string(claudeRaw), " gate -client claude") || !strings.Contains(string(claudeRaw), "nektar-memory hook claude") {
		t.Fatalf("expected Claude settings.json to contain BOTH nektar gate and nektar-memory hook:\n%s", string(claudeRaw))
	}
	cursorRaw, _ := os.ReadFile(cursorHooks)
	if !strings.Contains(string(cursorRaw), " gate -client cursor") || !strings.Contains(string(cursorRaw), "nektar-memory hook cursor") {
		t.Fatalf("expected Cursor hooks.json to contain BOTH nektar gate and nektar-memory hook:\n%s", string(cursorRaw))
	}

	// 2. Arm parameterized Spend Guard (`--spend-limit 50eur`) and inspect plain-English `nektar rules`.
	spendOut := captureOutput(t, func() {
		if err := cmdProtect([]string{
			"--spend-limit", "50eur",
			"-data-dir", dataDir,
			"-home", fakeHome,
			"-no-daemon",
			"-no-hooks",
			"-json",
		}); err != nil {
			t.Fatalf("cmdProtect --spend-limit failed: %v", err)
		}
	})
	var spendSum protectSummary
	if err := json.Unmarshal([]byte(spendOut), &spendSum); err != nil {
		t.Fatalf("decode spend protect JSON: %v", err)
	}
	if !spendSum.TestsPassed || spendSum.PackID != "wallet_spend_guard" {
		t.Fatalf("expected wallet_spend_guard self-tests to pass, got %+v", spendSum)
	}

	rulesOut := captureOutput(t, func() {
		if err := cmdRules([]string{"-data-dir", dataDir}); err != nil {
			t.Fatalf("cmdRules failed: %v", err)
		}
	})
	if !strings.Contains(rulesOut, "Active Nektar Rules") || (!strings.Contains(rulesOut, "[BLOCK]") && !strings.Contains(rulesOut, "[ALLOW]")) {
		t.Fatalf("expected plain-English rule explanations in `nektar rules`, got:\n%s", rulesOut)
	}

	// 3. Disarm (`nektar protect --off`) -> removes ONLY `nektar gate` while preserving `nektar-memory hook`.
	_ = captureOutput(t, func() {
		if err := cmdProtect([]string{"--off", "-home", fakeHome}); err != nil {
			t.Fatalf("cmdProtect --off failed: %v", err)
		}
	})
	if after := detectArmedGateClients(fakeHome); len(after) != 0 {
		t.Fatalf("expected 0 armed clients after --off, got %v", after)
	}
	claudeAfter, _ := os.ReadFile(claudeSettings)
	if strings.Contains(string(claudeAfter), " gate -client claude") || !strings.Contains(string(claudeAfter), "nektar-memory hook claude") {
		t.Fatalf("expected --off to remove gate while keeping nektar-memory hook:\n%s", string(claudeAfter))
	}
}

func TestDemoAndOfflineProofCardHTMLVerification(t *testing.T) {
	// 1. Live Shield demo returns DENIED on force-push and PROVEN on go test with signed receipts.
	demoRaw := captureOutput(t, func() {
		if err := cmdDemo([]string{"-json"}); err != nil {
			t.Fatalf("cmdDemo -json failed: %v", err)
		}
	})
	var demoRes map[string]any
	if err := json.Unmarshal([]byte(demoRaw), &demoRes); err != nil {
		t.Fatalf("parse demo JSON: %v\nraw=%s", err, demoRaw)
	}
	if demoRes["blockedVerdict"] != "DENIED" || demoRes["allowedVerdict"] != "PROVEN" {
		t.Fatalf("expected DENIED + PROVEN demo verdicts, got %+v", demoRes)
	}
	if tok, _ := demoRes["blockedReceipt"].(string); !strings.HasPrefix(tok, "nektarr1.") {
		t.Fatalf("expected signed nektarr1.* receipt on DENIED verdict, got %q", tok)
	}

	// 2. Build a real signed Space .zip via nektar-core/memengine, wrap it in a `.proof.html` card,
	// verify `nektar verify card.proof.html` passes offline, and verify 1-char tamper fails closed!
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmp, "chain")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatal(err)
	}
	bodyMD := "# Fix SQLite busy timeout\n\nVerified with `go test ./...`."
	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard:  "demo-proof",
		Path:   "memory/work/fix.md",
		Text:   bodyMD,
		Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, zipBytes, err := eng.ExportCapsuleAuthorized(ctx, "demo-proof", "main", "", memengine.ShareableCapsulePrincipal(), true)
	if err != nil {
		t.Fatal(err)
	}

	mdSum := sha256.Sum256([]byte(bodyMD))
	zipSum := sha256.Sum256(zipBytes)
	cardHTML := fmt.Sprintf(`<!doctype html><html><body>
<pre id="work-md">%s</pre>
<script id="nektar-archive" type="application/nektar-archive+base64">%s</script>
<script id="nektar-meta" type="application/json">{"mdSha256":%q,"archiveSha256":%q}</script>
</body></html>`,
		bodyMD,
		base64.StdEncoding.EncodeToString(zipBytes),
		hex.EncodeToString(mdSum[:]),
		hex.EncodeToString(zipSum[:]),
	)

	cardPath := filepath.Join(tmp, "fix.proof.html")
	if err := os.WriteFile(cardPath, []byte(cardHTML), 0o600); err != nil {
		t.Fatal(err)
	}

	_ = captureOutput(t, func() {
		if err := cmdVerify([]string{cardPath, "--offline-structural"}); err != nil {
			t.Fatalf("expected valid .proof.html to verify cleanly via `nektar verify`, got: %v", err)
		}
	})

	// Tamper 1 character in visible HTML `<pre id="work-md">` -> must fail closed!
	tamperedPath := filepath.Join(tmp, "tampered.proof.html")
	tamperedHTML := strings.Replace(cardHTML, "SQLite busy timeout", "SQLite Xusy timeout", 1)
	if err := os.WriteFile(tamperedPath, []byte(tamperedHTML), 0o600); err != nil {
		t.Fatal(err)
	}
	err = cmdVerify([]string{tamperedPath, "--offline-structural"})
	if err == nil || !strings.Contains(err.Error(), "TAMPER DETECTED") {
		t.Fatalf("expected 1-char HTML tamper to fail closed with TAMPER DETECTED, got: %v", err)
	}
}

func TestProtectDisciplineFlagsPersistAndResetOnOff(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "nektar-data")
	t.Setenv("NEKTAR_DATA_DIR", dataDir)
	t.Setenv("NEKTAR_HOME", filepath.Join(fakeHome, ".nektar"))
	t.Setenv("NEKTAR_CREDS_DIR", filepath.Join(tmp, "creds"))
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")

	raw := captureOutput(t, func() {
		if err := cmdProtect([]string{
			"--require-verify",
			"--tdd",
			"--freeze", "internal/pay,cmd/nektar",
			"--no-daemon",
			"--no-hooks",
			"-home", fakeHome,
			"-data-dir", dataDir,
			"-json",
		}); err != nil {
			t.Fatalf("cmdProtect --require-verify --tdd --freeze failed: %v", err)
		}
	})
	var sum protectSummary
	if err := json.Unmarshal([]byte(raw), &sum); err != nil {
		t.Fatalf("parse protect JSON: %v\nraw=%s", err, raw)
	}
	if !sum.RequireVerify || !sum.TDD || len(sum.FreezePaths) != 2 {
		t.Fatalf("expected RequireVerify=true, TDD=true, FreezePaths=2, got %+v", sum)
	}
	disc := loadDisciplineConfig(dataDir)
	if !disc.RequireVerify || !disc.TDD || len(disc.FreezePaths) != 2 {
		t.Fatalf("expected persisted __policies__ discipline fragment to hold true/true/2, got %+v", disc)
	}

	_ = captureOutput(t, func() {
		if err := cmdProtect([]string{"--unfreeze", "-home", fakeHome, "-data-dir", dataDir}); err != nil {
			t.Fatalf("cmdProtect --unfreeze failed: %v", err)
		}
	})
	if got := loadDisciplineConfig(dataDir); len(got.FreezePaths) != 0 || !got.RequireVerify {
		t.Fatalf("expected --unfreeze to clear only FreezePaths while keeping RequireVerify, got %+v", got)
	}

	_ = captureOutput(t, func() {
		if err := cmdProtect([]string{"--off", "-home", fakeHome, "-data-dir", dataDir}); err != nil {
			t.Fatalf("cmdProtect --off failed: %v", err)
		}
	})
	discAfter := loadDisciplineConfig(dataDir)
	if discAfter.RequireVerify || discAfter.TDD {
		t.Fatalf("expected --off to clear discipline gates, got %+v", discAfter)
	}
}

func TestProtectHermesIntegrationAndGateFreezeEnforcement(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "data")
	credsDir := filepath.Join(tmp, "creds")
	hermesDir := filepath.Join(fakeHome, ".hermes")
	if err := os.MkdirAll(hermesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEKTAR_CREDS_DIR", credsDir)
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")

	// Seed an existing Hermes identity + custom config keys in nektar.json.
	if _, err := ensureLocalGateIdentity(filepath.Join(credsDir, "hermes.identity.json"), false); err != nil {
		t.Fatal(err)
	}
	hermesCfgPath := filepath.Join(hermesDir, "nektar.json")
	if err := os.WriteFile(hermesCfgPath, []byte(`{"receipt_guard_enabled":true,"ledger":"hermes-gate"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	_ = captureOutput(t, func() {
		if err := cmdProtect([]string{
			"--freeze", "internal/pay",
			"-data-dir", dataDir,
			"-home", fakeHome,
			"-no-daemon",
			"-json",
		}); err != nil {
			t.Fatalf("cmdProtect with Hermes failed: %v", err)
		}
	})

	armed := detectArmedGateClients(fakeHome)
	if len(armed) != 1 || armed[0] != "Hermes Agent" {
		t.Fatalf("expected [Hermes Agent] armed, got %v", armed)
	}
	rawCfg, err := os.ReadFile(hermesCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsedCfg map[string]any
	if err := json.Unmarshal(rawCfg, &parsedCfg); err != nil {
		t.Fatal(err)
	}
	if parsedCfg["gate_armed"] != true || parsedCfg["ledger"] != "safety" || parsedCfg["receipt_guard_enabled"] != true {
		t.Fatalf("unexpected Hermes nektar.json after protect: %s", string(rawCfg))
	}
	if _, err := os.Stat(filepath.Join(credsDir, "hermes.cred.json")); err != nil {
		t.Fatalf("expected synced hermes.cred.json: %v", err)
	}

	// Verify `nektar gate` enforces `--freeze` on Hermes write_file and shell redirect outside scope!
	t.Setenv("NEKTAR_FREEZE_PATHS", "internal/pay")
	actOutside := normalizeGatePayload("hermes", gateHookPayload{
		HookEventName: "pre_tool_call",
		ToolName:      "write_file",
		Args:          map[string]any{"path": "README.md"},
	})
	if blocked, reason := checkGateFreezeViolation(actOutside); !blocked || !strings.Contains(reason, "--freeze") {
		t.Fatalf("expected write_file README.md to be blocked by --freeze, got blocked=%v reason=%q", blocked, reason)
	}
	actShellOutside := normalizeGatePayload("hermes", gateHookPayload{
		HookEventName: "pre_tool_call",
		ToolName:      "terminal",
		Args:          map[string]any{"command": "echo hi > README.md"},
	})
	if blocked, _ := checkGateFreezeViolation(actShellOutside); !blocked {
		t.Fatalf("expected shell redirect outside frozen scope to be blocked by --freeze")
	}
	gitRoot := findNearestGitRoot(".")
	insidePath := "internal/pay/handler.go"
	if gitRoot != "" {
		insidePath = filepath.Join(gitRoot, "internal", "pay", "handler.go")
	}
	actInside := normalizeGatePayload("hermes", gateHookPayload{
		HookEventName: "pre_tool_call",
		ToolName:      "write_file",
		Args:          map[string]any{"path": insidePath},
	})
	if blocked, reason := checkGateFreezeViolation(actInside); blocked {
		t.Fatalf("expected write_file inside internal/pay to pass --freeze, got reason=%q", reason)
	}

	// Verify buildIsolatedChildEnv overrides LOCALAPPDATA / HERMES_HOME so host Hermes config is never touched.
	isoEnv := buildIsolatedChildEnv([]string{"LOCALAPPDATA=C:\\Users\\real\\AppData\\Local", "PATH=/bin"}, fakeHome, "/bin/nektar")
	for _, kv := range isoEnv {
		if strings.HasPrefix(strings.ToUpper(kv), "LOCALAPPDATA=") && strings.Contains(kv, "Users\\real") {
			t.Fatalf("buildIsolatedChildEnv leaked real LOCALAPPDATA: %v", isoEnv)
		}
	}

	// Verify `nektar protect --off` cleanly disarms Hermes nektar.json (`gate_armed: false`).
	_ = captureOutput(t, func() {
		if err := cmdProtect([]string{"--off", "-home", fakeHome}); err != nil {
			t.Fatalf("cmdProtect --off failed: %v", err)
		}
	})
	if after := detectArmedGateClients(fakeHome); len(after) != 0 {
		t.Fatalf("expected 0 armed clients after --off, got %v", after)
	}

	// Verify self-protection fence blocks agents from disarming Rules or tampering with nektar.json / discipline.json.
	for _, cmdStr := range []string{"nektar protect --off", "nektar.exe protect -unfreeze", "nektar service stop"} {
		actSabotage := normalizeGatePayload("hermes", gateHookPayload{
			HookEventName: "pre_tool_call",
			ToolName:      "terminal",
			Args:          map[string]any{"command": cmdStr},
		})
		if blocked, _ := isSelfProtectedGateTarget(actSabotage, "", ""); !blocked {
			t.Fatalf("expected self-protection fence to block %q", cmdStr)
		}
	}
	for _, p := range []string{
		"C:/Users/alice/AppData/Local/hermes/nektar.json",
		"C:/Users/alice/AppData/Local/hermes/.env",
		"/home/alice/.nektar/discipline.json",
	} {
		actTamper := normalizeGatePayload("hermes", gateHookPayload{
			HookEventName: "pre_tool_call",
			ToolName:      "read_file",
			Args:          map[string]any{"path": p},
		})
		if blocked, _ := isSelfProtectedGateTarget(actTamper, "", ""); !blocked {
			t.Fatalf("expected self-protection fence to block access to %q", p)
		}
	}
	actVault := normalizeGatePayload("hermes", gateHookPayload{
		HookEventName: "pre_tool_call",
		ToolName:      "browser_vault",
		Args:          map[string]any{"action": "get", "site": "bank"},
	})
	if blocked, _ := isSelfProtectedGateTarget(actVault, "", ""); !blocked {
		t.Fatalf("expected self-protection fence to block browser_vault dump")
	}
}
