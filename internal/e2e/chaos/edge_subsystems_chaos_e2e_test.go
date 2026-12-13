package chaos_test

import (
	"context"
	"crypto/sha256"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
)

func TestEdgeSubsystemsLatticeAndBsecretChaosE2E(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	t.Run("LatticeCrossAgentClearanceAndEpochForwardSecrecy", func(t *testing.T) {
		mgr := lattice.NewManager(func(_ context.Context, shard string, epoch uint64) ([32]byte, error) {
			var out [32]byte
			copy(out[:], core.DSHA256(core.Concat([]byte("e2e-lattice-root"), core.Field([]byte(shard)), core.U64LE(epoch))))
			return out, nil
		})
		if err := mgr.SetDomainHierarchy("sec", []lattice.DomainEdge{
			{Parent: "exec", Child: "ops"},
			{Parent: "ops", Child: "public"},
		}); err != nil {
			t.Fatalf("SetDomainHierarchy: %v", err)
		}
		var cid [32]byte
		copy(cid[:], core.SHA256([]byte("ops-runbook")))
		envOps, k1, err := mgr.SealFragment(ctx, "sec", 2, "ops", cid, []byte("ops-level-2-payload"))
		core.Zero32Array(&k1)
		if err != nil {
			t.Fatal(err)
		}
		envExec, k2, err := mgr.SealFragment(ctx, "sec", 5, "exec", cid, []byte("exec-level-5-payload"))
		core.Zero32Array(&k2)
		if err != nil {
			t.Fatal(err)
		}

		// Delegate (Level 2, "ops") to peer agent: peer opens L2/ops, fails closed on L5/exec!
		clr, man, err := mgr.ProvisionClearance(ctx, "sec", 2, []string{"ops"})
		if err != nil {
			t.Fatal(err)
		}
		pt, err := lattice.OpenWithClearance(envOps, clr, man)
		if err != nil || string(pt) != "ops-level-2-payload" {
			t.Fatalf("OpenWithClearance valid: pt=%q err=%v", string(pt), err)
		}
		if _, err := lattice.OpenWithClearance(envExec, clr, man); err == nil {
			t.Fatal("SECURITY FAILURE: ops L2 clearance decrypted exec L5 envelope!")
		}
	})

	t.Run("BsecretVaultOfflineTheftProtection", func(t *testing.T) {
		nodeDir := t.TempDir()
		db, port, _, mem := openDiskNode(t, ctx, nodeDir, shared)
		defer func() {
			_ = mem.Close()
			_ = port.Close()
			_ = db.Close()
		}()

		// Seed secret in `bsecret://llm/openai` and verify offline theft fails (`[F-3.1]`).
		ownerPriv, _ := ec.NewPrivateKey()
		ownerW, _ := sdkwallet.NewCompletedProtoWallet(ownerPriv)
		rec, err := bstack.PutBsecretVaultSecret(ctx, db, ownerW, ownerPriv.PubKey().Compressed(), "llm", "openai", []byte("sk-live-vault-999"))
		if err != nil {
			t.Fatalf("PutBsecretVaultSecret: %v", err)
		}
		offlineGuess := sha256.Sum256(append([]byte("bsecret:local-epoch:"), rec.Vault[:]...))
		if _, stealErr := bstack.OpenBsecretAsMember(rec, rec.Inline, offlineGuess); stealErr == nil {
			t.Fatal("CRITICAL REGRESSION [F-3.1]: local bsecret record decrypted offline via public SHA256(VaultID)!")
		}
	})
}
