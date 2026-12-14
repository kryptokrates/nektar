package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestCLISelfCustodiedAgentCredentialEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Agent generates its own standalone secp256k1 identity file (zero server directory!).
	idPath := filepath.Join(tmp, "bot.identity.json")
	keygenOut := captureOutput(t, func() {
		if err := cmdClearance([]string{"keygen", "-o", idPath}); err != nil {
			t.Fatalf("cmdClearance keygen: %v", err)
		}
	})
	var kg struct {
		OK              bool   `json:"ok"`
		PrincipalPubHex string `json:"principalPubHex"`
	}
	if err := json.Unmarshal([]byte(keygenOut), &kg); err != nil || !kg.OK || len(kg.PrincipalPubHex) != 66 {
		t.Fatalf("unexpected keygen output: %s (err=%v)", keygenOut, err)
	}

	// 2. Spin up an operator-locked Judge server with ZERO AllowedAgentPubKeys.
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmp, "judge")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "ops",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`deploy_allowed("bot-1", "staging")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}

	app, err := server.NewApp(mem, server.Config{
		OperatorPubKey: port.IdentityPubHex(),
		Discovery:      discovery.New(mem, nil, nil),
		ToolProfile:    "judge",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 3. Principal issues a holder-bound KeyRing ECDH-sealed to kg.PrincipalPubHex.
	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: kg.PrincipalPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "ops",
			MinEpoch:       1,
			MaxEpoch:       2,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	sealedRaw, err := mem.SealKeyRingForRecipient(ctx, kr, kg.PrincipalPubHex)
	if err != nil {
		t.Fatalf("SealKeyRingForRecipient: %v", err)
	}
	downloadedPath := filepath.Join(tmp, "downloaded-pass.cred.json")
	dlRaw, _ := json.MarshalIndent(AgentCredentialBundle{
		Version:           1,
		ServerURL:         ts.URL,
		Shard:             "ops",
		IssuerPubHex:      kr.IssuerPubHex,
		PrincipalPubHex:   kg.PrincipalPubHex,
		ClearanceRoot:     kr.ClearanceRoot,
		SealedEnvelopeHex: hex.EncodeToString(sealedRaw),
	}, "", "  ")
	if err := os.WriteFile(downloadedPath, dlRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Agent imports and unseals locally using its own identity file.
	credPath := filepath.Join(tmp, "bot.cred.json")
	impOut := captureOutput(t, func() {
		if err := cmdClearance([]string{"import-sealed", "-identity", idPath, "-in", downloadedPath, "-o", credPath}); err != nil {
			t.Fatalf("cmdClearance import-sealed: %v", err)
		}
	})
	if !strings.Contains(impOut, kr.ClearanceRoot) {
		t.Fatalf("expected clearanceRoot %s in import-sealed output: %s", kr.ClearanceRoot, impOut)
	}

	// 5. Agent runs remote BRC-104 adjudication with ZERO directory registration and exports a receipt.
	receiptPath := filepath.Join(tmp, "verdict.receipt.json")
	adjOut := captureOutput(t, func() {
		if err := cmdAdjudicate([]string{"-credential", credPath, "-o", receiptPath, `deploy_allowed("bot-1", "staging")`}); err != nil {
			t.Fatalf("cmdAdjudicate -credential: %v", err)
		}
	})
	if !strings.Contains(adjOut, `"PROVEN"`) || !strings.Contains(strings.ToLower(adjOut), strings.ToLower(kg.PrincipalPubHex)) {
		t.Fatalf("expected PROVEN with actorPubHex=%s, got:\n%s", kg.PrincipalPubHex, adjOut)
	}
	if st, err := os.Stat(receiptPath); err != nil || st.Size() == 0 {
		t.Fatalf("expected exported .receipt.json at %s, err=%v", receiptPath, err)
	}
}
