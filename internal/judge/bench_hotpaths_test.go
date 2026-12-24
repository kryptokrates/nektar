package judge

import (
	"context"
	"fmt"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func setupBenchLawBook(b *testing.B, factPairs int) *Service {
	b.Helper()
	ctx := context.Background()
	svc := newBenchService(b)

	atoms := make([]string, 0, factPairs*2+1)
	atoms = append(atoms, `tx_limit("eur", 5000)`)
	for i := range factPairs {
		agent := fmt.Sprintf("agent-%d", i)
		atoms = append(atoms,
			fmt.Sprintf(`agent_role(%q, "trader")`, agent),
			fmt.Sprintf(`spend_req(%q, "eur", %d)`, agent, 1500+(i%3000)),
		)
	}
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "finance",
		Tier:  25,
		Atoms: atoms,
	}); err != nil {
		b.Fatal(err)
	}
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "finance",
		Tier:  0,
		Atoms: []string{`revoked("agent-999")`},
	}); err != nil {
		b.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "finance",
		Tier:  0,
		Rules: []string{`forbid_spend(A) :- revoked(A).`},
	}); err != nil {
		b.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "finance",
		Tier:  25,
		Rules: []string{
			`can_spend(A, C, Amt) :- spend_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
		},
	}); err != nil {
		b.Fatal(err)
	}
	if _, err := svc.AnchorShard(ctx, "finance"); err != nil {
		b.Fatal(err)
	}
	// Warm the shard snapshot and owner KeyRing caches once before timed loop.
	noBundle := false
	if res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `can_spend("agent-1", "eur", 1501)`,
		ExportBundle: &noBundle,
	}); err != nil || res.Verdict != protocol.VerdictProven {
		b.Fatalf("warmup Adjudicate failed: res=%+v err=%v", res, err)
	}
	return svc
}

func BenchmarkAdjudicate_WarmCache_Lightweight(b *testing.B) {
	ctx := context.Background()
	svc := setupBenchLawBook(b, 150)
	noBundle := false
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := svc.Adjudicate(ctx, AdjudicateInput{
			Shard:                "finance",
			QueryAtom:            `can_spend("agent-1", "eur", 1501)`,
			ProhibitionQueryAtom: `forbid_spend("agent-1")`,
			ExportBundle:         &noBundle,
		})
		if err != nil || res.Verdict != protocol.VerdictProven {
			b.Fatalf("Adjudicate failed: %v", err)
		}
	}
}

func BenchmarkAdjudicate_WarmCache_FullBundle(b *testing.B) {
	ctx := context.Background()
	svc := setupBenchLawBook(b, 150)
	withBundle := true
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := svc.Adjudicate(ctx, AdjudicateInput{
			Shard:                "finance",
			QueryAtom:            `can_spend("agent-1", "eur", 1501)`,
			ProhibitionQueryAtom: `forbid_spend("agent-1")`,
			ExportBundle:         &withBundle,
		})
		if err != nil || res.Verdict != protocol.VerdictProven || res.Bundle == nil {
			b.Fatalf("Adjudicate bundle failed: %v", err)
		}
	}
}

func BenchmarkAssertFact_IncrementalOn200Facts(b *testing.B) {
	ctx := context.Background()
	svc := setupBenchLawBook(b, 100)
	b.ReportAllocs()
	b.ResetTimer()
	var idx int
	for b.Loop() {
		idx++
		if _, err := svc.AssertFact(ctx, AssertFactInput{
			Shard: "finance",
			Tier:  25,
			Atoms: []string{fmt.Sprintf(`bench_marker("k-%d", %d)`, idx, idx)},
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPolicyDAGEvaluateAndProveWithContext(b *testing.B) {
	dag, err := policy.CompilePolicyDAG(policy.DefaultPolicyDAGRules)
	if err != nil {
		b.Fatal(err)
	}
	p := policy.Principal{Type: "Agent", ID: "alice", Level: 25}
	r := policy.Resource{Type: "Fragment", ID: "finance", Level: 25, Shard: "finance", Class: ClassLawBookFact}
	attrs := map[string]string{"ilang_mode": "M1", "gate_tool_class": "shell"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		proof, ok, err := dag.EvaluateAndProveWithContext(p, "read", r, attrs)
		if err != nil || !ok || proof == nil {
			b.Fatalf("EvaluateAndProveWithContext failed: ok=%v err=%v", ok, err)
		}
	}
}

func BenchmarkVerifyAuditBundle_NegatedRule(b *testing.B) {
	ctx := context.Background()
	svc := setupBenchLawBook(b, 100)
	withBundle := true
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "finance",
		QueryAtom:            `can_spend("agent-1", "eur", 1501)`,
		ProhibitionQueryAtom: `forbid_spend("agent-1")`,
		ExportBundle:         &withBundle,
	})
	if err != nil || res.Bundle == nil {
		b.Fatalf("setup bundle failed: %v", err)
	}
	bundle := res.Bundle
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ver, err := verifycore.VerifyAuditBundle(ctx, bundle, verifycore.AuditVerifyOptions{
			OfflineStructural: true,
			AllowUnanchored:   true,
		})
		if err != nil || ver == nil || !ver.OK {
			b.Fatalf("VerifyAuditBundle failed: ver=%+v err=%v", ver, err)
		}
	}
}
