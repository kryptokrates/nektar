// Command two-agents-60s demonstrates the 60-second Nektar Aha moment:
// Agent A solves & verifies a production issue once -> seals the verified solution while keeping
// private secrets encrypted -> Agent B immediately reuses the verified solution with zero re-work
// and emits a 1-click offline browser Proof Card URL (no account, no wallet, zero LLM calls).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func main() {
	ctx := context.Background()
	tmpDir, err := os.MkdirTemp("", "nektar-two-agents-*")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	db, err := store.Open(":memory:")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmpDir, "chain")})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = port.Close() }()

	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{
		ModelID: reasoning.ModelIdentity{Kind: "deterministic", Provider: "nektar", Release: "two-agents-60s"},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	const shard = "incident-webhook-retry"

	fmt.Println("Nektar 60-Second Demo — Two Agents, One Problem (Zero Wallet, Zero Cloud)")
	fmt.Println("========================================================================")
	fmt.Println()

	// 1. Agent A solves the bug, records verified findings (tier 0/25), and keeps credentials locked (tier 80).
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: shard,
		Tier:  0,
		Atoms: []string{
			`verified_fix("webhook_duplicate_charge", "internal/payments/webhook.go", "dedup_event_id")`,
			`tests_passed("webhook_duplicate_charge", "go_test_payments", 14)`,
			`solved_by("webhook_duplicate_charge", "agent-a-claude")`,
		},
		Annotation: "Agent A: deduplicated Stripe event.id before charging; go test ./internal/payments/... passed.",
	}); err != nil {
		log.Fatalf("Agent A commit verified fix: %v", err)
	}
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard:      shard,
		Tier:       80,
		Atoms:      []string{`internal_merchant_account("webhook_duplicate_charge", "acct_private_vip_42")`},
		Annotation: "Private customer merchant ID — stays encrypted at tier L80.",
	}); err != nil {
		log.Fatalf("Agent A commit private secret: %v", err)
	}
	if _, err := svc.CommitRules(ctx, judge.CommitRulesInput{
		Shard: shard,
		Tier:  0,
		Rules: []string{
			`reusable_solution(Issue, File, Fix) :- verified_fix(Issue, File, Fix), tests_passed(Issue, Suite, _), !forbid_reuse(Issue).`,
		},
	}); err != nil {
		log.Fatalf("Agent A commit reuse rule: %v", err)
	}
	fmt.Println("1. Agent A (Claude Code) solved & verified 'webhook_duplicate_charge':")
	fmt.Println("   • Recorded verified fix + passing test suite + kept private merchant secret locked at L80")
	fmt.Println()

	// 2. Agent B arrives on the same problem and reuses the verified fix in milliseconds.
	t0 := time.Now()
	maxPublicTier := 25
	adj, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:            shard,
		QueryAtom:        `reusable_solution("webhook_duplicate_charge", "internal/payments/webhook.go", "dedup_event_id")`,
		MaxDisclosedTier: &maxPublicTier,
	})
	if err != nil {
		log.Fatalf("Agent B adjudicate: %v", err)
	}
	elapsedMs := max(time.Since(t0).Milliseconds(), int64(1))
	fmt.Printf("2. Agent B (Cursor / Codex) queried the same issue:\n")
	fmt.Printf("   • Verdict : %s in %d ms (zero redundant search/test loops!)\n", adj.Verdict, elapsedMs)
	fmt.Printf("   • Receipt : %s\n", adj.ReceiptToken)
	fmt.Println()

	// 3. Offline verification + 1-click Proof Card URL (selective disclosure: L80 secret excluded).
	ver, err := verifycore.VerifyAuditBundle(ctx, adj.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !ver.OK {
		log.Fatalf("offline verification failed: %+v err=%v", ver, err)
	}
	rawBundle, err := json.Marshal(adj.Bundle)
	if err != nil {
		log.Fatal(err)
	}
	cardURL, err := receipt.EncodeProofCardBundleURL("", rawBundle)
	if err != nil {
		log.Fatalf("encode Proof Card URL: %v", err)
	}

	fmt.Println("3. Safe Share Summary:")
	fmt.Println("   [SHARED]  Verified fix, passing test check, derivation proof, and signer signature")
	fmt.Println("   [PRIVATE] L80 customer merchant record stays encrypted and excluded from Proof Card")
	fmt.Println()
	fmt.Printf("4. 1-Click Proof Card (verified offline=%v, %d citations checked, no account needed):\n", ver.OK, ver.CitationsVerified)
	fmt.Printf("   %s\n", cardURL)
}
