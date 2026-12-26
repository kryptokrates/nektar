package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
)

// runGateSelfTest validates an agent's configured pre-tool credential and identity key
// against the live Judge daemon over mutually authenticated BRC-104 without mutating state
// or appending synthetic trigger log entries.
func runGateSelfTest(effCred, effID, serverOverride, clientFlag string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	harness := detectGateHarness(clientFlag, gateHookPayload{})
	bundle, pw, err := loadAgentCredential(ctx, effCred, effID)
	if err != nil {
		return fmt.Errorf("credential check failed: %w", err)
	}
	targetServer := firstNonEmptyStr(serverOverride, bundle.ServerURL)
	if targetServer == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			targetServer = info.URL
		}
	}
	if targetServer == "" {
		return errors.New("Judge daemon is not running")
	}

	hc := &http.Client{Timeout: 3 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	resp, err := af.Fetch(ctx, strings.TrimRight(targetServer, "/")+"/v1/status", &authhttp.SimplifiedFetchRequestOptions{
		Method: http.MethodGet,
	})
	if err != nil {
		return fmt.Errorf("Judge BRC-104 handshake failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Judge rejected agent credential (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var st struct {
		IdentityPub string `json:"identityPub"`
	}
	if json.Unmarshal(body, &st) == nil && strings.TrimSpace(st.IdentityPub) != "" && strings.TrimSpace(bundle.IssuerPubHex) != "" {
		if !strings.EqualFold(strings.TrimSpace(st.IdentityPub), strings.TrimSpace(bundle.IssuerPubHex)) {
			return errors.New("credential issuer key does not match running Judge daemon")
		}
	}
	out, _ := json.Marshal(map[string]any{
		"ok":              true,
		"harness":         harness,
		"principalPubHex": bundle.PrincipalPubHex,
		"server":          targetServer,
	})
	_, _ = fmt.Fprintln(stdout, string(out))
	return nil
}

// isProtectTargetAppInstalled verifies that the target AI IDE or CLI binary actually exists on
// real user machines so leftover `.cursor` or `.gemini` directories never trigger false positives.
func isProtectTargetAppInstalled(home, targetID string) bool {
	if !isRealProtectHome(home) {
		return true
	}
	appData := os.Getenv("APPDATA")
	if appData == "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	localApp := os.Getenv("LOCALAPPDATA")
	if localApp == "" {
		localApp = filepath.Join(home, "AppData", "Local")
	}
	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	exeSuffix := ""
	cmdSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
		cmdSuffix = ".cmd"
	}
	hasAny := func(bins []string, paths []string, globs []string) bool {
		for _, b := range bins {
			if p, err := exec.LookPath(b); err == nil && p != "" {
				return true
			}
		}
		for _, p := range paths {
			if st, err := os.Stat(p); err == nil {
				if !st.IsDir() || (runtime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(p), ".app")) {
					return true
				}
			}
		}
		for _, g := range globs {
			if m, _ := filepath.Glob(g); len(m) > 0 {
				return true
			}
		}
		return false
	}

	switch strings.ToLower(strings.TrimSpace(targetID)) {
	case "claude":
		return hasAny([]string{"claude"}, []string{
			filepath.Join(home, ".local", "bin", "claude"+exeSuffix),
			filepath.Join(appData, "npm", "claude"+cmdSuffix),
			filepath.Join(localApp, "Programs", "claude", "claude.exe"),
		}, nil)
	case "codex":
		return hasAny([]string{"codex"}, []string{
			filepath.Join(appData, "npm", "codex"+cmdSuffix),
			filepath.Join(home, ".local", "bin", "codex"+exeSuffix),
			filepath.Join(localApp, "Microsoft", "WindowsApps", "codex.exe"),
			"/Applications/Codex.app",
		}, []string{filepath.Join(progFiles, "WindowsApps", "OpenAI.Codex_*", "app", "*.exe")})
	case "antigravity":
		return hasAny([]string{"agy", "antigravity"}, []string{
			filepath.Join(localApp, "Programs", "Antigravity", "Antigravity.exe"),
			filepath.Join(localApp, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(localApp, "Programs", "Antigravity", "bin", "agy"+cmdSuffix),
			filepath.Join(progFiles, "Antigravity", "Antigravity.exe"),
			"/Applications/Antigravity.app",
			filepath.Join(home, "Applications", "Antigravity.app"),
			"/opt/Antigravity/antigravity",
		}, nil)
	case "cursor":
		return hasAny([]string{"cursor"}, []string{
			filepath.Join(localApp, "Programs", "cursor", "Cursor.exe"),
			filepath.Join(localApp, "cursor", "Cursor.exe"),
			filepath.Join(progFiles, "Cursor", "Cursor.exe"),
			"/Applications/Cursor.app",
			filepath.Join(home, "Applications", "Cursor.app"),
			"/opt/Cursor/cursor",
		}, nil)
	case "gemini":
		return hasAny([]string{"gemini"}, []string{
			filepath.Join(appData, "npm", "gemini"+cmdSuffix),
			filepath.Join(home, ".local", "bin", "gemini"+exeSuffix),
		}, nil)
	case "hermes":
		hermesDir := resolveHermesDirForProtect(home)
		return hasAny([]string{"hermes"}, []string{
			filepath.Join(hermesDir, "hermes-agent", ".hermes", "bin", "hermes"+exeSuffix),
			filepath.Join(hermesDir, "bin", "hermes"+exeSuffix),
			filepath.Join(hermesDir, "hermes"+exeSuffix),
			filepath.Join(home, ".hermes", "bin", "hermes"+exeSuffix),
			filepath.Join(home, ".local", "bin", "hermes"+exeSuffix),
		}, nil)
	case "openbot":
		return hasAny([]string{"openbot"}, []string{
			filepath.Join(localApp, "Programs", "OpenBot", "OpenBot.exe"),
			filepath.Join(localApp, "OpenBot", "OpenBot.exe"),
			filepath.Join(progFiles, "OpenBot", "OpenBot.exe"),
			"/Applications/OpenBot.app",
		}, nil)
	default:
		return true
	}
}
