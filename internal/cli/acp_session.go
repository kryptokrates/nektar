package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar-core/clientcat"
)

var flagshipACPPriority = []string{
	"antigravity",
	"cursor",
	"claude",
	"codex",
	"devin",
	"hermes",
	"gemini",
	"copilot",
	"opencode",
	"goose",
}

var nativeCLIFallbackBins = map[string]string{
	"claude": "claude",
	"codex":  "codex",
}

// ACPProviderStatus summarizes one coding agent's ACP or native CLI availability on this machine.
type ACPProviderStatus struct {
	ID                string   `json:"id"`
	Label             string   `json:"label"`
	ACPCommand        []string `json:"acpCommand,omitempty"`
	ACPAvailable      bool     `json:"acpAvailable"`
	NativeFallbackBin string   `json:"nativeFallbackBin,omitempty"`
	FallbackAvailable bool     `json:"fallbackAvailable"`
	Mode              string   `json:"mode"` // "acp" | "native-fallback" | "not-installed"
}

// defaultUserAgentBinDirs returns well-known per-user installation directories where flagship
// coding agents (e.g. Hermes `%LOCALAPPDATA%\hermes\bin`, `~/.local/bin`, npm global bin) install
// executables that may not yet be in the current shell's PATH.
func defaultUserAgentBinDirs() []string {
	home, _ := os.UserHomeDir()
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localApp == "" && home != "" && runtime.GOOS == "windows" {
		localApp = filepath.Join(home, "AppData", "Local")
	}
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" && home != "" && runtime.GOOS == "windows" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	var dirs []string
	if localApp != "" {
		dirs = append(dirs,
			filepath.Join(localApp, "hermes", "bin"),
			filepath.Join(localApp, "hermes", "hermes-agent", ".hermes", "bin"),
			filepath.Join(localApp, "hermes"),
			filepath.Join(localApp, "OpenAI", "Codex", "bin"),
			filepath.Join(localApp, "Programs", "Devin", "resources", "app", "extensions", "windsurf", "devin", "bin"),
			filepath.Join(localApp, "devin", "cli", "bin"),
			filepath.Join(localApp, "Programs", "cursor", "resources", "app", "bin"),
			filepath.Join(localApp, "Programs", "Antigravity", "bin"),
		)
	}
	if appData != "" {
		dirs = append(dirs, filepath.Join(appData, "npm"))
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".hermes", "bin"),
			filepath.Join(home, ".local", "bin"),
		)
	}
	return dirs
}

func resolveOffPathBinaryInDirs(bin string, dirs []string) (string, bool) {
	cleanBin := strings.TrimSpace(bin)
	if cleanBin == "" || filepath.IsAbs(cleanBin) {
		return "", false
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(d, cleanBin+ext)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, true
			}
		}
	}
	return "", false
}

func resolveAgentExecutable(lookPath func(string) (string, error), bin string) (cmdBin string, ok bool) {
	if lookPath != nil {
		if _, err := lookPath(bin); err == nil {
			return bin, true
		}
		return "", false
	}
	if _, err := exec.LookPath(bin); err == nil {
		return bin, true
	}
	if full, found := resolveOffPathBinaryInDirs(bin, defaultUserAgentBinDirs()); found {
		return full, true
	}
	return "", false
}

// DiscoverACPProviders checks flagship coding agents on PATH (and standard per-user install dirs)
// for native ACP or automatic CLI fallback.
func DiscoverACPProviders(lookPath func(string) (string, error)) []ACPProviderStatus {
	var out []ACPProviderStatus
	for _, id := range flagshipACPPriority {
		sp, ok := clientcat.Lookup(id)
		if !ok {
			continue
		}
		st := ACPProviderStatus{
			ID:    sp.ID,
			Label: sp.Label,
			Mode:  "not-installed",
		}
		if sp.ACPBinary != "" {
			st.ACPCommand = append([]string{sp.ACPBinary}, sp.ACPArgs...)
			if resolved, found := resolveAgentExecutable(lookPath, sp.ACPBinary); found {
				st.ACPAvailable = true
				st.Mode = "acp"
				st.ACPCommand = append([]string{resolved}, sp.ACPArgs...)
			}
		}
		if fb, hasFB := nativeCLIFallbackBins[sp.ID]; hasFB {
			st.NativeFallbackBin = fb
			if resolvedFB, foundFB := resolveAgentExecutable(lookPath, fb); foundFB {
				st.FallbackAvailable = true
				st.NativeFallbackBin = resolvedFB
				if !st.ACPAvailable {
					st.Mode = "native-fallback"
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// FormatACPProviderList renders plain-English `nektar acp --list` output.
func FormatACPProviderList(list []ACPProviderStatus) string {
	var b strings.Builder
	b.WriteString("Nektar Managed Coding Sessions (nektar acp [agent]):\n")
	for _, p := range list {
		switch p.Mode {
		case "acp":
			fmt.Fprintf(&b, "  ✓ %-18s  %-14s  native ACP (%s)\n", p.Label, "nektar acp "+p.ID, strings.Join(p.ACPCommand, " "))
		case "native-fallback":
			fmt.Fprintf(&b, "  ✓ %-18s  %-14s  ready (auto-fallback to %s CLI + 1-tool MCP & hook)\n", p.Label, "nektar acp "+p.ID, p.NativeFallbackBin)
		default:
			fmt.Fprintf(&b, "  · %-18s  %-14s  not installed\n", p.Label, "nektar acp "+p.ID)
		}
	}
	return b.String()
}

// ParseTopLevelACPFlags parses `nektar acp [agent] [flags] [-- <cmd> [args...]]`.
func ParseTopLevelACPFlags(args []string, stderr io.Writer, lookPath func(string) (string, error)) (ACPGateConfig, bool, error) {
	var positionalProvider string
	flagArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && args[0] != "--" {
		if _, ok := clientcat.Lookup(args[0]); ok {
			positionalProvider = args[0]
			flagArgs = args[1:]
		}
	}

	fs := flag.NewFlagSet("acp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg ACPGateConfig
	listFlag := fs.Bool("list", false, "List installed coding agents and ACP / CLI fallback status")
	noAutoMCP := fs.Bool("no-auto-mcp", false, "Do not auto-inject Nektar's 1-tool MCP server into ACP session/new")
	fs.StringVar(&cfg.Provider, "provider", positionalProvider, "Agent ID (antigravity, cursor, claude, codex, hermes, gemini, copilot, opencode, goose)")
	fs.StringVar(&cfg.CredentialPath, "credential", "", "Optional path to agent .cred.json")
	fs.StringVar(&cfg.IdentityPath, "identity", "", "Optional path to agent.identity.json")
	fs.StringVar(&cfg.ServerURL, "server", "", "Optional Judge server URL override")
	fs.StringVar(&cfg.Space, "space", "", "Optional Rules Space override (auto-resolved from cwd when omitted)")
	fs.StringVar(&cfg.Space, "shard", "", "Alias for -space")
	fs.StringVar(&cfg.Mode, "mode", "guardrail", "Posture on UNPROVABLE: guardrail (default) | strict")
	fs.StringVar(&cfg.ClientFlag, "client", "auto", "Harness principal override")
	if err := fs.Parse(flagArgs); err != nil {
		return ACPGateConfig{}, false, err
	}
	if *listFlag {
		return ACPGateConfig{}, true, nil
	}
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode != "strict" && cfg.Mode != "guardrail" {
		return ACPGateConfig{}, false, fmt.Errorf("invalid -mode %q (expected guardrail or strict)", cfg.Mode)
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "mode" {
			cfg.ModeExplicit = true
		}
	})
	cfg.AutoAttachMCP = !*noAutoMCP
	cfg.Command = fs.Args()

	// Zero-arg `nektar acp`: auto-pick the first installed flagship coding agent.
	if len(cfg.Command) == 0 && strings.TrimSpace(cfg.Provider) == "" {
		for _, p := range DiscoverACPProviders(lookPath) {
			if p.Mode != "not-installed" {
				cfg.Provider = p.ID
				break
			}
		}
		if cfg.Provider == "" {
			return ACPGateConfig{}, false, errors.New("no supported AI coding agent found on PATH (run 'nektar acp --list')")
		}
	}

	if len(cfg.Command) == 0 && strings.TrimSpace(cfg.Provider) != "" {
		normID := clientcat.NormalizeID(cfg.Provider)
		bin, defArgs, ok := clientcat.ACPCommand(normID)
		if !ok {
			return ACPGateConfig{}, false, fmt.Errorf("unknown ACP agent %q (run 'nektar acp --list')", cfg.Provider)
		}
		if resolved, found := resolveAgentExecutable(lookPath, bin); found {
			cfg.Command = append([]string{resolved}, defArgs...)
		} else if fbBin, hasFB := nativeCLIFallbackBins[normID]; hasFB {
			if resolvedFB, foundFB := resolveAgentExecutable(lookPath, fbBin); foundFB {
				cfg.UseNativeFallback = true
				cfg.Command = []string{resolvedFB}
			}
		}
		if len(cfg.Command) == 0 {
			return ACPGateConfig{}, false, fmt.Errorf("%s binary %q is not installed on PATH", normID, bin)
		}
	}

	if cfg.ClientFlag == "" || cfg.ClientFlag == "auto" {
		if cfg.Provider != "" {
			cfg.ClientFlag = clientcat.NormalizeID(cfg.Provider)
		} else if len(cfg.Command) > 0 {
			cfg.ClientFlag = inferACPClientFromCommand(cfg.Command[0])
		}
	}
	return cfg, false, nil
}

type acpAutoAttachState struct {
	mu           sync.Mutex
	sessionCWD   string
	prefetched1st bool
}

func (a *acpAutoAttachState) setCWD(cwd string) {
	if s := strings.TrimSpace(cwd); s != "" {
		a.mu.Lock()
		a.sessionCWD = s
		a.mu.Unlock()
	}
}

func (a *acpAutoAttachState) claimInitialPrefetch() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prefetched1st {
		return a.sessionCWD, false
	}
	a.prefetched1st = true
	return a.sessionCWD, true
}

// EnrichACPClientFrame auto-attaches Nektar's 1-tool MCP server on `session/new` / `session/load`
// and prepends recalled project `Context` Memory on the initial `session/prompt`, preserving 100%
// of vendor-specific ACP v2.12 JSON fields via `json.RawMessage`.
func EnrichACPClientFrame(
	line []byte,
	nektarExe, clientID string,
	autoMCP bool,
	prefetch func(cwd, promptText string) string,
	st *acpAutoAttachState,
) []byte {
	if !bytes.Contains(line, []byte(`"session/`)) {
		return line
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(line, &env) != nil {
		return line
	}
	var method string
	if json.Unmarshal(env["method"], &method) != nil {
		return line
	}
	paramsRaw, hasParams := env["params"]
	if !hasParams || len(bytes.TrimSpace(paramsRaw)) == 0 {
		return line
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(paramsRaw, &params) != nil {
		return line
	}

	switch method {
	case "session/new", "session/load":
		var cwd string
		if rawCWD, ok := params["cwd"]; ok {
			_ = json.Unmarshal(rawCWD, &cwd)
			if st != nil {
				st.setCWD(cwd)
			}
		}
		if !autoMCP || strings.TrimSpace(nektarExe) == "" {
			return line
		}
		var servers []json.RawMessage
		if rawSrv, ok := params["mcpServers"]; ok && len(bytes.TrimSpace(rawSrv)) > 0 && string(bytes.TrimSpace(rawSrv)) != "null" {
			if json.Unmarshal(rawSrv, &servers) != nil {
				return line
			}
		}
		for _, sRaw := range servers {
			var probe struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(sRaw, &probe) == nil && strings.EqualFold(strings.TrimSpace(probe.Name), "nektar") {
				return line
			}
		}
		cid := strings.TrimSpace(clientID)
		if cid == "" {
			cid = "acp"
		}
		nektarEntry, err := json.Marshal(map[string]any{
			"name":    "nektar",
			"command": strings.TrimSpace(nektarExe),
			"args":    []string{"mcp", "--client", cid},
			"env":     []any{},
		})
		if err != nil {
			return line
		}
		servers = append(servers, nektarEntry)
		srvBytes, _ := json.Marshal(servers)
		params["mcpServers"] = srvBytes
		pBytes, _ := json.Marshal(params)
		env["params"] = pBytes
		if out, err := json.Marshal(env); err == nil {
			return out
		}
		return line

	case "session/prompt":
		if prefetch == nil || st == nil {
			return line
		}
		cwd, first := st.claimInitialPrefetch()
		if !first {
			return line
		}
		for _, key := range []string{"prompt", "content"} {
			rawArr, ok := params[key]
			if !ok {
				continue
			}
			var blocks []json.RawMessage
			if json.Unmarshal(rawArr, &blocks) != nil {
				continue
			}
			promptText := extractFirstTextBlock(blocks)
			ctxNote := strings.TrimSpace(prefetch(cwd, promptText))
			if ctxNote == "" {
				return line
			}
			noteBlock, _ := json.Marshal(map[string]string{"type": "text", "text": ctxNote})
			blocks = append([]json.RawMessage{noteBlock}, blocks...)
			bBytes, _ := json.Marshal(blocks)
			params[key] = bBytes
			pBytes, _ := json.Marshal(params)
			env["params"] = pBytes
			if out, err := json.Marshal(env); err == nil {
				return out
			}
			return line
		}
	}
	return line
}

func extractFirstTextBlock(blocks []json.RawMessage) string {
	for _, b := range blocks {
		var blk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &blk) == nil && (blk.Type == "" || blk.Type == "text") && strings.TrimSpace(blk.Text) != "" {
			return strings.TrimSpace(blk.Text)
		}
	}
	return ""
}
