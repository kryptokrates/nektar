package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func defaultOutOfWorkspaceCredPath(agentName string) string {
	home, err := os.UserHomeDir()
	name := strings.TrimSpace(agentName)
	if name == "" {
		name = "agent"
	}
	if err != nil || home == "" {
		return filepath.Join(".config", "nektar", "creds", name+".cred.json")
	}
	return filepath.Join(home, ".config", "nektar", "creds", name+".cred.json")
}

func unwrapShellArgvCommand(parts []string) string {
	if len(parts) >= 3 {
		bin := strings.ToLower(filepath.Base(strings.ReplaceAll(parts[0], `\`, "/")))
		bin = strings.TrimSuffix(bin, ".exe")
		flag1 := strings.ToLower(strings.TrimSpace(parts[1]))
		switch bin {
		case "bash", "sh", "zsh", "dash", "ksh":
			if flag1 == "-c" || flag1 == "-lc" || flag1 == "-ic" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		case "cmd":
			if flag1 == "/c" || flag1 == "/k" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		case "powershell", "pwsh":
			if flag1 == "-command" || flag1 == "-c" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func isSafeDotenvTemplateTarget(resolvedTarget string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(strings.TrimSpace(resolvedTarget), `\`, "/")))
	switch base {
	case ".env.example", ".env.sample", ".env.template", ".env.dist", ".env.defaults":
		return true
	default:
		return false
	}
}

func isMCPToolPayload(lowerTool string, p gateHookPayload) bool {
	if strings.HasPrefix(lowerTool, "mcp__") ||
		strings.HasPrefix(lowerTool, "mcp:") ||
		strings.HasPrefix(lowerTool, "mcp.") ||
		strings.HasPrefix(lowerTool, "mcp_") {
		return true
	}
	if strings.TrimSpace(p.MCPServer) != "" {
		return true
	}
	if srv := extractStringKey(p.ToolInput, "mcp_server", "mcpServer"); srv != "" {
		return true
	}
	return false
}

func formatMCPGateTarget(rawTool string, p gateHookPayload, toolIn map[string]any) string {
	head := strings.TrimSpace(rawTool)
	if srv := strings.TrimSpace(firstNonEmptyStr(p.MCPServer, extractStringKey(toolIn, "mcp_server", "mcpServer"))); srv != "" &&
		!strings.HasPrefix(strings.ToLower(head), "mcp") {
		head = "mcp__" + srv + "__" + head
	}
	argHint := extractStringKey(toolIn, "target", "url", "uri", "endpoint", "path", "file_path", "command", "query", "id", "name")
	if argHint == "" && len(toolIn) > 0 {
		if raw, err := json.Marshal(toolIn); err == nil {
			argHint = string(raw)
		}
	}
	if argHint == "" {
		return head
	}
	return strings.TrimSpace(head + " " + argHint)
}

func isExplicitDeleteFileTool(lowerTool string) bool {
	switch lowerTool {
	case "delete", "delete_file", "remove_file", "unlink", "rm_file":
		return true
	default:
		return false
	}
}
