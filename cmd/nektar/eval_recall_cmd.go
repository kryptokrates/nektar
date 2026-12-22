package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/evalsuite"
)

func runEvalRecallCLI(rest []string) (*evalsuite.RecallEvalReport, bool, error) {
	fs := flag.NewFlagSet("eval recall", flag.ContinueOnError)
	fs.Usage = printEvalUsage
	notesCount := fs.Int("notes", 1000, "Number of notes to seed in offline scale corpus (>= 100)")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON benchmark report")
	if err := fs.Parse(rest); err != nil {
		return nil, false, err
	}
	n := min(max(*notesCount, 100), 25000)
	rep, err := evalsuite.RunReproducibleRecallEvalSuite(n)
	return rep, *asJSON, err
}

func printRecallEvalHuman(rep *evalsuite.RecallEvalReport) {
	fmt.Printf("nektar eval recall (v%s) — Reproducible Offline Scale, Everyday Recall & Privacy Suite (%d notes)\n\n",
		rep.Version, rep.CorpusNotes)
	for _, c := range rep.Cases {
		mark := "✓"
		if !c.Passed {
			mark = "✗"
		}
		fmt.Printf("  %s [%-9s] %-28s  rank=#%-2d  %5.2f ms\n", mark, strings.ToUpper(c.Domain), c.ID, c.GotRank, c.DurationMs)
	}
	verdict := "PASS"
	if !rep.AllPassed {
		verdict = "FAIL"
	}
	fmt.Printf("\nSummary [%s]: corpus=%d notes · Recall@1=%.3f · Recall@5=%.3f · MRR=%.3f · p95=%.2f ms · lockLeaks=%d · staleTop1=%d\n",
		verdict, rep.CorpusNotes, rep.RecallAt1, rep.RecallAt5, rep.MRR, rep.P95LatencyMs, rep.PrivacyLeaks, rep.StaleRankedTop1)
}
