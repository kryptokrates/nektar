package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// GateStrictBlockInfo holds the minimal context needed to handle an UNPROVABLE gate result
// under the live 3-Zone Glass Wall backed by signed __policies__ / __access__ fragments.
type GateStrictBlockInfo struct {
	Agent        string
	PrincipalPub string
	Space        string
	ToolClass    string
	Target       string
	TargetServer string
	CLIMode        string
	CLIExplicit    bool
	ContextAttrs   map[string]string
	QuorumApproval bool
	AuthFetch      *authhttp.AuthFetch
}

// FetchLiveGlassWallConfig loads the live Glass Wall posture fragment from GET /v1/glass-wall/config.
// On missing transport, HTTP failure, or malformed JSON, callers MUST fail closed to strict.
func FetchLiveGlassWallConfig(ctx context.Context, targetServer string, af *authhttp.AuthFetch) (*glasswall.Config, error) {
	if af == nil || strings.TrimSpace(targetServer) == "" {
		return nil, fmt.Errorf("glasswall daemon transport unavailable")
	}
	resp, err := af.Fetch(ctx, strings.TrimRight(targetServer, "/")+"/v1/glass-wall/config", &authhttp.SimplifiedFetchRequestOptions{
		Method: http.MethodGet,
	})
	if err != nil || resp == nil {
		return nil, fmt.Errorf("glasswall config unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("glasswall config HTTP %d", resp.StatusCode)
	}
	var payload struct {
		OK     bool              `json:"ok"`
		Config *glasswall.Config `json:"config"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("glasswall config decode: %w", err)
	}
	if !payload.OK || payload.Config == nil || payload.Config.Version != glasswall.ConfigVersion {
		return nil, fmt.Errorf("glasswall config invalid payload")
	}
	return payload.Config, nil
}

func recordLiveGlassWallLearned(ctx context.Context, info GateStrictBlockInfo) {
	if info.AuthFetch == nil || strings.TrimSpace(info.TargetServer) == "" {
		return
	}
	prefix, err := glasswall.ValidateAndExtractPrefix(info.ToolClass, info.Target)
	if err != nil {
		return
	}
	body, mErr := json.Marshal(glasswall.LearnedEntry{
		Agent:      glasswall.NormalizeAgentID(info.Agent),
		Space:      info.Space,
		ToolClass:  info.ToolClass,
		Prefix:     prefix,
		Count:      1,
		LastAtUnix: time.Now().Unix(),
	})
	if mErr != nil {
		return
	}
	resp, fErr := info.AuthFetch.Fetch(ctx, strings.TrimRight(info.TargetServer, "/")+"/v1/glass-wall/learned", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    body,
	})
	if fErr == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

// ResolveGateUnprovable fetches live Glass Wall posture strictly from the daemon's signed
// __policies__ fragment (zero glass-wall.json fallback). Unreachable or corrupt responses fail
// closed to strict. On guardrail+learn it records AST-safe coarse prefixes to __access__.
func ResolveGateUnprovable(ctx context.Context, info GateStrictBlockInfo) (bool, string) {
	crownJewel := glasswall.IsCrownJewelAction(info.ToolClass, info.Target)
	cfg, cfgErr := FetchLiveGlassWallConfig(ctx, info.TargetServer, info.AuthFetch)
	mode := glasswall.ModeStrict
	if cfgErr == nil {
		mode = glasswall.ResolveEffectiveModeForAction(cfg, glasswall.ActionModeRequest{
			Agent:       info.Agent,
			Space:       info.Space,
			ToolClass:   info.ToolClass,
			Target:      info.Target,
			CLIFallback: info.CLIMode,
			CLIExplicit: info.CLIExplicit,
		})
	}
	if mode == glasswall.ModeGuardrail {
		if cfg.IsLearnEnabled(info.Agent) {
			recordLiveGlassWallLearned(ctx, info)
		}
		return true, fmt.Sprintf("UNPROVABLE allowed in guardrail mode (%s)", info.Space)
	}
	escID := fileGateStrictEscalation(ctx, info)
	prefix := "UNPROVABLE blocked in strict fail-closed mode"
	if crownJewel {
		prefix = "UNPROVABLE blocked — crown-jewel resource always enforces strict mode"
	} else if cfgErr != nil {
		prefix = "UNPROVABLE blocked — Glass Wall fragment config unavailable (fail-closed strict)"
	}
	if escID != "" {
		return false, fmt.Sprintf("%s (%s) — escalation %s; approve: nektar rules glass-wall allow-once %s", prefix, info.Space, escID, escID)
	}
	return false, fmt.Sprintf("%s (%s)", prefix, info.Space)
}

// ResolveGateApprovalRequired files a single-use `gate_quorum` escalation for `"when approved"` / `"without approval"` rules
// so the owner can approve once in Needs You or via `nektar rules glass-wall allow-once <esc-id>`.
func ResolveGateApprovalRequired(ctx context.Context, info GateStrictBlockInfo) string {
	info.QuorumApproval = true
	escID := fileGateStrictEscalation(ctx, info)
	if escID != "" {
		return fmt.Sprintf("Approval required by rule (%s) — escalation %s; approve: nektar rules glass-wall allow-once %s", info.Space, escID, escID)
	}
	return fmt.Sprintf("Approval required by rule (%s) for %s(%q)", info.Space, info.ToolClass, info.Target)
}

func fileGateStrictEscalation(ctx context.Context, info GateStrictBlockInfo) string {
	if info.AuthFetch == nil || strings.TrimSpace(info.TargetServer) == "" {
		return ""
	}
	atomTarget := info.Target
	if len(atomTarget) > 2048 {
		atomTarget = atomTarget[:2048]
	}
	qP := reasoning.QuoteMangleString(info.PrincipalPub)
	qC := reasoning.QuoteMangleString(info.ToolClass)
	qT := reasoning.QuoteMangleString(atomTarget)
	qAtom := fmt.Sprintf("allow_tool(%s, %s, %s)", qP, qC, qT)
	if _, ok := reasoning.ParseGroundFact(qAtom); !ok {
		qT = reasoning.QuoteMangleString("sha256:" + core.ToHex(core.SHA256([]byte(info.Target))))
		qAtom = fmt.Sprintf("allow_tool(%s, %s, %s)", qP, qC, qT)
	}
	payload := map[string]any{
		"shard":                info.Space,
		"agent":                glasswall.NormalizeAgentID(info.Agent),
		"toolClass":            info.ToolClass,
		"target":               info.Target,
		"queryAtom":            qAtom,
		"prohibitionQueryAtom": fmt.Sprintf("forbid_tool(%s, %s, %s)", qP, qC, qT),
		"queryFacts":           []string{fmt.Sprintf("req_tool(%s, %s, %s)", qP, qC, qT)},
		"actorPubHex":          info.PrincipalPub,
	}
	if len(info.ContextAttrs) > 0 {
		payload["contextAttrs"] = info.ContextAttrs
	}
	if info.QuorumApproval {
		payload["quorumApproval"] = true
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	resp, err := info.AuthFetch.Fetch(ctx, strings.TrimRight(info.TargetServer, "/")+"/v1/gate/escalations", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    body,
	})
	if err != nil || resp == nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return ""
	}
	var out struct {
		EscalationID string `json:"escalationId"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	return strings.TrimSpace(out.EscalationID)
}

// ResolveLocalAgentPubHex attempts to read PrincipalPubHex from ~/.config/nektar/creds/<agent>.cred.json.
func ResolveLocalAgentPubHex(agent string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	norm := glasswall.NormalizeAgentID(agent)
	for _, name := range []string{norm, strings.TrimSpace(agent)} {
		if name == "" {
			continue
		}
		p := filepath.Join(home, ".config", "nektar", "creds", name+".cred.json")
		raw, err := os.ReadFile(filepath.Clean(p)) // #nosec G304 -- standard local agent cred path
		if err != nil {
			continue
		}
		var b struct {
			PrincipalPubHex string `json:"principalPubHex"`
		}
		if json.Unmarshal(raw, &b) == nil && b.PrincipalPubHex != "" {
			return strings.ToLower(strings.TrimSpace(b.PrincipalPubHex))
		}
	}
	return ""
}

// BuildGlassWallCLIDeps wires `nektar rules glass-wall ...` strictly to a live :18420 daemon
// backed by signed __policies__ and __access__ fragments (zero local JSON sidecars).
func BuildGlassWallCLIDeps(baseURL, token string, stdout, stderr io.Writer) glasswall.CLIDeps {
	hc := &http.Client{Timeout: 15 * time.Second}
	doJSON := func(ctx context.Context, method, path string, in, out any) error {
		var rdr io.Reader
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				return err
			}
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, rdr) //nolint:gosec // G704: local daemon loopback URL
		if err != nil {
			return err
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := hc.Do(req) //nolint:gosec // G704: local daemon loopback URL
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("daemon HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		if out != nil && len(raw) > 0 {
			return json.Unmarshal(raw, out)
		}
		return nil
	}
	requireDaemon := func() error {
		if baseURL == "" {
			return fmt.Errorf("live daemon not running (start with `nektar up`)")
		}
		return nil
	}
	return glasswall.CLIDeps{
		Stdout:        stdout,
		Stderr:        stderr,
		ResolvePubHex: ResolveLocalAgentPubHex,
		LoadStatus: func(ctx context.Context, space string) (*glasswall.Config, []glasswall.LearnedEntry, error) {
			if err := requireDaemon(); err != nil {
				return nil, nil, err
			}
			path := "/v1/glass-wall/config"
			if strings.TrimSpace(space) != "" {
				path += "?space=" + url.QueryEscape(strings.TrimSpace(space))
			}
			var res struct {
				Config  *glasswall.Config        `json:"config"`
				Learned []glasswall.LearnedEntry `json:"learned"`
			}
			if err := doJSON(ctx, http.MethodGet, path, nil, &res); err != nil {
				return nil, nil, err
			}
			if res.Config == nil {
				res.Config = glasswall.NewDefaultConfig()
			}
			return res.Config, res.Learned, nil
		},
		ApplyAction: func(ctx context.Context, req map[string]any) (*glasswall.Config, error) {
			if err := requireDaemon(); err != nil {
				return nil, err
			}
			var res struct {
				Config *glasswall.Config `json:"config"`
			}
			err := doJSON(ctx, http.MethodPost, "/v1/glass-wall/config", req, &res)
			return res.Config, err
		},
		CommitAllow: func(ctx context.Context, spec glasswall.AllowRuleSpec) (*glasswall.CompiledAllowRule, error) {
			if err := requireDaemon(); err != nil {
				return nil, err
			}
			var res struct {
				Rule *glasswall.CompiledAllowRule `json:"rule"`
			}
			err := doJSON(ctx, http.MethodPost, "/v1/glass-wall/allow", spec, &res)
			return res.Rule, err
		},
		RevokeAllow: func(ctx context.Context, ruleID, space string, allProjects bool) error {
			if err := requireDaemon(); err != nil {
				return err
			}
			return doJSON(ctx, http.MethodPost, "/v1/glass-wall/revoke", map[string]any{
				"ruleId":      ruleID,
				"space":       space,
				"allProjects": allProjects,
			}, nil)
		},
		DecideEsc: func(ctx context.Context, escID string, approve bool, note string) error {
			if err := requireDaemon(); err != nil {
				return err
			}
			return doJSON(ctx, http.MethodPost, "/v1/escalations/"+url.PathEscape(escID)+"/decide", map[string]any{
				"approve": approve,
				"note":    note,
			}, nil)
		},
	}
}
