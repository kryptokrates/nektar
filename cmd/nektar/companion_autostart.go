package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

// startMemoryCompanionAuto starts the local `nektar-memory` companion daemon automatically
// alongside `nektar serve` / `nektar up` when installed and not already running.
// Keeps the strict Glass Wall intact: zero Go imports of `nektar-memory`, communication stays HTTP-only.
func startMemoryCompanionAuto(parentCtx context.Context, opts serveOptions, netName, judgeURL, judgeToken string) func() {
	if opts.ephemeral || strings.TrimSpace(os.Getenv("NEKTAR_NO_MEMORY")) == "1" {
		return func() {}
	}
	normNet := strings.ToLower(strings.TrimSpace(netName))
	if normNet == "memory" || normNet == "regtest" {
		return func() {}
	}
	memAddr := "127.0.0.1:18422"
	if normNet == "testnet" {
		memAddr = "127.0.0.1:18432"
	}
	if custom := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL")); custom != "" {
		u, err := url.Parse(custom)
		if err != nil || u.Host == "" {
			return func() {}
		}
		h := strings.ToLower(u.Hostname())
		if h != "127.0.0.1" && h != "localhost" && h != "::1" {
			return func() {}
		}
		memAddr = u.Host
	}

	healthURL := "http://" + memAddr + "/v1/health"
	if isHTTPReachable(healthURL, 300*time.Millisecond) {
		return func() {}
	}

	binPath := findMemoryCompanionBinary()
	if binPath == "" {
		return func() {}
	}

	childCtx, cancel := context.WithCancel(parentCtx)
	args := []string{"serve", "-addr", memAddr, "-judge-url", judgeURL}
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_JUDGE_GATE")) != "1" {
		args = append(args, "-require-judge-gate")
	}
	if normNet == "testnet" {
		args = append(args, "--testnet")
	}
	if strings.TrimSpace(opts.dataDir) != "" {
		args = append(args, "-data-dir", filepath.Join(opts.dataDir, "memory"))
	}
	cmd := exec.CommandContext(childCtx, binPath, args...)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "NEKTAR_HTTP_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_OPERATOR_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_API_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_DOCK_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	if core.IsOfflineMode(opts.dataDir) {
		env = append(env, "NEKTAR_OFFLINE=1")
	}
	if strings.TrimSpace(judgeToken) != "" {
		env = append(env, "NEKTAR_JUDGE_TOKEN="+strings.TrimSpace(judgeToken))
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		cancel()
		log.Printf("memory companion auto-start skipped (%s): %v", binPath, err)
		return func() {}
	}
	pidPath := ""
	if strings.TrimSpace(opts.dataDir) != "" && cmd.Process != nil && cmd.Process.Pid > 0 {
		pidPath = companionPIDFilePath(opts.dataDir)
		_ = os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600)
	}

	// Best-effort brief readiness check so the first browser load of /brain sees connected=true immediately.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isHTTPReachable(healthURL, 150*time.Millisecond) {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	fmt.Printf("  Memory    : http://%s (auto-started companion)\n", memAddr)

	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(1500 * time.Millisecond):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
		if pidPath != "" {
			_ = os.Remove(pidPath)
		}
	}
}

func isHTTPReachable(rawURL string, timeout time.Duration) bool {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil) // #nosec G704 -- loopback-only health check
	if err != nil {
		return false
	}
	c := &http.Client{Timeout: timeout}
	resp, err := c.Do(req) // #nosec G704 -- loopback-only health check
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func findMemoryCompanionBinary() string {
	name := "nektar-memory"
	if runtime.GOOS == "windows" {
		name = "nektar-memory.exe"
	}
	var candidates []string
	if self, err := os.Executable(); err == nil && self != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(self), name))
	}
	if runtime.GOOS == "windows" {
		if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
			candidates = append(candidates,
				filepath.Join(la, "nektar", name),
				filepath.Join(la, "nektar-memory", name),
			)
		}
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", name))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	if lp, err := exec.LookPath(name); err == nil && lp != "" {
		return lp
	}
	return ""
}
