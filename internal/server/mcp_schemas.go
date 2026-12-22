package server

// compactJudgeInputSchema returns a slim, plain-English JSON Schema for the 3 default "judge"
// Immune System MCP tools (`rules`, `adjudicate`, `verify`) while keeping all extended/operator
// fields accepted on the wire via the full Go input structs.
func compactJudgeInputSchema(toolName string) map[string]any {
	zoneProp := map[string]any{
		"type":        "string",
		"enum":        []string{"public", "working_memory", "locked_vault"},
		"description": "Access Zone (public = shareable & base bans; working_memory = private across local agents; locked_vault = hidden secrets)",
	}
	switch toolName {
	case "rules":
		entrySchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"zone":       zoneProp,
				"domain":     map[string]any{"type": "string"},
				"atoms":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ground Mangle atoms (for add_facts)"},
				"rules":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Stratified Mangle Horn clauses ending with . (for add_rules)"},
				"annotation": map[string]any{"type": "string"},
			},
		}
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"description": "list|status|schema|state|transitions|add_facts|add_rules|export_zip (default: list, or add_facts/add_rules when atoms/rules are provided)",
				},
				"ledger":             map[string]any{"type": "string", "description": "Law Book name (default: default)"},
				"zone":               zoneProp,
				"maxZone":            zoneProp,
				"domain":             map[string]any{"type": "string"},
				"atoms":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ground Mangle atoms for action=add_facts"},
				"rules":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Stratified Mangle Horn clauses ending with . for action=add_rules"},
				"annotation":         map[string]any{"type": "string"},
				"entries":            map[string]any{"type": "array", "items": entrySchema, "description": "Batch multi-zone fact or rule groups in 1 call"},
				"includeRules":       map[string]any{"type": "boolean"},
				"includeTransitions": map[string]any{"type": "boolean"},
			},
		}
	case "adjudicate":
		queryItemSchema := map[string]any{
			"type":     "object",
			"required": []string{"queryAtom"},
			"properties": map[string]any{
				"queryAtom":            map[string]any{"type": "string", "description": "Ground Mangle query atom to prove or refute"},
				"prohibitionQueryAtom": map[string]any{"type": "string", "description": "Optional Public-zone ban atom returning DENIED when triggered"},
				"queryFacts":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Temporary input_*/req_*/case_* facts for this check"},
			},
		}
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger":               map[string]any{"type": "string", "description": "Law Book name (default: default)"},
				"queryAtom":            map[string]any{"type": "string", "description": "Ground Mangle query atom (omit when batching via queries[])"},
				"prohibitionQueryAtom": map[string]any{"type": "string", "description": "Optional Public-zone ban atom returning DENIED when triggered"},
				"queryFacts":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Temporary input_*/req_*/case_* facts evaluated without persisting"},
				"queries":              map[string]any{"type": "array", "items": queryItemSchema, "description": "Batch 1..32 checks against one Law Book snapshot"},
				"maxZone":              zoneProp,
				"atAnchor":             map[string]any{"type": "integer", "description": "Optional historical batch number for replay"},
				"keyRing":              map[string]any{"type": "object", "description": "Optional scoped Handoff Key JSON"},
			},
		}
	case "verify":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":    map[string]any{"type": "string", "enum": []string{"token", "pr_proof", "bundle", "lawbook", "instance_dag"}, "description": "Verification target (default: auto-detect)"},
				"token":     map[string]any{"type": "string", "description": "Single nektarr1.* or nektarp1.* receipt token"},
				"tokens":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Batch up to 32 receipt tokens in 1 call"},
				"markdown":  map[string]any{"type": "string", "description": "PR / handoff Markdown containing embedded nektarr1.* or nektarp1.* tokens"},
				"bundle":    map[string]any{"type": "object", "description": "Standalone .receipt.json AuditBundle JSON"},
				"zipBase64": map[string]any{"type": "string", "description": "Base64-encoded signed .zip Law Book snapshot"},
				"queryAtom": map[string]any{"type": "string", "description": "Optional query atom for independent offline .zip replay"},
			},
		}
	default:
		return nil
	}
}
