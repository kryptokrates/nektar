package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar/internal/connprobe"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// runGateSelfTest validates an agent's configured pre-tool credential, identity key, and KeyRing
// against the live Judge daemon's /v1/adjudicate endpoint over mutually authenticated BRC-104
// without mutating state or appending synthetic trigger log entries.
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
	targetShard := firstNonEmptyStr(bundle.Shard, "safety")
	qP := reasoning.QuoteMangleString(bundle.PrincipalPubHex)
	reqBody, _ := json.Marshal(map[string]any{
		"shard":                targetShard,
		"queryAtom":            fmt.Sprintf(`allow_tool(%s, "self_test", "connprobe")`, qP),
		"prohibitionQueryAtom": fmt.Sprintf(`forbid_tool(%s, "self_test", "connprobe")`, qP),
		"keyRing":              bundle.KeyRing,
		"exportBundle":         false,
	})

	hc := &http.Client{Timeout: 3 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	resp, err := af.Fetch(ctx, strings.TrimRight(targetServer, "/")+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    reqBody,
	})
	if err != nil {
		return fmt.Errorf("Judge BRC-104 handshake failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Judge rejected agent credential (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var adj struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal(body, &adj); err != nil || strings.TrimSpace(adj.Verdict) == "" {
		return errors.New("invalid Judge adjudication response during self-test")
	}
	out, _ := json.Marshal(map[string]any{
		"ok":              true,
		"harness":         harness,
		"verdict":         adj.Verdict,
		"principalPubHex": bundle.PrincipalPubHex,
		"server":          targetServer,
	})
	_, _ = fmt.Fprintln(stdout, string(out))
	return nil
}

// isProtectTargetAppInstalled delegates to connprobe.ResolveHostAppPath on real user homes so
// leftover config directories never arm or report uninstalled ghost clients.
func isProtectTargetAppInstalled(home, targetID string) bool {
	if !isRealProtectHome(home) {
		return true
	}
	return connprobe.ResolveHostAppPath(home, targetID) != ""
}

func resolveDevinDirForProtect(home string) string {
	if runtime.GOOS == "windows" {
		if isRealProtectHome(home) {
			if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
				return filepath.Join(appData, "devin")
			}
		}
		return filepath.Join(home, "AppData", "Roaming", "devin")
	}
	return filepath.Join(home, ".config", "devin")
}
