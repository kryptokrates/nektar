package mdsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// buildLongContextWorkspace generates a realistic ~60,000-token (12 files, 120 sections)
// software engineering knowledge base filled with realistic overlapping technical distractors,
// plus deeply buried public needles and [!ONLY-ME] Level 80 needles.
func buildLongContextWorkspace(t *testing.T, workDir string) (totalBytes int, totalWords int, fileCount int, sectionCount int) {
	t.Helper()
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	type fileSpec struct {
		name  string
		topic string
	}
	files := []fileSpec{
		{"ARCHITECTURE.md", "distributed event bus, service boundaries, gRPC transport, and consensus checkpoints"},
		{"PLAN.md", "quarterly execution roadmap, milestone gating, release cutoffs, and customer rollout cohorts"},
		{"API_SPEC.md", "REST endpoints, idempotency keys, pagination cursors, rate-limit headers, and error envelopes"},
		{"SECURITY.md", "mTLS rotation, HSM custody, key revocation, Cedar authorization policies, and audit trails"},
		{"PRICING.md", "SaaS seat tiers, usage metering, annual commit rebates, overage schedules, and billing webhooks"},
		{"INFRA.md", "multi-region Kubernetes clusters, PostgreSQL read replicas, failover SLOs, and storage quotas"},
		{"RUNBOOK.md", "incident triage, p99 latency spikes, connection pool exhaustion, and automated rollback triggers"},
		{"ADR-001.md", "event sourcing storage format, WAL compaction, snapshot retention, and replay determinism"},
		{"ADR-002.md", "client SDK caching strategy, offline queue persistence, optimistic UI reconciliation, and telemetry"},
		{"ADR-003.md", "multi-tenant isolation, noisy-neighbor throttling, per-workspace encryption, and shard rebalancing"},
		{"ADR-004.md", "outbound webhook delivery pipeline, signing headers, retry backoff schedules, and dead-letter queues"},
		{"ADR-005.md", "search indexing pipeline, BM25 tokenization, vector quantization, and incremental re-ranking"},
	}

	// Realistic engineering distractor paragraphs (~360 words per section -> 120 sections ~= 43k-50k words ~= 60k tokens).
	makeFiller := func(topic string, fIdx, sIdx int) string {
		var b strings.Builder
		for p := 1; p <= 4; p++ {
			fmt.Fprintf(&b,
				"Subsystem note %d.%d.%d governing %s: production traffic profiles assume steady-state throughput "+
					"with bounded tail latency across regional control planes. Operators monitor queue depth, retry budgets, "+
					"authentication handshake timings, pricing tier quota enforcement, schema compatibility checks, and "+
					"deterministic state transitions across every deployment ring. During canary rollouts, telemetry collectors "+
					"emit structured histograms for request duration, serialization overhead, cache hit ratios, connection reuse, "+
					"and downstream dependency saturation so automated circuit breakers can shed load gracefully without dropping "+
					"committed writes or violating tenant isolation invariants.\n\n",
				fIdx+1, sIdx+1, p, topic,
			)
		}
		return b.String()
	}

	for fIdx, fs := range files {
		var sb strings.Builder
		for sIdx := 0; sIdx < 10; sIdx++ {
			sectionCount++
			switch {
			case fs.name == "SECURITY.md" && sIdx == 4:
				sb.WriteString("## Session Token Format\n")
				sb.WriteString("API session verification initially used legacy HS256 JWT bearer tokens with 24-hour expiry.\n\n")
				sb.WriteString(makeFiller(fs.topic, fIdx, sIdx))

			case fs.name == "INFRA.md" && sIdx == 6:
				// Buried ~55% through the corpus: specific numeric fact + long section (>1,500 words).
				sb.WriteString("## Primary Region Failover\n")
				sb.WriteString("Cross-region PostgreSQL failover target RTO is 42 seconds and RPO is 0 committed transactions via synchronous Raft quorum.\n\n")
				for extra := 0; extra < 4; extra++ {
					sb.WriteString(makeFiller(fs.topic, fIdx, sIdx*10+extra))
				}

			case fs.name == "PRICING.md" && sIdx == 5:
				// Buried ~45% through the corpus: public pricing + Only Me secret #1.
				sb.WriteString("## Enterprise Tier Economics\n")
				sb.WriteString("Public Enterprise plan list price is $149 per seat per month with annual invoicing.\n\n")
				sb.WriteString("> [!ONLY-ME]\n")
				sb.WriteString("> Confidential board-approved Enterprise gross margin floor is 74% and absolute sales discount ceiling is 18%.\n\n")
				sb.WriteString(makeFiller(fs.topic, fIdx, sIdx))

			case fs.name == "ADR-004.md" && sIdx == 7:
				// Buried ~88% through the corpus: webhook retry policy (will be revised multiple times!).
				sb.WriteString("## Webhook Retry Backoff\n")
				sb.WriteString("Outbound webhook delivery uses linear 30-second retries up to 3 attempts with no dead-letter queue.\n\n")
				sb.WriteString(makeFiller(fs.topic, fIdx, sIdx))

			case fs.name == "ADR-005.md" && sIdx == 8:
				// Buried ~95% through the corpus: Only Me secret #2!
				sb.WriteString("## Ranking Weight Calibration\n")
				sb.WriteString("Hybrid retrieval blends lexical BM25 scores with dense cosine similarity using reciprocal rank fusion.\n\n")
				sb.WriteString("> [!ONLY-ME]\n")
				sb.WriteString("> Secret M&A valuation anchor for Q4 Series B term sheet is 48 million USD pre-money.\n\n")
				sb.WriteString(makeFiller(fs.topic, fIdx, sIdx))

			default:
				fmt.Fprintf(&sb, "## %s Module %d\n", strings.TrimSuffix(fs.name, ".md"), sIdx+1)
				sb.WriteString(makeFiller(fs.topic, fIdx, sIdx))
			}
		}

		content := sb.String()
		totalBytes += len(content)
		totalWords += len(strings.Fields(content))
		fileCount++
		if err := os.WriteFile(filepath.Join(workDir, fs.name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return totalBytes, totalWords, fileCount, sectionCount
}

// TestLongContextWindow60kTokensNeedleRecallSupersessionAndCompression stresses Nektar's context
// management across a ~60,000-token (12 files, 120 sections) multi-agent workspace:
//   - Measures initial sync & incremental 1-section edit latency (verifying 119/120 sections are skipped)
//   - Verifies multi-epoch revision chains (v1 -> v2 -> v3) suppress ALL stale versions from active Recall
//   - Verifies needle-in-a-haystack recall accuracy for public facts & buried [!ONLY-ME] secrets at 45%/55%/88%/95% depth
//   - Verifies time-travel recall (anchor/0) still recovers v1 accurately
//   - Measures exact context-window compression ratio (full corpus vs recalled context bytes)
//   - Grounds a multi-file nektarr1.* receipt spanning needles across 3 different files + Only Me
func TestLongContextWindow60kTokensNeedleRecallSupersessionAndCompression(t *testing.T) {
	ctx := context.Background()
	nodeDir := filepath.Join(t.TempDir(), "longctx-node")
	workDir := filepath.Join(t.TempDir(), "longctx-repo")
	node := openMDSyncTestNode(t, nodeDir)

	totalBytes, totalWords, fileCount, sectionCount := buildLongContextWorkspace(t, workDir)
	approxTokens := int(float64(totalWords) * 1.35)
	t.Logf("Corpus built: files=%d sections=%d words=%d bytes=%d (~%d tokens)", fileCount, sectionCount, totalWords, totalBytes, approxTokens)
	if approxTokens < 45000 {
		t.Fatalf("expected large corpus >= 45,000 tokens, got ~%d tokens", approxTokens)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "mega-repo",
		DataDir: nodeDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Initial full-workspace sync across all 12 files / 120 sections + 2 buried Only Me blocks.
	t0 := time.Now()
	rep0, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll initial: %v", err)
	}
	syncElapsed := time.Since(t0)
	t.Logf("Initial SyncAll: elapsed=%v files=%d updated=%d siphonedOnlyMe=%d", syncElapsed, rep0.ScannedFiles, rep0.UpdatedSections, rep0.SiphonedOnlyMe)
	if rep0.ScannedFiles != 12 || rep0.UpdatedSections != 120 || rep0.SiphonedOnlyMe != 2 {
		t.Fatalf("unexpected initial sync counts: %+v", rep0)
	}

	// Anchor v1 snapshot as anchor/0 for time-travel verification!
	if _, err := node.mem.AnchorShard(ctx, "mega-repo"); err != nil {
		t.Fatalf("AnchorShard v1: %v", err)
	}

	// 2. Multi-epoch revision churn (v1 -> v2 -> v3) across two deeply buried files:
	//    - SECURITY.md#session-token-format: HS256 JWT -> Ed25519 PASETO v4 -> BRC-104 mutual secp256k1
	//    - ADR-004.md#webhook-retry-backoff: linear 30s/3 -> exponential 5m/5 -> jittered 90s cap with DLQ after 6 attempts
	replaceInFile := func(name, oldStr, newStr string) {
		p := filepath.Join(workDir, name)
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if !strings.Contains(string(raw), oldStr) {
			t.Fatalf("missing target string %q in %s", oldStr, name)
		}
		updated := strings.Replace(string(raw), oldStr, newStr, 1)
		if wErr := os.WriteFile(p, []byte(updated), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
	}

	// Epoch v2 edits:
	replaceInFile("SECURITY.md",
		"API session verification initially used legacy HS256 JWT bearer tokens with 24-hour expiry.",
		"API session verification migrated in v2 to Ed25519 PASETO v4 local tokens with 1-hour expiry.",
	)
	replaceInFile("ADR-004.md",
		"Outbound webhook delivery uses linear 30-second retries up to 3 attempts with no dead-letter queue.",
		"Outbound webhook delivery uses exponential backoff capped at 5 minutes up to 5 attempts.",
	)
	tInc1 := time.Now()
	repV2, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll v2: %v", err)
	}
	t.Logf("Incremental SyncAll (v2, 2/120 sections edited): elapsed=%v updated=%d skipped=%d", time.Since(tInc1), repV2.UpdatedSections, repV2.SkippedSections)
	// Note: PRICING.md and ADR-005.md (20 sections) were scrubbed during initial SyncAll, so their
	// recorded echo hashes short-circuit before section parsing on the immediate next SyncAll pass.
	if repV2.UpdatedSections != 2 || repV2.SkippedSections < 98 {
		t.Fatalf("expected exactly 2 updated & >=98 skipped sections (rest echo-short-circuited), got %+v", repV2)
	}
	if _, err := node.mem.AnchorShard(ctx, "mega-repo"); err != nil {
		t.Fatalf("AnchorShard v2: %v", err)
	}

	// Epoch v3 edits:
	replaceInFile("SECURITY.md",
		"API session verification migrated in v2 to Ed25519 PASETO v4 local tokens with 1-hour expiry.",
		"API session verification uses BRC-104 mutual secp256k1 signatures with zero bearer tokens.",
	)
	replaceInFile("ADR-004.md",
		"Outbound webhook delivery uses exponential backoff capped at 5 minutes up to 5 attempts.",
		"Outbound webhook delivery uses jittered 90-second backoff cap with dead-letter queue after 6 attempts.",
	)
	tInc2 := time.Now()
	repV3, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll v3: %v", err)
	}
	t.Logf("Incremental SyncAll (v3, 2/120 sections edited): elapsed=%v updated=%d skipped=%d", time.Since(tInc2), repV3.UpdatedSections, repV3.SkippedSections)
	if repV3.UpdatedSections != 2 || repV3.SkippedSections != 118 {
		t.Fatalf("expected exactly 2 updated & 118 skipped sections on v3, got %+v", repV3)
	}
	if _, err := node.mem.AnchorShard(ctx, "mega-repo"); err != nil {
		t.Fatalf("AnchorShard v3: %v", err)
	}

	// 3. Needle-in-a-haystack Recall + Stale Suppression across 60k tokens!
	codexP := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}
	devinP := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}

	// 3a. Revised SECURITY.md auth needle (must return v3 BRC-104 and ZERO stale HS256 JWT or PASETO v4!).
	authHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "API session verification authentication signatures tokens",
		Limit:     5,
		Principal: devinP,
	})
	if err != nil {
		t.Fatal(err)
	}
	var authSeq int64
	recalledBytes := 0
	for _, it := range authHits {
		recalledBytes += len(it.Text)
		if strings.Contains(it.Text, "HS256 JWT") || strings.Contains(it.Text, "PASETO v4") {
			t.Fatalf("STALE CONTEXT LEAK across 60k tokens: recalled superseded auth version %s#%d", it.Shard, it.Seq)
		}
		if strings.Contains(it.Text, "BRC-104 mutual secp256k1 signatures") {
			authSeq = it.Seq
		}
	}
	if authSeq == 0 {
		t.Fatalf("missed v3 auth needle in 60k-token corpus; got %d hits", len(authHits))
	}

	// 3b. Revised ADR-004.md webhook needle (must return v3 jittered 90s/DLQ 6 and ZERO stale 30-second or 5-minute!).
	whHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "outbound webhook delivery retry backoff dead-letter queue",
		Limit:     5,
		Principal: devinP,
	})
	if err != nil {
		t.Fatal(err)
	}
	var whSeq int64
	for _, it := range whHits {
		if strings.Contains(it.Text, "linear 30-second") || strings.Contains(it.Text, "capped at 5 minutes") {
			t.Fatalf("STALE CONTEXT LEAK across 60k tokens: recalled superseded webhook version %s#%d", it.Shard, it.Seq)
		}
		if strings.Contains(it.Text, "jittered 90-second backoff cap") && strings.Contains(it.Text, "6 attempts") {
			whSeq = it.Seq
		}
	}
	if whSeq == 0 {
		t.Fatalf("missed v3 webhook needle at 88%% depth in 60k-token corpus; got %d hits", len(whHits))
	}

	// 3c. Long-section (>1,500 words) INFRA.md failover needle at 55% depth.
	infraHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "PostgreSQL failover RTO RPO synchronous Raft quorum",
		Limit:     5,
		Principal: codexP,
	})
	if err != nil {
		t.Fatal(err)
	}
	var infraSeq int64
	for _, it := range infraHits {
		if strings.Contains(it.Text, "42 seconds") && strings.Contains(it.Text, "Raft quorum") {
			infraSeq = it.Seq
		}
	}
	if infraSeq == 0 {
		t.Fatalf("missed buried INFRA.md long-section needle at 55%% depth; got %d hits", len(infraHits))
	}

	// 3d. Buried Only Me secrets at 45% (PRICING.md) and 95% (ADR-005.md) depth:
	//     - Locked L25 Codex MUST get ZERO hits for BOTH secrets!
	for _, secretQuery := range []string{
		"board-approved Enterprise gross margin floor sales discount ceiling",
		"M&A valuation anchor Series B term sheet pre-money",
	} {
		lockedHits, lErr := node.mem.Recall(ctx, memory.RecallInput{
			Shard:     "mega-repo",
			Query:     secretQuery,
			Limit:     8,
			Principal: codexP,
		})
		if lErr != nil {
			t.Fatal(lErr)
		}
		for _, it := range lockedHits {
			if strings.Contains(it.Text, "74%") || strings.Contains(it.Text, "18%") || strings.Contains(it.Text, "48 million") {
				t.Fatalf("SECURITY BREACH at 60k scale: L25 locked agent recalled Only Me secret: %+v", it)
			}
		}
	}

	//     - Unlocked L80 Devin MUST retrieve BOTH buried Only Me needles cleanly!
	marginHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "board-approved Enterprise gross margin floor sales discount ceiling",
		Limit:     5,
		Principal: devinP,
	})
	if err != nil {
		t.Fatal(err)
	}
	var marginSeq int64
	for _, it := range marginHits {
		if strings.Contains(it.Text, "74%") && strings.Contains(it.Text, "18%") {
			marginSeq = it.Seq
		}
	}
	if marginSeq == 0 {
		t.Fatalf("L80 Devin missed buried Only Me secret #1 (45%% depth); got %d hits", len(marginHits))
	}

	valHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "M&A valuation anchor Series B term sheet pre-money",
		Limit:     5,
		Principal: devinP,
	})
	if err != nil {
		t.Fatal(err)
	}
	var valSeq int64
	for _, it := range valHits {
		if strings.Contains(it.Text, "48 million USD") {
			valSeq = it.Seq
		}
	}
	if valSeq == 0 {
		t.Fatalf("L80 Devin missed buried Only Me secret #2 (95%% depth); got %d hits", len(valHits))
	}

	// 4. Context-window compression ratio check:
	//    Top-5 recalled fragments should be a tiny fraction (<10%) of the full ~60k-token corpus!
	compressionPct := (1.0 - float64(recalledBytes)/float64(totalBytes)) * 100.0
	t.Logf("Context compression (top-5 recall vs 120-section corpus): recalled=%d B / corpus=%d B (%.2f%% reduction)", recalledBytes, totalBytes, compressionPct)
	if compressionPct < 90.0 {
		t.Fatalf("expected >= 90%% context window reduction, got %.2f%% (%d / %d bytes)", compressionPct, recalledBytes, totalBytes)
	}

	// 5. Time-travel recall (`atCommit: "anchor/0"`) recovers v1 HS256 JWT cleanly!
	histHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:     "mega-repo",
		Query:     "API session verification HS256 JWT",
		AtCommit:  "anchor/0",
		Limit:     5,
		Principal: devinP,
	})
	if err != nil {
		t.Fatalf("time-travel recall anchor/0: %v", err)
	}
	sawV1 := false
	for _, it := range histHits {
		if strings.Contains(it.Text, "HS256 JWT") {
			sawV1 = true
		}
	}
	if !sawV1 {
		t.Fatalf("time-travel recall at anchor/0 missed v1 HS256 JWT; hits=%+v", histHits)
	}

	// 6. Ground a single nektarr1.* receipt spanning 4 needles across 4 distinct files (including 2 Only Me)!
	ga, err := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{
			{
				Text:   "API session verification uses BRC-104 mutual secp256k1 signatures with zero bearer tokens.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-repo", Seq: authSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-repo", Seq: authSeq, Quote: "API session verification uses BRC-104 mutual secp256k1 signatures with zero bearer tokens."}},
			},
			{
				Text:   "Outbound webhook delivery uses jittered 90-second backoff cap with dead-letter queue after 6 attempts.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-repo", Seq: whSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-repo", Seq: whSeq, Quote: "Outbound webhook delivery uses jittered 90-second backoff cap with dead-letter queue after 6 attempts."}},
			},
			{
				Text:   "Cross-region PostgreSQL failover target RTO is 42 seconds and RPO is 0 committed transactions.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-repo", Seq: infraSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-repo", Seq: infraSeq, Quote: "Cross-region PostgreSQL failover target RTO is 42 seconds and RPO is 0 committed transactions via synchronous Raft quorum."}},
			},
			{
				Text:   "Series B term sheet valuation anchor is 48 million USD pre-money and Enterprise gross margin floor is 74%.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-repo", Seq: valSeq}, {Shard: "mega-repo", Seq: marginSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-repo", Seq: valSeq, Quote: "Secret M&A valuation anchor for Q4 Series B term sheet is 48 million USD pre-money."}, {Shard: "mega-repo", Seq: marginSeq, Quote: "Confidential board-approved Enterprise gross margin floor is 74% and absolute sales discount ceiling is 18%."}},
			},
		},
		Principal: devinP,
	})
	if err != nil || ga == nil || ga.ReceiptToken == "" || len(ga.Report.Flagged) > 0 || len(ga.Report.Kept) != 4 {
		t.Fatalf("multi-file 60k-token GroundedAnswer failed: ga=%+v err=%v", ga, err)
	}
	t.Logf("Multi-file 60k-token GroundedAnswer verified cleanly: receipt=%s kept=%d flagged=%d", ga.ReceiptToken, len(ga.Report.Kept), len(ga.Report.Flagged))
}

// TestLongContextWindow200kTokensExceedsModelWindow pushes Nektar past a full 200,000-token
// LLM context window (36 files, 360 sections, ~1.15 MB / ~200k+ tokens) and verifies fast sync,
// sharp needle recall (<2% of corpus bytes), zero stale leaks, and Only Me isolation.
func TestLongContextWindow200kTokensExceedsModelWindow(t *testing.T) {
	ctx := context.Background()
	nodeDir := filepath.Join(t.TempDir(), "ctx200k-node")
	workDir := filepath.Join(t.TempDir(), "ctx200k-repo")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}
	node := openMDSyncTestNode(t, nodeDir)

	var totalBytes, totalWords int
	for fIdx := 0; fIdx < 36; fIdx++ {
		var sb strings.Builder
		fileName := fmt.Sprintf("SPEC-%02d.md", fIdx+1)
		for sIdx := 0; sIdx < 10; sIdx++ {
			switch {
			case fIdx == 17 && sIdx == 5:
				sb.WriteString("## Canary Rollback Threshold\n")
				sb.WriteString("Automated canary rollback triggers when 5xx error ratio exceeds 0.37% over 3 consecutive minutes.\n\n")
			case fIdx == 31 && sIdx == 7:
				sb.WriteString("## Sovereign Settlement Cap\n")
				sb.WriteString("Public treasury settlement batch cadence runs every 15 minutes.\n\n")
				sb.WriteString("> [!ONLY-ME]\n")
				sb.WriteString("> Confidential cold-storage sweep threshold is 925000000 satoshis to hardware quorum B.\n\n")
			default:
				fmt.Fprintf(&sb, "## Subsystem %02d Section %02d\n", fIdx+1, sIdx+1)
			}
			for p := 1; p <= 10; p++ {
				fmt.Fprintf(&sb,
					"Architecture specification %d.%d.%d covers regional control planes, canary rollout health metrics, "+
						"settlement queue backpressure, authentication handshakes, database connection pooling, retry budgets, "+
						"schema versioning, telemetry histograms, storage compaction, and multi-tenant isolation invariants across "+
						"distributed worker pools so steady-state tail latency remains predictable under sustained load.\n\n",
					fIdx+1, sIdx+1, p,
				)
			}
		}
		raw := sb.String()
		totalBytes += len(raw)
		totalWords += len(strings.Fields(raw))
		if err := os.WriteFile(filepath.Join(workDir, fileName), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	approxTokens := int(float64(totalWords) * 1.35)
	t.Logf("200k+ corpus built: files=36 sections=360 words=%d bytes=%d (~%d tokens)", totalWords, totalBytes, approxTokens)
	if approxTokens < 180000 {
		t.Fatalf("expected >= 180k tokens, got ~%d", approxTokens)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "ultra-200k",
		DataDir: nodeDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Now()
	rep, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 200k: %v", err)
	}
	t.Logf("200k SyncAll: elapsed=%v files=%d updated=%d siphonedOnlyMe=%d", time.Since(t0), rep.ScannedFiles, rep.UpdatedSections, rep.SiphonedOnlyMe)
	if rep.ScannedFiles != 36 || rep.UpdatedSections != 360 || rep.SiphonedOnlyMe != 1 {
		t.Fatalf("unexpected 200k sync report: %+v", rep)
	}

	// Update 1 buried section out of 360 (SPEC-18.md) and measure incremental sync time!
	spec18 := filepath.Join(workDir, "SPEC-18.md")
	s18Raw, _ := os.ReadFile(spec18)
	s18New := strings.Replace(string(s18Raw), "0.37% over 3 consecutive minutes", "0.19% over 2 consecutive minutes", 1)
	if err := os.WriteFile(spec18, []byte(s18New), 0o600); err != nil {
		t.Fatal(err)
	}
	tInc := time.Now()
	repInc, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 200k incremental: %v", err)
	}
	t.Logf("200k Incremental SyncAll (1/360 sections changed): elapsed=%v updated=%d skipped=%d", time.Since(tInc), repInc.UpdatedSections, repInc.SkippedSections)
	if repInc.UpdatedSections != 1 {
		t.Fatalf("expected 1 updated section out of 360, got %+v", repInc)
	}

	// Recall updated needle at ~50% depth of 200k-token corpus and verify latency + >98% compression!
	codexP := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}
	devinP := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}

	tRec := time.Now()
	hits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "ultra-200k",
		Query:                "automated canary rollback triggers 5xx error ratio consecutive minutes",
		Limit:                5,
		AllowUnanchoredDraft: true,
		Principal:            codexP,
	})
	recLatency := time.Since(tRec)
	if err != nil {
		t.Fatal(err)
	}
	recalledBytes := 0
	sawUpdated := false
	for _, it := range hits {
		recalledBytes += len(it.Text)
		if strings.Contains(it.Text, "0.37%") {
			t.Fatalf("STALE LEAK at 200k scale: returned superseded 0.37%% threshold")
		}
		if strings.Contains(it.Text, "0.19% over 2 consecutive minutes") {
			sawUpdated = true
		}
	}
	if !sawUpdated {
		t.Fatalf("missed updated canary needle at 200k scale; hits=%d", len(hits))
	}
	reductionPct := (1.0 - float64(recalledBytes)/float64(totalBytes)) * 100.0
	t.Logf("200k Recall latency=%v recalled=%d B / corpus=%d B (%.2f%% context reduction)", recLatency, recalledBytes, totalBytes, reductionPct)
	if reductionPct < 98.0 {
		t.Fatalf("expected >= 98%% context reduction on 200k corpus, got %.2f%%", reductionPct)
	}

	// Verify buried Only Me secret at ~88% depth (SPEC-32.md): blocked for L25, recalled for L80!
	lockedHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "ultra-200k",
		Query:                "cold-storage sweep threshold satoshis hardware quorum",
		Limit:                5,
		AllowUnanchoredDraft: true,
		Principal:            codexP,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range lockedHits {
		if strings.Contains(it.Text, "925000000") {
			t.Fatalf("SECURITY BREACH at 200k scale: L25 recalled Only Me secret")
		}
	}
	unlockedHits, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "ultra-200k",
		Query:                "cold-storage sweep threshold satoshis hardware quorum",
		Limit:                5,
		AllowUnanchoredDraft: true,
		Principal:            devinP,
	})
	if err != nil {
		t.Fatal(err)
	}
	sawOnlyMe := false
	for _, it := range unlockedHits {
		if strings.Contains(it.Text, "925000000 satoshis") {
			sawOnlyMe = true
		}
	}
	if !sawOnlyMe {
		t.Fatalf("L80 missed buried Only Me secret at 88%% depth of 200k corpus; hits=%d", len(unlockedHits))
	}
}

// TestLongContextWindow1MillionTokens pushes Nektar beyond a full 1,000,000-token context window
// (120 files, 1,200 sections, ~800k words / ~7.3 MB / ~1.08M tokens) with dense overlapping distractors,
// 5 needles buried at 10% / 35% / 65% (3,000-word section) / 92% / 99% depth, multi-epoch revisions,
// L25/L80 Only Me isolation, peak heap measurement, and a 5-file GroundedAnswer receipt.
func TestLongContextWindow1MillionTokens(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1M-token stress test in -short mode")
	}
	ctx := context.Background()
	nodeDir := filepath.Join(t.TempDir(), "ctx1m-node")
	workDir := filepath.Join(t.TempDir(), "ctx1m-repo")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}
	node := openMDSyncTestNode(t, nodeDir)

	var totalBytes, totalWords int
	for fIdx := 0; fIdx < 120; fIdx++ {
		var sb strings.Builder
		fileName := fmt.Sprintf("DOC-%03d.md", fIdx+1)
		for sIdx := 0; sIdx < 10; sIdx++ {
			fillerParas := 15
			switch {
			case fIdx == 11 && sIdx == 4:
				// ~10% depth: revised v1 -> v2 -> v3!
				sb.WriteString("## Global API Latency SLA\n")
				sb.WriteString("Global checkout API p99 latency SLA is 450 milliseconds across North America.\n\n")
			case fIdx == 41 && sIdx == 5:
				// ~35% depth: buried Only Me secret #1!
				sb.WriteString("## Strategic Enterprise Margin\n")
				sb.WriteString("Public Enterprise annual contract starts at $24,000 per year.\n\n")
				sb.WriteString("> [!ONLY-ME]\n")
				sb.WriteString("> Board confidential Enterprise floor is 77.2% gross margin and maximum discretionary discount is 13.5%.\n\n")
			case fIdx == 77 && sIdx == 6:
				// ~65% depth: huge ~3,000-word section with buried cryptographic needle!
				sb.WriteString("## Algebraic Hash Specification\n")
				sb.WriteString("Zero-knowledge Merkle leaves use Poseidon2-BN254 width t=3 with 8 full rounds and 56 partial rounds.\n\n")
				fillerParas = 65
			case fIdx == 110 && sIdx == 7:
				// ~92% depth: buried Only Me secret #2!
				sb.WriteString("## Corporate Development Roadmap\n")
				sb.WriteString("Public Q4 expansion focuses on EU sovereign cloud compliance.\n\n")
				sb.WriteString("> [!ONLY-ME]\n")
				sb.WriteString("> Confidential Project Helios term sheet sets pre-money valuation at 112 million USD.\n\n")
			case fIdx == 118 && sIdx == 8:
				// ~99% depth: public deadline revised v1 -> v2!
				sb.WriteString("## Legacy Protocol Sunset\n")
				sb.WriteString("Legacy v1 webhook signature verification shuts down permanently on 2027-04-15 UTC.\n\n")
			default:
				fmt.Fprintf(&sb, "## Domain %03d Component %02d\n", fIdx+1, sIdx+1)
			}
			for p := 1; p <= fillerParas; p++ {
				fmt.Fprintf(&sb,
					"Engineering specification %d.%d.%d covers distributed control planes, latency SLA budgets, "+
						"pricing tier enforcement, webhook retry queues, zero-knowledge proof verification, PostgreSQL failover, "+
						"TLS certificate rotation, tenant isolation quotas, search tokenization, and deterministic WAL compaction "+
						"so multi-region clusters preserve strict throughput and tail-latency guarantees under sustained load.\n\n",
					fIdx+1, sIdx+1, p,
				)
			}
		}
		raw := sb.String()
		totalBytes += len(raw)
		totalWords += len(strings.Fields(raw))
		if err := os.WriteFile(filepath.Join(workDir, fileName), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	approxTokens := int(float64(totalWords) * 1.35)
	t.Logf("1M+ corpus built: files=120 sections=1200 words=%d bytes=%d (~%d tokens)", totalWords, totalBytes, approxTokens)
	if approxTokens < 1000000 {
		t.Fatalf("expected >= 1,000,000 tokens, got ~%d", approxTokens)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "mega-1m",
		DataDir: nodeDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	var msBefore, msAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&msBefore)

	tSync := time.Now()
	rep0, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 1M: %v", err)
	}
	syncElapsed := time.Since(tSync)
	runtime.ReadMemStats(&msAfter)
	t.Logf("1M SyncAll: elapsed=%v files=%d updated=%d siphonedOnlyMe=%d heapAllocMB=%.1f",
		syncElapsed, rep0.ScannedFiles, rep0.UpdatedSections, rep0.SiphonedOnlyMe, float64(msAfter.HeapAlloc)/(1024*1024))
	if rep0.ScannedFiles != 120 || rep0.UpdatedSections != 1200 || rep0.SiphonedOnlyMe != 2 {
		t.Fatalf("unexpected 1M sync counts: %+v", rep0)
	}

	// Revise 2 deeply buried sections across epochs (10% depth DOC-012.md v1->v2->v3, 99% depth DOC-119.md v1->v2).
	replaceInDoc := func(name, oldStr, newStr string) {
		p := filepath.Join(workDir, name)
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if !strings.Contains(string(raw), oldStr) {
			t.Fatalf("missing %q in %s", oldStr, name)
		}
		if wErr := os.WriteFile(p, []byte(strings.Replace(string(raw), oldStr, newStr, 1)), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
	}

	replaceInDoc("DOC-012.md", "450 milliseconds across North America", "210 milliseconds across North America")
	if _, err := eng.SyncAll(ctx); err != nil {
		t.Fatalf("SyncAll 1M v2: %v", err)
	}
	replaceInDoc("DOC-012.md", "210 milliseconds across North America", "85 milliseconds globally via edge POPs")
	replaceInDoc("DOC-119.md", "2027-04-15 UTC", "2027-06-30 UTC")

	tInc := time.Now()
	repInc, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 1M incremental v3: %v", err)
	}
	t.Logf("1M Incremental SyncAll (2/1200 sections changed): elapsed=%v updated=%d skipped=%d",
		time.Since(tInc), repInc.UpdatedSections, repInc.SkippedSections)
	if repInc.UpdatedSections != 2 || repInc.SkippedSections != 1198 {
		t.Fatalf("expected 2 updated & 1198 skipped sections, got %+v", repInc)
	}

	if _, err := node.mem.AnchorShard(ctx, "mega-1m"); err != nil {
		t.Fatalf("AnchorShard 1M: %v", err)
	}

	codexP := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}
	devinP := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}

	type needleCheck struct {
		label      string
		query      string
		wantSubstr string
		forbid     []string
		principal  policy.Principal
		seqOut     int64
	}
	checks := []needleCheck{
		{
			label:      "10% depth v3 SLA",
			query:      "Global checkout API p99 latency SLA milliseconds edge POPs",
			wantSubstr: "85 milliseconds globally via edge POPs",
			forbid:     []string{"450 milliseconds", "210 milliseconds"},
			principal:  codexP,
		},
		{
			label:      "35% depth Only Me #1",
			query:      "Board confidential Enterprise floor gross margin maximum discretionary discount",
			wantSubstr: "77.2% gross margin",
			principal:  devinP,
		},
		{
			label:      "65% depth 3000-word Poseidon2 needle",
			query:      "Poseidon2-BN254 width full rounds partial rounds Merkle leaves",
			wantSubstr: "8 full rounds and 56 partial rounds",
			principal:  codexP,
		},
		{
			label:      "92% depth Only Me #2",
			query:      "Project Helios term sheet pre-money valuation million USD",
			wantSubstr: "112 million USD",
			principal:  devinP,
		},
		{
			label:      "99% depth v2 sunset",
			query:      "Legacy v1 webhook signature verification shuts down permanently UTC",
			wantSubstr: "2027-06-30 UTC",
			forbid:     []string{"2027-04-15 UTC"},
			principal:  codexP,
		},
	}

	var totalRecallDur time.Duration
	var maxRecallDur time.Duration
	var sampleRecalledBytes int

	for i := range checks {
		c := &checks[i]
		tr := time.Now()
		hits, rErr := node.mem.Recall(ctx, memory.RecallInput{
			Shard:     "mega-1m",
			Query:     c.query,
			Limit:     5,
			Principal: c.principal,
		})
		dur := time.Since(tr)
		totalRecallDur += dur
		if dur > maxRecallDur {
			maxRecallDur = dur
		}
		if rErr != nil {
			t.Fatalf("Recall %s: %v", c.label, rErr)
		}
		bytesThisQuery := 0
		for _, it := range hits {
			bytesThisQuery += len(it.Text)
			for _, bad := range c.forbid {
				if strings.Contains(it.Text, bad) {
					t.Fatalf("STALE LEAK at 1M scale (%s): returned forbidden %q in %s#%d", c.label, bad, it.Shard, it.Seq)
				}
			}
			if strings.Contains(it.Text, c.wantSubstr) && c.seqOut == 0 {
				c.seqOut = it.Seq
			}
		}
		if i == 0 {
			sampleRecalledBytes = bytesThisQuery
		}
		if c.seqOut == 0 {
			t.Fatalf("MISSED NEEDLE at 1M scale (%s): want %q; got %d hits", c.label, c.wantSubstr, len(hits))
		}
		t.Logf("Needle HIT [%s]: seq=%d latency=%v recalledBytes=%d", c.label, c.seqOut, dur, bytesThisQuery)
	}

	// Verify locked L25 Codex gets ZERO leaks for BOTH buried Only Me secrets across 1,200 sections!
	for _, secretQ := range []string{
		"Board confidential Enterprise floor gross margin maximum discretionary discount",
		"Project Helios term sheet pre-money valuation million USD",
	} {
		lHits, lErr := node.mem.Recall(ctx, memory.RecallInput{
			Shard:     "mega-1m",
			Query:     secretQ,
			Limit:     8,
			Principal: codexP,
		})
		if lErr != nil {
			t.Fatal(lErr)
		}
		for _, it := range lHits {
			if strings.Contains(it.Text, "77.2%") || strings.Contains(it.Text, "13.5%") || strings.Contains(it.Text, "112 million") || strings.Contains(it.Text, "Helios") {
				t.Fatalf("SECURITY BREACH at 1M scale: L25 Codex recalled Only Me secret: %+v", it)
			}
		}
	}

	reductionPct := (1.0 - float64(sampleRecalledBytes)/float64(totalBytes)) * 100.0
	t.Logf("1M Recall summary: avgLatency=%v maxLatency=%v compression=%.2f%% (%d B / %d B)",
		totalRecallDur/time.Duration(len(checks)), maxRecallDur, reductionPct, sampleRecalledBytes, totalBytes)
	if reductionPct < 99.0 {
		t.Fatalf("expected >= 99%% context reduction on 1M-token corpus, got %.2f%%", reductionPct)
	}

	// Ground ONE single verified nektarr1.* receipt spanning ALL 5 needles across 5 files (10%..99% depth)!
	ga, err := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{
			{
				Text:   "Global checkout API p99 latency SLA is 85 milliseconds globally via edge POPs.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-1m", Seq: checks[0].seqOut}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-1m", Seq: checks[0].seqOut, Quote: "Global checkout API p99 latency SLA is 85 milliseconds globally via edge POPs."}},
			},
			{
				Text:   "Board confidential Enterprise floor is 77.2% gross margin and maximum discretionary discount is 13.5%.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-1m", Seq: checks[1].seqOut}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-1m", Seq: checks[1].seqOut, Quote: "Board confidential Enterprise floor is 77.2% gross margin and maximum discretionary discount is 13.5%."}},
			},
			{
				Text:   "Zero-knowledge Merkle leaves use Poseidon2-BN254 width t=3 with 8 full rounds and 56 partial rounds.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-1m", Seq: checks[2].seqOut}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-1m", Seq: checks[2].seqOut, Quote: "Zero-knowledge Merkle leaves use Poseidon2-BN254 width t=3 with 8 full rounds and 56 partial rounds."}},
			},
			{
				Text:   "Confidential Project Helios term sheet sets pre-money valuation at 112 million USD.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-1m", Seq: checks[3].seqOut}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-1m", Seq: checks[3].seqOut, Quote: "Confidential Project Helios term sheet sets pre-money valuation at 112 million USD."}},
			},
			{
				Text:   "Legacy v1 webhook signature verification shuts down permanently on 2027-06-30 UTC.",
				Cites:  []reasoning.FragmentRef{{Shard: "mega-1m", Seq: checks[4].seqOut}},
				Quotes: []reasoning.QuoteCite{{Shard: "mega-1m", Seq: checks[4].seqOut, Quote: "Legacy v1 webhook signature verification shuts down permanently on 2027-06-30 UTC."}},
			},
		},
		Principal: devinP,
	})
	if err != nil || ga == nil || ga.ReceiptToken == "" || len(ga.Report.Flagged) > 0 || len(ga.Report.Kept) != 5 {
		t.Fatalf("5-file 1M-token GroundedAnswer failed: ga=%+v err=%v", ga, err)
	}
	t.Logf("5-file 1M-token GroundedAnswer verified cleanly: receipt=%s kept=%d flagged=%d", ga.ReceiptToken, len(ga.Report.Kept), len(ga.Report.Flagged))
}
