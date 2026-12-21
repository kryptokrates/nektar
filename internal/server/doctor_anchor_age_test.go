package server

import (
	"strings"
	"testing"
	"time"
)

func TestDoctorAnchorAgeAndOperatorCustodySeverity(t *testing.T) {
	now := time.Date(2026, 12, 21, 22, 0, 0, 0, time.UTC)

	// Fresh pending anchor (10 minutes) is normal: green, no action step.
	chk, step := doctorAnchorAgeCheck(1, 0, now.Add(-10*time.Minute).Unix(), 6, now)
	if chk.Status != "green" || step != "" || !strings.Contains(chk.Detail, "settling normally") {
		t.Fatalf("expected green settling for 10m pending anchor, got %+v step=%q", chk, step)
	}
	// Broadcast-only (no pending age known) stays green with honest wording.
	chk, step = doctorAnchorAgeCheck(0, 2, 0, 6, now)
	if chk.Status != "green" || step != "" || !strings.Contains(chk.Detail, "broadcast anchor(s) awaiting") {
		t.Fatalf("expected green honest wording for broadcast-only anchors, got %+v step=%q", chk, step)
	}
	// Pending with unknown CreatedAt stays green without claiming an age.
	chk, step = doctorAnchorAgeCheck(1, 0, 0, 6, now)
	if chk.Status != "green" || step != "" || !strings.Contains(chk.Detail, "waiting to settle") {
		t.Fatalf("expected green waiting wording when CreatedAt unknown, got %+v step=%q", chk, step)
	}
	// Pending for 3 hours is stuck: amber with a concrete fix.
	chk, step = doctorAnchorAgeCheck(1, 0, now.Add(-3*time.Hour).Unix(), 6, now)
	if chk.Status != "amber" || !strings.Contains(chk.Detail, "stuck") || !strings.Contains(step, "nektar up") {
		t.Fatalf("expected amber stuck for 3h pending anchor, got %+v step=%q", chk, step)
	}

	// Operator custody: personal laptop passes with a note; server-grade flags warn.
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", "")
	t.Setenv("NEKTAR_ALLOWED_AGENT_PUBKEYS", "")
	if c, s := doctorOperatorCustodyCheck(DoctorToolInput{}); c.Status != "green" || s != "" || !strings.Contains(c.Detail, "personal laptop") {
		t.Fatalf("expected green personal-laptop custody, got %+v step=%q", c, s)
	}
	for _, in := range []DoctorToolInput{{Mainnet: true}, {Strict: true}, {Hub: true}} {
		if c, s := doctorOperatorCustodyCheck(in); c.Status != "amber" || s == "" {
			t.Fatalf("expected amber custody for %+v, got %+v step=%q", in, c, s)
		}
	}
	// A pasted private key is red, even without server flags, and is never echoed.
	privHex := strings.Repeat("cd", 32)
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", privHex)
	c, s := doctorOperatorCustodyCheck(DoctorToolInput{})
	if c.Status != "red" || !strings.Contains(c.Detail, "PRIVATE key") || strings.Contains(c.Detail+s, privHex) {
		t.Fatalf("expected red PRIVATE key custody without echo, got %+v step=%q", c, s)
	}
}
