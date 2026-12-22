package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDoctorAgentsCheckAndTop3Footer(t *testing.T) {
	now := time.Date(2026, 12, 21, 22, 0, 0, 0, time.UTC)
	yes := true

	clients := []companionDockClient{
		{ID: "claude", Label: "Claude Code", Docked: true, HooksEnabled: &yes, LastSeenAt: now.Add(-3 * time.Minute).UnixMilli()},
		{ID: "codex", Label: "Codex CLI", Docked: true, HooksEnabled: &yes, LastSeenAt: now.Add(-2 * time.Hour).UnixMilli()},
		{ID: "cursor", Label: "Cursor", Docked: true, HooksEnabled: &yes, LastSeenAt: 0},
		{ID: "claude-desktop", Label: "Claude Desktop", Docked: true, HooksEnabled: nil, LastSeenAt: 0},
		{ID: "goose", Label: "Goose", Docked: false, HooksEnabled: &yes, LastSeenAt: 0},
	}
	row, action, ok := buildDoctorAgentsCheck(clients, now)
	if !ok {
		t.Fatal("expected agents row")
	}
	if row["status"] != "green" || action != "" {
		t.Fatalf("expected green when active agents exist (other unseen hook clients noted calmly), got row=%+v action=%q", row, action)
	}
	detail, _ := row["detail"].(string)
	for _, want := range []string{"Claude Code: last hook 3m ago", "Codex CLI: last hook 2h ago", "not seen yet: Cursor"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("agents detail missing %q: %s", want, detail)
		}
	}
	for _, skip := range []string{"Claude Desktop", "Goose"} {
		if strings.Contains(detail, skip) {
			t.Fatalf("non-hook or un-docked client %s must not appear: %s", skip, detail)
		}
	}

	// Zero seen agents with a hook-enabled docked client -> amber with restart action.
	rowUnseen, actionUnseen, ok := buildDoctorAgentsCheck(clients[2:3], now)
	if !ok || rowUnseen["status"] != "amber" || !strings.Contains(actionUnseen, "Restart Cursor") {
		t.Fatalf("expected amber restart action for unseen-only Cursor, got row=%+v action=%q ok=%v", rowUnseen, actionUnseen, ok)
	}

	// Rendering through printDoctorHuman on []any containing map[string]any (including nil/empty entries) must never emit <nil>.
	amberOut := captureOutput(t, func() {
		printDoctorHuman(nil, map[string]any{
			"verdict": "amber",
			"network": "main",
			"checks":  []any{rowUnseen, map[string]any{}, nil},
		})
	})
	if strings.Contains(amberOut, "<nil>") || !strings.Contains(amberOut, "agents") || !strings.Contains(amberOut, "Most problems are one of these 3:") {
		t.Fatalf("unexpected amber doctor output:\n%s", amberOut)
	}
	greenOut := captureOutput(t, func() {
		printDoctorHuman(nil, map[string]any{
			"verdict": "green",
			"network": "main",
			"checks":  []any{row},
		})
	})
	if strings.Contains(greenOut, "<nil>") || strings.Contains(greenOut, "Most problems are one of these 3:") {
		t.Fatalf("unexpected green doctor output:\n%s", greenOut)
	}
}

func TestServeRefusesMalformedOperatorKey(t *testing.T) {
	privHex := strings.Repeat("ef", 32)
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", privHex)
	err := cmdServeWithContext(context.Background(), []string{"--network", "memory", "--data-dir", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "PRIVATE key") {
		t.Fatalf("expected serve to refuse private-key-shaped NEKTAR_OPERATOR_PUBKEY, got %v", err)
	}
	if strings.Contains(err.Error(), privHex) {
		t.Fatalf("serve error leaked raw private key value")
	}
}
