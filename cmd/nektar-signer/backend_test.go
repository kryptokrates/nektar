package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/ipc"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/signer"
	"github.com/kryptokrates/nektar-core/store"
)

func TestCustodyBackendEndToEndOverIPC(t *testing.T) {
	ctx := context.Background()
	opPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	backend, err := openCustodyBackend(ctx, "memory", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backend.Close() }()

	seal, err := signer.NewOSKeySealProvider(dir)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := signer.NewBroker(signer.Config{
		Backend:        backend,
		Seal:           seal,
		OperatorPubHex: opPriv.PubKey().ToDERHex(),
	})
	if err != nil {
		t.Fatal(err)
	}

	var pol ipc.PeerPolicy
	var ep string
	if runtime.GOOS == "windows" {
		sid, sErr := ipc.CurrentUserSID()
		if sErr != nil {
			t.Fatal(sErr)
		}
		pol.AllowedSIDs = []string{sid}
		ep = fmt.Sprintf(`\\.\pipe\nektar-signer-bin-test-%d`, time.Now().UnixNano())
	} else {
		ep = t.TempDir() + "/signer.sock"
	}
	ln, err := ipc.Listen(ep, pol)
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewHTTPServer(pol, broker.Handler())
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close(); _ = ln.Close() }()

	cli := ipc.DialHTTPClient(ep, 3*time.Second)
	post := func(path string, body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://nektar-signer"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := cli.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Context Access Level KeyRing mint returns 200.
	wmReq := lattice.KeyRingRequest{
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Grants:    []lattice.KeyRingGrantRequest{{Shard: "default", AllowedTiers: []int{0, 25}, MinEpoch: 0, MaxEpoch: 64}},
	}
	if code, out := post("/signer/v1/mint-keyring", signer.MintKeyRingRequest{Request: wmReq}); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("Context KeyRing mint failed: %d %v", code, out)
	}

	// 2. Unsigned Vault Access Level KeyRing mint returns 403.
	lvReq := lattice.KeyRingRequest{
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Grants:    []lattice.KeyRingGrantRequest{{Shard: "default", AllowedTiers: []int{80}, MinEpoch: 0, MaxEpoch: 64}},
	}
	if code, _ := post("/signer/v1/mint-keyring", signer.MintKeyRingRequest{Request: lvReq}); code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: unsigned tier-80 mint returned %d, want 403", code)
	}

	// 3. Blind tier-80 SealFragment succeeds without leaking contentKey or plaintext.
	wantPT := []byte("cold-gated-secret-value")
	code, sealOut := post("/signer/v1/seal-fragment", signer.SealFragmentRequest{
		Shard:        "default",
		Level:        80,
		Domain:       "default",
		ContentIDHex: "0202020202020202020202020202020202020202020202020202020202020202",
		PlaintextHex: hex.EncodeToString(wantPT),
	})
	if code != http.StatusOK || sealOut["ok"] != true {
		t.Fatalf("SealFragment failed: %d %v", code, sealOut)
	}
	if _, leaked := sealOut["contentKey"]; leaked {
		t.Fatal("SECURITY FAILURE: contentKey leaked from SealFragment")
	}

	// Seed sealed envelope into signer DB to verify signed single-item unlock.
	envJSON, _ := json.Marshal(sealOut["envelope"])
	fragRec, _, err := backend.db.AppendFragment(store.FragmentRecord{
		Shard:        "default",
		HDP:          "0202020202020202020202020202020202020202020202020202020202020202",
		Leaf:         "0303030303030303030303030303030303030303030303030303030303030303",
		KeyedMeta:    envJSON,
		Provenance:   []byte("{}"),
		Level:        80,
		LatticeEpoch: 1,
		CreatedAt:    time.Now().Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seq := fragRec.Seq

	// 4. Unsigned unlock returns 403; cold-signed unlock returns exact plaintext.
	if code, _ := post("/signer/v1/unlock-locked-vault", signer.UnlockItemRequest{Shard: "default", Seq: seq, Nonce: "u1"}); code != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: unsigned unlock returned %d, want 403", code)
	}
	sig, err := opPriv.Sign(signer.UnlockItemApprovalDigest("default", seq, "u2"))
	if err != nil {
		t.Fatal(err)
	}
	code, unlockOut := post("/signer/v1/unlock-locked-vault", signer.UnlockItemRequest{
		Shard: "default", Seq: seq, Nonce: "u2", OperatorSigHex: hex.EncodeToString(sig.Serialize()),
	})
	if code != http.StatusOK || unlockOut["ok"] != true {
		t.Fatalf("cold-signed unlock failed: %d %v", code, unlockOut)
	}
	gotPT, _ := hex.DecodeString(fmt.Sprint(unlockOut["plaintextHex"]))
	if !bytes.Equal(gotPT, wantPT) {
		t.Fatalf("unlocked plaintext mismatch: got %q want %q", gotPT, wantPT)
	}

	// 5. Tier HMAC and Manifest endpoints return 200.
	if code, out := post("/signer/v1/tier-hmac", signer.TierHMACRequest{
		Shard: "default", Epoch: 1, Level: 25, PlaintextHex: hex.EncodeToString([]byte("hello")),
	}); code != http.StatusOK || len(fmt.Sprint(out["hmacHex"])) != 64 {
		t.Fatalf("tier-hmac failed: %d %v", code, out)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://nektar-signer/signer/v1/manifest?shard=default&epoch=1", nil)
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("manifest returned %d, want 200", resp.StatusCode)
	}
}
