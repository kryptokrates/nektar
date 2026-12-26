// Package mcpone defines Nektar's compact 1-tool MCP schema (`nektar`, < 450 tokens)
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

// Input is the single 1-tool MCP input schema (`nektar`) exposed to AI coding agents by default.
type Input struct {
	Do         string         `json:"do"`
	Action     string         `json:"action,omitempty"`
	Text       string         `json:"text,omitempty"`
	Query      string         `json:"query,omitempty"`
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

// Instructions returns the concise InitializeResult.Instructions for 1-tool mode.
func Instructions() string {
	return "Nektar (Shared Memory & Rules): Memory recall, Rules checks, and `[!LOCK]` Vault secret isolation run automatically in the background via hooks/ACP. Call `nektar` only when explicitly searching past notes (`do=\"recall\"`), saving a durable decision or fix (`do=\"remember\"`, `zone`: `context` | `public` | `vault`), inspecting or drafting Rules (`do=\"rules\"`), checking a formal Rule verdict (`do=\"check\"`), verifying a `nektarr1.*` proof (`do=\"verify\"`), listing Spaces (`do=\"spaces\"`), or undoing the last auto-capture (`do=\"undo\"`). Speak plain everyday language; cite returned `receiptToken` literally and never fabricate proofs."
}

// Tool constructs the canonical *mcp.Tool definition for the 1-tool surface.
func Tool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "nektar",
		Title:       "Nektar Memory & Rules",
		Description: "Search or save shared project Memory, inspect or check deterministic Rules, or verify nektarr1.* proofs. Memory & Rules already run automatically each turn; call only when explicitly searching, saving a durable decision/fix, managing rules, or verifying proofs.",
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
					"enum":        []string{"recall", "remember", "rules", "check", "verify", "spaces", "undo"},
					"description": "Operation: recall (search memory), remember (save note/decision), rules (list/add/draft rules), check (PROVEN/DENIED/UNPROVABLE verdict), verify (check nektarr1.* proof), spaces (list/read spaces), undo (revert last auto-capture).",
				},
				"text": map[string]any{
					"type":        "string",
					"description": "Search query, Markdown note (wrap secrets in > [!LOCK]), rule prose or Mangle clause, query atom, or nektarr1.* token.",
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
					"description": "Optional fragment sequence number to update/supersede on remember.",
				},
				"options": map[string]any{
					"type":        "object",
					"description": "Optional advanced parameters forwarded to the underlying Memory or Rules action (e.g. domain, branch, action, queryFacts, limit).",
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

var knownReadOnlyRulesActions = map[string]bool{
	"list": true, "status": true, "schema": true, "rule_schema": true,
	"state": true, "transitions": true, "list_drafts": true, "export_json": true,
}

func isKnownDirectRulesAction(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "list", "status", "schema", "rule_schema", "state", "transitions",
		"add_facts", "add_rules", "draft_rule", "list_drafts", "export_json":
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

// TranslateCallLine translates a `tools/call` for `"nektar"` into the underlying Companion or Judge call frame.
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
	if op == "" {
		op = strings.ToLower(strings.TrimSpace(in.Action))
	}
	text := in.Text
	if strings.TrimSpace(text) == "" && strings.TrimSpace(in.Query) != "" {
		text = in.Query
	}
	trimmedText := strings.TrimSpace(text)
	args := make(map[string]any, len(in.Options)+4)
	maps.Copy(args, in.Options)

	var backend, targetTool string
	switch op {
	case "recall", "search", "find":
		backend, targetTool = "companion", "recall"
		if trimmedText != "" && args["query"] == nil {
			args["query"] = text
		}
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
	case "remember", "save", "note":
		backend, targetTool = "companion", "remember"
		if text != "" {
			args["text"] = text
		}
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
		if strings.TrimSpace(in.Zone) != "" {
			args["zone"] = strings.TrimSpace(in.Zone)
		}
		if in.Supersedes > 0 {
			args["supersedes"] = in.Supersedes
		}
	case "spaces", "space":
		backend, targetTool = "companion", "spaces"
		if args["action"] == nil {
			if trimmedText != "" {
				args["action"] = trimmedText
			} else {
				args["action"] = "list"
			}
		}
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
	case "undo":
		backend, targetTool = "companion", "hygiene"
		args["action"] = "undo"
		if trimmedText != "" && args["captureId"] == nil {
			args["captureId"] = trimmedText
		}
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
	case "rules", "rule":
		backend, targetTool = "judge", "rules"
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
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
	case "check", "adjudicate", "decide":
		backend, targetTool = "judge", "adjudicate"
		if strings.TrimSpace(in.Space) != "" {
			args["space"] = strings.TrimSpace(in.Space)
		}
		if strings.TrimSpace(in.Zone) != "" && args["maxZone"] == nil {
			args["maxZone"] = strings.TrimSpace(in.Zone)
		}
		if trimmedText != "" && args["queryAtom"] == nil {
			args["queryAtom"] = trimmedText
		}
	case "verify", "proof":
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
				args["markdown"] = text
			}
		}
	default:
		return Translation{}, fmt.Errorf("nektar: unsupported do=%q (valid: recall, remember, rules, check, verify, spaces, undo)", in.Do)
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
	if op == "" {
		op = strings.ToLower(strings.TrimSpace(in.Action))
	}
	sp := strings.ToLower(strings.TrimSpace(in.Space))
	if sp == "" {
		sp = "default"
	}
	switch op {
	case "verify", "proof":
		return true, "", false
	case "recall", "search", "find":
		return true, "mem:" + sp, false
	case "remember", "save", "note":
		return true, "mem:" + sp, true
	case "undo":
		if strings.TrimSpace(in.Space) == "" {
			return false, "", true
		}
		return true, "mem:" + sp, true
	case "spaces", "space":
		subAct := strings.ToLower(strings.TrimSpace(in.Text))
		if v, ok := in.Options["action"].(string); ok && strings.TrimSpace(v) != "" {
			subAct = strings.ToLower(strings.TrimSpace(v))
		}
		if subAct == "" || subAct == "list" {
			return true, "", false
		}
		return true, "mem:" + sp, false
	case "check", "adjudicate", "decide":
		return true, "lb:" + sp, false
	case "rules", "rule":
		subAct := strings.ToLower(strings.TrimSpace(in.Text))
		if v, ok := in.Options["action"].(string); ok && strings.TrimSpace(v) != "" {
			subAct = strings.ToLower(strings.TrimSpace(v))
		}
		if subAct == "" || knownReadOnlyRulesActions[subAct] {
			return true, "lb:" + sp, false
		}
		return true, "lb:" + sp, true
	default:
		return false, "", true
	}
}
