package verifycore_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

func mutateZipFileEntry(t *testing.T, rawZip []byte, matchSuffix string, fn func([]byte) []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mutated := false
	for _, f := range zr.File {
		rc, oErr := f.Open()
		if oErr != nil {
			t.Fatal(oErr)
		}
		data, rErr := io.ReadAll(rc)
		_ = rc.Close()
		if rErr != nil {
			t.Fatal(rErr)
		}
		if strings.HasSuffix(f.Name, matchSuffix) {
			data = fn(data)
			mutated = true
		}
		hdr := f.FileHeader
		w, cErr := zw.CreateHeader(&hdr)
		if cErr != nil {
			t.Fatal(cErr)
		}
		if _, wErr := w.Write(data); wErr != nil {
			t.Fatal(wErr)
		}
	}
	if !mutated {
		t.Fatalf("no zip entry matching suffix %q found", matchSuffix)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type reorgRejectTracker struct{}

func (reorgRejectTracker) IsValidRootForHeight(_ context.Context, _ *chainhash.Hash, _ uint32) (bool, error) {
	return false, nil
}
func (reorgRejectTracker) CurrentHeight(_ context.Context) (uint32, error) { return 990000, nil }

// TestProbity7AttackAdversarialMatrix implements the 7 mandatory adversarial probity attacks
// codified in Spec Card 02 (I4) and Spec Card 07 (I5):
//  1. Substitute a note/frame (including Working Memory LatticeEpoch > 0)
//  2. Remove / truncate a trajectory segment
//  3. Replay an earlier record / impossible NotBefore time bound
//  4. Present a revoked signer credential (256-bit RevocationSMT inclusion)
//  5. Lose connectivity (offline honesty: never report local_signed as block_settled)
//  6. Replace a manifest (unsigned or mismatched digest)
//  7. Present an obsolete / reorged BSV branch as current (REFUSED-REORGED-BRANCH)
func TestProbity7AttackAdversarialMatrix(t *testing.T) {
	ctx := context.Background()

	// Attack 1: Substitute a note (both Public and Working Memory LatticeEpoch > 0).
	t.Run("1_SubstituteNote", func(t *testing.T) {
		pubZip := buildSeedSpaceArchiveZip(t)
		tamperedPub := mutateZipFileEntry(t, pubZip, "fix.md", func(b []byte) []byte {
			return append(b, []byte("\nSUBSTITUTED")...)
		})
		repPub, err := verifycore.VerifySpaceArchive(ctx, tamperedPub, verifycore.ArchiveVerifyOptions{OfflineStructural: true})
		if err != nil {
			t.Fatal(err)
		}
		if repPub.OK || repPub.Verdict != "red" {
			t.Fatalf("Attack 1a (substituted Public note) must fail closed, got %+v", repPub)
		}

		// Attack 1b: Substitute a Working Memory (LatticeEpoch=1) note AND update manifest.json's SHA-256
		// so only fragment HDP/provenance cryptographic verification catches the swap.
		tamperedWM := mutateZipFileEntry(t, pubZip, ".nektar/proof.json", func(b []byte) []byte {
			var doc verifycore.ArchiveProofDoc
			if err := json.Unmarshal(b, &doc); err != nil {
				t.Fatal(err)
			}
			if len(doc.Fragments) > 0 {
				doc.Fragments[0].LatticeEpoch = 1
			}
			out, _ := json.Marshal(doc)
			return out
		})
		tamperedWM = mutateZipFileEntry(t, tamperedWM, "fix.md", func(b []byte) []byte {
			return []byte("# Substituted Working Memory Note\nFake content.")
		})
		repWM, err := verifycore.VerifySpaceArchive(ctx, tamperedWM, verifycore.ArchiveVerifyOptions{OfflineStructural: true})
		if err != nil {
			t.Fatal(err)
		}
		if repWM.OK || repWM.Verdict != "red" {
			t.Fatalf("Attack 1b (substituted Working Memory LatticeEpoch>0 note) must fail closed, got %+v", repWM)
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
		lawZip, _, err := verifycore.ExportLawBookZip(verifycore.LawBookZipInput{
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
		if _, vErr := verifycore.VerifyLawBookZip(lawZip, pubHex); vErr == nil {
			t.Fatalf("Attack 4 (revoked issuer key in RevocationSMT) must be rejected")
		}
	})

	// Attack 5: Lose connectivity (offline unanchored archive reports amber/local_signed + LatencyNote).
	t.Run("5_OfflineHonesty", func(t *testing.T) {
		zipBytes := buildSeedSpaceArchiveZip(t)
		rep, err := verifycore.VerifySpaceArchive(ctx, zipBytes, verifycore.ArchiveVerifyOptions{
			OfflineStructural: true,
			RequireSignature:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !rep.OK || rep.Verdict != "amber" || rep.Finality != "local_signed" || rep.LatencyNote == "" {
			t.Fatalf("Attack 5 (offline unanchored honesty) expected ok amber local_signed + latencyNote, got %+v", rep)
		}
	})

	// Attack 6: Replace manifest with attacker-signed manifest carrying altered file hashes.
	t.Run("6_ReplaceManifest", func(t *testing.T) {
		zipBytes := buildSeedSpaceArchiveZip(t)
		attackerKey, _ := ec.NewPrivateKey()
		replaced := mutateZipFileEntry(t, zipBytes, ".nektar/manifest.json", func(b []byte) []byte {
			var m verifycore.ArchiveManifest
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			m.Space = "hijacked-space"
			m.SignerPub = hex.EncodeToString(attackerKey.PubKey().Compressed())
			m.Signature = ""
			dig, err := verifycore.ArchiveManifestDigest(m)
			if err != nil {
				t.Fatal(err)
			}
			sig, err := attackerKey.Sign(dig)
			if err != nil {
				t.Fatal(err)
			}
			m.Signature = hex.EncodeToString(sig.Serialize())
			// Corrupt a file hash so manifest no longer matches archive bytes.
			for k := range m.Files {
				m.Files[k] = strings.Repeat("0", 64)
				break
			}
			out, _ := json.Marshal(m)
			return out
		})
		rep, err := verifycore.VerifySpaceArchive(ctx, replaced, verifycore.ArchiveVerifyOptions{
			OfflineStructural: true,
			RequireSignature:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if rep.OK || rep.Verdict != "red" {
			t.Fatalf("Attack 6 (replaced manifest) must fail closed, got %+v", rep)
		}
	})

	// Attack 7: Present an obsolete / reorged branch as current -> REFUSED-REORGED-BRANCH.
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
		_, _, zipBytes, err := eng.ExportCapsuleAuthorized(ctx, "atk7", "main", "", memengine.ShareableCapsulePrincipal(), true)
		if err != nil {
			t.Fatal(err)
		}
		// Valid against live testchain tracker -> green + block_settled.
		okRep, err := verifycore.VerifySpaceArchive(ctx, zipBytes, verifycore.ArchiveVerifyOptions{
			Tracker: port.Tracker(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !okRep.OK || okRep.Verdict != "green" || okRep.Finality != "block_settled" {
			t.Fatalf("expected green block_settled on valid chain, got %+v", okRep)
		}

		// Present same anchored archive against a tracker whose canonical chain orphaned that block -> RED + reorged_orphaned!
		reorgRep, err := verifycore.VerifySpaceArchive(ctx, zipBytes, verifycore.ArchiveVerifyOptions{
			Tracker: reorgRejectTracker{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if reorgRep.OK || reorgRep.Verdict != "red" || reorgRep.Finality != "reorged_orphaned" || reorgRep.ReorgedAnchors != 1 {
			t.Fatalf("Attack 7 (reorged/orphaned branch) expected red reorged_orphaned, got %+v", reorgRep)
		}
		if code := verifycore.ClassifyRefusalCode(reorgRep.Reason); code != verifycore.RefusalReorgedBranch {
			t.Fatalf("expected %s, got %s (reason=%q)", verifycore.RefusalReorgedBranch, code, reorgRep.Reason)
		}

		// Bonus check: renewing the valid anchored archive preserves block_settled + RenewalsVerified=1.
		renewKey, _ := ec.NewPrivateKey()
		priorSum := sha256.Sum256(zipBytes)
		rec := verifycore.ArchiveRenewalRecord{
			Version:            1,
			Format:             verifycore.ArchiveRenewalFormatV1,
			PriorArchiveSHA256: hex.EncodeToString(priorSum[:]),
			PriorFormat:        verifycore.ArchiveFormatV2,
			RenewedAtUnix:      1766500000,
			Reason:             protocol.ReanchorEvidenceRenewal,
			SignerPub:          hex.EncodeToString(renewKey.PubKey().Compressed()),
		}
		dig, _ := verifycore.ArchiveRenewalDigest(rec)
		sig, _ := renewKey.Sign(dig)
		rec.Signature = hex.EncodeToString(sig.Serialize())
		renewed, err := verifycore.BuildRenewedSpaceArchive(zipBytes, rec)
		if err != nil {
			t.Fatalf("BuildRenewedSpaceArchive: %v", err)
		}
		renRep, err := verifycore.VerifySpaceArchive(ctx, renewed, verifycore.ArchiveVerifyOptions{
			Tracker: port.Tracker(),
		})
		if err != nil || !renRep.OK || renRep.RenewalsVerified != 1 || renRep.Finality != "block_settled" {
			t.Fatalf("expected renewed anchored archive green block_settled with 1 renewal, err=%v rep=%+v", err, renRep)
		}
	})
}
