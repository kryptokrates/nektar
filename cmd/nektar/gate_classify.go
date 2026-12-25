package main

import (
	"encoding/json"
	"strings"
)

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
