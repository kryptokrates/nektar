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
// under the live 3-Zone Default-Deny GlassWall (learn in guardrail, escalate+block in strict).
type GateStrictBlockInfo struct {
	Agent         string
	PrincipalPub  string
	Space         string
	ToolClass     string
	Target        string
	TargetServer  string
	CLIMode       string
	CLIExplicit   bool
	AuthFetch     *authhttp.AuthFetch
}

// ResolveGateUnprovable consults ~/.nektar/glass-wall.json live for UNPROVABLE outcomes.
// Returns (allow, reason). On guardrail+learn it saves only AST-safe coarse prefixes.
// On strict it files a secret-free gate_strict escalation on :18420 and returns exit-2 guidance.
func ResolveGateUnprovable(ctx context.Context, info GateStrictBlockInfo) (bool, string) {
	cfg, _ := glasswall.Load(glasswall.DefaultConfigPath())
	crownJewel := glasswall.IsCrownJewelAction(info.ToolClass, info.Target)
	mode := glasswall.ResolveEffectiveModeForAction(cfg, glasswall.ActionModeRequest{
		Agent:       info.Agent,
		Space:       info.Space,
		ToolClass:   info.ToolClass,
		Target:      info.Target,
		CLIFallback: info.CLIMode,
		CLIExplicit: info.CLIExplicit,
	})
	if mode == glasswall.ModeGuardrail {
		if cfg.IsLearnEnabled(info.Agent) {
			_, _ = glasswall.RecordLearnedPrefix(glasswall.DefaultLearnedPath(), info.Agent, info.Space, info.ToolClass, info.Target)
		}
		return true, fmt.Sprintf("UNPROVABLE allowed in guardrail mode (%s)", info.Space)
	}
	escID := fileGateStrictEscalation(ctx, info)
	prefix := "UNPROVABLE blocked in strict fail-closed mode"
	if crownJewel {
		prefix = "UNPROVABLE blocked — crown-jewel resource always enforces strict mode"
	}
	if escID != "" {
		return false, fmt.Sprintf("%s (%s) — escalation %s; approve: nektar rules glass-wall allow-once %s", prefix, info.Space, escID, escID)
	}
	return false, fmt.Sprintf("%s (%s)", prefix, info.Space)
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

// BuildGlassWallCLIDeps wires `nektar rules glasswall ...` to a live :18420 daemon over loopback HTTP.
func BuildGlassWallCLIDeps(baseURL, token string, stdout, stderr io.Writer) glasswall.CLIDeps {
	cli := &http.Client{Timeout: 15 * time.Second}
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
		resp, err := cli.Do(req) //nolint:gosec // G704: local daemon loopback URL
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
	return glasswall.CLIDeps{
		Stdout:        stdout,
		Stderr:        stderr,
		ResolvePubHex: ResolveLocalAgentPubHex,
		CommitAllow: func(ctx context.Context, spec glasswall.AllowRuleSpec) (*glasswall.CompiledAllowRule, error) {
			if baseURL == "" {
				return nil, fmt.Errorf("live daemon not running (start with `nektar up`)")
			}
			var res struct {
				Rule *glasswall.CompiledAllowRule `json:"rule"`
			}
			err := doJSON(ctx, http.MethodPost, "/v1/glass-wall/allow", spec, &res)
			return res.Rule, err
		},
		RevokeAllow: func(ctx context.Context, ruleID, space string, allProjects bool) error {
			if baseURL == "" {
				return fmt.Errorf("live daemon not running (start with `nektar up`)")
			}
			return doJSON(ctx, http.MethodPost, "/v1/glass-wall/revoke", map[string]any{
				"ruleId":      ruleID,
				"space":       space,
				"allProjects": allProjects,
			}, nil)
		},
		DecideEsc: func(ctx context.Context, escID string, approve bool, note string) error {
			if baseURL == "" {
				return fmt.Errorf("live daemon not running (start with `nektar up`)")
			}
			return doJSON(ctx, http.MethodPost, "/v1/escalations/"+url.PathEscape(escID)+"/decide", map[string]any{
				"approve": approve,
				"note":    note,
			}, nil)
		},
	}
}
