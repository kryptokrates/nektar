package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
)

func isStdoutTTY() bool {
	if os.Getenv("NEKTAR_FORCE_TTY") == "1" {
		return true
	}
	if os.Getenv("NEKTAR_NO_TTY") == "1" {
		return false
	}
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

type companionImpactSnapshot struct {
	TotalSessions       int    `json:"totalSessions"`
	VerifiedTotal       int    `json:"verifiedTotal"`
	VerifiedToday       int    `json:"verifiedToday"`
	DiscardedToday      int    `json:"discardedToday"`
	TotalReuses         int    `json:"totalReuses"`
	EstimatedSavedSteps int    `json:"estimatedSavedSteps"`
	LatestTitle         string `json:"latestTitle"`
}

type companionUndoSnapshot struct {
	ID           string `json:"id"`
	RemainingSec int    `json:"remainingSec"`
}

func readCompanionBearerToken(netName string) string {
	for _, k := range []string{"NEKTAR_MEMORY_TOKEN", "NEKTAR_HTTP_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	home, _ := os.UserHomeDir()
	sub := "main"
	if strings.EqualFold(strings.TrimSpace(netName), "testnet") {
		sub = "test"
	} else if strings.EqualFold(strings.TrimSpace(netName), "regtest") {
		sub = "regtest"
	}
	raw, err := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")) //nolint:gosec // standard local companion token path
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func fetchCompanionPulse(ctx context.Context, netName string) (running bool, stats *companionImpactSnapshot, undo []companionUndoSnapshot) {
	baseURL := "http://" + companionAddrForNetwork(netName)
	if !core.IsLoopbackEndpointURL(baseURL) || !probeCompanionHealth(ctx, baseURL) {
		return false, nil, nil
	}
	tok := readCompanionBearerToken(netName)
	hc := &http.Client{Timeout: 600 * time.Millisecond}
	getJSON := func(path string, dst any) {
		pCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		defer cancel()
		req, err := http.NewRequestWithContext(pCtx, http.MethodGet, baseURL+path, nil)
		if err != nil {
			return
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := hc.Do(req) //nolint:gosec // verified loopback by core.IsLoopbackEndpointURL above
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			_ = json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(dst)
		}
	}
	var stWrap struct {
		Stats *companionImpactSnapshot `json:"stats"`
	}
	getJSON("/v1/stats/impact", &stWrap)

	var grWrap struct {
		Items []companionUndoSnapshot `json:"items"`
	}
	getJSON("/v1/grace", &grWrap)
	return true, stWrap.Stats, grWrap.Items
}

func formatPulseCountdown(sec int) string {
	if sec <= 0 {
		return "0s left"
	}
	m := sec / 60
	s := sec % 60
	if m > 0 {
		return fmt.Sprintf("%dm %02ds left", m, s)
	}
	return fmt.Sprintf("%ds left", s)
}

// cmdPulse renders the calm, unified Brain + Shield live dashboard when a human types bare `nektar` in a TTY.
func cmdPulse() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	effNet := core.ResolveEffectiveNetwork("", "")
	judgeInfo, judgeUp := detectDaemon("", effNet)
	if judgeUp && judgeInfo != nil && judgeInfo.Network != "" {
		effNet = judgeInfo.Network
	}
	memUp, stats, pendingUndo := fetchCompanionPulse(ctx, effNet)
	armedClients := detectArmedGateClients("")

	var engineParts []string
	if judgeUp && judgeInfo != nil {
		engineParts = append(engineParts, "Shield "+strings.TrimPrefix(judgeInfo.URL, "http://"))
	}
	if memUp {
		engineParts = append(engineParts, "Memory "+companionAddrForNetwork(effNet))
	}
	engineState := "idle (run `nektar setup` to connect your coding agents)"
	if len(engineParts) > 0 {
		engineState = "active (" + strings.Join(engineParts, " · ") + ")"
	}

	fmt.Printf("nektar v%s · %s\n\n", buildinfo.CleanVersion(), engineState)

	if len(armedClients) > 0 {
		fmt.Printf("  Shield   : ARMED (%s) -> nektar rules\n", strings.Join(armedClients, ", "))
	} else {
		fmt.Println("  Shield   : unarmed -> run `nektar protect` to block rm -rf, force-push & secret leaks")
	}

	if stats == nil || stats.TotalSessions == 0 {
		if memUp {
			fmt.Println("  Memory   : ready — verified fixes auto-save as your agents work")
		} else {
			fmt.Println("  Memory   : ready for first task -> try `nektar demo -open`")
		}
	} else {
		fmt.Printf("  Memory   : %d verified fix(es) today · %d dead-end(s) filtered (%d total)\n",
			stats.VerifiedToday, stats.DiscardedToday, stats.VerifiedTotal)
		if stats.TotalReuses > 0 {
			fmt.Printf("  Reused   : %d× across agents (~%d steps saved)\n", stats.TotalReuses, stats.EstimatedSavedSteps)
		}
		if len(pendingUndo) > 0 {
			fmt.Printf("  Undo     : %d recent save (%s) -> nektar undo\n",
				len(pendingUndo), formatPulseCountdown(pendingUndo[0].RemainingSec))
		}
		if stats.LatestTitle != "" {
			title := stats.LatestTitle
			if len(title) > 56 {
				title = title[:53] + "..."
			}
			fmt.Printf("  Latest   : %q -> nektar share -open\n", title)
		}
	}

	fmt.Println("\nCommands: nektar setup · nektar protect · nektar rules · nektar share -open · nektar --help")
	return nil
}
