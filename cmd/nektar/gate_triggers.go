package main

import (
	"encoding/json"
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

func gateTriggerFilePath() string {
	if explicit := strings.TrimSpace(os.Getenv("NEKTAR_GATE_TRIGGERS_FILE")); explicit != "" {
		return explicit
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".nektar", "gate-triggers.json")
}

func recordGateTrigger(harness string, allow bool, reason, receiptTok string) {
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_GATE_LOG")) == "1" {
		return
	}
	p := gateTriggerFilePath()
	if p == "" {
		return
	}
	gateTriggerMu.Lock()
	defer gateTriggerMu.Unlock()

	data := loadGateTriggerFileUnlocked(p)
	cli.AppendGateDecision(&data, time.Now().Unix(), harness, allow, reason, receiptTok)

	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o600); err != nil { //nolint:gosec // local stats file
		return
	}
	_ = os.Rename(tmp, p)
}

func loadGateTriggerFileUnlocked(p string) cli.GateTriggerFile {
	data := cli.GateTriggerFile{Counters: make(map[string]cli.GateTriggerCounter)}
	if raw, err := os.ReadFile(filepath.Clean(p)); err == nil { //nolint:gosec // local ~/.nektar/gate-triggers.json stats file
		_ = json.Unmarshal(raw, &data)
		if data.Counters == nil {
			data.Counters = make(map[string]cli.GateTriggerCounter)
		}
	}
	return data
}

func loadGateTriggerFile() cli.GateTriggerFile {
	p := gateTriggerFilePath()
	if p == "" {
		return cli.GateTriggerFile{}
	}
	gateTriggerMu.Lock()
	defer gateTriggerMu.Unlock()
	return loadGateTriggerFileUnlocked(p)
}

func loadGateTriggerSummary() []gateTriggerCounter {
	return cli.SortedGateCounters(loadGateTriggerFile().Counters)
}

func printGateTriggerSummary(data cli.GateTriggerFile) {
	fmt.Print(cli.FormatGateTriggerReport(data, 20))
}
