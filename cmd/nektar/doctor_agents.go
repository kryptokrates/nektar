package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

type companionDockClient struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Tier         string `json:"tier"`
	Docked       bool   `json:"docked"`
	Health       string `json:"health"`
	HooksEnabled *bool  `json:"hooksEnabled"`
	LastSeenAt   int64  `json:"lastSeenAt"`
	Calls        int64  `json:"calls"`
}

func readEnvOrEmpty(key string) string {
	return os.Getenv(key)
}

func formatAgeShort(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func buildDoctorAgentsCheck(clients []companionDockClient, now time.Time) (row map[string]any, action string, ok bool) {
	type seenEntry struct {
		label      string
		lastSeenAt int64
	}
	var seen []seenEntry
	var unseenLabels []string
	for _, c := range clients {
		if !c.Docked {
			continue
		}
		label := strings.TrimSpace(c.Label)
		if label == "" {
			label = c.ID
		}
		if c.LastSeenAt > 0 {
			seen = append(seen, seenEntry{label: label, lastSeenAt: c.LastSeenAt})
			continue
		}
		// Only expect automatic hook signals from clients that actually have hooks enabled.
		if c.HooksEnabled != nil && *c.HooksEnabled {
			unseenLabels = append(unseenLabels, label)
		}
	}
	if len(seen) == 0 && len(unseenLabels) == 0 {
		return nil, "", false
	}
	sort.Slice(seen, func(i, j int) bool {
		return seen[i].lastSeenAt > seen[j].lastSeenAt
	})
	seenParts := make([]string, 0, len(seen))
	for _, s := range seen {
		age := now.Sub(time.UnixMilli(s.lastSeenAt))
		if age < 0 {
			age = 0
		}
		seenParts = append(seenParts, fmt.Sprintf("%s: last hook %s ago", s.label, formatAgeShort(age)))
	}

	status := "green"
	var detail string
	if len(seenParts) > 0 {
		detail = strings.Join(seenParts, " · ")
		if len(unseenLabels) > 0 {
			detail += fmt.Sprintf(" (not seen yet: %s)", strings.Join(unseenLabels, ", "))
		}
	} else {
		status = "amber"
		detail = fmt.Sprintf("configured but never seen: %s", strings.Join(unseenLabels, ", "))
		action = fmt.Sprintf("Restart %s once so hooks start firing (see \"agents\" below).", strings.Join(unseenLabels, ", "))
	}
	return map[string]any{
		"name":   "agents",
		"status": status,
		"detail": detail,
	}, action, true
}

func fetchCompanionAgentCheck(ctx context.Context, netName string) (map[string]any, string, bool) {
	if core.NormalizeNetwork(netName) == "memory" || strings.TrimSpace(readEnvOrEmpty("NEKTAR_NO_MEMORY")) == "1" || strings.TrimSpace(readEnvOrEmpty("NEKTAR_NO_COMPANION")) == "1" {
		return nil, "", false
	}
	baseURL := "http://" + companionAddrForNetwork(netName)
	if !core.IsLoopbackEndpointURL(baseURL) || !probeCompanionHealth(ctx, baseURL) {
		return nil, "", false
	}
	pCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, baseURL+"/v1/dock/clients", nil)
	if err != nil {
		return nil, "", false
	}
	if tok := readCompanionBearerToken(netName); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := hc.Do(req) //nolint:gosec // verified loopback URL above
	if err != nil {
		return nil, "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", false
	}
	var wrap struct {
		Clients []companionDockClient `json:"clients"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&wrap); err != nil {
		return nil, "", false
	}
	return buildDoctorAgentsCheck(wrap.Clients, time.Now())
}

func mergeDoctorAgentCheck(raw any, netName string) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	row, action, found := fetchCompanionAgentCheck(ctx, netName)
	if !found {
		return
	}
	switch existing := m["checks"].(type) {
	case []any:
		m["checks"] = append(existing, row)
	case []map[string]any:
		m["checks"] = append(existing, row)
	default:
		if rawJSON, err := json.Marshal(existing); err == nil {
			var list []any
			if json.Unmarshal(rawJSON, &list) == nil {
				m["checks"] = append(list, row)
			}
		}
	}
	if action != "" {
		switch steps := m["nextSteps"].(type) {
		case []any:
			m["nextSteps"] = append(steps, action)
		case []string:
			m["nextSteps"] = append(steps, action)
		default:
			m["nextSteps"] = []string{action}
		}
	}
	if st, _ := row["status"].(string); st == "amber" {
		if v, _ := m["verdict"].(string); v == "green" || v == "" {
			m["verdict"] = "amber"
			m["trafficLight"] = "WARN"
		}
	}
}
