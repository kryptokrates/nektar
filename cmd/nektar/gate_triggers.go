package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
)

type gateTriggerCounter = cli.GateTriggerCounter

var gateTriggerMu sync.Mutex

func daemonJudgeJSON(method, path string, in, out any) bool {
	info, ok := detectDaemon("", "")
	if !ok || info == nil {
		return false
	}
	return cli.DaemonJudgeJSON(info.URL, resolveLiveOperatorToken(info), method, path, in, out)
}

func gateTriggerFilePath() string {
	if explicit := strings.TrimSpace(os.Getenv("NEKTAR_GATE_TRIGGERS_FILE")); explicit != "" {
		return explicit
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".nektar", "gate-triggers.json")
	}
	return ""
}

func recordGateTrigger(harness string, allow bool, reason, receiptTok string) {
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_GATE_LOG")) == "1" {
		return
	}
	if daemonJudgeJSON("POST", "/v1/gate/events", map[string]any{
		"atUnix": time.Now().Unix(), "agent": harness, "allow": allow,
		"reason": reason, "receipt": receiptTok,
	}, nil) {
		return
	}
	p := gateTriggerFilePath()
	if p == "" {
		return
	}
	gateTriggerMu.Lock()
	defer gateTriggerMu.Unlock()
	data := cli.LoadGateTriggerFile(p)
	cli.AppendGateDecision(&data, time.Now().Unix(), harness, allow, reason, receiptTok)
	_ = cli.SaveAtomicJSON(p, "gate-triggers-*.tmp", data)
}

func loadGateTriggerFile() cli.GateTriggerFile {
	p := gateTriggerFilePath()
	if p == "" {
		return cli.GateTriggerFile{}
	}
	gateTriggerMu.Lock()
	defer gateTriggerMu.Unlock()
	return cli.LoadGateTriggerFile(p)
}
func loadGateTriggerSummary() []gateTriggerCounter {
	return cli.SortedGateCounters(loadGateTriggerFile().Counters)
}
func printGateTriggerSummary(d cli.GateTriggerFile) { fmt.Print(cli.FormatGateTriggerReport(d, 20)) }
