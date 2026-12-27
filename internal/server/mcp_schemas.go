package server

import "github.com/kryptokrates/nektar/internal/server/mcpschemas"

func compactJudgeInputSchema(toolName string) map[string]any {
	return mcpschemas.CompactJudgeInputSchema(toolName)
}
