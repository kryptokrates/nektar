package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if !strings.Contains(string(openBotRaw), " hook --client claude") {
		t.Fatalf("expected OpenBot agent settings.json to contain unified nektar hook:\n%s", string(openBotRaw))
	}
	claudeRaw, _ := os.ReadFile(claudeSettings)
	if !strings.Contains(string(claudeRaw), " hook --client claude") || !strings.Contains(string(claudeRaw), "nektar-memory hook claude") {
		t.Fatalf("expected Claude settings.json to contain unified nektar hook and preserve custom nektar-memory hook:\n%s", string(claudeRaw))
	}
	cursorRaw, _ := os.ReadFile(cursorHooks)
	if !strings.Contains(string(cursorRaw), " hook --client cursor") || !strings.Contains(string(cursorRaw), "nektar-memory hook cursor") {
		t.Fatalf("expected Cursor hooks.json to contain unified nektar hook and preserve custom nektar-memory hook:\n%s", string(cursorRaw))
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
	if strings.Contains(string(claudeAfter), " hook --client claude") || !strings.Contains(string(claudeAfter), "nektar-memory hook claude") {
		t.Fatalf("expected --off to remove unified nektar hook while keeping custom nektar-memory hook:\n%s", string(claudeAfter))
	}
}

func TestProtectCollapsesLegacyDualGateAndMemoryHookRunPreservingJSONCSiblings(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "home")
	claudeDir := filepath.Join(fakeHome, ".claude")
	if err := os.MkdirAll(claudeDir, 0o750); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	jsoncSeed := `// User JSONC comment with trailing commas
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": ".*",
        "hooks": [
          {"type": "command", "command": "nektar gate -client claude -mode strict -space safety -credential \"/old.cred.json\""},
          {"type": "command", "command": "nektar-memory hook run --provider=claude-code"},
          {"type": "command", "command": "pulsar hook pre-tool-use"},
        ],
      },
    ],
  },
}
`
	if err := os.WriteFile(claudeSettings, []byte(jsoncSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	res := syncGateHooksAcrossClients(fakeHome, "guardrail", "safety", "/new.cred.json", []string{"claude"}, false)
	if len(res) != 1 || res[0].Error != "" || !res[0].Changed {
		t.Fatalf("expected clean JSONC hook migration, got %+v", res)
	}
	gotBytes, _ := os.ReadFile(claudeSettings)
	got := string(gotBytes)
	if strings.Contains(got, "nektar gate") || strings.Contains(got, "nektar-memory hook run") || strings.Contains(got, "-space safety") {
		t.Fatalf("expected legacy dual hooks and -space safety lock-in removed:\n%s", got)
	}
	if !strings.Contains(got, "hook --client claude") || !strings.Contains(got, "pulsar hook pre-tool-use") {
		t.Fatalf("expected single unified hook + preserved pulsar sibling hook:\n%s", got)
	}
}

func TestDemoShieldVerdicts(t *testing.T) {
	// Live Shield demo returns DENIED on force-push and PROVEN on go test with signed receipts.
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

	// Seed an existing Hermes identity + custom config keys in config.yaml (plus legacy nektar.json to verify retirement).
	if _, err := ensureLocalGateIdentity(filepath.Join(credsDir, "hermes.identity.json"), false); err != nil {
		t.Fatal(err)
	}
	hermesCfgPath := filepath.Join(hermesDir, "config.yaml")
	if err := os.WriteFile(hermesCfgPath, []byte("model:\n  name: claude\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermesDir, "nektar.json"), []byte(`{"gate_armed":true}`), 0o600); err != nil {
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
	cfgStr := string(rawCfg)
	if !strings.Contains(cfgStr, "model:") || !strings.Contains(cfgStr, "hooks:") || !strings.Contains(cfgStr, "pre_tool_call:") || !strings.Contains(cfgStr, "hook --client hermes") {
		t.Fatalf("unexpected Hermes config.yaml after protect: %s", cfgStr)
	}
	if _, err := os.Stat(filepath.Join(hermesDir, "nektar.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy nektar.json to be removed after protect")
	}
	if _, err := os.Stat(filepath.Join(hermesDir, "shell-hooks-allowlist.json")); err != nil {
		t.Fatalf("expected Hermes shell-hooks-allowlist.json to be seeded: %v", err)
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
		"C:/Users/alice/AppData/Local/hermes/config.yaml",
		"C:/Users/alice/AppData/Local/hermes/shell-hooks-allowlist.json",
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
