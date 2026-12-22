package server

import (
	"context"
	"net/http"
	"strings"
)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

type callerLabelKey struct{}

// WithCallerLabel attaches a human-readable AI client label to ctx for access attribution.
func WithCallerLabel(ctx context.Context, label string) context.Context {
	if strings.TrimSpace(label) == "" {
		return ctx
	}
	return context.WithValue(ctx, callerLabelKey{}, strings.TrimSpace(label))
}

// CallerLabelFromContext returns the inferred AI client label from ctx, defaulting to "MCP Agent".
func CallerLabelFromContext(ctx context.Context) string {
	if ctx != nil {
		if v, ok := ctx.Value(callerLabelKey{}).(string); ok && v != "" {
			return v
		}
	}
	return "MCP Agent"
}

func inferCallerLabel(r *http.Request) string {
	if r == nil {
		return "MCP Agent"
	}
	if ag := strings.TrimSpace(r.Header.Get("X-Nektar-Agent")); ag != "" {
		return ag
	}
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	switch {
	case strings.Contains(ua, "claude"):
		return "Claude Code"
	case strings.Contains(ua, "cursor"):
		return "Cursor"
	case strings.Contains(ua, "codex"):
		return "Codex CLI"
	case strings.Contains(ua, "hermes"):
		return "Hermes"
	case strings.Contains(ua, "openclaw"):
		return "OpenClaw"
	case strings.Contains(ua, "antigravity") || strings.Contains(ua, "gemini"):
		return "Antigravity"
	case strings.Contains(ua, "windsurf"):
		return "Windsurf"
	case strings.Contains(ua, "zed"):
		return "Zed"
	case strings.Contains(ua, "vscode") || strings.Contains(ua, "visual studio code"):
		return "VS Code"
	case strings.Contains(ua, "mozilla") || strings.Contains(ua, "chrome") || strings.Contains(ua, "safari"):
		return "Browser"
	default:
		return "MCP Agent"
	}
}
