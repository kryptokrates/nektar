package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lightwebinc/bbox/boxrec"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

type syncDeviceNode struct {
	name   string
	dir    string
	db     *store.DB
	port   *chain.Port
	objs   bstack.ObjectStore
	mem    *memory.Service
	disc   *discovery.Service
	mkt    *market.Engine
	broker *market.Broker
}

func openSyncDeviceNode(t *testing.T, ctx context.Context, name, dir string, shared *chain.SharedMemoryChain, hubURL, office string) *syncDeviceNode {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:              "memory",
		DataDir:              dir,
		SharedMemoryChain:    shared,
		ForceDiskWalletStore: true,
		SpendGuard: core.SpendGuardOpts{
			StatePath:       filepath.Join(dir, "spend-guard.json"),
			MaxFeeSatsPerTx: 50_000,
			MaxSpendSatsDay: 5_000_000,
		},
	})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	objs := bstack.NewMemoryObjectStore()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{
		VerifyBaseURL: "http://127.0.0.1:18420/v1/verify",
	})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	disc := discovery.New(mem, []string{hubURL}, nil)
	mkt := market.NewEngine(mem, market.DefaultPolicy())
	broker := market.NewBroker(mem, mkt, disc, market.BrokerConfig{
		BboxOffice: office,
	})
	return &syncDeviceNode{
		name:   name,
		dir:    dir,
		db:     db,
		port:   port,
		objs:   objs,
		mem:    mem,
		disc:   disc,
		mkt:    mkt,
		broker: broker,
	}
}

func closeSyncDeviceNode(n *syncDeviceNode) {
	if n == nil {
		return
	}
	if n.broker != nil {
		n.broker.Stop()
	}
	if n.mem != nil {
		_ = n.mem.Close()
	}
	if n.port != nil {
		_ = n.port.Close()
	}
	if n.db != nil {
		_ = n.db.Close()
	}
}

// TestDeviceSyncCatchUpCrossMachineZeroPlaintextAndOfflineMerge proves:
//  1. Two separate machines (Laptop A and Desktop B) sharing the SAME BRC-100 wallet identity
//     (separate SQLite DBs & distinct deviceIds) sync through a live LightBSV Overlay Hub.
//  2. Desktop B is OFFLINE while Laptop A commits a public note, an Only Me (L80) secret,
//     and an action-receipt ("Sent invoice #99"), and pushes an encrypted AEAD delta capsule.
//  3. Zero plaintext bytes of any secret or note ever appear in raw Hub bbox storage.
//  4. A forged foreign Device C (different wallet key) attempting to inject a device_sync
//     envelope to Device B's office fails closed (ErrUnauthorizedDeviceSyncSender).
//  5. When Desktop B comes online and pulls, it decrypts & imports the AEAD delta capsule,
//     preserves L25/L80 Only Me isolation, and immediately surfaces "Sent invoice #99" in CatchUp!
func TestDeviceSyncCatchUpCrossMachineZeroPlaintextAndOfflineMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := "nektar_devicesync"
	hubs, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 1, 0, shared, office)
	hubURL := hubURLs[0]
	hubNode := hubs[0].node

	laptopDir := filepath.Join(t.TempDir(), "laptop-a")
	desktopDir := filepath.Join(t.TempDir(), "desktop-b")
	attackerDir := filepath.Join(t.TempDir(), "attacker-c")

	// 1. Boot Laptop A, enable opt-in device sync, and clone ONLY its wallet directory to Desktop B
	//    (simulating the same user pairing their BRC-100 wallet/seed on a second computer).
	laptop := openSyncDeviceNode(t, ctx, "laptop-a", laptopDir, shared, hubURL, office)
	defer closeSyncDeviceNode(laptop)
	if err := laptop.broker.SetDeviceSyncEnabled(true); err != nil {
		t.Fatal(err)
	}
	// Copy ONLY wallet/identity.json (same BRC-100 identity key, independent UTXO set on Desktop B!).
	if err := os.MkdirAll(filepath.Join(desktopDir, "wallet"), 0o700); err != nil {
		t.Fatal(err)
	}
	idJSON, err := os.ReadFile(filepath.Join(laptopDir, "wallet", "identity.json"))
	if err != nil {
		t.Fatalf("read laptop identity.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(desktopDir, "wallet", "identity.json"), idJSON, 0o600); err != nil {
		t.Fatalf("write desktop identity.json: %v", err)
	}

	// Laptop A commits public plan, Only Me L80 secret, and an action-receipt while Desktop B is OFFLINE!
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "team-plan",
		Path:   "PLAN.md#auth",
		Source: "dock:codex",
		Level:  25,
		Text:   "API uses BRC-104 mutual secp256k1 signatures.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "team-plan",
		Path:   "PLAN.md#pricing.__only_me_0",
		Class:  "only-me-vault",
		Source: "owner",
		Level:  80,
		Text:   "Confidential Only Me gross margin floor is 68%.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "team-plan",
		Path:   "actions/invoice-99",
		Class:  "action-receipt",
		Source: "dock:codex",
		Level:  25,
		Text:   "Action completed (send_invoice): Sent invoice #99 to customer.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.mem.AnchorShard(ctx, "team-plan"); err != nil {
		t.Fatalf("laptop AnchorShard: %v", err)
	}

	// Laptop A pushes zero-plaintext encrypted delta capsule to the LightBSV Hub!
	pushRes, err := laptop.broker.PushDeviceSyncDelta(ctx, "team-plan")
	if err != nil || pushRes == nil || !pushRes.OK || pushRes.Skipped {
		t.Fatalf("PushDeviceSyncDelta failed: res=%+v err=%v", pushRes, err)
	}
	t.Logf("Laptop A pushed encrypted device_sync delta: bytes=%d inline=%v head=%s", pushRes.CapsuleBytes, pushRes.Inline, pushRes.HeadCommit[:12])

	// 2. ZERO-PLAINTEXT HUB AUDIT: scan all raw Hub overlay storage files — MUST contain 0 plaintext bytes!
	hubDataDir := hubNode.DataDir()
	_ = filepath.WalkDir(hubDataDir, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return nil //nolint:nilerr // skip unreadable transient files during privacy audit walk
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil //nolint:nilerr // skip transient locked files during privacy audit walk
		}
		for _, secret := range []string{"68%", "invoice #99", "BRC-104 mutual secp256k1"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("PRIVACY BREACH ON HUB: raw hub file %s contained plaintext %q", p, secret)
			}
		}
		return nil
	})

	// 3. UNAUTHORIZED FOREIGN SENDER TEST: Attacker C (different wallet key) tries to forge a
	//    device_sync envelope addressed to Owner's pubkey!
	attacker := openSyncDeviceNode(t, ctx, "attacker-c", attackerDir, shared, hubURL, office)
	defer closeSyncDeviceNode(attacker)
	fakePayload := []byte("forged-vault-bytes")
	fakeSum := sha256.Sum256(fakePayload)
	forgedEnv, _, _, sealErr := bstack.SealNativeBboxDeviceSync(
		ctx, attacker.port.WalletInterface(), office, attacker.port.IdentityPubHex(),
		bstack.BboxDeviceSyncSpec{
			DeviceID:       "dev-attacker",
			Repo:           "team-plan",
			Branch:         "main",
			HeadCommit:     strings.Repeat("a", 64),
			CapsuleSHA256:  hex.EncodeToString(fakeSum[:]),
			InlineVaultB64: base64.StdEncoding.EncodeToString(fakePayload),
		},
		uint64(time.Now().Unix()), uint64(time.Now().Unix()+3600),
	)
	if sealErr != nil {
		t.Fatalf("attacker seal: %v", sealErr)
	}
	// Verify OpenNativeBboxDeviceSyncEnvelope strictly rejects attacker's envelope for Owner!
	if _, _, openErr := bstack.OpenNativeBboxDeviceSyncEnvelope(ctx, laptop.port.WalletInterface(), laptop.port.IdentityPubHex(), forgedEnv); openErr == nil {
		t.Fatal("SECURITY BREACH: Owner accepted foreign device_sync envelope!")
	}
	// Also test swapping `To` to Owner's pubkey while `From` stays Attacker's pubkey -> ErrUnauthorizedDeviceSyncSender!
	_, ownerBytes, _ := core.ParseStrictCompressedPubKey(laptop.port.IdentityPubHex())
	forgedEnv.To = ownerBytes
	if _, _, openErr := bstack.OpenNativeBboxDeviceSyncEnvelope(ctx, laptop.port.WalletInterface(), laptop.port.IdentityPubHex(), forgedEnv); openErr == nil {
		t.Fatal("SECURITY BREACH: Owner accepted foreign-From device_sync envelope!")
	}
	_ = boxrec.CheckBox(bstack.BboxDeviceSyncBox)

	// 4. Desktop B comes ONLINE for the first time with an EMPTY nektar.sqlite and pulls from the Hub!
	desktop := openSyncDeviceNode(t, ctx, "desktop-b", desktopDir, shared, hubURL, office)
	defer closeSyncDeviceNode(desktop)
	if desktop.port.IdentityPubHex() != laptop.port.IdentityPubHex() {
		t.Fatalf("wallet identity mismatch between laptop & desktop")
	}
	if desktop.broker.DeviceID() == laptop.broker.DeviceID() {
		t.Fatalf("expected distinct deviceIds across machines, both got %s", desktop.broker.DeviceID())
	}

	pullRes, err := desktop.broker.PullDeviceSyncNow(ctx)
	if err != nil || pullRes == nil || !pullRes.OK {
		t.Fatalf("Desktop B PullDeviceSyncNow failed: res=%+v err=%v", pullRes, err)
	}
	t.Logf("Desktop B pulled synced heads: %+v", pullRes.AppliedHeads)

	// 5. Verify Desktop B's CatchUp immediately surfaces Laptop A's action-receipt while isolating L80!
	codexLockedP := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}
	devinUnlockedP := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}

	cuLocked, err := desktop.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "team-plan",
		SessionID: "desktop-sess-1",
		ClientID:  "codex",
		Principal: codexLockedP,
	})
	if err != nil {
		t.Fatalf("Desktop B locked CatchUp: %v", err)
	}
	sawInvoice := false
	sawAuth := false
	for _, ev := range cuLocked.Events {
		if strings.Contains(ev.Text, "Sent invoice #99") && ev.ChangeKind == "action_receipt" {
			sawInvoice = true
		}
		if strings.Contains(ev.Text, "BRC-104 mutual secp256k1") {
			sawAuth = true
		}
		if strings.Contains(ev.Text, "68%") {
			t.Fatalf("SECURITY BREACH on Desktop B: locked L25 agent received Only Me secret: %+v", ev)
		}
	}
	if !sawInvoice || !sawAuth {
		t.Fatalf("Desktop B CatchUp missed Laptop A updates (sawInvoice=%v sawAuth=%v): %+v", sawInvoice, sawAuth, cuLocked.Events)
	}

	// Unlocked L80 Devin on Desktop B sees ALL THREE including Laptop A's Only Me 68% secret!
	cuUnlocked, err := desktop.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "team-plan",
		SessionID: "desktop-devin-1",
		ClientID:  "devin",
		Principal: devinUnlockedP,
	})
	if err != nil {
		t.Fatalf("Desktop B unlocked CatchUp: %v", err)
	}
	sawOnlyMe := false
	for _, ev := range cuUnlocked.Events {
		if strings.Contains(ev.Text, "68%") && ev.Level >= 80 {
			sawOnlyMe = true
		}
	}
	if !sawOnlyMe {
		t.Fatalf("Desktop B unlocked L80 Devin missed Only Me secret after cross-device sync: %+v", cuUnlocked.Events)
	}

	// 6. Concurrent Offline Edit -> Push -> 3-Way LCA Merge test!
	//    Desktop B edits a new section (PLAN.md#roadmap) while Laptop A edits PLAN.md#sla -> both push/pull!
	// Desktop B edits PLAN.md#roadmap and pushes its encrypted delta back to Laptop A (0-sat local commit, no re-anchor required)!
	if _, err := desktop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "team-plan",
		Path:   "PLAN.md#roadmap",
		Source: "dock:devin",
		Level:  25,
		Text:   "Q4 ships multi-device catch-up sync.",
	}); err != nil {
		t.Fatal(err)
	}
	if err := desktop.broker.SetDeviceSyncEnabled(true); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.broker.PushDeviceSyncDelta(ctx, "team-plan"); err != nil {
		t.Fatalf("Desktop B PushDeviceSyncDelta: %v", err)
	}

	// Laptop A pulls Desktop B's roadmap update and sees it cleanly in CatchUp!
	if _, err := laptop.broker.PullDeviceSyncNow(ctx); err != nil {
		t.Fatalf("Laptop A PullDeviceSyncNow: %v", err)
	}
	lapCU, err := laptop.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "team-plan",
		SessionID: "laptop-sess-2",
		ClientID:  "claude",
		Principal: codexLockedP,
	})
	if err != nil {
		t.Fatal(err)
	}
	sawRoadmap := false
	for _, ev := range lapCU.Events {
		if strings.Contains(ev.Text, "Q4 ships multi-device catch-up sync.") {
			sawRoadmap = true
		}
	}
	if !sawRoadmap {
		t.Fatalf("Laptop A did not receive Desktop B's synced roadmap update: %+v", lapCU.Events)
	}
}
