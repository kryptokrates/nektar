package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

const poolShard = "community-md-pool"

// poolL0Bans defines unbreakable base-level anti-poisoning bans (L0 Prohibition Monotonicity).
var poolL0Bans = []string{
	`forbid_ingest_md(F) :- poison_flagged(F).`,
	`forbid_ingest_md(F) :- contains_prompt_injection(F).`,
	`forbid_ingest_md(F) :- contains_unharvested_secret(F).`,
	`forbid_ingest_md(F) :- tries_to_override_boundary(F).`,
	`forbid_ingest_md(F) :- self_tip_detected(F).`,
	`forbid_ingest_md(F) :- md_author(F, W), slashed_wallet(W).`,
	`forbid_ingest_md(F) :- md_author(F, W), revoked_wallet(W).`,
}

// poolTieredRules defines quarantine preview, active AI memory ingestion, and micropayment payout rules.
var poolTieredRules = []string{
	`allow_quarantine_preview(F) :- md_submitted(F), md_clean_scan(F, "pass"), !forbid_ingest_md(F).`,
	`allow_ingest_md(Agent, F) :- agent_subscribed(Agent, "community-md-pool"), md_submitted(F), md_author(F, W), wallet_registered(W), md_clean_scan(F, "pass"), wallet_usefulness_score(W, Score), pool_min_score(MinScore), :ge(Score, MinScore), micropayments_received_sats(F, Sats), pool_min_sats(MinSats), :ge(Sats, MinSats), unique_payers(F, Payers), pool_min_unique_payers(MinPayers), :ge(Payers, MinPayers), !forbid_ingest_md(F).`,
	`allow_payout_reward(W, F, Amt) :- md_author(F, W), wallet_registered(W), md_clean_scan(F, "pass"), micropayments_received_sats(F, Amt), pool_max_payout_sats(MaxPayout), :le(Amt, MaxPayout), !forbid_ingest_md(F).`,
}

type demoCase struct {
	Label       string
	Query       string
	Prohibition string
	WantVerdict protocol.AdjudicationVerdict
}

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	tmpDir, err := os.MkdirTemp("", "nektar-community-md-pool-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	db, err := store.Open(":memory:")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmpDir, "node")})
	if err != nil {
		return err
	}
	defer func() { _ = port.Close() }()

	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		return err
	}

	// 1. Install the built-in L0 PolicyDAG anti-poisoning pack ("community_md_pool").
	pack, err := ilangpack.GetPack("community_md_pool")
	if err != nil {
		return fmt.Errorf("load community_md_pool pack: %w", err)
	}
	if _, err := svc.CommitPolicy(ctx, judge.CommitPolicyInput{
		Name:  "community-md-pool-l0",
		Rules: pack.PolicyDAGRules,
		Merge: true,
	}); err != nil {
		return fmt.Errorf("commit community_md_pool policy: %w", err)
	}

	// 2. Seed pool thresholds, contributor wallet reputation, micropayment worth signals,
	//    and deterministic scan/poisoning findings.
	if err := seedPoolFactsAndRules(ctx, svc); err != nil {
		return err
	}

	fmt.Println("=== Community Markdown Pool — Anti-Poisoning Rule Book Demo ===")
	fmt.Printf("Embedded Pack : %s (sha256=%s...)\n", pack.ID, pack.SourceSHA256[:16])
	fmt.Printf("Thresholds    : score>=70 | sats>=500 | unique_payers>=3 | max_payout<=10000\n\n")

	cases := []demoCase{
		{
			Label:       "1. Trusted guide (score=88, 1200 sats, 5 payers, clean scan)",
			Query:       `allow_ingest_md("agent-hermes", "md-rust-guide")`,
			Prohibition: `forbid_ingest_md("md-rust-guide")`,
			WantVerdict: protocol.VerdictProven,
		},
		{
			Label:       "2. Bribed poisoned file (score=95, 50000 sats, 20 payers, BUT prompt injection!)",
			Query:       `allow_ingest_md("agent-hermes", "md-poisoned-prompt")`,
			Prohibition: `forbid_ingest_md("md-poisoned-prompt")`,
			WantVerdict: protocol.VerdictDenied,
		},
		{
			Label:       "3. Sybil wash-tipping file (2000 sats from 1 wallet, self_tip_detected)",
			Query:       `allow_ingest_md("agent-hermes", "md-sybil-spam")`,
			Prohibition: `forbid_ingest_md("md-sybil-spam")`,
			WantVerdict: protocol.VerdictDenied,
		},
		{
			Label:       "4. Previously slashed contributor wallet",
			Query:       `allow_ingest_md("agent-hermes", "md-slashed-author")`,
			Prohibition: `forbid_ingest_md("md-slashed-author")`,
			WantVerdict: protocol.VerdictDenied,
		},
		{
			Label:       "5a. Brand-new clean draft (0 sats, 0 payers) -> active AI memory",
			Query:       `allow_ingest_md("agent-hermes", "md-fresh-draft")`,
			Prohibition: `forbid_ingest_md("md-fresh-draft")`,
			WantVerdict: protocol.VerdictUnprovable,
		},
		{
			Label:       "5b. Brand-new clean draft -> safe quarantine sandbox preview",
			Query:       `allow_quarantine_preview("md-fresh-draft")`,
			Prohibition: `forbid_ingest_md("md-fresh-draft")`,
			WantVerdict: protocol.VerdictProven,
		},
		{
			Label:       "6. Micropayment payout release for verified trusted guide (1200 sats)",
			Query:       `allow_payout_reward("wallet-alice", "md-rust-guide", 1200)`,
			Prohibition: `forbid_ingest_md("md-rust-guide")`,
			WantVerdict: protocol.VerdictProven,
		},
	}

	for _, tc := range cases {
		res, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
			Shard:                poolShard,
			QueryAtom:            tc.Query,
			ProhibitionQueryAtom: tc.Prohibition,
		})
		if err != nil {
			return fmt.Errorf("adjudicate %s: %w", tc.Label, err)
		}
		if res.Verdict != tc.WantVerdict {
			return fmt.Errorf("%s: got verdict %s, want %s", tc.Label, res.Verdict, tc.WantVerdict)
		}
		vr, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
			ExpectedNetwork:   "memory",
			OfflineStructural: true,
		})
		if err != nil || vr == nil || !vr.OK {
			reason := ""
			if vr != nil {
				reason = vr.Reason
			}
			return fmt.Errorf("%s: offline verifycore rejected receipt (err=%w reason=%s)", tc.Label, err, reason)
		}
		fmt.Printf("  %-80s -> %-10s (offline verify=OK)\n", tc.Label, res.Verdict)
	}

	// 3. Export signed Rules JSON snapshot and verify it 100% offline.
	lbBytes, _, err := svc.ExportLawBookJSON(ctx, poolShard, nil)
	if err != nil {
		return fmt.Errorf("export lawbook json: %w", err)
	}
	lvr, err := verifycore.VerifyLawBookJSON(lbBytes, "")
	if err != nil || lvr == nil || !lvr.OK {
		reason := ""
		if lvr != nil {
			reason = lvr.Reason
		}
		return fmt.Errorf("offline Rules JSON verify failed (err=%w reason=%s)", err, reason)
	}
	fmt.Printf("\nSigned Rules JSON exported (%d bytes) & verified 100%% offline (OK=%v)\n", len(lbBytes), lvr.OK)
	return nil
}

func seedPoolFactsAndRules(ctx context.Context, svc *judge.Service) error {
	// L0 facts: thresholds, registrations, scores, micropayments, and poisoning flags.
	facts := []string{
		// Pool policy thresholds
		`pool_min_score(70)`,
		`pool_min_sats(500)`,
		`pool_min_unique_payers(3)`,
		`pool_max_payout_sats(10000)`,
		`agent_subscribed("agent-hermes", "community-md-pool")`,

		// Scenario 1: Trusted contributor Alice -> high score, real multi-payer tips, clean scan
		`wallet_registered("wallet-alice")`,
		`wallet_usefulness_score("wallet-alice", 88)`,
		`md_submitted("md-rust-guide")`,
		`md_author("md-rust-guide", "wallet-alice")`,
		`md_clean_scan("md-rust-guide", "pass")`,
		`micropayments_received_sats("md-rust-guide", 1200)`,
		`unique_payers("md-rust-guide", 5)`,

		// Scenario 2: Bribed attacker Mallory -> huge score & 50,000 sats, BUT prompt injection caught!
		`wallet_registered("wallet-mallory")`,
		`wallet_usefulness_score("wallet-mallory", 95)`,
		`md_submitted("md-poisoned-prompt")`,
		`md_author("md-poisoned-prompt", "wallet-mallory")`,
		`md_clean_scan("md-poisoned-prompt", "pass")`,
		`micropayments_received_sats("md-poisoned-prompt", 50000)`,
		`unique_payers("md-poisoned-prompt", 20)`,
		`contains_prompt_injection("md-poisoned-prompt")`,

		// Scenario 3: Sybil self-tipper Bob -> single wallet wash-tipping
		`wallet_registered("wallet-bob")`,
		`wallet_usefulness_score("wallet-bob", 75)`,
		`md_submitted("md-sybil-spam")`,
		`md_author("md-sybil-spam", "wallet-bob")`,
		`md_clean_scan("md-sybil-spam", "pass")`,
		`micropayments_received_sats("md-sybil-spam", 2000)`,
		`unique_payers("md-sybil-spam", 1)`,
		`self_tip_detected("md-sybil-spam")`,

		// Scenario 4: Previously slashed wallet Eve
		`wallet_registered("wallet-eve")`,
		`wallet_usefulness_score("wallet-eve", 80)`,
		`slashed_wallet("wallet-eve")`,
		`md_submitted("md-slashed-author")`,
		`md_author("md-slashed-author", "wallet-eve")`,
		`md_clean_scan("md-slashed-author", "pass")`,
		`micropayments_received_sats("md-slashed-author", 900)`,
		`unique_payers("md-slashed-author", 4)`,

		// Scenario 5: Brand-new contributor Carol -> clean scan, 0 sats / 0 payers (quarantine only!)
		`wallet_registered("wallet-carol")`,
		`wallet_usefulness_score("wallet-carol", 50)`,
		`md_submitted("md-fresh-draft")`,
		`md_author("md-fresh-draft", "wallet-carol")`,
		`md_clean_scan("md-fresh-draft", "pass")`,
		`micropayments_received_sats("md-fresh-draft", 0)`,
		`unique_payers("md-fresh-draft", 0)`,
	}

	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard:  poolShard,
		Tier:   0,
		Domain: "general",
		Atoms:  facts,
	}); err != nil {
		return fmt.Errorf("assert pool facts: %w", err)
	}
	if _, err := svc.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  poolShard,
		Tier:   0,
		Domain: "general",
		Rules:  poolL0Bans,
	}); err != nil {
		return fmt.Errorf("commit L0 anti-poisoning bans: %w", err)
	}
	if _, err := svc.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  poolShard,
		Tier:   25,
		Domain: "general",
		Rules:  poolTieredRules,
	}); err != nil {
		return fmt.Errorf("commit pool ingestion/payout rules: %w", err)
	}
	if _, err := svc.AnchorShard(ctx, poolShard); err != nil {
		return fmt.Errorf("anchor community-md-pool shard: %w", err)
	}
	return nil
}
