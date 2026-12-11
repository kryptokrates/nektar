package memory

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/vector"
)

type synonymMockEmbedder struct{}

func (synonymMockEmbedder) ModelID() string { return "mock-synonym-v1" }
func (synonymMockEmbedder) Dims() int       { return 4 }

func (synonymMockEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, txt := range texts {
		low := strings.ToLower(txt)
		v := []float32{0.05, 0.05, 0.05, 0.05}
		if strings.Contains(low, "automobile") || strings.Contains(low, "vehicle") || strings.Contains(low, "sedan") {
			v = []float32{0.98, 0.1, 0, 0}
		} else if strings.Contains(low, "feline") || strings.Contains(low, "kitten") {
			v = []float32{0, 0.98, 0.1, 0}
		} else if strings.Contains(low, "satoshi") || strings.Contains(low, "merkle") {
			v = []float32{0, 0, 0.98, 0.1}
		}
		out[i] = vector.NormalizeL2(v)
	}
	return out, nil
}

func newHybridTestService(t *testing.T, emb vector.Embedder) *Service {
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
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{
		Embedder: emb,
	})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func TestHybridRecallRRFLexicalSemanticAndGraph(t *testing.T) {
	ctx := context.Background()
	svc := newHybridTestService(t, synonymMockEmbedder{})

	// 1. Pure semantic hit (zero lexical overlap with "automobile").
	semRes, err := svc.Remember(ctx, RememberInput{
		Shard:      "notes",
		Path:       "fleet/electric.md",
		Text:       "Our electric sedan battery lasts 500km on winter highways.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember semantic: %v", err)
	}

	// 2. Hybrid hit (lexical + semantic + graph).
	hybRes, err := svc.Remember(ctx, RememberInput{
		Shard:      "notes",
		Path:       "fleet/automobile-spec.md",
		Text:       "Automobile telemetry runs on [[Apollo Gateway]] with #fleet diagnostics.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember hybrid: %v", err)
	}

	// 3. Cross-shard 1-hop/2-hop graph-only hit (zero lexical or semantic match to "automobile",
	// connected via [[Apollo Gateway]] -> [[Hetzner EU]]).
	hop1Res, err := svc.Remember(ctx, RememberInput{
		Shard:      "infra",
		Path:       "infra/apollo.md",
		Text:       "[[Apollo Gateway]] deployed on [[Hetzner EU]] cluster.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember hop1: %v", err)
	}
	hop2Res, err := svc.Remember(ctx, RememberInput{
		Shard:      "ops",
		Path:       "ops/hetzner-runbook.md",
		Text:       "[[Hetzner EU]] failover runbook keeps backup DNS hot.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember hop2: %v", err)
	}

	// Cross-shard hybrid recall for "automobile":
	// - Hybrid doc MUST rank #1 (matches lexical + semantic + graph)
	// - Semantic-only sedan doc MUST be surfaced
	// - Cross-shard graph neighbor (infra#1 -> Apollo Gateway) MUST be surfaced with verifiable shard#seq
	_, hits, err := svc.RecallAllShards(ctx, RecallInput{
		Query: "automobile",
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("RecallAllShards: %v", err)
	}
	if len(hits) < 3 {
		t.Fatalf("expected >= 3 hybrid hits (hybrid + semantic + graph), got %d: %+v", len(hits), hits)
	}
	if hits[0].Shard != hybRes.Shard || hits[0].Seq != hybRes.Seq || hits[0].MatchMode != "hybrid" {
		t.Fatalf("expected hybrid doc %s#%d ranked #1 with matchMode=hybrid, got %s#%d mode=%s",
			hybRes.Shard, hybRes.Seq, hits[0].Shard, hits[0].Seq, hits[0].MatchMode)
	}

	foundSem, foundHop1 := false, false
	for _, h := range hits {
		if h.Shard == semRes.Shard && h.Seq == semRes.Seq {
			foundSem = true
		}
		if h.Shard == hop1Res.Shard && h.Seq == hop1Res.Seq {
			foundHop1 = true
		}
	}
	if !foundSem {
		t.Fatalf("semantic-only sedan fragment %s#%d was not recalled", semRes.Shard, semRes.Seq)
	}
	if !foundHop1 {
		t.Fatalf("cross-shard graph neighbor %s#%d was not recalled", hop1Res.Shard, hop1Res.Seq)
	}

	// Direct 2-hop graph traversal query from "apollo gateway" must also surface hop2 ("hetzner eu").
	_, hopHits, err := svc.RecallAllShards(ctx, RecallInput{
		Query: "Apollo Gateway",
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("RecallAllShards(Apollo Gateway): %v", err)
	}
	foundHop2 := false
	for _, h := range hopHits {
		if h.Shard == hop2Res.Shard && h.Seq == hop2Res.Seq {
			foundHop2 = true
		}
	}
	if !foundHop2 {
		t.Fatalf("2-hop cross-shard neighbor %s#%d was not surfaced for Apollo Gateway: %+v", hop2Res.Shard, hop2Res.Seq, hopHits)
	}

	// GroundedAnswer on a hybrid-recalled fragment must still produce a cryptographically valid nektarr1.* receipt.
	ans, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:   "Our electric sedan battery lasts 500km on winter highways.",
			Cites:  []reasoning.FragmentRef{{Shard: semRes.Shard, Seq: semRes.Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: semRes.Shard, Seq: semRes.Seq, Quote: "Our electric sedan battery lasts 500km on winter highways."}},
		}},
	})
	if err != nil {
		t.Fatalf("GroundedAnswer on semantic hit: %v", err)
	}
	if !strings.HasPrefix(ans.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected nektarr1.* receipt, got %q", ans.ReceiptToken)
	}
}

func TestHybridRecallZeroEmbedderDegradationAndPrivacy(t *testing.T) {
	ctx := context.Background()
	// Nil embedder (default offline/CI mode) MUST degrade gracefully to BM25 + Graph RRF.
	svc := newHybridTestService(t, nil)

	pubRes, err := svc.Remember(ctx, RememberInput{
		Shard:      "docs",
		Path:       "guides/merkle-verification.md",
		Text:       "SPV verifier checks [[MerklePath]] proofs with #spv.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember public: %v", err)
	}
	// Encrypted private CLKA fragment MUST NEVER persist plaintext vectors or memory_edges to disk.
	privRes, err := svc.Remember(ctx, RememberInput{
		Shard:      "vault",
		Text:       "Secret [[PrivateKeyVault]] uses [[TopSecretSeed]] with #classified.",
		Public:     false,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember private: %v", err)
	}

	privEdges, err := svc.DB().ListMemoryEdges("vault", privRes.Seq, 10)
	if err != nil {
		t.Fatalf("ListMemoryEdges(vault): %v", err)
	}
	if len(privEdges) != 0 {
		t.Fatalf("PRIVACY VIOLATION: encrypted CLKA fragment leaked %d rows into memory_edges", len(privEdges))
	}

	// Title/tag weighted FTS5 + Graph recall works with nil embedder.
	hits, err := svc.Recall(ctx, RecallInput{Shard: "docs", Query: "merkle spv"})
	if err != nil || len(hits) != 1 || hits[0].Seq != pubRes.Seq {
		t.Fatalf("zero-embedder recall failed: hits=%+v err=%v", hits, err)
	}

	// Forget must shred memory_edges and fragment_embeddings atomically.
	if err := svc.Forget(ctx, "docs", pubRes.Seq); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	afterEdges, err := svc.DB().ListMemoryEdges("docs", pubRes.Seq, 10)
	if err != nil || len(afterEdges) != 0 {
		t.Fatalf("Forget failed to shred memory_edges: %+v err=%v", afterEdges, err)
	}
}

func TestHybridRecallDoesNotAlterCapsuleOrDAGHashes(t *testing.T) {
	ctx := context.Background()
	svcPlain := newHybridTestService(t, nil)
	svcVec := newHybridTestService(t, vector.NewHashEmbedder(128))

	text := "BRC-88 GASP sync connects [[overlay.nektar.run]] to [[overlay2.nektar.run]]."
	r1, err := svcPlain.Remember(ctx, RememberInput{Shard: "ops", Path: "gasp.md", Text: text, Public: true})
	if err != nil {
		t.Fatalf("Remember plain: %v", err)
	}
	r2, err := svcVec.Remember(ctx, RememberInput{Shard: "ops", Path: "gasp.md", Text: text, Public: true})
	if err != nil {
		t.Fatalf("Remember vec: %v", err)
	}
	// Content-addressed blob & tree hashes depend strictly on content/metadata, never on derived embeddings/memory_edges.
	if r1.TreeHash != r2.TreeHash {
		t.Fatalf("TreeHash diverged with embeddings enabled: plain=%s vec=%s", r1.TreeHash, r2.TreeHash)
	}
}

type countingQueryEmbedder struct {
	inner      vector.Embedder
	queryCalls int
}

func (c *countingQueryEmbedder) ModelID() string { return c.inner.ModelID() }
func (c *countingQueryEmbedder) Dims() int       { return c.inner.Dims() }
func (c *countingQueryEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return c.inner.Embed(ctx, texts)
}
func (c *countingQueryEmbedder) EmbedTyped(ctx context.Context, kind vector.EmbedKind, texts []string) ([][]float32, error) {
	if kind == vector.KindQuery {
		c.queryCalls++
	}
	return c.inner.Embed(ctx, texts)
}

func TestRecallAllShardsCachesQueryEmbedding(t *testing.T) {
	ctx := context.Background()
	ce := &countingQueryEmbedder{inner: vector.NewHashEmbedder(128)}
	svc := newHybridTestService(t, ce)

	for _, sh := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		if _, err := svc.Remember(ctx, RememberInput{
			Shard:  sh,
			Text:   fmt.Sprintf("Shard %s stores BSV Merkle SPV anchor receipts for audit verification.", sh),
			Public: true,
		}); err != nil {
			t.Fatalf("Remember %s: %v", sh, err)
		}
	}

	_, hits, err := svc.RecallAllShards(ctx, RecallInput{
		Query:                "BSV Merkle SPV anchor receipts",
		AllowUnanchoredDraft: true,
		Limit:                5,
	})
	if err != nil {
		t.Fatalf("RecallAllShards: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("expected RecallAllShards to return hits across shards")
	}
	if ce.queryCalls != 1 {
		t.Fatalf("expected exactly 1 query embedding call across 5 shards + global pass, got %d", ce.queryCalls)
	}

	// Repeating the same query must reuse the cached query vector (0 additional calls).
	if _, _, err := svc.RecallAllShards(ctx, RecallInput{
		Query:                "BSV Merkle SPV anchor receipts",
		AllowUnanchoredDraft: true,
		Limit:                5,
	}); err != nil {
		t.Fatalf("second RecallAllShards: %v", err)
	}
	if ce.queryCalls != 1 {
		t.Fatalf("expected cached query vector on repeat RecallAllShards, got %d calls", ce.queryCalls)
	}

	// A distinct query must compute a fresh query vector once.
	if _, _, err := svc.RecallAllShards(ctx, RecallInput{
		Query:                "audit verification",
		AllowUnanchoredDraft: true,
		Limit:                5,
	}); err != nil {
		t.Fatalf("distinct RecallAllShards: %v", err)
	}
	if ce.queryCalls != 2 {
		t.Fatalf("expected 2 total query embedding calls after distinct query, got %d", ce.queryCalls)
	}
}

type topicIsolationMockEmbedder struct{}

func (topicIsolationMockEmbedder) ModelID() string           { return "http:bge-m3" }
func (topicIsolationMockEmbedder) Dims() int                 { return 4 }
func (topicIsolationMockEmbedder) IsLocal() bool             { return true }
func (topicIsolationMockEmbedder) ProviderName() string      { return "mock-bge-m3" }
func (topicIsolationMockEmbedder) AllowsRemotePrivate() bool { return true }
func (topicIsolationMockEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, s := range texts {
		low := strings.ToLower(s)
		switch {
		case strings.Contains(low, "pushups") || strings.Contains(low, "brustübung") || strings.Contains(low, "chest v1"):
			out[i] = []float32{1, 0, 0, 0}
		case strings.Contains(low, "benchpress") || strings.Contains(low, "chest v2"):
			out[i] = []float32{0, 1, 0, 0}
		case strings.Contains(low, "monorepo code symbol"):
			// High cosine proximity to [1,0,0,0] so a single global HNSW > 128 nodes would starve the small topic.
			out[i] = []float32{0.99, 0.14, 0, 0}
		default:
			out[i] = []float32{0, 0, 0, 1}
		}
	}
	return out, nil
}

func TestPerTopicHNSWPreventsCrossTopicStarvation(t *testing.T) {
	ctx := context.Background()
	svc := newHybridTestService(t, topicIsolationMockEmbedder{})

	// Seed 160 fragments into a large code-* shard (exceeding exactScanThreshold = 128)
	// with vectors nearly collinear with the target fitness query.
	for i := range 160 {
		if _, err := svc.Remember(ctx, RememberInput{
			Shard:  "code-monorepo",
			Path:   fmt.Sprintf("pkg/sym-%03d.go", i),
			Text:   fmt.Sprintf("monorepo code symbol number %d handles routing", i),
			Public: true,
		}); err != nil {
			t.Fatalf("Remember code-monorepo #%d: %v", i, err)
		}
	}
	fit, err := svc.Remember(ctx, RememberInput{
		Shard:  "fitness",
		Path:   "notes/chest.md",
		Text:   "Pushups build upper-body strength.",
		Public: true,
	})
	if err != nil {
		t.Fatalf("Remember fitness: %v", err)
	}

	// Single-topic semantic recall on `fitness` MUST NOT be starved by 160 `code-monorepo` nodes!
	hits, err := svc.Recall(ctx, RecallInput{
		Shard:                "fitness",
		Query:                "Brustübung",
		AllowUnanchoredDraft: true,
		Limit:                5,
	})
	if err != nil || len(hits) != 1 || hits[0].Seq != fit.Seq || (hits[0].MatchMode != "semantic" && hits[0].MatchMode != "hybrid") || hits[0].VectorScore < 0.95 {
		t.Fatalf("expected 100%% semantic recall on small topic fitness, got hits=%+v err=%v", hits, err)
	}

	// Cross-topic RecallAllShards excludes code-* by default and returns only `fitness`!
	visible, allHits, err := svc.RecallAllShards(ctx, RecallInput{
		Query:                "Brustübung",
		AllowUnanchoredDraft: true,
		Limit:                5,
	})
	if err != nil || len(allHits) != 1 || allHits[0].Shard != "fitness" || len(visible) != 1 || visible[0] != "fitness" {
		t.Fatalf("expected RecallAllShards to isolate fitness from code-monorepo, got visible=%v hits=%+v err=%v", visible, allHits, err)
	}
}

func TestSupersedeEvictsOldVectorFromTipHNSWButPreservesHistoricalRecall(t *testing.T) {
	ctx := context.Background()
	svc := newHybridTestService(t, topicIsolationMockEmbedder{})

	v1, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Path:       "notes/chest.md",
		Text:       "Pushups are the top exercise.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember v1: %v", err)
	}
	v2, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Path:       "notes/chest.md",
		Text:       "Benchpress is now the top exercise.",
		Supersedes: v1.Seq,
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember v2: %v", err)
	}
	_ = v2

	// Tip RAM HNSW for `fitness` MUST contain only v2 (v1 evicted on supersede),
	// so querying v1's vector ("Brustübung", zero lexical overlap with v2) returns 0 hits.
	sv, _ := svc.ensureShardVectorIndex("fitness")
	if sv == nil || sv.idx == nil || sv.idx.Len() != 1 {
		t.Fatalf("expected tip RAM HNSW for fitness to contain exactly 1 active vector (v2), got %v", sv)
	}
	tipHits, err := svc.Recall(ctx, RecallInput{
		Shard: "fitness",
		Query: "Brustübung",
		Limit: 5,
	})
	if err != nil || len(tipHits) != 0 {
		t.Fatalf("expected superseded v1 evicted from tip HNSW, got hits=%+v err=%v", tipHits, err)
	}

	// Historical recall at v1's commit MUST still semantically find v1 via its persisted SQLite embedding!
	histHits, err := svc.Recall(ctx, RecallInput{
		Shard:    "fitness",
		AtCommit: v1.CommitHash,
		Query:    "Brustübung",
		Limit:    5,
	})
	if err != nil || len(histHits) != 1 || histHits[0].Seq != v1.Seq || (histHits[0].MatchMode != "semantic" && histHits[0].MatchMode != "hybrid") || histHits[0].VectorScore < 0.95 {
		t.Fatalf("expected semantic recall at historical commit v1, got hits=%+v err=%v", histHits, err)
	}
}

func BenchmarkHybridRecallRRF(b *testing.B) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{
		Embedder: vector.NewHashEmbedder(128),
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	for i := range 200 {
		if _, err := svc.Remember(ctx, RememberInput{
			Shard:  "bench",
			Path:   fmt.Sprintf("notes/doc-%03d.md", i),
			Text:   fmt.Sprintf("Node %d runs [[OverlayHub%d]] verifying BSV Merkle paths with #cluster%d.", i, i%15, i%10),
			Public: true,
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		hits, err := svc.Recall(ctx, RecallInput{
			Shard:                "bench",
			Query:                "OverlayHub7 Merkle paths",
			AllowUnanchoredDraft: true,
			Limit:                10,
		})
		if err != nil || len(hits) == 0 {
			b.Fatalf("Recall failed: hits=%d err=%v", len(hits), err)
		}
	}
}

type countingBatchEmbedder struct {
	calls atomic.Int64
	texts atomic.Int64
}

func (c *countingBatchEmbedder) ModelID() string { return "counting-batch-v1" }
func (c *countingBatchEmbedder) Dims() int       { return 4 }

func (c *countingBatchEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	c.calls.Add(1)
	c.texts.Add(int64(len(texts)))
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = vector.NormalizeL2([]float32{0.8, 0.2, float32(i%5) * 0.1, 0.1})
	}
	return out, nil
}

func TestRememberBatchBatchesEmbeddingsAndNegativeSPVCache(t *testing.T) {
	ctx := context.Background()
	emb := &countingBatchEmbedder{}
	svc := newHybridTestService(t, emb)

	inputs := make([]RememberInput, 12)
	for i := range inputs {
		inputs[i] = RememberInput{
			Shard:  "batch-embed",
			Path:   fmt.Sprintf("docs/note-%02d.md", i),
			Text:   fmt.Sprintf("Batch ingestion note #%02d describing BSV Merkle indexing efficiency.", i),
			Public: true,
		}
	}
	res, err := svc.RememberBatch(ctx, inputs)
	if err != nil || len(res) != 12 {
		t.Fatalf("RememberBatch(12): len=%d err=%v", len(res), err)
	}
	if calls := emb.calls.Load(); calls != 1 {
		t.Fatalf("expected RememberBatch(12) to issue exactly 1 batched Embed call, got %d (texts=%d)", calls, emb.texts.Load())
	}
	if texts := emb.texts.Load(); texts != 12 {
		t.Fatalf("expected 12 texts embedded in batch, got %d", texts)
	}

	// Negative shared SPV batch cache must serve cached negative entries cleanly without re-proving.
	key := "batch-embed\x000\x00unsettled-txid\x00false"
	svc.storeSharedVerifiedBatch(key, nil, true)
	vb, hit := svc.lookupSharedVerifiedBatch(key)
	if !hit || vb != nil {
		t.Fatalf("expected negative SPV batch cache hit with nil value, got hit=%v vb=%+v", hit, vb)
	}
}
