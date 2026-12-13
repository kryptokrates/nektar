package e2e

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestZeroWalletSponsoredNotarizationEndToEndWithTracesAndReceiptBundle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	sharedChain := chain.NewSharedMemoryChain()

	// 1. Start funded Nektar Hub with BRC-104 mutual auth and 25ms coalesced Sponsored Notarization batching.
	hubDir := t.TempDir()
	hubPort, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           hubDir,
		SharedMemoryChain: sharedChain,
		SpendGuard:        core.SpendGuardOpts{MaxFeeSatsPerTx: 50_000, MaxSpendSatsDay: 500_000},
	})
	if err != nil {
		t.Fatalf("open hub port: %v", err)
	}
	t.Cleanup(func() { _ = hubPort.Close() })

	hubNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		Wallet:       hubPort.WalletInterface(),
		ChainTracker: hubPort.Tracker(),
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	hubNode.SetSponsoredNotarizerPort(hubPort, 25*time.Millisecond)
	t.Cleanup(func() { _ = hubNode.Close() })

	hubSrv := httptest.NewServer(hubNode.Handler())
	t.Cleanup(func() {
		hubSrv.CloseClientConnections()
		hubSrv.Close()
	})

	// 2. Verify privacy & BRC-104 guards on POST /v1/notarize/root:
	//    (a) Unauthenticated POST -> 401 Unauthorized.
	unauthResp, err := hubSrv.Client().Post(hubSrv.URL+"/v1/notarize/root", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without BRC-104 auth, got %d", unauthResp.StatusCode)
	}

	// 3. Spin up a 0-sat Zero-Wallet user node (`ZeroInitialBalance: true`).
	userDir := t.TempDir()
	userDB, err := store.Open(filepath.Join(userDir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = userDB.Close() })

	userPort, err := chain.Open(ctx, chain.Config{
		Network:            "memory",
		DataDir:            userDir,
		SharedMemoryChain:  sharedChain,
		ZeroInitialBalance: true,
	})
	if err != nil {
		t.Fatalf("open 0-sat user port: %v", err)
	}
	t.Cleanup(func() { _ = userPort.Close() })
	if bal := userPort.BalanceSats(); bal != 0 {
		t.Fatalf("expected 0-sat user wallet, got %d sats", bal)
	}

	//    (b) Smuggling extra plaintext/space fields in BRC-104 request -> 400 Bad Request (DisallowUnknownFields).
	af := authhttp.New(userPort.WalletInterface(), authhttp.WithHttpClient(hubSrv.Client()), authhttp.WithoutLogging())
	smuggleResp, err := af.Fetch(ctx, hubSrv.URL+"/v1/notarize/root", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"content-type": "application/json"},
		Body:    []byte(`{"spaceMerkleRoot":"00","spaceBatchSize":1,"spaceBatchSig":"00","submitterPub":"02","leakedPlaintext":"secret"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = smuggleResp.Body.Close()
	if smuggleResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when smuggling unknown fields to Hub, got %d", smuggleResp.StatusCode)
	}

	userMem, err := memory.New(userDB, userPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = userMem.Close() })
	userMem.SetSponsorNotarizeRelay(hubSrv.URL, hubSrv.Client())

	// 4. Commit a 0x02 Execution Trace + a 0x01 Note citing that trace in "project/apollo" on the 0-sat laptop.
	const space = "project/apollo"
	trRes, err := userMem.AppendTrace(ctx, memory.AppendTraceInput{
		Space:        space,
		SessionID:    "sess-zero-sat",
		Client:       "dock:claude",
		EventKind:    core.TraceEventPostTool,
		ToolName:     "Edit",
		InputBytes:   []byte("edit main.go"),
		OutputBytes:  []byte("+const DefaultPort = 18420"),
		PayloadBytes: []byte("--- a/main.go\n+++ b/main.go\n+const DefaultPort = 18420\n"),
		Summary:      "Edit main.go",
	})
	if err != nil {
		t.Fatalf("AppendTrace: %v", err)
	}
	noteRes, err := userMem.Remember(ctx, memory.RememberInput{
		Shard:          space,
		Text:           "Apollo daemon listens on loopback port 18420 by default.",
		Level:          memory.DefaultPrivateNoteLevel,
		SessionID:      "sess-zero-sat",
		DerivedFromIDs: []string{trRes.TraceID},
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}

	// 5. AnchorShard with 0 satoshis -> automatically notarizes via Hub BRC-104 relay!
	batch, err := userMem.AnchorShard(ctx, space)
	if err != nil || batch == nil || batch.TxID == "" {
		t.Fatalf("0-sat AnchorShard via sponsor Hub failed: batch=%+v err=%v", batch, err)
	}
	if userPort.BalanceSats() != 0 {
		t.Fatalf("expected user wallet balance to remain 0 sats, got %d", userPort.BalanceSats())
	}

	// 6. GroundedAnswer + ExportAuditBundle -> verify offline against real ChainTracker headers (`OfflineStructural: false`)!
	ga, err := userMem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Apollo daemon listens on loopback port 18420 by default.",
			Cites: []reasoning.FragmentRef{{Shard: space, Seq: noteRes.Seq}},
		}},
	})
	if err != nil || ga.Ungrounded || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer failed on sponsored-notarized note: %+v err=%v", ga, err)
	}

	bundle, err := userMem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts: %v", err)
	}
	ver, err := verifycore.VerifyAuditBundle(ctx, bundle, verifycore.AuditVerifyOptions{
		Tracker: hubPort.Tracker(),
	})
	if err != nil || !ver.OK {
		t.Fatalf("VerifyAuditBundle against live ChainTracker failed: ver=%+v err=%v", ver, err)
	}
	if ver.SponsoredProofsVerified < 2 || ver.ExecutionTracesVerified != 1 {
		t.Fatalf("expected >=2 SponsoredProofsVerified (Note + Trace) and 1 ExecutionTrace, got sponsored=%d traces=%d",
			ver.SponsoredProofsVerified, ver.ExecutionTracesVerified)
	}

	// 7. Upgrade path: user later funds their wallet -> next AnchorShard transitions seamlessly to direct local NektarAnchor!
	if err := userPort.FundTestChainCoins(ctx); err != nil {
		t.Fatalf("FundTestChainCoins: %v", err)
	}
	if _, err := userMem.Remember(ctx, memory.RememberInput{
		Shard: space,
		Text:  "Funded follow-up note anchored directly on BSV.",
		Level: memory.DefaultPrivateNoteLevel,
	}); err != nil {
		t.Fatal(err)
	}
	directBatch, err := userMem.AnchorShard(ctx, space)
	if err != nil || directBatch == nil || directBatch.N != 1 {
		t.Fatalf("expected seamless transition to direct local NektarAnchor batch N=1 after funding, got batch=%+v err=%v", directBatch, err)
	}
}
