package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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

func filterAntigravityHookGroup(item any) (cleaned any, keepItem, removedGate bool) {
	m, okM := item.(map[string]any)
	if !okM {
		return item, true, false
	}
	inner, okI := m["hooks"].([]any)
	if !okI {
		if cmd, okC := m["command"].(string); okC && isNektarGateHookCommand(cmd) {
			return nil, false, true
		}
		return item, true, false
	}
	var keptInner []any
	removed := false
	for _, h := range inner {
		if hm, okH := h.(map[string]any); okH {
			if cmd, okC := hm["command"].(string); okC && isNektarGateHookCommand(cmd) {
				removed = true
				continue
			}
		}
		keptInner = append(keptInner, h)
	}
	if len(keptInner) == 0 {
		return nil, false, removed
	}
	cp := maps.Clone(m)
	cp["hooks"] = keptInner
	return cp, true, removed
}

func mergeAntigravityGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Antigravity hooks.json
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	nektarMap, _ := doc["nektar"].(map[string]any)
	if nektarMap == nil {
		if remove {
			return false, nil
		}
		nektarMap = map[string]any{"enabled": true}
	}
	var kept []any
	hadExisting := false
	if existing, ok := nektarMap["PreToolUse"].([]any); ok {
		for _, item := range existing {
			cleaned, keepItem, removed := filterAntigravityHookGroup(item)
			if removed {
				hadExisting = true
			}
			if keepItem {
				kept = append(kept, cleaned)
			}
		}
	}
	if remove {
		if !hadExisting {
			return false, nil
		}
		if len(kept) == 0 {
			delete(nektarMap, "PreToolUse")
		} else {
			nektarMap["PreToolUse"] = kept
		}
	} else {
		gateEntry := map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": cmdStr, "timeout": 10}},
		}
		nektarMap["PreToolUse"] = append([]any{gateEntry}, kept...)
	}
	doc["nektar"] = nektarMap
	return writeJSONConfigIfChanged(path, doc, origBytes)
}

// mergeDevinGateHookFile writes Devin's hooks.v1.json schema (top-level PreToolUse array).
func mergeDevinGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Devin hooks.v1.json
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	var kept []any
	hadExisting := false
	if existing, ok := doc["PreToolUse"].([]any); ok {
		for _, item := range existing {
			cleaned, keepItem, removed := filterAntigravityHookGroup(item)
			if removed {
				hadExisting = true
			}
			if keepItem {
				kept = append(kept, cleaned)
			}
		}
	}
	if remove {
		if !hadExisting {
			return false, nil
		}
		if len(kept) == 0 {
			delete(doc, "PreToolUse")
		} else {
			doc["PreToolUse"] = kept
		}
	} else {
		gateEntry := map[string]any{
			"matcher": ".*",
			"hooks":   []any{map[string]any{"type": "command", "command": cmdStr}},
		}
		doc["PreToolUse"] = append([]any{gateEntry}, kept...)
	}
	return writeJSONConfigIfChanged(path, doc, origBytes)
}

func filterWindsurfHookEntries(raw any) (kept []any, hadGate bool) {
	existing, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	for _, item := range existing {
		if m, okM := item.(map[string]any); okM {
			sc, _ := m["script"].(string)
			cm, _ := m["command"].(string)
			if isNektarGateHookCommand(sc) || isNektarGateHookCommand(cm) {
				hadGate = true
				continue
			}
		}
		kept = append(kept, item)
	}
	return kept, hadGate
}

// mergeWindsurfGateHookFile writes Windsurf Cascade Hooks (`pre_run_command`, `pre_write_code`, `pre_mcp_tool_use`).
func mergeWindsurfGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Windsurf hooks.json
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	hooksMap, _ := doc["hooks"].(map[string]any)
	if hooksMap == nil {
		if remove {
			return false, nil
		}
		hooksMap = make(map[string]any)
	}
	hadAny := false
	for _, evKey := range []string{"pre_run_command", "pre_write_code", "pre_mcp_tool_use"} {
		kept, hadGate := filterWindsurfHookEntries(hooksMap[evKey])
		hadAny = hadAny || hadGate
		switch {
		case remove && len(kept) == 0:
			delete(hooksMap, evKey)
		case remove:
			hooksMap[evKey] = kept
		default:
			entry := map[string]any{"name": "nektar-gate", "command": cmdStr, "script": cmdStr, "enabled": true}
			hooksMap[evKey] = append([]any{entry}, kept...)
		}
	}
	if remove && !hadAny {
		return false, nil
	}
	if len(hooksMap) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = hooksMap
	}
	return writeJSONConfigIfChanged(path, doc, origBytes)
}
