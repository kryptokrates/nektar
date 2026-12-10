package mdsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestLiveStartWatcherCoalescesRapidAutosavesAndSuppressesEchoLoops verifies real OS fsnotify events:
// rapid editor writes coalesce via SettleDelay into a single AST sync, `[!ONLY-ME]` is scrubbed on disk
// to `[!LOCKED]`, and the atomic disk rewrite does NOT trigger an infinite echo loop.
func TestLiveStartWatcherCoalescesRapidAutosavesAndSuppressesEchoLoops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	node := openMDSyncTestNode(t, filepath.Join(t.TempDir(), "nodeWatch"))
	workDir := filepath.Join(t.TempDir(), "watchWork")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	if err := os.WriteFile(planPath, []byte("## Overview\nInitial draft v0.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		Memory:      node.mem,
		RootDir:     workDir,
		Repo:        "live-watch",
		DataDir:     node.dir,
		SettleDelay: 120 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	var errMu sync.Mutex
	var watchErrs []error
	stopWatch, err := eng.StartWatcher(ctx, func(wErr error) {
		errMu.Lock()
		watchErrs = append(watchErrs, wErr)
		errMu.Unlock()
	})
	if err != nil {
		t.Fatalf("StartWatcher: %v", err)
	}
	defer func() { _ = stopWatch() }()

	beforeFrags, err := node.db.ListFragments("live-watch")
	if err != nil || len(beforeFrags) != 1 {
		t.Fatalf("expected 1 initial fragment after StartWatcher initial sync, got %d (err=%v)", len(beforeFrags), err)
	}

	// Simulate 5 rapid editor autosaves within 40ms, ending with an [!ONLY-ME] block on save #5.
	for i := 1; i <= 5; i++ {
		var body string
		if i < 5 {
			body = fmt.Sprintf("## Overview\nAutosave draft v%d.\n", i)
		} else {
			body = "## Overview\nFinal architecture uses streaming CBOR.\n\n> [!ONLY-ME]\n> Emergency failover key sits in HSM slot 9.\n"
		}
		if wErr := os.WriteFile(planPath, []byte(body), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		time.Sleep(8 * time.Millisecond)
	}

	// Wait for the settle window + sync + any potential echo window (600ms total).
	deadline := time.Now().Add(4 * time.Second)
	scrubbed := false
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(planPath)
		if strings.Contains(string(raw), "> [!LOCKED]") && !strings.Contains(string(raw), "HSM slot 9") {
			scrubbed = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !scrubbed {
		raw, _ := os.ReadFile(planPath)
		t.Fatalf("live fsnotify watcher did not siphon [!ONLY-ME] -> [!LOCKED]:\n%s", string(raw))
	}

	// Wait another 400ms to confirm ZERO echo-loop re-commits occur after our atomic disk rewrite.
	time.Sleep(400 * time.Millisecond)
	afterFrags, err := node.db.ListFragments("live-watch")
	if err != nil {
		t.Fatal(err)
	}
	// Expect exactly 3 fragments total: initial Overview (#1), coalesced final Overview (#2), and Only Me (#3).
	// (If rapid saves hadn't coalesced, we'd have 6+; if echo loop fired, it would keep growing!)
	if len(afterFrags) != 3 {
		t.Fatalf("expected 3 fragments (initial + 1 coalesced update + 1 Only Me, zero echo loops), got %d", len(afterFrags))
	}

	errMu.Lock()
	defer errMu.Unlock()
	if len(watchErrs) > 0 {
		t.Fatalf("unexpected live watcher errors: %v", watchErrs)
	}
}

// TestCrossAgentContextHandoffStaleSuppressionLinkedOnlyMeAndNoiseFiltering proves real multi-agent context management:
// - 3 Markdown files (15 sections total) share 1 project Memory.
// - Agent A (Codex, L25) updates PLAN.md#auth from HS256 JWT -> BRC-104 mutual auth.
// - Agent B (Devin, L80 unlocked) queries auth -> gets ONLY BRC-104 (stale HS256 JWT suppressed!),
//   and queries pricing -> gets sharp public section + linked Only Me constraint without unrelated noise.
// - Agent A (Codex, L25 locked) querying pricing gets ONLY the public section (0 Only Me leakage).
func TestCrossAgentContextHandoffStaleSuppressionLinkedOnlyMeAndNoiseFiltering(t *testing.T) {
	ctx := context.Background()
	node := openMDSyncTestNode(t, filepath.Join(t.TempDir(), "nodeCtx"))
	workDir := filepath.Join(t.TempDir(), "ctxWork")
	if err := os.MkdirAll(filepath.Join(workDir, "docs"), 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	archPath := filepath.Join(workDir, "ARCHITECTURE.md")
	notesPath := filepath.Join(workDir, "docs", "OPERATIONS.md")

	if err := os.WriteFile(planPath, []byte(strings.Join([]string{
		"## Auth",
		"API authentication uses legacy HS256 JWT bearer tokens.",
		"",
		"## Pricing",
		"Public Pro plan is $29 per seat per month with metered overages.",
		"",
		"> [!ONLY-ME]",
		"> Gross margin floor is 68% and enterprise discount cap is 15%.",
		"",
		"## Billing",
		"Invoices settle monthly via Stripe Billing.",
		"",
		"## Roadmap",
		"Q3 milestone ships multi-region read replicas.",
		"",
	}, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	var archSB, opsSB strings.Builder
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&archSB, "## Component %d\nSubsystem %d runs stateless Go workers on port %d.\n\n", i, i, 9000+i)
	}
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&opsSB, "## Runbook %d\nOn-call rotation step %d checks Prometheus queue lag.\n\n", i, i)
	}
	if err := os.WriteFile(archPath, []byte(archSB.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notesPath, []byte(opsSB.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "acme-platform",
		DataDir: node.dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := eng.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll: %v", err)
	}
	if rep.ScannedFiles != 3 || rep.UpdatedSections != 15 || rep.SiphonedOnlyMe != 1 {
		t.Fatalf("unexpected initial workspace sync: %+v", rep)
	}

	// Agent A (Codex) updates PLAN.md#auth from legacy HS256 JWT -> BRC-104 mutual auth!
	scrubbedPlan, _ := os.ReadFile(planPath)
	updatedPlan := strings.Replace(
		string(scrubbedPlan),
		"API authentication uses legacy HS256 JWT bearer tokens.",
		"API authentication uses BRC-104 mutual secp256k1 signatures.",
		1,
	)
	if err := os.WriteFile(planPath, []byte(updatedPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	rep2, err := eng.SyncFile(ctx, planPath)
	if err != nil {
		t.Fatalf("SyncFile(auth update): %v", err)
	}
	if rep2.UpdatedSections != 1 || rep2.SkippedSections != 3 {
		t.Fatalf("expected 1 updated section (Auth) and 3 skipped in PLAN.md, got %+v", rep2)
	}

	// 1. Agent B (Devin, L80) queries auth -> MUST see BRC-104 and MUST NOT see stale superseded HS256 JWT!
	devinPrincipal := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}
	codexPrincipal := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}

	authItems, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "acme-platform",
		Query:                "API authentication JWT BRC-104",
		Limit:                4,
		AllowUnanchoredDraft: true,
		Principal:            devinPrincipal,
	})
	if err != nil {
		t.Fatal(err)
	}
	sawBRC104 := false
	for _, it := range authItems {
		if strings.Contains(it.Text, "HS256 JWT") {
			t.Fatalf("STALE CONTEXT LEAK: superseded HS256 JWT section polluted Agent B's recall: %+v", it)
		}
		if strings.Contains(it.Text, "BRC-104 mutual secp256k1") {
			sawBRC104 = true
		}
	}
	if !sawBRC104 {
		t.Fatalf("expected Agent B to recall updated BRC-104 auth section, got %+v", authItems)
	}

	// 2. Agent B (Devin, L80) queries pricing -> sharp top-4 recall MUST bring back BOTH public Pricing ($29) AND linked Only Me (68% / 15%)!
	devinPricing, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "acme-platform",
		Query:                "Pro plan pricing discount margin",
		Limit:                4,
		AllowUnanchoredDraft: true,
		Principal:            devinPrincipal,
	})
	if err != nil {
		t.Fatal(err)
	}
	var pubSeq, privSeq int64
	for _, it := range devinPricing {
		if strings.Contains(it.Text, "$29 per seat") {
			pubSeq = it.Seq
		}
		if strings.Contains(it.Text, "68%") && strings.Contains(it.Text, "15%") {
			privSeq = it.Seq
		}
	}
	if pubSeq == 0 || privSeq == 0 {
		t.Fatalf("expected Devin (L80) top-4 recall to return both public Pricing (seq=%d) and linked Only Me (seq=%d); items=%+v", pubSeq, privSeq, devinPricing)
	}

	// GroundedAnswer for Devin (L80) combining BOTH public L25 plan + L80 Only Me vault succeeds with receipt!
	gaDevin, err := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{
			{
				Text:   "The public Pro plan is $29 per seat per month.",
				Cites:  []reasoning.FragmentRef{{Shard: "acme-platform", Seq: pubSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "acme-platform", Seq: pubSeq, Quote: "$29 per seat per month"}},
			},
			{
				Text:   "Enterprise discounts are capped at 15% with a 68% gross margin floor.",
				Cites:  []reasoning.FragmentRef{{Shard: "acme-platform", Seq: privSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "acme-platform", Seq: privSeq, Quote: "Gross margin floor is 68% and enterprise discount cap is 15%."}},
			},
		},
		AllowUnanchoredDraft: true,
		Principal:            devinPrincipal,
	})
	if err != nil || gaDevin.ReceiptToken == "" || len(gaDevin.Report.Kept) != 2 {
		t.Fatalf("Devin (L80) combined L25+L80 GroundedAnswer failed: res=%+v err=%v", gaDevin, err)
	}

	// 3. Locked Agent A (Codex, L25) querying the EXACT same pricing prompt MUST NOT receive Only Me (68% / 15%),
	//    and attempting to cite privSeq in GroundedAnswer MUST be stripped/blocked!
	codexPricing, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "acme-platform",
		Query:                "Pro plan pricing discount margin",
		Limit:                4,
		AllowUnanchoredDraft: true,
		Principal:            codexPrincipal,
	})
	if err != nil {
		t.Fatal(err)
	}
	sawPubForCodex := false
	for _, it := range codexPricing {
		if strings.Contains(it.Text, "$29 per seat") {
			sawPubForCodex = true
		}
		if strings.Contains(it.Text, "68%") || strings.Contains(it.Text, "15%") {
			t.Fatalf("SECURITY BREACH: locked Codex (L25) recalled Only Me pricing constraint: %+v", it)
		}
	}
	if !sawPubForCodex {
		t.Fatalf("expected locked Codex (L25) to still recall public Pricing section, got %+v", codexPricing)
	}
	gaCodexAttempt, _ := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{
			{
				Text:   "Enterprise discount cap is 15%.",
				Cites:  []reasoning.FragmentRef{{Shard: "acme-platform", Seq: privSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "acme-platform", Seq: privSeq, Quote: "enterprise discount cap is 15%"}},
			},
		},
		AllowUnanchoredDraft: true,
		Principal:            codexPrincipal,
	})
	if gaCodexAttempt != nil && len(gaCodexAttempt.Report.Kept) > 0 {
		t.Fatalf("SECURITY BREACH: locked Codex (L25) grounded a claim against L80 Only Me seq=%d: %+v", privSeq, gaCodexAttempt.Report)
	}
}

// TestSameLineConflictLinksContradictionEdgeAndSurfacesToNextAgent verifies that when two agents
// incompatibly edit the EXACT SAME LINE (one via MCP Remember, one on disk), neither edit is silently
// lost: a RefinementContradicts edge is committed in the DAG and recall exposes the contradiction.
func TestSameLineConflictLinksContradictionEdgeAndSurfacesToNextAgent(t *testing.T) {
	ctx := context.Background()
	node := openMDSyncTestNode(t, filepath.Join(t.TempDir(), "nodeConflict"))
	workDir := filepath.Join(t.TempDir(), "conflictWork")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	if err := os.WriteFile(planPath, []byte("## Timeouts\nHTTP request timeout is 10 seconds.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "conflict-repo",
		DataDir: node.dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SyncFile(ctx, planPath); err != nil {
		t.Fatal(err)
	}
	st := eng.loadFileState("PLAN.md")
	baseSeq := st.Sections["timeouts"].Seq

	// Agent A (Codex) changes timeout from 10s -> 30s via MCP Remember.
	mcpRes, err := node.mem.Remember(ctx, memory.RememberInput{
		Shard:      "conflict-repo",
		Path:       "PLAN.md#timeouts",
		MediaType:  "text/markdown",
		Text:       "## Timeouts\nHTTP request timeout is 30 seconds.",
		Level:      25,
		Supersedes: baseSeq,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Agent B edits the EXACT SAME LINE on disk from 10s -> 5s concurrently!
	if err := os.WriteFile(planPath, []byte("## Timeouts\nHTTP request timeout is 5 seconds.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err := eng.SyncFile(ctx, planPath)
	if err != nil {
		t.Fatalf("SyncFile(conflict): %v", err)
	}
	if rep.ConflictEdgesLinked != 1 {
		t.Fatalf("expected 1 RefinementContradicts edge on same-line incompatible edit, got %+v", rep)
	}

	// Verify both conflicting facts are preserved in the DAG AND linked by a contradiction edge,
	// and inspect what Recall surfaces to the next agent!
	items, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "conflict-repo",
		Query:                "HTTP request timeout seconds",
		Limit:                6,
		AllowUnanchoredDraft: true,
		Principal:            policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Recall items on same-line conflict (%d items): %+v", len(items), items)

	saw5s := false
	saw30s := false
	sawDispute := false
	for _, it := range items {
		if strings.Contains(it.Text, "5 seconds") {
			saw5s = true
			for _, ref := range it.Refines {
				if ref.Kind == core.RefinementContradicts && ref.TargetSeq == mcpRes.Seq {
					sawDispute = true
				}
			}
		}
		if strings.Contains(it.Text, "30 seconds") {
			saw30s = true
		}
	}
	if !saw5s || !saw30s {
		t.Fatalf("expected both conflicting versions (5s & 30s) to survive without silent loss (saw5s=%v saw30s=%v); items=%+v", saw5s, saw30s, items)
	}
	if !sawDispute {
		t.Fatalf("expected Recall item for 5s edit to surface RefinementContradicts edge targeting mcpRes.Seq=%d; items=%+v", mcpRes.Seq, items)
	}
}

func TestParseMarkdownPlanStripsUTF8BOM(t *testing.T) {
	bomSrc := append([]byte{0xEF, 0xBB, 0xBF}, []byte("## Auth\r\nUse BRC-104 signatures.\r\n\r\n## Pricing\r\nPro is $29/mo.\r\n\r\n> [!ONLY-ME]\r\n> Margin floor 68%.\r\n")...)
	plan := ParseMarkdownPlan("PLAN.md", bomSrc)
	if len(plan.Sections) != 2 {
		t.Fatalf("expected 2 sections, got %d (%+v)", len(plan.Sections), plan.Sections)
	}
	if plan.Sections[0].Slug != "auth" || plan.Sections[0].Path != "PLAN.md#auth" {
		t.Fatalf("expected first section slug=auth path=PLAN.md#auth, got slug=%q path=%q", plan.Sections[0].Slug, plan.Sections[0].Path)
	}
	if plan.Sections[1].Slug != "pricing" || len(plan.OnlyMeBlocks) != 1 || plan.OnlyMeBlocks[0].SectionSlug != "pricing" {
		t.Fatalf("expected pricing section + 1 OnlyMe block, got sections=%+v blocks=%+v", plan.Sections, plan.OnlyMeBlocks)
	}
}
