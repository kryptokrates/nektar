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
				"ledger":     map[string]any{"type": "string", "description": "Law Book shard name (default: default)"},
				"tier":       map[string]any{"type": "integer", "description": "CLKA tier: 0=public/prohibitions, 25=standard, 80=private"},
				"domain":     map[string]any{"type": "string", "description": "Optional domain scope (default: general)"},
				"atoms":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Strict ground Mangle atoms, e.g. [\"allergy(\\\"maya\\\",\\\"penicillin\\\")\"]"},
				"annotation": map[string]any{"type": "string", "description": "Optional display note"},
				"entries": map[string]any{
					"type":        "array",
					"description": "Batch multiple tier fact groups in 1 call",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"tier":       map[string]any{"type": "integer"},
							"domain":     map[string]any{"type": "string"},
							"atoms":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"annotation": map[string]any{"type": "string"},
						},
					},
				},
				"anchor": map[string]any{"type": "boolean", "description": "Anchor immediately on BSV"},
			},
		}
	case "commit_rule":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger": map[string]any{"type": "string", "description": "Law Book shard name"},
				"kind":   map[string]any{"type": "string", "description": "rules (default) | policy"},
				"tier":   map[string]any{"type": "integer", "description": "CLKA tier (0..100; prohibitions must be 0)"},
				"domain": map[string]any{"type": "string", "description": "Optional domain scope"},
				"rules":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Stratified Mangle Horn clauses (:le/:lt/:ge/:gt, !negation)"},
				"entries": map[string]any{
					"type":        "array",
					"description": "Batch multiple tier rule groups in 1 call",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"kind":   map[string]any{"type": "string"},
							"tier":   map[string]any{"type": "integer"},
							"domain": map[string]any{"type": "string"},
							"rules":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
					},
				},
				"anchor": map[string]any{"type": "boolean", "description": "Anchor immediately on BSV"},
			},
		}
	case "adjudicate":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ledger":               map[string]any{"type": "string", "description": "Law Book shard name"},
				"queryAtom":            map[string]any{"type": "string", "description": "Ground Mangle atom to prove/refute (omit when using queries[])"},
				"prohibitionQueryAtom": map[string]any{"type": "string", "description": "Optional prohibition atom producing DENIED"},
				"queryFacts":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ephemeral input_*/req_*/case_* ground facts (not persisted)"},
				"queries": map[string]any{
					"type":        "array",
					"description": "PREFERRED for >=2 cases on same ledger: batch 1..32 ground queries in ONE call instead of separate calls",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"queryAtom"},
						"properties": map[string]any{
							"queryAtom":            map[string]any{"type": "string"},
							"prohibitionQueryAtom": map[string]any{"type": "string"},
							"queryFacts":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
					},
				},
				"maxTier":       map[string]any{"type": "integer", "description": "Operator CLKA tier ceiling (e.g. 25 hides Tier 80 via GGM KeyRing)"},
				"atAnchor":      map[string]any{"type": "integer", "description": "Historical anchor batch N for time-travel replay"},
				"hubUrl":        map[string]any{"type": "string", "description": "Paid Hub mode: Hub URL hosting the offer"},
				"offerId":       map[string]any{"type": "string", "description": "Paid Hub mode: Offer ID (BRC-105 HTTP 402)"},
				"maxPriceSats":  map[string]any{"type": "integer", "description": "Paid Hub mode: max sats cap (default: 100)"},
				"keyRing":       map[string]any{"type": "object", "description": "Optional explicit signed GGM KeyRing JSON"},
				"includeBundle": map[string]any{"type": "boolean", "description": "Include full ~50KB AuditBundle (omit for normal checks)"},
			},
		}
	case "verify":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":           map[string]any{"type": "string", "description": "token|bundle|lawbook|instance_dag (auto-detected)"},
				"token":            map[string]any{"type": "string", "description": "Single nektarr1.* receipt token"},
				"tokens":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Batch up to 32 nektarr1.* tokens"},
				"bundle":           map[string]any{"type": "object", "description": "Standalone .receipt.json AuditBundle"},
				"lawBookZipBase64": map[string]any{"type": "string", "description": "Base64 signed .zip Law Book archive"},
				"lawBookZipPath":   map[string]any{"type": "string", "description": "Local file path to signed .zip Law Book archive (preferred over base64)"},
				"queryAtom":        map[string]any{"type": "string", "description": "Optional queryAtom for offline .zip UNPROVABLE replay"},
			},
		}
	case "ledger":
		return map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":             map[string]any{"type": "string", "description": "list|discover_offers|schema|state|transitions|anchor|export_zip|rotate_epoch|publish_offer|offer_manifest|revoke_offer|deploy_rulebook|instance_dag (use list for all local rulebooks; discover_offers with NO hubUrl queries default Hubs automatically and includes full signed manifests)"},
				"ledger":             map[string]any{"type": "string", "description": "Law Book shard name"},
				"maxTier":            map[string]any{"type": "integer", "description": "For action=schema: CLKA tier ceiling (e.g. 25 hides Tier 80)"},
				"includeRules":       map[string]any{"type": "boolean", "description": "For action=state: inline visible predicates & rules"},
				"includeTransitions": map[string]any{"type": "boolean", "description": "For action=state|anchor: include transition history"},
				"async":              map[string]any{"type": "boolean", "description": "For action=anchor|deploy_rulebook: queue anchor asynchronously"},
				"hubUrl":             map[string]any{"type": "string", "description": "Hub URL for offer/deploy actions"},
				"offerId":            map[string]any{"type": "string", "description": "Offer ID for publish/manifest/revoke"},
				"title":              map[string]any{"type": "string", "description": "Offer title"},
				"summary":            map[string]any{"type": "string", "description": "Offer summary"},
				"tunnel":             map[string]any{"type": "boolean", "description": "Enable outbound Hub reverse-tunnel (no public port)"},
				"maxPublicTier":      map[string]any{"type": "integer", "description": "Highest public tier exposed on Hub (default: 25)"},
				"verdictPriceSats":   map[string]any{"type": "integer", "description": "BRC-105 sats per paid verdict"},
				"factEntries":        map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "For deploy_rulebook: multi-tier fact groups"},
				"ruleEntries":        map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "For deploy_rulebook: multi-tier rule groups"},
				"publishOffer":       map[string]any{"type": "boolean", "description": "For deploy_rulebook: also publish Hub offer"},
				"anchorAfter":        map[string]any{"type": "boolean", "description": "For deploy_rulebook: anchor on BSV after commit"},
			},
		}
	default:
		return nil
	}
}
