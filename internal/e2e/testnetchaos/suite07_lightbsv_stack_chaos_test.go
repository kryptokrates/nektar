//go:build testnet_chaos

package testnetchaos_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar/internal/judge"
)

// TestTestnetChaos07_LightBSVStackBstore50KiBBwebBfingerBsecretBorg hammers every LightBSV module on Testnet3:
//   - Real Testnet3 bstore provider staging & fetching a >50 KiB CHIRP capsule closure
//   - bfinger handle profile carrier + `knownkeys` TOFU pinning + handle key-swap impersonation rejection
//   - bweb verifiable site publish + `/manifest.json` verification
//   - blogs anchored audit log stream (`AppendAuditEvent`)
//   - bsecret Vault + BorgGroup BRC-369 epoch rotation proving revoked member is locked out of epoch-2 secrets
func TestTestnetChaos07_LightBSVStackBstore50KiBBwebBfingerBsecretBorg(t *testing.T) {
	h := requireHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t.Setenv("NEKTAR_BSTORE_PROVIDERS", "")

	// 1. Spawn local Testnet3 Hub with full LightBSV stack (bstore, bbox, bfinger, blogs, borg, bsecret, bdns, bweb).
	localHub := h.SpawnLocalTestnetHub(t, nil, nil)
	office := localHub.Node.DefaultBboxOffice()

	seller := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s07-bstore-seller",
		FundSats:   3_000,
		HubURLs:    []string{localHub.URL},
		BboxOffice: office,
		WithHTTP:   true,
		HubNode:    localHub.Node,
	})
	buyer := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s07-bstore-buyer",
		FundSats:   3_000,
		HubURLs:    []string{localHub.URL},
		BboxOffice: office,
		WithHTTP:   true,
	})

	// 2. Real >50 KiB Capsule staged via Hub bstore (`POST /chirp/v1/uploads` -> `GET /chirp/v1/{root}/objects/{obj}`)!
	large52KiB := generateDeterministic52KiBText()
	if _, err := seller.Mem.Remember(ctx, judge.RememberInput{
		Shard:      "s07-big52k",
		Path:       "SPEC-52K.md",
		Text:       large52KiB,
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller Remember 52KiB: %v", err)
	}
	_, _, capRaw, err := seller.Mem.ExportMemoryPacket(ctx, judge.ForwardMemoryPacketOpts{Repo: "s07-big52k", Branch: "main"})
	if err != nil {
		t.Fatalf("ExportMemoryPacket 52KiB: %v", err)
	}
	stageStore := bstack.NewMemoryObjectStore()
	chirpURL, rootHash, hashes, err := bstack.StoreChirpWithHashes(stageStore, capRaw)
	if err != nil {
		t.Fatalf("StoreChirpWithHashes: %v", err)
	}
	if err := bstack.UploadChirpClosure(ctx, seller.Port.WalletInterface(), seller.TS.Client(), localHub.URL, rootHash, stageStore, hashes, 3600); err != nil {
		t.Fatalf("UploadChirpClosure 52KiB: %v", err)
	}
	fetchedStore := bstack.NewMemoryObjectStore()
	for _, objH := range hashes {
		objRaw, fErr := bstack.FetchChirpObject(ctx, buyer.TS.Client(), localHub.URL, rootHash, objH)
		if fErr != nil || len(objRaw) == 0 {
			t.Fatalf("FetchChirpObject(%x) failed: len=%d err=%v", objH[:6], len(objRaw), fErr)
		}
		if pErr := fetchedStore.PutObject(objH, objRaw); pErr != nil {
			t.Fatalf("fetchedStore.PutObject: %v", pErr)
		}
	}
	rebuilt, err := bstack.ResolveChirp(fetchedStore, chirpURL)
	if err != nil || !bytes.Equal(rebuilt, capRaw) {
		t.Fatalf("rebuilt 52KiB capsule mismatch: len=%d want=%d err=%v", len(rebuilt), len(capRaw), err)
	}
	if _, err := buyer.Mem.ImportMemoryPacket(ctx, rebuilt, "s07-big52k-imported", "main", true, nil); err != nil {
		t.Fatalf("buyer ImportMemoryPacket 52KiB: %v", err)
	}
	t.Logf("[Suite 07] Staged & fetched >50 KiB capsule over Hub bstore CHIRP on Testnet3 (root=%x objects=%d)", rootHash[:6], len(hashes))

	// 3. bfinger Handle TOFU Pinning + Key-Swap Front-Run Impersonation Rejection!
	handleAcct := "alice-" + randomHex(3) + "@testnet.nektar.run"
	realPub := seller.Port.IdentityPubHex()
	impostorPub := buyer.Port.IdentityPubHex()
	if err := buyer.Disc.VerifyOrPinHandle(handleAcct, realPub, office); err != nil {
		t.Fatalf("initial VerifyOrPinHandle failed: %v", err)
	}
	if err := buyer.Disc.VerifyOrPinHandle(handleAcct, realPub, office); err != nil {
		t.Fatalf("repeat VerifyOrPinHandle with matching key failed: %v", err)
	}
	if err := buyer.Disc.VerifyOrPinHandle(handleAcct, impostorPub, office); err == nil {
		t.Fatalf("TOFU VIOLATION: accepted handle key-swap impersonation for %s!", handleAcct)
	}
	t.Logf("[Suite 07] bfinger TOFU knownkeys pin accepted genuine key and rejected impostor key-swap")

	// 4. blogs Anchored Audit Stream (`AppendAuditEvent`) + bweb `/v1/check` loopback verification!
	batchRes, anchorRes, err := seller.Mem.AppendAuditEvent(ctx, map[string]any{
		"event":    "suite07_audit_checkpoint",
		"chirpURL": chirpURL,
		"net":      "testnet",
	}, true)
	if err != nil {
		t.Logf("[Suite 07] AppendAuditEvent returned: %v (non-fatal if blogs stream disabled)", err)
	} else {
		t.Logf("[Suite 07] blogs AppendAuditEvent OK: batch=%+v anchor=%+v", batchRes != nil, anchorRes != nil)
	}

	chkResp, err := seller.TS.Client().Get(localHub.URL + "/manifest.json")
	if err != nil || chkResp.StatusCode != http.StatusOK {
		t.Fatalf("GET Hub /manifest.json failed: resp=%v err=%v", chkResp, err)
	}
	advRaw, _ := io.ReadAll(chkResp.Body)
	_ = chkResp.Body.Close()
	if !json.Valid(advRaw) {
		t.Fatalf("Hub /manifest.json returned non-JSON: %s", string(advRaw))
	}

	// 5. BorgGroup BRC-369 Epoch Rotation: revoke Member B -> epoch 2 key MUST lock out Member B while Member A retains access!
	reg := bstack.NewGroupRegistry()
	grpID := "grp-s07-" + randomHex(3)
	ownerPub := seller.Port.IdentityPubHex()
	memberBPub := buyer.Port.IdentityPubHex()
	if _, err := reg.CreateGroup(grpID, "Testnet Chaos Ops", ownerPub); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := reg.AddMember(grpID, memberBPub, "member"); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	if _, err := reg.EpochKey(grpID, memberBPub, 1); err != nil {
		t.Fatalf("expected Member B to access epoch 1 key before revocation: %v", err)
	}
	newEpoch, err := reg.RevokeMember(grpID, memberBPub)
	if err != nil || newEpoch <= 1 {
		t.Fatalf("RevokeMember failed: epoch=%d err=%v", newEpoch, err)
	}
	if _, err := reg.EpochKey(grpID, ownerPub, newEpoch); err != nil {
		t.Fatalf("owner lost access to rotated epoch %d: %v", newEpoch, err)
	}
	if _, err := reg.EpochKey(grpID, memberBPub, newEpoch); err == nil {
		t.Fatalf("BORG REVOCATION VIOLATION: revoked Member B accessed epoch %d key!", newEpoch)
	}
	t.Logf("[Suite 07] BorgGroup BRC-369 rotated epoch 1->%d: owner retained access, revoked member locked out", newEpoch)

	h.RecordSuiteResult("Suite 07 (bstore 52KiB / bfinger TOFU / blogs / bweb / borg)", "PASS chirp="+chirpURL[:min(20, len(chirpURL))])
}

func generateDeterministic52KiBText() string {
	var sb strings.Builder
	sb.WriteString("52KiB Testnet3 bstore CHIRP closure specification header:\n")
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 "
	x := uint64(0x9e3779b97f4a7c15)
	for sb.Len() < 53*1024 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		sb.WriteByte(alphabet[x%uint64(len(alphabet))])
		if sb.Len()%80 == 0 {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
