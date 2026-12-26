// Package mcpone defines Nektar's 1-tool MECE MCP schema (`nektar`, < 500 tokens)
// and translates unified `tools/call` operations across Companion Memory and Judge Rules.
package mcpone

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Input is the single 1-tool MECE MCP input schema (`nektar`) exposed to all AI coding agents.
type Input struct {
	Do         string         `json:"do"`
	Text       string         `json:"text,omitempty"`
	Space      string         `json:"space,omitempty"`
	Zone       string         `json:"zone,omitempty"`
	Supersedes int64          `json:"supersedes,omitempty"`
	Options    map[string]any `json:"options,omitempty"`
}

// Translation describes the rewritten target backend and JSON-RPC line for one `nektar` tool call.
type Translation struct {
	TargetBackend string // "companion" or "judge"
	TargetTool    string
	RewrittenLine string
}

// Instructions returns the concise InitializeResult.Instructions for the 1-tool MECE surface.
func Instructions() string {
	return "Nektar (Shared Memory & Rules): Memory recall, Rules checks, and `[!LOCK]` Vault secret isolation run automatically in the background via hooks/ACP. Call `nektar` with one of 8 MECE `do` verbs only when needed: `recall` (search notes/dead-ends), `remember` (save/supersede note; `zone`: `context` | `public` | `vault`), `spaces` (list/read Spaces, Git branches/diffs/graphs), `hygiene` (`undo`, `forget`, `refute`, `confirm`, `doors` `bsecret://` handles, `verify_workspace`, `summary`), `handoff` (`share`/`adopt` `MemoryPacket`, `issue_keyring`/`revoke_keyring`, `pr_proof`, `boot_packet`, `promote_to_judge`), `rules` (list/draft/add Mangle Rules & facts), `check` (`PROVEN`/`DENIED`/`UNPROVABLE` verdict), or `verify` (check `nektarr1.*` proof or ground `options.claims`). Cite returned `receiptToken` literally; never fabricate proofs."
}

// Tool constructs the canonical *mcp.Tool definition for the 1-tool MECE surface.
func Tool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "nektar",
		Title:       "Nektar Memory & Rules",
		Description: "Unified MECE interface for shared project Memory, deterministic Rules, MemoryPacket/KeyRing handoff, and nektarr1.* proofs. Memory & Rules run automatically each turn via hooks/ACP; call explicitly when searching, saving, curating, handing off, managing rules, or verifying proofs.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(false),
		},
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"do"},
			"properties": map[string]any{
				"do": map[string]any{
					"type":        "string",
					"enum":        []string{"recall", "remember", "spaces", "hygiene", "handoff", "rules", "check", "verify"},
					"description": "MECE operation: recall (search memory), remember (save/update note), spaces (list/read/branch/diff/graph), hygiene (summary/undo/forget/refute/confirm/doors/verify_workspace), handoff (share/adopt MemoryPacket, KeyRing, pr_proof, promote_to_judge), rules (list/draft/add rules), check (PROVEN/DENIED/UNPROVABLE verdict), verify (check nektarr1.* proof or ground options.claims).",
				},
				"text": map[string]any{
					"type":        "string",
					"description": "Search query, Markdown note (wrap secrets in > [!LOCK]), sub-action name (e.g. undo, doors, share, boot_packet), rule prose or Mangle clause, query atom, or nektarr1.* token.",
				},
				"space": map[string]any{
					"type":        "string",
					"description": "Optional Space slug (e.g. project/my-app); auto-resolved when omitted.",
				},
				"zone": map[string]any{
					"type":        "string",
					"enum":        []string{"context", "public", "vault"},
					"description": "Access Level: context (default private AI memory), public (shareable & base bans), vault (isolated secrets).",
				},
				"supersedes": map[string]any{
					"type":        "integer",
					"description": "Optional fragment sequence number to supersede (remember) or target (hygiene/handoff).",
				},
				"options": map[string]any{
					"type":        "object",
					"description": "Optional sub-action parameters (e.g. action, domain, branch, seq, claims, recipientPubHex, cardSource, queryFacts, limit).",
				},
			},
		},
	}
}

// RewriteToolsListFrame replaces `result.tools` in a JSON-RPC `tools/list` frame with `[Tool()]`.
func RewriteToolsListFrame(frame []byte) ([]byte, bool) {
	var root map[string]json.RawMessage
	if json.Unmarshal(frame, &root) != nil {
		return nil, false
	}
	resRaw, hasRes := root["result"]
	if !hasRes {
		return nil, false
	}
	var resultObj map[string]json.RawMessage
	if json.Unmarshal(resRaw, &resultObj) != nil {
		return nil, false
	}
	toolDef := Tool()
	wireTool := map[string]any{
		"name":        toolDef.Name,
		"title":       toolDef.Title,
		"description": toolDef.Description,
		"inputSchema": toolDef.InputSchema,
		"annotations": toolDef.Annotations,
	}
	toolsBytes, err := json.Marshal([]any{wireTool})
	if err != nil {
		return nil, false
	}
	resultObj["tools"] = toolsBytes
	resBytes, err := json.Marshal(resultObj)
	if err != nil {
		return nil, false
	}
	root["result"] = resBytes
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return out, true
}

// RewriteInitializeFrame updates `result.instructions` in an `initialize` JSON-RPC frame.
func RewriteInitializeFrame(frame []byte) ([]byte, bool) {
	var root map[string]json.RawMessage
	if json.Unmarshal(frame, &root) != nil {
		return nil, false
	}
	resRaw, hasRes := root["result"]
	if !hasRes {
		return nil, false
	}
	var resultObj map[string]json.RawMessage
	if json.Unmarshal(resRaw, &resultObj) != nil {
		return nil, false
	}
	if _, hasCaps := resultObj["capabilities"]; !hasCaps {
		return nil, false
	}
	instrBytes, err := json.Marshal(Instructions())
	if err != nil {
		return nil, false
	}
	resultObj["instructions"] = instrBytes
	resBytes, err := json.Marshal(resultObj)
	if err != nil {
		return nil, false
	}
	root["result"] = resBytes
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return out, true
}

var (
	knownReadOnlyRulesActions = map[string]bool{
		"list": true, "status": true, "schema": true, "rule_schema": true,
		"state": true, "transitions": true, "list_drafts": true, "export_json": true,
		"get_domains": true, "instance_dag": true,
	}
	knownReadOnlyHygieneActions = map[string]bool{
		"": true, "summary": true, "verify_workspace": true, "list_undo": true,
		"audit": true, "doors": true, "clients": true, "sync": true,
		"defense_digest": true, "ruled_out_candidates": true,
	}
	knownHygieneActions = map[string]bool{
		"summary": true, "verify_workspace": true, "undo": true, "list_undo": true,
		"confirm": true, "refute": true, "forget": true, "consolidate": true,
		"audit": true, "doors": true, "clients": true, "sync": true,
		"defense_digest": true, "ruled_out_candidates": true,
	}
	knownHandoffActions = map[string]bool{
		"share": true, "share_preview": true, "adopt": true, "pr_proof": true,
		"boot_packet": true, "paste_packet": true, "handoff_review": true,
		"promote_to_judge": true, "issue_keyring": true, "list_keyrings": true,
		"revoke_keyring": true, "simulate_view": true, "rotate_epoch": true,
	}
)

func isKnownDirectRulesAction(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "list", "status", "schema", "rule_schema", "state", "transitions",
		"add_facts", "add_rules", "draft_rule", "list_drafts", "export_json",
		"get_domains", "set_domains", "instance_dag", "rotate_epoch", "issue_keyring", "anchor":
		return true
	default:
		return false
	}
}

func looksLikeMangleStatement(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, ":-") {
		return true
	}
	return strings.HasSuffix(trimmed, ".") && strings.Contains(trimmed, "(") && strings.Contains(trimmed, ")")
}

// TranslateCallLine translates a `tools/call` for `"nektar"` into the internal Companion or Judge RPC frame.
func TranslateCallLine(line string) (Translation, error) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return Translation{}, fmt.Errorf("invalid JSON-RPC frame: %w", err)
	}
	paramsRaw, ok := msg["params"]
	if !ok || len(bytes.TrimSpace(paramsRaw)) == 0 {
		return Translation{}, fmt.Errorf("missing tools/call params")
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		return Translation{}, fmt.Errorf("invalid tools/call params: %w", err)
	}
	var in Input
	if argsRaw, hasArgs := params["arguments"]; hasArgs && len(bytes.TrimSpace(argsRaw)) > 0 {
		if err := json.Unmarshal(argsRaw, &in); err != nil {
			return Translation{}, fmt.Errorf("invalid nektar arguments: %w", err)
		}
	}

	op := strings.ToLower(strings.TrimSpace(in.Do))
	trimmedText := strings.TrimSpace(in.Text)
	args := make(map[string]any, len(in.Options)+4)
	maps.Copy(args, in.Options)
	if strings.TrimSpace(in.Space) != "" {
		args["space"] = strings.TrimSpace(in.Space)
	}

	var backend, targetTool string
	switch op {
	case "recall":
		backend, targetTool = "companion", "recall"
		if trimmedText != "" && args["query"] == nil {
			args["query"] = in.Text
		}
	case "remember":
		backend, targetTool = "companion", "remember"
		if in.Text != "" {
			args["text"] = in.Text
		}
		if strings.TrimSpace(in.Zone) != "" {
			args["zone"] = strings.TrimSpace(in.Zone)
		}
		if in.Supersedes > 0 {
			args["supersedes"] = in.Supersedes
		}
	case "spaces":
		backend, targetTool = "companion", "spaces"
		if args["action"] == nil {
			if trimmedText != "" {
				args["action"] = strings.ToLower(trimmedText)
			} else {
				args["action"] = "list"
			}
		}
	case "hygiene":
		backend, targetTool = "companion", "hygiene"
		if in.Supersedes > 0 && args["seq"] == nil {
			args["seq"] = in.Supersedes
		}
		if args["action"] == nil {
			low := strings.ToLower(trimmedText)
			switch {
			case low == "":
				args["action"] = "summary"
			case knownHygieneActions[low]:
				args["action"] = low
			default:
				return Translation{}, fmt.Errorf("nektar hygiene: unknown sub-action %q (valid: summary, undo, list_undo, forget, refute, confirm, doors, verify_workspace, consolidate, audit, clients, sync)", trimmedText)
			}
		} else if trimmedText != "" {
			actStr, _ := args["action"].(string)
			if strings.EqualFold(actStr, "undo") && args["captureId"] == nil {
				args["captureId"] = trimmedText
			} else if strings.EqualFold(actStr, "refute") && args["message"] == nil {
				args["message"] = in.Text
			}
		}
	case "handoff":
		backend, targetTool = "companion", "handoff"
		if strings.TrimSpace(in.Zone) != "" && args["zone"] == nil {
			args["zone"] = strings.TrimSpace(in.Zone)
		}
		if in.Supersedes > 0 && args["seq"] == nil {
			args["seq"] = in.Supersedes
		}
		if args["action"] == nil {
			low := strings.ToLower(trimmedText)
			switch {
			case knownHandoffActions[low]:
				args["action"] = low
			case args["cardSource"] != nil:
				args["action"] = "adopt"
			case args["recipientPubHex"] != nil:
				args["action"] = "share"
			case low == "":
				args["action"] = "boot_packet"
			default:
				return Translation{}, fmt.Errorf("nektar handoff: unknown sub-action %q (valid: share, adopt, pr_proof, boot_packet, paste_packet, handoff_review, promote_to_judge, issue_keyring, list_keyrings, revoke_keyring, simulate_view, rotate_epoch)", trimmedText)
			}
		} else if trimmedText != "" {
			actStr, _ := args["action"].(string)
			if strings.EqualFold(actStr, "adopt") && args["cardSource"] == nil {
				args["cardSource"] = in.Text
			} else if args["text"] == nil {
				args["text"] = in.Text
			}
		}
	case "rules":
		backend, targetTool = "judge", "rules"
		if strings.TrimSpace(in.Zone) != "" {
			args["zone"] = strings.TrimSpace(in.Zone)
		}
		if args["action"] == nil {
			switch {
			case trimmedText == "":
				args["action"] = "list"
			case isKnownDirectRulesAction(trimmedText):
				args["action"] = strings.ToLower(trimmedText)
			case looksLikeMangleStatement(trimmedText):
				if strings.Contains(trimmedText, ":-") {
					args["action"] = "add_rules"
					args["rules"] = []string{trimmedText}
				} else {
					args["action"] = "add_facts"
					args["atoms"] = []string{trimmedText}
				}
			default:
				args["action"] = "draft_rule"
				args["prose"] = trimmedText
			}
		}
	case "check":
		backend, targetTool = "judge", "adjudicate"
		if strings.TrimSpace(in.Zone) != "" && args["maxZone"] == nil {
			args["maxZone"] = strings.TrimSpace(in.Zone)
		}
		if trimmedText != "" && args["queryAtom"] == nil {
			args["queryAtom"] = trimmedText
		}
	case "verify":
		if args["claims"] != nil {
			backend, targetTool = "companion", "groundedAnswer"
		} else {
			backend, targetTool = "judge", "verify"
			if trimmedText != "" {
				if (strings.HasPrefix(trimmedText, "nektarr1.") || strings.HasPrefix(trimmedText, "nektarp1.")) &&
					!strings.ContainsAny(trimmedText, " \t\r\n") {
					if args["action"] == nil {
						args["action"] = "token"
					}
					if args["token"] == nil {
						args["token"] = trimmedText
					}
				} else if args["markdown"] == nil {
					args["markdown"] = in.Text
				}
			}
		}
	default:
		return Translation{}, fmt.Errorf("nektar: unsupported do=%q (valid: recall, remember, spaces, hygiene, handoff, rules, check, verify)", in.Do)
	}

	nameBytes, _ := json.Marshal(targetTool)
	argsBytes, err := json.Marshal(args)
	if err != nil {
		return Translation{}, err
	}
	params["name"] = nameBytes
	params["arguments"] = argsBytes
	newParamsBytes, err := json.Marshal(params)
	if err != nil {
		return Translation{}, err
	}
	msg["params"] = newParamsBytes
	rewritten, err := json.Marshal(msg)
	if err != nil {
		return Translation{}, err
	}
	return Translation{
		TargetBackend: backend,
		TargetTool:    targetTool,
		RewrittenLine: string(rewritten),
	}, nil
}

// ClassifyFrame classifies a `tools/call` for `"nektar"` for per-shard causal scheduling.
func ClassifyFrame(line string) (concurrent bool, shardKey string, isWrite bool) {
	var env struct {
		Params struct {
			Arguments Input `json:"arguments"`
		} `json:"params"`
	}
	_ = json.Unmarshal([]byte(line), &env)
	in := env.Params.Arguments
	op := strings.ToLower(strings.TrimSpace(in.Do))
	sp := strings.ToLower(strings.TrimSpace(in.Space))
	if sp == "" {
		sp = "default"
	}
	subAction := strings.ToLower(strings.TrimSpace(in.Text))
	if v, ok := in.Options["action"].(string); ok && strings.TrimSpace(v) != "" {
		subAction = strings.ToLower(strings.TrimSpace(v))
	}

	switch op {
	case "verify":
		if in.Options["claims"] != nil {
			return true, "mem:" + sp, false
		}
		return true, "", false
	case "recall":
		return true, "mem:" + sp, false
	case "remember":
		return true, "mem:" + sp, true
	case "spaces":
		switch subAction {
		case "", "list":
			return true, "", false
		case "read", "log", "branches", "diff", "tags", "graph", "backlinks", "sessions":
			return true, "mem:" + sp, false
		default:
			return true, "mem:" + sp, true
		}
	case "hygiene":
		if subAction == "undo" && strings.TrimSpace(in.Space) == "" {
			return false, "", true
		}
		if subAction == "sync" {
			if trig, _ := in.Options["trigger"].(bool); trig {
				return false, "", true
			}
		}
		if knownReadOnlyHygieneActions[subAction] {
			return true, "mem:" + sp, false
		}
		return true, "mem:" + sp, true
	case "handoff":
		switch subAction {
		case "", "boot_packet", "paste_packet", "list_keyrings", "simulate_view", "share_preview":
			return true, "mem:" + sp, false
		default:
			return true, "mem:" + sp, true
		}
	case "check":
		return true, "lb:" + sp, false
	case "rules":
		if subAction == "" || knownReadOnlyRulesActions[subAction] {
			return true, "lb:" + sp, false
		}
		return true, "lb:" + sp, true
	default:
		return false, "", true
	}
}
