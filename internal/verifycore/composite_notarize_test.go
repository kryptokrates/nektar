package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	dsecp "github.com/decred/dcrd/dcrec/secp256k1/v4"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"

	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

func buildTestHubProofBundle(t *testing.T, hubLeaves [][]byte, leafIdx int) (contracts.ProofBundle, *contracts.AnchorAuthorship) {
	t.Helper()
	priv, err := dsecp.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().SerializeCompressed())
	pkh := core.Hash160(priv.PubKey().SerializeCompressed())
	shardID := hex.EncodeToString(pkh)

	tree, err := merkle.BuildTree(hubLeaves)
	if err != nil {
		t.Fatal(err)
	}
	mp, err := merkle.ComputeMerkleProof(hubLeaves, leafIdx)
	if err != nil {
		t.Fatal(err)
	}
	rp := core.ChainRp(core.Zero32Bytes(), tree.Root, uint64(len(hubLeaves)))
	mmr, _ := merkle.NewMMR(nil)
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
		Metanet:   true,
	}
	lockScript, err := contracts.EncodeAnchorLockingScript(st)
	if err != nil {
		t.Fatal(err)
	}
	tx := transaction.NewTransaction()
	_ = tx.AddInputFrom("1111111111111111111111111111111111111111111111111111111111111111", 0, "76a914000000000000000000000000000000000000000088ac", 1000, nil)
	tx.Inputs[0].UnlockingScript = &script.Script{}
	tx.AddOutput(&transaction.TransactionOutput{Satoshis: 1, LockingScript: lockScript})
	txHash := tx.TxID()
	isTxid := true
	siblingHash := *txHash
	tx.MerklePath = &transaction.MerklePath{
		BlockHeight: 900000,
		Path: [][]*transaction.PathElement{{{
			Offset: 0,
			Hash:   txHash,
			Txid:   &isTxid,
		}, {
			Offset: 1,
			Hash:   &siblingHash,
		}}},
	}
	beefBytes, err := tx.AtomicBEEF(false)
	if err != nil {
		t.Fatal(err)
	}
	txid := txHash.String()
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
	auth, err := contracts.SignBatchAuthorship(contracts.BatchAuthorshipSpec{
		TxID:          txid,
		Method:        "genesis",
		Shard:         shardID,
		N:             0,
		TimestampUnix: 1700000000,
		RHex:          core.ToHex(tree.Root),
		RpHex:         core.ToHex(rp),
		StateHashHex:  core.ToHex(stateQ),
	}, pubHex, func(digest []byte) ([]byte, error) {
		return core.FastSignWithPriv(priv, digest)
	})
	if err != nil {
		t.Fatal(err)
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
	}, auth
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
	spaceTree, err := merkle.BuildTree(spaceLeaves)
	if err != nil {
		t.Fatal(err)
	}
	spaceRootHex := core.ToHex(spaceTree.Root)
	spaceMP, err := merkle.ComputeMerkleProof(spaceLeaves, 2)
	if err != nil {
		t.Fatal(err)
	}
	spacePathHex := make([]string, len(spaceMP.Siblings))
	for i, s := range spaceMP.Siblings {
		spacePathHex[i] = core.ToHex(s)
	}

	batchDigest, err := protocol.SponsoredSpaceBatchDigest(spaceRootHex, uint64(len(spaceLeaves)))
	if err != nil {
		t.Fatal(err)
	}
	sigBytes, err := core.FastSignWithPriv(submitterPriv, batchDigest)
	if err != nil {
		t.Fatal(err)
	}

	hubLeaf0, err := protocol.ComputeHubNotarizeLeaf(spaceRootHex, submitterPub)
	if err != nil {
		t.Fatal(err)
	}
	otherLeaf := core.DSHA256([]byte("other-user-hub-leaf"))
	hubPB, hubAuth := buildTestHubProofBundle(t, [][]byte{otherLeaf, hubLeaf0}, 1)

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
		HubAuthorship:   hubAuth,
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
	rawRootHubPB, rawRootHubAuth := buildTestHubProofBundle(t, [][]byte{otherLeaf, spaceTree.Root}, 1)
	confuseAttack := *cnp
	confuseAttack.HubProof = rawRootHubPB
	confuseAttack.HubAuthorship = rawRootHubAuth
	if _, err := VerifyCompositeNotarizationProof(context.Background(), &confuseAttack, AuditVerifyOptions{OfflineStructural: true}); err == nil || !strings.Contains(err.Error(), "0x03") {
		t.Fatalf("expected 0x03 Hub leaf domain-separation check to reject raw root substitution, got %v", err)
	}

	// Attack 3 (crypto-audit catch): omitting HubAuthorship MUST fail closed.
	noAuthAttack := *cnp
	noAuthAttack.HubAuthorship = nil
	if _, err := VerifyCompositeNotarizationProof(context.Background(), &noAuthAttack, AuditVerifyOptions{OfflineStructural: true}); err == nil || !strings.Contains(err.Error(), "hubAuthorship") {
		t.Fatalf("expected missing HubAuthorship to fail closed, got %v", err)
	}

	// Attack 4 (crypto-audit catch): ExecutionTraces without matching TraceEvidence MUST fail closed.
	uuid0, _ := protocol.NewTraceUUIDv7()
	fakeStep := protocol.CanonicalTransition{
		Version:       1,
		Class:         core.RecordClassTrace,
		ID:            uuid0,
		Space:         "personal",
		SessionID:     "sess-1",
		SessionSeq:    1,
		Client:        "dock:claude-code",
		EventKind:     protocol.TraceEventPostTool,
		PrevTraceHash: strings.Repeat("0", 64),
		InputDigest:   strings.Repeat("a", 64),
		OutputDigest:  strings.Repeat("b", 64),
		TimestampMS:   1700000000000,
		SignerPub:     submitterPub,
	}
	uDig, _ := protocol.UnsignedCanonicalTransitionDigest(fakeStep)
	uSig, _ := core.FastSignWithPriv(submitterPriv, uDig)
	fakeStep.SignatureHex = hex.EncodeToString(uSig)
	var outVer AuditBundleVerification
	if err := verifyAuditExecutionTracesOffline(context.Background(), &AuditBundle{
		ExecutionTraces: map[string][]protocol.CanonicalTransition{"personal:sess-1": {fakeStep}},
	}, AuditVerifyOptions{OfflineStructural: true}, &outVer); err == nil || !strings.Contains(err.Error(), "TraceEvidence") {
		t.Fatalf("expected ExecutionTraces without TraceEvidence to fail closed, got %v", err)
	}
}

func TestSponsoredRevocationAnchorBindingAcceptsMinedUpgradedBEEFAndRejectsForeignTx(t *testing.T) {
	submitterPriv, err := dsecp.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	submitterPub := hex.EncodeToString(submitterPriv.PubKey().SerializeCompressed())
	shardID := hex.EncodeToString(core.Hash160(submitterPriv.PubKey().SerializeCompressed()))

	spaceLeaves := [][]byte{core.DSHA256([]byte("revocation-leaf-0"))}
	spaceTree, err := merkle.BuildTree(spaceLeaves)
	if err != nil {
		t.Fatal(err)
	}
	spaceRootHex := core.ToHex(spaceTree.Root)
	rpBytes := core.ChainRp(core.Zero32Bytes(), spaceTree.Root, 1)
	rpHex := core.ToHex(rpBytes)
	mmr, _ := merkle.NewMMR(nil)
	_, _ = mmr.Append(spaceTree.Root)
	stateQHex := core.ToHex(core.ChainStateQ(core.Zero32Bytes(), spaceTree.Root, core.Zero32Bytes(), mmr.Root()))

	batchDigest, err := protocol.SponsoredSpaceBatchDigest(spaceRootHex, 1)
	if err != nil {
		t.Fatal(err)
	}
	spaceSig, err := core.FastSignWithPriv(submitterPriv, batchDigest)
	if err != nil {
		t.Fatal(err)
	}
	hubLeaf, err := protocol.ComputeHubNotarizeLeaf(spaceRootHex, submitterPub)
	if err != nil {
		t.Fatal(err)
	}
	// Build a mined Hub ProofBundle (carrying BUMP) and also derive its 0-conf BEEF (no BUMP)
	// to mirror RefreshAnchorProofs upgrading BatchAnchor.Beef after block confirmation.
	minedHubPB, hubAuth := buildTestHubProofBundle(t, [][]byte{hubLeaf}, 0)
	minedBeef := minedHubPB.AnchorBEEF

	// Strip MerklePath to build the original 0-conf BEEF stored inside SponsoredEnvelope at anchor time.
	txUnmined, err := transaction.NewTransactionFromBEEF(minedBeef)
	if err != nil {
		t.Fatalf("parse mined BEEF: %v", err)
	}
	txUnmined.MerklePath = nil
	zeroConfBeef, err := txUnmined.AtomicBEEF(true)
	if err != nil {
		t.Fatalf("build 0-conf BEEF: %v", err)
	}
	unminedHubPB := minedHubPB
	unminedHubPB.AnchorBEEF = zeroConfBeef
	unminedHubPB.Anchor.AnchorBEEF = zeroConfBeef
	unminedHubPB.ChainTail = []contracts.AnchorLink{unminedHubPB.Anchor}

	envRaw, err := json.Marshal(sponsoredRevocationEnvelope{
		ShardID:        shardID,
		BatchN:         0,
		SpaceBatchSize: 1,
		SpaceBatchSig:  hex.EncodeToString(spaceSig),
		SubmitterPub:   submitterPub,
		HubProof:       unminedHubPB,
		HubAuthorship:  hubAuth,
	})
	if err != nil {
		t.Fatal(err)
	}
	metaAuth, err := contracts.SignBatchAuthorship(contracts.BatchAuthorshipSpec{
		Method:        "genesis",
		Shard:         shardID,
		N:             0,
		TimestampUnix: 1700000000,
		RHex:          spaceRootHex,
		RpHex:         rpHex,
		StateHashHex:  stateQHex,
	}, submitterPub, func(d []byte) ([]byte, error) {
		return core.FastSignWithPriv(submitterPriv, d)
	})
	if err != nil {
		t.Fatal(err)
	}
	meta := &store.BatchAnchorMeta{
		Version:           1,
		RpHex:             rpHex,
		AuthorPubHex:      metaAuth.OwnerPubHex,
		AuthorSigHex:      metaAuth.SigDERHex,
		AuthorTimeUnix:    metaAuth.TimestampUnix,
		SponsoredEnvelope: envRaw,
	}

	// 1. Mined BUMP-upgraded AnchorBEEF for the SAME Hub TxID MUST PASS!
	ok, reason := verifySponsoredRevocationAnchorBinding(context.Background(), AuditRevocationProof{
		AnchorBatchR:    spaceRootHex,
		AnchorStateQ:    stateQHex,
		AnchorBatchMeta: meta,
		AnchorBEEF:      minedBeef,
	}, AuditVerifyOptions{OfflineStructural: true})
	if !ok {
		t.Fatalf("expected BUMP-upgraded mined AnchorBEEF to pass revocation binding, got reason=%q", reason)
	}

	// 2. Foreign TX AnchorBEEF (different TxID) MUST FAIL CLOSED!
	foreignPB, _ := buildTestHubProofBundle(t, [][]byte{core.DSHA256([]byte("other-leaf"))}, 0)
	if okBad, _ := verifySponsoredRevocationAnchorBinding(context.Background(), AuditRevocationProof{
		AnchorBatchR:    spaceRootHex,
		AnchorStateQ:    stateQHex,
		AnchorBatchMeta: meta,
		AnchorBEEF:      foreignPB.AnchorBEEF,
	}, AuditVerifyOptions{OfflineStructural: true}); okBad {
		t.Fatal("SECURITY FAILURE: foreign AnchorBEEF TxID was accepted in revocation proof")
	}
}
