package chaos_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/dock"
	"github.com/kryptokrates/nektar/internal/lattice"
)

func TestEdgeSubsystemsLatticeBsecretAndDockChaosE2E(t *testing.T) {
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

	t.Run("DockCorruptConfigZeroClobberSafety", func(t *testing.T) {
		fakeHome := t.TempDir()
		corruptClaude := filepath.Join(fakeHome, ".claude.json")
		corruptCodexDir := filepath.Join(fakeHome, ".codex")
		corruptCodex := filepath.Join(corruptCodexDir, "config.toml")
		corruptOpenClawDir := filepath.Join(fakeHome, ".openclaw")
		corruptOpenClaw := filepath.Join(corruptOpenClawDir, "openclaw.json")
		healthyCursorDir := filepath.Join(fakeHome, ".cursor")
		healthyCursor := filepath.Join(healthyCursorDir, "mcp.json")

		_ = os.MkdirAll(corruptCodexDir, 0o700)
		_ = os.MkdirAll(corruptOpenClawDir, 0o700)
		_ = os.MkdirAll(healthyCursorDir, 0o700)

		rawClaude := []byte("{broken json user comments // do not delete!!")
		rawCodex := []byte("[mcp_servers\nunterminated = ")
		rawOpenClaw := []byte("{not-valid-json")
		_ = os.WriteFile(corruptClaude, rawClaude, 0o600)
		_ = os.WriteFile(corruptCodex, rawCodex, 0o600)
		_ = os.WriteFile(corruptOpenClaw, rawOpenClaw, 0o600)
		_ = os.WriteFile(healthyCursor, []byte(`{"mcpServers":{"existing":{"command":"node"}}}`), 0o600)

		results := dock.Apply(dock.Options{
			Home:    fakeHome,
			ExePath: filepath.Join(fakeHome, "nektar.exe"),
			LiveURL: "http://127.0.0.1:18420",
		}, []string{"auto"})

		// Corrupt configs MUST remain byte-for-byte untouched on disk!
		for path, wantBytes := range map[string][]byte{
			corruptClaude:   rawClaude,
			corruptOpenClaw: rawOpenClaw,
		} {
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, wantBytes) {
				t.Fatalf("CRITICAL DOCK CLOBBER: %s was modified despite syntax error! got=%q want=%q", path, string(got), string(wantBytes))
			}
		}

		// Healthy sibling client (.cursor/mcp.json) MUST still dock cleanly and preserve `existing`!
		cursorRaw, err := os.ReadFile(healthyCursor)
		if err != nil {
			t.Fatal(err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(cursorRaw, &parsed); err != nil {
			t.Fatalf("healthy cursor config corrupted: %v", err)
		}
		servers, _ := parsed["mcpServers"].(map[string]any)
		if servers["existing"] == nil || servers["nektar"] == nil {
			t.Fatalf("expected both existing and nektar MCP entries in cursor config, got %+v (results=%+v)", servers, results)
		}
	})
}
