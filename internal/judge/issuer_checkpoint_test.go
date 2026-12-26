package judge

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
)

func TestIssuerCheckpointEquivocationAndOfferPolicyRootBinding(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cp.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })

	peerPub := "02" + strings.Repeat("ab", 32)
	if err := svc.RecordObservedIssuerTransition(&protocol.AdjudicationTransition{
		SignerPub:     peerPub,
		IssuerSeq:     1,
		IssuerLogRoot: strings.Repeat("1", 64),
	}); err != nil {
		t.Fatalf("RecordObservedIssuerTransition(seq=1): %v", err)
	}
	headSeq, roots := svc.GetIssuerCheckpoint(peerPub)
	if headSeq != 1 || roots[1] != strings.Repeat("1", 64) {
		t.Fatalf("unexpected checkpoint: headSeq=%d roots=%v", headSeq, roots)
	}

	// Conflicting IssuerLogRoot at seq=1 MUST fail closed with equivocation error!
	if err := svc.RecordObservedIssuerTransition(&protocol.AdjudicationTransition{
		SignerPub:     peerPub,
		IssuerSeq:     1,
		IssuerLogRoot: strings.Repeat("f", 64),
	}); err == nil {
		t.Fatal("SECURITY FAILURE: conflicting IssuerLogRoot at same seq was not flagged as equivocation")
	}

	// BuildAndPublishServiceOffer binds PolicyRoot when PolicyDAG exists.
	if _, err := svc.AssertFact(ctx, AssertFactInput{Shard: "pub-policy-test", Tier: 0, Atoms: []string{`ok("x")`}}); err != nil {
		t.Fatal(err)
	}
	hNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	t.Cleanup(func() { _ = hNode.Close() })
	hubSrv := httptest.NewServer(hNode.Handler())
	defer hubSrv.Close()
	offer, err := svc.BuildAndPublishServiceOffer(ctx, PublishServiceOfferInput{
		HubURL:           hubSrv.URL,
		AdjudicateURL:    "https://oracle.example.com/v1/adjudicate",
		Shard:            "pub-policy-test",
		VerdictPriceSats: 10,
	})
	if err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}
	if svc.PolicyDAG() != nil && offer.PolicyRoot != svc.PolicyDAG().RootHex() {
		t.Fatalf("expected offer.PolicyRoot=%s to match PolicyDAG().RootHex(), got %q", svc.PolicyDAG().RootHex(), offer.PolicyRoot)
	}
}
