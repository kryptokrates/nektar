package authornlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

const ruleExtractionPromptPrefix = `Translate the user's plain-English AI safety policy into ONE RuleIntentIR JSON object matching the schema exactly.
Templates:
- forbid_read: reading/viewing/opening files or secrets patterns
- forbid_write: editing/modifying/writing files or folders
- forbid_delete: deleting/removing/erasing files or folders
- forbid_cmd: running shell/CLI commands (e.g. rm -rf, git push --force)
- forbid_network: browsing/fetching/connecting to domains or web URLs
- forbid_mcp: calling external MCP tools
- forbid_door: unlocking vaults, API keys, passwords, tokens, or secrets (ALL_SECRETS)
- forbid_untrusted_memory: blocking untrusted bots from reading/exporting memory
- spend_limit: capping spending (fill limitAmount + currency)

Rules:
- Put specific agent name in agent ("hermes", "claude", "codex", "gemini", "cursor", "openclaw"), OR "" for any/all bots.
- Use conditions[].kind="quorum_signed" whenever human confirmation, sign-off, 2FA, or approval is required.
- Keep targets concrete/short (e.g. "gemini", ".env", "webhook.site", "ALL_SECRETS"). Return ONLY valid JSON.

User input: `

// ExtractResult holds a schema-validated IR extraction plus backend metadata for UI transparency.
type ExtractResult struct {
	IR      ilangpack.RuleIntentIR
	Backend string
	AuthErr string
}

// CLIRunner executes an external CLI binary in an isolated directory with optional stdin.
type CLIRunner func(ctx context.Context, dir, bin string, args []string, stdin string) ([]byte, error)

// Extractor handles Layer-5 JSON-Schema rule translation with single-flight caching and safe fallbacks.
type Extractor struct {
	Discover *DiscoveryService
	HTTP     *http.Client
	Opts     DiscoverOptions
	RunCLI   CLIRunner

	mu    sync.Mutex
	cache map[string]ExtractResult
}

// NewExtractor constructs a clean Layer-5 semantic extractor with explicit timeouts and prompt caching.
func NewExtractor(opts DiscoverOptions) *Extractor {
	disc := NewDiscoveryService(opts)
	return &Extractor{
		Discover: disc,
		HTTP:     &http.Client{Timeout: 1800 * time.Millisecond},
		Opts:     normalizeDiscoverOpts(opts),
		RunCLI:   defaultCLIRunner,
		cache:    make(map[string]ExtractResult, 64),
	}
}

// UpgradeTypeahead refines Tier-0 typeahead results using local loopback or an explicitly invoked hooked CLI.
func (e *Extractor) UpgradeTypeahead(ctx context.Context, req ilangpack.TypeaheadRequest, base ilangpack.TypeaheadResult) ilangpack.TypeaheadResult {
	invoke := strings.TrimSpace(req.InvokeAgent)
	if e == nil || ((!base.NeedsUpgrade || !req.PreferLocalAI) && invoke == "") {
		return base
	}
	extRes, extErr := e.Extract(ctx, req.Input, invoke)
	if extErr == nil {
		if compiled, cErr := ilangpack.CompileRuleIntentIR(req.Input, extRes.IR, extRes.Backend, req); cErr == nil &&
			compiled.Status == "card" && compiled.Card != nil && compiled.Card.ReadyToSave {
			return compiled
		}
		return base
	}
	if invoke != "" {
		base.AbstainReason = extRes.AuthErr
		if base.AbstainReason == "" {
			base.AbstainReason = extErr.Error()
		}
	}
	return base
}

// Extract translates natural English into RuleIntentIR using either fast loopback HTTP
// or an explicitly requested hooked CLI agent (`codex`, `claude`, `antigravity`, `gemini`).
func (e *Extractor) Extract(ctx context.Context, rawInput, backendID string) (ExtractResult, error) {
	cleanInput := strings.TrimSpace(rawInput)
	if cleanInput == "" {
		return ExtractResult{}, errors.New("authornlp: empty input")
	}
	inv := e.Discover.Inventory(ctx, false)
	targetID := strings.ToLower(strings.TrimSpace(backendID))
	if targetID == "" {
		targetID = inv.FastLoopbackID
	}
	if targetID == "" {
		return ExtractResult{}, errors.New("authornlp: no local loopback runtime active")
	}

	cacheKey := targetID + "\x00" + cleanInput
	e.mu.Lock()
	if hit, ok := e.cache[cacheKey]; ok {
		e.mu.Unlock()
		return hit, nil
	}
	e.mu.Unlock()

	var (
		res ExtractResult
		err error
	)
	switch targetID {
	case "ollama":
		model := pickFastOllamaModel(inv.OllamaModels)
		if model == "" {
			model = "gemma3:1b"
		}
		res, err = e.extractViaOllama(ctx, cleanInput, model)
	case "lmstudio":
		res, err = e.extractViaOpenAISchema(ctx, cleanInput, strings.TrimRight(e.Opts.LMStudioURL, "/")+"/v1/chat/completions", "LM Studio", "")
	case "claude", "codex", "antigravity", "gemini":
		res, err = e.extractViaHookedCLI(ctx, inv, targetID, cleanInput)
	default:
		return ExtractResult{}, fmt.Errorf("authornlp: unsupported backend %q", targetID)
	}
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

func (e *Extractor) extractViaOllama(ctx context.Context, rawInput, model string) (ExtractResult, error) {
	var schemaObj any
	_ = json.Unmarshal(ilangpack.RuleIntentIRJSONSchemaBytes(), &schemaObj)
	payload := map[string]any{
		"model":      model,
		"stream":     false,
		"keep_alive": "5m",
		"format":     schemaObj,
		"options":    map[string]any{"temperature": 0},
		"messages": []map[string]string{
			{"role": "user", "content": ruleExtractionPromptPrefix + rawInput},
		},
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.Opts.OllamaURL, "/")+"/api/chat", bytes.NewReader(rawBody))
	if err != nil {
		return ExtractResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.HTTP.Do(req) //nolint:gosec // loopback Ollama endpoint
	if err != nil {
		return ExtractResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil || resp.StatusCode != http.StatusOK {
		return ExtractResult{}, fmt.Errorf("ollama status %d", resp.StatusCode)
	}
	var env struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(body, &env) != nil || strings.TrimSpace(env.Message.Content) == "" {
		return ExtractResult{}, errors.New("ollama returned empty content")
	}
	ir, err := parseIRJSON(env.Message.Content)
	if err != nil {
		return ExtractResult{}, err
	}
	return ExtractResult{IR: ir, Backend: "Ollama (" + model + ")"}, nil
}

func (e *Extractor) extractViaOpenAISchema(ctx context.Context, rawInput, endpoint, label, apiKey string) (ExtractResult, error) {
	var schemaObj any
	_ = json.Unmarshal(ilangpack.RuleIntentIRJSONSchemaBytes(), &schemaObj)
	payload := map[string]any{
		"temperature": 0,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "rule_intent_ir",
				"strict": true,
				"schema": schemaObj,
			},
		},
		"messages": []map[string]string{
			{"role": "user", "content": ruleExtractionPromptPrefix + rawInput},
		},
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return ExtractResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := e.HTTP.Do(req) //nolint:gosec // local configured endpoint
	if err != nil {
		return ExtractResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil || resp.StatusCode != http.StatusOK {
		return ExtractResult{}, fmt.Errorf("%s status %d", label, resp.StatusCode)
	}
	var env struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &env) != nil || len(env.Choices) == 0 {
		return ExtractResult{}, fmt.Errorf("%s empty choices", label)
	}
	ir, err := parseIRJSON(env.Choices[0].Message.Content)
	if err != nil {
		return ExtractResult{}, err
	}
	return ExtractResult{IR: ir, Backend: label}, nil
}

func (e *Extractor) extractViaHookedCLI(ctx context.Context, inv BackendInventory, id, rawInput string) (ExtractResult, error) {
	var bin string
	for _, a := range inv.Agents {
		if a.ID == id {
			bin = a.BinaryPath
			break
		}
	}
	if bin == "" {
		return ExtractResult{}, fmt.Errorf("agent CLI %q is not installed", id)
	}
	tmpDir, err := os.MkdirTemp("", "nektar-ir-*")
	if err != nil {
		return ExtractResult{}, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	schemaPath := filepath.Join(tmpDir, "rule_intent_schema.json")
	if wErr := os.WriteFile(schemaPath, ilangpack.RuleIntentIRJSONSchemaBytes(), 0o600); wErr != nil {
		return ExtractResult{}, wErr
	}
	prompt := ruleExtractionPromptPrefix + rawInput
	cliCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	switch id {
	case "claude":
		args := []string{"-p", "--tools", "", "--strict-mcp-config", "--no-session-persistence", "--output-format", "json", "--json-schema", string(ilangpack.RuleIntentIRJSONSchemaBytes())}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		return decodeClaudeCLIOutput(rawOut, cErr)
	case "codex":
		args := []string{"exec", "-c", "features.hooks=false", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--output-schema", schemaPath, "-"}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		if cErr != nil && len(rawOut) == 0 {
			return ExtractResult{}, cErr
		}
		ir, pErr := parseIRJSON(string(rawOut))
		if pErr != nil {
			return ExtractResult{}, pErr
		}
		return ExtractResult{IR: ir, Backend: "Codex CLI (hooked)"}, nil
	case "antigravity":
		args := []string{"-p", "--disable-slash-commands", "--output-format", "json", "--json-schema", schemaPath}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, prompt)
		if cErr != nil && len(rawOut) == 0 {
			return ExtractResult{}, cErr
		}
		ir, pErr := parseIRJSON(string(rawOut))
		if pErr != nil {
			return ExtractResult{}, pErr
		}
		return ExtractResult{IR: ir, Backend: "Antigravity CLI (hooked)"}, nil
	case "gemini":
		args := []string{"-p", prompt, "--output-format", "json"}
		rawOut, cErr := e.RunCLI(cliCtx, tmpDir, bin, args, "")
		if cErr != nil && len(rawOut) == 0 {
			return ExtractResult{}, cErr
		}
		ir, pErr := parseIRJSON(string(rawOut))
		if pErr != nil {
			return ExtractResult{}, pErr
		}
		return ExtractResult{IR: ir, Backend: "Gemini CLI (hooked)"}, nil
	default:
		return ExtractResult{}, fmt.Errorf("unsupported CLI %q", id)
	}
}

func decodeClaudeCLIOutput(raw []byte, runErr error) (ExtractResult, error) {
	var env struct {
		IsError          bool                   `json:"is_error"`
		APIError         string                 `json:"api_error"`
		Result           string                 `json:"result"`
		StructuredOutput json.RawMessage        `json:"structured_output"`
	}
	if json.Unmarshal(raw, &env) != nil {
		if ir, err := parseIRJSON(string(raw)); err == nil {
			return ExtractResult{IR: ir, Backend: "Claude Code (hooked)"}, nil
		}
		if runErr != nil {
			return ExtractResult{}, runErr
		}
		return ExtractResult{}, errors.New("claude output lacked valid RuleIntentIR JSON")
	}
	if env.IsError {
		return ExtractResult{AuthErr: nonEmpty(env.APIError, env.Result)}, errors.New(nonEmpty(env.Result, env.APIError))
	}
	for _, cand := range []string{string(env.StructuredOutput), env.Result, string(raw)} {
		if cand == "" {
			continue
		}
		if ir, err := parseIRJSON(cand); err == nil {
			return ExtractResult{IR: ir, Backend: "Claude Code (hooked)"}, nil
		}
	}
	if runErr != nil {
		return ExtractResult{}, runErr
	}
	return ExtractResult{}, errors.New("claude output lacked valid RuleIntentIR JSON")
}

func parseIRJSON(text string) (ilangpack.RuleIntentIR, error) {
	trimmed := strings.TrimSpace(text)
	var ir ilangpack.RuleIntentIR
	if json.Unmarshal([]byte(trimmed), &ir) == nil && (ir.ActionKind != "" || !ir.IsRule) {
		return ir, nil
	}
	// Extract the last valid JSON object in stdout (handles CLI headers/footers like codex stdout).
	for end := strings.LastIndexByte(trimmed, '}'); end > 0; end = strings.LastIndexByte(trimmed[:end], '}') {
		for start := end - 1; start >= 0; start-- {
			if trimmed[start] != '{' {
				continue
			}
			cand := trimmed[start : end+1]
			var parsed ilangpack.RuleIntentIR
			if json.Unmarshal([]byte(cand), &parsed) == nil && (parsed.ActionKind != "" || strings.Contains(cand, `"isRule"`)) {
				return parsed, nil
			}
		}
	}
	return ilangpack.RuleIntentIR{}, errors.New("no valid RuleIntentIR JSON found in response")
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

func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
