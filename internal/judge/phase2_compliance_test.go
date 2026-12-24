package judge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
)

func openPhase2TestService(t *testing.T) (*Service, *store.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{
		VerifyBaseURL: "https://nektar.local/v1/verify",
	})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	return svc, db
}

func TestPhase2SideChannelsAndClearanceVerification(t *testing.T) {
	ctx := context.Background()
	svc, db := openPhase2TestService(t)

	const secretText = "Project Hyperion launch code ALPHA-9917-OMEGA on FalconBridge."
	remSecret, err := svc.Remember(ctx, RememberInput{
		Shard:      "classified",
		Path:       "ops/hyperion.md",
		Text:       secretText,
		Level:      50,
		Public:     false,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember classified secret: %v", err)
	}

	// O-06: Verify CLKA v3 Two-Party ECDH + context-bound envelope at rest.
	storedFrag, err := db.GetFragment("classified", remSecret.Seq)
	if err != nil {
		t.Fatalf("GetFragment classified: %v", err)
	}
	if len(storedFrag.Data) != 0 || len(storedFrag.Ciphertext) == 0 {
		t.Fatalf("expected zero plaintext and non-empty ciphertext at rest")
	}
	var env lattice.SealedEnvelope
	if err := json.Unmarshal(storedFrag.KeyedMeta, &env); err != nil {
		t.Fatalf("unmarshal KeyedMeta: %v", err)
	}
	if env.Scheme != lattice.SchemeV5GGM || env.PolicyHash == "" || env.Timestamp <= 0 || env.RefRoot == "" {
		t.Fatalf("expected CLKA v5 GGM context-bound envelope, got %+v", env)
	}

	// O-07: Encrypted BlobObject.ContentSHA256 must NOT equal unsalted SHA256(plaintext).
	rawSum := sha256.Sum256([]byte(secretText))
	rawSHAHex := hex.EncodeToString(rawSum[:])
	_, tr, blobs, err := svc.RepoTree(ctx, "classified", "", "")
	if err != nil || tr == nil {
		t.Fatalf("RepoTree classified: err=%v tr=%v", err, tr)
	}
	foundBlob := false
	for _, b := range blobs {
		if b.Path == "ops/hyperion.md" {
			foundBlob = true
			if strings.EqualFold(b.ContentSHA256, rawSHAHex) {
				t.Fatalf("side-channel leak: encrypted BlobObject.ContentSHA256 equals unsalted SHA256(plaintext)")
			}
		}
	}
	if !foundBlob {
		t.Fatalf("expected ops/hyperion.md blob in repo tree")
	}

	// O-07 + O-09: Public: true with Level > 0 must NOT enter fragments_fts or Level-0 graph traversal.
	pubHigh, err := svc.Remember(ctx, RememberInput{
		Shard:      "classified",
		Text:       "FalconBridge connects directly to CitadelVault.",
		Level:      50,
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember public level-50: %v", err)
	}
	if pubRec, gErr := db.GetFragment("classified", pubHigh.Seq); gErr != nil || pubRec.Level != 50 || !pubRec.Public {
		t.Fatalf("expected Level 50 public fragment %d stored with Public=true (err=%v level=%d pub=%v)", pubHigh.Seq, gErr, pubRec.Level, pubRec.Public)
	}

	// O-07 + O-09 + C-08: Zero-value Principal MUST fail closed on Level-50 citations; owner Principal succeeds,
	// encrypts the receipt at rest (NKTRENC1), and blocks Level-0 verifiers.
	unauthGA, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  secretText,
			Cites: []reasoning.FragmentRef{{Shard: "classified", Seq: remSecret.Seq}},
		}},
	})
	if err != nil || !unauthGA.Ungrounded || unauthGA.ReceiptStatus != "unauthorized_citation" {
		t.Fatalf("C-08 SECURITY FAILURE: zero-value Principal accessed Level-50 fragment: err=%v ga=%+v", err, unauthGA)
	}
	ga, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 100},
		Claims: []reasoning.Claim{{
			Text:  secretText,
			Cites: []reasoning.FragmentRef{{Shard: "classified", Seq: remSecret.Seq}},
			Quotes: []reasoning.QuoteCite{{
				Quote: secretText,
				Shard: "classified",
				Seq:   remSecret.Seq,
			}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.Ungrounded || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer classified: err=%v ga=%+v", err, ga)
	}
	rawRec, err := db.GetReceipt(ga.ReceiptHash)
	if err != nil {
		t.Fatalf("GetReceipt: %v", err)
	}
	if !bytes.HasPrefix(rawRec.BodyJSON, []byte("NKTRENC1")) || bytes.Contains(rawRec.BodyJSON, []byte("ALPHA-9917-OMEGA")) {
		t.Fatalf("expected encrypted NKTRENC1 receipt body at rest, got %q", string(rawRec.BodyJSON))
	}
	rcptFrag, err := db.GetFragment(ReceiptsShard, rawRec.ShardSeq)
	if err != nil {
		t.Fatalf("GetFragment __receipts__: %v", err)
	}
	if len(rcptFrag.Data) != 0 || len(rcptFrag.Ciphertext) == 0 || rcptFrag.Level != 50 {
		t.Fatalf("expected sealed Level-50 __receipts__ fragment, got level=%d dataLen=%d ctLen=%d",
			rcptFrag.Level, len(rcptFrag.Data), len(rcptFrag.Ciphertext))
	}

	lowPrincipal := policy.Principal{Type: "Agent", ID: "low-verifier", Level: 0}
	lowVer, err := svc.VerifyReceiptAuthorized(ctx, ga.ReceiptToken, 0, lowPrincipal)
	if err != nil {
		t.Fatalf("VerifyReceiptAuthorized low: %v", err)
	}
	if lowVer.OK || lowVer.Verdict != "red" || lowVer.Receipt != nil {
		t.Fatalf("expected Level-0 VerifyReceiptAuthorized to fail closed with zero leakage, got %+v", lowVer)
	}

	highVer, err := svc.VerifyReceiptAuthorized(ctx, ga.ReceiptToken, 0, ownerPrincipal())
	if err != nil || !highVer.OK {
		t.Fatalf("expected owner VerifyReceiptAuthorized to succeed, got ver=%+v err=%v", highVer, err)
	}

	// O-10: Default-on __access__ audit shard records allowed and denied accesses without NEKTAR_ACCESS_LOG=1.
	_, _ = svc.Recall(ctx, RecallInput{
		Shard:     "classified",
		Principal: lowPrincipal,
		VerifySPV: true,
	})
	accessFrags, err := db.ListFragments(AccessLogShard)
	if err != nil || len(accessFrags) == 0 {
		t.Fatalf("expected default-on __access__ audit entries, got len=%d err=%v", len(accessFrags), err)
	}
	sawDenied := false
	for _, af := range accessFrags {
		if bytes.Contains(af.Data, []byte(`"allowed":false`)) {
			sawDenied = true
			break
		}
	}
	if !sawDenied {
		t.Fatalf("expected denied access audit event in __access__")
	}
}

func TestPhase2OntologyLevelsAndTripleHashBinding(t *testing.T) {
	// O-09: Triple hash H(s||p||o||l) binds clearance level l > 0 while preserving l == 0 compatibility.
	t0, err := reasoning.FinalizeTriple(reasoning.Triple{Subject: "alice", Predicate: "clears", Object: "vaultA", Level: 0})
	if err != nil {
		t.Fatalf("FinalizeTriple level 0: %v", err)
	}
	t50, err := reasoning.FinalizeTriple(reasoning.Triple{Subject: "alice", Predicate: "clears", Object: "vaultA", Level: 50})
	if err != nil {
		t.Fatalf("FinalizeTriple level 50: %v", err)
	}
	if t0.Hash == t50.Hash {
		t.Fatalf("expected H(s||p||o||0) != H(s||p||o||50)")
	}
	rawCBOR, err := reasoning.EncodeTripleCBOR(t50)
	if err != nil {
		t.Fatalf("EncodeTripleCBOR: %v", err)
	}
	dec, err := reasoning.DecodeTripleCBOR(rawCBOR)
	if err != nil || dec.Level != 50 || dec.Hash != t50.Hash {
		t.Fatalf("DecodeTripleCBOR mismatch: dec=%+v err=%v", dec, err)
	}
}
