package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestReconcileLocalAgentCredentialsAutoHealsIssuerAndShardDrift(t *testing.T) {
	ctx := context.Background()
	rt, err := openRuntime(ctx, "memory", t.TempDir(), "")
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	defer rt.closeFn()

	// Seed active hermes-gate shard so shard_realigned can verify it exists locally.
	if _, err := rt.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "hermes-gate",
		Tier:   0,
		Domain: "general",
		Rules:  []string{`forbid_tool(P, "file_read", "~/.ssh/id_rsa") :- req_dummy(P).`},
	}); err != nil {
		t.Fatalf("CommitRules hermes-gate: %v", err)
	}

	holderKey, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey holder: %v", err)
	}
	holderHex := hex.EncodeToString(holderKey.PubKey().Compressed())

	wrongIssuerKey, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey wrong issuer: %v", err)
	}
	wrongIssuerHex := hex.EncodeToString(wrongIssuerKey.PubKey().Compressed())

	credsDir := t.TempDir()
	hermesCredPath := filepath.Join(credsDir, "hermes.cred.json")
	staleBundle := AgentCredentialBundle{
		Version:         1,
		ServerURL:       "http://127.0.0.1:18420",
		Shard:           "hermes-gate-emb",
		IssuerPubHex:    wrongIssuerHex,
		PrincipalPubHex: holderHex,
		IdentityPath:    filepath.Join(credsDir, "hermes.identity.json"),
		KeyRing: &lattice.KeyRing{
			IssuerPubHex: wrongIssuerHex,
			Scope: lattice.KeyRingScope{
				PrincipalPubHex: holderHex,
				Grants: []lattice.ClearanceGrantScope{{
					Shard:          "hermes-gate-emb",
					MinEpoch:       1,
					MaxEpoch:       1,
					AllowedTiers:   []int{0, 25},
					AllowedDomains: []string{"general"},
				}},
			},
		},
	}
	if err := writeCredentialBundleAtomic(hermesCredPath, &staleBundle); err != nil {
		t.Fatalf("write stale hermes cred: %v", err)
	}

	// Remote credential must NEVER be modified even when issuer differs.
	remoteCredPath := filepath.Join(credsDir, "remote.cred.json")
	remoteBundle := staleBundle
	remoteBundle.ServerURL = "https://judge.example.com"
	if err := writeCredentialBundleAtomic(remoteCredPath, &remoteBundle); err != nil {
		t.Fatalf("write remote cred: %v", err)
	}

	n := reconcileLocalAgentCredentialsInDir(ctx, rt.mem, credsDir, "http://127.0.0.1:18420", "hermes-gate")
	if n != 1 {
		t.Fatalf("expected exactly 1 credential reconciled, got %d", n)
	}

	rawAfter, err := os.ReadFile(hermesCredPath)
	if err != nil {
		t.Fatalf("read reconciled cred: %v", err)
	}
	var got AgentCredentialBundle
	if err := json.Unmarshal(rawAfter, &got); err != nil {
		t.Fatalf("unmarshal reconciled cred: %v", err)
	}
	signPub, err := rt.mem.Chain().SigningPubKey(ctx)
	if err != nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	wantIssuer := hex.EncodeToString(signPub.Compressed())
	if !strings.EqualFold(got.IssuerPubHex, wantIssuer) || !strings.EqualFold(got.KeyRing.IssuerPubHex, wantIssuer) {
		t.Fatalf("expected active issuer %s, got bundle=%s kr=%s", wantIssuer, got.IssuerPubHex, got.KeyRing.IssuerPubHex)
	}
	if got.Shard != "hermes-gate" {
		t.Fatalf("expected realigned shard hermes-gate, got %q", got.Shard)
	}
	if !strings.EqualFold(got.PrincipalPubHex, holderHex) {
		t.Fatalf("holder pubkey altered: want %s got %s", holderHex, got.PrincipalPubHex)
	}
	// Verify zero privilege escalation: tiers stay strictly [0, 25], never L80.
	if len(got.KeyRing.Scope.Grants) != 1 || len(got.KeyRing.Scope.Grants[0].AllowedTiers) != 2 ||
		got.KeyRing.Scope.Grants[0].AllowedTiers[0] != 0 || got.KeyRing.Scope.Grants[0].AllowedTiers[1] != 25 {
		t.Fatalf("unexpected tiers after reconcile: %+v", got.KeyRing.Scope.Grants)
	}
	// Cryptographically verify the freshly re-issued KeyRing against the Judge service!
	if err := rt.mem.VerifyActiveKeyRingForCaller(ctx, got.KeyRing, holderHex); err != nil {
		t.Fatalf("VerifyActiveKeyRingForCaller failed after reconcile: %v", err)
	}

	// Second run must be a no-op (already aligned).
	if n2 := reconcileLocalAgentCredentialsInDir(ctx, rt.mem, credsDir, "http://127.0.0.1:18420", "hermes-gate"); n2 != 0 {
		t.Fatalf("expected idempotent 0 reconciliations on second pass, got %d", n2)
	}

	// Remote credential must still have the original remote issuer untouched.
	rawRemote, _ := os.ReadFile(remoteCredPath)
	var gotRemote AgentCredentialBundle
	_ = json.Unmarshal(rawRemote, &gotRemote)
	if !strings.EqualFold(gotRemote.IssuerPubHex, wrongIssuerHex) {
		t.Fatalf("remote credential was unexpectedly modified: %+v", gotRemote)
	}
}

func TestReconcileLocalAgentCredentialsAutoHealsClearanceRootMismatch(t *testing.T) {
	ctx := context.Background()
	rt, err := openRuntime(ctx, "memory", t.TempDir(), "")
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	defer rt.closeFn()

	holderKey, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey holder: %v", err)
	}
	holderHex := hex.EncodeToString(holderKey.PubKey().Compressed())

	kr, err := rt.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: holderHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "safety",
			MinEpoch:       1,
			MaxEpoch:       100,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"default", "general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	// Simulate a pre-cutover KeyRing whose issuer matches the active daemon but whose CBOR ClearanceRoot is stale.
	kr.ClearanceRoot = strings.Repeat("a", 64)
	credsDir := t.TempDir()
	localGatePath := filepath.Join(credsDir, "local-gate.cred.json")
	stale := AgentCredentialBundle{
		Version:         1,
		ServerURL:       "http://127.0.0.1:18420",
		Shard:           "safety",
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: holderHex,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    filepath.Join(credsDir, "local-gate.identity.json"),
		KeyRing:         kr,
	}
	if err := writeCredentialBundleAtomic(localGatePath, &stale); err != nil {
		t.Fatalf("write stale local-gate cred: %v", err)
	}

	n := reconcileLocalAgentCredentialsInDir(ctx, rt.mem, credsDir, "http://127.0.0.1:18420", "")
	if n != 1 {
		t.Fatalf("expected stale ClearanceRoot credential to be reconciled, got %d", n)
	}
	rawAfter, err := os.ReadFile(localGatePath)
	if err != nil {
		t.Fatalf("read reconciled local-gate cred: %v", err)
	}
	var got AgentCredentialBundle
	if err := json.Unmarshal(rawAfter, &got); err != nil {
		t.Fatalf("unmarshal reconciled local-gate cred: %v", err)
	}
	if err := rt.mem.VerifyActiveKeyRingForCaller(ctx, got.KeyRing, holderHex); err != nil {
		t.Fatalf("reconciled KeyRing failed verification: %v", err)
	}
}
