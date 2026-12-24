package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
)

type gateTriggerCounter = cli.GateTriggerCounter

func daemonJudgeJSON(method, path string, in, out any) bool {
	info, ok := detectDaemon("", "")
	if !ok || info == nil {
		return false
	}
	return cli.DaemonJudgeJSON(info.URL, resolveLiveOperatorToken(info), method, path, in, out)
}

func recordGateTrigger(harness string, allow bool, reason, receiptTok string) {
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_GATE_LOG")) == "1" {
		return
	}
	_ = daemonJudgeJSON("POST", "/v1/gate/events", map[string]any{
		"atUnix": time.Now().Unix(), "agent": harness, "allow": allow,
		"reason": reason, "receipt": receiptTok,
	}, nil)
}

// loadDaemonGateTriggerFile replays secret-free gate decision fragments from GET /v1/gate/events
// (zero local gate-triggers.json spool file).
func loadDaemonGateTriggerFile(dataDir, netFlag string) cli.GateTriggerFile {
	data := cli.GateTriggerFile{Counters: make(map[string]cli.GateTriggerCounter)}
	info, ok := detectDaemon(dataDir, netFlag)
	if !ok || info == nil {
		return data
	}
	evs, fetched := cli.FetchDaemonGateEvents(info.URL, resolveLiveOperatorToken(info))
	if !fetched {
		return data
	}
	for _, e := range evs {
		cli.AppendGateDecision(&data, e.AtUnix, e.Agent, e.Allow, e.Reason, e.Receipt)
	}
	return data
}

func loadGateTriggerSummary() []gateTriggerCounter {
	return cli.SortedGateCounters(loadDaemonGateTriggerFile("", "").Counters)
}
func printGateTriggerSummary(d cli.GateTriggerFile) { fmt.Print(cli.FormatGateTriggerReport(d, 20)) }
