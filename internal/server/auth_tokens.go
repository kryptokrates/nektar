package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

// IsContainerEnv reports whether Nektar is running inside a Docker/OCI container.
func IsContainerEnv() bool {
	if os.Getenv("NEKTAR_CONTAINER") == "1" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// IsNonLoopbackListen reports whether listenAddr exposes Nektar beyond 127.0.0.1 / ::1.
func IsNonLoopbackListen(listenAddr string) bool {
	a := strings.TrimSpace(strings.ToLower(listenAddr))
	if a == "" {
		return false
	}
	if strings.HasPrefix(a, ":") || strings.HasPrefix(a, "0.0.0.0:") || strings.HasPrefix(a, "[::]:") {
		return true
	}
	return !strings.HasPrefix(a, "127.0.0.1:") && !strings.HasPrefix(a, "localhost:") && !strings.HasPrefix(a, "[::1]:")
}

// EnvAPIToken returns the configured HTTP/API bearer token, honoring NEKTAR_API_TOKEN
// and falling back to the documented NEKTAR_HTTP_TOKEN alias so operators never accidentally
// leave auth disabled due to env-var naming drift.
func EnvAPIToken() string {
	if tok := strings.TrimSpace(os.Getenv("NEKTAR_API_TOKEN")); tok != "" {
		return tok
	}
	return strings.TrimSpace(os.Getenv("NEKTAR_HTTP_TOKEN"))
}

// ShouldRequireAuth reports whether the server must require authentication (BRC-104 and/or bearer tokens).
//
// Auth is required on EVERY network, including bare-metal loopback testnet/regtest/memory: without
// tokens every local process was treated as the owner (Level 100), silently disabling docked-app
// clearance isolation (L25 vs Locked L80) exactly where users first try Nektar.
//
// NEKTAR_INSECURE_LOOPBACK=1 restores the legacy unauthenticated local-owner mode for CI/dev scripts,
// but only on non-mainnet bare-metal loopback binds (never in containers, behind proxies, or on main).
// Liveness probes (GET /healthz, GET /v1/health) are always unauthenticated and expose no data.
func ShouldRequireAuth(listenAddr, publicURL, network string) bool {
	if IsContainerEnv() || IsNonLoopbackListen(listenAddr) {
		return true
	}
	if strings.TrimSpace(publicURL) != "" && !isLoopbackURL(publicURL) {
		return true
	}
	if os.Getenv("NEKTAR_TRUST_PROXY") == "1" {
		return true
	}
	if core.NormalizeNetwork(network) == "main" {
		return true
	}
	return os.Getenv("NEKTAR_INSECURE_LOOPBACK") != "1"
}

// ShouldAllowLoopbackBRC100Auth reports whether a bare-metal loopback browser dashboard
// may establish an operator browser session via its local BRC-100 wallet without requiring
// manual bearer token paste or a single-use CLI pairing link.
// Always returns false in containers, on non-loopback binds, behind reverse proxies,
// or whenever explicit auth credentials/pubkeys are configured in the environment.
func ShouldAllowLoopbackBRC100Auth(listenAddr, publicURL, envAPITok, envOpTok, envOpPub, envAllowedAgents string) bool {
	if IsContainerEnv() || IsNonLoopbackListen(listenAddr) {
		return false
	}
	if strings.TrimSpace(publicURL) != "" && !isLoopbackURL(publicURL) {
		return false
	}
	if os.Getenv("NEKTAR_TRUST_PROXY") == "1" {
		return false
	}
	if strings.TrimSpace(envAPITok) != "" ||
		strings.TrimSpace(envOpTok) != "" ||
		strings.TrimSpace(envOpPub) != "" ||
		strings.TrimSpace(envAllowedAgents) != "" {
		return false
	}
	return true
}

const (
	// DefaultDockedAppClearance is the default clearance level (25 = "My AI Apps") granted
	// to local AI apps docked via `nektar dock` / `nektar mcp` (reading Shareable L0 + My AI Apps L25,
	// while remaining blocked from Only Me L80 personal vault notes unless explicitly unlocked).
	DefaultDockedAppClearance = 25

	// VaultUnlockedClearance is the clearance level (80 = "Only Me") granted to a docked AI app
	// only when the operator explicitly unlocks personal vault access for that app in AI Apps.
	VaultUnlockedClearance = 80
)

// ResolveOrCreateDockToken loads or generates a dedicated mode-0600 `<data-dir>/dock-token`
// for local docked AI apps (`Level 25` by default), distinct from `<data-dir>/http-token` (`Level 0`)
// and `<data-dir>/operator-token` (`Level 100`).
func ResolveOrCreateDockToken(dataDir, envDockTok string, requireAuth bool) (string, error) {
	if explicit := strings.TrimSpace(envDockTok); explicit != "" {
		return explicit, nil
	}
	if !requireAuth || dataDir == "" || dataDir == ":memory:" {
		return "", nil
	}
	if mkErr := os.MkdirAll(dataDir, 0o700); mkErr != nil {
		return "", fmt.Errorf("auth: mkdir %s: %w", dataDir, mkErr)
	}
	tok, _, err := ReadOrCreateTokenFile(filepath.Join(dataDir, "dock-token"))
	if err != nil {
		return "", fmt.Errorf("auth: persist dock-token: %w", err)
	}
	return tok, nil
}

// ResolveOrGenerateTokens guarantees persistent mode-0600 http-token and operator-token
// whenever auth is required without explicit env tokens. Explicit env tokens always win.
// Returns an error instead of panicking on filesystem or CSPRNG failures.
func ResolveOrGenerateTokens(dataDir, apiTok, opTok string, requireAuth bool) (httpToken, operatorToken string, generated bool, err error) {
	httpToken = strings.TrimSpace(apiTok)
	operatorToken = strings.TrimSpace(opTok)
	if !requireAuth || dataDir == "" || dataDir == ":memory:" {
		return httpToken, operatorToken, false, nil
	}
	if mkErr := os.MkdirAll(dataDir, 0o700); mkErr != nil {
		return "", "", false, fmt.Errorf("auth: mkdir %s: %w", dataDir, mkErr)
	}
	if httpToken == "" {
		tok, created, rErr := ReadOrCreateTokenFile(filepath.Join(dataDir, "http-token"))
		if rErr != nil {
			return "", "", false, fmt.Errorf("auth: persist http-token: %w", rErr)
		}
		httpToken = tok
		if created {
			generated = true
		}
	}
	if operatorToken == "" {
		tok, created, rErr := ReadOrCreateTokenFile(filepath.Join(dataDir, "operator-token"))
		if rErr != nil {
			return "", "", false, fmt.Errorf("auth: persist operator-token: %w", rErr)
		}
		operatorToken = tok
		if created {
			generated = true
		}
	}
	return httpToken, operatorToken, generated, nil
}

// ReadOrCreateTokenFile atomically loads or creates a mode-0600 32-byte hex secret token file
// using O_CREATE|O_EXCL to prevent TOCTOU races and fails closed if persistence fails.
func ReadOrCreateTokenFile(path string) (string, bool, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(raw)); len(s) >= 16 {
			_ = core.HardenSecretFileACL(path)
			return s, false, nil
		}
	} else if !os.IsNotExist(err) {
		return "", false, fmt.Errorf("read token %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", false, fmt.Errorf("mkdir for token %s: %w", path, err)
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", false, fmt.Errorf("crypto/rand failed: %w", err)
	}
	tok := hex.EncodeToString(b[:])
	clear(b[:])

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		s, rErr := readExistingTokenOnRace(path, err)
		return s, false, rErr
	}
	_, wErr := f.Write([]byte(tok + "\n"))
	sErr := f.Sync()
	cErr := f.Close()
	if wErr != nil {
		_ = os.Remove(path)
		return "", false, fmt.Errorf("write token %s: %w", path, wErr)
	}
	if sErr != nil {
		_ = os.Remove(path)
		return "", false, fmt.Errorf("sync token %s: %w", path, sErr)
	}
	if cErr != nil {
		_ = os.Remove(path)
		return "", false, fmt.Errorf("close token %s: %w", path, cErr)
	}
	_ = core.HardenSecretFileACL(path)
	return tok, true, nil
}

func readExistingTokenOnRace(path string, openErr error) (string, error) {
	if !os.IsExist(openErr) {
		return "", fmt.Errorf("create token %s: %w", path, openErr)
	}
	raw, rErr := os.ReadFile(path)
	if rErr != nil {
		return "", fmt.Errorf("re-read token %s: %w", path, rErr)
	}
	s := strings.TrimSpace(string(raw))
	if len(s) < 16 {
		return "", fmt.Errorf("existing token %s is invalid", path)
	}
	_ = core.HardenSecretFileACL(path)
	return s, nil
}

func secretFileCandidates(dataDir string) []string {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	return []string{
		filepath.Join(dataDir, "wallet", "wallet.sqlite"),
		filepath.Join(dataDir, "http-token"),
		filepath.Join(dataDir, "dock-token"),
		filepath.Join(dataDir, "operator-token"),
		filepath.Join(dataDir, "workflows.key"),
		filepath.Join(dataDir, "api-tokens.json"),
		filepath.Join(dataDir, "handle-recovery.json"),
		filepath.Join(dataDir, "payee.key"),
	}
}

// HardenDataDirSecretACLs enforces owner-only 0600 / protected NTFS DACLs on all existing
// secret files in dataDir (including legacy retired files like workflows.key left from upgrades).
func HardenDataDirSecretACLs(dataDir string) {
	for _, p := range secretFileCandidates(dataDir) {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		_ = core.HardenSecretFileACL(p)
	}
}

// StartupBannerOpts configures the human-readable Startup Card printed on stderr at boot.
type StartupBannerOpts struct {
	Version          string
	URL              string
	Network          string
	BootDuration     time.Duration
	PairCode         string
	FeeAddress       string
	BalanceSats      uint64
	TotalSats        uint64
	DepthCappedSats  uint64
	MaxUnprovenDepth int
	WalletMode       string
	WithHub          bool
	ContainerMode    bool
	GeneratedTokens  bool
}

// FormatStartupBanner renders the crisp zero-jargon Startup Card for `nektar serve`.
func FormatStartupBanner(opts StartupBannerOpts) string {
	base := strings.TrimRight(opts.URL, "/")
	dashURL := base
	if opts.PairCode != "" {
		dashURL = base + "/pair?code=" + opts.PairCode
	}
	sec := fmt.Sprintf("%.1fs", opts.BootDuration.Seconds())
	mode := opts.Network
	if opts.WithHub {
		mode += " · hub on"
	}
	var b strings.Builder
	b.WriteString("\n")
	fmt.Fprintf(&b, "╭─ nektar v%s ready (%s · %s)\n", opts.Version, mode, sec)
	fmt.Fprintf(&b, "│ Dashboard : %s\n", dashURL)
	fmt.Fprintf(&b, "│ MCP (HTTP): %s/mcp\n", base)
	if opts.WalletMode == "client" {
		b.WriteString("│ Wallet    : BSV Desktop BRC-100 custody (zero local spending keys)\n")
	} else if opts.FeeAddress != "" {
		if opts.BalanceSats == 0 && opts.DepthCappedSats > 0 {
			fmt.Fprintf(&b, "│ Fee Key   : %s (0 spendable now · %d sats awaiting block confirmation at depth %d)\n",
				opts.FeeAddress, opts.DepthCappedSats, opts.MaxUnprovenDepth)
		} else {
			hint := ""
			switch {
			case opts.BalanceSats == 0 && opts.TotalSats == 0 && opts.Network == "testnet":
				hint = " — local Memories work free; send Testnet BSV here or connect BSV Desktop (:3321)"
			case opts.BalanceSats == 0 && opts.TotalSats == 0 && opts.Network == "main":
				hint = " — local Memories work free; send Mainnet BSV here or connect BSV Desktop (:3321)"
			}
			fmt.Fprintf(&b, "│ Fee Key   : %s (%d sats)%s\n", opts.FeeAddress, opts.BalanceSats, hint)
		}
	}
	if opts.GeneratedTokens {
		b.WriteString("│ Auth      : auto-generated Bearer token saved in <data-dir>/http-token (or run 'nektar up --open')\n")
	}
	if opts.ContainerMode {
		fmt.Fprintf(&b, "│ Judge MCP : %s/mcp  (5-tool judge profile · unified Console at %s)\n", base, base)
	} else {
		fmt.Fprintf(&b, "│ Judge MCP : %s/mcp  (Console: %s · PreToolUse gate: nektar gate -client auto)\n", base, base)
	}
	b.WriteString("╰─\n")
	if opts.Network == "main" && opts.WalletMode != "client" && opts.BalanceSats == 0 && opts.TotalSats == 0 && opts.DepthCappedSats == 0 && opts.FeeAddress != "" && !opts.ContainerMode {
		if qr, err := core.RenderTerminalQR("bitcoin:" + opts.FeeAddress); err == nil {
			b.WriteString("\nScan to fund BSV Mainnet wallet (recommended canary: 5,000–10,000 sats):\n")
			b.WriteString(qr)
		}
	}
	return b.String()
}
