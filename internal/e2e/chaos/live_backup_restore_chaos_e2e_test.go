package chaos_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestLiveUnderLoadBackupAndCleanRoomRestoreContinuesWorkflowsE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	shared := chain.NewSharedMemoryChain()

	liveDir := t.TempDir()
	backupDir := t.TempDir()
	cleanRoomDir := t.TempDir()

	// Prepare a Seller node whose purchase endpoint returns `awaiting_confirmation` so an active
	// BuyerDealWorkflow parks in `paid_awaiting_reveal` BEFORE backup and settles AFTER clean-room restore!
	sellerDir := t.TempDir()
	sDB, sPort, sObj, sellerMem := openDiskNode(t, ctx, sellerDir, shared)
	defer func() {
		_ = sellerMem.Close()
		_ = sPort.Close()
		_ = sDB.Close()
	}()
	sellerMkt := market.NewEngine(sellerMem, market.DefaultPolicy())
	sFrag, err := sellerMem.Remember(ctx, memory.RememberInput{
		Shard:      "bsv-intel",
		Text:       "Clean-room restored BuyerDeal settled seamlessly after NKTBAK02 disaster recovery!",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sPB, _, err := sellerMem.Prove(ctx, "bsv-intel", sFrag.Seq)
	if err != nil {
		t.Fatal(err)
	}
	sellerBroker := market.NewBroker(sellerMem, sellerMkt, nil, market.BrokerConfig{})
	defer sellerBroker.Stop()
	faultMux := http.NewServeMux()
	sellerBroker.MountDirectPurchaseRoutes(faultMux)
	sellerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/auth" {
			faultMux.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/v1/market/purchase" {
			sellerBroker.ServePurchaseHTTP(w, r, func(_ context.Context, req market.PurchaseRequest) (*market.PurchaseResponse, int, error) {
				return &market.PurchaseResponse{
					OK:        true,
					Status:    "awaiting_confirmation",
					OfferID:   req.OfferID,
					ClaimTxID: req.TxID,
				}, http.StatusOK, nil
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer sellerSrv.Close()

	db1, port1, _, mem1 := openDiskNode(t, ctx, liveDir, shared)
	mkt1 := market.NewEngine(mem1, market.DefaultPolicy())
	br1 := market.NewBroker(mem1, mkt1, nil, market.BrokerConfig{HTTPClient: sellerSrv.Client()})
	if _, err := market.ApprovePolicyPreset(db1, mkt1.Policy(), "both", []string{"ops", "bsv"}, "backup-op"); err != nil {
		t.Fatal(err)
	}
	wc1, err := mkt1.StartWorkflows(ctx, liveDir)
	if err != nil {
		t.Fatalf("StartWorkflows live node: %v", err)
	}

	// 1. Seed CLKA-encrypted private memory + public anchored memory + verified nektarr1.* receipt.
	if _, err := mem1.Remember(ctx, memory.RememberInput{
		Shard: "private-vault",
		Text:  "CLKA-sealed disaster recovery runbook key rotation schedule: every 30 days.",
		Level: 2,
	}); err != nil {
		t.Fatalf("Remember private: %v", err)
	}
	pubFrag, err := mem1.Remember(ctx, memory.RememberInput{
		Shard:      "ops",
		Text:       "WAL-safe NKTBAK02 backups verify SHA-256 and SQLite integrity_check before restore.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember public: %v", err)
	}
	ga, err := mem1.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "WAL-safe NKTBAK02 backups verify SHA-256 and SQLite integrity_check before restore.",
			Cites: []reasoning.FragmentRef{{Shard: "ops", Seq: pubFrag.Seq}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer: ga=%+v err=%v", ga, err)
	}

	// 2. Start a live durable BuyerDealWorkflow that pays Seller and parks in `paid_awaiting_reveal` BEFORE backup!
	buyerPub := port1.IdentityPubHex()
	saleOffer, revealKey, saleChirp, err := sellerMkt.PrepareDirectSale(ctx, "bsv-intel", sFrag.Seq, 180, buyerPub)
	if err != nil {
		t.Fatal(err)
	}
	saleCTHex := saleOffer.CiphertextHex
	if saleChirp != "" && saleCTHex == "" {
		if rawCT, rErr := bstack.ResolveChirp(sObj, saleChirp); rErr == nil && len(rawCT) > 0 {
			saleCTHex = hex.EncodeToString(rawCT)
		}
	}
	saleOfferJSON, _ := json.Marshal(saleOffer)
	sellerPayAddr, err := sPort.FundAddress()
	if err != nil {
		t.Fatal(err)
	}

	wantID := "deal-survive-backup-1"
	if _, err := wc1.StartBuyerDealAsync(ctx, wantID, market.BuyerDealInput{
		Want: bstack.WantAd{
			WantID:  wantID,
			Pub:     buyerPub,
			Net:     "memory",
			Domains: []string{"bsv"},
			Query:   "post-restore deal settlement",
			MaxSats: 300,
		},
		Offers: []bstack.OfferAd{{
			OfferID:        "off-backup-1",
			WantID:         wantID,
			Pub:            saleOffer.SellerPub,
			BuyerPub:       buyerPub,
			Net:            "memory",
			Domains:        []string{"bsv"},
			PriceSats:      180,
			PayAddress:     sellerPayAddr,
			PayIdentityKey: sPort.IdentityPubHex(),
			SellerURL:      sellerSrv.URL,
			Shard:          "bsv-intel",
			Leaf:           sFrag.Leaf,
			ChirpURL:       saleChirp,
			KeyCommitHex:   saleOffer.KeyCommitment,
			SaleOffer:      saleOfferJSON,
			Direct:         true,
		}},
		TargetShard: "restored-acquired",
		WaitTimeout: 20 * time.Second,
	}); err != nil {
		t.Fatalf("StartBuyerDealAsync: %v", err)
	}
	var paidTxID string
	for range 120 {
		if st, gErr := wc1.BuyerDealStatus(ctx, wantID); gErr == nil && st.Status == "paid_awaiting_reveal" && st.PaymentTxID != "" {
			paidTxID = st.PaymentTxID
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if paidTxID == "" {
		st, _ := wc1.BuyerDealStatus(ctx, wantID)
		t.Fatalf("BuyerDealWorkflow did not reach paid_awaiting_reveal before backup: %+v", st)
	}

	// 3. Regression [F-11.2]: Hammer `hub_modules/bbox/payments.jsonl` AND concurrent SQLite `Remember` writes
	// continuously while `BackupNow` snapshots and tars `liveDir`!
	paymentsPath := filepath.Join(liveDir, "hub_modules", "bbox", "payments.jsonl")
	if err := os.MkdirAll(filepath.Dir(paymentsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paymentsPath, []byte("{\"seq\":0}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stopMutators atomic.Bool
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 1; !stopMutators.Load(); i++ {
			f, oErr := os.OpenFile(paymentsPath, os.O_APPEND|os.O_WRONLY, 0o600)
			if oErr == nil {
				_, _ = fmt.Fprintf(f, "{\"seq\":%d,\"sats\":10}\n", i)
				_ = f.Close()
			}
			if i <= 8 {
				_, _ = mem1.Remember(ctx, memory.RememberInput{
					Shard: "ops",
					Text:  fmt.Sprintf("concurrent live write #%d during backup", i),
				})
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	sink, err := backup.NewLocalDirSink(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := backup.NewManager(backup.Config{
		DB:      db1,
		Port:    port1,
		DataDir: liveDir,
		Sink:    sink,
		Keep:    3,
	})

	bakRes, err := mgr.BackupNow(ctx)
	stopMutators.Store(true)
	<-writerDone
	if err != nil {
		t.Fatalf("BackupNow under concurrent load failed: %v", err)
	}
	if bakRes.Manifest.Files["nektar.sqlite"].Size == 0 || bakRes.Manifest.Files["wallet/wallet.sqlite"].Size == 0 {
		t.Fatalf("expected nektar.sqlite AND wallet/wallet.sqlite in backup manifest, got %+v", bakRes.Manifest.Files)
	}

	// VerifyArchive MUST succeed with zero T0-vs-T1 SHA-256 mismatch (`[F-11.2]`)!
	archiveBytes, err := os.ReadFile(bakRes.Location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.VerifyArchive(ctx, port1.WalletInterface(), archiveBytes); err != nil {
		t.Fatalf("Regression [F-11.2]: VerifyArchive failed after concurrent hub_modules writes: %v", err)
	}
	// Save operator identity.json (simulating offline recovery seed) BEFORE closing & wiping live node!
	idJSON, err := os.ReadFile(filepath.Join(liveDir, "wallet", "identity.json"))
	if err != nil {
		t.Fatalf("read identity.json: %v", err)
	}

	// Tear down live node completely before clean-room restore!
	br1.Stop()
	_ = mkt1.CloseWorkflows()
	_ = mem1.Close()
	_ = port1.Close()
	_ = db1.Close()

	// 4. Open recovery wallet from saved identity.json, unwrap & restore into empty `cleanRoomDir`, then boot clean-room node!
	recWalletDir := filepath.Join(t.TempDir(), "wallet")
	_ = os.MkdirAll(recWalletDir, 0o700)
	_ = os.WriteFile(filepath.Join(recWalletDir, "identity.json"), idJSON, 0o600)
	recPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Dir(recWalletDir), SharedMemoryChain: shared})
	if err != nil {
		t.Fatalf("open recovery wallet: %v", err)
	}
	if _, err := backup.RestoreArchive(ctx, recPort.WalletInterface(), archiveBytes, cleanRoomDir); err != nil {
		_ = recPort.Close()
		t.Fatalf("RestoreArchive to cleanRoomDir: %v", err)
	}
	_ = recPort.Close()
	// Copy identity.json into cleanRoomDir/wallet/identity.json so clean-room node boots with exact same identity!
	_ = os.MkdirAll(filepath.Join(cleanRoomDir, "wallet"), 0o700)
	_ = os.WriteFile(filepath.Join(cleanRoomDir, "wallet", "identity.json"), idJSON, 0o600)

	db2, port2, _, mem2 := openDiskNode(t, ctx, cleanRoomDir, shared)
	defer func() {
		_ = mem2.Close()
		_ = port2.Close()
		_ = db2.Close()
	}()
	mkt2 := market.NewEngine(mem2, market.DefaultPolicy())
	br2 := market.NewBroker(mem2, mkt2, nil, market.BrokerConfig{HTTPClient: sellerSrv.Client()})
	defer br2.Stop()
	wc2, err := mkt2.StartWorkflows(ctx, cleanRoomDir)
	if err != nil {
		t.Fatalf("StartWorkflows on clean-room restored dir failed: %v", err)
	}
	defer func() { _ = mkt2.CloseWorkflows() }()

	// Verify CLKA-encrypted shard decrypts cleanly for Level-2 owner (while Level-0 external peer stays isolated!) & `nektarr1.*` receipt verifies green in clean room!
	if l0, _ := mem2.Recall(ctx, memory.RecallInput{
		Shard:                "private-vault",
		Principal:            policy.Principal{Type: "Agent", ID: "external-peer", Level: 0},
		AllowUnanchoredDraft: true,
	}); len(l0) != 0 {
		t.Fatalf("expected Level-0 principal to be blocked from Level-2 CLKA vault, got %+v", l0)
	}
	privRecalled, err := mem2.Recall(ctx, memory.RecallInput{
		Shard:                "private-vault",
		Principal:            policy.Principal{Type: "Agent", ID: "owner", Level: 2},
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(privRecalled) == 0 || !strings.Contains(privRecalled[0].Text, "every 30 days") {
		t.Fatalf("clean-room CLKA Recall failed: recalled=%+v err=%v", privRecalled, err)
	}
	vr, err := mem2.VerifyReceipt(ctx, ga.ReceiptToken)
	if err != nil || !vr.OK || vr.Verdict != "green" {
		t.Fatalf("clean-room VerifyReceipt failed: vr=%+v err=%v", vr, err)
	}

	// 5. Prove the restored `BuyerDealWorkflow` wakes up in `cleanRoomDir`, accepts key reveal, and settles cleanly!
	if ok, err := wc2.DeliverBuyerKey(ctx, wantID, market.ClaimSignal{
		ClaimTxID:     paidTxID,
		ContentKeyHex: hex.EncodeToString(revealKey[:]),
		CiphertextHex: saleCTHex,
		ChirpURL:      saleChirp,
		ProofBundle:   sPB,
	}); err != nil || !ok {
		t.Fatalf("DeliverBuyerKey on restored BuyerDealWorkflow: ok=%v err=%v", ok, err)
	}

	var settled *market.DealState
	for range 80 {
		if st, gErr := wc2.BuyerDealStatus(ctx, wantID); gErr == nil && st.Status == "settled" {
			settled = st
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if settled == nil || settled.Status != "settled" || settled.PaymentTxID != paidTxID {
		st, _ := wc2.BuyerDealStatus(ctx, wantID)
		t.Fatalf("expected restored BuyerDealWorkflow to settle with txid %s, got %+v (latest=%+v)", paidTxID, settled, st)
	}
	recalled, err := mem2.Recall(ctx, memory.RecallInput{Shard: "restored-acquired", AllowUnanchoredDraft: true})
	if err != nil || len(recalled) == 0 || !strings.Contains(recalled[0].Text, "NKTBAK02 disaster recovery") {
		t.Fatalf("expected purchased fragment committed into restored-acquired after clean-room restore, got recalled=%+v err=%v", recalled, err)
	}
}
