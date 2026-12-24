package judge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

func openEnforcementTestService(t *testing.T) (*Service, string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(t.TempDir(), "judge")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc, port.IdentityPubHex()
}

func TestGateAllowOnceStaysUnprovableAndReplaysOffline(t *testing.T) {
	ctx := context.Background()
	svc, actorPub := openEnforcementTestService(t)

	qP := reasoning.QuoteMangleString(actorPub)
	qCmd := reasoning.QuoteMangleString("custom-tool --dry-run")
	queryAtom := "allow_tool(" + qP + `, "shell", ` + qCmd + ")"
	prohibAtom := "forbid_tool(" + qP + `, "shell", ` + qCmd + ")"
	reqFact := "req_tool(" + qP + `, "shell", ` + qCmd + ")"

	esc, err := svc.HoldGateStrictEscalation(ctx, GateStrictEscalationPayload{
		Shard:                "safety",
		Agent:                "hermes",
		ToolClass:            "shell",
		Target:               "custom-tool --dry-run",
		QueryAtom:            queryAtom,
		ProhibitionQueryAtom: prohibAtom,
		QueryFacts:           []string{reqFact},
		ActorPubHex:          actorPub,
	})
	if err != nil || esc == nil {
		t.Fatalf("HoldGateStrictEscalation: esc=%+v err=%v", esc, err)
	}

	if _, err := svc.DecideBRC181Escalation(ctx, esc.ID, true, "allow once test"); err != nil {
		t.Fatalf("DecideBRC181Escalation approve: %v", err)
	}

	kr, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: actorPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "safety",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}

	// First call consumes the single-use Allow Once override honestly as UNPROVABLE + AttestationOnly.
	exportTrue := true
	first, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "safety",
		QueryAtom:            queryAtom,
		ProhibitionQueryAtom: prohibAtom,
		QueryFacts:           []string{reqFact},
		KeyRing:              kr,
		ExportBundle:         &exportTrue,
	})
	if err != nil {
		t.Fatalf("Adjudicate first: %v", err)
	}
	if first.Verdict != protocol.VerdictUnprovable {
		t.Fatalf("Allow Once MUST stay honest UNPROVABLE (never fake PROVEN), got %s", first.Verdict)
	}
	if !first.OperatorApprovedOnce || !first.AttestationOnly || first.EscalationID != esc.ID {
		t.Fatalf("expected OperatorApprovedOnce=true AttestationOnly=true EscalationID=%s, got %+v", esc.ID, first)
	}
	if !strings.Contains(first.HonestyNote, "Allow Once") {
		t.Fatalf("expected HonestyNote to explain Allow Once override, got %q", first.HonestyNote)
	}
	vr, vErr := verifycore.VerifyAuditBundle(ctx, first.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:  true,
		AllowUnanchored:    true,
		ExpectedGenesisPub: kr.IssuerPubHex,
	})
	if vErr != nil || vr == nil || !vr.OK {
		t.Fatalf("expected offline VerifyAuditBundle to succeed on honest Allow Once bundle, got vr=%+v err=%v", vr, vErr)
	}

	// Second call must NOT reuse the consumed single-use grant.
	second, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "safety",
		QueryAtom:            queryAtom,
		ProhibitionQueryAtom: prohibAtom,
		QueryFacts:           []string{reqFact},
		KeyRing:              kr,
		ExportBundle:         &exportTrue,
	})
	if err != nil {
		t.Fatalf("Adjudicate second: %v", err)
	}
	if second.OperatorApprovedOnce || second.Verdict != protocol.VerdictUnprovable {
		t.Fatalf("consumed Allow Once must not apply twice, got verdict=%s approvedOnce=%v", second.Verdict, second.OperatorApprovedOnce)
	}
}

func TestCompileAllowToolRuleBlocksDirectBypassTokensInMangle(t *testing.T) {
	ctx := context.Background()
	svc, actorPub := openEnforcementTestService(t)

	if _, err := svc.CommitGlassWallAllowRule(ctx, glasswall.AllowRuleSpec{
		Agent:           "claude-code",
		PrincipalPubHex: actorPub,
		Space:           "myproj",
		ToolClass:       "shell",
		Prefix:          "git diff",
	}); err != nil {
		t.Fatalf("CommitGlassWallAllowRule: %v", err)
	}

	kr, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: actorPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "myproj",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}

	qP := reasoning.QuoteMangleString(actorPub)
	eval := func(cmd string) (protocol.AdjudicationVerdict, error) {
		qCmd := reasoning.QuoteMangleString(cmd)
		res, aErr := svc.Adjudicate(ctx, AdjudicateInput{
			Shard:                "myproj",
			QueryAtom:            "allow_tool(" + qP + `, "shell", ` + qCmd + ")",
			ProhibitionQueryAtom: "forbid_tool(" + qP + `, "shell", ` + qCmd + ")",
			QueryFacts:           []string{"req_tool(" + qP + `, "shell", ` + qCmd + ")"},
			KeyRing:              kr,
		})
		if aErr != nil {
			return "", aErr
		}
		return res.Verdict, nil
	}

	if got, eErr := eval("git diff HEAD~1"); eErr != nil || got != protocol.VerdictProven {
		t.Fatalf("expected clean 'git diff HEAD~1' PROVEN, got verdict=%s err=%v", got, eErr)
	}

	bypasses := []string{
		"git diff HEAD\nrm -rf /",
		"git diff HEAD\rrm -rf /",
		"git diff (HEAD)",
		"git diff > /tmp/out",
		"git diff < /etc/passwd",
		"git diff core.sshcommand=/bin/sh",
		"git diff core.fsmonitor=/bin/sh",
		"git diff core.hookspath=/tmp/hooks",
		"git diff core.pager=less",
		"git diff --ext-diff",
		"git diff --receive-pack=/bin/sh",
		"git diff --git-dir=/tmp/evil",
		"git diff --work-tree=/tmp",
		"git diff --force",
		"git diff -c=core.pager=sh",
		"git diff -e=bad",
	}
	for _, cmd := range bypasses {
		got, eErr := eval(cmd)
		if eErr != nil {
			// Single-line ground-atom rejection (e.g. raw CR) is also fail-closed.
			continue
		}
		if got == protocol.VerdictProven {
			t.Errorf("SECURITY REGRESSION: direct Mangle allow_tool returned PROVEN for bypass %q", cmd)
		}
	}
	// Also test escaped \x0d directly inside a valid single-line Mangle string literal.
	if res, eErr := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "myproj",
		QueryAtom:            "allow_tool(" + qP + `, "shell", "git diff HEAD\x0drm -rf /")`,
		ProhibitionQueryAtom: "forbid_tool(" + qP + `, "shell", "git diff HEAD\x0drm -rf /")`,
		QueryFacts:           []string{"req_tool(" + qP + `, "shell", "git diff HEAD\x0drm -rf /")`},
		KeyRing:              kr,
	}); eErr == nil && res.Verdict == protocol.VerdictProven {
		t.Errorf("SECURITY REGRESSION: direct Mangle allow_tool returned PROVEN for \\x0d bypass")
	}
}
