package server

// compactJudgeInputSchema returns a slim, token-efficient JSON Schema for the 5 default "judge"
// MCP tools while keeping all extended/expert fields accepted on the wire via the full Go input structs.
// This cuts `tools/list` from ~36 KB (~9,000 tokens) to < 8 KB (~1,900 tokens), avoiding forced
// LLM `tool_describe` round-trips and slashing per-turn input token costs across agent harnesses.
func compactJudgeInputSchema(toolName string) map[string]any {
	switch toolName {
	case "assert_fact":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger":     map[string]any{"type": "string", "description": "Law Book name (default: default)"},
				"tier":       map[string]any{"type": "integer", "description": "Access Zone (0=Public, 25=Working Memory, 80=Locked Vault)"},
				"domain":     map[string]any{"type": "string"},
				"atoms":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ground Mangle atoms"},
				"annotation": map[string]any{"type": "string"},
				"entries":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Batch multi-tier groups"},
				"anchor":     map[string]any{"type": "boolean"},
			},
		}
	case "commit_rule":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger":  map[string]any{"type": "string", "description": "Law Book name"},
				"kind":    map[string]any{"type": "string", "description": "rules|policy"},
				"tier":    map[string]any{"type": "integer", "description": "Access Zone (0=Public bans, 25=Working Memory, 80=Locked Vault)"},
				"domain":  map[string]any{"type": "string"},
				"rules":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Mangle Horn clauses"},
				"entries": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Batch multi-tier groups"},
				"anchor":  map[string]any{"type": "boolean"},
			},
		}
	case "adjudicate":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger":               map[string]any{"type": "string", "description": "Law Book name"},
				"queryAtom":            map[string]any{"type": "string", "description": "Ground Mangle query atom"},
				"prohibitionQueryAtom": map[string]any{"type": "string"},
				"queryFacts":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ephemeral input_*/req_*/case_* facts"},
				"queries":              map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Batch 1..32 queries"},
				"maxTier":              map[string]any{"type": "integer"},
				"atAnchor":             map[string]any{"type": "integer"},
				"hubUrl":               map[string]any{"type": "string"},
				"offerId":              map[string]any{"type": "string"},
				"maxPriceSats":         map[string]any{"type": "integer"},
				"keyRing":              map[string]any{"type": "object", "description": "Scoped Handoff Key JSON"},
				"includeBundle":        map[string]any{"type": "boolean"},
			},
		}
	case "verify":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":         map[string]any{"type": "string", "description": "token|bundle|lawbook|instance_dag"},
				"token":          map[string]any{"type": "string", "description": "nektarr1.* token"},
				"tokens":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"bundle":         map[string]any{"type": "object"},
				"lawBookZipPath": map[string]any{"type": "string"},
				"queryAtom":      map[string]any{"type": "string"},
			},
		}
	case "ledger":
		return map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":       map[string]any{"type": "string", "description": "list|status|schema|state|transitions|anchor|export_zip|discover_offers|publish_offer|deploy_rulebook"},
				"ledger":       map[string]any{"type": "string"},
				"maxTier":      map[string]any{"type": "integer"},
				"includeRules": map[string]any{"type": "boolean"},
				"async":        map[string]any{"type": "boolean"},
				"hubUrl":       map[string]any{"type": "string"},
				"offerId":      map[string]any{"type": "string"},
				"title":        map[string]any{"type": "string"},
				"summary":      map[string]any{"type": "string"},
				"tunnel":       map[string]any{"type": "boolean"},
				"factEntries":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"ruleEntries":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"publishOffer": map[string]any{"type": "boolean"},
				"anchorAfter":  map[string]any{"type": "boolean"},
			},
		}
	default:
		return nil
	}
}
