package verifycore

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"

	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

var tagInstanceDAGSigV1 = []byte("nektar:instancedag-sig:v1")

// InstanceDAGVertex is one predicate-selected vertex in an anchored InstanceDAG (§17)
// together with its Merkle batch inclusion proof and MMR batch-accumulator inclusion proof.
type InstanceDAGVertex struct {
	Shard         string                    `json:"shard"`
	Seq           int64                     `json:"seq"`
	AORGKind      protocol.AORGKind         `json:"aorgKind,omitempty"`
	HDP           string                    `json:"hdp"`
	Leaf          string                    `json:"leaf"`
	BatchN        int64                     `json:"batchN"`
	BatchSize     int                       `json:"batchSize"`
	BatchRoot     string                    `json:"batchRoot"`
	AnchorTxID    string                    `json:"anchorTxid"`
	MatchedAtoms  []string                  `json:"matchedAtoms,omitempty"`
	Refines       []core.RefinementEdge     `json:"refines,omitempty"`
	BatchProof    *merkle.MerkleProof       `json:"batchProof"`
	BatchMMRProof *merkle.MMRInclusionProof `json:"batchMmrProof,omitempty"`
}

// InstanceDAGBundle is a self-contained, predicate-filtered, cryptographically signed AORG subgraph G(I, Psi) (§17)
// verifiable 100% offline in CLI, server, and verifycore against HeadMMRRoot and IssuerPub.
type InstanceDAGBundle struct {
	Shard        string                `json:"shard"`
	Predicates   []string              `json:"predicates,omitempty"`
	ClassFilter  string                `json:"classFilter,omitempty"`
	ContextTag   string                `json:"contextTag,omitempty"`
	ScopedRules  []string              `json:"scopedRules,omitempty"`
	HeadMMRRoot  string                `json:"headMmrRoot"`
	BatchCount   int                   `json:"batchCount"`
	Timestamp    int64                 `json:"timestamp,omitempty"`
	BundleDigest string                `json:"bundleDigest,omitempty"`
	IssuerPub    string                `json:"issuerPub,omitempty"`
	IssuerSig    string                `json:"issuerSig,omitempty"`
	Vertices     []InstanceDAGVertex   `json:"vertices"`
	Edges        []InstanceLineageEdge `json:"edges,omitempty"`
}

// ComputeInstanceDAGDigest computes H(G'_{A'} || Psi || tau) over the canonical unsigned InstanceDAGBundle (§17).
func ComputeInstanceDAGDigest(b InstanceDAGBundle) ([]byte, error) {
	b.BundleDigest = ""
	b.IssuerPub = ""
	b.IssuerSig = ""
	raw, err := core.CanonicalJSON(b)
	if err != nil {
		return nil, err
	}
	return core.DSHA256(core.Concat(tagInstanceDAGSigV1, raw)), nil
}

// VerifyInstanceDAG cryptographically verifies offline (zero SQLite, zero network) that:
//  1. Every vertex belongs to its anchored batch Merkle root (with CVE-2012-2459 exact tree-height bound).
//  2. Every batch root belongs to bundle.HeadMMRRoot via MMR inclusion proof.
//  3. The AORG edge graph is strictly acyclic and target leaves match committed vertices.
//  4. When IssuerPub or IssuerSig is present, sigma_{A'} verifies over ComputeInstanceDAGDigest.
func VerifyInstanceDAG(bundle *InstanceDAGBundle) error {
	if bundle == nil {
		return errors.New("verifycore: nil InstanceDAGBundle")
	}
	if len(bundle.Vertices) > 0 {
		headMMRBytes, err := hex.DecodeString(strings.TrimSpace(bundle.HeadMMRRoot))
		if err != nil || len(headMMRBytes) != 32 {
			return errors.New("verifycore: invalid 32-byte InstanceDAGBundle.HeadMMRRoot")
		}
		type dagVertexKey struct {
			shard string
			seq   int64
		}
		leafByKey := make(map[dagVertexKey]string, len(bundle.Vertices))
		for i, v := range bundle.Vertices {
			leafBytes, lErr := hex.DecodeString(strings.TrimSpace(v.Leaf))
			if lErr != nil || len(leafBytes) != 32 {
				return fmt.Errorf("verifycore: vertex %d invalid 32-byte leaf", i)
			}
			rootBytes, rErr := hex.DecodeString(strings.TrimSpace(v.BatchRoot))
			if rErr != nil || len(rootBytes) != 32 {
				return fmt.Errorf("verifycore: vertex %d invalid 32-byte batchRoot", i)
			}
			if v.BatchProof == nil || v.BatchSize <= 0 || v.BatchProof.Index < 0 || v.BatchProof.Index >= v.BatchSize {
				return fmt.Errorf("verifycore: vertex %d invalid batchProof/batchSize", i)
			}
			if len(v.BatchProof.Siblings) != merkle.HeightForLeafCount(v.BatchSize) {
				return fmt.Errorf("verifycore: vertex %d sibling depth %d != expected height %d", i, len(v.BatchProof.Siblings), merkle.HeightForLeafCount(v.BatchSize))
			}
			if !merkle.VerifyProof(leafBytes, v.BatchProof, rootBytes) {
				return fmt.Errorf("verifycore: vertex %d (%s#%d) Merkle inclusion proof failed", i, v.Shard, v.Seq)
			}
			if v.BatchMMRProof == nil {
				return fmt.Errorf("verifycore: vertex %d missing batchMmrProof", i)
			}
			if err := merkle.VerifyMMRInclusion(rootBytes, v.BatchMMRProof, headMMRBytes); err != nil {
				return fmt.Errorf("verifycore: vertex %d (%s#%d) MMR inclusion proof failed: %w", i, v.Shard, v.Seq, err)
			}
			leafByKey[dagVertexKey{shard: v.Shard, seq: v.Seq}] = strings.ToLower(v.Leaf)
		}
		adj := make(map[dagVertexKey][]dagVertexKey, len(bundle.Vertices))
		for _, e := range bundle.Edges {
			fromK := dagVertexKey{shard: e.FromShard, seq: e.FromSeq}
			toK := dagVertexKey{shard: e.ToShard, seq: e.ToSeq}
			if wantLeaf, ok := leafByKey[toK]; ok && e.TargetLeaf != "" && !strings.EqualFold(wantLeaf, e.TargetLeaf) {
				return fmt.Errorf("verifycore: edge %s#%d->%s#%d targetLeaf mismatch", e.FromShard, e.FromSeq, e.ToShard, e.ToSeq)
			}
			adj[fromK] = append(adj[fromK], toK)
		}
		color := make(map[dagVertexKey]int, len(bundle.Vertices))
		var dfs func(u dagVertexKey) error
		dfs = func(u dagVertexKey) error {
			color[u] = 1
			for _, nxt := range adj[u] {
				if color[nxt] == 1 {
					return fmt.Errorf("verifycore: cycle detected in InstanceDAG edges (%s#%d -> %s#%d)", u.shard, u.seq, nxt.shard, nxt.seq)
				}
				if color[nxt] == 0 {
					if err := dfs(nxt); err != nil {
						return err
					}
				}
			}
			color[u] = 2
			return nil
		}
		for vk := range leafByKey {
			if color[vk] == 0 {
				if err := dfs(vk); err != nil {
					return err
				}
			}
		}
	}
	if bundle.IssuerPub != "" || bundle.IssuerSig != "" {
		return VerifyInstanceDAGSignature(bundle)
	}
	return nil
}

// VerifyInstanceDAGSigned verifies both Merkle/MMR proofs and a required agent signature sigma_{A'} on bundle (§17).
func VerifyInstanceDAGSigned(bundle *InstanceDAGBundle) error {
	if bundle == nil {
		return errors.New("verifycore: nil InstanceDAGBundle")
	}
	if bundle.IssuerPub == "" || bundle.IssuerSig == "" {
		return errors.New("verifycore: InstanceDAGBundle missing required agent signature")
	}
	return VerifyInstanceDAG(bundle)
}

// VerifyInstanceDAGSignature verifies sigma_{A'} = Sign_{sk_{A'}}(H(G'_{A'} || Psi || tau)) on bundle (§17).
func VerifyInstanceDAGSignature(bundle *InstanceDAGBundle) error {
	if bundle == nil {
		return errors.New("verifycore: nil InstanceDAGBundle")
	}
	pub, _, err := core.ParseStrictCompressedPubKey(bundle.IssuerPub)
	if err != nil {
		return fmt.Errorf("verifycore: invalid InstanceDAG issuerPub: %w", err)
	}
	sig, err := core.ParseStrictLowSDER(bundle.IssuerSig)
	if err != nil {
		return fmt.Errorf("verifycore: invalid InstanceDAG issuerSig: %w", err)
	}
	dig, err := ComputeInstanceDAGDigest(*bundle)
	if err != nil {
		return err
	}
	if bundle.BundleDigest != "" && !strings.EqualFold(core.ToHex(dig), bundle.BundleDigest) {
		return errors.New("verifycore: InstanceDAG bundleDigest mismatch")
	}
	if !sig.Verify(dig, pub) {
		return errors.New("verifycore: InstanceDAG signature verification failed")
	}
	return nil
}
