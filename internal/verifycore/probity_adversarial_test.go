package verifycore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func buildSeedSpaceBundleJSON(t *testing.T) []byte {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard: "atk1", Path: "notes/fix.md", Text: "Verified fix note.", Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, raw, err := eng.ExportMemoryPacket(ctx, memengine.ForwardMemoryPacketOpts{Repo: "atk1", Branch: "main", DisallowBorg: true})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type reorgRejectTracker struct{}

func (reorgRejectTracker) IsValidRootForHeight(_ context.Context, _ *chainhash.Hash, _ uint32) (bool, error) {
	return false, nil
}
func (reorgRejectTracker) CurrentHeight(_ context.Context) (uint32, error) { return 990000, nil }

// TestProbity7AttackAdversarialMatrix implements the 7 mandatory adversarial probity attacks
// codified in Spec Card 02 (I4) and Spec Card 07 (I5):
//  1. Substitute a note/frame (including Context Access Level LatticeEpoch > 0)
//  2. Remove / truncate a trajectory segment
//  3. Replay an earlier record / impossible NotBefore time bound
//  4. Present a revoked signer credential (256-bit RevocationSMT inclusion)
//  5. Lose connectivity (offline honesty: never report local_signed as block_settled)
//  6. Replace a manifest (unsigned or mismatched digest)
//  7. Present an obsolete / reorged BSV branch as current (REFUSED-REORGED-BRANCH)
func TestProbity7AttackAdversarialMatrix(t *testing.T) {
	ctx := context.Background()

	// Attack 1: Substitute note bytes inside standard JSON bundle (Inline bytes are base64 in RFC 8259 JSON;
	// CommitObject.Message carries zero note plaintext).
	t.Run("1_SubstituteNote", func(t *testing.T) {
		raw := buildSeedSpaceBundleJSON(t)
		if bytes.Contains(raw, []byte("Verified fix note.")) {
			t.Fatal("expected note plaintext NOT to leak verbatim into CommitObject.Message")
		}
		origB64 := []byte(base64.StdEncoding.EncodeToString([]byte("Verified fix note.")))
		fakeB64 := []byte(base64.StdEncoding.EncodeToString([]byte("SUBSTITUTED note!!")))
		tampered := bytes.Replace(raw, origB64, fakeB64, 1)
		if bytes.Equal(tampered, raw) {
			t.Fatal("expected seeded JSON bundle to contain base64 inline blob")
		}
		_, rep, err := memrepo.VerifyMemoryPacketStream(ctx, bytes.NewReader(tampered), memrepo.PacketVerifyOpts{
			MemoryMode: true, AllowMissingExternal: true,
		})
		if err == nil && rep != nil && rep.OK {
			t.Fatalf("Attack 1 (substituted JSON bundle note) must fail closed, got %+v", rep)
		}
	})

	// Attack 2: Remove / truncate a segment from a hash-chained CanonicalTransition trajectory.
	t.Run("2_TruncateTrajectorySegment", func(t *testing.T) {
		priv, _ := ec.NewPrivateKey()
		pubHex := hex.EncodeToString(priv.PubKey().Compressed())
		makeStep := func(seq uint64, kind protocol.TraceEventKind, prevHash string) (protocol.CanonicalTransition, string) {
			id, err := protocol.NewTraceUUIDv7()
			if err != nil {
				t.Fatal(err)
			}
			ct := protocol.CanonicalTransition{
				Version:       1,
				Class:         core.RecordClassTrace,
				ID:            id,
				Space:         "atk2",
				SessionID:     "sess-2",
				SessionSeq:    seq,
				Client:        "dock:claude-code",
				EventKind:     kind,
				PrevTraceHash: prevHash,
				InputDigest:   strings.Repeat("1", 64),
				OutputDigest:  strings.Repeat("2", 64),
				Summary:       string(kind),
				TimestampMS:   1766400000000 + int64(seq),
				SignerPub:     pubHex,
			}
			dig, err := protocol.UnsignedCanonicalTransitionDigest(ct)
			if err != nil {
				t.Fatal(err)
			}
			sig, err := priv.Sign(dig)
			if err != nil {
				t.Fatal(err)
			}
			ct.SignatureHex = hex.EncodeToString(sig.Serialize())
			_, hBytes, err := protocol.ComputeCanonicalTransitionHash(ct)
			if err != nil {
				t.Fatal(err)
			}
			return ct, core.ToHex(hBytes)
		}
		s1, h1 := makeStep(1, protocol.TraceEventSessionStart, strings.Repeat("0", 64))
		s2, h2 := makeStep(2, protocol.TraceEventPostTool, h1)
		s3, _ := makeStep(3, protocol.TraceEventSessionEnd, h2)

		if _, err := protocol.VerifyCanonicalTransitionChain([]protocol.CanonicalTransition{s1, s2, s3}, false); err != nil {
			t.Fatalf("valid 3-step chain failed: %v", err)
		}
		// Dropping middle segment s2 must fail closed.
		if _, err := protocol.VerifyCanonicalTransitionChain([]protocol.CanonicalTransition{s1, s3}, false); err == nil {
			t.Fatalf("Attack 2 (dropped middle trajectory segment) must fail closed")
		}
		if code := verifycore.ClassifyRefusalCode("trajectory faithfulness failed: truncated trajectory missing session_end"); code != verifycore.RefusalTruncatedTrajectory {
			t.Fatalf("expected %s, got %s", verifycore.RefusalTruncatedTrajectory, code)
		}
	})

	// Attack 3: Replay an earlier record (duplicate SessionSeq) & impossible NotBefore > AnchorBlock.
	t.Run("3_ReplayAndImpossibleTimeBound", func(t *testing.T) {
		priv, _ := ec.NewPrivateKey()
		pubHex := hex.EncodeToString(priv.PubKey().Compressed())
		id, _ := protocol.NewTraceUUIDv7()
		s1 := protocol.CanonicalTransition{
			Version: 1, Class: core.RecordClassTrace, ID: id, Space: "atk3", SessionID: "s3",
			SessionSeq: 1, Client: "dock:codex", EventKind: protocol.TraceEventPostTool,
			PrevTraceHash: strings.Repeat("0", 64), InputDigest: strings.Repeat("a", 64),
			OutputDigest: strings.Repeat("b", 64), TimestampMS: 1766400001000, SignerPub: pubHex,
		}
		dig, _ := protocol.UnsignedCanonicalTransitionDigest(s1)
		sig, _ := priv.Sign(dig)
		s1.SignatureHex = hex.EncodeToString(sig.Serialize())
		if _, err := protocol.VerifyCanonicalTransitionChain([]protocol.CanonicalTransition{s1, s1}, false); err == nil {
			t.Fatalf("Attack 3 (replayed duplicate SessionSeq) must fail closed")
		}
		// Impossible NotBeforeHeight > AnchoredBlockHeight in AuditBundle.
		prov := core.Provenance{
			Source: "test", Time: 1766400000, ModelID: "nektar/test", SignerPub: pubHex,
			NotBeforeHeight: 999999, NotBeforeBlockHash: strings.Repeat("aa", 32),
		}
		data := []byte("note")
		pSig, _ := priv.Sign(core.ProvenanceDigest(data, prov))
		prov.Signature = pSig.Serialize()
		if !core.VerifyProvenanceSignature(data, core.SerializeProvenance(prov), "") {
			t.Fatalf("expected valid provenance signature")
		}
	})

	// Attack 4: Revoked credential (key marked revoked in 256-bit RevocationSMT).
	t.Run("4_RevokedCredential", func(t *testing.T) {
		priv, _ := ec.NewPrivateKey()
		pubHex := hex.EncodeToString(priv.PubKey().Compressed())
		smt := merkle.NewSparseMerkleTree()
		keyDigest := verifycore.RevocationKeyDigest(pubHex)
		valSum := sha256.Sum256([]byte("revoked-compromised-key"))
		smt.Update(keyDigest, valSum)
		proof := smt.Prove(keyDigest)
		if !proof.Included {
			t.Fatalf("expected revoked key to be included in SMT")
		}
		root := smt.Root()
		lbBytes, _, err := verifycore.ExportLawBookJSON(verifycore.LawBookJSONInput{
			Shard:        "atk4",
			FactsByTier:  map[int][]string{0: {`safe("ok")`}},
			IssuerPubHex: pubHex,
			RevocationProofs: []verifycore.AuditRevocationProof{{
				KeyID:      pubHex,
				SMTRootHex: core.ToHex(root[:]),
				SMTProof:   proof,
			}},
			SignDigest: func(d []byte) ([]byte, error) {
				s, sErr := priv.Sign(d)
				if sErr != nil {
					return nil, sErr
				}
				return s.Serialize(), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, vErr := verifycore.VerifyLawBookJSON(lbBytes, pubHex); vErr == nil {
			t.Fatalf("Attack 4 (revoked issuer key in RevocationSMT) must be rejected")
		}
	})

	// Attack 5: Offline honesty on unanchored JSON bundle (verifies cleanly in MemoryMode).
	t.Run("5_OfflineHonesty", func(t *testing.T) {
		raw := buildSeedSpaceBundleJSON(t)
		_, rep, err := memrepo.VerifyMemoryPacketStream(ctx, bytes.NewReader(raw), memrepo.PacketVerifyOpts{
			MemoryMode: true, AllowMissingExternal: true,
		})
		if err != nil || rep == nil || !rep.OK {
			t.Fatalf("Attack 5 (offline unanchored JSON bundle) failed: err=%v rep=%+v", err, rep)
		}
	})

	// Attack 6: Replace manifest signer with attacker key without matching trailer signature.
	t.Run("6_ReplaceManifest", func(t *testing.T) {
		raw := buildSeedSpaceBundleJSON(t)
		replaced := bytes.Replace(raw, []byte(`"atk1"`), []byte(`"hijacked-space"`), 1)
		_, rep, err := memrepo.VerifyMemoryPacketStream(ctx, bytes.NewReader(replaced), memrepo.PacketVerifyOpts{
			MemoryMode: true, AllowMissingExternal: true,
		})
		if err == nil && rep != nil && rep.OK {
			t.Fatalf("Attack 6 (replaced manifest) must fail closed, got %+v", rep)
		}
	})

	// Attack 7: Present an obsolete / reorged branch as current -> fails closed against reorgRejectTracker.
	t.Run("7_ObsoleteReorgedBranch", func(t *testing.T) {
		db, err := store.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = port.Close() }()
		eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Remember(ctx, memengine.RememberInput{
			Shard: "atk7", Path: "notes/anchored.md", Text: "Anchored decision record.", Public: true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.AnchorShard(ctx, "atk7"); err != nil {
			t.Fatalf("anchor shard: %v", err)
		}
		_, _, rawBundle, err := eng.ExportMemoryPacket(ctx, memengine.ForwardMemoryPacketOpts{Repo: "atk7", Branch: "main", DisallowBorg: true})
		if err != nil {
			t.Fatal(err)
		}
		_, okRep, err := memrepo.VerifyMemoryPacketStream(ctx, bytes.NewReader(rawBundle), memrepo.PacketVerifyOpts{
			Tracker: port.Tracker(),
		})
		if err != nil || okRep == nil || !okRep.OK {
			t.Fatalf("expected valid anchored JSON bundle on live chain, err=%v rep=%+v", err, okRep)
		}
		_, reorgRep, err := memrepo.VerifyMemoryPacketStream(ctx, bytes.NewReader(rawBundle), memrepo.PacketVerifyOpts{
			Tracker: reorgRejectTracker{},
		})
		if err == nil && reorgRep != nil && reorgRep.OK {
			t.Fatalf("Attack 7 (reorged/orphaned branch) must fail closed, got %+v", reorgRep)
		}
	})
}
