// Package localapp implements Nektar's native zero-browser desktop Control Panel
// (WebView2 + Windows System Tray, 100% CGO_ENABLED=0 and zero-Node //go:embed).
package localapp

import (
	"context"
	"errors"
)

// ErrDesktopWindowUnavailable is returned on headless/non-GUI hosts so CLI callers
// can gracefully print a plain-text status summary (`tailscale status` model).
var ErrDesktopWindowUnavailable = errors.New("local desktop window unavailable on this host")

// RuleMode represents the active rule enforcement posture.
type RuleMode string

const (
	ModeGuardrail RuleMode = "Guardrail"
	ModeStrict    RuleMode = "Strict"
	ModeFreeze    RuleMode = "Freeze"
	ModeOffline   RuleMode = "Offline"
)

// TriggerStat summarizes aggregate guardrail allow/deny counts by category.
type TriggerStat struct {
	Category   string `json:"category"`
	Allowed    int64  `json:"allowed"`
	Blocked    int64  `json:"blocked"`
	LastAtUnix int64  `json:"lastAtUnix"`
}

// GateDecision records one secret-free pre-tool Rules decision.
type GateDecision struct {
	AtUnix    int64  `json:"atUnix"`
	Agent     string `json:"agent"`
	Decision  string `json:"decision"`
	Category  string `json:"category"`
	RuleSpace string `json:"ruleSpace,omitempty"`
	ToolClass string `json:"toolClass,omitempty"`
	Why       string `json:"why"`
	Receipt   string `json:"receipt,omitempty"`
}

// DisciplineInfo captures local coding-discipline gates (--require-verify, --tdd, --freeze).
type DisciplineInfo struct {
	RequireVerify bool     `json:"requireVerify"`
	TDD           bool     `json:"tdd"`
	FreezePaths   []string `json:"freezePaths,omitempty"`
}

// RuleTestResult captures a dry-run check of a command or query against active Rules.
type RuleTestResult struct {
	Input     string `json:"input"`
	Space     string `json:"space"`
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Receipt   string `json:"receipt,omitempty"`
	ElapsedMs int64  `json:"elapsedMs"`
}

// Endpoints holds resolved loopback URLs and bearer tokens for both local daemons.
type Endpoints struct {
	JudgeURL    string
	JudgeToken  string
	MemoryURL   string
	MemoryToken string
}

// Config wires local host state and CLI actions into the native desktop Control Panel.
type Config struct {
	Version          string
	Network          string
	DataDir          string
	CWD              string
	InitialSheet     string
	AutoStartEngines bool
	StartMinimized   bool
	OpenBrowserApp   bool

	ResolveEndpoints   func() Endpoints
	LoadTriggers       func() []TriggerStat
	LoadGateDecisions  func() []GateDecision
	DetectArmedClients func() []string
	LoadDiscipline     func() DisciplineInfo
	IsOffline          func() bool

	StartEngines     func(ctx context.Context) (string, error)
	StopEngines      func(ctx context.Context) (string, error)
	SetMode          func(ctx context.Context, mode RuleMode, arg string) (string, error)
	ApplyPack        func(ctx context.Context, packID string) (string, error)
	OpenProofCard    func(ctx context.Context) (string, error)
	CopyPRProof      func(ctx context.Context, space string) (string, error)
	CopyHandoffSpace func(ctx context.Context, space string) (string, error)
	ExportMarkdown   func(ctx context.Context, space, outDir string) (string, error)
	ConnectAgent     func(ctx context.Context, agentID string) (string, error)
	TestRule         func(ctx context.Context, space, input string) (RuleTestResult, error)
	VerifyToken      func(ctx context.Context, token string) (string, error)
	VerifyPayload    func(ctx context.Context, filename string, rawBytes []byte, textInput string) (string, error)
}
