package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
)

// TestPlaygroundMultiTopicAndPointInTimeCommitResolution verifies:
//  1. Multi-topic (`memories`) filtering isolates selected Memories ("crypto" vs ["fitness", "crypto"]).
//  2. Point-in-time (`asOfUnix`) automatically resolves each selected Memory's latest Git commit
//     (`timestamp <= asOfUnix`) in the background, returning pre-edit "Pushups" with a GREEN
//     verified `nektarr1.*` receipt (even when later superseded in the same or later block),
//     while excluding Memories created after `asOfUnix`.
//  3. Post-edit `asOfUnix` resolves the newer Git commit ("Benchpress") and commit-watermark
//     AORG ViewSound excludes superseded "Pushups" even though the cumulative TreeObject still
//     retains older blob paths.
func TestPlaygroundMultiTopicAndPointInTimeCommitResolution(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	ctx := context.Background()
	tb := newMECETestToolbox(t, "agent")

	// T1: Save initial fitness note ("Pushups") and anchor it.
	remPush, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Text:       "Pushups are the best chest exercise.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("remember fitness#1: %v", err)
	}
	t1 := time.Now().Unix()

	// Ensure distinct second boundary before T2 edits and second topic creation.
	time.Sleep(1500 * time.Millisecond)

	// T2: Supersede fitness#1 -> fitness#2 ("Benchpress") AND create a second topic "crypto".
	remBench, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Text:       "Benchpress is the best chest exercise.",
		Supersedes: remPush.Seq,
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("remember fitness#2: %v", err)
	}
	remCrypto, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "crypto",
		Text:       "BSV scales unbounded on-chain via SPV.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("remember crypto#1: %v", err)
	}
	t2 := time.Now().Unix()

	// 1. Multi-topic isolation: asking about chest exercise with memories=["crypto"] MUST fail closed (ungrounded).
	resWrongTopic, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the best chest exercise?", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"crypto"},
	})
	if err != nil {
		t.Fatalf("ask wrong topic: %v", err)
	}
	if resWrongTopic.Grounded || resWrongTopic.ReceiptToken != "" {
		t.Fatalf("expected ungrounded when fitness is excluded by memories=[crypto], got grounded=%v answer=%q", resWrongTopic.Grounded, resWrongTopic.Answer)
	}

	// 2. Multi-topic inclusion: memories=["fitness", "crypto"] answers both fitness and crypto queries cleanly.
	resMultiFitness, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the best chest exercise?", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"fitness", "crypto"},
	})
	if err != nil {
		t.Fatalf("ask multi-topic fitness: %v", err)
	}
	if !resMultiFitness.Grounded || !strings.Contains(resMultiFitness.Answer, "Benchpress") || strings.Contains(resMultiFitness.Answer, "Pushups") {
		t.Fatalf("expected current live Benchpress answer across [fitness, crypto], got grounded=%v answer=%q", resMultiFitness.Grounded, resMultiFitness.Answer)
	}

	resMultiCrypto, err := tb.RunPlaygroundLocalWithGates(ctx, "How does BSV scale?", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"fitness", "crypto"},
	})
	if err != nil {
		t.Fatalf("ask multi-topic crypto: %v", err)
	}
	if !resMultiCrypto.Grounded || !strings.Contains(resMultiCrypto.Answer, "SPV") {
		t.Fatalf("expected grounded crypto answer across [fitness, crypto], got grounded=%v answer=%q", resMultiCrypto.Grounded, resMultiCrypto.Answer)
	}

	// 3. Historical point-in-time (`asOfUnix = t1`):
	//    - Automatically selects fitness commit #1 (remPush.CommitHash)
	//    - Returns "Pushups" (not "Benchpress") with a GREEN verified nektarr1.* receipt!
	//    - VerifyReceipt(token) ALSO verifies GREEN standalone (via signed HistoricalCommits)!
	//    - Asking about "crypto" (created at t2 > t1) returns ungrounded!
	resHistPush, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the best chest exercise?", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"fitness", "crypto"},
		asOfUnix: t1,
	})
	if err != nil {
		t.Fatalf("ask historical t1 fitness: %v", err)
	}
	if !resHistPush.Grounded || resHistPush.Verdict != "green" || resHistPush.ReceiptToken == "" {
		t.Fatalf("expected GREEN historical Pushups receipt at t1, got grounded=%v verdict=%q token=%q answer=%q",
			resHistPush.Grounded, resHistPush.Verdict, resHistPush.ReceiptToken, resHistPush.Answer)
	}
	if !strings.Contains(resHistPush.Answer, "Pushups") || strings.Contains(resHistPush.Answer, "Benchpress") {
		t.Fatalf("expected historical answer to cite Pushups (not Benchpress), got %q", resHistPush.Answer)
	}
	if len(resHistPush.ResolvedCommits) != 1 || resHistPush.ResolvedCommits[0].CommitHash != remPush.CommitHash {
		t.Fatalf("expected 1 resolved commit (%s), got %+v", remPush.CommitHash, resHistPush.ResolvedCommits)
	}
	standaloneVer, err := tb.mem.VerifyReceipt(ctx, resHistPush.ReceiptToken)
	if err != nil || standaloneVer == nil || !standaloneVer.OK || standaloneVer.Verdict != "green" {
		t.Fatalf("expected standalone VerifyReceipt to be GREEN via signed HistoricalCommits, got ver=%+v err=%v", standaloneVer, err)
	}

	resHistCrypto, err := tb.RunPlaygroundLocalWithGates(ctx, "How does BSV scale?", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"fitness", "crypto"},
		asOfUnix: t1,
	})
	if err != nil {
		t.Fatalf("ask historical t1 crypto: %v", err)
	}
	if resHistCrypto.Grounded || resHistCrypto.ReceiptToken != "" {
		t.Fatalf("expected crypto (created at t2 > t1) to be excluded at t1, got grounded=%v answer=%q", resHistCrypto.Grounded, resHistCrypto.Answer)
	}

	// 4. Post-edit point-in-time (`asOfUnix = t2`) via MCP groundedAnswer executor:
	//    - Resolves BOTH fitness commit #2 (remBench.CommitHash) and crypto commit #1 (remCrypto.CommitHash)
	//    - Commit-watermark ViewSound suppresses superseded "Pushups" and returns "Benchpress" with GREEN receipt!
	mcpRaw, err := tb.ExecGroundedAnswerMECE(ctx, MCPGroundedAnswerInput{
		Question: "What is the best chest exercise?",
		Style:    "exact",
		Memories: []string{"fitness", "crypto"},
		AsOfUnix: t2,
	})
	if err != nil {
		t.Fatalf("MCP groundedAnswer at t2: %v", err)
	}
	resT2, ok := mcpRaw.(*PlaygroundResult)
	if !ok || resT2 == nil {
		t.Fatalf("expected *PlaygroundResult from ExecGroundedAnswerMECE, got %T", mcpRaw)
	}
	if !resT2.Grounded || resT2.Verdict != "green" || !strings.Contains(resT2.Answer, "Benchpress") || strings.Contains(resT2.Answer, "Pushups") {
		t.Fatalf("expected GREEN Benchpress answer at t2 (with Pushups superseded), got grounded=%v verdict=%q answer=%q",
			resT2.Grounded, resT2.Verdict, resT2.Answer)
	}
	if len(resT2.ResolvedCommits) != 2 {
		t.Fatalf("expected 2 resolved commits (fitness + crypto) at t2, got %+v", resT2.ResolvedCommits)
	}
	_ = remBench
	_ = remCrypto
}

type playgroundBGEMockEmbedder struct{}

func (playgroundBGEMockEmbedder) ModelID() string           { return "http:bge-m3" }
func (playgroundBGEMockEmbedder) Dims() int                 { return 4 }
func (playgroundBGEMockEmbedder) IsLocal() bool             { return true }
func (playgroundBGEMockEmbedder) ProviderName() string      { return "mock-bge-m3" }
func (playgroundBGEMockEmbedder) AllowsRemotePrivate() bool { return true }
func (playgroundBGEMockEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, s := range texts {
		low := strings.ToLower(s)
		switch {
		case strings.Contains(low, "kfz-police") || strings.Contains(low, "autoversicherung"):
			out[i] = []float32{1, 0, 0, 0}
		case strings.Contains(low, "pushups") || strings.Contains(low, "brustuebung"):
			out[i] = []float32{0, 1, 0, 0}
		case strings.Contains(low, "benchpress"):
			out[i] = []float32{0, 0, 1, 0}
		default:
			out[i] = []float32{0, 0, 0, 1}
		}
	}
	return out, nil
}

func TestPlaygroundAsOfAndExactModeSemanticBGEM3Recall(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	ctx := context.Background()
	tb := newMECETestToolbox(t, "agent")
	tb.mem.SetHybridEmbedder(playgroundBGEMockEmbedder{})

	remPush, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Text:       "Pushups are the best exercise for upper body.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("remember fitness#1: %v", err)
	}
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "insurance",
		Text:       "Allianz Kfz-Police #4821 expires December 31.",
		Public:     true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("remember insurance#1: %v", err)
	}
	t1 := time.Now().Unix()

	time.Sleep(1500 * time.Millisecond)

	if _, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Text:       "Benchpress is the new favorite.",
		Supersedes: remPush.Seq,
		Public:     true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("remember fitness#2: %v", err)
	}

	// 1. Exact mode (no LLM): high-confidence neural bge-m3 cross-lingual query ("Autoversicherung")
	//    MUST surface the Allianz note with MatchMode="semantic", VectorScore >= 0.9, and a GREEN receipt.
	resExact, err := tb.RunPlaygroundLocalWithGates(ctx, "Autoversicherung", "all", "", playgroundGateOpts{
		style: "exact",
	})
	if err != nil {
		t.Fatalf("exact semantic ask: %v", err)
	}
	if !resExact.Grounded || resExact.Verdict != "green" || !strings.Contains(resExact.Answer, "Allianz") {
		t.Fatalf("expected grounded GREEN Allianz answer via bge-m3 in exact mode, got grounded=%v verdict=%q answer=%q",
			resExact.Grounded, resExact.Verdict, resExact.Answer)
	}
	if len(resExact.RecalledFragments) == 0 || (resExact.RecalledFragments[0].MatchMode != "semantic" && resExact.RecalledFragments[0].MatchMode != "hybrid") || resExact.RecalledFragments[0].VectorScore < 0.9 {
		t.Fatalf("expected semantic/hybrid matchMode + high vectorScore on recalled fragment, got %+v", resExact.RecalledFragments)
	}
	if len(resExact.ToolTrace) == 0 || !strings.Contains(resExact.ToolTrace[0].Detail, "vector") {
		t.Fatalf("expected recall tool trace to report vector match mode, got %+v", resExact.ToolTrace)
	}

	// 2. Historical point-in-time (`asOfUnix = t1`): zero-lexical-overlap query ("Brustuebung")
	//    MUST find pre-edit Pushups via persisted bge-m3 embedding in recallAtCommit!
	resHist, err := tb.RunPlaygroundLocalWithGates(ctx, "Brustuebung", "all", "", playgroundGateOpts{
		style:    "exact",
		memories: []string{"fitness"},
		asOfUnix: t1,
	})
	if err != nil {
		t.Fatalf("asOf semantic ask: %v", err)
	}
	if !resHist.Grounded || resHist.Verdict != "green" || !strings.Contains(resHist.Answer, "Pushups") {
		t.Fatalf("expected GREEN historical Pushups answer via bge-m3 at t1, got grounded=%v verdict=%q answer=%q",
			resHist.Grounded, resHist.Verdict, resHist.Answer)
	}
	if len(resHist.RecalledFragments) == 0 || (resHist.RecalledFragments[0].MatchMode != "semantic" && resHist.RecalledFragments[0].MatchMode != "hybrid") || resHist.RecalledFragments[0].VectorScore < 0.9 {
		t.Fatalf("expected semantic/hybrid matchMode on historical recalled fragment, got %+v", resHist.RecalledFragments)
	}
}
