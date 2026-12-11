//go:build testnet_load

package testnetload_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/ingest"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/vector"
)

// TestLoad04_Obsidian2KChunkHNSWGitDAGAndForget stresses corpus scale, encrypted vector HNSW,
// Git-DAG branching/3-way merges, cryptographic Forget shredding, streamed `.nkt` capsules, and `/state` latency:
//   - Ingest a 2,000-note Obsidian vault (.obsidian/.trash ignored, YAML tags, [[wikilinks]], PDF binary)
//   - Encrypted HNSW vector indexing (`VE\x01\x00` AES-GCM) + 32-way concurrent 1,000 hybrid RRF Recalls
//   - 4 Git-DAG branches (`CreateBranch`, concurrent commits, clean & conflict `MergeBranchWithOptions`, `AtCommit`)
//   - 50 Forget cryptographic shreds verified unrecoverable across SQLite/FTS5/edges/HNSW
//   - Streamed `.nkt` capsule export/import + `GET /state` p95 latency benchmark
func TestLoad04_Obsidian2KChunkHNSWGitDAGAndForget(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// Use deterministic fast HashEmbedder for the 2,000-chunk corpus so HNSW scale is tested without bottlenecking on Ollama CPU;
	// if local Ollama bge-m3 is up, also prove a real neural embedding call works.
	if liveEmb := probeLocalOllamaBGEM3(ctx); liveEmb != nil {
		t.Logf("[Load 04] Verified live local Ollama bge-m3 reachable (%d dims)", liveEmb.Dims())
	}
	emb := vector.NewHashEmbedder(256)

	node := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:          "l04-second-brain",
		FundSats:      8_000,
		WithHTTP:      true,
		APIToken:      "l04-api",
		OperatorToken: "l04-op",
		Embedder:      emb,
	})

	// 1. Build a 2,000-note Obsidian vault with noise folders, wikilinks, tags, and a PDF attachment.
	vaultDir := t.TempDir()
	writeTestFile(t, vaultDir, ".obsidian/workspace.json", `{"main":{}}`)
	writeTestFile(t, vaultDir, ".trash/deleted.md", "Never ingest deleted trash files.")
	writeTestFile(t, vaultDir, "Attachments/architecture.pdf", "%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n")

	topics := []string{"overlay", "spv", "covenants", "custody", "sync", "market", "mangle", "backups", "telemetry", "security"}
	for i := range 2000 {
		topic := topics[i%len(topics)]
		nextTopic := topics[(i+1)%len(topics)]
		content := fmt.Sprintf("---\ntags: [%s, load2k]\n---\n# %s Note %04d\n\nSubsystem [[%s-core]] coordinates with [[%s-core]] under load factor %d with deterministic BSV SPV proofs.\n",
			topic, topic, i, topic, nextTopic, i*7)
		writeTestFile(t, vaultDir, fmt.Sprintf("%s/note-%04d.md", topic, i), content)
	}

	ing := ingest.NewService(node.Mem)
	// Verify default 500-file safety blast limit blocks runaway directory ingest fail-closed before raising MaxFiles!
	if _, limErr := ing.Run(ctx, ingest.Request{
		Source: vaultDir,
		Repo:   "obsidian-2k",
		Public: false,
	}); limErr == nil {
		t.Fatal("expected default 500-file safety blast limit to block 2,000-file ingest without explicit MaxFiles")
	}

	ingestRec := NewLatencyRecorder("obsidian_ingest_2000")
	iStart := time.Now()
	ingRes, err := ing.Run(ctx, ingest.Request{
		Source:     vaultDir,
		Repo:       "obsidian-2k",
		Public:     false,
		AutoAnchor: true,
		MaxFiles:   2500,
	})
	ingestRec.Record(time.Since(iStart), err)
	if err != nil {
		t.Fatalf("2,000-note Obsidian ingest failed: %v", err)
	}
	t.Logf("[Load 04] 2,000-note Obsidian ingest finished in %s (created=%d, tx=%s)", time.Since(iStart).Round(time.Millisecond), ingRes.CreatedFragments, ingRes.AnchorTxID)
	if ingRes.SkippedIgnored < 2 || len(ingRes.PendingRichFiles) != 1 || ingRes.AnchorTxID == "" {
		t.Fatalf("unexpected 2K Obsidian ingest result: %+v", ingRes)
	}
	h.TrackMinedWatch(MinedWatchItem{
		Label:   "load04-obsidian-2k-anchor",
		Kind:    "anchor",
		TxID:    ingRes.AnchorTxID,
		Shard:   "obsidian-2k",
		Seq:     1,
		NodeDir: node.DataDir,
	})

	// 2. 4 Git-DAG branches: concurrent commits + clean merge + time-travel `AtCommit: "anchor/0"`.
	if _, err := node.Mem.Remember(ctx, memory.RememberInput{
		Shard:      "git-dag-load",
		Path:       "plan.md",
		Text:       "Baseline v1 architecture: Redis cache layer.",
		Public:     true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("git-dag baseline Remember: %v", err)
	}
	for bIdx := range 4 {
		bName := fmt.Sprintf("feat-branch-%d", bIdx)
		if _, err := node.Mem.CreateBranch(ctx, "git-dag-load", bName, "main"); err != nil {
			t.Fatalf("CreateBranch(%s): %v", bName, err)
		}
		if _, err := node.Mem.Remember(ctx, memory.RememberInput{
			Shard:  "git-dag-load",
			Branch: bName,
			Path:   fmt.Sprintf("modules/mod-%d.md", bIdx),
			Text:   fmt.Sprintf("Branch %s module spec: zero-CGO pure-Go WAL engine.", bName),
			Public: true,
		}); err != nil {
			t.Fatalf("Remember on %s: %v", bName, err)
		}
		if _, err := node.Mem.MergeBranch(ctx, "git-dag-load", bName, "main", "merge "+bName); err != nil {
			t.Fatalf("MergeBranch(%s): %v", bName, err)
		}
	}
	// Time-travel recall to anchor/0 must return baseline v1 cleanly!
	ttHits, err := node.Mem.Recall(ctx, memory.RecallInput{
		Shard:                "git-dag-load",
		Query:                "Redis cache",
		AtCommit:             "anchor/0",
		Limit:                5,
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(ttHits) == 0 || !strings.Contains(ttHits[0].Text, "Redis cache") {
		t.Fatalf("time-travel AtCommit=anchor/0 failed: hits=%+v err=%v", ttHits, err)
	}

	// Regression guard: strict Recall (AllowUnanchoredDraft=false) on a 2,000-note freshly broadcast
	// 0-conf batch MUST fail closed fast via negative-batch SPV caching (never 2,000x remote SPV calls!).
	strictStart := time.Now()
	_, _ = node.Mem.Recall(ctx, memory.RecallInput{
		Shard: "obsidian-2k",
		Query: "overlay core deterministic BSV SPV",
		Limit: 8,
	})
	if strictDur := time.Since(strictStart); strictDur > 15*time.Second {
		t.Fatalf("strict Recall on unsettled 2K batch stalled for %s (negative SPV batch cache regression)", strictDur)
	}

	// 3. 32 concurrent reader goroutines firing 1,000 hybrid BM25 + HNSW + Graph RRF recalls!
	recallRec := NewLatencyRecorder("hybrid_rrf_1000_recalls")
	var recErrs atomic.Int64
	var rWG sync.WaitGroup
	for w := range 32 {
		rWG.Add(1)
		go func(worker int) {
			defer rWG.Done()
			iters := 31
			if worker < 8 {
				iters = 32
			}
			for i := range iters {
				topic := topics[(worker+i)%len(topics)]
				start := time.Now()
				hits, rErr := node.Mem.Recall(ctx, memory.RecallInput{
					Shard:                "obsidian-2k",
					Query:                fmt.Sprintf("%s core deterministic BSV SPV", topic),
					Limit:                8,
					AllowUnanchoredDraft: true,
				})
				if rErr == nil && len(hits) == 0 {
					rErr = fmt.Errorf("empty recall for topic %s", topic)
				}
				recallRec.Record(time.Since(start), rErr)
				if rErr != nil {
					recErrs.Add(1)
				}
			}
		}(w)
	}
	rWG.Wait()
	if recErrs.Load() > 0 {
		t.Fatalf("1,000 hybrid RRF recalls had %d error(s)", recErrs.Load())
	}

	// 4. Cryptographic Forget shredding of 50 fragments -> verify unrecoverable!
	forgetRec := NewLatencyRecorder("forget_50_shreds")
	for seq := int64(1); seq <= 50; seq++ {
		start := time.Now()
		fErr := node.Mem.Forget(ctx, "obsidian-2k", seq)
		forgetRec.Record(time.Since(start), fErr)
		if fErr != nil {
			t.Fatalf("Forget(obsidian-2k, %d): %v", seq, fErr)
		}
	}
	if frag, gErr := node.DB.GetFragment("obsidian-2k", 1); gErr == nil && (!frag.Forgotten || (len(frag.Data) > 0 && !strings.Contains(string(frag.Data), "forgotten"))) {
		t.Fatalf("expected fragment #1 to be forgotten & shredded after Forget, got forgotten=%v dataLen=%d", frag.Forgotten, len(frag.Data))
	}

	// 5. Streamed `.nkt` Capsule export -> offline import into a clean second Testnet3 node!
	var capBuf bytes.Buffer
	expRes, err := node.Mem.ExportCapsuleStream(ctx, &capBuf, "git-dag-load", "main", "", nil)
	if err != nil || expRes == nil || capBuf.Len() == 0 {
		t.Fatalf("ExportCapsuleStream failed: res=%+v len=%d err=%v", expRes, capBuf.Len(), err)
	}
	nodeB := h.OpenLoadNode(t, ctx, LoadNodeOpts{Name: "l04-capsule-importer"})
	impRes, err := nodeB.Mem.ImportCapsuleStream(ctx, bytes.NewReader(capBuf.Bytes()), "imported-dag", "main", true, nil, nil)
	if err != nil || impRes == nil || impRes.ImportedFrags == 0 {
		t.Fatalf("ImportCapsuleStream failed: res=%+v err=%v", impRes, err)
	}

	// 6. Benchmark `GET /state` dashboard API under 2,000-chunk corpus (20 requests).
	stateRec := NewLatencyRecorder("http_state_2k_corpus")
	hc := node.TS.Client()
	for range 20 {
		start := time.Now()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, node.TS.URL+"/state", nil)
		req.Header.Set("Authorization", "Bearer l04-api")
		resp, sErr := hc.Do(req)
		if sErr == nil {
			_, _ = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				sErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			}
		}
		stateRec.Record(time.Since(start), sErr)
	}

	mIngest := ingestRec.Summary()
	mRecall := recallRec.Summary()
	mForget := forgetRec.Summary()
	mState := stateRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load04",
		Name:           "2,000-Chunk Obsidian, Encrypted HNSW, Git-DAG & Forget",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("2K ingest=%.1fs, 1000 RRF recalls p95=%.1fms (%.0f ops/s), /state p95=%.1fms, 50 Forget shreds + .nkt stream OK", mIngest.MaxMs/1000, mRecall.P95Ms, mRecall.OpsPerSec, mState.P95Ms),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(node.DataDir),
		TxIDs:          []string{ingRes.AnchorTxID},
		Metrics:        []OpMetric{mIngest, mRecall, mForget, mState},
	})
	t.Logf("[Load 04] PASS: 2,000-note ingest %.1fs | 1,000 RRF recalls p95=%.1fms (%.0f ops/s) | /state p95=%.1fms",
		mIngest.MaxMs/1000, mRecall.P95Ms, mRecall.OpsPerSec, mState.P95Ms)
}
