package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar-core/clientcat"
)

// ACPGateConfig holds parsed CLI flags for `nektar gate acp`.
type ACPGateConfig struct {
	Provider          string
	ClientFlag        string
	Mode              string
	ModeExplicit      bool
	CredentialPath    string
	IdentityPath      string
	ServerURL         string
	Space             string
	Command           []string
	AutoAttachMCP     bool
	NektarExe         string
	UseNativeFallback bool
	PrefetchContextFn func(cwd, promptText string) string
	PrepareFallbackFn func(clientID string)
}

// ACPGateDecision is returned by the deterministic Judge evaluator for one ACP permission request.
type ACPGateDecision struct {
	Allow   bool
	Message string
	Receipt string
}

// ACPGateEvaluator adjudicates a canonical PreToolUse JSON payload against Nektar's Rules engine.
type ACPGateEvaluator func(ctx context.Context, cfg ACPGateConfig, preToolJSON []byte) ACPGateDecision

// ParseACPGateFlags parses `nektar gate acp` flags and resolves `-- <cmd> [args...]` or `-provider <id>`.
func ParseACPGateFlags(args []string, stderr io.Writer) (ACPGateConfig, error) {
	fs := flag.NewFlagSet("gate acp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg ACPGateConfig
	fs.StringVar(&cfg.Provider, "provider", "", "ACP provider ID or alias (e.g. antigravity, cursor, hermes, gemini, claude, codex)")
	fs.StringVar(&cfg.CredentialPath, "credential", "", "Path to out-of-workspace agent .cred.json")
	fs.StringVar(&cfg.IdentityPath, "identity", "", "Optional override path to agent.identity.json")
	fs.StringVar(&cfg.ServerURL, "server", "", "Judge server URL override")
	fs.StringVar(&cfg.Space, "space", "", "Space name override")
	fs.StringVar(&cfg.Space, "shard", "", "Alias for -space")
	fs.StringVar(&cfg.Space, "ledger", "", "Alias for -space")
	fs.StringVar(&cfg.Mode, "mode", "strict", "Enforcement mode on UNPROVABLE: strict | guardrail")
	fs.StringVar(&cfg.ClientFlag, "client", "auto", "Harness principal override")
	if err := fs.Parse(args); err != nil {
		return ACPGateConfig{}, err
	}
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode != "strict" && cfg.Mode != "guardrail" {
		return ACPGateConfig{}, fmt.Errorf("invalid -mode %q (expected strict or guardrail)", cfg.Mode)
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "mode" {
			cfg.ModeExplicit = true
		}
	})
	cfg.Command = fs.Args()
	if len(cfg.Command) == 0 && strings.TrimSpace(cfg.Provider) != "" {
		bin, defArgs, ok := clientcat.ACPCommand(cfg.Provider)
		if !ok {
			return ACPGateConfig{}, fmt.Errorf("unknown or non-ACP provider %q (pass -- <binary> [args...])", cfg.Provider)
		}
		if resolved, found := resolveAgentExecutable(nil, bin); found {
			bin = resolved
		}
		cfg.Command = append([]string{bin}, defArgs...)
	}
	if len(cfg.Command) == 0 {
		return ACPGateConfig{}, errors.New("usage: nektar gate acp [-provider <id>] [-mode strict|guardrail] [-credential <path>] -- <acp-binary> [args...]")
	}
	if cfg.ClientFlag == "" || cfg.ClientFlag == "auto" {
		if cfg.Provider != "" {
			cfg.ClientFlag = clientcat.NormalizeID(cfg.Provider)
		} else {
			cfg.ClientFlag = inferACPClientFromCommand(cfg.Command[0])
		}
	}
	return cfg, nil
}

func inferACPClientFromCommand(bin string) string {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(bin)), `\`, "/")
	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 {
		norm = norm[idx+1:]
	}
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		norm = strings.TrimSuffix(norm, ext)
	}
	for _, sp := range clientcat.All() {
		if sp.ACPBinary == "" {
			continue
		}
		acpBase := strings.ToLower(sp.ACPBinary)
		if norm == acpBase || norm == acpBase+"-acp" || norm == sp.ID+"-acp" {
			return sp.ID
		}
	}
	return "claude"
}

// RunGateACP spawns an ACP JSON-RPC 2.0 child agent and gates every `session/request_permission`
// call deterministically through eval, selecting ONLY `allow_once` (never `allow_always`) and
// prepending signed denial receipts onto the next `session/prompt` turn.
func RunGateACP(ctx context.Context, cfg ACPGateConfig, clientIn io.Reader, clientOut, stderr io.Writer, eval ACPGateEvaluator) error {
	if len(cfg.Command) == 0 {
		return errors.New("gate acp: missing provider command")
	}
	if cfg.UseNativeFallback {
		if cfg.PrepareFallbackFn != nil {
			cfg.PrepareFallbackFn(cfg.ClientFlag)
		}
		fbCmd := exec.CommandContext(ctx, cfg.Command[0], cfg.Command[1:]...) //nolint:gosec // verified installed native coding CLI fallback
		fbCmd.Stdin = clientIn
		fbCmd.Stdout = clientOut
		fbCmd.Stderr = stderr
		return fbCmd.Run()
	}
	if eval == nil {
		return errors.New("gate acp: nil evaluator")
	}
	pCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(pCtx, cfg.Command[0], cfg.Command[1:]...) //nolint:gosec // operator-specified ACP provider binary
	cmd.Stderr = stderr
	childIn, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gate acp: start %s: %w", cfg.Command[0], err)
	}

	session := newACPBridgeSession(cfg, eval, childIn, clientOut)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { _ = childIn.Close() }()
		session.pumpClientToAgent(pCtx, clientIn)
	}()

	agentErr := session.pumpAgentToClient(pCtx, childOut)
	cancel()
	_ = childIn.Close()
	waitErr := cmd.Wait()
	wg.Wait()
	if agentErr != nil {
		return agentErr
	}
	return waitErr
}

type acpBridgeSession struct {
	cfg        ACPGateConfig
	eval       ACPGateEvaluator
	agentInMu  sync.Mutex
	agentIn    io.Writer
	clientOutM sync.Mutex
	clientOut  io.Writer
	attachSt   acpAutoAttachState

	denialsMu      sync.Mutex
	pendingDenials []string
}

func newACPBridgeSession(cfg ACPGateConfig, eval ACPGateEvaluator, agentIn, clientOut io.Writer) *acpBridgeSession {
	return &acpBridgeSession{cfg: cfg, eval: eval, agentIn: agentIn, clientOut: clientOut}
}

func (s *acpBridgeSession) writeToAgent(line []byte) error {
	s.agentInMu.Lock()
	defer s.agentInMu.Unlock()
	if _, err := s.agentIn.Write(append(bytes.TrimRight(line, "\r\n"), '\n')); err != nil {
		return err
	}
	return nil
}

func (s *acpBridgeSession) writeToClient(line []byte) error {
	s.clientOutM.Lock()
	defer s.clientOutM.Unlock()
	if _, err := s.clientOut.Write(append(bytes.TrimRight(line, "\r\n"), '\n')); err != nil {
		return err
	}
	return nil
}

func (s *acpBridgeSession) queueDenialNotice(msg, receipt string) {
	text := strings.TrimSpace(msg)
	if receipt != "" && !strings.Contains(text, receipt) {
		text = fmt.Sprintf("%s [proof: %s]", text, receipt)
	}
	notice := "[Nektar Rules Gate] Blocked previous tool call: " + text
	s.denialsMu.Lock()
	if len(s.pendingDenials) < 32 {
		s.pendingDenials = append(s.pendingDenials, notice)
	}
	s.denialsMu.Unlock()
}

func (s *acpBridgeSession) drainDenialNotices() string {
	s.denialsMu.Lock()
	defer s.denialsMu.Unlock()
	if len(s.pendingDenials) == 0 {
		return ""
	}
	joined := strings.Join(s.pendingDenials, "\n")
	s.pendingDenials = nil
	return joined
}

func (s *acpBridgeSession) pumpClientToAgent(ctx context.Context, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		out := EnrichACPClientFrame(line, s.cfg.NektarExe, s.cfg.ClientFlag, s.cfg.AutoAttachMCP, s.cfg.PrefetchContextFn, &s.attachSt)
		out = s.maybePrependDenialsToPrompt(out)
		if s.writeToAgent(out) != nil {
			return
		}
	}
}

func (s *acpBridgeSession) maybePrependDenialsToPrompt(line []byte) []byte {
	if !bytes.Contains(line, []byte(`"session/prompt"`)) {
		return line
	}
	s.denialsMu.Lock()
	hasDenials := len(s.pendingDenials) > 0
	s.denialsMu.Unlock()
	if !hasDenials {
		return line
	}
	var env map[string]any
	if json.Unmarshal(line, &env) != nil {
		return line
	}
	method, _ := env["method"].(string)
	if method != "session/prompt" {
		return line
	}
	params, _ := env["params"].(map[string]any)
	if params == nil {
		return line
	}
	notice := s.drainDenialNotices()
	if notice == "" {
		return line
	}
	block := map[string]any{"type": "text", "text": notice}
	for _, key := range []string{"prompt", "content"} {
		if arr, ok := params[key].([]any); ok {
			params[key] = append([]any{block}, arr...)
			if rewritten, err := json.Marshal(env); err == nil {
				return rewritten
			}
			return line
		}
	}
	return line
}

func (s *acpBridgeSession) pumpAgentToClient(ctx context.Context, r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if handled, reply := s.tryHandlePermissionRequest(ctx, line); handled {
			if err := s.writeToAgent(reply); err != nil {
				return err
			}
			continue
		}
		if err := s.writeToClient(line); err != nil {
			return err
		}
	}
	return sc.Err()
}

type acpPermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // "allow_once" | "allow_always" | "reject_once" | "reject_always"
}

type acpPermissionReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		SessionID string                `json:"sessionId"`
		Options   []acpPermissionOption `json:"options"`
		ToolCall  struct {
			ToolCallID string         `json:"toolCallId"`
			Name       string         `json:"name"`
			ToolName   string         `json:"toolName"`
			Title      string         `json:"title"`
			Kind       string         `json:"kind"` // "execute" | "edit" | "delete" | "move" | "fetch" | "read" | "search"
			RawInput   map[string]any `json:"rawInput"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
	} `json:"params"`
}

func (s *acpBridgeSession) tryHandlePermissionRequest(ctx context.Context, line []byte) (bool, []byte) {
	if !bytes.Contains(line, []byte(`"session/request_permission"`)) {
		return false, nil
	}
	var req acpPermissionReq
	if json.Unmarshal(line, &req) != nil || req.Method != "session/request_permission" || len(req.ID) == 0 {
		return false, nil
	}
	preToolJSON := buildPreToolJSONFromACP(req)
	dec := s.eval(ctx, s.cfg, preToolJSON)
	outcome := s.resolveACPPermissionOutcome(req.Params.Options, dec)
	resp, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      req.ID,
		"result":  map[string]any{"outcome": outcome},
	})
	return true, resp
}

func (s *acpBridgeSession) resolveACPPermissionOutcome(opts []acpPermissionOption, dec ACPGateDecision) map[string]any {
	if dec.Allow {
		// Security invariant: select allow_once ONLY — never allow_always (prevents permanent harness bypass).
		if optID, ok := selectACPOption(opts, "allow_once"); ok {
			return map[string]any{"outcome": "selected", "optionId": optID}
		}
		s.queueDenialNotice("ACP provider offered no allow_once option (refusing allow_always)", dec.Receipt)
		return map[string]any{"outcome": "cancelled"}
	}
	s.queueDenialNotice(dec.Message, dec.Receipt)
	if optID, ok := selectACPOption(opts, "reject_once"); ok {
		return map[string]any{"outcome": "selected", "optionId": optID}
	}
	return map[string]any{"outcome": "cancelled"}
}

func selectACPOption(opts []acpPermissionOption, wantKind string) (string, bool) {
	for _, o := range opts {
		if strings.EqualFold(strings.TrimSpace(o.Kind), wantKind) && strings.TrimSpace(o.OptionID) != "" {
			return strings.TrimSpace(o.OptionID), true
		}
	}
	for _, o := range opts {
		if strings.EqualFold(strings.TrimSpace(o.OptionID), wantKind) {
			return strings.TrimSpace(o.OptionID), true
		}
	}
	return "", false
}

func buildPreToolJSONFromACP(req acpPermissionReq) []byte {
	tc := req.Params.ToolCall
	toolIn := make(map[string]any, len(tc.RawInput)+1)
	for k, v := range tc.RawInput {
		switch k {
		case "description", "explanation", "title", "toolSummary":
			continue
		default:
			toolIn[k] = v
		}
	}
	if len(tc.Locations) > 0 && strings.TrimSpace(tc.Locations[0].Path) != "" {
		if _, has := toolIn["file_path"]; !has {
			toolIn["file_path"] = strings.TrimSpace(tc.Locations[0].Path)
		}
	}
	toolName := strings.TrimSpace(tc.Name)
	if toolName == "" {
		toolName = strings.TrimSpace(tc.ToolName)
	}
	kind := strings.ToLower(strings.TrimSpace(tc.Kind))
	switch {
	case kind == "execute":
		if toolName == "" {
			toolName = "Bash"
		}
	case kind == "edit" || kind == "delete" || kind == "move":
		if toolName == "" {
			toolName = "Write"
		}
	case kind == "fetch":
		if toolName == "" {
			toolName = "WebFetch"
		}
	case kind == "read" || kind == "search":
		if toolName == "" {
			toolName = "Read"
		}
	case strings.HasPrefix(kind, "mcp_") && toolName == "":
		toolName = kind
	}
	if toolName == "" {
		toolName = "unknown_acp_tool"
	}
	payload, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       toolName,
		"tool_input":      toolIn,
	})
	return payload
}
