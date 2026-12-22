package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// gateTriggerCounter tracks aggregate allow/deny counts by rule category (zero raw commands,
// paths, or secrets logged — Hamel Husain Evals FAQ: monitor guardrail trigger rates to catch
// noisy false positives without leaking sensitive tool inputs).
type gateTriggerCounter struct {
	Category   string `json:"category"`
	Allowed    int64  `json:"allowed"`
	Blocked    int64  `json:"blocked"`
	LastAtUnix int64  `json:"lastAtUnix"`
}

type gateTriggerFile struct {
	UpdatedUnix int64                         `json:"updatedUnix"`
	Counters    map[string]gateTriggerCounter `json:"counters"`
}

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

func classifyGateTriggerCategory(allow bool, reason string) string {
	low := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(low, "self-protection"):
		return "self_protection_fence"
	case strings.Contains(low, "freeze"):
		return "path_freeze"
	case strings.Contains(low, "tdd"):
		return "tdd_gate"
	case strings.Contains(low, "require-verify"):
		return "require_verify_gate"
	case strings.Contains(low, "denied by law book") || strings.Contains(low, "forbid"):
		return "lawbook_denied"
	case strings.Contains(low, "unprovable"):
		if allow {
			return "unprovable_allowed_guardrail"
		}
		return "unprovable_blocked_strict"
	case strings.Contains(low, "malformed") || strings.Contains(low, "empty pretooluse"):
		return "malformed_input"
	case strings.Contains(low, "credential") || strings.Contains(low, "unreachable") || strings.Contains(low, "no judge server"):
		return "judge_unavailable"
	case allow:
		return "lawbook_proven"
	default:
		return "other_blocked"
	}
}

func recordGateTrigger(allow bool, reason string) {
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_GATE_LOG")) == "1" {
		return
	}
	p := gateTriggerFilePath()
	if p == "" {
		return
	}
	cat := classifyGateTriggerCategory(allow, reason)
	now := time.Now().Unix()

	gateTriggerMu.Lock()
	defer gateTriggerMu.Unlock()

	data := gateTriggerFile{Counters: make(map[string]gateTriggerCounter)}
	if raw, err := os.ReadFile(filepath.Clean(p)); err == nil { //nolint:gosec // local ~/.nektar/gate-triggers.json stats file
		_ = json.Unmarshal(raw, &data)
		if data.Counters == nil {
			data.Counters = make(map[string]gateTriggerCounter)
		}
	}
	cur := data.Counters[cat]
	cur.Category = cat
	if allow {
		cur.Allowed++
	} else {
		cur.Blocked++
	}
	cur.LastAtUnix = now
	data.Counters[cat] = cur
	data.UpdatedUnix = now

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

func loadGateTriggerSummary() []gateTriggerCounter {
	p := gateTriggerFilePath()
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // local ~/.nektar/gate-triggers.json stats file
	if err != nil {
		return nil
	}
	var data gateTriggerFile
	if json.Unmarshal(raw, &data) != nil || len(data.Counters) == 0 {
		return nil
	}
	out := make([]gateTriggerCounter, 0, len(data.Counters))
	for _, c := range data.Counters {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		ti := out[i].Blocked + out[i].Allowed
		tj := out[j].Blocked + out[j].Allowed
		if out[i].Blocked != out[j].Blocked {
			return out[i].Blocked > out[j].Blocked
		}
		if ti != tj {
			return ti > tj
		}
		return out[i].Category < out[j].Category
	})
	return out
}

func printGateTriggerSummary(list []gateTriggerCounter) {
	if len(list) == 0 {
		fmt.Println("No guardrail triggers recorded yet.")
		return
	}
	var totalAllow, totalBlock int64
	for _, c := range list {
		totalAllow += c.Allowed
		totalBlock += c.Blocked
	}
	fmt.Printf("Guardrail trigger summary (%d allowed · %d blocked; no raw commands logged):\n", totalAllow, totalBlock)
	for _, c := range list {
		fmt.Printf("  %-28s allowed=%-5d blocked=%d\n", c.Category, c.Allowed, c.Blocked)
	}
}
