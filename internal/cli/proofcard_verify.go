package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// BuildIsolatedChildEnv returns an env slice overriding HOME/XDG/APPDATA paths when homeOverride is provided.
func BuildIsolatedChildEnv(base []string, homeOverride, bridgeExe string) []string {
	overrides := make(map[string]string)
	if bridgeExe != "" {
		overrides["NEKTAR_MCP_BRIDGE_EXE"] = bridgeExe
	}
	if homeOverride != "" {
		overrides["HOME"] = homeOverride
		overrides["USERPROFILE"] = homeOverride
		overrides["APPDATA"] = filepath.Join(homeOverride, "AppData", "Roaming")
		overrides["LOCALAPPDATA"] = filepath.Join(homeOverride, "AppData", "Local")
		overrides["XDG_CONFIG_HOME"] = filepath.Join(homeOverride, ".config")
		overrides["HERMES_HOME"] = filepath.Join(homeOverride, ".hermes")
	}
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		matched := false
		for okKey := range overrides {
			if strings.EqualFold(k, okKey) {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, kv)
		}
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

// PromoteFragmentViaCompanionHTTP parses `<space>#<seq>` and posts `/v1/spaces/{space}/active-law` to nektar-memory.
func PromoteFragmentViaCompanionHTTP(ctx context.Context, memURL, memToken, ref, targetSpace, templateKind, targetPattern string) (map[string]any, error) {
	sp, seqStr, ok := strings.Cut(strings.TrimSpace(ref), "#")
	seq, err := strconv.ParseInt(strings.TrimSpace(seqStr), 10, 64)
	if !ok || strings.TrimSpace(sp) == "" || err != nil || seq <= 0 {
		return nil, errors.New("invalid --from-fragment (expected <space>#<seq>, e.g. project/nektar#42)")
	}
	payload, _ := json.Marshal(map[string]any{
		"space":         strings.TrimSpace(sp),
		"seq":           seq,
		"targetSpace":   strings.TrimSpace(targetSpace),
		"templateKind":  strings.TrimSpace(templateKind),
		"targetPattern": strings.TrimSpace(targetPattern),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(memURL, "/")+"/v1/spaces/"+url.PathEscape(strings.TrimSpace(sp))+"/active-law", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(memToken) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(memToken))
	}
	resp, err := (&http.Client{}).Do(req) //nolint:gosec // verified local loopback companion
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 300 {
		if msg, okM := out["error"].(string); okM && msg != "" {
			return nil, errors.New(msg)
		}
		return nil, fmt.Errorf("companion HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return out, nil
}
