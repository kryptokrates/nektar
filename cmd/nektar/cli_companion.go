package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/server"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

type companionDaemonStatus struct {
	Running bool   `json:"running"`
	Started bool   `json:"started,omitempty"`
	PID     int    `json:"pid,omitempty"`
	URL     string `json:"url,omitempty"`
	Binary  string `json:"binary,omitempty"`
}

func companionAddrForNetwork(netName string) string {
	if protocol.NormalizeNetwork(netName) == "testnet" {
		return "127.0.0.1:18432"
	}
	return "127.0.0.1:18422"
}

func companionPIDFilePath(dataDir string) string {
	return filepath.Join(dataDir, "companion.pid")
}

func shouldManageCompanion(opts backgroundDaemonOpts, noMemory bool) bool {
	if noMemory || os.Getenv("NEKTAR_NO_COMPANION") == "1" || os.Getenv("NEKTAR_NO_MEMORY") == "1" {
		return false
	}
	if protocol.NormalizeNetwork(opts.Network) == "memory" {
		return false
	}
	// Do not hijack global :18422/:18432 ports when isolated tests specify a custom --data-dir.
	if strings.TrimSpace(opts.DataDir) != "" && os.Getenv("NEKTAR_FORCE_COMPANION") != "1" {
		return false
	}
	return true
}

func findLocalMemoryCompanionBinary(selfExe string) string {
	if envBin := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_BIN")); envBin != "" {
		cleanEnv := filepath.Clean(envBin)
		if info, err := os.Stat(cleanEnv); err == nil && !info.IsDir() { //nolint:gosec // operator-configured local companion binary path
			return cleanEnv
		}
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binName := "nektar-memory" + ext

	var candidates []string
	if selfExe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(selfExe), binName))
	}
	if runtime.GOOS == "windows" {
		if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
			candidates = append(candidates,
				filepath.Join(la, "nektar", binName),
				filepath.Join(la, "nektar-memory", binName),
			)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", binName))
	}
	candidates = append(candidates, "/usr/local/bin/"+binName)

	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		cleanCand := filepath.Clean(cand)
		if info, err := os.Stat(cleanCand); err == nil && !info.IsDir() { //nolint:gosec // fixed local binary installation directories
			return cleanCand
		}
	}
	if found, err := exec.LookPath("nektar-memory"); err == nil {
		return found
	}
	return ""
}

func probeCompanionHealth(ctx context.Context, baseURL string) bool {
	if !sysutil.IsLoopbackEndpointURL(baseURL) {
		return false
	}
	cli := &http.Client{Timeout: 600 * time.Millisecond}
	pCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := cli.Do(req) //nolint:gosec // verified loopback by core.IsLoopbackEndpointURL above
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// ensureMemoryCompanionDaemon auto-starts a co-installed `nektar-memory` daemon alongside `nektar up`
// so users experience a single unified "Nektar" engine without manually managing two ports/processes.
func ensureMemoryCompanionDaemon(ctx context.Context, selfExe string, info *server.DaemonInfo, opts backgroundDaemonOpts, noMemory bool) *companionDaemonStatus {
	if info == nil || !shouldManageCompanion(opts, noMemory) {
		return nil
	}
	addr := companionAddrForNetwork(info.Network)
	compURL := "http://" + addr
	if probeCompanionHealth(ctx, compURL) {
		return &companionDaemonStatus{Running: true, URL: compURL}
	}

	binPath := findLocalMemoryCompanionBinary(selfExe)
	if binPath == "" {
		return &companionDaemonStatus{Running: false, URL: compURL}
	}

	logPath := filepath.Join(info.DataDir, "companion.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // controlled data-dir companion log
	if err != nil {
		return &companionDaemonStatus{Running: false, URL: compURL, Binary: binPath}
	}
	_ = sysutil.HardenSecretFileACL(logPath)

	args := []string{"serve", "-addr", addr, "-judge-url", strings.TrimRight(info.URL, "/")}
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_JUDGE_GATE")) != "1" {
		args = append(args, "-require-judge-gate")
	}
	if protocol.NormalizeNetwork(info.Network) == "testnet" {
		args = append(args, "-testnet")
	}

	cmd := exec.CommandContext(context.WithoutCancel(ctx), binPath, args...) //nolint:gosec // verified local nektar-memory binary
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "NEKTAR_OPERATOR_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_API_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_DOCK_TOKEN=") ||
			strings.HasPrefix(kv, "NEKTAR_HTTP_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	if core.IsOfflineMode(info.DataDir) {
		env = append(env, "NEKTAR_OFFLINE=1")
	}
	if opRaw, rErr := os.ReadFile(filepath.Join(info.DataDir, "operator-token")); rErr == nil {
		if opTok := strings.TrimSpace(string(opRaw)); opTok != "" {
			env = append(env, "NEKTAR_JUDGE_TOKEN="+opTok)
		}
	} else if strings.TrimSpace(info.AuthToken) != "" {
		env = append(env, "NEKTAR_JUDGE_TOKEN="+strings.TrimSpace(info.AuthToken))
	}
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	detachCmd(cmd)
	if sErr := cmd.Start(); sErr != nil {
		_ = logFile.Close()
		return &companionDaemonStatus{Running: false, URL: compURL, Binary: binPath}
	}
	_ = logFile.Close()

	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		if pid > 0 {
			_ = os.WriteFile(companionPIDFilePath(info.DataDir), []byte(strconv.Itoa(pid)+"\n"), 0o600)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if probeCompanionHealth(ctx, compURL) {
			return &companionDaemonStatus{
				Running: true,
				Started: true,
				PID:     pid,
				URL:     compURL,
				Binary:  binPath,
			}
		}
		select {
		case <-ctx.Done():
			return &companionDaemonStatus{Running: false, PID: pid, URL: compURL, Binary: binPath}
		case <-time.After(100 * time.Millisecond):
		}
	}
	return &companionDaemonStatus{Running: false, PID: pid, URL: compURL, Binary: binPath}
}

func stopMemoryCompanionDaemon(dataDir string) int {
	if strings.TrimSpace(dataDir) == "" {
		return 0
	}
	pidPath := companionPIDFilePath(dataDir)
	raw, err := os.ReadFile(pidPath) //nolint:gosec // controlled data-dir pid file
	if err != nil {
		return 0
	}
	_ = os.Remove(pidPath)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 || !isPIDAlive(pid) {
		return 0
	}
	terminatePIDGracefully(pid)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && isPIDAlive(pid) {
		time.Sleep(80 * time.Millisecond)
	}
	if isPIDAlive(pid) {
		if p, fErr := os.FindProcess(pid); fErr == nil {
			_ = p.Kill()
		}
	}
	return pid
}
