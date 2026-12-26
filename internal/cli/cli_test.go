package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestCobraNounVerbTreeAndHiddenCompatAliases(t *testing.T) {
	var called string
	var gotArgs []string
	rec := func(name string) CommandFunc {
		return func(args []string) error {
			called = name
			gotArgs = append([]string(nil), args...)
			return nil
		}
	}

	h := Handlers{
		IsTTY:       func() bool { return false },
		Setup:       rec("setup"),
		Up:          rec("up"),
		Down:        rec("down"),
		Status:      rec("status"),
		Ask:         rec("ask"),
		Remember:    rec("remember"),
		Verify:      rec("verify"),
		Protect:     rec("protect"),
		Rules:       rec("rules"),
		Demo:        rec("demo"),
		Handoff:     rec("handoff"),
		Share:       rec("share"),
		Adopt:       rec("adopt"),
		Undo:        rec("undo"),
		Serve:       rec("serve"),
		Assert:      rec("assert"),
		Rule:        rec("rule"),
		Policy:      rec("policy"),
		Clearance:   rec("clearance"),
		Adjudicate:  rec("adjudicate"),
		Gate:        rec("gate"),
		Ledger:      rec("ledger"),
		Eval:        rec("eval"),
		Retract:     rec("retract"),
		Wallet:      rec("wallet"),
		Sync:        rec("sync"),
		Ingest:      rec("ingest"),
		Materialize: rec("materialize"),
		Market:      rec("market"),
		Trace:       rec("trace"),
		Doctor:      rec("doctor"),
		Hub:         rec("hub"),
		Handle:      rec("handle"),
		Ops:         rec("ops"),
		MCP:         rec("mcp"),
		Service:     rec("service"),
		Version:     rec("version"),
		AgentsList:  rec("agents_list"),
		PrintMode: func(opts RootOptions) error {
			called = "print"
			gotArgs = opts.Args
			return nil
		},
	}

	cases := []struct {
		argv     []string
		wantCall string
		wantArg0 string
	}{
		{[]string{"brain", "ask", "oauth"}, "ask", "oauth"},
		{[]string{"brain", "undo"}, "undo", ""},
		{[]string{"memory", "market", "discover", "sqlite"}, "market", "discover"},
		{[]string{"market", "history"}, "market", "history"},
		{[]string{"rules", "protect", "--pack", "soul_baseline"}, "protect", "--pack"},
		{[]string{"rules", "test", "git push --force"}, "protect", "--test"},
		{[]string{"rules", "packs"}, "rules", "--packs"},
		{[]string{"rules", "assert", "-shard", "finance"}, "assert", "-shard"},
		{[]string{"receipts", "verify", "-offline"}, "verify", "-offline"},
		{[]string{"receipts", "traces"}, "trace", ""},
		{[]string{"receipts", "ledger", "export"}, "ledger", "export"},
		// Hidden backward-compat workspace aliases (`proofs`, `history`).
		{[]string{"proofs", "verify", "-offline"}, "verify", "-offline"},
		{[]string{"history", "traces"}, "trace", ""},
		{[]string{"agents"}, "agents_list", ""},
		{[]string{"agents", "setup", "claude"}, "setup", "claude"},
		{[]string{"system", "sync", "status"}, "sync", "status"},
		{[]string{"system", "backup", "status"}, "ops", "backup"},
		// Hidden backward-compat flat aliases + single-dash flags.
		{[]string{"assert", "-shard", "finance", "-atom", "a(1)"}, "assert", "-shard"},
		{[]string{"gate", "snippet", "claude"}, "gate", "snippet"},
		{[]string{"mcp"}, "mcp", ""},
		{[]string{"protect", "-pack", "soul_baseline"}, "protect", "-pack"},
		{[]string{"-p", "oauth", "mutex"}, "print", "oauth"},
	}

	for _, tc := range cases {
		called = ""
		gotArgs = nil
		root := NewRootCmd("1.3.0-rc.2", h)
		root.SetArgs(tc.argv)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		if err := root.Execute(); err != nil {
			t.Fatalf("argv %v failed: %v", tc.argv, err)
		}
		if called != tc.wantCall {
			t.Fatalf("argv %v dispatched %q, want %q", tc.argv, called, tc.wantCall)
		}
		if tc.wantArg0 != "" && (len(gotArgs) == 0 || gotArgs[0] != tc.wantArg0) {
			t.Fatalf("argv %v args=%v, want arg0=%q", tc.argv, gotArgs, tc.wantArg0)
		}
	}

	// Deleted command `ui` MUST return ExitError{Code: 2}.
	root := NewRootCmd("1.3.0-rc.2", h)
	root.SetArgs([]string{"ui"})
	err := root.Execute()
	var exitErr ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) for deleted `ui`, got %v", err)
	}

	// Typo `statuz` returns ExitError(2) with `Did you mean:` suggestion.
	root = NewRootCmd("1.3.0-rc.2", h)
	root.SetArgs([]string{"statuz"})
	err = root.Execute()
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(exitErr.Msg, "status") {
		t.Fatalf("expected Did-you-mean suggestion for `statuz`, got %v", err)
	}

	// Shell completion works cleanly.
	var compOut bytes.Buffer
	root = NewRootCmd("1.3.0-rc.2", h)
	root.SetOut(&compOut)
	root.SetArgs([]string{"system", "completion", "powershell"})
	if err := root.Execute(); err != nil {
		t.Fatalf("completion powershell failed: %v", err)
	}
	if !strings.Contains(compOut.String(), "Register-ArgumentCompleter") {
		t.Fatalf("expected PowerShell completer output, got %q", compOut.String()[:min(len(compOut.String()), 120)])
	}
}

func TestQuietSteveJobsOutputDiet(t *testing.T) {
	upQuiet := FormatUpSummary(UpSummary{
		Version:          "1.3.0-rc.2",
		Network:          "main",
		PID:              40060,
		ElapsedMs:        240,
		RulesURL:         "http://127.0.0.1:18420",
		BrainURL:         "http://127.0.0.1:18422",
		BrainRunning:     true,
		ArmedClients:     []string{"Claude Code", "Cursor"},
		WalletAddr:   "165WeUdaAMerFHVxGhionYH6aKkWS3m19W",
		BalanceSats:  0,
	}, false)

	for _, banned := range []string{"165WeUda", "BRC-100", "0 sats", "BSV Desktop", "-ledger", "Immune-System", "40060", "18420"} {
		if strings.Contains(upQuiet, banned) {
			t.Errorf("quiet `nektar up` leaked technical/crypto noise %q:\n%s", banned, upQuiet)
		}
	}
	if !strings.Contains(upQuiet, "Memory · Rules · 2 agents protected") {
		t.Errorf("unexpected quiet up output:\n%s", upQuiet)
	}

	upVerbose := FormatUpSummary(UpSummary{
		Version:      "1.3.0-rc.2",
		Network:      "main",
		PID:          40060,
		ElapsedMs:    240,
		RulesURL:     "http://127.0.0.1:18420",
		BrainURL:     "http://127.0.0.1:18422",
		BrainRunning: true,
	}, true)
	if !strings.Contains(upVerbose, "127.0.0.1:18420") || !strings.Contains(upVerbose, "pid 40060") {
		t.Errorf("expected verbose up output to include endpoint & PID:\n%s", upVerbose)
	}

	stQuiet := FormatStatusSummary(StatusSummary{
		Running:      true,
		Network:      "main",
		Mode:         "Guardrail",
		Space:        "nektar",
		AgentPulse:   "Claude Code: last hook 2m ago",
		Blocked24h:   2,
		RulesURL:     "http://127.0.0.1:18420",
		PID:          40060,
		BrainDetail:  "12 spaces · 0 drifted",
		ArmedClients: []string{"Claude Code"},
		IdentityPub:  "02abcdef",
		PolicyHash:   "deadbeef",
		WalletAddr:   "165WeUda",
		BalanceSats:  "0",
	}, false)
	for _, banned := range []string{"02abcdef", "deadbeef", "165WeUda", "0-sat", "18420", "(main"} {
		if strings.Contains(stQuiet, banned) {
			t.Errorf("quiet `nektar status` leaked verbose/crypto field %q:\n%s", banned, stQuiet)
		}
	}
	for _, want := range []string{"nektar (this repo)", "Claude Code: last hook 2m ago", "2 blocked total", "budget <140 ms · 9 MCP tools"} {
		if !strings.Contains(stQuiet, want) {
			t.Errorf("expected quiet `nektar status` 6-line Now glance card to contain %q:\n%s", want, stQuiet)
		}
	}

	var helpBuf bytes.Buffer
	PrintUsage(&helpBuf, "1.3.0-rc.2")
	helpText := helpBuf.String()
	if !strings.Contains(helpText, "1-3 views (Now · Memory · Rules)") {
		t.Errorf("expected 3-view footer in `nektar --help`, got:\n%s", helpText)
	}
	for _, demoted := range []string{"\n  receipts ", "\n  agents ", "\n  wallet "} {
		if strings.Contains(helpText, demoted) {
			t.Errorf("default `nektar --help` should not surface demoted workspace %q:\n%s", demoted, helpText)
		}
	}

	marketText := FormatMarketOverview(true, "main", map[string]any{
		"metrics": map[string]any{
			"earnedSats":     uint64(1250),
			"spentSats":      uint64(300),
			"feesSats":       uint64(12),
			"activeListings": 1,
			"activeHubs":     2,
			"allHubsAgree":   true,
		},
		"published": []any{
			map[string]any{
				"offerId":       "offer_nektar_42",
				"title":         "SQLite WAL busy_timeout fix",
				"priceSats":     uint64(250),
				"fragments":     []any{map[string]any{"ref": "nektar#42"}},
				"confirmedHubs": []any{"https://overlay.nektar.run"},
				"soldCount":     5,
				"earnedSats":    uint64(1250),
				"status":        "active",
			},
		},
		"history": []any{
			map[string]any{
				"direction":          "in",
				"headline":           "Sold nektar#42",
				"counterpartyHandle": "alice@nektar.run",
				"grossSats":          uint64(250),
				"feeSats":            uint64(1),
				"netSats":            uint64(249),
				"status":             "settled",
			},
		},
	})
	for _, want := range []string{
		"Memory Fragment Marketplace",
		"+1250 sats earned",
		"Context & Vault ([!LOCK] / bsecret://) never leave this machine",
		"SQLite WAL busy_timeout fix (nektar#42)",
		"Where the Money Went",
		"alice@nektar.run",
	} {
		if !strings.Contains(marketText, want) {
			t.Errorf("expected FormatMarketOverview to contain %q:\n%s", want, marketText)
		}
	}
}
