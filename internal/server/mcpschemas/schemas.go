package mcpschemas

// CompactJudgeInputSchema returns a slim, plain-English JSON Schema for the 3 default "judge"
// Rules MCP tools (`rules`, `adjudicate`, `verify`) while keeping all extended/operator
// fields accepted on the wire via the full Go input structs.
func CompactJudgeInputSchema(toolName string) map[string]any {
	zoneProp := map[string]any{
		"type":        "string",
		"description": "Access Level: context (private across local AI agents) | public (safe to share & base bans) | vault (isolated secrets)",
	}
	spaceProp := map[string]any{
		"type":        "string",
		"description": "Space name (holds the Rules; default: default)",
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
					"description": "list|status|schema|rule_schema|state|transitions|add_facts|add_rules|draft_rule|list_drafts|export_json (default: list)",
				},
				"space":              spaceProp,
				"zone":               zoneProp,
				"maxZone":            zoneProp,
				"domain":             map[string]any{"type": "string"},
				"atoms":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ground Mangle atoms for action=add_facts"},
				"rules":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Stratified Mangle Horn clauses ending with . for action=add_rules"},
				"annotation":         map[string]any{"type": "string"},
				"entries":            map[string]any{"type": "array", "items": entrySchema, "description": "Batch multi-zone fact or rule groups in 1 call"},
				"spec":               map[string]any{"type": "object", "description": "UniversalRuleSpec DNF JSON for action=draft_rule (see rule_schema)"},
				"prose":              map[string]any{"type": "string", "description": "Plain-English rule summary for action=draft_rule"},
				"scope":              map[string]any{"type": "string", "description": "system|space for action=draft_rule"},
				"ilangSource":        map[string]any{"type": "string", "description": "Optional iLang source for action=draft_rule"},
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
		delegationSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"v":                 map[string]any{"type": "integer", "description": "2 (answer-bound) or 3 (async sub-decision)"},
				"delegator":         map[string]any{"type": "string", "description": "Sub-agent 33-byte compressed pubkey hex"},
				"decision":          map[string]any{"type": "string", "description": "Delegated sub-decision summary"},
				"signature":         map[string]any{"type": "string", "description": "Low-S DER ECDSA signature hex"},
				"subTransitionHash": map[string]any{"type": "string", "description": "Optional v3 sub-agent PostStateRoot 64-hex"},
				"subReceiptHash":    map[string]any{"type": "string", "description": "Optional v3 sub-agent ReceiptHash 64-hex"},
			},
		}
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"space":                 spaceProp,
				"queryAtom":             map[string]any{"type": "string", "description": "Ground Mangle query atom (omit when batching via queries[])"},
				"prohibitionQueryAtom":  map[string]any{"type": "string", "description": "Optional Public-zone ban atom returning DENIED when triggered"},
				"queryFacts":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Temporary input_*/req_*/case_* facts evaluated without persisting"},
				"queries":               map[string]any{"type": "array", "items": queryItemSchema, "description": "Batch 1..32 checks against one Rules snapshot"},
				"delegations":           map[string]any{"type": "array", "items": delegationSchema, "description": "Optional signed v2/v3 sub-agent delegation records (§16)"},
				"causalParentDecisions": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional 64-hex parent decision/transition hashes for causal chains (§16)"},
				"maxZone":               zoneProp,
				"atAnchor":              map[string]any{"type": "integer", "description": "Optional historical batch number for replay"},
				"keyRing":               map[string]any{"type": "object", "description": "Optional scoped Clearance KeyRing JSON"},
			},
		}
	case "verify":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"token", "pr_proof", "bundle", "lawbook", "instance_dag", "freshness_check", "freshness_watch", "freshness_list", "freshness_unwatch"}, "description": "Verification or freshness action (default: auto-detect)"},
				"token":           map[string]any{"type": "string", "description": "Single nektarr1.* or nektarp1.* proof token"},
				"tokens":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Batch up to 32 proof tokens in 1 call"},
				"markdown":        map[string]any{"type": "string", "description": "PR / handoff Markdown containing embedded nektarr1.* or nektarp1.* tokens"},
				"bundle":          map[string]any{"type": "object", "description": "Standalone AuditBundle proof JSON"},
				"lawBookJson":     map[string]any{"type": "object", "description": "Signed RFC 8259 nektar-lawbook/json Rules snapshot"},
				"lawBookJsonPath": map[string]any{"type": "string", "description": "Local .json path to a signed Rules snapshot (operator profile)"},
				"queryAtom":       map[string]any{"type": "string", "description": "Optional query atom for independent offline JSON Rules replay"},
				"shard":           map[string]any{"type": "string", "description": "Optional local Space name for freshness_check"},
				"shardTag":        map[string]any{"type": "string", "description": "64-hex pseudonymous shardTag for freshness_*"},
				"oldBatchN":       map[string]any{"type": "integer", "description": "Batch number where fragment was anchored"},
				"oldLeafHex":      map[string]any{"type": "string", "description": "64-hex fragment Leaf digest for freshness_*"},
				"label":           map[string]any{"type": "string", "description": "Optional human label for freshness_watch"},
				"freshHubs":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional Overlay Hub origins for freshness_*"},
				"offline":         map[string]any{"type": "boolean", "description": "Skip Overlay Hub network checks"},
				"force":           map[string]any{"type": "boolean", "description": "Bypass 5-minute freshness cache"},
			},
		}
	default:
		return nil
	}
}
