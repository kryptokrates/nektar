package verifycore

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"

	"github.com/kryptokrates/nektar-core/merkle"
)

func TestProofHeaderTokenRoundTripDeduplicationAndBounds(t *testing.T) {
	sharedBEEF := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 64)
	bundle := &AuditBundle{
		Version: 1,
		Network: "main",
		Citations: map[string]AuditFragmentEvidence{
			"finance#1": {
				Shard: "finance", Seq: 1, HDP: strings.Repeat("1", 64),
				Proof: &contracts.ProofBundle{AnchorBEEF: sharedBEEF},
			},
			"finance#2": {
				Shard: "finance", Seq: 2, HDP: strings.Repeat("2", 64),
				Proof: &contracts.ProofBundle{AnchorBEEF: sharedBEEF},
			},
		},
		AdjudicationAnchorBEEF: sharedBEEF,
	}

	tok, err := EncodeProofHeaderToken(bundle)
	if err != nil {
		t.Fatalf("EncodeProofHeaderToken: %v", err)
	}
	if !strings.HasPrefix(tok, ProofHeaderTokenPrefix) || len(tok) > MaxProofHeaderTokenBytes {
		t.Fatalf("invalid proof token prefix/len: len=%d", len(tok))
	}

	decoded, err := DecodeProofHeaderToken(tok)
	if err != nil {
		t.Fatalf("DecodeProofHeaderToken: %v", err)
	}
	if !bytes.Equal(decoded.AdjudicationAnchorBEEF, sharedBEEF) ||
		!bytes.Equal(decoded.Citations["finance#1"].Proof.AnchorBEEF, sharedBEEF) ||
		!bytes.Equal(decoded.Citations["finance#2"].Proof.AnchorBEEF, sharedBEEF) {
		t.Fatal("BEEF pool deduplication roundtrip corrupted AnchorBEEF bytes")
	}

	// Oversized limit MUST return ErrProofTokenTooLarge.
	if _, err := EncodeProofHeaderTokenWithLimit(bundle, 32); err == nil {
		t.Fatal("expected tiny maxBytes ceiling to fail closed")
	}

	// Inline JSON and raw base64url fallbacks decode cleanly; malformed inputs fail closed.
	rawJSON, _ := json.Marshal(decoded)
	if b2, err := DecodeProofHeaderToken(string(rawJSON)); err != nil || b2.Network != "main" {
		t.Fatalf("inline JSON decode failed: err=%v", err)
	}
	if b3, err := DecodeProofHeaderToken(base64.RawURLEncoding.EncodeToString(rawJSON)); err != nil || b3.Network != "main" {
		t.Fatalf("base64url decode failed: err=%v", err)
	}
	for _, bad := range []string{"", "nektarp1.!!!", "nektarp1." + strings.Repeat("A", MaxProofHeaderTokenBytes*5), "not-valid"} {
		if _, err := DecodeProofHeaderToken(bad); err == nil {
			t.Fatalf("expected invalid token %q to fail closed", bad[:min(len(bad), 24)])
		}
	}

	// Decompression bomb (>2 MiB zeros compressed into tiny flate stream) MUST fail closed.
	var bombBuf bytes.Buffer
	zw, _ := flate.NewWriter(&bombBuf, flate.BestCompression)
	_, _ = zw.Write(bytes.Repeat([]byte{' '}, MaxProofTokenDecompressedBytes+4096))
	_ = zw.Close()
	bombTok := ProofHeaderTokenPrefix + base64.RawURLEncoding.EncodeToString(bombBuf.Bytes())
	if _, err := DecodeProofHeaderToken(bombTok); err == nil {
		t.Fatal("SECURITY FAILURE: flate decompression bomb exceeded cap without error")
	}
}

func TestInstanceDAGVerifyCycleSignatureAndTamper(t *testing.T) {
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())

	leaf1 := core.SHA256([]byte("frag-1"))
	leaf2 := core.SHA256([]byte("frag-2"))
	leaves := [][]byte{leaf1, leaf2}
	batchRoot, err := merkle.MerkleRoot(leaves)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := merkle.ComputeMerkleProof(leaves, 0)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := merkle.ComputeMerkleProof(leaves, 1)
	if err != nil {
		t.Fatal(err)
	}
	mmr, err := merkle.NewMMR([][]byte{batchRoot})
	if err != nil {
		t.Fatal(err)
	}
	mmrProof, err := mmr.ProveInclusion(0)
	if err != nil {
		t.Fatal(err)
	}
	headMMR := hex.EncodeToString(mmr.Root())

	bundle := InstanceDAGBundle{
		Shard:       "finance",
		HeadMMRRoot: headMMR,
		BatchCount:  1,
		Vertices: []InstanceDAGVertex{
			{
				Shard:         "finance",
				Seq:           1,
				HDP:           strings.Repeat("1", 64),
				Leaf:          hex.EncodeToString(leaf1),
				BatchN:        0,
				BatchSize:     2,
				BatchRoot:     hex.EncodeToString(batchRoot),
				BatchProof:    p1,
				BatchMMRProof: mmrProof,
			},
			{
				Shard:         "finance",
				Seq:           2,
				HDP:           strings.Repeat("2", 64),
				Leaf:          hex.EncodeToString(leaf2),
				BatchN:        0,
				BatchSize:     2,
				BatchRoot:     hex.EncodeToString(batchRoot),
				BatchProof:    p2,
				BatchMMRProof: mmrProof,
			},
		},
		Edges: []InstanceLineageEdge{{
			FromShard:  "finance",
			FromSeq:    2,
			ToShard:    "finance",
			ToSeq:      1,
			TargetLeaf: hex.EncodeToString(leaf1),
		}},
	}
	dig, err := ComputeInstanceDAGDigest(bundle)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := priv.Sign(dig)
	if err != nil {
		t.Fatal(err)
	}
	bundle.BundleDigest = hex.EncodeToString(dig)
	bundle.IssuerPub = pubHex
	bundle.IssuerSig = hex.EncodeToString(sig.Serialize())

	if err := VerifyInstanceDAG(&bundle); err != nil {
		t.Fatalf("VerifyInstanceDAG(valid): %v", err)
	}

	// Cycle 1 -> 2 -> 1 MUST fail closed.
	cyclic := bundle
	cyclic.Edges = append(append([]InstanceLineageEdge(nil), bundle.Edges...), InstanceLineageEdge{
		FromShard: "finance", FromSeq: 1, ToShard: "finance", ToSeq: 2, TargetLeaf: hex.EncodeToString(leaf2),
	})
	if err := VerifyInstanceDAG(&cyclic); err == nil {
		t.Fatal("expected cyclic InstanceDAG to fail VerifyInstanceDAG")
	}

	// Forged signature MUST fail closed.
	badSig := bundle
	badSig.Shard = "other-shard"
	if err := VerifyInstanceDAG(&badSig); err == nil {
		t.Fatal("expected mutated signed InstanceDAG to fail signature verification")
	}

	// Nil bundle MUST fail closed.
	if err := VerifyInstanceDAG(nil); err == nil {
		t.Fatal("expected nil InstanceDAGBundle to fail")
	}
}

func TestLawBookZipTamperRulesPolicyAndSignature(t *testing.T) {
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())
	otherPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	otherPub := hex.EncodeToString(otherPriv.PubKey().Compressed())

	zipBytes, _, err := ExportLawBookZip(LawBookZipInput{
		Shard:        "ops",
		FactsByTier:  map[int][]string{25: {`approved("swisscom")`, `cap(50000)`}},
		RulesByTier:  map[int][]string{25: {`allow(V) :- approved(V).`}},
		PolicyRules:  []string{`permit(P, "read", R) :- principal(P, L, _), resource(R, RL, _, _), :ge(L, RL).`},
		IssuerPubHex: pubHex,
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

	// Wrong expected publisher key MUST fail closed.
	if _, err := VerifyLawBookZip(zipBytes, otherPub); err == nil {
		t.Fatal("expected wrong expectedIssuerPubHex to fail VerifyLawBookZip")
	}

	// Tampering rules/tier_25.mg MUST trigger RulesRoot mismatch.
	badRules := tamperZipEntry(t, zipBytes, "rules/tier_25.mg", func(_ []byte) []byte {
		return []byte("allow(V) :- cap(50000).\n")
	})
	if _, err := VerifyLawBookZip(badRules, pubHex); err == nil {
		t.Fatal("expected tampered rules/tier_25.mg to fail VerifyLawBookZip")
	}

	// Tampering policies/policy_dag.mg MUST trigger PolicyRoot mismatch.
	badPol := tamperZipEntry(t, zipBytes, "policies/policy_dag.mg", func(_ []byte) []byte {
		return []byte("permit(P, \"write\", R) :- principal(P, _, _), resource(R, _, _, _).\n")
	})
	if _, err := VerifyLawBookZip(badPol, pubHex); err == nil {
		t.Fatal("expected tampered policies/policy_dag.mg to fail VerifyLawBookZip")
	}

	// Non-zip garbage MUST fail closed.
	if _, err := VerifyLawBookZip([]byte("not a zip archive"), pubHex); err == nil {
		t.Fatal("expected non-zip bytes to fail VerifyLawBookZip")
	}
}

func FuzzDecodeProofHeaderToken(f *testing.F) {
	f.Add("")
	f.Add("nektarp1.eJyrVkrLz1eyUkpKLFKqBQAA__8")
	f.Add(`{"version":"1"}`)
	f.Add("nektarp1.invalid!!!")
	f.Fuzz(func(t *testing.T, tok string) {
		b, err := DecodeProofHeaderToken(tok)
		if err != nil || b == nil {
			return
		}
		_, _ = VerifyAuditBundle(context.Background(), b, AuditVerifyOptions{OfflineStructural: true})
	})
}

func FuzzVerifyLawBookZip(f *testing.F) {
	var emptyZip bytes.Buffer
	zw := zip.NewWriter(&emptyZip)
	_ = zw.Close()
	f.Add(emptyZip.Bytes())
	f.Add([]byte("PK\x03\x04corrupt"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = VerifyLawBookZip(raw, "")
	})
}

func FuzzVerifyAuditBundleJSON(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"version":"1","receipt":{"answer":"ok"}}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var b AuditBundle
		if err := json.Unmarshal(raw, &b); err != nil {
			return
		}
		ver, err := VerifyAuditBundle(context.Background(), &b, AuditVerifyOptions{OfflineStructural: true})
		if err == nil && ver != nil && ver.OK && b.Receipt.IssuerSig == "" {
			t.Fatal("SECURITY FAILURE: unsigned AuditBundle verified as OK")
		}
	})
}
