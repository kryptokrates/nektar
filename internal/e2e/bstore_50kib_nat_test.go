package e2e

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/spendguard"
)

func TestRealBstoreProvider50KiBNATCapsuleAndBackup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	t.Setenv("NEKTAR_BSTORE_PROVIDERS", "")

	shared := chain.NewSharedMemoryChain()

	var sb strings.Builder
	sb.WriteString("50KiB verified BSV consensus specification header:\n")
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 "
	x := uint64(0x9e3779b97f4a7c15)
	for sb.Len() < 52*1024 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		sb.WriteByte(alphabet[x%uint64(len(alphabet))])
		if sb.Len()%80 == 0 {
			sb.WriteByte('\n')
		}
	}
	large50KiB := sb.String()

	// 1. Real BRC-104/167 bstore Hub (`EnableBstore: true`, advertising `metanet.bstore` in `/manifest.json`):
	//    Stage 50 KiB CHIRP closure via `POST /chirp/v1/uploads` + `/commit`, fetch & verify over
	//    3-segment `GET /chirp/v1/{root}/objects/{object}`!
	bstoreHub, err := hub.NewNode(hub.Config{
		Network:      "memory",
		EnableBbox:   true,
		EnableBstore: true,
	})
	if err != nil {
		t.Fatalf("hub.NewNode(EnableBstore): %v", err)
	}
	t.Cleanup(func() { _ = bstoreHub.Close() })
	bstoreHubSrv := httptest.NewServer(bstoreHub.Handler())
	t.Cleanup(func() {
		bstoreHubSrv.CloseClientConnections()
		bstoreHubSrv.Close()
	})

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dir,
		SharedMemoryChain: shared,
		SpendGuard:        spendguard.SpendGuardOpts{MaxFeeSatsPerTx: 50_000, MaxSpendSatsDay: 500_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	objs, err := bstack.OpenNativeBackendStore(filepath.Join(dir, "chirp"), "")
	if err != nil {
		t.Fatal(err)
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), objs, judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	if _, err := mem.Remember(ctx, judge.RememberInput{
		Shard: "caps/big50k", Path: "SPEC.md", Text: large50KiB, Public: true, Distilled: true, AutoAnchor: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, capRaw, err := mem.ExportMemoryPacket(ctx, judge.ForwardMemoryPacketOpts{Repo: "caps/big50k", Branch: "main"})
	if err != nil {
		t.Fatalf("ExportMemoryPacket: %v", err)
	}
	stageStore := bstack.NewMemoryObjectStore()
	chirpURL, rootHash, hashes, err := bstack.StoreChirpWithHashes(stageStore, capRaw)
	if err != nil {
		t.Fatalf("StoreChirpWithHashes: %v", err)
	}
	if err := bstack.UploadChirpClosure(ctx, port.WalletInterface(), bstoreHubSrv.Client(), bstoreHubSrv.URL, rootHash, stageStore, hashes, 3600); err != nil {
		t.Fatalf("UploadChirpClosure 50KiB capsule: %v", err)
	}
	fetchedStore := bstack.NewMemoryObjectStore()
	for _, h := range hashes {
		objRaw, fErr := bstack.FetchChirpObject(ctx, bstoreHubSrv.Client(), bstoreHubSrv.URL, rootHash, h)
		if fErr != nil || len(objRaw) == 0 {
			t.Fatalf("FetchChirpObject(%x) failed: len=%d err=%v", h[:6], len(objRaw), fErr)
		}
		if pErr := fetchedStore.PutObject(h, objRaw); pErr != nil {
			t.Fatalf("fetchedStore.PutObject: %v", pErr)
		}
	}
	rebuilt, err := bstack.ResolveChirp(fetchedStore, chirpURL)
	if err != nil || !bytes.Equal(rebuilt, capRaw) {
		t.Fatalf("rebuilt 50KiB capsule mismatch: len=%d want=%d err=%v", len(rebuilt), len(capRaw), err)
	}

	// 2. Verify `BstoreSink` encrypted backup & restore against the exact same BRC-104/167 Hub `bstore`!
	idxPath := filepath.Join(t.TempDir(), "bstore-index.json")
	sink, err := backup.NewBstoreSink(backup.BstoreSinkConfig{
		ProviderURL: bstoreHubSrv.URL,
		IndexPath:   idxPath,
	}, "memory")
	if err != nil {
		t.Fatalf("NewBstoreSink: %v", err)
	}
	mgr := backup.NewManager(backup.Config{
		DB:      db,
		Port:    port,
		DataDir: t.TempDir(),
		Sink:    sink,
		Keep:    3,
	})
	bakRes, err := mgr.BackupNow(ctx)
	if err != nil || !strings.HasPrefix(bakRes.Location, "chirp://") {
		t.Fatalf("BackupNow over BstoreSink failed: res=%+v err=%v", bakRes, err)
	}
	entries, err := sink.List(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("sink.List: entries=%+v err=%v", entries, err)
	}
	rawArc, err := sink.Get(ctx, entries[0].Key)
	if err != nil || len(rawArc) == 0 {
		t.Fatalf("sink.Get over 3-segment BRC-167 route failed: err=%v", err)
	}
	restoreDir := t.TempDir()
	if _, err := backup.RestoreArchiveReader(ctx, port.WalletInterface(), bytes.NewReader(rawArc), restoreDir); err != nil {
		t.Fatalf("RestoreArchiveReader from BstoreSink failed: %v", err)
	}
}
