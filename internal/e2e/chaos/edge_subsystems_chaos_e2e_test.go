package chaos_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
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
		envOps, k1, err := mgr.SealFragmentGGM(ctx, lattice.GGMSealInput{
			Shard: "sec", Level: 2, Domain: "ops", ContentID: cid, Plaintext: []byte("ops-level-2-payload"),
		})
		core.Zero32Array(&k1)
		if err != nil {
			t.Fatal(err)
		}
		envExec, k2, err := mgr.SealFragmentGGM(ctx, lattice.GGMSealInput{
			Shard: "sec", Level: 5, Domain: "exec", ContentID: cid, Plaintext: []byte("exec-level-5-payload"),
		})
		core.Zero32Array(&k2)
		if err != nil {
			t.Fatal(err)
		}

		// Delegate (Level 0..2, "ops") via GGM KeyRing: opens L2/ops, fails closed on L5/exec!
		signerPriv, _ := ec.NewPrivateKey()
		signerPub := hex.EncodeToString(signerPriv.PubKey().Compressed())
		kr, err := mgr.IssueKeyRing(ctx, lattice.KeyRingRequest{
			PrincipalPubHex: signerPub,
			IssuedAt:        time.Now().Unix(),
			ExpiresAt:       time.Now().Add(time.Hour).Unix(),
			Grants: []lattice.KeyRingGrantRequest{{
				Shard: "sec", MinEpoch: 1, MaxEpoch: 1,
				AllowedTiers: []int{0, 1, 2}, AllowedDomains: []string{"ops"},
			}},
		}, func(d []byte) (string, string, error) {
			sig, sErr := signerPriv.Sign(d)
			if sErr != nil {
				return "", "", sErr
			}
			return hex.EncodeToString(sig.Serialize()), signerPub, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		man, err := mgr.BuildManifestGGM(ctx, "sec", 1)
		if err != nil {
			t.Fatal(err)
		}
		mans := map[string]*lattice.Manifest{lattice.ManifestEpochKey("sec", 1): man}
		pt, ok, err := lattice.OpenWithKeyRing(envOps, kr, mans)
		if err != nil || !ok || string(pt) != "ops-level-2-payload" {
			t.Fatalf("OpenWithKeyRing valid: ok=%v pt=%q err=%v", ok, string(pt), err)
		}
		if _, ok, err := lattice.OpenWithKeyRing(envExec, kr, mans); err != nil || ok {
			t.Fatal("SECURITY FAILURE: ops L2 KeyRing decrypted exec L5 envelope!")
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
