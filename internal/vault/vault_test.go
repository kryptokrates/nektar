package vault

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
)

func TestVaultCreateDuplicateIDRejected(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory"})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	defer port.Close()
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatalf("memengine.New: %v", err)
	}
	defer eng.Close()

	agentPort, err := chain.Open(ctx, chain.Config{Network: "memory"})
	if err != nil {
		t.Fatalf("chain.Open agent: %v", err)
	}
	defer agentPort.Close()
	pub, err := agentPort.SigningPubKey(ctx)
	if err != nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	mgr := New(eng)
	in := CreateInput{
		ID:          "vault-dup-1",
		Shard:       "treasury",
		AgentPubHex: hex.EncodeToString(pub.Compressed()),
		DepositSats: 2000,
	}
	if _, err := mgr.CreateAndFund(ctx, in); err != nil {
		t.Fatalf("CreateAndFund #1: %v", err)
	}
	if _, err := mgr.CreateAndFund(ctx, in); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected duplicate vault ID rejection, got: %v", err)
	}
}
