package judge_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestGlassWallDisciplineAndGateReplayFromFragments(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gw.sqlite")
	chainDir := filepath.Join(tmp, "chain")

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: chainDir})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatal(err)
	}

	cfg := glasswall.NewDefaultConfig()
	if err := cfg.SetMode("claude", "proj", glasswall.ModeStrict); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetLearn("claude", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveGlassWallConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDisciplineConfig(ctx, judge.DisciplineConfig{RequireVerify: true, TDD: true, FreezePaths: []string{"internal/core"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordGlassWallLearned(ctx, glasswall.LearnedEntry{Agent: "claude", Space: "proj", ToolClass: "shell", Prefix: "go test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecordGateDecision(ctx, judge.GateDecisionEvent{Agent: "claude", Allow: false, Reason: "blocked rm -rf", Space: "proj"}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	_ = port.Close()
	_ = db.Close()

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	port2, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: chainDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port2.Close() }()
	svc2, err := judge.New(db2, port2, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	gotCfg := svc2.LoadGlassWallConfig()
	if glasswall.ResolveEffectiveMode(gotCfg, "claude", "proj", "", false) != glasswall.ModeStrict || !gotCfg.IsLearnEnabled("claude") {
		t.Fatalf("glass-wall config replay mismatch: %+v", gotCfg)
	}
	gotDisc := svc2.LoadDisciplineConfig()
	if !gotDisc.RequireVerify || !gotDisc.TDD || len(gotDisc.FreezePaths) != 1 || gotDisc.FreezePaths[0] != "internal/core" {
		t.Fatalf("discipline replay mismatch: %+v", gotDisc)
	}
	if learned := svc2.ListGlassWallLearned("claude", "proj"); len(learned) != 1 || learned[0].Prefix != "go test" {
		t.Fatalf("learned replay mismatch: %+v", learned)
	}
	if evs := svc2.ListGateDecisions(10); len(evs) != 1 || evs[0].Allow || evs[0].Seq == 0 || len(evs[0].HDP) != 64 {
		t.Fatalf("gate decision replay mismatch: %+v", evs)
	}
	if err := svc2.ClearGlassWallLearned(ctx, "claude", []string{"go test"}); err != nil {
		t.Fatal(err)
	}
	if learned := svc2.ListGlassWallLearned("claude", "proj"); len(learned) != 0 {
		t.Fatalf("expected learned prefix retracted, got %+v", learned)
	}
}
