package verifycore

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	dsecp "github.com/decred/dcrd/dcrec/secp256k1/v4"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
)

func buildTestHubProofBundle(t *testing.T, hubLeaves [][]byte, leafIdx int) contracts.ProofBundle {
	t.Helper()
	priv, err := dsecp.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().SerializeCompressed())
	pkh := core.Hash160(priv.PubKey().SerializeCompressed())
	shardID := hex.EncodeToString(pkh)

	tree, err := core.BuildTree(hubLeaves)
	if err != nil {
		t.Fatal(err)
	}
	mp, err := core.ComputeMerkleProof(hubLeaves, leafIdx)
	if err != nil {
		t.Fatal(err)
	}
	rp := core.ChainRp(core.Zero32Bytes(), tree.Root, uint64(len(hubLeaves)))
	mmr, _ := core.NewMMR(nil)
	_, _ = mmr.Append(tree.Root)
	mmrRoot := mmr.Root()
	stateQ := core.ChainStateQ(core.Zero32Bytes(), tree.Root, core.Zero32Bytes(), mmrRoot)

	st := contracts.AnchorState{
		Shard:     shardID,
		OwnerPub:  pubHex,
		OwnerPKH:  pkh,
		N:         0,
		Size:      uint64(len(hubLeaves)),
		R:         tree.Root,
		Rp:        rp,
		StateHash: stateQ,
		MmrRoot:   mmrRoot,
	}
	lockScript, err := contracts.EncodeAnchorLockingScript(st)
	if err != nil {
		t.Fatal(err)
	}
	tx := transaction.NewTransaction()
	_ = tx.AddInputFrom("1111111111111111111111111111111111111111111111111111111111111111", 0, "76a914000000000000000000000000000000000000000088ac", 1000, nil)
	tx.Inputs[0].UnlockingScript = &script.Script{}
	tx.AddOutput(&transaction.TransactionOutput{Satoshis: 1, LockingScript: lockScript})
	beefBytes, err := tx.AtomicBEEF(false)
	if err != nil {
		t.Fatal(err)
	}
	txid := tx.TxID().String()
	pathHex := make([]string, len(mp.Siblings))
	for i, s := range mp.Siblings {
		pathHex[i] = core.ToHex(s)
	}
	link := contracts.AnchorLink{
		TxID:        txid,
		OutputIndex: 0,
		N:           0,
		Size:        uint64(len(hubLeaves)),
		R:           core.ToHex(tree.Root),
		Rp:          core.ToHex(rp),
		StateHash:   core.ToHex(stateQ),
		MmrRoot:     core.ToHex(mmrRoot),
		AnchorBEEF:  beefBytes,
	}
	return contracts.ProofBundle{
		Version:    1,
		Shard:      shardID,
		N:          0,
		Size:       uint64(len(hubLeaves)),
		Leaf:       core.ToHex(hubLeaves[leafIdx]),
		LeafIndex:  leafIdx,
		Path:       pathHex,
		Anchor:     link,
		ChainTail:  []contracts.AnchorLink{link},
		AnchorBEEF: beefBytes,
	}
}

func TestCompositeNotarizationProofAndOddLeafDuplicationDefense(t *testing.T) {
	submitterPriv, err := dsecp.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	submitterPub := hex.EncodeToString(submitterPriv.PubKey().SerializeCompressed())

	// Odd 3-leaf Space Merkle tree (classic CVE-2012-2459 target if SpaceBatchSize were unpinned!).
	spaceLeaves := [][]byte{
		core.DSHA256([]byte("note-leaf-0")),
		core.DSHA256([]byte("trace-leaf-1")),
		core.DSHA256([]byte("note-leaf-2")),
	}
	spaceTree, err := core.BuildTree(spaceLeaves)
	if err != nil {
		t.Fatal(err)
	}
	spaceRootHex := core.ToHex(spaceTree.Root)
	spaceMP, err := core.ComputeMerkleProof(spaceLeaves, 2)
	if err != nil {
		t.Fatal(err)
	}
	spacePathHex := make([]string, len(spaceMP.Siblings))
	for i, s := range spaceMP.Siblings {
		spacePathHex[i] = core.ToHex(s)
	}

	batchDigest, err := core.SponsoredSpaceBatchDigest(spaceRootHex, uint64(len(spaceLeaves)))
	if err != nil {
		t.Fatal(err)
	}
	sigBytes, err := core.FastSignWithPriv(submitterPriv, batchDigest)
	if err != nil {
		t.Fatal(err)
	}

	hubLeaf0, err := core.ComputeHubNotarizeLeaf(spaceRootHex, submitterPub)
	if err != nil {
		t.Fatal(err)
	}
	otherLeaf := core.DSHA256([]byte("other-user-hub-leaf"))
	hubPB := buildTestHubProofBundle(t, [][]byte{otherLeaf, hubLeaf0}, 1)

	cnp := &CompositeNotarizationProof{
		Version:         1,
		SpaceLeaf:       core.ToHex(spaceLeaves[2]),
		SpaceLeafIndex:  2,
		SpaceBatchSize:  3,
		SpacePath:       spacePathHex,
		SpaceMerkleRoot: spaceRootHex,
		SpaceBatchSig:   hex.EncodeToString(sigBytes),
		SubmitterPub:    submitterPub,
		HubProof:        hubPB,
	}

	state, err := VerifyCompositeNotarizationProof(context.Background(), cnp, AuditVerifyOptions{OfflineStructural: true})
	if err != nil || state != "mined" {
		t.Fatalf("VerifyCompositeNotarizationProof valid proof failed: state=%q err=%v", state, err)
	}

	// Attack 1 (CVE-2012-2459 odd-leaf duplication): claim SpaceBatchSize=4, SpaceLeafIndex=3 under the
	// exact same SpaceMerkleRoot! SpaceBatchSig pins SpaceBatchSize=3 so this MUST fail closed.
	dupAttack := *cnp
	dupAttack.SpaceBatchSize = 4
	dupAttack.SpaceLeafIndex = 3
	if _, err := VerifyCompositeNotarizationProof(context.Background(), &dupAttack, AuditVerifyOptions{OfflineStructural: true}); err == nil {
		t.Fatal("expected CVE-2012-2459 odd-leaf duplication attack to fail closed")
	}

	// Attack 2 (0x03 domain confusion): substitute raw SpaceMerkleRoot directly into HubProof.Leaf without 0x03 tag.
	rawRootHubPB := buildTestHubProofBundle(t, [][]byte{otherLeaf, spaceTree.Root}, 1)
	confuseAttack := *cnp
	confuseAttack.HubProof = rawRootHubPB
	if _, err := VerifyCompositeNotarizationProof(context.Background(), &confuseAttack, AuditVerifyOptions{OfflineStructural: true}); err == nil || !strings.Contains(err.Error(), "0x03") {
		t.Fatalf("expected 0x03 Hub leaf domain-separation check to reject raw root substitution, got %v", err)
	}
}
