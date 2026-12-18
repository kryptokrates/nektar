package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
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

	// 2. Calling ExecDecideApproval without operator auth MUST fail closed!
	if _, err := tb.ExecDecideApproval(ctx, DecideApprovalInput{
		ApprovalID: "appr-10x-1",
		Approve:    true,
	}); err == nil {
		t.Fatal("expected unauthenticated ExecDecideApproval to be rejected")
	}

	// 3. Verified operator context approves pending approval cleanly!
	opCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: true})
	res, err := tb.ExecDecideApproval(opCtx, DecideApprovalInput{
		ApprovalID: "appr-10x-1",
		Approve:    true,
	})
	if err != nil || res["ok"] != true {
		t.Fatalf("expected operator approval to succeed, got res=%+v err=%v", res, err)
	}
	pending, err := db.ListPendingApprovals()
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending approvals after approve, got %d err=%v", len(pending), err)
	}

	// 4. Verified operator toggles SpendGuard kill switch & reflects in ExecWalletStatus + ExecListApprovals.
	engaged := true
	if _, err := tb.ExecDecideApproval(opCtx, DecideApprovalInput{
		SetKillSwitch: &engaged,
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
