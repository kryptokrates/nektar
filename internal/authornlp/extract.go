package authornlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

const ruleExtractionPromptPrefix = `Translate the user's plain-English AI safety policy into ONE raw JSON object matching UniversalRuleSpec exactly (no markdown fences, no prose).
Condition structure is fixed-depth DNF: conditionGroups is an OR-list of {"all":[...]} AND-groups.
Each condition uses keys: {"field":..., "kind":..., "negated":..., "op":..., "seconds":..., "value":...}.
- agent_age: field="", op="ge"|"gt"|"le"|"lt", seconds>0, value=""
- time_window: field="local"|"utc", op="eq"|"neq", value="HH:MM-HH:MM" (24h, e.g. "10:00-14:00" or overnight "22:00-06:00"), seconds=0
- consensus_window: field="", op="ge"|"gt"|"le"|"lt", seconds>0, value=""
- fragment_attr: field="space"|"zone"|"domain"|"source"|"tainted"|"tag"|"created_age_sec", op="eq"|"neq"|"ge"|"gt"|"le"|"lt", value="...", seconds=0 (or >0 for created_age_sec)
- runtime_state: field="untrusted_channel"|"quorum_signed"|"no_funds"|"unattended"|"git_branch"|"prior_call", op="eq"|"neq", value="true"|"false" or branch/tool, seconds=0
- sub_rule: field="", op="eq", value="<slug>", seconds=0
Currency enum (only when actionScope="spend"): "sats"|"usd"|"eur"|"chf"|"gbp"; otherwise "".
Examples:
- "between 10:00 and 14:00, block all tool calls":
  {"actionScope":"all_agent_tools","agents":[],"classes":[],"conditionGroups":[{"all":[{"field":"local","kind":"time_window","negated":false,"op":"eq","seconds":0,"value":"10:00-14:00"}]}],"currency":"","effect":"deny","isRule":true,"limitAmount":0,"space":"","subjectScope":"all_agents","targets":[],"title":"Block tool calls between 10:00 and 14:00","zone":"context"}
- "if an agent registered 10 min ago, block all tool calls":
  {"actionScope":"all_agent_tools","agents":[],"classes":[],"conditionGroups":[{"all":[{"field":"","kind":"agent_age","negated":false,"op":"ge","seconds":600,"value":""}]}],"currency":"","effect":"deny","isRule":true,"limitAmount":0,"space":"","subjectScope":"all_agents","targets":[],"title":"Block tool calls 10m after credential issued","zone":"context"}
- "block untrusted agents from medical notes unless approved, OR block claude younger than 10 min":
  conditionGroups: [
    {"all":[{"field":"untrusted_channel","kind":"runtime_state","negated":false,"op":"eq","seconds":0,"value":"true"},{"field":"tag","kind":"fragment_attr","negated":false,"op":"eq","seconds":0,"value":"medical"},{"field":"quorum_signed","kind":"runtime_state","negated":true,"op":"eq","seconds":0,"value":"true"}]},
    {"all":[{"field":"","kind":"agent_age","negated":false,"op":"lt","seconds":600,"value":""}]}
  ]
Watch time direction carefully: "registered >= 10 min ago" / "older than 10 min" => op:"ge", seconds:600. "younger than 10 min" / "less than 10 min ago" => op:"lt", seconds:600.
Set zone="context" unless the user explicitly asks to lock permanently ("public" base ban).
User input: `

// ExtractResult holds a schema-validated UniversalRuleSpec extraction plus backend metadata.
type ExtractResult struct {
	Spec    ilangpack.UniversalRuleSpec
	Backend string
	AuthErr string
}

// CLIRunner executes an external connected agent CLI binary in an isolated directory with optional stdin.
type CLIRunner func(ctx context.Context, dir, bin string, args []string, stdin string) ([]byte, error)

// Extractor invokes connected toolless agent CLIs on demand with single-flight caching and 1 plain-English semantic retry.
type Extractor struct {
	Discover *DiscoveryService
	Opts     DiscoverOptions
	RunCLI   CLIRunner

	mu    sync.Mutex
	cache map[string]ExtractResult
}

// NewExtractor constructs a connected-session schema extractor.
func NewExtractor(opts DiscoverOptions) *Extractor {
	disc := NewDiscoveryService(opts)
	return &Extractor{
		Discover: disc,
		Opts:     normalizeDiscoverOpts(opts),
		RunCLI:   defaultCLIRunner,
		cache:    make(map[string]ExtractResult, 64),
	}
}

// UpgradeTypeahead refines local authoring results using an explicitly invoked connected agent CLI session.
func (e *Extractor) UpgradeTypeahead(ctx context.Context, req ilangpack.TypeaheadRequest, base ilangpack.TypeaheadResult) ilangpack.TypeaheadResult {
	invoke := strings.TrimSpace(req.InvokeAgent)
	if e == nil || invoke == "" {
		return base
	}
	extRes, extErr := e.Extract(ctx, req.Input, invoke)
	if extErr == nil {
		defaultSpace := strings.TrimSpace(req.Space)
		if defaultSpace == "" {
			defaultSpace = "personal"
		}
		lang := strings.TrimSpace(req.Lang)
		if lang == "" {
			lang = "en"
		}
		compiled := ilangpack.CompileUniversalSpecToResult(req.Input, extRes.Spec, extRes.Backend, defaultSpace, lang)
		if compiled.Status == "card" && compiled.Card != nil && compiled.Card.ReadyToSave {
			return compiled
		}
		base.FixHint = compiled.FixHint
		base.AbstainReason = compiled.AbstainReason
		return base
	}
	base.AbstainReason = extRes.AuthErr
	if base.AbstainReason == "" {
		base.AbstainReason = extErr.Error()
	}
	return base
}

// Extract translates natural English into a schema-validated, semantically refined UniversalRuleSpec
// using a connected CLI session. On semantic validation failure, it performs at most 1 retry with a
// 1-sentence plain-English fixHint.
func (e *Extractor) Extract(ctx context.Context, rawInput, backendID string) (ExtractResult, error) {
	cleanInput := strings.TrimSpace(rawInput)
	if cleanInput == "" {
		return ExtractResult{}, errors.New("authornlp: empty input")
	}
	inv := e.Discover.Inventory(ctx, false)
	targetID := strings.ToLower(strings.TrimSpace(backendID))
	if targetID == "" {
		targetID = inv.PreferredCLI
	}
	if targetID == "" {
		return ExtractResult{}, errors.New("authornlp: no connected agent CLI ready (draft via MCP rules action=draft_rule or use the guided builder)")
	}

	cacheKey := targetID + "\x00" + cleanInput
	e.mu.Lock()
	if hit, ok := e.cache[cacheKey]; ok {
		e.mu.Unlock()
		return hit, nil
	}
	e.mu.Unlock()

	res, err := e.extractWithSingleRetry(ctx, inv, targetID, cleanInput)
	if err != nil {
		return res, err
	}
	e.mu.Lock()
	if len(e.cache) > 128 {
		clear(e.cache)
	}
	e.cache[cacheKey] = res
	e.mu.Unlock()
	return res, nil
}

func (e *Extractor) extractWithSingleRetry(ctx context.Context, inv BackendInventory, targetID, cleanInput string) (ExtractResult, error) {
	prompt := ruleExtractionPromptPrefix + cleanInput
	rawContent, backend, authErr, err := e.invokeBackend(ctx, inv, targetID, prompt)
	if err != nil {
		return ExtractResult{AuthErr: authErr, Backend: backend}, err
	}
	spec, fixHint, vErr := parseAndValidateSpecText(rawContent)
	if vErr == nil {
		if condHint := checkExtractedConditionCompleteness(cleanInput, spec); condHint != "" {
			fixHint = condHint
			vErr = errors.New("authornlp: response dropped condition/time clause into unconditional rule")
		} else {
			return ExtractResult{Spec: spec, Backend: backend}, nil
		}
	}
	// At most 1 retry with a 1-sentence plain-English correction (never raw Go/JSON-Schema tracebacks).
	retryPrompt := prompt + "\n\nFix this issue in your JSON output: " + firstNonEmptyStr(fixHint, "Return one valid raw JSON object matching UniversalRuleSpec.")
	rawRetry, _, retryAuth, retryErr := e.invokeBackend(ctx, inv, targetID, retryPrompt)
	if retryErr != nil {
		return ExtractResult{AuthErr: retryAuth, Backend: backend}, vErr
	}
	spec2, _, vErr2 := parseAndValidateSpecText(rawRetry)
	if vErr2 != nil {
		return ExtractResult{Backend: backend}, vErr2
	}
	if condHint2 := checkExtractedConditionCompleteness(cleanInput, spec2); condHint2 != "" {
		return ExtractResult{Backend: backend, AuthErr: "That sentence contains a condition or time window, but could not be translated reliably yet. Use the step-by-step builder below."}, errors.New(condHint2)
	}
	return ExtractResult{Spec: spec2, Backend: backend}, nil
}

func checkExtractedConditionCompleteness(rawInput string, spec ilangpack.UniversalRuleSpec) string {
	if !spec.IsRule || len(spec.ConditionGroups) > 0 {
		return ""
	}
	low := " " + strings.ToLower(strings.TrimSpace(rawInput)) + " "
	for _, tok := range []string{"between ", "unless ", "without ", "when ", "if ", "after ", "before ", " am", " pm", " utc", "minute", "hour", " ago", "approval", "untrusted", "no funds"} {
		if strings.Contains(low, tok) {
			return "Your output had empty conditionGroups even though the user specified a condition or time window. Put that time_window, agent_age, or runtime_state inside conditionGroups."
		}
	}
	if strings.Contains(low, ":") {
		return "Your output had empty conditionGroups even though the user stated a clock time (HH:MM). Encode it inside conditionGroups as kind=\"time_window\"."
	}
	return ""
}

func (e *Extractor) invokeBackend(ctx context.Context, inv BackendInventory, targetID, prompt string) (rawJSON, backend, authErr string, err error) {
	switch targetID {
	case "claude", "codex", "antigravity", "gemini", "hermes":
		return e.rawHookedCLI(ctx, inv, targetID, prompt)
	default:
		return "", "", "", fmt.Errorf("authornlp: unsupported connected session %q (expected claude, codex, antigravity, gemini, or hermes)", targetID)
	}
}

func (e *Extractor) rawHookedCLI(ctx context.Context, inv BackendInventory, id, prompt string) (rawJSON, backend, authErr string, err error) {
	var bin string
	for _, a := range inv.Agents {
		if a.ID == id {
			bin = a.BinaryPath
			break
		}
	}
	if bin == "" {
		return "", "", "", fmt.Errorf("agent CLI %q is not installed", id)
	}
	tmpDir, err := os.MkdirTemp("", "nektar-rule-*")
	if err != nil {
		return "", "", "", err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	schemaBytes := ilangpack.UniversalRuleJSONSchemaBytes()
	schemaPath := filepath.Join(tmpDir, "universal_rule_schema.json")
	if wErr := os.WriteFile(schemaPath, schemaBytes, 0o600); wErr != nil {
		return "", "", "", wErr
	}
	cliCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	switch id {
	case "claude":
		args := []string{"-p", "--tools", "", "--strict-mcp-config", "--no-session-persistence", "--output-format", "json", "--json-schema", string(schemaBytes)}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		text, aErr, dErr := unwrapClaudeEnvelope(rawOut, cErr)
		return text, "Claude Code (connected)", aErr, dErr
	case "codex":
		args := []string{"exec", "-c", "features.hooks=false", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--output-schema", schemaPath, "-"}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		if cErr != nil && len(rawOut) == 0 {
			return "", "Codex CLI (connected)", "", cErr
		}
		return string(rawOut), "Codex CLI (connected)", "", nil
	case "antigravity":
		args := []string{"-p", "--disable-slash-commands", "--output-format", "json", "--json-schema", schemaPath}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		if cErr != nil && len(rawOut) == 0 {
			return "", "Antigravity CLI (connected)", "", cErr
		}
		return string(rawOut), "Antigravity CLI (connected)", "", nil
	case "gemini":
		args := []string{"-p", prompt, "--output-format", "json"}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, "")
		if cErr != nil && len(rawOut) == 0 {
			return "", "Gemini CLI (connected)", "", cErr
		}
		return string(rawOut), "Gemini CLI (connected)", "", nil
	case "hermes":
		// Keep config.yaml provider/auth intact while disabling rules/memory injection and all toolsets (anti-recursion).
		args := []string{"-z", prompt, "--ignore-rules", "-t", ""}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, "")
		outStr := strings.TrimSpace(string(rawOut))
		if cErr != nil && (outStr == "" || strings.Contains(outStr, "No usable credentials") || strings.Contains(outStr, "auth add")) {
			return "", "Hermes Agent (connected)", outStr, cErr
		}
		if cErr != nil && outStr == "" {
			return "", "Hermes Agent (connected)", "", cErr
		}
		return outStr, "Hermes Agent (connected)", "", nil
	default:
		return "", "", "", fmt.Errorf("unsupported CLI %q", id)
	}
}

func unwrapClaudeEnvelope(raw []byte, runErr error) (content, authErr string, err error) {
	var env struct {
		IsError          bool            `json:"is_error"`
		APIError         string          `json:"api_error"`
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if json.Unmarshal(raw, &env) != nil {
		if len(bytes.TrimSpace(raw)) > 0 {
			return string(raw), "", nil
		}
		if runErr != nil {
			return "", "", runErr
		}
		return "", "", errors.New("claude output empty")
	}
	if env.IsError {
		return "", firstNonEmptyStr(env.APIError, env.Result), errors.New(firstNonEmptyStr(env.Result, env.APIError))
	}
	if len(env.StructuredOutput) > 0 {
		return string(env.StructuredOutput), "", nil
	}
	if strings.TrimSpace(env.Result) != "" {
		return env.Result, "", nil
	}
	return string(raw), "", runErr
}

func parseAndValidateSpecText(text string) (ilangpack.UniversalRuleSpec, string, error) {
	trimmed := strings.TrimSpace(text)
	if spec, hint, err := ilangpack.ParseAndValidateUniversalRuleJSON([]byte(trimmed)); err == nil {
		return spec, "", nil
	} else if json.Valid([]byte(trimmed)) {
		return spec, hint, err
	}
	// Extract embedded JSON object if CLI wrapped it in markdown fences or preamble.
	for end := strings.LastIndexByte(trimmed, '}'); end > 0; end = strings.LastIndexByte(trimmed[:end], '}') {
		for start := end - 1; start >= 0; start-- {
			if trimmed[start] != '{' {
				continue
			}
			cand := trimmed[start : end+1]
			if !strings.Contains(cand, `"isRule"`) {
				continue
			}
			return ilangpack.ParseAndValidateUniversalRuleJSON([]byte(cand))
		}
	}
	return ilangpack.UniversalRuleSpec{}, "Output raw JSON only matching UniversalRuleSpec with no markdown fences or prose.", errors.New("no UniversalRuleSpec JSON found in response")
}

func defaultCLIRunner(ctx context.Context, dir, bin string, args []string, stdin string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // verified agent CLI binary path
	cmd.Dir = dir
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
