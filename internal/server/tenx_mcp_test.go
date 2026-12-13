package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestNonceGuardedSpendApprovalAndKillSwitch(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	app, err := NewApp(mem, Config{DataDir: t.TempDir(), OperatorToken: "op-tok", APIToken: "ag-tok"})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	tb := app.Toolbox()

	// 1. Seed a pending ApprovalRecord.
	if err := db.SaveApproval(store.ApprovalRecord{
		ID:           "appr-10x-1",
		DealID:       "deal-10x-1",
		Reason:       "exceeds RequireApprovalAboveSats",
		MaxExtraSats: 750,
		Status:       "pending",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		CreatedAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Calling _app_decide_approval without UI_CAP_TOKEN MUST fail closed!
	if _, err := tb.ExecDecideApproval(ctx, DecideApprovalInput{
		ApprovalID: "appr-10x-1",
		Approve:    true,
	}); err == nil {
		t.Fatal("expected unauthenticated _app_decide_approval to be rejected")
	}

	// 3. Valid capability token approves pending approval cleanly!
	capTok := tb.MintUIApprovalCapabilityToken()
	res, err := tb.ExecDecideApproval(ctx, DecideApprovalInput{
		ApprovalID: "appr-10x-1",
		Approve:    true,
		UICapToken: capTok,
	})
	if err != nil || res["ok"] != true {
		t.Fatalf("expected capability-token approval to succeed, got res=%+v err=%v", res, err)
	}
	pending, err := db.ListPendingApprovals()
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending approvals after approve, got %d err=%v", len(pending), err)
	}

	// 4. Capability token toggles SpendGuard kill switch & reflects in ExecWalletStatus + ExecListApprovals.
	engaged := true
	if _, err := tb.ExecDecideApproval(ctx, DecideApprovalInput{
		SetKillSwitch: &engaged,
		UICapToken:    capTok,
	}); err != nil {
		t.Fatalf("SetKillSwitch(true): %v", err)
	}
	ws := tb.ExecWalletStatus(ctx)
	if ws["killSwitch"] != true {
		t.Fatalf("expected ExecWalletStatus killSwitch=true, got %+v", ws)
	}
	if _, err := json.Marshal(ws); err != nil {
		t.Fatalf("ExecWalletStatus JSON: %v", err)
	}
	apprSnap, err := tb.ExecListApprovals(ctx)
	if err != nil || apprSnap["killSwitch"] != true {
		t.Fatalf("expected ExecListApprovals killSwitch=true, got %+v err=%v", apprSnap, err)
	}
}
