package memory

import (
	"context"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestVerifyAuditBundleEphemeralQueryFactsWithConsensusClock(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })

	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "berset-generikum",
		Tier:  0,
		Rules: []string{
			`verboten(P, "Bersetol") :- input_blutverduenner(P).`,
			`verboten(P, "Bersetol") :- input_patient(P, Alter), :lt(Alter, 18).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules tier 0: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "berset-generikum",
		Tier:  25,
		Rules: []string{
			`eligible_symptom(P) :- input_symptom(P, "Kopfschmerzen").`,
			`eligible_symptom(P) :- input_symptom(P, "Fieber").`,
			`erlaubt(P, "Bersetol") :- input_patient(P, Alter), :ge(Alter, 18), eligible_symptom(P), !verboten(P, "Bersetol").`,
		},
	}); err != nil {
		t.Fatalf("CommitRules tier 25: %v", err)
	}

	maxT := 25
	exportTrue := true
	cases := []struct {
		name       string
		queryFacts []string
		want       string
	}{
		{
			name:       "proven_adult_clean",
			queryFacts: []string{`input_patient("bruder", 54)`, `input_symptom("bruder", "Kopfschmerzen")`},
			want:       "PROVEN",
		},
		{
			name:       "denied_blood_thinner",
			queryFacts: []string{`input_patient("hans", 68)`, `input_symptom("hans", "Fieber")`, `input_blutverduenner("hans")`},
			want:       "DENIED",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patient := `"bruder"`
			if tc.want == "DENIED" {
				patient = `"hans"`
			}
			res, err := svc.Adjudicate(ctx, AdjudicateInput{
				Shard:                "berset-generikum",
				QueryAtom:            `erlaubt(` + patient + `, "Bersetol")`,
				ProhibitionQueryAtom: `verboten(` + patient + `, "Bersetol")`,
				QueryFacts:           tc.queryFacts,
				MaxTier:              &maxT,
				ExportBundle:         &exportTrue,
				ZeroRetention:        true,
			})
			if err != nil {
				t.Fatalf("Adjudicate: %v", err)
			}
			if string(res.Verdict) != tc.want {
				t.Fatalf("verdict = %s, want %s", res.Verdict, tc.want)
			}
			if res.Bundle == nil {
				t.Fatal("expected AuditBundle")
			}
			// Simulate live Mainnet consensus clock metadata (ConsensusHeight > 0), which causes
			// injectVerifiedConsensusClockFacts to populate factsByRef[{Shard, Seq: 0}].
			res.Bundle.ConsensusHeight = 980137
			res.Bundle.ConsensusTimeMS = 1797456525000
			res.Bundle.BundleHash = ""
			rawB, mErr := core.CanonicalJSON(*res.Bundle)
			if mErr != nil {
				t.Fatalf("CanonicalJSON bundle: %v", mErr)
			}
			res.Bundle.BundleHash = core.ToHex(core.DSHA256(core.Concat(core.TagAuditBundleV1, rawB)))
			vRes, vErr := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
				OfflineStructural: true,
				AllowUnanchored:   true,
			})
			if vErr != nil || vRes == nil || !vRes.OK {
				t.Fatalf("VerifyAuditBundle with ConsensusHeight>0 + queryFacts failed: err=%v res=%+v", vErr, vRes)
			}
		})
	}
}
