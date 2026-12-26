package judge

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func issueTimedAgentKeyRing(t *testing.T, svc *Service, shard string, issuedAt int64) (string, *lattice.KeyRing) {
	t.Helper()
	pub, err := wallet.CreateAgentIdentityFile(filepath.Join(t.TempDir(), "agent.identity.json"), false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}
	kr, err := svc.IssueKeyRing(context.Background(), lattice.KeyRingRequest{
		PrincipalPubHex: pub,
		IssuedAt:        issuedAt,
		ExpiresAt:       time.Now().Unix() + 3600,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard: shard, MinEpoch: 1, MaxEpoch: 10, AllowedTiers: []int{0, 25}, AllowedDomains: []string{lattice.DefaultDomain},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	return pub, kr
}

func TestUniversalRuntimeEnvelopeAgentAgeReplayAndAntiSpoof(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// Commit "credential issued >= 600s ago -> block all agent tools" via CommitOwnerILangRule.
	card, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context",
		SubjectScope: "all_agents", ActionScope: "all_agent_tools",
		ConditionGroups: []ilangpack.UniversalConditionGroup{
			{All: []ilangpack.UniversalCondition{{Kind: "agent_age", Op: "ge", Seconds: 600}}},
		},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "safety"})
	if err != nil {
		t.Fatalf("CompileUniversalRule: %v", err)
	}
	if _, err := svc.CommitOwnerILangRule(ctx, CommitILangRuleInput{
		Shard: "safety", Scope: "system", ILangSource: card.ILangSource,
	}); err != nil {
		t.Fatalf("CommitOwnerILangRule: %v", err)
	}

	now := time.Now().Unix()
	oldPub, oldKR := issueTimedAgentKeyRing(t, svc, "safety", now-900)
	freshPub, freshKR := issueTimedAgentKeyRing(t, svc, "safety", now-120)

	// 1. Old credential (>= 600s) MUST be DENIED across shell & offline AuditBundle must replay cleanly!
	deniedRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                     "safety",
		QueryAtom:                 fmt.Sprintf(`allow_tool(%q, "shell", "ls")`, oldPub),
		ProhibitionQueryAtom:      fmt.Sprintf(`forbid_tool(%q, "shell", "ls")`, oldPub),
		QueryFacts:                []string{fmt.Sprintf(`req_tool(%q, "shell", "ls")`, oldPub)},
		KeyRing:                   oldKR,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: oldPub,
		AuthenticatedDockClient:   "claude",
	})
	if err != nil {
		t.Fatalf("Adjudicate old agent: %v", err)
	}
	if deniedRes.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected DENIED for credential issued 900s ago, got %s (%+v)", deniedRes.Verdict, deniedRes)
	}
	if !strings.Contains(deniedRes.TruthNote, "request_unix") {
		t.Fatalf("expected node-clock honesty disclosure in TruthNote, got %q", deniedRes.TruthNote)
	}
	if deniedRes.Bundle == nil {
		t.Fatal("expected AuditBundle for offline replay check")
	}
	vRes, vErr := verifycore.VerifyAuditBundle(ctx, deniedRes.Bundle, verifycore.AuditVerifyOptions{})
	if vErr != nil {
		t.Fatalf("offline verifycore.VerifyAuditBundle failed on request_unix/agent bundle: %v (%+v)", vErr, vRes)
	}

	// 2. Spoofing attempt (`agent_principal_type(..., "Owner")`) MUST be rejected fail-closed!
	if _, spErr := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "safety",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "ls")`, oldPub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "ls")`, oldPub),
		QueryFacts: []string{
			fmt.Sprintf(`req_tool(%q, "shell", "ls")`, oldPub),
			fmt.Sprintf(`agent_principal_type(%q, "Owner")`, oldPub),
		},
		KeyRing:                   oldKR,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: oldPub,
	}); spErr == nil {
		t.Fatal("SECURITY FAILURE: caller was allowed to spoof agent_principal_type via QueryFacts")
	}

	// 3. Fresh credential (120s < 600s) MUST NOT be denied!
	freshRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                     "safety",
		QueryAtom:                 fmt.Sprintf(`allow_tool(%q, "shell", "ls")`, freshPub),
		ProhibitionQueryAtom:      fmt.Sprintf(`forbid_tool(%q, "shell", "ls")`, freshPub),
		QueryFacts:                []string{fmt.Sprintf(`req_tool(%q, "shell", "ls")`, freshPub)},
		KeyRing:                   freshKR,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: freshPub,
		AuthenticatedDockClient:   "claude",
	})
	if err != nil {
		t.Fatalf("Adjudicate fresh agent: %v", err)
	}
	if freshRes.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected non-DENIED for credential issued 120s ago, got DENIED (%+v)", freshRes)
	}

	// 4. Human Owner UI/CLI session stays unlocked!
	ownerRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "safety",
		QueryAtom:            `allow_tool("owner", "shell", "ls")`,
		ProhibitionQueryAtom: `forbid_tool("owner", "shell", "ls")`,
		QueryFacts:           []string{`req_tool("owner", "shell", "ls")`},
	})
	if err != nil {
		t.Fatalf("Adjudicate owner: %v", err)
	}
	if ownerRes.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected human Owner session NOT denied, got %+v", ownerRes)
	}
}

func TestUniversalRuntimeEnvelopeTimeWindowReplayAndAntiSpoof(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// Build a 10-minute UTC window strictly covering "now" so the test is deterministic at any hour.
	now := time.Now().UTC()
	curMin := now.Hour()*60 + now.Minute()
	startMin := (curMin + 1440 - 5) % 1440
	endMin := (curMin + 5) % 1440
	winStr := fmt.Sprintf("%02d:%02d-%02d:%02d", startMin/60, startMin%60, endMin/60, endMin%60)

	card, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context",
		SubjectScope: "all_agents", ActionScope: "all_agent_tools",
		ConditionGroups: []ilangpack.UniversalConditionGroup{
			{All: []ilangpack.UniversalCondition{{Kind: "time_window", Op: "eq", Field: "utc", Value: winStr}}},
		},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "safety"})
	if err != nil {
		t.Fatalf("CompileUniversalRule time_window: %v", err)
	}
	if _, err := svc.CommitOwnerILangRule(ctx, CommitILangRuleInput{
		Shard: "safety", Scope: "system", ILangSource: card.ILangSource,
	}); err != nil {
		t.Fatalf("CommitOwnerILangRule: %v", err)
	}

	pub, kr := issueTimedAgentKeyRing(t, svc, "safety", now.Unix()-30)
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                     "safety",
		QueryAtom:                 fmt.Sprintf(`allow_tool(%q, "shell", "ls")`, pub),
		ProhibitionQueryAtom:      fmt.Sprintf(`forbid_tool(%q, "shell", "ls")`, pub),
		QueryFacts:                []string{fmt.Sprintf(`req_tool(%q, "shell", "ls")`, pub)},
		KeyRing:                   kr,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: pub,
		AuthenticatedDockClient:   "codex",
	})
	if err != nil {
		t.Fatalf("Adjudicate time_window: %v", err)
	}
	if res.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected DENIED inside UTC window %s (curMin=%d), got %s", winStr, curMin, res.Verdict)
	}
	if !strings.Contains(res.TruthNote, "request_utc_minute") {
		t.Fatalf("expected request_utc_minute disclosure in TruthNote, got %q", res.TruthNote)
	}
	if _, vErr := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{}); vErr != nil {
		t.Fatalf("offline verifycore.VerifyAuditBundle failed on time_window bundle: %v", vErr)
	}

	// Spoofing request_utc_minute via QueryFacts must fail closed!
	if _, spErr := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "safety",
		QueryAtom:            fmt.Sprintf(`allow_tool(%q, "shell", "ls")`, pub),
		ProhibitionQueryAtom: fmt.Sprintf(`forbid_tool(%q, "shell", "ls")`, pub),
		QueryFacts: []string{
			fmt.Sprintf(`req_tool(%q, "shell", "ls")`, pub),
			fmt.Sprintf(`request_utc_minute(%d)`, (curMin+720)%1440),
		},
		KeyRing:                   kr,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: pub,
	}); spErr == nil {
		t.Fatal("SECURITY FAILURE: caller was allowed to spoof request_utc_minute via QueryFacts")
	}
}
